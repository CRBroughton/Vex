package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// Health, reboots and remote actions on the hosts side:
//   - the Status tab shows the machine's health and its actions;
//   - A opens its actions (reboot, restart a service, clean up the store,
//     deploy now), B reboots it;
//   - W sets when machines get warnings (health.json).

type actionMenu struct {
	host   string
	cursor int
	keep   int // gc: generations to keep
	units  *unitPick
}

type unitPick struct {
	filter []rune
	cursor int
}

type actionDoneMsg struct {
	what string
	resp hub.EditResponse
	err  error
}

var menuItems = []string{"reboot", "restart", "gc", "deploy"}

func (m Model) openActions() (tea.Model, tea.Cmd) {
	h := m.selected()
	if h == nil || m.deps.Action == nil {
		return m, nil
	}
	if err := m.deps.Person.CanEdit(hostTarget(h)); err != nil {
		m.flash, m.flashErr = err.Error(), true
		return m, nil
	}
	keep := 5
	if r := h.LatestReport(); r != nil && r.Health != nil && r.Health.Generations > 0 && r.Health.Generations <= keep {
		keep = max(1, r.Health.Generations-1)
	}
	m.actions = &actionMenu{host: h.Name, keep: keep}
	return m, nil
}

// askAction asks before queuing an action; rebooting this server wants its
// name typed, the dashboard runs on it.
func (m Model) askAction(host string, a status.Action) Model {
	req := hub.ActionRequest{Host: host, Action: a}
	if a.Kind == "reboot" && host == m.deps.Server {
		m.typed = &typedConfirm{title: "Reboot " + host, name: host, verb: "reboot it", action: &req, lines: []string{
			host + " runs the hub, the cache and this dashboard.",
			"The dashboard disconnects; " + host + " is back in about a minute.",
		}}
		return m
	}
	q := "Reboot " + host + "?"
	switch a.Kind {
	case "restart":
		q = "Restart " + a.Unit + " on " + host + "?"
	case "gc":
		q = fmt.Sprintf("Clean up the Nix store on %s, keeping %d system generations?", host, a.Keep)
	case "deploy":
		q = "Deploy on " + host + " now (comin fetches the fleet repo straight away)?"
	}
	m.confirm = &pending{question: q, action: &req}
	return m
}

func (m Model) sendAction(req hub.ActionRequest) (tea.Model, tea.Cmd) {
	if m.busy {
		m.flash, m.flashErr = "one change at a time; the last one is still on its way", true
		return m, nil
	}
	m.busy = true
	m.flash, m.flashErr = "sending...", false
	send := m.deps.Action
	what := req.Host + ": " + req.Action.Describe()
	return m, func() tea.Msg {
		resp, err := send(req)
		return actionDoneMsg{what: what, resp: resp, err: err}
	}
}

func (m Model) actionDone(msg actionDoneMsg) Model {
	m.busy = false
	if msg.err != nil {
		m.flash, m.flashErr = msg.err.Error(), true
	} else {
		m.flash, m.flashErr = msg.what, false
		if msg.resp.Message != "" {
			m.flash += ": " + msg.resp.Message
		}
		if msg.resp.Rev != "" {
			m.flash += fmt.Sprintf(" (%.7s)", msg.resp.Rev)
		}
	}
	m.snap = m.deps.Load()
	if m.healthSet != nil && msg.err == nil && m.snap.View != nil {
		m.healthSet.draft = m.snap.View.Health
	}
	return m
}

func (m Model) actionsKey(key string) (tea.Model, tea.Cmd) {
	a := m.actions
	if a.units != nil {
		return m.unitKey(key)
	}
	switch key {
	case "esc", "q", "A":
		m.actions = nil
	case "up", "k":
		a.cursor = max(0, a.cursor-1)
	case "down", "j":
		a.cursor = min(len(menuItems)-1, a.cursor+1)
	case "left", "h", "right", "l":
		if menuItems[a.cursor] == "gc" {
			d := 1
			if key == "left" || key == "h" {
				d = -1
			}
			a.keep = min(max(a.keep+d, 1), 100)
		}
	case "enter", " ":
		switch kind := menuItems[a.cursor]; kind {
		case "restart":
			a.units = &unitPick{}
		case "gc":
			m.actions = nil
			return m.askAction(a.host, status.Action{Kind: "gc", Keep: a.keep}), nil
		default:
			m.actions = nil
			return m.askAction(a.host, status.Action{Kind: kind}), nil
		}
	}
	return m, nil
}

