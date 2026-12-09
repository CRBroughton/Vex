package status

// The vex deployer, instead of comin: the hub's signed reply to a report
// names the system the fleet server built for this machine (a store path);
// the agent fetches it from the server's cache and switches to it. Nothing
// is evaluated on the machine, so a small one (a Raspberry Pi) deploys as
// fast as a big one.
//
// The fetch and the switch run in a unit of their own (vex-deploy, through
// systemd-run), started by `vex deploy`: a switch restarts the agent when
// the agent changed, and must not die with it. The unit writes how the
// deploy went to a state file the agent reads.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Target is the system the hub wants a machine to run.
type Target struct {
	Commit  string `json:"commit"` // the fleet commit it was built from
	Message string `json:"message,omitempty"`
	Out     string `json:"out"` // its store path
}

// A NixOS system's store path: nixos-system-<host>-<version>.
var systemPath = regexp.MustCompile(`^/nix/store/[0-9a-df-np-sv-z]{32}-nixos-system-[A-Za-z0-9._+-]+$`)

var commitID = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Check reports what is wrong with a target for host.
func (t Target) Check(host string) error {
	if !systemPath.MatchString(t.Out) || !strings.HasPrefix(filepath.Base(t.Out)[33:], "nixos-system-"+host+"-") {
		return fmt.Errorf("not a system for %s: %q", host, t.Out)
	}
	if !commitID.MatchString(t.Commit) {
		return fmt.Errorf("not a commit: %q", t.Commit)
	}
	return nil
}

// DeployState is what the deploy unit leaves for the agent: the newest
// deploy, and the ones before it.
type DeployState struct {
	Current Deployment `json:"current"`
	// Step is where the newest deploy is, or failed: download, switch.
	Step string `json:"step,omitempty"`
	// Retry: it failed for a reason that may pass (the server's cache was
	// out of reach, the machine went down mid-deploy); try again later.
	Retry   bool         `json:"retry,omitempty"`
	History []Deployment `json:"history"` // finished, newest first, at most 10
}

// ReadDeployState reads the state file; empty if there is none.
func ReadDeployState(path string) DeployState {
	var st DeployState
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func writeDeployState(path string, st DeployState) error {
	if st.History == nil {
		st.History = []Deployment{}
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// finish records the newest deploy as over, at the top of the history.
func (st *DeployState) finish(d Deployment) {
	st.Current = d
	st.History = append([]Deployment{d}, st.History...)
	if len(st.History) > 10 {
		st.History = st.History[:10]
	}
}

// RetryAfter is how long a deploy that may pass waits before trying again.
const RetryAfter = 2 * time.Minute

// DeployUnit is the unit a deploy runs in.
const DeployUnit = "vex-deploy.service"

// Deployer is the agent's side: it decides when to deploy, starts the
// unit and shows how it goes in the report.
type Deployer struct {
	Host      string
	Operation string // switch or boot
	StateFile string
	Exe       string // vex, run as `vex deploy` in the unit
	// Run runs a command; nil: the real thing.
	Run Runner
	// Running is the system the machine runs (or boots, for boot); nil:
	// read from /run/current-system or the system profile.
	Running func() string
	// CominSwitching says comin is switching the system; nil: look in its
	// cgroup for switch-to-configuration.
	CominSwitching func() bool
	Now            func() time.Time

	mu      sync.Mutex
	target  *Target
	force   bool
	retired bool // comin is stopped, or never ran
}

func (d *Deployer) run(name string, args ...string) ([]byte, error) {
	if d.Run != nil {
		return d.Run(name, args...)
	}
	return run(name, args...)
}

func (d *Deployer) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now().UTC()
}

func (d *Deployer) running() string {
	if d.Running != nil {
		return d.Running()
	}
	link := "/run/current-system"
	if d.Operation == "boot" {
		link = "/nix/var/nix/profiles/system"
	}
	p, _ := filepath.EvalSymlinks(link)
	return p
}

func (d *Deployer) unitActive() bool {
	_, err := d.run("systemctl", "is-active", "--quiet", DeployUnit)
	return err == nil
}

// retireComin stops comin, once it is not in the middle of a deploy: the
// machine deployed with comin before, and the switch to this agent was
// comin's last. Its unit stays (doing nothing) so that switch does not
// stop comin, and with it the switch, half way.
func (d *Deployer) retireComin() bool {
	if d.retired {
		return true
	}
	if _, err := d.run("systemctl", "is-active", "--quiet", "comin.service"); err != nil {
		d.retired = true
		return true
	}
	switching := d.CominSwitching
	if switching == nil {
		switching = d.cominSwitching
	}
	if switching() {
		return false
	}
	if _, err := d.run("systemctl", "stop", "comin.service"); err != nil {
		return false
	}
	// comin exits on SIGTERM as killed: not a failure here.
	_, _ = d.run("systemctl", "reset-failed", "comin.service")
	d.retired = true
	return true
}

// cominSwitching looks for comin's switch (or its setting of the system
// profile) among the processes of its unit.
func (d *Deployer) cominSwitching() bool {
	out, err := d.run("systemctl", "show", "--value", "--property=ControlGroup", "comin.service")
	cg := strings.TrimSpace(string(out))
	if err != nil || cg == "" {
		return false
	}
	procs, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cg, "cgroup.procs"))
	if err != nil {
		return false
	}
	for _, pid := range strings.Fields(string(procs)) {
		cmd, _ := os.ReadFile("/proc/" + pid + "/cmdline")
		if bytes.Contains(cmd, []byte("switch-to-configuration")) || bytes.Contains(cmd, []byte("nix-env")) {
			return true
		}
	}
	return false
}

