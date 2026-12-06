{
  imports = [ ./hardware.nix ];

  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  networking.hostName = "server";

  vex.server = {
    enable = true;
    # Placeholder path; on a real server, point this at an agenix secret.
    cache.signKeyFile = "/var/lib/vex/cache-key";
  };
}
