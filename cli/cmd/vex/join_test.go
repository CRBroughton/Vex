package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// fakeJoin plays the fleet server, the target machine, git and the
// installer for vex join.
type fakeJoin struct {
	t           *testing.T
	admin       onboard.SSHKey
	probe       string
	asked       hub.MachineRequest
	hardware    string
	ran         []string
	whoami      string
	refuse      string   // an error the server gives for machine new
	cache       bool     // the server offers its store over SSH
	cacheNow    bool     // ... trusting new host keys at once
	progress    []string // steps sent to the hub
	installer   string   // the script run on the installer, and its stdin
	installerIn []byte
	local       int // server commands run here as vex serve (a join the hub runs)
	diskoFails  int // installs that fail before succeeding
	cloned      string
}

func (f *fakeJoin) Run(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	if command, ok := strings.CutPrefix(args[0], "SSH_ORIGINAL_COMMAND="); name == "env" && ok {
		if strings.Join(args[1:], " ") != "/run/vex serve --as=craig" {
			f.t.Errorf("not vex serve as craig: %s", cmd)
		}
		f.local++
		return f.Run(stdin, "ssh", "vex@server", command)
	}
	switch {
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server whoami"):
		return []byte(f.whoami), nil
	case name == "ssh" && strings.HasSuffix(cmd, "root@10.0.0.9 bash -s"):
		if string(stdin) != onboard.ProbeScript {
			f.t.Error("the probe script was not sent")
		}
		return []byte(f.probe), nil
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server machine new"):
		if err := json.Unmarshal(stdin, &f.asked); err != nil {
			f.t.Fatal(err)
		}
		if f.refuse != "" {
			return json.Marshal(hub.MachineResponse{Error: f.refuse, UserError: true})
		}
		key, _ := onboard.NewSSHKey("root@" + f.asked.Name)
		enc, _ := onboard.Encrypt(key.Private, []string{f.admin.Public})
		r := hub.MachineResponse{Rev: "abc1234def", HostKeyPub: key.Public, HostKey: enc,
			Tailscale: "a single-use key for " + f.asked.Name, Repo: "git@example.com:fleet.git"}
		if f.asked.PlainKey {
			r.HostKeyPlain = key.Private
		}
		if f.cache {
			r.Server, r.ServerKey, r.ServerAddrs = "vex-server", "ssh-ed25519 AAAASERVER", []string{"206.189.25.183"}
			r.CacheNow = f.cacheNow
		}
		return json.Marshal(r)
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server machine hardware"):
		var hr hub.HardwareRequest
		_ = json.Unmarshal(stdin, &hr)
		f.hardware = hr.Content
		return json.Marshal(hub.EditResponse{Rev: "fff0000"})
	case name == "ssh" && strings.Contains(cmd, "vex@server machine progress "):
		f.progress = append(f.progress, cmd[strings.Index(cmd, "progress ")+len("progress "):])
		return nil, nil
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server status"):
		return []byte("fleet  abc1234 add machine\n\n● vex-server  abc1234  just now  up to date\n● " + f.asked.Name + "  abc1234  just now  up to date\n"), nil
	case name == "ssh" && strings.Contains(cmd, "root@10.0.0.9 set -e"):
		f.installer, f.installerIn = args[len(args)-1], stdin
		return nil, nil
	case name == "zstd":
		img := args[len(args)-3]
		data, err := os.ReadFile(img)
		if err != nil {
			return nil, err
		}
		_ = os.Remove(img)
		return nil, os.WriteFile(args[len(args)-1], data, 0o600)
	case name == "git" && args[0] == "clone":
		f.cloned = args[len(args)-2]
		return nil, os.MkdirAll(filepath.Join(args[len(args)-1], "hosts", f.asked.Name), 0o755)
	}
	return nil, fmt.Errorf("unexpected: %s", cmd)
}

