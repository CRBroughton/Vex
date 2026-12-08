package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CRBroughton/vex/cli/internal/hub"
)

// Fleet updates (u): when the server checks for a newer flake.lock, which
// inputs, and whether what it finds waits for an OK or is applied by
// itself; the update waiting, applied with A.

// UpdatesInfo is what the Updates view shows.
type UpdatesInfo struct {
	Settings hub.UpdateSettings
	State    hub.UpdateState
	Inputs   []string // the fleet flake's own inputs
	Next     time.Time
}

type updatesView struct {
	info  UpdatesInfo
	draft hub.UpdateSettings
	row   int
}

type updatesDoneMsg struct {
	what string
	resp hub.EditResponse
	err  error
}

func (m Model) openUpdates() Model {
	info := m.deps.Updates()
	draft := info.Settings
	draft.Inputs = slices.Clone(draft.Inputs)
	m.updates = &updatesView{info: info, draft: draft}
	return m
}

// refreshUpdates reads the state again, keeping unsaved changes.
func (m Model) refreshUpdates() Model {
	if m.updates != nil {
		m.updates.info = m.deps.Updates()
	}
	return m
}

func (u *updatesView) dirty() bool {
	a, b := u.draft, u.info.Settings
	return a.Every != b.Every || a.Day != b.Day || a.Date != b.Date || a.At != b.At || a.Then != b.Then || !slices.Equal(a.Inputs, b.Inputs)
}

// rows are the settings shown, by kind: every, day, date, at, input:<name>, then.
func (u *updatesView) rows() []string {
	rows := []string{"every"}
	switch u.draft.Every {
	case "week":
		rows = append(rows, "day")
	case "month":
		rows = append(rows, "date")
	}
	if u.draft.Every != "never" {
		rows = append(rows, "at")
	}
	for _, in := range u.info.Inputs {
		rows = append(rows, "input:"+in)
	}
	return append(rows, "then")
}

var everyChoices = []string{"never", "day", "week", "month"}

func cycle(list []string, cur string, d int) string {
	i := slices.Index(list, cur)
	if i < 0 {
		return list[0]
	}
	return list[(i+d+len(list))%len(list)]
}

// change moves the selected setting by d (←→).
func (u *updatesView) change(d int) {
	rows := u.rows()
	s := &u.draft
	switch row := rows[min(u.row, len(rows)-1)]; row {
	case "every":
		s.Every = cycle(everyChoices, s.Every, d)
		if s.Every == "week" && s.Day == "" {
			s.Day = "sunday"
		}
		if s.Every == "month" && s.Date == 0 {
			s.Date = 1
		}
		if s.Every != "never" && s.At == "" {
			s.At = "03:00"
		}
	case "day":
		s.Day = cycle(hub.Weekdays, s.Day, d)
	case "date":
		s.Date = (s.Date-1+d+28)%28 + 1
	case "at":
		var hh, mm int
		_, _ = fmt.Sscanf(s.At, "%d:%d", &hh, &mm)
		mins := ((hh*60+mm)/30*30 + d*30 + 24*60) % (24 * 60)
		s.At = fmt.Sprintf("%02d:%02d", mins/60, mins%60)
	case "then":
		s.Then = cycle([]string{"wait", "apply"}, s.Then, d)
	default:
		u.toggle()
	}
}

// toggle turns the selected input on or off; none on is all of them.
func (u *updatesView) toggle() {
	rows := u.rows()
	row := rows[min(u.row, len(rows)-1)]
	in, ok := strings.CutPrefix(row, "input:")
	if !ok {
		return
	}
	s := &u.draft
	if len(s.Inputs) == 0 { // all: turning one off keeps the others
		s.Inputs = slices.Clone(u.info.Inputs)
	}
	if i := slices.Index(s.Inputs, in); i >= 0 {
		s.Inputs = slices.Delete(s.Inputs, i, i+1)
	} else {
		s.Inputs = append(s.Inputs, in)
		slices.Sort(s.Inputs)
	}
	if len(s.Inputs) == len(u.info.Inputs) || len(s.Inputs) == 0 {
		s.Inputs = nil
	}
}

