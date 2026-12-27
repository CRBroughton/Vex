package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

const joinUsage = `Usage: vex join <address> [flags]
       vex join --board=raspberry-pi-4|raspberry-pi-3 [flags]

Adds the machine at <address> (root SSH by key: an installer, any Linux, or
NixOS) to your fleet: the server writes its files, keys and secrets; this
computer installs NixOS on it and waits for its first report. Asks for
anything not given as a flag.

  --server=vex@<server>   the fleet server (default: from vex setup, ~/.config/vex/config.json)
  --name=<host>           the machine's name
  --user=<name>           who uses it (an existing user), or --new-user=<name> --new-user-key=<file>
  --kind=<kind>           laptop, desktop, server or none: modules to start with
  --disk=<device>         disk to install to (WIPED)
  --wipe=<host>           confirms the wipe without asking (the machine's name)
  --keep                  the machine already runs NixOS: take it over, no wipe
  --replace               a machine of this name is in the fleet (rejoining after a wipe):
                          take its place, in the same commit
  --identity=<file>       your SSH private key (default ~/.ssh/id_ed25519), opens the host key
  --board=raspberry-pi-4  a machine that starts from an SD card (or raspberry-pi-3): the server builds its
                          image (with its host key) for you to write to a card and boot
  --image-dir=<dir>       where the image goes (default: here)
`

// kinds are the module presets a new machine can start with.
var kinds = map[string]string{
	"laptop":  `{"desktop": {}, "laptop": {}}`,
	"desktop": `{"desktop": {}}`,
	"server":  `{}`,
	"none":    `{}`,
}

// joinRunner runs commands for vex join; tests replace it.
type joinRunner interface {
	// Run runs name with args, stdin as input, and returns stdout.
	Run(stdin []byte, name string, args ...string) ([]byte, error)
	// Stream runs a long command with its output shown to the user.
	Stream(name string, args ...string) error
}

type execRunner struct{ out io.Writer }

func (r execRunner) Run(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
	}
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out, fmt.Errorf("%s: %s", name, msg)
	}
	return out, nil
}

func (r execRunner) Stream(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = r.out, r.out
	return cmd.Run()
}

// asker asks questions on the terminal; with no terminal, a missing
// answer is an error naming the flag.
type asker struct {
	in    *bufio.Reader
	out   io.Writer
	tty   bool
	given map[string]string // answers given as flags: never asked
	term  *os.File          // the terminal, for arrow-key lists; nil: plain prompts
}

func (a asker) ask(flag, question, def string) (string, error) {
	if v, ok := a.given[flag]; ok && v != "" {
		return v, nil
	}
	if !a.tty {
		if def != "" {
			return def, nil
		}
		return "", fmt.Errorf("--%s is needed (no terminal to ask on)", flag)
	}
	label, hint := promptFor(flag, question)
	switch {
	case a.term == nil && def != "":
		fmt.Fprintf(a.out, "? %s [%s] ", question, def)
	case a.term == nil:
		fmt.Fprintf(a.out, "? %s ", question)
	default:
		p := "  " + sDim.Render(fmt.Sprintf("%-6s", label)) + " "
		if label != "" && len(label) > 6 {
			p = "  " + sBold.Render(label) + " "
		}
		if hint != "" {
			p += sDim.Render(hint) + " "
		}
		if def != "" {
			p += sDim.Render("["+def+"]") + " "
		}
		fmt.Fprint(a.out, p+lipgloss.NewStyle().Foreground(cCyan).Render("›")+" ")
	}
	line, err := a.in.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no answer")
	}
	line = strings.TrimSpace(line)
	if line == "" {
		line = def
	}
	if a.term != nil && len(label) <= 6 {
		// Replace the prompt with the answer, as the lists do.
		fmt.Fprint(a.out, "\x1b[1A\r\x1b[2K"+answer(label, line, "")+"\n")
	}
	return line, nil
}

