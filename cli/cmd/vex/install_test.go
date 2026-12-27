package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/fleet"
)

// fakeInstall plays the NixOS installer: git runs for real.
type fakeInstall struct {
	t      *testing.T
	probe  string
	ran    []string
	shadow string // what chpasswd was given
	fail   string // a command that fails

	failWith string // its error
}

const laptopProbe = "boot=uefi\narch=x86_64\ncpus=8\nmemory=16\ndisk=/dev/nvme0n1 512110190592\ndisk=/dev/sdb 64000000000\nbattery=yes\nnixos=yes\nos=NixOS 26.11\niface=wlan0\ninstaller=yes\nbootdisk=/dev/sdb\n"

func (f *fakeInstall) Run(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	if f.fail != "" && strings.HasPrefix(cmd, f.fail) {
		return nil, errors.New("failed")
	}
	switch {
	case cmd == "bash -s":
		return []byte(f.probe), nil
	case name == "git", name == "cp":
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			f.t.Fatalf("%s: %v\n%s", cmd, err, out)
		}
		return out, nil
	case name == "nixos-generate-config":
		return []byte("{ }\n"), nil
	case strings.HasSuffix(cmd, "-c chpasswd"):
		f.shadow = string(stdin)
		return nil, nil
	case name == "loadkeys", name == "nixos-enter", name == "fallocate", name == "chmod", name == "mkswap", name == "swapon", name == "swapoff", name == "rm":
		return nil, nil
	}
	return nil, errors.New("unexpected: " + cmd)
}

func (f *fakeInstall) Stream(name string, args ...string) error {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	if f.fail != "" && strings.HasPrefix(cmd, f.fail) {
		return errors.New("failed" + f.failWith)
	}
	return nil
}

func (f *fakeInstall) did(part string) bool {
	return strings.Contains(strings.Join(f.ran, "\n"), part)
}

func testInstaller(t *testing.T, f *fakeInstall, flags map[string]string) *installer {
	t.Helper()
	t.Setenv("VEX_MODULES", filepath.Join(repoRoot, "modules"))
	t.Setenv("VEX_SCHEMA", filepath.Join(repoRoot, "schema"))
	mnt, wifi := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(mnt, "home/ada"), 0o755)
	os.WriteFile(filepath.Join(wifi, "Home.nmconnection"), []byte("psk=secret\n"), 0o600)
	all := map[string]string{"name": "laptop", "user": "ada", "keyboard": "gb", "timezone": "Europe/London",
		"desktop": "plasma", "disk": "/dev/nvme0n1", "wipe": "laptop"}
	for k, v := range flags {
		all[k] = v
	}
	return &installer{run: f, ask: newAsker(strings.NewReader(""), io.Discard, all), out: io.Discard, ui: newUI(io.Discard),
		flag: all, mnt: mnt, wifiDir: wifi, zones: "/nonexistent", vexFlake: "github:CRBroughton/vex",
		readPassword: func() (string, error) { return "hunter2", nil }}
}

