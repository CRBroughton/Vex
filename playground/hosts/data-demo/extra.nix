# Hand-written Nix for anything no module covers yet. The server never edits
# this file, and the isolation guarantees stop here.
{
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;
}
