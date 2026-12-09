package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Remote actions: the hub queues an action for a machine; the agent picks
// it up in the reply to its next report, checks the hub signed it, runs
// it and reports the result. Only these kinds exist, each with checked
// arguments: nothing the hub sends is run as a command line.

// Action is one thing to do on a machine.
type Action struct {
	ID   int64  `json:"id"`   // per machine, increasing
	Kind string `json:"kind"` // reboot, restart, gc, deploy
	Unit string `json:"unit,omitempty"`
	Keep int    `json:"keep,omitempty"` // gc: system generations to keep
	By   string `json:"by"`
}

// ActionKinds are the actions there are.
var ActionKinds = []string{"reboot", "restart", "gc", "deploy"}

var unitName = regexp.MustCompile(`^[A-Za-z0-9@._:\\-]+\.service$`)

// Check reports what is wrong with an action.
func (a Action) Check() error {
	switch a.Kind {
	case "reboot", "deploy":
	case "restart":
		if !unitName.MatchString(a.Unit) || strings.HasPrefix(a.Unit, "-") {
			return fmt.Errorf("not a service: %q", a.Unit)
		}
	case "gc":
		if a.Keep < 1 || a.Keep > 100 {
			return fmt.Errorf("keep 1 to 100 generations (not %d)", a.Keep)
		}
	default:
		return fmt.Errorf("no action %q", a.Kind)
	}
	return nil
}

// Describe says the action in words: "restart syncthing.service".
func (a Action) Describe() string {
	switch a.Kind {
	case "restart":
		return "restart " + a.Unit
	case "gc":
		return fmt.Sprintf("clean up the Nix store (keep %d generations)", a.Keep)
	case "deploy":
		return "deploy now"
	}
	return a.Kind
}

// ActionReply is the hub's answer to a report: what the machine should do.
type ActionReply struct {
	Host    string    `json:"host"`
	Time    time.Time `json:"time"`
	Actions []Action  `json:"actions"`
	// Deploy is the system the machine should run, to an agent that
	// deploys itself (Report.Deployer "vex"); nil: none built yet.
	Deploy *Target `json:"deploy,omitempty"`
}

// ActionResult is what came of an action.
type ActionResult struct {
	Host   string    `json:"host"`
	Time   time.Time `json:"time"`
	ID     int64     `json:"id"`
	OK     bool      `json:"ok"`
	Output string    `json:"output"`
}

// MaxActionAge is how old a signed reply may be: older is a replay.
const MaxActionAge = 10 * time.Minute

// Runner runs a command; tests replace it.
type Runner func(name string, args ...string) ([]byte, error)

var freed = regexp.MustCompile(`(\d+) store paths deleted, ([0-9.]+ \w+) freed`)

// Execute runs one action. then, if not nil, runs after the result is
// sent (a reboot).
func Execute(a Action, run Runner) (output string, then func(), err error) {
	if err := a.Check(); err != nil {
		return "", nil, err
	}
	switch a.Kind {
	case "reboot":
		return "rebooting", func() { _, _ = run("systemctl", "reboot") }, nil
	case "restart":
		if _, err := run("systemctl", "restart", a.Unit); err != nil {
			return "", nil, err
		}
		return "restarted " + a.Unit, nil, nil
	case "deploy":
		if _, err := run("systemctl", "restart", "comin.service"); err != nil {
			return "", nil, err
		}
		return "comin restarted: it fetches the fleet repo now", nil, nil
	case "gc":
		// Each system profile keeps its newest Keep generations: comin's
		// (system-profiles/comin) as much as the installed one. The boot
		// menu is left alone, as nix.gc leaves it: rewriting it from a
		// profile could make an old system the default.
		for _, p := range SystemProfiles() {
			if _, err := run("nix-env", "-p", p, "--delete-generations", "+"+strconv.Itoa(a.Keep)); err != nil {
				return "", nil, err
			}
		}
		out, err := run("nix-collect-garbage")
		if err != nil {
			return "", nil, err
		}
		msg := fmt.Sprintf("kept %d generations", a.Keep)
		if m := freed.FindSubmatch(out); m != nil {
			msg += fmt.Sprintf("; %s store paths deleted, %s freed", m[1], m[2])
		}
		return msg, nil, nil
	}
	return "", nil, errors.New("unreachable")
}

