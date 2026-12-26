package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// Choice is one answer in a pick list, with a word on what it means.
type Choice struct {
	Value, Desc string
}

// Joining a machine from the dashboard (n): the server looks at it, the
// person answers what vex join would ask, and the hub runs the install on
// the server. The form takes the place of the host's tabs.

type joinStage int

const (
	jAddress  joinStage = iota // typing where the machine is
	jProbing                   // the server is looking at it
	jNoAccess                  // it refused the install key
	jName
	jUser
	jKind
	jDisk
	jConfirm  // typing the name to erase the disk
	jStarting // the hub is starting the join
	jRunning  // following the join's steps

	jBoardConfirm // jConfirm for a board, as the form shows it
)

type joinForm struct {
	stage  joinStage
	text   []rune // the field being typed
	cursor int    // the pick list's selected row
	err    string

	target string
	probe  onboard.Probe
	name   string
	user   string
	kind   string
	disk   string
	// replace: a machine of this name is in the fleet already.
	replace bool
	// board: a Raspberry Pi (pi at the address): the server builds its SD
	// card image instead of installing over SSH.
	board string

	state hub.JoinState
	log   []string
	open  bool // shown; a running join can be hidden and shown again
}

type probeDoneMsg struct {
	resp hub.ProbeResponse
	err  error
}

type joinStartedMsg struct{ err error }

// startJoin opens the form, or shows the join already running.
func (m Model) startJoin() (tea.Model, tea.Cmd) {
	switch {
	case m.deps.Person == nil || !m.deps.Person.Admin():
		m.flash, m.flashErr = "only admins add machines (fleet.json)", true
		return m, nil
	case m.deps.Join == nil:
		m.flash, m.flashErr = "this server cannot add machines (no install key; see the vex-hub log)", true
		return m, nil
	case m.join != nil && m.join.stage == jRunning:
		m.join.open = true
		return m, nil
	}
	m.join = &joinForm{open: true}
	return m, nil
}

func (m Model) probeCmd(target string) tea.Cmd {
	probe := m.deps.Probe
	return func() tea.Msg {
		resp, err := probe(target)
		return probeDoneMsg{resp, err}
	}
}

func (m Model) joinCmd(req hub.JoinRequest) tea.Cmd {
	join := m.deps.Join
	return func() tea.Msg { return joinStartedMsg{join(req)} }
}

// userChoices are the fleet's users, then none.
func (m Model) userChoices() []Choice {
	var out []Choice
	if m.snap.Fleet != nil {
		names := make([]string, 0, len(m.snap.Fleet.Users))
		for n := range m.snap.Fleet.Users {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			out = append(out, Choice{n, "their home settings, and they can log in"})
		}
	}
	return append(out, Choice{"none", "nobody yet: a server, or add a user later"})
}

func diskChoices(p onboard.Probe) []Choice {
	var out []Choice
	for _, d := range p.Disks {
		what := "empty"
		if d.Partitions > 0 {
			what = fmt.Sprintf("%d partitions, all erased", d.Partitions)
		}
		out = append(out, Choice{d.Device, d.Size() + " · " + what})
	}
	return out
}

// choices are the pick list of the stage, if it has one.
func (m Model) choices() []Choice {
	switch m.join.stage {
	case jUser:
		return m.userChoices()
	case jKind:
		return m.deps.Kinds
	case jDisk:
		return diskChoices(m.join.probe)
	}
	return nil
}

// pickAt puts the cursor on value, if it is there.
func pickAt(cs []Choice, value string) int {
	for i, c := range cs {
		if c.Value == value {
			return i
		}
	}
	return 0
}

func (m Model) inFleet(name string) bool {
	if m.snap.Fleet != nil {
		if _, ok := m.snap.Fleet.Hosts[name]; ok {
			return true
		}
	}
	for _, h := range m.hosts() {
		if h.Name == name {
			return true
		}
	}
	return false
}

