package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
	"github.com/CRBroughton/vex/cli/internal/status"
	"github.com/CRBroughton/vex/cli/internal/tui"
)

const serveHelp = `Commands (ssh vex@<server> <command>; no command opens the dashboard):
  status                                       every host you can see, and how it is doing
  log [host]                                   the activity feed
  list [target]                                modules on each host, or what one could have
  add <target> <module> [option=value ...]     turn a module on
  remove <target> <module>                     turn a module off
  set <target> <module>.<option> <value>       set an option
  unset <target> <module>.<option>             back to its default
  whoami                                       who you are and what you may change
  machine new|hardware                         (admins; used by vex join) add a machine
  image <host> > <host>.img.zst                a Raspberry Pi's SD card image, made when it was added
  machine remove <name>                        (admins) take a machine out of the fleet
  server move <machine>                        (admins) make another machine of the fleet its server
  install-key                                  the key a machine lets in for the dashboard to install it
  hold <host> [commit]                         keep a machine at what it runs (or a commit) while the fleet moves on
  rollback <host> <commit>                     take a machine back to an older commit, held there
  release <host>                               back to the newest commit
  revert <commit>                              (admins) a new commit undoing one, for the whole fleet
  retry                                        build the newest commit again
  commits                                      the fleet's newest commits
  updates                                      when the server checks for updates, and any waiting
  updates check | apply | drop                 (admins) check now; apply or drop the update waiting
  action <host> reboot | restart <unit> | gc [keep] | deploy   run on the machine, within a minute of its next report
  health                                       when machines get warnings
  health set disk=90 memory=90 generations=30 server=60 workstation=4320 behind=7   (admins; minutes, days)
  updates set every=week day=sunday at=03:00 then=wait inputs=vex,…   (admins) change when and what
Changes are committed to the fleet repo as you, built by the server, and
deployed by each machine once built. <target> is a host or user:<name>.`

// serveConfig is where vex serve finds the hub's state on the server.
type serveConfig struct {
	store         hub.Store
	builderStatus string
	socket        string
}

func newServeConfig(flags map[string]string) serveConfig {
	return serveConfig{
		store:         hub.Store{Dir: flagOr(flags, "state", "/var/lib/vex")},
		builderStatus: flagOr(flags, "builder-status", "/var/lib/vex-builder/status.json"),
		socket:        flagOr(flags, "socket", "/run/vex/hub.sock"),
	}
}

func (c serveConfig) view(p *access.Person, events int) *fleetview.View {
	return fleetview.Build(fleetview.Source{
		Store: c.store, BuilderStatus: c.builderStatus, CanSee: p.CanSee, Events: events,
	}, time.Now())
}

// runKeys is sshd's AuthorizedKeysCommand: for the vex user, every key in
// fleet.json, each forced to `vex serve --as <person>`.
func runKeys(args []string, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if len(rest) == 1 && rest[0] == "nix-ssh" {
		return nixSSHKeys(newServeConfig(flags).store.RepoDir(), stdout)
	}
	if len(rest) != 1 || rest[0] != flagOr(flags, "user", "vex") {
		return 0 // sshd asks for every user; only vex logs in through fleet.json
	}
	people, err := access.Load(newServeConfig(flags).store.RepoDir())
	if err != nil {
		fmt.Fprintf(stderr, "vex keys: %v\n", err)
		return 1
	}
	// --vex names the program sshd runs: os.Executable would be the binary
	// behind a wrapper, without the PATH the wrapper sets (git).
	self := flags["vex"]
	if self == "" {
		var err error
		if self, err = os.Executable(); err != nil {
			fmt.Fprintf(stderr, "vex keys: %v\n", err)
			return 1
		}
	}
	for _, line := range people.AuthorizedKeys(self) {
		fmt.Fprintln(stdout, line)
	}
	return 0
}

// nixSSHKeys is nix-ssh's keys (the store over SSH, read-only): every
// machine's host key in the hub's clone, so a machine vex join is
// installing may fetch the fleet's builds as soon as the hub adds it.
func nixSSHKeys(repo string, stdout io.Writer) int {
	pubs, _ := filepath.Glob(filepath.Join(repo, "hosts", "*", "host-key.pub"))
	for _, p := range pubs {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if key := strings.TrimSpace(string(data)); strings.HasPrefix(key, "ssh-") && !strings.ContainsAny(key, "\n\r") {
			fmt.Fprintln(stdout, "restrict "+key)
		}
	}
	return 0
}

