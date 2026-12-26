package onboard

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// WriteHostKey puts a machine's SSH host key into its SD card image, in
// /etc/ssh of the root partition (the second), without mounting it. The
// key is the machine's identity (agenix opens its secrets with it), so it
// goes into the image file, never into the Nix store. Needs partx
// (util-linux) and debugfs (e2fsprogs).
func WriteHostKey(img string, key []byte, pub string) error {
	out, err := exec.Command("partx", "-g", "-b", "-o", "START", "--nr", "2", img).Output()
	if err != nil {
		return fmt.Errorf("reading the image's partitions: %v", err)
	}
	start, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return fmt.Errorf("the image has no root partition: %q", out)
	}
	fs := fmt.Sprintf("%s?offset=%d", img, start*512)

	tmp, err := os.MkdirTemp("", "vex-image-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	keyFile, pubFile := filepath.Join(tmp, "key"), filepath.Join(tmp, "key.pub")
	if err := os.WriteFile(keyFile, key, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(pubFile, []byte(strings.TrimSpace(pub)+"\n"), 0o644); err != nil {
		return err
	}
	// Only what is missing is made, and only what is there removed:
	// debugfs's mkdir of a directory that exists breaks the file system.
	exists := func(path string) bool {
		out, err := exec.Command("debugfs", "-R", "stat "+path, fs).CombinedOutput()
		return err == nil && strings.Contains(string(out), "Inode:")
	}
	const k = "/etc/ssh/ssh_host_ed25519_key"
	var cmds []string
	for _, d := range []string{"/etc", "/etc/ssh"} {
		if !exists(d) {
			cmds = append(cmds, "mkdir "+d, "sif "+d+" mode 040755", "sif "+d+" uid 0", "sif "+d+" gid 0")
		}
	}
	for _, f := range []struct{ src, dst, mode string }{{keyFile, k, "0100600"}, {pubFile, k + ".pub", "0100644"}} {
		if exists(f.dst) {
			cmds = append(cmds, "rm "+f.dst)
		}
		cmds = append(cmds, "write "+f.src+" "+f.dst, "sif "+f.dst+" mode "+f.mode, "sif "+f.dst+" uid 0", "sif "+f.dst+" gid 0")
	}
	cmdFile := filepath.Join(tmp, "cmds")
	if err := os.WriteFile(cmdFile, []byte(strings.Join(cmds, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if out, err := exec.Command("debugfs", "-w", "-f", cmdFile, fs).CombinedOutput(); err != nil {
		return fmt.Errorf("writing the host key into the image: %v %s", err, out)
	}
	// debugfs carries on past a failed command: read the key back.
	got, err := exec.Command("debugfs", "-R", "cat "+k, fs).Output()
	if err != nil || string(got) != string(key) {
		return fmt.Errorf("the host key did not land in the image's root partition")
	}
	return nil
}
