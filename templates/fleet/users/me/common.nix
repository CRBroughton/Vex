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
    # The fleet admins (secrets/admins.nix) can log in.
    openssh.authorizedKeys.keys = import ../../secrets/admins.nix;
  };
}
