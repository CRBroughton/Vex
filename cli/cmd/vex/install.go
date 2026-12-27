package main

// vex install: NixOS with Vex on the computer it runs on, from the NixOS
// installer. One machine on its own: no fleet, server, GitHub or SSH.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

const installUsage = `Usage: sudo vex install [flags]

Installs NixOS with Vex on this computer, from the NixOS installer (the
minimal ISO). ERASES the disk you choose. Asks for anything not given as a
flag. The computer's configuration ends up in ~/vex; change it there with
vex add, vex set, vex rm and vex apply.

  --name=<host>           the computer's name
  --user=<name>           your user name
  --password-file=<file>  your password, in a file (default: asks)
  --keyboard=<layout>     us, gb, de ...
  --timezone=<zone>       such as Europe/London
  --desktop=<desktop>     plasma, gnome, niri or none
  --modules=<a,b>         more modules to turn on, such as browser,gaming (or none)
  --disk=<device>         disk to install to (WIPED)
  --wipe=<host>           confirms the wipe without asking (the computer's name)
  --vex=<flake>           the vex flake it uses (default github:CRBroughton/vex)
`

var desktopOptions = []option{
	{"plasma", "KDE Plasma: closest to Windows"},
	{"gnome", "GNOME: simple, a little like macOS"},
	{"niri", "tiling windows, mostly from the keyboard"},
	{"none", "no desktop, only a text login"},
}

// extra is a module vex install offers to turn on. Only ones that need no
// choices are here; vex ls -a has the rest.
type extra struct {
	option
	gui bool // needs a desktop
	on  bool // ticked to start with
}

var extras = []extra{
	{option{"browser", "Firefox, to browse the web"}, true, true},
	{option{"printing", "printers, found by themselves"}, true, true},
	{option{"gaming", "Steam, and what games need (a big download)"}, true, false},
	{option{"gog", "games you own on GOG"}, true, false},
	{option{"vscode", "a code editor"}, true, false},
	{option{"neovim", "a code editor, in the terminal"}, false, false},
	{option{"syncthing", "folders in sync between your machines"}, false, false},
	{option{"containers", "run containers, with Podman"}, false, false},
}

// installMount is where the disk layout mounts the new system.
const installMount = "/mnt"

type installer struct {
	run  joinRunner
	ask  asker
	out  io.Writer
	ui   *ui
	flag map[string]string

	mnt          string // the new system's root
	wifiDir      string // the installer's saved connections
	zones        string // the time zone database, to check a zone against
	vexFlake     string
	vexRev       string // the vex commit to start from; "" is the newest
	readPassword func() (string, error)
}

func runInstall(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if len(rest) != 0 || has(flags, "help") {
		fmt.Fprint(stderr, installUsage)
		return 2
	}
	if os.Geteuid() != 0 {
		fail(stderr, "vex install stopped", errors.New("it needs root: run it with sudo"))
		return 1
	}
	// The installer has flakes off; nix and nixos-install both read this.
	os.Setenv("NIX_CONFIG", os.Getenv("NIX_CONFIG")+"\nextra-experimental-features = nix-command flakes\n")
	u := newUI(stdout)
	i := installer{
		run: execRunner{out: u.stream()}, ask: newAsker(stdin, stdout, flags), out: stdout, ui: u, flag: flags,
		mnt: installMount, wifiDir: "/etc/NetworkManager/system-connections", zones: "/etc/zoneinfo",
		vexFlake: flagOr(flags, "vex", "github:CRBroughton/vex"),
	}
	if flags["vex"] == "" {
		i.vexRev = vexRev
	}
	i.readPassword = i.askPassword
	err := i.install()
	u.finish(err)
	if err != nil {
		fail(stderr, "vex install stopped", err)
		return 1
	}
	return 0
}

// installerProbe adds to the usual probe whether this is the NixOS
// installer, and the disk it runs from, which must not be offered.
const installerProbe = onboard.ProbeScript + `
[ "$(. /etc/os-release; echo "${VARIANT_ID:-}")" = installer ] && echo installer=yes || true
src=$(findmnt -no SOURCE /iso 2>/dev/null || true)
if [ -n "$src" ]; then
  parent=$(lsblk -no PKNAME "$src" 2>/dev/null | head -1 || true)
  if [ -n "$parent" ]; then echo "bootdisk=/dev/$parent"; else echo "bootdisk=$src"; fi
fi
`

