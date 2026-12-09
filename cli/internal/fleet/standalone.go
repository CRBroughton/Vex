package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/schema"
)

// A Standalone machine is one NixOS machine outside a fleet: its own flake
// imports vex.lib.machine ./vex.json (lib/standalone.nix), and vex.json
// holds only `modules`, in the same shape as a fleet host's.
type Standalone struct {
	Path string // vex.json
	File *File
}

// Here names the machine in messages ("calendar is already on for this machine").
var Here = Target{Kind: "host", Name: "this machine"}

// Unavailable are the modules lib/standalone.nix refuses, and why. Keep in
// step with its `unavailable`.
var Unavailable = map[string]string{
	"agent":   "it deploys a fleet machine from its hub: run vex join to put this machine in a fleet",
	"server":  "it runs a fleet's hub and builder: run vex setup to start a fleet",
	"desktop": "it needs vex's own flake inputs (Noctalia), which only a fleet machine has for now",
}

// NewStandalone is an empty vex.json at path, not yet saved.
func NewStandalone(path string) *Standalone {
	doc := jsonx.NewObject()
	doc.Set("modules", jsonx.NewObject())
	return &Standalone{Path: path, File: &File{Rel: filepath.Base(path), Doc: doc}}
}

// LoadStandalone reads a machine's vex.json.
func LoadStandalone(path string) (*Standalone, error) {
	f := (&Fleet{Dir: filepath.Dir(path)}).read(filepath.Base(path))
	if f.Err != nil {
		if os.IsNotExist(f.Err) {
			return nil, fmt.Errorf("no %s here: run vex init to start one, or pass --file=<path>", path)
		}
		return nil, fmt.Errorf("%s: %v", path, f.Err)
	}
	return &Standalone{Path: path, File: f}, nil
}

// Save writes vex.json.
func (s *Standalone) Save() error {
	return os.WriteFile(s.Path, jsonx.Marshal(s.File.Doc), 0o644)
}

// Usable reports whether a module can be listed on a standalone machine,
// and if not, why.
func Usable(m *catalog.Module) (bool, string) {
	if why, ok := Unavailable[m.Name]; ok {
		return false, why
	}
	if !m.Listable() {
		return false, "it is always on in a fleet"
	}
	if !m.NixOS {
		return false, "it is a personal (Home Manager) module; outside a fleet only system modules work for now"
	}
	return true, ""
}

// CheckStandalone reports what is wrong with a machine's vex.json: what
// lib/standalone.nix would refuse, and options that don't fit a module.
func CheckStandalone(file *File, c *catalog.Catalog) []Problem {
	if file.Err != nil {
		return []Problem{{file.Rel, schema.Problem{Msg: file.Err.Error()}}}
	}
	var out []Problem
	add := func(path, format string, args ...any) {
		out = append(out, Problem{file.Rel, schema.Problem{Path: path, Msg: fmt.Sprintf(format, args...)}})
	}
	for _, k := range file.Doc.Keys() {
		if k != "modules" {
			add(k, "unknown key %q: a machine's vex.json holds only modules", k)
		}
	}
	v, _ := file.Doc.Get("modules")
	mods, ok := v.(*jsonx.Object)
	if v != nil && !ok {
		add("modules", "must map module names to their options")
		return out
	}
	if mods == nil {
		return out
	}
	// Report what standalone refuses here, and leave the rest to the fleet
	// checks, on a copy without those entries.
	rest := jsonx.NewObject()
	for _, name := range mods.Keys() {
		opts, _ := mods.Get(name)
		if m := c.Modules[name]; m != nil {
			if ok, why := Usable(m); !ok {
				add("modules."+name, "%q can't be used outside a fleet: %s", name, why)
				continue
			}
			if _, isObj := opts.(*jsonx.Object); !isObj {
				add("modules."+name, "must be the module's options ({} for the defaults)")
				continue
			}
		}
		rest.Set(name, opts)
	}
	doc := jsonx.NewObject()
	doc.Set("modules", rest)
	for _, p := range checkModules(&File{Rel: file.Rel, Doc: doc}, "nixos", nil, c, &machine{defaults: jsonx.NewObject()}) {
		if strings.Contains(p.Problem.Msg, "unknown module") {
			p.Problem.Msg = unknownStandalone(p.Problem.Path, c)
		}
		out = append(out, p)
	}
	return out
}

// unknownStandalone suggests only modules a standalone machine can use.
func unknownStandalone(path string, c *catalog.Catalog) string {
	name := strings.TrimPrefix(path, "modules.")
	known := StandaloneModules(c)
	names := make([]string, len(known))
	for i, m := range known {
		names[i] = m.Name
	}
	msg := fmt.Sprintf("unknown module %q", name)
	if guess := schema.Closest(name, names); guess != "" {
		return msg + fmt.Sprintf(" (did you mean %q?)", guess)
	}
	return msg + "; known: " + strings.Join(names, ", ")
}

// StandaloneModules are the modules a standalone machine can list.
func StandaloneModules(c *catalog.Catalog) []*catalog.Module {
	var out []*catalog.Module
	for _, m := range c.For("nixos") {
		if ok, _ := Usable(m); ok {
			out = append(out, m)
		}
	}
	return out
}

// ApplyStandalone makes the edit on a standalone machine's vex.json, in
// memory: it fails, leaving s as it was, if the edit adds a problem.
func (e Edit) ApplyStandalone(s *Standalone, c *catalog.Catalog) (*File, error) {
	if s.File.Err != nil {
		return nil, fmt.Errorf("%s: %v", s.Path, s.File.Err)
	}
	if e.Op == "add" {
		if m := c.Modules[e.Module]; m != nil {
			if ok, why := Usable(m); !ok {
				return nil, fmt.Errorf("%s can't be used outside a fleet: %s", e.Module, why)
			}
		} else {
			return nil, fmt.Errorf("%s", unknownStandalone("modules."+e.Module, c))
		}
	}
	before := map[string]bool{}
	for _, p := range CheckStandalone(s.File, c) {
		before[p.String()] = true
	}
	doc, _ := jsonx.Parse(jsonx.Marshal(s.File.Doc))
	edited := &File{Rel: s.File.Rel, Doc: doc.(*jsonx.Object)}
	if err := e.change(edited.Doc, c, jsonx.NewObject()); err != nil {
		return nil, err
	}
	var added []string
	for _, p := range CheckStandalone(edited, c) {
		if !before[p.String()] {
			added = append(added, p.Problem.String())
		}
	}
	if len(added) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(added, "; "))
	}
	return edited, nil
}
