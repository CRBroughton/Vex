package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleetview"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

const older = "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func opsHarness(t *testing.T, as *access.Person) (*harness, *[]hub.OpsRequest) {
	h := newHarness(t, as)
	var sent []hub.OpsRequest
	h.m.deps.Ops = func(r hub.OpsRequest) (hub.EditResponse, error) {
		sent = append(sent, r)
		return hub.EditResponse{Rev: "abc1234def"}, nil
	}
	h.m.deps.Commits = func() []hub.Commit {
		return []hub.Commit{
			{Rev: rev, Subject: "✨ feat: add git", Author: "ada", Time: time.Now()},
			{Rev: older, Subject: "✨ feat: init", Author: "ada", Time: time.Now().Add(-time.Hour)},
		}
	}
	// desk has an older deployment to go back to.
	for _, host := range h.m.snap.View.Hosts {
		if host.Name == "desk" {
			host.Report.Report.History = append(host.Report.Report.History,
				status.Deployment{Commit: older, Status: "done", Operation: "switch", Message: "✨ feat: init"})
		}
	}
	return h, &sent
}

func (h *harness) selectHost(t *testing.T, name string) {
	t.Helper()
	for range 5 {
		if h.m.selected().Name == name {
			return
		}
		h.press("down")
	}
	t.Fatalf("no host %s", name)
}

func TestHoldAndRelease(t *testing.T) {
	h, sent := opsHarness(t, admin)
	h.selectHost(t, "desk")
	h.press("H")
	if s := h.screen(t); !strings.Contains(s, "Hold desk at 95fd700?") {
		t.Fatalf("%s", s)
	}
	h.press("y")
	if len(*sent) != 1 || (*sent)[0] != (hub.OpsRequest{Op: "hold", Host: "desk", Rev: rev}) {
		t.Fatalf("%+v", *sent)
	}
	if s := h.screen(t); !strings.Contains(s, "desk held (abc1234)") {
		t.Fatalf("%s", s)
	}
	// Held, the status says so and H releases.
	h.m.selected().Pin = &hub.Pin{Rev: rev, By: "ada", Note: "held", At: time.Now()}
	if s := h.screen(t); !strings.Contains(s, "held at 95fd700 by ada") {
		t.Fatalf("%s", s)
	}
	h.press("H", "y")
	if r := (*sent)[1]; r.Op != "release" || r.Host != "desk" {
		t.Fatalf("%+v", r)
	}
}

func TestRollBackFromHistory(t *testing.T) {
	h, sent := opsHarness(t, admin)
	h.selectHost(t, "desk")
	h.press("4", "right")
	h.press("b")
	if !strings.Contains(h.screen(t), "runs 95fd700 already") {
		t.Fatal("rolled back to what it runs")
	}
	h.press("down", "b")
	if s := h.screen(t); !strings.Contains(s, "Roll desk back to 1111111") {
		t.Fatalf("%s", s)
	}
	h.press("y")
	if len(*sent) != 1 || (*sent)[0] != (hub.OpsRequest{Op: "rollback", Host: "desk", Rev: older, From: rev}) {
		t.Fatalf("%+v", *sent)
	}
	// The builder's commit to go back shows as the commit it stands for.
	host := h.m.selected()
	host.Report.Report.History = append([]status.Deployment{{Commit: "f00d", Status: "done", Operation: "switch", Message: "vex: desk runs " + older}}, host.Report.Report.History...)
	if s := h.screen(t); !strings.Contains(s, "1111111  switch") || strings.Contains(s, "vex: desk runs") {
		t.Fatalf("%s", s)
	}
}

func TestRevertAndRetry(t *testing.T) {
	h, sent := opsHarness(t, admin)
	h.press("c")
	if s := h.screen(t); !strings.Contains(s, "Fleet commits") || !strings.Contains(s, "95fd700  ✨ feat: add git") {
		t.Fatalf("%s", s)
	}
	h.press("down", "R")
	if s := h.screen(t); !strings.Contains(s, "Revert 1111111 ✨ feat: init, for the whole fleet") {
		t.Fatalf("%s", s)
	}
	h.press("y")
	if (*sent)[0] != (hub.OpsRequest{Op: "revert", Rev: older}) {
		t.Fatalf("%+v", *sent)
	}
	h.press("R", "y")
	if (*sent)[1].Op != "retry" {
		t.Fatalf("%+v", *sent)
	}
}

func TestErrorsInFull(t *testing.T) {
	h, _ := opsHarness(t, admin)
	h.selectHost(t, "server")
	h.press("E")
	s := h.screen(t)
	if !strings.Contains(s, "Errors: server") || !strings.Contains(s, "Deploy of 95fd700 failed") || !strings.Contains(s, "NetworkManager-wait-online.service failed") {
		t.Fatalf("%s", s)
	}
	h.press("x")
	if strings.Contains(h.screen(t), "Errors: server") {
		t.Fatal("did not close")
	}
}

func TestOpsNeedPermission(t *testing.T) {
	sam := &access.Person{Name: "sam", Hosts: []string{"desk"}}
	h, sent := opsHarness(t, sam)
	h.selectHost(t, "server")
	h.press("H")
	h.press("c", "R")
	if len(*sent) != 0 || h.m.confirm != nil {
		t.Fatalf("%+v", *sent)
	}
	if !strings.Contains(h.screen(t), "only admins revert") {
		t.Fatal("no refusal")
	}
	_ = fleetview.Short
}
