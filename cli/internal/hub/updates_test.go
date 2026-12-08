package hub

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func lockWith(vexRev string, modified int64, nixpkgsHash string) string {
	return `{"nodes": {
  "nixpkgs": {"locked": {"narHash": "` + nixpkgsHash + `", "lastModified": 1764460800, "rev": "` + strings.Repeat("e", 40) + `", "type": "github"}},
  "root": {"inputs": {"vex": "vex"}},
  "vex": {"inputs": {"nixpkgs": "nixpkgs"}, "locked": {"narHash": "sha256-` + vexRev + `", "lastModified": ` + strconv.FormatInt(modified, 10) + `, "rev": "` + strings.Repeat(vexRev, 40)[:40] + `", "type": "github"}}
 }, "root": "root", "version": 7}`
}

func TestUpdates(t *testing.T) {
	mf := newMachineFleet(t)
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	_ = os.WriteFile(filepath.Join(clone, "flake.nix"), []byte("{ inputs.vex.url = \"github:o/vex\"; outputs = _: {}; }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(clone, "flake.lock"), []byte(lockWith("a", 1764460800, "sha256-old")), 0o644)
	git(t, clone, "add", "flake.nix", "flake.lock")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "✨ feat: flake")
	git(t, clone, "push", "-q", "origin", "main")
	pull := func() { git(t, clone, "pull", "-q", "--rebase") }

	// nix flake update, faked: vex moves to b, and nixpkgs with it.
	newLock := lockWith("b", 1765065600, "sha256-new")
	var gotArgs []string
	mf.h.Command = func(name string, args ...string) *exec.Cmd {
		gotArgs = append([]string{name}, args...)
		return exec.Command("sh", "-c", `cat > flake.lock <<'EOF'
`+newLock+`
EOF`)
	}
	send := func(req UpdatesRequest) EditResponse {
		t.Helper()
		req.Author = "craig <c@f>"
		r, err := SendUpdates(mf.socket, req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	if got := FlakeInputs(mf.h.Repo.Dir); len(got) != 0 {
		t.Fatalf("inputs before sync: %v", got)
	}
	r := send(UpdatesRequest{Op: "check"})
	if r.Error != "" || !strings.Contains(r.Message, "an update was found: nixpkgs, vex") {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "flake update --flake") {
		t.Fatalf("%v", gotArgs)
	}
	st := mf.h.Store.Updates()
	if st.Pending == nil || len(st.Pending.Changes) != 2 || st.Checking || st.LastCheck.IsZero() {
		t.Fatalf("%+v", st)
	}
	if c := st.Pending.Changes[1]; c.Describe() != "vex 2025-11-30 → 2025-12-07 (aaaaaaa → bbbbbbb)" {
		t.Fatal(c.Describe())
	}
	if got := FlakeInputs(mf.h.Repo.Dir); strings.Join(got, ",") != "vex" {
		t.Fatalf("inputs: %v", got)
	}

	// Applied, it is one commit of the new flake.lock.
	r = send(UpdatesRequest{Op: "apply"})
	if r.Error != "" || r.Rev == "" {
		t.Fatalf("%+v", r)
	}
	pull()
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "⬆️ chore: update nixpkgs, vex craig" {
		t.Fatal(msg)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "flake.lock")); strings.TrimSpace(string(b)) != newLock {
		t.Fatalf("%s", b)
	}
	if st := mf.h.Store.Updates(); st.Pending != nil || st.Applied == nil || st.Applied.By != "craig" {
		t.Fatalf("%+v", st)
	}
	if r := send(UpdatesRequest{Op: "apply"}); !strings.Contains(r.Error, "no update waiting") {
		t.Fatalf("%+v", r)
	}

	// Nothing new: nothing waits.
	r = send(UpdatesRequest{Op: "check"})
	if r.Error != "" || !strings.Contains(r.Message, "up to date") || mf.h.Store.Updates().Pending != nil {
		t.Fatalf("%+v", r)
	}

	// An update found before the lock changed another way is refused.
	newLock = lockWith("c", 1765152000, "sha256-newer")
	send(UpdatesRequest{Op: "check"})
	_ = os.WriteFile(filepath.Join(clone, "flake.lock"), []byte(lockWith("d", 1765152000, "sha256-x")), 0o644)
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "⬆️ chore: by hand")
	git(t, clone, "push", "-q", "origin", "main")
	if r := send(UpdatesRequest{Op: "apply"}); !strings.Contains(r.Error, "changed since") {
		t.Fatalf("%+v", r)
	}
	if r := send(UpdatesRequest{Op: "drop"}); r.Error != "" || mf.h.Store.Updates().Pending != nil {
		t.Fatalf("%+v", r)
	}

	// Settings are a commit; inputs must be the flake's.
	set := func(s UpdateSettings) EditResponse { return send(UpdatesRequest{Op: "settings", Settings: &s}) }
	if r := set(UpdateSettings{Every: "week", Day: "funday", At: "03:00", Then: "wait"}); !strings.Contains(r.Error, "which day") {
		t.Fatalf("%+v", r)
	}
	if r := set(UpdateSettings{Every: "day", At: "04:30", Inputs: []string{"nixpkgs"}, Then: "wait"}); !strings.Contains(r.Error, "no input \"nixpkgs\"") {
		t.Fatalf("%+v", r)
	}
	if r := set(UpdateSettings{Every: "month", Date: 3, At: "04:30", Inputs: []string{"vex"}, Then: "apply"}); r.Error != "" {
		t.Fatalf("%+v", r)
	}
	pull()
	if msg := git(t, clone, "log", "-1", "--format=%s"); msg != "⏰ chore: check for updates on the 3rd of every month at 04:30, then apply it by itself" {
		t.Fatal(msg)
	}
	if s := ReadUpdateSettings(clone); s.Every != "month" || s.Date != 3 || s.Inputs[0] != "vex" || s.Then != "apply" {
		t.Fatalf("%+v", s)
	}
	if r := set(UpdateSettings{Every: "month", Date: 3, At: "04:30", Inputs: []string{"vex"}, Then: "apply"}); r.Message != "nothing changed" {
		t.Fatalf("%+v", r)
	}

	// The schedule: due, it checks, and with then: apply, applies.
	newLock = lockWith("f", 1765238400, "sha256-newest")
	_ = mf.h.changeUpdates(func(st *UpdateState) {
		st.Since, st.LastCheck = time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Time{}
	})
	if err := mf.h.updateTick(); err != nil {
		t.Fatal(err)
	}
	pull()
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "⬆️ chore: update nixpkgs, vex vex" {
		t.Fatal(msg)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), " vex") || gotArgs[len(gotArgs)-1] != "vex" {
		t.Fatalf("only the chosen inputs: %v", gotArgs)
	}
	// Not due again until the next 3rd.
	gotArgs = nil
	if err := mf.h.updateTick(); err != nil || gotArgs != nil {
		t.Fatal("checked again", err)
	}

	// A failing nix says why.
	mf.h.Command = func(string, ...string) *exec.Cmd {
		return exec.Command("sh", "-c", "echo 'error: unable to download' >&2; exit 1")
	}
	r = send(UpdatesRequest{Op: "check"})
	if !strings.Contains(r.Error, "unable to download") || !strings.Contains(mf.h.Store.Updates().CheckError, "unable to download") {
		t.Fatalf("%+v", r)
	}
}

