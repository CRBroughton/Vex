package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// fakeSetup runs git for real (into a bare "GitHub" repo) and plays gh,
// the target machine, nix and the server.
type fakeSetup struct {
	t       *testing.T
	github  string // bare repo standing in for github.com/<slug>
	ran     []string
	exists  bool // gh repo view finds the repo
	deploy  string
	created string
	hostKey string // what --here put in /etc/ssh
}

func (f *fakeSetup) Run(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	switch {
	case name == "git" && len(args) >= 3 && args[2] == "remote":
		args = append(args[:len(args)-1], f.github) // push to the stand-in
		fallthrough
	case name == "git" && args[0] == "-C":
		c := exec.Command("git", args...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@x", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=ada@x")
		out, err := c.CombinedOutput()
		if err != nil {
			f.t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out, nil
	case cmd == "git config user.name":
		return []byte("Ada Lovelace\n"), nil
	case cmd == "git config user.email":
		return []byte("ada@example.com\n"), nil
	case cmd == "gh api user --jq .login":
		return []byte("ada\n"), nil
	case strings.HasPrefix(cmd, "gh repo view"):
		if f.exists {
			return []byte("{}"), nil
		}
		return nil, errors.New("not found")
	case strings.HasPrefix(cmd, "gh repo create"):
		f.created = cmd
		return nil, nil
	case strings.HasPrefix(cmd, "gh repo deploy-key add"):
		data, _ := os.ReadFile(args[3])
		f.deploy = string(data)
		return nil, nil
	case name == "ssh" && strings.HasSuffix(cmd, "bash -s"):
		return []byte("boot=bios\narch=x86_64\ncpus=2\nmemory=4\ndisk=/dev/vda 85899345920\nos=Debian 12\niface=eth0\ngateway=203.0.113.1\naddr=203.0.113.7/20\n"), nil
	case name == "ssh" && strings.HasSuffix(cmd, "whoami"):
		return []byte("ada; may change everything (admin)\n"), nil
	// vex setup --here: this machine, through sudo.
	case cmd == "sudo sh -c bash -s":
		return []byte("boot=uefi\narch=x86_64\ncpus=8\nmemory=32\ndisk=/dev/nvme0n1 512110190592\nnixos=yes\nos=NixOS 26.05\nbattery=yes\niface=wlan0\n"), nil
	case cmd == "sudo sh -c nixos-generate-config --show-hardware-config":
		return []byte("{ laptop hardware }\n"), nil
	case strings.HasPrefix(cmd, "sudo sh -c umask 077 && cat > /etc/ssh/ssh_host_ed25519_key.new"):
		f.hostKey = string(stdin)
		return nil, nil
	}
	return nil, errors.New("unexpected: " + cmd)
}

func (f *fakeSetup) Stream(name string, args ...string) error {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	switch {
	case strings.HasPrefix(cmd, "nix flake lock git+file://"):
		dir := strings.TrimPrefix(args[2], "git+file://")
		return os.WriteFile(filepath.Join(dir, "flake.lock"), []byte("{}\n"), 0o644)
	case strings.HasPrefix(cmd, "sudo nixos-rebuild switch --flake path:"):
		return nil
	case strings.Contains(cmd, "nixos-anywhere"):
		for i, a := range args {
			if a == "nixos-generate-config" {
				return os.WriteFile(args[i+1], []byte("{ hardware }\n"), 0o644)
			}
		}
	}
	return errors.New("unexpected: " + cmd)
}

// secretsRules stands in for nix eval of the template's secrets.nix.
func secretsRules(dir string) ([]byte, error) {
	adminsNix, _ := os.ReadFile(filepath.Join(dir, "secrets/admins.nix"))
	var admins []string
	for _, l := range strings.Split(string(adminsNix), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, `"ssh-`) {
			admins = append(admins, strings.Trim(l, `",`))
		}
	}
	r := map[string][]string{}
	entries, _ := os.ReadDir(filepath.Join(dir, "hosts"))
	servers, every := admins, admins
	for _, e := range entries {
		pub, err := os.ReadFile(filepath.Join(dir, "hosts", e.Name(), "host-key.pub"))
		if err != nil {
			continue
		}
		k := strings.TrimSpace(string(pub))
		servers, every = append(servers, k), append(every, k)
		r["hosts/"+e.Name()+".age"] = admins
		r["hosts/"+e.Name()+"-tailscale.age"] = append(append([]string{}, admins...), k)
	}
	for _, f := range []string{"cache-key.age", "builder-key.age", "tailscale-oauth.age"} {
		r[f] = servers
	}
	r["tailscale-key.age"] = every
	return json.Marshal(r)
}

