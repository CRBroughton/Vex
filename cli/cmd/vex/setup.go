package main

import (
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
       vex setup --here [flags]

Starts a fleet: makes its git repo (on GitHub, with gh), keys and secrets,
installs the fleet server on the machine at <address> (root SSH by key),
and waits until ssh vex@<server> answers. Asks for anything not given as a
flag. Add more machines after with vex join.

--here makes the machine you are on the fleet server, a fleet of one: it
must run NixOS, and is taken over, not wiped (its NixOS config becomes the
fleet's). Tailscale is optional then. Move the server role to another
machine any time with vex server move.

  --here                    this machine is the server (sudo, no SSH)
  --no-tailscale            machines find the server without Tailscale
                            (the default with --here, unless a key is given)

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
	h := has(flags, "here")
	if (h && len(rest) != 0) || (!h && len(rest) != 1) || has(flags, "help") {
		fmt.Fprint(stderr, setupUsage)
		return 2
	}
	var target, address string
	if h {
		target, address = here, "this machine"
		flags["keep"] = ""
	} else {
		target, address = rest[0], rest[0][strings.Index(rest[0], "@")+1:]
		if !strings.Contains(target, "@") {
			target = "root@" + target
		}
	}
	u := newUI(stdout)
	s := setuper{
		joiner: joiner{
			ui:       u,
			run:      execRunner{out: u.stream()},
			ask:      newAsker(stdin, stdout, flags),
			out:      stdout,
			target:   target,
			identity: flagOr(flags, "identity", filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519")),
			flags:    flags,
			wait:     30 * time.Minute,
		},
		dir:      flagOr(flags, "dir", "fleet"),
		private:  has(flags, "private"),
		vexFlake: flagOr(flags, "vex", "github:CRBroughton/vex"),
		address:  address,
	}
	err := s.setup()
	u.finish(err)
	if err != nil {
		fail(stderr, "vex setup stopped", err)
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

// none: the fleet does without Tailscale.
func (t tailscale) none() bool { return t.oauth == nil && t.key == "" }

func (s *setuper) setup() error {
	if s.ui == nil {
		s.ui = newUI(s.out)
	}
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
	out, err := s.ssh([]byte(onboard.ProbeScript), s.target, "bash", "-s")
	if err != nil {
		return fmt.Errorf("cannot look at %s (root SSH by key is needed): %v", s.target, err)
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return err
	}
	devs := s.showProbe(p)
	defName := "server"
	if s.target == here {
		if hn, err := os.Hostname(); err == nil && onboard.CheckName(hn) == nil {
			defName = hn
		}
	}
	name, err := s.ask.ask("name", "Name the server", flagOr(s.flags, "name", defName))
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
	keep := has(s.flags, "keep")
	if keep && !p.NixOS {
		return errors.New("--keep takes over a machine that already runs NixOS; this one does not")
	}
	disk := ""
	if !keep {
		defDisk := ""
		if len(devs) == 1 {
			defDisk = devs[0]
		}
		if disk, err = s.ask.choose("disk", "Install to", diskOptions(p), flagOr(s.flags, "disk", defDisk)); err != nil {
			return err
		}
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
		if err := confirmWipe(s.ask, s.out, s.flags, name, disk, s.target, p); err != nil {
			return err
		}
	} else if err := confirmTakeOver(s.ask, s.out, s.flags, name, s.address); err != nil {
		return err
	}

	// From here on, things change: say what, as it happens.
	steps := [][2]string{{"fleet", "Create fleet repo"}, {"keys", "Make keys and secrets"},
		{"github", "Create github.com/" + s.slug}, {"deploykey", "Let the builder push to it"}, {"push", "Push fleet"}}
	if keep {
		steps = append(steps, [2]string{"key", "Put its host key in place"}, [2]string{"switch", "Switch to its fleet config"})
	} else {
		steps = append(steps, [2]string{"install", "Install NixOS"})
	}
	steps = append(steps, [2]string{"hardware", "Push hardware config"}, [2]string{"up", "Wait for vex@" + name + " to answer"})
	s.ui.plan(steps...)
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
	deadline := time.Now().Add(s.wait)
	for time.Now().Before(deadline) {
		if out, err := s.ssh(nil, "vex@"+name, "whoami"); err == nil && strings.Contains(string(out), "admin") {
			s.ui.done("up", "vex@"+name+" answers", "")
			s.ui.finish(nil)
			fmt.Fprint(s.out, "\n"+box("✔ the fleet server is up", []string{"",
				s.ui.elapsed() + " total",
				"",
				sDim.Render("fleet         ") + s.dir + sDim.Render("  github.com/"+s.slug),
				sDim.Render("dashboard     ") + "ssh -t vex@" + name,
				sDim.Render("add machine   ") + "vex join <address>",
				"", sDim.Render("vex join uses vex@" + name + " (saved in " + userConfigPath() + ")"),
				""}, cGreen))
			return nil
		}
		time.Sleep(15 * time.Second)
	}
	s.ui.skip("up", "vex@"+name+" does not answer yet")
	s.ui.finish(nil)
	hint := "Is this computer on the tailnet? (tailscale status)"
	if ts.none() {
		hint = "Can this computer reach " + name + " by name? (ssh vex@" + name + ")"
	}
	fmt.Fprint(s.out, "\n"+box("! "+name+" is installed, not answering yet", []string{"",
		hint, "Then: ssh -t vex@" + name, ""}, cAmber))
	return nil
}

// confirmTakeOver warns that a machine taken over loses its own NixOS
// config, and asks for its name.
func confirmTakeOver(a asker, out io.Writer, flags map[string]string, name, where string) error {
	fmt.Fprint(out, "\n"+box("⚠  "+where+" switches to the fleet's config", []string{
		"Its current NixOS config is replaced by hosts/" + name + " in the fleet repo:",
		"what that does not set up is gone after the switch. Files stay, and",
		"the previous system stays in the boot menu to go back to.",
	}, cAmber))
	confirm := flags["take-over"]
	if confirm == "" {
		var err error
		if confirm, err = a.ask("take-over", "Type "+name+" to continue", ""); err != nil {
			return err
		}
	}
	if confirm != name {
		return errors.New("stopped; nothing was changed")
	}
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
	s.ui.header("vex setup "+s.address, [][2]string{{"Machine", machineFact(p)}}, p)
	var devs []string
	for _, d := range p.Disks {
		devs = append(devs, d.Device)
	}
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
	case has(s.flags, "no-tailscale"), s.target == here:
		return tailscale{}, nil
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
  OAuth client with the Auth Keys and Devices Core write scopes and
  tag:fleet (Devices lets the server remove a machine's old device), and paste it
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
	s.ui.done("fleet", "Fleet repo created", "")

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
	switch {
	case ts.none():
		tsFile = ""
	case ts.oauth != nil:
		tsFile = "hosts/" + name + "-tailscale"
	}
	if !ts.none() {
		modules.Set("tailscale", set(jsonx.NewObject(), "authKeyFile", "/run/agenix/tailscale-key"))
	}
	modules.Set("server", set(jsonx.NewObject(),
		"cache", set(jsonx.NewObject(), "signKeyFile", "/run/agenix/cache-key"),
		"builder", set(jsonx.NewObject(), "enable", true, "repo", sshURL, "sshDeployKeyFile", "/run/agenix/builder-key", "publish", true)))
	modules.Set("agent", set(jsonx.NewObject(), "repo", httpsURL, "waitForBuild", true, "hubUrl", "http://"+name+":5001"))
	// The server's cache-key and builder-key come with its server module.
	m := onboard.NewMachine{Name: name, Users: []string{user}, Disk: disk, Probe: p, Modules: modules,
		TailscaleKey: tsFile, StateVersion: "25.05", Keep: disk == ""}
	files := map[string][]byte{
		"hosts/" + name + "/vex.json":     m.VexJSON(),
		"hosts/" + name + "/extra.nix":    m.ExtraNix(),
		"hosts/" + name + "/host-key.pub": []byte(hostKey.Public + "\n"),
		"secrets/cache-key.pub":           []byte(cachePub + "\n"),
	}
	if disk != "" {
		files["hosts/"+name+"/disk.nix"] = m.DiskNix()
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
	} else if ts.key != "" {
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
	s.ui.done("keys", "Keys and secrets made", "")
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
	s.ui.done("github", "github.com/"+s.slug+" created", "")
	if _, err := s.run.Run(nil, "gh", "repo", "deploy-key", "add", builderPub, "--repo", s.slug, "--allow-write", "--title", "vex-builder"); err != nil {
		return fmt.Errorf("adding the builder's deploy key: %v", err)
	}
	s.ui.done("deploykey", "Builder may push built/<host>", "")
	if err := git("remote", "add", "origin", "git@github.com:"+s.slug+".git"); err != nil {
		return err
	}
	if err := git("push", "-q", "-u", "origin", "main"); err != nil {
		return fmt.Errorf("pushing the fleet: %v", err)
	}
	s.ui.done("push", "Fleet pushed", "")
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
		if err := s.run.Stream("nix", "run", "github:nix-community/nixos-anywhere", "--",
			"--flake", flake, "--extra-files", tmp,
			"--generate-hardware-config", "nixos-generate-config", hardware,
			"--build-on", "remote", s.target); err != nil {
			return fmt.Errorf("install failed: %v (the fleet is pushed; fix and run nixos-anywhere again, see the fleet README)", err)
		}
		s.ui.done("install", "NixOS installed", "")
	}
	if s.target != here {
		trustHostKey(s.target, hostKey.Public)
	}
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
	s.ui.done("hardware", "Hardware config pushed", "")
	return nil
}