// units are the machine's services matching the filter, failed first.
func (m Model) units() []status.Unit {
	a := m.actions
	var h *fleetview.Host
	for _, x := range m.hosts() {
		if x.Name == a.host {
			h = x
		}
	}
	if h == nil || h.LatestReport() == nil {
		return nil
	}
	f := strings.ToLower(string(a.units.filter))
	var out []status.Unit
	for _, u := range h.LatestReport().Units {
		if strings.Contains(strings.ToLower(u.Name), f) {
			out = append(out, u)
		}
	}
	rank := map[string]int{"failed": 0, "active": 1, "activating": 1}
	slices.SortStableFunc(out, func(x, y status.Unit) int {
		rx, ok := rank[x.Active]
		if !ok {
			rx = 2
		}
		ry, ok := rank[y.Active]
		if !ok {
			ry = 2
		}
		if rx != ry {
			return rx - ry
		}
		return strings.Compare(x.Name, y.Name)
	})
	return out
}

func (m Model) unitKey(key string) (tea.Model, tea.Cmd) {
	a := m.actions
	p := a.units
	list := m.units()
	switch key {
	case "esc":
		a.units = nil
	case "up":
		p.cursor = max(0, p.cursor-1)
	case "down":
		p.cursor = min(len(list)-1, p.cursor+1)
	case "backspace":
		if len(p.filter) > 0 {
			p.filter = p.filter[:len(p.filter)-1]
			p.cursor = 0
		}
	case "enter":
		if len(list) == 0 {
			return m, nil
		}
		u := list[min(p.cursor, len(list)-1)]
		m.actions = nil
		return m.askAction(a.host, status.Action{Kind: "restart", Unit: u.Name}), nil
	default:
		if r := []rune(key); len(r) == 1 {
			p.filter = append(p.filter, r[0])
			p.cursor = 0
		}
	}
	return m, nil
}

func (m Model) actionLines(w, rows int) []string {
	a := m.actions
	if a.units != nil {
		list := m.units()
		out := []string{"Filter: " + string(a.units.filter) + inverse.Render(" "), ""}
		if len(list) == 0 {
			return append(out, dim.Render("no services match (the machine lists them in its report)"))
		}
		start := max(0, min(a.units.cursor-(rows-4)/2, len(list)-(rows-3)))
		for i := start; i < len(list) && len(out) < rows; i++ {
			u := list[i]
			mark := green.Render("●")
			switch u.Active {
			case "failed":
				mark = red.Render("✗")
			case "inactive":
				mark = dim.Render("○")
			}
			line := fmt.Sprintf("%s %-40s %s", mark, u.Name, dim.Render(u.Active))
			if i == a.units.cursor {
				line = inverse.Render(fit(" ▸ "+ansi.Strip(line), w))
			} else {
				line = "   " + line
			}
			out = append(out, line)
		}
		return out
	}
	var h *fleetview.Host
	for _, x := range m.hosts() {
		if x.Name == a.host {
			h = x
		}
	}
	var r *status.Report
	if h != nil {
		r = h.LatestReport()
	}
	var out []string
	for i, kind := range menuItems {
		var label, note string
		switch kind {
		case "reboot":
			label = "Reboot"
			if r != nil && r.NeedsReboot {
				note = yellow.Render("needed: new kernel or boot settings")
			}
		case "restart":
			label, note = "Restart a service…", dim.Render("pick from its services")
		case "gc":
			label = fmt.Sprintf("Clean up the Nix store   keep ◂ %d ▸ generations", a.keep)
			if r != nil && r.Health != nil {
				note = dim.Render(fmt.Sprintf("it has %d", r.Health.Generations))
			}
		case "deploy":
			label, note = "Deploy now", dim.Render("comin fetches straight away")
		}
		line := fmt.Sprintf("%-46s %s", label, note)
		if i == a.cursor {
			line = inverse.Render(fit(" ▸ "+ansi.Strip(line), w))
		} else {
			line = "   " + line
		}
		out = append(out, line)
	}
	out = append(out, "", dim.Render("Each one is asked first, runs within a minute of the machine's next report,"),
		dim.Render("and shows in the activity feed. A machine asleep runs it when it wakes."))
	if h != nil && h.Report != nil && !h.Report.Report.ActionsVerified {
		out = append(out, "", yellow.Render(h.Name+"'s agent cannot check the hub's key yet (an older vex): actions wait until it can."))
	}
	return out
}

