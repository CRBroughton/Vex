package scaffold

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const devenv = `{ pkgs, ... }:
{
  languages.go.enable = true;

  # VEX:PRECOMMIT-START
  git-hooks.hooks = {
    gofmt.enable = true;
  };
  # VEX:PRECOMMIT-END

  # VEX:EXTRA-SERVICES
}
`

func TestTailor(t *testing.T) {
	tests := []struct {
		name string
		in   Answers
		want string
	}{
		{"nothing", Answers{}, `{ pkgs, ... }:
{
  languages.go.enable = true;


}
`},
		{"precommit only", Answers{Precommit: true}, `{ pkgs, ... }:
{
  languages.go.enable = true;

  git-hooks.hooks = {
    gofmt.enable = true;
  };

}
`},
		{"everything", Answers{Postgres: true, Redis: true, Precommit: true}, `{ pkgs, ... }:
{
  languages.go.enable = true;

  git-hooks.hooks = {
    gofmt.enable = true;
  };

  services.redis.enable = true;
  services.postgres.enable = true;
}
`},
		{"postgres", Answers{Postgres: true}, `{ pkgs, ... }:
{
  languages.go.enable = true;


  services.postgres.enable = true;
}
`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Tailor(devenv, tt.in); got != tt.want {
				t.Errorf("Tailor() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestPrompterAnswers(t *testing.T) {
	tests := []struct {
		input string
		want  Answers
	}{
		{"\n\n\n", Answers{Precommit: true}},
		{"y\nYes\nn\n", Answers{Postgres: true, Redis: true}},
		{"no\nyep\nNope", Answers{Redis: true}},
		{"Y\nx\nY\n", Answers{Postgres: true, Precommit: true}},
	}
	for _, tt := range tests {
		var out bytes.Buffer
		got, err := NewPrompter(strings.NewReader(tt.input), &out, false).Ask()
		if err != nil {
			t.Fatalf("%q: %v", tt.input, err)
		}
		if got != tt.want {
			t.Errorf("%q: got %+v, want %+v", tt.input, got, tt.want)
		}
		if out.Len() != 0 {
			t.Errorf("%q: prompts shown without a terminal: %q", tt.input, out.String())
		}
	}
	if _, err := NewPrompter(strings.NewReader("y\n"), &bytes.Buffer{}, false).Ask(); err == nil {
		t.Error("expected an error when input ends early")
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	tpl := filepath.Join(dir, "go")
	for path, body := range map[string]string{
		"devenv.nix":   devenv,
		"justfile":     "run:\n\tgo run .\n",
		"src/main.txt": "hello\n",
	} {
		p := filepath.Join(tpl, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	// Like the Nix store: read-only directories.
	for _, d := range []string{filepath.Join(tpl, "src"), tpl} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Chmod(filepath.Join(tpl, "src"), 0o755)
		os.Chmod(tpl, 0o755)
	})
	return dir
}

type fixed Answers

func (f fixed) Ask() (Answers, error) { return Answers(f), nil }

func TestNew(t *testing.T) {
	templates := fixture(t)
	target := filepath.Join(t.TempDir(), "proj")
	var stdout, stderr bytes.Buffer
	err := New(Options{
		TemplatesDir: templates, Template: "go", Dir: target,
		Prompter: fixed{Redis: true, Precommit: true},
		Stdout:   &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}

	nix, err := os.ReadFile(filepath.Join(target, "devenv.nix"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(nix), "services.redis.enable = true;") || strings.Contains(string(nix), "VEX:") {
		t.Errorf("devenv.nix not tailored:\n%s", nix)
	}
	for _, p := range []string{"justfile", "src/main.txt", "src"} {
		info, err := os.Stat(filepath.Join(target, p))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Errorf("%s not owner-writable: %v", p, info.Mode())
		}
	}
	if !strings.Contains(stdout.String(), "vex: wrote 'go' template to "+target) {
		t.Errorf("stdout: %q", stdout.String())
	}
}

func TestNewErrors(t *testing.T) {
	templates := fixture(t)
	err := New(Options{TemplatesDir: templates, Template: "rust", Dir: t.TempDir(), Prompter: fixed{}})
	var unknown UnknownTemplateError
	if !errors.As(err, &unknown) || unknown.Name != "rust" {
		t.Errorf("got %v, want UnknownTemplateError", err)
	}
	if _, err := List(""); err == nil {
		t.Error("List(\"\") should fail")
	}
}

func TestNewWithoutDevenv(t *testing.T) {
	templates := fixture(t)
	var stdout, stderr bytes.Buffer
	err := New(Options{
		TemplatesDir: templates, Template: "empty", Dir: t.TempDir(),
		Prompter: fixed{}, Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "skipping interactive setup") {
		t.Errorf("stderr: %q", stderr.String())
	}
}
