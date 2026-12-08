package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// Machines join the fleet through the hub (`vex join` on an admin's
// computer, via `ssh vex@server machine new`): it writes the machine's
// files, makes its host key, re-encrypts the secrets it needs with the
// server's own host key, and pushes. The host key goes back encrypted to
// the admins; only `vex join`, with the admin's own key, opens it.

// MachineRequest asks for a new machine.
type MachineRequest struct {
	Name    string          `json:"name"`
	Users   []string        `json:"users,omitempty"`
	NewUser *NewUser        `json:"newUser,omitempty"`
	Modules json.RawMessage `json:"modules,omitempty"` // more modules (a preset), a JSON object
	Disk    string          `json:"disk"`
	Probe   onboard.Probe   `json:"probe"`
	Author  string          `json:"author"`
}

// NewUser is someone new the machine is for: they get users/<name>/vex.json
// and a fleet.json entry for their machine.
type NewUser struct {
	Name string   `json:"name"`
	Keys []string `json:"keys"`
}

// MachineResponse is the new machine's commit and host key, or why not.
type MachineResponse struct {
	Rev        string `json:"rev,omitempty"`
	HostKeyPub string `json:"hostKeyPub,omitempty"`
	HostKey    []byte `json:"hostKey,omitempty"` // secrets/hosts/<name>.age: for admins
	Tailscale  string `json:"tailscale,omitempty"`
	Repo       string `json:"repo,omitempty"`
	// The server's store over SSH, for the install (vex.server.cache.sshKeys):
	// its name, host key, and addresses a machine off the tailnet can reach.
	Server      string   `json:"server,omitempty"`
	ServerKey   string   `json:"serverKey,omitempty"`
	ServerAddrs []string `json:"serverAddrs,omitempty"`
	// CacheNow: the server trusts the new host key as soon as it is
	// committed (vex keys nix-ssh), so the install need not wait for the
	// server to redeploy.
	CacheNow  bool   `json:"cacheNow,omitempty"`
	Error     string `json:"error,omitempty"`
	UserError bool   `json:"userError,omitempty"`
}

// HardwareRequest is a machine's hardware.nix, written by the install.
type HardwareRequest struct {
	Name    string `json:"name"`
	Content string `json:"content"`
	Author  string `json:"author"`
}

var personName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// AddMachine adds a machine to the fleet repo and pushes it.
func (h *Hub) AddMachine(cat *catalog.Catalog, req MachineRequest) (MachineResponse, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return MachineResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return MachineResponse{}, err
	}
	resp, written, err := h.addMachine(cat, req)
	if err != nil {
		h.discard(written)
		return MachineResponse{}, err
	}
	rev, err := h.Repo.Commit(fmt.Sprintf("✨ feat: add machine %s", req.Name), req.Author, written...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(written)
		return MachineResponse{}, err
	}
	resp.Rev = rev
	resp.Server, resp.ServerKey, resp.ServerAddrs = h.self()
	resp.CacheNow = resp.ServerKey != ""
	name, _, _ := strings.Cut(req.Author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Name, Level: "info",
		Text: fmt.Sprintf("%s: added machine %s (%.7s)", name, req.Name, rev)}})
	return resp, nil
}

// discard undoes a failed AddMachine: new files go, the clone resets.
func (h *Hub) discard(paths []string) {
	for _, p := range paths {
		_ = os.RemoveAll(filepath.Join(h.Repo.Dir, p))
	}
	_ = h.Repo.Sync()
}

