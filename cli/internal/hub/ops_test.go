package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOps(t *testing.T) {
	mf := newMachineFleet(t)
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	first := git(t, clone, "rev-parse", "HEAD")
	// A commit to go back from, and to revert.
	_ = os.WriteFile(filepath.Join(clone, "notes.txt"), []byte("hello\n"), 0o644)
	git(t, clone, "add", "notes.txt")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "✨ feat: add notes")
	git(t, clone, "push", "-q", "origin", "main")
	second := git(t, clone, "rev-parse", "HEAD")
	pull := func() { git(t, clone, "pull", "-q", "--rebase") }
	ops := func(req OpsRequest) EditResponse {
		t.Helper()
		req.Author = "craig <c@f>"
		r, err := SendOps(mf.socket, req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	if r := ops(OpsRequest{Op: "rollback", Host: "server", Rev: first[:7], From: second}); r.Error != "" {
		t.Fatal(r.Error)
	}
	pull()
	pins := ReadPins(clone)
	if p := pins["server"]; p.Rev != first || p.By != "craig" || p.Note != "rolled back from "+second[:7] || p.At.IsZero() {
		t.Fatalf("pins: %+v", pins)
	}
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "⏪ revert: roll server back to "+first[:7]+" craig" {
		t.Fatalf("commit: %q", msg)
	}
	if r := ops(OpsRequest{Op: "hold", Host: "server", Rev: second}); r.Error != "" {
		t.Fatal(r.Error)
	}
	pull()
	if p := ReadPins(clone)["server"]; p.Rev != second || p.Note != "held" {
		t.Fatalf("%+v", p)
	}
	if r := ops(OpsRequest{Op: "release", Host: "server"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	pull()
	if _, err := os.Stat(filepath.Join(clone, "pins.json")); err == nil {
		t.Fatal("pins.json stays with no pins")
	}

	refused := func(req OpsRequest, want string) {
		t.Helper()
		if r := ops(req); !r.UserError || !strings.Contains(r.Error, want) {
			t.Errorf("%+v: %+v, want %q", req, r, want)
		}
	}
	refused(OpsRequest{Op: "release", Host: "server"}, "not held")
	refused(OpsRequest{Op: "hold", Host: "nope", Rev: second}, "no machine nope")
	refused(OpsRequest{Op: "hold", Host: "server", Rev: "deadbeef"}, "no commit deadbeef")
	refused(OpsRequest{Op: "revert", Rev: first}, "first commit")

	// Revert: a new commit undoing one, for the whole fleet.
	if r := ops(OpsRequest{Op: "revert", Rev: second}); r.Error != "" {
		t.Fatal(r.Error)
	}
	pull()
	if _, err := os.Stat(filepath.Join(clone, "notes.txt")); err == nil {
		t.Fatal("the reverted file is still there")
	}
	if msg := git(t, clone, "log", "-1", "--format=%s"); msg != "⏪ revert: add notes ("+second[:7]+")" {
		t.Fatalf("commit: %q", msg)
	}
	refused(OpsRequest{Op: "revert", Rev: second}, "changes nothing now")

	// Retry asks the builder, through a file it watches.
	if r := ops(OpsRequest{Op: "retry"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if _, err := os.Stat(mf.h.Store.RetryFile()); err != nil {
		t.Fatal("no retry file")
	}
	if cs := Commits(clone, 2); len(cs) != 2 || !strings.HasPrefix(cs[0].Subject, "⏪ revert: add notes") || cs[0].Author != "craig" {
		t.Fatalf("commits: %+v", cs)
	}
}

func TestRunsCommit(t *testing.T) {
	rev := strings.Repeat("ab", 20)
	if got := RunsCommit("c0ffee", "vex: laptop runs "+rev); got != rev {
		t.Fatal(got)
	}
	if got := RunsCommit("c0ffee", "✨ feat: x"); got != "c0ffee" {
		t.Fatal(got)
	}
}

func TestFeedNamesTheCommitGoneBackTo(t *testing.T) {
	rev := strings.Repeat("ab", 20)
	if got := describe("3951ac0aaaaaaa", "vex: laptop runs "+rev); got != "abababa" {
		t.Fatal(got)
	}
}
