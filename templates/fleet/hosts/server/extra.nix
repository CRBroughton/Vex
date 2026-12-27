# Hand-written Nix for what no Vex module covers. Tools never edit this file.
{
  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  # For installs and manual access; day to day the agent deploys from git.
  services.openssh.enable = true;
  users.users.root.openssh.authorizedKeys.keys = import ../../secrets/admins.nix;

  age.secrets = {
    cache-key.file = ../../secrets/cache-key.age;
    tailscale-key.file = ../../secrets/tailscale-key.age;
    builder-key.file = ../../secrets/builder-key.age;
  };
}
