package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
	"github.com/CRBroughton/vex/cli/internal/jsonx"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// PeopleRequest changes who is in fleet.json and what they may change.
// Admins (hosts "*") may do anything; anyone may add or remove their own
// keys.
type PeopleRequest struct {
	// Op: add, add-key, remove-key, hosts, admin, revoke.
	Op    string   `json:"op"`
	Name  string   `json:"name"`            // the person changed
	Key   string   `json:"key,omitempty"`   // add, add-key, remove-key
	Hosts []string `json:"hosts,omitempty"` // add, hosts: machines they may change
	Admin bool     `json:"admin,omitempty"` // add, admin
	User  bool     `json:"user,omitempty"`  // add: users/<name>, their home settings
	Email string   `json:"email,omitempty"` // add
	Actor string   `json:"actor"`           // who asks, by fleet.json name
	// Author is the commit author.
	Author string `json:"author"`
}

// normalKey parses one public key line and returns it re-encoded, with its
// comment; an error says what is wrong with it.
func normalKey(line string) (string, error) {
	pub, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(line)))
	if err != nil {
		return "", fmt.Errorf("not an SSH public key (paste the one line of a .pub file)")
	}
	if len(opts) > 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return "", fmt.Errorf("one plain key, without options or more lines")
	}
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		key += " " + comment
	}
	return key, nil
}

// keyOnly is type and key, without the comment: what identifies a key.
func keyOnly(k string) string {
	f := strings.Fields(k)
	if len(f) < 2 {
		return k
	}
	return f[0] + " " + f[1]
}

