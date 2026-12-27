package hub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

// Fleet updates: on a schedule (updates.json in the fleet repo) or when
// asked, the hub runs nix flake update on a copy of the fleet's flake and
// keeps what changed as a pending update. Applying it is one commit of the
// new flake.lock; the builder and comin do the rest. With "then": "apply"
// the hub applies what it finds by itself.

// UpdateSettings is updates.json.
type UpdateSettings struct {
	Every  string   `json:"every"`            // never, day, week, month
	Day    string   `json:"day,omitempty"`    // week: monday … sunday
	Date   int      `json:"date,omitempty"`   // month: 1 … 28
	At     string   `json:"at,omitempty"`     // HH:MM, the server's time
	Inputs []string `json:"inputs,omitempty"` // the flake inputs to update; none: all
	Then   string   `json:"then"`             // wait (for an OK) or apply
}

// DefaultUpdates is the schedule of a fleet without updates.json.
var DefaultUpdates = UpdateSettings{Every: "week", Day: "sunday", At: "03:00", Then: "wait"}

// Weekdays are the days a weekly check may run on.
var Weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// ReadUpdateSettings reads updates.json from a fleet repo clone.
func ReadUpdateSettings(dir string) UpdateSettings {
	s := DefaultUpdates
	if b, err := os.ReadFile(filepath.Join(dir, "updates.json")); err == nil {
		var read UpdateSettings
		if json.Unmarshal(b, &read) == nil && read.Check() == nil {
			s = read
		}
	}
	return s
}

// Check reports what is wrong with the settings.
func (s UpdateSettings) Check() error {
	switch s.Every {
	case "never":
	case "day":
	case "week":
		if !slices.Contains(Weekdays, s.Day) {
			return fmt.Errorf("which day of the week? (not %q)", s.Day)
		}
	case "month":
		if s.Date < 1 || s.Date > 28 {
			return fmt.Errorf("a day of the month from 1 to 28 (not %d)", s.Date)
		}
	default:
		return fmt.Errorf("every: never, day, week or month (not %q)", s.Every)
	}
	if s.Every != "never" {
		if _, _, err := s.clock(); err != nil {
			return err
		}
	}
	if s.Then != "wait" && s.Then != "apply" {
		return fmt.Errorf("then: wait or apply (not %q)", s.Then)
	}
	return nil
}

func (s UpdateSettings) clock() (hour, minute int, err error) {
	hh, mm, ok := strings.Cut(s.At, ":")
	hour, err1 := strconv.Atoi(hh)
	minute, err2 := strconv.Atoi(mm)
	if !ok || err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 || len(mm) != 2 {
		return 0, 0, fmt.Errorf("a time like 03:00 (not %q)", s.At)
	}
	return hour, minute, nil
}

// Next is the first scheduled check after t, in t's time zone; zero: never.
func (s UpdateSettings) Next(t time.Time) time.Time {
	hour, minute, err := s.clock()
	if s.Every == "never" || err != nil {
		return time.Time{}
	}
	at := func(y int, mo time.Month, d int) time.Time {
		return time.Date(y, mo, d, hour, minute, 0, 0, t.Location())
	}
	switch s.Every {
	case "day":
		n := at(t.Year(), t.Month(), t.Day())
		if !n.After(t) {
			n = at(t.Year(), t.Month(), t.Day()+1)
		}
		return n
	case "week":
		want := time.Weekday((slices.Index(Weekdays, s.Day) + 1) % 7)
		for d := 0; d <= 7; d++ {
			n := at(t.Year(), t.Month(), t.Day()+d)
			if n.Weekday() == want && n.After(t) {
				return n
			}
		}
	case "month":
		n := at(t.Year(), t.Month(), s.Date)
		if !n.After(t) {
			n = at(t.Year(), t.Month()+1, s.Date)
		}
		return n
	}
	return time.Time{}
}

