package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ticks is a list to choose any number from: ↑/↓ to move, space to tick,
// enter to go on. Once done it collapses to one answer line, like pick.
type ticks struct {
	pick
	on []bool
}

func newTicks(label, question string, opts []option, def []string) ticks {
	t := ticks{pick: newPick(label, question, opts, ""), on: make([]bool, len(opts))}
	for i, o := range opts {
		for _, d := range def {
			t.on[i] = t.on[i] || o.value == d
		}
	}
	return t
}

func (t ticks) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok && (k.String() == " " || k.String() == "x") {
		t.on = append([]bool(nil), t.on...)
		t.on[t.cursor] = !t.on[t.cursor]
		return t, nil
	}
	m, cmd := t.pick.Update(msg)
	t.pick = m.(pick)
	return t, cmd
}

// values are the ticked options, in the list's order.
func (t ticks) values() []string {
	out := []string{}
	for i, o := range t.opts {
		if t.on[i] {
			out = append(out, o.value)
		}
	}
	return out
}

func (t ticks) View() string {
	if t.stopped {
		return answer(t.label, "stopped", "") + "\n"
	}
	if t.chosen {
		got := strings.Join(t.values(), ", ")
		if got == "" {
			got = "nothing more"
		}
		return answer(t.label, got, "") + "\n"
	}
	name, desc := 0, 0
	for _, o := range t.opts {
		name, desc = max(name, lipgloss.Width(o.value)), max(desc, lipgloss.Width(o.desc))
	}
	bs := lipgloss.NewStyle().Foreground(cDim)
	line := strings.Repeat("─", name+desc+10)
	var b strings.Builder
	fmt.Fprintf(&b, "  %s\n  %s\n", sBold.Render(t.question+"?"), bs.Render("╭"+line+"╮"))
	for i, o := range t.opts {
		box := "[ ]"
		if t.on[i] {
			box = "[x]"
		}
		row := fmt.Sprintf("%s %-*s  %-*s", box, name, o.value, desc, o.desc)
		if i == t.cursor {
			row = sRow.Render(" ▸ " + row + " ")
		} else {
			row = "   " + row + " "
		}
		b.WriteString("  " + bs.Render("│") + row + bs.Render("│") + "\n")
	}
	b.WriteString("  " + bs.Render("╰"+line+"╯") + "\n")
	b.WriteString("    " + sDim.Render("↑↓ move · space tick · enter go on · esc stop") + "\n")
	return b.String()
}

// runTicks shows the list on a terminal.
func runTicks(in io.Reader, out io.Writer, label, question string, opts []option, def []string) ([]string, error) {
	m, err := tea.NewProgram(newTicks(label, question, opts, def), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return nil, err
	}
	t := m.(ticks)
	if !t.chosen {
		return nil, errors.New("stopped; nothing was changed")
	}
	return t.values(), nil
}
