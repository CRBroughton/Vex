package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/onboard"
	"github.com/CRBroughton/vex/cli/internal/status"
)

func TestMoveServer(t *testing.T) {
	mf := newMachineFleet(t)
	now := time.Now().UTC()
	mf.h.Now = func() time.Time { return now }

	// The server's own Nix declares its secrets, as vex used to write them.
	seed := filepath.Join(t.TempDir(), "seed")
	git(t, ".", "clone", "-q", mf.origin, seed)
	extra := "{\n  boot.loader.grub.enable = true;\n  age.secrets = {\n    cache-key.file = ../../secrets/cache-key.age;\n    tailscale-key.file = ../../secrets/tailscale-key.age;\n  };\n  age.secrets.builder-key.file = ../../secrets/builder-key.age;\n}\n"
	_ = os.WriteFile(filepath.Join(seed, "hosts/server/extra.nix"), []byte(extra), 0o644)
	git(t, seed, "add", "-A")
	git(t, seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "extra")
	git(t, seed, "push", "-q", "origin", "main")

	add := func(name string) onboard.SSHKey {
		t.Helper()
		resp, err := SendMachine(mf.socket, MachineRequest{Name: name, Users: []string{"craig"}, Disk: "/dev/nvme0n1",
			Probe: laptopProbe(t), Author: "craig <c@f>"})
		if err != nil || resp.Error != "" {
			t.Fatalf("%v %s", err, resp.Error)
		}
		key, _ := onboard.Decrypt(resp.HostKey, mf.admin.Private)
		return onboard.SSHKey{Private: key, Public: resp.HostKeyPub}
	}
	box := add("box")
	add("laptop")
	move := func(to string) EditResponse {
		t.Helper()
		resp, err := SendMove(mf.socket, MoveRequest{To: to, Author: "craig <c@f>"})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	for to, want := range map[string]string{"server": "the fleet server already", "nope": "no machine nope",
		"box": "box has never reported"} {
		if r := move(to); !r.UserError || !strings.Contains(r.Error, want) {
			t.Errorf("move to %s: %+v", to, r)
		}
	}
	report := func(host, commit, st string) {
		t.Helper()
		rep := &status.Report{Host: host, Time: now, Comin: &status.Comin{Deployment: status.Deployment{Commit: commit, Status: st}}}
		if err := mf.h.Store.saveReport(&Stored{Report: rep, ReceivedAt: now, From: "100.64.0." + fmt.Sprint(len(host))}); err != nil {
			t.Fatal(err)
		}
	}
	report("box", "", "") // from 100.64.0.3

	// The name box must lead to box: here a device left on the tailnet
	// holds it, and box joined as box-1.
	names := map[string][]string{"box": {"100.64.0.99"}}
	mf.h.LookupHost = func(n string) ([]string, error) {
		if a, ok := names[n]; ok {
			return a, nil
		}
		return nil, fmt.Errorf("no such host %s", n)
	}
	if r := move("box"); !r.UserError || !strings.Contains(r.Error, "another device holds the name") {
		t.Fatalf("moving to a name held by another device: %+v", r)
	}
	delete(names, "box")
	if r := move("box"); !r.UserError || !strings.Contains(r.Error, "does not resolve") {
		t.Fatalf("moving to a name that does not resolve: %+v", r)
	}
	names["box"] = []string{"fd7a::1", "100.64.0.3"}

	resp := move("box")
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "🚚 chore: move the fleet server from server to box craig" {
		t.Fatalf("commit: %q", msg)
	}
	modules := func(host string) map[string]any {
		var doc struct {
			Modules map[string]any `json:"modules"`
		}
		data, _ := os.ReadFile(filepath.Join(clone, "hosts", host, "vex.json"))
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Modules
	}
	agentOf := func(host string) map[string]any { a, _ := modules(host)["agent"].(map[string]any); return a }
	if _, ok := modules("server")["server"]; ok {
		t.Error("the old server keeps the server module")
	}
	if _, ok := modules("box")["server"]; !ok {
		t.Error("box has no server module")
	}
	for _, host := range []string{"server", "box", "laptop"} {
		if u := agentOf(host)["hubUrl"]; u != "http://box:5001" {
			t.Errorf("%s reports to %v", host, u)
		}
	}
	if _, ok := agentOf("box")["cache"]; ok {
		t.Error("box fetches from its own cache")
	}
	for _, host := range []string{"server", "laptop"} {
		c, _ := agentOf(host)["cache"].(map[string]any)
		if c["url"] != "http://box:5000" || c["publicKey"] != "fleet-cache-1:AAAA" {
			t.Errorf("%s's cache: %v", host, c)
		}
	}
	// The server's secrets open on box, no longer on the old server.
	enc, _ := os.ReadFile(filepath.Join(clone, "secrets/cache-key.age"))
	if got, err := onboard.Decrypt(enc, box.Private); err != nil || string(got) != "cache-secret" {
		t.Errorf("box cannot open cache-key: %q %v", got, err)
	}
	if _, err := onboard.Decrypt(enc, mf.server.Private); err == nil {
		t.Error("the old server can still open cache-key")
	}
	enc, _ = os.ReadFile(filepath.Join(clone, "secrets/tailscale-key.age"))
	if _, err := onboard.Decrypt(enc, mf.server.Private); err != nil {
		t.Error("the old server lost the shared tailscale-key")
	}
	data, _ := os.ReadFile(filepath.Join(clone, "hosts/server/extra.nix"))
	if strings.Contains(string(data), "cache-key") || strings.Contains(string(data), "builder-key") ||
		!strings.Contains(string(data), "tailscale-key.file") {
		t.Errorf("extra.nix:\n%s", data)
	}

	// The old server deploys the move last: until box and laptop have it.
	moved := git(t, clone, "rev-parse", "HEAD")
	before := git(t, clone, "rev-parse", "HEAD~1")
	d := BuilderDeploy{Rev: moved, At: now}
	report("laptop", moved, "done")
	report("box", before, "done")
	if w := mf.h.moveWait("server", d); w != "waiting for box to take the server move" {
		t.Fatalf("wait: %q", w)
	}
	report("box", moved, "running") // fetching from the old cache: still needed
	if w := mf.h.moveWait("server", d); w == "" {
		t.Fatal("went while box was still fetching")
	}
	now = now.Add(2 * time.Minute) // box went quiet: it reports to itself now
	if w := mf.h.moveWait("server", BuilderDeploy{Rev: moved, At: now}); w != "" {
		t.Fatalf("still waiting: %q", w)
	}
	// A commit that does not move it: no wait.
	if w := mf.h.moveWait("server", BuilderDeploy{Rev: before, At: now}); w != "" {
		t.Fatalf("waited on an ordinary deploy: %q", w)
	}
	// Nobody waits more than a day.
	if w := mf.h.moveWait("server", BuilderDeploy{Rev: moved, At: now.Add(-MoveGrace - time.Minute)}); w != "" {
		t.Fatalf("waited past the grace: %q", w)
	}

	// Held machines stay with their server: refused.
	git(t, clone, "pull", "-q")
	_ = os.WriteFile(filepath.Join(clone, "pins.json"), []byte(`{"laptop": {"rev": "`+before+`"}}`), 0o644)
	git(t, clone, "add", "-A")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "hold")
	git(t, clone, "push", "-q", "origin", "main")
	report("server", "", "")
	names["server"] = []string{"100.64.0.6"}
	if r := move("server"); !r.UserError || !strings.Contains(r.Error, "held") {
		t.Errorf("moving with a held machine: %+v", r)
	}
}