// Describe says the settings in words: "every Sunday at 03:00".
func (s UpdateSettings) Describe() string {
	switch s.Every {
	case "day":
		return "every day at " + s.At
	case "week":
		return "every " + Title(s.Day) + " at " + s.At
	case "month":
		return "on the " + ordinal(s.Date) + " of every month at " + s.At
	}
	return "never by itself, only when asked"
}

// DescribeThen says what happens to an update found.
func (s UpdateSettings) DescribeThen() string {
	if s.Then == "apply" {
		return "apply it by itself"
	}
	return "wait for an OK"
}

// DescribeInputs says which inputs are updated.
func (s UpdateSettings) DescribeInputs() string {
	if len(s.Inputs) == 0 {
		return "all inputs"
	}
	return strings.Join(s.Inputs, ", ")
}

// Title capitalises a word.
func Title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return strconv.Itoa(n) + suffix
}

// InputChange is one locked input that an update moves.
type InputChange struct {
	Input    string    `json:"input"`
	From     string    `json:"from"` // revision, or the start of its hash
	To       string    `json:"to"`
	FromTime time.Time `json:"fromTime"`
	ToTime   time.Time `json:"toTime"`
}

// Describe: "nixpkgs 2026-11-30 → 2026-12-07 (e1f2a3b → 9c8d7e6)".
func (c InputChange) Describe() string {
	day := func(t time.Time) string {
		if t.IsZero() {
			return "?"
		}
		return t.UTC().Format("2006-01-02")
	}
	return fmt.Sprintf("%s %s → %s (%s → %s)", c.Input, day(c.FromTime), day(c.ToTime), c.From, c.To)
}

// PendingUpdate is an update found and not applied yet.
type PendingUpdate struct {
	Found   time.Time     `json:"found"`
	By      string        `json:"by"`   // who asked; "" the schedule
	Base    string        `json:"base"` // sha256 of the flake.lock it updates
	Lock    string        `json:"lock"` // the new flake.lock
	Changes []InputChange `json:"changes"`
	// Rev is the update as a commit on the vex/update branch, which the
	// builder builds for every machine (the preview) and applying moves
	// main to; "": no builder, applying commits the lock.
	Rev string `json:"rev,omitempty"`
	// Previewed: the hub has seen the preview of Rev finish.
	Previewed bool `json:"previewed,omitempty"`
}

// AppliedUpdate is the last update applied.
type AppliedUpdate struct {
	At      time.Time     `json:"at"`
	By      string        `json:"by"`
	Rev     string        `json:"rev"`
	Changes []InputChange `json:"changes"`
}

// UpdateState is what the hub knows about updates (update.json in its
// state directory).
type UpdateState struct {
	// Since is when the schedule started counting: a new schedule does not
	// run the checks it would have run before it existed.
	Since      time.Time      `json:"since"`
	LastCheck  time.Time      `json:"lastCheck,omitzero"`
	CheckError string         `json:"checkError,omitempty"`
	Checking   bool           `json:"checking,omitempty"`
	Pending    *PendingUpdate `json:"pending,omitempty"`
	Applied    *AppliedUpdate `json:"applied,omitempty"`
}

func (s Store) updateFile() string { return filepath.Join(s.Dir, "update.json") }

