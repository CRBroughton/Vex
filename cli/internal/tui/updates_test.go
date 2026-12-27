package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/hub"
)

func updatesHarness(t *testing.T, as *access.Person) (*harness, *UpdatesInfo, *[]hub.UpdatesRequest) {
	h := newHarness(t, as)
	info := &UpdatesInfo{Settings: hub.DefaultUpdates, Inputs: []string{"home-manager", "vex"},
		Next: time.Now().Add(50 * time.Hour)}
	var sent []hub.UpdatesRequest
	h.m.deps.Updates = func() UpdatesInfo { return *info }
	h.m.deps.UpdatesOp = func(r hub.UpdatesRequest) (hub.EditResponse, error) {
		sent = append(sent, r)
		switch r.Op {
		case "check":
			info.State.Pending = &hub.PendingUpdate{Found: time.Now(), By: "ada", Changes: []hub.InputChange{
				{Input: "nixpkgs", From: "e1f2a3b", To: "9c8d7e6", FromTime: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), ToTime: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}}}
			return hub.EditResponse{Message: "an update was found: nixpkgs"}, nil
		case "settings":
			info.Settings = *r.Settings
		case "apply":
			info.State.Pending = nil
		}
		return hub.EditResponse{Rev: "abc1234def"}, nil
	}
	return h, info, &sent
}

