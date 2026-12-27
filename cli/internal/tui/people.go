package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// The People side of the dashboard (p): who may use the fleet, their keys
// and machines (Access), their home settings (Modules) and the machines
// they may change (Machines). Every change is one commit, through the hub.

const (
	sideHosts = iota
	sidePeople
)

var personTabs = []string{"Access", "Modules", "Machines"}

const (
	ptAccess = iota
	ptModules
	ptMachines
)

// typedConfirm asks for a name to be typed before something that cannot
// be undone from here: revoking someone, removing a machine.
type typedConfirm struct {
	title  string
	lines  []string
	name   string
	verb   string
	text   []rune
	err    string
	people *hub.PeopleRequest // or
	remove string             // a machine
	action *hub.ActionRequest // or an action (rebooting the server)
}

// askLine is a one-line answer, e.g. a key to add.
type askLine struct {
	label string
	text  []rune
	req   hub.PeopleRequest // Key is the answer
}

// hostPick is a checklist of machines.
type hostPick struct {
	title   string
	hosts   []string
	checked map[string]bool
	cursor  int
	person  string // the hosts op for them, or
	add     bool   // the add form's answer
}

const (
	aName = iota
	aKey
	aAccess
	aUser
)

// addForm adds someone: name, key, what they may change, home settings.
type addForm struct {
	stage  int
	text   []rune
	cursor int
	err    string
	req    hub.PeopleRequest
	access string
}

type peopleDoneMsg struct {
	what string
	resp hub.EditResponse
	err  error
}

func (m Model) admin() bool { return m.deps.Person != nil && m.deps.Person.Admin() }

