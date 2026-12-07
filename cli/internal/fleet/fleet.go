// Package fleet reads a fleet repo's data (hosts/<name>/vex.json,
// users/<name>/vex.json), checks it against the module catalog, and edits it.
package fleet

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// File is one vex.json: its path relative to the fleet root and its
// parsed contents (nil when it failed to parse; see Err).
type File struct {
	Rel string
	Doc *jsonx.Object
	Err error
}

// Fleet is a fleet repo's data.
type Fleet struct {
	Dir   string
	Hosts map[string]*File // data hosts only (hosts/<name>/vex.json)
	Users map[string]*File // data users only (users/<name>/vex.json)
}

// Load reads every data host and data user under dir.
func Load(dir string) (*Fleet, error) {
	f := &Fleet{Dir: dir, Hosts: map[string]*File{}, Users: map[string]*File{}}
	if _, err := os.Stat(filepath.Join(dir, "hosts")); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s is not a fleet repo (no hosts/ directory)", dir)
	}
	for kind, into := range map[string]map[string]*File{"hosts": f.Hosts, "users": f.Users} {
		entries, err := os.ReadDir(filepath.Join(dir, kind))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			rel := filepath.Join(kind, e.Name(), "vex.json")
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
				continue
			}
			into[e.Name()] = f.read(rel)
		}
	}
	return f, nil
}

func (f *Fleet) read(rel string) *File {
	file := &File{Rel: rel}
	data, err := os.ReadFile(filepath.Join(f.Dir, rel))
	if err != nil {
		file.Err = err
		return file
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		file.Err = fmt.Errorf("not valid JSON: %w", err)
		return file
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		file.Err = fmt.Errorf("must be a JSON object, not %s", jsonx.TypeName(v))
		return file
	}
	file.Doc = o
	return file
}

// Save writes a file back in the canonical layout.
func (f *Fleet) Save(file *File) error {
	return os.WriteFile(filepath.Join(f.Dir, file.Rel), jsonx.Marshal(file.Doc), 0o644)
}

// HostNames returns the data hosts, sorted.
func (f *Fleet) HostNames() []string { return keys(f.Hosts) }

// UserNames returns the data users, sorted.
func (f *Fleet) UserNames() []string { return keys(f.Users) }

// hasNixUser reports a user configured in Nix rather than vex.json: a
// users/<name>/default.nix, or the host's own hosts/<host>/users/<name>/home.nix.
func (f *Fleet) hasNixUser(host, user string) bool {
	for _, p := range []string{
		filepath.Join("users", user, "default.nix"),
		filepath.Join("hosts", host, "users", user, "home.nix"),
	} {
		if _, err := os.Stat(filepath.Join(f.Dir, p)); err == nil {
			return true
		}
	}
	return false
}

// HostUsers returns the users a host's vex.json lists.
func HostUsers(doc *jsonx.Object) []string {
	v, _ := doc.Get("users")
	arr, _ := v.([]any)
	var out []string
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ModulesOn returns the modules a vex.json turns on, in file order.
func ModulesOn(file *File) []string {
	if file == nil || file.Doc == nil {
		return nil
	}
	mods := file.Doc.Object("modules")
	if mods == nil {
		return nil
	}
	var out []string
	for _, k := range mods.Keys() {
		if v, _ := mods.Get(k); v != false { // false: a user's default, off here
			out = append(out, k)
		}
	}
	return out
}
