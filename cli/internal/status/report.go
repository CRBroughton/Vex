// Package status is what fleet machines tell the hub about themselves: a
// Report, collected from the deployer (vex's own, or comin), systemd and
// the journal, signed with the machine's SSH host key.
package status

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Report is one machine's state at one moment.
type Report struct {
	Host        string    `json:"host"`
	Time        time.Time `json:"time"`
	Uptime      int64     `json:"uptime"` // seconds
	System      string    `json:"system"` // /run/current-system
	NeedsReboot bool      `json:"needsReboot"`
	FailedUnits []string  `json:"failedUnits"`
	// Deployer is what deploys this machine: "vex" (the agent itself,
	// told what to run by the hub) or "" (comin).
	Deployer string `json:"deployer,omitempty"`
	// Comin is the deployer's view, comin's or vex's in comin's shape;
	// nil: comin is not running.
	Comin      *Comin       `json:"comin"`
	CominError string       `json:"cominError,omitempty"`
	History    []Deployment `json:"history"` // newest first
	Log        []string     `json:"log"`     // the deployer's recent journal, oldest first
	Health     *Health      `json:"health,omitempty"`
	Units      []Unit       `json:"units,omitempty"` // loaded services
	// ActionsVerified: the agent checks actions from the hub against its
	// key (vex.agent.hubKeys), so it may be sent some.
	ActionsVerified bool `json:"actionsVerified,omitempty"`
}

// Comin is the agent's view: what it follows, fetched, built and deployed.
type Comin struct {
	Branch     string     `json:"branch"`
	Suspended  bool       `json:"suspended"`
	FetchedAt  time.Time  `json:"fetchedAt"`
	FetchError string     `json:"fetchError,omitempty"`
	Fetched    string     `json:"fetched"` // newest commit seen on Branch
	Generation Generation `json:"generation"`
	Deploying  bool       `json:"deploying"`
	Deployment Deployment `json:"deployment"`
}

// Generation is comin's evaluation and build of one commit.
type Generation struct {
	Commit      string    `json:"commit"`
	Message     string    `json:"message"`
	EvalStatus  string    `json:"evalStatus"` // init, evaluating, evaluated, failed
	EvalError   string    `json:"evalError,omitempty"`
	BuildStatus string    `json:"buildStatus"` // init, building, built, failed; vex: downloading, built
	BuildError  string    `json:"buildError,omitempty"`
	StartedAt   time.Time `json:"startedAt"`
	EndedAt     time.Time `json:"endedAt"`
	OutPath     string    `json:"outPath"`
}

// Deployment is one switch (or boot) to a generation.
type Deployment struct {
	Commit    string    `json:"commit"`
	Message   string    `json:"message"`
	Status    string    `json:"status"` // init, running, done, failed
	Operation string    `json:"operation"`
	Error     string    `json:"error,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt"`
	OutPath   string    `json:"outPath"`
}

// Busy reports a machine in the middle of something, so it reports often.
func (r *Report) Busy() bool {
	c := r.Comin
	return c != nil && (c.Deploying || c.Generation.EvalStatus == "evaluating" ||
		c.Generation.BuildStatus == "building" || c.Generation.BuildStatus == "downloading")
}

// The parts of `comin status --json` vex reads (comin 0.14).
type cominJSON struct {
	NeedToReboot bool `json:"need_to_reboot"`
	IsSuspended  bool `json:"is_suspended"`
	Builder      struct {
		IsEvaluating bool          `json:"is_evaluating"`
		IsBuilding   bool          `json:"is_building"`
		Generation   *cominGenJSON `json:"generation"`
	} `json:"builder"`
	Deployer struct {
		IsDeploying bool             `json:"is_deploying"`
		Deployment  *cominDeployJSON `json:"deployment"`
	} `json:"deployer"`
	Fetcher struct {
		Git struct {
			MainBranch string `json:"main_branch_name"`
			MainCommit string `json:"main_commit_id"`
			Remotes    []struct {
				FetchError string    `json:"fetch_error_msg"`
				FetchedAt  time.Time `json:"fetched_at"`
			} `json:"remotes"`
		} `json:"git_repository_status"`
	} `json:"fetcher"`
	Store struct {
		Deployments []cominDeployJSON `json:"deployments"`
	} `json:"store"`
}

type cominGenJSON struct {
	Source struct {
		Git struct {
			Commit  string `json:"selected_commit_id"`
			Message string `json:"selected_commit_msg"`
		} `json:"git"`
	} `json:"source"`
	EvalStatus  string    `json:"eval_status"`
	EvalErr     string    `json:"eval_err"`
	EvalStart   time.Time `json:"eval_started_at"`
	BuildStatus string    `json:"build_status"`
	BuildErr    string    `json:"build_err"`
	BuildEnd    time.Time `json:"build_ended_at"`
	OutPath     string    `json:"out_path"`
}

type cominDeployJSON struct {
	Generation cominGenJSON `json:"generation"`
	Status     string       `json:"status"`
	Operation  string       `json:"operation"`
	Error      string       `json:"error_msg"`
	StartedAt  time.Time    `json:"started_at"`
	EndedAt    time.Time    `json:"ended_at"`
}

