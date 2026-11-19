package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/SandwichLabs/domainforge/internal/core"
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
		return nil, err
	}
	return missing, nil
}

// removeMade removes the directories makeDir made, deepest first, each
// only while it is empty (os.Remove never removes a directory with
// anything in it).
func removeMade(made []string) {
	for _, d := range made {
		if err := os.Remove(d); err != nil {
			return // not empty, or gone: its parents are not ours to empty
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

func (f madeFiles) Lstat(name string) (fs.FileInfo, error) {
	if l, ok := f.Files.(fs.ReadLinkFS); ok {
		return l.Lstat(name)
	}
	return fs.Stat(f.Files, name)
}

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
