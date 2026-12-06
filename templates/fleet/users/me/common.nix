# The system account. Rename the directory (and "me" in each host's
# vex.json) to your user name.
{ pkgs, ... }:
{
  users.users.me = {
    isNormalUser = true;
    extraGroups = [
      "wheel"
      "networkmanager"
    ];
    shell = pkgs.fish;
    # Change on first login with `passwd`.
    initialPassword = "changeme";
    openssh.authorizedKeys.keys = [
      # "ssh-ed25519 AAAA... me@laptop"
    ];
  };
}
