package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// Day-2 operations on the hosts side:
//   - H holds the selected machine at what it runs, or releases it;
//   - b on a History row rolls the machine back to that deployment;
//   - R asks the server to build again;
//   - E shows its errors in full;
//   - c lists the fleet's commits, where R reverts one.

type commitList struct {
	list   []hub.Commit
	cursor int
}

type opsDoneMsg struct {
	what string
	resp hub.EditResponse
	err  error
}

func (m Model) sendOps(req hub.OpsRequest, what string) (tea.Model, tea.Cmd) {
	if m.busy {
		m.flash, m.flashErr = "one change at a time; the last one is still on its way", true
		return m, nil
	}
	m.busy = true
	m.flash, m.flashErr = what+"...", false
	send := m.deps.Ops
	return m, func() tea.Msg {
		resp, err := send(req)
		return opsDoneMsg{what: what, resp: resp, err: err}
	}
}

func (m Model) opsDone(msg opsDoneMsg) Model {
	m.busy = false
	if msg.err != nil {
		m.flash, m.flashErr = msg.err.Error(), true
	} else {
		m.flash, m.flashErr = msg.what, false
		if msg.resp.Rev != "" {
			m.flash += " (" + fleetview.Short(msg.resp.Rev) + "): the server builds it, then the machine deploys it"
		}
		if msg.resp.Message != "" {
			m.flash += "; " + msg.resp.Message
		}
	}
	m.snap = m.deps.Load()
	return m
}

// opsKey handles the day-2 keys on the hosts side; false: not one of them.
func (m Model) opsKey(key string) (tea.Model, tea.Cmd, bool) {
	if m.deps.Ops == nil {
		return m, nil, false
	}
	h := m.selected()
	switch key {
	case "c":
		m.commits = &commitList{list: m.deps.Commits()}
		return m, nil, true
	case "E":
		if h != nil {
			m.errors = true
		}
		return m, nil, true
	case "R":
		if !m.admin() && (h == nil || m.deps.Person.CanEdit(hostTarget(h)) != nil) {
			m.flash, m.flashErr = "only admins and a machine's people ask for builds", true
			return m, nil, true
		}
		m.confirm = &pending{question: "Build the newest commit again (after a build failed for a passing reason)?",
			ops: &hub.OpsRequest{Op: "retry"}, opsWhat: "the server builds again"}
		return m, nil, true
	case "H":
		if h == nil {
			return m, nil, true
		}
		if err := m.deps.Person.CanEdit(hostTarget(h)); err != nil {
			m.flash, m.flashErr = err.Error(), true
			return m, nil, true
		}
		if h.Pin != nil {
			m.confirm = &pending{question: fmt.Sprintf("Release %s to the newest commit (%s)?", h.Name, fleetview.Short(m.snap.View.Main)),
				ops: &hub.OpsRequest{Op: "release", Host: h.Name}, opsWhat: h.Name + " released"}
			return m, nil, true
		}
		if h.Deployed == "" {
			m.flash, m.flashErr = h.Name+" has not reported what it runs yet", true
			return m, nil, true
		}
		m.confirm = &pending{question: fmt.Sprintf("Hold %s at %s? It stays there while the fleet moves on, until released (H).", h.Name, fleetview.Short(h.Deployed)),
			ops: &hub.OpsRequest{Op: "hold", Host: h.Name, Rev: h.Deployed}, opsWhat: h.Name + " held"}
		return m, nil, true
	case "b":
		if h == nil || m.tab != tabHistory {
			return m, nil, false
		}
		if err := m.deps.Person.CanEdit(hostTarget(h)); err != nil {
			m.flash, m.flashErr = err.Error(), true
			return m, nil, true
		}
		ds := deployments(h)
		if m.focus != focusMain || m.histSel >= len(ds) {
			m.flash, m.flashErr = "select a deployment first (→, then ↑↓)", true
			return m, nil, true
		}
		d := ds[m.histSel]
		rev := hub.RunsCommit(d.Commit, d.Message)
		if rev == h.Deployed {
			m.flash, m.flashErr = h.Name+" runs "+fleetview.Short(rev)+" already", true
			return m, nil, true
		}
		subject := m.snap.View.Message(rev)
		if subject == "" && hub.RunsCommit(d.Commit, d.Message) == d.Commit {
			subject = d.Message
		}
		m.confirm = &pending{question: fmt.Sprintf("Roll %s back to %s %s? It stays there until released (H).", h.Name, fleetview.Short(rev), subject),
			ops: &hub.OpsRequest{Op: "rollback", Host: h.Name, Rev: rev, From: h.Deployed}, opsWhat: h.Name + " rolled back"}
		return m, nil, true
	}
	return m, nil, false
}