// runServe handles one SSH session: the forced command of a fleet.json key.
func runServe(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	name := flags["as"]
	if name == "" && len(rest) > 0 {
		name = rest[0]
	}
	cfg := newServeConfig(flags)
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }
	people, err := access.Load(cfg.store.RepoDir())
	if err != nil {
		return fail(err)
	}
	p, err := people.Person(name)
	if err != nil {
		return fail(err)
	}

	words, err := shellWords(os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err != nil {
		return fail(err)
	}
	if os.Getenv("SSH_CONNECTION") != "" { // a person, not a join the hub runs
		how := "dashboard"
		if len(words) > 0 {
			how = words[0]
		}
		_ = cfg.store.MarkSeen(p.Name, how)
	}
	if len(words) == 0 {
		if isTerminal(stdin) {
			return runDashboard(cfg, p, stderr)
		}
		words = []string{"help"}
	}
	switch words[0] {
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, serveHelp)
	case "status":
		cfg.view(p, 0).WriteStatus(stdout)
	case "log", "events":
		v := cfg.view(p, 200)
		if len(words) > 1 {
			kept := v.Events[:0]
			for _, e := range v.Events {
				if e.Host == words[1] {
					kept = append(kept, e)
				}
			}
			v.Events = kept
		}
		v.WriteEvents(stdout)
	case "whoami":
		what := "hosts " + strings.Join(p.Hosts, ", ")
		if p.Admin() {
			what = "everything (admin)"
		}
		fmt.Fprintf(stdout, "%s; may change %s\n", p.Name, what)
	case "list":
		return serveList(cfg, p, words[1:], stdout, stderr)
	case "updates":
		return serveUpdates(cfg, p, words[1:], stdout, stderr)
	case "action":
		return serveAction(cfg, p, words[1:], stdout, stderr)
	case "health":
		return serveHealth(cfg, p, words[1:], stdout, stderr)
	case "hold", "release", "rollback", "revert", "retry", "commits":
		return serveOps(cfg, p, words, stdout, stderr)
	case "install-key":
		key, err := cfg.store.InstallKeyPub()
		if err != nil {
			return fail(fmt.Errorf("the server has no install key yet: %v", err))
		}
		fmt.Fprintln(stdout, key)
	case "add", "remove", "set", "unset":
		return serveEdit(cfg, p, words[0], words[1:], stdout, stderr)
	case "machine":
		return serveMachine(cfg, p, words[1:], stdin, stdout, stderr)
	case "server":
		return serveServer(cfg, p, words[1:], stdout, stderr)
	case "image":
		return serveImage(cfg, p, words[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n\n%s\n", words[0], serveHelp)
		return 1
	}
	return 0
}

func serveList(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if t := claimedTarget(args[0]); !(p.CanEdit(t) == nil || (t.Kind == "host" && p.CanSee(t.Name))) {
			fmt.Fprintf(stderr, "error: %s may not see %s (fleet.json)\n", p.Name, t)
			return 1
		}
	}
	cat, f, err := loadFleet(cfg.store.RepoDir())
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		for _, h := range f.HostNames() {
			if p.CanSee(h) {
				fmt.Fprintf(stdout, "%-20s %s\n", h, strings.Join(fleet.ModulesOn(f.Hosts[h]), " "))
			}
		}
		for _, u := range f.UserNames() {
			if p.CanEdit(fleet.Target{Kind: "user", Name: u}) == nil {
				fmt.Fprintf(stdout, "%-20s %s\n", "user:"+u, strings.Join(fleet.ModulesOn(f.Users[u]), " "))
			}
		}
		return 0
	}
	t, err := f.ResolveTarget(args[0])
	if err == nil && t.Kind == "host" && !p.CanSee(t.Name) {
		err = fmt.Errorf("%s may not see %s (fleet.json)", p.Name, t)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	printModules(cat, f, t, stdout)
	return 0
}

