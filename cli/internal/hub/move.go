package hub

// Moving the fleet server role (hub, builder, cache) to another machine of
// the fleet, in one commit: its server module moves; every agent is
// pointed at the new hub and cache; the server's secrets are re-encrypted
// for the new server's key and no longer open with the old one's. The old
// server builds that commit for everyone, so machines learn the new hub's
// key from a deploy the old hub signed, and it deploys the commit itself
// last, once the others have it: until then its cache serves them.

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// MoveRequest moves the server role to the machine To.
type MoveRequest struct {
	To     string `json:"to"`
	Author string `json:"author"`
}

// MoveGrace is how long the old server waits for the others to take the
// move before it moves too: a machine away longer must be joined again.
const MoveGrace = 24 * time.Hour

// MoveServer commits and pushes the move.
func (h *Hub) MoveServer(req MoveRequest) (EditResponse, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	from, changed, err := h.moveServer(req.To)
	if err != nil {
		_ = h.Repo.Sync()
		return EditResponse{}, err
	}
	rev, err := h.Repo.Commit(fmt.Sprintf("🚚 chore: move the fleet server from %s to %s", from, req.To), req.Author, changed...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		_ = h.Repo.Sync()
		return EditResponse{}, err
	}
	name, _, _ := strings.Cut(req.Author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info",
		Text: fmt.Sprintf("%s: moving the fleet server from %s to %s (%.7s)", name, from, req.To, rev)}})
	return EditResponse{Rev: rev, Message: fmt.Sprintf(
		"%s builds it for every machine; each moves to %s as it deploys it, and %s moves last. "+
			"Then: ssh -t vex@%s", from, req.To, from, req.To)}, nil
}

// moveServer edits the clone; it returns the old server and the paths changed.
func (h *Hub) moveServer(to string) (string, []string, error) {
	dir := h.Repo.Dir
	fail := func(format string, args ...any) (string, []string, error) {
		return "", nil, fleet.UserError{Err: fmt.Errorf(format, args...)}
	}
	if err := onboard.CheckName(to); err != nil {
		return fail("%v", err)
	}
	f, err := fleet.Load(dir)
	if err != nil {
		return "", nil, err
	}
	var servers []string
	for _, name := range f.HostNames() {
		if d := f.Hosts[name].Doc; d != nil && d.Object("modules") != nil && d.Object("modules").Has("server") {
			servers = append(servers, name)
		}
	}
	if len(servers) != 1 {
		return fail("the fleet has %d servers (%s); vex moves one", len(servers), strings.Join(servers, ", "))
	}
	from := servers[0]
	if to == from {
		return fail("%s is the fleet server already", to)
	}
	dest := f.Hosts[to]
	if dest == nil || dest.Doc == nil {
		return fail("no machine %s in the fleet (join it first)", to)
	}
	if _, err := os.Stat(filepath.Join(dir, "hosts", to, "host-key.pub")); err != nil {
		return fail("%s has no hosts/%s/host-key.pub", to, to)
	}
	st := h.Store.Reports()[to]
	if st == nil {
		return fail("%s has never reported: join it, and move once it reports", to)
	}
	// Every machine will find the hub by this name: it must lead to the
	// machine whose reports come in, not to a device left behind on the
	// tailnet (when one holds the name, the new machine is <name>-1).
	if err := h.reachable(to, st.From); err != nil {
		return fail("%v", err)
	}
	if pins, err := os.ReadFile(filepath.Join(dir, "pins.json")); err == nil && strings.TrimSpace(string(pins)) != "{}" {
		return fail("machines are held (pins.json): release them first, or they stay with %s", from)
	}
	// The new server builds every machine: its own system, and ARM under
	// QEMU on x86_64.
	sys := dest.Doc.String("system")
	for _, name := range f.HostNames() {
		s := ""
		if d := f.Hosts[name].Doc; d != nil {
			s = d.String("system")
		}
		if s != sys && !(sys == "x86_64-linux" && s == "aarch64-linux") {
			return fail("%s (%s) cannot build %s (%s)", to, sys, name, s)
		}
	}
	if h.Identity == nil {
		return "", nil, errors.New("the hub has no host key to re-encrypt the server's secrets with (vex hub --host-key)")
	}
	before, err := onboard.ReadRecipients(dir)
	if err != nil {
		return "", nil, err
	}
	oldPub, err := os.ReadFile(filepath.Join(dir, "hosts", from, "host-key.pub"))
	if err != nil {
		return "", nil, err
	}

	// The server module moves.
	src := f.Hosts[from].Doc.Object("modules")
	server := src.Object("server")
	src.Delete("server")
	dstMods := dest.Doc.Object("modules")
	if dstMods == nil {
		dstMods = jsonx.NewObject()
		dest.Doc.Set("modules", dstMods)
	}
	dstMods.Set("server", server)

	// Every agent: the new hub and cache.
	port := "5000"
	if c := server.Object("cache"); c != nil {
		if v, ok := c.Get("port"); ok {
			port = fmt.Sprint(v)
		}
	}
	for _, name := range f.HostNames() {
		d := f.Hosts[name].Doc
		if d == nil || d.Object("modules") == nil || d.Object("modules").Object("agent") == nil {
			continue
		}
		agent := d.Object("modules").Object("agent")
		if u := agent.String("hubUrl"); u != "" {
			agent.Set("hubUrl", rehost(u, from, to))
		}
		if c := agent.Object("cache"); c != nil {
			if u := c.String("url"); u != "" {
				c.Set("url", rehost(u, from, to))
			}
		}
	}
	// The new server is the cache; the old one now fetches from it.
	if agent := dstMods.Object("agent"); agent != nil {
		agent.Delete("cache")
	}
	if agent := src.Object("agent"); agent != nil && agent.Object("cache") == nil {
		pub, err := os.ReadFile(filepath.Join(dir, "secrets", "cache-key.pub"))
		if err != nil {
			return "", nil, errors.New("no secrets/cache-key.pub: the old server would not know the new cache's key")
		}
		c := jsonx.NewObject()
		c.Set("url", "http://"+to+":"+port)
		c.Set("publicKey", strings.TrimSpace(string(pub)))
		agent.Set("cache", c)
	}
	var changed []string
	for _, name := range f.HostNames() {
		if f.Hosts[name].Doc == nil {
			continue
		}
		if err := f.Save(f.Hosts[name]); err != nil {
			return "", nil, err
		}
		changed = append(changed, f.Hosts[name].Rel)
	}

	// The old server's own Nix may still read the server's secrets: they
	// stop opening there, so those lines go (vex wrote them).
	extra := filepath.Join("hosts", from, "extra.nix")
	if data, err := os.ReadFile(filepath.Join(dir, extra)); err == nil {
		if out := serverSecretLine.ReplaceAll(data, nil); len(out) != len(data) {
			if err := os.WriteFile(filepath.Join(dir, extra), out, 0o644); err != nil {
				return "", nil, err
			}
			changed = append(changed, extra)
		}
	}

	// The secrets whose readers changed, re-encrypted with the old
	// server's key (the hub's): the new server can open them, the old not.
	after, err := onboard.ReadRecipients(dir)
	if err != nil {
		return "", nil, err
	}
	var files []string
	for _, file := range before.Files() {
		if !sameKeys(before[file], after[file]) && hasKey(before[file], string(oldPub)) {
			files = append(files, file)
		}
	}
	done, err := onboard.Rekey(dir, after, h.Identity, files)
	changed = append(changed, done...)
	if err != nil {
		return "", nil, err
	}
	return from, changed, nil
}