func TestInstall(t *testing.T) {
	f := &fakeInstall{t: t, probe: laptopProbe}
	i := testInstaller(t, f, nil)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(i.mnt, "home/ada/vex")
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(repo, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for rel, want := range map[string][]string{
		"hosts/laptop/vex.json":  {`"environment": "plasma"`, `"laptop": {}`, `"browser": {}`, `"printing": {}`, `"ada"`},
		"hosts/laptop/disk.nix":  {`"/dev/nvme0n1"`, "ESP"},
		"hosts/laptop/extra.nix": {`"Europe/London"`, `layout = "gb"`, "systemd-boot"},
		"users/ada/common.nix":   {"users.users.ada", "wheel"},
		"flake.nix":              {"github:CRBroughton/vex"},
	} {
		for _, w := range want {
			if !strings.Contains(read(rel), w) {
				t.Errorf("%s lacks %q:\n%s", rel, w, read(rel))
			}
		}
	}
	if f.shadow != "ada:hunter2\n" {
		t.Errorf("chpasswd got %q", f.shadow)
	}
	// The password is in no file and no command line.
	if f.did("hunter2") {
		t.Error("the password is on a command line")
	}
	if exec.Command("grep", "-r", "hunter2", repo).Run() == nil {
		t.Error("the password is in the repo")
	}
	// Swap is on for the install only, and off before the disk is formatted.
	order := strings.Join(f.ran, "\n")
	last := -1
	for _, c := range []string{"swapoff", "/format \n", "fallocate -l 8G", "\nswapon", "nixos-install"} {
		at := strings.Index(order[last+1:], c)
		if at < 0 {
			t.Fatalf("%q missing or out of order:\n%s", c, order)
		}
		last += 1 + at
	}
	if !strings.Contains(order[last:], "swapoff") || !strings.Contains(order[last:], "rm -f") {
		t.Errorf("swap left behind:\n%s", order)
	}
	if !f.did("loadkeys uk") {
		t.Error("the keyboard was not set before the password")
	}
	st, err := os.Stat(filepath.Join(i.mnt, "etc/NetworkManager/system-connections/Home.nmconnection"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("Wi-Fi: %v %v", st, err)
	}
	if out, _ := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); len(out) != 0 {
		t.Errorf("uncommitted: %s", out)
	}
}

func TestInstallRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		probe string
		flags map[string]string
		fail  string
		want  string
	}{
		"not the installer":     {probe: strings.Replace(laptopProbe, "installer=yes\n", "", 1), want: "not the NixOS installer"},
		"no network":            {probe: strings.Replace(laptopProbe, "iface=wlan0\n", "", 1), want: "nmtui"},
		"the installer's stick": {probe: laptopProbe, flags: map[string]string{"disk": "/dev/sdb"}, want: "not one of"},
		"wrong confirmation":    {probe: laptopProbe, flags: map[string]string{"wipe": "yes"}, want: "nothing was changed"},
		"a reserved user":       {probe: laptopProbe, flags: map[string]string{"user": "root"}, want: "taken by the system"},
		"a bad zone":            {probe: laptopProbe, flags: map[string]string{"timezone": "../etc"}, want: "not a time zone"},
		"an unknown module":     {probe: laptopProbe, flags: map[string]string{"modules": "gamign"}, want: "unknown module"},
		"a module with needs":   {probe: laptopProbe, flags: map[string]string{"modules": "calendar"}, want: "usersFile"},
		"a fleet module":        {probe: laptopProbe, flags: map[string]string{"modules": "server"}, want: "outside a fleet"},
		"a config that fails":   {probe: laptopProbe, fail: "nix eval", want: "nothing was erased"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeInstall{t: t, probe: c.probe, fail: c.fail}
			err := testInstaller(t, f, c.flags).install()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
			if f.did("/format \n") || strings.HasSuffix(strings.Join(f.ran, "\n"), "/format ") || f.did("nixos-install") {
				t.Fatalf("the disk was touched:\n%s", strings.Join(f.ran, "\n"))
			}
		})
	}
}

func TestInstallPinsItsOwnVersion(t *testing.T) {
	f := &fakeInstall{t: t, probe: laptopProbe}
	i := testInstaller(t, f, nil)
	i.vexRev = "abc123"
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	if ran := strings.Join(f.ran, "\n"); !strings.Contains(ran, "--override-input vex "+i.vexFlake+"/abc123") {
		t.Errorf("not pinned:\n%s", ran)
	}
}

func TestInstallOutOfMemory(t *testing.T) {
	f := &fakeInstall{t: t, probe: laptopProbe, fail: "nixos-install", failWith: "exit status 137"}
	err := testInstaller(t, f, nil).install()
	if err == nil || !strings.Contains(err.Error(), "ran out of memory") {
		t.Fatalf("got %v", err)
	}
	if last := f.ran[len(f.ran)-1]; !strings.HasPrefix(last, "rm -f") {
		t.Errorf("swap left on after a failure: %s", last)
	}
}

