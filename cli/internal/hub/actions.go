package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/onboard"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// Remote actions: people queue them for a machine (dashboard, ssh
// vex@server); the machine's agent gets them in the hub's signed reply to
// its next report, runs them and posts the result. Nothing reaches into a
// machine: a machine asleep runs its actions when it wakes.

// ActionRecord is an action and what became of it.
type ActionRecord struct {
	status.Action
	State  string    `json:"state"` // queued, sent, done, failed
	Queued time.Time `json:"queued"`
	Sent   time.Time `json:"sent,omitzero"`
	Done   time.Time `json:"done,omitzero"`
	Output string    `json:"output,omitempty"`
	BackAt time.Time `json:"backAt,omitzero"` // a reboot: when the machine reported again
}

// Open: queued or sent, not answered yet.
func (a ActionRecord) Open() bool { return a.State == "queued" || a.State == "sent" }

// HostActions are one machine's actions, newest last.
type HostActions struct {
	Next int64          `json:"next"`
	List []ActionRecord `json:"list"`
}

const keepActions = 30

func (s Store) actionsFile(host string) string {
	return filepath.Join(s.Dir, "actions", host+".json")
}

// Actions reads a machine's actions.
func (s Store) Actions(host string) HostActions {
	var a HostActions
	if b, err := os.ReadFile(s.actionsFile(host)); err == nil {
		_ = json.Unmarshal(b, &a)
	}
	return a
}

// AllActions reads every machine's actions.
func (s Store) AllActions() map[string]HostActions {
	out := map[string]HostActions{}
	files, _ := filepath.Glob(filepath.Join(s.Dir, "actions", "*.json"))
	for _, f := range files {
		host := strings.TrimSuffix(filepath.Base(f), ".json")
		out[host] = s.Actions(host)
	}
	return out
}

func (s Store) saveActions(host string, a HostActions) error {
	if len(a.List) > keepActions {
		a.List = a.List[len(a.List)-keepActions:]
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, "actions"), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.actionsFile(host) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.actionsFile(host))
}

var actionsMu sync.Mutex

func (h *Hub) changeActions(host string, f func(*HostActions)) error {
	actionsMu.Lock()
	defer actionsMu.Unlock()
	a := h.Store.Actions(host)
	f(&a)
	return h.Store.saveActions(host, a)
}

// ActionRequest queues an action for a machine.
type ActionRequest struct {
	Host   string        `json:"host"`
	Action status.Action `json:"action"` // ID and By are filled in
	Author string        `json:"author"`
}

// QueueAction queues an action; the machine runs it after its next report.
func (h *Hub) QueueAction(req ActionRequest) (EditResponse, error) {
	if err := onboard.CheckName(req.Host); err != nil {
		return EditResponse{}, fleet.UserError{Err: err}
	}
	if _, err := os.Stat(filepath.Join(h.Repo.Dir, "hosts", req.Host)); err != nil {
		return EditResponse{}, fleet.UserError{Err: fmt.Errorf("no machine %s in the fleet", req.Host)}
	}
	if err := req.Action.Check(); err != nil {
		return EditResponse{}, fleet.UserError{Err: err}
	}
	who, _, _ := strings.Cut(req.Author, " <")
	a := req.Action
	a.By = who
	var dup bool
	err := h.changeActions(req.Host, func(ha *HostActions) {
		for _, r := range ha.List {
			if r.Open() && r.Kind == a.Kind && r.Unit == a.Unit {
				dup = true
				return
			}
		}
		ha.Next++
		a.ID = ha.Next
		ha.List = append(ha.List, ActionRecord{Action: a, State: "queued", Queued: h.now()})
	})
	if err != nil {
		return EditResponse{}, err
	}
	if dup {
		return EditResponse{}, fleet.UserError{Err: fmt.Errorf("%s: %s is already waiting", req.Host, a.Describe())}
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Host, Level: "info", Text: who + ": " + a.Describe()}})
	msg := "it runs within a minute, once " + req.Host + " reports"
	if st := h.Store.Reports()[req.Host]; st != nil && !st.Report.ActionsVerified {
		msg = req.Host + "'s agent cannot check the hub's key yet (an older vex): it waits until it can"
	}
	return EditResponse{Message: msg}, nil
}

