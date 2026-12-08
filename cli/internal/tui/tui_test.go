package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/status"
)

const rev = "95fd700452d08de3158a55a3c66e9388ea4fe25f"

type harness struct {
	m     Model
	edits []fleet.Edit
	fail  error
}

func newHarness(t *testing.T, person *access.Person) *harness {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("hosts/desk/vex.json", `{"host": "desk", "system": "x86_64-linux", "stateVersion": "25.05", "users": ["ada"], "modules": {"agent": {"repo": "r"}, "tailscale": {"authKeyFile": "/run/k"}}}`)
	write("hosts/server/vex.json", `{"host": "server", "system": "x86_64-linux", "stateVersion": "25.05", "modules": {}}`)
	write("users/ada/vex.json", `{"modules": {"git": {}}}`)
	f, err := fleet.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load("../fleet/testdata/modules", "../../../schema")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	view := &fleetview.View{
		Now:      now,
		Main:     rev,
		Messages: map[string]string{rev: "✨ feat: add git"},
		Builder:  &hub.Builder{CheckedAt: now.Add(-10 * time.Second)},
		Hosts: []*fleetview.Host{
			{Name: "server", State: fleetview.Failed, Summary: "deploy of 95fd700 failed: switch-to-configuration exited 4",
				Report: &hub.Stored{ReceivedAt: now, Report: &status.Report{Host: "server", Uptime: 4000,
					Comin: &status.Comin{Branch: "built/server", Deployment: status.Deployment{Commit: rev, Status: "failed", Error: "switch-to-configuration exited 4\nNetworkManager-wait-online.service failed"}},
					Log:   []string{"21:22:13 nix: running switch", "21:22:14 ERROR deployer: switch failed"}}}},
			{Name: "desk", State: fleetview.OK, Summary: "up to date at 95fd700", Deployed: rev,
				Report: &hub.Stored{ReceivedAt: now, Report: &status.Report{Host: "desk", Uptime: 90000,
					Comin:   &status.Comin{Branch: "built/desk", Deployment: status.Deployment{Commit: rev, Status: "done", Operation: "switch"}},
					History: []status.Deployment{{Commit: rev, Status: "done", Operation: "switch", Message: "✨ feat: add git"}}}}},
		},
		Events: []hub.Event{{Time: now, Host: "desk", Level: "ok", Text: "deployed 95fd700 (add git)"}},
	}
	h := &harness{}
	h.m = New(Deps{
		Person: person,
		Load:   func() Snapshot { return Snapshot{View: view, Fleet: f, Catalog: cat} },
		Edit: func(e fleet.Edit) (string, error) {
			h.edits = append(h.edits, e)
			return "abcdef1234", h.fail
		},
	})
	h.m, _ = h.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	return h
}

func (h *harness) update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := h.m.Update(msg)
	return m.(Model), cmd
}

// press sends keys; commands they return (edits) run to completion.
func (h *harness) press(keys ...string) {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "backspace":
			msg = tea.KeyMsg{Type: tea.KeyBackspace}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		var cmd tea.Cmd
		h.m, cmd = h.update(msg)
		if cmd != nil {
			switch done := cmd().(type) {
			case editDoneMsg, probeDoneMsg, joinStartedMsg, peopleDoneMsg, opsDoneMsg, updatesDoneMsg, actionDoneMsg:
				h.m, _ = h.update(done)
			}
		}
	}
}

func (h *harness) screen(t *testing.T) string {
	t.Helper()
	out := h.m.View()
	for i, line := range strings.Split(out, "\n") {
		if w := lipgloss.Width(line); w > h.m.w {
			t.Fatalf("line %d is %d wide on a %d-wide terminal: %q", i, w, h.m.w, ansi.Strip(line))
		}
	}
	if n := strings.Count(out, "\n") + 1; n > h.m.h {
		t.Fatalf("%d lines on a %d-high terminal", n, h.m.h)
	}
	return ansi.Strip(out)
}

var admin = &access.Person{Name: "ada", Hosts: []string{"*"}}