// people are the names the person may see: everyone for an admin.
func (m Model) people() []string {
	if m.snap.People == nil || m.deps.Person == nil {
		return nil
	}
	if !m.admin() {
		return []string{m.deps.Person.Name}
	}
	var out []string
	for n := range m.snap.People.People {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// selectedPerson is the selected person, nil on "+ add someone".
func (m Model) selectedPerson() *access.Person {
	if m.snap.People == nil || !slices.Contains(m.people(), m.person) {
		return nil
	}
	return m.snap.People.People[m.person]
}

func (m Model) personIndex() int {
	ps := m.people()
	if i := slices.Index(ps, m.person); i >= 0 {
		return i
	}
	if m.person == "" && m.admin() {
		return len(ps) // + add someone
	}
	return 0
}

func (m *Model) movePerson(d int) {
	ps := m.people()
	n := len(ps)
	if m.admin() {
		n++
	}
	if n == 0 {
		return
	}
	i := min(max(m.personIndex()+d, 0), n-1)
	m.person, m.psel = "", 0
	if i < len(ps) {
		m.person = ps[i]
	}
}

// hostNames are the fleet's machines.
func (m Model) hostNames() []string {
	set := map[string]bool{}
	if m.snap.Fleet != nil {
		for n := range m.snap.Fleet.Hosts {
			set[n] = true
		}
	}
	for _, h := range m.hosts() {
		set[h.Name] = true
	}
	var out []string
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// machinesOf are the machines a person may change.
func (m Model) machinesOf(p *access.Person) []string {
	if p.Admin() {
		return m.hostNames()
	}
	return slices.Clone(p.Hosts)
}

func shortKey(k string) string {
	f := strings.Fields(k)
	if len(f) < 2 {
		return k
	}
	s := f[0] + " …" + f[1][max(0, len(f[1])-4):]
	if len(f) > 2 {
		s += " " + strings.Join(f[2:], " ")
	}
	return s
}

func (m Model) sendPeople(req hub.PeopleRequest) (tea.Model, tea.Cmd) {
	if m.busy {
		m.flash, m.flashErr = "one change at a time; the last one is still on its way", true
		return m, nil
	}
	if m.deps.People == nil {
		m.flash, m.flashErr = "this server cannot change fleet.json", true
		return m, nil
	}
	m.busy = true
	m.flash, m.flashErr = "saving...", false
	send := m.deps.People
	return m, func() tea.Msg {
		resp, err := send(req)
		return peopleDoneMsg{what: describe(req), resp: resp, err: err}
	}
}

func describe(r hub.PeopleRequest) string {
	switch r.Op {
	case "add":
		return r.Name + " added"
	case "add-key":
		return "key added for " + r.Name
	case "remove-key":
		return "key removed from " + r.Name
	case "hosts":
		return r.Name + "'s machines saved"
	case "admin":
		if r.Admin {
			return r.Name + " is an admin"
		}
		return r.Name + " is no longer an admin"
	case "revoke":
		return r.Name + " revoked"
	}
	return r.Op
}

func (m Model) removeCmd(name string) tea.Cmd {
	remove := m.deps.RemoveMachine
	return func() tea.Msg {
		msg, err := remove(name)
		return peopleDoneMsg{what: name + " removed from the fleet", resp: hub.EditResponse{Message: msg}, err: err}
	}
}

func (m Model) peopleDone(msg peopleDoneMsg) Model {
	m.busy = false
	if msg.err != nil {
		m.flash, m.flashErr = msg.err.Error(), true
	} else {
		m.flash, m.flashErr = msg.what, false
		if msg.resp.Rev != "" {
			m.flash += " (" + msg.resp.Rev[:min(7, len(msg.resp.Rev))] + ")"
		}
		if msg.resp.Message != "" {
			m.flash += "; " + msg.resp.Message
		}
	}
	m.snap = m.deps.Load()
	if ps := m.people(); m.person != "" && m.selectedPerson() == nil && len(ps) > 0 {
		m.person = ps[0]
	}
	return m
}

// confirmRemoveMachine asks for the selected machine's name, then removes it.
func (m Model) confirmRemoveMachine() (tea.Model, tea.Cmd) {
	h := m.selected()
	switch {
	case !m.admin():
		m.flash, m.flashErr = "only admins remove machines (fleet.json)", true
		return m, nil
	case h == nil || m.deps.RemoveMachine == nil:
		return m, nil
	}
	var who []string
	if m.snap.People != nil {
		for n, p := range m.snap.People.People {
			if slices.Contains(p.Hosts, h.Name) {
				who = append(who, n+"'s")
			}
		}
	}
	sort.Strings(who)
	access := "    • it leaves fleet.json"
	if len(who) > 0 {
		access = "    • it leaves " + strings.Join(who, ", ") + " machines in fleet.json"
	}
	m.typed = &typedConfirm{title: "Remove " + h.Name, name: h.Name, verb: "remove", remove: h.Name, lines: []string{
		yellow.Render(bold.Render("⚠  " + h.Name + " leaves the fleet, in one commit:")), "",
		"    • hosts/" + h.Name + " and its secrets are deleted",
		"    • shared secrets are re-encrypted without its key",
		access,
		"    • its Tailscale device goes (with an OAuth client)", "",
		"The machine keeps running what it has, with no updates.",
		"Wipe it or switch it off.",
	}}
	return m, nil
}

func (m Model) confirmRevoke(p *access.Person) (tea.Model, tea.Cmd) {
	lines := []string{
		yellow.Render(bold.Render("⚠  " + p.Name + " loses access, in one commit:")), "",
		fmt.Sprintf("    • their %d key(s) leave fleet.json: ssh vex@server refuses them at once", len(p.Keys)),
	}
	if p.Admin() {
		lines = append(lines, "    • they stop being an admin: secrets the server can open are re-encrypted")
	}
	lines = append(lines,
		"    • their machines and home settings stay in the fleet", "",
		"What they could read, they may have kept: rotate those secrets.")
	m.typed = &typedConfirm{title: "Revoke " + p.Name, name: p.Name, verb: "revoke", lines: lines,
		people: &hub.PeopleRequest{Op: "revoke", Name: p.Name}}
	return m, nil
}

func (m Model) typedKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.typed
	switch k.Type {
	case tea.KeyEsc:
		m.typed, m.flash, m.flashErr = nil, "cancelled; nothing was changed", false
	case tea.KeyBackspace:
		if len(t.text) > 0 {
			t.text = t.text[:len(t.text)-1]
		}
	case tea.KeyRunes:
		t.text, t.err = append(t.text, k.Runes...), ""
	case tea.KeyEnter:
		if strings.TrimSpace(string(t.text)) != t.name {
			t.err, t.text = "type "+t.name+" exactly, or esc to stop", nil
			return m, nil
		}
		m.typed = nil
		if t.people != nil {
			return m.sendPeople(*t.people)
		}
		if t.action != nil {
			return m.sendAction(*t.action)
		}
		m.busy = true
		m.flash, m.flashErr = "removing "+t.remove+"...", false
		return m, m.removeCmd(t.remove)
	}
	return m, nil
}

func (m Model) askKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	a := m.ask
	switch k.Type {
	case tea.KeyEsc:
		m.ask = nil
	case tea.KeyBackspace:
		if len(a.text) > 0 {
			a.text = a.text[:len(a.text)-1]
		}
	case tea.KeyRunes, tea.KeySpace:
		if k.Type == tea.KeySpace && len(k.Runes) == 0 {
			a.text = append(a.text, ' ')
		}
		a.text = append(a.text, k.Runes...)
	case tea.KeyEnter:
		m.ask = nil
		req := a.req
		req.Key = strings.TrimSpace(string(a.text))
		if req.Key == "" {
			return m, nil
		}
		return m.sendPeople(req)
	}
	return m, nil
}

func (m Model) pickKey(key string) (tea.Model, tea.Cmd) {
	p := m.pick
	switch key {
	case "esc":
		m.pick = nil
		if p.add {
			m.add.stage = aAccess // back to the question before
		}
	case "up", "k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j":
		p.cursor = min(len(p.hosts)-1, p.cursor+1)
	case " ", "x":
		if len(p.hosts) > 0 {
			h := p.hosts[p.cursor]
			p.checked[h] = !p.checked[h]
		}
	case "enter":
		var hosts []string
		for _, h := range p.hosts {
			if p.checked[h] {
				hosts = append(hosts, h)
			}
		}
		m.pick = nil
		if p.add {
			m.add.req.Hosts = hosts
			m.add.stage, m.add.cursor = aUser, 0
			return m, nil
		}
		return m.sendPeople(hub.PeopleRequest{Op: "hosts", Name: p.person, Hosts: hosts})
	}
	return m, nil
}

var accessChoices = []Choice{
	{"own", "their own machines (none yet: vex join gives them one)"},
	{"some", "some machines…"},
	{"admin", "everything (admin)"},
}

var userChoices = []Choice{
	{"yes", "users/<name>: their home settings, on every machine they use"},
	{"no", "not now"},
}

func (m Model) addKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.add
	key := k.String()
	if key == "esc" {
		m.add, m.flash, m.flashErr = nil, "cancelled; nothing was changed", false
		return m, nil
	}
	switch f.stage {
	case aAccess, aUser:
		cs := accessChoices
		if f.stage == aUser {
			cs = userChoices
		}
		switch key {
		case "up", "k":
			f.cursor = max(0, f.cursor-1)
		case "down", "j":
			f.cursor = min(len(cs)-1, f.cursor+1)
		case "enter":
			v := cs[f.cursor].Value
			if f.stage == aUser {
				f.req.User = v == "yes"
				req := f.req
				m.add = nil
				return m.sendPeople(req)
			}
			f.access = v
			f.req.Admin = v == "admin"
			f.req.Hosts = nil
			if v == "some" {
				m.pick = &hostPick{title: "Machines " + f.req.Name + " may change", hosts: m.hostNames(), checked: map[string]bool{}, add: true}
				return m, nil
			}
			f.stage, f.cursor = aUser, 0
		}
		return m, nil
	}
	switch k.Type {
	case tea.KeyBackspace:
		if len(f.text) > 0 {
			f.text = f.text[:len(f.text)-1]
		}
	case tea.KeyRunes, tea.KeySpace:
		if k.Type == tea.KeySpace && len(k.Runes) == 0 {
			f.text = append(f.text, ' ')
		}
		f.text, f.err = append(f.text, k.Runes...), ""
	case tea.KeyEnter:
		v := strings.TrimSpace(string(f.text))
		switch f.stage {
		case aName:
			if err := onboard.CheckName(v); err != nil {
				f.err = err.Error()
				return m, nil
			}
			if m.snap.People != nil && m.snap.People.People[v] != nil {
				f.err = v + " is in the fleet already"
				return m, nil
			}
			f.req.Name, f.stage, f.text = v, aKey, nil
		case aKey:
			if len(strings.Fields(v)) < 2 || !strings.HasPrefix(v, "ssh-") && !strings.HasPrefix(v, "ecdsa-") {
				f.err = "paste the one line of their .pub file (ssh-ed25519 AAAA… name)"
				return m, nil
			}
			f.req.Key, f.stage, f.text, f.cursor = v, aAccess, nil, 0
		}
	}
	return m, nil
}

