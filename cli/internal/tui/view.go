package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
)

// The 16 ANSI colours, so the terminal's own theme decides the shades.
var (
	red     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	green   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	yellow  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	blue    = lipgloss.NewStyle().Foreground(lipgloss.Color("4"))
	magenta = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	cyan    = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	dim     = lipgloss.NewStyle().Faint(true)
	bold    = lipgloss.NewStyle().Bold(true)
	inverse = lipgloss.NewStyle().Reverse(true)
)

func stateStyle(s fleetview.State) lipgloss.Style {
	return [...]lipgloss.Style{red, dim, yellow, blue, magenta, green}[s]
}

func levelStyle(level string) lipgloss.Style {
	switch level {
	case "error":
		return red
	case "warn":
		return yellow
	case "ok":
		return green
	}
	return lipgloss.NewStyle()
}

// fit truncates or pads s to exactly w cells, ANSI-aware.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// box draws a rounded panel w×h with its title in the top border, like
// lazygit; the focused panel's border is green.
func box(title string, lines []string, w, h int, focused bool) string {
	if w < 4 || h < 2 {
		return ""
	}
	border := dim
	if focused {
		border = green
	}
	inner := w - 2
	t := ansi.Truncate(title, inner-2, "…")
	top := border.Render("╭─") + t + border.Render(strings.Repeat("─", max(0, inner-1-lipgloss.Width(t)))+"╮")
	out := []string{top}
	for i := 0; i < h-2; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out = append(out, border.Render("│")+fit(" "+line, inner)+border.Render("│"))
	}
	out = append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return strings.Join(out, "\n")
}

// tail returns the last n lines, scrolled up by scroll.
func tail(lines []string, n, scroll int) []string {
	end := max(0, len(lines)-scroll)
	start := max(0, end-n)
	return lines[start:end]
}

// View draws the whole screen.
func (m Model) View() string {
	if m.w < 70 || m.h < 16 {
		return "Make the terminal at least 70×16 for the Vex dashboard (q quits)."
	}
	actH := min(max(m.h/4, 6), 12)
	topH := m.h - actH - 1
	leftW := min(max(m.w*34/100, 32), 50)
	rightW := m.w - leftW
	fleetH := 5
	if m.snap.View != nil {
		if text, _ := m.snap.View.UpdateBadge(); text != "" {
			fleetH = 6
		}
	}

	left := lipgloss.JoinVertical(lipgloss.Left,
		box(" Fleet ", m.fleetLines(leftW-3), leftW, fleetH, false),
		box(m.sideTitle(), m.sideLines(leftW-3, topH-fleetH-2), leftW, topH-fleetH, m.focus == focusHosts),
	)
	main := m.mainBox(rightW, topH)
	top := lipgloss.JoinHorizontal(lipgloss.Top, left, main)
	activity := box(" Activity ", m.activityLines(m.w-3, actH-2), m.w, actH, m.focus == focusActivity)
	return top + "\n" + activity + "\n" + m.footer()
}

func (m Model) fleetLines(w int) []string {
	v := m.snap.View
	if v == nil {
		return []string{"no data from the hub yet"}
	}
	main := dim.Render("main  ") + "unknown"
	if v.Main != "" {
		main = dim.Render("main  ") + fleetview.Short(v.Main) + " " + v.Message(v.Main)
	}
	build := dim.Render("build ") + "no builder"
	if b := v.Builder; b != nil {
		switch {
		case b.Run.Running:
			build = dim.Render("build ") + yellow.Render("building "+fleetview.Short(b.Run.Rev)) + dim.Render(", "+v.Ago(b.Run.StartedAt))
		case b.Run.Error != "":
			build = dim.Render("build ") + red.Render(b.Run.Error)
		default:
			build = dim.Render("build ") + "idle" + dim.Render(", checked "+v.Ago(b.CheckedAt))
		}
	}
	counts := map[fleetview.State]int{}
	for _, h := range v.Hosts {
		counts[h.State]++
	}
	summary := fmt.Sprintf("%d hosts ", len(v.Hosts))
	for s := fleetview.Failed; s <= fleetview.OK; s++ {
		if counts[s] > 0 {
			summary += " " + stateStyle(s).Render(fmt.Sprintf("%s%d", s.Symbol(), counts[s]))
		}
	}
	lines := []string{main, build, summary}
	if text, failed := v.UpdateBadge(); text != "" {
		style := yellow
		mark := "⬆ "
		if failed {
			style, mark = red, "✘ "
		}
		lines = append(lines, style.Render(mark+text)+dim.Render(" · u"))
	}
	return lines
}

