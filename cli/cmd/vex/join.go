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

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

const joinUsage = `Usage: vex join <address> [flags]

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
  --identity=<file>       your SSH private key (default ~/.ssh/id_ed25519), opens the host key
`

// kinds are the module presets a new machine can start with.
var kinds = map[string]string{
	"laptop":  `{"desktop": {}}`,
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
	if def != "" {
		fmt.Fprintf(a.out, "? %s [%s] ", question, def)
	} else {
		fmt.Fprintf(a.out, "? %s ", question)
	}
	line, err := a.in.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no answer")
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def, nil
	}
	return line, nil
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
		return runPick(a.term, a.out, question, opts, def)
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
	wait       time.Duration // for the first report
	serverWait time.Duration // for the server to deploy a new machine's key
}

func runJoin(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if len(rest) != 1 || has(flags, "help") {
		fmt.Fprint(stderr, joinUsage)
		return 2
	}
	cfg := loadUserConfig()
	j := joiner{
		run:        execRunner{out: stdout},
		ask:        asker{in: bufio.NewReader(stdin), out: stdout, tty: isTerminal(stdin), given: flags},
		out:        stdout,
		server:     flagOr(flags, "server", cfg.Server),
		target:     rest[0],
		identity:   flagOr(flags, "identity", filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")),
		flags:      flags,
		wait:       20 * time.Minute,
		serverWait: 10 * time.Minute,
	}
	if !strings.Contains(j.target, "@") {
		j.target = "root@" + j.target
	}
	if err := j.join(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func (j joiner) step(done string) { fmt.Fprintf(j.out, "  ✓ %s\n", done) }

func (j joiner) ssh(stdin []byte, target string, args ...string) ([]byte, error) {
	return j.run.Run(stdin, "ssh", append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15", target}, args...)...)
}

func (j joiner) join() error {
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
	fmt.Fprintf(j.out, "\n  Fleet server %s ✓ (%s)\n\n", j.server, strings.TrimSpace(string(who)))

	fmt.Fprintf(j.out, "  Connecting to %s…\n", j.target)
	out, err := j.ssh([]byte(onboard.ProbeScript), j.target, "bash", "-s")
	if err != nil {
		return fmt.Errorf("cannot look at %s (root SSH by key is needed): %v", j.target, err)
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return err
	}
	what := p.OS
	if p.NixOS {
		what = "NixOS"
	}
	boot := "BIOS"
	if p.UEFI {
		boot = "UEFI"
	}
	fmt.Fprintf(j.out, "    %s · %s · %s · %d CPUs · %d GB RAM", what, p.System(), boot, p.CPUs, p.Memory)
	if p.Battery {
		fmt.Fprint(j.out, " · battery")
	}
	fmt.Fprintln(j.out)
	var devs []string
	for _, d := range p.Disks {
		parts := "empty"
		if d.Partitions > 0 {
			parts = fmt.Sprintf("%d partitions", d.Partitions)
		}
		fmt.Fprintf(j.out, "    disk %s  %s  (%s)\n", d.Device, d.Size(), parts)
		devs = append(devs, d.Device)
	}
	fmt.Fprintln(j.out)

	name, err := j.ask.ask("name", "Name it", j.flags["name"])
	if err != nil {
		return err
	}
	if err := onboard.CheckName(name); err != nil {
		return err
	}
	req := hub.MachineRequest{Name: name, Probe: p}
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
	req.Disk, err = j.ask.choose("disk", "Install to", diskOptions(p), flagOr(j.flags, "disk", defDisk))
	if err != nil {
		return err
	}
	keep := has(j.flags, "keep")
	if keep && !p.NixOS {
		return errors.New("--keep takes over a machine that already runs NixOS; this one does not")
	}
	if !keep {
		if err := confirmWipe(j.ask, j.out, j.flags, name, req.Disk, j.target, p); err != nil {
			return err
		}
	}

	body, _ := json.Marshal(req)
	out, err = j.ssh(body, j.server, "machine", "new")
	var resp hub.MachineResponse
	if jerr := json.Unmarshal(out, &resp); jerr != nil {
		if err != nil {
			return err
		}
		return fmt.Errorf("the server answered: %s", strings.TrimSpace(string(out)))
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	j.step(fmt.Sprintf("%s's files, host key and secrets: committed by the server (%.7s); Tailscale: %s", name, resp.Rev, resp.Tailscale))

	identity, err := os.ReadFile(j.identity)
	if err != nil {
		return fmt.Errorf("your SSH key %s (--identity): %v", j.identity, err)
	}
	hostKey, err := onboard.Decrypt(resp.HostKey, identity)
	if err != nil {
		return fmt.Errorf("cannot open %s's host key with %s: %v (is it in secrets/admins.nix?)", name, j.identity, err)
	}
	if pub, err := onboard.PublicOf(hostKey); err != nil || pub != resp.HostKeyPub {
		return fmt.Errorf("%s's host key does not match its host-key.pub", name)
	}

	tmp, err := os.MkdirTemp("", "vex-join-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	repo := filepath.Join(tmp, "fleet")
	if _, err := j.run.Run(nil, "git", "clone", "--quiet", resp.Repo, repo); err != nil {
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
		j.step("NixOS installed")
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
	j.step(fmt.Sprintf("hardware config committed (%.7s)", hr.Rev))
	trustHostKey(j.target, resp.HostKeyPub)

	fmt.Fprintf(j.out, "  ⣾ waiting for %s's first report (the server builds it, then it deploys)\n", name)
	deadline := time.Now().Add(j.wait)
	for time.Now().Before(deadline) {
		out, _ := j.ssh(nil, j.server, "status")
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[1] == name && f[0] == "●" {
				j.step(fmt.Sprintf("%s is up to date and reporting", name))
				fmt.Fprintf(j.out, "\n  Done. It's in the dashboard: ssh -t %s\n", j.server)
				return nil
			}
		}
		time.Sleep(15 * time.Second)
	}
	fmt.Fprintf(j.out, "\n  %s is installed but has not reported yet; watch it with ssh -t %s\n", name, j.server)
	return nil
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
	j.step("host key in place")
	trustHostKey(j.target, strings.TrimSpace(string(pub)))
	fmt.Fprintln(j.out, "  ⣾ switching it to its fleet configuration")
	if err := j.run.Stream("nix", "run", "nixpkgs#nixos-rebuild", "--", "switch",
		"--flake", flake, "--target-host", j.target, "--build-host", j.target); err != nil {
		return fmt.Errorf("switch failed: %v", err)
	}
	j.step("switched")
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
		return j.run.Stream("nix", append([]string{"run", "github:nix-community/nixos-anywhere", "--", "--flake", flake}, append(args, j.target)...)...)
	}
	rest := []string{"--extra-files", files, "--generate-hardware-config", "nixos-generate-config", hardware, "--build-on", "remote"}
	sub := ""
	if resp.Server != "" && resp.ServerKey != "" && len(resp.ServerAddrs) > 0 {
		if j.waitForServer(resp.Server, resp.Rev) {
			sub = fmt.Sprintf("ssh-ng://nix-ssh@%s?ssh-key=%s&base64-ssh-public-host-key=%s&trusted=true",
				hostForURL(resp.ServerAddrs[0]), installKey, base64.StdEncoding.EncodeToString([]byte(resp.ServerKey)))
		} else {
			fmt.Fprintf(j.out, "  ! %s has not deployed %s yet; installing without the fleet cache\n", resp.Server, name)
		}
	}
	if sub == "" {
		fmt.Fprintln(j.out, "  ⣾ installing NixOS (nixos-anywhere): this takes a while")
		return anywhere(rest...)
	}
	fmt.Fprintln(j.out, "  ⣾ booting the installer (nixos-anywhere kexec)")
	if err := anywhere("--phases", "kexec"); err != nil {
		return err
	}
	// The installer has a new host key of its own: no known_hosts for it.
	// BatchMode: if the server refused the key, ssh would wait for a password
	// and stall the install; refused, nix moves on to the next substituter.
	script := "set -e; umask 077; cat > " + installKey + "; mkdir -p ~/.config/nix ~/.ssh; " +
		"printf 'Host %s\\n  BatchMode yes\\n  ConnectTimeout 15\\n' " + resp.ServerAddrs[0] + " >> ~/.ssh/config; " +
		"echo 'extra-substituters = " + sub + "' >> ~/.config/nix/nix.conf"
	if _, err := j.run.Run(hostKey, "ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "ConnectTimeout=30", rootAt(j.target), script); err != nil {
		return fmt.Errorf("setting up the installer: %v", err)
	}
	fmt.Fprintf(j.out, "  ⣾ installing NixOS, fetching the fleet's builds from %s\n", resp.Server)
	return anywhere(append([]string{"--phases", "disko,install,reboot"}, rest...)...)
}

// waitForServer waits until the server runs the commit that added the
// machine: only then does it let the new host key fetch from its store.
func (j joiner) waitForServer(server, rev string) bool {
	if len(rev) < 7 {
		return false
	}
	fmt.Fprintf(j.out, "  ⣾ waiting for %s to deploy the new machine's key (to install from its cache)\n", server)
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
	{"laptop", "a desktop to work on, for a machine with a battery"},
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
			size = " (" + d.Size() + ")"
		}
	}
	host := target[strings.Index(target, "@")+1:]
	fmt.Fprintf(out, "\n  \u26a0 This erases everything on %s%s on %s\n    and installs NixOS on it as %s.\n", disk, size, host, name)
	confirm := flags["wipe"]
	if confirm == "" {
		var err error
		if confirm, err = a.ask("wipe", "Type "+name+" to go ahead (anything else stops):", ""); err != nil {
			return err
		}
	}
	if confirm != name {
		return errors.New("stopped; nothing was changed")
	}
	return nil
}
