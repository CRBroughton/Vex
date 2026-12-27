// Package fleetview turns what the hub knows (machine reports, the
// builder's status, the fleet repo) into one state per host, for `vex
// serve`'s status command and the TUI.
package fleetview

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/status"
)

// State is a host's overall condition, worst first.
type State int

const (
	Failed    State = iota // a deploy, evaluation or build failed, or units failed
	Offline                // not reporting
	Busy                   // switching, evaluating or building
	Waiting                // the server is building its newest commit, or it is about to fetch it
	Attention              // up to date but needs a reboot
	OK                     // running the newest commit
)

// Host is one machine as the fleet sees it.
type Host struct {
	Name            string
	State           State
	Summary         string // one line: why it is in this state
	Deployed        string // commit it runs ("" if unknown)
	DeployedMessage string
	Report          *hub.Stored      // nil: never reported
	Build           *hub.BuilderHost // nil: the builder has no result for it
	Modules         []string         // from its vex.json
	Users           []string
	Joining         *hub.Progress // vex join's latest step, until the machine reports
	Pin             *hub.Pin      // held at a commit of its own (pins.json)
	// Kind is server, laptop or desktop, from its modules.
	Kind string
	// Warnings are what health.json warns about, most urgent first.
	Warnings []string
	// Actions are what people asked the machine to do, newest last.
	Actions []hub.ActionRecord
}

// Workstation: a laptop or desktop, which sleeps and travels.
func (h *Host) Workstation() bool { return h.Kind == "laptop" || h.Kind == "desktop" }

// OpenActions are the actions the machine has not answered yet.
func (h *Host) OpenActions() []hub.ActionRecord {
	var out []hub.ActionRecord
	for _, a := range h.Actions {
		if a.Open() {
			out = append(out, a)
		}
	}
	return out
}

// Want is the commit the host should run: its pin, or the newest.
func (v *View) Want(h *Host) string {
	if h.Pin != nil {
		return h.Pin.Rev
	}
	return v.Main
}

// View is the fleet at one moment.
type View struct {
	Now      time.Time
	Main     string            // newest commit of the fleet branch
	Messages map[string]string // commit to subject, for recent commits
	Builder  *hub.Builder
	Hosts    []*Host
	Events   []hub.Event
	// Update is the fleet update waiting for an OK; nil: none.
	Update *hub.PendingUpdate
	// UpdateError is why the last check for updates failed; "": it did not.
	UpdateError string
	// Preview is the builder's build of Update for every machine; nil:
	// none (yet).
	Preview *hub.Preview
	// Health is when machines get warnings (health.json).
	Health hub.HealthSettings
}

// UpdateBadge says what about fleet updates needs someone: an update
// waiting, or a check that failed; "" nothing.
func (v *View) UpdateBadge() (text string, failed bool) {
	switch {
	case v.Update != nil:
		var names []string
		for _, c := range v.Update.Changes {
			names = append(names, c.Input)
		}
		pv := v.Preview
		switch {
		case v.Update.Rev == "":
			return "update waiting: " + strings.Join(names, ", "), false
		case !pv.Done():
			return "update found (" + strings.Join(names, ", ") + "): building it", false
		case pv.Error != "":
			return "update found: it does not build", true
		}
		built, failed, total := pv.Count()
		if failed > 0 {
			return fmt.Sprintf("update ready: builds on %d of %d", built, total), false
		}
		return fmt.Sprintf("update ready: builds on all %d", total), false
	case v.UpdateError != "":
		return "checking for updates failed", true
	}
	return "", false
}

// Message is a commit's subject, or "".
func (v *View) Message(rev string) string { return v.Messages[rev] }