// Updates reads the hub's update state.
func (s Store) Updates() UpdateState {
	var st UpdateState
	if b, err := os.ReadFile(s.updateFile()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (s Store) saveUpdates(st UpdateState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.updateFile() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.updateFile())
}

var updateMu sync.Mutex // one check or change of the update state at a time

func (h *Hub) changeUpdates(f func(*UpdateState)) error {
	st := h.Store.Updates()
	f(&st)
	return h.Store.saveUpdates(st)
}

// FlakeInputs are the fleet flake's own inputs, from its flake.lock.
func FlakeInputs(dir string) []string {
	b, err := os.ReadFile(filepath.Join(dir, "flake.lock"))
	if err != nil {
		return nil
	}
	var lock flakeLock
	if json.Unmarshal(b, &lock) != nil {
		return nil
	}
	var out []string
	for name, ref := range lock.Nodes[lock.rootName()].Inputs {
		var node string
		if json.Unmarshal(ref, &node) == nil { // not a follows
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

type flakeLock struct {
	Nodes map[string]struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
		Locked struct {
			Rev          string `json:"rev"`
			NarHash      string `json:"narHash"`
			LastModified int64  `json:"lastModified"`
		} `json:"locked"`
	} `json:"nodes"`
	Root string `json:"root"`
}

func (l flakeLock) rootName() string {
	if l.Root == "" {
		return "root"
	}
	return l.Root
}

// lockChanges are the inputs whose locked source differs between two
// flake.locks, by node name, sorted.
func lockChanges(before, after []byte) ([]InputChange, error) {
	var a, b flakeLock
	if err := json.Unmarshal(before, &a); err != nil {
		return nil, fmt.Errorf("flake.lock: %w", err)
	}
	if err := json.Unmarshal(after, &b); err != nil {
		return nil, fmt.Errorf("the new flake.lock: %w", err)
	}
	id := func(rev, hash string) string {
		if rev != "" {
			return fmt.Sprintf("%.7s", rev)
		}
		h := strings.TrimPrefix(hash, "sha256-")
		return fmt.Sprintf("%.7s", h)
	}
	var out []InputChange
	for name, nb := range b.Nodes {
		if name == b.rootName() {
			continue
		}
		na, had := a.Nodes[name]
		if had && na.Locked.NarHash == nb.Locked.NarHash {
			continue
		}
		c := InputChange{Input: name, To: id(nb.Locked.Rev, nb.Locked.NarHash), ToTime: unix(nb.Locked.LastModified)}
		if had {
			c.From, c.FromTime = id(na.Locked.Rev, na.Locked.NarHash), unix(na.Locked.LastModified)
		} else {
			c.From = "new"
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Input < out[j].Input })
	return out, nil
}

func unix(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// CheckUpdates runs nix flake update on a copy of the fleet's flake and
// keeps what changed as the pending update; with then: apply, and asked
// by the schedule (by ""), it applies it too.
func (h *Hub) CheckUpdates(author string) (string, error) {
	by, _, _ := strings.Cut(author, " <")
	if !updateMu.TryLock() {
		return "", fleet.UserError{Err: errors.New("a check for updates is running already")}
	}
	defer updateMu.Unlock()
	_ = h.changeUpdates(func(st *UpdateState) { st.Checking = true })
	msg, apply, err := h.checkUpdates(author)
	_ = h.changeUpdates(func(st *UpdateState) {
		st.Checking, st.LastCheck, st.CheckError = false, h.now(), ""
		if err != nil {
			st.CheckError = err.Error()
		}
	})
	who := by
	if who == "" {
		who = "schedule"
	}
	if err != nil {
		_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "error", Text: who + ": checking for updates failed: " + firstLine(err.Error())}})
		return "", err
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info", Text: who + ": " + msg}})
	if apply {
		resp, err := h.applyUpdate(h.selfAuthor())
		if err != nil {
			_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "error", Text: "applying the update failed: " + firstLine(err.Error())}})
			return msg, err
		}
		return msg + "; applied as " + fmt.Sprintf("%.7s", resp.Rev), nil
	}
	return msg, nil
}

func (h *Hub) selfAuthor() string { return fmt.Sprintf("vex <vex@%s>", h.hostName()) }

// updateMessage is the commit message of an update.
func updateMessage(changes []InputChange) string {
	var names []string
	for _, c := range changes {
		names = append(names, c.Input)
	}
	if len(names) > 4 {
		return fmt.Sprintf("⬆️ chore: update %s and %d more", strings.Join(names[:3], ", "), len(names)-3)
	}
	return "⬆️ chore: update " + strings.Join(names, ", ")
}

