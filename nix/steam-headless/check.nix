# `nix flake check` for module.nix without the steam-headless image: the
# module is evaluated against declarations of the steam-headless options it
# sets (same names and types), and its scripts are checked with `bash -n`.
{ pkgs, module }:
let
  inherit (pkgs) lib;
  inherit (lib) mkOption types;

  steamHeadlessOptions = {
    options = {
      environment.systemPackages = mkOption { type = types.listOf types.package; };
      container = {
        environment = mkOption { type = types.attrsOf types.str; };
        image.exposedPorts = mkOption { type = types.listOf types.str; };
        files = mkOption {
          type = types.attrsOf (
            types.submodule {
              options = {
                source = mkOption {
                  type = types.nullOr types.path;
                  default = null;
                };
                text = mkOption {
                  type = types.nullOr types.lines;
                  default = null;
                };
                mode = mkOption {
                  type = types.str;
                  default = "0644";
                };
              };
            }
          );
        };
        initScripts = mkOption { type = types.attrsOf types.path; };
      };
      supervisor.programs = mkOption { type = types.attrsOf (types.attrsOf types.anything); };
      steamHeadless = {
        sunshine.apps = mkOption { type = types.listOf (types.attrsOf types.anything); };
        webUi.tabs = mkOption { type = types.attrsOf (types.attrsOf types.anything); };
      };
    };
  };

  evalWith =
    sunlight:
    lib.evalModules {
      modules = [
        module
        steamHeadlessOptions
        {
          _module.args.pkgs = pkgs;
          steamHeadless.sunlight = {
            enable = true;
            settings.language = "fr";
            sunshineApp.extraFields.image-path = "steam.png";
          }
          // sunlight;
        }
      ];
    };
  inherit (evalWith { }) config;
  gamescope = (evalWith { gamescope.enable = true; }).config;

  rendered = pkgs.writeText "sunlight-steam-headless.json" (
    builtins.toJSON {
      inherit (config.container) environment;
      inherit (config.container.image) exposedPorts;
      inherit (config.steamHeadless.sunshine) apps;
      inherit (config.steamHeadless.webUi) tabs;
      supervisor = config.supervisor.programs.sunlight;
      relay = config.supervisor.programs.sunlight-avahi-relay;
      app = config.container.files."/templates/sunlight/sunshine-app.json".text;
    }
  );
in
pkgs.runCommand "sunlight-steam-headless-module-check" { nativeBuildInputs = [ pkgs.jq ]; } ''
  bash -n ${config.container.files."/usr/bin/start-sunlight.sh".source}
  bash -n ${config.container.initScripts."91-configure_sunlight"}
  bash -n ${config.container.files."/usr/bin/start-sunlight-avahi-relay.sh".source}
  grep -q -- '--call=org.freedesktop.Avahi=org.freedesktop.Avahi.Server.EntryGroupNew@/' ${
    config.container.files."/usr/bin/start-sunlight-avahi-relay.sh".source
  }
  grep -q -- '--sunshine-restart-cmd=/usr/bin/sunshine-restart' ${
    config.container.files."/usr/bin/start-sunlight.sh".source
  }
  grep -q -- '--language=fr' ${config.container.files."/usr/bin/start-sunlight.sh".source}
  jq -e '.apps[0].name == "Sunlight" and .apps[0]."image-path" == "steam.png"
    and .tabs.sunlight.port == 47902 and .environment.ENABLE_SUNLIGHT == "true"
    and .relay.user == "root" and .relay.autostart == false' ${rendered} >/dev/null
  # gamescope: the client's launch shell, the flag and the package
  shell=${gamescope.container.environment.STEAM_GAME_LAUNCH_SHELL}
  bash -n "$shell"
  grep -q 'steam-launch-shell "\$@"' "$shell"
  grep -q -- '--steam-gamescope=true' ${gamescope.container.files."/usr/bin/start-sunlight.sh".source}
  [ ${
    lib.boolToString (lib.any (p: lib.getName p == "gamescope") gamescope.environment.systemPackages)
  } = true ]
  [ ${lib.boolToString (!(config.container.environment ? STEAM_GAME_LAUNCH_SHELL))} = true ]
  if grep -q -- '--steam-gamescope' ${
    config.container.files."/usr/bin/start-sunlight.sh".source
  }; then exit 1; fi
  cp ${rendered} $out
''