func TestUpdatesSettings(t *testing.T) {
	h, _, sent := updatesHarness(t, admin)
	h.press("u")
	s := h.screen(t)
	for _, want := range []string{"Fleet updates", "◂ week ▸", "◂ Sunday ▸", "◂ 03:00 ▸", "[x] home-manager", "all inputs", "◂ wait for my OK", "Next check"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	// Every month on the 2nd at 04:00, only vex, applied by itself.
	h.press("right")
	if !strings.Contains(h.screen(t), "the 1st of the month") {
		t.Fatal(h.screen(t))
	}
	h.press("down", "right", "down", "right", "right", "down", " ", "down", "down", "right")
	if s := h.screen(t); !strings.Contains(s, "Not saved") || !strings.Contains(s, "[ ] home-manager") || !strings.Contains(s, "apply it by itself") {
		t.Fatalf("%s", s)
	}
	h.press("esc") // unsaved: esc drops
	if h.m.updates != nil {
		t.Fatal("still open")
	}
	h.press("u", "right", "down", "right", "down", "right", "right", "down", " ", "down", "down", "right", "s")
	want := hub.UpdateSettings{Every: "month", Date: 2, At: "04:00", Inputs: []string{"vex"}, Then: "apply", Day: "sunday"}
	if len(*sent) != 1 || (*sent)[0].Op != "settings" {
		t.Fatalf("%+v", *sent)
	}
	got := *(*sent)[0].Settings
	if got.Every != want.Every || got.Date != want.Date || got.At != want.At || strings.Join(got.Inputs, ",") != "vex" || got.Then != want.Then {
		t.Fatalf("%+v", got)
	}
	if s := h.screen(t); !strings.Contains(s, "saved: check for updates on the 2nd of every month at 04:00") || strings.Contains(s, "Not saved") {
		t.Fatalf("%s", s)
	}
	// Both inputs back on is all of them.
	h.press("up", "up", " ")
	if h.m.updates.draft.Inputs != nil {
		t.Fatalf("%v", h.m.updates.draft.Inputs)
	}
}

func TestUpdatesCheckAndApply(t *testing.T) {
	h, _, sent := updatesHarness(t, admin)
	h.press("u", "A")
	if !strings.Contains(h.screen(t), "no update is waiting") {
		t.Fatal(h.screen(t))
	}
	h.press("U")
	s := h.screen(t)
	if !strings.Contains(s, "Waiting for your OK") || !strings.Contains(s, "nixpkgs 2026-11-30 → 2026-12-07 (e1f2a3b → 9c8d7e6)") || !strings.Contains(s, "an update was found") {
		t.Fatalf("%s", s)
	}
	h.press("A")
	if !strings.Contains(h.screen(t), "Apply the update (nixpkgs) to the whole fleet?") {
		t.Fatal(h.screen(t))
	}
	h.press("y")
	if (*sent)[1].Op != "apply" || strings.Contains(h.screen(t), "Waiting for your OK") || !strings.Contains(h.screen(t), "update applied (abc1234)") {
		t.Fatalf("%+v\n%s", *sent, h.screen(t))
	}
}

func TestUpdatesOnlyAdmins(t *testing.T) {
	sam := &access.Person{Name: "sam", Hosts: []string{"desk"}}
	h, _, sent := updatesHarness(t, sam)
	h.press("u")
	if !strings.Contains(h.screen(t), "◂ week ▸") {
		t.Fatal("sam sees the settings")
	}
	h.press("right", "U", "s")
	if len(*sent) != 0 || h.m.updates.draft.Every != "week" || !strings.Contains(h.screen(t), "only admins") {
		t.Fatalf("%+v", *sent)
	}
}

func TestUpdateBadge(t *testing.T) {
	h := newHarness(t, admin)
	if strings.Contains(h.screen(t), "update waiting") {
		t.Fatal("badge with nothing waiting")
	}
	h.m.snap.View.Update = &hub.PendingUpdate{Changes: []hub.InputChange{{Input: "nixpkgs"}, {Input: "vex"}}}
	if s := h.screen(t); !strings.Contains(s, "⬆ update waiting: nixpkgs, vex · u") {
		t.Fatalf("%s", s)
	}
	h.m.snap.View.Update, h.m.snap.View.UpdateError = nil, "nix flake update: error: unable to download"
	if s := h.screen(t); !strings.Contains(s, "✘ checking for updates failed · u") {
		t.Fatalf("%s", s)
	}
	var b strings.Builder
	h.m.snap.View.WriteStatus(&b)
	if !strings.Contains(b.String(), "checking for updates failed (updates says why)") {
		t.Fatal(b.String())
	}
	h.m.snap.View.Update = &hub.PendingUpdate{Changes: []hub.InputChange{{Input: "vex"}}}
	b.Reset()
	h.m.snap.View.WriteStatus(&b)
	if !strings.Contains(b.String(), "update waiting: vex (updates apply applies it)") {
		t.Fatal(b.String())
	}
}

func TestUpdatePreviewRows(t *testing.T) {
	h, info, _ := updatesHarness(t, admin)
	info.State.Pending = &hub.PendingUpdate{Rev: "abc", Changes: []hub.InputChange{{Input: "vex", From: "1111111", To: "2222222"}}}
	h.press("u")
	if s := h.screen(t); !strings.Contains(s, "The server builds it for every machine next") {
		t.Fatalf("%s", s)
	}
	info.Preview = &hub.Preview{Rev: "abc", FinishedAt: time.Now(), Hosts: map[string]hub.PreviewHost{
		"desk":   {Result: "built", Packages: 41, SizeDelta: 12 << 20, Reboot: true, Diff: []string{"firefox: 120.0 → 121.0, +3.2 MiB"}},
		"laptop": {Result: "failed", Log: []string{"evaluating...", "error: option 'vex.desktop.foo' does not exist"}},
		"server": {Result: "held"},
	}}
	h.press("r") // refresh is the tick's job; reopen instead
	h.press("esc", "u")
	s := h.screen(t)
	for _, want := range []string{"Builds on 1 of 2: applying it leaves laptop where they are", "desk    ✔ built   41 store paths change  +12.0 MB  needs a reboot",
		"laptop  ✘ failed  error: option 'vex.desktop.foo' does not exist", "server  held: the update passes it by"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	// Down to desk; d shows its package changes.
	for range 8 {
		h.press("down")
	}
	h.press("up", "up")
	if !strings.Contains(h.screen(t), "d what changes on this machine") {
		t.Fatalf("%s", h.screen(t))
	}
	h.press("d")
	if s := h.screen(t); !strings.Contains(s, "Update: desk") || !strings.Contains(s, "firefox: 120.0 → 121.0") || !strings.Contains(s, "needs a reboot") {
		t.Fatalf("%s", s)
	}
	h.press("esc", "down", "d")
	if s := h.screen(t); !strings.Contains(s, "does not build on laptop") {
		t.Fatalf("%s", s)
	}
	// The badge says it too.
	h.press("esc", "esc")
	h.m.snap.View.Update, h.m.snap.View.Preview = info.State.Pending, info.Preview
	if s := h.screen(t); !strings.Contains(s, "⬆ update ready: builds on 1 of 2 · u") {
		t.Fatalf("%s", s)
	}
}
