# Hand-written Nix for what no Vex module covers. Tools never edit this file.
{
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  services.openssh.enable = true;
  users.users.root.openssh.authorizedKeys.keys = import ../../secrets/admins.nix;

  age.secrets.tailscale-key.file = ../../secrets/tailscale-key.age;
}
