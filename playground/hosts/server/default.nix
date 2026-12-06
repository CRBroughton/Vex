{
  imports = [ ./hardware.nix ];

  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  networking.hostName = "server";

  vex = {
    server = {
      enable = true;
      # Placeholder path; on a real server, point this at an agenix secret.
      cache.signKeyFile = "/var/lib/vex/cache-key";
      builder = {
        enable = true;
        repo = "https://github.com/acmecorp/acme-fleet.git";
      };
    };

    tailscale.enable = true;

    # The server deploys itself from the fleet repo like every other machine.
    agent = {
      enable = true;
      repo = "https://github.com/acmecorp/acme-fleet.git";
    };
  };
}
