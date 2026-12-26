package status

import (
	"testing"
)

func TestParseHealth(t *testing.T) {
	mounts := ParseMounts([]byte(`/dev/sda2 / ext4 rw,relatime 0 0
proc /proc proc rw 0 0
/dev/sda2 /nix/store ext4 ro,relatime 0 0
/dev/sda1 /boot vfat rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/sdb1 /mnt/my\040disk btrfs rw 0 0
`))
	if got := len(mounts); got != 3 || mounts[0] != "/" || mounts[1] != "/boot" || mounts[2] != "/mnt/my disk" {
		t.Fatalf("%q", mounts)
	}
	total, used, swap, swapUsed := ParseMeminfo([]byte("MemTotal:  8000 kB\nMemFree: 1000 kB\nMemAvailable:  6000 kB\nSwapTotal: 2000 kB\nSwapFree: 1500 kB\n"))
	if total != 8000*1024 || used != 2000*1024 || swap != 2000*1024 || swapUsed != 500*1024 {
		t.Fatal(total, used, swap, swapUsed)
	}
	if v := KernelVersion("/nix/store/abcd-linux-6.12.10/bzImage"); v != "6.12.10" {
		t.Fatal(v)
	}
	units := ParseUnits([]byte("sshd.service loaded active running SSH Daemon\nfoo.service not-found inactive dead foo\nsyncthing.service loaded failed failed Syncthing\n"))
	if len(units) != 2 || units[1] != (Unit{Name: "syncthing.service", Active: "failed"}) {
		t.Fatalf("%+v", units)
	}
	if (Disk{Size: 200, Used: 181}).Percent() != 90 {
		t.Fatal("percent")
	}
}

func TestActionCheck(t *testing.T) {
	for _, a := range []Action{{Kind: "reboot"}, {Kind: "deploy"}, {Kind: "restart", Unit: "syncthing.service"}, {Kind: "restart", Unit: "getty@tty1.service"}, {Kind: "gc", Keep: 5}} {
		if err := a.Check(); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
	}
	for _, a := range []Action{{Kind: "shell"}, {Kind: "restart", Unit: "x; reboot"}, {Kind: "restart", Unit: "--help.service"}, {Kind: "restart", Unit: "sshd"}, {Kind: "gc"}, {Kind: "gc", Keep: 1000}} {
		if a.Check() == nil {
			t.Errorf("%+v accepted", a)
		}
	}
}
