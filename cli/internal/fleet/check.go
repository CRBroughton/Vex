package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/schema"
)

// Problem is one thing wrong in one file.
type Problem struct {
	File string
	schema.Problem
}

func (p Problem) String() string { return p.File + ": " + p.Problem.String() }

// Check checks every data host and user: the file shapes (schema/), that
// listed modules exist and have the right half, that they run on the
// host's system, and their options against each module's manifest. It
// catches what `nix flake check` would, without evaluating anything.
func Check(f *Fleet, c *catalog.Catalog) []Problem {
	var out []Problem
	add := func(file, path, format string, args ...any) {
		out = append(out, Problem{file, schema.Problem{Path: path, Msg: fmt.Sprintf(format, args...)}})
	}

	// Systems each data user's vex.json is built for.
	userSystems := map[string][]string{}

	for _, name := range f.HostNames() {
		h := f.Hosts[name]
		if h.Err != nil {
			add(h.Rel, "", "%v", h.Err)
			continue
		}
		for _, p := range schema.Validate(h.Doc, c.Schemas["host"], "") {
			out = append(out, Problem{h.Rel, p})
		}
		if host := h.Doc.String("host"); host != "" && host != name {
			add(h.Rel, "host", "is %q but the directory is hosts/%s; they must match", host, name)
		}
		system := h.Doc.String("system")
		for _, user := range HostUsers(h.Doc) {
			switch {
			case f.hasNixUser(name, user):
			case f.Users[user] != nil:
				if system != "" {
					userSystems[user] = append(userSystems[user], system)
				}
			default:
				add(h.Rel, "users", "user %q has no users/%s/vex.json or default.nix", user, user)
			}
		}
		out = append(out, checkModules(h, "nixos", []string{system}, c)...)
	}

	out = append(out, checkAccess(f, c)...)

	for _, name := range f.UserNames() {
		u := f.Users[name]
		if u.Err != nil {
			add(u.Rel, "", "%v", u.Err)
			continue
		}
		for _, p := range schema.Validate(u.Doc, c.Schemas["user"], "") {
			out = append(out, Problem{u.Rel, p})
		}
		out = append(out, checkModules(u, "home", dedupe(userSystems[name]), c)...)
	}
	return out
}

func checkModules(file *File, kind string, systems []string, c *catalog.Catalog) []Problem {
	var out []Problem
	add := func(path, format string, args ...any) {
		out = append(out, Problem{file.Rel, schema.Problem{Path: path, Msg: fmt.Sprintf(format, args...)}})
	}
	mods := file.Doc.Object("modules")
	if mods == nil {
		return nil
	}
	for _, name := range mods.Keys() {
		path := "modules." + name
		m := c.Modules[name]
		if m == nil {
			msg := fmt.Sprintf("unknown module %q", name)
			if guess := schema.Closest(name, listable(c, kind)); guess != "" {
				msg += fmt.Sprintf(" (did you mean %q?)", guess)
			} else {
				msg += "; known: " + strings.Join(listable(c, kind), ", ")
			}
			add(path, "%s", msg)
			continue
		}
		if !m.Listable() {
			add(path, "%q is always on and cannot be listed", name)
			continue
		}
		if kind == "nixos" && !m.NixOS {
			add(path, "%q is a Home Manager module; list it in users/<name>/vex.json instead", name)
			continue
		}
		if kind == "home" && !m.Home {
			add(path, "%q is a NixOS module; list it in hosts/<name>/vex.json instead", name)
			continue
		}
		for _, system := range systems {
			if system != "" && !m.Supports(system) {
				add(path, "%q does not support %s (it runs on %s)", name, system, strings.Join(m.Platforms, ", "))
			}
		}
		opts, _ := mods.Get(name)
		if _, isObj := opts.(*jsonx.Object); !isObj {
			continue // the host/user schema reports it
		}
		for _, p := range schema.Validate(opts, m.Options, path) {
			out = append(out, Problem{file.Rel, p})
		}
	}
	return out
}

func listable(c *catalog.Catalog, kind string) []string {
	var names []string
	for _, m := range c.For(kind) {
		names = append(names, m.Name)
	}
	return names
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// checkAccess checks fleet.json, if the fleet has one: its shape, and that
// the hosts and users it grants exist.
func checkAccess(f *Fleet, c *catalog.Catalog) []Problem {
	const rel = "fleet.json"
	data, err := os.ReadFile(filepath.Join(f.Dir, rel))
	if err != nil {
		return nil
	}
	add := func(path, format string, args ...any) Problem {
		return Problem{rel, schema.Problem{Path: path, Msg: fmt.Sprintf(format, args...)}}
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return []Problem{add("", "not valid JSON: %v", err)}
	}
	out := []Problem{}
	for _, p := range schema.Validate(v, c.Schemas["fleet"], "") {
		out = append(out, Problem{rel, p})
	}
	doc, _ := v.(*jsonx.Object)
	if doc == nil || doc.Object("people") == nil {
		return out
	}
	hosts := map[string]bool{}
	if entries, err := os.ReadDir(filepath.Join(f.Dir, "hosts")); err == nil {
		for _, e := range entries {
			hosts[e.Name()] = true
		}
	}
	people := doc.Object("people")
	for _, name := range people.Keys() {
		path := "people." + name
		if !personName.MatchString(name) {
			out = append(out, add(path, "%q: a person's name is lowercase letters, digits, - and _", name))
		}
		p := people.Object(name)
		if p == nil {
			continue
		}
		grants, _ := p.Get("hosts")
		list, _ := grants.([]any)
		for _, h := range list {
			if s, ok := h.(string); ok && s != "*" && !hosts[s] {
				out = append(out, add(path+".hosts", "no host %q in hosts/", s))
			}
		}
		grants, _ = p.Get("users")
		list, _ = grants.([]any)
		for _, u := range list {
			if s, ok := u.(string); ok {
				if _, err := os.Stat(filepath.Join(f.Dir, "users", s)); err != nil {
					out = append(out, add(path+".users", "no user %q in users/", s))
				}
			}
		}
	}
	return out
}

var personName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