func (f *fakeJoin) Stream(name string, args ...string) error {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	if name == "nix" && args[0] == "build" {
		// An SD card image, where nixpkgs' sdImage puts it.
		for i, a := range args {
			if a == "--out-link" {
				_ = os.MkdirAll(filepath.Join(args[i+1], "sd-image"), 0o755)
				return os.WriteFile(filepath.Join(args[i+1], "sd-image", "nixos-sd.img"), []byte("image"), 0o444)
			}
		}
	}
	if !strings.Contains(cmd, "nixos-anywhere") {
		return errors.New("unexpected: " + cmd)
	}
	if strings.Contains(cmd, "disko") && f.diskoFails > 0 {
		f.diskoFails--
		return errors.New("exit status 1")
	}
	for i, a := range args {
		if a == "--extra-files" {
			key, err := os.ReadFile(filepath.Join(args[i+1], "etc/ssh/ssh_host_ed25519_key"))
			if err != nil || !strings.Contains(string(key), "OPENSSH PRIVATE KEY") {
				f.t.Errorf("no host key in --extra-files: %v", err)
			}
		}
		if a == "nixos-generate-config" {
			_ = os.WriteFile(args[i+1], []byte("{ hardware }"), 0o644)
		}
	}
	return nil
}

func newFakeJoin(t *testing.T) (*fakeJoin, string) {
	t.Setenv("HOME", t.TempDir())
	_ = os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".ssh"), 0o700)
	admin, _ := onboard.NewSSHKey("me")
	idFile := filepath.Join(t.TempDir(), "id_ed25519")
	_ = os.WriteFile(idFile, admin.Private, 0o600)
	return &fakeJoin{t: t, admin: admin, whoami: "craig; may change everything (admin)\n",
		probe: "boot=uefi\narch=x86_64\ncpus=8\nmemory=16\ndisk=/dev/nvme0n1 512110190592\nparts=/dev/nvme0n1 2\nbattery=yes\nos=Ubuntu 24.04\n"}, idFile
}

func joinWith(f *fakeJoin, id, answers string, flags map[string]string, opts ...func(*joiner)) (string, error) {
	var out strings.Builder
	if flags == nil {
		flags = map[string]string{}
	}
	j := joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader(answers)), out: &out, tty: answers != ""},
		out: &out, server: "vex@server", target: "root@10.0.0.9", identity: id, flags: flags, wait: time.Second}
	for _, o := range opts {
		o(&j)
	}
	err := j.join()
	return out.String(), err
}

