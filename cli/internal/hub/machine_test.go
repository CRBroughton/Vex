package hub

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// recipientsLike evaluates the template's secrets.nix rules in Go: admins
// read everything; servers the server secrets; every host tailscale-key;
// hosts/<n>.age admins; hosts/<n>-tailscale.age admins and n.
func recipientsLike(admin string) func(string) ([]byte, error) {
	return func(dir string) ([]byte, error) {
		entries, _ := os.ReadDir(filepath.Join(dir, "hosts"))
		r := map[string][]string{}
		servers, every := []string{admin}, []string{admin}
		for _, e := range entries {
			pub, err := os.ReadFile(filepath.Join(dir, "hosts", e.Name(), "host-key.pub"))
			if err != nil {
				continue
			}
			key := strings.TrimSpace(string(pub))
			every = append(every, key)
			data, _ := os.ReadFile(filepath.Join(dir, "hosts", e.Name(), "vex.json"))
			if strings.Contains(string(data), `"server": {`) {
				servers = append(servers, key)
			}
			r["hosts/"+e.Name()+".age"] = []string{admin}
			r["hosts/"+e.Name()+"-tailscale.age"] = []string{admin, key}
		}
		r["cache-key.age"] = servers
		r["tailscale-oauth.age"] = servers
		r["tailscale-key.age"] = every
		return json.Marshal(r)
	}
}

type machineFleet struct {
	h      *Hub
	socket string
	origin string
	admin  onboard.SSHKey
	server onboard.SSHKey
}