// Force has the next target deployed even if it failed before (deploy
// now), straight away if the hub has named one.
func (d *Deployer) Force() error {
	d.mu.Lock()
	d.force = true
	t := d.target
	d.mu.Unlock()
	if t == nil {
		return nil
	}
	return d.Want(*t)
}

// Want deploys t, unless the machine runs it already, a deploy is under
// way, or t failed before (until it may be tried again, or Force).
func (d *Deployer) Want(t Target) error {
	if err := t.Check(d.Host); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.target = &t
	force := d.force
	d.force = false
	if !d.retireComin() || d.unitActive() {
		d.force = force // for when it can
		return nil
	}
	st := ReadDeployState(d.StateFile)
	cur := &st.Current
	if cur.Status == "running" {
		// The unit is gone but never said how it went: the machine went
		// down, or the deploy was stopped.
		cur.Status, cur.Error, cur.EndedAt = "failed", "interrupted: the machine went down, or the deploy was stopped", d.now()
		st.Retry = true
		st.finish(*cur)
		if err := writeDeployState(d.StateFile, st); err != nil {
			return err
		}
	}
	failedHere := cur.OutPath == t.Out && cur.Status == "failed"
	if d.running() == t.Out && !(failedHere && force) {
		if failedHere || (cur.OutPath == t.Out && cur.Commit == t.Commit && cur.Status == "done") {
			return nil
		}
		// Already runs it: installed so, deployed by comin, or a commit
		// that changes nothing on this machine. It is at t's commit.
		done := Deployment{Commit: t.Commit, Message: t.Message, Status: "done", Operation: d.Operation,
			StartedAt: d.now(), EndedAt: d.now(), OutPath: t.Out}
		if len(st.History) > 0 && st.History[0].OutPath == t.Out && st.History[0].Status == "done" {
			st.History[0].Commit, st.History[0].Message = t.Commit, t.Message
			st.Current = st.History[0]
		} else {
			st.finish(done)
		}
		return writeDeployState(d.StateFile, st)
	}
	if cur.OutPath == t.Out && cur.Status == "done" {
		return nil // deployed; whatever changed since is someone's doing
	}
	if failedHere && !force && !(st.Retry && d.now().Sub(cur.EndedAt) >= RetryAfter) {
		return nil
	}
	return d.start(t)
}

func (d *Deployer) start(t Target) error {
	_, _ = d.run("systemctl", "reset-failed", DeployUnit)
	args := []string{"--unit=" + DeployUnit, "--description=Deploy the fleet's system for this machine",
		"--service-type=exec", "--setenv=PATH=" + os.Getenv("PATH")}
	if v := os.Getenv("LOCALE_ARCHIVE"); v != "" {
		args = append(args, "--setenv=LOCALE_ARCHIVE="+v)
	}
	args = append(args, "--", d.Exe, "deploy", "--host="+d.Host, "--out="+t.Out, "--commit="+t.Commit,
		"--message="+t.Message, "--operation="+d.Operation, "--state="+d.StateFile)
	if _, err := d.run("systemd-run", args...); err != nil {
		return fmt.Errorf("starting the deploy: %w", err)
	}
	return nil
}

