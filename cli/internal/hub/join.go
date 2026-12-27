package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// The dashboard adds a machine by asking the hub to run vex join on the
// server itself. The server reaches the new machine as root with its own
// install key, which the person lets in first; the join keeps going when
// the dashboard closes, writing its steps to joins/<name>.json and its
// output to joins/<name>.log.

// ProbeRequest asks the hub to look at a machine before joining it.
type ProbeRequest struct {
	Target string `json:"target"`
}

// ProbeResponse is what the machine is, or why the server cannot look.
type ProbeResponse struct {
	Probe onboard.Probe `json:"probe"`
	// NoAccess: the machine refused the install key; let it in first.
	NoAccess  bool   `json:"noAccess,omitempty"`
	Error     string `json:"error,omitempty"`
	UserError bool   `json:"userError,omitempty"`
}

// JoinRequest asks the hub to install a machine and add it to the fleet.
type JoinRequest struct {
	Target  string `json:"target"`
	Name    string `json:"name"`
	User    string `json:"user"` // a fleet user, or "none"
	Kind    string `json:"kind"`
	Disk    string `json:"disk"`
	Replace bool   `json:"replace,omitempty"`
	// Board: a machine that starts from an SD card (raspberry-pi-4): no
	// target or disk; the server builds its image instead.
	Board  string `json:"board,omitempty"`
	Person string `json:"person"` // fleet.json name: the join acts as them
	Author string `json:"author"`
}

// JoinStep is one step of a join, as vex join shows it.
type JoinStep struct {
	Title string    `json:"title"`
	State string    `json:"state"` // pending, active, done, skipped, failed
	Note  string    `json:"note,omitempty"`
	Start time.Time `json:"start,omitzero"`
	End   time.Time `json:"end,omitzero"`
}

// JoinState is a join's steps, written by vex join --state-file.
type JoinState struct {
	Steps    []JoinStep `json:"steps"`
	Finished bool       `json:"finished,omitempty"`
	Error    string     `json:"error,omitempty"`
}