func (m Model) hostLines(w, n int) []string {
	hs := m.hosts()
	if len(hs) == 0 {
		return []string{dim.Render("no hosts yet: machines appear when"), dim.Render("they report (vex.agent.hubUrl)")}
	}
	nameW := 4
	for _, h := range hs {
		nameW = max(nameW, len(h.Name))
	}
	nameW = min(nameW, w/2)
	sel := m.selectedIndex()
	start := max(0, sel-n+1)
	var out []string
	for i, h := range hs[start:] {
		line := stateStyle(h.State).Render(m.symbol(h.State)) + " " + fit(h.Name, nameW) + " " + dim.Render(h.Summary)
		if start+i == sel {
			line = inverse.Render(fit(ansi.Strip(line), w))
		}
		out = append(out, line)
	}
	return out
}

func (m Model) mainBox(w, h int) string {
	host := m.selected()
	name := "no host"
	if host != nil {
		name = host.Name
	}
	var tabTitles []string
	for i, t := range tabs {
		if i == m.tab {
			t = bold.Render(green.Render(t))
		} else {
			t = dim.Render(t)
		}
		tabTitles = append(tabTitles, t)
	}
	title := " " + bold.Render(name) + "  " + strings.Join(tabTitles, dim.Render(" │ ")) + " "
	inner, rows := w-3, h-2
	var lines []string
	switch {
	case m.join != nil && m.join.open:
		return box(m.joinTitle(), m.joinLines(inner, rows), w, h, true)
	case m.typed != nil:
		return box(" "+bold.Render(m.typed.title)+" ", m.typedLines(), w, h, true)
	case m.commits != nil:
		return box(" "+bold.Render("Fleet commits")+" ", m.commitLines(inner), w, h, true)
	case m.errors && m.selected() != nil:
		return box(" "+bold.Render("Errors: "+m.selected().Name)+" ", tail(m.errorLines(m.selected()), rows, 0), w, h, true)
	case m.pick != nil:
		return box(" "+bold.Render("Machines")+" ", m.pickLines(inner), w, h, true)
	case m.actions != nil && m.actions.units != nil:
		return box(" "+bold.Render("Restart a service on "+m.actions.host)+" ", m.actionLines(inner, rows), w, h, true)
	case m.actions != nil:
		return box(" "+bold.Render("Actions: "+m.actions.host)+" ", m.actionLines(inner, rows), w, h, true)
	case m.healthSet != nil:
		return box(" "+bold.Render("Warnings")+" ", m.healthSetLines(inner), w, h, true)
	case m.updates != nil && m.updates.diff != "":
		return box(" "+bold.Render("Update: "+m.updates.diff)+" ", m.diffPage(rows), w, h, true)
	case m.updates != nil:
		return box(" "+bold.Render("Fleet updates")+" ", m.updatesLines(inner), w, h, true)
	case m.add != nil:
		return box(" "+bold.Render("Add someone")+" ", m.addLines(inner), w, h, true)
	case m.side == sidePeople && !m.help:
		return box(m.personTitle(), m.personLines(inner, rows), w, h, m.focus == focusMain)
	case m.help:
		lines = helpLines()
	case host == nil:
		lines = []string{"No machines yet. Each one appears here once it reports to the hub", "(vex.agent.hubUrl) or once hosts/<name>/host-key.pub is in the fleet repo."}
	case m.tab == tabStatus:
		lines = m.statusLines(host, inner)
	case m.tab == tabModules:
		lines = m.moduleLines(inner, rows)
	case m.tab == tabLog:
		lines = m.logLines(host, rows)
	case m.tab == tabHistory:
		lines = m.historyLines(host, inner)
	}
	return box(title, lines, w, h, m.focus == focusMain)
}

