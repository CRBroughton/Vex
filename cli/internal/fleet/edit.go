package fleet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/schema"
)

// Target is the vex.json an edit applies to: a host (NixOS modules) or a
// user (Home Manager modules).
type Target struct {
	Kind string `json:"kind"` // "host" or "user"
	Name string `json:"name"`
}

func (t Target) String() string {
	if t.Kind == "user" {
		return "user " + t.Name
	}
	return t.Name
}

// Rel is the target's vex.json, relative to the fleet root.
func (t Target) Rel() string { return filepath.Join(t.Kind+"s", t.Name, "vex.json") }

// ResolveTarget turns "desktop", "host:desktop" or "user:ada" into a
// target. A bare name is a host, or a user if no host has that name.
func (f *Fleet) ResolveTarget(spec string) (Target, error) {
	kind, name, explicit := strings.Cut(spec, ":")
	if !explicit {
		name = spec
		_, host := f.Hosts[name]
		_, user := f.Users[name]
		switch {
		case host && user:
			return Target{}, fmt.Errorf("%q is both a host and a user; say host:%s or user:%s", name, name, name)
		case host:
			kind = "host"
		case user:
			kind = "user"
		default:
			return Target{}, fmt.Errorf("no host or user %q (hosts: %s; users: %s)", name,
				orNone(f.HostNames()), orNone(f.UserNames()))
		}
	}
	switch kind {
	case "host":
		if f.Hosts[name] == nil {
			return Target{}, fmt.Errorf("no host %q with a vex.json (hosts: %s)", name, orNone(f.HostNames()))
		}
	case "user":
		if f.Users[name] == nil {
			return Target{}, fmt.Errorf("no user %q with a vex.json (users: %s)", name, orNone(f.UserNames()))
		}
	default:
		return Target{}, fmt.Errorf("%q: say host:<name> or user:<name>", spec)
	}
	return Target{kind, name}, nil
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// Edit is one change to one vex.json. It can be applied again to a fresh
// copy of the fleet, which is how the server retries after a concurrent push.
type Edit struct {
	Op     string // add, remove, set, unset
	Target Target
	Module string
	Path   []string // option path inside the module, for set and unset
	Value  any      // for set; and options for add, as an object
}

// Lifeline is the module that deploys a host; edits may not remove it.
const Lifeline = "agent"

// Message is a one-line commit subject for the edit.
func (e Edit) Message() string {
	switch e.Op {
	case "add":
		return fmt.Sprintf("✨ feat: add %s to %s", e.Module, e.Target)
	case "remove":
		return fmt.Sprintf("🔥 chore: remove %s from %s", e.Module, e.Target)
	case "set":
		v := strings.TrimSpace(string(jsonx.Marshal(e.Value)))
		if strings.Contains(v, "\n") {
			v = "a new value"
		}
		return fmt.Sprintf("🔧 chore: set %s.%s on %s to %s", e.Module, strings.Join(e.Path, "."), e.Target, v)
	case "unset":
		return fmt.Sprintf("🔧 chore: reset %s.%s on %s to its default", e.Module, strings.Join(e.Path, "."), e.Target)
	}
	return "vex: " + e.Op
}

// Apply makes the edit in memory, then checks the result: it fails, and the
// fleet is left as it was on disk, if the edit adds a problem `vex check`
// would report. It returns the file to save.
func (e Edit) Apply(f *Fleet, c *catalog.Catalog) (*File, error) {
	files := f.Hosts
	if e.Target.Kind == "user" {
		files = f.Users
	}
	file := files[e.Target.Name]
	if file == nil {
		return nil, fmt.Errorf("no %s %q", e.Target.Kind, e.Target.Name)
	}
	if file.Err != nil {
		return nil, fmt.Errorf("%s: %v", file.Rel, file.Err)
	}
	before := problemSet(Check(f, c), file.Rel)

	// Work on a copy; swap it in only if the result checks.
	doc, _ := jsonx.Parse(jsonx.Marshal(file.Doc))
	edited := &File{Rel: file.Rel, Doc: doc.(*jsonx.Object)}
	defaults := jsonx.NewObject()
	if e.Target.Kind == "host" {
		defaults, _ = f.Defaults(e.Target.Name)
	}
	if err := e.change(edited.Doc, c, defaults); err != nil {
		return nil, err
	}
	files[e.Target.Name] = edited
	var added []string
	for _, p := range Check(f, c) {
		if p.File == file.Rel && !before[p.String()] {
			added = append(added, p.Problem.String())
		}
	}
	if len(added) > 0 {
		files[e.Target.Name] = file
		return nil, fmt.Errorf("%s", strings.Join(added, "; "))
	}
	return edited, nil
}

func problemSet(ps []Problem, rel string) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		if p.File == rel {
			out[p.String()] = true
		}
	}
	return out
}