// peopleKey handles keys on the People side; false: not one of its own.
func (m Model) peopleKey(key string) (tea.Model, tea.Cmd, bool) {
	switch key {
	case "]":
		m.ptab, m.psel = (m.ptab+1)%len(personTabs), 0
		return m, nil, true
	case "[":
		m.ptab, m.psel = (m.ptab+len(personTabs)-1)%len(personTabs), 0
		return m, nil, true
	case "1", "2", "3":
		m.ptab, m.psel = int(key[0]-'1'), 0
		return m, nil, true
	case "+":
		return m.startAdd()
	}
	p := m.selectedPerson()
	if p == nil {
		if key == "enter" || key == "right" || key == "l" {
			return m.startAdd()
		}
		return m, nil, false
	}
	self := m.deps.Person != nil && p.Name == m.deps.Person.Name
	switch m.ptab {
	case ptAccess:
		switch key {
		case "a":
			m.ask = &askLine{label: "SSH key for " + p.Name + " (one line of a .pub file): ", req: hub.PeopleRequest{Op: "add-key", Name: p.Name}}
			return m, nil, true
		case "d":
			if m.focus != focusMain || m.psel >= len(p.Keys) {
				m.flash, m.flashErr = "select a key first (→, then ↑↓)", true
				return m, nil, true
			}
			k := p.Keys[m.psel]
			q := "Remove " + shortKey(k) + " from " + p.Name + "?"
			if len(p.Keys) == 1 {
				q = "That is " + p.Name + "'s last key: they cannot ssh vex@server after. Remove it?"
			}
			m.confirm = &pending{question: q, people: &hub.PeopleRequest{Op: "remove-key", Name: p.Name, Key: k}}
			return m, nil, true
		case "m":
			if !m.admin() || p.Admin() {
				m.flash, m.flashErr = p.Name+" may change every machine (admin)", false
				if !m.admin() {
					m.flash, m.flashErr = "only admins change who may change what", true
				}
				return m, nil, true
			}
			checked := map[string]bool{}
			for _, h := range p.Hosts {
				checked[h] = true
			}
			m.pick = &hostPick{title: "Machines " + p.Name + " may change", hosts: m.hostNames(), checked: checked, person: p.Name}
			return m, nil, true
		case "A":
			if !m.admin() {
				return m, nil, true
			}
			if p.Admin() {
				m.confirm = &pending{question: p.Name + " stops being an admin; secrets are re-encrypted without their keys. Go on?",
					people: &hub.PeopleRequest{Op: "admin", Name: p.Name, Admin: false}}
			} else {
				m.confirm = &pending{question: "Make " + p.Name + " an admin? They may change everything, and open the fleet's secrets.",
					people: &hub.PeopleRequest{Op: "admin", Name: p.Name, Admin: true}}
			}
			return m, nil, true
		case "X":
			if !m.admin() || self {
				m.flash, m.flashErr = "you cannot revoke yourself; ask another admin", true
				if !m.admin() {
					m.flash = "only admins revoke access"
				}
				return m, nil, true
			}
			mm, cmd := m.confirmRevoke(p)
			return mm, cmd, true
		}
	case ptModules:
		switch key {
		case " ", "e":
			mm, cmd := m.userModuleKey(p, key)
			return mm, cmd, true
		}
	case ptMachines:
		if key == "enter" && m.focus == focusMain {
			ms := m.machinesOf(p)
			if m.psel < len(ms) {
				m.side, m.host, m.focus, m.tab = sideHosts, ms[m.psel], focusMain, tabStatus
			}
			return m, nil, true
		}
	}
	return m, nil, false
}

