package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/status"
	"golang.org/x/crypto/ssh"
)

// newKey writes a host key pair: the private key to a temp file, the
// public one to <repo>/hosts/<host>/host-key.pub when repo is set.
func newKey(t *testing.T, repo, host string) *status.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := ssh.MarshalPrivateKey(priv, "")
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if repo != "" {
		pub, _ := ssh.NewPublicKey(priv.Public())
		dir := filepath.Join(repo, "hosts", host)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "host-key.pub"), ssh.MarshalAuthorizedKey(pub), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := status.LoadSigner(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type fixture struct {
	hub   *Hub
	url   string
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store := Store{Dir: t.TempDir()}
	f := &fixture{clock: time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)}
	f.hub = &Hub{
		Store: store,
		Repo:  gitrepo.Repo{Dir: store.RepoDir()},
		Log:   log.New(io.Discard, "", 0),
		Now:   func() time.Time { return f.clock },
	}
	srv := httptest.NewServer(f.hub)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fixture) send(t *testing.T, s *status.Signer, rep *status.Report) error {
	t.Helper()
	if rep.Time.IsZero() {
		rep.Time = f.clock
	}
	return (&status.Reporter{URL: f.url, Signer: s}).Send(rep)
}

func texts(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Host+" "+e.Level+" "+e.Text)
	}
	return strings.Join(out, "\n")
}

func TestReportsAndEvents(t *testing.T) {
	f := newFixture(t)
	desk := newKey(t, f.hub.Repo.Dir, "desk")
	const rev = "95fd700452d08de3158a55a3c66e9388ea4fe25f"
	start := f.clock
	deploy := func(status_ string, at time.Time) *status.Comin {
		return &status.Comin{
			Branch:     "built/desk",
			Generation: status.Generation{Commit: rev, Message: "add git", EvalStatus: "evaluated", BuildStatus: "built"},
			Deployment: status.Deployment{Commit: rev, Message: "add git", Status: status_, Operation: "switch", StartedAt: at},
		}
	}

	steps := []*status.Report{
		{Host: "desk", Uptime: 100, Comin: &status.Comin{Branch: "built/desk"}},
		{Host: "desk", Uptime: 110, Comin: &status.Comin{Branch: "built/desk",
			Generation: status.Generation{Commit: rev, EvalStatus: "evaluating"}}},
		{Host: "desk", Uptime: 120, Comin: deploy("running", start)},
		{Host: "desk", Uptime: 130, Comin: deploy("done", start), FailedUnits: []string{"foo.service"}},
		{Host: "desk", Uptime: 5, Comin: deploy("done", start), NeedsReboot: true},
	}
	for _, rep := range steps {
		f.clock = f.clock.Add(10 * time.Second)
		if err := f.send(t, desk, rep); err != nil {
			t.Fatal(err)
		}
	}
	want := strings.Join([]string{
		"desk info reporting for the first time",
		"desk info evaluating 95fd700",
		"desk info switching to 95fd700 (add git)",
		"desk ok deployed 95fd700 (add git)",
		"desk error failed units: foo.service",
		"desk info rebooted",
		"desk ok no failed units",
		"desk warn needs a reboot for the new kernel or boot settings",
	}, "\n")
	if got := texts(f.hub.Store.Events(100)); got != want {
		t.Fatalf("events:\n%s\nwant:\n%s", got, want)
	}
	st := f.hub.Store.Reports()["desk"]
	if st == nil || st.Report.Comin.Deployment.Status != "done" || !st.ReceivedAt.Equal(f.clock) {
		t.Fatalf("stored report: %+v", st)
	}

	// Silence, then a report: back online.
	f.clock = f.clock.Add(5 * time.Minute)
	if err := f.send(t, desk, &status.Report{Host: "desk", Uptime: 400, Comin: deploy("done", start)}); err != nil {
		t.Fatal(err)
	}
	if got := texts(f.hub.Store.Events(1)); !strings.Contains(got, "back online after 5m0s") {
		t.Fatalf("got %s", got)
	}
}

func TestRefusedReports(t *testing.T) {
	f := newFixture(t)
	desk := newKey(t, f.hub.Repo.Dir, "desk")
	stranger := newKey(t, "", "")

	cases := []struct {
		name   string
		signer *status.Signer
		rep    *status.Report
		want   string
	}{
		{"another key claims desk", stranger, &status.Report{Host: "desk"}, "403 Forbidden: desk: signature does not match hosts/desk/host-key.pub"},
		{"host not in the repo", desk, &status.Report{Host: "laptop"}, "no hosts/laptop/host-key.pub"},
		{"bad host name", desk, &status.Report{Host: "../desk"}, "bad host name"},
		{"too old", desk, &status.Report{Host: "desk", Time: f.clock.Add(-10 * time.Minute)}, "too far from the hub's"},
		{"from the future", desk, &status.Report{Host: "desk", Time: f.clock.Add(10 * time.Minute)}, "too far from the hub's"},
	}
	for _, tc := range cases {
		err := f.send(t, tc.signer, tc.rep)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.name, tc.want, err)
		}
	}
	if len(f.hub.Store.Reports()) != 0 {
		t.Fatal("a refused report was stored")
	}

	// A replayed report is refused once a newer one is in.
	rep := &status.Report{Host: "desk", Time: f.clock}
	if err := f.send(t, desk, rep); err != nil {
		t.Fatal(err)
	}
	if err := f.send(t, desk, rep); err == nil || !strings.Contains(err.Error(), "not newer") {
		t.Fatalf("replay: %v", err)
	}
}

func TestBuilderEvents(t *testing.T) {
	now := time.Now()
	idle := &Builder{Hosts: map[string]BuilderHost{"desk": {Rev: "aaaaaaa1", Result: "published"}}}
	running := &Builder{Run: BuilderRun{Rev: "bbbbbbb2", Running: true},
		Hosts: map[string]BuilderHost{"desk": {Rev: "bbbbbbb2", Result: "building"}}}
	done := &Builder{Run: BuilderRun{Rev: "bbbbbbb2"}, Hosts: map[string]BuilderHost{
		"desk":   {Rev: "bbbbbbb2", Result: "published"},
		"laptop": {Rev: "bbbbbbb2", Result: "failed", Log: []string{"building...", "error: kaboom"}},
		"tv":     {Rev: "bbbbbbb2", Result: "unpublished"},
	}}
	got := texts(append(append(builderEvents(idle, running, now), builderEvents(running, done, now)...), builderEvents(done, done, now)...))
	want := strings.Join([]string{
		"builder info building the fleet at bbbbbbb",
		"builder ok built desk at bbbbbbb; it can deploy",
		"builder error build of laptop failed at bbbbbbb: error: kaboom",
		"builder error built tv at bbbbbbb but could not publish built/tv",
	}, "\n")
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