func (m Model) joinKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.join
	key := k.String()
	if key == "esc" {
		if f.stage == jStarting {
			return m, nil // on its way to the hub
		}
		if f.stage == jRunning && !f.state.Finished {
			f.open = false // it keeps going; n shows it again
			m.flash, m.flashErr = f.name+" keeps joining; n shows it again", false
			return m, nil
		}
		if f.stage == jRunning {
			m.join = nil
			return m, nil
		}
		m.join = nil
		m.flash, m.flashErr = "cancelled; nothing was changed", false
		return m, nil
	}
	switch f.stage {
	case jProbing, jStarting, jRunning:
		return m, nil
	case jNoAccess:
		if key == "enter" {
			f.stage, f.err = jProbing, ""
			return m, m.probeCmd(f.target)
		}
		return m, nil
	case jUser, jKind, jDisk:
		cs := m.choices()
		switch key {
		case "up", "k":
			f.cursor = max(0, f.cursor-1)
		case "down", "j":
			f.cursor = min(len(cs)-1, f.cursor+1)
		case "enter":
			if len(cs) == 0 {
				return m, nil
			}
			v := cs[f.cursor].Value
			switch f.stage {
			case jUser:
				f.user, f.stage = v, jKind
				def := "none"
				switch {
				case f.board != "":
					def = "server"
				case f.probe.Battery:
					def = "laptop"
				}
				f.cursor = pickAt(m.deps.Kinds, def)
			case jKind:
				f.kind, f.stage, f.cursor = v, jDisk, 0
				if f.board != "" {
					f.stage, f.text = jConfirm, nil // no disk: a card the person writes
				}
			case jDisk:
				f.disk, f.stage, f.text = v, jConfirm, nil
			}
		}
		return m, nil
	}

	// A text field: address, name, or the name again to confirm.
	switch k.Type {
	case tea.KeyBackspace:
		if len(f.text) > 0 {
			f.text = f.text[:len(f.text)-1]
		}
		return m, nil
	case tea.KeyRunes, tea.KeySpace:
		f.text = append(f.text, k.Runes...)
		f.err = ""
		return m, nil
	case tea.KeyEnter:
	default:
		return m, nil
	}
	v := strings.TrimSpace(string(f.text))
	switch f.stage {
	case jAddress:
		if v == "" {
			return m, nil
		}
		if b, ok := map[string]string{"pi": "raspberry-pi-4", "pi4": "raspberry-pi-4", "pi3": "raspberry-pi-3"}[strings.ToLower(v)]; ok {
			f.board = b
			f.probe, _ = onboard.BoardProbe(f.board)
			f.target, f.stage, f.text, f.err = "", jName, nil, ""
			return m, nil
		}
		f.target, f.stage, f.err = strings.TrimPrefix(v, "root@"), jProbing, ""
		return m, m.probeCmd(f.target)
	case jName:
		if err := onboard.CheckName(v); err != nil {
			f.err = err.Error()
			return m, nil
		}
		f.name, f.replace, f.stage, f.text = v, m.inFleet(v), jUser, nil
		f.cursor = 0
		if p := m.deps.Person; p != nil {
			f.cursor = pickAt(m.userChoices(), p.Name)
		}
	case jConfirm:
		if v != f.name {
			f.err = "type " + f.name + " exactly, or esc to stop"
			f.text = nil
			return m, nil
		}
		f.stage, f.err = jStarting, ""
		return m, m.joinCmd(hub.JoinRequest{Target: f.target, Name: f.name, User: f.user, Kind: f.kind,
			Disk: f.disk, Replace: f.replace, Board: f.board})
	}
	return m, nil
}

// joinUpdate handles the form's messages, and follows a running join.
func (m Model) joinUpdate(msg tea.Msg) Model {
	f := m.join
	if f == nil {
		return m
	}
	switch msg := msg.(type) {
	case probeDoneMsg:
		switch {
		case msg.err != nil:
			f.stage, f.err = jAddress, msg.err.Error()
		case msg.resp.NoAccess:
			f.stage = jNoAccess
		case msg.resp.Error != "":
			f.stage, f.err = jAddress, msg.resp.Error
		default:
			f.probe, f.stage, f.text = msg.resp.Probe, jName, nil
		}
	case joinStartedMsg:
		if msg.err != nil {
			f.stage, f.err, f.text = jConfirm, msg.err.Error(), nil
			return m
		}
		f.stage = jRunning
		m.refreshJoin()
	case tickMsg:
		if f.stage == jRunning {
			m.refreshJoin()
		}
	}
	return m
}

