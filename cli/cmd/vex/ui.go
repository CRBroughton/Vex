package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// ui draws vex join and vex setup: boxes, answers and a list of steps.
// Colours come from lipgloss, so they only show on a terminal. On a
// terminal the step list also redraws in place, with a spinner, timers
// and the latest line of a long command; elsewhere (pipes, logs, tests)
// each step prints one line as it finishes.
type ui struct {
	out   io.Writer
	live  bool
	width int

	mu      sync.Mutex
	steps   []*uiStep
	drawn   int  // lines of the step list on screen
	ended   bool // finish has run: what is on screen stays
	frame   int
	tail    string // latest line of a long command
	log     *os.File
	begun   time.Time
	quit    chan struct{}
	stopped chan struct{}

	// onStep hears each step as it starts, and onFail the one an error
	// stopped: vex join tells the hub, for the dashboard.
	onStep, onFail func(title string)
	// stateFile gets the steps as JSON on every change, for the
	// dashboard to show a join the hub runs (vex join --state-file).
	stateFile string
	// warnings print under the steps when they finish: things to do by hand.
	warnings []string
}

// warn keeps something the person must do by hand, for the end.
func (u *ui) warn(text string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.warnings = append(u.warnings, text)
}

var stateNames = [...]string{"pending", "active", "done", "skipped", "failed"}

// save writes the steps to stateFile; callers hold u.mu.
func (u *ui) save(finished bool, err error) {
	if u.stateFile == "" {
		return
	}
	st := hub.JoinState{Finished: finished}
	if err != nil {
		st.Error = err.Error()
	}
	for _, s := range u.steps {
		st.Steps = append(st.Steps, hub.JoinStep{Title: s.title, State: stateNames[s.state], Note: s.note, Start: s.start, End: s.end})
	}
	_ = hub.WriteJoinState(u.stateFile, st)
}

type stepState int

const (
	stepPending stepState = iota
	stepActive
	stepDone
	stepSkipped
	stepFailed
)

type uiStep struct {
	key, title, note string
	state            stepState
	start, end       time.Time
}

var (
	cCyan    = lipgloss.Color("#5fd7ff")
	cMagenta = lipgloss.Color("#d787ff")
	cGreen   = lipgloss.Color("#87d787")
	cAmber   = lipgloss.Color("#ffaf5f")
	cRed     = lipgloss.Color("#ff5f5f")
	cDim     = lipgloss.Color("#6c6c6c")

	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sBold   = lipgloss.NewStyle().Bold(true)
	sAnswer = lipgloss.NewStyle().Foreground(cCyan).Bold(true)
	sPill   = lipgloss.NewStyle().Foreground(lipgloss.Color("#1c1c1c")).Background(cMagenta).Bold(true)
)

var spinner = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

func newUI(out io.Writer) *ui {
	u := &ui{out: out, width: 80}
	if f, ok := out.(*os.File); ok && term.IsTerminal(f.Fd()) {
		u.live = true
		if w, _, err := term.GetSize(f.Fd()); err == nil && w > 20 {
			u.width = w
		}
	}
	return u
}

// box draws lines in a rounded box with a title in its top border.
func box(title string, lines []string, border lipgloss.Color) string {
	bs := lipgloss.NewStyle().Foreground(border)
	inner := 56
	for _, l := range lines {
		inner = max(inner, lipgloss.Width(l)+4)
	}
	inner = max(inner, lipgloss.Width(title)+6)
	var b strings.Builder
	b.WriteString(bs.Render("╭─ ") + sBold.Render(title) + bs.Render(" "+strings.Repeat("─", inner-3-lipgloss.Width(title))+"╮") + "\n")
	for _, l := range lines {
		b.WriteString(bs.Render("│") + "  " + l + strings.Repeat(" ", inner-2-lipgloss.Width(l)) + bs.Render("│") + "\n")
	}
	b.WriteString(bs.Render("╰"+strings.Repeat("─", inner)+"╯") + "\n")
	return b.String()
}