func TestOverview(t *testing.T) {
	h := newHarness(t, admin)
	s := h.screen(t)
	for _, want := range []string{
		"Fleet", "main  95fd700 ✨ feat: add git", "build idle", "2 hosts  ✗1 ●1",
		"✗ server", "● desk", "server  Status │ Modules │ Log │ History",
		"✗ deploy of 95fd700 failed: switch-to-configuration exited 4",
		"NetworkManager-wait-online.service failed", // the full error, in the status tab
		"Activity", "desk", "deployed 95fd700 (add git)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
}

func TestNavigateAndTabs(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down")
	if s := h.screen(t); !strings.Contains(s, "desk  Status") || !strings.Contains(s, "up to date at 95fd700") {
		t.Fatalf("down should select desk:\n%s", s)
	}
	h.press("4")
	if s := h.screen(t); !strings.Contains(s, "✓ 95fd700  switch") {
		t.Fatalf("history tab:\n%s", s)
	}
	h.press("k", "3")
	if s := h.screen(t); !strings.Contains(s, "ERROR deployer: switch failed") {
		t.Fatalf("log tab of server:\n%s", s)
	}
	h.press("?")
	if s := h.screen(t); !strings.Contains(s, "Vex fleet dashboard") {
		t.Fatalf("help:\n%s", s)
	}
}

// selectModule moves the selection to a module on the Modules tab.
func (h *harness) selectModule(t *testing.T, name string) {
	t.Helper()
	h.m.modSel = 0
	for i := 0; i < 20; i++ {
		if row, ok := h.m.selectedModule(); ok && row.entry.Module.Name == name {
			return
		}
		h.press("down")
	}
	t.Fatalf("no module %s", name)
}

func TestModulesOfAMachine(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right") // desk, Modules, focus the host
	s := h.screen(t)
	for _, want := range []string{
		"Modules on desk (user ada)",
		"★ git", "ada's default",
		"○ niri", "○ server",
		"● tailscale", `{"authKeyFile": "/run/k"}`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "Home modules") || strings.Contains(s, "agent") {
		t.Fatalf("old sections or the agent:\n%s", s)
	}
}

func TestToggleOnTheMachine(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	h.selectModule(t, "tailscale")
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "Turn tailscale off for desk?") {
		t.Fatalf("no confirmation:\n%s", s)
	}
	h.press("n")
	if len(h.edits) != 0 {
		t.Fatal("declined, but an edit was sent")
	}
	h.press("space", "y")
	if len(h.edits) != 1 || h.edits[0].Op != "remove" || h.edits[0].Target != (fleet.Target{Kind: "host", Name: "desk"}) {
		t.Fatalf("edits: %+v", h.edits)
	}
	if s := h.screen(t); !strings.Contains(s, "(abcdef1): the server builds it, then desk deploys it") {
		t.Fatalf("no confirmation of the push:\n%s", s)
	}
	h.fail = errors.New("hub said no")
	h.press("space", "y")
	if s := h.screen(t); !strings.Contains(s, "hub said no") {
		t.Fatalf("error not shown:\n%s", s)
	}
}

func TestDefaultsAskWhere(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	h.selectModule(t, "git")
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "Turn git off:  [t] this machine only   [a] all of ada's machines") {
		t.Fatalf("no choice:\n%s", s)
	}
	h.press("esc")
	if len(h.edits) != 0 || h.m.choose != nil {
		t.Fatal("cancelled, but an edit was sent")
	}
	h.press("space", "t")
	h.press("space", "a")
	want := []fleet.Target{{Kind: "host", Name: "desk"}, {Kind: "user", Name: "ada"}}
	if len(h.edits) != 2 || h.edits[0].Target != want[0] || h.edits[1].Target != want[1] || h.edits[1].Op != "remove" {
		t.Fatalf("edits: %+v", h.edits)
	}
}

func TestSetOption(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	h.selectModule(t, "tailscale")
	h.press("e")
	h.m.input.text = []rune("authKeyFile=/run/agenix/ts")
	h.press("enter")
	// A default: this machine or all of ada's, then option=value.
	h.selectModule(t, "git")
	h.press("e", "a")
	if s := h.screen(t); !strings.Contains(s, "git on all of ada's machines: option=value") {
		t.Fatalf("no prompt:\n%s", s)
	}
	h.m.input.text = []rune("userEmail=ada@example.com")
	h.press("enter")
	if len(h.edits) != 2 {
		t.Fatalf("edits: %+v", h.edits)
	}
	e := h.edits[0]
	if e.Op != "set" || e.Module != "tailscale" || e.Target.Name != "desk" || strings.Join(e.Path, ".") != "authKeyFile" || e.Value != "/run/agenix/ts" {
		t.Fatalf("edit: %+v", e)
	}
	if e := h.edits[1]; e.Op != "set" || e.Target != (fleet.Target{Kind: "user", Name: "ada"}) || e.Value != "ada@example.com" {
		t.Fatalf("edit: %+v", e)
	}
}

func TestReadOnlyForOthersHosts(t *testing.T) {
	sam := &access.Person{Name: "sam", Hosts: []string{"server"}}
	h := newHarness(t, sam)
	h.press("down", "2", "right")
	h.selectModule(t, "tailscale")
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "sam may not change desk") {
		t.Fatalf("a read-only host was offered:\n%s", s)
	}
	h.selectModule(t, "git")
	h.press("space", "a")
	if len(h.edits) != 0 {
		t.Fatalf("a read-only user was changed: %+v", h.edits)
	}
}