func (d cominDeployJSON) toDeployment() Deployment {
	return Deployment{
		Commit:    d.Generation.Source.Git.Commit,
		Message:   firstLine(d.Generation.Source.Git.Message),
		Status:    d.Status,
		Operation: d.Operation,
		Error:     d.Error,
		StartedAt: d.StartedAt,
		EndedAt:   d.EndedAt,
		OutPath:   d.Generation.OutPath,
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// ParseComin turns `comin status --json` into the report's comin fields
// and deployment history (newest first, at most 10).
func ParseComin(data []byte) (*Comin, []Deployment, bool, error) {
	var j cominJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, nil, false, fmt.Errorf("comin status: %w", err)
	}
	c := &Comin{
		Branch:    j.Fetcher.Git.MainBranch,
		Suspended: j.IsSuspended,
		Fetched:   j.Fetcher.Git.MainCommit,
		Deploying: j.Deployer.IsDeploying,
	}
	for _, r := range j.Fetcher.Git.Remotes {
		c.FetchedAt, c.FetchError = r.FetchedAt, r.FetchError
	}
	if g := j.Builder.Generation; g != nil {
		c.Generation = Generation{
			Commit:      g.Source.Git.Commit,
			Message:     firstLine(g.Source.Git.Message),
			EvalStatus:  g.EvalStatus,
			EvalError:   g.EvalErr,
			BuildStatus: g.BuildStatus,
			BuildError:  g.BuildErr,
			StartedAt:   g.EvalStart,
			EndedAt:     g.BuildEnd,
			OutPath:     g.OutPath,
		}
		if j.Builder.IsEvaluating {
			c.Generation.EvalStatus = "evaluating"
		}
		if j.Builder.IsBuilding {
			c.Generation.BuildStatus = "building"
		}
	}
	if d := j.Deployer.Deployment; d != nil {
		c.Deployment = d.toDeployment()
	}
	// Newest first, by start time: comin's own order is not documented.
	history := make([]Deployment, 0, len(j.Store.Deployments))
	for _, d := range j.Store.Deployments {
		history = append(history, d.toDeployment())
	}
	sort.SliceStable(history, func(a, b int) bool { return history[a].StartedAt.After(history[b].StartedAt) })
	if len(history) > 10 {
		history = history[:10]
	}
	return c, history, j.NeedToReboot, nil
}

// Collect gathers this machine's report. Failures to read one source are
// recorded in the report rather than failing it: a machine whose comin is
// down is exactly the one the admin needs to see.
func Collect(host string) *Report { return CollectWith(host, nil) }

// CollectWith gathers the report of a machine deployed by d; nil: by comin.
func CollectWith(host string, d *Deployer) *Report {
	r := &Report{Host: host, Time: time.Now().UTC(), FailedUnits: []string{}, History: []Deployment{}, Log: []string{}}
	if data, err := os.ReadFile("/proc/uptime"); err == nil {
		if f, err := strconv.ParseFloat(strings.Fields(string(data))[0], 64); err == nil {
			r.Uptime = int64(f)
		}
	}
	r.System, _ = os.Readlink("/run/current-system")

	if d != nil {
		r.Deployer = "vex"
		r.Comin, r.History = d.View()
	} else if out, err := run("comin", "status", "--json"); err != nil {
		r.CominError = err.Error()
	} else if c, history, reboot, err := ParseComin(out); err != nil {
		r.CominError = err.Error()
	} else {
		r.Comin, r.History, r.NeedsReboot = c, history, reboot
	}

	if out, err := run("systemctl", "list-units", "--state=failed", "--plain", "--no-legend", "--no-pager"); err == nil {
		r.FailedUnits = ParseFailedUnits(out)
	}
	if out, err := run("systemctl", "list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager"); err == nil {
		r.Units = ParseUnits(out)
	}
	r.Health = CollectHealth()
	r.NeedsReboot = r.NeedsReboot || NeedsReboot()
	if d != nil {
		if out, err := run("journalctl", "-u", DeployUnit, "-n", "60", "-o", "short-iso", "--no-pager"); err == nil {
			r.Log = ParseDeployLog(out)
		}
	} else if out, err := run("journalctl", "-u", "comin", "-n", "60", "-o", "cat", "--no-pager"); err == nil {
		r.Log = ParseCominLog(out)
	}
	return r
}

func run(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s: %s", name, msg)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// ParseFailedUnits reads `systemctl list-units --state=failed --plain --no-legend`.
func ParseFailedUnits(out []byte) []string {
	units := []string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) > 0 {
			units = append(units, f[0])
		}
	}
	return units
}

var logrusLine = regexp.MustCompile(`^time="([^"]+)" level=(\w+) msg="((?:[^"\\]|\\.)*)"`)

// ParseCominLog shortens comin's logrus lines to "15:04:05 msg", keeping
// errors and warnings marked, and drops nix store chatter.
func ParseCominLog(out []byte) []string {
	lines := []string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		m := logrusLine.FindStringSubmatch(line)
		if m == nil {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
			continue
		}
		msg, err := strconv.Unquote(`"` + m[3] + `"`)
		if err != nil {
			msg = m[3]
		}
		if strings.HasPrefix(msg, "store: ") {
			continue
		}
		stamp := m[1]
		if t, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
			stamp = t.UTC().Format("15:04:05")
		}
		if m[2] != "info" && m[2] != "debug" {
			msg = strings.ToUpper(m[2]) + " " + msg
		}
		lines = append(lines, stamp+" "+msg)
	}
	return lines
}
