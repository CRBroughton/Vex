# Hand-written Nix for what no Vex module covers. Tools never edit this file.
{
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # For the first deploy (nixos-rebuild --target-host); afterwards the
  # agent deploys from git.
  services.openssh.enable = true;

  age.secrets = {
    cache-key.file = ../../secrets/cache-key.age;
    tailscale-key.file = ../../secrets/tailscale-key.age;
  };
}
