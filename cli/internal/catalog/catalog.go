// Package catalog loads Vex's module manifests (modules/<name>/manifest.json),
// mirroring lib/modules.nix: which modules exist, which halves they have
// (NixOS, Home Manager) and where they run.
package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// Module is one modules/<name> directory.
type Module struct {
	Name        string
	Description string
	Namespaces  []string
	Platforms   []string
	Owns        []string // NixOS options it alone may set
	Contributes []string // shared surfaces it adds to (vex.contrib)
	Optional    bool
	Options     *jsonx.Object // JSON Schema of the vex.<namespace> options
	NixOS       bool          // has nixos.nix or nixos/default.nix
	Home        bool          // has home.nix or home/default.nix
}

// Catalog is every module, by name.
type Catalog struct {
	Modules map[string]*Module
	Schemas map[string]*jsonx.Object // host, user, manifest, fleet
}

// Load reads every module under modulesDir and the schemas in schemaDir.
func Load(modulesDir, schemaDir string) (*Catalog, error) {
	c := &Catalog{Modules: map[string]*Module{}, Schemas: map[string]*jsonx.Object{}}
	entries, err := os.ReadDir(modulesDir)
	if err != nil {
		return nil, fmt.Errorf("reading modules: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := loadModule(filepath.Join(modulesDir, e.Name()))
		if err != nil {
			return nil, err
		}
		c.Modules[m.Name] = m
	}
	for _, name := range []string{"host", "user", "manifest", "fleet"} {
		s, err := readObject(filepath.Join(schemaDir, name+".schema.json"))
		if err != nil {
			return nil, err
		}
		c.Schemas[name] = s
	}
	return c, nil
}

func loadModule(dir string) (*Module, error) {
	name := filepath.Base(dir)
	o, err := readObject(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	m := &Module{
		Name:        o.String("name"),
		Description: o.String("description"),
		Namespaces:  stringList(o, "namespaces"),
		Platforms:   stringList(o, "platforms"),
		Owns:        stringList(o, "owns"),
		Contributes: stringList(o, "contributes"),
		Options:     o.Object("options"),
		NixOS:       exists(dir, "nixos"),
		Home:        exists(dir, "home"),
	}
	if v, ok := o.Get("optional"); ok {
		m.Optional, _ = v.(bool)
	}
	if m.Name != name {
		return nil, fmt.Errorf("modules/%s/manifest.json has name %q; it must match its directory", name, m.Name)
	}
	if len(m.Namespaces) == 0 {
		m.Namespaces = []string{name}
	}
	return m, nil
}

func exists(dir, kind string) bool {
	for _, p := range []string{kind + ".nix", filepath.Join(kind, "default.nix")} {
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			return true
		}
	}
	return false
}

func readObject(path string) (*jsonx.Object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil, fmt.Errorf("%s: not a JSON object", path)
	}
	return o, nil
}

func stringList(o *jsonx.Object, key string) []string {
	v, _ := o.Get(key)
	arr, _ := v.([]any)
	var out []string
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Supports reports whether the module runs on system: a platform entry is
// a full system ("x86_64-linux") or a kernel ("linux").
func (m *Module) Supports(system string) bool {
	kernel := system[strings.LastIndex(system, "-")+1:]
	for _, p := range m.Platforms {
		if p == system || p == kernel {
			return true
		}
	}
	return false
}

// Listable reports whether a vex.json may list the module: modules with
// several namespaces (core) are always on.
func (m *Module) Listable() bool { return len(m.Namespaces) == 1 }

// Names returns every module name, sorted.
func (c *Catalog) Names() []string {
	var names []string
	for n := range c.Modules {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// For returns the listable modules with the given half, sorted: kind is
// "nixos" or "home".
func (c *Catalog) For(kind string) []*Module {
	var out []*Module
	for _, n := range c.Names() {
		m := c.Modules[n]
		if m.Listable() && ((kind == "nixos" && m.NixOS) || (kind == "home" && m.Home)) {
			out = append(out, m)
		}
	}
	return out
}