func (m Model) refreshJoin() {
	if m.deps.JoinState == nil {
		return
	}
	if st, log, err := m.deps.JoinState(m.join.name); err == nil {
		m.join.state, m.join.log = st, log
	}
}

// joinBusy: the form is waiting on something, so the spinner turns.
func (m Model) joinBusy() bool {
	f := m.join
	return f != nil && (f.stage == jProbing || f.stage == jStarting || f.stage == jRunning && !f.state.Finished)
}

func answerLine(label, value, desc string) string {
	s := dim.Render(fmt.Sprintf("%-8s", label)) + cyan.Render("●") + " " + bold.Render(value)
	if desc != "" {
		s += "  " + dim.Render(desc)
	}
	return s
}

func probeSummary(p onboard.Probe) string {
	what := p.OS
	if p.NixOS {
		what = "NixOS"
	}
	s := fmt.Sprintf("%s · %d CPU · %d GB", what, p.CPUs, p.Memory)
	if p.Battery {
		s += " · battery"
	}
	return s
}

func (m Model) joinTitle() string {
	if f := m.join; f.stage == jRunning {
		return " " + bold.Render("Joining "+f.name) + " "
	}
	return " " + bold.Render("New machine") + " "
}

func (m Model) joinLines(w, rows int) []string {
	f := m.join
	cursor := inverse.Render(" ")
	if f.stage == jRunning {
		return m.joinProgress(w, rows)
	}
	var out []string
	field := func(label, question string) {
		out = append(out, bold.Render(question), dim.Render(fmt.Sprintf("%-8s", label))+bold.Render(string(f.text))+cursor)
	}
	// What is answered so far, one line each.
	if f.stage > jNoAccess && f.board != "" {
		out = append(out, answerLine("Machine", f.probe.OS, "an SD card image the server builds"))
	} else if f.stage > jNoAccess {
		out = append(out, answerLine("Address", f.target, probeSummary(f.probe)))
	}
	if f.stage > jName {
		desc := ""
		if f.replace {
			desc = yellow.Render("replaces the one in the fleet")
		}
		out = append(out, answerLine("Name", f.name, desc))
	}
	if f.stage > jUser {
		out = append(out, answerLine("User", f.user, ""))
	}
	if f.stage > jKind {
		out = append(out, answerLine("Kind", f.kind, ""))
	}
	if f.stage > jDisk && f.board == "" {
		out = append(out, answerLine("Disk", f.disk, ""))
	}
	if len(out) > 0 {
		out = append(out, "")
	}
	stage := f.stage
	if stage == jConfirm && f.board != "" {
		stage = jBoardConfirm
	}
	switch stage {
	case jAddress:
		out = append(out, "The server installs it over SSH as root, from its own cache.",
			"For a Raspberry Pi, type "+bold.Render("pi4")+" or "+bold.Render("pi3")+": the server builds an SD card image for it.", "")
		field("Address", "Where is the machine? (its IP or host name, or pi4, pi3)")
	case jProbing:
		out = append(out, cyan.Render(spinFrames[m.frame%len(spinFrames)])+" looking at root@"+f.target+" …")
	case jNoAccess:
		srv := m.deps.Server
		out = append(out,
			yellow.Render("root@"+f.target+" does not let the server in yet."), "",
			"Let it in, from your computer:", "",
			"  "+bold.Render("ssh vex@"+srv+" install-key |"),
			"    "+bold.Render("ssh root@"+f.target+" 'cat >> .ssh/authorized_keys'"), "",
			"or give "+bold.Render("ssh vex@"+srv+" install-key")+" to a cloud provider",
			"as the machine's SSH key, before it is created.", "",
			dim.Render("enter: try again"))
	case jName:
		field("Name", "Name it")
	case jUser, jKind, jDisk:
		q := map[joinStage]string{jUser: "Who uses it?", jKind: "What is it?", jDisk: "Install to?"}[f.stage]
		out = append(out, bold.Render(q))
		cs := m.choices()
		vw := 0
		for _, c := range cs {
			vw = max(vw, len(c.Value))
		}
		for i, c := range cs {
			row := fmt.Sprintf("%-*s  %s", vw, c.Value, c.Desc)
			if i == f.cursor {
				out = append(out, inverse.Render(fit(" ▸ "+row, w-2)))
			} else {
				out = append(out, "   "+fmt.Sprintf("%-*s", vw, c.Value)+"  "+dim.Render(c.Desc))
			}
		}
	case jBoardConfirm:
		out = append(out, "The server builds its SD card image: under emulation, so the first",
			"one takes a while. Then you fetch it, write it to a card and boot it.")
		if f.replace {
			out = append(out, yellow.Render("   It replaces "+f.name+": its files, secrets and Tailscale device go"))
		}
		out = append(out, "")
		field("Confirm", "Type "+f.name+" to add it")
	case jConfirm:
		out = append(out, yellow.Render(bold.Render("⚠  This erases "+f.disk+" on "+f.target)))
		if f.replace {
			out = append(out, yellow.Render("   and replaces "+f.name+": its files, secrets and Tailscale device go"))
		}
		out = append(out, "")
		field("Confirm", "Type "+f.name+" to install")
	case jStarting:
		out = append(out, cyan.Render(spinFrames[m.frame%len(spinFrames)])+" starting …")
	}
	if f.err != "" {
		out = append(out, "", red.Render(f.err))
	}
	return out
}

