# Sunlight as a Nix package: a static Go binary, as `make build` makes it.
{
  lib,
  buildGoModule,
  version ? "dev",
}:
buildGoModule {
  pname = "sunlight";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../cmd
      ../internal
    ];
  };

  vendorHash = "sha256-l84sGeRK6Bmusi6npJWvHRQw59oLeELWfAbOrcPUyDk=";

  subPackages = [ "cmd/sunlight" ];
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X github.com/NicolasGuilloux/sunlight/internal/version.Version=${version}"
  ];

  meta = {
    description = "Companion service for Moonshine, next to Sunshine: lists, installs and launches games";
    homepage = "https://github.com/NicolasGuilloux/sunlight";
    mainProgram = "sunlight";
    platforms = lib.platforms.linux ++ lib.platforms.darwin;
  };
}
