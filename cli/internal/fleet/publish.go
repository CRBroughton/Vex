package fleet

import (
	"errors"
	"fmt"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/gitrepo"
)

// UserError is an edit that cannot be made (unknown module, invalid
// value): retrying will not help, and the message is for the person.
type UserError struct{ Err error }

func (e UserError) Error() string { return e.Err.Error() }

// Publish makes an edit on a clone vex owns and pushes it: sync to the
// remote branch, apply, commit, push. When someone else pushed first it
// syncs and applies the edit again, up to three times. It returns the
// pushed commit.
func Publish(r gitrepo.Repo, c *catalog.Catalog, e Edit, author string) (string, error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := r.Sync(); err != nil {
			return "", err
		}
		f, err := Load(r.Dir)
		if err != nil {
			return "", err
		}
		file, err := e.Apply(f, c)
		if err != nil {
			return "", UserError{err}
		}
		if err := f.Save(file); err != nil {
			return "", err
		}
		rev, err := r.Commit(e.Message(), author, file.Rel)
		if err != nil {
			return "", err
		}
		err = r.Push()
		if err == nil {
			return rev, nil
		}
		if !errors.Is(err, gitrepo.ErrRejected) {
			return "", err
		}
	}
	return "", fmt.Errorf("the fleet repo kept moving; try again")
}
