package main

// vex on one machine outside a fleet: its own flake imports
// vex.lib.machine ./vex.json, and these commands edit that vex.json and
// rebuild the machine with it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

const localUsage = `Usage (one machine, no fleet):
  vex init                                  start a vex.json here, and show the lines for your flake
  vex ls [-a]                               modules on this machine (-a: every module there is)
  vex inspect <module>                      a module's options: what they are set to, and their defaults
  vex add <module> [option=value ...]       turn a module on (--no-check: skip looking for overlaps in your config)
  vex set <module>.<option> <value>         set an option (or: vex set <module> option=value ...)
  vex unset <module>.<option>               back to the option's default
  vex rm <module>                           turn a module off
  vex apply [--dry]                         build this machine with vex.json, show what changes, switch to it

  --file=<path>   the machine's vex.json (default ./vex.json)
  --host=<name>   its nixosConfigurations entry, for apply (default: the hostname)`

// appliedPath is where lib/standalone.nix puts the vex.json the running
// system was built with.
var appliedPath = "/etc/vex/machine.json"

// missingRe finds a required option left out: modules.calendar: missing required "usersFile".
var missingRe = regexp.MustCompile(`modules\.([^.:]+): missing required "([^"]+)"`)

// localRun runs a command for vex apply: its output, with stderr shown
// live when stream is set (a build's progress). Tests replace it.
var localRun = func(stream bool, stderr io.Writer, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if stream {
		cmd.Stderr = stderr
	}
	err := cmd.Run()
	if err != nil && !stream {
		if msg := strings.TrimSpace(errBuf.String()); msg != "" {
			err = fmt.Errorf("%s: %s", name, msg)
		}
	}
	return strings.TrimSpace(out.String()), err
}

// isLocal reports whether a fleet command (add, set, list ...) is meant
// for a standalone machine: --file names its vex.json, or there is no
// fleet here.
func isLocal(args []string) bool {
	flags, _ := splitFlags(args)
	if _, ok := flags["file"]; ok {
		return true
	}
	if _, ok := flags["dir"]; ok {
		return false
	}
	_, err := os.Stat("hosts")
	return errors.Is(err, os.ErrNotExist)
}