// change edits one vex.json. defaults are the personal modules the host's
// users have (empty for a user target): on a host, turning one of them off
// writes false, and setting an option of one starts the machine's entry.
func (e Edit) change(doc *jsonx.Object, c *catalog.Catalog, defaults *jsonx.Object) error {
	mods := doc.Object("modules")
	if mods == nil {
		mods = jsonx.NewObject()
		doc.Set("modules", mods)
	}
	where := e.Target.String()
	switch e.Op {
	case "add":
		if c.Modules[e.Module] == nil {
			return unknownModule(e.Module, c, e.Target)
		}
		opts, _ := e.Value.(*jsonx.Object)
		if opts == nil {
			opts = jsonx.NewObject()
		}
		here, _ := mods.Get(e.Module)
		switch {
		case here == false: // back to the user's default
			mods.Delete(e.Module)
			if opts.Len() > 0 {
				mods.Set(e.Module, opts)
			}
		case here != nil:
			return fmt.Errorf("%s is already on for %s", e.Module, where)
		case defaults.Has(e.Module) && Personal(c.Modules[e.Module]):
			return fmt.Errorf("%s is already on for %s, from its user's defaults; set its options for this machine instead", e.Module, where)
		default:
			mods.Set(e.Module, opts)
		}
	case "remove":
		if defaults.Has(e.Module) && Personal(c.Modules[e.Module]) {
			if here, _ := mods.Get(e.Module); here == false {
				return fmt.Errorf("%s is already off on %s", e.Module, where)
			}
			mods.Set(e.Module, false) // off here; the user keeps it elsewhere
			break
		}
		if e.Module == Lifeline && e.Target.Kind == "host" && mods.Has(e.Module) {
			return fmt.Errorf("%s is how %s gets its configuration: without it the machine stops deploying and could never receive a change that turns it back on (to retire the machine, remove it by hand in %s)", Lifeline, where, "hosts/"+e.Target.Name+"/vex.json")
		}
		if !mods.Delete(e.Module) {
			if guess := schema.Closest(e.Module, mods.Keys()); guess != "" {
				return fmt.Errorf("%s is not on for %s (did you mean %q?)", e.Module, where, guess)
			}
			return fmt.Errorf("%s is not on for %s (on: %s)", e.Module, where, orNone(mods.Keys()))
		}
	case "set", "unset":
		if len(e.Path) == 0 {
			return fmt.Errorf("say which option, e.g. %s.enable", e.Module)
		}
		opts := mods.Object(e.Module)
		if here, _ := mods.Get(e.Module); here == false {
			return fmt.Errorf("%s is off on %s; turn it back on first", e.Module, where)
		}
		if opts == nil && defaults.Has(e.Module) && Personal(c.Modules[e.Module]) {
			opts = jsonx.NewObject() // the machine's options over the default
			mods.Set(e.Module, opts)
		}
		if opts == nil {
			return fmt.Errorf("%s is not on for %s; add it first", e.Module, where)
		}
		parent := opts
		for i, key := range e.Path[:len(e.Path)-1] {
			next := parent.Object(key)
			if next == nil {
				if e.Op == "unset" {
					return fmt.Errorf("%s.%s is not set", e.Module, strings.Join(e.Path[:i+1], "."))
				}
				if parent.Has(key) {
					return fmt.Errorf("%s.%s is not an option group", e.Module, strings.Join(e.Path[:i+1], "."))
				}
				next = jsonx.NewObject()
				parent.Set(key, next)
			}
			parent = next
		}
		last := e.Path[len(e.Path)-1]
		if e.Op == "set" {
			parent.Set(last, e.Value)
		} else if !parent.Delete(last) {
			return fmt.Errorf("%s.%s is not set", e.Module, strings.Join(e.Path, "."))
		}
		prune(opts, e.Path[:len(e.Path)-1])
		if opts.Len() == 0 && defaults.Has(e.Module) && Personal(c.Modules[e.Module]) {
			mods.Delete(e.Module) // nothing left over the default
		}
	default:
		return fmt.Errorf("unknown edit %q", e.Op)
	}
	return nil
}