func TestUpdateSchedule(t *testing.T) {
	loc := time.UTC
	at := func(s string) time.Time { tm, _ := time.ParseInLocation("2006-01-02 15:04", s, loc); return tm }
	for _, c := range []struct {
		s          UpdateSettings
		from, want string
		says       string
	}{
		{UpdateSettings{Every: "day", At: "03:00"}, "2026-12-07 02:00", "2026-12-07 03:00", "every day at 03:00"},
		{UpdateSettings{Every: "day", At: "03:00"}, "2026-12-07 03:00", "2026-12-08 03:00", ""},
		{UpdateSettings{Every: "week", Day: "sunday", At: "03:00"}, "2026-12-07 16:00", "2026-12-13 03:00", "every Sunday at 03:00"},
		{UpdateSettings{Every: "week", Day: "monday", At: "18:30"}, "2026-12-07 16:00", "2026-12-07 18:30", ""},
		{UpdateSettings{Every: "week", Day: "monday", At: "03:00"}, "2026-12-07 16:00", "2026-12-14 03:00", ""},
		{UpdateSettings{Every: "month", Date: 1, At: "03:00"}, "2026-12-07 16:00", "2027-01-01 03:00", "on the 1st of every month at 03:00"},
		{UpdateSettings{Every: "month", Date: 22, At: "03:00"}, "2026-12-07 16:00", "2026-12-22 03:00", "on the 22nd of every month at 03:00"},
	} {
		if got := c.s.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%+v from %s: %s, want %s", c.s, c.from, got, c.want)
		}
		if c.says != "" && c.s.Describe() != c.says {
			t.Errorf("%q", c.s.Describe())
		}
	}
	if n := NextCheck(DefaultUpdates, UpdateState{}); n.Before(time.Now()) || n.After(time.Now().Add(8*24*time.Hour)) {
		t.Errorf("from nothing: %s", n)
	}
	if !(UpdateSettings{Every: "never"}).Next(time.Now()).IsZero() {
		t.Error("never is never")
	}
	if ReadUpdateSettings(t.TempDir()).Describe() != "every Sunday at 03:00" {
		t.Error("default")
	}
}
