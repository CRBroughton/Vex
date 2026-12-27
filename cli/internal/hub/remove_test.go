package hub

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CRBroughton/vex/cli/internal/onboard"
)

func TestRemoveMachine(t *testing.T) {
	mf := newMachineFleet(t)
	gf, _ := onboard.NewSSHKey("gf")
	added, err := SendMachine(mf.socket, MachineRequest{
		Name: "gf-laptop", NewUser: &NewUser{Name: "gf", Keys: []string{gf.Public}},
		Disk: "/dev/nvme0n1", Probe: laptopProbe(t), Author: "craig <c@f>",
	})
	if err != nil || added.Error != "" {
		t.Fatalf("%v %s", err, added.Error)
	}
	hostKey, _ := onboard.Decrypt(added.HostKey, mf.admin.Private)

	resp, err := SendRemove(mf.socket, RemoveRequest{Name: "gf-laptop", Author: "craig <c@f>"})
	if err != nil || resp.Error != "" {
		t.Fatalf("%v %s", err, resp.Error)
	}
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	for _, p := range []string{"hosts/gf-laptop", "secrets/hosts/gf-laptop.age"} {
		if _, err := os.Stat(filepath.Join(clone, p)); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	if !strings.Contains(resp.Message, "Delete it in the Tailscale admin console") {
		t.Errorf("message: %q", resp.Message)
	}
	if msg := git(t, clone, "log", "-1", "--format=%s %an"); msg != "🔥 chore: remove machine gf-laptop craig" {
		t.Fatalf("commit: %q", msg)
	}
	// The shared secret is re-encrypted without the machine's key.
	enc, _ := os.ReadFile(filepath.Join(clone, "secrets/tailscale-key.age"))
	if _, err := onboard.Decrypt(enc, hostKey); err == nil {
		t.Fatal("the removed machine can still read tailscale-key")
	}
	if got, err := onboard.Decrypt(enc, mf.server.Private); err != nil || string(got) != "tskey-shared" {
		t.Fatalf("the server lost tailscale-key: %q %v", got, err)
	}
	// It leaves fleet.json; the person stays.
	fj, _ := os.ReadFile(filepath.Join(clone, "fleet.json"))
	if strings.Contains(string(fj), "gf-laptop") || !strings.Contains(string(fj), `"gf"`) {
		t.Fatalf("fleet.json: %s", fj)
	}

	for name, want := range map[string]string{"server": "fleet server", "nope": "no machine nope"} {
		r, err := SendRemove(mf.socket, RemoveRequest{Name: name, Author: "craig <c@f>"})
		if err != nil || !r.UserError || !strings.Contains(r.Error, want) {
			t.Errorf("removing %s: %v %+v", name, err, r)
		}
	}
}

func TestReplaceMachine(t *testing.T) {
	mf := newMachineFleet(t)
	req := MachineRequest{Name: "laptop", Users: []string{"craig"}, Disk: "/dev/nvme0n1", Probe: laptopProbe(t), Author: "craig <c@f>"}
	first, err := SendMachine(mf.socket, req)
	if err != nil || first.Error != "" {
		t.Fatalf("%v %s", err, first.Error)
	}
	again, _ := SendMachine(mf.socket, req)
	if !again.UserError || !strings.Contains(again.Error, "--replace") {
		t.Fatalf("a second laptop: %+v", again)
	}
	req.Replace = true
	second, err := SendMachine(mf.socket, req)
	if err != nil || second.Error != "" {
		t.Fatalf("%v %s", err, second.Error)
	}
	// No OAuth client: the old Tailscale device stays, holding the name.
	if !strings.Contains(second.Warning, "laptop-1") || first.Warning != "" {
		t.Errorf("warning: %q (first %q)", second.Warning, first.Warning)
	}
	if second.HostKeyPub == first.HostKeyPub {
		t.Fatal("the replacement kept the old host key")
	}
	clone := filepath.Join(t.TempDir(), "c")
	git(t, ".", "clone", "-q", mf.origin, clone)
	if msg := git(t, clone, "log", "-1", "--format=%s"); msg != "✨ feat: replace machine laptop" {
		t.Fatalf("commit: %q", msg)
	}
	ev := mf.h.Store.Events(5)
	if last := ev[len(ev)-1]; last.Text != fmt.Sprintf("craig: replaced machine laptop (%.7s)", git(t, clone, "rev-parse", "HEAD")) {
		t.Fatalf("feed: %q", last.Text)
	}
	pub, _ := os.ReadFile(filepath.Join(clone, "hosts/laptop/host-key.pub"))
	if strings.TrimSpace(string(pub)) != second.HostKeyPub {
		t.Fatal("hosts/laptop/host-key.pub is not the new key")
	}
	oldKey, _ := onboard.Decrypt(first.HostKey, mf.admin.Private)
	enc, _ := os.ReadFile(filepath.Join(clone, "secrets/tailscale-key.age"))
	if _, err := onboard.Decrypt(enc, oldKey); err == nil {
		t.Fatal("the old laptop can still read tailscale-key")
	}
}

func TestDeleteDevices(t *testing.T) {
	var deleted []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/oauth/token":
			_, _ = io.WriteString(w, `{"access_token": "tok"}`)
		case r.URL.Path == "/api/v2/tailnet/-/devices" && r.Header.Get("Authorization") == "Bearer tok":
			_, _ = io.WriteString(w, `{"devices": [{"id": "1", "hostname": "laptop"}, {"id": "2", "hostname": "server"}, {"id": "3", "hostname": "laptop"}]}`)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v2/device/"):
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v2/device/"))
		default:
			http.Error(w, `{"message": "no"}`, http.StatusForbidden)
		}
	}))
	defer api.Close()
	old := onboard.TailscaleAPI
	onboard.TailscaleAPI = api.URL
	defer func() { onboard.TailscaleAPI = old }()
	n, err := onboard.DeleteDevices(nil, onboard.OAuthClient{ID: "id", Secret: "s"}, "laptop")
	if err != nil || n != 2 || strings.Join(deleted, ",") != "1,3" {
		t.Fatalf("%d %v %v", n, err, deleted)
	}
}

func TestJoinProgress(t *testing.T) {
	mf := newMachineFleet(t)
	if r, err := SendProgress(mf.socket, ProgressRequest{Name: "laptop", Step: "Install NixOS", Author: "craig <c@f>"}); err != nil || r.Error != "" {
		t.Fatalf("%v %+v", err, r)
	}
	p := mf.h.Store.Progress()["laptop"]
	if p.Step != "Install NixOS" || p.Failed || p.Time.IsZero() {
		t.Fatalf("%+v", p)
	}
	ev := mf.h.Store.Events(10)
	if last := ev[len(ev)-1]; last.Host != "laptop" || last.Text != "joining: Install NixOS" {
		t.Fatalf("event: %+v", last)
	}
	for _, bad := range []ProgressRequest{{Name: "../x", Step: "a"}, {Name: "laptop", Step: "two\nlines"}} {
		if r, _ := SendProgress(mf.socket, bad); !r.UserError {
			t.Errorf("%+v accepted", bad)
		}
	}
}
