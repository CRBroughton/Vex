# Proton (GE) as a plain command, for Windows games that are not on Steam:
#
#   STEAM_COMPAT_DATA_PATH=<dir> STEAM_COMPAT_CLIENT_INSTALL_PATH=<dir> \
#     vex-proton waitforexitandrun game.exe
#
# umu-launcher does the same but downloads Valve's runtime when a game first
# starts, unpinned, and fails when Valve's checksums lag behind the files.
# Here the libraries come from nixpkgs' Steam environment, as umu's own do.
{
  steam,
  proton-ge-bin,
}:

steam.buildRuntimeEnv {
  pname = "vex-proton";
  inherit (proton-ge-bin) version;
  executableName = "vex-proton";
  runScript = "${proton-ge-bin.steamcompattool}/proton";

  extraPkgs = p: [ p.python3 ];

  # What Proton loads that the environment lacks, 64- and 32-bit.
  extraLibraries = p: [
    p.SDL2
    p.alsa-lib
    p.fontconfig
    p.freetype
    p.libpulseaudio
    p.libusb1
    p.libvdpau
    p.sdl3 # controllers
    p.sqlite
    # Its video libraries want bzip2 under Debian's name for it.
    (p.runCommand "bzip2-soname" { } ''
      mkdir -p $out/lib
      ln -s ${p.lib.getLib p.bzip2}/lib/libbz2.so.1 $out/lib/libbz2.so.1.0
    '')
  ];

  # A game's launcher often quits once the game itself runs.
  dieWithParent = false;

  meta = {
    description = "Proton (GE) for Windows games that are not on Steam";
    inherit (proton-ge-bin.meta) license;
    platforms = [ "x86_64-linux" ];
    mainProgram = "vex-proton";
  };
}
