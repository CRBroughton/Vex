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
	// Keep: the machine already runs NixOS and is taken over in place:
	// no disk is chosen and no disk.nix written.
	Keep   bool          `json:"keep,omitempty"`
	Probe  onboard.Probe `json:"probe"`
	Author string        `json:"author"`
	// Replace: a machine of this name is in the fleet; take it out in
	// the same commit (vex join --replace, after a wipe).
	Replace bool `json:"replace,omitempty"`
	// PlainKey: answer with the host key itself, not only encrypted to the
	// admins. For a join run by the hub on the server (vex serve drops it
	// from requests that come in over SSH).
	PlainKey bool `json:"plainKey,omitempty"`
}

// NewUser is someone new the machine is for: they get users/<name>/vex.json
// and a fleet.json entry for their machine.
type NewUser struct {
	Name string   `json:"name"`
	Keys []string `json:"keys"`
}

// MachineResponse is the new machine's commit and host key, or why not.
type MachineResponse struct {
	Rev          string `json:"rev,omitempty"`
	HostKeyPub   string `json:"hostKeyPub,omitempty"`
	HostKey      []byte `json:"hostKey,omitempty"`      // secrets/hosts/<name>.age: for admins
	HostKeyPlain []byte `json:"hostKeyPlain,omitempty"` // when PlainKey was asked
	Tailscale    string `json:"tailscale,omitempty"`
	// Warning: something the admin must do by hand (an old Tailscale
	// device to delete); vex join shows it at the end.
	Warning string `json:"warning,omitempty"`
	Repo         string `json:"repo,omitempty"`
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
	var removed []string
	var replaced device
	msg := fmt.Sprintf("✨ feat: add machine %s", req.Name)
	if _, err := os.Stat(filepath.Join(h.Repo.Dir, "hosts", req.Name)); err == nil && req.Replace {
		var ts device
		removed, ts, err = h.removeMachine(req.Name, true)
		if err != nil {
			h.discard(removed)
			return MachineResponse{}, err
		}
		replaced, msg = ts, fmt.Sprintf("✨ feat: replace machine %s", req.Name)
	}
	resp, written, err := h.addMachine(cat, req)
	written = append(removed, written...)
	if err != nil {
		h.discard(written)
		return MachineResponse{}, err
	}
	if replaced.text != "" {
		resp.Tailscale += "; " + replaced.text
	}
	resp.Warning = replaced.Warning(req.Name)
	rev, err := h.Repo.Commit(msg, req.Author, written...)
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
	verb := "added"
	if removed != nil {
		verb = "replaced"
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Name, Level: "info",
		Text: fmt.Sprintf("%s: %s machine %s (%.7s)", name, verb, req.Name, rev)}})
	return resp, nil
}

// RemoveRequest takes a machine out of the fleet.
type RemoveRequest struct {
	Name   string `json:"name"`
	Author string `json:"author"`
}

// RemoveMachine takes a machine out of the fleet repo and pushes: its
// files and secrets go, the shared secrets are re-encrypted without its
// key, it leaves fleet.json, and its Tailscale device goes (with an OAuth
// client). The machine itself is untouched: wipe or switch it off.
func (h *Hub) RemoveMachine(req RemoveRequest) (EditResponse, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	changed, ts, err := h.removeMachine(req.Name, false)
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	rev, err := h.Repo.Commit(fmt.Sprintf("🔥 chore: remove machine %s", req.Name), req.Author, changed...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	name, _, _ := strings.Cut(req.Author, " <")
	text := fmt.Sprintf("%s: removed machine %s (%.7s)", name, req.Name, rev)
	if ts.text != "" {
		text += "; " + ts.text
	}
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Name, Level: "info", Text: text}})
	msg := ts.text
	if w := ts.Warning(req.Name); w != "" {
		msg = strings.TrimPrefix(msg+"\n"+w, "\n")
	}
	return EditResponse{Rev: rev, Message: msg}, nil
}