func (m Model) updatesKey(key string) (tea.Model, tea.Cmd) {
	u := m.updates
	m.flash = ""
	refuse := func() (tea.Model, tea.Cmd) {
		m.flash, m.flashErr = "only admins change fleet updates", true
		return m, nil
	}
	switch key {
	case "esc", "q", "u":
		if u.dirty() && key != "esc" {
			m.flash, m.flashErr = "not saved: s saves, esc drops the changes", true
			return m, nil
		}
		m.updates = nil
	case "up", "k":
		u.row = max(0, u.row-1)
	case "down", "j":
		u.row = min(len(u.rows())-1, u.row+1)
	case "left", "h":
		if !m.admin() {
			return refuse()
		}
		u.change(-1)
	case "right", "l":
		if !m.admin() {
			return refuse()
		}
		u.change(1)
	case " ", "enter":
		if !m.admin() {
			return refuse()
		}
		if strings.HasPrefix(u.rows()[min(u.row, len(u.rows())-1)], "input:") {
			u.toggle()
		} else {
			u.change(1)
		}
	case "s":
		if !m.admin() {
			return refuse()
		}
		if !u.dirty() {
			m.flash, m.flashErr = "nothing changed", false
			return m, nil
		}
		s := u.draft
		return m.sendUpdates(hub.UpdatesRequest{Op: "settings", Settings: &s}, "saved: check for updates "+s.Describe())
	case "U":
		if !m.admin() {
			return refuse()
		}
		return m.sendUpdates(hub.UpdatesRequest{Op: "check"}, "checked")
	case "A":
		if !m.admin() {
			return refuse()
		}
		p := u.info.State.Pending
		if p == nil {
			m.flash, m.flashErr = "no update is waiting; U checks for one", true
			return m, nil
		}
		m.confirm = &pending{question: "Apply the update (" + changedInputs(p.Changes) + ") to the whole fleet?",
			updates: &hub.UpdatesRequest{Op: "apply"}, opsWhat: "update applied"}
	case "X":
		if !m.admin() {
			return refuse()
		}
		if u.info.State.Pending == nil {
			m.flash, m.flashErr = "no update is waiting", true
			return m, nil
		}
		m.confirm = &pending{question: "Drop the update that is waiting? The next check finds it again.",
			updates: &hub.UpdatesRequest{Op: "drop"}, opsWhat: "update dropped"}
	}
	return m, nil
}

func changedInputs(cs []hub.InputChange) string {
	var names []string
	for _, c := range cs {
		names = append(names, c.Input)
	}
	return strings.Join(names, ", ")
}

func (m Model) sendUpdates(req hub.UpdatesRequest, what string) (tea.Model, tea.Cmd) {
	if m.busy {
		m.flash, m.flashErr = "one change at a time; the last one is still on its way", true
		return m, nil
	}
	m.busy = true
	m.flash, m.flashErr = map[string]string{"check": "checking for updates (nix flake update; up to a few minutes)..."}[req.Op], false
	if m.flash == "" {
		m.flash = "sending..."
	}
	if m.updates != nil && req.Op == "check" {
		m.updates.info.State.Checking = true
	}
	send := m.deps.UpdatesOp
	return m, func() tea.Msg {
		resp, err := send(req)
		return updatesDoneMsg{what: what, resp: resp, err: err}
	}
}

func (m Model) updatesDone(msg updatesDoneMsg) Model {
	m.busy = false
	switch {
	case msg.err != nil:
		m.flash, m.flashErr = msg.err.Error(), true
	case msg.what == "checked":
		m.flash, m.flashErr = msg.resp.Message, false
	default:
		m.flash, m.flashErr = msg.what, false
		if msg.resp.Rev != "" {
			m.flash += " (" + fmt.Sprintf("%.7s", msg.resp.Rev) + ")"
		}
		if msg.resp.Message != "" {
			m.flash += ": " + msg.resp.Message
		}
	}
	m.snap = m.deps.Load()
	if m.updates != nil {
		info := m.deps.Updates()
		m.updates.info = info
		if msg.err == nil && strings.HasPrefix(msg.what, "saved") {
			m.updates.draft = info.Settings
			m.updates.draft.Inputs = slices.Clone(info.Settings.Inputs)
		}
	}
	return m
}

