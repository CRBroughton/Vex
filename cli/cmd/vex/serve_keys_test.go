package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
