//go:build !js

// Package store is the storage behind core's seams. Its roles:
//   - core.Files: OSFiles natively (os.Root), and Browser in the playground
//     (an OPFS snapshot, written through) over a Backend: OPFS, MemBackend
//     in tests, or HTTPBackend for a disk project over /api/files;
//   - core.ImportOpener: Imports natively (only under import_roots, no
//     links), HTTPImports for a disk project in the browser;
//   - the project search's checks (core.SearchFS): Trust and ReadTrusted
//     (owners and the one checked open) and SameDir;
//   - MakeDir, for a project made elsewhere (cli.Options.MakeDir).
package store

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sync"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// OSFiles is a core.Files rooted at a project directory. os.Root keeps every
// access inside that directory, symlinks included.
type OSFiles struct {
	root *os.Root
	fsys fs.FS
	pin  *pinned
}

// pinned is a file whose reads go through a checked read (Pin).
type pinned struct {
	name string
	mu   sync.Mutex
	seed []byte // the first read's bytes; nil once used
	read func() ([]byte, error)
}

// Pin routes every read of name (Open, ReadFile) through read, one
// checked open of the file (ReadTrusted), never a path open through the
// root: the project search found this project in a parent, judged its
// domainforge.yaml on bytes it read once, and those bytes (seed) are what
// the first read returns, so the load uses what was judged. A later read
// (a long-lived MCP server, a write's check that the file has not
// changed since the load) reads again through read. A nil seed starts
// with read. Writes are unchanged.
func (f *OSFiles) Pin(name string, seed []byte, read func() ([]byte, error)) {
	f.pin = &pinned{name: name, seed: seed, read: read}
}

// pinnedRead is name's bytes when it is the pinned file (ok).
func (f *OSFiles) pinnedRead(name string) (data []byte, ok bool, err error) {
	p := f.pin
	if p == nil || path.Clean(name) != p.name {
		return nil, false, nil
	}
	p.mu.Lock()
	seed := p.seed
	p.seed = nil
	p.mu.Unlock()
	if seed != nil {
		return bytes.Clone(seed), true, nil
	}
	data, err = p.read()
	if err != nil {
		return nil, true, err
	}
	return data, true, nil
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

// Open implements fs.FS. Only a regular file or a directory opens: a FIFO
// or a device (hand-made, or planted in a clone) would block the read or
// never end.
func (f *OSFiles) Open(name string) (fs.File, error) {
	if data, ok, err := f.pinnedRead(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &memFile{r: bytes.NewReader(data), info: memInfo{name: path.Base(name), size: int64(len(data))}}, nil
	}
	if err := f.special(name); err != nil {
		return nil, err
	}
	return f.fsys.Open(name)
}

// ReadFile implements fs.ReadFileFS.
func (f *OSFiles) ReadFile(name string) ([]byte, error) {
	if data, ok, err := f.pinnedRead(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "read", Path: name, Err: err}
		}
		return data, nil
	}
	if err := f.special(name); err != nil {
		return nil, err
	}
	return fs.ReadFile(f.fsys, name)
}

// errSpecial is a name that is neither a regular file nor a directory.
var errSpecial = errors.New("is not a regular file or a directory")

// special refuses a name that is there and is neither a regular file nor
// a directory (a link is followed, as Open does). A swap between the
// check and the open is not guarded; os.Root keeps it inside the root.
func (f *OSFiles) special(name string) error {
	info, err := f.root.Stat(name)
	if err != nil || info.Mode().IsRegular() || info.IsDir() {
		return nil // a missing name is Open's to report
	}
	return &fs.PathError{Op: "open", Path: name, Err: errSpecial}
}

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

// SameDir reports whether a and b name one directory (os.SameFile: on a
// disk that folds case, /Users/x and /users/x agree; core.Deps.SameDir).
func SameDir(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}
