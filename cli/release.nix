# What a GitHub release holds: vex as one file that needs nothing else
# installed, for each kind of Linux computer, and the script that fetches it.
{
  lib,
  vex,
  zip,
  rev,
}:

vex.overrideAttrs (old: {
  pname = "vex-release";
  nativeBuildInputs = old.nativeBuildInputs ++ [ zip ];
  env = (old.env or { }) // {
    CGO_ENABLED = 0;
  };

  buildPhase = ''
    runHook preBuild
    (cd .. && zip -qrX cli/cmd/vex/data.zip modules schema templates)
    mkdir -p release
    for arch in amd64 arm64; do
      GOOS=linux GOARCH=$arch go build -trimpath -tags standalone \
        -ldflags "-s -w -X main.vexRev=${rev}" -o release/vex-linux-$arch ./cmd/vex
    done
    runHook postBuild
  '';

  # The packaged vex runs the Go tests; this checks the file itself.
  doCheck = true;
  checkPhase = ''
    runHook preCheck
    native=release/vex-linux-$(go env GOHOSTARCH)
    env -i "$native" check ../templates/fleet
    env -i "$native" help | grep -q typescript
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall
    mkdir -p $out
    gzip -9n release/*
    cp release/*.gz $out/
    cp ${../install.sh} $out/install.sh
    (cd $out && sha256sum *.gz > SHA256SUMS)
    runHook postInstall
  '';
  postInstall = "";
  dontFixup = true;

  meta = {
    description = "Vex CLI as a single file";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
  };
})
