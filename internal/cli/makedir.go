package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// makeDir makes dir and its missing parents with mk, and returns the
// directories it made, deepest first: those that did not exist before
// (nothing at the name, not even a link).
func makeDir(mk func(string) error, dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var missing []string
	for cur := filepath.Clean(abs); ; {
		if _, err := os.Lstat(cur); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if err := mk(dir); err != nil {
		// It may have made some before failing (MkdirAll stops part way):
		// remove those, deepest first, only while empty.
		removeMade(missing)
		return nil, err
	}
	return missing, nil
}

// removeMade removes the directories makeDir made, deepest first, each
// only while it is empty (os.Remove never removes a directory with
// anything in it). One that is missing is skipped (a make that failed part
// way did not get to it); one that is not empty stops it: its parents
// are not empty either.
func removeMade(made []string) {
	for _, d := range made {
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// madeFiles are project files whose directory was made when they were
// opened: core.DirMaker removes what was made, for a write that failed.
// It forwards what the files can do beyond core.Files (links, modes,
// closing), so wrapping them changes nothing else.
type madeFiles struct {
	core.Files
	made []string
}

var _ core.DirMaker = madeFiles{}

func (f madeFiles) RemoveMade() { removeMade(f.made) }

func (f madeFiles) Close() error {
	if c, ok := f.Files.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// Lstat is model.Lstat of the files it wraps: never fs.Stat, which
// follows a link, so wrapping keeps the one fallback.
func (f madeFiles) Lstat(name string) (fs.FileInfo, error) { return model.Lstat(f.Files, name) }

func (f madeFiles) ReadLink(name string) (string, error) {
	if l, ok := f.Files.(fs.ReadLinkFS); ok {
		return l.ReadLink(name)
	}
	return "", &fs.PathError{Op: "readlink", Path: name, Err: errors.ErrUnsupported}
}

func (f madeFiles) Chmod(name string, mode fs.FileMode) error {
	if c, ok := f.Files.(interface {
		Chmod(name string, mode fs.FileMode) error
	}); ok {
		return c.Chmod(name, mode)
	}
	return errors.ErrUnsupported
}
