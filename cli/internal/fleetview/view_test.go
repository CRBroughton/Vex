package fleetview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

const (
	oldRev = "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newRev = "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var now = time.Date(2026, 12, 6, 22, 0, 0, 0, time.UTC)

func done(rev string) status.Deployment {
	return status.Deployment{Commit: rev, Status: "done", Operation: "switch"}
}

func comin(d status.Deployment) *status.Comin {
	return &status.Comin{Deployment: d, Generation: status.Generation{Commit: d.Commit, EvalStatus: "evaluated", BuildStatus: "built"}}
}

func TestStates(t *testing.T) {
	cases := []struct {
		name    string
		report  *status.Report
		age     time.Duration
		build   *hub.BuilderHost
		state   State
		summary string
	}{
		{"never reported", nil, 0, nil, Offline, "has never reported (set vex.agent.hubUrl)"},
		{"silent", &status.Report{Comin: comin(done(newRev))}, 5 * time.Minute, nil, Offline, "offline: last report 5m ago"},
		{"up to date", &status.Report{Comin: comin(done(newRev))}, 0, nil, OK, "up to date at 2222222"},
		{"switching", &status.Report{Comin: &status.Comin{Deploying: true,
			Deployment: status.Deployment{Commit: newRev, Status: "running", Operation: "switch"}}}, 0, nil, Busy, "switching to 2222222"},
		{"deploy failed", &status.Report{Comin: &status.Comin{
			Generation: status.Generation{Commit: newRev, EvalStatus: "evaluated", BuildStatus: "built"},
			Deployment: status.Deployment{Commit: newRev, Status: "failed", Error: "switch-to-configuration exited 4\nmore"}},
			History: []status.Deployment{done(oldRev)}}, 0, nil, Failed, "deploy of 2222222 failed: switch-to-configuration exited 4"},
		{"failed units", &status.Report{Comin: comin(done(newRev)), FailedUnits: []string{"foo.service"}}, 0, nil, Failed, "failed units: foo.service"},
		{"server building", &status.Report{Comin: comin(done(oldRev))}, 0,
			&hub.BuilderHost{Rev: newRev, Result: "building"}, Waiting, "the server is building 2222222"},
		{"built, about to deploy", &status.Report{Comin: comin(done(oldRev))}, 0,
			&hub.BuilderHost{Rev: newRev, Result: "published"}, Waiting, "built 2222222; deploying within a minute"},
		{"server build failed", &status.Report{Comin: comin(done(oldRev))}, 0,
			&hub.BuilderHost{Rev: newRev, Result: "failed"}, Failed, "the server could not build 2222222; still on 1111111"},
		{"newest commit builds the running system: comin skips it", &status.Report{Comin: &status.Comin{
			Generation: status.Generation{Commit: newRev, EvalStatus: "evaluated", BuildStatus: "built", OutPath: "/nix/store/same"},
			Deployment: status.Deployment{Commit: oldRev, Status: "done", OutPath: "/nix/store/same"}}}, 0,
			&hub.BuilderHost{Rev: newRev, Result: "published"}, OK, "up to date at 2222222"},
		{"newest commit builds a new system: not yet deployed", &status.Report{Comin: &status.Comin{
			Generation: status.Generation{Commit: newRev, EvalStatus: "evaluated", BuildStatus: "built", OutPath: "/nix/store/new"},
			Deployment: status.Deployment{Commit: oldRev, Status: "done", OutPath: "/nix/store/old"}}}, 0,
			&hub.BuilderHost{Rev: newRev, Result: "published"}, Waiting, "built 2222222; deploying within a minute"},
		{"needs reboot", &status.Report{Comin: comin(done(newRev)), NeedsReboot: true}, 0, nil, Attention, "needs a reboot"},
		{"comin down", &status.Report{CominError: "comin: connection refused"}, 0, nil, Failed, "comin is not answering: comin: connection refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := hub.Store{Dir: t.TempDir()}
			if tc.report != nil {
				tc.report.Host = "desk"
				writeJSON(t, filepath.Join(store.Dir, "reports", "desk.json"), hub.Stored{Report: tc.report, ReceivedAt: now.Add(-tc.age)})
			} else {
				// Known from the repo only.
				if err := os.MkdirAll(filepath.Join(store.RepoDir(), "hosts", "desk"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(store.RepoDir(), "hosts", "desk", "host-key.pub"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			b := hub.Builder{Main: newRev, Hosts: map[string]hub.BuilderHost{}}
			if tc.build != nil {
				b.Hosts["desk"] = *tc.build
			}
			builder := filepath.Join(t.TempDir(), "status.json")
			writeJSON(t, builder, b)

			v := Build(Source{Store: store, BuilderStatus: builder}, now)
			if len(v.Hosts) != 1 {
				t.Fatalf("hosts: %+v", v.Hosts)
			}
			h := v.Hosts[0]
			if h.State != tc.state || h.Summary != tc.summary {
				t.Fatalf("got %s %q, want %s %q", h.State.Name(), h.Summary, tc.state.Name(), tc.summary)
			}
		})
	}
}

func TestVisibility(t *testing.T) {
	store := hub.Store{Dir: t.TempDir()}
	for _, h := range []string{"desk", "server"} {
		writeJSON(t, filepath.Join(store.Dir, "reports", h+".json"), hub.Stored{Report: &status.Report{Host: h}, ReceivedAt: now})
	}
	v := Build(Source{Store: store, CanSee: func(h string) bool { return h == "desk" }}, now)
	if len(v.Hosts) != 1 || v.Hosts[0].Name != "desk" {
		t.Fatalf("a person saw a host they may not: %+v", v.Hosts)
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJoining(t *testing.T) {
	cases := []struct {
		name     string
		progress hub.Progress
		reported time.Duration // ago; 0: never
		state    State
		summary  string
	}{
		{"installing", hub.Progress{Step: "Install NixOS", Time: now.Add(-time.Minute)}, 0, Busy, "joining: Install NixOS"},
		{"stopped", hub.Progress{Step: "Boot installer", Failed: true, Time: now.Add(-time.Minute)}, 0, Failed, "join stopped at: Boot installer"},
		{"reported since", hub.Progress{Step: "Wait for its first report", Time: now.Add(-time.Minute)}, time.Second, OK, "up to date at 2222222"},
		{"abandoned long ago", hub.Progress{Step: "Boot installer", Time: now.Add(-3 * time.Hour)}, 0, Offline, "has never reported (set vex.agent.hubUrl)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := hub.Store{Dir: t.TempDir()}
			_ = os.MkdirAll(filepath.Join(store.RepoDir(), "hosts", "desk"), 0o755)
			_ = os.WriteFile(filepath.Join(store.RepoDir(), "hosts", "desk", "host-key.pub"), []byte("x"), 0o644)
			if tc.reported != 0 {
				writeJSON(t, filepath.Join(store.Dir, "reports", "desk.json"), hub.Stored{Report: &status.Report{Host: "desk", Comin: comin(done(newRev))}, ReceivedAt: now.Add(-tc.reported)})
			}
			if err := store.SaveProgress("desk", tc.progress); err != nil {
				t.Fatal(err)
			}
			builder := filepath.Join(t.TempDir(), "status.json")
			writeJSON(t, builder, hub.Builder{Main: newRev})
			h := Build(Source{Store: store, BuilderStatus: builder}, now).Hosts[0]
			if h.State != tc.state || h.Summary != tc.summary {
				t.Fatalf("got %s %q, want %s %q", h.State.Name(), h.Summary, tc.state.Name(), tc.summary)
			}
		})
	}
}

// A pinned machine is judged by its pin: rolled back and there is fine,
// even running the commit the builder made to go back.
func TestPinned(t *testing.T) {
	cases := []struct {
		name     string
		deployed status.Deployment
		state    State
		summary  string
	}{
		{"there, through the builder's commit", status.Deployment{Commit: "f00d", Message: "vex: desk runs " + oldRev, Status: "done"}, OK, "rolled back to " + oldRev[:7] + " by craig"},
		{"not there yet", done(newRev), Waiting, "going to " + oldRev[:7] + " (rolled back from " + newRev[:7] + " by craig)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := hub.Store{Dir: t.TempDir()}
			_ = os.MkdirAll(filepath.Join(store.RepoDir(), "hosts", "desk"), 0o755)
			_ = os.WriteFile(filepath.Join(store.RepoDir(), "hosts", "desk", "host-key.pub"), []byte("x"), 0o644)
			writeJSON(t, filepath.Join(store.RepoDir(), "pins.json"), map[string]hub.Pin{"desk": {Rev: oldRev, By: "craig", Note: "rolled back from " + newRev[:7]}})
			writeJSON(t, filepath.Join(store.Dir, "reports", "desk.json"), hub.Stored{Report: &status.Report{Host: "desk", Comin: comin(tc.deployed)}, ReceivedAt: now})
			builder := filepath.Join(t.TempDir(), "status.json")
			writeJSON(t, builder, hub.Builder{Main: newRev})
			h := Build(Source{Store: store, BuilderStatus: builder}, now).Hosts[0]
			if h.State != tc.state || h.Summary != tc.summary {
				t.Fatalf("got %s %q, want %s %q", h.State.Name(), h.Summary, tc.state.Name(), tc.summary)
			}
		})
	}
}

func TestWarnings(t *testing.T) {
	gb := int64(1 << 30)
	cases := []struct {
		name     string
		kind     string // modules: laptop
		report   *status.Report
		received time.Duration // before now
		health   *hub.HealthSettings
		state    State
		summary  string
		warnings int
	}{
		{"fine", "", &status.Report{Health: &status.Health{Disks: []status.Disk{{Mount: "/", Size: 100 * gb, Used: 50 * gb}}, MemTotal: 8 * gb, MemUsed: 2 * gb, Generations: 5}}, 0, nil, OK, "up to date at " + newRev[:7], 0},
		{"disk and generations", "", &status.Report{Health: &status.Health{Disks: []status.Disk{{Mount: "/", Size: 100 * gb, Used: 91 * gb}}, Generations: 41}}, 0, nil, Attention, "disk / 91% full", 2},
		{"a lower threshold", "", &status.Report{Health: &status.Health{Disks: []status.Disk{{Mount: "/", Size: 100 * gb, Used: 81 * gb}}}}, 0,
			&hub.HealthSettings{DiskPercent: 80, MemoryPercent: 90, Generations: 30, NotSeenServer: 60, NotSeenWorkstation: 600, BehindDays: 7}, Attention, "disk / 81% full", 1},
		{"memory", "", &status.Report{Health: &status.Health{MemTotal: 10 * gb, MemUsed: 95 * gb / 10}}, 0, nil, Attention, "memory 95% used", 1},
		{"new kernel", "", &status.Report{NeedsReboot: true, Health: &status.Health{Kernel: "6.12.10", Booted: "6.12.9"}}, 0, nil, Attention, "needs a reboot: kernel 6.12.9 → 6.12.10", 0},
		{"server gone an hour", "", &status.Report{}, 2 * time.Hour, nil, Offline, "not seen for 2h", 1},
		{"server gone 5 minutes", "", &status.Report{}, 5 * time.Minute, nil, Offline, "offline: last report 5m ago", 0},
		{"laptop asleep", "laptop", &status.Report{}, 5 * time.Hour, nil, Offline, "asleep or away: last seen 5h ago", 0},
		{"laptop gone for days", "laptop", &status.Report{}, 4 * 24 * time.Hour, nil, Offline, "not seen for 4d", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := hub.Store{Dir: t.TempDir()}
			_ = os.MkdirAll(filepath.Join(store.RepoDir(), "hosts", "desk"), 0o755)
			_ = os.WriteFile(filepath.Join(store.RepoDir(), "hosts", "desk", "host-key.pub"), []byte("x"), 0o644)
			mods := `{}`
			if tc.kind != "" {
				mods = `{"` + tc.kind + `": {}}`
			}
			_ = os.WriteFile(filepath.Join(store.RepoDir(), "hosts", "desk", "vex.json"), []byte(`{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.11", "modules": `+mods+`}`), 0o644)
			if tc.health != nil {
				writeJSON(t, filepath.Join(store.RepoDir(), "health.json"), tc.health)
			}
			r := tc.report
			r.Host, r.Comin = "desk", comin(done(newRev))
			writeJSON(t, filepath.Join(store.Dir, "reports", "desk.json"), hub.Stored{Report: r, ReceivedAt: now.Add(-tc.received)})
			builder := filepath.Join(t.TempDir(), "status.json")
			writeJSON(t, builder, hub.Builder{Main: newRev})
			h := Build(Source{Store: store, BuilderStatus: builder}, now).Hosts[0]
			if h.State != tc.state || h.Summary != tc.summary || len(h.Warnings) != tc.warnings {
				t.Fatalf("got %s %q %v, want %s %q (%d warnings)", h.State.Name(), h.Summary, h.Warnings, tc.state.Name(), tc.summary, tc.warnings)
			}
		})
	}
}
