package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/catalog"
)

// The real host/user schemas, and fixture modules.
func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Load("testdata/modules", "../../../schema")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const goodHost = `{
  "host": "desk",
  "system": "x86_64-linux",
  "stateVersion": "25.05",
  "users": [
    "ada"
  ],
  "modules": {
    "tailscale": {
      "authKeyFile": "/run/agenix/tailscale-key"
    },
    "server": {
      "cache": {
        "port": 5000,
        "signKeyFile": null
      },
      "builder": {
        "enable": false
      }
    }
  }
}
`

const goodUser = `{
  "modules": {
    "git": {
      "userName": "Ada"
    },
    "niri": {}
  }
}
`

func writeFleet(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func check(t *testing.T, files map[string]string) []string {
	t.Helper()
	f, err := Load(writeFleet(t, files))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range Check(f, testCatalog(t)) {
		out = append(out, p.String())
	}
	return out
}

func TestGoodFleet(t *testing.T) {
	problems := check(t, map[string]string{
		"hosts/desk/vex.json": goodHost,
		"users/ada/vex.json":  goodUser,
	})
	if len(problems) != 0 {
		t.Fatalf("want no problems, got:\n%s", strings.Join(problems, "\n"))
	}
}

func TestProblems(t *testing.T) {
	cases := []struct {
		name, host, user, want string
	}{
		{"unknown module with a hint", `"tailscle": {}`, "", `hosts/desk/vex.json: modules.tailscle: unknown module "tailscle" (did you mean "tailscale"?)`},
		{"false for a system module", `"tailscale": false`, "", `false only turns off a user's default on this machine; to turn "tailscale" off, remove it`},
		{"always-on module", `"core": {}`, "", `"core" is always on and cannot be listed`},
		{"unknown option with a hint", `"tailscale": {"authKeyFle": "x"}`, "", `modules.tailscale: unknown option "authKeyFle" (did you mean "authKeyFile"?)`},
		{"wrong type", `"tailscale": {"authKeyFile": 3}`, "", `modules.tailscale.authKeyFile: must be a string, not 3`},
		{"out of range", `"server": {"cache": {"port": 70000}}`, "", `modules.server.cache.port: must be at most 65535, not 70000`},
		{"not an integer", `"server": {"cache": {"port": 1.5}}`, "", `modules.server.cache.port: must be an integer, not 1.5`},
		{"anyOf", `"server": {"cache": {"signKeyFile": true}}`, "", `modules.server.cache.signKeyFile: must be a string or null, not true`},
		{"enum", `"server": {"builder": {"repo": "r", "operation": "reboot"}}`, "", `must be one of "switch", "boot", not "reboot"`},
		{"required when enabled", `"server": {"builder": {"enable": true}}`, "", `modules.server.builder: missing required "repo"`},
		{"nix-only option", `"server": {"extraPackages": ["hello"]}`, "", `modules.server.extraPackages: is a package and can only be set from Nix`},
		{"options not an object", `"tailscale": true`, "", `modules.tailscale: must be an object or false, not true`},
		{"nixos module for a user", "", `"tailscale": {}`, `users/ada/vex.json: modules.tailscale: "tailscale" is a NixOS module; list it in hosts/<name>/vex.json instead`},
		{"platform", "", `"niri": {}`, `users/ada/vex.json: modules.niri: "niri" does not support aarch64-linux (it runs on x86_64-linux)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			system := "x86_64-linux"
			if tc.name == "platform" {
				system = "aarch64-linux"
			}
			host := `{"host": "desk", "system": "` + system + `", "stateVersion": "25.05", "users": ["ada"], "modules": {` + tc.host + `}}`
			user := `{"modules": {` + tc.user + `}}`
			problems := check(t, map[string]string{"hosts/desk/vex.json": host, "users/ada/vex.json": user})
			for _, p := range problems {
				if strings.Contains(p, tc.want) {
					return
				}
			}
			t.Fatalf("want a problem containing\n  %s\ngot:\n  %s", tc.want, strings.Join(problems, "\n  "))
		})
	}
}

func TestFileProblems(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"bad JSON", map[string]string{"hosts/desk/vex.json": `{"host": `}, "hosts/desk/vex.json: not valid JSON"},
		{"host name mismatch", map[string]string{"hosts/desk/vex.json": `{"host": "other", "system": "x86_64-linux", "stateVersion": "25.05"}`}, `host: is "other" but the directory is hosts/desk`},
		{"missing field", map[string]string{"hosts/desk/vex.json": `{"host": "desk", "system": "x86_64-linux"}`}, `missing required "stateVersion"`},
		{"unknown top-level key", map[string]string{"hosts/desk/vex.json": `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "modlues": {}}`}, `unknown option "modlues" (did you mean "modules"?)`},
		{"missing user", map[string]string{"hosts/desk/vex.json": `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "users": ["bob"]}`}, `user "bob" has no users/bob/vex.json or default.nix`},
		{"duplicate key", map[string]string{"hosts/desk/vex.json": `{"host": "desk", "host": "desk"}`}, `duplicate key "host"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problems := check(t, tc.files)
			for _, p := range problems {
				if strings.Contains(p, tc.want) {
					return
				}
			}
			t.Fatalf("want a problem containing\n  %s\ngot:\n  %s", tc.want, strings.Join(problems, "\n  "))
		})
	}
}

func TestNixUserIsNotRequired(t *testing.T) {
	problems := check(t, map[string]string{
		"hosts/desk/vex.json":   `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "users": ["bob"]}`,
		"users/bob/default.nix": "{ }",
	})
	if len(problems) != 0 {
		t.Fatalf("want no problems, got %v", problems)
	}
}

func TestAccessFile(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOmGkFvCzjGh6M0wDqVNwvZpp0ijY6ZlFC8cLw7YBX0r"
	problems := check(t, map[string]string{
		"hosts/desk/vex.json": goodHost,
		"users/ada/vex.json":  goodUser,
		"fleet.json": `{"people": {
		  "ada": {"keys": ["` + key + `"], "hosts": ["*"]},
		  "sam": {"keys": ["` + key + `"], "hosts": ["desk", "laptop"], "users": ["bob"]},
		  "Eve": {"keys": ["not a key"], "hosts": []},
		  "kim": {"keys": [], "host": ["desk"]}
		}}`,
	})
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		`fleet.json: people.sam.hosts: no host "laptop" in hosts/`,
		`fleet.json: people.sam.users: no user "bob" in users/`,
		`fleet.json: people.Eve: "Eve": a person's name is lowercase`,
		`fleet.json: people.Eve.keys[0]: "not a key" does not match`,
		`fleet.json: people.kim: unknown option "host" (did you mean "hosts"?)`,
		`fleet.json: people.kim.keys: must not be empty`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "people.ada") {
		t.Errorf("ada is fine:\n%s", joined)
	}
}