// promptFor is how a question shows on a terminal: a short label, and
// the question's (parenthesised) hint. Questions without a label show whole.
func promptFor(flag, question string) (label, hint string) {
	labels := map[string]string{"name": "Name", "user": "User", "kind": "Kind", "disk": "Disk", "repo": "Repo", "tailscale-oauth": "Tailscale",
		"keyboard": "Keys", "timezone": "Zone", "desktop": "Desktop"}
	label, ok := labels[flag]
	if !ok {
		return question, ""
	}
	if i := strings.Index(question, "("); i >= 0 {
		hint = strings.TrimSuffix(question[i+1:], ")")
	}
	return label, hint
}

func (a asker) choose(flag, question string, opts []option, def string) (string, error) {
	names := values(opts)
	valid := func(v string) bool {
		for _, n := range names {
			if v == n {
				return true
			}
		}
		return false
	}
	if v, ok := a.given[flag]; ok && v != "" {
		if !valid(v) {
			return "", fmt.Errorf("--%s: %q is not one of %s", flag, v, strings.Join(names, ", "))
		}
		return v, nil
	}
	if a.term != nil {
		label, _ := promptFor(flag, question)
		return runPick(a.term, a.out, label, question, opts, def)
	}
	for {
		v, err := a.ask(flag, question, def)
		if err != nil {
			return "", err
		}
		if valid(v) {
			return v, nil
		}
		if !a.tty {
			return "", fmt.Errorf("--%s: %q is not one of %s", flag, v, strings.Join(names, ", "))
		}
		fmt.Fprintf(a.out, "  one of: %s\n", strings.Join(names, ", "))
	}
}

type joiner struct {
	run        joinRunner
	ask        asker
	out        io.Writer
	server     string // vex@server
	target     string // root@address
	identity   string
	flags      map[string]string
	ui         *ui
	wait       time.Duration // for the first report
	serverWait time.Duration // for the server to deploy a new machine's key

	// local: vex join run by the hub on the server, for the dashboard. It
	// acts as this fleet.json person through vex serve run here, reaches
	// the machine with the server's install key (identity), and clones
	// the hub's repo (repoDir).
	local   string
	exe     string // this vex, for vex serve
	repoDir string

	// writeKey puts the host key into a board's image (onboard.WriteHostKey).
	writeKey func(img string, key []byte, pub string) error
}

func runJoin(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if (len(rest) != 1 && !(has(flags, "board") && len(rest) == 0)) || has(flags, "help") {
		fmt.Fprint(stderr, joinUsage)
		return 2
	}
	cfg := loadUserConfig()
	u := newUI(stdout)
	j := joiner{
		ui:         u,
		run:        execRunner{out: u.stream()},
		ask:        newAsker(stdin, stdout, flags),
		out:        stdout,
		server:     flagOr(flags, "server", cfg.Server),
		target:     strings.Join(rest, ""),
		identity:   flagOr(flags, "identity", filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")),
		flags:      flags,
		wait:       20 * time.Minute,
		serverWait: 10 * time.Minute,
	}
	if j.local = flags["local"]; j.local != "" {
		j.exe, _ = os.Executable()
		j.server = "vex@" + flagOr(flags, "server-name", "localhost")
		j.repoDir = flagOr(flags, "repo-dir", "/var/lib/vex/repo")
	}
	u.stateFile = flags["state-file"]
	if has(flags, "board") {
		j.wait = 24 * time.Hour // a card to write, and a machine to plug in
	}
	if j.target != "" && !strings.Contains(j.target, "@") {
		j.target = "root@" + j.target
	}
	err := j.join()
	u.finish(err)
	if err != nil {
		fail(stderr, "vex join stopped", err)
		return 1
	}
	return 0
}

// progress tells the hub which step the join is on, for the dashboard. It
// is only a display: a failure to send it changes nothing.
func (j joiner) progress(name, step string, failed bool) {
	args := []string{"machine", "progress"}
	if failed {
		args = append(args, "--failed")
	}
	// One shell word on the server's side: no apostrophes inside.
	step = "'" + strings.ReplaceAll(step, "'", "’") + "'"
	_, _ = j.ssh(nil, j.server, append(args, name, step)...)
}

// inFleet reports whether the fleet has a machine of this name.
func (j joiner) inFleet(name string) bool {
	out, err := j.ssh(nil, j.server, "list")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == name {
			return true
		}
	}
	return false
}

