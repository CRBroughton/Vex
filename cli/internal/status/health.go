package status

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Health is how the machine is doing: disks, memory, load, and what a
// reboot would change.
type Health struct {
	Disks       []Disk  `json:"disks"`
	Generations int     `json:"generations"` // system generations kept
	MemTotal    int64   `json:"memTotal"`    // bytes
	MemUsed     int64   `json:"memUsed"`     // total minus available
	SwapTotal   int64   `json:"swapTotal"`
	SwapUsed    int64   `json:"swapUsed"`
	Load1       float64 `json:"load1"`
	CPUs        int     `json:"cpus"`
	// Kernel is the current system's kernel version, Booted the running
	// one's: they differ until a reboot.
	Kernel string `json:"kernel,omitempty"`
	Booted string `json:"booted,omitempty"`
}

// Disk is one mounted filesystem.
type Disk struct {
	Mount string `json:"mount"`
	Size  int64  `json:"size"`
	Used  int64  `json:"used"`
}

// Percent is how full the disk is.
func (d Disk) Percent() int {
	if d.Size == 0 {
		return 0
	}
	return int(d.Used * 100 / d.Size)
}

// Unit is one loaded systemd service, for restarting from the dashboard.
type Unit struct {
	Name   string `json:"name"`
	Active string `json:"active"` // active, failed, inactive, activating
}

// realFS are the filesystems worth watching; the rest are virtual.
var realFS = map[string]bool{"ext4": true, "ext3": true, "xfs": true, "btrfs": true, "vfat": true,
	"zfs": true, "f2fs": true, "bcachefs": true, "apfs": true}

// ParseMounts picks the real filesystems from /proc/mounts, one mount
// point per device (the first).
func ParseMounts(out []byte) []string {
	var mounts []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 || !realFS[f[2]] || seen[f[0]] || strings.HasPrefix(f[1], "/nix/store") {
			continue
		}
		seen[f[0]] = true
		mounts = append(mounts, strings.ReplaceAll(f[1], `\040`, " "))
	}
	return mounts
}

// ParseMeminfo reads /proc/meminfo: total, used (total minus available),
// swap total and used, in bytes.
func ParseMeminfo(out []byte) (total, used, swapTotal, swapUsed int64) {
	kb := map[string]int64{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			kb[strings.TrimSuffix(f[0], ":")] = n * 1024
		}
	}
	return kb["MemTotal"], kb["MemTotal"] - kb["MemAvailable"], kb["SwapTotal"], kb["SwapTotal"] - kb["SwapFree"]
}

var kernelVersion = regexp.MustCompile(`-linux-([0-9][^/]*)`)

// KernelVersion is the version in a kernel's store path:
// /nix/store/…-linux-6.12.9/bzImage is 6.12.9.
func KernelVersion(path string) string {
	if m := kernelVersion.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	return ""
}

// ParseUnits reads `systemctl list-units --type=service --all --plain
// --no-legend`: loaded services and whether they run.
func ParseUnits(out []byte) []Unit {
	units := []Unit{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// UNIT LOAD ACTIVE SUB DESCRIPTION
		if len(f) >= 3 && f[1] == "loaded" && strings.HasSuffix(f[0], ".service") {
			units = append(units, Unit{Name: f[0], Active: f[2]})
		}
	}
	return units
}

// CollectHealth reads this machine's health.
func CollectHealth() *Health {
	h := &Health{CPUs: runtime.NumCPU()}
	if out, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, m := range ParseMounts(out) {
			var st syscall.Statfs_t
			if syscall.Statfs(m, &st) == nil {
				size := int64(st.Blocks) * int64(st.Bsize)
				h.Disks = append(h.Disks, Disk{Mount: m, Size: size, Used: size - int64(st.Bfree)*int64(st.Bsize)})
			}
		}
	}
	if out, err := os.ReadFile("/proc/meminfo"); err == nil {
		h.MemTotal, h.MemUsed, h.SwapTotal, h.SwapUsed = ParseMeminfo(out)
	}
	if out, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(out)); len(f) > 0 {
			h.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	for _, p := range SystemProfiles() {
		gens, _ := filepath.Glob(p + "-*-link")
		h.Generations = max(h.Generations, len(gens))
	}
	cur, _ := filepath.EvalSymlinks("/run/current-system/kernel")
	booted, _ := filepath.EvalSymlinks("/run/booted-system/kernel")
	h.Kernel, h.Booted = KernelVersion(cur), KernelVersion(booted)
	return h
}

// NeedsReboot reports whether the running kernel, its modules or initrd
// differ from the current system's.
func NeedsReboot() bool {
	for _, p := range []string{"kernel", "kernel-modules", "initrd"} {
		cur, err1 := filepath.EvalSymlinks("/run/current-system/" + p)
		booted, err2 := filepath.EvalSymlinks("/run/booted-system/" + p)
		if err1 == nil && err2 == nil && cur != booted {
			return true
		}
	}
	return false
}

// SystemProfiles are the machine's system profiles: the installed one
// and those of tools that deploy, such as comin's system-profiles/comin.
var SystemProfiles = func() []string {
	out := []string{"/nix/var/nix/profiles/system"}
	others, _ := filepath.Glob("/nix/var/nix/profiles/system-profiles/*")
	for _, p := range others {
		if !strings.HasSuffix(p, "-link") {
			out = append(out, p)
		}
	}
	return out
}