func (h *Hub) checkUpdates(author string) (msg string, apply bool, err error) {
	by, _, _ := strings.Cut(author, " <")
	// The flake as it is on the branch now.
	var flakeNix, lock []byte
	var settings UpdateSettings
	err = func() error {
		unlock, err := gitrepo.Lock(h.Store.RepoLock())
		if err != nil {
			return err
		}
		defer unlock()
		if err := h.Repo.Sync(); err != nil {
			return err
		}
		settings = ReadUpdateSettings(h.Repo.Dir)
		if flakeNix, err = os.ReadFile(filepath.Join(h.Repo.Dir, "flake.nix")); err != nil {
			return err
		}
		lock, err = os.ReadFile(filepath.Join(h.Repo.Dir, "flake.lock"))
		return err
	}()
	if err != nil {
		return "", false, err
	}
	work, err := os.MkdirTemp(h.Store.Dir, "update-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(work)
	if err := os.WriteFile(filepath.Join(work, "flake.nix"), flakeNix, 0o644); err != nil {
		return "", false, err
	}
	if err := os.WriteFile(filepath.Join(work, "flake.lock"), lock, 0o644); err != nil {
		return "", false, err
	}
	// A flake in a git work tree sees only what git tracks.
	g := gitrepo.Repo{Dir: work}
	if _, err := g.Git("init", "--quiet"); err != nil {
		return "", false, err
	}
	if _, err := g.Git("add", "flake.nix", "flake.lock"); err != nil {
		return "", false, err
	}
	// tarball-ttl 0: ask where each input lives now, not what nix fetched
	// in the last hour.
	args := append([]string{"--extra-experimental-features", "nix-command flakes", "--option", "tarball-ttl", "0",
		"flake", "update", "--flake", work}, settings.Inputs...)
	cmd := h.command("nix", args...)
	cmd.Dir = work
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return "", false, err
	}
	var late atomic.Bool
	timer := time.AfterFunc(10*time.Minute, func() { late.Store(true); _ = cmd.Process.Kill() })
	err = cmd.Wait()
	timer.Stop()
	if late.Load() {
		return "", false, errors.New("nix flake update took over 10 minutes")
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", false, fmt.Errorf("nix flake update: %s", strings.TrimSpace(out.String()))
		}
		return "", false, err
	}
	newLock, err := os.ReadFile(filepath.Join(work, "flake.lock"))
	if err != nil {
		return "", false, err
	}
	changes, err := lockChanges(lock, newLock)
	if err != nil {
		return "", false, err
	}
	if len(changes) == 0 {
		_ = h.changeUpdates(func(st *UpdateState) { st.Pending = nil })
		return "checked for updates: everything is up to date", false, nil
	}
	p := &PendingUpdate{Found: h.now(), By: by, Base: sum(lock), Lock: string(newLock), Changes: changes}
	if h.BuilderStatus != "" {
		// The update as a commit of its own, for the builder to build
		// every machine at before anyone applies it.
		if author == "" {
			author = h.selfAuthor()
		}
		if p.Rev, err = h.updateCommit(lock, newLock, updateMessage(changes), author); err != nil {
			return "", false, err
		}
		if err := os.WriteFile(h.Store.PreviewFile(), []byte(p.Rev+"\n"), 0o644); err != nil {
			return "", false, err
		}
	}
	if err := h.changeUpdates(func(st *UpdateState) { st.Pending = p }); err != nil {
		return "", false, err
	}
	var names []string
	for _, c := range changes {
		names = append(names, c.Input)
	}
	msg = "an update was found: " + strings.Join(names, ", ")
	switch {
	case p.Rev != "":
		return msg + "; the server builds it for every machine before it goes anywhere", false, nil
	case settings.Then == "apply" && by == "":
		return msg, true, nil
	}
	return msg + "; it waits for an OK (dashboard: u)", false, nil
}