// actionReply is the signed reply to a machine's report, with the actions
// it should run and, to an agent that deploys itself, the system it should
// run; nil: nothing (or this hub cannot sign).
func (h *Hub) actionReply(rep *status.Report) (body []byte, sig string) {
	if len(h.Identity) == 0 || !rep.ActionsVerified {
		return nil, ""
	}
	var open []status.Action
	ha := h.Store.Actions(rep.Host)
	for _, r := range ha.List {
		if r.Open() {
			open = append(open, r.Action)
		}
	}
	var deploy *status.Target
	if rep.Deployer == "vex" && h.BuilderStatus != "" {
		if b := ReadBuilder(h.BuilderStatus); b != nil {
			if d, ok := b.Deploy[rep.Host]; ok && d.Out != "" && h.current(b, d) {
				deploy = &status.Target{Commit: d.Rev, Message: d.Message, Out: d.Out}
			}
		}
	}
	// The hub's own machine, when a deploy moves the server role away
	// from it, goes last: until the others have the move, they need it.
	if deploy != nil && rep.Host == h.hostName() {
		if b := ReadBuilder(h.BuilderStatus); b != nil {
			wait := h.moveWait(rep.Host, b.Deploy[rep.Host])
			h.mu.Lock()
			if wait != h.moveWaiting && wait != "" {
				_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: rep.Host, Level: "info", Text: wait}})
			}
			h.moveWaiting = wait
			h.mu.Unlock()
			if wait != "" {
				deploy = nil
			}
		}
	}
	if len(open) == 0 && deploy == nil {
		return nil, ""
	}
	signer, err := status.NewSigner(h.Identity)
	if err != nil {
		h.Log.Printf("signing actions: %v", err)
		return nil, ""
	}
	body, _ = json.Marshal(status.ActionReply{Host: rep.Host, Time: h.now().UTC(), Actions: open, Deploy: deploy})
	if sig, err = signer.SignActions(body); err != nil {
		h.Log.Printf("signing actions: %v", err)
		return nil, ""
	}
	_ = h.changeActions(rep.Host, func(ha *HostActions) {
		for i := range ha.List {
			if ha.List[i].State == "queued" {
				ha.List[i].State, ha.List[i].Sent = "sent", h.now()
			}
		}
	})
	return body, sig
}

// rebootedEvents notes a machine back from a reboot it was asked for.
func (h *Hub) rebootedEvents(rep *status.Report, prev *Stored) []Event {
	if prev == nil || rep.Uptime >= prev.Report.Uptime {
		return nil
	}
	var out []Event
	_ = h.changeActions(rep.Host, func(ha *HostActions) {
		for i := range ha.List {
			r := &ha.List[i]
			if r.Kind == "reboot" && r.State == "done" && r.BackAt.IsZero() {
				r.BackAt = h.now()
				text := fmt.Sprintf("back after %s", r.BackAt.Sub(r.Done).Round(time.Second))
				if hl := rep.Health; hl != nil && hl.Booted != "" {
					text += ", kernel " + hl.Booted
				}
				out = append(out, Event{Time: h.now(), Host: rep.Host, Level: "ok", Text: text})
			}
		}
	})
	return out
}

// ActionResult records what a machine says came of an action.
func (h *Hub) ActionResult(body []byte, signature string) (int, error) {
	var res status.ActionResult
	if err := json.Unmarshal(body, &res); err != nil {
		return http.StatusBadRequest, fmt.Errorf("not an action result: %w", err)
	}
	if !hostName.MatchString(res.Host) {
		return http.StatusBadRequest, fmt.Errorf("bad host name %q", res.Host)
	}
	pub, err := h.hostKey(res.Host)
	if err != nil {
		return http.StatusForbidden, err
	}
	if err := status.Verify(pub, body, signature); err != nil {
		return http.StatusForbidden, fmt.Errorf("%s: signature does not match its host key: %v", res.Host, err)
	}
	if d := h.now().Sub(res.Time); d > MaxSkew || d < -MaxSkew {
		return http.StatusForbidden, fmt.Errorf("%s: result time too far from the hub's (clock skew or replay)", res.Host)
	}
	var rec *ActionRecord
	err = h.changeActions(res.Host, func(ha *HostActions) {
		for i := range ha.List {
			r := &ha.List[i]
			if r.ID == res.ID && r.Open() {
				r.State, r.Done, r.Output = "failed", h.now(), res.Output
				if res.OK {
					r.State = "done"
				}
				c := *r
				rec = &c
			}
		}
	})
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if rec == nil {
		return http.StatusOK, nil // answered already
	}
	ev := Event{Time: h.now(), Host: res.Host, Level: "ok", Text: rec.Describe() + ": " + firstLine(rec.Output)}
	if rec.State == "failed" {
		ev.Level, ev.Text = "error", rec.Describe()+" failed: "+firstLine(rec.Output)
	}
	if err := h.Store.appendEvents([]Event{ev}); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}

func (h *Hub) actionsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req ActionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		resp, err := h.QueueAction(req)
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("action %s on %s failed: %v", req.Action.Kind, req.Host, err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			writeJSON(w, http.StatusOK, resp)
		}
	})
}

// SendAction queues an action through the hub.
func SendAction(socket string, req ActionRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/actions", req, &out)
}

// readResult serves POST /v1/action-result.
func (h *Hub) readResult(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "reading body", http.StatusBadRequest)
		return
	}
	code, err := h.ActionResult(body, r.Header.Get("X-Vex-Signature"))
	if err != nil {
		h.Log.Printf("refused an action result from %s: %v", r.RemoteAddr, err)
		http.Error(w, err.Error(), code)
		return
	}
	w.WriteHeader(code)
}

// current says whether d was built for the newest commit of the fleet the
// hub knows of: the builder's, or the hub's own when it has committed
// since (a machine's hardware config, as it joins). An older one is never
// handed out: its system may lack what came after, and the newer one is
// on its way.
func (h *Hub) current(b *Builder, d BuilderDeploy) bool {
	if b.Main == "" {
		return true // a builder that does not say
	}
	newest := b.Main
	if head, err := h.Repo.Git("rev-parse", "HEAD"); err == nil && head != newest {
		if _, err := h.Repo.Git("merge-base", "--is-ancestor", newest, head); err == nil {
			newest = head
		}
	}
	built := d.Main
	if built == "" {
		built = d.Rev
	}
	return built == newest
}
