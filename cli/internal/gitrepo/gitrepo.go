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

// CommitOnto makes a commit of parent with one file's content replaced,
// without touching the work tree, index or branch, and returns it. author
// is "Name <email>"; empty: git's own identity.
func (r Repo) CommitOnto(parent, path string, data []byte, msg, author string) (string, error) {
	tmp, err := os.MkdirTemp("", "vex-commit-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	file := tmp + "/file"
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return "", err
	}
	g := r
	g.Env = append(append([]string{}, r.Env...), "GIT_INDEX_FILE="+tmp+"/index")
	if name, email, ok := strings.Cut(strings.TrimSuffix(author, ">"), " <"); ok {
		g.Env = append(g.Env, "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email)
	}
	blob, err := g.Git("hash-object", "-w", file)
	if err != nil {
		return "", err
	}
	if _, err := g.Git("read-tree", parent); err != nil {
		return "", err
	}
	if _, err := g.Git("update-index", "--add", "--cacheinfo", "100644,"+blob+","+path); err != nil {
		return "", err
	}
	tree, err := g.Git("write-tree")
	if err != nil {
		return "", err
	}
	return g.Git("commit-tree", tree, "-p", parent, "-m", msg)
}

// PushRef force-pushes rev to ref on the remote: for a branch only vex
// writes, such as vex/update.
func (r Repo) PushRef(rev, ref string) error {
	_, err := r.Git("push", "--quiet", "--force", r.remote(), rev+":"+ref)
	return err
}
