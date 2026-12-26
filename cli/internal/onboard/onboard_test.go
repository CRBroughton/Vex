package onboard

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHKeys(t *testing.T) {
	k, err := NewSSHKey("root@laptop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(k.Public, "ssh-ed25519 ") || len(strings.Fields(k.Public)) != 2 {
		t.Fatalf("public key: %q", k.Public)
	}
	if !strings.Contains(string(k.Private), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("private key is not OpenSSH PEM:\n%s", k.Private)
	}
	pub, err := PublicOf(k.Private)
	if err != nil {
		t.Fatal(err)
	}
	if keyOnly(pub) != keyOnly(k.Public) {
		t.Fatalf("PublicOf = %q, want %q", pub, k.Public)
	}
}

func TestCacheKeyIsNixFormat(t *testing.T) {
	secret, public, err := NewCacheKey("fleet-cache-1")
	if err != nil {
		t.Fatal(err)
	}
	name, s, _ := strings.Cut(secret, ":")
	pname, p, _ := strings.Cut(public, ":")
	if name != "fleet-cache-1" || pname != name {
		t.Fatalf("names: %q %q", name, pname)
	}
	sb, err1 := base64.StdEncoding.DecodeString(s)
	pb, err2 := base64.StdEncoding.DecodeString(p)
	if err1 != nil || err2 != nil || len(sb) != ed25519.PrivateKeySize || len(pb) != ed25519.PublicKeySize {
		t.Fatalf("sizes: %d %d (%v %v)", len(sb), len(pb), err1, err2)
	}
	if !ed25519.PrivateKey(sb).Public().(ed25519.PublicKey).Equal(ed25519.PublicKey(pb)) {
		t.Fatal("public key does not belong to the secret key")
	}
}

func TestEncryptForEachRecipient(t *testing.T) {
	a, _ := NewSSHKey("a")
	b, _ := NewSSHKey("b")
	c, _ := NewSSHKey("c")
	enc, err := Encrypt([]byte("tskey-123"), []string{a.Public, b.Public})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(enc), "-----BEGIN") {
		t.Fatal("armored; agenix writes binary age files")
	}
	for _, k := range []SSHKey{a, b} {
		got, err := Decrypt(enc, k.Private)
		if err != nil || string(got) != "tskey-123" {
			t.Fatalf("%s: %q %v", k.Public, got, err)
		}
	}
	if _, err := Decrypt(enc, c.Private); err == nil {
		t.Fatal("someone else opened it")
	}
	if _, err := Encrypt([]byte("x"), nil); err == nil {
		t.Fatal("encrypted to no one")
	}
	if _, err := Encrypt([]byte("x"), []string{"not a key"}); err == nil {
		t.Fatal("accepted a bad recipient")
	}
}

func TestRekeyAddsTheNewMachine(t *testing.T) {
	admin, _ := NewSSHKey("admin")
	server, _ := NewSSHKey("server")
	laptop, _ := NewSSHKey("laptop")
	dir := t.TempDir()
	write := func(f string, data []byte) {
		p := filepath.Join(dir, "secrets", f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old, _ := Encrypt([]byte("shared"), []string{admin.Public, server.Public})
	write("tailscale-key.age", old)
	serverOnly, _ := Encrypt([]byte("cache"), []string{admin.Public, server.Public})
	write("cache-key.age", serverOnly)

	r := Recipients{
		"tailscale-key.age": {admin.Public, server.Public, laptop.Public + " root@laptop"},
		"cache-key.age":     {admin.Public, server.Public},
		"missing.age":       {admin.Public, laptop.Public},
	}
	files := r.For(laptop.Public)
	if strings.Join(files, ",") != "missing.age,tailscale-key.age" {
		t.Fatalf("For(laptop) = %v", files)
	}
	done, err := Rekey(dir, r, server.Private, files)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(done, ",") != filepath.Join("secrets", "tailscale-key.age") {
		t.Fatalf("rekeyed %v (a missing file is skipped)", done)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "secrets", "tailscale-key.age"))
	if got, err := Decrypt(data, laptop.Private); err != nil || string(got) != "shared" {
		t.Fatalf("laptop cannot open the shared secret: %q %v", got, err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "secrets", "cache-key.age"))
	if _, err := Decrypt(data, laptop.Private); err == nil {
		t.Fatal("the laptop can open a secret it is not a recipient of")
	}
	if _, err := Rekey(dir, r, laptop.Private, []string{"cache-key.age"}); err == nil {
		t.Fatal("rekeyed with a key that cannot open the secret")
	}
}

func TestReadRecipients(t *testing.T) {
	old := Evaluator
	defer func() { Evaluator = old }()
	Evaluator = func(string) ([]byte, error) {
		return []byte(`{"cache-key.age": ["ssh-ed25519 AAAA s"], "hosts/x.age": ["ssh-ed25519 BBBB a"]}`), nil
	}
	r, err := ReadRecipients("/nowhere")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Files(), ",") != "cache-key.age,hosts/x.age" {
		t.Fatalf("files: %v", r.Files())
	}
}