func TestSetup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("VEX_TEMPLATES", "../../../templates")
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	admin, _ := onboard.NewSSHKey("ada")
	id := filepath.Join(home, ".ssh", "id_ed25519")
	_ = os.WriteFile(id, admin.Private, 0o600)
	_ = os.WriteFile(id+".pub", []byte(admin.Public+" ada@laptop\n"), 0o644)
	old := onboard.Evaluator
	// VEX_TEST_NIX=1: the template's real secrets.nix, evaluated by nix.
	if os.Getenv("VEX_TEST_NIX") == "" {
		onboard.Evaluator = secretsRules
	}
	defer func() { onboard.Evaluator = old }()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			_, _ = io.WriteString(w, `{"access_token": "tok"}`)
			return
		}
		_, _ = io.WriteString(w, `{"key": "tskey-auth-server"}`)
	}))
	defer api.Close()
	oldAPI := onboard.TailscaleAPI
	onboard.TailscaleAPI = api.URL
	defer func() { onboard.TailscaleAPI = oldAPI }()

	f := &fakeSetup{t: t, github: filepath.Join(t.TempDir(), "gh.git")}
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", f.github).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// Or git tidies up after a push, in the background, while t.TempDir is
	// being deleted.
	if out, err := exec.Command("git", "-C", f.github, "config", "receive.autoGC", "false").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	fleet := filepath.Join(t.TempDir(), "fleet")
	var out strings.Builder
	// name, user, disk (only one), repo, Tailscale, wipe confirmation
	answers := "\nada\n\n\ncid:csecret\nserver\n"
	s := setuper{
		joiner: joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader(answers)), out: &out, tty: true},
			out: &out, target: "root@203.0.113.7", identity: id, flags: map[string]string{}, wait: time.Second},
		dir: fleet, vexFlake: "github:CRBroughton/vex/feat/fleet-platform", address: "203.0.113.7",
	}
	if err := s.setup(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"tag:fleet", "This erases /dev/vda", "86 GB on 203.0.113.7", "github.com/ada/fleet created", "the fleet server is up"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if !strings.Contains(f.created, "gh repo create ada/fleet --public") {
		t.Errorf("created: %q", f.created)
	}
	if !strings.HasPrefix(f.deploy, "ssh-ed25519 ") {
		t.Errorf("deploy key: %q", f.deploy)
	}

	// What reached "GitHub".
	clone := filepath.Join(t.TempDir(), "c")
	if out, err := exec.Command("git", "clone", "-q", f.github, clone).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if keep := os.Getenv("VEX_TEST_KEEP"); keep != "" { // a copy, to evaluate it with nix
		_ = exec.Command("cp", "-r", clone, keep).Run()
	}
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(clone, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		return string(data)
	}
	for _, gone := range []string{"hosts/desktop", "users/me"} {
		if _, err := os.Stat(filepath.Join(clone, gone)); err == nil {
			t.Errorf("%s is still there", gone)
		}
	}
	if !strings.Contains(read("users/ada/common.nix"), "users.users.ada =") {
		t.Error("common.nix still names me")
	}
	if !strings.Contains(read("users/ada/vex.json"), `"userEmail": "ada@example.com"`) {
		t.Error("git identity not carried over")
	}
	if !strings.Contains(read("flake.nix"), `"github:CRBroughton/vex/feat/fleet-platform"`) {
		t.Error("flake input not set")
	}
	if !strings.Contains(read("secrets/admins.nix"), admin.Public) || !strings.Contains(read("fleet.json"), admin.Public) {
		t.Error("admin key missing")
	}
	vexJSON := read("hosts/server/vex.json")
	for _, want := range []string{`"repo": "git@github.com:ada/fleet.git"`, `"repo": "https://github.com/ada/fleet.git"`, `"hubUrl": "http://server:5001"`} {
		if !strings.Contains(vexJSON, want) {
			t.Errorf("vex.json lacks %s", want)
		}
	}
	extra := read("hosts/server/extra.nix")
	for _, want := range []string{"grub.enable", `address = "203.0.113.7"`, "secrets/hosts/server-tailscale.age"} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra.nix lacks %s", want)
		}
	}
	if !strings.Contains(read("hosts/server/disk.nix"), `device = "/dev/vda"`) {
		t.Error("disk.nix: not the disk installed to")
	}
	if read("hosts/server/hardware.nix") != "{ hardware }\n" || read("flake.lock") != "{}\n" {
		t.Error("hardware.nix or flake.lock missing")
	}
	// The secrets open with the right keys.
	hostKey, err := onboard.Decrypt([]byte(read("secrets/hosts/server.age")), admin.Private)
	if err != nil {
		t.Fatal(err)
	}
	if pub, _ := onboard.PublicOf(hostKey); pub+"\n" != read("hosts/server/host-key.pub") {
		t.Fatal("host key does not match host-key.pub")
	}
	for f, want := range map[string]string{"hosts/server-tailscale.age": "tskey-auth-server", "tailscale-oauth.age": "cid:csecret"} {
		if got, err := onboard.Decrypt([]byte(read("secrets/"+f)), hostKey); err != nil || string(got) != want {
			t.Errorf("%s: %q %v", f, got, err)
		}
	}
	cache, err := onboard.Decrypt([]byte(read("secrets/cache-key.age")), hostKey)
	if err != nil || !strings.HasPrefix(string(cache), "server-cache-1:") || !strings.HasPrefix(read("secrets/cache-key.pub"), "server-cache-1:") {
		t.Errorf("cache key: %v", err)
	}
	builder, err := onboard.Decrypt([]byte(read("secrets/builder-key.age")), hostKey)
	if pub, _ := onboard.PublicOf(builder); err != nil || pub+" vex-builder\n" != f.deploy {
		t.Errorf("builder key %v does not match the deploy key", err)
	}
	cfg := loadUserConfig()
	if cfg.Server != "vex@server" {
		t.Errorf("config: %+v", cfg)
	}
}