// updateCommit commits newLock onto the branch's head, on vex/update only.
func (h *Hub) updateCommit(lock, newLock []byte, msg, author string) (string, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return "", err
	}
	cur, err := os.ReadFile(filepath.Join(h.Repo.Dir, "flake.lock"))
	if err != nil {
		return "", err
	}
	if sum(cur) != sum(lock) {
		return "", errors.New("the fleet's flake.lock changed during the check; check again")
	}
	rev, err := h.Repo.CommitOnto("HEAD", "flake.lock", newLock, msg, author)
	if err != nil {
		return "", err
	}
	return rev, h.Repo.PushRef(rev, "refs/heads/vex/update")
}

// ApplyUpdate commits the pending update's flake.lock.
func (h *Hub) ApplyUpdate(author string) (EditResponse, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	return h.applyUpdate(author)
}

func (h *Hub) applyUpdate(author string) (EditResponse, error) {
	p := h.Store.Updates().Pending
	if p == nil {
		return EditResponse{}, fleet.UserError{Err: errors.New("there is no update waiting; check for one first")}
	}
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	cur, err := os.ReadFile(filepath.Join(h.Repo.Dir, "flake.lock"))
	if err != nil {
		return EditResponse{}, err
	}
	if sum(cur) != p.Base {
		return EditResponse{}, fleet.UserError{Err: errors.New("the fleet's flake.lock changed since this update was found; check again")}
	}
	msg := updateMessage(p.Changes)
	var rev string
	head, _ := h.Repo.Git("rev-parse", "HEAD")
	parent := ""
	if p.Rev != "" {
		if _, err := h.Repo.Git("cat-file", "-e", p.Rev+"^{commit}"); err != nil {
			_, _ = h.Repo.Git("fetch", "--quiet", "origin", "vex/update")
		}
		parent, _ = h.Repo.Git("rev-parse", "--quiet", "--verify", p.Rev+"^")
	}
	if parent != "" && parent == head {
		// Main has not moved: it becomes exactly the commit the server
		// built, so the machines deploy what was previewed.
		if _, err := h.Repo.Git("merge", "--quiet", "--ff-only", p.Rev); err != nil {
			return EditResponse{}, err
		}
		if err := h.Repo.Push(); err != nil {
			_, _ = h.Repo.Git("reset", "--quiet", "--hard", head)
			return EditResponse{}, err
		}
		rev = p.Rev
	} else {
		paths := []string{"flake.lock"}
		if err := writeRepoFile(h.Repo.Dir, "flake.lock", []byte(p.Lock)); err != nil {
			return EditResponse{}, err
		}
		rev, err = h.Repo.Commit(msg, author, paths...)
		if err == nil {
			err = h.Repo.Push()
		}
		if err != nil {
			h.discard(paths)
			return EditResponse{}, err
		}
	}
	_ = os.Remove(h.Store.PreviewFile())
	who, _, _ := strings.Cut(author, " <")
	_ = h.changeUpdates(func(st *UpdateState) {
		st.Pending = nil
		st.Applied = &AppliedUpdate{At: h.now(), By: who, Rev: rev, Changes: p.Changes}
	})
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info",
		Text: fmt.Sprintf("%s: applied the update: %s (%.7s)", who, strings.SplitN(msg, ": ", 2)[1], rev)}})
	return EditResponse{Rev: rev}, nil
}