func serveEdit(cfg serveConfig, p *access.Person, op string, args []string, stdout, stderr io.Writer) int {
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }
	// Permission first: errors about unknown targets list the fleet's hosts.
	if len(args) > 0 {
		if err := p.CanEdit(claimedTarget(args[0])); err != nil {
			return fail(err)
		}
	}
	cat, f, err := loadFleet(cfg.store.RepoDir())
	if err != nil {
		return fail(err)
	}
	e, err := parseEdit(op, args, f)
	if err != nil {
		return fail(err)
	}
	if err := p.CanEdit(e.Target); err != nil {
		return fail(err)
	}
	// Check here for a quick answer; the hub checks again on the fresh repo.
	if _, err := e.Apply(f, cat); err != nil {
		return fail(err)
	}
	resp, err := hub.SendEdit(cfg.socket, hub.EditRequest{Edit: e, Author: p.Author()})
	if err != nil {
		return fail(err)
	}
	if resp.Error != "" {
		return fail(fmt.Errorf("%s", resp.Error))
	}
	fmt.Fprintf(stdout, "%s (%.7s)\n", strings.SplitN(e.Message(), ": ", 2)[1], resp.Rev)
	if e.Target.Kind == "host" {
		fmt.Fprintf(stdout, "the server builds it now; %s deploys once it is built (ssh vex@… status)\n", e.Target.Name)
	}
	return 0
}

// shellWords splits an SSH command line like a shell would for plain
// words, quotes and backslashes; nothing is expanded or run.
func shellWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord, quote := false, rune(0)
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("unfinished quote in %q", s)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// claimedTarget is what a target argument names, before looking it up:
// host:<n> or a bare name is a host, user:<n> a user.
func claimedTarget(spec string) fleet.Target {
	if name, ok := strings.CutPrefix(spec, "user:"); ok {
		return fleet.Target{Kind: "user", Name: name}
	}
	return fleet.Target{Kind: "host", Name: strings.TrimPrefix(spec, "host:")}
}

// serveMachine is how vex join adds a machine: `machine new` and `machine
// hardware`, a JSON request on stdin and the hub's JSON answer on stdout.
// Admins only: a new machine gets secrets and a place in everyone's fleet.
func serveMachine(cfg serveConfig, p *access.Person, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	answer := func(v any, failed bool) int {
		_ = json.NewEncoder(stdout).Encode(v)
		if failed {
			return 1
		}
		return 0
	}
	if len(args) >= 3 && args[0] == "progress" {
		// vex join's steps, for the dashboard: progress [--failed] <name> <step>
		if !p.Admin() {
			fmt.Fprintf(stderr, "error: %s may not add machines (only admins, fleet.json)\n", p.Name)
			return 1
		}
		failed := args[1] == "--failed"
		if failed {
			args = args[1:]
		}
		if len(args) < 3 {
			fmt.Fprintln(stderr, "usage: machine progress [--failed] <name> <step>")
			return 2
		}
		resp, err := hub.SendProgress(cfg.socket, hub.ProgressRequest{Name: args[1], Step: strings.Join(args[2:], " "), Failed: failed, Author: p.Author()})
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return 0
	}
	if len(args) == 2 && args[0] == "remove" {
		if !p.Admin() {
			fmt.Fprintf(stderr, "error: %s may not remove machines (only admins, fleet.json)\n", p.Name)
			return 1
		}
		resp, err := hub.SendRemove(cfg.socket, hub.RemoveRequest{Name: args[1], Author: p.Author()})
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "removed %s (%.7s); wipe or switch it off, it no longer gets updates\n", args[1], resp.Rev)
		if resp.Message != "" {
			fmt.Fprintln(stdout, resp.Message)
		}
		return 0
	}
	if len(args) != 1 || (args[0] != "new" && args[0] != "hardware") {
		fmt.Fprintln(stderr, "usage: machine remove <name>, or machine new|hardware < request.json (vex join sends these)")
		return 2
	}
	if !p.Admin() {
		return answer(hub.EditResponse{Error: p.Name + " may not add machines (only admins, fleet.json)", UserError: true}, true)
	}
	body, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		return answer(hub.EditResponse{Error: err.Error()}, true)
	}
	if args[0] == "hardware" {
		var req hub.HardwareRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return answer(hub.EditResponse{Error: "request: " + err.Error(), UserError: true}, true)
		}
		req.Author = p.Author()
		resp, err := hub.SendHardware(cfg.socket, req)
		if err != nil {
			resp.Error = err.Error()
		}
		return answer(resp, resp.Error != "")
	}
	var req hub.MachineRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return answer(hub.MachineResponse{Error: "request: " + err.Error(), UserError: true}, true)
	}
	req.Author = p.Author()
	if os.Getenv("SSH_CONNECTION") != "" {
		req.PlainKey = false // only for joins the hub runs, never over the network
	}
	resp, err := hub.SendMachine(cfg.socket, req)
	if err != nil {
		resp.Error = err.Error()
	}
	return answer(resp, resp.Error != "")
}

