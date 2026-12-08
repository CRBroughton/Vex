package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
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
// esc or ctrl+c to stop.
type pick struct {
	question string
	opts     []option
	cursor   int
	chosen   bool
	stopped  bool
}

func newPick(question string, opts []option, def string) pick {
	p := pick{question: question, opts: opts}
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

const (
	bold  = "\x1b[1m"
	dim   = "\x1b[2m"
	cyan  = "\x1b[36m"
	reset = "\x1b[0m"
)

func (p pick) View() string {
	if p.chosen || p.stopped {
		answer := p.opts[p.cursor].value
		if p.stopped {
			answer = dim + "stopped" + reset
		}
		return fmt.Sprintf("? %s %s%s%s\n", p.question, cyan, answer, reset)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "? %s %s(↑/↓, enter)%s\n", p.question, dim, reset)
	width := 0
	for _, o := range p.opts {
		width = max(width, len(o.value))
	}
	for i, o := range p.opts {
		if i == p.cursor {
			fmt.Fprintf(&b, "  %s%s❯ %-*s%s  %s\n", cyan, bold, width, o.value, reset, o.desc)
		} else {
			fmt.Fprintf(&b, "    %-*s  %s%s%s\n", width, o.value, dim, o.desc, reset)
		}
	}
	return b.String()
}

// runPick shows the list on a terminal.
func runPick(in io.Reader, out io.Writer, question string, opts []option, def string) (string, error) {
	m, err := tea.NewProgram(newPick(question, opts, def), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return "", err
	}
	p := m.(pick)
	if !p.chosen {
		return "", errors.New("stopped; nothing was changed")
	}
	return p.opts[p.cursor].value, nil
}