func (h *Hub) addMachine(cat *catalog.Catalog, req MachineRequest) (MachineResponse, []string, error) {
	var written []string
	dir := h.Repo.Dir
	fail := func(format string, args ...any) (MachineResponse, []string, error) {
		return MachineResponse{}, written, fleet.UserError{Err: fmt.Errorf(format, args...)}
	}
	if err := onboard.CheckName(req.Name); err != nil {
		return fail("%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hosts", req.Name)); err == nil {
		return fail("hosts/%s already exists", req.Name)
	}
	f, err := fleet.Load(dir)
	if err != nil {
		return MachineResponse{}, nil, err
	}
	users := req.Users
	if nu := req.NewUser; nu != nil {
		if !personName.MatchString(nu.Name) {
			return fail("%q: a user name is lowercase letters, digits, - and _", nu.Name)
		}
		if _, err := os.Stat(filepath.Join(dir, "users", nu.Name)); err == nil {
			return fail("users/%s already exists; pick them as an existing user", nu.Name)
		}
		if len(nu.Keys) == 0 {
			return fail("%s needs an SSH public key, to sign in to the dashboard", nu.Name)
		}
		users = append(users, nu.Name)
	}
	for _, u := range req.Users {
		if f.Users[u] == nil {
			return fail("no users/%s/vex.json", u)
		}
	}
	found := false
	for _, d := range req.Probe.Disks {
		found = found || d.Device == req.Disk
	}
	if !found {
		return fail("%s is not one of the machine's disks", req.Disk)
	}
	if req.Probe.Arch == "" {
		return fail("no probe of the machine")
	}

	modules, err := clientModules(f, dir)
	if err != nil {
		return fail("%v", err)
	}
	if len(req.Modules) > 0 {
		v, err := jsonx.Parse(req.Modules)
		obj, _ := v.(*jsonx.Object)
		if err != nil || obj == nil {
			return fail("modules: not a JSON object")
		}
		for _, k := range obj.Keys() {
			mv, _ := obj.Get(k)
			modules.Set(k, mv)
		}
	}

	key, err := onboard.NewSSHKey("root@" + req.Name)
	if err != nil {
		return MachineResponse{}, written, err
	}

	// A single-use Tailscale key for this machine, when the fleet keeps an
	// OAuth client for minting them; otherwise the shared key.
	tsFile, tsKey := "tailscale-key", ""
	if oauth, err := os.ReadFile(filepath.Join(dir, "secrets", "tailscale-oauth.age")); err == nil && h.Identity != nil {
		plain, err := onboard.Decrypt(oauth, h.Identity)
		if err != nil {
			return MachineResponse{}, written, fmt.Errorf("secrets/tailscale-oauth.age: %w", err)
		}
		oc, err := onboard.ParseOAuthClient(string(plain))
		if err != nil {
			return MachineResponse{}, written, fmt.Errorf("secrets/tailscale-oauth.age: %w", err)
		}
		if tsKey, err = onboard.MintAuthKey(h.HTTP, oc, "vex: "+req.Name); err != nil {
			return MachineResponse{}, written, err
		}
		tsFile = "hosts/" + req.Name + "-tailscale"
	}

	m := onboard.NewMachine{
		Name: req.Name, Users: users, Disk: req.Disk, Probe: req.Probe, Modules: modules,
		TailscaleKey: tsFile, StateVersion: stateVersion(f),
	}
	hostDir := filepath.Join("hosts", req.Name)
	files := map[string][]byte{
		filepath.Join(hostDir, "vex.json"):     m.VexJSON(),
		filepath.Join(hostDir, "disk.nix"):     m.DiskNix(),
		filepath.Join(hostDir, "extra.nix"):    m.ExtraNix(),
		filepath.Join(hostDir, "host-key.pub"): []byte(key.Public + "\n"),
	}
	written = append(written, hostDir)
	if nu := req.NewUser; nu != nil {
		files[filepath.Join("users", nu.Name, "vex.json")] = []byte("{\n  \"modules\": {}\n}\n")
		written = append(written, filepath.Join("users", nu.Name))
		fj, err := addPerson(dir, nu, req.Name)
		if err != nil {
			return fail("fleet.json: %v", err)
		}
		files["fleet.json"] = fj
		written = append(written, "fleet.json")
	}
	for p, data := range files {
		if err := writeRepoFile(dir, p, data); err != nil {
			return MachineResponse{}, written, err
		}
	}

	r, err := onboard.ReadRecipients(dir)
	if err != nil {
		return MachineResponse{}, written, err
	}
	encrypt := func(file string, data []byte) error {
		if len(r[file]) == 0 {
			return fmt.Errorf("secrets/secrets.nix has no rule for %s; update it from the fleet template", file)
		}
		enc, err := onboard.Encrypt(data, r[file])
		if err != nil {
			return err
		}
		written = append(written, filepath.Join("secrets", file))
		return writeRepoFile(dir, filepath.Join("secrets", file), enc)
	}
	if err := encrypt("hosts/"+req.Name+".age", key.Private); err != nil {
		return MachineResponse{}, written, err
	}
	if tsKey != "" {
		if err := encrypt(tsFile+".age", []byte(tsKey)); err != nil {
			return MachineResponse{}, written, err
		}
	}
	// The secrets every machine shares, now including this one.
	var shared []string
	for _, s := range r.For(key.Public) {
		if s != "hosts/"+req.Name+".age" && (tsKey == "" || s != tsFile+".age") {
			shared = append(shared, s)
		}
	}
	if len(shared) > 0 && h.Identity == nil {
		return MachineResponse{}, written, errors.New("the hub has no host key to re-encrypt secrets with (vex hub --host-key)")
	}
	done, err := onboard.Rekey(dir, r, h.Identity, shared)
	written = append(written, done...)
	if err != nil {
		return MachineResponse{}, written, err
	}

	// What vex check would say about the new files.
	nf, err := fleet.Load(dir)
	if err != nil {
		return MachineResponse{}, written, err
	}
	var problems []string
	for _, p := range fleet.Check(nf, cat) {
		if strings.HasPrefix(p.File, hostDir+"/") || strings.HasPrefix(p.File, "users/") && req.NewUser != nil && strings.HasPrefix(p.File, "users/"+req.NewUser.Name+"/") {
			problems = append(problems, p.String())
		}
	}
	if len(problems) > 0 {
		return fail("%s", strings.Join(problems, "; "))
	}

	ts := "the fleet's shared key"
	if tsKey != "" {
		ts = "a single-use key for " + req.Name
	}
	return MachineResponse{
		HostKeyPub: key.Public, HostKey: mustRead(dir, "secrets/hosts/"+req.Name+".age"),
		Tailscale: ts, Repo: h.RepoURL,
	}, written, nil
}

