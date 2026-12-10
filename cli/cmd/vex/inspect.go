package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/CRBroughton/vex/cli/internal/catalog"
)

// inspectNix evaluates a standalone machine for vex apply and vex add:
// what a change does to the options its modules own, and which of them
// the machine's own configuration sets too.
//
//go:embed inspect.nix
var inspectNix string

type inspection struct {
	Changes []struct {
		Module string  `json:"module"`
		Key    string  `json:"key"`
		Before *string `json:"before"`
		After  *string `json:"after"`
	} `json:"changes"`
	Overlaps []struct {
		Module string  `json:"module"`
		Option string  `json:"option"`
		File   string  `json:"file"`
		Value  string  `json:"value"`
		Vex    *string `json:"vex"`
	} `json:"overlaps"`
}

// nixString quotes s as a Nix string.
func nixString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", `\${`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// owned lists what the given modules own, as inspect.nix takes it.
func owned(cat *catalog.Catalog, modules []string) []map[string]string {
	var out []map[string]string
	for _, name := range modules {
		if m := cat.Modules[name]; m != nil {
			for _, p := range m.Owns {
				out = append(out, map[string]string{"module": name, "path": p})
			}
		}
	}
	return out
}

// inspect evaluates the machine with the modules it runs now (applied)
// and with vex.json, comparing what owns lists.
func inspect(root, host string, applied map[string]any, owns []map[string]string, stderr io.Writer) (*inspection, error) {
	if applied == nil {
		applied = map[string]any{}
	}
	a, _ := json.Marshal(applied)
	o, _ := json.Marshal(owns)
	expr := fmt.Sprintf("sys: (%s) { inherit sys; applied = builtins.fromJSON %s; owns = builtins.fromJSON %s; }",
		inspectNix, nixString(string(a)), nixString(string(o)))
	out, err := localRun(false, stderr, "nix", "eval", "--json",
		fmt.Sprintf("%s#nixosConfigurations.%q", root, host), "--apply", expr)
	if err != nil {
		return nil, err
	}
	var in inspection
	if err := json.Unmarshal([]byte(out), &in); err != nil {
		return nil, fmt.Errorf("reading what nix said: %v", err)
	}
	return &in, nil
}

// storeSource is the start of a flake's copy in the store.
var storeSource = regexp.MustCompile(`^/nix/store/[a-z0-9]{32}-source/?`)

func relFile(f string) string {
	if r := storeSource.ReplaceAllString(f, ""); r != "" {
		return r
	}
	return f
}

// printChanges shows how a change moves the options modules own.
func printChanges(in *inspection, w io.Writer) {
	if len(in.Changes) == 0 {
		fmt.Fprintf(w, "  (no setting changes in what vex modules own)\n")
		return
	}
	by := map[string][]int{}
	var mods []string
	for i, c := range in.Changes {
		if _, ok := by[c.Module]; !ok {
			mods = append(mods, c.Module)
		}
		by[c.Module] = append(by[c.Module], i)
	}
	sort.Strings(mods)
	unset := func(s *string) string {
		if s == nil {
			return "(unset)"
		}
		return *s
	}
	for _, m := range mods {
		fmt.Fprintf(w, "  %s\n", m)
		t := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
		for _, i := range by[m] {
			c := in.Changes[i]
			fmt.Fprintf(t, "    %s\t%s → %s\n", c.Key, unset(c.Before), unset(c.After))
		}
		t.Flush()
	}
}

// printOverlaps warns about options a module owns that the machine's own
// configuration sets too. only limits it to some modules (nil: all).
func printOverlaps(in *inspection, only map[string]bool, w io.Writer) {
	first := true
	for _, o := range in.Overlaps {
		if only != nil && !only[o.Module] {
			continue
		}
		if first {
			fmt.Fprintf(w, "! your own configuration sets options a vex module owns:\n")
			first = false
		}
		fmt.Fprintf(w, "    %s = %s   (%s)\n", o.Option, o.Value, relFile(o.File))
		switch {
		case o.Vex == nil:
			fmt.Fprintf(w, "      yours wins over %s here; drop it to let %s decide\n", o.Module, o.Module)
		case *o.Vex == o.Value:
			fmt.Fprintf(w, "      %s sets it the same: fine; drop yours to let %s decide\n", o.Module, o.Module)
		default:
			fmt.Fprintf(w, "      %s sets %s: these conflict; drop yours, or change %s's options (vex inspect %s)\n", o.Module, *o.Vex, o.Module, o.Module)
		}
	}
}
