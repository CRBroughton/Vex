# OpenLoco 26.12, as nixpkgs builds it. Older ones are 32-bit: on GNOME, which
# has them draw their own title bar, they load the desktop's 64-bit image
# loaders and crash. modules/openloco uses it where nixpkgs has an older one;
# delete it once no supported nixpkgs does.
{
  lib,
  stdenv,
  fetchurl,
  fetchFromGitHub,
  cmake,
  fmt_11,
  libpng,
  libx11,
  libzip,
  openal,
  pkg-config,
  sdl3,
  versionCheckHook,
  yaml-cpp,
}:

let
  commit = "9850301";
  sfl = fetchFromGitHub {
    owner = "slavenf";
    repo = "sfl-library";
    tag = "2.2.0";
    hash = "sha256-U1InclhSF3pte2AhKUVYBYOXZagksDMkUWgFn5ZB/tk=";
  };
  objects = fetchurl {
    url = "https://github.com/OpenLoco/OpenGraphics/releases/download/v0.1.13/objects.zip";
    hash = "sha256-WvPb9mDtDiC59CWkb7vWGKUqSP6W+jpN/qH98TiVCwo=";
  };
in
stdenv.mkDerivation (finalAttrs: {
  pname = "openloco";
  version = "26.12";

  __structuredAttrs = true;
  strictDeps = true;

  src = fetchFromGitHub {
    owner = "OpenLoco";
    repo = "OpenLoco";
    tag = "v${finalAttrs.version}";
    hash = "sha256-efC2r79NFAwSnw7IRB2KsPBY99Yc07vs5mP5LIddsfY=";
  };

  # Its build asks git for the version, and downloads sfl and the objects.
  postPatch = ''
    substituteInPlace src/Version/include/OpenLoco/Version.hpp \
      --replace-fail '#define OPENLOCO_NAME "OpenLoco"' '#define OPENLOCO_NAME "OpenLoco"
    #define OPENLOCO_VERSION_TAG "${finalAttrs.version}"
    #define OPENLOCO_BRANCH "master"
    #define OPENLOCO_COMMIT_SHA1_SHORT "${commit}"'

    substituteInPlace thirdparty/CMakeLists.txt \
      --replace-fail 'GIT_REPOSITORY      https://github.com/slavenf/sfl-library' \
                     'SOURCE_DIR ${sfl}' \
      --replace-fail 'GIT_TAG             ${sfl.tag}' ""

    substituteInPlace CMakeLists.txt \
      --replace-fail '${objects.url}' '${objects}'
  '';

  nativeBuildInputs = [
    cmake
    pkg-config
  ];

  buildInputs = [
    fmt_11
    libpng
    libx11
    libzip
    openal
    sdl3
    yaml-cpp
  ];

  cmakeFlags = [ (lib.cmakeBool "OPENLOCO_BUILD_TESTS" false) ];

  env.NIX_CFLAGS_COMPILE = "-Wno-error=null-dereference";

  doInstallCheck = true;
  nativeInstallCheckInputs = [ versionCheckHook ];

  meta = {
    description = "Open source re-implementation of Chris Sawyer's Locomotion";
    homepage = "https://openloco.io/";
    license = lib.licenses.mit;
    platforms = lib.platforms.linux;
    mainProgram = "OpenLoco";
  };
})
