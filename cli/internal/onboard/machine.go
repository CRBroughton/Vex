package onboard

import (
	"bufio"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// ProbeScript runs on a target (over ssh, as root) and prints what a
// machine's files need, one key=value per line. Read-only.
const ProbeScript = `set -eu
if [ -d /sys/firmware/efi ]; then echo boot=uefi; else echo boot=bios; fi
echo "arch=$(uname -m)"
echo "cpus=$(nproc)"
echo "memory=$(awk '/MemTotal/ { printf "%d", $2 / 1048576 + 0.5 }' /proc/meminfo)"
lsblk -dbn -o NAME,SIZE,TYPE,RM | awk '$3 == "disk" && $4 == 0 { print "disk=/dev/" $1 " " $2 }'
for d in $(lsblk -dn -o NAME,TYPE | awk '$2 == "disk" { print $1 }'); do
  parts=$(lsblk -n -o NAME "/dev/$d" | tail -n +2 | wc -l)
  echo "parts=/dev/$d $parts"
done
ls /sys/class/power_supply 2>/dev/null | grep -q '^BAT' && echo battery=yes || true
[ -e /etc/NIXOS ] && echo nixos=yes || true
[ -r /etc/os-release ] && echo "os=$(. /etc/os-release; echo "$PRETTY_NAME")" || true
route=$(ip -4 route show default | head -1)
if [ -n "$route" ]; then
  dev=$(echo "$route" | awk '{ print $5 }')
  echo "iface=$dev"
  echo "gateway=$(echo "$route" | awk '{ print $3 }')"
  echo "addr=$(ip -4 -o addr show "$dev" scope global | awk '{ print $4; exit }')"
  case "$route" in *dhcp*) echo dhcp=yes ;; esac
fi
`

// Disk is one non-removable disk on the target.
type Disk struct {
	Device     string // /dev/sda
	Bytes      int64
	Partitions int
}

// Size is the disk's size for people: "80 GB".
func (d Disk) Size() string {
	gb := float64(d.Bytes) / 1e9
	if gb >= 1000 {
		return fmt.Sprintf("%.1f TB", gb/1000)
	}
	if gb < 1 {
		return fmt.Sprintf("%.0f MB", gb*1000)
	}
	return fmt.Sprintf("%.0f GB", gb)
}

// Probe is what ProbeScript found.
type Probe struct {
	UEFI    bool
	Arch    string // x86_64, aarch64
	CPUs    int
	Memory  int // GB
	Disks   []Disk
	Battery bool
	NixOS   bool
	OS      string
	Iface   string
	Gateway string
	Addr    string // 10.0.0.5/24
	DHCP    bool
	// Board: a machine vex makes an SD card image for instead of
	// installing over SSH (raspberry-pi-4). Not probed: chosen.
	Board string `json:"board,omitempty"`
}

// Boards are the machines vex makes an SD card image for.
var Boards = map[string]string{"raspberry-pi-3": "3", "raspberry-pi-4": "4"}

// BoardProbe is what a board is, as a probe would say: it boots with
// U-Boot, gets its address by DHCP and has no disk to pick.
func BoardProbe(board string) (Probe, error) {
	if _, ok := Boards[board]; !ok {
		return Probe{}, fmt.Errorf("%q is not a board vex knows (raspberry-pi-3, raspberry-pi-4)", board)
	}
	return Probe{Arch: "aarch64", Board: board, DHCP: true, OS: "Raspberry Pi " + Boards[board]}, nil
}

// System is the Nix system of the target, e.g. x86_64-linux.
func (p Probe) System() string { return p.Arch + "-linux" }

// ParseProbe reads ProbeScript's output.
func ParseProbe(out string) (Probe, error) {
	var p Probe
	parts := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		switch k {
		case "boot":
			p.UEFI = v == "uefi"
		case "arch":
			p.Arch = v
		case "cpus":
			p.CPUs, _ = strconv.Atoi(v)
		case "memory":
			p.Memory, _ = strconv.Atoi(v)
		case "disk":
			dev, size, _ := strings.Cut(v, " ")
			n, _ := strconv.ParseInt(size, 10, 64)
			p.Disks = append(p.Disks, Disk{Device: dev, Bytes: n})
		case "parts":
			dev, n, _ := strings.Cut(v, " ")
			parts[dev], _ = strconv.Atoi(n)
		case "battery":
			p.Battery = true
		case "nixos":
			p.NixOS = true
		case "os":
			p.OS = v
		case "iface":
			p.Iface = v
		case "gateway":
			p.Gateway = v
		case "addr":
			p.Addr = v
		case "dhcp":
			p.DHCP = true
		}
	}
	for i := range p.Disks {
		p.Disks[i].Partitions = parts[p.Disks[i].Device]
	}
	if p.Arch == "" {
		return p, fmt.Errorf("the probe printed nothing useful:\n%s", out)
	}
	if len(p.Disks) == 0 {
		return p, fmt.Errorf("no disk found on the machine")
	}
	return p, nil
}