// View is the deployer's part of a report, in the shape comin's had.
func (d *Deployer) View() (*Comin, []Deployment) {
	d.mu.Lock()
	d.retireComin() // also before the hub names a system
	t := d.target
	d.mu.Unlock()
	st := ReadDeployState(d.StateFile)
	active := d.unitActive()
	c := &Comin{Deployment: st.Current}
	if t != nil {
		c.Fetched = t.Commit
	}
	if st.Current.Commit != "" {
		c.Generation = Generation{Commit: st.Current.Commit, Message: st.Current.Message,
			BuildStatus: "built", StartedAt: st.Current.StartedAt, OutPath: st.Current.OutPath}
	}
	if st.Current.Status == "running" {
		if active && st.Step == "download" {
			c.Generation.BuildStatus = "downloading"
		} else if active {
			c.Deploying = true
		}
	}
	history := st.History
	if history == nil {
		history = []Deployment{}
	}
	return c, history
}

// RunDeploy is `vex deploy`, in the deploy unit: fetch t from the caches
// the machine trusts, make it the system profile and switch to it.
// Progress goes to log (the unit's journal) and the state file.
func RunDeploy(t Target, host, operation, stateFile string, log io.Writer, runCmd func(log io.Writer, name string, args ...string) error, now func() time.Time) error {
	if err := t.Check(host); err != nil {
		return err
	}
	if operation != "switch" && operation != "boot" {
		return fmt.Errorf("operation is switch or boot, not %q", operation)
	}
	if runCmd == nil {
		runCmd = runLogged
	}
	st := ReadDeployState(stateFile)
	st.Current = Deployment{Commit: t.Commit, Message: t.Message, Status: "running", Operation: operation,
		StartedAt: now(), OutPath: t.Out}
	st.Step, st.Retry = "download", false
	if err := writeDeployState(stateFile, st); err != nil {
		return err
	}
	fail := func(retry bool, err error) error {
		st.Current.Status, st.Current.Error, st.Current.EndedAt = "failed", err.Error(), now()
		st.Retry = retry
		st.finish(st.Current)
		_ = writeDeployState(stateFile, st)
		fmt.Fprintf(log, "deploy of %s failed: %v\n", short(t.Commit), err)
		return err
	}
	fmt.Fprintf(log, "deploying %s: fetching %s\n", short(t.Commit), t.Out)
	if err := runCmd(log, "nix-store", "--realise", t.Out); err != nil {
		return fail(true, fmt.Errorf("fetching the system from the server's cache: %w", err))
	}
	st.Step = "switch"
	if err := writeDeployState(stateFile, st); err != nil {
		return err
	}
	if err := runCmd(log, "nix-env", "--profile", "/nix/var/nix/profiles/system", "--set", t.Out); err != nil {
		return fail(false, fmt.Errorf("setting the system profile: %w", err))
	}
	fmt.Fprintf(log, "%s: switch-to-configuration %s\n", short(t.Commit), operation)
	if err := runCmd(log, t.Out+"/bin/switch-to-configuration", operation); err != nil {
		return fail(false, fmt.Errorf("switch-to-configuration %s: %w", operation, err))
	}
	st.Current.Status, st.Current.EndedAt = "done", now()
	st.finish(st.Current)
	if err := writeDeployState(stateFile, st); err != nil {
		return err
	}
	fmt.Fprintf(log, "deployed %s\n", short(t.Commit))
	return nil
}

// runLogged runs a command with its output in log; its error carries the
// output's last line.
func runLogged(log io.Writer, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	var tail lastLines
	w := io.MultiWriter(log, &tail)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		if line := tail.last(); line != "" {
			return errors.New(line)
		}
		return err
	}
	return nil
}

type lastLines struct{ buf bytes.Buffer }

func (l *lastLines) Write(p []byte) (int, error) {
	l.buf.Write(p)
	if l.buf.Len() > 8192 {
		b := l.buf.Bytes()[l.buf.Len()-4096:]
		l.buf = *bytes.NewBuffer(append([]byte(nil), b...))
	}
	return len(p), nil
}

func (l *lastLines) last() string {
	last := ""
	sc := bufio.NewScanner(bytes.NewReader(l.buf.Bytes()))
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			last = s
		}
	}
	return last
}

func short(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

// ParseDeployLog shortens `journalctl -o short-iso` lines of the deploy
// unit to "15:04:05 msg".
func ParseDeployLog(out []byte) []string {
	lines := []string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		f := strings.SplitN(line, " ", 3)
		if len(f) < 3 {
			continue
		}
		stamp, rest := f[0], f[2]
		t, err := time.Parse("2006-01-02T15:04:05-0700", stamp)
		if err != nil {
			if t, err = time.Parse(time.RFC3339, stamp); err != nil {
				continue // "-- Boot …" and the like
			}
		}
		if _, msg, ok := strings.Cut(rest, ": "); ok {
			rest = msg
		}
		lines = append(lines, t.UTC().Format("15:04:05")+" "+rest)
	}
	return lines
}