// Short is a commit's first seven characters.
func Short(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

// Source is where a view is built from.
type Source struct {
	Store         hub.Store
	BuilderStatus string
	CanSee        func(host string) bool // nil: everything
	Events        int                    // how many feed events to load
}

// Build reads everything and derives each host's state.
func Build(src Source, now time.Time) *View {
	v := &View{Now: now, Messages: map[string]string{}}
	repo := gitrepo.Repo{Dir: src.Store.RepoDir()}
	if out, err := repo.Git("log", "--format=%H%x09%s", "-n", "300", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if rev, msg, ok := strings.Cut(line, "\t"); ok {
				v.Messages[rev] = msg
			}
		}
		v.Main, _ = repo.Git("rev-parse", "HEAD")
	}
	if src.BuilderStatus != "" {
		v.Builder = hub.ReadBuilder(src.BuilderStatus)
		if v.Builder != nil && v.Builder.Main != "" {
			v.Main = v.Builder.Main
		}
	}
	can := src.CanSee
	if can == nil {
		can = func(string) bool { return true }
	}

	reports := src.Store.Reports()
	progress := src.Store.Progress()
	names := map[string]bool{}
	for h := range reports {
		names[h] = true
	}
	f, _ := fleet.Load(src.Store.RepoDir())
	pins := hub.ReadPins(src.Store.RepoDir())
	v.Health = hub.ReadHealthSettings(src.Store.RepoDir())
	actions := src.Store.AllActions()
	us := src.Store.Updates()
	v.Update, v.UpdateError = us.Pending, us.CheckError
	if pv := hub.ReadPreview(src.BuilderStatus); us.Pending != nil && pv != nil && pv.Rev == us.Pending.Rev {
		v.Preview = pv
	}
	if f != nil {
		for h := range f.Hosts {
			names[h] = true
		}
	}
	// Hosts with a host key but no vex.json (Nix-only hosts) report too.
	if entries, err := os.ReadDir(filepath.Join(src.Store.RepoDir(), "hosts")); err == nil {
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(src.Store.RepoDir(), "hosts", e.Name(), "host-key.pub")); err == nil {
				names[e.Name()] = true
			}
		}
	}

	for name := range names {
		if !can(name) {
			continue
		}
		h := &Host{Name: name, Report: reports[name]}
		if p, ok := pins[name]; ok {
			h.Pin = &p
		}
		if p, ok := progress[name]; ok && now.Sub(p.Time) < joinFresh &&
			(h.Report == nil || h.Report.ReceivedAt.Before(p.Time)) {
			h.Joining = &p
		}
		if v.Builder != nil {
			if b, ok := v.Builder.Hosts[name]; ok {
				h.Build = &b
			}
		}
		if f != nil && f.Hosts[name] != nil {
			h.Modules = fleet.ModulesOn(f.Hosts[name])
			if f.Hosts[name].Doc != nil {
				h.Users = fleet.HostUsers(f.Hosts[name].Doc)
			}
		}
		h.Kind = "server"
		for _, m := range h.Modules {
			if m == "laptop" || m == "desktop" {
				h.Kind = m
			}
		}
		h.Actions = actions[name].List
		v.derive(h)
		v.warn(h)
		v.Hosts = append(v.Hosts, h)
	}
	sort.Slice(v.Hosts, func(a, b int) bool {
		if v.Hosts[a].State != v.Hosts[b].State {
			return v.Hosts[a].State < v.Hosts[b].State
		}
		return v.Hosts[a].Name < v.Hosts[b].Name
	})

	for _, e := range src.Store.Events(src.Events) {
		// Builder events name every host, so only admins (who see all) get them.
		if can(e.Host) {
			v.Events = append(v.Events, e)
		}
	}
	return v
}

func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// Ago is how long before the view a time was, e.g. "3m ago".
func (v *View) Ago(t time.Time) string { return ago(v.Now, t) }

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// derive sets a host's state, summary and deployed commit.
// joinFresh is how long a vex join step stands in for a machine's state:
// longer than any install, short enough to forget an abandoned one.
const joinFresh = 2 * time.Hour