// serverSecretLine is a line of extra.nix that declares one of the
// server's secrets, as vex writes them (age.secrets.cache-key.file = …,
// or cache-key.file = … inside age.secrets = { … }).
var serverSecretLine = regexp.MustCompile(`(?m)^[ \t]*(age\.secrets\.)?(cache-key|builder-key)\.file[ \t]*=[ \t]*\.\./\.\./secrets/(cache-key|builder-key)\.age;[ \t]*\n`)

// rehost swaps the host of a URL that names from.
func rehost(raw, from, to string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != from {
		return raw
	}
	if p := u.Port(); p != "" {
		u.Host = to + ":" + p
	} else {
		u.Host = to
	}
	return u.String()
}

func sameKeys(a, b []string) bool {
	norm := func(ks []string) string {
		out := make([]string, len(ks))
		for i, k := range ks {
			out[i] = keyOnly(k)
		}
		sort.Strings(out)
		return strings.Join(out, "\n")
	}
	return norm(a) == norm(b)
}

func hasKey(keys []string, key string) bool {
	for _, k := range keys {
		if keyOnly(strings.TrimSpace(k)) == keyOnly(strings.TrimSpace(key)) {
			return true
		}
	}
	return false
}

// moveWait says why the hub's own machine waits to deploy d: d moves the
// server role away from it, and machines that still report here have not
// deployed the move yet, so its cache and hub are still needed. "": go.
func (h *Hub) moveWait(self string, d BuilderDeploy) string {
	moved := map[string]bool{} // commit → the server role has left self
	movedAt := func(rev string) bool {
		if v, ok := moved[rev]; ok {
			return v
		}
		v := false
		if out, err := h.Repo.Git("show", rev+":hosts/"+self+"/vex.json"); err == nil {
			if doc, err := jsonx.Parse([]byte(out)); err == nil {
				if o, ok := doc.(*jsonx.Object); ok {
					v = o.Object("modules") == nil || !o.Object("modules").Has("server")
				}
			}
		}
		moved[rev] = v
		return v
	}
	if !movedAt(d.Rev) || h.now().Sub(d.At) > MoveGrace {
		return ""
	}
	var waiting []string
	for name, st := range h.Store.Reports() {
		if name == self || st.Report == nil || h.now().Sub(st.ReceivedAt) > MoveGrace {
			continue
		}
		// Took it: deployed, switching (the download is done), or quiet
		// since it started: it reports to the new hub now.
		c := st.Report.Comin
		took := c != nil && c.Deployment.Commit != "" && movedAt(c.Deployment.Commit) &&
			(c.Deployment.Status == "done" || c.Deploying ||
				(c.Deployment.Status == "running" && h.now().Sub(st.ReceivedAt) > Offline))
		if !took {
			waiting = append(waiting, name)
		}
	}
	sort.Strings(waiting)
	if len(waiting) == 0 {
		return ""
	}
	return "waiting for " + strings.Join(waiting, ", ") + " to take the server move"
}

// reachable checks that name resolves, here, to from: the address the
// machine's reports come from.
func (h *Hub) reachable(name, from string) error {
	if from == "" {
		return fmt.Errorf("%s has not reported since the hub learnt where reports come from: move after its next report (within a minute)", name)
	}
	lookup := h.LookupHost
	if lookup == nil {
		lookup = net.LookupHost
	}
	addrs, err := lookup(name)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("the name %s does not resolve on the server (%v): machines would not find their new hub", name, err)
	}
	want := net.ParseIP(from)
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.Equal(want) {
			return nil
		}
	}
	return fmt.Errorf("the name %s leads to %s, but %s reports from %s: another device holds the name "+
		"(an old Tailscale device? delete it in the Tailscale admin console, and rename the machine to %s), "+
		"and machines would report to it", name, strings.Join(addrs, ", "), name, from, name)
}