// header shows what vex is about to work on: facts, then the machine's disks.
func (u *ui) header(title string, facts [][2]string, p onboard.Probe) {
	var lines []string
	lines = append(lines, "")
	for _, f := range facts {
		lines = append(lines, lipgloss.NewStyle().Foreground(cMagenta).Render("◆")+" "+sDim.Render(fmt.Sprintf("%-9s", f[0]))+" "+f[1])
	}
	lines = append(lines, "")
	biggest := int64(1)
	for _, d := range p.Disks {
		biggest = max(biggest, d.Bytes)
	}
	for _, d := range p.Disks {
		filled := int((d.Bytes*10 + biggest/2) / biggest)
		bar := lipgloss.NewStyle().Foreground(cCyan).Render(strings.Repeat("▰", filled)) + sDim.Render(strings.Repeat("▱", 10-filled))
		what := "empty"
		if d.Partitions > 0 {
			what = fmt.Sprintf("%d partitions", d.Partitions)
		}
		lines = append(lines, fmt.Sprintf("    %-12s %7s  %s  %s", d.Device, d.Size(), bar, sDim.Render(what)))
	}
	lines = append(lines, "")
	fmt.Fprint(u.out, "\n"+box(title, lines, cDim)+"\n")
}

func machineFact(p onboard.Probe) string {
	what := p.OS
	if p.NixOS {
		what = "NixOS"
	}
	boot := "BIOS"
	if p.UEFI {
		boot = "UEFI"
	}
	s := fmt.Sprintf("%s · %s · %s · %d CPU · %d GB RAM", what, p.Arch, boot, p.CPUs, p.Memory)
	if p.Battery {
		s += " · battery"
	}
	return s
}

// answer is a question once answered: a label and what was chosen.
func answer(label, value, desc string) string {
	s := "  " + sDim.Render(fmt.Sprintf("%-6s", label)) + " " + sAnswer.Render(value)
	if desc != "" {
		s += "  " + sDim.Render(desc)
	}
	return s
}

// plan lays out the steps to come and starts the first. Each is a key
// and the title it has while pending or running.
func (u *ui) plan(steps ...[2]string) {
	u.mu.Lock()
	started := ""
	defer func() { u.started(started) }()
	defer u.mu.Unlock()
	u.begun = time.Now()
	for _, s := range steps {
		u.steps = append(u.steps, &uiStep{key: s[0], title: s[1]})
	}
	started = u.next()
	u.save(false, nil)
	if u.live {
		fmt.Fprintln(u.out)
		u.redraw()
		u.quit, u.stopped = make(chan struct{}), make(chan struct{})
		go func() {
			t := time.NewTicker(100 * time.Millisecond)
			defer t.Stop()
			defer close(u.stopped)
			for {
				select {
				case <-u.quit:
					return
				case <-t.C:
					u.mu.Lock()
					u.frame++
					u.redraw()
					u.mu.Unlock()
				}
			}
		}()
	}
}

func (u *ui) find(key string) *uiStep {
	for _, s := range u.steps {
		if s.key == key {
			return s
		}
	}
	return nil
}

// next starts the first pending step, unless one is running, and returns
// the title of the step it started.
func (u *ui) next() string {
	for _, s := range u.steps {
		if s.state == stepActive {
			return ""
		}
	}
	for _, s := range u.steps {
		if s.state == stepPending {
			s.state, s.start = stepActive, time.Now()
			u.tail = ""
			return s.title
		}
	}
	return ""
}

// started tells onStep. Callers defer it to after u.mu is released: it may
// take a moment (ssh), and the spinner keeps turning meanwhile.
func (u *ui) started(title string) {
	if title != "" && u.onStep != nil {
		u.onStep(title)
	}
}

