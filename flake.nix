{
  description = "Sunlight, the Moonshine companion that runs next to Sunshine";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = self.shortRev or self.dirtyShortRev or "dev";
    in
    {
      packages = forAllSystems (pkgs: rec {
        sunlight = pkgs.callPackage ./nix/package.nix { inherit version; };
        default = sunlight;
      });

      overlays.default = final: _prev: {
        sunlight = final.callPackage ./nix/package.nix { inherit version; };
      };

      nixosModules = rec {
        sunlight = import ./nix/module.nix { inherit self; };
        default = sunlight;
        # For the Nix edition of steam-headless (`steamHeadless.sunlight`)
        steam-headless = import ./nix/steam-headless/module.nix { inherit self; };
      };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.gnumake
          ];
          env.CGO_ENABLED = "0";
        };
      });

      # `nix flake check`: the package, the module evaluated next to
      # services.sunshine (unit and Sunshine app rendered, nothing booted),
      # and the steam-headless module against the options it uses.
      checks = forAllSystems (
        pkgs:
        {
          package = self.packages.${pkgs.stdenv.hostPlatform.system}.sunlight;
        }
        // nixpkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          module =
            let
              inherit (pkgs.stdenv.hostPlatform) system;
              os = nixpkgs.lib.nixosSystem {
                inherit system;
                modules = [
                  self.nixosModules.default
                  {
                    boot.loader.grub.enable = false;
                    fileSystems."/".device = "nodev";
                    system.stateVersion = "26.11";
                    services.sunshine.enable = true;
                    services.sunlight.enable = true;
                  }
                ];
              };
              apps = builtins.toJSON os.config.services.sunshine.applications.apps;
            in
            pkgs.writeText "sunlight-module-check" (
              os.config.systemd.user.units."sunlight.service".text + "\n" + apps
            );
          steam-headless-module = import ./nix/steam-headless/check.nix {
            inherit pkgs;
            module = self.nixosModules.steam-headless;
          };
        }
      );

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
