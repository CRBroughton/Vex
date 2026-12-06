// Package scaffold implements `vex new`: copy a devenv project template and
// tailor its devenv.nix from a few questions.
package scaffold

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Markers in a template's devenv.nix.
const (
	markerPrecommitStart = "# VEX:PRECOMMIT-START"
	markerPrecommitEnd   = "# VEX:PRECOMMIT-END"
	markerExtraServices  = "# VEX:EXTRA-SERVICES"
)

// UnknownTemplateError is returned for a template name not in the templates
// directory.
type UnknownTemplateError struct{ Name string }

func (e UnknownTemplateError) Error() string {
	return fmt.Sprintf("unknown template '%s'", e.Name)
}

// List returns the template names in dir, sorted.
func List(dir string) ([]string, error) {
	if dir == "" {
		return nil, errors.New("no templates directory (set VEX_TEMPLATES)")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading templates: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Answers are the choices that tailor devenv.nix.
type Answers struct {
	Postgres  bool
	Redis     bool
	Precommit bool
}

// Prompter asks the setup questions.
type Prompter interface {
	Ask() (Answers, error)
}

// NewPrompter reads answers line by line from in. Questions are written to
// out only when show is true (in is a terminal).
func NewPrompter(in io.Reader, out io.Writer, show bool) Prompter {
	return &linePrompter{in: bufio.NewReader(in), out: out, show: show}
}

type linePrompter struct {
	in   *bufio.Reader
	out  io.Writer
	show bool
}

func (p *linePrompter) line(question string) (string, error) {
	if p.show {
		fmt.Fprint(p.out, question)
	}
	s, err := p.in.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && s != "") {
		return "", fmt.Errorf("reading answer: %w", err)
	}
	return strings.TrimRight(s, "\r\n"), nil
}

func (p *linePrompter) Ask() (Answers, error) {
	postgres, err := p.line("Do you need a database (postgres)? [y/N] ")
	if err != nil {
		return Answers{}, err
	}
	redis, err := p.line("Do you need Redis? [y/N] ")
	if err != nil {
		return Answers{}, err
	}
	precommit, err := p.line("Do you want pre-commit hooks? [Y/n] ")
	if err != nil {
		return Answers{}, err
	}
	return Answers{
		Postgres:  startsWith(postgres, 'y'),
		Redis:     startsWith(redis, 'y'),
		Precommit: !startsWith(precommit, 'n'),
	}, nil
}

func startsWith(s string, c byte) bool {
	return s != "" && (s[0] == c || s[0] == c-'a'+'A')
}

// Options configure New.
type Options struct {
	TemplatesDir string
	Template     string
	Dir          string
	Prompter     Prompter
	Stdout       io.Writer
	Stderr       io.Writer
}

// New copies the template into Dir (merging into an existing directory) and
// tailors its devenv.nix.
func New(o Options) error {
	names, err := List(o.TemplatesDir)
	if err != nil {
		return err
	}
	if i := sort.SearchStrings(names, o.Template); i == len(names) || names[i] != o.Template {
		return UnknownTemplateError{Name: o.Template}
	}

	if err := copyTree(filepath.Join(o.TemplatesDir, o.Template), o.Dir); err != nil {
		return err
	}

	devenvNix := filepath.Join(o.Dir, "devenv.nix")
	if _, err := os.Stat(devenvNix); err != nil {
		fmt.Fprintf(o.Stderr, "warning: %s not found, skipping interactive setup\n", devenvNix)
		fmt.Fprintf(o.Stdout, "vex: wrote '%s' template to %s\n", o.Template, o.Dir)
		return nil
	}

	fmt.Fprintf(o.Stdout, "\nSetting up %s project in %s\n\n", o.Template, o.Dir)

	answers, err := o.Prompter.Ask()
	if err != nil {
		return err
	}

	src, err := os.ReadFile(devenvNix)
	if err != nil {
		return err
	}
	info, err := os.Stat(devenvNix)
	if err != nil {
		return err
	}
	if err := os.WriteFile(devenvNix, []byte(Tailor(string(src), answers)), info.Mode().Perm()); err != nil {
		return err
	}

	fmt.Fprintf(o.Stdout, "\nvex: wrote '%s' template to %s\n", o.Template, o.Dir)
	fmt.Fprintf(o.Stdout, "vex: run 'devenv shell' (or 'devenv allow' for auto-activation) inside %s to get started\n", o.Dir)
	return nil
}

// Tailor applies answers to a devenv.nix:
//   - pre-commit off drops the lines from the start marker to the end marker
//     inclusive; on keeps them and drops only the marker lines;
//   - each chosen service is enabled where the extra-services marker is
//     (Redis above Postgres), and the marker line is dropped.
func Tailor(src string, a Answers) string {
	lines := strings.SplitAfter(src, "\n")
	out := make([]string, 0, len(lines)+2)
	inPrecommit := false
	for _, l := range lines {
		if l == "" {
			continue
		}
		switch {
		case !inPrecommit && strings.Contains(l, markerPrecommitStart):
			inPrecommit = true
			continue
		case inPrecommit && strings.Contains(l, markerPrecommitEnd):
			inPrecommit = false
			continue
		case inPrecommit && !a.Precommit:
			continue
		case strings.Contains(l, markerExtraServices):
			if a.Redis {
				out = append(out, "  services.redis.enable = true;\n")
			}
			if a.Postgres {
				out = append(out, "  services.postgres.enable = true;\n")
			}
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "")
}

// copyTree copies src into dst, creating dst if needed. Copied files and
// directories are made owner-writable: templates come from the read-only
// Nix store.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm() | 0o200
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, mode|0o700); err != nil {
				return err
			}
			return os.Chmod(target, mode|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		default:
			return copyFile(path, target, mode)
		}
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}