func stringList(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func anyList(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// ChangePeople makes one change to fleet.json as one commit. When the
// admins or their keys change, secrets/admins.nix follows and the secrets
// the server can open are re-encrypted for the new admins.
func (h *Hub) ChangePeople(req PeopleRequest) (EditResponse, error) {
	unlock, err := gitrepo.Lock(h.Store.RepoLock())
	if err != nil {
		return EditResponse{}, err
	}
	defer unlock()
	if err := h.Repo.Sync(); err != nil {
		return EditResponse{}, err
	}
	msg, changed, note, err := h.changePeople(req)
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	rev, err := h.Repo.Commit(msg, req.Author, changed...)
	if err == nil {
		err = h.Repo.Push()
	}
	if err != nil {
		h.discard(changed)
		return EditResponse{}, err
	}
	who, _, _ := strings.Cut(req.Author, " <")
	_ = h.Store.appendEvents([]Event{{Time: h.now(), Host: "fleet", Level: "info",
		Text: fmt.Sprintf("%s: %s (%.7s)", who, strings.SplitN(msg, ": ", 2)[1], rev)}})
	return EditResponse{Rev: rev, Message: note}, nil
}

func (h *Hub) changePeople(req PeopleRequest) (msg string, changed []string, note string, err error) {
	dir := h.Repo.Dir
	fail := func(format string, args ...any) (string, []string, string, error) {
		return "", changed, "", fleet.UserError{Err: fmt.Errorf(format, args...)}
	}
	people, err := access.Load(dir)
	if err != nil {
		return "", nil, "", err
	}
	actor := people.People[req.Actor]
	if actor == nil {
		return fail("%s is not in fleet.json", req.Actor)
	}
	if !actor.Admin() && !((req.Op == "add-key" || req.Op == "remove-key") && req.Name == req.Actor) {
		return fail("%s may only change their own keys (only admins change others, fleet.json)", req.Actor)
	}
	if !personName.MatchString(req.Name) {
		return fail("%q: a name is lowercase letters, digits, - and _", req.Name)
	}
	adminsBefore := adminKeys(people)

	data, err := os.ReadFile(filepath.Join(dir, "fleet.json"))
	if err != nil && !os.IsNotExist(err) {
		return "", nil, "", err
	}
	doc := jsonx.NewObject()
	if len(data) > 0 {
		v, err := jsonx.Parse(data)
		if err != nil {
			return "", nil, "", fmt.Errorf("fleet.json: %w", err)
		}
		if o, ok := v.(*jsonx.Object); ok {
			doc = o
		}
	}
	ppl := doc.Object("people")
	if ppl == nil {
		ppl = jsonx.NewObject()
		doc.Set("people", ppl)
	}
	person := ppl.Object(req.Name)
	if person == nil && req.Op != "add" {
		return fail("%s is not in fleet.json", req.Name)
	}
	// The key must be new to the fleet: sshd tells people apart by key.
	checkNew := func(key string) error {
		for n, p := range people.People {
			for _, k := range p.Keys {
				if keyOnly(k) == keyOnly(key) {
					return fmt.Errorf("that key is %s's already", n)
				}
			}
		}
		return nil
	}
	checkHosts := func(hosts []string) error {
		for _, host := range hosts {
			if _, err := os.Stat(filepath.Join(dir, "hosts", host)); err != nil {
				return fmt.Errorf("no machine %s in the fleet", host)
			}
		}
		return nil
	}
	admins := func(without string) int {
		n := 0
		for name, p := range people.People {
			if p.Admin() && name != without {
				n++
			}
		}
		return n
	}

	switch req.Op {
	case "add":
		if person != nil {
			return fail("%s is in the fleet already", req.Name)
		}
		key, err := normalKey(req.Key)
		if err != nil {
			return fail("%v", err)
		}
		if err := checkNew(key); err != nil {
			return fail("%v", err)
		}
		hosts := slices.Clone(req.Hosts)
		if err := checkHosts(hosts); err != nil {
			return fail("%v", err)
		}
		if req.Admin {
			hosts = []string{"*"}
		}
		person = jsonx.NewObject()
		person.Set("keys", []any{key})
		person.Set("hosts", anyList(hosts))
		if req.User {
			person.Set("users", []any{req.Name})
			rel := filepath.Join("users", req.Name, "vex.json")
			if _, err := os.Stat(filepath.Join(dir, rel)); os.IsNotExist(err) {
				if err := writeRepoFile(dir, rel, []byte("{\n  \"modules\": {}\n}\n")); err != nil {
					return "", changed, "", err
				}
				changed = append(changed, rel)
			}
		}
		if req.Email != "" {
			person.Set("email", req.Email)
		}
		ppl.Set(req.Name, person)
		msg = "✨ feat: add " + req.Name + " to the fleet"
	case "add-key":
		key, err := normalKey(req.Key)
		if err != nil {
			return fail("%v", err)
		}
		if err := checkNew(key); err != nil {
			return fail("%v", err)
		}
		keys, _ := person.Get("keys")
		person.Set("keys", append(anyList(stringList(keys)), key))
		msg = "🔐 chore: add a key for " + req.Name
	case "remove-key":
		v, _ := person.Get("keys")
		keys := stringList(v)
		kept := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return keyOnly(k) == keyOnly(req.Key) })
		if len(kept) == len(keys) {
			return fail("%s has no such key", req.Name)
		}
		if len(kept) == 0 && req.Name == req.Actor {
			return fail("that is your last key: you would lock yourself out")
		}
		person.Set("keys", anyList(kept))
		msg = "🔐 chore: remove a key of " + req.Name
	case "hosts":
		hosts := slices.Clone(req.Hosts)
		sort.Strings(hosts)
		if err := checkHosts(hosts); err != nil {
			return fail("%v", err)
		}
		if people.People[req.Name].Admin() {
			return fail("%s is an admin: they may change every machine", req.Name)
		}
		person.Set("hosts", anyList(hosts))
		what := strings.Join(hosts, ", ")
		if what == "" {
			what = "no machines"
		}
		msg = "🔐 chore: " + req.Name + " may change " + what
	case "admin":
		was := people.People[req.Name].Admin()
		if was == req.Admin {
			return fail("nothing to change")
		}
		v, _ := person.Get("hosts")
		hosts := slices.DeleteFunc(stringList(v), func(s string) bool { return s == "*" })
		if req.Admin {
			person.Set("hosts", anyList(append([]string{"*"}, hosts...)))
			msg = "🔐 chore: make " + req.Name + " an admin"
		} else {
			if req.Name == req.Actor {
				return fail("you cannot stop being an admin yourself; ask another admin")
			}
			if admins(req.Name) == 0 {
				return fail("%s is the last admin", req.Name)
			}
			person.Set("hosts", anyList(hosts))
			msg = "🔐 chore: " + req.Name + " is no longer an admin"
		}
	case "revoke":
		if req.Name == req.Actor {
			return fail("you cannot revoke yourself; ask another admin")
		}
		if people.People[req.Name].Admin() && admins(req.Name) == 0 {
			return fail("%s is the last admin", req.Name)
		}
		ppl.Delete(req.Name)
		msg = "🔥 chore: revoke " + req.Name + "'s access"
		note = req.Name + "'s machines stay in the fleet; rotate any secret they could read"
	default:
		return fail("unknown change %q", req.Op)
	}
	if err := writeRepoFile(dir, "fleet.json", jsonx.Marshal(doc)); err != nil {
		return "", changed, "", err
	}
	changed = append(changed, "fleet.json")

	after, err := access.Load(dir)
	if err != nil {
		return "", changed, "", err
	}
	if keys := adminKeys(after); !slices.Equal(keys, adminsBefore) {
		done, n, err := h.syncAdmins(keys)
		changed = append(changed, done...)
		if err != nil {
			return "", changed, "", err
		}
		if n != "" {
			note = strings.TrimPrefix(note+"; "+n, "; ")
		}
	}
	return msg, changed, note, nil
}