// clientModules is what every machine runs to be part of the fleet: the
// agent and tailscale settings of an existing machine (not the server),
// else worked out from the server's.
func clientModules(f *fleet.Fleet, dir string) (*jsonx.Object, error) {
	copyOf := func(v any) any { c, _ := jsonx.Parse(jsonx.Marshal(v)); return c }
	var server string
	for _, name := range f.HostNames() {
		h := f.Hosts[name]
		if h.Doc == nil || h.Doc.Object("modules") == nil {
			continue
		}
		mods := h.Doc.Object("modules")
		if mods.Has("server") {
			server = name
			continue
		}
		agent := mods.Object("agent")
		if agent == nil || agent.Object("cache") == nil {
			continue
		}
		out := jsonx.NewObject()
		if ts, ok := mods.Get("tailscale"); ok {
			out.Set("tailscale", copyOf(ts))
		}
		out.Set("agent", copyOf(agent))
		return out, nil
	}
	if server == "" {
		return nil, errors.New("the fleet has no server and no machine to copy the agent settings from")
	}
	smods := f.Hosts[server].Doc.Object("modules")
	agent := smods.Object("agent")
	if agent == nil {
		return nil, fmt.Errorf("%s has no agent settings to copy", server)
	}
	pub, err := os.ReadFile(filepath.Join(dir, "secrets", "cache-key.pub"))
	if err != nil {
		return nil, errors.New("no secrets/cache-key.pub (the server cache's public key) and no other machine to copy it from")
	}
	port := "5000"
	if c := smods.Object("server").Object("cache"); c != nil {
		if p, ok := c.Get("port"); ok {
			port = fmt.Sprint(p)
		}
	}
	a := copyOf(agent).(*jsonx.Object)
	cache := jsonx.NewObject()
	cache.Set("url", "http://"+server+":"+port)
	cache.Set("publicKey", strings.TrimSpace(string(pub)))
	a.Set("cache", cache)
	out := jsonx.NewObject()
	out.Set("tailscale", jsonx.NewObject())
	out.Object("tailscale").Set("authKeyFile", "/run/agenix/tailscale-key")
	out.Set("agent", a)
	return out, nil
}

// stateVersion is the one the fleet's machines use (the newest seen).
func stateVersion(f *fleet.Fleet) string {
	best := ""
	for _, name := range f.HostNames() {
		if d := f.Hosts[name].Doc; d != nil && d.String("stateVersion") > best {
			best = d.String("stateVersion")
		}
	}
	if best == "" {
		best = "25.05"
	}
	return best
}

// addPerson returns fleet.json with someone new, allowed their machine and user.
func addPerson(dir string, nu *NewUser, machine string) ([]byte, error) {
	doc := jsonx.NewObject()
	if data, err := os.ReadFile(filepath.Join(dir, "fleet.json")); err == nil {
		v, err := jsonx.Parse(data)
		if err != nil {
			return nil, err
		}
		if o, ok := v.(*jsonx.Object); ok {
			doc = o
		}
	}
	people := doc.Object("people")
	if people == nil {
		people = jsonx.NewObject()
		doc.Set("people", people)
	}
	if people.Has(nu.Name) {
		return nil, fmt.Errorf("%s is already in fleet.json", nu.Name)
	}
	p := jsonx.NewObject()
	keys := make([]any, len(nu.Keys))
	for i, k := range nu.Keys {
		keys[i] = strings.TrimSpace(k)
	}
	p.Set("keys", keys)
	p.Set("hosts", []any{machine})
	p.Set("users", []any{nu.Name})
	people.Set(nu.Name, p)
	return jsonx.Marshal(doc), nil
}