// serverName is the fleet server's host: vex@vex-server → vex-server.
func (j joiner) serverName() string { return j.server[strings.Index(j.server, "@")+1:] }

// here is the target of vex setup --here: this machine, as root through sudo.
const here = "here"

func (j joiner) ssh(stdin []byte, target string, args ...string) ([]byte, error) {
	if target == here {
		return j.run.Run(stdin, "sudo", "sh", "-c", strings.Join(args, " "))
	}
	if j.local != "" && target == j.server {
		// On the server: what sshd would run for the person.
		return j.run.Run(stdin, "env", "SSH_ORIGINAL_COMMAND="+strings.Join(args, " "), j.exe, "serve", "--as="+j.local)
	}
	opts := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}
	if target != j.server {
		opts = append(j.keyOpts(), opts...)
	}
	return j.run.Run(stdin, "ssh", append(append(opts, target), args...)...)
}

// keyOpts make ssh to the machine use the server's install key. The
// machine is new to the server: its host key is trusted the first time.
func (j joiner) keyOpts() []string {
	if j.local == "" {
		return nil
	}
	return []string{"-i", j.identity, "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=accept-new"}
}

func (j joiner) join() error {
	if j.ui == nil {
		j.ui = newUI(j.out)
	}
	if j.server == "" {
		return errors.New("which fleet? give --server=vex@<server> (vex setup remembers it)")
	}
	who, err := j.ssh(nil, j.server, "whoami")
	if err != nil {
		return fmt.Errorf("cannot reach the fleet server %s: %v", j.server, err)
	}
	if !strings.Contains(string(who), "admin") {
		return fmt.Errorf("adding machines needs an admin; %s says: %s", j.server, strings.TrimSpace(string(who)))
	}
	if has(j.flags, "board") {
		w := strings.TrimSpace(string(who))
		if i := strings.IndexAny(w, ";( "); i > 0 {
			w = w[:i]
		}
		return j.joinBoard(w)
	}
	out, err := j.ssh([]byte(onboard.ProbeScript), j.target, "bash", "-s")
	if err != nil {
		return fmt.Errorf("cannot look at %s (root SSH by key is needed): %v", j.target, err)
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return err
	}
	var devs []string
	for _, d := range p.Disks {
		devs = append(devs, d.Device)
	}
	whoName := strings.TrimSpace(string(who))
	if i := strings.IndexAny(whoName, ";( "); i > 0 {
		whoName = whoName[:i]
	}
	j.ui.header("vex join "+j.target[strings.Index(j.target, "@")+1:], [][2]string{
		{"Fleet", sBold.Render(j.serverName()) + sDim.Render(" · ") + whoName + "  " + sPill.Render(" admin ")},
		{"Machine", machineFact(p)},
	}, p)

	name, err := j.ask.ask("name", "Name it", j.flags["name"])
	if err != nil {
		return err
	}
	if err := onboard.CheckName(name); err != nil {
		return err
	}
	req := hub.MachineRequest{Name: name, Probe: p, Replace: has(j.flags, "replace"), PlainKey: j.local != ""}
	if !req.Replace && j.ask.term != nil && j.inFleet(name) {
		// A machine rejoining after a wipe: offer to take its place.
		fmt.Fprint(j.out, "\n"+box("! "+name+" is already in the fleet", []string{
			"Replace it? The old one leaves the fleet in the same commit",
			"(its files, secrets and Tailscale device), and this machine",
			"takes its name."}, cAmber))
		ok, err := j.ask.ask("replace", "Type "+name+" to replace it", "")
		if err != nil || ok != name {
			return errors.New("stopped; nothing was changed")
		}
		req.Replace = true
	}
	srv := j.serverName()
	switch {
	case j.flags["new-user"] != "":
		keyFile := j.flags["new-user-key"]
		if keyFile == "" {
			return errors.New("--new-user needs --new-user-key=<their .pub file>")
		}
		key, err := os.ReadFile(keyFile)
		if err != nil {
			return err
		}
		req.NewUser = &hub.NewUser{Name: j.flags["new-user"], Keys: []string{strings.TrimSpace(string(key))}}
	default:
		user, err := j.ask.ask("user", "Who uses it (a user name, or none)", j.flags["user"])
		if err != nil {
			return err
		}
		if user != "none" && user != "" {
			req.Users = []string{user}
		}
	}
	defKind := "none"
	if p.Battery {
		defKind = "laptop"
	}
	kind, err := j.ask.choose("kind", "What is it", kindOptions, flagOr(j.flags, "kind", defKind))
	if err != nil {
		return err
	}
	req.Modules = json.RawMessage(kinds[kind])
	defDisk := ""
	if len(devs) == 1 {
		defDisk = devs[0]
	}
	keep := has(j.flags, "keep")
	if keep && !p.NixOS {
		return errors.New("--keep takes over a machine that already runs NixOS; this one does not")
	}
	req.Keep = keep
	if !keep {
		req.Disk, err = j.ask.choose("disk", "Install to", diskOptions(p), flagOr(j.flags, "disk", defDisk))
		if err != nil {
			return err
		}
		if err := confirmWipe(j.ask, j.out, j.flags, name, req.Disk, j.target, p); err != nil {
			return err
		}
	}

	if keep {
		j.ui.plan([2]string{"add", "Add to fleet"}, [2]string{"key", "Put its host key in place"},
			[2]string{"switch", "Switch to its fleet config"}, [2]string{"hardware", "Commit hardware config"},
			[2]string{"report", "Wait for its first report"})
	} else {
		j.ui.plan([2]string{"add", "Add to fleet"}, [2]string{"trust", "Wait for " + srv + " to trust it"},
			[2]string{"boot", "Boot installer"}, [2]string{"install", "Install NixOS from " + srv + "'s cache"},
			[2]string{"hardware", "Commit hardware config"}, [2]string{"report", "Wait for its first report"})
	}
	resp, hostKey, err := j.requestMachine(req)
	if err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "vex-join-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	repo := filepath.Join(tmp, "fleet")
	from := resp.Repo
	if j.repoDir != "" {
		from = j.repoDir // the hub's clone, on this machine
	}
	if _, err := j.run.Run(nil, "git", "clone", "--quiet", from, repo); err != nil {
		return fmt.Errorf("cloning the fleet repo: %v", err)
	}
	files := filepath.Join(tmp, "files")
	if err := os.MkdirAll(filepath.Join(files, "etc", "ssh"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(files, "etc", "ssh", "ssh_host_ed25519_key"), hostKey, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(files, "etc", "ssh", "ssh_host_ed25519_key.pub"), []byte(resp.HostKeyPub+"\n"), 0o644); err != nil {
		return err
	}
	hardware := filepath.Join(repo, "hosts", name, "hardware.nix")
	flake := "path:" + repo + "#" + name // path: so the new hardware.nix is seen

	if keep {
		if err := j.takeOver(name, files, hardware, flake); err != nil {
			return err
		}
	} else {
		if err := j.install(name, flake, files, hardware, hostKey, resp); err != nil {
			return fmt.Errorf("install failed: %v (the machine is in the fleet repo; run vex join again with --keep once it runs NixOS, or fix and retry)", err)
		}
		j.ui.done("install", "NixOS installed", "")
	}

	hw, err := os.ReadFile(hardware)
	if err != nil {
		return fmt.Errorf("no hardware.nix came back from the install: %v", err)
	}
	upload, _ := json.Marshal(map[string]string{"name": name, "content": string(hw)})
	out, err = j.ssh(upload, j.server, "machine", "hardware")
	var hr hub.EditResponse
	if jerr := json.Unmarshal(out, &hr); jerr != nil || hr.Error != "" {
		if hr.Error != "" {
			return errors.New(hr.Error)
		}
		return fmt.Errorf("uploading hardware.nix: %v %s", err, strings.TrimSpace(string(out)))
	}
	j.ui.done("hardware", "Hardware config committed", fmt.Sprintf("%.7s", hr.Rev))
	trustHostKey(j.target, resp.HostKeyPub)

	j.waitForReport(name, hr.Rev, rootAt(j.target), "is installed")
	return nil
}

// waitForReport waits for the machine's first report, up to j.wait.
func (j joiner) waitForReport(name, rev, shell, what string) {
	deadline := time.Now().Add(j.wait)
	for time.Now().Before(deadline) {
		out, _ := j.ssh(nil, j.server, "status")
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[1] == name && f[0] == "●" {
				j.ui.done("report", "Reporting, up to date", "")
				j.ui.finish(nil)
				fmt.Fprint(j.out, "\n"+box("✔ "+name+" joined", []string{"",
					j.ui.elapsed() + " total " + sDim.Render("·") + " up to date at " + fmt.Sprintf("%.7s", rev),
					"",
					sDim.Render("dashboard   ") + "ssh -t " + j.server,
					sDim.Render("shell       ") + "ssh " + shell,
					""}, cGreen))
				return
			}
		}
		time.Sleep(15 * time.Second)
	}
	j.ui.skip("report", "No report yet")
	j.ui.finish(nil)
	fmt.Fprint(j.out, "\n"+box("! "+name+" "+what+", not reporting yet", []string{"",
		"The server may still be building it. Watch it with",
		"ssh -t " + j.server, ""}, cAmber))
}

