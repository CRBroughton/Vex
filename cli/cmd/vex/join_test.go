package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CRBroughton/vex/cli/internal/hub"
	"github.com/CRBroughton/vex/cli/internal/onboard"
)

// fakeJoin plays the fleet server, the target machine, git and the
// installer for vex join.
type fakeJoin struct {
	t        *testing.T
	admin    onboard.SSHKey
	probe    string
	asked    hub.MachineRequest
	hardware string
	ran      []string
	whoami   string
	refuse   string // an error the server gives for machine new
}

func (f *fakeJoin) Run(stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	switch {
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server whoami"):
		return []byte(f.whoami), nil
	case name == "ssh" && strings.HasSuffix(cmd, "root@10.0.0.9 bash -s"):
		if string(stdin) != onboard.ProbeScript {
			f.t.Error("the probe script was not sent")
		}
		return []byte(f.probe), nil
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server machine new"):
		if err := json.Unmarshal(stdin, &f.asked); err != nil {
			f.t.Fatal(err)
		}
		if f.refuse != "" {
			return json.Marshal(hub.MachineResponse{Error: f.refuse, UserError: true})
		}
		key, _ := onboard.NewSSHKey("root@" + f.asked.Name)
		enc, _ := onboard.Encrypt(key.Private, []string{f.admin.Public})
		return json.Marshal(hub.MachineResponse{Rev: "abc1234def", HostKeyPub: key.Public, HostKey: enc,
			Tailscale: "a single-use key for " + f.asked.Name, Repo: "git@example.com:fleet.git"})
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server machine hardware"):
		var hr hub.HardwareRequest
		_ = json.Unmarshal(stdin, &hr)
		f.hardware = hr.Content
		return json.Marshal(hub.EditResponse{Rev: "fff0000"})
	case name == "ssh" && strings.HasSuffix(cmd, "vex@server status"):
		return []byte("fleet  abc1234 add machine\n\n● " + f.asked.Name + "  abc1234  just now  up to date\n"), nil
	case name == "git" && args[0] == "clone":
		return nil, os.MkdirAll(filepath.Join(args[len(args)-1], "hosts", f.asked.Name), 0o755)
	}
	return nil, fmt.Errorf("unexpected: %s", cmd)
}

func (f *fakeJoin) Stream(name string, args ...string) error {
	cmd := name + " " + strings.Join(args, " ")
	f.ran = append(f.ran, cmd)
	if !strings.Contains(cmd, "nixos-anywhere") {
		return errors.New("unexpected: " + cmd)
	}
	for i, a := range args {
		if a == "--extra-files" {
			key, err := os.ReadFile(filepath.Join(args[i+1], "etc/ssh/ssh_host_ed25519_key"))
			if err != nil || !strings.Contains(string(key), "OPENSSH PRIVATE KEY") {
				f.t.Errorf("no host key in --extra-files: %v", err)
			}
		}
		if a == "nixos-generate-config" {
			_ = os.WriteFile(args[i+1], []byte("{ hardware }"), 0o644)
		}
	}
	return nil
}

func newFakeJoin(t *testing.T) (*fakeJoin, string) {
	t.Setenv("HOME", t.TempDir())
	_ = os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".ssh"), 0o700)
	admin, _ := onboard.NewSSHKey("me")
	idFile := filepath.Join(t.TempDir(), "id_ed25519")
	_ = os.WriteFile(idFile, admin.Private, 0o600)
	return &fakeJoin{t: t, admin: admin, whoami: "craig; may change everything (admin)\n",
		probe: "boot=uefi\narch=x86_64\ncpus=8\nmemory=16\ndisk=/dev/nvme0n1 512110190592\nparts=/dev/nvme0n1 2\nbattery=yes\nos=Ubuntu 24.04\n"}, idFile
}

func joinWith(f *fakeJoin, id, answers string, flags map[string]string) (string, error) {
	var out strings.Builder
	if flags == nil {
		flags = map[string]string{}
	}
	j := joiner{run: f, ask: asker{in: bufio.NewReader(strings.NewReader(answers)), out: &out, tty: answers != ""},
		out: &out, server: "vex@server", target: "root@10.0.0.9", identity: id, flags: flags, wait: time.Second}
	err := j.join()
	return out.String(), err
}

func TestJoinAsks(t *testing.T) {
	f, id := newFakeJoin(t)
	// name, user, kind (default laptop: it has a battery), disk (only one), wipe confirmation
	out, err := joinWith(f, id, "laptop\ncraig\n\n\nlaptop\n", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f.asked.Name != "laptop" || strings.Join(f.asked.Users, ",") != "craig" || f.asked.Disk != "/dev/nvme0n1" ||
		string(f.asked.Modules) != `{"desktop":{}}` || !f.asked.Probe.Battery {
		t.Fatalf("asked the server for %+v", f.asked)
	}
	if f.hardware != "{ hardware }" {
		t.Fatalf("hardware.nix sent: %q", f.hardware)
	}
	for _, want := range []string{"Ubuntu 24.04", "512 GB", "WIPES /dev/nvme0n1", "single-use key for laptop", "is up to date and reporting"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	known, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh/known_hosts"))
	if !strings.HasPrefix(string(known), "10.0.0.9 ssh-ed25519 ") {
		t.Fatalf("known_hosts: %q", known)
	}
}

func TestJoinWithFlagsNoTerminal(t *testing.T) {
	f, id := newFakeJoin(t)
	out, err := joinWith(f, id, "", map[string]string{"name": "box", "user": "none", "kind": "server", "disk": "/dev/nvme0n1", "wipe": "box"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.asked.Users) != 0 || string(f.asked.Modules) != `{}` {
		t.Fatalf("%+v", f.asked)
	}
}

func TestJoinStops(t *testing.T) {
	cases := []struct {
		name, answers string
		flags         map[string]string
		setup         func(f *fakeJoin)
		want          string
	}{
		{"not admin", "", nil, func(f *fakeJoin) { f.whoami = "sam; may change hosts client\n" }, "needs an admin"},
		{"no name flag", "", nil, nil, "--name is needed"},
		{"bad name", "Laptop!\n", nil, nil, "lowercase letters"},
		{"wipe not confirmed", "laptop\ncraig\n\n\nno\n", nil, nil, "not confirmed"},
		{"keep needs nixos", "laptop\ncraig\n\n\n", map[string]string{"keep": ""}, nil, "already runs NixOS"},
		{"server refuses", "laptop\ncraig\n\n\nlaptop\n", nil, func(f *fakeJoin) { f.refuse = "hosts/laptop already exists" }, "hosts/laptop already exists"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, id := newFakeJoin(t)
			if c.setup != nil {
				c.setup(f)
			}
			_, err := joinWith(f, id, c.answers, c.flags)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			for _, r := range f.ran {
				if strings.Contains(r, "nixos-anywhere") {
					t.Fatal("installed anyway")
				}
			}
		})
	}
}
