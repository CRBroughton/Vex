// Package hub is the fleet server's view of the fleet: machines report to
// it over the tailnet, it keeps a clone of the fleet repo, and it turns
// what changes into an activity feed. Everything lives in plain files
// under one state directory, so `vex serve` (one process per SSH session)
// reads it without talking to the hub:
//
//	<state>/reports/<host>.json   latest report from each machine (Stored)
//	<state>/events.jsonl          activity feed, oldest first (Event per line)
//	<state>/repo/                 clone of the fleet repo, kept in sync
//	<state>/repo.lock             flock shared by everything touching repo/
package hub

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/status"
)

// Stored is a report as the hub keeps it.
type Stored struct {
	Report     *status.Report `json:"report"`
	ReceivedAt time.Time      `json:"receivedAt"`
	// From is the address the report came from: where the machine is.
	From string `json:"from,omitempty"`
}

// Event is one line of the activity feed.
type Event struct {
	Time  time.Time `json:"time"`
	Host  string    `json:"host"`  // a machine, or "builder"
	Level string    `json:"level"` // info, ok, warn, error
	Text  string    `json:"text"`
}

// Builder is the fleet builder's status.json (modules/server/build-fleet.sh).
type Builder struct {
	Main      string                 `json:"main"`
	CheckedAt time.Time              `json:"checkedAt"`
	Run       BuilderRun             `json:"run"`
	Hosts     map[string]BuilderHost `json:"hosts"`
	// Deploy is, per host, the newest system the builder published: what
	// an agent that deploys itself is told to run.
	Deploy map[string]BuilderDeploy `json:"deploy,omitempty"`
}

// BuilderDeploy is a published system: the commit, and its store path.
type BuilderDeploy struct {
	Rev string `json:"rev"`
	// Main is the branch's head the builder built it for: Rev, or older
	// when the machine is held.
	Main    string    `json:"main,omitempty"`
	Message string    `json:"message"`
	Out     string    `json:"out"`
	At      time.Time `json:"at"`
}

// BuilderRun is the builder's latest run.
type BuilderRun struct {
	Rev        string    `json:"rev"`
	Running    bool      `json:"running"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
	Error      string    `json:"error"`
}

// BuilderHost is one host's latest build: result is building, built,
// published, unpublished, failed or skipped.
type BuilderHost struct {
	Rev    string    `json:"rev"`    // the commit it was built at (its pin, or the newest)
	Commit string    `json:"commit"` // what built/<host> points at: Rev, or a commit with Rev's files
	Result string    `json:"result"`
	At     time.Time `json:"at"`
	Log    []string  `json:"log"`
}

// Store is the hub's state directory.
type Store struct{ Dir string }

func (s Store) reports() string  { return filepath.Join(s.Dir, "reports") }
func (s Store) events() string   { return filepath.Join(s.Dir, "events.jsonl") }
func (s Store) RepoDir() string  { return filepath.Join(s.Dir, "repo") }
func (s Store) RepoLock() string { return filepath.Join(s.Dir, "repo.lock") }

// Reports returns the latest report of every machine that has reported.
func (s Store) Reports() map[string]*Stored {
	out := map[string]*Stored{}
	entries, _ := os.ReadDir(s.reports())
	for _, e := range entries {
		host, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.reports(), e.Name()))
		if err != nil {
			continue
		}
		var st Stored
		if json.Unmarshal(data, &st) == nil && st.Report != nil {
			out[host] = &st
		}
	}
	return out
}

func (s Store) saveReport(st *Stored) error {
	if err := os.MkdirAll(s.reports(), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.reports(), st.Report.Host+".json"), data)
}

// Progress is how far vex join has got with a machine: the step it is on,
// or the one it stopped at.
type Progress struct {
	Step   string    `json:"step"`
	Failed bool      `json:"failed,omitempty"`
	Time   time.Time `json:"time"`
}

func (s Store) progress() string { return filepath.Join(s.Dir, "progress") }

// SaveProgress records a machine's join step.
func (s Store) SaveProgress(host string, p Progress) error {
	if err := os.MkdirAll(s.progress(), 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(p)
	return writeAtomic(filepath.Join(s.progress(), host+".json"), data)
}

// Progress returns every machine's latest join step.
func (s Store) Progress() map[string]Progress {
	out := map[string]Progress{}
	entries, _ := os.ReadDir(s.progress())
	for _, e := range entries {
		host, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.progress(), e.Name()))
		var p Progress
		if err == nil && json.Unmarshal(data, &p) == nil {
			out[host] = p
		}
	}
	return out
}

// Events returns the newest n events, oldest first.
func (s Store) Events(n int) []Event {
	data, err := os.ReadFile(s.events())
	if err != nil {
		return nil
	}
	var out []Event
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Time.Before(out[b].Time) })
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

const keepEvents = 1000

// appendEvents adds events to the feed, trimming it to the newest
// keepEvents now and then. Only the hub writes it.
func (s Store) appendEvents(events []Event) error {
	if len(events) == 0 {
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.events(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	for _, e := range events {
		line, _ := json.Marshal(e)
		if _, err := f.Write(append(line, '\n')); err != nil {
			f.Close()
			return err
		}
	}
	info, err := f.Stat()
	f.Close()
	if err == nil && info.Size() > keepEvents*400 {
		var buf bytes.Buffer
		for _, e := range s.Events(keepEvents / 2) {
			line, _ := json.Marshal(e)
			buf.Write(append(line, '\n'))
		}
		return writeAtomic(s.events(), buf.Bytes())
	}
	return nil
}

// ReadBuilder reads the builder's status.json; nil if there is none.
func ReadBuilder(path string) *Builder {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var b Builder
	if json.Unmarshal(data, &b) != nil {
		return nil
	}
	return &b
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