// requestMachine asks the server for the new machine: its commit and host
// key. From then on the dashboard shows the join's steps.
func (j joiner) requestMachine(req hub.MachineRequest) (hub.MachineResponse, []byte, error) {
	body, _ := json.Marshal(req)
	out, err := j.ssh(body, j.server, "machine", "new")
	var resp hub.MachineResponse
	if jerr := json.Unmarshal(out, &resp); jerr != nil {
		if err != nil {
			return resp, nil, err
		}
		return resp, nil, fmt.Errorf("the server answered: %s", strings.TrimSpace(string(out)))
	}
	if resp.Error != "" {
		return resp, nil, errors.New(resp.Error)
	}
	// From here on the dashboard shows each step (ssh -t vex@server).
	j.ui.onStep = func(step string) { j.progress(req.Name, step, false) }
	j.ui.onFail = func(step string) { j.progress(req.Name, step, true) }
	if resp.CacheNow {
		j.ui.drop("trust") // the server trusts the new key already
	}
	j.ui.done("add", "Added to fleet", fmt.Sprintf("%.7s", resp.Rev))
	if resp.Warning != "" {
		j.ui.warn(resp.Warning)
	}

	hostKey := resp.HostKeyPlain
	if j.local == "" {
		identity, err := os.ReadFile(j.identity)
		if err != nil {
			return resp, nil, fmt.Errorf("your SSH key %s (--identity): %v", j.identity, err)
		}
		if hostKey, err = onboard.Decrypt(resp.HostKey, identity); err != nil {
			return resp, nil, fmt.Errorf("cannot open %s's host key with %s: %v (is it in secrets/admins.nix?)", req.Name, j.identity, err)
		}
	}
	if pub, err := onboard.PublicOf(hostKey); err != nil || pub != resp.HostKeyPub {
		return resp, nil, fmt.Errorf("%s's host key does not match its host-key.pub", req.Name)
	}
	return resp, hostKey, nil
}

