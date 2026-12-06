package main

import (
	"io"

	"github.com/CRBroughton/vex/cli/internal/access"
)

// runDashboard is the interactive view; for now the status text.
func runDashboard(cfg serveConfig, p *access.Person, w io.Writer) int {
	cfg.view(p, 0).WriteStatus(w)
	return 0
}