func (m Model) updatesLines(w int) []string {
	u := m.updates
	s, st := u.draft, u.info.State
	rows := u.rows()
	ago := func(t time.Time) string {
		if m.snap.View != nil {
			return m.snap.View.Ago(t)
		}
		return t.Format("2 Jan 15:04")
	}
	var out []string
	out = append(out, bold.Render("Check for updates"))
	for i, row := range rows {
		var label, value, note string
		switch {
		case row == "every":
			label = "Every"
			value = map[string]string{"never": "never: only when asked (U)", "day": "day", "week": "week", "month": "month"}[s.Every]
		case row == "day":
			label, value = "Day", hub.Title(s.Day)
		case row == "date":
			label, value = "Day", fmt.Sprintf("the %s of the month", ordinal(s.Date))
		case row == "at":
			label, value = "Time", s.At
			note = "the server's time (" + time.Now().Format("MST") + ")"
		case strings.HasPrefix(row, "input:"):
			in := strings.TrimPrefix(row, "input:")
			label = ""
			if row == "input:"+u.info.Inputs[0] {
				label = "Update"
			}
			box := "[ ]"
			if len(s.Inputs) == 0 || slices.Contains(s.Inputs, in) {
				box = "[x]"
			}
			value = box + " " + in
			if len(s.Inputs) == 0 && row == "input:"+u.info.Inputs[0] {
				note = "all inputs"
			}
		case row == "then":
			label = "Then"
			value = map[string]string{"wait": "wait for my OK (A applies it)", "apply": "apply it by itself"}[s.Then]
		}
		if !strings.HasPrefix(row, "input:") {
			value = "◂ " + value + " ▸"
		}
		line := fmt.Sprintf("%-8s %s", label, value)
		if note != "" {
			line += "  " + dim.Render(note)
		}
		if i == u.row {
			line = inverse.Render(fit(" ▸ "+line, w))
		} else {
			line = "   " + line
		}
		out = append(out, line)
	}
	if len(u.info.Inputs) == 0 {
		out = append(out, "   "+dim.Render("(no flake.lock in the fleet repo: nothing to update)"))
	}
	out = append(out, "")
	switch {
	case u.dirty():
		out = append(out, yellow.Render("Not saved: s saves it (a commit), esc drops it"))
	case st.Checking:
		out = append(out, yellow.Render("Checking for updates now..."))
	case u.info.Next.IsZero():
		out = append(out, dim.Render("No checks by themselves: U checks now"))
	default:
		out = append(out, fmt.Sprintf("Next check  %s  %s", u.info.Next.Format("Mon 2 Jan 15:04"), dim.Render("(in "+until(u.info.Next)+")")))
	}
	if !st.LastCheck.IsZero() {
		line := "Last check  " + ago(st.LastCheck)
		if st.CheckError != "" {
			line += "  " + red.Render("failed: "+firstLine(st.CheckError))
		}
		out = append(out, line)
	}
	out = append(out, "")
	if p := st.Pending; p != nil {
		who := "the schedule"
		if p.By != "" {
			who = p.By
		}
		out = append(out, yellow.Render(bold.Render("Waiting for your OK"))+dim.Render(" (found "+ago(p.Found)+" by "+who+")"))
		for _, c := range p.Changes {
			out = append(out, "  "+c.Describe())
		}
		out = append(out, dim.Render("  A applies it to the whole fleet, X drops it"), "")
	}
	if a := st.Applied; a != nil {
		out = append(out, fmt.Sprintf("Last applied  %s by %s (%.7s)", ago(a.At), a.By, a.Rev))
		for _, c := range a.Changes {
			out = append(out, dim.Render("  "+c.Describe()))
		}
	}
	return out
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

func until(t time.Time) string {
	d := time.Until(t).Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours, %d minutes", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days, %d hours", int(d.Hours())/24, int(d.Hours())%24)
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

func (m Model) updatesKeysHelp() string {
	return "↑↓ move  ←→ change  space input on/off  s save  U check now  A apply  X drop  esc close"
}
