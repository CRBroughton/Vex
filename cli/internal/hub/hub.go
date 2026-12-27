package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// MaxSkew is how far a report's own timestamp may be from the hub's
// clock: a captured report cannot be replayed later than this.
const MaxSkew = 5 * time.Minute

// Hub receives reports and keeps the fleet repo clone and the activity
// feed up to date.
type Hub struct {
	Store         Store
	Repo          gitrepo.Repo // Dir must be Store.RepoDir()
	RepoURL       string
	BuilderStatus string           // the builder's status.json; empty if no builder
	Socket        string           // unix socket for edits from vex serve; empty: no edits
	Catalog       *catalog.Catalog // modules, to check edits
	// Identity is the server's SSH host key (OpenSSH PEM): it opens the
	// secrets a new machine must be added to. Nil: machines can still be
	// added when there are no shared secrets.
	Identity []byte
	HTTP     *http.Client // for the Tailscale API; nil: a default client
	// LookupHost finds a machine's addresses by name, as agents will;
	// nil: the system's resolver.
	LookupHost func(name string) ([]string, error)
	Log        *log.Logger
	Now        func() time.Time // for tests
	Name       string           // this machine's name in the fleet; empty: its host name
	// Exe is the vex binary the dashboard's joins run (vex join on the
	// server); empty: the dashboard cannot add machines.
	Exe     string
	Command func(name string, args ...string) *exec.Cmd // for tests; nil: exec.Command

	mu      sync.Mutex
	builder *Builder
	// moveWaiting: why this hub's machine is not yet deploying the commit
	// that moves the server away from it (for the feed, said once).
	moveWaiting string
	joinMu      sync.Mutex
	joins       map[string]bool // names being joined now
}

// hostName is the machine the hub runs on.
func (h *Hub) hostName() string {
	if h.Name != "" {
		return h.Name
	}
	name, _ := os.Hostname()
	return name
}

func (h *Hub) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().UTC()
}

var hostName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ServeHTTP accepts POST /v1/report (answering with actions) and
// /v1/action-result.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/health":
		fmt.Fprintln(w, "ok")
	case r.URL.Path == "/v1/report" && r.Method == http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "reading body", http.StatusBadRequest)
			return
		}
		from, _, _ := net.SplitHostPort(r.RemoteAddr)
		code, err := h.Accept(body, r.Header.Get("X-Vex-Signature"), from)
		if err != nil {
			h.Log.Printf("refused a report from %s: %v", r.RemoteAddr, err)
			http.Error(w, err.Error(), code)
			return
		}
		// The reply carries what the machine should run, signed.
		var rep status.Report
		_ = json.Unmarshal(body, &rep)
		if reply, sig := h.actionReply(&rep); reply != nil {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Vex-Signature", sig)
			_, _ = w.Write(reply)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/v1/action-result" && r.Method == http.MethodPost:
		h.readResult(w, r)
	default:
		http.NotFound(w, r)
	}
}

// Accept checks and stores one signed report, sent from the address from.
// It returns an HTTP status for the reporter with any error.
func (h *Hub) Accept(body []byte, signature, from string) (int, error) {
	var rep status.Report
	if err := json.Unmarshal(body, &rep); err != nil {
		return http.StatusBadRequest, fmt.Errorf("not a report: %w", err)
	}
	if !hostName.MatchString(rep.Host) {
		return http.StatusBadRequest, fmt.Errorf("bad host name %q", rep.Host)
	}
	pub, err := h.hostKey(rep.Host)
	if err != nil {
		return http.StatusForbidden, err
	}
	if err := status.Verify(pub, body, signature); err != nil {
		return http.StatusForbidden, fmt.Errorf("%s: signature does not match hosts/%s/host-key.pub: %v", rep.Host, rep.Host, err)
	}
	now := h.now()
	if d := now.Sub(rep.Time); d > MaxSkew || d < -MaxSkew {
		return http.StatusForbidden, fmt.Errorf("%s: report time %s is too far from the hub's %s (clock skew or replay)",
			rep.Host, rep.Time.Format(time.RFC3339), now.Format(time.RFC3339))
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.Store.Reports()[rep.Host]
	if prev != nil && !rep.Time.After(prev.Report.Time) {
		return http.StatusConflict, fmt.Errorf("%s: report is not newer than the last one", rep.Host)
	}
	if err := h.Store.appendEvents(append(reportEvents(prev, &rep, now), h.rebootedEvents(&rep, prev)...)); err != nil {
		return http.StatusInternalServerError, err
	}
	if err := h.Store.saveReport(&Stored{Report: &rep, ReceivedAt: now, From: from}); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusNoContent, nil
}

// hostKey reads hosts/<host>/host-key.pub from the clone.
func (h *Hub) hostKey(host string) ([]byte, error) {
	pub, err := os.ReadFile(filepath.Join(h.Repo.Dir, "hosts", host, "host-key.pub"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: no hosts/%s/host-key.pub in the fleet repo, so its reports cannot be trusted", host, host)
	}
	return pub, err
}

// Sync brings the clone up to date with the remote, under the repo lock.
func (h *Hub) Sync() error {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return err
	}
	defer unlock()
	if err := h.Repo.Clone(h.RepoURL); err != nil {
		return err
	}
	if err := h.Repo.SetURL(h.RepoURL); err != nil {
		return err
	}
	return h.Repo.Sync()
}

// WatchBuilder turns changes in the builder's status.json into events.
func (h *Hub) WatchBuilder() error {
	if h.BuilderStatus == "" {
		return nil
	}
	cur := ReadBuilder(h.BuilderStatus)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.builder != nil || cur != nil {
		if err := h.Store.appendEvents(builderEvents(h.builder, cur, h.now())); err != nil {
			return err
		}
	}
	if cur != nil {
		h.builder = cur
	}
	return nil
}

// Run serves reports on addr and keeps the clone and the builder events
// current until ctx ends.
func (h *Hub) Run(ctx context.Context, addr string, syncEvery time.Duration) error {
	// Start from the builder's current state: its past is not news.
	h.builder = ReadBuilder(h.BuilderStatus)
	if err := h.Sync(); err != nil {
		h.Log.Printf("syncing the fleet repo: %v", err)
	}
	go h.every(ctx, syncEvery, "syncing the fleet repo", h.Sync)
	// A check a restart cut short is not running any more.
	_ = h.changeUpdates(func(st *UpdateState) { st.Checking = false })
	go h.every(ctx, time.Minute, "checking for updates", h.updateTick)
	go h.every(ctx, 2*time.Second, "reading the builder status", h.WatchBuilder)
	if h.Socket != "" {
		go func() {
			if err := h.ServeEdits(ctx, h.Socket, h.Catalog); err != nil {
				h.Log.Printf("edits socket %s: %v", h.Socket, err)
			}
		}()
	}

	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	h.Log.Printf("listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// every runs f every d, logging an error only when it changes, so a
// network outage is one line rather than one per tick.
func (h *Hub) every(ctx context.Context, d time.Duration, what string, f func() error) {
	t := time.NewTicker(d)
	defer t.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			msg := ""
			if err := f(); err != nil {
				msg = err.Error()
			}
			if msg != last {
				if msg != "" {
					h.Log.Printf("%s: %s", what, msg)
				} else {
					h.Log.Printf("%s: working again", what)
				}
				last = msg
			}
		}
	}
}