func hostTarget(h *fleetview.Host) fleet.Target { return fleet.Target{Kind: "host", Name: h.Name} }

// deployments are the host's deployments, newest first.
func deployments(h *fleetview.Host) []status.Deployment {
	r := h.LatestReport()
	if r == nil {
		return nil
	}
	return r.History
}

func (m Model) commitsKey(key string) (tea.Model, tea.Cmd) {
	c := m.commits
	switch key {
	case "esc", "q", "c":
		m.commits = nil
	case "up", "k":
		c.cursor = max(0, c.cursor-1)
	case "down", "j":
		c.cursor = min(len(c.list)-1, c.cursor+1)
	case "R":
		if len(c.list) == 0 {
			return m, nil
		}
		if !m.admin() {
			m.commits = nil
			m.flash, m.flashErr = "only admins revert fleet commits", true
			return m, nil
		}
		cm := c.list[c.cursor]
		m.commits = nil
		m.confirm = &pending{question: fmt.Sprintf("Revert %s %s, for the whole fleet, as a new commit?", fleetview.Short(cm.Rev), cm.Subject),
			ops: &hub.OpsRequest{Op: "revert", Rev: cm.Rev}, opsWhat: fleetview.Short(cm.Rev) + " reverted"}
	}
	return m, nil
}

func (m Model) commitLines(w int) []string {
	c := m.commits
	if len(c.list) == 0 {
		return []string{dim.Render("no commits to show")}
	}
	pinned := map[string][]string{}
	for _, h := range m.hosts() {
		if h.Pin != nil {
			pinned[h.Pin.Rev] = append(pinned[h.Pin.Rev], h.Name)
		}
	}
	var out []string
	for i, cm := range c.list {
		when := ""
		if m.snap.View != nil {
			when = m.snap.View.Ago(cm.Time)
		}
		line := fleetview.Short(cm.Rev) + "  " + cm.Subject + "  " + dim.Render(cm.Author+", "+when)
		if hs := pinned[cm.Rev]; len(hs) > 0 {
			line += "  " + yellow.Render("held: "+strings.Join(hs, ", "))
		}
		if i == c.cursor {
			line = inverse.Render(fit(" ▸ "+ansi.Strip(line), w))
		} else {
			line = "   " + line
		}
		out = append(out, line)
	}
	return out
}

// errorLines are everything that went wrong on the host, in full.
func (m Model) errorLines(h *fleetview.Host) []string {
	var out []string
	section := func(title, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		out = append(out, red.Render(bold.Render(title)))
		for _, l := range strings.Split(text, "\n") {
			out = append(out, "  "+l)
		}
		out = append(out, "")
	}
	if r := h.LatestReport(); r != nil {
		if c := r.Comin; c != nil {
			if c.Deployment.Status == "failed" {
				section("Deploy of "+fleetview.Short(c.Deployment.Commit)+" failed", c.Deployment.Error)
			}
			section("Evaluation of "+fleetview.Short(c.Generation.Commit)+" failed", c.Generation.EvalError)
			section("Build of "+fleetview.Short(c.Generation.Commit)+" failed (on the machine)", c.Generation.BuildError)
			section("Fetching the fleet repo failed", c.FetchError)
		}
		section("comin is not answering", r.CominError)
		if len(r.FailedUnits) > 0 {
			section("Failed units", strings.Join(r.FailedUnits, "\n"))
		}
	}
	if b := h.Build; b != nil && (b.Result == "failed" || b.Result == "unpublished") {
		section("The server's build of "+fleetview.Short(b.Rev)+" ("+b.Result+")", strings.Join(b.Log, "\n"))
	}
	if len(out) == 0 {
		return []string{green.Render("Nothing has gone wrong on " + h.Name + ".")}
	}
	return out
}

func (m Model) opsKeysHelp() string {
	switch m.tab {
	case tabHistory:
		return "↑↓ select  b roll back to this  H hold/release  E errors  c commits  ? help"
	case tabStatus:
		return "H hold/release  R build again  E errors  c commits  n new machine  p people  ? help"
	}
	return ""
}
