package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// Day-2 operations. A pin holds a machine at a commit of its own: the
// builder builds and publishes it there instead of the newest commit, so
// it stays (hold) or goes back (rollback) until released. Pins live in
// pins.json in the fleet repo, changed by commits like everything else.

// Pin is one machine held at a commit.
type Pin struct {
	Rev  string    `json:"rev"`
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"` // "held", "rolled back from <rev>"
}

// ReadPins reads pins.json from a fleet repo; none is no pins.
func ReadPins(dir string) map[string]Pin {
	out := map[string]Pin{}
	b, err := os.ReadFile(filepath.Join(dir, "pins.json"))
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// OpsRequest is a day-2 operation:
//   - hold: pin Host at Rev (what it runs);
//   - rollback: pin Host at Rev, an older commit;
//   - release: unpin Host, back to the newest commit;
//   - revert: a commit undoing Rev, for the whole fleet;
//   - retry: the builder builds the newest commit again.
type OpsRequest struct {
	Op     string `json:"op"`
	Host   string `json:"host,omitempty"`
	Rev    string `json:"rev,omitempty"`
	From   string `json:"from,omitempty"` // rollback: what it ran
	Author string `json:"author"`
}

var fullRev = regexp.MustCompile(`^[0-9a-f]{40}$`)

// RetryFile is where the hub asks the builder to build again.
func (s Store) RetryFile() string { return filepath.Join(s.Dir, "retry-build") }

// Ops runs a day-2 operation; all but retry are one commit.
func (h *Hub) Ops(req OpsRequest) (EditResponse, error) {
	who, _, _ := strings.Cut(req.Author, " <")
	if req.Op == "retry" {
		if err := os.WriteFile(h.Store.RetryFile(), []byte(h.now().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			return EditResponse{}, err
		}
		_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "builder", Level: "info", Text: who + ": asked the builder to build again"}})
		return EditResponse{Message: "the builder starts within a minute"}, nil
	}
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	msg, changed, err := h.ops(req, who)
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	var rev string
	if req.Op == "revert" {
		// git revert staged it all, deletions included.
		args := []string{"commit", "--quiet", "-m", msg}
		if req.Author != "" {
			args = append(args, "--author", req.Author)
		}
		if _, err = h.Repo.Git(args...); err == nil {
			rev, err = h.Repo.Git("rev-parse", "HEAD")
		}
	} else {
		rev, err = h.Repo.Commit(msg, req.Author, changed...)
	}
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	host := req.Host
	if host == "" {
		host = "fleet"
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: host, Level: "info",
		Text: fmt.Sprintf("%s: %s (%.7s)", who, strings.SplitN(msg, ": ", 2)[1], rev)}})
	return EditResponse{Rev: rev}, nil
}

