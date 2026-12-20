# Module for the Nix edition of steam-headless (an image built from NixOS
# modules, without systemd): Sunlight runs as the desktop user next to
# Sunshine (supervisord program `sunlight`), with its data in
# ~/.config/sunlight, and Moonshine starts games through the "Sunlight"
# Sunshine app. ENABLE_SUNLIGHT toggles it at run time.
#
# It only uses the extension points of that image: container.*,
# supervisor.programs, steamHeadless.sunshine.apps, steamHeadless.webUi.tabs
# and /usr/bin/sunshine-restart.
{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  cfg = config.steamHeadless.sunlight;

  # Stable path (the store path changes with every image): it ends up in the
  # apps.json of the persistent home.
  exe = "/run/current-system/sw/bin/sunlight";

  # As ../module.nix: the runner stays alive while the game runs, and
  # `sunlight stop` ends the game when Sunshine ends the app.
  sunshineApp = {
    inherit (cfg.sunshineApp) name;
    cmd = "${exe} launch";
    prep-cmd = [
      {
        do = "";
        undo = "${exe} stop";
      }
    ];
    auto-detach = "false";
    wait-all = "true";
    exit-timeout = "15";
  }
  // cfg.sunshineApp.extraFields;

  flag =
    name: value:
    "--${name}=${if builtins.isBool value then lib.boolToString value else toString value}";

  serveArgs = [
    (flag "listen" ":${toString cfg.port}")
    (flag "mcp-listen" (if cfg.mcpPort == null then "" else ":${toString cfg.mcpPort}"))
    (flag "sunshine-app" cfg.sunshineApp.name)
    # Sunshine is a supervisord program that the desktop user cannot control
    # with supervisorctl; the image's helper restarts it.
    (flag "sunshine-restart-cmd" "/usr/bin/sunshine-restart")
  ]
  ++ lib.mapAttrsToList flag cfg.settings
  ++ cfg.extraArgs;

  startScript = pkgs.writeText "start-sunlight.sh" ''
    #!/usr/bin/env bash
    set -e
    source /usr/bin/common-functions.sh

    # SUNLIGHT_*=... settings and secrets of the user, as with the systemd
    # unit that `sunlight service install` writes
    if [ -f "''${USER_HOME:?}/.config/sunlight/sunlight.env" ]; then
        set -a
        source "''${USER_HOME:?}/.config/sunlight/sunlight.env"
        set +a
    fi

    # mDNS through the avahi of the host when its D-Bus directory is mounted
    # at /run/host-dbus (the container's own D-Bus has no avahi)
    if [ -z "''${DBUS_SYSTEM_BUS_ADDRESS:-}" ] && [ -S /run/host-dbus/system_bus_socket ]; then
        export DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/host-dbus/system_bus_socket
    fi

    # Sunlight serves Sunshine's certificate (Sunshine pairing) when it can
    # read it at start: on a new home, give Sunshine time to create it.
    if [ "''${ENABLE_SUNSHINE:-}" = "true" ]; then
        for _ in $(seq 1 120); do
            [ -f "''${USER_HOME:?}/.config/sunshine/credentials/cacert.pem" ] && break
            sleep 1
        done
    fi

    exec ${exe} serve ${lib.escapeShellArgs serveArgs}
  '';
in
{
  options.steamHeadless.sunlight = {
    enable = lib.mkEnableOption "Sunlight, the Moonshine companion that runs next to Sunshine";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.sunlight;
      defaultText = lib.literalExpression "sunlight.packages.\${system}.sunlight";
      description = "The Sunlight package.";
    };

    port = mkOption {
      type = types.port;
      default = 47900;
      description = "HTTPS port of the API and web UI (`--listen`).";
    };

    mcpPort = mkOption {
      type = types.nullOr types.port;
      default = 47901;
      description = "Plain HTTP port of the MCP endpoint (`--mcp-listen`); null disables it.";
    };

    settings = mkOption {
      type = types.attrsOf (
        types.oneOf [
          types.str
          types.int
          types.bool
        ]
      );
      default = { };
      example = lib.literalExpression ''
        {
          name = "Salon";
          language = "fr";
          allow-cidr = "100.64.0.0/10";
        }
      '';
      description = ''
        `sunlight serve` flags, without the leading `--` (`sunlight serve -h`).
        They end up in the image: put keys (`SUNLIGHT_STEAM_API_KEY`,
        `SUNLIGHT_WEB_PASSWORD`...) in the container environment, in
        ~/.config/sunlight/sunlight.env, or set them in the web UI.
      '';
    };

    extraArgs = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = "Extra arguments for `sunlight serve`.";
    };

    sunshineApp = {
      name = mkOption {
        type = types.str;
        default = "Sunlight";
        description = "Name of the Sunshine app that starts games (`--sunshine-app`), the one Moonshine streams.";
      };
      extraFields = mkOption {
        type = types.attrsOf types.anything;
        default = { };
        example = lib.literalExpression ''{ image-path = "steam.png"; }'';
        description = "Extra fields of that app in apps.json.";
      };
    };

    webUiTab = mkOption {
      type = types.bool;
      default = true;
      description = ''
        Show Sunlight's web UI in a "Sunlight" tab of the web UI. The web UI
        server relays it at the root of `webUiPort` (plain HTTP, behind the web
        UI authentication): no certificate warning, and its absolute paths work.
        With `SUNLIGHT_WEB_PASSWORD` set, the tab logs in to Sunlight by itself.
      '';
    };

    webUiPort = mkOption {
      type = types.port;
      default = 47902;
      description = "Port of the web UI server that relays Sunlight's web UI (see `webUiTab`).";
    };
  };

  config = lib.mkIf cfg.enable {
    container.environment.ENABLE_SUNLIGHT = lib.mkDefault "true";

    # `sunlight pair approve`, `sunlight clients`, `sunlight launch`...
    environment.systemPackages = [ cfg.package ];

    container.image.exposedPorts = [
      "${toString cfg.port}/tcp"
    ]
    ++ lib.optional (cfg.mcpPort != null) "${toString cfg.mcpPort}/tcp";

    # The app Moonshine streams: `sunlight launch` starts the queued game,
    # follows it and stops it when the stream ends.
    steamHeadless.sunshine.apps = [ sunshineApp ];

    steamHeadless.webUi.tabs.sunlight = lib.mkIf cfg.webUiTab {
      label = "Sunlight";
      icon = "gamepad-2";
      target = "https://localhost:${toString cfg.port}";
      port = cfg.webUiPort;
      # Logged in with SUNLIGHT_WEB_PASSWORD (container environment or
      # sunlight.env, as the start script): no Sunlight login page
      autoLogin = {
        checkPath = "/v1/web/session";
        loginPath = "/v1/web/login";
        bodyFromEnv.password = "SUNLIGHT_WEB_PASSWORD";
        envFile = "~/.config/sunlight/sunlight.env";
      };
    };

    container.files = {
      "/usr/bin/start-sunlight.sh" = {
        source = startScript;
        mode = "0755";
      };
      # Read by the init script, to add the app to existing homes
      "/templates/sunlight/sunshine-app.json".text = builtins.toJSON sunshineApp;
    };

    supervisor.programs.sunlight = {
      priority = 55;
      autostart = false;
      autorestart = true;
      user = "%(ENV_USER)s";
      directory = "/home/%(ENV_USER)s";
      command = "/usr/bin/start-sunlight.sh";
      environment = ''HOME="/home/%(ENV_USER)s",USER="%(ENV_USER)s",DISPLAY="%(ENV_DISPLAY)s",XDG_RUNTIME_DIR="%(ENV_XDG_RUNTIME_DIR)s"'';
      stopsignal = "TERM";
      stdout_logfile = "/home/%(ENV_USER)s/.cache/log/sunlight.log";
      stdout_logfile_maxbytes = "10MB";
      stdout_logfile_backups = 7;
      stderr_logfile = "/home/%(ENV_USER)s/.cache/log/sunlight.err.log";
      stderr_logfile_maxbytes = "10MB";
      stderr_logfile_backups = 7;
    };

    container.initScripts."91-configure_sunlight" = ./91-configure_sunlight.sh;
  };
}
