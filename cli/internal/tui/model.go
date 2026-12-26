// Package tui is the fleet dashboard `ssh vex@server` opens: hosts on the
// left, the selected host's status, modules, log and deploy history on the
// right, the activity feed below. It reads what the hub wrote, refreshes
// every two seconds, and sends edits through the hub like the commands do.
package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// Snapshot is everything one frame shows.
type Snapshot struct {
	View    *fleetview.View
	Fleet   *fleet.Fleet // nil if the repo clone can't be read
	Catalog *catalog.Catalog
	People  *access.File        // fleet.json; nil: not shown
	Seen    map[string]hub.Seen // when each person last used ssh vex@server
}

// Deps is how the dashboard reads the fleet and changes it.
type Deps struct {
	Load   func() Snapshot
	Edit   func(fleet.Edit) (rev string, err error)
	Person *access.Person
	Every  time.Duration // refresh interval

	// Adding machines (n, admins); Join nil: this server cannot.
	Probe      func(target string) (hub.ProbeResponse, error)
	Join       func(hub.JoinRequest) error // Person and Author are filled in
	JoinState  func(name string) (hub.JoinState, []string, error)
	InstallKey string   // the line a machine lets in for the server
	Server     string   // this server's name, for commands shown
	Kinds      []Choice // what a machine can be

	// People changes fleet.json (Actor and Author are filled in);
	// RemoveMachine takes a machine out of the fleet (admins).
	People        func(hub.PeopleRequest) (hub.EditResponse, error)
	RemoveMachine func(name string) (message string, err error)

	// Day-2 operations (hold, rollback, release, revert, retry); nil: none.
	Ops     func(hub.OpsRequest) (hub.EditResponse, error)
	Commits func() []hub.Commit // the fleet's newest commits

	// Fleet updates (u); Updates nil: not shown.
	Updates   func() UpdatesInfo
	UpdatesOp func(hub.UpdatesRequest) (hub.EditResponse, error)

	// Remote actions on a machine (A, B); nil: none. Person and Author
	// are checked and filled in.
	Action func(hub.ActionRequest) (hub.EditResponse, error)
	// Health changes when machines get warnings (W, admins).
	Health func(hub.HealthSettings) (hub.EditResponse, error)
}

const (
	focusHosts = iota
	focusMain
	focusActivity
)

var tabs = []string{"Status", "Modules", "Log", "History"}

const (
	tabStatus = iota
	tabModules
	tabLog
	tabHistory
)

// Model is the dashboard's state.
type Model struct {
	deps Deps
	snap Snapshot
	w, h int

	host   string // selected host, kept across refreshes and re-sorting
	focus  int
	tab    int
	modSel int // selected row in the modules tab
	scroll int // lines scrolled up from the bottom (log, activity)

	confirm *pending // a yes/no question
	choose  *choice  // this machine, or all of its user's?
	input   *prompt  // a one-line answer
	help    bool
	join    *joinForm // adding a machine

	side   int    // hosts or people, on the left
	person string // selected person; "" is "+ add someone"
	ptab   int    // the person's tab
	psel   int    // selected row in it
	typed  *typedConfirm
	ask    *askLine
	pick   *hostPick
	add    *addForm

	histSel   int          // selected deployment in the History tab
	commits   *commitList  // the fleet's commits (c)
	errors    bool         // the selected host's errors in full (E)
	updates   *updatesView // fleet updates (u)
	actions   *actionMenu  // a machine's actions (A)
	healthSet *healthView  // when machines get warnings (W)

	flash    string
	flashErr bool
	busy     bool // an edit is on its way to the hub
	spinning bool // a spinner frame is scheduled
	frame    int  // the spinner's current frame
}

type pending struct {
	question string
	edit     fleet.Edit
	people   *hub.PeopleRequest  // instead of edit
	ops      *hub.OpsRequest     // or this
	updates  *hub.UpdatesRequest // or this
	action   *hub.ActionRequest  // or this
	opsWhat  string
}

// choice asks where a change to one of a user's defaults goes: this machine
// (here) or the user's own file (all), then sends edit there, or for set
// asks for option=value first.
type choice struct {
	question  string
	here, all fleet.Target
	edit      fleet.Edit
	set       bool
}

