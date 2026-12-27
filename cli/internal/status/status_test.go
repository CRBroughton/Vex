package status

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testdata/comin-status.json is real `comin status --json` output (comin
// 0.14) from a fleet machine just after a push-to-deploy.
func TestParseComin(t *testing.T) {
	data, err := os.ReadFile("testdata/comin-status.json")
	if err != nil {
		t.Fatal(err)
	}
	c, history, reboot, err := ParseComin(data)
	if err != nil {
		t.Fatal(err)
	}
	const rev = "95fd700452d08de3158a55a3c66e9388ea4fe25f"
	checks := map[string][2]string{
		"branch":        {c.Branch, "built/vex-client"},
		"fetched":       {c.Fetched, rev},
		"gen commit":    {c.Generation.Commit, rev},
		"gen message":   {c.Generation.Message, "✨ feat: update vex; loop test on vex-client"},
		"eval":          {c.Generation.EvalStatus, "evaluated"},
		"build":         {c.Generation.BuildStatus, "built"},
		"deploy":        {c.Deployment.Status, "done"},
		"deploy op":     {c.Deployment.Operation, "switch"},
		"deploy commit": {c.Deployment.Commit, rev},
	}
	for name, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s: got %q want %q", name, v[0], v[1])
		}
	}
	if c.FetchedAt.IsZero() || c.Deployment.EndedAt.IsZero() {
		t.Error("timestamps not parsed")
	}
	if reboot || c.Deploying || c.Suspended {
		t.Error("flags wrong")
	}
	if len(history) == 0 || history[0].Commit != rev {
		t.Fatalf("history should start with the newest deployment, got %+v", history)
	}
	if len(history) > 10 {
		t.Error("history not capped")
	}
}

func TestParseCominLog(t *testing.T) {
	data, err := os.ReadFile("testdata/comin-journal.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := ParseCominLog(data)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"21:22:01 manager: a generation is evaluating for commit 95fd700452d08de3158a55a3c66e9388ea4fe25f",
		"switch-to-configuration switch'",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "time=") || strings.Contains(joined, "store: ") {
		t.Errorf("not shortened:\n%s", joined)
	}
	got := ParseCominLog([]byte(`time="2026-12-06T21:18:23Z" level=error msg="deployer: \"switch\" failed"` + "\n"))
	if len(got) != 1 || got[0] != `21:18:23 ERROR deployer: "switch" failed` {
		t.Errorf("error line: %q", got)
	}
}

func TestParseFailedUnits(t *testing.T) {
	got := ParseFailedUnits([]byte("vex-build-fleet.service loaded failed failed Build every fleet host\nfoo.mount loaded failed failed Foo\n"))
	if strings.Join(got, ",") != "vex-build-fleet.service,foo.mount" {
		t.Fatalf("got %v", got)
	}
}

func hostKey(t *testing.T) (privPath string, pub []byte) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	privPath = filepath.Join(t.TempDir(), "ssh_host_ed25519_key")
	if err := os.WriteFile(privPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatal(err)
	}
	return privPath, ssh.MarshalAuthorizedKey(sshPub)
}

func TestSignVerify(t *testing.T) {
	privPath, pub := hostKey(t)
	_, otherPub := hostKey(t)
	s, err := LoadSigner(privPath)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"host":"desk"}`)
	sig, err := s.Sign(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, body, sig); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if Verify(pub, []byte(`{"host":"other"}`), sig) == nil {
		t.Error("tampered body accepted")
	}
	if Verify(otherPub, body, sig) == nil {
		t.Error("another host's key accepted")
	}
	if Verify(pub, body, "not base64!") == nil {
		t.Error("garbage signature accepted")
	}
}