// prune removes option groups an unset left empty, deepest first, so a
// file never keeps "cache": {} behind.
func prune(o *jsonx.Object, path []string) {
	if len(path) == 0 {
		return
	}
	child := o.Object(path[0])
	if child == nil {
		return
	}
	prune(child, path[1:])
	if child.Len() == 0 {
		o.Delete(path[0])
	}
}

func unknownModule(name string, c *catalog.Catalog, t Target) error {
	kind := "nixos" // a host's list includes personal modules
	if t.Kind == "user" {
		kind = "home"
	}
	names := listable(c, kind)
	if guess := schema.Closest(name, names); guess != "" {
		return fmt.Errorf("unknown module %q (did you mean %q?)", name, guess)
	}
	return fmt.Errorf("unknown module %q; modules for a %s: %s", name, t.Kind, strings.Join(names, ", "))
}

// ParseValue reads a command-line value: JSON when it parses (true, 3,
// null, "x", [..], {..}), otherwise the text as a string, so paths and
// words need no quoting.
func ParseValue(s string) any {
	if v, err := jsonx.Parse([]byte(s)); err == nil {
		return v
	}
	return s
}

// ParseAssignments turns ["cache.port=5000", "enable=true"] into an
// options object.
func ParseAssignments(args []string) (*jsonx.Object, error) {
	opts := jsonx.NewObject()
	for _, a := range args {
		key, value, ok := strings.Cut(a, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("%q: options are key=value, e.g. cache.port=5000", a)
		}
		path := strings.Split(key, ".")
		o := opts
		for _, k := range path[:len(path)-1] {
			next := o.Object(k)
			if next == nil {
				next = jsonx.NewObject()
				o.Set(k, next)
			}
			o = next
		}
		o.Set(path[len(path)-1], ParseValue(value))
	}
	return opts, nil
}

// editJSON is an Edit on the wire (vex serve to the hub): Value travels as
// raw JSON and is parsed back with jsonx, keeping key order and number text.
type editJSON struct {
	Op     string          `json:"op"`
	Target Target          `json:"target"`
	Module string          `json:"module"`
	Path   []string        `json:"path,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`
}

// MarshalJSON encodes the edit for the hub.
func (e Edit) MarshalJSON() ([]byte, error) {
	j := editJSON{Op: e.Op, Target: e.Target, Module: e.Module, Path: e.Path}
	if e.Value != nil {
		j.Value = bytes.TrimSpace(jsonx.Marshal(e.Value))
	}
	return json.Marshal(j)
}

// UnmarshalJSON decodes an edit from vex serve.
func (e *Edit) UnmarshalJSON(data []byte) error {
	var j editJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	*e = Edit{Op: j.Op, Target: j.Target, Module: j.Module, Path: j.Path}
	if len(j.Value) > 0 {
		v, err := jsonx.Parse(j.Value)
		if err != nil {
			return err
		}
		e.Value = v
	}
	return nil
}