type prompt struct {
	label  string
	text   []rune
	target fleet.Target
	module string
	add    bool // turning the module on: text is its required options
}

type tickMsg time.Time

type spinMsg struct{}

type editDoneMsg struct {
	edit fleet.Edit
	rev  string
	err  error
}

// New returns the dashboard; run it with tea.NewProgram.
func New(d Deps) Model {
	if d.Every == 0 {
		d.Every = 2 * time.Second
	}
	m := Model{deps: d, snap: d.Load(), w: 100, h: 30}
	if hs := m.hosts(); len(hs) > 0 {
		m.host = hs[0].Name
	}
	if ps := m.people(); len(ps) > 0 {
		m.person = ps[0]
	}
	return m
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.deps.Every, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init starts the refresh timer, and the spinner if a host is busy.
func (m Model) Init() tea.Cmd {
	m, spin := m.spin()
	return tea.Batch(m.tick(), spin)
}

// spinFrames animate hosts with work in flight.
var spinFrames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

const spinEvery = 100 * time.Millisecond

// active reports whether a host's state is work in progress.
func active(s fleetview.State) bool { return s == fleetview.Busy || s == fleetview.Waiting }

// spin schedules the next spinner frame while some host is busy; it stops
// by itself, so an idle dashboard sends nothing.
func (m Model) spin() (Model, tea.Cmd) {
	if m.spinning {
		return m, nil
	}
	busy := m.joinBusy()
	for _, h := range m.hosts() {
		busy = busy || active(h.State)
	}
	if busy {
		m.spinning = true
		return m, tea.Tick(spinEvery, func(time.Time) tea.Msg { return spinMsg{} })
	}
	return m, nil
}

// symbol is a host's marker: a spinner while it is busy.
func (m Model) symbol(s fleetview.State) string {
	if active(s) {
		return spinFrames[m.frame%len(spinFrames)]
	}
	return s.Symbol()
}

func (m Model) hosts() []*fleetview.Host {
	if m.snap.View == nil {
		return nil
	}
	return m.snap.View.Hosts
}

// selected is the selected host, or nil when there are none.
func (m Model) selected() *fleetview.Host {
	for _, h := range m.hosts() {
		if h.Name == m.host {
			return h
		}
	}
	if hs := m.hosts(); len(hs) > 0 {
		return hs[0]
	}
	return nil
}

func (m Model) selectedIndex() int {
	for i, h := range m.hosts() {
		if h.Name == m.host {
			return i
		}
	}
	return 0
}

// Update handles keys, resizes, refreshes and finished edits.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case peopleDoneMsg:
		return m.peopleDone(msg), nil
	case opsDoneMsg:
		return m.opsDone(msg), nil
	case updatesDoneMsg:
		return m.updatesDone(msg), nil
	case actionDoneMsg:
		return m.actionDone(msg), nil
	case probeDoneMsg, joinStartedMsg:
		m = m.joinUpdate(msg)
		return m.spin()
	case tickMsg:
		m.snap = m.deps.Load()
		m = m.refreshUpdates()
		m = m.joinUpdate(msg)
		m, spin := m.spin()
		return m, tea.Batch(m.tick(), spin)
	case spinMsg:
		m.spinning = false
		m.frame++
		return m.spin()
	case editDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.flash, m.flashErr = msg.err.Error(), true
		} else {
			what := strings.SplitN(msg.edit.Message(), ": ", 2)[1]
			m.flash, m.flashErr = fmt.Sprintf("%s (%s): the server builds it, then %s deploys it", what, fleetview.Short(msg.rev), msg.edit.Target.Name), false
			if msg.edit.Target.Kind == "user" {
				m.flash = fmt.Sprintf("%s (%s): built, then deployed wherever %s logs in", what, fleetview.Short(msg.rev), msg.edit.Target.Name)
			}
		}
		m.snap = m.deps.Load()
		return m, nil
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.join != nil && m.join.open {
		return m.joinKey(k)
	}
	if m.typed != nil {
		return m.typedKey(k)
	}
	if m.commits != nil {
		return m.commitsKey(key)
	}
	if m.actions != nil && m.confirm == nil {
		return m.actionsKey(key)
	}
	if m.healthSet != nil && m.confirm == nil {
		return m.healthKey(key)
	}
	if m.errors {
		m.errors = false
		return m, nil
	}
	if m.pick != nil {
		return m.pickKey(key)
	}
	if m.add != nil {
		return m.addKey(k)
	}
	if m.ask != nil {
		return m.askKey(k)
	}
	if m.input != nil {
		return m.inputKey(k)
	}
	if m.choose != nil {
		return m.chooseKey(key)
	}
	if m.confirm != nil {
		switch key {
		case "y", "Y", "enter":
			c := m.confirm
			m.confirm = nil
			if c.people != nil {
				return m.sendPeople(*c.people)
			}
			if c.ops != nil {
				return m.sendOps(*c.ops, c.opsWhat)
			}
			if c.updates != nil {
				return m.sendUpdates(*c.updates, c.opsWhat)
			}
			if c.action != nil {
				return m.sendAction(*c.action)
			}
			return m.send(c.edit)
		default:
			m.confirm = nil
			m.flash = "cancelled"
			m.flashErr = false
		}
		return m, nil
	}
	if m.updates != nil {
		return m.updatesKey(key)
	}
	if m.help {
		m.help = false
		return m, nil
	}
	m.flash = ""

	if m.side == sidePeople {
		if mm, cmd, ok := m.peopleKey(key); ok {
			return mm, cmd
		}
		switch key { // a host's keys mean nothing here
		case " ", "a", "d", "e", "[", "]", "1", "2", "3", "4", "X":
			return m, nil
		}
	}
	if m.side == sideHosts {
		if mm, cmd, ok := m.opsKey(key); ok {
			return mm, cmd
		}
	}
	switch key {
	case "p":
		if m.snap.People != nil {
			m.side = 1 - m.side
			m.scroll = 0
			if m.side == sidePeople && !slices.Contains(m.people(), m.person) {
				m.movePerson(0)
			}
		}
		return m, nil
	case "u":
		if m.deps.Updates != nil {
			return m.openUpdates(), nil
		}
		return m, nil
	case "A":
		if m.side == sideHosts {
			return m.openActions()
		}
		return m, nil
	case "B":
		if h := m.selected(); m.side == sideHosts && h != nil && m.deps.Action != nil {
			if err := m.deps.Person.CanEdit(hostTarget(h)); err != nil {
				m.flash, m.flashErr = err.Error(), true
				return m, nil
			}
			return m.askAction(h.Name, status.Action{Kind: "reboot"}), nil
		}
		return m, nil
	case "W":
		if m.snap.View != nil && m.deps.Health != nil {
			m.healthSet = &healthView{draft: m.snap.View.Health}
		}
		return m, nil
	case "X":
		if m.side == sideHosts {
			return m.confirmRemoveMachine()
		}
		return m, nil
	case "q":
		return m, tea.Quit
	case "?":
		m.help = true
	case "r":
		m.snap = m.deps.Load()
	case "n":
		return m.startJoin()
	case "tab":
		m.focus = (m.focus + 1) % 3
		m.scroll = 0
	case "shift+tab":
		m.focus = (m.focus + 2) % 3
		m.scroll = 0
	case "left", "h":
		if m.focus > focusHosts {
			m.focus = focusHosts
		}
	case "right", "l", "enter":
		if m.focus == focusHosts {
			m.focus = focusMain
		}
	case "]":
		m.tab, m.scroll = (m.tab+1)%len(tabs), 0
	case "[":
		m.tab, m.scroll = (m.tab+len(tabs)-1)%len(tabs), 0
	case "1", "2", "3", "4":
		m.tab, m.scroll = int(key[0]-'1'), 0
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.scroll += 10
	case "pgdown":
		m.scroll = max(0, m.scroll-10)
	case " ", "a", "d":
		if m.tab == tabModules {
			return m.toggle(key)
		}
	case "e":
		if m.tab == tabModules {
			return m.editOption()
		}
	}
	return m, nil
}

