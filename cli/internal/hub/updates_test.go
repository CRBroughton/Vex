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

func TestUpdatePreview(t *testing.T) {
	mf := newMachineFleet(t)
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	_ = os.WriteFile(filepath.Join(clone, "flake.nix"), []byte("{ inputs.vex.url = \"github:o/vex\"; outputs = _: {}; }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(clone, "flake.lock"), []byte(lockWith("a", 1764460800, "sha256-old")), 0o644)
	git(t, clone, "add", "flake.nix", "flake.lock")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "✨ feat: flake")
	git(t, clone, "push", "-q", "origin", "main")
	main := git(t, clone, "rev-parse", "HEAD")
	builder := t.TempDir()
	mf.h.BuilderStatus = filepath.Join(builder, "status.json")
	newLock := lockWith("b", 1765065600, "sha256-new")
	mf.h.Command = func(name string, args ...string) *exec.Cmd {
		return exec.Command("sh", "-c", "cat > flake.lock <<'EOF'\n"+newLock+"\nEOF")
	}
	preview := func(rev string, hosts string) {
		_ = os.WriteFile(filepath.Join(builder, "preview.json"), []byte(`{"rev": "`+rev+`", "running": false, "finishedAt": "2026-12-08T03:14:00Z", "hosts": `+hosts+`}`), 0o644)
	}
	events := func() string {
		var out []string
		for _, e := range mf.h.Store.Events(50) {
			out = append(out, e.Text)
		}
		return strings.Join(out, "\n")
	}

	// Found, it is a commit on vex/update only, and the builder is asked for it.
	msg, err := mf.h.CheckUpdates("craig <c@f>")
	if err != nil || !strings.Contains(msg, "the server builds it for every machine") {
		t.Fatal(msg, err)
	}
	p := mf.h.Store.Updates().Pending
	if p == nil || p.Rev == "" {
		t.Fatalf("%+v", p)
	}
	if got := git(t, mf.origin, "rev-parse", "vex/update"); got != p.Rev {
		t.Fatalf("vex/update %s, want %s", got, p.Rev)
	}
	if got := git(t, mf.origin, "rev-parse", "main"); got != main {
		t.Fatal("main moved before the OK")
	}
	if got := git(t, mf.origin, "log", "-1", "--format=%P %s %an", p.Rev); got != main+" ⬆️ chore: update nixpkgs, vex craig" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(mf.h.Store.PreviewFile()); strings.TrimSpace(string(b)) != p.Rev {
		t.Fatalf("preview request %q", b)
	}

	// The preview fails on one machine: the feed says so, nothing applies.
	preview(p.Rev, `{"server": {"result": "built", "packages": 3}, "laptop": {"result": "failed", "log": ["error: boom"]}, "mac": {"result": "skipped"}}`)
	if err := mf.h.updateTick(); err != nil {
		t.Fatal(err)
	}
	if e := events(); !strings.Contains(e, "the update builds on 1 of 2 machines; not on laptop; it waits for an OK") {
		t.Fatal(e)
	}
	if !mf.h.Store.Updates().Pending.Previewed {
		t.Fatal("not marked previewed")
	}

	// Applied, main becomes the very commit that was built.
	if _, err := mf.h.ApplyUpdate("ada <ada@f>"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, mf.origin, "rev-parse", "main"); got != p.Rev {
		t.Fatalf("main %s, want the previewed %s", got, p.Rev)
	}
	if _, err := os.Stat(mf.h.Store.PreviewFile()); err == nil {
		t.Fatal("preview request left")
	}
	if e := events(); !strings.Contains(e, "ada: applied the update: update nixpkgs, vex") {
		t.Fatal(e)
	}

	// With then: apply, the schedule's update applies once it builds everywhere.
	if r, err := mf.h.SetUpdates(UpdateSettings{Every: "day", At: "03:00", Then: "apply"}, "craig <c@f>"); err != nil || r.Error != "" {
		t.Fatal(err, r)
	}
	newLock = lockWith("c", 1765152000, "sha256-newer")
	if _, err := mf.h.CheckUpdates(""); err != nil {
		t.Fatal(err)
	}
	p = mf.h.Store.Updates().Pending
	if p == nil || git(t, mf.origin, "log", "-1", "--format=%an", p.Rev) != "vex" {
		t.Fatalf("%+v", p)
	}
	before := git(t, mf.origin, "rev-parse", "main")
	if err := mf.h.updateTick(); err != nil || git(t, mf.origin, "rev-parse", "main") != before {
		t.Fatal("applied before the preview", err)
	}
	preview(p.Rev, `{"server": {"result": "built"}, "laptop": {"result": "held"}}`)
	if err := mf.h.updateTick(); err != nil {
		t.Fatal(err)
	}
	if got := git(t, mf.origin, "rev-parse", "main"); got != p.Rev {
		t.Fatalf("not applied: main %s", got)
	}
	if e := events(); !strings.Contains(e, "the update builds on every machine (1)") {
		t.Fatal(e)
	}

	// Main moved after the check (another commit): the lock is still
	// applied, as a new commit.
	newLock = lockWith("d", 1765238400, "sha256-x")
	if _, err := mf.h.CheckUpdates("craig <c@f>"); err != nil {
		t.Fatal(err)
	}
	git(t, clone, "pull", "-q", "--rebase")
	_ = os.WriteFile(filepath.Join(clone, "notes.txt"), []byte("hi\n"), 0o644)
	git(t, clone, "add", "notes.txt")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "📝 docs: notes")
	git(t, clone, "push", "-q", "origin", "main")
	r, err := mf.h.ApplyUpdate("craig <c@f>")
	if err != nil {
		t.Fatal(err)
	}
	p = &PendingUpdate{Rev: git(t, mf.origin, "rev-parse", "vex/update")}
	if got := git(t, mf.origin, "log", "-1", "--format=%s %an|%P", "main"); got != "⬆️ chore: update nixpkgs, vex craig|"+git(t, clone, "rev-parse", "HEAD") || r.Rev == p.Rev {
		t.Fatal(got)
	}
}

func TestPreviewCount(t *testing.T) {
	p := &Preview{Hosts: map[string]PreviewHost{"a": {Result: "built"}, "b": {Result: "failed"}, "c": {Result: "held"}, "d": {Result: "skipped"}, "e": {Result: "building"}}}
	if b, f, n := p.Count(); b != 1 || f != 1 || n != 3 {
		t.Fatal(b, f, n)
	}
	if p.Done() {
		t.Fatal("done")
	}
}
