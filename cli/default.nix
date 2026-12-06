{ lib, buildGoModule }:

buildGoModule {
  pname = "vex";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
    ];
  };

  # Standard library only, for now.
  vendorHash = null;

  subPackages = [ "cmd/vex" ];

  # The templates are copied into the store and their path baked in, so
  # `vex new` works fully offline: no network fetch, no flake registry
  # resolution at runtime.
  ldflags = [
    "-s"
    "-w"
    "-X main.templatesDir=${../templates}"
  ];

  meta = {
    description = "Vex CLI";
    mainProgram = "vex";
    license = lib.licenses.mit;
  };
}