const probeOut = `boot=uefi
arch=x86_64
cpus=8
memory=16
disk=/dev/nvme0n1 512110190592
disk=/dev/sda 4000787030016
parts=/dev/nvme0n1 3
parts=/dev/sda 0
battery=yes
os=Ubuntu 24.04 LTS
iface=wlan0
gateway=192.168.1.1
addr=192.168.1.40/24
dhcp=yes
`

func TestParseProbe(t *testing.T) {
	p, err := ParseProbe(probeOut)
	if err != nil {
		t.Fatal(err)
	}
	if !p.UEFI || p.System() != "x86_64-linux" || p.CPUs != 8 || p.Memory != 16 || !p.Battery || p.NixOS || !p.DHCP {
		t.Fatalf("%+v", p)
	}
	if len(p.Disks) != 2 || p.Disks[0].Partitions != 3 || p.Disks[1].Partitions != 0 {
		t.Fatalf("disks: %+v", p.Disks)
	}
	if p.Disks[0].Size() != "512 GB" || p.Disks[1].Size() != "4.0 TB" {
		t.Fatalf("sizes: %s %s", p.Disks[0].Size(), p.Disks[1].Size())
	}
	if _, err := ParseProbe("bash: lsblk: command not found\n"); err == nil {
		t.Fatal("parsed garbage")
	}
	if _, err := ParseProbe("arch=x86_64\n"); err == nil {
		t.Fatal("no disks, no error")
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"laptop", "pc-2", "a"} {
		if CheckName(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "Laptop", "2pc", "my_pc", "../x", "a b", strings.Repeat("a", 64)} {
		if CheckName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMachineFiles(t *testing.T) {
	p, _ := ParseProbe(probeOut)
	m := NewMachine{Name: "laptop", Users: []string{"craig"}, Disk: "/dev/nvme0n1", Probe: p,
		TailscaleKey: "hosts/laptop-tailscale", StateVersion: "25.05"}
	var doc map[string]any
	if err := json.Unmarshal(m.VexJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["host"] != "laptop" || doc["system"] != "x86_64-linux" || doc["stateVersion"] != "25.05" {
		t.Fatalf("vex.json: %v", doc)
	}
	disk := string(m.DiskNix())
	for _, want := range []string{`device = "/dev/nvme0n1"`, `type = "EF00"`, `size = "100%"`} {
		if !strings.Contains(disk, want) {
			t.Errorf("disk.nix lacks %s:\n%s", want, disk)
		}
	}
	extra := string(m.ExtraNix())
	for _, want := range []string{"systemd-boot.enable = true", "secrets/hosts/laptop-tailscale.age", "admins.nix"} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra.nix lacks %s:\n%s", want, extra)
		}
	}
	if strings.Contains(extra, "defaultGateway") {
		t.Error("a DHCP machine got a static address")
	}

	// A BIOS server with a static address (a VPS).
	// No Tailscale in the fleet: no key to read.
	m.TailscaleKey = ""
	if extra := string(m.ExtraNix()); strings.Contains(extra, "tailscale") {
		t.Errorf("extra.nix without Tailscale:\n%s", extra)
	}

	// On Wi-Fi a fixed address is never written, even if it looks static.
	m.Probe.DHCP, m.Probe.Addr, m.Probe.Iface = false, "192.168.1.5/24", "wlp0s20f3"
	if extra := string(m.ExtraNix()); strings.Contains(extra, "networkmanager.enable = false") {
		t.Errorf("Wi-Fi laptop got a static address:\n%s", extra)
	}

	m.Probe.UEFI, m.Probe.DHCP, m.Probe.Addr, m.Probe.Gateway, m.Probe.Iface = false, false, "203.0.113.7/20", "203.0.113.1", "eth0"
	if disk := string(m.DiskNix()); !strings.Contains(disk, `type = "EF02"`) || strings.Contains(disk, "EF00") {
		t.Errorf("BIOS disk.nix:\n%s", disk)
	}
	extra = string(m.ExtraNix())
	for _, want := range []string{"grub.enable = true", `address = "203.0.113.7"`, "prefixLength = 20", `defaultGateway = "203.0.113.1"`} {
		if !strings.Contains(extra, want) {
			t.Errorf("static extra.nix lacks %s:\n%s", want, extra)
		}
	}
}

func TestMintAuthKey(t *testing.T) {
	var asked map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != "id1" || r.Form.Get("client_secret") != "sec" {
				w.WriteHeader(401)
				_, _ = io.WriteString(w, `{"message": "bad client"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token": "tok"}`)
		case "/api/v2/tailnet/-/keys":
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&asked)
			_, _ = io.WriteString(w, `{"key": "tskey-auth-xyz"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	old := TailscaleAPI
	TailscaleAPI = srv.URL
	defer func() { TailscaleAPI = old }()

	oc, err := ParseOAuthClient(" id1:sec\n")
	if err != nil {
		t.Fatal(err)
	}
	key, err := MintAuthKey(srv.Client(), oc, "vex: laptop")
	if err != nil || key != "tskey-auth-xyz" {
		t.Fatalf("%q %v", key, err)
	}
	create := asked["capabilities"].(map[string]any)["devices"].(map[string]any)["create"].(map[string]any)
	if create["reusable"] != false || create["preauthorized"] != true || create["tags"].([]any)[0] != FleetTag {
		t.Fatalf("asked for %v", create)
	}
	if _, err := MintAuthKey(srv.Client(), OAuthClient{"id1", "wrong"}, "x"); err == nil || !strings.Contains(err.Error(), "bad client") {
		t.Fatalf("bad client: %v", err)
	}
	if _, err := ParseOAuthClient("nocolon"); err == nil {
		t.Fatal("accepted a client with no secret")
	}
}

func TestACLPolicyIsValidHuJSON(t *testing.T) {
	pol := ACLPolicy("you@example.com", "server")
	// Strip // comments (HuJSON) and check the rest is JSON.
	var lines []string
	for _, l := range strings.Split(pol, "\n") {
		if i := strings.Index(l, "//"); i >= 0 {
			l = l[:i]
		}
		lines = append(lines, l)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &v); err != nil {
		t.Fatalf("%v\n%s", err, pol)
	}
	if v["tagOwners"].(map[string]any)[FleetTag] == nil {
		t.Fatal("no tag owner for tag:fleet")
	}
}

// The age CLI (what agenix runs) opens what Encrypt writes, and Decrypt
// opens what the CLI writes.
func TestAgeCLIInterop(t *testing.T) {
	agePath, err := exec.LookPath("age")
	if err != nil {
		t.Skip("no age on PATH")
	}
	dir := t.TempDir()
	k, _ := NewSSHKey("x")
	keyFile := filepath.Join(dir, "id")
	if err := os.WriteFile(keyFile, k.Private, 0o600); err != nil {
		t.Fatal(err)
	}
	enc, _ := Encrypt([]byte("ours"), []string{k.Public})
	encFile := filepath.Join(dir, "ours.age")
	_ = os.WriteFile(encFile, enc, 0o644)
	out, err := exec.Command(agePath, "-d", "-i", keyFile, encFile).CombinedOutput()
	if err != nil || string(out) != "ours" {
		t.Fatalf("age -d: %q %v", out, err)
	}
	cmd := exec.Command(agePath, "-r", k.Public)
	cmd.Stdin = strings.NewReader("theirs")
	theirs, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Decrypt(theirs, k.Private); err != nil || string(got) != "theirs" {
		t.Fatalf("Decrypt: %q %v", got, err)
	}
}