// removeMachine deletes a machine's files in the clone and returns the
// paths changed, for one commit. keepAccess leaves fleet.json alone: the
// machine is being replaced by one of the same name.
func (h *Hub) removeMachine(name string, keepAccess bool) (changed []string, tailscale device, err error) {
	dir := h.Repo.Dir
	fail := func(format string, args ...any) ([]string, device, error) {
		return changed, device{}, fleet.UserError{Err: fmt.Errorf(format, args...)}
	}
	if err := onboard.CheckName(name); err != nil {
		return fail("%v", err)
	}
	hostDir := filepath.Join("hosts", name)
	if _, err := os.Stat(filepath.Join(dir, hostDir, "vex.json")); err != nil {
		return fail("no machine %s in the fleet (hosts/%s/vex.json)", name, name)
	}
	f, err := fleet.Load(dir)
	if err != nil {
		return nil, device{}, err
	}
	if h := f.Hosts[name]; h != nil && h.Doc != nil && h.Doc.Object("modules") != nil && h.Doc.Object("modules").Has("server") {
		return fail("%s is the fleet server; it cannot be removed this way", name)
	}
	if h.hostName() == name {
		return fail("%s runs the hub; it cannot remove itself", name)
	}

	// The secrets the machine could read, to re-encrypt without it.
	var shared []string
	if pub, err := os.ReadFile(filepath.Join(dir, hostDir, "host-key.pub")); err == nil {
		r, err := onboard.ReadRecipients(dir)
		if err != nil {
			return nil, device{}, err
		}
		for _, s := range r.For(strings.TrimSpace(string(pub))) {
			if s != "hosts/"+name+".age" && s != "hosts/"+name+"-tailscale.age" {
				shared = append(shared, s)
			}
		}
	}
	if len(shared) > 0 && h.Identity == nil {
		return nil, device{}, errors.New("the hub has no host key to re-encrypt secrets with (vex hub --host-key)")
	}

	for _, p := range []string{hostDir, "secrets/hosts/" + name + ".age", "secrets/hosts/" + name + "-tailscale.age"} {
		if _, err := os.Lstat(filepath.Join(dir, p)); err != nil {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			return changed, device{}, err
		}
		changed = append(changed, p)
	}
	if !keepAccess {
		if fj, ok, err := dropHost(dir, name); err != nil {
			return changed, device{}, fmt.Errorf("fleet.json: %w", err)
		} else if ok {
			if err := writeRepoFile(dir, "fleet.json", fj); err != nil {
				return changed, device{}, err
			}
			changed = append(changed, "fleet.json")
		}
	}
	if len(shared) > 0 {
		r, err := onboard.ReadRecipients(dir)
		if err != nil {
			return changed, device{}, err
		}
		done, err := onboard.Rekey(dir, r, h.Identity, shared)
		changed = append(changed, done...)
		if err != nil {
			return changed, device{}, err
		}
	}
	_ = os.Remove(filepath.Join(h.Store.reports(), name+".json"))
	return changed, h.dropDevice(name), nil
}

// device is what became of a removed machine's Tailscale device: text for
// the feed, and stale when it may still be on the tailnet, holding the
// machine's name.
type device struct {
	text  string
	stale bool
}

// Warning is what to tell the admin about a device left behind: while it
// holds the name, the machine comes back as <name>-1 and the fleet,
// which finds machines by name, cannot reach it.
func (d device) Warning(name string) string {
	if !d.stale {
		return ""
	}
	return fmt.Sprintf("%s's old Tailscale device may still hold the name %s. Delete it in the Tailscale admin console "+
		"(Machines) now: while it is there the machine joins as %s-1, and the fleet cannot reach it by name. "+
		"(Give the fleet a Tailscale OAuth client and vex removes it for you.)", name, name, name)
}

// dropDevice removes the machine's Tailscale device, with the fleet's
// OAuth client. It never fails the removal: it says what happened.
func (h *Hub) dropDevice(name string) device {
	dir := filepath.Join(h.Repo.Dir, "secrets")
	enc, err := os.ReadFile(filepath.Join(dir, "tailscale-oauth.age"))
	if err != nil || h.Identity == nil {
		_, shared := os.Stat(filepath.Join(dir, "tailscale-key.age"))
		return device{stale: shared == nil} // on Tailscale, with no way to remove it
	}
	plain, err := onboard.Decrypt(enc, h.Identity)
	if err != nil {
		return device{"Tailscale device not removed: " + err.Error(), true}
	}
	oc, err := onboard.ParseOAuthClient(string(plain))
	if err != nil {
		return device{"Tailscale device not removed: " + err.Error(), true}
	}
	n, err := onboard.DeleteDevices(h.HTTP, oc, name)
	switch {
	case err != nil:
		return device{"Tailscale device not removed (the OAuth client needs the devices:core scope): " + err.Error(), true}
	case n == 0:
		return device{text: "no Tailscale device named " + name}
	}
	return device{text: fmt.Sprintf("removed %d Tailscale device(s) named %s", n, name)}
}

