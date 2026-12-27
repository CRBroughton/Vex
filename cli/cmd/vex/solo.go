package main

// vex on a computer vex install set up: a repo with one host and no fleet.
// The commands are those of a machine outside a fleet (local.go), so the
// machine needs no naming, but every module works, desktop included.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/fleet"
)

// soloHost is the one machine of the repo at dir, if it has just one and
// is no fleet: no fleet.json, agent or server.
func soloHost(dir string) (string, bool) {
	if _, err := os.Stat(filepath.Join(dir, "fleet.json")); err == nil {
		return "", false
	}
	f, err := fleet.Load(dir)
	if err != nil || len(f.Hosts) != 1 {
		return "", false
	}
	name := f.HostNames()[0]
	for _, m := range fleet.ModulesOn(f.Hosts[name]) {
		if fleetOnly(m) {
			return "", false
		}
	}
	return name, true
}

func fleetOnly(module string) bool { return module == "agent" || module == "server" }

// isSolo reports whether a command is meant for the one machine of a solo
// repo here. Naming a target, or a fleet flag, asks for the fleet command.
func isSolo(args []string) bool {
	flags, rest := splitFlags(args)
	for _, f := range []string{"file", "dir", "commit", "push"} {
		if has(flags, f) {
			return false
		}
	}
	if _, ok := soloHost("."); !ok {
		return false
	}
	if len(rest) > 0 {
		if f, err := fleet.Load("."); err == nil {
			if _, err := f.ResolveTarget(rest[0]); err == nil {
				return false
			}
		}
	}
	return true
}

func runSolo(op string, args []string, stdout, stderr io.Writer) int {
	flags, args := splitFlags(args)
	stop := func(err error) int {
		fmt.Fprintf(stderr, "✗ %v\n", err)
		return 1
	}
	cat, f, err := loadFleet(".")
	if err != nil {
		return stop(err)
	}
	name, _ := soloHost(".")
	switch op {
	case "ls", "list":
		all := has(flags, "all") || len(args) > 0 && args[0] == "-a"
		on := 0
		t := table(stdout)
		if all {
			fmt.Fprintln(t, "MODULE\tON\tDESCRIPTION")
		} else {
			fmt.Fprintln(t, "MODULE\tOPTIONS")
		}
		for _, e := range fleet.Machine(f, cat, name) {
			if fleetOnly(e.Module.Name) {
				continue
			}
			isOn := e.Source != fleet.Off && e.Source != fleet.OffHere
			if isOn {
				on++
			}
			switch {
			case all && isOn:
				fmt.Fprintf(t, "%s\tyes\t%s\n", e.Module.Name, e.Module.Description)
			case all:
				fmt.Fprintf(t, "%s\t-\t%s\n", e.Module.Name, e.Module.Description)
			case isOn:
				fmt.Fprintf(t, "%s\t%s\n", e.Module.Name, compact(plain(e.Opts)))
			}
		}
		if !all && on == 0 {
			fmt.Fprintln(stdout, "no modules on this computer yet: vex ls -a to see them all, vex add <module> to turn one on")
			return 0
		}
		t.Flush()
		return 0
	case "inspect":
		if len(args) != 1 {
			return stop(fmt.Errorf("vex inspect <module>"))
		}
		var opts any
		for _, e := range fleet.Machine(f, cat, name) {
			if e.Module.Name == args[0] {
				opts = plain(e.Opts)
			}
		}
		cur, _ := opts.(map[string]any)
		return inspectModule(cat, args[0], cur, nil, stdout, stderr)
	case "apply":
		problems := fleet.Check(f, cat)
		for _, p := range problems {
			fmt.Fprintf(stderr, "✗ %s\n", p)
		}
		if len(problems) > 0 {
			return 1
		}
		root, err := filepath.Abs(".")
		if err != nil {
			return stop(err)
		}
		_, code := buildAndSwitch(root, name, has(flags, "dry"), stdout, stderr)
		return code
	case "rm":
		op = "remove"
	}
	if (op == "add" || op == "set") && len(args) > 0 {
		if m, _, _ := strings.Cut(args[0], "."); fleetOnly(m) {
			return stop(fmt.Errorf("%s can't be used outside a fleet: %s", m, fleet.Unavailable[m]))
		}
	}
	e, err := parseEdit(op, append([]string{"host:" + name}, args...), f)
	if err != nil {
		return stop(fmt.Errorf("wrong arguments for %s (vex help)", op))
	}
	file, err := e.Apply(f, cat)
	if err != nil {
		return stop(err)
	}
	if err := f.Save(file); err != nil {
		return stop(err)
	}
	fmt.Fprintf(stdout, "✓ %s\n  next: vex apply\n", localMessage(e, file.Rel))
	return 0
}
