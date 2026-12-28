# DAOParagonEngine, an engine for Dragon Age: Origins, as its authors build
# it. From source it compiles PhysX, FFmpeg and its own copy of Bevy, which
# takes more memory and time than a machine that only plays games should need.
{
  lib,
  stdenv,
  fetchurl,
  alsa-lib,
  autoPatchelfHook,
  libx11,
  libxcb,
  libxcursor,
  libxi,
  libxkbcommon,
  libxrandr,
  makeWrapper,
  udev,
  vulkan-loader,
  wayland,
}:

stdenv.mkDerivation (finalAttrs: {
  pname = "paragon";
  version = "0.2.0";

  src = fetchurl {
    url = "https://github.com/Whocares66-Dev/DAOParagonEngine/releases/download/v${finalAttrs.version}/DAOParagon-${finalAttrs.version}-linux-x64.tar.gz";
    hash = "sha256-u5zvlqNRmJfBMWGd2dpR7g/ZRVr0O/O2FQaidaRO+sY=";
  };

  strictDeps = true;

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  buildInputs = [
    alsa-lib
    (lib.getLib stdenv.cc.cc)
    udev
  ];

  # Loaded when it starts, for whichever of X11 and Wayland there is.
  runtimeDependencies = [
    libx11
    libxcb
    libxcursor
    libxi
    libxkbcommon
    libxrandr
    vulkan-loader
    wayland
  ];

  dontConfigure = true;
  dontBuild = true;

  # It looks for its mods next to itself.
  installPhase = ''
    runHook preInstall
    mkdir -p $out/libexec/paragon $out/share/licenses
    cp -r paragon paragon-launcher mods $out/libexec/paragon/
    cp -r Licenses $out/share/licenses/paragon
    for name in paragon paragon-launcher; do
      makeWrapper $out/libexec/paragon/$name $out/bin/$name
    done
    runHook postInstall
  '';

  meta = {
    description = "Engine for Dragon Age: Origins (needs the game's files)";
    homepage = "https://github.com/Whocares66-Dev/DAOParagonEngine";
    license = lib.licenses.gpl3Only;
    sourceProvenance = [ lib.sourceTypes.binaryNativeCode ];
    platforms = [ "x86_64-linux" ];
    mainProgram = "paragon";
  };
})
