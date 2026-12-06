// Package access reads fleet.json: who may `ssh vex@<server>`, and which
// hosts and users each person may see and change.
package access

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"golang.org/x/crypto/ssh"
)

// Person is one entry of fleet.json's people.
type Person struct {
	Name  string   `json:"-"`
	Keys  []string `json:"keys"`
	Hosts []string `json:"hosts"`
	Users []string `json:"users"`
	Email string   `json:"email"`
}

// File is fleet.json.
type File struct {
	People map[string]*Person `json:"people"`
}

var personName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Load reads <fleet>/fleet.json. A fleet without one lets nobody in.
func Load(fleetDir string) (*File, error) {
	data, err := os.ReadFile(filepath.Join(fleetDir, "fleet.json"))
	if os.IsNotExist(err) {
		return &File{People: map[string]*Person{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("fleet.json: %w", err)
	}
	if f.People == nil {
		f.People = map[string]*Person{}
	}
	for name, p := range f.People {
		if !personName.MatchString(name) {
			return nil, fmt.Errorf("fleet.json: person name %q must be lowercase letters, digits, - and _", name)
		}
		p.Name = name
	}
	return &f, nil
}

// Person returns a person by name.
func (f *File) Person(name string) (*Person, error) {
	p := f.People[name]
	if p == nil {
		return nil, fmt.Errorf("%q is not in fleet.json", name)
	}
	return p, nil
}

// AuthorizedKeys is what sshd's AuthorizedKeysCommand prints for the vex
// user: each key may only run `vex serve` as its person, with no shell,
// forwarding or agent, but with a terminal for the TUI.
func (f *File) AuthorizedKeys(vexPath string) []string {
	names := make([]string, 0, len(f.People))
	for n := range f.People {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		for _, k := range f.People[n].Keys {
			// Re-encoded from the parsed key: options or extra lines in
			// fleet.json (a second command=, say) never reach sshd.
			pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(k))
			if err != nil || len(strings.TrimSpace(string(rest))) > 0 {
				continue
			}
			key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
			out = append(out, fmt.Sprintf(`restrict,pty,command="%s serve --as %s" %s %s`, vexPath, n, key, n))
		}
	}
	return out
}

// Admin can see and change everything: hosts lists "*".
func (p *Person) Admin() bool { return slices.Contains(p.Hosts, "*") }

// CanSee reports whether the person may see a host.
func (p *Person) CanSee(host string) bool { return p.Admin() || slices.Contains(p.Hosts, host) }

// CanEdit reports whether the person may change a target.
func (p *Person) CanEdit(t fleet.Target) error {
	switch {
	case p.Admin():
		return nil
	case t.Kind == "host" && slices.Contains(p.Hosts, t.Name):
		return nil
	case t.Kind == "user" && slices.Contains(p.Users, t.Name):
		return nil
	}
	return fmt.Errorf("%s may not change %s (fleet.json)", p.Name, t)
}

// Author is the commit author for the person's edits.
func (p *Person) Author() string {
	email := p.Email
	if email == "" {
		email = p.Name + "@vex"
	}
	return fmt.Sprintf("%s <%s>", p.Name, email)
}