func (m *Model) move(d int) {
	if m.side == sidePeople {
		if m.focus == focusHosts {
			m.movePerson(d)
			return
		}
		if m.focus == focusMain {
			m.psel = min(max(m.psel+d, 0), max(0, m.personRows()-1))
			return
		}
	}
	switch {
	case m.focus == focusHosts:
		hs := m.hosts()
		if len(hs) == 0 {
			return
		}
		i := min(max(m.selectedIndex()+d, 0), len(hs)-1)
		m.host, m.modSel, m.scroll = hs[i].Name, 0, 0
	case m.focus == focusMain && m.tab == tabHistory && m.selected() != nil:
		m.histSel = min(max(m.histSel+d, 0), max(0, len(deployments(m.selected()))-1))
	case m.focus == focusMain && m.tab == tabModules:
		rows := m.moduleRows()
		for i := m.modSel + d; i >= 0 && i < len(rows); i += d {
			if !rows[i].header {
				m.modSel = i
				return
			}
		}
	default: // scrolling text: up goes back in time
		m.scroll = max(0, m.scroll-d)
	}
}

// toggle asks to turn the selected module on or off: on this machine, or,
// for one of its user's defaults, here or on all their machines.
func (m Model) toggle(key string) (tea.Model, tea.Cmd) {
	row, ok := m.selectedModule()
	if !ok {
		return m, nil
	}
	e, here := row.entry, row.hostTarget()
	name := e.Module.Name
	on := e.Source == fleet.OnHost || row.fromDefault()
	if (on && key == "a") || (!on && key == "d") {
		return m, nil
	}
	if row.fromDefault() {
		m.choose = &choice{
			question: fmt.Sprintf("Turn %s off:", name),
			here:     here, all: row.userTarget(),
			edit: fleet.Edit{Op: "remove", Module: name},
		}
		return m, nil
	}
	if e.Source == fleet.Off && fleet.Personal(e.Module) && row.user != "" {
		// A personal module: on for this machine, or a new default.
		m.choose = &choice{
			question: fmt.Sprintf("Turn %s on:", name),
			here:     here, all: row.userTarget(),
			edit: fleet.Edit{Op: "add", Module: name},
		}
		return m, nil
	}
	if err := m.deps.Person.CanEdit(here); err != nil {
		m.flash, m.flashErr = err.Error(), true
		return m, nil
	}
	switch {
	case e.Source == fleet.OnHost:
		m.confirm = &pending{
			question: fmt.Sprintf("Turn %s off for %s?", name, row.host),
			edit:     fleet.Edit{Op: "remove", Target: here, Module: name},
		}
	case e.Source == fleet.OffHere:
		m.confirm = &pending{
			question: fmt.Sprintf("Turn %s back on for %s (%s's default)?", name, row.host, e.User),
			edit:     fleet.Edit{Op: "add", Target: here, Module: name},
		}
	case len(required(e.Module)) > 0:
		need := required(e.Module)
		m.input = &prompt{
			label:  fmt.Sprintf("%s on %s needs ", name, row.host),
			text:   []rune(strings.Join(need, "= ") + "="),
			target: here, module: name, add: true,
		}
	default:
		m.confirm = &pending{
			question: fmt.Sprintf("Turn %s on for %s?", name, row.host),
			edit:     fleet.Edit{Op: "add", Target: here, Module: name},
		}
	}
	return m, nil
}

