package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CRBroughton/vex/cli/internal/onboard"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestPick(t *testing.T) {
	p := newPick("Kind", "What is it", kindOptions, "server")
	if v := p.View(); !strings.Contains(v, "▸ server") || !strings.Contains(v, "no desktop") || !strings.Contains(v, "a desktop to work on") {
		t.Fatalf("starts on the default, with descriptions:\n%s", v)
	}
	var m tea.Model = p
	for _, k := range []string{"down", "down", "j"} { // none, wraps to laptop, desktop
		m, _ = m.Update(key(k))
	}
	m, cmd := m.Update(key("enter"))
	p = m.(pick)
	if !p.chosen || p.opts[p.cursor].value != "desktop" || cmd == nil {
		t.Fatalf("chose %q (chosen %v)", p.opts[p.cursor].value, p.chosen)
	}
	if v := p.View(); !strings.Contains(v, "Kind") || !strings.Contains(v, "● desktop") || strings.Contains(v, "▸") || strings.Count(v, "\n") != 1 {
		t.Fatalf("after choosing, one line with the answer:\n%s", v)
	}
	m, _ = newPick("Disk", "Install to", []option{{"/dev/vda", "86 GB"}}, "").Update(key("esc"))
	if p := m.(pick); !p.stopped || p.chosen {
		t.Fatal("esc did not stop")
	}
}

func TestDiskOptions(t *testing.T) {
	f, _ := newFakeJoin(t)
	p, _ := parseProbeForTest(f.probe)
	got := diskOptions(p)
	if len(got) != 1 || got[0].value != "/dev/nvme0n1" || got[0].desc != "512 GB · 2 partitions, all erased" {
		t.Fatalf("%+v", got)
	}
}

func parseProbeForTest(s string) (onboard.Probe, error) { return onboard.ParseProbe(s) }
