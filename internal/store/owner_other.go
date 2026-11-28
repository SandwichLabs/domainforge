//go:build !unix && !js

package store

import (
	"fmt"
	"io/fs"
	"os"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Trust trusts everything where files have no owners (Windows): the home
// and volume stops are the project search's boundary there.
func Trust(string) func(path string) bool { return nil }

// ReadTrusted is the project search's checked read where files have no
// owners: path must be a regular file, not a link, and the handle read
// must be the entry looked at (os.SameFile), so a swap between the look
// and the open is refused.
func ReadTrusted(string) func(path string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		before, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !before.Mode().IsRegular() {
			return nil, &fs.PathError{Op: "open", Path: path, Err: core.ErrNotRegular}
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || !os.SameFile(before, fi) {
			return nil, &fs.PathError{Op: "open", Path: path, Err: core.ErrNotRegular}
		}
		data, _, err := config.ReadCapped(f, path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		return data, nil
	}
}
