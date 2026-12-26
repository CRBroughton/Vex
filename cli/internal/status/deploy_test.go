package status

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	sysA = "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixos-system-pi-25.05.20261201.abcdef0"
	sysB = "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-nixos-system-pi-25.05.20261208.1234567"
)

func TestTargetCheck(t *testing.T) {
	good := Target{Commit: "3741c75732af7f06f8b112bf2150da554210352a", Out: sysA}
	if err := good.Check("pi"); err != nil {
		t.Fatal(err)
	}
	for name, tg := range map[string]Target{
		"another machine's": {Commit: good.Commit, Out: sysA},
		"not a system":      {Commit: good.Commit, Out: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bash-5.2"},
		"outside the store": {Commit: good.Commit, Out: "/tmp/nixos-system-pi-1"},
		"a path in it":      {Commit: good.Commit, Out: sysA + "/../x"},
		"not a commit":      {Commit: "main; reboot", Out: sysA},
	} {
		host := "pi"
		if name == "another machine's" {
			host = "p"
		}
		if err := tg.Check(host); err == nil {
			t.Errorf("%s: accepted %+v", name, tg)
		}
	}
}

// fakeMachine stands in for systemctl, comin and systemd-run.
type fakeMachine struct {
	running     string
	unitActive  bool
	cominActive bool
	cominBusy   bool
	calls       []string
}

func (m *fakeMachine) run(name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	m.calls = append(m.calls, call)
	switch {
	case call == "systemctl is-active --quiet "+DeployUnit:
		if m.unitActive {
			return nil, nil
		}
		return nil, errors.New("inactive")
	case call == "systemctl is-active --quiet comin.service":
		if m.cominActive {
			return nil, nil
		}
		return nil, errors.New("inactive")
	case call == "systemctl stop comin.service":
		m.cominActive = false
	case name == "systemd-run":
		m.unitActive = true
	}
	return nil, nil
}

func (m *fakeMachine) started() int {
	n := 0
	for _, c := range m.calls {
		if strings.HasPrefix(c, "systemd-run ") {
			n++
		}
	}
	return n
}

func newDeployer(t *testing.T, m *fakeMachine, clock *time.Time) *Deployer {
	return &Deployer{Host: "pi", Operation: "switch", StateFile: filepath.Join(t.TempDir(), "deploy.json"),
		Exe: "/nix/store/x-vex/bin/vex", Run: m.run, Running: func() string { return m.running },
		CominSwitching: func() bool { return m.cominBusy }, Now: func() time.Time { return *clock }}
}

func TestDeployerDeploysWhatTheHubNames(t *testing.T) {
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	m := &fakeMachine{running: sysA}
	d := newDeployer(t, m, &clock)
	want := Target{Commit: "2222222222222222222222222222222222222222", Message: "add syncthing", Out: sysB}

	if err := d.Want(want); err != nil {
		t.Fatal(err)
	}
	if m.started() != 1 {
		t.Fatalf("not started: %v", m.calls)
	}
	last := m.calls[len(m.calls)-1]
	for _, arg := range []string{"--unit=" + DeployUnit, "-- /nix/store/x-vex/bin/vex deploy", "--host=pi", "--out=" + sysB,
		"--commit=" + want.Commit, "--operation=switch", "--state=" + d.StateFile} {
		if !strings.Contains(last, arg) {
			t.Errorf("%q missing from %s", arg, last)
		}
	}
	// Under way: nothing more until it is over.
	if err := d.Want(want); err != nil || m.started() != 1 {
		t.Fatalf("started twice: %v %v", err, m.calls)
	}
}

func TestDeployerRecordsWhatAlreadyRuns(t *testing.T) {
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	m := &fakeMachine{running: sysA}
	d := newDeployer(t, m, &clock)
	// Installed with this system, or a commit that changes nothing here.
	for _, rev := range []string{"1111111111111111111111111111111111111111", "3333333333333333333333333333333333333333"} {
		if err := d.Want(Target{Commit: rev, Out: sysA}); err != nil {
			t.Fatal(err)
		}
	}
	if m.started() != 0 {
		t.Fatalf("deployed what runs: %v", m.calls)
	}
	st := ReadDeployState(d.StateFile)
	if st.Current.Commit != "3333333333333333333333333333333333333333" || st.Current.Status != "done" || len(st.History) != 1 {
		t.Fatalf("state: %+v", st)
	}
	c, history := d.View()
	if c.Deployment.Commit != st.Current.Commit || len(history) != 1 || c.Deploying {
		t.Fatalf("view: %+v %+v", c, history)
	}
}

func TestDeployerRetries(t *testing.T) {
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	m := &fakeMachine{running: sysA}
	d := newDeployer(t, m, &clock)
	want := Target{Commit: "2222222222222222222222222222222222222222", Out: sysB}
	fail := func(retry bool) {
		st := ReadDeployState(d.StateFile)
		st.finish(Deployment{Commit: want.Commit, Status: "failed", Error: "x", EndedAt: clock, OutPath: sysB})
		st.Retry = retry
		if err := writeDeployState(d.StateFile, st); err != nil {
			t.Fatal(err)
		}
		m.unitActive = false
	}

	// A switch that failed is not tried again on its own...
	fail(false)
	clock = clock.Add(time.Hour)
	_ = d.Want(want)
	if m.started() != 0 {
		t.Fatalf("a failed switch tried again: %v", m.calls)
	}
	// ...only when asked (deploy now).
	if err := d.Force(); err != nil || m.started() != 1 {
		t.Fatalf("deploy now: %v %v", err, m.calls)
	}

	// A fetch that failed is, after a while.
	fail(true)
	_ = d.Want(want)
	if m.started() != 1 {
		t.Fatal("tried again at once")
	}
	clock = clock.Add(RetryAfter)
	_ = d.Want(want)
	if m.started() != 2 {
		t.Fatalf("not tried again: %v", m.calls)
	}

	// A deploy the machine went down in the middle of: failed, tried again.
	st := ReadDeployState(d.StateFile)
	st.Current = Deployment{Commit: want.Commit, Status: "running", OutPath: sysB, StartedAt: clock}
	_ = writeDeployState(d.StateFile, st)
	m.unitActive = false
	_ = d.Want(want)
	st = ReadDeployState(d.StateFile)
	if st.Current.Status != "failed" || !strings.HasPrefix(st.Current.Error, "interrupted") || !st.Retry {
		t.Fatalf("state: %+v", st.Current)
	}
}

func TestDeployerRetiresComin(t *testing.T) {
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	m := &fakeMachine{running: sysA, cominActive: true, cominBusy: true}
	d := newDeployer(t, m, &clock)
	want := Target{Commit: "2222222222222222222222222222222222222222", Out: sysB}

	// comin is switching (to this agent, say): it is left to finish.
	_ = d.Want(want)
	if m.started() != 0 || !m.cominActive {
		t.Fatalf("comin cut short: %v", m.calls)
	}
	m.cominBusy = false
	_ = d.Want(want)
	if m.cominActive || m.started() != 1 {
		t.Fatalf("comin not stopped, or nothing deployed: %v", m.calls)
	}
	if !strings.Contains(strings.Join(m.calls, "\n"), "systemctl reset-failed comin.service") {
		t.Fatalf("comin left failed: %v", m.calls)
	}
}

func TestDeployerRefusesAnotherMachinesSystem(t *testing.T) {
	clock := time.Now()
	m := &fakeMachine{running: sysA}
	d := newDeployer(t, m, &clock)
	d.Host = "nas"
	if err := d.Want(Target{Commit: "2222222", Out: sysB}); err == nil || m.started() != 0 {
		t.Fatalf("deployed pi's system on nas: %v %v", err, m.calls)
	}
}

func TestRunDeploy(t *testing.T) {
	clock := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	now := func() time.Time { clock = clock.Add(time.Second); return clock }
	want := Target{Commit: "2222222222222222222222222222222222222222", Message: "add syncthing", Out: sysB}
	state := filepath.Join(t.TempDir(), "deploy.json")
	var ran []string
	failOn := ""
	cmd := func(log io.Writer, name string, args ...string) error {
		call := name + " " + strings.Join(args, " ")
		ran = append(ran, call)
		if failOn != "" && strings.HasPrefix(call, failOn) {
			return errors.New("boom")
		}
		return nil
	}

	if err := RunDeploy(want, "pi", "switch", state, io.Discard, cmd, now); err != nil {
		t.Fatal(err)
	}
	wantRan := []string{
		"nix-store --realise " + sysB,
		"nix-env --profile /nix/var/nix/profiles/system --set " + sysB,
		sysB + "/bin/switch-to-configuration switch",
	}
	if strings.Join(ran, "\n") != strings.Join(wantRan, "\n") {
		t.Fatalf("ran:\n%s", strings.Join(ran, "\n"))
	}
	st := ReadDeployState(state)
	if st.Current.Status != "done" || st.Current.Message != "add syncthing" || len(st.History) != 1 {
		t.Fatalf("state: %+v", st)
	}

	// The cache out of reach: tried again later.
	failOn = "nix-store"
	if err := RunDeploy(want, "pi", "switch", state, io.Discard, cmd, now); err == nil {
		t.Fatal("no error")
	}
	st = ReadDeployState(state)
	if st.Current.Status != "failed" || !st.Retry || st.Step != "download" || !strings.Contains(st.Current.Error, "cache") {
		t.Fatalf("state: %+v", st)
	}
	// A switch that fails: not.
	failOn = sysB + "/bin/switch-to-configuration"
	_ = RunDeploy(want, "pi", "switch", state, io.Discard, cmd, now)
	st = ReadDeployState(state)
	if st.Current.Status != "failed" || st.Retry || st.Step != "switch" || len(st.History) != 3 {
		t.Fatalf("state: %+v", st)
	}

	// Nothing runs for another machine's system, or an unknown operation.
	ran = nil
	if RunDeploy(want, "nas", "switch", state, io.Discard, cmd, now) == nil ||
		RunDeploy(want, "pi", "test; reboot", state, io.Discard, cmd, now) == nil || len(ran) != 0 {
		t.Fatalf("ran: %v", ran)
	}
}

func TestDeployerView(t *testing.T) {
	clock := time.Now()
	m := &fakeMachine{running: sysA, unitActive: true}
	d := newDeployer(t, m, &clock)
	st := DeployState{Current: Deployment{Commit: "2222222", Status: "running", OutPath: sysB}, Step: "download"}
	_ = writeDeployState(d.StateFile, st)
	c, _ := d.View()
	if c.Generation.BuildStatus != "downloading" || c.Deploying {
		t.Fatalf("downloading: %+v", c)
	}
	st.Step = "switch"
	_ = writeDeployState(d.StateFile, st)
	if c, _ = d.View(); !c.Deploying || c.Generation.BuildStatus != "built" {
		t.Fatalf("switching: %+v", c)
	}
	r := &Report{Comin: c}
	if !r.Busy() {
		t.Fatal("not busy")
	}
}

func TestParseDeployLog(t *testing.T) {
	out := "-- Boot 9def --\n" +
		"2026-12-10T08:00:01+0000 pi vex[812]: deploying 2222222: fetching /nix/store/b-nixos-system-pi\n" +
		"2026-12-10T08:00:09+0000 pi systemd[1]: Started vex-deploy.service.\n"
	got := ParseDeployLog([]byte(out))
	if len(got) != 2 || got[0] != "08:00:01 deploying 2222222: fetching /nix/store/b-nixos-system-pi" ||
		got[1] != "08:00:09 Started vex-deploy.service." {
		t.Fatalf("%q", got)
	}
}