func (u *ui) finishStep(key string, state stepState, title, note string) {
	u.mu.Lock()
	started := ""
	defer func() { u.started(started) }()
	defer u.mu.Unlock()
	s := u.find(key)
	if s == nil {
		s = &uiStep{key: key, start: time.Now()}
		u.steps = append(u.steps, s)
	}
	if s.start.IsZero() {
		s.start = time.Now()
	}
	s.state, s.end = state, time.Now()
	if title != "" {
		s.title = title
	}
	s.note = note
	if !u.live {
		fmt.Fprintln(u.out, u.stepLine(s, 0))
	}
	started = u.next()
	u.save(false, nil)
	if u.live {
		u.redraw()
	}
}

// done finishes a step under its finished title, and starts the next.
func (u *ui) done(key, title, note string) { u.finishStep(key, stepDone, title, note) }

// skip finishes a step that could not be done the usual way.
func (u *ui) skip(key, title string) { u.finishStep(key, stepSkipped, title, "") }

// drop takes out a step that will not happen; one already finished stays.
func (u *ui) drop(key string) {
	u.mu.Lock()
	started := ""
	defer func() { u.started(started) }()
	defer u.mu.Unlock()
	for i, s := range u.steps {
		if s.key == key && (s.state == stepPending || s.state == stepActive) {
			u.steps = append(u.steps[:i], u.steps[i+1:]...)
			break
		}
	}
	started = u.next()
	u.save(false, nil)
}

func (u *ui) retitle(key, title string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if s := u.find(key); s != nil {
		s.title = title
	}
	u.save(false, nil)
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func (u *ui) titleWidth() int {
	w := 24
	for _, s := range u.steps {
		w = max(w, lipgloss.Width(s.title)+2)
	}
	return w
}

func (u *ui) stepLine(s *uiStep, tw int) string {
	var icon, title string
	switch s.state {
	case stepPending:
		icon, title = sDim.Render("○"), sDim.Render(s.title)
	case stepActive:
		icon, title = lipgloss.NewStyle().Foreground(cCyan).Render(spinner[u.frame%len(spinner)]), sBold.Render(s.title)
	case stepDone:
		icon, title = lipgloss.NewStyle().Foreground(cGreen).Render("✔"), s.title
	case stepSkipped:
		icon, title = lipgloss.NewStyle().Foreground(cAmber).Render("!"), lipgloss.NewStyle().Foreground(cAmber).Render(s.title)
	case stepFailed:
		icon, title = lipgloss.NewStyle().Foreground(cRed).Render("✘"), lipgloss.NewStyle().Foreground(cRed).Render(s.title)
	}
	line := "  " + icon + "  " + title
	if tw == 0 { // plain
		if s.note != "" {
			line += "  " + s.note
		}
		return line
	}
	line += strings.Repeat(" ", max(1, tw-lipgloss.Width(s.title)))
	line += sDim.Render(fmt.Sprintf("%-9s", s.note))
	switch s.state {
	case stepActive:
		line += sDim.Render(fmt.Sprintf("%5s", clock(time.Since(s.start))))
	case stepDone, stepSkipped, stepFailed:
		line += sDim.Render(fmt.Sprintf("%5s", clock(s.end.Sub(s.start))))
	}
	return line
}

// gradient colours a bar from cyan to magenta.
func gradient(n int) string {
	var b strings.Builder
	from, to := [3]float64{0x5f, 0xd7, 0xff}, [3]float64{0xd7, 0x87, 0xff}
	for i := range n {
		t := float64(i) / float64(max(1, n-1))
		c := fmt.Sprintf("#%02x%02x%02x", int(from[0]+(to[0]-from[0])*t), int(from[1]+(to[1]-from[1])*t), int(from[2]+(to[2]-from[2])*t))
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render("━"))
	}
	return b.String()
}