// adminKeys are the admins' keys, type and key only, sorted.
func adminKeys(f *access.File) []string {
	var out []string
	for _, p := range f.People {
		if p.Admin() {
			for _, k := range p.Keys {
				out = append(out, keyOnly(k))
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// syncAdmins writes secrets/admins.nix (who opens every secret) from the
// admins in fleet.json, and re-encrypts what the server can open. A fleet
// without admins.nix keeps its secrets' recipients as they are.
func (h *Hub) syncAdmins(keys []string) (changed []string, note string, err error) {
	dir := h.Repo.Dir
	rel := filepath.Join("secrets", "admins.nix")
	if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
		return nil, "", nil
	}
	var b strings.Builder
	b.WriteString("[\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "  %q\n", k)
	}
	b.WriteString("]\n")
	if err := writeRepoFile(dir, rel, []byte(b.String())); err != nil {
		return nil, "", err
	}
	changed = append(changed, rel)
	r, err := onboard.ReadRecipients(dir)
	if err != nil {
		return changed, "", err
	}
	if h.Identity == nil {
		return changed, "the server has no host key to re-encrypt secrets with: run just rekey with an admin key", nil
	}
	var mine, others []string
	for _, f := range r.Files() {
		enc, err := os.ReadFile(filepath.Join(dir, "secrets", f))
		if err != nil {
			continue
		}
		if _, err := onboard.Decrypt(enc, h.Identity); err == nil {
			mine = append(mine, f)
		} else {
			others = append(others, f)
		}
	}
	done, err := onboard.Rekey(dir, r, h.Identity, mine)
	changed = append(changed, done...)
	if err != nil {
		return changed, "", err
	}
	if len(others) > 0 {
		note = fmt.Sprintf("%d machine key(s) only admins can open keep their old admins: run just rekey with an admin key", len(others))
	}
	return changed, note, nil
}

// Seen is when someone last used ssh vex@server, and how.
type Seen struct {
	Time time.Time `json:"time"`
	How  string    `json:"how"` // dashboard, or the command
}

// MarkSeen records a session of a person.
func (s Store) MarkSeen(name, how string) error {
	dir := filepath.Join(s.Dir, "seen")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	b, _ := json.Marshal(Seen{Time: time.Now().UTC(), How: how})
	tmp := filepath.Join(dir, name+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name+".json"))
}

// Seen reads when each person was last seen.
func (s Store) Seen() map[string]Seen {
	out := map[string]Seen{}
	entries, _ := os.ReadDir(filepath.Join(s.Dir, "seen"))
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		var v Seen
		if b, err := os.ReadFile(filepath.Join(s.Dir, "seen", e.Name())); err == nil && json.Unmarshal(b, &v) == nil {
			out[name] = v
		}
	}
	return out
}

func (h *Hub) peopleHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req PeopleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, EditResponse{Error: err.Error(), UserError: true})
			return
		}
		resp, err := h.ChangePeople(req)
		var ue fleet.UserError
		switch {
		case errors.As(err, &ue):
			writeJSON(w, http.StatusUnprocessableEntity, EditResponse{Error: err.Error(), UserError: true})
		case err != nil:
			h.Log.Printf("%s: %s %s failed: %v", req.Actor, req.Op, req.Name, err)
			writeJSON(w, http.StatusInternalServerError, EditResponse{Error: err.Error()})
		default:
			h.Log.Printf("%s: %s %s (%.7s)", req.Actor, req.Op, req.Name, resp.Rev)
			writeJSON(w, http.StatusOK, resp)
		}
	})
}

// SendPeople sends a change to fleet.json to the hub.
func SendPeople(socket string, req PeopleRequest) (EditResponse, error) {
	var out EditResponse
	return out, post(socket, "/v1/people", req, &out)
}