// healthLines are the Status tab's Health and Actions sections.
func (m Model) healthLines(h *fleetview.Host, w int) []string {
	v := m.snap.View
	r := h.LatestReport()
	var lines []string
	row := func(label, value string) { lines = append(lines, dim.Render(fit(label, 12))+value) }
	if r != nil && r.Health != nil {
		hl := r.Health
		lines = append(lines, "", bold.Render("Health"))
		warn := func(over bool, s string) string {
			if over {
				return yellow.Render(s)
			}
			return s
		}
		for i, d := range hl.Disks {
			label := ""
			if i == 0 {
				label = "Disk"
			}
			row(label, warn(d.Percent() >= v.Health.DiskPercent, fmt.Sprintf("%-8s %3d%%  %s  %s of %s", d.Mount, d.Percent(), bar(d.Percent()), gb(d.Used), gb(d.Size))))
		}
		if hl.MemTotal > 0 {
			pct := int(hl.MemUsed * 100 / hl.MemTotal)
			mem := fmt.Sprintf("%3d%%  %s  %s of %s", pct, bar(pct), gb(hl.MemUsed), gb(hl.MemTotal))
			if hl.SwapTotal > 0 {
				mem += dim.Render(fmt.Sprintf("   swap %d%%", hl.SwapUsed*100/hl.SwapTotal))
			}
			row("Memory", warn(pct >= v.Health.MemoryPercent, mem))
		}
		row("Load", fmt.Sprintf("%.2f", hl.Load1)+dim.Render(fmt.Sprintf("  (%d cores)", hl.CPUs)))
		row("Generations", warn(hl.Generations > v.Health.Generations, fmt.Sprintf("%d", hl.Generations))+dim.Render("  (A cleans up)"))
		if hl.Kernel != "" {
			k := hl.Booted
			if hl.Kernel != hl.Booted && hl.Booted != "" {
				k = magenta.Render(fmt.Sprintf("%s running, %s after a reboot", hl.Booted, hl.Kernel))
			}
			row("Kernel", k)
		}
	}
	if r != nil && r.NeedsReboot {
		row("Reboot", magenta.Render("needed")+dim.Render("  (B reboots it)"))
	}
	if len(h.Actions) > 0 {
		lines = append(lines, "", bold.Render("Actions"))
		list := h.Actions
		if len(list) > 5 {
			list = list[len(list)-5:]
		}
		for i := len(list) - 1; i >= 0; i-- {
			a := list[i]
			var s string
			switch a.State {
			case "queued":
				s = yellow.Render(m.symbol(fleetview.Busy)+" waiting for "+h.Name) + dim.Render(" (asked "+v.Ago(a.Queued)+")")
			case "sent":
				s = yellow.Render(m.symbol(fleetview.Busy) + " running")
			case "done":
				s = green.Render("✔ "+firstLine(a.Output)) + dim.Render(" "+v.Ago(a.Done))
				if !a.BackAt.IsZero() {
					s += dim.Render(fmt.Sprintf(", back after %s", a.BackAt.Sub(a.Done).Round(1e9)))
				}
			case "failed":
				s = red.Render("✘ " + firstLine(a.Output))
			}
			lines = append(lines, fit(fmt.Sprintf("  %-28s %s ", a.Describe(), dim.Render(a.By+":"))+s, w))
		}
	}
	return lines
}

func bar(pct int) string {
	n := min(max(pct/10, 0), 10)
	return strings.Repeat("▓", n) + dim.Render(strings.Repeat("░", 10-n))
}