func (v *View) derive(h *Host) {
	if p := h.Joining; p != nil {
		if p.Failed {
			h.State, h.Summary = Failed, "join stopped at: "+p.Step
		} else {
			h.State, h.Summary = Busy, "joining: "+p.Step
		}
		return
	}
	if h.Report == nil {
		h.State, h.Summary = Offline, "has never reported (set vex.agent.hubUrl)"
		v.deriveBuildOnly(h)
		return
	}
	r := h.Report.Report
	if r.Comin != nil {
		running := ""
		d := r.Comin.Deployment
		if d.Status == "done" {
			h.Deployed, h.DeployedMessage, running = d.Commit, d.Message, d.OutPath
		} else {
			for _, past := range r.History {
				if past.Status == "done" {
					h.Deployed, h.DeployedMessage, running = past.Commit, past.Message, past.OutPath
					break
				}
			}
		}
		// comin skips deploying a commit that builds the system already
		// running: the machine is at that commit as much as if it had.
		g := r.Comin.Generation
		if g.BuildStatus == "built" && g.Commit != "" && g.OutPath != "" && g.OutPath == running {
			h.Deployed, h.DeployedMessage = g.Commit, g.Message
		}
	}
	// A commit the builder made to go back stands for the commit it copies.
	if runs := hub.RunsCommit(h.Deployed, h.DeployedMessage); runs != h.Deployed {
		h.Deployed, h.DeployedMessage = runs, ""
	}
	if h.DeployedMessage == "" {
		h.DeployedMessage = v.Message(h.Deployed)
	}
	want := v.Want(h)

	if age := v.Now.Sub(h.Report.ReceivedAt); age > hub.Offline {
		h.State, h.Summary = Offline, "offline: last report "+v.Ago(h.Report.ReceivedAt)
		return
	}
	c := r.Comin
	switch {
	case r.CominError != "":
		h.State, h.Summary = Failed, "comin is not answering: "+firstLine(r.CominError)
	case c != nil && c.Deploying:
		h.State, h.Summary = Busy, fmt.Sprintf("%s to %s", verb(c.Deployment.Operation), Short(c.Deployment.Commit))
	case c != nil && c.Generation.EvalStatus == "evaluating":
		h.State, h.Summary = Busy, "evaluating "+Short(c.Generation.Commit)
	case c != nil && c.Generation.BuildStatus == "building":
		h.State, h.Summary = Busy, "building "+Short(c.Generation.Commit)
	case c != nil && c.Generation.BuildStatus == "downloading":
		h.State, h.Summary = Busy, "downloading "+Short(c.Generation.Commit)
	case c != nil && c.Deployment.Status == "failed" && c.Deployment.Commit == c.Generation.Commit:
		h.State, h.Summary = Failed, fmt.Sprintf("deploy of %s failed: %s", Short(c.Deployment.Commit), firstLine(c.Deployment.Error))
	case c != nil && c.Generation.EvalStatus == "failed":
		h.State, h.Summary = Failed, fmt.Sprintf("evaluation of %s failed: %s", Short(c.Generation.Commit), firstLine(c.Generation.EvalError))
	case c != nil && c.Generation.BuildStatus == "failed":
		h.State, h.Summary = Failed, fmt.Sprintf("build of %s failed: %s", Short(c.Generation.Commit), firstLine(c.Generation.BuildError))
	case len(r.FailedUnits) > 0:
		h.State, h.Summary = Failed, "failed units: "+strings.Join(r.FailedUnits, ", ")
	case h.Build != nil && h.Build.Result == "failed" && h.Build.Rev == want && h.Deployed != want:
		h.State, h.Summary = Failed, fmt.Sprintf("the server could not build %s; still on %s", Short(want), Short(h.Deployed))
	case want != "" && h.Deployed != "" && h.Deployed != want:
		h.State = Waiting
		switch {
		case h.Pin != nil:
			h.Summary = fmt.Sprintf("going to %s (%s by %s)", Short(want), h.Pin.Note, h.Pin.By)
		case h.Build != nil && h.Build.Rev == want && (h.Build.Result == "published" || h.Build.Result == "built"):
			h.Summary = fmt.Sprintf("built %s; deploying within a minute", Short(want))
		case h.Build != nil && h.Build.Result == "building":
			h.Summary = fmt.Sprintf("the server is building %s", Short(want))
		default:
			h.Summary = fmt.Sprintf("behind: runs %s, newest is %s", Short(h.Deployed), Short(want))
		}
	case r.NeedsReboot:
		h.State, h.Summary = Attention, "needs a reboot"
	case c != nil && c.FetchError != "":
		h.State, h.Summary = Attention, "cannot fetch the fleet repo: "+firstLine(c.FetchError)
	case h.Pin != nil:
		h.State, h.Summary = OK, fmt.Sprintf("%s at %s by %s", h.Pin.Note, Short(h.Pin.Rev), h.Pin.By)
		if strings.HasPrefix(h.Pin.Note, "rolled back") {
			h.Summary = fmt.Sprintf("rolled back to %s by %s", Short(h.Pin.Rev), h.Pin.By)
		}
	default:
		h.State, h.Summary = OK, "up to date"
		if h.Deployed != "" {
			h.Summary = "up to date at " + Short(h.Deployed)
		}
	}
}