func (i *installer) probe() (onboard.Probe, error) {
	out, err := i.run.Run([]byte(installerProbe), "bash", "-s")
	if err != nil {
		return onboard.Probe{}, fmt.Errorf("cannot look at this computer: %v", err)
	}
	isInstaller, bootDisk := false, ""
	for _, l := range strings.Split(string(out), "\n") {
		if l == "installer=yes" {
			isInstaller = true
		}
		if d, ok := strings.CutPrefix(l, "bootdisk="); ok {
			bootDisk = d
		}
	}
	if !isInstaller {
		return onboard.Probe{}, errors.New("this is not the NixOS installer. Start the computer from the NixOS minimal ISO and run it there; on a computer that runs NixOS already, use vex init")
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return p, err
	}
	var disks []onboard.Disk
	for _, d := range p.Disks {
		if d.Device != bootDisk {
			disks = append(disks, d)
		}
	}
	if p.Disks = disks; len(disks) == 0 {
		return p, errors.New("no disk to install to: the only one is the installer's own")
	}
	return p, nil
}

func (i *installer) install() error {
	p, err := i.probe()
	if err != nil {
		return err
	}
	i.ui.header("vex install", [][2]string{{"Machine", machineFact(p)}}, p)
	if p.Iface == "" {
		return errors.New("no internet connection: plug in a cable, or run nmtui to join a Wi-Fi network, then run this again")
	}

	name, err := i.askValid("name", "Name this computer", "", onboard.CheckName)
	if err != nil {
		return err
	}
	user, err := i.askValid("user", "Your user name", "", checkUserName)
	if err != nil {
		return err
	}
	// The keyboard comes before the password, which must be typed on it.
	kb, err := i.askKeyboard()
	if err != nil {
		return err
	}
	password, err := i.password()
	if err != nil {
		return err
	}
	zone, err := i.askValid("timezone", "Your time zone (such as Europe/London)", "", i.checkZone)
	if err != nil {
		return err
	}
	desktop, err := i.ask.choose("desktop", "Which desktop", desktopOptions, flagOr(i.flag, "desktop", "plasma"))
	if err != nil {
		return err
	}
	modules, err := i.askModules(p, desktop != "none")
	if err != nil {
		return err
	}
	def := ""
	if len(p.Disks) == 1 {
		def = p.Disks[0].Device
	}
	disk, err := i.ask.choose("disk", "Install to", diskOptions(p), flagOr(i.flag, "disk", def))
	if err != nil {
		return err
	}
	if err := confirmWipe(i.ask, i.out, i.flag, name, disk, "this computer", p); err != nil {
		return err
	}

	i.ui.plan([2]string{"config", "Write your configuration"}, [2]string{"check", "Download and check it"},
		[2]string{"disk", "Erase and format " + disk}, [2]string{"install", "Install NixOS"},
		[2]string{"password", "Set your password"}, [2]string{"home", "Save your configuration to ~/vex"},
		[2]string{"wifi", "Copy Wi-Fi networks"})

	tmp, err := os.MkdirTemp("", "vex-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	repo := filepath.Join(tmp, "vex")
	m := onboard.NewMachine{Name: name, Users: []string{user}, Disk: disk, Probe: p, StateVersion: "25.05"}
	if err := i.writeRepo(repo, m, user, zone, kb.Layout, desktop, modules); err != nil {
		return err
	}
	i.ui.done("config", "Configuration written", "")

	// Everything that can fail on a wrong configuration or a bad network
	// comes before the disk is touched.
	if err := i.lock(repo, user, name); err != nil {
		return err
	}
	flake := "git+file://" + repo
	system := flake + "#nixosConfigurations." + name + ".config.system.build."
	format := filepath.Join(tmp, "format")
	if err := i.run.Stream("nix", "build", "--out-link", format, system+"diskoScript"); err != nil {
		return fmt.Errorf("the disk layout does not build: %v; nothing was erased", err)
	}
	if err := i.run.Stream("nix", "eval", "--raw", system+"toplevel.drvPath"); err != nil {
		return fmt.Errorf("the configuration does not evaluate: %v; nothing was erased", err)
	}
	i.ui.done("check", "Configuration checked", "")

	// Left by an install that was cut off, it would keep the disk busy.
	i.swapOff()
	if err := i.run.Stream(format); err != nil {
		return fmt.Errorf("formatting %s failed: %v", disk, err)
	}
	i.ui.done("disk", disk+" formatted", "")
	// The installer runs from memory and has no swap: a big configuration
	// would run out. Without it, go on and hope.
	defer i.swapOff()
	i.swapOn(p, disk)
	if err := i.run.Stream("nixos-install", "--root", i.mnt, "--flake", flake+"#"+name, "--no-root-password",
		"--option", "extra-substituters", "https://nix-community.cachix.org",
		"--option", "extra-trusted-public-keys", "nix-community.cachix.org-1:mB9FSh9qf2dCimDSUo8Zy7bkq5CX+/rkCWyvRCYg3Fs="); err != nil {
		if strings.Contains(err.Error(), "137") || strings.Contains(err.Error(), "killed") {
			return errors.New("the computer ran out of memory while installing. The disk is erased; start over with fewer extras ticked, and add them after with vex add")
		}
		return fmt.Errorf("installing failed: %v. The disk is erased; run the same command again to start over", err)
	}
	i.ui.done("install", "NixOS installed", "")

	// The password only ever goes to the new system's /etc/shadow.
	if _, err := i.run.Run([]byte(user+":"+password+"\n"), "nixos-enter", "--root", i.mnt, "-c", "chpasswd"); err != nil {
		return fmt.Errorf("setting the password failed: %v. Before you restart, set it with: sudo nixos-enter --root %s -c 'passwd %s'", err, i.mnt, user)
	}
	i.ui.done("password", "Password set", "")

	home := "/home/" + user
	if _, err := i.run.Run(nil, "cp", "-rT", repo, filepath.Join(i.mnt, home, "vex")); err != nil {
		return fmt.Errorf("saving the configuration: %v", err)
	}
	if _, err := i.run.Run(nil, "nixos-enter", "--root", i.mnt, "-c", "chown -R "+user+": "+home+"/vex"); err != nil {
		return fmt.Errorf("saving the configuration: %v", err)
	}
	i.ui.done("home", "Configuration saved to ~/vex", "")
	i.swapOff()

	n, err := i.copyWifi()
	switch {
	case err != nil:
		i.ui.skip("wifi", "Wi-Fi networks not copied: join yours again after the restart")
	case n == 0:
		i.ui.drop("wifi")
	default:
		i.ui.done("wifi", "Wi-Fi networks copied", "")
	}
	i.ui.finish(nil)
	fmt.Fprint(i.out, "\n"+box("✔ "+name+" is ready", []string{"",
		"Restart with: " + sBold.Render("reboot"),
		"Take the USB stick out as it restarts, and log in as " + user + ".",
		"",
		sDim.Render("Then, in a terminal:"),
		"cd ~/vex",
		"vex ls -a        " + sDim.Render("everything you can turn on"),
		"vex add <module> " + sDim.Render("turn something on"),
		"vex apply        " + sDim.Render("build it and switch to it"),
		""}, cGreen))
	return nil
}

func (i *installer) swapFile() string { return filepath.Join(i.mnt, ".vex-install-swap") }

// swapOn gives the install swap space on the new disk: 8 GB, or less on a
// small one. The new system never sees it.
func (i *installer) swapOn(p onboard.Probe, disk string) {
	gb := int64(8)
	for _, d := range p.Disks {
		if d.Device == disk {
			gb = min(gb, d.Bytes/1e9/8)
		}
	}
	if gb < 1 {
		return
	}
	f := i.swapFile()
	for _, cmd := range [][]string{
		{"fallocate", "-l", fmt.Sprintf("%dG", gb), f}, {"chmod", "600", f}, {"mkswap", f}, {"swapon", f},
	} {
		if _, err := i.run.Run(nil, cmd[0], cmd[1:]...); err != nil {
			return
		}
	}
}

// swapOff undoes swapOn; it may run when there is none.
func (i *installer) swapOff() {
	_, _ = i.run.Run(nil, "swapoff", i.swapFile())
	_, _ = i.run.Run(nil, "rm", "-f", i.swapFile())
}

// askValid asks until the answer is good; one given as a flag gets no
// second try.
func (i *installer) askValid(flag, question, def string, check func(string) error) (string, error) {
	for {
		v, err := i.ask.ask(flag, question, def)
		if err != nil {
			return "", err
		}
		if err = check(v); err == nil {
			return v, nil
		}
		if i.flag[flag] != "" || !i.ask.tty {
			return "", err
		}
		fmt.Fprintf(i.out, "  %v\n", err)
	}
}

func checkUserName(s string) error {
	if !personName(s) || len(s) > 31 {
		return fmt.Errorf("%q: a user name is lowercase letters, digits, - and _, starting with a letter", s)
	}
	if s == "root" || s == "nixos" || s == "nobody" {
		return fmt.Errorf("%q is taken by the system; pick another", s)
	}
	return nil
}

var zoneName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

func (i *installer) checkZone(z string) error {
	if zoneName.MatchString(z) {
		if _, err := os.Stat(i.zones); err != nil {
			return nil // nothing to check against
		}
		if st, err := os.Stat(filepath.Join(i.zones, z)); err == nil && !st.IsDir() {
			return nil
		}
	}
	return fmt.Errorf("%q is not a time zone; it looks like Europe/London or America/New_York", z)
}

func (i *installer) askKeyboard() (onboard.Keyboard, error) {
	var opts []option
	for _, k := range onboard.Keyboards {
		opts = append(opts, option{k.Layout, k.Name})
	}
	v, err := i.ask.choose("keyboard", "Your keyboard", opts, flagOr(i.flag, "keyboard", "us"))
	if err != nil {
		return onboard.Keyboard{}, err
	}
	for _, k := range onboard.Keyboards {
		if k.Layout == v {
			// Fails harmlessly where there is no console to set (over SSH).
			_, _ = i.run.Run(nil, "loadkeys", k.Console)
			return k, nil
		}
	}
	return onboard.Keyboard{}, fmt.Errorf("no keyboard layout %q", v)
}

// askModules asks what else to turn on. gui: there is a desktop.
func (i *installer) askModules(p onboard.Probe, gui bool) ([]string, error) {
	if v, ok := i.flag["modules"]; ok {
		var out []string
		for _, name := range strings.Split(v, ",") {
			switch name = strings.TrimSpace(name); {
			case name == "" || name == "none":
			case fleetOnly(name):
				return nil, fmt.Errorf("--modules: %s can't be used outside a fleet", name)
			case name == "desktop":
				return nil, errors.New("--modules: choose the desktop with --desktop")
			default:
				out = append(out, name)
			}
		}
		return out, nil
	}
	cat, err := loadCatalog()
	if err != nil {
		return nil, err
	}
	var opts []option
	var def []string
	for _, e := range extras {
		m := cat.Modules[e.value]
		if m == nil || !m.Supports(p.System()) || e.gui && !gui {
			continue
		}
		opts = append(opts, e.option)
		if e.on {
			def = append(def, e.value)
		}
	}
	if i.ask.term == nil {
		return def, nil
	}
	return runTicks(i.ask.term, i.out, "Extras", "What else do you want", opts, def)
}

func (i *installer) password() (string, error) {
	if f := i.flag["password-file"]; f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("--password-file: %v", err)
		}
		pw := strings.TrimRight(string(data), "\r\n")
		if pw == "" || strings.ContainsAny(pw, "\r\n") {
			return "", errors.New("--password-file: the file must hold one line, the password")
		}
		return pw, nil
	}
	return i.readPassword()
}

