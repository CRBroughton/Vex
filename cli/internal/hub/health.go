package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

// HealthSettings is health.json in the fleet repo: when a machine gets a
// warning.
type HealthSettings struct {
	DiskPercent   int `json:"diskPercent"`   // a disk fuller than this
	MemoryPercent int `json:"memoryPercent"` // memory in use over this
	Generations   int `json:"generations"`   // more system generations kept than this
	// Not seen for this many minutes: servers, then laptops and desktops
	// (which sleep and travel).
	NotSeenServer      int `json:"notSeenServer"`
	NotSeenWorkstation int `json:"notSeenWorkstation"`
	BehindDays         int `json:"behindDays"` // not on its commit for this many days
}

// DefaultHealth is the warnings of a fleet without health.json.
var DefaultHealth = HealthSettings{DiskPercent: 90, MemoryPercent: 90, Generations: 30,
	NotSeenServer: 60, NotSeenWorkstation: 3 * 24 * 60, BehindDays: 7}

// ReadHealthSettings reads health.json from a fleet repo clone.
func ReadHealthSettings(dir string) HealthSettings {
	s := DefaultHealth
	if b, err := os.ReadFile(filepath.Join(dir, "health.json")); err == nil {
		read := DefaultHealth
		if json.Unmarshal(b, &read) == nil && read.Check() == nil {
			s = read
		}
	}
	return s
}

// Check reports what is wrong with the settings.
func (s HealthSettings) Check() error {
	switch {
	case s.DiskPercent < 50 || s.DiskPercent > 99:
		return fmt.Errorf("disk: 50 to 99%% (not %d)", s.DiskPercent)
	case s.MemoryPercent < 50 || s.MemoryPercent > 99:
		return fmt.Errorf("memory: 50 to 99%% (not %d)", s.MemoryPercent)
	case s.Generations < 2 || s.Generations > 1000:
		return fmt.Errorf("generations: 2 to 1000 (not %d)", s.Generations)
	case s.NotSeenServer < 5 || s.NotSeenWorkstation < 5:
		return errors.New("not seen: at least 5 minutes")
	case s.BehindDays < 1 || s.BehindDays > 365:
		return fmt.Errorf("behind: 1 to 365 days (not %d)", s.BehindDays)
	}
	return nil
}

// Minutes says a number of minutes in words: "1 hour", "3 days".
func Minutes(m int) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case m%(24*60) == 0:
		return plural(m/(24*60), "day")
	case m%60 == 0:
		return plural(m/60, "hour")
	}
	return plural(m, "minute")
}

// SetHealth commits new settings to health.json.
func (h *Hub) SetHealth(s HealthSettings, author string) (EditResponse, error) {
	if err := s.Check(); err != nil {
		return EditResponse{}, fleet.UserError{Err: err}
	}
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	b = append(b, '\n')
	if old, err := os.ReadFile(filepath.Join(h.Repo.Dir, "health.json")); err == nil && bytes.Equal(old, b) {
		return EditResponse{Message: "nothing changed"}, nil
	}
	if _, err := os.Stat(filepath.Join(h.Repo.Dir, "health.json")); err != nil && s == DefaultHealth {
		return EditResponse{Message: "nothing changed"}, nil
	}
	paths := []string{"health.json"}
	if err := writeRepoFile(h.Repo.Dir, "health.json", b); err != nil {
		return EditResponse{}, err
	}
	msg := fmt.Sprintf("🩺 chore: warn at disk %d%%, memory %d%%, %d generations, unseen servers %s, others %s",
		s.DiskPercent, s.MemoryPercent, s.Generations, Minutes(s.NotSeenServer), Minutes(s.NotSeenWorkstation))
	rev, err := h.Repo.Commit(msg, author, paths...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(paths)
		return EditResponse{}, err
	}
	who, _, _ := strings.Cut(author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info",
		Text: fmt.Sprintf("%s: changed when machines get warnings (%.7s)", who, rev)}})
	return EditResponse{Rev: rev}, nil
}

// HealthRequest changes health.json.
type HealthRequest struct {
	Settings HealthSettings `json:"settings"`
	Author   string         `json:"author"`
}

func (h *Hub) healthHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req HealthRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		resp, err := h.SetHealth(req.Settings, req.Author)
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("health settings failed: %v", err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			writeJSON(w, http.StatusOK, resp)
		}
	})
}

// SendHealth changes health.json through the hub.
func SendHealth(socket string, req HealthRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/health-settings", req, &out)
}