func (h *Hub) ops(req OpsRequest, who string) (msg string, changed []string, err error) {
	fail := func(format string, args ...any) (string, []string, error) {
		return "", changed, fleet.UserError{Err: fmt.Errorf(format, args...)}
	}
	dir := h.Repo.Dir
	// A commit of the branch, in full.
	commitOf := func(rev string) (string, error) {
		if rev == "" {
			return "", errors.New("which commit?")
		}
		full, err := h.Repo.Git("rev-parse", "--verify", "--quiet", rev+"^{commit}")
		if err != nil || !fullRev.MatchString(full) {
			return "", fmt.Errorf("no commit %s in the fleet repo", rev)
		}
		if _, err := h.Repo.Git("merge-base", "--is-ancestor", full, "HEAD"); err != nil {
			return "", fmt.Errorf("%.7s is not on the fleet's branch", full)
		}
		return full, nil
	}
	switch req.Op {
	case "hold", "rollback", "release":
		if err := onboard.CheckName(req.Host); err != nil {
			return fail("%v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "hosts", req.Host)); err != nil {
			return fail("no machine %s in the fleet", req.Host)
		}
		doc := jsonx.NewObject()
		if b, err := os.ReadFile(filepath.Join(dir, "pins.json")); err == nil {
			v, err := jsonx.Parse(b)
			if err != nil {
				return "", nil, fmt.Errorf("pins.json: %w", err)
			}
			if o, ok := v.(*jsonx.Object); ok {
				doc = o
			}
		}
		if req.Op == "release" {
			if !doc.Delete(req.Host) {
				return fail("%s is not held", req.Host)
			}
			msg = "📌 chore: release " + req.Host + " to the newest commit"
		} else {
			rev, err := commitOf(req.Rev)
			if err != nil {
				return fail("%v", err)
			}
			pin := jsonx.NewObject()
			pin.Set("rev", rev)
			pin.Set("by", who)
			pin.Set("at", h.now().Format(time.RFC3339))
			note := "held"
			msg = fmt.Sprintf("📌 chore: hold %s at %.7s", req.Host, rev)
			if req.Op == "rollback" {
				note = "rolled back"
				if req.From != "" {
					note = fmt.Sprintf("rolled back from %.7s", req.From)
				}
				msg = fmt.Sprintf("⏪ revert: roll %s back to %.7s", req.Host, rev)
			}
			pin.Set("note", note)
			doc.Set(req.Host, pin)
		}
		rel := "pins.json"
		if doc.Len() == 0 {
			if err := os.Remove(filepath.Join(dir, rel)); err != nil {
				return "", nil, err
			}
		} else if err := writeRepoFile(dir, rel, jsonx.Marshal(doc)); err != nil {
			return "", nil, err
		}
		return msg, []string{rel}, nil
	case "revert":
		rev, err := commitOf(req.Rev)
		if err != nil {
			return fail("%v", err)
		}
		if parents, _ := h.Repo.Git("rev-list", "--parents", "-n", "1", rev); len(strings.Fields(parents)) != 2 {
			return fail("%.7s is a merge or the first commit: revert it by hand", rev)
		}
		subject, _ := h.Repo.Git("log", "-1", "--format=%s", rev)
		if _, err := h.Repo.Git("revert", "--no-commit", rev); err != nil {
			_, _ = h.Repo.Git("revert", "--abort")
			return fail("%.7s does not revert cleanly (later commits changed the same lines): %v", rev, err)
		}
		files, err := h.Repo.Git("diff", "--cached", "--name-only")
		if err != nil {
			return "", nil, err
		}
		if files == "" {
			_, _ = h.Repo.Git("revert", "--abort")
			return fail("reverting %.7s changes nothing now", rev)
		}
		changed = strings.Split(files, "\n")
		// The subject without its gitmoji and type: "⏪ revert: add tailscale to client".
		if _, rest, ok := strings.Cut(subject, ": "); ok {
			subject = rest
		}
		return fmt.Sprintf("⏪ revert: %s (%.7s)", subject, rev), changed, nil
	}
	return fail("unknown operation %q", req.Op)
}

// Commit is one commit of the fleet's branch.
type Commit struct {
	Rev     string    `json:"rev"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
}

// Commits lists the newest n commits of a fleet repo clone.
func Commits(dir string, n int) []Commit {
	out, err := gitrepo.Repo{Dir: dir}.Git("log", fmt.Sprintf("-%d", n), "--format=%H%x1f%s%x1f%an%x1f%cI")
	if err != nil {
		return nil
	}
	var cs []Commit
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) != 4 {
			continue
		}
		t, _ := time.Parse(time.RFC3339, f[3])
		cs = append(cs, Commit{Rev: f[0], Subject: f[1], Author: f[2], Time: t})
	}
	return cs
}

func (h *Hub) opsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req OpsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		resp, err := h.Ops(req)
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("%s %s %s failed: %v", req.Op, req.Host, req.Rev, err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			writeJSON(w, http.StatusOK, resp)
		}
	})
}

// SendOps sends a day-2 operation to the hub.
func SendOps(socket string, req OpsRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/ops", req, &out)
}

// builderMessage matches the commits the builder publishes to go back:
// "vex: <host> runs <rev>".
var builderMessage = regexp.MustCompile(`^vex: \S+ runs ([0-9a-f]{40})$`)

// RunsCommit is the fleet commit a deployed commit stands for: a commit
// the builder made to go back to an older one has its files.
func RunsCommit(commit, message string) string {
	if m := builderMessage.FindStringSubmatch(strings.TrimSpace(message)); m != nil {
		return m[1]
	}
	return commit
}
