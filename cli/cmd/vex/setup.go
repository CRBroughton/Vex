package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
	"github.com/CRBroughton/vex/cli/internal/scaffold"
)

const setupUsage = `Usage: vex setup <address> [flags]

Starts a fleet: makes its git repo (on GitHub, with gh), keys and secrets,
installs the fleet server on the machine at <address> (root SSH by key),
and waits until ssh vex@<server> answers over Tailscale. Asks for anything
not given as a flag. Add more machines after with vex join.

  --dir=<path>              where the fleet repo goes (default ./fleet)
  --repo=<owner/name>       GitHub repo to create (default <you>/fleet)
  --private                 make it private (machines then need access to pull it)
  --name=<host>             the server's name (default server)
  --user=<name>             your user on it (default $USER)
  --disk=<device>           disk to install to (WIPED)
  --wipe=<host>             confirms the wipe without asking (the server's name)
  --keep                    the machine already runs NixOS: take it over, no wipe
  --identity=<file>         your SSH private key (default ~/.ssh/id_ed25519)
  --tailscale-oauth=<file>  a Tailscale OAuth client, id:secret (recommended:
                            every machine then gets its own single-use key)
  --tailscale-key=<file>    or a reusable Tailscale auth key all machines share
  --vex=<flake>             the vex flake the fleet uses (default github:CRBroughton/vex)
`

type setuper struct {
	joiner
	dir      string
	slug     string // owner/name on GitHub
	private  bool
	vexFlake string
	address  string // the target's address, for known_hosts
	builder  string // the builder deploy key's public half, for GitHub
}