func (m Model) startAdd() (tea.Model, tea.Cmd, bool) {
	if !m.admin() {
		m.flash, m.flashErr = "only admins add people", true
		return m, nil, true
	}
	m.add = &addForm{req: hub.PeopleRequest{Op: "add"}}
	return m, nil, true
}

// userModules are the personal modules, and the user's own settings.
func (m Model) userModules(name string) (mods []string, on map[string]any) {
	on = map[string]any{}
	if m.snap.Catalog == nil {
		return nil, on
	}
	for n, mod := range m.snap.Catalog.Modules {
		if fleet.Personal(mod) {
			mods = append(mods, n)
		}
	}
	sort.Strings(mods)
	if m.snap.Fleet != nil {
		if f := m.snap.Fleet.Users[name]; f != nil && f.Doc != nil {
			if o := f.Doc.Object("modules"); o != nil {
				for _, k := range o.Keys() {
					v, _ := o.Get(k)
					on[k] = v
				}
			}
		}
	}
	return mods, on
}

func (m Model) hasHome(name string) bool {
	return m.snap.Fleet != nil && m.snap.Fleet.Users[name] != nil
}

func (m Model) userModuleKey(p *access.Person, key string) (tea.Model, tea.Cmd) {
	if !m.hasHome(p.Name) || m.focus != focusMain {
		return m, nil
	}
	mods, on := m.userModules(p.Name)
	if m.psel >= len(mods) {
		return m, nil
	}
	name := mods[m.psel]
	t := fleet.Target{Kind: "user", Name: p.Name}
	if err := m.deps.Person.CanEdit(t); err != nil {
		m.flash, m.flashErr = err.Error(), true
		return m, nil
	}
	_, isOn := on[name]
	if key == "e" {
		if !isOn {
			m.flash, m.flashErr = fmt.Sprintf("turn %s on first (space)", name), true
			return m, nil
		}
		return m.askOption(t, name)
	}
	if isOn {
		m.confirm = &pending{question: fmt.Sprintf("Turn %s off for %s, on every machine they use?", name, p.Name),
			edit: fleet.Edit{Op: "remove", Target: t, Module: name}}
		return m, nil
	}
	if need := required(m.snap.Catalog.Modules[name]); len(need) > 0 {
		m.input = &prompt{label: fmt.Sprintf("%s for %s needs ", name, p.Name),
			text: []rune(strings.Join(need, "= ") + "="), target: t, module: name, add: true}
		return m, nil
	}
	m.confirm = &pending{question: fmt.Sprintf("Turn %s on for %s, on every machine they use?", name, p.Name),
		edit: fleet.Edit{Op: "add", Target: t, Module: name}}
	return m, nil
}