// SetUpdates commits new settings to updates.json.
func (h *Hub) SetUpdates(s UpdateSettings, author string) (EditResponse, error) {
	if err := s.Check(); err != nil {
		return EditResponse{}, fleet.UserError{Err: err}
	}
	if s.Every != "week" {
		s.Day = ""
	}
	if s.Every != "month" {
		s.Date = 0
	}
	if s.Every == "never" {
		s.At = ""
	}
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	have := FlakeInputs(h.Repo.Dir)
	for _, in := range s.Inputs {
		if !slices.Contains(have, in) {
			return EditResponse{}, fleet.UserError{Err: fmt.Errorf("the fleet's flake has no input %q (it has %s)", in, strings.Join(have, ", "))}
		}
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	if old, err := os.ReadFile(filepath.Join(h.Repo.Dir, "updates.json")); err == nil {
		var o UpdateSettings
		if json.Unmarshal(old, &o) == nil {
			if ob, _ := json.MarshalIndent(o, "", "  "); bytes.Equal(ob, b) {
				return EditResponse{Message: "nothing changed"}, nil
			}
		}
	}
	paths := []string{"updates.json"}
	if err := writeRepoFile(h.Repo.Dir, "updates.json", append(b, '\n')); err != nil {
		return EditResponse{}, err
	}
	msg := "⏰ chore: check for updates " + s.Describe()
	if s.Every != "never" {
		msg += ", then " + s.DescribeThen()
	}
	rev, err := h.Repo.Commit(msg, author, paths...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(paths)
		return EditResponse{}, err
	}
	_ = h.changeUpdates(func(st *UpdateState) { st.Since = h.now() })
	who, _, _ := strings.Cut(author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info",
		Text: fmt.Sprintf("%s: %s (%.7s)", who, strings.SplitN(msg, ": ", 2)[1], rev)}})
	return EditResponse{Rev: rev}, nil
}

// DropUpdate forgets the pending update.
func (h *Hub) DropUpdate(author string) (EditResponse, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	if h.Store.Updates().Pending == nil {
		return EditResponse{}, fleet.UserError{Err: errors.New("there is no update waiting")}
	}
	if err := h.changeUpdates(func(st *UpdateState) { st.Pending = nil }); err != nil {
		return EditResponse{}, err
	}
	_ = os.Remove(h.Store.PreviewFile())
	who, _, _ := strings.Cut(author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info", Text: who + ": dropped the update that was waiting"}})
	return EditResponse{Message: "dropped; the next check finds it again"}, nil
}

// NextUpdateCheck is when the schedule checks next; zero: never.
func (h *Hub) NextUpdateCheck() time.Time {
	return NextCheck(ReadUpdateSettings(h.Repo.Dir), h.Store.Updates())
}

// NextCheck is when settings check next, given the state.
func NextCheck(s UpdateSettings, st UpdateState) time.Time {
	from := st.Since
	if st.LastCheck.After(from) {
		from = st.LastCheck
	}
	if from.IsZero() { // the hub has not started counting yet
		from = time.Now()
	}
	return s.Next(from.Local())
}

// updateTick runs a scheduled check when one is due.
func (h *Hub) updateTick() error {
	if err := h.previewTick(); err != nil {
		return err
	}
	if h.Store.Updates().Since.IsZero() {
		return h.changeUpdates(func(st *UpdateState) { st.Since = h.now() })
	}
	next := h.NextUpdateCheck()
	if next.IsZero() || h.now().Before(next) {
		return nil
	}
	_, err := h.CheckUpdates("")
	return err
}

// UpdatesRequest is a change to fleet updates: check, apply, drop, settings.
type UpdatesRequest struct {
	Op       string          `json:"op"`
	Settings *UpdateSettings `json:"settings,omitempty"`
	Author   string          `json:"author"`
}

func (h *Hub) updatesHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req UpdatesRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		var resp EditResponse
		var err error
		switch req.Op {
		case "check":
			resp.Message, err = h.CheckUpdates(req.Author)
		case "apply":
			resp, err = h.ApplyUpdate(req.Author)
		case "drop":
			resp, err = h.DropUpdate(req.Author)
		case "settings":
			if req.Settings == nil {
				err = fleet.UserError{Err: errors.New("which settings?")}
			} else {
				resp, err = h.SetUpdates(*req.Settings, req.Author)
			}
		default:
			err = fleet.UserError{Err: fmt.Errorf("unknown operation %q", req.Op)}
		}
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("updates %s failed: %v", req.Op, err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			writeJSON(w, http.StatusOK, resp)
		}
	})
}