func TestSetupStops(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VEX_TEMPLATES", "../../../templates")
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	admin, _ := onboard.NewSSHKey("ada")
	id := filepath.Join(home, ".ssh", "id_ed25519")
	_ = os.WriteFile(id, admin.Private, 0o600)

	run := func(f *fakeSetup, dir, answers string) error {
		var out strings.Builder
		s := setuper{joiner: joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader(answers)), out: &out, tty: answers != ""},
			out: &out, target: "root@10.0.0.1", identity: id, flags: map[string]string{}, wait: time.Second}, dir: dir}
		return s.setup()
	}
	if err := run(&fakeSetup{t: t}, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("existing dir: %v", err)
	}
	if err := run(&fakeSetup{t: t}, filepath.Join(t.TempDir(), "f"), ""); err == nil || !strings.Contains(err.Error(), ".pub") {
		t.Errorf("no public key: %v", err)
	}
	_ = os.WriteFile(id+".pub", []byte(admin.Public+"\n"), 0o644)
	f := &fakeSetup{t: t, exists: true}
	if err := run(f, filepath.Join(t.TempDir(), "f"), "\nada\n\n\n"); err == nil || !strings.Contains(err.Error(), "already exists; pick another") {
		t.Errorf("existing repo: %v", err)
	}
	f = &fakeSetup{t: t}
	dir := filepath.Join(t.TempDir(), "f")
	if err := run(f, dir, "\nada\n\n\ntskey-auth-x\nnope\n"); err == nil || !strings.Contains(err.Error(), "stopped; nothing was changed") {
		t.Errorf("wipe: %v", err)
	}
	if _, err := os.Stat(dir); err == nil || f.created != "" {
		t.Error("changed things before the wipe was confirmed")
	}
}