// NewMachine is what a new machine is made from.
type NewMachine struct {
	Name    string   // host name
	Users   []string // its user (with a users/<name>/vex.json)
	Disk    string   // device to install to, e.g. /dev/nvme0n1
	Probe   Probe
	Modules *jsonx.Object // the machine's modules, agent and tailscale included
	// TailscaleKey is the age file the tailscale module reads its auth key
	// from: the fleet's shared one, or one made for this machine alone;
	// "": the fleet does not use Tailscale.
	TailscaleKey string // e.g. "tailscale-key" or "hosts/laptop-tailscale"
	// Keep: the machine already runs NixOS and is taken over, not
	// installed. Its disks stay as they are: no disk.nix (its filesystems
	// come with its hardware config).
	Keep bool
	// ExtraSecrets are more agenix secrets the machine reads, by name
	// (secrets/<name>.age to /run/agenix/<name>): the server's cache-key
	// and builder-key.
	ExtraSecrets []string
	StateVersion string
}

var hostName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// CheckName refuses a name that is no good as a host name and directory.
func CheckName(name string) error {
	if !hostName.MatchString(name) {
		return fmt.Errorf("%q: a machine's name is lowercase letters, digits and -, starting with a letter", name)
	}
	return nil
}

// VexJSON is hosts/<name>/vex.json.
func (m NewMachine) VexJSON() []byte {
	doc := jsonx.NewObject()
	doc.Set("host", m.Name)
	doc.Set("system", m.Probe.System())
	doc.Set("stateVersion", m.StateVersion)
	users := make([]any, len(m.Users))
	for i, u := range m.Users {
		users[i] = u
	}
	doc.Set("users", users)
	mods := m.Modules
	if mods == nil {
		mods = jsonx.NewObject()
	}
	doc.Set("modules", mods)
	return jsonx.Marshal(doc)
}

// DiskNix is hosts/<name>/disk.nix: GPT with an ESP (UEFI) or a BIOS boot
// partition, and an ext4 root.
func (m NewMachine) DiskNix() []byte {
	boot := `        ESP = {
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
        };`
	if !m.Probe.UEFI {
		boot = `        bios = {
          size = "1M";
          type = "EF02";
        };`
	}
	return []byte(fmt.Sprintf(`# Disk layout the install partitions and formats (disko). Written by vex.
{
  disko.devices.disk.main = {
    type = "disk";
    device = %q;
    content = {
      type = "gpt";
      partitions = {
%s
        root = {
          size = "100%%";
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
`, m.Disk, boot))
}

// ExtraNix is hosts/<name>/extra.nix: bootloader, the network when it is
// static, root SSH for admins, and the secrets the machine reads.
func (m NewMachine) ExtraNix() []byte {
	var b strings.Builder
	b.WriteString("# Hand-written Nix for what no Vex module covers. Written once by vex;\n# tools never edit it after.\n{\n")
	switch {
	case m.Probe.Board != "":
		// Its module boots it (U-Boot, extlinux) and partitions its card.
	case m.Probe.UEFI:
		b.WriteString("  boot.loader.systemd-boot.enable = true;\n  boot.loader.efi.canTouchEfiVariables = true;\n")
	default:
		b.WriteString("  boot.loader.grub.enable = true;\n")
	}
	// A static address, as on a cloud server; never on Wi-Fi, where the
	// network changes and NetworkManager (which this turns off) runs it.
	if !m.Probe.DHCP && m.Probe.Addr != "" && !strings.HasPrefix(m.Probe.Iface, "wl") {
		addr, prefix, _ := strings.Cut(m.Probe.Addr, "/")
		fmt.Fprintf(&b, `
  # The address the machine had when it was installed (static, not DHCP).
  networking = {
    networkmanager.enable = false;
    usePredictableInterfaceNames = false;
    useDHCP = false;
    interfaces.eth0.ipv4.addresses = [
      {
        address = %q;
        prefixLength = %s;
      }
    ];
    defaultGateway = %q;
    nameservers = [
      "1.1.1.1"
      "8.8.8.8"
    ];
  };
`, addr, prefix, m.Probe.Gateway)
	}
	b.WriteString(`
  services.openssh.enable = true;
  users.users.root.openssh.authorizedKeys.keys = import ../../secrets/admins.nix;
`)
	if m.TailscaleKey != "" {
		fmt.Fprintf(&b, "\n  age.secrets.tailscale-key.file = ../../secrets/%s.age;\n", m.TailscaleKey)
	}
	for _, s := range m.ExtraSecrets {
		fmt.Fprintf(&b, "  age.secrets.%s.file = ../../secrets/%s.age;\n", s, s)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}
