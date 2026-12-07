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
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		var cmd tea.Cmd
		h.m, cmd = h.update(msg)
		if cmd != nil {
			if done, ok := cmd().(editDoneMsg); ok {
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

func TestToggleModule(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right") // desk, Modules, focus the host
	s := h.screen(t)
	for _, want := range []string{"NixOS modules on desk", "● tailscale", `{"authKeyFile": "/run/k"}`, "○ server", "Home modules for ada", "● git"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	// The first module row is selected; find which and toggle it.
	row, _ := h.m.selectedModule()
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "Turn "+row.module.Name) {
		t.Fatalf("no confirmation:\n%s", s)
	}
	h.press("n")
	if len(h.edits) != 0 {
		t.Fatal("declined, but an edit was sent")
	}
	h.press("space", "y")
	if len(h.edits) != 1 || h.edits[0].Target.Name != "desk" || h.edits[0].Module != row.module.Name {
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

func TestSetOption(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2", "right")
	for i := 0; i < 10; i++ { // to tailscale
		if row, _ := h.m.selectedModule(); row.module.Name == "tailscale" {
			break
		}
		h.press("down")
	}
	h.press("e")
	for _, r := range "authKeyFile=/run/agenix/ts" {
		h.press(string(r))
	}
	h.press("enter")
	if len(h.edits) != 1 {
		t.Fatalf("edits: %+v", h.edits)
	}
	e := h.edits[0]
	if e.Op != "set" || e.Module != "tailscale" || strings.Join(e.Path, ".") != "authKeyFile" || e.Value != "/run/agenix/ts" {
		t.Fatalf("edit: %+v", e)
	}
}

func TestReadOnlyForOthersHosts(t *testing.T) {
	sam := &access.Person{Name: "sam", Hosts: []string{"server"}}
	h := newHarness(t, sam)
	h.press("down", "2", "right", "space")
	if s := h.screen(t); !strings.Contains(s, "sam may not change desk") || len(h.edits) != 0 {
		t.Fatalf("a read-only host was changed:\n%s", s)
	}
}

func TestSmallTerminal(t *testing.T) {
	h := newHarness(t, admin)
	h.m, _ = h.update(tea.WindowSizeMsg{Width: 50, Height: 10})
	if s := h.m.View(); !strings.Contains(s, "at least 70×16") {
		t.Fatal(s)
	}
}

func TestAgentIsNotListed(t *testing.T) {
	h := newHarness(t, admin)
	h.press("down", "2")
	if s := h.screen(t); strings.Contains(s, "agent") {
		t.Fatalf("the agent is listed:\n%s", s)
	}
}

func TestTurningOnAsksForRequiredOptions(t *testing.T) {
	h := newHarness(t, admin)
	h.m.snap.Catalog.Modules["niri"].Options.Set("required", []any{"output", "scale"})
	h.press("down", "2", "right")
	for i := 0; i < 10; i++ {
		if row, _ := h.m.selectedModule(); row.module.Name == "niri" {
			break
		}
		h.press("down")
	}
	h.press("space")
	if s := h.screen(t); !strings.Contains(s, "niri on user ada needs output= scale=") || h.m.confirm != nil {
		t.Fatalf("no prompt for the required options:\n%s", s)
	}
	for _, k := range []string{"esc", "space"} {
		h.press(k)
	}
	h.m.input.text = []rune(`output="DP 1" scale=2`)
	h.press("enter")
	if len(h.edits) != 1 {
		t.Fatalf("edits: %+v", h.edits)
	}
	e := h.edits[0]
	opts, _ := e.Value.(*jsonx.Object)
	if e.Op != "add" || e.Module != "niri" || e.Target.Kind != "user" || opts == nil || opts.String("output") != "DP 1" {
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