// --- drawing ---

func (m Model) sideTitle() string {
	h, p := dim.Render("Hosts"), dim.Render("People")
	if m.side == sideHosts {
		h = bold.Render(green.Render("Hosts"))
	} else {
		p = bold.Render(green.Render("People"))
	}
	if m.snap.People == nil {
		return " " + h + " "
	}
	return " " + h + dim.Render(" ─ ") + p + " "
}

func (m Model) peopleLines(w, n int) []string {
	ps := m.people()
	sel := m.personIndex()
	var out []string
	nameW := 4
	for _, name := range ps {
		nameW = max(nameW, len(name))
	}
	for i, name := range ps {
		p := m.snap.People.People[name]
		mark, what := " ", fmt.Sprintf("%d machines", len(p.Hosts))
		if len(p.Hosts) == 1 {
			what = "1 machine"
		}
		if p.Admin() {
			mark, what = yellow.Render("★"), "admin"
		}
		if len(p.Keys) == 0 {
			what += " · no keys"
		}
		line := mark + " " + fit(name, nameW) + "  " + dim.Render(what)
		if i == sel {
			line = inverse.Render(fit(ansi.Strip(line), w))
		}
		out = append(out, line)
	}
	if m.admin() {
		line := green.Render("+") + " add someone"
		if sel == len(ps) {
			line = inverse.Render(fit(ansi.Strip(line), w))
		}
		out = append(out, line)
	}
	return tail(out, n, 0)
}

