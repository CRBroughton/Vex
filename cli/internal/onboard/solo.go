package onboard

import (
	"fmt"
	"strings"
)

// Keyboard is a layout vex install offers: its XKB name, and the console
// keymap to load in the installer, so that a password typed there is typed
// the same on the installed machine.
type Keyboard struct {
	Layout  string // XKB: gb
	Console string // kbd: uk
	Name    string
}

// Keyboards are the layouts vex install offers.
var Keyboards = []Keyboard{
	{"us", "us", "English (US)"},
	{"gb", "uk", "English (UK)"},
	{"de", "de", "German"},
	{"fr", "fr", "French"},
	{"es", "es", "Spanish"},
	{"it", "it", "Italian"},
	{"pt", "pt-latin1", "Portuguese"},
	{"br", "br-abnt2", "Portuguese (Brazil)"},
	{"dk", "dk-latin1", "Danish"},
	{"no", "no-latin1", "Norwegian"},
	{"se", "se-latin1", "Swedish"},
	{"fi", "fi", "Finnish"},
	{"pl", "pl", "Polish"},
}

// SoloNix is hosts/<name>/extra.nix for a machine that is on its own, not
// in a fleet: how it boots, its time zone and its keyboard. Unlike ExtraNix
// it lets no one in over SSH and reads no secrets.
func (m NewMachine) SoloNix(timeZone, layout string) []byte {
	var b strings.Builder
	b.WriteString("# Hand-written Nix for what no Vex module covers. Written once by vex\n# install; tools never edit it after, so it is yours to change.\n{\n")
	if m.Probe.UEFI {
		b.WriteString("  boot.loader.systemd-boot.enable = true;\n  boot.loader.efi.canTouchEfiVariables = true;\n")
	} else {
		b.WriteString("  boot.loader.grub.enable = true;\n")
	}
	fmt.Fprintf(&b, `
  # Compressed swap in memory, so that vex apply fits on a small computer.
  zramSwap.enable = true;

  time.timeZone = %q;
  services.xserver.xkb.layout = %q;
  console.useXkbConfig = true;
}
`, timeZone, layout)
	return []byte(b.String())
}

// SoloCommonNix is users/<user>/common.nix: the account. Its password is
// set by the install on the machine itself, never in this repo.
func SoloCommonNix(user string) []byte {
	return []byte(fmt.Sprintf(`# The system account. The password is not here: change it with passwd.
{ pkgs, ... }:
{
  users.users.%s = {
    isNormalUser = true;
    extraGroups = [
      "wheel"
      "networkmanager"
    ];
    shell = pkgs.fish;
  };
}
`, user))
}

// SoloFlake is the flake.nix of a machine on its own.
func SoloFlake(vexFlake string) []byte {
	return []byte(fmt.Sprintf(`{
  description = "My computer, set up with Vex";

  inputs.vex.url = %q;

  outputs =
    { self, vex, ... }:
    {
      # hosts/<name>/vex.json is the machine; vex add, vex set and vex rm edit it.
      nixosConfigurations = vex.osLib.mkFleet { inherit self; };
    };
}
`, vexFlake))
}
