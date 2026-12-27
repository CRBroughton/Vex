package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// peopleFleet is a fleet whose secrets.nix makes admins.nix's keys
// recipients of every secret, like the template's.
func peopleFleet(t *testing.T) (machineFleet, string) {
	mf := newMachineFleet(t)
	onboard.Evaluator = func(dir string) ([]byte, error) {
		data, _ := os.ReadFile(filepath.Join(dir, "secrets/admins.nix"))
		var admins []string
		for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(string(data), -1) {
			admins = append(admins, m[1])
		}
		pub, _ := os.ReadFile(filepath.Join(dir, "hosts/server/host-key.pub"))
		server := strings.TrimSpace(string(pub))
		return json.Marshal(map[string][]string{
			"tailscale-key.age": append(admins, server),
			"cache-key.age":     append(admins, server),
			"hosts/server.age":  admins,
		})
	}
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	adminKey := keyOnly(mf.admin.Public)
	files := map[string]string{
		"fleet.json":         `{"people": {"craig": {"keys": ["` + mf.admin.Public + `"], "hosts": ["*"]}}}`,
		"secrets/admins.nix": `[ "` + adminKey + `" ]` + "\n",
	}
	enc, _ := onboard.Encrypt([]byte("server-host-key"), []string{mf.admin.Public})
	files["secrets/hosts/server.age"] = string(enc)
	for p, s := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(clone, p)), 0o755)
		_ = os.WriteFile(filepath.Join(clone, p), []byte(s), 0o644)
	}
	git(t, clone, "add", "-A")
	git(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "people")
	git(t, clone, "push", "-q", "origin", "main")
	if err := mf.h.Sync(); err != nil {
		t.Fatal(err)
	}
	return mf, clone
}

func change(t *testing.T, mf machineFleet, req PeopleRequest) EditResponse {
	t.Helper()
	if req.Author == "" {
		req.Author = req.Actor + " <" + req.Actor + "@f>"
	}
	resp, err := SendPeople(mf.socket, req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPeople(t *testing.T) {
	mf, clone := peopleFleet(t)
	gf, _ := onboard.NewSSHKey("gf@macbook")
	gf.Public += " gf@macbook"
	pull := func() {
		git(t, clone, "pull", "-q", "--rebase")
	}
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(clone, p))
		return string(b)
	}

	// An admin adds someone, with their own home settings.
	if r := change(t, mf, PeopleRequest{Op: "add", Name: "gf", Key: gf.Public, Hosts: []string{"server"}, User: true, Actor: "craig"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	pull()
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "✨ feat: add gf to the fleet craig" {
		t.Fatalf("commit: %q", msg)
	}
	fj := read("fleet.json")
	if !strings.Contains(fj, `"gf"`) || !strings.Contains(fj, "gf@macbook") || !strings.Contains(read("users/gf/vex.json"), "modules") {
		t.Fatalf("fleet.json: %s", fj)
	}

	refused := func(req PeopleRequest, want string) {
		t.Helper()
		if r := change(t, mf, req); !r.UserError || !strings.Contains(r.Error, want) {
			t.Errorf("%s %s: %+v, want %q", req.Op, req.Name, r, want)
		}
	}
	refused(PeopleRequest{Op: "add", Name: "sam", Key: gf.Public, Actor: "craig"}, "gf's already")
	refused(PeopleRequest{Op: "add", Name: "sam", Key: "not a key", Actor: "craig"}, "not an SSH public key")
	refused(PeopleRequest{Op: "add", Name: "sam", Key: `command="sh" ` + gf.Public, Actor: "craig"}, "without options")
	refused(PeopleRequest{Op: "hosts", Name: "gf", Hosts: []string{"nope"}, Actor: "craig"}, "no machine nope")
	refused(PeopleRequest{Op: "revoke", Name: "craig", Actor: "gf"}, "only change their own keys")
	refused(PeopleRequest{Op: "remove-key", Name: "gf", Key: gf.Public, Actor: "gf"}, "last key")
	refused(PeopleRequest{Op: "revoke", Name: "craig", Actor: "craig"}, "cannot revoke yourself")
	refused(PeopleRequest{Op: "admin", Name: "craig", Admin: false, Actor: "craig"}, "yourself")

	// Anyone adds their own keys.
	phone, _ := onboard.NewSSHKey("gf@phone")
	phone.Public += " gf@phone"
	if r := change(t, mf, PeopleRequest{Op: "add-key", Name: "gf", Key: phone.Public, Actor: "gf"}); r.Error != "" {
		t.Fatal(r.Error)
	}

	// A new admin opens the secrets the server can re-encrypt; machine keys
	// only admins open stay as they were, and the answer says so.
	r := change(t, mf, PeopleRequest{Op: "admin", Name: "gf", Admin: true, Actor: "craig"})
	if r.Error != "" || !strings.Contains(r.Message, "just rekey") {
		t.Fatalf("%+v", r)
	}
	pull()
	if a := read("secrets/admins.nix"); !strings.Contains(a, keyOnly(gf.Public)) || !strings.Contains(a, keyOnly(phone.Public)) || strings.Contains(a, "gf@") {
		t.Fatalf("admins.nix: %s", a)
	}
	if _, err := onboard.Decrypt([]byte(read("secrets/tailscale-key.age")), phone.Private); err != nil {
		t.Fatalf("the new admin cannot open tailscale-key: %v", err)
	}

	// Revoked, the person and their keys leave, and the secrets follow.
	r = change(t, mf, PeopleRequest{Op: "revoke", Name: "gf", Actor: "craig"})
	if r.Error != "" || !strings.Contains(r.Message, "rotate") {
		t.Fatalf("%+v", r)
	}
	pull()
	if strings.Contains(read("fleet.json"), "gf") || strings.Contains(read("secrets/admins.nix"), keyOnly(gf.Public)) {
		t.Fatalf("still there:\n%s\n%s", read("fleet.json"), read("secrets/admins.nix"))
	}
	if _, err := onboard.Decrypt([]byte(read("secrets/tailscale-key.age")), gf.Private); err == nil {
		t.Fatal("a revoked admin can still open tailscale-key")
	}
	if msg := git(t, clone, "log", "-1", "--format=%s"); msg != "🔥 chore: revoke gf's access" {
		t.Fatalf("commit: %q", msg)
	}
}

func TestSeen(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.MarkSeen("craig", "dashboard"); err != nil {
		t.Fatal(err)
	}
	if v := s.Seen()["craig"]; v.How != "dashboard" || v.Time.IsZero() {
		t.Fatalf("%+v", v)
	}
}