func (m Model) personTitle() string {
	name := "add someone"
	if p := m.selectedPerson(); p != nil {
		name = p.Name
	}
	var ts []string
	for i, t := range personTabs {
		if i == m.ptab {
			t = bold.Render(green.Render(t))
		} else {
			t = dim.Render(t)
		}
		ts = append(ts, t)
	}
	return " " + bold.Render(name) + "  " + strings.Join(ts, dim.Render(" │ ")) + " "
}

func (m Model) personLines(w, rows int) []string {
	p := m.selectedPerson()
	if p == nil {
		return []string{"Add someone to the fleet: their name, their SSH key, and what they", "may change. Press enter."}
	}
	switch m.ptab {
	case ptModules:
		return m.personModuleLines(p, w)
	case ptMachines:
		return m.personMachineLines(p, w)
	}
	return m.accessLines(p, w)
}

func (m Model) row(i int, line string, w int) string {
	if m.focus == focusMain && i == m.psel {
		return inverse.Render(fit(" ▸ "+ansi.Strip(line), w))
	}
	return "   " + line
}

func (m Model) accessLines(p *access.Person, w int) []string {
	role := "may change the machines below, and their own keys"
	if p.Admin() {
		role = yellow.Render("★ admin") + "   " + dim.Render("may change everything, add machines and people")
	}
	ms := m.machinesOf(p)
	machines := strings.Join(ms, "  ")
	if len(ms) == 0 {
		machines = dim.Render("none yet")
	}
	home := dim.Render("none")
	if m.hasHome(p.Name) {
		home = "users/" + p.Name
	}
	out := []string{
		dim.Render("Role      ") + role,
		dim.Render("Machines  ") + machines,
		dim.Render("Home      ") + home,
		"",
		bold.Render("SSH keys"),
	}
	for i, k := range p.Keys {
		out = append(out, m.row(i, shortKey(k), w))
	}
	if len(p.Keys) == 0 {
		out = append(out, "   "+red.Render("no keys: they cannot ssh vex@server"))
	}
	if s, ok := m.snap.Seen[p.Name]; ok && m.snap.View != nil {
		out = append(out, "", dim.Render("Last seen ")+s.How+dim.Render(", "+m.snap.View.Ago(s.Time)))
	} else {
		out = append(out, "", dim.Render("Last seen never"))
	}
	return out
}

func (m Model) personModuleLines(p *access.Person, w int) []string {
	if !m.hasHome(p.Name) {
		return []string{p.Name + " has no home settings (users/" + p.Name + "/vex.json).",
			dim.Render("vex join with them as the machine's user makes them.")}
	}
	mods, on := m.userModules(p.Name)
	out := []string{dim.Render("Home modules for " + p.Name + ", on every machine they use"), ""}
	nameW := 4
	for _, n := range mods {
		nameW = max(nameW, len(n))
	}
	for i, n := range mods {
		mark, detail := dim.Render("○"), dim.Render(m.snap.Catalog.Modules[n].Description)
		line := ""
		if v, ok := on[n]; ok {
			mark = green.Render("●")
			if o, ok := v.(interface{ Len() int }); ok && o.Len() > 0 {
				detail = cyan.Render(compact(v)) + "  " + detail
			}
		}
		line = mark + " " + fit(n, nameW) + "  " + detail
		out = append(out, m.row(i, line, w))
	}
	return out
}

func (m Model) personMachineLines(p *access.Person, w int) []string {
	ms := m.machinesOf(p)
	if len(ms) == 0 {
		return []string{p.Name + " may change no machines yet.", dim.Render("vex join with them as the user, or m on the Access tab.")}
	}
	byName := map[string]string{}
	var out []string
	for _, h := range m.hosts() {
		byName[h.Name] = stateStyle(h.State).Render(m.symbol(h.State)) + " " + "%s  " + dim.Render(h.Summary)
	}
	nameW := 4
	for _, n := range ms {
		nameW = max(nameW, len(n))
	}
	for i, n := range ms {
		line := dim.Render("○") + " " + fit(n, nameW) + "  " + dim.Render("not reporting")
		if f, ok := byName[n]; ok {
			line = fmt.Sprintf(f, fit(n, nameW))
		}
		out = append(out, m.row(i, line, w))
	}
	return out
}

