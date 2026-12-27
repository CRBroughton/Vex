package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// inLocal runs vex in a fresh directory with no fleet, as on a standalone
// machine, with commands faked by fake.
func inLocal(t *testing.T, fake func(name string, args ...string) (string, error)) func(args ...string) (string, string, int) {
	t.Helper()
	t.Setenv("VEX_MODULES", filepath.Join(repoRoot, "modules"))
	t.Setenv("VEX_SCHEMA", filepath.Join(repoRoot, "schema"))
	dir := t.TempDir()
	t.Chdir(dir)
	appliedPath = filepath.Join(dir, "applied.json")
	old := localRun
	localRun = func(_ bool, _ io.Writer, name string, args ...string) (string, error) { return fake(name, args...) }
	t.Cleanup(func() { localRun = old })
	return func(args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		code := run(args, strings.NewReader(""), &out, &errb)
		return out.String(), errb.String(), code
	}
}

// repoRoot is the vex repo, found before any test changes directory.
var repoRoot, _ = filepath.Abs("../../..")

func notGit(name string, args ...string) (string, error) {
	return "", os.ErrNotExist
}

func TestLocalEdits(t *testing.T) {
	vex := inLocal(t, notGit)
	mustRun := func(args ...string) string {
		t.Helper()
		out, errs, code := vex(args...)
		if code != 0 {
			t.Fatalf("vex %v: %d\n%s%s", args, code, out, errs)
		}
		return out
	}
	mustFail := func(want string, args ...string) {
		t.Helper()
		out, errs, code := vex(args...)
		if code == 0 || !strings.Contains(errs, want) {
			t.Fatalf("vex %v: want failure with %q, got %d\n%s%s", args, want, code, out, errs)
		}
	}

	mustFail("run vex init", "ls")
	mustRun("init")
	mustFail("already exists", "init")
	if out := mustRun("ls"); !strings.Contains(out, "no modules") {
		t.Fatalf("empty ls: %s", out)
	}

	mustFail("calendar needs usersFile", "add", "calendar")
	mustFail(`can't be used outside a fleet`, "add", "agent")
	mustFail(`did you mean "calendar"`, "add", "calender")
	mustRun("add", "calendar", "usersFile=/etc/radicale/users")
	mustFail("already on", "add", "calendar")
	mustRun("set", "calendar", "port=5233", "open=everywhere")
	mustFail("at most 65535", "set", "calendar.port", "99999")
	mustFail("must be one of", "set", "calendar.open", "nowhere")

	data, _ := os.ReadFile("vex.json")
	for _, want := range []string{`"usersFile": "/etc/radicale/users"`, `"port": 5233`, `"open": "everywhere"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("vex.json lacks %s:\n%s", want, data)
		}
	}

	out := mustRun("ls")
	if !strings.Contains(out, "calendar") || !strings.Contains(out, "pending") {
		t.Fatalf("ls before apply: %s", out)
	}
	// What the built system records (lib/standalone.nix).
	os.WriteFile(appliedPath, []byte(`{"modules":{"calendar":{"open":"everywhere","port":5233,"usersFile":"/etc/radicale/users"}}}`), 0o644)
	if out := mustRun("ls"); !strings.Contains(out, "applied") || strings.Contains(out, "pending") {
		t.Fatalf("ls after apply: %s", out)
	}

	if out := mustRun("inspect", "calendar"); !strings.Contains(out, "(required)") || !strings.Contains(out, "tailnet | everywhere") || !strings.Contains(out, "owns: services.radicale") {
		t.Fatalf("inspect: %s", out)
	}
	if out := mustRun("ls", "-a"); !regexp.MustCompile(`calendar +yes`).MatchString(out) || strings.Contains(out, "\nagent") || !strings.Contains(out, "in a fleet only: agent, desktop, server") {
		t.Fatalf("ls -a: %s", out)
	}

	mustRun("unset", "calendar.port")
	mustRun("rm", "calendar")
	if out := mustRun("ls"); !strings.Contains(out, "removing") {
		t.Fatalf("ls after rm: %s", out)
	}
}

func TestLocalApply(t *testing.T) {
	var ran []string
	vex := inLocal(t, func(name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		ran = append(ran, line)
		switch {
		case name == "git":
			return "", nil
		case name == "nix" && args[0] == "build":
			return "/nix/store/abc-nixos-system-box", nil
		case name == "nix" && args[0] == "store":
			return "radicale: ∅ → 3.5.4, +2.1 MiB", nil
		case name == "nix" && args[0] == "eval":
			return inspected, nil
		}
		return "", nil
	})
	os.WriteFile("flake.nix", []byte("{}"), 0o644)
	if _, errs, code := vex("init"); code != 0 {
		t.Fatal(errs)
	}
	// vex add looks for the machine's own setting of what calendar owns.
	out, _, _ := vex("add", "calendar", "usersFile=/etc/radicale/users", "--host=box")
	if !strings.Contains(out, "services.radicale.settings.server.hosts = [\"0.0.0.0:80\"]   (hosts/box/default.nix)") ||
		!strings.Contains(out, "calendar sets [\"0.0.0.0:5232\"]: these conflict") {
		t.Fatalf("add's overlap warning:\n%s", out)
	}

	ran = nil
	out, errs, code := vex("apply", "--dry", "--host=box")
	if !strings.Contains(out, "services.radicale.enable   false → true") || !strings.Contains(out, "these conflict") {
		t.Fatalf("apply --dry's settings and overlaps:\n%s", out)
	}
	if code != 0 {
		t.Fatalf("apply --dry: %d %s%s", code, out, errs)
	}
	dir, _ := os.Getwd()
	if !strings.Contains(strings.Join(ran, "\n"), "nix build --no-link --print-out-paths "+dir+`#nixosConfigurations."box".config.system.build.toplevel`) {
		t.Fatalf("build command: %v", ran)
	}
	if !strings.Contains(out, "radicale: ∅ → 3.5.4") || !strings.Contains(out, "dry run") {
		t.Fatalf("dry output: %s", out)
	}
	for _, c := range ran {
		if strings.Contains(c, "switch-to-configuration") {
			t.Fatalf("dry run switched: %v", ran)
		}
	}

	ran = nil
	out, errs, code = vex("apply", "--host=box")
	if code != 0 {
		t.Fatalf("apply: %d %s%s", code, out, errs)
	}
	all := strings.Join(ran, "\n")
	if !strings.Contains(all, "nix-env -p /nix/var/nix/profiles/system --set /nix/store/abc-nixos-system-box") ||
		!strings.Contains(all, "/nix/store/abc-nixos-system-box/bin/switch-to-configuration switch") {
		t.Fatalf("switch commands: %v", ran)
	}

	// An untracked vex.json: the flake couldn't read it.
	vex2 := inLocal(t, func(name string, args ...string) (string, error) {
		if name == "git" && args[2] == "ls-files" {
			return "", os.ErrNotExist
		}
		return "", nil
	})
	os.WriteFile("flake.nix", []byte("{}"), 0o644)
	vex2("init")
	if _, errs, code := vex2("apply"); code == 0 || !strings.Contains(errs, "git add vex.json") {
		t.Fatalf("untracked: %d %s", code, errs)
	}
}

func TestLocalInFleetRepo(t *testing.T) {
	vex := inLocal(t, notGit)
	os.Mkdir("hosts", 0o755)
	if _, errs, code := vex("ls"); code == 0 || !strings.Contains(errs, "fleet repo") {
		t.Fatalf("ls in a fleet repo: %d %s", code, errs)
	}
}

// inspected is what inspect.nix gives for a calendar on a machine that
// already sets Radicale's listen address itself.
const inspected = `{"changes":[{"module":"calendar","key":"services.radicale.enable","before":"false","after":"true"}],
"overlaps":[{"module":"calendar","option":"services.radicale.settings.server.hosts","file":"/nix/store/pamzib9dyc9whyyiri4v9xvh4x3j1fav-source/hosts/box/default.nix","value":"[\"0.0.0.0:80\"]","vex":"[\"0.0.0.0:5232\"]"}]}`
