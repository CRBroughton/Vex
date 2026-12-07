package fleet

import (
	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// A machine's modules come from two files. hosts/<host>/vex.json lists any
// module: system ones, and personal (Home Manager) ones for the machine's
// user. users/<name>/vex.json holds that person's defaults, on every machine
// they use. A machine's entry for a personal module merges its options over
// the default; false turns the default off on that machine only.

// Source says where a module on a machine comes from.
type Source int

const (
	Off     Source = iota // not on
	OnHost                // listed on the machine itself
	Default               // a user's default, as it is
	Changed               // a user's default, with the machine's options over it
	OffHere               // a user's default, turned off on this machine
)

// Entry is one module as a machine sees it.
type Entry struct {
	Module *catalog.Module
	Source Source
	User   string        // whose default, for Default, Changed and OffHere
	Opts   *jsonx.Object // the options it runs with: the machine's over the default
	Here   *jsonx.Object // the options the machine itself sets (OnHost, Changed)
}

// Personal reports a module that only has a Home Manager half: the kind a
// machine can list for its user, over that user's defaults.
func Personal(m *catalog.Module) bool { return m != nil && m.Home && !m.NixOS }

// Defaults returns the personal modules a host's users have in their
// users/<name>/vex.json, with the user each came from (the first, when two
// users of one machine share a module).
func (f *Fleet) Defaults(host string) (mods *jsonx.Object, owner map[string]string) {
	mods, owner = jsonx.NewObject(), map[string]string{}
	h := f.Hosts[host]
	if h == nil || h.Doc == nil {
		return mods, owner
	}
	for _, u := range HostUsers(h.Doc) {
		file := f.Users[u]
		if file == nil || file.Doc == nil {
			continue
		}
		um := file.Doc.Object("modules")
		if um == nil {
			continue
		}
		for _, name := range um.Keys() {
			if !mods.Has(name) {
				v, _ := um.Get(name)
				mods.Set(name, v)
				owner[name] = u
			}
		}
	}
	return mods, owner
}

// Machine lists every module a host could have, marked with where each one
// comes from. Modules that do not run on the host's system are left out,
// and so is the agent: it is how the machine deploys, not a switch.
func Machine(f *Fleet, c *catalog.Catalog, host string) []Entry {
	h := f.Hosts[host]
	if h == nil || h.Doc == nil {
		return nil
	}
	system := h.Doc.String("system")
	hostMods := h.Doc.Object("modules")
	if hostMods == nil {
		hostMods = jsonx.NewObject()
	}
	defaults, owner := f.Defaults(host)
	hasUser := false
	for _, u := range HostUsers(h.Doc) {
		if f.Users[u] != nil {
			hasUser = true
		}
	}
	var out []Entry
	for _, name := range c.Names() {
		m := c.Modules[name]
		if !m.Listable() || name == Lifeline || (system != "" && !m.Supports(system)) {
			continue
		}
		if !m.NixOS && !(m.Home && hasUser) {
			continue
		}
		e := Entry{Module: m, Opts: jsonx.NewObject()}
		here, onHost := hostMods.Get(name)
		def, isDefault := defaults.Get(name)
		if Personal(m) && isDefault {
			e.User = owner[name]
			switch hv := here.(type) {
			case bool:
				e.Source = OffHere
			case *jsonx.Object:
				e.Source, e.Opts, e.Here = Changed, Merge(asObject(def), hv), hv
			default:
				e.Source, e.Opts = Default, asObject(def)
			}
			if e.Source == Changed && hostMods.Object(name).Len() == 0 {
				e.Source = Default
			}
		} else if onHost {
			e.Source, e.Opts = OnHost, asObject(here)
			e.Here = e.Opts
		}
		out = append(out, e)
	}
	return out
}

// HomeModules returns the personal modules a user runs on a host: their
// defaults with the machine's entries over them.
func (f *Fleet) HomeModules(host, user string, c *catalog.Catalog) *jsonx.Object {
	out := jsonx.NewObject()
	if u := f.Users[user]; u != nil && u.Doc != nil {
		if um := u.Doc.Object("modules"); um != nil {
			for _, name := range um.Keys() {
				v, _ := um.Get(name)
				out.Set(name, v)
			}
		}
	}
	h := f.Hosts[host]
	if h == nil || h.Doc == nil || h.Doc.Object("modules") == nil {
		return out
	}
	hm := h.Doc.Object("modules")
	for _, name := range hm.Keys() {
		if !Personal(c.Modules[name]) {
			continue
		}
		v, _ := hm.Get(name)
		switch hv := v.(type) {
		case bool:
			out.Delete(name)
		case *jsonx.Object:
			out.Set(name, Merge(out.Object(name), hv))
		}
	}
	return out
}

// Merge returns over laid on base: objects merge key by key, anything else
// in over replaces base. Neither argument is changed.
func Merge(base, over *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	if base != nil {
		for _, k := range base.Keys() {
			v, _ := base.Get(k)
			out.Set(k, v)
		}
	}
	if over == nil {
		return out
	}
	for _, k := range over.Keys() {
		v, _ := over.Get(k)
		if vo, ok := v.(*jsonx.Object); ok {
			if bo := out.Object(k); bo != nil {
				out.Set(k, Merge(bo, vo))
				continue
			}
		}
		out.Set(k, v)
	}
	return out
}

func asObject(v any) *jsonx.Object {
	if o, ok := v.(*jsonx.Object); ok {
		return o
	}
	return jsonx.NewObject()
}
