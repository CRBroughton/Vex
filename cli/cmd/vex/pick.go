package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// option is one answer to a choice, with a word on what it means.
type option struct {
	value, desc string
}

func values(opts []option) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.value
	}
	return out
}

// pick is an arrow-key list: ↑/↓ (or k/j) to move, enter to choose,
// esc or ctrl+c to stop. Once chosen it collapses to one answer line.
type pick struct {
	label, question string
	opts            []option
	cursor          int
	chosen          bool
	stopped         bool
}

func newPick(label, question string, opts []option, def string) pick {
	p := pick{label: label, question: question, opts: opts}
	for i, o := range opts {
		if o.value == def {
			p.cursor = i
		}
	}
	return p
}

func (p pick) Init() tea.Cmd { return nil }

func (p pick) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return p, nil
	}
	switch k.String() {
	case "up", "k", "shift+tab":
		p.cursor = (p.cursor - 1 + len(p.opts)) % len(p.opts)
	case "down", "j", "tab":
		p.cursor = (p.cursor + 1) % len(p.opts)
	case "enter":
		p.chosen = true
		return p, tea.Quit
	case "esc", "ctrl+c", "q":
		p.stopped = true
		return p, tea.Quit
	}
	return p, nil
}

var sRow = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#005f87")).Bold(true)

func (p pick) View() string {
	if p.stopped {
		return answer(p.label, "stopped", "") + "\n"
	}
	if p.chosen {
		o := p.opts[p.cursor]
		return "  " + sDim.Render(fmt.Sprintf("%-6s", p.label)) + " " +
			lipgloss.NewStyle().Foreground(cCyan).Render("●") + " " + sAnswer.Render(o.value) + "  " + sDim.Render(o.desc) + "\n"
	}
	width := 0
	for _, o := range p.opts {
		width = max(width, len(o.value))
	}
	rowWidth := 0
	rows := make([]string, len(p.opts))
	for i, o := range p.opts {
		rows[i] = fmt.Sprintf("%-*s  %s", width, o.value, o.desc)
		rowWidth = max(rowWidth, lipgloss.Width(rows[i]))
	}
	bs := lipgloss.NewStyle().Foreground(cDim)
	var b strings.Builder
	fmt.Fprintf(&b, "  %s\n", sBold.Render(p.question+"?"))
	b.WriteString("  " + bs.Render("╭"+strings.Repeat("─", rowWidth+4)+"╮") + "\n")
	for i, r := range rows {
		pad := strings.Repeat(" ", rowWidth-lipgloss.Width(r))
		if i == p.cursor {
			b.WriteString("  " + bs.Render("│") + sRow.Render(" ▸ "+r+pad+" ") + bs.Render("│") + "\n")
		} else {
			o := p.opts[i]
			b.WriteString("  " + bs.Render("│") + "   " + fmt.Sprintf("%-*s", width, o.value) + "  " + sDim.Render(o.desc) + pad + " " + bs.Render("│") + "\n")
		}
	}
	b.WriteString("  " + bs.Render("╰"+strings.Repeat("─", rowWidth+4)+"╯") + "\n")
	b.WriteString("    " + sDim.Render("↑↓ move · enter choose · esc stop") + "\n")
	return b.String()
}

// runPick shows the list on a terminal.
func runPick(in io.Reader, out io.Writer, label, question string, opts []option, def string) (string, error) {
	m, err := tea.NewProgram(newPick(label, question, opts, def), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return "", err
	}
	p := m.(pick)
	if !p.chosen {
		return "", errors.New("stopped; nothing was changed")
	}
	return p.opts[p.cursor].value, nil
}
