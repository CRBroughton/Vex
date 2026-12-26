# lgogdownloader 3.21, the first that can sign in since GOG changed its login
# (https://github.com/Sude-/lgogdownloader/issues/335). modules/gog uses it
# where nixpkgs has an older one; delete it once no supported nixpkgs does.
{
  lib,
  stdenv,
  fetchFromGitHub,
  boost,
  cmake,
  curl,
  html-tidy,
  jsoncpp,
  ninja,
  pkg-config,
  rhash,
  tinyxml-2,
  zlib,
}:

stdenv.mkDerivation (finalAttrs: {
  pname = "lgogdownloader";
  version = "3.21";

  src = fetchFromGitHub {
    owner = "Sude-";
    repo = "lgogdownloader";
    tag = "v${finalAttrs.version}";
    hash = "sha256-WMD32aeucuUZ9GPYvb3u6brdkqOZgM1NqCy3sS9du3I=";
  };

  strictDeps = true;

  nativeBuildInputs = [
    cmake
    ninja
    pkg-config
  ];

  buildInputs = [
    boost
    curl
    html-tidy
    jsoncpp
    rhash
    tinyxml-2
    zlib
  ];

  meta = {
    description = "Unofficial GOG.com downloader";
    homepage = "https://github.com/Sude-/lgogdownloader";
    license = lib.licenses.wtfpl;
    platforms = lib.platforms.linux;
    mainProgram = "lgogdownloader";
  };
})
