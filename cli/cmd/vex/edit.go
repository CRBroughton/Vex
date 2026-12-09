package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

// splitFlags separates --flags (anywhere) from positional arguments.
func splitFlags(args []string) (flags map[string]string, rest []string) {
	flags = map[string]string{}
	for _, a := range args {
		if name, ok := strings.CutPrefix(a, "--"); ok && name != "" {
			k, v, _ := strings.Cut(name, "=")
			flags[k] = v
			continue
		}
		rest = append(rest, a)
	}
	return flags, rest
}

const editUsage = `Usage (in a fleet repo):
  vex add <target> <module> [option=value ...]   turn a module on
  vex remove <target> <module>                   turn a module off
  vex set <target> <module>.<option> <value>     set an option (value is JSON or plain text)
  vex unset <target> <module>.<option>           back to the option's default
  vex list [target]                              what is on, and what could be

  <target> is a host, or user:<name> for a user's Home Manager modules.
  --dir=<fleet>   fleet repo (default .)
  --commit        commit the change     --push   commit and push it`

// parseEdit turns positional arguments into an edit.
func parseEdit(op string, args []string, f *fleet.Fleet) (fleet.Edit, error) {
	need := map[string]int{"add": 2, "remove": 2, "set": 3, "unset": 2}[op]
	if len(args) < need || (op != "add" && len(args) > need) {
		return fleet.Edit{}, fmt.Errorf("wrong arguments for %s\n%s", op, editUsage)
	}
	t, err := f.ResolveTarget(args[0])
	if err != nil {
		return fleet.Edit{}, err
	}
	e := fleet.Edit{Op: op, Target: t}
	switch op {
	case "add":
		e.Module = args[1]
		opts, err := fleet.ParseAssignments(args[2:])
		if err != nil {
			return fleet.Edit{}, err
		}
		e.Value = opts
	case "remove":
		e.Module = args[1]
	case "set", "unset":
		parts := strings.Split(args[1], ".")
		if len(parts) < 2 {
			return fleet.Edit{}, fmt.Errorf("%q: name the option as <module>.<option>, e.g. agent.operation", args[1])
		}
		e.Module, e.Path = parts[0], parts[1:]
		if op == "set" {
			e.Value = fleet.ParseValue(args[2])
		}
	}
	return e, nil
}

func runEdit(op string, args []string, stdout, stderr io.Writer) int {
	flags, args := splitFlags(args)
	root := "."
	if d, ok := flags["dir"]; ok {
		root = d
	}
	cat, f, err := loadFleet(root)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	e, err := parseEdit(op, args, f)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	file, err := e.Apply(f, cat)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := f.Save(file); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: %s\n", file.Rel, strings.SplitN(e.Message(), ": ", 2)[1])

	_, commit := flags["commit"]
	_, push := flags["push"]
	if !commit && !push {
		fmt.Fprintf(stdout, "commit and push to deploy, or rerun with --push\n")
		return 0
	}
	repo := gitrepo.Repo{Dir: root}
	rev, err := repo.Commit(e.Message(), "", file.Rel)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "committed %.7s\n", rev)
	if push {
		branch, _ := repo.Git("rev-parse", "--abbrev-ref", "HEAD")
		if _, err := repo.Git("push", "--quiet", "origin", branch); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "pushed; the fleet server builds it and %s follows once it is built\n", e.Target)
	}
	return 0
}

func loadFleet(root string) (*catalog.Catalog, *fleet.Fleet, error) {
	cat, err := loadCatalog()
	if err != nil {
		return nil, nil, err
	}
	f, err := fleet.Load(root)
	return cat, f, err
}

func runList(args []string, stdout, stderr io.Writer) int {
	flags, args := splitFlags(args)
	root := "."
	if d, ok := flags["dir"]; ok {
		root = d
	}
	cat, f, err := loadFleet(root)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		for _, h := range f.HostNames() {
			fmt.Fprintf(stdout, "%-20s %s\n", h, strings.Join(fleet.ModulesOn(f.Hosts[h]), " "))
		}
		for _, u := range f.UserNames() {
			fmt.Fprintf(stdout, "%-20s %s\n", "user:"+u, strings.Join(fleet.ModulesOn(f.Users[u]), " "))
		}
		return 0
	}
	t, err := f.ResolveTarget(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	printModules(cat, f, t, stdout)
	return 0
}

// printModules lists every module a target could have, marking those on.
func printModules(cat *catalog.Catalog, f *fleet.Fleet, t fleet.Target, w io.Writer) {
	if t.Kind == "host" {
		// ● on this machine, ★ its user's default, ✦ a default it changes, ○ off.
		marks := map[fleet.Source]string{fleet.Off: " ", fleet.OnHost: "●", fleet.Default: "★", fleet.Changed: "✦", fleet.OffHere: "○"}
		for _, e := range fleet.Machine(f, cat, t.Name) {
			note := ""
			switch e.Source {
			case fleet.Default:
				note = " (" + e.User + "'s default)"
			case fleet.Changed:
				note = " (" + e.User + "'s default, changed here)"
			case fleet.OffHere:
				note = " (" + e.User + "'s default, off here)"
			}
			fmt.Fprintf(w, "%s %-14s %s%s\n", marks[e.Source], e.Module.Name, e.Module.Description, note)
		}
		return
	}
	file := f.Hosts[t.Name]
	kind := "nixos"
	if t.Kind == "user" {
		file, kind = f.Users[t.Name], "home"
	}
	on := map[string]bool{}
	for _, m := range fleet.ModulesOn(file) {
		on[m] = true
	}
	for _, m := range cat.For(kind) {
		mark := " "
		if on[m.Name] {
			mark = "●"
		}
		fmt.Fprintf(w, "%s %-14s %s\n", mark, m.Name, m.Description)
	}
}
