{
  lib,
  buildGoModule,
  git,
}:

buildGoModule {
  pname = "vex";
  version = "0.1.0";

  # The repo root, filtered to the Go module plus schema/ (the tests check
  # fixtures against the real host and user schemas).
  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ./go.mod
      (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
      (lib.fileset.maybeMissing ./go.sum)
      ./internal/fleet/testdata
      ../schema
    ];
  };
  modRoot = "cli";

  # Standard library only, for now.
  vendorHash = null;

  subPackages = [ "cmd/vex" ];

  # The publish tests drive real git repos.
  nativeCheckInputs = [ git ];

  # Templates, module manifests and schemas are copied into the store and
  # their paths baked in, so vex works fully offline: no network fetch, no
  # flake registry resolution at runtime.
  ldflags = [
    "-s"
    "-w"
    "-X main.templatesDir=${../templates}"
    "-X main.modulesDir=${../modules}"
    "-X main.schemaDir=${../schema}"
  ];

  meta = {
    description = "Vex CLI";
    mainProgram = "vex";
    license = lib.licenses.mit;
  };
}