func (u *ui) block() []string {
	tw := u.titleWidth()
	var lines []string
	finished := 0
	for _, s := range u.steps {
		lines = append(lines, u.stepLine(s, tw))
		if s.state == stepActive && u.tail != "" {
			lines = append(lines, "     "+sDim.Render("│ "+ansi.Truncate(u.tail, u.width-10, "…")))
		}
		if s.state == stepDone || s.state == stepSkipped {
			finished++
		}
	}
	const barWidth = 42
	filled := barWidth * finished / max(1, len(u.steps))
	lines = append(lines, "", "  "+gradient(filled)+sDim.Render(strings.Repeat("─", barWidth-filled))+sDim.Render(fmt.Sprintf("  %d of %d", finished, len(u.steps))))
	return lines
}

// redraw replaces the step list on screen. The caller holds u.mu.
func (u *ui) redraw() {
	if !u.live || len(u.steps) == 0 {
		return
	}
	var b strings.Builder
	if u.drawn > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", u.drawn)
	}
	b.WriteString("\r\x1b[J")
	lines := u.block()
	for _, l := range lines {
		b.WriteString(ansi.Truncate(l, u.width-1, "") + "\n")
	}
	u.drawn = len(lines)
	io.WriteString(u.out, b.String())
}

// stream is where a long command's output goes: on a terminal, a log
// file, its latest line shown under the running step.
func (u *ui) stream() io.Writer {
	if !u.live {
		return u.out
	}
	return tailWriter{u}
}

type tailWriter struct{ u *ui }

func (t tailWriter) Write(p []byte) (int, error) {
	u := t.u
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.log == nil {
		if f, err := os.CreateTemp("", "vex-*.log"); err == nil {
			u.log = f
		}
	}
	if u.log != nil {
		u.log.Write(p)
	}
	text := ansi.Strip(string(p))
	for _, l := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if l = strings.TrimSpace(l); l != "" {
			u.tail = l
		}
	}
	return len(p), nil
}

// finish stops the step list. On an error it marks the running step
// failed and shows the end of the long command's log.
func (u *ui) finish(err error) {
	if u.quit != nil {
		close(u.quit)
		<-u.stopped
		u.quit = nil
	}
	failed := ""
	defer func() {
		if failed != "" && u.onFail != nil {
			u.onFail(failed)
		}
	}()
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		for _, s := range u.steps {
			if s.state == stepActive {
				failed = s.title
				s.state, s.end = stepFailed, time.Now()
				if !u.live {
					fmt.Fprintln(u.out, u.stepLine(s, 0))
				}
			}
		}
	}
	u.tail = ""
	u.save(true, err)
	// A second finish would draw over what was printed since the first.
	if !u.ended {
		u.redraw()
	}
	u.ended = true
	for _, w := range u.warnings {
		fmt.Fprint(u.out, "\n"+box("⚠  Do this by hand", wrap(w, 70), cAmber))
	}
	u.warnings = nil
	if u.log == nil {
		return
	}
	name := u.log.Name()
	u.log.Close()
	u.log = nil
	if err == nil {
		os.Remove(name)
		return
	}
	data, _ := os.ReadFile(name)
	lines := strings.Split(strings.TrimRight(ansi.Strip(string(data)), "\n"), "\n")
	fmt.Fprintln(u.out)
	for _, l := range lines[max(0, len(lines)-20):] {
		fmt.Fprintln(u.out, sDim.Render("  │ "+l))
	}
	fmt.Fprintln(u.out, sDim.Render("  full log: "+name))
}

func (u *ui) elapsed() string { return clock(time.Since(u.begun)) }

// fail shows an error in a red box.
func fail(out io.Writer, what string, err error) {
	msg := lipgloss.NewStyle().Width(64).Render(err.Error())
	fmt.Fprint(out, "\n"+box("✘ "+what, append(append([]string{""}, strings.Split(msg, "\n")...), ""), cRed))
}

// wrap breaks text into lines of at most width runes, at spaces.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(text) {
		if line != "" && len([]rune(line))+1+len([]rune(w)) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