func TestJoinAsks(t *testing.T) {
	f, id := newFakeJoin(t)
	// name, user, kind (default laptop: it has a battery), disk (only one), wipe confirmation
	out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f.asked.Name != "laptop" || strings.Join(f.asked.Users, ",") != "craig" || f.asked.Disk != "/dev/nvme0n1" ||
		string(f.asked.Modules) != `{"desktop":{},"laptop":{}}` || !f.asked.Probe.Battery {
		t.Fatalf("asked the server for %+v", f.asked)
	}
	if f.hardware != "{ hardware }" {
		t.Fatalf("hardware.nix sent: %q", f.hardware)
	}
	for _, want := range []string{"Ubuntu 24.04", "512 GB", "This erases /dev/nvme0n1", "512 GB on 10.0.0.9, replaced with NixOS as laptop", "Type laptop to continue", "Added to fleet  abc1234", "Reporting, up to date", "laptop joined"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	known, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh/known_hosts"))
	if !strings.HasPrefix(string(known), "10.0.0.9 ssh-ed25519 ") {
		t.Fatalf("known_hosts: %q", known)
	}
}

func TestJoinWithFlagsNoTerminal(t *testing.T) {
	f, id := newFakeJoin(t)
	out, err := joinWith(f, id, "", map[string]string{"name": "box", "user": "none", "kind": "server", "disk": "/dev/nvme0n1", "wipe": "box"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.asked.Users) != 0 || string(f.asked.Modules) != `{}` {
		t.Fatalf("%+v", f.asked)
	}
}

func TestJoinStops(t *testing.T) {
	cases := []struct {
		name, answers string
		flags         map[string]string
		setup         func(f *fakeJoin)
		want          string
	}{
		{"not admin", "", nil, func(f *fakeJoin) { f.whoami = "sam; may change hosts client\n" }, "needs an admin"},
		{"no name flag", "", nil, nil, "--name is needed"},
		{"bad name", "Laptop!\n", nil, nil, "lowercase letters"},
		{"wipe not confirmed", "laptop\ncraig\n\n\nno\n", nil, nil, "stopped; nothing was changed"},
		{"keep needs nixos", "laptop\ncraig\n\n\n", map[string]string{"keep": ""}, nil, "already runs NixOS"},
		{"server refuses", "laptop\ncraig\n\n\nlaptop\n", nil, func(f *fakeJoin) { f.refuse = "hosts/laptop already exists" }, "hosts/laptop already exists"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, id := newFakeJoin(t)
			if c.setup != nil {
				c.setup(f)
			}
			_, err := joinWith(f, id, c.answers, c.flags)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			for _, r := range f.ran {
				if strings.Contains(r, "nixos-anywhere") {
					t.Fatal("installed anyway")
				}
			}
		})
	}
}

// With the server's store on offer, the installer boots first, gets the new
// host key and the server as a substituter, then installs.
func TestJoinInstallsFromTheCache(t *testing.T) {
	f, id := newFakeJoin(t)
	f.cache = true
	out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var phases []string
	for _, r := range f.ran {
		if strings.Contains(r, "nixos-anywhere") {
			i := strings.Index(r, "--phases ")
			if i < 0 {
				t.Fatalf("an install without phases: %s", r)
			}
			phases = append(phases, strings.Fields(r[i:])[1])
		}
	}
	if strings.Join(phases, " ") != "kexec disko,install,reboot" {
		t.Fatalf("phases: %v", phases)
	}
	if !strings.Contains(string(f.installerIn), "OPENSSH PRIVATE KEY") {
		t.Fatal("the installer did not get the host key")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("ssh-ed25519 AAAASERVER"))
	want := "extra-substituters = ssh-ng://nix-ssh@206.189.25.183?ssh-key=/root/vex-install-key&base64-ssh-public-host-key=" + b64 + "&trusted=true"
	if !strings.Contains(f.installer, "Host %s\\n  BatchMode yes") || !strings.Contains(f.installer, " 206.189.25.183 >> ~/.ssh/config") {
		t.Fatalf("no BatchMode for the server: %s", f.installer)
	}
	if !strings.Contains(f.installer, "NIX_CONFIG='min-free = 0'") {
		t.Fatalf("the installer may garbage-collect: %s", f.installer)
	}
	if !strings.Contains(f.installer, want) {
		t.Fatalf("installer script:\n%s\nwant %s", f.installer, want)
	}
	if !strings.Contains(out, "vex-server trusts it") || !strings.Contains(out, "Installer booted") || !strings.Contains(out, "NixOS installed") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestJoinCacheNowDoesNotWait(t *testing.T) {
	f, id := newFakeJoin(t)
	f.cache, f.cacheNow = true, true
	out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	statusBeforeInstall := 0
	for _, r := range f.ran {
		if strings.Contains(r, "nixos-anywhere") {
			break
		}
		if strings.HasSuffix(r, "vex@server status") {
			statusBeforeInstall++
		}
	}
	if statusBeforeInstall != 0 || strings.Contains(out, "trusts it") || !strings.Contains(out, "Installer booted") {
		t.Fatalf("waited for the server (%d status calls):\n%s", statusBeforeInstall, out)
	}
	if !strings.Contains(f.installer, "extra-substituters = ssh-ng://nix-ssh@206.189.25.183") {
		t.Fatalf("installer script: %s", f.installer)
	}
}

func TestJoinReplace(t *testing.T) {
	f, id := newFakeJoin(t)
	if _, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", map[string]string{"replace": ""}); err != nil {
		t.Fatal(err)
	}
	if !f.asked.Replace {
		t.Fatal("--replace did not reach the server")
	}
}

func TestJoinTellsTheDashboard(t *testing.T) {
	f, id := newFakeJoin(t)
	f.cache, f.cacheNow = true, true
	if out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{
		"laptop 'Boot installer'",
		"laptop 'Install NixOS from server’s cache'",
		"laptop 'Commit hardware config'",
		"laptop 'Wait for its first report'",
	}
	if strings.Join(f.progress, "|") != strings.Join(want, "|") {
		t.Fatalf("progress:\n%s", strings.Join(f.progress, "\n"))
	}
}

// The dashboard's join: the hub runs vex join on the server, as the admin
// who asked, through vex serve; the server's install key reaches the
// machine, and the host key comes back as it is.
func TestJoinRunByTheHub(t *testing.T) {
	f, _ := newFakeJoin(t)
	f.cache, f.cacheNow = true, true
	install := filepath.Join(t.TempDir(), "install-key")
	state := filepath.Join(t.TempDir(), "desk.json")
	var out strings.Builder
	u := newUI(&out)
	u.stateFile = state
	j := joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader("")), out: &out}, out: &out, ui: u,
		server: "vex@server", target: "root@10.0.0.9", identity: install, wait: time.Second,
		local: "craig", exe: "/run/vex", repoDir: "/var/lib/vex/repo",
		flags: map[string]string{"name": "desk", "user": "craig", "kind": "desktop", "disk": "/dev/nvme0n1", "wipe": "desk"}}
	err := j.join()
	u.finish(err)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if f.local == 0 || !f.asked.PlainKey || f.cloned != "/var/lib/vex/repo" {
		t.Fatalf("local %d, plain key %v, cloned %q", f.local, f.asked.PlainKey, f.cloned)
	}
	for _, r := range f.ran {
		if strings.HasPrefix(r, "ssh ") && strings.Contains(r, "root@10.0.0.9") && !strings.Contains(r, "-i "+install) {
			t.Errorf("not with the install key: %s", r)
		}
		if strings.Contains(r, "nixos-anywhere") && !strings.Contains(r, "-i "+install) {
			t.Errorf("nixos-anywhere without the install key: %s", r)
		}
		if strings.Contains(r, "ConnectTimeout=15 vex@server") {
			t.Errorf("went over SSH to the server it runs on: %s", r)
		}
	}
	b, _ := os.ReadFile(state)
	var st hub.JoinState
	if err := json.Unmarshal(b, &st); err != nil || !st.Finished || st.Error != "" {
		t.Fatalf("state: %v %s", err, b)
	}
	var titles []string
	for _, s := range st.Steps {
		titles = append(titles, s.State+" "+s.Title)
	}
	if got := strings.Join(titles, "; "); got != "done Added to fleet; done Installer booted; done NixOS installed; done Hardware config committed; done Reporting, up to date" {
		t.Fatalf("steps: %s", got)
	}
}