// takeOver configures a machine that already runs NixOS: its host key and
// hardware config, then a switch to its fleet configuration.
func (j joiner) takeOver(name, files, hardware, flake string) error {
	hw, err := j.ssh(nil, j.target, "nixos-generate-config", "--show-hardware-config")
	if err != nil {
		return fmt.Errorf("reading the hardware config: %v", err)
	}
	if err := os.WriteFile(hardware, hw, 0o644); err != nil {
		return err
	}
	key, _ := os.ReadFile(filepath.Join(files, "etc", "ssh", "ssh_host_ed25519_key"))
	pub, _ := os.ReadFile(filepath.Join(files, "etc", "ssh", "ssh_host_ed25519_key.pub"))
	install := "umask 077 && cat > /etc/ssh/ssh_host_ed25519_key.new && mv /etc/ssh/ssh_host_ed25519_key.new /etc/ssh/ssh_host_ed25519_key && echo '" +
		strings.TrimSpace(string(pub)) + "' > /etc/ssh/ssh_host_ed25519_key.pub && chmod 644 /etc/ssh/ssh_host_ed25519_key.pub"
	if _, err := j.ssh(key, j.target, install); err != nil {
		return fmt.Errorf("putting the host key in place: %v", err)
	}
	j.ui.done("key", "Host key in place", "")
	if j.target == here {
		if err := j.run.Stream("sudo", "nixos-rebuild", "switch", "--flake", flake); err != nil {
			return fmt.Errorf("switch failed: %v", err)
		}
		j.ui.done("switch", "Switched to its fleet config", "")
		return nil
	}
	trustHostKey(j.target, strings.TrimSpace(string(pub)))
	if err := j.run.Stream("nix", "run", "nixpkgs#nixos-rebuild", "--", "switch",
		"--flake", flake, "--target-host", j.target, "--build-host", j.target); err != nil {
		return fmt.Errorf("switch failed: %v", err)
	}
	j.ui.done("switch", "Switched to its fleet config", "")
	return nil
}

