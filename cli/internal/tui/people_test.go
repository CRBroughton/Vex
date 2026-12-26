package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/hub"
)

const (
	adaKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOrDtLXrygEh0uessk5PifLw+t6SDKJz08w6u9iQXk9Q ada@laptop"
	gfKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPFqD3bySw+xsk/4JmbB+seHiR7gFlnbBn9zlJyc7fPa gf@macbook"
)

type peopleHarness struct {
	*harness
	asked   []hub.PeopleRequest
	removed []string
}

func newPeopleHarness(t *testing.T, as *access.Person) *peopleHarness {
	h := &peopleHarness{harness: newHarness(t, as)}
	file := &access.File{People: map[string]*access.Person{
		"ada": {Name: "ada", Keys: []string{adaKey}, Hosts: []string{"*"}, Users: []string{"ada"}},
		"gf":  {Name: "gf", Keys: []string{gfKey}, Hosts: []string{"desk"}},
	}}
	load := h.m.deps.Load
	h.m.deps.Load = func() Snapshot {
		s := load()
		s.People = file
		s.Seen = map[string]hub.Seen{"ada": {Time: time.Now().Add(-4 * time.Minute), How: "dashboard"}}
		return s
	}
	h.m.deps.People = func(r hub.PeopleRequest) (hub.EditResponse, error) {
		h.asked = append(h.asked, r)
		return hub.EditResponse{Rev: "abc1234def"}, nil
	}
	h.m.deps.RemoveMachine = func(name string) (string, error) {
		h.removed = append(h.removed, name)
		return "", nil
	}
	h.m.snap = h.m.deps.Load()
	h.m.person = "ada"
	return h
}

func (h *peopleHarness) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			h.press("space")
		} else {
			h.press(string(r))
		}
	}
}

func (h *peopleHarness) last(t *testing.T) hub.PeopleRequest {
	t.Helper()
	if len(h.asked) == 0 {
		t.Fatal("nothing was sent")
	}
	return h.asked[len(h.asked)-1]
}

func TestPeopleAccess(t *testing.T) {
	h := newPeopleHarness(t, admin)
	h.press("p")
	s := h.screen(t)
	for _, want := range []string{"People", "★ ada", "gf", "+ add someone", "Access", "★ admin", "…Xk9Q ada@laptop", "Last seen dashboard, ", "users/ada"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}

	// A key for gf.
	h.press("down", "a")
	h.typeText(gfKey[:20] + "2")
	h.press("enter")
	if r := h.last(t); r.Op != "add-key" || r.Name != "gf" || r.Key != gfKey[:20]+"2" {
		t.Fatalf("%+v", r)
	}

	// Removing gf's only key warns.
	h.press("right", "d")
	if s := h.screen(t); !strings.Contains(s, "gf's last key") {
		t.Fatalf("no warning:\n%s", s)
	}
	h.press("y")
	if r := h.last(t); r.Op != "remove-key" || r.Key != gfKey {
		t.Fatalf("%+v", r)
	}

	// Which machines gf may change.
	h.press("m")
	if s := h.screen(t); !strings.Contains(s, "[x] desk") || !strings.Contains(s, "[ ] server") {
		t.Fatalf("checklist:\n%s", s)
	}
	h.press("down", "space", "enter")
	if r := h.last(t); r.Op != "hosts" || strings.Join(r.Hosts, ",") != "desk,server" {
		t.Fatalf("%+v", r)
	}

	// Admin, then revoke with the name typed.
	h.press("A", "y")
	if r := h.last(t); r.Op != "admin" || !r.Admin || r.Name != "gf" {
		t.Fatalf("%+v", r)
	}
	h.press("X")
	if s := h.screen(t); !strings.Contains(s, "gf loses access") || !strings.Contains(s, "Type gf to revoke") {
		t.Fatalf("no revoke screen:\n%s", s)
	}
	n := len(h.asked)
	h.press("g", "enter")
	if len(h.asked) != n || !strings.Contains(h.screen(t), "type gf exactly") {
		t.Fatal("a wrong name revoked")
	}
	h.press("g", "f", "enter")
	if r := h.last(t); r.Op != "revoke" || r.Name != "gf" {
		t.Fatalf("%+v", r)
	}
	if s := h.screen(t); !strings.Contains(s, "gf revoked (abc1234)") {
		t.Fatalf("no flash:\n%s", s)
	}
}

func TestPeopleNoSelfRevoke(t *testing.T) {
	h := newPeopleHarness(t, admin)
	h.press("p", "X")
	if s := h.screen(t); strings.Contains(s, "Type ada") || !strings.Contains(s, "cannot revoke yourself") {
		t.Fatalf("%s", s)
	}
}

func TestAddSomeone(t *testing.T) {
	h := newPeopleHarness(t, admin)
	h.press("p", "+")
	h.typeText("sam")
	h.press("enter")
	h.typeText("not a key")
	h.press("enter")
	if !strings.Contains(h.screen(t), "paste the one line") {
		t.Fatal("a bad key was taken")
	}
	for range "not a key" {
		h.press("backspace")
	}
	h.m.add.text = []rune(gfKey) // pasted
	h.press("enter")
	h.press("down", "enter") // some machines…
	h.press("down", "space", "enter")
	h.press("enter") // home settings: yes
	r := h.last(t)
	if r.Op != "add" || r.Name != "sam" || r.Key != gfKey || r.Admin || !r.User || strings.Join(r.Hosts, ",") != "server" {
		t.Fatalf("%+v", r)
	}
}

func TestPersonModules(t *testing.T) {
	h := newPeopleHarness(t, admin)
	h.press("p", "2", "right")
	s := h.screen(t)
	if !strings.Contains(s, "Home modules for ada") || !strings.Contains(s, "● git") || !strings.Contains(s, "○ niri") {
		t.Fatalf("%s", s)
	}
	h.press("down", "space", "y")
	if len(h.edits) != 1 || h.edits[0].Op != "add" || h.edits[0].Module != "niri" || h.edits[0].Target != (fleet.Target{Kind: "user", Name: "ada"}) {
		t.Fatalf("%+v", h.edits)
	}
	// Machines: enter goes to the machine.
	h.press("3", "enter")
	if s := h.screen(t); h.m.side != sideHosts || !strings.Contains(s, "desk") {
		t.Fatalf("%s", s)
	}
}

func TestRemoveMachine(t *testing.T) {
	h := newPeopleHarness(t, admin)
	h.press("down", "X") // desk
	s := h.screen(t)
	for _, want := range []string{"Remove desk", "desk leaves the fleet", "gf's machines in fleet.json", "Type desk to remove"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	h.press("d", "e", "s", "k", "enter")
	if len(h.removed) != 1 || h.removed[0] != "desk" {
		t.Fatalf("%v", h.removed)
	}
}

func TestPeopleForSomeoneNotAdmin(t *testing.T) {
	gf := &access.Person{Name: "gf", Keys: []string{gfKey}, Hosts: []string{"desk"}}
	h := newPeopleHarness(t, gf)
	h.press("p")
	s := h.screen(t)
	if strings.Contains(s, "ada") && strings.Contains(s, "★ ada") || strings.Contains(s, "+ add someone") || !strings.Contains(s, "…7fPa gf@macbook") {
		t.Fatalf("%s", s)
	}
	h.press("X", "A", "m")
	if len(h.asked) != 0 || h.m.typed != nil || h.m.pick != nil {
		t.Fatal("someone not an admin changed access")
	}
	h.press("p", "X")
	if !strings.Contains(h.screen(t), "only admins remove machines") {
		t.Fatal("no refusal")
	}
}