func runLocal(op string, args []string, stdout, stderr io.Writer) int {
	flags, args := splitFlags(args)
	path := "vex.json"
	if f, ok := flags["file"]; ok && f != "" {
		path = f
	}
	cat, err := loadCatalog()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if op == "init" {
		return localInit(path, stdout, stderr)
	}
	if _, err := os.Stat("hosts"); err == nil && flags["file"] == "" {
		fmt.Fprintf(stderr, "error: this is a fleet repo; use vex list, vex add <machine> <module> ... (vex help)\n")
		return 1
	}
	s, err := fleet.LoadStandalone(path)
	if err != nil {
		fmt.Fprintf(stderr, "✗ %v\n", err)
		return 1
	}
	switch op {
	case "ls", "list":
		_, all := flags["a"]
		_, all2 := flags["all"]
		if len(args) > 0 && (args[0] == "-a") {
			all = true
		}
		if all || all2 {
			localListAll(s, cat, stdout)
		} else {
			localList(s, cat, stdout)
		}
		return 0
	case "inspect":
		if len(args) != 1 {
			fmt.Fprintf(stderr, "error: vex inspect <module>\n")
			return 1
		}
		return localInspect(s, cat, args[0], stdout, stderr)
	case "apply":
		_, dry := flags["dry"]
		return localApply(s, cat, flags["host"], dry, stdout, stderr)
	case "rm":
		op = "remove"
	}
	edits, err := parseLocalEdits(op, args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	for _, e := range edits {
		file, err := e.ApplyStandalone(s, cat)
		if err != nil {
			if m := missingRe.FindStringSubmatch(err.Error()); m != nil && e.Op == "add" {
				fmt.Fprintf(stderr, "✗ %s needs %s (vex inspect %s)\n  vex add %s %s=<value>\n", m[1], m[2], m[1], m[1], m[2])
				return 1
			}
			fmt.Fprintf(stderr, "✗ %v\n", err)
			return 1
		}
		s.File = file
	}
	if err := s.Save(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	for _, e := range edits {
		fmt.Fprintf(stdout, "✓ %s\n", localMessage(e, path))
	}
	if _, skip := flags["no-check"]; !skip && edits[0].Op == "add" {
		checkAdded(s, cat, edits[0].Module, flags["host"], stdout, stderr)
	}
	fmt.Fprintf(stdout, "  next: vex apply\n")
	return 0
}

// parseLocalEdits turns arguments into edits of this machine's vex.json.
func parseLocalEdits(op string, args []string) ([]fleet.Edit, error) {
	bad := fmt.Errorf("wrong arguments for %s\n%s", op, localUsage)
	switch op {
	case "add":
		if len(args) < 1 {
			return nil, bad
		}
		opts, err := fleet.ParseAssignments(args[1:])
		if err != nil {
			return nil, err
		}
		return []fleet.Edit{{Op: "add", Target: fleet.Here, Module: args[0], Value: opts}}, nil
	case "remove":
		if len(args) != 1 {
			return nil, bad
		}
		return []fleet.Edit{{Op: "remove", Target: fleet.Here, Module: args[0]}}, nil
	case "set", "unset":
		if len(args) < 1 {
			return nil, bad
		}
		// vex set calendar port=5233 open=everywhere
		if op == "set" && !strings.Contains(args[0], ".") && len(args) > 1 && strings.Contains(args[1], "=") {
			var edits []fleet.Edit
			for _, a := range args[1:] {
				k, v, ok := strings.Cut(a, "=")
				if !ok || k == "" {
					return nil, fmt.Errorf("%q: want option=value", a)
				}
				edits = append(edits, fleet.Edit{Op: "set", Target: fleet.Here, Module: args[0], Path: strings.Split(k, "."), Value: fleet.ParseValue(v)})
			}
			return edits, nil
		}
		want := map[string]int{"set": 2, "unset": 1}[op]
		if len(args) != want {
			return nil, bad
		}
		parts := strings.Split(args[0], ".")
		if len(parts) < 2 {
			return nil, fmt.Errorf("%q: name the option as <module>.<option>, e.g. calendar.port", args[0])
		}
		e := fleet.Edit{Op: op, Target: fleet.Here, Module: parts[0], Path: parts[1:]}
		if op == "set" {
			e.Value = fleet.ParseValue(args[1])
		}
		return []fleet.Edit{e}, nil
	}
	return nil, bad
}

func localMessage(e fleet.Edit, path string) string {
	switch e.Op {
	case "add":
		return fmt.Sprintf("%s added to %s", e.Module, path)
	case "remove":
		return fmt.Sprintf("%s removed from %s", e.Module, path)
	case "set":
		return fmt.Sprintf("%s.%s set to %s", e.Module, strings.Join(e.Path, "."), strings.TrimSpace(string(jsonx.Marshal(e.Value))))
	}
	return fmt.Sprintf("%s.%s back to its default", e.Module, strings.Join(e.Path, "."))
}

func localInit(path string, stdout, stderr io.Writer) int {
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(stderr, "✗ %s already exists\n", path)
		return 1
	}
	if err := fleet.NewStandalone(path).Save(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "✓ wrote %s\n", path)
	// A flake only sees files git knows about.
	dir := filepath.Dir(path)
	if _, err := localRun(false, stderr, "git", "-C", dir, "rev-parse", "--git-dir"); err == nil {
		if _, err := localRun(false, stderr, "git", "-C", dir, "add", "--intent-to-add", filepath.Base(path)); err == nil {
			fmt.Fprintf(stdout, "  added it to git (intent-to-add), so your flake can read it\n")
		}
	}
	fmt.Fprintf(stdout, `
Add vex to your flake, once:

  inputs.vex.url = "github:CRBroughton/vex";

  nixosConfigurations.<host> = nixpkgs.lib.nixosSystem {
    modules = [
      ./configuration.nix
      (inputs.vex.lib.machine ./%s)   # the path from flake.nix to this file
    ];
  };

Then: vex ls -a, vex add <module>, vex apply.
`, filepath.ToSlash(path))
	return 0
}

// applied is the vex.json the running system was built with, if any.
func applied() map[string]any {
	data, err := os.ReadFile(appliedPath)
	if err != nil {
		return nil
	}
	var doc struct {
		Modules map[string]any `json:"modules"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil
	}
	return doc.Modules
}

// localModules is vex.json's modules, as plain values.
func localModules(s *fleet.Standalone) map[string]any {
	var doc struct {
		Modules map[string]any `json:"modules"`
	}
	_ = json.Unmarshal(jsonx.Marshal(s.File.Doc), &doc)
	if doc.Modules == nil {
		return map[string]any{}
	}
	return doc.Modules
}

// plain is an object as ordinary Go values.
func plain(o *jsonx.Object) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(jsonx.Marshal(o), &out)
	return out
}

// compact shows a module's options on one line: port=5233 open=tailnet.
func compact(opts any) string {
	m, _ := opts.(map[string]any)
	if len(m) == 0 {
		return "-"
	}
	var parts []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if sub, ok := m[k].(map[string]any); ok {
				walk(prefix+k+".", sub)
				continue
			}
			v, _ := json.Marshal(m[k])
			s := string(v)
			if str, ok := m[k].(string); ok && !strings.ContainsAny(str, " \t") {
				s = str
			}
			parts = append(parts, prefix+k+"="+s)
		}
	}
	walk("", m)
	out := strings.Join(parts, " ")
	if len(out) > 48 {
		out = out[:47] + "…"
	}
	return out
}

func table(w io.Writer) *tabwriter.Writer { return tabwriter.NewWriter(w, 0, 0, 3, ' ', 0) }

func localList(s *fleet.Standalone, cat *catalog.Catalog, w io.Writer) {
	mods, was := localModules(s), applied()
	names := make([]string, 0, len(mods))
	for n := range mods {
		names = append(names, n)
	}
	for n := range was {
		if _, ok := mods[n]; !ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Fprintf(w, "no modules on this machine yet: vex ls -a to see them all, vex add <module> to turn one on\n")
		return
	}
	t := table(w)
	fmt.Fprintln(t, "MODULE\tSTATUS\tOPTIONS")
	for _, n := range names {
		opts, on := mods[n]
		before, had := was[n]
		status := "applied"
		switch {
		case !on:
			status, opts = "removing", before
		case !had || !reflect.DeepEqual(opts, before):
			status = "pending"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\n", n, status, compact(opts))
	}
	t.Flush()
	for _, n := range names {
		if _, on := mods[n]; !on || !reflect.DeepEqual(mods[n], was[n]) {
			fmt.Fprintf(w, "\npending changes: vex apply\n")
			break
		}
	}
}

func localListAll(s *fleet.Standalone, cat *catalog.Catalog, w io.Writer) {
	mods := localModules(s)
	t := table(w)
	fmt.Fprintln(t, "MODULE\tON\tPLATFORMS\tDESCRIPTION")
	for _, m := range fleet.StandaloneModules(cat) {
		on := "-"
		if _, ok := mods[m.Name]; ok {
			on = "yes"
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", m.Name, on, strings.Join(m.Platforms, ", "), m.Description)
	}
	t.Flush()
	var fleetOnly []string
	for n := range fleet.Unavailable {
		fleetOnly = append(fleetOnly, n)
	}
	sort.Strings(fleetOnly)
	fmt.Fprintf(w, "\nin a fleet only: %s\n", strings.Join(fleetOnly, ", "))
}

func localInspect(s *fleet.Standalone, cat *catalog.Catalog, name string, w, stderr io.Writer) int {
	var facts []string
	if m := cat.Modules[name]; m != nil {
		if ok, why := fleet.Usable(m); !ok {
			facts = append(facts, "outside a fleet: no, "+why)
		}
	}
	cur, _ := localModules(s)[name].(map[string]any)
	return inspectModule(cat, name, cur, facts, w, stderr)
}

// inspectModule shows a module, more facts about it, and its options with
// the values cur sets.
func inspectModule(cat *catalog.Catalog, name string, cur map[string]any, more []string, w, stderr io.Writer) int {
	m := cat.Modules[name]
	if m == nil {
		fmt.Fprintf(stderr, "✗ unknown module %q (vex ls -a lists them)\n", name)
		return 1
	}
	fmt.Fprintf(w, "%s — %s\n", m.Name, m.Description)
	var facts []string
	if len(m.Owns) > 0 {
		facts = append(facts, "owns: "+strings.Join(m.Owns, ", "))
	}
	if len(m.Contributes) > 0 {
		facts = append(facts, "contributes: "+strings.Join(m.Contributes, ", "))
	}
	facts = append(facts, more...)
	if len(facts) > 0 {
		fmt.Fprintln(w, strings.Join(facts, "   "))
	}
	fmt.Fprintln(w)
	t := table(w)
	fmt.Fprintln(t, "OPTION\tVALUE\tDEFAULT\tALLOWED")
	var rows func(prefix string, schema *jsonx.Object, cur map[string]any)
	rows = func(prefix string, schema *jsonx.Object, cur map[string]any) {
		props := schema.Object("properties")
		if props == nil {
			return
		}
		required := map[string]bool{}
		if v, ok := schema.Get("required"); ok {
			if arr, ok := v.([]any); ok {
				for _, r := range arr {
					if s, ok := r.(string); ok {
						required[s] = true
					}
				}
			}
		}
		keys := props.Keys()
		sort.Strings(keys)
		for _, k := range keys {
			if prefix == "" && k == "enable" {
				continue // vex add turns it on
			}
			p := props.Object(k)
			if p.String("type") == "object" && p.Object("properties") != nil {
				sub, _ := cur[k].(map[string]any)
				rows(prefix+k+".", p, sub)
				continue
			}
			value := "-"
			if v, ok := cur[k]; ok {
				value = shortJSON(v)
			}
			def := "-"
			if v, ok := p.Get("default"); ok {
				def = shortJSON(v)
			} else if required[k] {
				def = "(required)"
			}
			fmt.Fprintf(t, "%s%s\t%s\t%s\t%s\n", prefix, k, value, def, allowed(p))
		}
	}
	rows("", m.Options, cur)
	t.Flush()
	return 0
}

func shortJSON(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	out := string(b)
	if out == "null" {
		return "none"
	}
	if len(out) > 30 {
		out = out[:29] + "…"
	}
	return out
}

// allowed describes an option's values: its choices, or its type.
func allowed(p *jsonx.Object) string {
	if v, ok := p.Get("enum"); ok {
		if arr, ok := v.([]any); ok {
			var s []string
			for _, e := range arr {
				s = append(s, shortJSON(e))
			}
			return strings.Join(s, " | ")
		}
	}
	if t := p.String("type"); t != "" {
		if t == "array" {
			if items := p.Object("items"); items != nil && items.String("type") != "" {
				return "list of " + items.String("type")
			}
			return "list"
		}
		return t
	}
	if v, ok := p.Get("anyOf"); ok {
		if arr, ok := v.([]any); ok {
			var s []string
			for _, e := range arr {
				if o, ok := e.(*jsonx.Object); ok && o.String("type") != "" {
					s = append(s, strings.Replace(o.String("type"), "null", "none", 1))
				}
			}
			return strings.Join(s, " or ")
		}
	}
	return ""
}

// flakeRoot is the nearest directory at or above dir with a flake.nix.
func flakeRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "flake.nix")); err == nil {
			return d, nil
		}
		if d == filepath.Dir(d) {
			return "", fmt.Errorf("no flake.nix in %s or above it: vex.json belongs inside your NixOS flake", abs)
		}
	}
}

func localApply(s *fleet.Standalone, cat *catalog.Catalog, host string, dry bool, stdout, stderr io.Writer) int {
	fail := func(format string, args ...any) int {
		fmt.Fprintf(stderr, "✗ "+format+"\n", args...)
		return 1
	}
	if ps := fleet.CheckStandalone(s.File, cat); len(ps) > 0 {
		for _, p := range ps {
			fmt.Fprintf(stderr, "✗ %s\n", p)
		}
		return 1
	}
	root, err := flakeRoot(filepath.Dir(s.Path))
	if err != nil {
		return fail("%v", err)
	}
	if host == "" {
		if host, err = os.Hostname(); err != nil {
			return fail("%v", err)
		}
	}
	// A flake in git only sees the files git knows about.
	if _, err := localRun(false, stderr, "git", "-C", root, "rev-parse", "--git-dir"); err == nil {
		abs, _ := filepath.Abs(s.Path)
		if _, err := localRun(false, stderr, "git", "-C", root, "ls-files", "--error-unmatch", abs); err != nil {
			return fail("git doesn't know %s, so your flake can't read it: git add %s", s.Path, s.Path)
		}
	}
	fmt.Fprintf(stdout, "checking what changes…\n")
	if in, err := inspect(root, host, applied(), owned(cat, changedModules(s)), stderr); err != nil {
		fmt.Fprintf(stdout, "  (couldn't check: %s)\n", firstLine(err))
	} else {
		printChanges(in, stdout)
		printOverlaps(in, nil, stdout)
	}
	switched, code := buildAndSwitch(root, host, dry, stdout, stderr)
	if switched {
		fmt.Fprintln(stdout)
		localList(s, cat, stdout)
	}
	return code
}

// buildAndSwitch builds a machine of the flake at root, shows how its
// packages change, and (unless dry) switches this machine to it.
func buildAndSwitch(root, host string, dry bool, stdout, stderr io.Writer) (switched bool, code int) {
	fail := func(format string, args ...any) (bool, int) {
		fmt.Fprintf(stderr, "✗ "+format+"\n", args...)
		return false, 1
	}
	attr := fmt.Sprintf("%s#nixosConfigurations.%q.config.system.build.toplevel", root, host)
	fmt.Fprintf(stdout, "building %s…\n", host)
	out, err := localRun(true, stderr, "nix", "build", "--no-link", "--print-out-paths", attr)
	if err != nil {
		return fail("build failed (%v)", err)
	}
	current, _ := filepath.EvalSymlinks("/run/current-system")
	if out == current {
		fmt.Fprintf(stdout, "no changes: this machine already runs it\n")
		return false, 0
	}
	if diff, err := localRun(false, stderr, "nix", "store", "diff-closures", "/run/current-system", out); err == nil {
		if diff == "" {
			fmt.Fprintf(stdout, "  (no package changes)\n")
		}
		for _, line := range strings.Split(diff, "\n") {
			if line != "" {
				fmt.Fprintf(stdout, "  %s\n", line)
			}
		}
	}
	if dry {
		fmt.Fprintf(stdout, "dry run: built, not switched (%s)\n", out)
		return false, 0
	}
	sudo := func(args ...string) []string {
		if os.Geteuid() == 0 {
			return args
		}
		return append([]string{"sudo"}, args...)
	}
	fmt.Fprintf(stdout, "switching…\n")
	for _, cmd := range [][]string{
		sudo("nix-env", "-p", "/nix/var/nix/profiles/system", "--set", out),
		sudo(out+"/bin/switch-to-configuration", "switch"),
	} {
		if _, err := localRun(true, stderr, cmd[0], cmd[1:]...); err != nil {
			return fail("switch failed (%v); the previous system is still in the boot menu", err)
		}
	}
	fmt.Fprintf(stdout, "✓ switched\n")
	return true, 0
}

// changedModules are the modules in vex.json or in the running system.
func changedModules(s *fleet.Standalone) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]any{localModules(s), applied()} {
		for n := range m {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

func firstLine(err error) string {
	s := strings.TrimSpace(err.Error())
	if i := strings.LastIndex(s, "error:"); i >= 0 {
		s = strings.TrimSpace(s[i+len("error:"):])
	}
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// checkAdded warns, after vex add, about options the new module owns that
// the machine's own configuration sets too. It needs the flake: without
// one (or with vex.json unknown to git) it says nothing.
func checkAdded(s *fleet.Standalone, cat *catalog.Catalog, module, host string, stdout, stderr io.Writer) {
	root, err := flakeRoot(filepath.Dir(s.Path))
	if err != nil {
		return
	}
	if _, err := localRun(false, stderr, "git", "-C", root, "rev-parse", "--git-dir"); err == nil {
		abs, _ := filepath.Abs(s.Path)
		if _, err := localRun(false, stderr, "git", "-C", root, "ls-files", "--error-unmatch", abs); err != nil {
			return
		}
	}
	if host == "" {
		if host, err = os.Hostname(); err != nil {
			return
		}
	}
	owns := owned(cat, []string{module})
	if len(owns) == 0 {
		return
	}
	fmt.Fprintf(stdout, "  checking your configuration for what %s owns…\n", module)
	in, err := inspect(root, host, applied(), owns, stderr)
	if err != nil {
		fmt.Fprintf(stdout, "  (couldn't check: %s)\n", firstLine(err))
		return
	}
	printOverlaps(in, map[string]bool{module: true}, stdout)
}
