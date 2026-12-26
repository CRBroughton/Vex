package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// joinHarness is the dashboard of an admin on a server that can install.
func joinHarness(t *testing.T) (*harness, *[]hub.JoinRequest, *bool) {
	h := newHarness(t, admin)
	var started []hub.JoinRequest
	allowed := false
	probe, err := onboard.ParseProbe("boot=uefi\narch=x86_64\ncpus=4\nmemory=8\ndisk=/dev/vda 85899345920\nparts=/dev/vda 3\nos=Ubuntu 24.04\n")
	if err != nil {
		t.Fatal(err)
	}
	h.m.deps.InstallKey = "ssh-ed25519 AAAAINSTALL vex-install@server"
	h.m.deps.Server = "server"
	h.m.deps.Kinds = []Choice{{"laptop", "battery"}, {"desktop", "a desktop"}, {"server", "no desktop"}, {"none", "nothing"}}
	h.m.deps.Probe = func(target string) (hub.ProbeResponse, error) {
		if target != "203.0.113.24" {
			return hub.ProbeResponse{}, errors.New("cannot reach root@" + target)
		}
		if !allowed {
			return hub.ProbeResponse{NoAccess: true}, nil
		}
		return hub.ProbeResponse{Probe: probe}, nil
	}
	h.m.deps.Join = func(r hub.JoinRequest) error {
		started = append(started, r)
		return nil
	}
	h.m.deps.JoinState = func(name string) (hub.JoinState, []string, error) {
		now := time.Now()
		return hub.JoinState{Steps: []hub.JoinStep{
			{Title: "Added to fleet", State: "done", Note: "a1b2c3d", Start: now.Add(-time.Minute), End: now.Add(-50 * time.Second)},
			{Title: "Install NixOS from server’s cache", State: "active", Start: now.Add(-30 * time.Second)},
			{Title: "Commit hardware config", State: "pending"},
		}}, []string{"copying path '/nix/store/abc-glibc' from 'ssh-ng://nix-ssh@server'"}, nil
	}
	return h, &started, &allowed
}

func TestJoinFromTheDashboard(t *testing.T) {
	h, started, allowed := joinHarness(t)
	h.press("n")
	if s := h.screen(t); !strings.Contains(s, "New machine") || !strings.Contains(s, "Where is the machine?") {
		t.Fatalf("no form:\n%s", s)
	}
	h.press("2", "0", "3", ".", "0", ".", "1", "1", "3", ".", "2", "4", "enter")
	// It does not let the server in yet: how to.
	s := h.screen(t)
	for _, want := range []string{"does not let the server in yet", "ssh vex@server install-key |", "ssh root@203.0.113.24 'cat >> .ssh/authorized_keys'"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	*allowed = true
	h.press("enter")
	if s := h.screen(t); !strings.Contains(s, "Ubuntu 24.04 · 4 CPU · 8 GB") || !strings.Contains(s, "Name it") {
		t.Fatalf("after the probe:\n%s", s)
	}
	h.press("d", "e", "s", "k", "enter") // desk is in the fleet: a replace
	if s := h.screen(t); !strings.Contains(s, "replaces the one in the fleet") || !strings.Contains(s, "▸ ada") {
		t.Fatalf("user list:\n%s", s)
	}
	h.press("enter")         // ada
	h.press("down", "enter") // kind: none (no battery; down stops at the end)
	h.press("enter")         // /dev/vda
	s = h.screen(t)
	if !strings.Contains(s, "This erases /dev/vda on 203.0.113.24") || !strings.Contains(s, "and replaces desk") {
		t.Fatalf("no warning:\n%s", s)
	}
	h.press("d", "e", "x", "enter")
	if len(*started) != 0 || !strings.Contains(h.screen(t), "type desk exactly") {
		t.Fatal("a wrong name started the install")
	}
	h.press("d", "e", "s", "k", "enter")
	if len(*started) != 1 {
		t.Fatalf("started: %+v", *started)
	}
	want := hub.JoinRequest{Target: "203.0.113.24", Name: "desk", User: "ada", Kind: "none", Disk: "/dev/vda", Replace: true}
	if got := (*started)[0]; got != want {
		t.Fatalf("request %+v, want %+v", got, want)
	}
	s = h.screen(t)
	for _, want := range []string{"Joining desk", "✔  Added to fleet", "a1b2c3d", "Install NixOS from server’s cache", "○  Commit hardware config", "│ copying path", "esc hide"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	// Hidden, it keeps going; n shows it again.
	h.press("esc")
	if s := h.screen(t); strings.Contains(s, "Joining desk") || !strings.Contains(s, "keeps joining") {
		t.Fatalf("not hidden:\n%s", s)
	}
	h.press("n")
	if !strings.Contains(h.screen(t), "Joining desk") {
		t.Fatal("n did not show the join again")
	}
}

func TestJoinNeedsAnAdmin(t *testing.T) {
	h, _, _ := joinHarness(t)
	h.m.deps.Person = &access.Person{Name: "gf", Hosts: []string{"desk"}}
	h.press("n")
	if s := h.screen(t); strings.Contains(s, "New machine") || !strings.Contains(s, "only admins") {
		t.Fatalf("%s", s)
	}
	h.m.deps.Person, h.m.deps.Join = admin, nil
	h.press("n")
	if s := h.screen(t); !strings.Contains(s, "cannot add machines") {
		t.Fatalf("%s", s)
	}
}

func TestJoinCancelChangesNothing(t *testing.T) {
	h, started, _ := joinHarness(t)
	h.press("n", "1", "esc")
	if s := h.screen(t); strings.Contains(s, "New machine") || !strings.Contains(s, "nothing was changed") || len(*started) > 0 {
		t.Fatalf("%s", s)
	}
}

func TestJoinAPi(t *testing.T) {
	h, started, _ := joinHarness(t)
	h.press("n")
	if !strings.Contains(h.screen(t), "For a Raspberry Pi, type") {
		t.Fatal(h.screen(t))
	}
	h.press("p", "i", "enter")
	if s := h.screen(t); !strings.Contains(s, "Raspberry Pi 4") || !strings.Contains(s, "Name it") {
		t.Fatalf("%s", s)
	}
	h.press("k", "i", "t", "c", "h", "e", "n", "enter")
	h.press("enter") // ada
	if s := h.screen(t); !strings.Contains(s, "▸ server") {
		t.Fatalf("a Pi is a server to start with:\n%s", s)
	}
	h.press("enter")
	s := h.screen(t)
	if strings.Contains(s, "Install to?") || strings.Contains(s, "erases") || !strings.Contains(s, "builds its SD card image") {
		t.Fatalf("%s", s)
	}
	h.press("k", "i", "t", "c", "h", "e", "n", "enter")
	if len(*started) != 1 {
		t.Fatalf("%+v", *started)
	}
	got := (*started)[0]
	if got.Board != "raspberry-pi-4" || got.Target != "" || got.Disk != "" || got.Name != "kitchen" || got.Kind != "server" {
		t.Fatalf("%+v", got)
	}
}

func TestJoinAPi3(t *testing.T) {
	h, started, _ := joinHarness(t)
	h.press("n", "p", "i", "3", "enter")
	if !strings.Contains(h.screen(t), "Raspberry Pi 3") {
		t.Fatal(h.screen(t))
	}
	h.press("o", "l", "d", "enter", "enter", "enter", "o", "l", "d", "enter")
	if len(*started) != 1 || (*started)[0].Board != "raspberry-pi-3" {
		t.Fatalf("%+v", *started)
	}
}