func writeRepoFile(dir, rel string, data []byte) error {
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func mustRead(dir, rel string) []byte {
	b, _ := os.ReadFile(filepath.Join(dir, rel))
	return b
}

// AddHardware commits a machine's hardware.nix.
func (h *Hub) AddHardware(req HardwareRequest) (string, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return "", err
	}
	if err := onboard.CheckName(req.Name); err != nil {
		return "", fleet.UserError{Err: err}
	}
	if _, err := os.Stat(filepath.Join(h.Repo.Dir, "hosts", req.Name, "vex.json")); err != nil {
		return "", fleet.UserError{Err: fmt.Errorf("no machine %s", req.Name)}
	}
	if !strings.Contains(req.Content, "{") {
		return "", fleet.UserError{Err: errors.New("that is not a hardware.nix")}
	}
	rel := filepath.Join("hosts", req.Name, "hardware.nix")
	if err := writeRepoFile(h.Repo.Dir, rel, []byte(req.Content)); err != nil {
		return "", err
	}
	rev, err := h.Repo.Commit(fmt.Sprintf("🔧 chore: hardware config for %s", req.Name), req.Author, rel)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		_ = h.Repo.Sync()
		return "", err
	}
	return rev, nil
}

// machineHandler serves POST /v1/machine and /v1/hardware on the socket.
func (h *Hub) machineHandler(cat *catalog.Catalog) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		var ue fleet.UserError
		switch r.URL.Path {
		case "/v1/machine":
			var req MachineRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, MachineResponse{Error: err.Error(), UserError: true})
				return
			}
			resp, err := h.AddMachine(cat, req)
			switch {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, MachineResponse{Error: err.Error(), UserError: true})
			case err != nil:
				h.Log.Printf("adding machine %s failed: %v", req.Name, err)
				writeJSON(w, http.StatusInternalServerError, MachineResponse{Error: err.Error()})
			default:
				h.Log.Printf("%s added machine %s (%.7s)", req.Author, req.Name, resp.Rev)
				writeJSON(w, http.StatusOK, resp)
			}
		case "/v1/hardware":
			var req HardwareRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
				return
			}
			rev, err := h.AddHardware(req)
			switch {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
			case err != nil:
				writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
			default:
				writeJSON(w, http.StatusOK, EditResponse{Rev: rev})
			}
		default:
			http.NotFound(w, r)
		}
	})
}

// SendMachine asks the hub, over its socket, for a new machine (vex serve's side).
func SendMachine(socket string, req MachineRequest) (MachineResponse, error) {
	var out MachineResponse
	return out, post(socket, "/v1/machine", req, &out)
}

// SendHardware sends a machine's hardware.nix to the hub.
func SendHardware(socket string, req HardwareRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/hardware", req, &out)
}

func post(socket, path string, req, out any) error {
	client := &http.Client{
		Timeout: 5 * time.Minute, // a new machine: keys, nix eval, push
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	body, _ := json.Marshal(req)
	resp, err := client.Post("http://hub"+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("the hub is not answering (%v); is vex-hub running?", err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("hub: %s", resp.Status)
	}
	return nil
}

// self is the server as a machine being installed sees it: its host name,
// its host key (from the fleet repo), and its addresses off the tailnet,
// public ones first.
func (h *Hub) self() (name, key string, addrs []string) {
	name, _ = os.Hostname()
	if pub, err := os.ReadFile(filepath.Join(h.Repo.Dir, "hosts", name, "host-key.pub")); err == nil {
		key = strings.TrimSpace(string(pub))
	}
	return name, key, offTailnet(interfaceAddrs())
}

var interfaceAddrs = func() []net.IP {
	var out []net.IP
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok {
			out = append(out, n.IP)
		}
	}
	return out
}

var tailnet = []*net.IPNet{mustCIDR("100.64.0.0/10"), mustCIDR("fd7a:115c:a1e0::/48")}

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// offTailnet keeps global unicast addresses not on the tailnet: public
// IPv4, then private IPv4 (a LAN), then IPv6.
func offTailnet(ips []net.IP) []string {
	var public, private, v6 []string
	for _, ip := range ips {
		if !ip.IsGlobalUnicast() || tailnet[0].Contains(ip) || tailnet[1].Contains(ip) {
			continue
		}
		switch {
		case ip.To4() == nil:
			v6 = append(v6, ip.String())
		case ip.IsPrivate():
			private = append(private, ip.String())
		default:
			public = append(public, ip.String())
		}
	}
	return append(append(public, private...), v6...)
}
