package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

const fleetUsage = `Fleet services (run by the NixOS modules; see modules/README.md):
  vex report --hub=<url> [--key=<host key>] [--host=<name>] [--hub-keys=<file>] [--state=<file>] [--once]
  vex hub --state=<dir> --repo=<git url> [--listen=<addr>] [--builder-status=<file>] [--ssh-key=<file>] [--socket=<path>] [--host-key=<file>]`

func flagOr(flags map[string]string, name, def string) string {
	if v, ok := flags[name]; ok && v != "" {
		return v
	}
	return def
}

func duration(flags map[string]string, name, def string) (time.Duration, error) {
	d, err := time.ParseDuration(flagOr(flags, name, def))
	if err != nil {
		return 0, fmt.Errorf("--%s: %w", name, err)
	}
	return d, nil
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func runReport(args []string, stdout, stderr io.Writer) int {
	flags, _ := splitFlags(args)
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }
	url := flags["hub"]
	if url == "" {
		return fail(fmt.Errorf("--hub=<url> is required\n%s", fleetUsage))
	}
	host := flags["host"]
	if host == "" {
		h, err := os.Hostname()
		if err != nil {
			return fail(err)
		}
		host = h
	}
	signer, err := status.LoadSigner(flagOr(flags, "key", "/etc/ssh/ssh_host_ed25519_key"))
	if err != nil {
		return fail(err)
	}
	poll, err := duration(flags, "poll", "3s")
	if err != nil {
		return fail(err)
	}
	heartbeat, err := duration(flags, "heartbeat", "30s")
	if err != nil {
		return fail(err)
	}
	r := &status.Reporter{Host: host, URL: url, Signer: signer, Poll: poll, Heartbeat: heartbeat,
		Log: log.New(stderr, "", 0), StateFile: flags["state"]}
	// The hub's keys: actions it signs are run here (reboot, restart a
	// service, clean up the store, deploy now). None: never.
	if path := flags["hub-keys"]; path != "" {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return fail(err)
		}
		if err != nil {
			fmt.Fprintf(stderr, "no hub keys in %s yet: actions from the hub are not run\n", path)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				r.HubKeys = append(r.HubKeys, []byte(line))
			}
		}
	}
	if _, once := flags["once"]; once {
		if err := r.Send(status.Collect(host)); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "reported %s to %s\n", host, url)
		return 0
	}
	ctx, cancel := signalContext()
	defer cancel()
	r.Run(ctx)
	return 0
}

func runHub(args []string, stderr io.Writer) int {
	flags, _ := splitFlags(args)
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }
	state, repo := flags["state"], flags["repo"]
	if state == "" || repo == "" {
		return fail(fmt.Errorf("--state and --repo are required\n%s", fleetUsage))
	}
	every, err := duration(flags, "sync", "30s")
	if err != nil {
		return fail(err)
	}
	store := hub.Store{Dir: state}
	h := &hub.Hub{
		Store:         store,
		Repo:          gitrepo.Repo{Dir: store.RepoDir(), Branch: flagOr(flags, "branch", "main"), Env: sshEnv(flags["ssh-key"])},
		RepoURL:       repo,
		BuilderStatus: flags["builder-status"],
		Socket:        flags["socket"],
		Log:           log.New(stderr, "", 0),
	}
	// The server's host key, to re-encrypt secrets for new machines.
	if p := flags["host-key"]; p != "" {
		key, err := os.ReadFile(p)
		if err != nil {
			return fail(fmt.Errorf("--host-key: %w", err))
		}
		h.Identity = key
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		return fail(err)
	}
	if h.Socket != "" {
		cat, err := loadCatalog()
		if err != nil {
			return fail(err)
		}
		h.Catalog = cat
		// Machines added from the dashboard: vex join, run here.
		h.Exe = flags["vex"]
		if h.Exe == "" {
			h.Exe, _ = os.Executable()
		}
		if err := h.EnsureInstallKey(); err != nil {
			h.Log.Printf("no install key, so the dashboard cannot add machines: %v", err)
			h.Exe = ""
		}
	}
	ctx, cancel := signalContext()
	defer cancel()
	if err := h.Run(ctx, flagOr(flags, "listen", ":5001"), every); err != nil {
		return fail(err)
	}
	return 0
}

// sshEnv is the git environment for a deploy key, shared with vex serve.
func sshEnv(key string) []string {
	if key == "" {
		return nil
	}
	return []string{"GIT_SSH_COMMAND=" + strings.Join([]string{"ssh", "-i", key,
		"-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=accept-new"}, " ")}
}