func serveOps(cfg serveConfig, p *access.Person, words []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage: hold <host> [commit] | rollback <host> <commit> | release <host> | revert <commit> | retry | commits")
		return 2
	}
	if words[0] == "commits" {
		for _, c := range hub.Commits(cfg.store.RepoDir(), 20) {
			fmt.Fprintf(stdout, "%.7s  %s  (%s)\n", c.Rev, c.Subject, c.Author)
		}
		return 0
	}
	req := hub.OpsRequest{Op: words[0]}
	args := words[1:]
	switch req.Op {
	case "hold":
		if len(args) < 1 || len(args) > 2 {
			return usage()
		}
		req.Host = args[0]
		if len(args) == 2 {
			req.Rev = args[1]
		} else {
			for _, h := range cfg.view(p, 0).Hosts {
				if h.Name == req.Host {
					req.Rev = h.Deployed
				}
			}
			if req.Rev == "" {
				fmt.Fprintf(stderr, "error: %s has not reported what it runs; give a commit\n", req.Host)
				return 1
			}
		}
	case "rollback":
		if len(args) != 2 {
			return usage()
		}
		req.Host, req.Rev = args[0], args[1]
		for _, h := range cfg.view(p, 0).Hosts {
			if h.Name == req.Host {
				req.From = h.Deployed
			}
		}
	case "release":
		if len(args) != 1 {
			return usage()
		}
		req.Host = args[0]
	case "revert":
		if len(args) != 1 {
			return usage()
		}
		req.Rev = args[0]
	case "retry":
		if len(args) != 0 {
			return usage()
		}
	}
	if err := canOps(p, req); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	req.Author = p.Author()
	resp, err := hub.SendOps(cfg.socket, req)
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	switch {
	case resp.Rev != "":
		fmt.Fprintf(stdout, "%s (%.7s): the server builds it, then the machine deploys it\n", req.Op, resp.Rev)
	case resp.Message != "":
		fmt.Fprintln(stdout, resp.Message)
	}
	return 0
}

func (c serveConfig) updates() tui.UpdatesInfo {
	dir := c.store.RepoDir()
	info := tui.UpdatesInfo{Settings: hub.ReadUpdateSettings(dir), State: c.store.Updates(), Inputs: hub.FlakeInputs(dir)}
	info.Next = hub.NextCheck(info.Settings, info.State)
	if pv := hub.ReadPreview(c.builderStatus); pv != nil && info.State.Pending != nil && pv.Rev == info.State.Pending.Rev {
		info.Preview = pv
	}
	return info
}

