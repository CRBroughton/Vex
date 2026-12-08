package onboard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestWriteHostKey(t *testing.T) {
	for _, tool := range []string{"partx", "sfdisk", "mkfs.ext4", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "sd.img")
	run := func(stdin, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v %s", name, args, err, out)
		}
		return string(out)
	}
	run("", "truncate", "-s", "64M", img)
	// As nixpkgs' sd-image lays it out: firmware, then root.
	run("label: dos\nstart=1M, size=16M, type=b\nstart=17M, type=83, bootable\n", "sfdisk", "--no-reread", "--no-tell-kernel", img)
	// The root file system, as make-ext4-fs leaves it: /boot and /nix, no /etc.
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(root, "boot"), 0o755); err != nil {
		t.Fatal(err)
	}
	run("", "mkfs.ext4", "-q", "-F", "-d", root, "-E", "offset="+itoa(17<<20), img, "40M")

	key := []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nsecret\n-----END OPENSSH PRIVATE KEY-----\n")
	if err := WriteHostKey(img, key, "ssh-ed25519 AAAA pi"); err != nil {
		t.Fatal(err)
	}
	fs := img + "?offset=" + itoa(17<<20)
	stat := run("", "debugfs", "-R", "stat /etc/ssh/ssh_host_ed25519_key", fs)
	if !strings.Contains(stat, "Mode:  0600") || !strings.Contains(stat, "User:     0") {
		t.Fatalf("%s", stat)
	}
	if pub := run("", "debugfs", "-R", "cat /etc/ssh/ssh_host_ed25519_key.pub", fs); !strings.Contains(pub, "ssh-ed25519 AAAA pi\n") {
		t.Fatalf("%q", pub)
	}
	// Again, over the first: a new key replaces it.
	if err := WriteHostKey(img, []byte("other\n"), "ssh-ed25519 BBBB pi"); err != nil {
		t.Fatal(err)
	}
	if got := run("", "debugfs", "-R", "cat /etc/ssh/ssh_host_ed25519_key", fs); !strings.Contains(got, "other") {
		t.Fatalf("%q", got)
	}
	run("", "e2fsck", "-fn", fs)
}

func itoa(n int) string { return strconv.Itoa(n) }