func TestJoinRetriesTheInstallOnce(t *testing.T) {
	f, id := newFakeJoin(t)
	f.cache, f.cacheNow = true, true
	f.diskoFails = 1
	out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil)
	if err != nil || !strings.Contains(out, "trying once more") || !strings.Contains(out, "NixOS installed") {
		t.Fatalf("%v\n%s", err, out)
	}
	f, id = newFakeJoin(t)
	f.cache, f.cacheNow = true, true
	f.diskoFails = 2
	if _, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil); err == nil || !strings.Contains(err.Error(), "install failed") {
		t.Fatalf("%v", err)
	}
}

func TestJoinBoard(t *testing.T) {
	f, id := newFakeJoin(t)
	dir := t.TempDir()
	var wrote []byte
	out, err := joinWith(f, id, "pi\ncraig\n\n", map[string]string{"board": "raspberry-pi-4", "image-dir": dir}, func(j *joiner) {
		j.target = ""
		j.writeKey = func(img string, key []byte, pub string) error {
			wrote = key
			return nil
		}
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f.asked.Probe.Board != "raspberry-pi-4" || f.asked.Probe.System() != "aarch64-linux" || f.asked.Disk != "" {
		t.Fatalf("%+v", f.asked)
	}
	for _, r := range f.ran {
		if strings.Contains(r, "root@") && strings.HasPrefix(r, "ssh") || strings.Contains(r, "nixos-anywhere") {
			t.Fatalf("reached for a machine there is not: %s", r)
		}
	}
	if !strings.Contains(string(wrote), "OPENSSH PRIVATE KEY") {
		t.Fatal("no host key went into the image")
	}
	if _, err := os.Stat(filepath.Join(dir, "pi.img.zst")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SD card image built", "Write pi's image to an SD card", "sudo dd of=/dev/sdX", "Reporting, up to date"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q:\n%s", want, out)
		}
	}
}