func serveUpdates(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		info := cfg.updates()
		s, st := info.Settings, info.State
		fmt.Fprintf(stdout, "check for updates %s, then %s\n", s.Describe(), s.DescribeThen())
		fmt.Fprintf(stdout, "inputs: %s (the flake has: %s)\n", s.DescribeInputs(), strings.Join(info.Inputs, ", "))
		if !info.Next.IsZero() {
			fmt.Fprintf(stdout, "next check: %s\n", info.Next.Format("Mon 2 Jan 15:04 MST"))
		}
		if !st.LastCheck.IsZero() {
			fmt.Fprintf(stdout, "last check: %s", st.LastCheck.Local().Format("Mon 2 Jan 15:04"))
			if st.CheckError != "" {
				fmt.Fprintf(stdout, " (failed: %s)", strings.SplitN(st.CheckError, "\n", 2)[0])
			}
			fmt.Fprintln(stdout)
		}
		if pd := st.Pending; pd != nil {
			fmt.Fprintln(stdout, "waiting for an OK (updates apply):")
			for _, c := range pd.Changes {
				fmt.Fprintln(stdout, "  "+c.Describe())
			}
			if pv := info.Preview; pv != nil {
				built, failed, total := pv.Count()
				switch {
				case pv.Error != "":
					fmt.Fprintf(stdout, "it does not build: %s\n", strings.SplitN(pv.Error, "\n", 2)[0])
				case !pv.Done():
					fmt.Fprintf(stdout, "building it on every machine: %d of %d done\n", built+failed, total)
				default:
					fmt.Fprintf(stdout, "builds on %d of %d machines\n", built, total)
				}
				var names []string
				for name := range pv.Hosts {
					names = append(names, name)
				}
				slices.Sort(names)
				for _, name := range names {
					h := pv.Hosts[name]
					line := fmt.Sprintf("  %-12s %s", name, h.Result)
					if h.Result == "built" && !h.New && h.Packages == 0 && h.SizeDelta == 0 {
						line += ", no change"
					} else if h.Result == "built" && !h.New {
						line += fmt.Sprintf(", %d store paths change", h.Packages)
						if h.Reboot {
							line += ", needs a reboot"
						}
					}
					fmt.Fprintln(stdout, line)
				}
			} else if pd.Rev != "" {
				fmt.Fprintln(stdout, "the server builds it for every machine next")
			}
		}
		if a := st.Applied; a != nil {
			fmt.Fprintf(stdout, "last applied: %s by %s (%.7s)\n", a.At.Local().Format("Mon 2 Jan 15:04"), a.By, a.Rev)
		}
		return 0
	}
	if !p.Admin() {
		fmt.Fprintf(stderr, "error: %s may not change fleet updates (only admins, fleet.json)\n", p.Name)
		return 1
	}
	req := hub.UpdatesRequest{Op: args[0], Author: p.Author()}
	switch args[0] {
	case "check", "apply", "drop":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: updates "+args[0])
			return 2
		}
	case "set":
		s := cfg.updates().Settings
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				fmt.Fprintf(stderr, "error: %q: want key=value\n", kv)
				return 2
			}
			switch k {
			case "every":
				s.Every = v
				if v == "week" && s.Day == "" {
					s.Day = "sunday"
				}
				if v == "month" && s.Date == 0 {
					s.Date = 1
				}
				if v != "never" && s.At == "" {
					s.At = "03:00"
				}
			case "day":
				if n, err := strconv.Atoi(v); err == nil {
					s.Date = n
				} else {
					s.Day = strings.ToLower(v)
				}
			case "at":
				s.At = v
			case "then":
				s.Then = v
			case "inputs":
				s.Inputs = nil
				if v != "all" && v != "" {
					s.Inputs = strings.Split(v, ",")
				}
			default:
				fmt.Fprintf(stderr, "error: no setting %q (every, day, at, then, inputs)\n", k)
				return 2
			}
		}
		req.Op, req.Settings = "settings", &s
	default:
		fmt.Fprintln(stderr, "usage: updates [check | apply | drop | set key=value…]")
		return 2
	}
	resp, err := hub.SendUpdates(cfg.socket, req)
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	switch {
	case resp.Rev != "":
		fmt.Fprintf(stdout, "%s (%.7s)\n", map[string]string{"apply": "applied: the server builds it, then every machine deploys it", "set": "saved"}[args[0]], resp.Rev)
	case resp.Message != "":
		fmt.Fprintln(stdout, resp.Message)
	}
	return 0
}

// sendAction queues an action as p, who must be allowed to change the machine.
func sendAction(cfg serveConfig, p *access.Person, req hub.ActionRequest) (hub.EditResponse, error) {
	if err := p.CanEdit(fleet.Target{Kind: "host", Name: req.Host}); err != nil {
		return hub.EditResponse{}, err
	}
	req.Author = p.Author()
	resp, err := hub.SendAction(cfg.socket, req)
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	return resp, err
}

