{ lib, ... }:
{
  # A default: servers with static networking (extra.nix) turn it off, or
  # NetworkManager-wait-online fails every switch.
  networking.networkmanager.enable = lib.mkDefault true;

  hardware.enableRedistributableFirmware = true;
}
