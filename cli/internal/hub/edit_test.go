package hub

import (
	"context"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// An edit sent over the socket is published by the hub, keeps the
// option order it was sent with, and lands in the activity feed.
func TestEditsOverTheSocket(t *testing.T) {
	cat, err := catalog.Load("../fleet/testdata/modules", "../../../schema")
	if err != nil {
		t.Fatal(err)
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, ".", "init", "-q", "--bare", "-b", "main", origin)
	seed := t.TempDir()
	if err := os.MkdirAll(filepath.Join(seed, "hosts/desk"), 0o755); err != nil {
		t.Fatal(err)
	}
	host := `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "modules": {}}`
	if err := os.WriteFile(filepath.Join(seed, "hosts/desk/vex.json"), []byte(host), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, seed, "init", "-q", "-b", "main")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-qm", "init")
	git(t, seed, "push", "-q", origin, "main")

	short, err := os.MkdirTemp("", "vexhub") // unix socket paths are short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	store := Store{Dir: t.TempDir()}
	env := []string{"GIT_COMMITTER_NAME=vex", "GIT_COMMITTER_EMAIL=vex@hub"}
	h := &Hub{Store: store, Repo: gitrepo.Repo{Dir: store.RepoDir(), Env: env}, RepoURL: origin,
		Log: log.New(io.Discard, "", 0)}
	if err := h.Sync(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(short, "hub.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.ServeEdits(ctx, socket, cat) }()
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	opts, _ := fleet.ParseAssignments([]string{"cache.signKeyFile=/run/k", "cache.port=5001"})
	resp, err := SendEdit(socket, EditRequest{
		Edit:   fleet.Edit{Op: "add", Target: fleet.Target{Kind: "host", Name: "desk"}, Module: "server", Value: opts},
		Author: "ada <ada@fleet>",
	})
	if err != nil || resp.Error != "" {
		t.Fatalf("%v %+v", err, resp)
	}
	if head := git(t, origin, "rev-parse", "main"); head != resp.Rev {
		t.Fatalf("origin main %s, hub said %s", head, resp.Rev)
	}
	file := git(t, origin, "show", "main:hosts/desk/vex.json")
	if !strings.Contains(file, "\"signKeyFile\": \"/run/k\",\n        \"port\": 5001") {
		t.Fatalf("option order or number lost:\n%s", file)
	}
	if got := git(t, origin, "log", "-1", "--format=%an|%cn|%s", "main"); got != "ada|vex|✨ feat: add server to desk" {
		t.Fatalf("commit: %s", got)
	}
	if got := texts(store.Events(1)); got != "desk info ada: add server to desk ("+resp.Rev[:7]+")" {
		t.Fatalf("event: %s", got)
	}

	resp, err = SendEdit(socket, EditRequest{Edit: fleet.Edit{Op: "add", Target: fleet.Target{Kind: "host", Name: "desk"}, Module: "nope"}})
	if err != nil || !resp.UserError || !strings.Contains(resp.Error, `unknown module "nope"`) {
		t.Fatalf("want a user error, got %v %+v", err, resp)
	}
}