func TestSmallTerminal(t *testing.T) {
	h := newHarness(t, admin)
	h.m, _ = h.update(tea.WindowSizeMsg{Width: 50, Height: 10})
	if s := h.m.View(); !strings.Contains(s, "at least 70×16") {
		t.Fatal(s)
	}
}

func TestTurningOnAsksForRequiredOptions(t *testing.T) {
	h := newHarness(t, admin)
	h.m.snap.Catalog.Modules["niri"].Options.Set("required", []any{"output", "scale"})
	h.press("down", "2", "right")
	h.selectModule(t, "niri")
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "Turn niri on:  [t] this machine only   [a] all of ada's machines") {
		t.Fatalf("no choice:\n%s", s)
	}
	h.press("t")
	if s := h.screen(t); !strings.Contains(s, "niri for desk needs output= scale=") || h.m.confirm != nil {
		t.Fatalf("no prompt for the required options:\n%s", s)
	}
	h.m.input.text = []rune(`output="DP 1" scale=2`)
	h.press("enter")
	if len(h.edits) != 1 {
		t.Fatalf("edits: %+v", h.edits)
	}
	e := h.edits[0]
	opts, _ := e.Value.(*jsonx.Object)
	if e.Op != "add" || e.Module != "niri" || e.Target != (fleet.Target{Kind: "host", Name: "desk"}) || opts == nil || opts.String("output") != "DP 1" {
		t.Fatalf("edit: %+v %s", e, compact(e.Value))
	}
	if v, _ := opts.Get("scale"); fmt.Sprint(v) != "2" {
		t.Fatalf("scale: %v", v)
	}
}
func TestRequiredPrompt(t *testing.T) {
	h := newHarness(t, admin)
	if got := required(h.m.snap.Catalog.Modules["agent"]); len(got) != 1 || got[0] != "repo" {
		t.Fatalf("required: %v", got)
	}
	words, err := splitWords(`userName="Ada Lovelace" userEmail=ada@example.com`)
	if err != nil || len(words) != 2 || words[0] != "userName=Ada Lovelace" {
		t.Fatalf("splitWords: %q %v", words, err)
	}
	if _, err := splitWords(`userName="Ada`); err == nil {
		t.Fatal("unclosed quote accepted")
	}
}

func TestSpinnerWhileBusy(t *testing.T) {
	h := newHarness(t, admin)
	desk := h.m.snap.View.Hosts[1]
	if _, cmd := h.m.spin(); cmd != nil {
		t.Fatal("a spinner with no busy host")
	}

	desk.State, desk.Summary = fleetview.Busy, "switching to 95fd700"
	var cmd tea.Cmd
	h.m, cmd = h.update(tickMsg(time.Now()))
	if cmd == nil || !h.m.spinning {
		t.Fatal("no spinner for a busy host")
	}
	if s := h.screen(t); !strings.Contains(s, spinFrames[0]+" desk") {
		t.Fatalf("frame 0:\n%s", s)
	}
	h.m, cmd = h.update(spinMsg{})
	if cmd == nil || !strings.Contains(h.screen(t), spinFrames[1]+" desk") {
		t.Fatal("the spinner did not move")
	}
	// A refresh while spinning does not start a second spinner.
	if m, _ := h.m.spin(); m.spinning != h.m.spinning {
		t.Fatal("spin restarted")
	}

	desk.State = fleetview.OK
	h.m, cmd = h.update(spinMsg{})
	if cmd != nil || h.m.spinning || !strings.Contains(h.screen(t), "● desk") {
		t.Fatal("the spinner kept going once the host was done")
	}
}

func TestModulesFooterFollowsTheSelection(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	for name, want := range map[string]string{
		"git":       "space off: this machine or all of ada's  e set option: same choice",
		"tailscale": "space off  e set option",
		"server":    "space on",
	} {
		h.selectModule(t, name)
		if s := h.screen(t); !strings.Contains(s, want) || !strings.Contains(s, "★ user's default") {
			t.Errorf("%s: footer missing %q:\n%s", name, want, s[strings.LastIndex(s, "\n"):])
		}
	}
}

func TestTurnOnForAllOfTheUsersMachines(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	h.selectModule(t, "niri")
	h.press("space", "a")
	if len(h.edits) != 1 || h.edits[0].Op != "add" || h.edits[0].Target != (fleet.Target{Kind: "user", Name: "ada"}) {
		t.Fatalf("edits: %+v", h.edits)
	}
	// A system module has no user to choose: it asks y/n for the machine.
	h.selectModule(t, "server")
	h.press("space")
	if h.m.choose != nil || h.m.confirm == nil {
		t.Fatal("a system module offered all of ada's machines")
	}
}