// editOption asks for option=value for the selected module; for one of the
// user's defaults, first whether for this machine or all of theirs.
func (m Model) editOption() (tea.Model, tea.Cmd) {
	row, ok := m.selectedModule()
	if !ok {
		return m, nil
	}
	name := row.entry.Module.Name
	switch {
	case row.fromDefault():
		m.choose = &choice{
			question: fmt.Sprintf("Set an option of %s:", name),
			here:     row.hostTarget(), all: row.userTarget(),
			set: true, edit: fleet.Edit{Module: name},
		}
		return m, nil
	case row.entry.Source != fleet.OnHost:
		m.flash, m.flashErr = fmt.Sprintf("turn %s on first (space)", name), true
		return m, nil
	}
	return m.askOption(row.hostTarget(), name)
}

func (m Model) askOption(t fleet.Target, module string) (tea.Model, tea.Cmd) {
	if err := m.deps.Person.CanEdit(t); err != nil {
		m.flash, m.flashErr = err.Error(), true
		return m, nil
	}
	where := t.Name
	if t.Kind == "user" {
		where = "all of " + t.Name + "'s machines"
	}
	m.input = &prompt{label: fmt.Sprintf("%s on %s: option=value ", module, where), target: t, module: module}
	return m, nil
}

func (m Model) chooseKey(key string) (tea.Model, tea.Cmd) {
	c := m.choose
	var t fleet.Target
	switch key {
	case "t":
		t = c.here
	case "a":
		t = c.all
	case "esc", "n", "q":
		m.choose, m.flash, m.flashErr = nil, "cancelled", false
		return m, nil
	default:
		return m, nil
	}
	m.choose = nil
	if c.set {
		return m.askOption(t, c.edit.Module)
	}
	if err := m.deps.Person.CanEdit(t); err != nil {
		m.flash, m.flashErr = err.Error(), true
		return m, nil
	}
	if mod := m.snap.Catalog.Modules[c.edit.Module]; c.edit.Op == "add" && len(required(mod)) > 0 {
		need := required(mod)
		m.input = &prompt{
			label:  fmt.Sprintf("%s for %s needs ", c.edit.Module, t),
			text:   []rune(strings.Join(need, "= ") + "="),
			target: t, module: c.edit.Module, add: true,
		}
		return m, nil
	}
	e := c.edit
	e.Target = t
	return m.send(e)
}

