//go:build !js

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// MakeDir makes dir (absolute and clean, as cli's makeDir resolves it)
// and its missing parents through an os.Root on the nearest directory
// that exists, opened only when it is still the directory found (not a
// link put there since): the missing names are made inside it and cannot
// be taken out of it by a link swapped in on the way. A nearest name that
// is a link or not a directory is refused.
func MakeDir(dir string) error {
	anc := filepath.Clean(dir)
	var info fs.FileInfo
	for {
		var err error
		info, err = os.Lstat(anc)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			return err
		}
		anc = parent
	}
	if anc == filepath.Clean(dir) {
		// It exists: as MkdirAll, fine when it is a directory (a link to
		// one included: an existing directory is opened as named).
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return nil
		}
		return fmt.Errorf("mkdir %s: not a directory", dir)
	}
	if !info.IsDir() { // a link (Lstat) or a file
		return fmt.Errorf("mkdir %s: %s is not a directory", dir, anc)
	}
	rel, err := filepath.Rel(anc, dir)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	r, err := os.OpenRoot(anc)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	got, err := r.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(got, info) {
		return fmt.Errorf("mkdir %s: %s changed while it was made", dir, anc)
	}
	return r.MkdirAll(rel, 0o755)
}