// actions runs what the hub asks, one at a time, in the background.
type actions struct {
	mu      sync.Mutex
	busy    bool
	results map[int64]ActionResult // done since this agent started
}

// handleReply checks and runs a signed reply from the hub.
func (r *Reporter) handleReply(body []byte, sig string) error {
	if len(r.HubKeys) == 0 {
		return nil
	}
	ok := false
	for _, k := range r.HubKeys {
		if VerifyActions(k, body, sig) == nil {
			ok = true
			break
		}
	}
	if !ok {
		return errors.New("the hub's actions are not signed with its key (vex.agent.hubKeys): ignored")
	}
	var reply ActionReply
	if err := json.Unmarshal(body, &reply); err != nil {
		return err
	}
	if reply.Host != r.Host {
		return fmt.Errorf("actions for %s, not this machine: ignored", reply.Host)
	}
	if d := time.Since(reply.Time); d > MaxActionAge || d < -MaxActionAge {
		return errors.New("the hub's actions are too old (a replay, or clock skew): ignored")
	}
	if reply.Deploy != nil && r.Deployer != nil {
		if err := r.Deployer.Want(*reply.Deploy); err != nil {
			r.logf("deploying %s: %v", short(reply.Deploy.Commit), err)
		}
	}
	r.acts.mu.Lock()
	defer r.acts.mu.Unlock()
	if r.acts.busy || len(reply.Actions) == 0 {
		return nil
	}
	r.acts.busy = true
	go r.runActions(reply.Actions)
	return nil
}

func (r *Reporter) runActions(list []Action) {
	defer func() {
		r.acts.mu.Lock()
		r.acts.busy = false
		r.acts.mu.Unlock()
	}()
	last := r.lastAction()
	for _, a := range list {
		if a.ID <= last {
			// Done before (the result may not have reached the hub, e.g. a
			// reboot): say so again.
			r.acts.mu.Lock()
			res, ok := r.acts.results[a.ID]
			r.acts.mu.Unlock()
			if !ok {
				res = ActionResult{ID: a.ID, OK: true, Output: "done before this agent restarted"}
			}
			_ = r.sendResult(res)
			continue
		}
		// Recorded first: an action that reboots, or crashes the agent,
		// never runs twice.
		r.setLastAction(a.ID)
		exec := r.Exec
		if exec == nil {
			exec = func(a Action) (string, func(), error) {
				if a.Kind == "deploy" && r.Deployer != nil {
					return "deploying the newest build", nil, r.Deployer.Force()
				}
				return Execute(a, run)
			}
		}
		r.logf("action %d from %s: %s", a.ID, a.By, a.Describe())
		out, then, err := exec(a)
		res := ActionResult{ID: a.ID, OK: err == nil, Output: out}
		if err != nil {
			res.Output = err.Error()
		}
		r.acts.mu.Lock()
		if r.acts.results == nil {
			r.acts.results = map[int64]ActionResult{}
		}
		r.acts.results[a.ID] = res
		r.acts.mu.Unlock()
		if err := r.sendResult(res); err != nil {
			r.logf("action %d: sending the result: %v", a.ID, err)
		}
		if then != nil {
			then()
		}
		last = a.ID
	}
}

func (r *Reporter) lastAction() int64 {
	if r.StateFile == "" {
		return 0
	}
	b, _ := os.ReadFile(r.StateFile)
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (r *Reporter) setLastAction(id int64) {
	if r.StateFile == "" {
		return
	}
	tmp := r.StateFile + ".tmp"
	if os.WriteFile(tmp, []byte(strconv.FormatInt(id, 10)+"\n"), 0o600) == nil {
		_ = os.Rename(tmp, r.StateFile)
	}
}

func (r *Reporter) sendResult(res ActionResult) error {
	res.Host, res.Time = r.Host, time.Now().UTC()
	body, err := json.Marshal(res)
	if err != nil {
		return err
	}
	sig, err := r.Signer.Sign(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(r.URL, "/")+"/v1/action-result", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Vex-Signature", sig)
	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("hub said %s", resp.Status)
	}
	return nil
}