func (m Model) inputKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.input
	switch k.Type {
	case tea.KeyEsc:
		m.input = nil
		return m, nil
	case tea.KeyEnter:
		m.input = nil
		text := strings.TrimSpace(string(p.text))
		if p.add {
			words, err := splitWords(text)
			if err != nil {
				m.flash, m.flashErr = err.Error(), true
				return m, nil
			}
			opts, err := fleet.ParseAssignments(words)
			if err != nil {
				m.flash, m.flashErr = err.Error(), true
				return m, nil
			}
			return m.send(fleet.Edit{Op: "add", Target: p.target, Module: p.module, Value: opts})
		}
		key, value, ok := strings.Cut(text, "=")
		if !ok || strings.TrimSpace(key) == "" {
			m.flash, m.flashErr = "write option=value, e.g. operation=boot", true
			return m, nil
		}
		e := fleet.Edit{Op: "set", Target: p.target, Module: p.module,
			Path: strings.Split(strings.TrimSpace(key), "."), Value: fleet.ParseValue(strings.TrimSpace(value))}
		if strings.TrimSpace(value) == "" {
			e.Op, e.Value = "unset", nil
		}
		return m.send(e)
	case tea.KeyBackspace:
		if len(p.text) > 0 {
			p.text = p.text[:len(p.text)-1]
		}
	case tea.KeyRunes, tea.KeySpace:
		if k.Type == tea.KeySpace && len(k.Runes) == 0 {
			p.text = append(p.text, ' ')
		}
		p.text = append(p.text, k.Runes...)
	}
	return m, nil
}

// send makes the edit through the hub, off the UI goroutine.
func (m Model) send(e fleet.Edit) (tea.Model, tea.Cmd) {
	if m.busy {
		m.flash, m.flashErr = "one change at a time; the last one is still on its way", true
		return m, nil
	}
	m.busy = true
	m.flash, m.flashErr = strings.SplitN(e.Message(), ": ", 2)[1]+"...", false
	edit := m.deps.Edit
	return m, func() tea.Msg {
		rev, err := edit(e)
		return editDoneMsg{edit: e, rev: rev, err: err}
	}
}

// required lists the options a module cannot be turned on without.
func required(mod *catalog.Module) []string {
	if mod.Options == nil {
		return nil
	}
	var out []string
	if r, ok := mod.Options.Get("required"); ok {
		list, _ := r.([]any)
		for _, k := range list {
			if s, ok := k.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// splitWords splits key=value pairs on spaces, keeping quoted values whole.
func splitWords(s string) ([]string, error) {
	var words []string
	var cur []rune
	quote, in := rune(0), false
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur = append(cur, r)
		case r == '"' || r == '\'':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				words = append(words, string(cur))
				cur, in = nil, false
			}
		default:
			cur, in = append(cur, r), true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed %c", quote)
	}
	if in {
		words = append(words, string(cur))
	}
	return words, nil
}
