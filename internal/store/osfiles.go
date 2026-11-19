//go:build !js

// Package store implements the core.Files seam: OSFiles natively (os.Root)
// and Browser in the playground (an OPFS snapshot, written through).
package store

import (
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// OSFiles is a core.Files rooted at a project directory. os.Root keeps every
// access inside that directory, symlinks included.
type OSFiles struct {
	root *os.Root
	fsys fs.FS
}

var _ core.Files = (*OSFiles)(nil)
var _ fs.ReadLinkFS = (*OSFiles)(nil)

// Open roots an OSFiles at dir, which must exist.
func Open(dir string) (*OSFiles, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open project directory: %w", err)
	}
	return &OSFiles{root: r, fsys: r.FS()}, nil
}

// Open implements fs.FS.
func (f *OSFiles) Open(name string) (fs.File, error) { return f.fsys.Open(name) }

// ReadFile implements fs.ReadFileFS.
func (f *OSFiles) ReadFile(name string) ([]byte, error) { return fs.ReadFile(f.fsys, name) }

// WriteFile creates or truncates name, creating its parent directories.
func (f *OSFiles) WriteFile(name string, data []byte) error {
	if dir := path.Dir(name); dir != "." {
		if err := f.root.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	if err := f.root.WriteFile(name, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

// WriteNew creates name exclusively (O_CREATE|O_EXCL, which never follows
// a symbolic link at name), creating its parent directories.
func (f *OSFiles) WriteNew(name string, data []byte) error {
	if dir := path.Dir(name); dir != "." {
		if err := f.root.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	if _, err := f.root.Lstat(name); err == nil {
		return fmt.Errorf("write %s: %w", name, fs.ErrExist)
	}
	fh, err := f.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	_, werr := fh.Write(data)
	if cerr := fh.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = f.root.Remove(name)
		return fmt.Errorf("write %s: %w", name, werr)
	}
	return nil
}

// Rename moves oldname to newname, replacing newname if it exists. On one
// filesystem the replacement is atomic.
func (f *OSFiles) Rename(oldname, newname string) error {
	if err := f.root.Rename(oldname, newname); err != nil {
		return fmt.Errorf("rename %s to %s: %w", oldname, newname, err)
	}
	return nil
}

// Lstat implements fs.ReadLinkFS: it describes name without following a
// symbolic link, so model writes through a linked file instead of
// replacing the link.
func (f *OSFiles) Lstat(name string) (fs.FileInfo, error) { return f.root.Lstat(name) }

// ReadLink implements fs.ReadLinkFS.
func (f *OSFiles) ReadLink(name string) (string, error) { return f.root.Readlink(name) }

// Chmod sets name's permissions; model uses it to keep a file's mode when
// it replaces the file.
func (f *OSFiles) Chmod(name string, mode fs.FileMode) error { return f.root.Chmod(name, mode) }

// Remove deletes name, a file or an empty directory.
func (f *OSFiles) Remove(name string) error { return f.root.Remove(name) }

// Close releases the directory handle.
func (f *OSFiles) Close() error { return f.root.Close() }
