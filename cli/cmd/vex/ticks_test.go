package main

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestTicks(t *testing.T) {
	opts := []option{{"browser", "Firefox"}, {"gaming", "Steam"}, {"printing", "printers"}}
	var m tea.Model = newTicks("Extras", "What else", opts, []string{"browser", "printing"})
	if v := m.View(); !strings.Contains(v, "▸ [x] browser") || !strings.Contains(v, "[ ] gaming") || !strings.Contains(v, "[x] printing") {
		t.Fatalf("starts with the defaults ticked:\n%s", v)
	}
	for _, k := range []string{" ", "down", " ", " ", " "} { // browser off, gaming on
		m, _ = m.Update(key(k))
	}
	m, cmd := m.Update(key("enter"))
	if got := m.(ticks).values(); !reflect.DeepEqual(got, []string{"gaming", "printing"}) || cmd == nil {
		t.Fatalf("got %v", got)
	}
	if v := m.View(); !strings.Contains(v, "gaming, printing") || strings.Count(v, "\n") != 1 {
		t.Fatalf("after choosing, one line:\n%s", v)
	}
	m, _ = newTicks("Extras", "What else", opts, nil).Update(key("esc"))
	if !m.(ticks).stopped {
		t.Fatal("esc did not stop")
	}
}
