package onboard

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Recipients maps each secret of a fleet repo (a path under secrets/, e.g.
// "tailscale-key.age") to the SSH public keys that can open it, from the
// repo's secrets/secrets.nix: the same rules agenix uses.
type Recipients map[string][]string

// Evaluator evaluates a fleet's secrets/secrets.nix; tests swap it out.
var Evaluator = func(fleetDir string) ([]byte, error) {
	cmd := exec.Command("nix", "--extra-experimental-features", "nix-command",
		"eval", "--json", "--file", filepath.Join(fleetDir, "secrets", "secrets.nix"),
		"--apply", "builtins.mapAttrs (_: v: v.publicKeys)")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("nix eval secrets/secrets.nix: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("nix eval secrets/secrets.nix: %w", err)
	}
	return out, nil
}

// ReadRecipients evaluates secrets/secrets.nix of the fleet in fleetDir.
func ReadRecipients(fleetDir string) (Recipients, error) {
	out, err := Evaluator(fleetDir)
	if err != nil {
		return nil, err
	}
	var r Recipients
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("secrets/secrets.nix: %w", err)
	}
	return r, nil
}

// Files returns the secrets, sorted.
func (r Recipients) Files() []string {
	var out []string
	for f := range r {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// For returns the secrets a key can open.
func (r Recipients) For(key string) []string {
	key = keyOnly(key)
	var out []string
	for _, f := range r.Files() {
		for _, k := range r[f] {
			if keyOnly(k) == key {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// keyOnly drops a public key's comment: "ssh-ed25519 AAAA… me@x" → "ssh-ed25519 AAAA…".
func keyOnly(k string) string {
	f := strings.Fields(k)
	if len(f) >= 2 {
		return f[0] + " " + f[1]
	}
	return strings.TrimSpace(k)
}

// Rekey re-encrypts secrets to their current recipients, opening each with
// identity (an OpenSSH private key that is one of their old recipients,
// e.g. the server's host key). Only the files named are touched; a file
// that does not exist yet is skipped. It is how a new machine becomes able
// to read the secrets every machine shares.
func Rekey(fleetDir string, r Recipients, identity []byte, files []string) ([]string, error) {
	var done []string
	for _, f := range files {
		path := filepath.Join(fleetDir, "secrets", f)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return done, err
		}
		plain, err := Decrypt(data, identity)
		if err != nil {
			return done, fmt.Errorf("secrets/%s: cannot open it to re-encrypt (%v); an admin can run `just rekey`", f, err)
		}
		enc, err := Encrypt(plain, r[f])
		if err != nil {
			return done, fmt.Errorf("secrets/%s: %w", f, err)
		}
		if err := writeFile(path, enc, 0o644); err != nil {
			return done, err
		}
		done = append(done, filepath.Join("secrets", f))
	}
	return done, nil
}

// writeFile writes atomically: a temp file, renamed over path.
func writeFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