func (m Model) typedLines() []string {
	t := m.typed
	out := append([]string{""}, t.lines...)
	out = append(out, "", bold.Render("Type "+t.name+" to "+t.verb)+"  "+bold.Render(string(t.text))+inverse.Render(" "))
	if t.err != "" {
		out = append(out, "", red.Render(t.err))
	}
	return out
}

func (m Model) pickLines(w int) []string {
	p := m.pick
	out := []string{bold.Render(p.title), ""}
	owners := map[string][]string{}
	if m.snap.People != nil {
		for n, per := range m.snap.People.People {
			if !per.Admin() && n != p.person {
				for _, h := range per.Hosts {
					owners[h] = append(owners[h], n+"'s")
				}
			}
		}
	}
	for i, h := range p.hosts {
		box := "[ ]"
		if p.checked[h] {
			box = green.Render("[x]")
		}
		line := box + " " + h
		if o := owners[h]; len(o) > 0 {
			sort.Strings(o)
			line += "  " + dim.Render(strings.Join(o, ", "))
		}
		if i == p.cursor {
			line = inverse.Render(fit(" ▸ "+ansi.Strip(line), w))
		} else {
			line = "   " + line
		}
		out = append(out, line)
	}
	return out
}

func (m Model) addLines(w int) []string {
	f := m.add
	cursor := inverse.Render(" ")
	var out []string
	if f.stage > aName {
		out = append(out, answerLine("Name", f.req.Name, ""))
	}
	if f.stage > aKey {
		out = append(out, answerLine("SSH key", shortKey(f.req.Key), ""))
	}
	if f.stage > aAccess {
		what := map[string]string{"own": "their own machines", "admin": "everything (admin)"}[f.access]
		if f.access == "some" {
			what = strings.Join(f.req.Hosts, ", ")
			if what == "" {
				what = "no machines yet"
			}
		}
		out = append(out, answerLine("Changes", what, ""))
	}
	if len(out) > 0 {
		out = append(out, "")
	}
	field := func(label, q string) {
		out = append(out, bold.Render(q), dim.Render(fmt.Sprintf("%-8s", label))+bold.Render(string(f.text))+cursor)
	}
	pick := func(q string, cs []Choice) {
		out = append(out, bold.Render(q))
		for i, c := range cs {
			row := fmt.Sprintf("%-6s %s", "", c.Desc)
			row = c.Desc
			if i == f.cursor {
				out = append(out, inverse.Render(fit(" ▸ "+row, w-2)))
			} else {
				out = append(out, "   "+row)
			}
		}
	}
	switch f.stage {
	case aName:
		field("Name", "Their name (lowercase, as in fleet.json)")
	case aKey:
		field("SSH key", "Their SSH public key (the one line of their .pub file)")
	case aAccess:
		pick("What may they change?", accessChoices)
	case aUser:
		cs := slices.Clone(userChoices)
		cs[0].Desc = strings.ReplaceAll(cs[0].Desc, "<name>", f.req.Name)
		pick("Also make their home settings?", cs)
	}
	if f.err != "" {
		out = append(out, "", red.Render(f.err))
	}
	return out
}

func (m Model) peopleKeysHelp() string {
	p := m.selectedPerson()
	if p == nil {
		return "enter add someone  p hosts  ? help"
	}
	switch m.ptab {
	case ptModules:
		return "space on/off  e set option  [ ] tabs  p hosts"
	case ptMachines:
		return "enter go to the machine  [ ] tabs  p hosts"
	}
	if !m.admin() {
		return "a add key  d remove key  [ ] tabs  p hosts"
	}
	return "a add key  d remove key  m machines  A admin on/off  X revoke " + p.Name + "  [ ] tabs  p hosts"
}

// personRows is how many rows the person's tab can select.
func (m Model) personRows() int {
	p := m.selectedPerson()
	if p == nil {
		return 0
	}
	switch m.ptab {
	case ptModules:
		if !m.hasHome(p.Name) {
			return 0
		}
		mods, _ := m.userModules(p.Name)
		return len(mods)
	case ptMachines:
		return len(m.machinesOf(p))
	}
	return len(p.Keys)
}
