package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/access"
	"github.com/CRBroughton/vex/cli/internal/hub"
)

func TestKeysForNixSSH(t *testing.T) {
	state := t.TempDir()
	for name, key := range map[string]string{
		"laptop": "ssh-ed25519 AAAALAPTOP root@laptop\n",
		"server": "ssh-ed25519 AAAASERVER\n",
		"bogus":  "command=\"evil\" ssh-ed25519 AAAA\n",
	} {
		dir := filepath.Join(state, "repo", "hosts", name)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "host-key.pub"), []byte(key), 0o644)
	}
	var out, errb strings.Builder
	if code := runKeys([]string{"--state=" + state, "nix-ssh"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	want := "restrict ssh-ed25519 AAAALAPTOP root@laptop\nrestrict ssh-ed25519 AAAASERVER\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	out.Reset()
	runKeys([]string{"--state=" + state, "root"}, &out, &errb)
	if out.String() != "" {
		t.Fatalf("keys for root: %q", out.String())
	}
}

func TestServeImage(t *testing.T) {
	cfg := serveConfig{store: hub.Store{Dir: t.TempDir()}}
	_ = os.MkdirAll(filepath.Dir(cfg.store.ImageFile("pi")), 0o750)
	_ = os.WriteFile(cfg.store.ImageFile("pi"), []byte("zstd image"), 0o640)
	admin := &access.Person{Name: "craig", Hosts: []string{"*"}}
	var out, errb strings.Builder
	if code := serveImage(cfg, admin, []string{"pi"}, &out, &errb); code != 0 || out.String() != "zstd image" {
		t.Fatalf("%d %q %s", code, out.String(), errb.String())
	}
	sam := &access.Person{Name: "sam", Hosts: []string{"laptop"}}
	out.Reset()
	if code := serveImage(cfg, sam, []string{"pi"}, &out, &errb); code == 0 || out.Len() != 0 {
		t.Fatal("sam got pi's host key")
	}
	if code := serveImage(cfg, admin, []string{"../pi"}, &out, &errb); code == 0 {
		t.Fatal("a path, not a name")
	}
	if code := serveImage(cfg, admin, []string{"other"}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "deleted once it reports") {
		t.Fatal(errb.String())
	}
}
