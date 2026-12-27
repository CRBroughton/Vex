{
  lib,
  stdenv,
  buildGoModule,
  gitMinimal,
  makeWrapper,
}:

buildGoModule {
  pname = "vex";
  version = "0.1.0";

  # The repo root, filtered to the Go module plus schema/ (the tests check
  # fixtures against the real host and user schemas) and templates/ (vex
  # setup is tested on the real fleet template) and modules/ (the commands
  # for a machine outside a fleet are tested on the real modules).
  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ./go.mod
      (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
      ./cmd/vex/inspect.nix
      ./go.sum
      ./internal/fleet/testdata
      ./internal/status/testdata
      ../schema
      ../templates
      ../modules
    ];
  };
  modRoot = "cli";

  # Update after changing go.mod: set lib.fakeHash, build, copy the hash Nix reports.
  vendorHash = "sha256-cnnxVNnokjiJke8wj7cm9kfn4I3CEyIlDeWSKF8lzqU=";

  subPackages = [ "cmd/vex" ];

  # The publish tests drive real git repos.
  nativeCheckInputs = [ gitMinimal ];

  # Not on aarch64-linux: a fleet server builds its Raspberry Pis under
  # QEMU, where the tests take most of the build (twenty minutes and more).
  # The code is the same Go; the tests run on every x86_64 and macOS build.
  doCheck = !(stdenv.hostPlatform.isLinux && stdenv.hostPlatform.isAarch64);

  # vex reads and writes the fleet repo with git, also over ssh vex@server,
  # where the session has a bare PATH. Suffixed: the user's own git wins.
  nativeBuildInputs = [ makeWrapper ];
  postInstall = ''
    wrapProgram $out/bin/vex --suffix PATH : ${lib.makeBinPath [ gitMinimal ]}
  '';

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
