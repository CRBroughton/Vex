#!/usr/bin/env bash
# Runs ON the target machine (`just probe` pipes it over SSH). Read-only:
# prints what the machine's disk.nix and extra.nix need.
set -euo pipefail

if [ -d /sys/firmware/efi ]; then
  echo "boot: UEFI (ESP partition in disk.nix, systemd-boot in extra.nix)"
else
  echo "boot: BIOS (EF02 partition in disk.nix, GRUB in extra.nix)"
fi

echo "disks:"
lsblk -dn -o NAME,SIZE,TYPE | awk '$3 == "disk" { print "  /dev/" $1 "  " $2 }'

route=$(ip -4 route show default | head -1)
dev=$(awk '{ print $5 }' <<<"$route")
gw=$(awk '{ print $3 }' <<<"$route")
addr=$(ip -4 -o addr show "$dev" scope global | awk '{ print $4; exit }')
echo "default route: $dev via $gw ($addr)"

if grep -q dhcp <<<"$route"; then
  echo "network: DHCP; nothing to add"
  exit 0
fi

echo "network: static; add to extra.nix:"
cat <<NIX
  networking = {
    networkmanager.enable = false; # static config; NetworkManager would never report "online"
    usePredictableInterfaceNames = false; # the first NIC is eth0
    useDHCP = false;
    interfaces.eth0.ipv4.addresses = [
      {
        address = "${addr%/*}";
        prefixLength = ${addr#*/};
      }
    ];
    defaultGateway = "$gw";
    nameservers = [
      "1.1.1.1"
      "8.8.8.8"
    ];
  };
NIX