func TestInstallModules(t *testing.T) {
	for flag, want := range map[string]string{"gaming, neovim": "desktop laptop gaming neovim", "none": "desktop laptop"} {
		i := testInstaller(t, &fakeInstall{t: t, probe: laptopProbe}, map[string]string{"modules": flag})
		if err := i.install(); err != nil {
			t.Fatal(err)
		}
		f, err := fleet.Load(filepath.Join(i.mnt, "home/ada/vex"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(fleet.ModulesOn(f.Hosts["laptop"]), " "); got != want {
			t.Errorf("--modules=%s: %s, want %s", flag, got, want)
		}
	}
	// Every module offered exists and passes the checks.
	var all []string
	for _, e := range extras {
		all = append(all, e.value)
	}
	if err := testInstaller(t, &fakeInstall{t: t, probe: laptopProbe}, map[string]string{"modules": strings.Join(all, ",")}).install(); err != nil {
		t.Error(err)
	}
	s := testInstaller(t, &fakeInstall{t: t, probe: laptopProbe}, map[string]string{"modules": "syncthing"})
	if err := s.install(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(s.mnt, "home/ada/vex/hosts/laptop/vex.json")); !strings.Contains(string(data), `"user": "ada"`) {
		t.Errorf("syncthing has no user:\n%s", data)
	}
	// Without a desktop, nothing that needs one is offered.
	i := testInstaller(t, &fakeInstall{t: t, probe: laptopProbe}, map[string]string{"desktop": "none"})
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(i.mnt, "home/ada/vex/hosts/laptop/vex.json"))
	if strings.Contains(string(data), "browser") {
		t.Errorf("a browser without a desktop:\n%s", data)
	}
}

// What vex install writes is a repo the one-machine commands work in.
func TestSolo(t *testing.T) {
	f := &fakeInstall{t: t, probe: laptopProbe}
	i := testInstaller(t, f, nil)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	var ran []string
	vex := inLocal(t, func(name string, args ...string) (string, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "nix" && args[0] == "build" {
			return "/nix/store/abc-laptop", nil
		}
		return "", nil
	})
	t.Chdir(filepath.Join(i.mnt, "home/ada/vex"))
	ok := func(want string, args ...string) {
		t.Helper()
		if out, errs, code := vex(args...); code != 0 || !strings.Contains(out, want) {
			t.Fatalf("vex %v: %d, want %q\n%s%s", args, code, want, out, errs)
		}
	}
	bad := func(want string, args ...string) {
		t.Helper()
		if out, errs, code := vex(args...); code == 0 || !strings.Contains(errs, want) {
			t.Fatalf("vex %v: %d, want failure %q\n%s%s", args, code, want, out, errs)
		}
	}
	ok("ok: 1 host", "check")
	ok("environment=plasma", "ls")
	ok("next: vex apply", "add", "gaming")
	ok("next: vex apply", "set", "gaming.remotePlay", "true")
	ok("remotePlay=true", "ls")
	ok("remotePlay", "inspect", "gaming")
	ok("next: vex apply", "add", "neovim") // a personal module
	ok("next: vex apply", "set", "desktop.environment", "gnome")
	ok("next: vex apply", "rm", "gaming")
	bad("already on", "add", "desktop")
	bad("outside a fleet", "add", "agent")
	bad("unknown module", "add", "gamign")
	ok("switched", "apply")
	if all := strings.Join(ran, "\n"); !strings.Contains(all, `nixosConfigurations."laptop"`) || !strings.Contains(all, "switch-to-configuration switch") {
		t.Fatalf("apply ran:\n%s", all)
	}
	if out, _, _ := vex("ls", "-a"); strings.Contains(out, "\nagent") || !strings.Contains(out, "gaming") {
		t.Fatalf("ls -a: %s", out)
	}
	// Naming the machine still means the fleet command.
	ok("commit and push", "add", "laptop", "syncthing")
}

func TestInstallNeedsRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root")
	}
	var out, errb bytes.Buffer
	if code := run([]string{"install"}, strings.NewReader(""), &out, &errb); code != 1 || !strings.Contains(errb.String(), "sudo") {
		t.Fatalf("%d %s", code, errb.String())
	}
}