// vex setup --here: the machine you are on becomes a fleet of one, taken
// over through sudo, with no Tailscale and no disk layout.
func TestSetupHere(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("VEX_TEMPLATES", "../../../templates")
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	admin, _ := onboard.NewSSHKey("ada")
	id := filepath.Join(home, ".ssh", "id_ed25519")
	_ = os.WriteFile(id, admin.Private, 0o600)
	_ = os.WriteFile(id+".pub", []byte(admin.Public+" ada@laptop\n"), 0o644)
	old := onboard.Evaluator
	onboard.Evaluator = secretsRules
	defer func() { onboard.Evaluator = old }()

	f := &fakeSetup{t: t, github: filepath.Join(t.TempDir(), "gh.git")}
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", f.github).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// Or git tidies up after a push, in the background, while t.TempDir is
	// being deleted.
	if out, err := exec.Command("git", "-C", f.github, "config", "receive.autoGC", "false").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var out strings.Builder
	// name, user, repo, the take-over confirmation
	answers := "laptop\nada\n\nlaptop\n"
	s := setuper{
		joiner: joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader(answers)), out: &out, tty: true},
			out: &out, target: here, identity: id, flags: map[string]string{"keep": ""}, wait: time.Second},
		dir: filepath.Join(t.TempDir(), "fleet"), vexFlake: "github:CRBroughton/vex", address: "this machine",
	}
	if err := s.setup(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"this machine switches to the fleet's config", "the fleet server is up"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	for _, c := range f.ran {
		if strings.Contains(c, "tailscale") || strings.Contains(c, "nixos-anywhere") || strings.HasPrefix(c, "ssh root@") {
			t.Errorf("ran %q", c)
		}
	}
	clone := filepath.Join(t.TempDir(), "c")
	if out, err := exec.Command("git", "clone", "-q", f.github, clone).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	read := func(rel string) string { data, _ := os.ReadFile(filepath.Join(clone, rel)); return string(data) }
	if _, err := os.Stat(filepath.Join(clone, "hosts/laptop/disk.nix")); err == nil {
		t.Error("a disk layout for a machine whose disks stay")
	}
	vexJSON := read("hosts/laptop/vex.json")
	if strings.Contains(vexJSON, "tailscale") || !strings.Contains(vexJSON, `"hubUrl": "http://laptop:5001"`) {
		t.Errorf("vex.json:\n%s", vexJSON)
	}
	extra := read("hosts/laptop/extra.nix")
	if strings.Contains(extra, "tailscale") || !strings.Contains(extra, "systemd-boot") {
		t.Errorf("extra.nix:\n%s", extra)
	}
	if _, err := os.Stat(filepath.Join(clone, "secrets/tailscale-key.age")); err == nil {
		t.Error("a Tailscale key, with no Tailscale")
	}
	if read("hosts/laptop/hardware.nix") != "{ laptop hardware }\n" {
		t.Error("hardware.nix is not this machine's")
	}
	if pub, _ := onboard.PublicOf([]byte(f.hostKey)); pub+"\n" != read("hosts/laptop/host-key.pub") {
		t.Error("the host key put in place does not match host-key.pub")
	}
	if cfg := loadUserConfig(); cfg.Server != "vex@laptop" {
		t.Errorf("config: %+v", cfg)
	}
}
