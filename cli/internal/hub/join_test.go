package hub

import (
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func joinHub(t *testing.T, ssh string) (*Hub, *[]string) {
	dir := t.TempDir()
	var ran []string
	h := &Hub{Store: Store{Dir: dir}, Log: log.New(io.Discard, "", 0), Name: "server"}
	h.Command = func(name string, args ...string) *exec.Cmd {
		ran = append(ran, name+" "+strings.Join(args, " "))
		switch name {
		case "ssh-keygen":
			if i := slices.Index(args, "-f"); i >= 0 {
				_ = os.WriteFile(args[i+1], []byte("PRIVATE"), 0o600)
				_ = os.WriteFile(args[i+1]+".pub", []byte("ssh-ed25519 AAAAINSTALL vex-install@server\n"), 0o644)
			}
			return exec.Command("true")
		case "ssh":
			return exec.Command("sh", "-c", ssh)
		}
		return exec.Command(name, args...)
	}
	return h, &ran
}

func TestProbeMachine(t *testing.T) {
	h, ran := joinHub(t, `cat >/dev/null; printf 'boot=uefi\narch=x86_64\ncpus=4\nmemory=8\ndisk=/dev/vda 85899345920\nos=Ubuntu 24.04\n'`)
	resp, err := h.ProbeMachine(ProbeRequest{Target: "root@203.0.113.24"})
	if err != nil || resp.Error != "" || resp.Probe.CPUs != 4 || resp.Probe.Disks[0].Device != "/dev/vda" {
		t.Fatalf("%v %+v", err, resp)
	}
	if pub, _ := h.Store.InstallKeyPub(); pub != "ssh-ed25519 AAAAINSTALL vex-install@server" {
		t.Fatalf("install key: %q", pub)
	}
	// The old host key of the address goes; the new one is trusted once.
	all := strings.Join(*ran, "\n")
	for _, want := range []string{"ssh-keygen -R 203.0.113.24", "-i " + h.Store.InstallKey(), "StrictHostKeyChecking=accept-new", "root@203.0.113.24 bash -s"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}

	h, _ = joinHub(t, `cat >/dev/null; echo 'root@203.0.113.24: Permission denied (publickey).' >&2; exit 255`)
	if resp, err := h.ProbeMachine(ProbeRequest{Target: "203.0.113.24"}); err != nil || !resp.NoAccess {
		t.Fatalf("refused: %v %+v", err, resp)
	}
	if _, err := h.ProbeMachine(ProbeRequest{Target: "-oProxyCommand=x"}); err == nil {
		t.Fatal("an option was taken for a host")
	}
}

func TestStartJoin(t *testing.T) {
	h, _ := joinHub(t, "")
	argsFile := filepath.Join(t.TempDir(), "args")
	h.Exe = filepath.Join(t.TempDir(), "vex")
	_ = os.WriteFile(h.Exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+argsFile+"\necho installing\nexit 3\n"), 0o755)
	req := JoinRequest{Target: "203.0.113.24", Name: "desk", User: "ada", Kind: "desktop", Disk: "/dev/vda", Replace: true, Person: "craig", Author: "craig <c@f>"}
	for _, bad := range []JoinRequest{
		{Target: "203.0.113.24", Name: "Desk!", User: "ada", Kind: "desktop", Disk: "/dev/vda", Person: "craig"},
		{Target: "203.0.113.24", Name: "desk", User: "ada", Kind: "desktop", Disk: "/dev/vda; rm -rf /", Person: "craig"},
		{Target: "203.0.113.24", Name: "desk", User: "--x", Kind: "desktop", Disk: "/dev/vda", Person: "craig"},
	} {
		if err := h.StartJoin(bad); err == nil {
			t.Errorf("started %+v", bad)
		}
	}
	if err := h.StartJoin(req); err != nil {
		t.Fatal(err)
	}
	var st JoinState
	var out []string
	for range 100 {
		st, out, _ = h.Store.Join("desk", 10)
		if st.Finished {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !st.Finished || !strings.Contains(st.Error, "exit status 3") {
		t.Fatalf("a join that died: %+v", st)
	}
	if len(out) != 1 || out[0] != "installing" {
		t.Fatalf("log: %q", out)
	}
	args, _ := os.ReadFile(argsFile)
	for _, want := range []string{"join", "root@203.0.113.24", "--local=craig", "--name=desk", "--user=ada", "--kind=desktop",
		"--disk=/dev/vda", "--wipe=desk", "--replace", "--identity=" + h.Store.InstallKey(), "--server-name=server",
		"--state-file=" + h.Store.JoinStateFile("desk"), "--repo-dir=" + h.Store.RepoDir()} {
		if !slices.Contains(strings.Split(strings.TrimSpace(string(args)), "\n"), want) {
			t.Errorf("no %q in %s", want, args)
		}
	}
	// Done, it can be started again.
	h.joinMu.Lock()
	running := h.joins["desk"]
	h.joinMu.Unlock()
	if running {
		t.Fatal("still marked running")
	}
}
