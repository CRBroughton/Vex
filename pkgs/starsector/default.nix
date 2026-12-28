# Starsector from nixpkgs, brought up to 0.98.5a where nixpkgs is older, and
# given more memory than its start script allows, which can't be edited in the
# Nix store.
{
  lib,
  fetchzip,
  starsector,
  memory ? 2,
}:

let
  version = "0.98.5a-RC10";
in
starsector.overrideAttrs (
  old:
  lib.optionalAttrs (lib.versionOlder old.version version) {
    inherit version;
    src = fetchzip {
      url = "https://f005.backblazeb2.com/file/fractalsoftworks/release/starsector_linux-${version}.zip";
      hash = "sha256-7s20fYGcgBFtH8uaNxyvZYtkt9Dz66brcpbkI/nnrqw=";
    };
  }
  // lib.optionalAttrs (memory != 2) {
    postPatch = old.postPatch + ''
      substituteInPlace starsector.sh \
        --replace-fail "-Xms2048m" "-Xms${toString memory}g" \
        --replace-fail "-Xmx2048m" "-Xmx${toString memory}g"
    '';
  }
)