// deriveBuildOnly refines a never-reported host with what the builder knows.
func (v *View) deriveBuildOnly(h *Host) {
	if want := v.Want(h); h.Build != nil && h.Build.Result == "failed" && h.Build.Rev == want {
		h.State, h.Summary = Failed, fmt.Sprintf("the server could not build %s (never reported)", Short(want))
	}
}

func verb(op string) string {
	if op == "boot" {
		return "preparing boot into"
	}
	return "switching"
}

// LatestReport is the host's latest report, or nil.
func (h *Host) LatestReport() *status.Report {
	if h.Report == nil {
		return nil
	}
	return h.Report.Report
}

// warn sets a host's health warnings, and turns an otherwise fine host to
// Attention with the first as its summary.
func (v *View) warn(h *Host) {
	if h.Report == nil || h.Joining != nil {
		return
	}
	s := v.Health
	r := h.Report.Report
	if h.State == Offline {
		limit := s.NotSeenServer
		if h.Workstation() {
			limit = s.NotSeenWorkstation
		}
		age := v.Now.Sub(h.Report.ReceivedAt)
		if age > time.Duration(limit)*time.Minute {
			h.Warnings = append(h.Warnings, "not seen for "+strings.TrimSuffix(v.Ago(h.Report.ReceivedAt), " ago"))
			h.Summary = h.Warnings[0]
		} else if h.Workstation() {
			h.Summary = "asleep or away: last seen " + v.Ago(h.Report.ReceivedAt)
		}
		return
	}
	if hl := r.Health; hl != nil {
		for _, d := range hl.Disks {
			if d.Percent() >= s.DiskPercent {
				h.Warnings = append(h.Warnings, fmt.Sprintf("disk %s %d%% full", d.Mount, d.Percent()))
			}
		}
		if hl.MemTotal > 0 && int(hl.MemUsed*100/hl.MemTotal) >= s.MemoryPercent {
			h.Warnings = append(h.Warnings, fmt.Sprintf("memory %d%% used", hl.MemUsed*100/hl.MemTotal))
		}
		if hl.Generations > s.Generations {
			h.Warnings = append(h.Warnings, fmt.Sprintf("%d system generations kept (A cleans up)", hl.Generations))
		}
	}
	if want := v.Want(h); want != "" && h.Deployed != "" && h.Deployed != want {
		if c := r.Comin; c != nil {
			last := c.Deployment.EndedAt
			if last.IsZero() {
				for _, d := range r.History {
					if d.Status == "done" {
						last = d.EndedAt
						break
					}
				}
			}
			if !last.IsZero() && v.Now.Sub(last) > time.Duration(s.BehindDays)*24*time.Hour {
				h.Warnings = append(h.Warnings, "behind for "+strings.TrimSuffix(v.Ago(last), " ago"))
			}
		}
	}
	if r.NeedsReboot {
		reason := "needs a reboot"
		if hl := r.Health; hl != nil && hl.Kernel != "" && hl.Booted != "" && hl.Kernel != hl.Booted {
			reason = fmt.Sprintf("needs a reboot: kernel %s → %s", hl.Booted, hl.Kernel)
		}
		if h.State == Attention && h.Summary == "needs a reboot" {
			h.Summary = reason
		}
		for _, a := range h.OpenActions() {
			if a.Kind == "reboot" {
				h.Summary = "rebooting, asked by " + a.By
			}
		}
	}
	if len(h.Warnings) > 0 && h.State == OK {
		h.State, h.Summary = Attention, h.Warnings[0]
	}
}
