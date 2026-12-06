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
            mountpoint = "/boot";
            mountOptions = [ "umask=0077" ];
          };
        };
        root = {
          size = "100%";
          content = {
            type = "filesystem";
            format = "ext4";
            mountpoint = "/";
          };
        };
      };
    };
  };
}
