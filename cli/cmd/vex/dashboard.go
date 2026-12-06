package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/tui"
)

// runDashboard is what `ssh -t vex@server` opens.
func runDashboard(cfg serveConfig, p *access.Person, stderr io.Writer) int {
	cat, err := loadCatalog()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	deps := tui.Deps{
		Person: p,
		Load: func() tui.Snapshot {
			f, _ := fleet.Load(cfg.store.RepoDir())
			return tui.Snapshot{View: cfg.view(p, 300), Fleet: f, Catalog: cat}
		},
		Edit: func(e fleet.Edit) (string, error) {
			if err := p.CanEdit(e.Target); err != nil {
				return "", err
			}
			resp, err := hub.SendEdit(cfg.socket, hub.EditRequest{Edit: e, Author: p.Author()})
			if err != nil {
				return "", err
			}
			if resp.Error != "" {
				return "", errors.New(resp.Error)
			}
			return resp.Rev, nil
		},
	}
	prog := tea.NewProgram(tui.New(deps), tea.WithAltScreen(), tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout))
	if _, err := prog.Run(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