func (m Model) statusLines(h *fleetview.Host, w int) []string {
	v := m.snap.View
	lines := []string{stateStyle(h.State).Render(bold.Render(m.symbol(h.State) + " " + h.Summary)), ""}
	row := func(label, value string) { lines = append(lines, dim.Render(fit(label, 10))+value) }
	commit := func(r string) string {
		if r == "" {
			return dim.Render("unknown")
		}
		return fleetview.Short(r) + "  " + v.Message(r)
	}

	r := h.LatestReport()
	if r != nil && r.Comin != nil {
		d := r.Comin.Deployment
		runs := commit(h.Deployed)
		if h.Deployed != "" && h.DeployedMessage != "" {
			runs = fleetview.Short(h.Deployed) + "  " + h.DeployedMessage
		}
		if d.Status == "done" && !d.EndedAt.IsZero() {
			runs += dim.Render(fmt.Sprintf("  (%s %s)", d.Operation, v.Ago(d.EndedAt)))
		}
		row("Runs", runs)
	} else {
		row("Runs", commit(h.Deployed))
	}
	row("Newest", commit(v.Main))
	if p := h.Pin; p != nil {
		row("Held", yellow.Render(fmt.Sprintf("%s at %s by %s, %s", p.Note, fleetview.Short(p.Rev), p.By, v.Ago(p.At)))+dim.Render("  (H releases)"))
	}
	if b := h.Build; b != nil {
		style := lipgloss.NewStyle()
		switch b.Result {
		case "failed", "unpublished":
			style = red
		case "building":
			style = yellow
		case "published", "built":
			style = green
		}
		row("Server", style.Render(b.Result)+" "+fleetview.Short(b.Rev)+dim.Render(", "+v.Ago(b.At)))
	} else if v.Builder != nil {
		row("Server", dim.Render("not built by the server yet"))
	}
	if r == nil {
		return lines
	}
	if c := r.Comin; c != nil {
		follows := c.Branch
		if !c.FetchedAt.IsZero() {
			follows += dim.Render(", fetched " + v.Ago(c.FetchedAt))
		}
		if c.Suspended {
			follows += yellow.Render("  (suspended)")
		}
		row("Follows", follows)
		g := c.Generation
		if g.Commit != "" {
			row("Latest", fmt.Sprintf("%s  eval %s, build %s", fleetview.Short(g.Commit), word(g.EvalStatus), word(g.BuildStatus)))
		}
	}
	seen := "never"
	if h.Report != nil {
		seen = v.Ago(h.Report.ReceivedAt)
	}
	row("Reported", seen+dim.Render(fmt.Sprintf(" · up %s", uptime(r.Uptime))))
	if len(r.FailedUnits) > 0 {
		row("Failed", red.Render(strings.Join(r.FailedUnits, ", ")))
	} else {
		row("Failed", dim.Render("no units"))
	}
	lines = append(lines, m.healthLines(h, w)...)

	// What went wrong, in full.
	var detail []string
	if c := r.Comin; c != nil {
		if c.Deployment.Status == "failed" && c.Deployment.Error != "" {
			detail = append(detail, "deploy of "+fleetview.Short(c.Deployment.Commit)+" failed:")
			detail = append(detail, strings.Split(strings.TrimSpace(c.Deployment.Error), "\n")...)
		}
		if c.Generation.EvalError != "" {
			detail = append(detail, "evaluation failed:")
			detail = append(detail, strings.Split(strings.TrimSpace(c.Generation.EvalError), "\n")...)
		}
		if c.Generation.BuildError != "" {
			detail = append(detail, "build failed:")
			detail = append(detail, strings.Split(strings.TrimSpace(c.Generation.BuildError), "\n")...)
		}
		if c.FetchError != "" {
			detail = append(detail, "cannot fetch the fleet repo: "+c.FetchError)
		}
	}
	if r.CominError != "" {
		detail = append(detail, r.CominError)
	}
	if b := h.Build; b != nil && b.Result == "failed" && len(b.Log) > 0 {
		detail = append(detail, "the server's build log:")
		detail = append(detail, b.Log...)
	}
	if len(detail) > 0 {
		lines = append(lines, "")
		for _, d := range detail {
			lines = append(lines, red.Render(d))
		}
	}
	return lines
}

