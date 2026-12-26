// Package onboard holds what bringing a machine into a fleet needs, shared
// by `vex setup` and `vex join` on an admin's computer and by the hub on
// the server: keys, age-encrypted secrets, and a new machine's files.
package onboard

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"strings"

	"filippo.io/age"
	"filippo.io/age/agessh"
	"golang.org/x/crypto/ssh"
)

// SSHKey is a new ed25519 key: a host key, or a deploy key.
type SSHKey struct {
	Private []byte // OpenSSH PEM, as ssh-keygen writes it
	Public  string // "ssh-ed25519 AAAA…", without a comment
}

// NewSSHKey makes an ed25519 key with comment (e.g. root@laptop).
func NewSSHKey(comment string) (SSHKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return SSHKey{}, err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return SSHKey{}, err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return SSHKey{}, err
	}
	return SSHKey{
		Private: pem.EncodeToMemory(block),
		Public:  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))),
	}, nil
}

// PublicOf returns the "ssh-ed25519 AAAA…" public half of an OpenSSH
// private key, to check a decrypted key matches host-key.pub.
func PublicOf(private []byte) (string, error) {
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

// NewCacheKey makes a Nix binary cache signing key pair named name, in the
// format of `nix-store --generate-binary-cache-key`.
func NewCacheKey(name string) (secret, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	enc := base64.StdEncoding.EncodeToString
	return name + ":" + enc(priv), name + ":" + enc(pub), nil
}

// Encrypt encrypts data to SSH public keys, as agenix does: a binary age
// file each recipient's private key can open.
func Encrypt(data []byte, recipients []string) ([]byte, error) {
	if len(recipients) == 0 {
		return nil, errors.New("no one to encrypt to")
	}
	var rs []age.Recipient
	for _, k := range recipients {
		r, err := agessh.ParseRecipient(k)
		if err != nil {
			return nil, fmt.Errorf("recipient %q: %w", short(k), err)
		}
		rs = append(rs, r)
	}
	var out bytes.Buffer
	w, err := age.Encrypt(&out, rs...)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Decrypt opens an age file with an OpenSSH private key.
func Decrypt(data, private []byte) ([]byte, error) {
	id, err := agessh.ParseIdentity(private)
	if err != nil {
		return nil, err
	}
	r, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func short(key string) string {
	if f := strings.Fields(key); len(f) > 1 && len(f[1]) > 12 {
		return f[0] + " " + f[1][:12] + "…"
	}
	return key
}
