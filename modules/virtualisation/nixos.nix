{ config, lib, ... }:

let
  cfg = config.vex.virtualisation;
in
{
  options.vex.virtualisation = {
    enable = lib.mkEnableOption "virtual machines: libvirt (KVM/QEMU) with virt-manager";

    users = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Who may manage virtual machines (the libvirtd group).";
    };
  };

  config = lib.mkIf cfg.enable {
    virtualisation.libvirtd.enable = true;
    # USB devices handed to a virtual machine from virt-manager's window.
    virtualisation.spiceUSBRedirection.enable = true;
    programs.virt-manager.enable = true;
    users.groups.libvirtd.members = cfg.users;
  };
}
