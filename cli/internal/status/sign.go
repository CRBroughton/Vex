package status

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"

	"golang.org/x/crypto/ssh"
)

// Reports are signed with the machine's SSH host key; the hub checks the
// signature against hosts/<name>/host-key.pub in the fleet repo, so no
// machine (or anything else on the tailnet) can report for another.

// domain separates these signatures from any other use of a host key.
const domain = "vex-report-v1\n"

// Signer signs reports with a host key.
type Signer struct{ s ssh.Signer }

// LoadSigner reads an OpenSSH private key, e.g. /etc/ssh/ssh_host_ed25519_key.
func LoadSigner(path string) (*Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &Signer{s}, nil
}

// actionsDomain separates the hub's signed actions from reports: the
// server reports with the same host key it signs actions with.
const actionsDomain = "vex-actions-v1\n"

// NewSigner reads an OpenSSH private key from memory.
func NewSigner(pem []byte) (*Signer, error) {
	s, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return nil, err
	}
	return &Signer{s}, nil
}

// Sign returns the signature of body, for the X-Vex-Signature header.
func (s *Signer) Sign(body []byte) (string, error) { return s.sign(domain, body) }

// SignActions signs the hub's actions for a machine.
func (s *Signer) SignActions(body []byte) (string, error) { return s.sign(actionsDomain, body) }

func (s *Signer) sign(domain string, body []byte) (string, error) {
	sig, err := s.s.Sign(rand.Reader, append([]byte(domain), body...))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ssh.Marshal(sig)), nil
}

// Verify checks a signature from Sign against an authorized_keys-format
// public key (the contents of host-key.pub).
func Verify(pubKey []byte, body []byte, signature string) error {
	return verify(domain, pubKey, body, signature)
}

// VerifyActions checks the hub's signature on actions.
func VerifyActions(pubKey []byte, body []byte, signature string) error {
	return verify(actionsDomain, pubKey, body, signature)
}

func verify(domain string, pubKey []byte, body []byte, signature string) error {
	pub, _, _, _, err := ssh.ParseAuthorizedKey(pubKey)
	if err != nil {
		return fmt.Errorf("host key: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(raw, &sig); err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	return pub.Verify(append([]byte(domain), body...), &sig)
}