// SendUpdates sends a change to fleet updates to the hub.
func SendUpdates(socket string, req UpdatesRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/updates", req, &out)
}

// PreviewFile is where the hub asks the builder for a preview build.
func (s Store) PreviewFile() string { return filepath.Join(s.Dir, "preview-build") }

// Preview is the builder's build of an update for every machine
// (preview.json next to its status.json).
type Preview struct {
	Rev        string                 `json:"rev"`
	StartedAt  time.Time              `json:"startedAt"`
	FinishedAt time.Time              `json:"finishedAt,omitzero"`
	Running    bool                   `json:"running"`
	Error      string                 `json:"error,omitempty"` // the whole preview failed
	Hosts      map[string]PreviewHost `json:"hosts"`
}

// PreviewHost is one machine in a preview.
type PreviewHost struct {
	Result    string   `json:"result"` // building, built, failed, skipped (another system), held
	Log       []string `json:"log,omitempty"`
	Diff      []string `json:"diff,omitempty"` // nix store diff-closures
	Packages  int      `json:"packages"`       // store paths new in its closure
	SizeDelta int64    `json:"sizeDelta"`      // bytes, of the whole closure
	Reboot    bool     `json:"reboot"`         // its kernel changes
	New       bool     `json:"new,omitempty"`
}

// ReadPreview reads the preview next to the builder's status.json; nil: none.
func ReadPreview(builderStatus string) *Preview {
	if builderStatus == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(builderStatus), "preview.json"))
	if err != nil {
		return nil
	}
	var p Preview
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

// Done: the preview finished.
func (p *Preview) Done() bool { return p != nil && !p.Running && !p.FinishedAt.IsZero() }

// Count is how many machines the update built on and failed on, of those it
// goes to (held machines and other systems are not counted).
func (p *Preview) Count() (built, failed, total int) {
	for _, h := range p.Hosts {
		switch h.Result {
		case "built":
			built++
		case "failed":
			failed++
		case "building":
		default:
			continue
		}
		total++
	}
	return built, failed, total
}

// Failed are the machines the update does not build on, sorted.
func (p *Preview) Failed() []string {
	var out []string
	for name, h := range p.Hosts {
		if h.Result == "failed" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// previewTick notes a finished preview in the feed, and with then: apply,
// applies an update found by the schedule that builds everywhere.
func (h *Hub) previewTick() error {
	st := h.Store.Updates()
	p := st.Pending
	if p == nil || p.Rev == "" || p.Previewed {
		return nil
	}
	pv := ReadPreview(h.BuilderStatus)
	if !pv.Done() || pv.Rev != p.Rev {
		return nil
	}
	if err := h.changeUpdates(func(st *UpdateState) {
		if st.Pending != nil && st.Pending.Rev == p.Rev {
			st.Pending.Previewed = true
		}
	}); err != nil {
		return err
	}
	built, failed, total := pv.Count()
	level, text := "ok", fmt.Sprintf("the update builds on every machine (%d)", total)
	switch {
	case pv.Error != "":
		level, text = "error", "the update does not build: "+firstLine(pv.Error)
	case failed > 0:
		level, text = "warn", fmt.Sprintf("the update builds on %d of %d machines; not on %s", built, total, strings.Join(pv.Failed(), ", "))
	}
	auto := p.By == "" && ReadUpdateSettings(h.Repo.Dir).Then == "apply"
	if !auto || level != "ok" {
		text += "; it waits for an OK (dashboard: u)"
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: level, Text: text}})
	if auto && level == "ok" {
		if !updateMu.TryLock() {
			return nil
		}
		defer updateMu.Unlock()
		if _, err := h.applyUpdate(h.selfAuthor()); err != nil {
			_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "error", Text: "applying the update failed: " + firstLine(err.Error())}})
			return err
		}
	}
	return nil
}
