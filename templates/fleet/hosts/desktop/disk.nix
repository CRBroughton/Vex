# Disk layout `just install` partitions and formats (disko). WIPES the disk.
# Check the device on the machine first: `just probe root@<address>`.
#
# UEFI layout. For a BIOS-only machine (e.g. a DigitalOcean droplet) replace
# the ESP with `bios = { size = "1M"; type = "EF02"; };` and use GRUB in
# extra.nix instead of systemd-boot.
{
  disko.devices.disk.main = {
    type = "disk";
    device = "/dev/sda";
    content = {
      type = "gpt";
      partitions = {
        ESP = {
          size = "512M";
          type = "EF00";
          content = {
            type = "filesystem";
            format = "vfat";
            # With one CPU, udev can re-read the partition table after disko's
            # udevadm settle: the partition is gone for a moment as mkfs runs.
            preCreateHook = ''
              sleep 2
              udevadm settle --timeout 120
              for i in $(seq 30); do [ -e "$device" ] && break; sleep 1; done
            '';
            mountpoint = "/boot";
            mountOptions = [ "umask=0077" ];
          };
        };
        root = {
          size = "100%";
          content = {
            type = "filesystem";
            format = "ext4";
            # With one CPU, udev can re-read the partition table after disko's
            # udevadm settle: the partition is gone for a moment as mkfs runs.
            preCreateHook = ''
              sleep 2
              udevadm settle --timeout 120
              for i in $(seq 30); do [ -e "$device" ] && break; sleep 1; done
            '';
            mountpoint = "/";
          };
        };
      };
    };
  };
}
