// Package gitrepo runs the few git operations vex needs on a fleet repo.
package gitrepo

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Repo is a git work tree.
type Repo struct {
	Dir    string
	Remote string   // default "origin"
	Branch string   // default "main"
	Env    []string // extra environment, e.g. GIT_SSH_COMMAND
}

// ErrRejected means the remote branch moved since the last fetch.
var ErrRejected = errors.New("the remote branch moved; fetch and try again")

func (r Repo) remote() string {
	if r.Remote == "" {
		return "origin"
	}
	return r.Remote
}

func (r Repo) branch() string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

// Git runs git in the repo and returns its trimmed stdout.
func (r Repo) Git(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Dir}, args...)...)
	cmd.Env = append(os.Environ(), r.Env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// IsRepo reports whether Dir is inside a git work tree.
func (r Repo) IsRepo() bool {
	out, err := r.Git("rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// Sync makes the work tree exactly the remote branch, discarding local
// changes. Only for clones vex owns (the server's).
func (r Repo) Sync() error {
	if _, err := r.Git("fetch", "--quiet", r.remote(), r.branch()); err != nil {
		return err
	}
	if _, err := r.Git("checkout", "--quiet", "-B", r.branch(), "FETCH_HEAD"); err != nil {
		return err
	}
	_, err := r.Git("reset", "--quiet", "--hard", "FETCH_HEAD")
	return err
}

// Commit commits the given paths, and only them, with a one-line message.
// author ("Name <email>") may be empty. It returns the new commit id.
func (r Repo) Commit(msg, author string, paths ...string) (string, error) {
	if _, err := r.Git(append([]string{"add", "--"}, paths...)...); err != nil {
		return "", err
	}
	args := []string{"commit", "--quiet", "-m", msg}
	if author != "" {
		args = append(args, "--author", author)
	}
	if _, err := r.Git(append(append(args, "--"), paths...)...); err != nil {
		return "", err
	}
	return r.Git("rev-parse", "HEAD")
}

// Push pushes HEAD to the remote branch. It returns ErrRejected when the
// branch moved, so the caller can sync, redo its edit and push again.
func (r Repo) Push() error {
	_, err := r.Git("push", "--quiet", r.remote(), "HEAD:refs/heads/"+r.branch())
	if err != nil && moved(err.Error()) {
		return ErrRejected
	}
	return err
}

// moved recognises a push that lost a race: rejected as not a fast-forward
// before sending, or refused by the remote because the ref changed while
// it was sending. Other refusals (permissions, protected branches) are
// real errors and are not retried.
func moved(msg string) bool {
	for _, s := range []string{"[rejected]", "non-fast-forward", "fetch first",
		"cannot lock ref", "incorrect old value", "stale info"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// Clone clones url into r.Dir if it is not a repo yet.
func (r Repo) Clone(url string) error {
	if _, err := os.Stat(r.Dir + "/.git"); err == nil {
		return nil
	}
	cmd := exec.Command("git", "clone", "--quiet", "--branch", r.branch(), url, r.Dir)
	cmd.Env = append(os.Environ(), r.Env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// SetURL points the remote at url, so a changed repo URL (https to SSH)
// takes effect without a fresh clone.
func (r Repo) SetURL(url string) error {
	_, err := r.Git("remote", "set-url", r.remote(), url)
	return err
}

// Lock takes an exclusive lock on path (created if missing), shared by
// every process that touches the clone: the hub's sync and each SSH
// session's edits. Call the returned function to release it.
func Lock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
