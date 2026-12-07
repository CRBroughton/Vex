package fleet

import (
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

func TestMachineSources(t *testing.T) {
	f := loadTest(t, map[string]string{
		"hosts/desk/vex.json": `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "users": ["ada"],
			"modules": {"tailscale": {}, "git": {"userEmail": "ada@work"}, "niri": false}}`,
		"users/ada/vex.json": goodUser,
	})
	c := testCatalog(t)
	got := map[string]Entry{}
	for _, e := range Machine(f, c, "desk") {
		got[e.Module.Name] = e
	}
	want := map[string]Source{"tailscale": OnHost, "git": Changed, "niri": OffHere, "server": Off}
	for name, src := range want {
		if got[name].Source != src {
			t.Errorf("%s: source %d, want %d", name, got[name].Source, src)
		}
	}
	if _, listed := got["agent"]; listed {
		t.Error("the agent is listed")
	}
	if _, listed := got["core"]; listed {
		t.Error("an always-on module is listed")
	}
	if g := got["git"]; g.User != "ada" || g.Opts.String("userName") != "Ada" || g.Opts.String("userEmail") != "ada@work" {
		t.Errorf("git: %+v %s", g, jsonx.Marshal(g.Opts))
	}

	home := f.HomeModules("desk", "ada", c)
	if strings.Join(home.Keys(), ",") != "git" {
		t.Fatalf("ada on desk runs %v; niri is off there", home.Keys())
	}
	if problems := Check(f, c); len(problems) > 0 {
		t.Fatalf("problems: %v", problems)
	}
}

func TestMachineEdits(t *testing.T) {
	f := loadTest(t, map[string]string{"hosts/desk/vex.json": goodHost, "users/ada/vex.json": goodUser})
	host := Target{"host", "desk"}
	entry := func(name string) string {
		v, ok := f.Hosts["desk"].Doc.Object("modules").Get(name)
		if !ok {
			return "absent"
		}
		return strings.Join(strings.Fields(string(jsonx.Marshal(v))), " ")
	}
	steps := []struct {
		e    Edit
		want string
	}{
		// Off on this machine only: ada keeps niri elsewhere.
		{Edit{Op: "remove", Target: host, Module: "niri"}, "false"},
		// Back to her default.
		{Edit{Op: "add", Target: host, Module: "niri"}, "absent"},
		// Options for this machine, over the default.
		{Edit{Op: "set", Target: host, Module: "git", Path: []string{"userEmail"}, Value: "ada@work"}, `{ "userEmail": "ada@work" }`},
		// Unsetting the last one leaves nothing over the default.
		{Edit{Op: "unset", Target: host, Module: "git", Path: []string{"userEmail"}}, "absent"},
	}
	for _, s := range steps {
		if err := apply(t, f, s.e); err != nil {
			t.Fatalf("%s: %v", s.e.Message(), err)
		}
		if got := entry(s.e.Module); got != s.want {
			t.Fatalf("%s: entry %s, want %s", s.e.Message(), got, s.want)
		}
	}
	if !strings.Contains(read(t, f, "users/ada/vex.json"), `"niri"`) {
		t.Fatal("turning niri off on desk changed ada's defaults")
	}

	if err := apply(t, f, Edit{Op: "remove", Target: host, Module: "niri"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		e    Edit
		want string
	}{
		{Edit{Op: "remove", Target: host, Module: "niri"}, "niri is already off on desk"},
		{Edit{Op: "set", Target: host, Module: "niri", Path: []string{"enable"}, Value: true}, "niri is off on desk; turn it back on first"},
	} {
		if err := apply(t, f, tc.e); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.e.Message(), tc.want, err)
		}
	}
}

func TestMachineProblems(t *testing.T) {
	c := testCatalog(t)
	f := loadTest(t, map[string]string{
		"hosts/desk/vex.json": `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "users": ["ada"],
			"modules": {"git": false, "niri": false, "tailscale": {}}}`,
		"users/ada/vex.json": `{"modules": {"niri": {}}}`,
		"hosts/box/vex.json": `{"host": "box", "system": "x86_64-linux", "stateVersion": "25.05",
			"modules": {"git": {}}}`,
	})
	var got []string
	for _, p := range Check(f, c) {
		got = append(got, p.String())
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		`hosts/desk/vex.json: modules.git: false turns off a user's default, but no user of this host has "git" in their vex.json`,
		`hosts/box/vex.json: modules.git: "git" is a personal (Home Manager) module, and this host has no user with a users/<name>/vex.json to run it for`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if len(got) != 2 {
		t.Errorf("want 2 problems, got:\n%s", all)
	}
}