func gb(b int64) string { return fmt.Sprintf("%.1f GB", float64(b)/(1<<30)) }

// Health settings (W).

type healthView struct {
	draft hub.HealthSettings
	row   int
}

var healthRows = []string{"disk", "memory", "generations", "server", "workstation", "behind"}

var minuteSteps = []int{5, 10, 15, 30, 60, 120, 180, 360, 720, 1440, 2 * 1440, 3 * 1440, 7 * 1440, 14 * 1440}

func stepMinutes(cur, d int) int {
	i := slices.Index(minuteSteps, cur)
	if i < 0 {
		i = 4
	}
	return minuteSteps[min(max(i+d, 0), len(minuteSteps)-1)]
}

func (m Model) healthKey(key string) (tea.Model, tea.Cmd) {
	hv := m.healthSet
	m.flash = ""
	d := 0
	switch key {
	case "esc", "q", "W":
		if hv.draft != m.snap.View.Health && key != "esc" {
			m.flash, m.flashErr = "not saved: s saves, esc drops the changes", true
			return m, nil
		}
		m.healthSet = nil
		return m, nil
	case "up", "k":
		hv.row = max(0, hv.row-1)
	case "down", "j":
		hv.row = min(len(healthRows)-1, hv.row+1)
	case "left", "h":
		d = -1
	case "right", "l":
		d = 1
	case "s":
		if !m.admin() {
			m.flash, m.flashErr = "only admins change when machines get warnings", true
			return m, nil
		}
		if hv.draft == m.snap.View.Health {
			m.flash = "nothing changed"
			return m, nil
		}
		if m.busy {
			return m, nil
		}
		m.busy = true
		send, s := m.deps.Health, hv.draft
		return m, func() tea.Msg {
			resp, err := send(s)
			return actionDoneMsg{what: "saved when machines get warnings", resp: resp, err: err}
		}
	}
	if d != 0 {
		if !m.admin() {
			m.flash, m.flashErr = "only admins change when machines get warnings", true
			return m, nil
		}
		s := &hv.draft
		switch healthRows[hv.row] {
		case "disk":
			s.DiskPercent = min(max(s.DiskPercent+5*d, 50), 95)
		case "memory":
			s.MemoryPercent = min(max(s.MemoryPercent+5*d, 50), 95)
		case "generations":
			s.Generations = min(max(s.Generations+5*d, 5), 200)
		case "server":
			s.NotSeenServer = stepMinutes(s.NotSeenServer, d)
		case "workstation":
			s.NotSeenWorkstation = stepMinutes(s.NotSeenWorkstation, d)
		case "behind":
			s.BehindDays = min(max(s.BehindDays+d, 1), 60)
		}
	}
	return m, nil
}

func (m Model) healthSetLines(w int) []string {
	hv := m.healthSet
	s := hv.draft
	out := []string{bold.Render("Warn about a machine when")}
	for i, row := range healthRows {
		var label, value string
		switch row {
		case "disk":
			label, value = "a disk is over", fmt.Sprintf("%d%% full", s.DiskPercent)
		case "memory":
			label, value = "memory is over", fmt.Sprintf("%d%% used", s.MemoryPercent)
		case "generations":
			label, value = "it keeps over", fmt.Sprintf("%d system generations", s.Generations)
		case "server":
			label, value = "a server is unseen", "for "+hub.Minutes(s.NotSeenServer)
		case "workstation":
			label, value = "a laptop/desktop is", "unseen for "+hub.Minutes(s.NotSeenWorkstation)
		case "behind":
			label, value = "it is behind for", fmt.Sprintf("%d days", s.BehindDays)
		}
		line := fmt.Sprintf("%-20s ◂ %s ▸", label, value)
		if i == hv.row {
			line = inverse.Render(fit(" ▸ "+line, w))
		} else {
			line = "   " + line
		}
		out = append(out, line)
	}
	out = append(out, "", dim.Render("Laptops and desktops have the laptop or desktop module; every other machine is a server."))
	if hv.draft != m.snap.View.Health {
		out = append(out, "", yellow.Render("Not saved: s saves it (a commit), esc drops it"))
	}
	return out
}
