package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/status"
	"golang.org/x/crypto/ssh"
)

func serverIdentity(t *testing.T) (pemKey, pubLine []byte) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, _ := ssh.MarshalPrivateKey(priv, "")
	pub, _ := ssh.NewPublicKey(priv.Public())
	return pem.EncodeToMemory(block), ssh.MarshalAuthorizedKey(pub)
}

func TestActions(t *testing.T) {
	f := newFixture(t)
	f.clock = time.Now().UTC().Truncate(time.Second)
	laptop := newKey(t, f.hub.Repo.Dir, "laptop")
	identity, hubPub := serverIdentity(t)
	f.hub.Identity = identity

	var mu sync.Mutex
	var ran []string
	rebooted := false
	reporter := &status.Reporter{Host: "laptop", URL: f.url, Signer: laptop, HubKeys: [][]byte{hubPub},
		StateFile: t.TempDir() + "/last-action",
		Exec: func(a status.Action) (string, func(), error) {
			mu.Lock()
			defer mu.Unlock()
			ran = append(ran, a.Describe())
			if a.Kind == "reboot" {
				return "rebooting", func() { mu.Lock(); rebooted = true; mu.Unlock() }, nil
			}
			return "done: " + a.Describe(), nil, nil
		}}
	n := 0
	report := func(r *status.Reporter, uptime int64) {
		t.Helper()
		n++
		f.clock = f.clock.Add(time.Second)
		if err := r.Send(&status.Report{Host: "laptop", Time: f.clock, Uptime: uptime}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(state string) ActionRecord {
		t.Helper()
		for range 200 {
			l := f.hub.Store.Actions("laptop").List
			if last := l[len(l)-1]; last.State == state {
				return last
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("never %s: %+v", state, f.hub.Store.Actions("laptop").List)
		return ActionRecord{}
	}
	events := func() string {
		var out []string
		for _, e := range f.hub.Store.Events(100) {
			out = append(out, e.Host+": "+e.Text)
		}
		return strings.Join(out, "\n")
	}

	// Checked arguments only.
	if _, err := f.hub.QueueAction(ActionRequest{Host: "laptop", Action: status.Action{Kind: "restart", Unit: "x; rm -rf /"}, Author: "craig <c@f>"}); err == nil {
		t.Fatal("a unit name with a shell in it")
	}
	if _, err := f.hub.QueueAction(ActionRequest{Host: "nas", Action: status.Action{Kind: "reboot"}}); err == nil {
		t.Fatal("a machine not in the fleet")
	}
	r, err := f.hub.QueueAction(ActionRequest{Host: "laptop", Action: status.Action{Kind: "restart", Unit: "syncthing.service"}, Author: "craig <c@f>"})
	if err != nil || !strings.Contains(r.Message, "within a minute") {
		t.Fatal(r, err)
	}
	if _, err := f.hub.QueueAction(ActionRequest{Host: "laptop", Action: status.Action{Kind: "restart", Unit: "syncthing.service"}, Author: "craig <c@f>"}); err == nil || !strings.Contains(err.Error(), "already waiting") {
		t.Fatal("queued twice", err)
	}

	// An agent that cannot check the hub's key is sent nothing.
	report(&status.Reporter{Host: "laptop", URL: f.url, Signer: laptop}, 100)
	if s := f.hub.Store.Actions("laptop").List[0].State; s != "queued" {
		t.Fatal(s)
	}
	// An agent that trusts another key runs nothing.
	_, otherPub := serverIdentity(t)
	ran = nil
	report(&status.Reporter{Host: "laptop", URL: f.url, Signer: laptop, HubKeys: [][]byte{otherPub},
		Exec: func(a status.Action) (string, func(), error) { ran = append(ran, "!"); return "", nil, nil }}, 101)
	time.Sleep(50 * time.Millisecond)
	if len(ran) != 0 {
		t.Fatal("ran an action signed with another key")
	}

	// The real agent runs it once and says so.
	report(reporter, 102)
	rec := wait("done")
	if rec.Output != "done: restart syncthing.service" || rec.By != "craig" {
		t.Fatalf("%+v", rec)
	}
	report(reporter, 103)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(ran) != 1 {
		t.Fatalf("ran %v", ran)
	}
	mu.Unlock()
	if e := events(); !strings.Contains(e, "laptop: craig: restart syncthing.service") || !strings.Contains(e, "laptop: restart syncthing.service: done: restart syncthing.service") {
		t.Fatal(e)
	}

	// A reboot: the result goes first, then the reboot; back, the feed says how long it took.
	if _, err := f.hub.QueueAction(ActionRequest{Host: "laptop", Action: status.Action{Kind: "reboot"}, Author: "craig <c@f>"}); err != nil {
		t.Fatal(err)
	}
	report(reporter, 104)
	wait("done")
	for range 100 {
		mu.Lock()
		done := rebooted
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.clock = f.clock.Add(40 * time.Second)
	report(reporter, 5)
	if e := events(); !strings.Contains(e, "laptop: rebooted") || !strings.Contains(e, "laptop: back after 4") {
		t.Fatal(e)
	}

	// A new agent (state lost) told about an old action does not run it again.
	reporter2 := &status.Reporter{Host: "laptop", URL: f.url, Signer: laptop, HubKeys: [][]byte{hubPub}, StateFile: reporter.StateFile,
		Exec: func(a status.Action) (string, func(), error) { t.Error("ran again"); return "", nil, nil }}
	_ = f.hub.changeActions("laptop", func(ha *HostActions) { ha.List[len(ha.List)-1].State = "sent" })
	report(reporter2, 6)
	rec = wait("done")
	if !strings.Contains(rec.Output, "before this agent restarted") {
		t.Fatalf("%+v", rec)
	}
}

func TestExecuteGC(t *testing.T) {
	old := status.SystemProfiles
	status.SystemProfiles = func() []string {
		return []string{"/nix/var/nix/profiles/system", "/nix/var/nix/profiles/system-profiles/comin"}
	}
	t.Cleanup(func() { status.SystemProfiles = old })
	var cmds []string
	run := func(name string, args ...string) ([]byte, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		if name == "nix-collect-garbage" {
			return []byte("finding garbage collector roots...\n1201 store paths deleted, 6243.12 MiB freed\n"), nil
		}
		return nil, nil
	}
	out, then, err := status.Execute(status.Action{Kind: "gc", Keep: 5}, run)
	if err != nil || then != nil || out != "kept 5 generations; 1201 store paths deleted, 6243.12 MiB freed" {
		t.Fatal(out, err)
	}
	want := "nix-env -p /nix/var/nix/profiles/system --delete-generations +5|nix-env -p /nix/var/nix/profiles/system-profiles/comin --delete-generations +5|nix-collect-garbage "
	if got := strings.Join(cmds, "|"); got != want {
		t.Fatal(got)
	}
	if _, _, err := status.Execute(status.Action{Kind: "gc", Keep: 0}, run); err == nil {
		t.Fatal("keep 0")
	}
}

func TestDeployReply(t *testing.T) {
	f := newFixture(t)
	f.clock = time.Now().UTC().Truncate(time.Second)
	pi := newKey(t, f.hub.Repo.Dir, "pi")
	identity, hubPub := serverIdentity(t)
	f.hub.Identity = identity
	f.hub.BuilderStatus = filepath.Join(t.TempDir(), "status.json")
	out := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-nixos-system-pi-25.05"
	rev := "2222222222222222222222222222222222222222"
	if err := os.WriteFile(f.hub.BuilderStatus, []byte(`{"deploy": {"pi": {"rev": "`+rev+`", "message": "add syncthing", "out": "`+out+`"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var started []string
	run := func(name string, args ...string) ([]byte, error) {
		if name == "systemd-run" {
			started = append(started, strings.Join(args, " "))
			return nil, nil
		}
		return nil, errors.New("inactive") // no deploy unit, no comin
	}
	d := &status.Deployer{Host: "pi", Operation: "switch", StateFile: filepath.Join(t.TempDir(), "deploy.json"),
		Exe: "vex", Run: run, Running: func() string { return "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixos-system-pi-25.05" }}
	reporter := &status.Reporter{Host: "pi", URL: f.url, Signer: pi, HubKeys: [][]byte{hubPub}, Deployer: d}
	send := func(deployer string) {
		t.Helper()
		f.clock = f.clock.Add(time.Second)
		if err := reporter.Send(&status.Report{Host: "pi", Time: f.clock, Deployer: deployer}); err != nil {
			t.Fatal(err)
		}
	}

	// A machine comin deploys is told nothing.
	send("")
	if len(started) != 0 {
		t.Fatalf("deployed: %v", started)
	}
	send("vex")
	if len(started) != 1 || !strings.Contains(started[0], "--out="+out) || !strings.Contains(started[0], "--commit="+rev) {
		t.Fatalf("started: %v", started)
	}

	// Built for a commit the fleet has moved past (the hub has committed
	// since, or the builder has seen newer): not handed out.
	dir := f.hub.Repo.Dir
	git(t, dir, "init", "-q", "-b", "main")
	for _, m := range []string{"add pi", "pi's hardware"} {
		git(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", m)
	}
	head, _ := f.hub.Repo.Git("rev-parse", "HEAD")
	status := func(main, built string) {
		t.Helper()
		doc := `{"main": "` + main + `", "deploy": {"pi": {"rev": "` + rev + `", "main": "` + built + `", "message": "m", "out": "` + out + `"}}}`
		if err := os.WriteFile(f.hub.BuilderStatus, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	parent, _ := f.hub.Repo.Git("rev-parse", "HEAD~1")
	for _, c := range []struct {
		main, built string
		deploys     bool
	}{
		{head, head, true},
		{parent, parent, false}, // the hub's HEAD is newer
		{head, parent, false},   // the builder is on newer
		{rev, rev, true},        // newer than the hub knows: the builder's word
	} {
		status(c.main, c.built)
		started = nil
		d.Now = func() time.Time { return f.clock.Add(time.Hour) }
		_ = os.Remove(d.StateFile)
		send("vex")
		if (len(started) == 1) != c.deploys {
			t.Errorf("main %.7s built %.7s: started %v", c.main, c.built, started)
		}
	}

	// Signed by another key: ignored.
	_, other := serverIdentity(t)
	reporter.HubKeys = [][]byte{other}
	started = nil
	send("vex")
	if len(started) != 0 {
		t.Fatalf("deployed on an unsigned word: %v", started)
	}
}