// trustHostKey records a machine's known host key, so the next ssh trusts
// it rather than whatever answers.
func trustHostKey(target, pub string) {
	host := target[strings.Index(target, "@")+1:]
	known := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	// -f: ssh-keygen would otherwise find home from passwd, not $HOME.
	_ = exec.Command("ssh-keygen", "-R", host, "-f", known).Run()
	_ = os.Remove(known + ".old")
	f, err := os.OpenFile(known, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", host, pub)
}

// userConfig is ~/.config/vex/config.json, written by vex setup.
type userConfig struct {
	Server string `json:"server"` // vex@<server>
}

func userConfigPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "vex", "config.json")
}

func loadUserConfig() userConfig {
	var c userConfig
	if data, err := os.ReadFile(userConfigPath()); err == nil {
		_ = json.Unmarshal(data, &c)
	}
	return c
}

func saveUserConfig(c userConfig) error {
	p := userConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, append(data, '\n'), 0o644)
}

// has reports whether a flag was given, with or without a value (--keep).
func has(flags map[string]string, name string) bool {
	_, ok := flags[name]
	return ok
}

// installKey is where the installer keeps the new machine's host key, to
// fetch from the fleet server's store with.
const installKey = "/root/vex-install-key"

// install runs nixos-anywhere. When the server offers its store over SSH
// (vex.server.cache.sshKeys), the installer fetches the fleet's builds from
// it, authenticated by the new machine's host key, instead of building:
// kexec first, then the key and the substituter, then the rest.
func (j joiner) install(name, flake, files, hardware string, hostKey []byte, resp hub.MachineResponse) error {
	anywhere := func(args ...string) error {
		args = append(append([]string{"--flake", flake}, args...), j.target)
		if j.local != "" {
			args = append([]string{"-i", j.identity}, args...)
		}
		if _, err := exec.LookPath("nixos-anywhere"); err == nil {
			return j.run.Stream("nixos-anywhere", args...)
		}
		return j.run.Stream("nix", append([]string{"run", "github:nix-community/nixos-anywhere", "--"}, args...)...)
	}
	// disko can race udev on a fresh disk: the new partition's
	// by-partlabel link is not there yet when mkfs runs. The disk is being
	// erased anyway, so the install is tried once more, from its start.
	retried := func(args ...string) error {
		err := anywhere(args...)
		if err != nil {
			fmt.Fprintf(j.ui.stream(), "install failed (%v); trying once more\n", err)
			err = anywhere(args...)
		}
		return err
	}
	rest := []string{"--extra-files", files, "--generate-hardware-config", "nixos-generate-config", hardware, "--build-on", "remote"}
	sub := ""
	if resp.Server != "" && resp.ServerKey != "" && len(resp.ServerAddrs) > 0 {
		trusted := resp.CacheNow
		if trusted {
			j.ui.drop("trust") // nothing to wait for
		} else if trusted = j.waitForServer(resp.Server, resp.Rev); trusted {
			j.ui.done("trust", resp.Server+" trusts it", "")
		}
		if trusted {
			sub = fmt.Sprintf("ssh-ng://nix-ssh@%s?ssh-key=%s&base64-ssh-public-host-key=%s&trusted=true",
				hostForURL(resp.ServerAddrs[0]), installKey, base64.StdEncoding.EncodeToString([]byte(resp.ServerKey)))
		} else {
			j.ui.skip("trust", resp.Server+" not ready; building on the machine")
		}
	}
	if sub == "" {
		j.ui.drop("trust")
		j.ui.drop("boot")
		j.ui.retitle("install", "Install NixOS, building on the machine")
		return retried(rest...)
	}
	if err := anywhere("--phases", "kexec"); err != nil {
		return err
	}
	// The installer has a new host key of its own: no known_hosts for it.
	// BatchMode: if the server refused the key, ssh would wait for a password
	// and stall the install; refused, nix moves on to the next substituter.
	// The installer's store is in RAM: with 2 GB, its daemon's automatic GC
	// (min-free) deletes paths the install has copied but not yet used.
	script := "set -e; umask 077; cat > " + installKey + "; mkdir -p ~/.config/nix ~/.ssh; " +
		"printf 'Host %s\\n  BatchMode yes\\n  ConnectTimeout 15\\n' " + resp.ServerAddrs[0] + " >> ~/.ssh/config; " +
		"echo 'extra-substituters = " + sub + "' >> ~/.config/nix/nix.conf; " +
		"systemctl set-environment NIX_CONFIG='min-free = 0' && systemctl restart nix-daemon.service"
	opts := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "ConnectTimeout=30"}
	if j.local != "" {
		opts = append(opts, "-i", j.identity, "-o", "IdentitiesOnly=yes")
	}
	if _, err := j.run.Run(hostKey, "ssh", append(opts, rootAt(j.target), script)...); err != nil {
		return fmt.Errorf("setting up the installer: %v", err)
	}
	j.ui.done("boot", "Installer booted", "")
	return retried(append([]string{"--phases", "disko,install,reboot"}, rest...)...)
}

