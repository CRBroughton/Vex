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
			people, _ := access.Load(cfg.store.RepoDir())
			return tui.Snapshot{View: cfg.view(p, 300), Fleet: f, Catalog: cat, People: people, Seen: cfg.store.Seen()}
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
	deps.People = func(req hub.PeopleRequest) (hub.EditResponse, error) {
		req.Actor, req.Author = p.Name, p.Author()
		resp, err := hub.SendPeople(cfg.socket, req)
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		return resp, err
	}
	deps.Ops = func(req hub.OpsRequest) (hub.EditResponse, error) {
		if err := canOps(p, req); err != nil {
			return hub.EditResponse{}, err
		}
		req.Author = p.Author()
		resp, err := hub.SendOps(cfg.socket, req)
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		return resp, err
	}
	deps.Commits = func() []hub.Commit { return hub.Commits(cfg.store.RepoDir(), 40) }
	deps.Updates = func() tui.UpdatesInfo { return cfg.updates() }
	deps.Action = func(req hub.ActionRequest) (hub.EditResponse, error) {
		return sendAction(cfg, p, req)
	}
	deps.Health = func(s hub.HealthSettings) (hub.EditResponse, error) {
		if !p.Admin() {
			return hub.EditResponse{}, fmt.Errorf("%s may not change when machines get warnings (only admins)", p.Name)
		}
		resp, err := hub.SendHealth(cfg.socket, hub.HealthRequest{Settings: s, Author: p.Author()})
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		return resp, err
	}
	deps.UpdatesOp = func(req hub.UpdatesRequest) (hub.EditResponse, error) {
		if !p.Admin() {
			return hub.EditResponse{}, fmt.Errorf("%s may not change fleet updates (only admins, fleet.json)", p.Name)
		}
		req.Author = p.Author()
		resp, err := hub.SendUpdates(cfg.socket, req)
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		return resp, err
	}
	if p.Admin() {
		addJoin(&deps, cfg, p)
		deps.RemoveMachine = func(name string) (string, error) {
			resp, err := hub.SendRemove(cfg.socket, hub.RemoveRequest{Name: name, Author: p.Author()})
			if err == nil && resp.Error != "" {
				err = errors.New(resp.Error)
			}
			return resp.Message, err
		}
	}
	prog := tea.NewProgram(tui.New(deps), tea.WithAltScreen(), tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout))
	if _, err := prog.Run(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// addJoin lets an admin add machines from the dashboard: the hub looks at
// the machine and runs vex join on the server, with its install key.
func addJoin(d *tui.Deps, cfg serveConfig, p *access.Person) {
	key, err := cfg.store.InstallKeyPub()
	if err != nil {
		return // the hub has none: it cannot install
	}
	d.InstallKey = key
	d.Server, _ = os.Hostname()
	for _, o := range kindOptions {
		d.Kinds = append(d.Kinds, tui.Choice{Value: o.value, Desc: o.desc})
	}
	d.Probe = func(target string) (hub.ProbeResponse, error) {
		resp, err := hub.SendProbe(cfg.socket, hub.ProbeRequest{Target: target})
		if err == nil && resp.Error != "" && !resp.NoAccess {
			err = errors.New(resp.Error)
		}
		return resp, err
	}
	d.Join = func(req hub.JoinRequest) error {
		req.Person, req.Author = p.Name, p.Author()
		resp, err := hub.SendJoin(cfg.socket, req)
		if err == nil && resp.Error != "" {
			err = errors.New(resp.Error)
		}
		return err
	}
	d.JoinState = func(name string) (hub.JoinState, []string, error) {
		return cfg.store.Join(name, 40)
	}
}

// canOps: anyone who may change a machine may hold, roll back, release it
// and ask for a build; only admins revert fleet commits.
func canOps(p *access.Person, req hub.OpsRequest) error {
	switch req.Op {
	case "revert":
		if !p.Admin() {
			return fmt.Errorf("%s may not revert fleet commits (only admins, fleet.json)", p.Name)
		}
		return nil
	case "retry":
		if p.Admin() || len(p.Hosts) > 0 {
			return nil
		}
		return fmt.Errorf("%s may not ask for builds", p.Name)
	}
	return p.CanEdit(fleet.Target{Kind: "host", Name: req.Host})
}
