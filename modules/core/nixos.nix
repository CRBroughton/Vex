{ pkgs, ... }:
{
  imports = [
    ./nix.nix
    ./shell.nix
    ./networking.nix
    ./contrib.nix
    ./unfree.nix
  ];

  environment.systemPackages = with pkgs; [
    nvd
    nix-output-monitor
    nixd
    nixfmt
    nh
  ];
}
