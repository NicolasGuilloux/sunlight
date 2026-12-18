# NixOS module: Sunlight as a systemd user service, next to the Sunshine of
# `services.sunshine` (also a user service), with the `Sunlight` app added
# to Sunshine's apps.
{ self }:
{
  config,
  lib,
  pkgs,
  utils,
  ...
}:
let
  inherit (lib)
    mkEnableOption
    mkOption
    mkIf
    mkMerge
    types
    literalExpression
    optional
    optionals
    mapAttrsToList
    getExe
    ;

  cfg = config.services.sunlight;
  sunshine = config.services.sunshine;
  exe = getExe cfg.package;

  # The sunshine.conf that services.sunshine passes to Sunshine. The same
  # expression gives the same store path. Sunshine only gets it when there
  # are apps or settings other than the port (see its module); with the
  # integration there is always the Sunlight app.
  sunshineConf = (pkgs.formats.keyValue { }).generate "sunshine.conf" sunshine.settings;
  sunshineUsesConf =
    sunshine.applications.apps != [ ]
    || builtins.length (builtins.attrNames sunshine.settings) > 1
    || sunshine.settings.port != 47989;

  flag =
    name: value:
    "--${name}=${if builtins.isBool value then lib.boolToString value else toString value}";

  args = [
    exe
    "serve"
    (flag "listen" ":${toString cfg.port}")
    (flag "mcp-listen" (if cfg.mcpPort == null then "" else ":${toString cfg.mcpPort}"))
  ]
  ++ optionals cfg.sunshine.enable [ (flag "sunshine-app" cfg.sunshine.appName) ]
  ++ optionals (cfg.sunshine.enable && sunshineUsesConf) [ (flag "sunshine-config" sunshineConf) ]
  ++ mapAttrsToList flag cfg.settings
  ++ cfg.extraArgs;
in
{
  options.services.sunlight = {
    enable = mkEnableOption "Sunlight, the Moonshine companion, as a user service of the users of the graphical session (the Steam user)";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.sunlight;
      defaultText = literalExpression "sunlight.packages.\${system}.sunlight";
      description = "The Sunlight package.";
    };

    autoStart = mkOption {
      type = types.bool;
      default = true;
      description = "Start Sunlight with the graphical session, as services.sunshine does.";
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

    openFirewall = mkOption {
      type = types.bool;
      default = false;
      description = "Open `port` and `mcpPort` (TCP) in the firewall. mDNS goes through avahi, which services.sunshine enables.";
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
      example = literalExpression ''
        {
          name = "Living room";
          language = "fr";
          steam-launch-args = "-w {width} -h {height}";
          allow-cidr = "100.64.0.0/10";
        }
      '';
      description = ''
        `sunlight serve` flags, without the leading `--` (see `sunlight serve -h`).
        They end up in the Nix store: put API keys in `environmentFile`
        (`SUNLIGHT_STEAM_API_KEY=...`) or set them in the web UI.
      '';
    };

    extraArgs = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = "Extra arguments for `sunlight serve`.";
    };

    environmentFile = mkOption {
      type = types.nullOr types.path;
      default = null;
      example = "/run/secrets/sunlight.env";
      description = ''
        File with `SUNLIGHT_*=...` lines (secrets), readable by the Steam user.
        `~/.config/sunlight/sunlight.env` is read too, as with `sunlight service install`.
      '';
    };

    sunshine = {
      enable = mkOption {
        type = types.bool;
        default = sunshine.enable;
        defaultText = literalExpression "config.services.sunshine.enable";
        description = ''
          Add the app that starts games (`sunlight launch`) to `services.sunshine.applications`,
          and point Sunlight at the sunshine.conf services.sunshine generates.
          Sunshine's apps are then managed by Nix: they can no longer be edited in Sunshine's web UI.
        '';
      };

      appName = mkOption {
        type = types.str;
        default = "Sunlight";
        description = "Name of that Sunshine app (`--sunshine-app`), the one Moonshine streams.";
      };

      app = mkOption {
        type = types.attrs;
        default = { };
        example = literalExpression ''{ image-path = "/path/to/sunlight.png"; }'';
        description = "Extra fields of that Sunshine app (apps.json).";
      };
    };
  };

  config = mkIf cfg.enable (mkMerge [
    {
      environment.systemPackages = [ cfg.package ]; # `sunlight pair approve`, `sunlight clients`...

      networking.firewall.allowedTCPPorts = mkIf cfg.openFirewall (
        [ cfg.port ] ++ optional (cfg.mcpPort != null) cfg.mcpPort
      );

      systemd.user.services.sunlight = {
        description = "Sunlight, Moonshine companion";
        wantedBy = mkIf cfg.autoStart [ "graphical-session.target" ];
        partOf = [ "graphical-session.target" ];
        wants = [ "graphical-session.target" ];
        after = [ "graphical-session.target" ] ++ optional sunshine.enable "sunshine.service";

        # Sunshine's config directory: on NixOS sunshine.conf is in the store,
        # its relative paths (credentials/, sunshine_state.json) point here.
        environment.SUNLIGHT_SUNSHINE_DIR = mkIf (
          cfg.sunshine.enable && sunshineUsesConf
        ) "%h/.config/sunshine";
        # The session's PATH, as for Sunshine: `steam`, `systemctl`, emulators.
        environment.PATH = lib.mkForce null;

        serviceConfig = {
          Type = "simple";
          ExecStart = utils.escapeSystemdExecArgs args;
          EnvironmentFile = [
            "-%h/.config/sunlight/sunlight.env"
          ]
          ++ optional (cfg.environmentFile != null) cfg.environmentFile;
          Restart = "on-failure";
          RestartSec = "5s";
        };
      };
    }

    (mkIf cfg.sunshine.enable {
      assertions = [
        {
          assertion = sunshine.enable;
          message = "services.sunlight.sunshine.enable needs services.sunshine.enable.";
        }
      ];

      services.sunshine.applications.apps = [
        (
          {
            name = cfg.sunshine.appName;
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
          // cfg.sunshine.app
        )
      ];
    })
  ]);
}