var (
	joinTarget = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]*$`)
	joinDisk   = regexp.MustCompile(`^/dev/[A-Za-z0-9/_.-]+$`)
	joinWord   = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
)

// InstallKey is the private key the server installs machines with.
func (s Store) InstallKey() string { return filepath.Join(s.Dir, "install-key") }

// InstallKeyPub is the line a machine adds to root's authorized_keys.
func (s Store) InstallKeyPub() (string, error) {
	b, err := os.ReadFile(s.InstallKey() + ".pub")
	return strings.TrimSpace(string(b)), err
}

func (s Store) joinFile(name, ext string) string {
	return filepath.Join(s.Dir, "joins", name+ext)
}

// ImageFile is where a board's SD card image waits to be fetched.
func (s Store) ImageFile(name string) string {
	return filepath.Join(s.Dir, "images", name+".img.zst")
}

// JoinLog is where a join's output goes.
func (s Store) JoinLog(name string) string { return s.joinFile(name, ".log") }

// JoinStateFile is where a join's steps go.
func (s Store) JoinStateFile(name string) string { return s.joinFile(name, ".json") }

// Join reads a join's steps, and the last n lines of its output.
func (s Store) Join(name string, n int) (JoinState, []string, error) {
	var st JoinState
	b, err := os.ReadFile(s.JoinStateFile(name))
	if err != nil {
		return st, nil, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, nil, err
	}
	out, _ := os.ReadFile(s.JoinLog(name))
	var lines []string
	for _, l := range strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return st, lines[max(0, len(lines)-n):], nil
}

// WriteJoinState saves a join's steps, atomically.
func WriteJoinState(path string, st JoinState) error {
	b, _ := json.Marshal(st)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (h *Hub) command(name string, args ...string) *exec.Cmd {
	if h.Command != nil {
		return h.Command(name, args...)
	}
	return exec.Command(name, args...)
}

// EnsureInstallKey makes the server's install key, once.
func (h *Hub) EnsureInstallKey() error {
	if _, err := os.Stat(h.Store.InstallKey()); err == nil {
		return nil
	}
	if err := os.MkdirAll(h.Store.Dir, 0o750); err != nil {
		return err
	}
	if home := os.Getenv("HOME"); home != "" {
		_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700) // known_hosts of machines being installed
	}
	out, err := h.command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "vex-install@"+h.hostName(), "-f", h.Store.InstallKey()).CombinedOutput()
	if err != nil {
		return fmt.Errorf("making the install key: %v %s", err, out)
	}
	return nil
}

// sshArgs reach a machine being installed as root, with the install key.
// The machine is new: its host key is trusted the first time it is seen
// (StrictHostKeyChecking=accept-new) and pinned for the rest of the join.
func (h *Hub) sshArgs(target string) []string {
	return []string{"-i", h.Store.InstallKey(), "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=15", "root@" + target}
}

func cleanTarget(t string) (string, error) {
	t = strings.TrimPrefix(strings.TrimSpace(t), "root@")
	t = strings.Trim(t, "[]")
	if !joinTarget.MatchString(t) || len(t) > 253 {
		return "", fleet.UserError{Err: fmt.Errorf("%q is not a host name or address", t)}
	}
	return t, nil
}

// ProbeMachine looks at a machine as root over SSH, for the dashboard to
// ask what to install where.
func (h *Hub) ProbeMachine(req ProbeRequest) (ProbeResponse, error) {
	target, err := cleanTarget(req.Target)
	if err != nil {
		return ProbeResponse{}, err
	}
	if err := h.EnsureInstallKey(); err != nil {
		return ProbeResponse{}, err
	}
	// A machine wiped and reinstalled at the same address has a new host
	// key: someone onboarding it means the one it has now.
	_ = h.command("ssh-keygen", "-R", target).Run()
	cmd := h.command("ssh", append(h.sshArgs(target), "bash", "-s")...)
	cmd.Stdin = strings.NewReader(onboard.ProbeScript)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "Permission denied") {
			return ProbeResponse{NoAccess: true, Error: "the machine does not let the server in yet", UserError: true}, nil
		}
		if msg == "" {
			msg = err.Error()
		}
		return ProbeResponse{Error: "cannot reach root@" + target + ": " + lastLine(msg), UserError: true}, nil
	}
	p, err := onboard.ParseProbe(string(out))
	if err != nil {
		return ProbeResponse{Error: err.Error(), UserError: true}, nil
	}
	return ProbeResponse{Probe: p}, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// StartJoin runs vex join on the server for a machine. It returns once the
// join has started; the dashboard follows it through Store.Join.
func (h *Hub) StartJoin(req JoinRequest) error {
	if h.Exe == "" {
		return errors.New("this hub does not install machines (vex hub --vex)")
	}
	var target string
	if req.Board != "" {
		if _, err := onboard.BoardProbe(req.Board); err != nil {
			return fleet.UserError{Err: err}
		}
	} else {
		t, err := cleanTarget(req.Target)
		if err != nil {
			return err
		}
		if !joinDisk.MatchString(req.Disk) {
			return fleet.UserError{Err: fmt.Errorf("%q is not a disk", req.Disk)}
		}
		target = t
	}
	if err := onboard.CheckName(req.Name); err != nil {
		return fleet.UserError{Err: err}
	}
	for what, v := range map[string]string{"kind": req.Kind, "user": req.User, "person": req.Person} {
		if !joinWord.MatchString(v) {
			return fleet.UserError{Err: fmt.Errorf("%s %q is not a name", what, v)}
		}
	}
	h.joinMu.Lock()
	defer h.joinMu.Unlock()
	if h.joins == nil {
		h.joins = map[string]bool{}
	}
	if h.joins[req.Name] {
		return fleet.UserError{Err: fmt.Errorf("%s is joining already", req.Name)}
	}
	if err := os.MkdirAll(filepath.Join(h.Store.Dir, "joins"), 0o750); err != nil {
		return err
	}
	state := h.Store.JoinStateFile(req.Name)
	if err := WriteJoinState(state, JoinState{}); err != nil {
		return err
	}
	logf, err := os.OpenFile(h.Store.JoinLog(req.Name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	args := []string{"join",
		"--local=" + req.Person, "--state-file=" + state, "--identity=" + h.Store.InstallKey(),
		"--repo-dir=" + h.Store.RepoDir(), "--server-name=" + h.hostName(),
		"--name=" + req.Name, "--user=" + req.User, "--kind=" + req.Kind}
	if req.Board != "" {
		args = append(args, "--board="+req.Board, "--image-dir="+filepath.Dir(h.Store.ImageFile(req.Name)))
	} else {
		args = append(args, "root@"+target, "--disk="+req.Disk, "--wipe="+req.Name)
	}
	if req.Replace {
		args = append(args, "--replace")
	}
	cmd := h.command(h.Exe, args...)
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		logf.Close()
		return err
	}
	h.joins[req.Name] = true
	if req.Board != "" {
		h.Log.Printf("%s started joining %s (%s: an SD card image)", req.Author, req.Name, req.Board)
	} else {
		h.Log.Printf("%s started joining %s (root@%s, %s)", req.Author, req.Name, target, req.Disk)
	}
	go func() {
		err := cmd.Wait()
		logf.Close()
		h.joinMu.Lock()
		delete(h.joins, req.Name)
		h.joinMu.Unlock()
		if err != nil {
			// vex join writes its own end; this is for one that died first.
			if st, _, rerr := h.Store.Join(req.Name, 0); rerr == nil && !st.Finished {
				st.Finished, st.Error = true, "vex join stopped: "+err.Error()
				_ = WriteJoinState(state, st)
			}
		}
	}()
	return nil
}

func (h *Hub) joinHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var ue fleet.UserError
		switch r.URL.Path {
		case "/v1/machine/probe":
			var req ProbeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, ProbeResponse{Error: err.Error(), UserError: true})
				return
			}
			resp, err := h.ProbeMachine(req)
			switch {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, ProbeResponse{Error: err.Error(), UserError: true})
			case err != nil:
				writeJSON(w, http.StatusInternalServerError, ProbeResponse{Error: err.Error()})
			default:
				writeJSON(w, http.StatusOK, resp)
			}
		case "/v1/machine/join":
			var req JoinRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
				return
			}
			switch err := h.StartJoin(req); {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
			case err != nil:
				h.Log.Printf("joining %s failed to start: %v", req.Name, err)
				writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
			default:
				writeJSON(w, http.StatusOK, EditResponse{})
			}
		default:
			http.NotFound(w, r)
		}
	})
}

// SendProbe asks the hub to look at a machine.
func SendProbe(socket string, req ProbeRequest) (ProbeResponse, error) {
	var out ProbeResponse
	return out, post(socket, "/v1/machine/probe", req, &out)
}

// SendJoin asks the hub to join a machine.
func SendJoin(socket string, req JoinRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/machine/join", req, &out)
}

func plainKey(req MachineRequest, key []byte) []byte {
	if req.PlainKey {
		return key
	}
	return nil
}
