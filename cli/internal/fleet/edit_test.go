package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

func loadTest(t *testing.T, files map[string]string) *Fleet {
	t.Helper()
	f, err := Load(writeFleet(t, files))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func read(t *testing.T, f *Fleet, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.Dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func apply(t *testing.T, f *Fleet, e Edit) error {
	t.Helper()
	file, err := e.Apply(f, testCatalog(t))
	if err != nil {
		return err
	}
	return f.Save(file)
}

func TestEdits(t *testing.T) {
	f := loadTest(t, map[string]string{"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser})
	host := Target{"host", "desk"}
	steps := []Edit{
		{Op: "set", Target: host, Module: "server", Path: []string{"cache", "port"}, Value: ParseValue("6000")},
		{Op: "unset", Target: host, Module: "server", Path: []string{"cache", "signKeyFile"}},
		{Op: "unset", Target: host, Module: "server", Path: []string{"builder", "enable"}},
		{Op: "remove", Target: host, Module: "tailscale"},
	}
	for _, e := range steps {
		if err := apply(t, f, e); err != nil {
			t.Fatalf("%s: %v", e.Message(), err)
		}
	}
	want := `{
  "host": "desk",
  "system": "x86_64-linux",
  "stateVersion": "25.05",
  "users": [
    "ada"
  ],
  "modules": {
    "server": {
      "cache": {
        "port": 6000
      }
    }
  }
}
`
	if got := read(t, f, "hosts/desk/vex.json"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}

	opts, _ := ParseAssignments([]string{"authKeyFile=/run/k"})
	if err := apply(t, f, Edit{Op: "add", Target: host, Module: "tailscale", Value: opts}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, f, "hosts/desk/vex.json"); !strings.Contains(got, `"tailscale": {
      "authKeyFile": "/run/k"
    }`) {
		t.Fatalf("add with options:\n%s", got)
	}
}

func TestRefusedEditsLeaveTheFile(t *testing.T) {
	f := loadTest(t, map[string]string{"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser})
	host := Target{"host", "desk"}
	cases := []struct {
		e    Edit
		want string
	}{
		{Edit{Op: "add", Target: host, Module: "tailscale"}, "tailscale is already on for desk"},
		{Edit{Op: "add", Target: host, Module: "tailscle"}, `unknown module "tailscle" (did you mean "tailscale"?)`},
		{Edit{Op: "add", Target: host, Module: "git"}, "git is already on for desk, from its user's defaults"},
		{Edit{Op: "add", Target: Target{"user", "ada"}, Module: "tailscale"}, `"tailscale" is a NixOS module`},
		{Edit{Op: "remove", Target: host, Module: "tailscle"}, `tailscle is not on for desk (did you mean "tailscale"?)`},
		{Edit{Op: "set", Target: host, Module: "server", Path: []string{"cache", "port"}, Value: ParseValue("big")}, `must be an integer, not "big"`},
		{Edit{Op: "set", Target: host, Module: "server", Path: []string{"cache", "prot"}, Value: ParseValue("1")}, `unknown option "prot" (did you mean "port"?)`},
		{Edit{Op: "set", Target: host, Module: "agent", Path: []string{"repo"}, Value: "x"}, "agent is not on for desk; add it first"},
		{Edit{Op: "set", Target: host, Module: "tailscale", Path: []string{"authKeyFile", "x"}, Value: true}, "tailscale.authKeyFile is not an option group"},
		{Edit{Op: "unset", Target: host, Module: "server", Path: []string{"builder", "repo"}}, "server.builder.repo is not set"},
	}
	for _, tc := range cases {
		err := apply(t, f, tc.e)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want error containing %q, got %v", tc.e.Message(), tc.want, err)
		}
	}
	if got := read(t, f, "hosts/desk/vex.json"); got != goodHost {
		t.Fatalf("a refused edit changed the file:\n%s", got)
	}
	// The in-memory fleet is unchanged too: a later edit still applies.
	if err := apply(t, f, Edit{Op: "remove", Target: host, Module: "server"}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveTarget(t *testing.T) {
	f := loadTest(t, map[string]string{
		"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser,
		"hosts/ada/vex.json": `{"host": "ada", "system": "x86_64-linux", "stateVersion": "25.05"}`,
	})
	for spec, want := range map[string]string{"desk": "host desk", "host:ada": "host ada", "user:ada": "user ada"} {
		got, err := f.ResolveTarget(spec)
		if err != nil || got.Kind+" "+got.Name != want {
			t.Errorf("%s: got %v %v, want %s", spec, got, err, want)
		}
	}
	for spec, want := range map[string]string{
		"ada":       "both a host and a user",
		"nope":      `no host or user "nope" (hosts: ada, desk; users: ada)`,
		"user:desk": `no user "desk"`,
		"pc:desk":   "say host:<name> or user:<name>",
	} {
		if _, err := f.ResolveTarget(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", spec, want, err)
		}
	}
}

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

// Publish retries on a concurrent push: both edits land, in order.
func TestPublishRetriesWhenTheRemoteMoved(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, ".", "init", "-q", "--bare", "-b", "main", origin)
	seed := loadTest(t, map[string]string{"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser}).Dir
	git(t, seed, "init", "-q", "-b", "main")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-qm", "init")
	git(t, seed, "push", "-q", origin, "main")

	clone := filepath.Join(t.TempDir(), "clone")
	git(t, ".", "clone", "-q", origin, clone)
	env := []string{"GIT_AUTHOR_NAME=vex", "GIT_AUTHOR_EMAIL=vex@server", "GIT_COMMITTER_NAME=vex", "GIT_COMMITTER_EMAIL=vex@server"}
	repo := gitrepo.Repo{Dir: clone, Env: env}

	// Someone else pushes between Publish's sync and its push: a pre-push
	// hook in the clone pushes a competing commit, once.
	other := filepath.Join(t.TempDir(), "other")
	git(t, ".", "clone", "-q", origin, other)
	hooks := t.TempDir()
	hook := "#!/bin/sh\n" +
		"[ -e \"$0.done\" ] && exit 0\n" +
		"touch \"$0.done\"\n" +
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\n" +
		"cd \"$OTHER\" && git pull -q && sed -i 's/\"port\": 5000/\"port\": 5001/' hosts/desk/vex.json && git commit -qam other && git push -q origin main\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, clone, "config", "core.hooksPath", hooks)
	repo.Env = append(repo.Env, "OTHER="+other)

	rev, err := Publish(repo, testCatalog(t), Edit{Op: "remove", Target: Target{"host", "desk"}, Module: "tailscale"}, "ada <ada@fleet>")
	if err != nil {
		t.Fatal(err)
	}
	log := git(t, origin, "log", "--format=%an|%s", "main")
	if !strings.HasPrefix(log, "ada|🔥 chore: remove tailscale from desk\nvex|other\nt|init") {
		t.Fatalf("unexpected history:\n%s", log)
	}
	if head := git(t, origin, "rev-parse", "main"); head != rev {
		t.Fatalf("pushed %s, origin main is %s", rev, head)
	}
	if got := read(t, &Fleet{Dir: clone}, "hosts/desk/vex.json"); !strings.Contains(got, `"port": 5001`) || strings.Contains(got, "tailscale") {
		t.Fatalf("the retry lost one of the two edits:\n%s", got)
	}

	// A refused edit is a UserError and pushes nothing.
	_, err = Publish(repo, testCatalog(t), Edit{Op: "add", Target: Target{"host", "desk"}, Module: "nope"}, "")
	if _, ok := err.(UserError); !ok {
		t.Fatalf("want a UserError, got %v", err)
	}
	if head := git(t, origin, "rev-parse", "main"); head != rev {
		t.Fatal("a refused edit pushed something")
	}
}

func TestTheAgentStays(t *testing.T) {
	f := loadTest(t, map[string]string{"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser})
	host := Target{"host", "desk"}
	if err := apply(t, f, Edit{Op: "add", Target: host, Module: "agent"}); err == nil || !strings.Contains(err.Error(), `missing required "repo"`) {
		t.Fatalf("agent without repo: %v", err)
	}
	opts, _ := ParseAssignments([]string{"repo=https://example.com/fleet.git"})
	if err := apply(t, f, Edit{Op: "add", Target: host, Module: "agent", Value: opts}); err != nil {
		t.Fatal(err)
	}
	err := apply(t, f, Edit{Op: "remove", Target: host, Module: "agent"})
	if err == nil || !strings.Contains(err.Error(), "agent is how desk gets its configuration") {
		t.Fatalf("removing the agent: %v", err)
	}
	if !strings.Contains(read(t, f, "hosts/desk/vex.json"), `"agent"`) {
		t.Fatal("the agent was removed")
	}
}