func (m Model) joinProgress(w, rows int) []string {
	f := m.join
	var out []string
	tw := 0
	for _, s := range f.state.Steps {
		tw = max(tw, len([]rune(s.Title)))
	}
	now := time.Now()
	for _, s := range f.state.Steps {
		var icon, title string
		switch s.State {
		case "active":
			icon, title = cyan.Render(spinFrames[m.frame%len(spinFrames)]), bold.Render(s.Title)
		case "done":
			icon, title = green.Render("✔"), s.Title
		case "skipped":
			icon, title = yellow.Render("!"), yellow.Render(s.Title)
		case "failed":
			icon, title = red.Render("✘"), red.Render(s.Title)
		default:
			icon, title = dim.Render("○"), dim.Render(s.Title)
		}
		line := icon + "  " + title + strings.Repeat(" ", max(1, tw+2-len([]rune(s.Title)))) + dim.Render(fmt.Sprintf("%-8s", s.Note))
		switch {
		case s.State == "active" && !s.Start.IsZero():
			line += dim.Render(clock(now.Sub(s.Start)))
		case !s.End.IsZero() && !s.Start.IsZero():
			line += dim.Render(clock(s.End.Sub(s.Start)))
		}
		out = append(out, line)
	}
	if len(f.state.Steps) == 0 {
		out = append(out, cyan.Render(spinFrames[m.frame%len(spinFrames)])+" starting …")
	}
	out = append(out, "")
	switch {
	case f.state.Finished && f.state.Error != "":
		out = append(out, red.Render("✘ "+f.state.Error), "")
	case f.state.Finished:
		out = append(out, green.Render(bold.Render("✔ "+f.name+" joined")), "")
	}
	// The end of the install's output, in what room is left.
	room := rows - len(out)
	for _, l := range tail(f.log, max(0, room), 0) {
		out = append(out, dim.Render("│ "+l))
	}
	return out
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func (m Model) joinKeys() string {
	f := m.join
	switch f.stage {
	case jUser, jKind, jDisk:
		return "↑↓ move  enter choose  esc stop"
	case jNoAccess:
		return "enter try again  esc stop"
	case jRunning:
		if f.state.Finished {
			return "esc close"
		}
		return "esc hide (it keeps going)"
	case jProbing, jStarting:
		return "esc stop"
	}
	return "enter next  esc stop"
}