func newMachineFleet(t *testing.T) machineFleet {
	t.Helper()
	admin, _ := onboard.NewSSHKey("admin")
	server, _ := onboard.NewSSHKey("server")
	old := onboard.Evaluator
	onboard.Evaluator = recipientsLike(admin.Public)
	t.Cleanup(func() { onboard.Evaluator = old })

	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, ".", "init", "-q", "--bare", "-b", "main", origin)
	seed := t.TempDir()
	files := map[string]string{
		"hosts/server/vex.json": `{"host": "server", "system": "x86_64-linux", "stateVersion": "25.11", "users": ["craig"],
  "modules": {"server": {"cache": {"signKeyFile": "/run/agenix/cache-key", "port": 5000}, "hub": {"enable": true}},
    "tailscale": {"authKeyFile": "/run/agenix/tailscale-key"},
    "agent": {"repo": "https://example.com/fleet.git", "waitForBuild": true, "hubUrl": "http://server:5001"}}}`,
		"hosts/server/host-key.pub": server.Public + "\n",
		"users/craig/vex.json":      `{"modules": {}}`,
		"secrets/cache-key.pub":     "fleet-cache-1:AAAA\n",
		"fleet.json":                `{"people": {"craig": {"keys": ["` + admin.Public + `"], "admin": true}}}`,
	}
	for p, s := range files {
		_ = os.MkdirAll(filepath.Join(seed, filepath.Dir(p)), 0o755)
		if err := os.WriteFile(filepath.Join(seed, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct{ file, plain string }{{"tailscale-key.age", "tskey-shared"}, {"cache-key.age", "cache-secret"}} {
		enc, err := onboard.Encrypt([]byte(s.plain), []string{admin.Public, server.Public})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(seed, "secrets", s.file), enc, 0o644)
	}
	git(t, seed, "init", "-q", "-b", "main")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-qm", "init")
	git(t, seed, "push", "-q", origin, "main")

	cat, err := catalog.Load("../../../modules", "../../../schema")
	if err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp("", "vexhub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	store := Store{Dir: t.TempDir()}
	env := []string{"GIT_COMMITTER_NAME=vex", "GIT_COMMITTER_EMAIL=vex@hub"}
	h := &Hub{Store: store, Repo: gitrepo.Repo{Dir: store.RepoDir(), Env: env}, RepoURL: origin,
		Identity: server.Private, Log: log.New(io.Discard, "", 0), Name: "server"}
	if err := h.Sync(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(short, "hub.sock")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = h.ServeEdits(ctx, socket, cat) }()
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return machineFleet{h: h, socket: socket, origin: origin, admin: admin, server: server}
}

func laptopProbe(t *testing.T) onboard.Probe {
	p, err := onboard.ParseProbe("boot=uefi\narch=x86_64\ncpus=8\nmemory=16\ndisk=/dev/nvme0n1 512110190592\nbattery=yes\ndhcp=yes\n")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAddMachine(t *testing.T) {
	mf := newMachineFleet(t)
	resp, err := SendMachine(mf.socket, MachineRequest{
		Name: "laptop", Users: []string{"craig"}, Disk: "/dev/nvme0n1", Probe: laptopProbe(t),
		Modules: json.RawMessage(`{"desktop": {}}`), Author: "craig <craig@fleet>",
	})
	if err != nil || resp.Error != "" {
		t.Fatalf("%v %s", err, resp.Error)
	}

	// The host key comes back for admins only, and matches host-key.pub.
	key, err := onboard.Decrypt(resp.HostKey, mf.admin.Private)
	if err != nil {
		t.Fatal(err)
	}
	if pub, _ := onboard.PublicOf(key); pub != resp.HostKeyPub {
		t.Fatalf("host key %q does not match %q", pub, resp.HostKeyPub)
	}
	if _, err := onboard.Decrypt(resp.HostKey, mf.server.Private); err == nil {
		t.Fatal("the server can open the new machine's host key")
	}

	// Pushed, as its author, with every file the machine needs.
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	if got := git(t, clone, "log", "-1", "--format=%an %s"); got != "craig ✨ feat: add machine laptop" {
		t.Fatalf("commit: %q", got)
	}
	changed := strings.Fields(git(t, clone, "show", "--name-only", "--format=", "HEAD"))
	sort.Strings(changed)
	want := "hosts/laptop/disk.nix hosts/laptop/extra.nix hosts/laptop/host-key.pub hosts/laptop/vex.json secrets/hosts/laptop.age secrets/tailscale-key.age"
	if strings.Join(changed, " ") != want {
		t.Fatalf("changed:\n%s\nwant:\n%s", strings.Join(changed, " "), want)
	}
	var doc struct {
		Users   []string                   `json:"users"`
		Modules map[string]json.RawMessage `json:"modules"`
	}
	data, _ := os.ReadFile(filepath.Join(clone, "hosts/laptop/vex.json"))
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if strings.Join(doc.Users, ",") != "craig" || doc.Modules["desktop"] == nil || doc.Modules["server"] != nil {
		t.Fatalf("vex.json: %s", data)
	}
	agent := string(doc.Modules["agent"])
	for _, want := range []string{`"url": "http://server:5000"`, `"publicKey": "fleet-cache-1:AAAA"`, `"repo": "https://example.com/fleet.git"`} {
		if !strings.Contains(agent, want) {
			t.Errorf("agent lacks %s: %s", want, agent)
		}
	}

	// The new machine can open the shared Tailscale key, not the cache key.
	ts, _ := os.ReadFile(filepath.Join(clone, "secrets/tailscale-key.age"))
	if got, err := onboard.Decrypt(ts, key); err != nil || string(got) != "tskey-shared" {
		t.Fatalf("laptop cannot open tailscale-key: %q %v", got, err)
	}
	ck, _ := os.ReadFile(filepath.Join(clone, "secrets/cache-key.age"))
	if _, err := onboard.Decrypt(ck, key); err == nil {
		t.Fatal("laptop can open cache-key")
	}

	// The hardware config, after the install.
	hr, err := SendHardware(mf.socket, HardwareRequest{Name: "laptop", Content: "{ ... }: { }\n", Author: "craig <craig@fleet>"})
	if err != nil || hr.Error != "" {
		t.Fatalf("%v %s", err, hr.Error)
	}
	git(t, clone, "pull", "-q")
	if _, err := os.Stat(filepath.Join(clone, "hosts/laptop/hardware.nix")); err != nil {
		t.Fatal("no hardware.nix pushed")
	}
}

func TestAddMachineRefuses(t *testing.T) {
	mf := newMachineFleet(t)
	base := MachineRequest{Name: "laptop", Disk: "/dev/nvme0n1", Probe: laptopProbe(t), Author: "craig <c@f>"}
	cases := map[string]func(r *MachineRequest){
		"already exists":      func(r *MachineRequest) { r.Name = "server" },
		"lowercase letters":   func(r *MachineRequest) { r.Name = "Bad_Name" },
		"not one of":          func(r *MachineRequest) { r.Disk = "/dev/sdz" },
		"no users/nobody":     func(r *MachineRequest) { r.Users = []string{"nobody"} },
		"needs an SSH public": func(r *MachineRequest) { r.NewUser = &NewUser{Name: "gf"} },
		"no probe":            func(r *MachineRequest) { r.Probe.Arch = "" },
		"not a JSON object":   func(r *MachineRequest) { r.Modules = json.RawMessage(`[1]`) },
	}
	before := git(t, mf.origin, "rev-parse", "main")
	for want, change := range cases {
		req := base
		change(&req)
		resp, err := SendMachine(mf.socket, req)
		if err != nil || !resp.UserError || !strings.Contains(resp.Error, want) {
			t.Errorf("%s: got %v %+v", want, err, resp)
		}
	}
	if git(t, mf.origin, "rev-parse", "main") != before {
		t.Fatal("a refused machine was pushed")
	}
	// Nothing left behind in the hub's clone.
	if out := git(t, mf.h.Repo.Dir, "status", "--porcelain"); out != "" {
		t.Fatalf("hub clone is dirty:\n%s", out)
	}
	hr, _ := SendHardware(mf.socket, HardwareRequest{Name: "ghost", Content: "{ }", Author: "c <c@f>"})
	if !hr.UserError {
		t.Fatalf("hardware for no machine: %+v", hr)
	}
}

// Someone new: their user directory and a fleet.json entry that lets them
// see their machine.
func TestAddMachineForSomeoneNew(t *testing.T) {
	mf := newMachineFleet(t)
	gf, _ := onboard.NewSSHKey("gf")
	resp, err := SendMachine(mf.socket, MachineRequest{
		Name: "gf-laptop", NewUser: &NewUser{Name: "gf", Keys: []string{gf.Public}},
		Disk: "/dev/nvme0n1", Probe: laptopProbe(t), Author: "craig <c@f>",
	})
	if err != nil || resp.Error != "" {
		t.Fatalf("%v %s", err, resp.Error)
	}
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	if _, err := os.Stat(filepath.Join(clone, "users/gf/vex.json")); err != nil {
		t.Fatal("no users/gf/vex.json")
	}
	data, _ := os.ReadFile(filepath.Join(clone, "fleet.json"))
	var fj struct {
		People map[string]struct {
			Keys  []string `json:"keys"`
			Hosts []string `json:"hosts"`
			Users []string `json:"users"`
			Admin bool     `json:"admin"`
		} `json:"people"`
	}
	if err := json.Unmarshal(data, &fj); err != nil {
		t.Fatal(err)
	}
	p := fj.People["gf"]
	if p.Admin || strings.Join(p.Hosts, ",") != "gf-laptop" || strings.Join(p.Users, ",") != "gf" || len(p.Keys) != 1 {
		t.Fatalf("fleet.json gf: %+v", p)
	}
	if !fj.People["craig"].Admin {
		t.Fatal("craig lost admin")
	}
}

// With an OAuth client in the repo, each machine gets its own single-use
// Tailscale key, readable by it alone (and admins).
func TestAddMachineMintsTailscaleKey(t *testing.T) {
	mf := newMachineFleet(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/oauth/token":
			_, _ = io.WriteString(w, `{"access_token": "tok"}`)
		case "/api/v2/tailnet/-/keys":
			_, _ = io.WriteString(w, `{"key": "tskey-auth-laptop"}`)
		}
	}))
	defer api.Close()
	old := onboard.TailscaleAPI
	onboard.TailscaleAPI = api.URL
	defer func() { onboard.TailscaleAPI = old }()

	oauth, _ := onboard.Encrypt([]byte("cid:csecret"), []string{mf.admin.Public, mf.server.Public})
	seed := filepath.Join(t.TempDir(), "s")
	git(t, ".", "clone", "-q", mf.origin, seed)
	_ = os.WriteFile(filepath.Join(seed, "secrets/tailscale-oauth.age"), oauth, 0o644)
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-qm", "oauth")
	git(t, seed, "push", "-q", "origin", "main")

	resp, err := SendMachine(mf.socket, MachineRequest{Name: "laptop", Users: []string{"craig"},
		Disk: "/dev/nvme0n1", Probe: laptopProbe(t), Author: "craig <c@f>"})
	if err != nil || resp.Error != "" {
		t.Fatalf("%v %s", err, resp.Error)
	}
	key, _ := onboard.Decrypt(resp.HostKey, mf.admin.Private)
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	enc, err := os.ReadFile(filepath.Join(clone, "secrets/hosts/laptop-tailscale.age"))
	if err != nil {
		t.Fatal("no secrets/hosts/laptop-tailscale.age")
	}
	if got, err := onboard.Decrypt(enc, key); err != nil || string(got) != "tskey-auth-laptop" {
		t.Fatalf("laptop's own key: %q %v", got, err)
	}
	if _, err := onboard.Decrypt(enc, mf.server.Private); err == nil {
		t.Fatal("the server can read the laptop's Tailscale key")
	}
	extra, _ := os.ReadFile(filepath.Join(clone, "hosts/laptop/extra.nix"))
	if !strings.Contains(string(extra), "secrets/hosts/laptop-tailscale.age") {
		t.Fatalf("extra.nix:\n%s", extra)
	}
}

func TestOffTailnet(t *testing.T) {
	var ips []net.IP
	for _, s := range []string{"127.0.0.1", "10.16.0.5", "206.189.25.183", "100.77.61.58", "fd7a:115c:a1e0::1", "2a03:b0c0:1::1", "fe80::1", "::1"} {
		ips = append(ips, net.ParseIP(s))
	}
	got := strings.Join(offTailnet(ips), " ")
	if got != "206.189.25.183 10.16.0.5 2a03:b0c0:1::1" {
		t.Fatalf("got %q", got)
	}
}
