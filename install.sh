#!/bin/sh
# Installs NixOS with Vex on this computer, from the NixOS installer:
#
#   curl -fL https://crbroughton.github.io/Vex/install | sh
#
# It downloads the vex command (about 4 MB) and starts `vex install`, which
# asks its questions and erases nothing until you confirm.
set -eu

fail() {
  echo "vex: $*" >&2
  exit 1
}

# Called on the last line, so that a download cut off halfway runs nothing.
main() {
  [ "$(uname -s)" = Linux ] || fail "run this from the NixOS installer"
  case "$(uname -m)" in
    x86_64) file=vex-linux-amd64 ;;
    aarch64) file=vex-linux-arm64 ;;
    *) fail "there is no vex for this kind of computer ($(uname -m))" ;;
  esac
  url=${VEX_RELEASE_URL:-https://github.com/CRBroughton/Vex/releases/latest/download}

  dir=$(mktemp -d)
  trap 'rm -rf "$dir"' EXIT
  trap 'exit 130' INT TERM
  cd "$dir"

  echo "Downloading vex..."
  for f in "$file.gz" SHA256SUMS; do
    curl -fsSL --retry 3 -o "$f" "$url/$f" ||
      fail "the download failed. Check the internet connection (nmtui joins a Wi-Fi network), then try again"
  done
  grep " $file.gz\$" SHA256SUMS | sha256sum -c - >/dev/null ||
    fail "the download is damaged; try again"
  gunzip "$file.gz"
  chmod +x "$file"

  # With `curl | sh`, sh reads this script where the keyboard would be.
  if [ "$(id -u)" = 0 ]; then
    "./$file" install "$@" </dev/tty
  else
    # shellcheck disable=SC2024 # the terminal is ours to read
    sudo "./$file" install "$@" </dev/tty
  fi
}

main "$@"