func serveAction(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage: action <host> reboot | restart <unit> | gc [keep] | deploy")
		return 2
	}
	if len(args) < 2 {
		return usage()
	}
	a := status.Action{Kind: args[1]}
	switch {
	case a.Kind == "restart" && len(args) == 3:
		a.Unit = args[2]
		if !strings.Contains(a.Unit, ".") {
			a.Unit += ".service"
		}
	case a.Kind == "gc" && len(args) <= 3:
		a.Keep = 5
		if len(args) == 3 {
			n, err := strconv.Atoi(args[2])
			if err != nil {
				return usage()
			}
			a.Keep = n
		}
	case (a.Kind == "reboot" || a.Kind == "deploy") && len(args) == 2:
	default:
		return usage()
	}
	resp, err := sendAction(cfg, p, hub.ActionRequest{Host: args[0], Action: a})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: %s: %s\n", args[0], a.Describe(), resp.Message)
	return 0
}

func serveHealth(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	s := hub.ReadHealthSettings(cfg.store.RepoDir())
	if len(args) == 0 {
		fmt.Fprintf(stdout, "warn when a disk is over %d%% full, memory over %d%% used, over %d system generations kept,\n", s.DiskPercent, s.MemoryPercent, s.Generations)
		fmt.Fprintf(stdout, "a server unseen for %s, a laptop or desktop unseen for %s, or a machine behind for %d days\n",
			hub.Minutes(s.NotSeenServer), hub.Minutes(s.NotSeenWorkstation), s.BehindDays)
		for _, h := range cfg.view(p, 0).Hosts {
			for _, w := range h.Warnings {
				fmt.Fprintf(stdout, "  %s: %s\n", h.Name, w)
			}
		}
		return 0
	}
	if args[0] != "set" {
		fmt.Fprintln(stderr, "usage: health [set key=value…]")
		return 2
	}
	if !p.Admin() {
		fmt.Fprintf(stderr, "error: %s may not change when machines get warnings (only admins)\n", p.Name)
		return 1
	}
	for _, kv := range args[1:] {
		k, v, ok := strings.Cut(kv, "=")
		n, err := strconv.Atoi(v)
		if !ok || err != nil {
			fmt.Fprintf(stderr, "error: %q: want key=number\n", kv)
			return 2
		}
		switch k {
		case "disk":
			s.DiskPercent = n
		case "memory":
			s.MemoryPercent = n
		case "generations":
			s.Generations = n
		case "server":
			s.NotSeenServer = n
		case "workstation":
			s.NotSeenWorkstation = n
		case "behind":
			s.BehindDays = n
		default:
			fmt.Fprintf(stderr, "error: no setting %q (disk, memory, generations, server, workstation, behind)\n", k)
			return 2
		}
	}
	resp, err := hub.SendHealth(cfg.socket, hub.HealthRequest{Settings: s, Author: p.Author()})
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if resp.Rev != "" {
		fmt.Fprintf(stdout, "saved (%.7s)\n", resp.Rev)
	} else {
		fmt.Fprintln(stdout, resp.Message)
	}
	return 0
}

// serveImage hands over a board's SD card image. It holds the machine's
// host key: only someone who may change the machine gets it.
func serveImage(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || onboard.CheckName(args[0]) != nil {
		fmt.Fprintln(stderr, "usage: image <host> > <host>.img.zst")
		return 2
	}
	if err := p.CanEdit(fleet.Target{Kind: "host", Name: args[0]}); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	f, err := os.Open(cfg.store.ImageFile(args[0]))
	if err != nil {
		fmt.Fprintf(stderr, "error: no image of %s: they are made when a Raspberry Pi is added, and deleted once it reports\n", args[0])
		return 1
	}
	defer f.Close()
	if _, err := io.Copy(stdout, f); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// serveServer is `server move <machine>`: the server role moves to
// another machine of the fleet.
func serveServer(cfg serveConfig, p *access.Person, args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "move" {
		fmt.Fprintln(stderr, "usage: server move <machine>")
		return 2
	}
	if !p.Admin() {
		fmt.Fprintf(stderr, "error: %s may not move the server (only admins, fleet.json)\n", p.Name)
		return 1
	}
	resp, err := hub.SendMove(cfg.socket, hub.MoveRequest{To: args[1], Author: p.Author()})
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "moving the server to %s (%.7s)\n%s\n", args[1], resp.Rev, resp.Message)
	return 0
}