// waitForServer waits until the server runs the commit that added the
// machine: only then does it let the new host key fetch from its store.
func (j joiner) waitForServer(server, rev string) bool {
	if len(rev) < 7 {
		return false
	}
	deadline := time.Now().Add(j.serverWait)
	for {
		out, _ := j.ssh(nil, j.server, "status")
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) >= 3 && f[1] == server && f[0] == "●" && f[2] == rev[:7] {
				return true
			}
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Second)
	}
}

func rootAt(target string) string {
	return "root@" + target[strings.Index(target, "@")+1:]
}

// hostForURL brackets an IPv6 address for a store URL.
func hostForURL(addr string) string {
	if strings.Contains(addr, ":") {
		return "[" + addr + "]"
	}
	return addr
}

func newAsker(stdin io.Reader, stdout io.Writer, flags map[string]string) asker {
	a := asker{in: bufio.NewReader(stdin), out: stdout, tty: isTerminal(stdin), given: flags}
	if f, ok := stdin.(*os.File); ok && a.tty {
		a.term = f
	}
	return a
}

var kindOptions = []option{
	{"laptop", "a desktop to work on, and battery saving"},
	{"desktop", "a desktop to work on"},
	{"server", "no desktop: services, reached over the network"},
	{"none", "only what every fleet machine runs; add modules later"},
}

// diskOptions lists the machine's disks, saying what is on each.
func diskOptions(p onboard.Probe) []option {
	var out []option
	for _, d := range p.Disks {
		what := "empty"
		if d.Partitions > 0 {
			what = fmt.Sprintf("%d partitions, all erased", d.Partitions)
		}
		out = append(out, option{d.Device, d.Size() + " · " + what})
	}
	return out
}

// confirmWipe asks for the machine's name before a disk is erased.
func confirmWipe(a asker, out io.Writer, flags map[string]string, name, disk, target string, p onboard.Probe) error {
	size := ""
	for _, d := range p.Disks {
		if d.Device == disk {
			size = d.Size() + " on "
		}
	}
	host := target[strings.Index(target, "@")+1:]
	fmt.Fprint(out, "\n"+box("⚠  This erases "+disk, []string{size + host + ", replaced with NixOS as " + sBold.Render(name) + "."}, cAmber))
	confirm := flags["wipe"]
	if confirm == "" {
		var err error
		if confirm, err = a.ask("wipe", "Type "+name+" to continue", ""); err != nil {
			return err
		}
	}
	if confirm != name {
		return errors.New("stopped; nothing was changed")
	}
	return nil
}