// dropHost takes a machine out of every person's hosts in fleet.json.
func dropHost(dir, name string) ([]byte, bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, "fleet.json"))
	if err != nil {
		return nil, false, nil
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, false, err
	}
	doc, _ := v.(*jsonx.Object)
	people := doc.Object("people")
	if people == nil {
		return nil, false, nil
	}
	changed := false
	for _, p := range people.Keys() {
		person := people.Object(p)
		if person == nil {
			continue
		}
		hosts, ok := person.Get("hosts")
		list, isList := hosts.([]any)
		if !ok || !isList {
			continue
		}
		kept := []any{}
		for _, h := range list {
			if h != name {
				kept = append(kept, h)
			}
		}
		if len(kept) != len(list) {
			person.Set("hosts", kept)
			changed = true
		}
	}
	return jsonx.Marshal(doc), changed, nil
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
		return fail("hosts/%s already exists (vex join --replace takes its place)", req.Name)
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
	board := req.Probe.Board
	if board != "" {
		if _, err := onboard.BoardProbe(board); err != nil {
			return fail("%v", err)
		}
		req.Disk = ""
	} else if req.Keep {
		if !req.Probe.NixOS {
			return fail("%s does not run NixOS: it cannot be taken over (no keep)", req.Name)
		}
		req.Disk = ""
	} else {
		found := false
		for _, d := range req.Probe.Disks {
			found = found || d.Device == req.Disk
		}
		if !found {
			return fail("%s is not one of the machine's disks", req.Disk)
		}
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
	if board != "" {
		pi := jsonx.NewObject()
		pi.Set("board", onboard.Boards[board])
		modules.Set("raspberry-pi", pi)
	}

	key, err := onboard.NewSSHKey("root@" + req.Name)
	if err != nil {
		return MachineResponse{}, written, err
	}

	// A single-use Tailscale key for this machine, when the fleet keeps an
	// OAuth client for minting them; otherwise the shared key.
	tsFile, tsKey := "tailscale-key", ""
	if _, err := os.Stat(filepath.Join(dir, "secrets", "tailscale-key.age")); err != nil {
		tsFile = "" // a fleet without Tailscale
	}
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
		TailscaleKey: tsFile, StateVersion: stateVersion(f), Keep: req.Keep,
	}
	hostDir := filepath.Join("hosts", req.Name)
	files := map[string][]byte{
		filepath.Join(hostDir, "vex.json"):     m.VexJSON(),
		filepath.Join(hostDir, "extra.nix"):    m.ExtraNix(),
		filepath.Join(hostDir, "host-key.pub"): []byte(key.Public + "\n"),
	}
	if board == "" && !req.Keep {
		files[filepath.Join(hostDir, "disk.nix")] = m.DiskNix()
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
		HostKeyPlain: plainKey(req, key.Private),
		Tailscale:    ts, Repo: h.RepoURL,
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
		case "/v1/machine/remove":
			var req RemoveRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
				return
			}
			resp, err := h.RemoveMachine(req)
			switch {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
			case err != nil:
				h.Log.Printf("removing machine %s failed: %v", req.Name, err)
				writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
			default:
				h.Log.Printf("%s removed machine %s (%.7s)", req.Author, req.Name, resp.Rev)
				writeJSON(w, http.StatusOK, resp)
			}
		case "/v1/server/move":
			var req MoveRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
				return
			}
			resp, err := h.MoveServer(req)
			switch {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
			case err != nil:
				h.Log.Printf("moving the server to %s failed: %v", req.To, err)
				writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
			default:
				h.Log.Printf("%s moved the server to %s (%.7s)", req.Author, req.To, resp.Rev)
				writeJSON(w, http.StatusOK, resp)
			}
		case "/v1/machine/progress":
			var req ProgressRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
				return
			}
			switch err := h.JoinProgress(req); {
			case errors.As(err, &ue):
				writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
			case err != nil:
				writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
			default:
				writeJSON(w, http.StatusOK, EditResponse{})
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

// SendMove asks the hub to move the server role to another machine.
func SendMove(socket string, req MoveRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/server/move", req, &out)
}

// SendRemove asks the hub to take a machine out of the fleet.
func SendRemove(socket string, req RemoveRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/machine/remove", req, &out)
}

// ProgressRequest is a step of vex join, for the dashboard.
type ProgressRequest struct {
	Name   string `json:"name"`
	Step   string `json:"step"`
	Failed bool   `json:"failed,omitempty"`
	Author string `json:"author"`
}

// JoinProgress records how far vex join has got with a machine: the
// dashboard shows it until the machine first reports, and the feed logs it.
func (h *Hub) JoinProgress(req ProgressRequest) error {
	if err := onboard.CheckName(req.Name); err != nil {
		return fleet.UserError{Err: err}
	}
	step := strings.TrimSpace(req.Step)
	if step == "" || len(step) > 200 || strings.ContainsAny(step, "\n\r") {
		return fleet.UserError{Err: errors.New("a step is one short line")}
	}
	if err := h.Store.SaveProgress(req.Name, Progress{Step: step, Failed: req.Failed, Time: h.now()}); err != nil {
		return err
	}
	text, level := "joining: "+step, "info"
	if req.Failed {
		text, level = "join stopped: "+step, "error"
	}
	return h.Store.appendEvents([]Event{{Time: h.now(), Host: req.Name, Level: level, Text: text}})
}

// SendProgress sends a vex join step to the hub.
func SendProgress(socket string, req ProgressRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/machine/progress", req, &out)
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
	name = h.hostName()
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
