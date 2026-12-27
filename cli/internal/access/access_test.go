package access

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/fleet"
)

const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOmGkFvCzjGh6M0wDqVNwvZpp0ijY6ZlFC8cLw7YBX0r"

func load(t *testing.T, content string) (*File, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(dir)
}

func TestAuthorizedKeys(t *testing.T) {
	f, err := load(t, `{"people": {
	  "ada": {"keys": ["`+key+` ada@laptop"], "hosts": ["*"]},
	  "sam": {"keys": [
	    "command=\"/bin/sh\" `+key+`",
	    "`+key+`\nssh-ed25519 AAAAinjected",
	    "not a key"
	  ], "hosts": ["desk"]}
	}}`)
	if err != nil {
		t.Fatal(err)
	}
	got := f.AuthorizedKeys("/nix/store/x-vex/bin/vex")
	want := []string{
		`restrict,pty,command="/nix/store/x-vex/bin/vex serve --as ada" ` + key + ` ada`,
		// The options sam's entry carried are gone; the forced command is ours.
		`restrict,pty,command="/nix/store/x-vex/bin/vex serve --as sam" ` + key + ` sam`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestPermissions(t *testing.T) {
	f, err := load(t, `{"people": {
	  "ada": {"keys": ["`+key+`"], "hosts": ["*"]},
	  "sam": {"keys": ["`+key+`"], "hosts": ["desk"], "users": ["sam"], "email": "sam@home"}
	}}`)
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := f.Person("ada")
	sam, _ := f.Person("sam")
	host := func(n string) fleet.Target { return fleet.Target{Kind: "host", Name: n} }
	user := func(n string) fleet.Target { return fleet.Target{Kind: "user", Name: n} }
	if !ada.Admin() || sam.Admin() {
		t.Error("admin")
	}
	for _, tc := range []struct {
		p    *Person
		t    fleet.Target
		want bool
	}{
		{ada, host("anything"), true}, {ada, user("anyone"), true},
		{sam, host("desk"), true}, {sam, host("server"), false},
		{sam, user("sam"), true}, {sam, user("ada"), false},
	} {
		if got := tc.p.CanEdit(tc.t) == nil; got != tc.want {
			t.Errorf("%s edit %s: got %v", tc.p.Name, tc.t, got)
		}
	}
	if !sam.CanSee("desk") || sam.CanSee("server") || !ada.CanSee("server") {
		t.Error("CanSee")
	}
	if sam.Author() != "sam <sam@home>" || ada.Author() != "ada <ada@vex>" {
		t.Errorf("authors %q %q", sam.Author(), ada.Author())
	}
	if _, err := f.Person("eve"); err == nil {
		t.Error("unknown person accepted")
	}
}

func TestBadNamesAndMissingFile(t *testing.T) {
	if _, err := load(t, `{"people": {"Ada Lovelace": {"keys": [], "hosts": []}}}`); err == nil {
		t.Error("a name that would break the forced command was accepted")
	}
	f, err := Load(t.TempDir())
	if err != nil || len(f.AuthorizedKeys("/vex")) != 0 {
		t.Errorf("no fleet.json should let nobody in: %v", err)
	}
}
