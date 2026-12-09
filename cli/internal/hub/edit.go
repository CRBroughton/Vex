package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

// The hub is the only process that writes to the fleet repo: it holds the
// deploy key (a systemd credential). SSH sessions (vex serve) send it
// edits over a unix socket only the vex user and root can open; they check
// who may edit what before sending.

// EditRequest is one edit, made on behalf of a person.
type EditRequest struct {
	Edit   fleet.Edit `json:"edit"`
	Author string     `json:"author"` // "name <email>" for the commit
}

// EditResponse is the pushed commit, or why not.
type EditResponse struct {
	Rev       string `json:"rev,omitempty"`
	Message   string `json:"message,omitempty"` // anything else to say (machine remove: Tailscale)
	Error     string `json:"error,omitempty"`
	UserError bool   `json:"userError,omitempty"` // the edit itself is wrong; retrying won't help
}

// editHandler serves POST /v1/edit on the unix socket.
func (h *Hub) editHandler(cat *catalog.Catalog) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/edit" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req EditRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		rev, err := h.Edit(cat, req)
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("edit by %s failed: %v", req.Author, err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			h.Log.Printf("%s: %s (%.7s)", req.Author, req.Edit.Message(), rev)
			writeJSON(w, http.StatusOK, EditResponse{Rev: rev})
		}
	})
}

// Edit publishes one edit, holding the repo lock so the sync loop and
// other edits wait.
func (h *Hub) Edit(cat *catalog.Catalog, req EditRequest) (string, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return "", err
	}
	defer unlock()
	rev, err := fleet.Publish(h.Repo, cat, req.Edit, req.Author)
	if err == nil {
		name, _, _ := strings.Cut(req.Author, " <")
		_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Edit.Target.Name, Level: "info",
			Text: fmt.Sprintf("%s: %s (%.7s)", name, strings.SplitN(req.Edit.Message(), ": ", 2)[1], rev)}})
	}
	return rev, err
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ServeEdits listens on a unix socket (mode 0660) until ctx ends.
func (h *Hub) ServeEdits(ctx context.Context, socket string, cat *catalog.Catalog) error {
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err := os.Chmod(socket, 0o660); err != nil {
		l.Close()
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/edit", h.editHandler(cat))
	mux.Handle("/v1/machine", h.machineHandler(cat))
	mux.Handle("/v1/hardware", h.machineHandler(cat))
	mux.Handle("/v1/machine/remove", h.machineHandler(cat))
	mux.Handle("/v1/server/move", h.machineHandler(cat))
	mux.Handle("/v1/machine/progress", h.machineHandler(cat))
	mux.Handle("/v1/machine/probe", h.joinHandler())
	mux.Handle("/v1/machine/join", h.joinHandler())
	mux.Handle("/v1/people", h.peopleHandler())
	mux.Handle("/v1/ops", h.opsHandler())
	mux.Handle("/v1/updates", h.updatesHandler())
	mux.Handle("/v1/actions", h.actionsHandler())
	mux.Handle("/v1/health-settings", h.healthHandler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// SendEdit is the client side, used by vex serve.
func SendEdit(socket string, req EditRequest) (EditResponse, error) {
	client := &http.Client{
		Timeout: 2 * time.Minute,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	body, _ := json.Marshal(req)
	resp, err := client.Post("http://hub/v1/edit", "application/json", bytes.NewReader(body))
	if err != nil {
		return EditResponse{}, fmt.Errorf("the hub is not answering (%v); is vex-hub running?", err)
	}
	defer resp.Body.Close()
	var out EditResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return EditResponse{}, fmt.Errorf("hub: %s", resp.Status)
	}
	return out, nil
}