func word(s string) string {
	switch s {
	case "failed":
		return red.Render(s)
	case "evaluating", "building":
		return yellow.Render(s)
	case "":
		return dim.Render("–")
	}
	return s
}

func uptime(s int64) string {
	d := time.Duration(s) * time.Second
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// moduleRow is one line of the modules tab: the header or a module.
type moduleRow struct {
	header bool
	title  string
	host   string
	user   string // the machine's user (with a users/<name>/vex.json), if any
	entry  fleet.Entry
}

func (r moduleRow) hostTarget() fleet.Target { return fleet.Target{Kind: "host", Name: r.host} }
func (r moduleRow) userTarget() fleet.Target {
	if r.entry.User != "" {
		return fleet.Target{Kind: "user", Name: r.entry.User}
	}
	return fleet.Target{Kind: "user", Name: r.user}
}

// fromDefault reports a module the machine has through its user's defaults.
func (r moduleRow) fromDefault() bool {
	return r.entry.Source == fleet.Default || r.entry.Source == fleet.Changed
}

// moduleRows lists every module the selected machine could have, from
// fleet.Machine: its own, and its user's defaults.
func (m Model) moduleRows() []moduleRow {
	h := m.selected()
	f, cat := m.snap.Fleet, m.snap.Catalog
	if h == nil || f == nil || cat == nil || f.Hosts[h.Name] == nil || f.Hosts[h.Name].Doc == nil {
		return nil
	}
	title := "Modules on " + h.Name
	var users []string
	for _, u := range fleet.HostUsers(f.Hosts[h.Name].Doc) {
		if f.Users[u] != nil {
			users = append(users, u)
		}
	}
	if len(users) > 0 {
		title += " (user " + strings.Join(users, ", ") + ")"
	}
	user := ""
	if len(users) > 0 {
		user = users[0]
	}
	rows := []moduleRow{{header: true, title: title}}
	for _, e := range fleet.Machine(f, cat, h.Name) {
		rows = append(rows, moduleRow{host: h.Name, user: user, entry: e})
	}
	return rows
}

func compact(v any) string {
	s := string(jsonx.Marshal(v))
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("{ ", "{", " }", "}", "[ ", "[", " ]", "]").Replace(s)
}

func (m Model) selectedModule() (moduleRow, bool) {
	rows := m.moduleRows()
	for i := m.modSel; i < len(rows); i++ {
		if !rows[i].header {
			return rows[i], true
		}
	}
	return moduleRow{}, false
}

// moduleMark is a module's marker and the words after its options.
func moduleMark(e fleet.Entry) (mark, note string) {
	switch e.Source {
	case fleet.OnHost:
		return green.Render("●"), ""
	case fleet.Default:
		return green.Render("★"), e.User + "'s default"
	case fleet.Changed:
		return green.Render("✦"), e.User + "'s default, changed here"
	case fleet.OffHere:
		return yellow.Render("○"), "off here; " + e.User + "'s default"
	}
	return dim.Render("○"), ""
}

func (m Model) moduleLines(w, n int) []string {
	rows := m.moduleRows()
	if rows == nil {
		return []string{"This host has no vex.json in the fleet repo (it is configured in Nix),", "so its modules cannot be changed here."}
	}
	sel := m.modSel
	for sel < len(rows) && rows[sel].header {
		sel++
	}
	nameW := 4
	for _, r := range rows {
		if r.entry.Module != nil {
			nameW = max(nameW, len(r.entry.Module.Name))
		}
	}
	var out []string
	for i, r := range rows {
		if r.header {
			out = append(out, bold.Render(r.title), "")
			continue
		}
		e := r.entry
		mark, note := moduleMark(e)
		detail := e.Module.Description
		if note != "" {
			detail = note + " · " + detail
		}
		line := " " + mark + " " + fit(e.Module.Name, nameW) + "  "
		if e.Here != nil && e.Here.Len() > 0 { // what this machine sets
			line += cyan.Render(compact(e.Here)) + "  "
		}
		line += dim.Render(detail)
		if i == sel && m.focus == focusMain {
			line = inverse.Render(fit(ansi.Strip(line), w))
		}
		p := m.deps.Person
		if p.CanEdit(r.hostTarget()) != nil && (!r.fromDefault() || p.CanEdit(r.userTarget()) != nil) {
			line = dim.Render(ansi.Strip(line))
		}
		out = append(out, line)
	}
	// Keep the selection on screen.
	if start := sel - n + 3; start > 0 && start < len(out) {
		out = out[start:]
	}
	return out
}

func (m Model) logLines(h *fleetview.Host, n int) []string {
	r := h.LatestReport()
	if r == nil || len(r.Log) == 0 {
		return []string{dim.Render("no comin log reported yet")}
	}
	var lines []string
	for _, l := range r.Log {
		switch {
		case strings.Contains(l, " ERROR "), strings.Contains(l, " FATAL "):
			l = red.Render(l)
		case strings.Contains(l, " WARNING "):
			l = yellow.Render(l)
		}
		lines = append(lines, l)
	}
	return tail(lines, n, m.scroll)
}

func (m Model) historyLines(h *fleetview.Host, w int) []string {
	r := h.LatestReport()
	if r == nil || len(r.History) == 0 {
		return []string{dim.Render("no deployments reported yet")}
	}
	v := m.snap.View
	var lines []string
	for i, d := range r.History {
		mark := green.Render("✓")
		switch d.Status {
		case "failed":
			mark = red.Render("✗")
		case "running", "init":
			mark = yellow.Render("◐")
		}
		when := ""
		if !d.StartedAt.IsZero() {
			when = d.StartedAt.Local().Format("Jan 02 15:04")
		}
		runs, msg := hub.RunsCommit(d.Commit, d.Message), d.Message
		if runs != d.Commit || msg == "" {
			msg = v.Message(runs)
		}
		line := fmt.Sprintf("%s %s  %-6s %s  %s", mark, fleetview.Short(runs), d.Operation, dim.Render(when), msg)
		if m.focus == focusMain && i == m.histSel {
			line = inverse.Render(fit(ansi.Strip(line), w))
		}
		lines = append(lines, line)
		if d.Error != "" {
			lines = append(lines, red.Render("    "+strings.SplitN(d.Error, "\n", 2)[0]))
		}
	}
	return lines
}

func (m Model) activityLines(w, n int) []string {
	v := m.snap.View
	if v == nil || len(v.Events) == 0 {
		return []string{dim.Render("nothing has happened yet")}
	}
	selected := ""
	if h := m.selected(); h != nil {
		selected = h.Name
	}
	hostW := 8
	for _, e := range v.Events {
		hostW = max(hostW, len(e.Host))
	}
	var lines []string
	for _, e := range v.Events {
		host := fit(e.Host, hostW)
		if e.Host == selected {
			host = bold.Render(host)
		} else {
			host = dim.Render(host)
		}
		lines = append(lines, dim.Render(e.Time.Local().Format("15:04:05"))+" "+host+" "+levelStyle(e.Level).Render(e.Text))
	}
	scroll := 0
	if m.focus == focusActivity {
		scroll = m.scroll
	}
	return tail(lines, n, scroll)
}

func (m Model) footer() string {
	switch {
	case m.join != nil && m.join.open:
		return dim.Render(fit(m.joinKeys(), m.w))
	case m.typed != nil:
		return dim.Render(fit("enter "+m.typed.verb+"  esc stop", m.w))
	case m.commits != nil:
		return dim.Render(fit("↑↓ move  R revert this commit (admins)  esc close", m.w))
	case m.errors:
		return dim.Render(fit("any key closes", m.w))
	case m.pick != nil:
		return dim.Render(fit("↑↓ move  space check  enter save  esc stop", m.w))
	case m.add != nil:
		return dim.Render(fit("enter next  ↑↓ move  esc stop", m.w))
	case m.ask != nil:
		return bold.Render(m.ask.label) + string(m.ask.text) + inverse.Render(" ")
	case m.input != nil:
		return bold.Render(m.input.label) + string(m.input.text) + inverse.Render(" ")
	case m.confirm != nil:
		return yellow.Render(bold.Render(m.confirm.question)) + "  " + dim.Render("y / n")
	case m.choose != nil:
		return yellow.Render(bold.Render(m.choose.question)) + "  [t] this machine only   [a] all of " + m.choose.all.Name + "'s machines   " + dim.Render("[esc] cancel")
	case m.updates != nil && m.flash == "":
		return dim.Render(fit(m.updatesKeysHelp(), m.w))
	case m.actions != nil && m.actions.units != nil && m.flash == "" && m.confirm == nil:
		return dim.Render(fit("type to filter  ↑↓ move  enter restart  esc back", m.w))
	case m.actions != nil && m.flash == "" && m.confirm == nil:
		return dim.Render(fit("↑↓ move  ←→ generations to keep  enter choose  esc close", m.w))
	case m.healthSet != nil && m.flash == "" && m.confirm == nil:
		return dim.Render(fit("↑↓ move  ←→ change  s save (admins)  esc close", m.w))
	case m.flash != "":
		if m.flashErr {
			return red.Render(m.flash)
		}
		return green.Render(m.flash)
	}
	keys := "←→ panels  ↑↓ move  [ ] tabs  n new machine  X remove  p people  u updates  ? help  q quit"
	if m.side == sidePeople {
		keys = m.peopleKeysHelp()
	} else if k := m.opsKeysHelp(); k != "" && m.deps.Ops != nil {
		keys = k
	}
	if m.tab == tabModules {
		keys = m.moduleKeys() + "  ·  ● this machine  ★ user's default  ✦ changed here  ○ off  ·  ? help"
	}
	return dim.Render(fit(keys, m.w))
}

func helpLines() []string {
	return []string{
		bold.Render("Vex fleet dashboard"),
		"",
		"  ↑ ↓  j k      move in the focused panel (hosts, modules), scroll log and activity",
		"  ← →  h l      hosts / the selected host",
		"  tab           next panel: hosts, host, activity",
		"  [ ]  1-4      Status, Modules, Log, History",
		"  space         turn the selected module on or off (asks first)",
		"  e             set an option of the selected module: option=value",
		"                ● this machine  ★ its user's default  ✦ a default changed here  ○ off",
		"                a default, or a personal module turned on, asks:",
		"                [t] this machine only or [a] all of that user's machines",
		"                (empty value: back to the default)",
		"  pgup pgdn     scroll further",
		"  n             add a machine (admins): the server installs it",
		"  X             remove the selected machine (admins; type its name)",
		"  p             people: access, keys, home settings (Access, Modules, Machines)",
		"                a add key  d remove key  m machines  A admin  X revoke  + add someone",
		"  H             hold the machine at what it runs, or release it",
		"  b             (History) roll the machine back to the selected deployment",
		"  R             build the newest commit again",
		"  E             the machine's errors in full",
		"  c             the fleet's commits; R reverts one (admins)",
		"  u             fleet updates: when to check, which inputs, apply what was found",
		"  A             the machine's actions: reboot, restart a service, clean up, deploy now",
		"  B             reboot the machine",
		"  W             when machines get warnings (disk, memory, unseen, behind)",
		"  r             refresh now (it refreshes every 2 seconds)",
		"  q             quit",
		"",
		"Changes are committed to the fleet repo as you. The server builds",
		"them; each machine deploys once its build is in the cache.",
		"",
		dim.Render("Any key closes this."),
	}
}

// moduleKeys says what space and e do to the selected module.
func (m Model) moduleKeys() string {
	row, ok := m.selectedModule()
	if !ok {
		return "↑↓ move"
	}
	e := row.entry
	switch e.Source {
	case fleet.OnHost:
		return "space off  e set option"
	case fleet.Default, fleet.Changed:
		return "space off: this machine or all of " + e.User + "'s  e set option: same choice"
	case fleet.OffHere:
		return "space back on (" + e.User + "'s default)"
	}
	if fleet.Personal(e.Module) && row.user != "" {
		return "space on: this machine or all of " + row.user + "'s"
	}
	return "space on"
}

func (m Model) sideLines(w, n int) []string {
	if m.side == sidePeople {
		return m.peopleLines(w, n)
	}
	return m.hostLines(w, n)
}