// askPassword asks twice, without showing what is typed.
func (i *installer) askPassword() (string, error) {
	if i.ask.term == nil {
		return "", errors.New("--password-file is needed (no terminal to ask on)")
	}
	read := func(prompt string) (string, error) {
		fmt.Fprint(i.out, "  "+sBold.Render(prompt)+" "+sDim.Render("(not shown as you type)")+" › ")
		b, err := term.ReadPassword(i.ask.term.Fd())
		fmt.Fprintln(i.out)
		return string(b), err
	}
	for {
		a, err := read("Choose a password")
		if err != nil {
			return "", err
		}
		if a == "" {
			fmt.Fprintln(i.out, "  the password can't be empty")
			continue
		}
		b, err := read("Type it again")
		if err != nil {
			return "", err
		}
		if a == b {
			return a, nil
		}
		fmt.Fprintln(i.out, "  those are not the same; try again")
	}
}

// writeRepo writes the machine's configuration: a repo with one host.
func (i *installer) writeRepo(repo string, m onboard.NewMachine, user, zone, layout, desktop string, modules []string) error {
	hardware, err := i.run.Run(nil, "nixos-generate-config", "--no-filesystems", "--show-hardware-config")
	if err != nil {
		return fmt.Errorf("looking at the hardware: %v", err)
	}
	m.Modules = jsonx.NewObject()
	if desktop != "none" {
		d := jsonx.NewObject()
		d.Set("environment", desktop)
		m.Modules.Set("desktop", d)
	}
	if m.Probe.Battery {
		m.Modules.Set("laptop", jsonx.NewObject())
	}
	for _, name := range modules {
		if m.Modules.Has(name) {
			continue
		}
		opts := jsonx.NewObject()
		if name == "syncthing" { // it runs as someone
			opts.Set("user", user)
		}
		m.Modules.Set(name, opts)
	}
	// The git module is on for everyone and needs an identity.
	git := jsonx.NewObject()
	git.Set("userName", user)
	git.Set("userEmail", user+"@"+m.Name)
	mods := jsonx.NewObject()
	mods.Set("git", git)
	userDoc := jsonx.NewObject()
	userDoc.Set("modules", mods)

	host := filepath.Join("hosts", m.Name)
	for rel, data := range map[string][]byte{
		"flake.nix":                                onboard.SoloFlake(i.vexFlake),
		filepath.Join(host, "vex.json"):            m.VexJSON(),
		filepath.Join(host, "disk.nix"):            m.DiskNix(),
		filepath.Join(host, "extra.nix"):           m.SoloNix(zone, layout),
		filepath.Join(host, "hardware.nix"):        hardware,
		filepath.Join("users", user, "vex.json"):   jsonx.Marshal(userDoc),
		filepath.Join("users", user, "common.nix"): onboard.SoloCommonNix(user),
	} {
		path := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	// A module that doesn't exist, or can't run here or without options.
	cat, f, err := loadFleet(repo)
	if err != nil {
		return err
	}
	for _, p := range fleet.Check(f, cat) {
		return fmt.Errorf("%s; nothing was erased", p.Problem)
	}
	return nil
}

// lock makes repo a git repo, pins vex, and commits.
func (i *installer) lock(repo, user, name string) error {
	git := func(args ...string) error {
		_, err := i.run.Run(nil, "git", append([]string{"-C", repo}, args...)...)
		return err
	}
	if err := git("init", "-q", "-b", "main"); err != nil {
		return err
	}
	if err := git("add", "-A"); err != nil {
		return err
	}
	lock := []string{"flake", "lock", "git+file://" + repo}
	if i.vexRev != "" {
		// The modules this vex knows. Only flake.lock names the commit, so
		// nix flake update still moves to newer ones.
		lock = append(lock, "--override-input", "vex", i.vexFlake+"/"+i.vexRev)
	}
	if err := i.run.Stream("nix", lock...); err != nil {
		return fmt.Errorf("fetching vex failed: %v; nothing was erased", err)
	}
	if err := git("add", "-A"); err != nil {
		return err
	}
	return git("-c", "user.name="+user, "-c", "user.email="+user+"@"+name, "commit", "-q", "-m", "✨ feat: "+name+", set up by vex install")
}

// copyWifi gives the new system the networks joined in the installer, and
// says how many.
func (i *installer) copyWifi() (int, error) {
	files, _ := filepath.Glob(filepath.Join(i.wifiDir, "*.nmconnection"))
	if len(files) == 0 {
		return 0, nil
	}
	to := filepath.Join(i.mnt, "etc/NetworkManager/system-connections")
	if err := os.MkdirAll(to, 0o700); err != nil {
		return 0, err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return 0, err
		}
		// NetworkManager ignores a connection others can read.
		if err := os.WriteFile(filepath.Join(to, filepath.Base(f)), data, 0o600); err != nil {
			return 0, err
		}
	}
	return len(files), nil
}
