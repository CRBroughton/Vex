package hub

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/status"
)

// Offline is how long a machine may go without reporting before the hub
// and the TUI call it offline. Reporters send at least every 30s.
const Offline = 90 * time.Second

func short(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 160 {
		s = s[:157] + "..."
	}
	return s
}

func describe(rev, msg string) string {
	if runs := RunsCommit(rev, msg); runs != rev {
		return short(runs) // the builder's copy of it: its message says nothing
	}
	if msg == "" {
		return short(rev)
	}
	return short(rev) + " (" + msg + ")"
}

// reportEvents says what changed between a machine's previous report
// (nil if none) and its new one.
func reportEvents(prev *Stored, cur *status.Report, now time.Time) []Event {
	var out []Event
	add := func(level, format string, args ...any) {
		out = append(out, Event{Time: now, Host: cur.Host, Level: level, Text: fmt.Sprintf(format, args...)})
	}
	if prev == nil {
		add("info", "reporting for the first time")
		prev = &Stored{Report: &status.Report{}}
	} else if now.Sub(prev.ReceivedAt) > Offline {
		add("info", "back online after %s", now.Sub(prev.ReceivedAt).Round(time.Second))
	}
	p, c := prev.Report, cur

	if cur.Uptime < p.Uptime {
		if hl := cur.Health; hl != nil && hl.Booted != "" {
			add("info", "rebooted (kernel %s)", hl.Booted)
		} else {
			add("info", "rebooted")
		}
	}
	if c.CominError != "" && p.CominError == "" {
		add("error", "comin is not answering: %s", firstLine(c.CominError))
	}
	if c.Comin != nil {
		pc := p.Comin
		if pc == nil {
			pc = &status.Comin{}
		}
		pg, g := pc.Generation, c.Comin.Generation
		sameGen := pg.Commit == g.Commit
		if g.Commit != "" && (!sameGen || pg.EvalStatus != g.EvalStatus) {
			switch g.EvalStatus {
			case "evaluating":
				add("info", "evaluating %s", describe(g.Commit, g.Message))
			case "failed":
				add("error", "evaluation of %s failed: %s", short(g.Commit), firstLine(g.EvalError))
			}
		}
		if g.Commit != "" && (!sameGen || pg.BuildStatus != g.BuildStatus) {
			switch g.BuildStatus {
			case "building":
				// With waitForBuild the system comes from the cache; a machine
				// building more than a few small files means the cache missed.
				add("info", "building %s", short(g.Commit))
			case "downloading":
				add("info", "downloading %s from the server", describe(g.Commit, g.Message))
			case "failed":
				add("error", "build of %s failed: %s", short(g.Commit), firstLine(g.BuildError))
			}
		}
		pd, d := pc.Deployment, c.Comin.Deployment
		sameDeploy := pd.Commit == d.Commit && pd.StartedAt.Equal(d.StartedAt)
		if d.Commit != "" && (!sameDeploy || pd.Status != d.Status) {
			switch d.Status {
			case "running":
				add("info", "%s to %s", verb(d.Operation, "switching", "preparing boot into"), describe(d.Commit, d.Message))
			case "done":
				add("ok", "%s %s", verb(d.Operation, "deployed", "will boot into"), describe(d.Commit, d.Message))
			case "failed":
				add("error", "deploy of %s failed: %s", short(d.Commit), firstLine(d.Error))
			}
		}
		if c.Comin.FetchError != "" && pc.FetchError != c.Comin.FetchError {
			add("warn", "cannot fetch the fleet repo: %s", firstLine(c.Comin.FetchError))
		}
	}

	if !slices.Equal(p.FailedUnits, c.FailedUnits) {
		if len(c.FailedUnits) > 0 {
			add("error", "failed units: %s", strings.Join(c.FailedUnits, ", "))
		} else if len(p.FailedUnits) > 0 {
			add("ok", "no failed units")
		}
	}
	if c.NeedsReboot && !p.NeedsReboot {
		add("warn", "needs a reboot for the new kernel or boot settings")
	}
	return out
}

func verb(op, now, boot string) string {
	if op == "boot" {
		return boot
	}
	return now
}

// builderEvents says what changed in the builder's status.json.
func builderEvents(prev, cur *Builder, now time.Time) []Event {
	if cur == nil {
		return nil
	}
	var out []Event
	add := func(level, format string, args ...any) {
		out = append(out, Event{Time: now, Host: "builder", Level: level, Text: fmt.Sprintf(format, args...)})
	}
	if prev == nil {
		prev = &Builder{}
	}
	if cur.Run.Rev != "" && cur.Run.Running && (!prev.Run.Running || prev.Run.Rev != cur.Run.Rev) {
		add("info", "building the fleet at %s", short(cur.Run.Rev))
	}
	if cur.Run.Error != "" && cur.Run.Error != prev.Run.Error {
		add("error", "%s at %s", cur.Run.Error, short(cur.Run.Rev))
	}
	hosts := make([]string, 0, len(cur.Hosts))
	for h := range cur.Hosts {
		hosts = append(hosts, h)
	}
	slices.Sort(hosts)
	for _, h := range hosts {
		c, p := cur.Hosts[h], prev.Hosts[h]
		if c.Result == p.Result && c.Rev == p.Rev {
			continue
		}
		switch c.Result {
		case "published":
			add("ok", "built %s at %s; it can deploy", h, short(c.Rev))
		case "built":
			if p.Rev != c.Rev || p.Result != "building" {
				add("ok", "built %s at %s", h, short(c.Rev))
			}
		case "failed":
			msg := ""
			if n := len(c.Log); n > 0 {
				msg = ": " + firstLine(c.Log[n-1])
			}
			add("error", "build of %s failed at %s%s", h, short(c.Rev), msg)
		case "unpublished":
			add("error", "built %s at %s but could not publish built/%s", h, short(c.Rev), h)
		}
	}
	return out
}