func runSetup(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if len(rest) != 1 || has(flags, "help") {
		fmt.Fprint(stderr, setupUsage)
		return 2
	}
	target := rest[0]
	if !strings.Contains(target, "@") {
		target = "root@" + target
	}
	s := setuper{
		joiner: joiner{
			run:      execRunner{out: stdout},
			ask:      asker{in: bufio.NewReader(stdin), out: stdout, tty: isTerminal(stdin), given: flags},
			out:      stdout,
			target:   target,
			identity: flagOr(flags, "identity", filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")),
			flags:    flags,
			wait:     30 * time.Minute,
		},
		dir:      flagOr(flags, "dir", "fleet"),
		private:  has(flags, "private"),
		vexFlake: flagOr(flags, "vex", "github:CRBroughton/vex"),
		address:  rest[0][strings.Index(rest[0], "@")+1:],
	}
	if err := s.setup(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// tailscale is how machines join the tailnet: an OAuth client to mint
// keys with, or one shared auth key.
type tailscale struct {
	oauth *onboard.OAuthClient
	key   string
}

func (s *setuper) setup() error {
	abs, err := filepath.Abs(s.dir)
	if err != nil {
		return err
	}
	s.dir = abs
	if _, err := os.Stat(s.dir); err == nil {
		return fmt.Errorf("%s already exists; vex setup starts a new fleet (add machines to one with vex join)", s.dir)
	}
	adminPub, err := os.ReadFile(s.identity + ".pub")
	if err != nil {
		return fmt.Errorf("your SSH public key %s.pub (--identity): %v; make one with ssh-keygen -t ed25519", s.identity, err)
	}
	admin := strings.TrimSpace(string(adminPub))
	if _, err := os.ReadFile(s.identity); err != nil {
		return fmt.Errorf("your SSH key %s (--identity): %v", s.identity, err)
	}

	// The machine.
	fmt.Fprintf(s.out, "\n  Connecting to %s…\n", s.target)
	out, err := s.ssh([]byte(onboard.ProbeScript), s.target, "bash", "-s")
	if err != nil {
		return fmt.Errorf("cannot look at %s (root SSH by key is needed): %v", s.target, err)
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return err
	}
	devs := s.showProbe(p)
	name, err := s.ask.ask("name", "Name the server", flagOr(s.flags, "name", "server"))
	if err != nil {
		return err
	}
	if err := onboard.CheckName(name); err != nil {
		return err
	}
	user, err := s.ask.ask("user", "Your user name on it", flagOr(s.flags, "user", os.Getenv("USER")))
	if err != nil {
		return err
	}
	if !personName(user) {
		return fmt.Errorf("%q: a user name is lowercase letters, digits, - and _", user)
	}
	defDisk := ""
	if len(devs) == 1 {
		defDisk = devs[0]
	}
	disk, err := s.ask.choose("disk", "Install to", devs, flagOr(s.flags, "disk", defDisk))
	if err != nil {
		return err
	}
	keep := has(s.flags, "keep")
	if keep && !p.NixOS {
		return errors.New("--keep takes over a machine that already runs NixOS; this one does not")
	}

	// The repo.
	login, err := s.run.Run(nil, "gh", "api", "user", "--jq", ".login")
	if err != nil {
		return fmt.Errorf("gh, the GitHub CLI, is needed to make the fleet repo (gh auth login): %v", err)
	}
	s.slug, err = s.ask.ask("repo", "GitHub repo for the fleet", flagOr(s.flags, "repo", strings.TrimSpace(string(login))+"/fleet"))
	if err != nil {
		return err
	}
	if strings.Count(s.slug, "/") != 1 {
		return fmt.Errorf("--repo: %q is not owner/name", s.slug)
	}
	if _, err := s.run.Run(nil, "gh", "repo", "view", s.slug, "--json", "name"); err == nil {
		return fmt.Errorf("github.com/%s already exists; pick another --repo", s.slug)
	}

	// Tailscale.
	ts, err := s.askTailscale()
	if err != nil {
		return err
	}

	if !keep {
		fmt.Fprintf(s.out, "\n  This WIPES %s on %s and installs NixOS.\n", disk, s.target)
		confirm := s.flags["wipe"]
		if confirm == "" {
			if confirm, err = s.ask.ask("wipe", "Type the server's name to go on:", ""); err != nil {
				return err
			}
		}
		if confirm != name {
			return errors.New("not confirmed; nothing was changed")
		}
	}

	// From here on, things change: say what, as it happens.
	fmt.Fprintln(s.out)
	hostKey, err := s.writeFleet(name, user, admin, disk, p, ts)
	if err != nil {
		return fmt.Errorf("%v (the fleet so far is in %s)", err, s.dir)
	}
	if err := s.publish(); err != nil {
		return err
	}
	if err := s.install(name, hostKey, keep); err != nil {
		return err
	}
	if err := saveUserConfig(userConfig{Server: "vex@" + name}); err != nil {
		return err
	}
	s.step("vex join and the dashboard will use vex@" + name + " (" + userConfigPath() + ")")

	fmt.Fprintf(s.out, "  ⣾ waiting for %s to join the tailnet and answer ssh vex@%s\n", name, name)
	deadline := time.Now().Add(s.wait)
	for time.Now().Before(deadline) {
		if out, err := s.ssh(nil, "vex@"+name, "whoami"); err == nil && strings.Contains(string(out), "admin") {
			s.step("the fleet server is up")
			fmt.Fprintf(s.out, "\n  Done. Your fleet is %s (%s).\n    dashboard:     ssh -t vex@%s\n    add a machine: vex join <address>\n", s.dir, "github.com/"+s.slug, name)
			return nil
		}
		time.Sleep(15 * time.Second)
	}
	fmt.Fprintf(s.out, "\n  %s is installed but vex@%s does not answer yet. Is this computer on the tailnet? (tailscale status)\n", name, name)
	return nil
}

func personName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *setuper) showProbe(p onboard.Probe) []string {
	what := p.OS
	if p.NixOS {
		what = "NixOS"
	}
	boot := "BIOS"
	if p.UEFI {
		boot = "UEFI"
	}
	fmt.Fprintf(s.out, "    %s · %s · %s · %d CPUs · %d GB RAM\n", what, p.System(), boot, p.CPUs, p.Memory)
	var devs []string
	for _, d := range p.Disks {
		parts := "empty"
		if d.Partitions > 0 {
			parts = fmt.Sprintf("%d partitions", d.Partitions)
		}
		fmt.Fprintf(s.out, "    disk %s  %s  (%s)\n", d.Device, d.Size(), parts)
		devs = append(devs, d.Device)
	}
	fmt.Fprintln(s.out)
	return devs
}

func (s *setuper) askTailscale() (tailscale, error) {
	read := func(flag string) (string, error) {
		data, err := os.ReadFile(s.flags[flag])
		if err != nil {
			return "", fmt.Errorf("--%s: %v", flag, err)
		}
		return strings.TrimSpace(string(data)), nil
	}
	switch {
	case s.flags["tailscale-oauth"] != "":
		v, err := read("tailscale-oauth")
		if err != nil {
			return tailscale{}, err
		}
		oc, err := onboard.ParseOAuthClient(v)
		return tailscale{oauth: &oc}, err
	case s.flags["tailscale-key"] != "":
		v, err := read("tailscale-key")
		return tailscale{key: v}, err
	}
	if !s.ask.tty {
		return tailscale{}, errors.New("--tailscale-oauth or --tailscale-key is needed (no terminal to ask on)")
	}
	fmt.Fprint(s.out, `
  Machines reach the server over Tailscale, and only from it. First paste
  this policy into https://login.tailscale.com/admin/acls (it makes the
  tag:fleet tag every machine joins with, and keeps everything else on your
  tailnet away from the server):

`)
	fmt.Fprintln(s.out, indent(onboard.ACLPolicy("autogroup:admin", "the fleet server"), "    "))
	fmt.Fprint(s.out, `  Then, at https://login.tailscale.com/admin/settings/oauth, generate an
  OAuth client with the Auth Keys write scope and tag:fleet, and paste it
  here as id:secret. (Or paste a reusable auth key, tskey-auth-…, for all
  machines to share.)
`)
	for {
		v, err := s.ask.ask("tailscale-oauth", "OAuth client or auth key:", "")
		if err != nil {
			return tailscale{}, err
		}
		if strings.HasPrefix(v, "tskey-auth-") {
			return tailscale{key: v}, nil
		}
		if oc, err := onboard.ParseOAuthClient(v); err == nil {
			return tailscale{oauth: &oc}, nil
		}
		fmt.Fprintln(s.out, "  that is neither id:secret nor tskey-auth-…")
	}
}

func indent(s, by string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = by + l
	}
	return strings.Join(lines, "\n") + "\n"
}

// writeFleet makes the fleet repo on disk: the template, made yours, with
// the server's files, keys and secrets. It returns the server's host key.
func (s *setuper) writeFleet(name, user, admin, disk string, p onboard.Probe, ts tailscale) (onboard.SSHKey, error) {
	var none onboard.SSHKey
	err := scaffold.New(scaffold.Options{
		TemplatesDir: dir(templatesDir, "VEX_TEMPLATES"), Template: "fleet", Dir: s.dir,
		Prompter: scaffold.NewPrompter(strings.NewReader(""), io.Discard, false), Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		return none, err
	}
	at := func(rel string) string { return filepath.Join(s.dir, rel) }
	write := func(rel string, data []byte, mode os.FileMode) error {
		if err := os.MkdirAll(filepath.Dir(at(rel)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(at(rel), data, mode)
	}
	// The template's examples go; its user becomes you.
	for _, rel := range []string{"hosts/server", "hosts/desktop"} {
		if err := os.RemoveAll(at(rel)); err != nil {
			return none, err
		}
	}
	if user != "me" {
		if err := os.Rename(at("users/me"), at("users/"+user)); err != nil {
			return none, err
		}
		common, _ := os.ReadFile(at("users/" + user + "/common.nix"))
		common = []byte(strings.ReplaceAll(string(common), "users.users.me =", "users.users."+user+" ="))
		if err := write("users/"+user+"/common.nix", common, 0o644); err != nil {
			return none, err
		}
	}
	userDoc := jsonx.NewObject()
	mods := jsonx.NewObject()
	gitName, _ := s.run.Run(nil, "git", "config", "user.name")
	gitEmail, _ := s.run.Run(nil, "git", "config", "user.email")
	if n, e := strings.TrimSpace(string(gitName)), strings.TrimSpace(string(gitEmail)); n != "" && e != "" {
		g := jsonx.NewObject()
		g.Set("userName", n)
		g.Set("userEmail", e)
		mods.Set("git", g)
	}
	userDoc.Set("modules", mods)
	if err := write("users/"+user+"/vex.json", jsonx.Marshal(userDoc), 0o644); err != nil {
		return none, err
	}
	flake, _ := os.ReadFile(at("flake.nix"))
	flake = []byte(strings.Replace(string(flake), `inputs.vex.url = "github:CRBroughton/vex";`, fmt.Sprintf("inputs.vex.url = %q;", s.vexFlake), 1))
	if err := write("flake.nix", flake, 0o644); err != nil {
		return none, err
	}
	admins := fmt.Sprintf("# SSH public keys of the people who manage this fleet. They can decrypt every\n# secret, including each machine's host key.\n[\n  %q\n]\n", admin)
	if err := write("secrets/admins.nix", []byte(admins), 0o644); err != nil {
		return none, err
	}
	fleetJSON := fmt.Sprintf("{\n  \"people\": {\n    %q: {\n      \"keys\": [%q],\n      \"hosts\": [\"*\"]\n    }\n  }\n}\n", user, admin)
	if err := write("fleet.json", []byte(fleetJSON), 0o644); err != nil {
		return none, err
	}
	s.step("fleet repo from the template, for " + user)

	// Keys.
	hostKey, err := onboard.NewSSHKey("root@" + name)
	if err != nil {
		return none, err
	}
	builderKey, err := onboard.NewSSHKey("vex-builder")
	if err != nil {
		return none, err
	}
	cacheSecret, cachePub, err := onboard.NewCacheKey(name + "-cache-1")
	if err != nil {
		return none, err
	}

	sshURL, httpsURL := "git@github.com:"+s.slug+".git", "https://github.com/"+s.slug+".git"
	modules := jsonx.NewObject()
	set := func(o *jsonx.Object, kv ...any) *jsonx.Object {
		for i := 0; i < len(kv); i += 2 {
			o.Set(kv[i].(string), kv[i+1])
		}
		return o
	}
	tsFile := "tailscale-key"
	if ts.oauth != nil {
		tsFile = "hosts/" + name + "-tailscale"
	}
	modules.Set("tailscale", set(jsonx.NewObject(), "authKeyFile", "/run/agenix/tailscale-key"))
	modules.Set("server", set(jsonx.NewObject(),
		"cache", set(jsonx.NewObject(), "signKeyFile", "/run/agenix/cache-key"),
		"builder", set(jsonx.NewObject(), "enable", true, "repo", sshURL, "sshDeployKeyFile", "/run/agenix/builder-key", "publish", true)))
	modules.Set("agent", set(jsonx.NewObject(), "repo", httpsURL, "waitForBuild", true, "hubUrl", "http://"+name+":5001"))
	m := onboard.NewMachine{Name: name, Users: []string{user}, Disk: disk, Probe: p, Modules: modules,
		TailscaleKey: tsFile, ExtraSecrets: []string{"cache-key", "builder-key"}, StateVersion: "25.05"}
	files := map[string][]byte{
		"hosts/" + name + "/vex.json":     m.VexJSON(),
		"hosts/" + name + "/disk.nix":     m.DiskNix(),
		"hosts/" + name + "/extra.nix":    m.ExtraNix(),
		"hosts/" + name + "/host-key.pub": []byte(hostKey.Public + "\n"),
		"secrets/cache-key.pub":           []byte(cachePub + "\n"),
	}
	for rel, data := range files {
		if err := write(rel, data, 0o644); err != nil {
			return none, err
		}
	}

	// Secrets, encrypted to the rules in secrets/secrets.nix.
	r, err := onboard.ReadRecipients(s.dir)
	if err != nil {
		return none, err
	}
	secrets := map[string][]byte{
		"hosts/" + name + ".age": hostKey.Private,
		"cache-key.age":          []byte(cacheSecret),
		"builder-key.age":        builderKey.Private,
	}
	if ts.oauth != nil {
		key, err := onboard.MintAuthKey(nil, *ts.oauth, "vex: "+name)
		if err != nil {
			return none, fmt.Errorf("%v (is the policy pasted, and the OAuth client allowed tag:fleet?)", err)
		}
		secrets[tsFile+".age"] = []byte(key)
		secrets["tailscale-oauth.age"] = []byte(ts.oauth.String())
	} else {
		secrets["tailscale-key.age"] = []byte(ts.key)
	}
	for f, plain := range secrets {
		if len(r[f]) == 0 {
			return none, fmt.Errorf("secrets/secrets.nix has no rule for %s", f)
		}
		enc, err := onboard.Encrypt(plain, r[f])
		if err != nil {
			return none, fmt.Errorf("secrets/%s: %v", f, err)
		}
		if err := write("secrets/"+f, enc, 0o644); err != nil {
			return none, err
		}
	}
	s.builder = builderKey.Public + " vex-builder"
	s.step(fmt.Sprintf("%s's files; host, cache and builder keys; secrets (Tailscale: %s)", name,
		map[bool]string{true: "its own single-use key", false: "the shared key"}[ts.oauth != nil]))
	return hostKey, nil
}

// publish makes the GitHub repo, gives the builder write access to it,
// and pushes the fleet.
func (s *setuper) publish() error {
	git := func(args ...string) error {
		_, err := s.run.Run(nil, "git", append([]string{"-C", s.dir}, args...)...)
		return err
	}
	tmp, err := os.MkdirTemp("", "vex-setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	builderPub := filepath.Join(tmp, "vex-builder.pub")
	if err := os.WriteFile(builderPub, []byte(s.builder+"\n"), 0o644); err != nil {
		return err
	}
	if err := git("init", "-q", "-b", "main"); err != nil {
		return err
	}
	if err := git("add", "-A"); err != nil {
		return err
	}
	if err := s.run.Stream("nix", "flake", "lock", "git+file://"+s.dir); err != nil {
		return fmt.Errorf("nix flake lock: %v", err)
	}
	if err := git("add", "flake.lock"); err != nil {
		return err
	}
	if err := git("commit", "-q", "-m", "✨ feat: new fleet"); err != nil {
		return err
	}
	visibility := "--public"
	if s.private {
		visibility = "--private"
	}
	if _, err := s.run.Run(nil, "gh", "repo", "create", s.slug, visibility, "--description", "My Vex fleet"); err != nil {
		return fmt.Errorf("creating github.com/%s: %v", s.slug, err)
	}
	s.step("github.com/" + s.slug + " created")
	if _, err := s.run.Run(nil, "gh", "repo", "deploy-key", "add", builderPub, "--repo", s.slug, "--allow-write", "--title", "vex-builder"); err != nil {
		return fmt.Errorf("adding the builder's deploy key: %v", err)
	}
	s.step("the server's builder may push built/<host> branches (deploy key vex-builder)")
	if err := git("remote", "add", "origin", "git@github.com:"+s.slug+".git"); err != nil {
		return err
	}
	if err := git("push", "-q", "-u", "origin", "main"); err != nil {
		return fmt.Errorf("pushing the fleet: %v", err)
	}
	s.step("fleet pushed")
	return nil
}

// install puts NixOS on the server with its host key, then commits the
// hardware config the install wrote.
func (s *setuper) install(name string, hostKey onboard.SSHKey, keep bool) error {
	tmp, err := os.MkdirTemp("", "vex-setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "etc", "ssh"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "etc", "ssh", "ssh_host_ed25519_key"), hostKey.Private, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "etc", "ssh", "ssh_host_ed25519_key.pub"), []byte(hostKey.Public+"\n"), 0o644); err != nil {
		return err
	}
	hardware := filepath.Join(s.dir, "hosts", name, "hardware.nix")
	flake := "path:" + s.dir + "#" + name
	if keep {
		if err := s.takeOver(name, tmp, hardware, flake); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(s.out, "  ⣾ installing NixOS (nixos-anywhere): this takes a while")
		if err := s.run.Stream("nix", "run", "github:nix-community/nixos-anywhere", "--",
			"--flake", flake, "--extra-files", tmp,
			"--generate-hardware-config", "nixos-generate-config", hardware,
			"--build-on", "remote", s.target); err != nil {
			return fmt.Errorf("install failed: %v (the fleet is pushed; fix and run nixos-anywhere again, see the fleet README)", err)
		}
		s.step("NixOS installed")
	}
	trustHostKey(s.target, hostKey.Public)
	trustHostKey(name, hostKey.Public)
	if _, err := s.run.Run(nil, "git", "-C", s.dir, "add", hardware); err != nil {
		return err
	}
	if _, err := s.run.Run(nil, "git", "-C", s.dir, "commit", "-q", "-m", "🔧 chore: hardware config for "+name); err != nil {
		return err
	}
	if _, err := s.run.Run(nil, "git", "-C", s.dir, "push", "-q"); err != nil {
		return fmt.Errorf("pushing hardware.nix: %v", err)
	}
	s.step("hardware config pushed")
	return nil
}
