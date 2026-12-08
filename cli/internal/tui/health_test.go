package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

func healthHarness(t *testing.T, as *access.Person) (*harness, *[]hub.ActionRequest, *[]hub.HealthSettings) {
	h := newHarness(t, as)
	h.m.deps.Server = "server"
	h.m.snap.View.Health = hub.DefaultHealth
	var acts []hub.ActionRequest
	var sets []hub.HealthSettings
	h.m.deps.Action = func(r hub.ActionRequest) (hub.EditResponse, error) {
		acts = append(acts, r)
		return hub.EditResponse{Message: "it runs within a minute, once " + r.Host + " reports"}, nil
	}
	h.m.deps.Health = func(s hub.HealthSettings) (hub.EditResponse, error) {
		sets = append(sets, s)
		return hub.EditResponse{Rev: "abc1234def"}, nil
	}
	gb := int64(1 << 30)
	for _, host := range h.m.snap.View.Hosts {
		if host.Name == "desk" {
			r := host.Report.Report
			r.NeedsReboot, r.ActionsVerified = true, true
			r.Health = &status.Health{Disks: []status.Disk{{Mount: "/", Size: 100 * gb, Used: 91 * gb}, {Mount: "/boot", Size: gb, Used: gb / 2}},
				MemTotal: 8 * gb, MemUsed: 2 * gb, Load1: 0.42, CPUs: 4, Generations: 14, Kernel: "6.12.10", Booted: "6.12.9"}
			r.Units = []status.Unit{{Name: "sshd.service", Active: "active"}, {Name: "syncthing.service", Active: "failed"}, {Name: "tailscaled.service", Active: "active"}}
			host.Actions = []hub.ActionRecord{{Action: status.Action{ID: 1, Kind: "gc", Keep: 5, By: "ada"}, State: "done", Output: "kept 5 generations; 1201 store paths deleted, 6243.12 MiB freed", Done: time.Now()}}
		}
	}
	return h, &acts, &sets
}

func TestHealthSection(t *testing.T) {
	h, _, _ := healthHarness(t, admin)
	h.selectHost(t, "desk")
	s := h.screen(t)
	for _, want := range []string{"Health", "91%  ▓▓▓▓▓▓▓▓▓░", "/boot     50%", "Memory", "0.42", "(4 cores)", "6.12.9 running, 6.12.10 after a reboot", "B reboots it",
		"Actions", "clean up the Nix store (keep 5 generations) ada: ✔ kept 5 generations"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
}

func TestActionMenu(t *testing.T) {
	h, acts, _ := healthHarness(t, admin)
	h.selectHost(t, "desk")
	h.press("A")
	s := h.screen(t)
	if !strings.Contains(s, "Actions: desk") || !strings.Contains(s, "needed: new kernel") || !strings.Contains(s, "keep ◂ 5 ▸ generations") {
		t.Fatalf("%s", s)
	}
	// Restart: failed services first, filtered by typing.
	h.press("down", "enter")
	if s := h.screen(t); !strings.Contains(s, "Restart a service on desk") || strings.Index(s, "syncthing.service") > strings.Index(s, "sshd.service") {
		t.Fatalf("%s", s)
	}
	h.press("t", "a", "i")
	if s := h.screen(t); strings.Contains(s, "sshd.service") || !strings.Contains(s, "tailscaled.service") {
		t.Fatalf("%s", s)
	}
	h.press("enter")
	if !strings.Contains(h.screen(t), "Restart tailscaled.service on desk?") {
		t.Fatal(h.screen(t))
	}
	h.press("y")
	if len(*acts) != 1 || (*acts)[0].Host != "desk" || (*acts)[0].Action != (status.Action{Kind: "restart", Unit: "tailscaled.service"}) {
		t.Fatalf("%+v", *acts)
	}
	if !strings.Contains(h.screen(t), "desk: restart tailscaled.service: it runs within a minute") {
		t.Fatal(h.screen(t))
	}
	// Clean up, keeping 7.
	h.press("A", "down", "down", "right", "right", "enter", "y")
	if (*acts)[1].Action != (status.Action{Kind: "gc", Keep: 7}) {
		t.Fatalf("%+v", (*acts)[1])
	}
}

func TestRebootAsks(t *testing.T) {
	h, acts, _ := healthHarness(t, admin)
	h.selectHost(t, "desk")
	h.press("B")
	if !strings.Contains(h.screen(t), "Reboot desk?") {
		t.Fatal(h.screen(t))
	}
	h.press("y")
	if (*acts)[0].Action.Kind != "reboot" {
		t.Fatalf("%+v", *acts)
	}
	// This server runs the dashboard: its name is typed.
	h.press("up")
	h.press("B")
	if s := h.screen(t); !strings.Contains(s, "Reboot server") || !strings.Contains(s, "runs the hub, the cache and this dashboard") {
		t.Fatalf("%s", s)
	}
	h.press("y", "enter")
	if len(*acts) != 1 {
		t.Fatal("rebooted the server without its name")
	}
	for _, r := range "server" {
		h.press(string(r))
	}
	h.press("enter")
	if len(*acts) != 2 || (*acts)[1].Host != "server" {
		t.Fatalf("%+v", *acts)
	}
}

func TestActionsNeedPermission(t *testing.T) {
	sam := &access.Person{Name: "sam", Hosts: []string{"desk"}}
	h, acts, sets := healthHarness(t, sam)
	h.selectHost(t, "server")
	h.press("B")
	h.press("A")
	if len(*acts) != 0 || h.m.confirm != nil || h.m.actions != nil {
		t.Fatal("sam acted on the server")
	}
	h.press("W", "right", "s")
	if len(*sets) != 0 || !strings.Contains(h.screen(t), "only admins") {
		t.Fatal("sam changed the warnings")
	}
}

func TestWarningSettings(t *testing.T) {
	h, _, sets := healthHarness(t, admin)
	h.press("W")
	s := h.screen(t)
	for _, want := range []string{"Warnings", "a disk is over       ◂ 90% full ▸", "a server is unseen   ◂ for 1 hour ▸", "unseen for 3 days"} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q:\n%s", want, s)
		}
	}
	h.press("left", "down", "down", "down", "right", "s")
	if len(*sets) != 1 || (*sets)[0].DiskPercent != 85 || (*sets)[0].NotSeenServer != 120 {
		t.Fatalf("%+v", *sets)
	}
	if !strings.Contains(h.screen(t), "saved when machines get warnings (abc1234)") {
		t.Fatal(h.screen(t))
	}
}
