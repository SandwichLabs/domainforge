package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Backend is the storage under a Browser: the browser's origin-private file
// system (opfs_js.go) in the playground, a map in tests. Every call is
// synchronous to its caller; the OPFS backend blocks the calling goroutine
// on a promise, so it must not run in a js.FuncOf callback.
type Backend interface {
	// Load reads the project directory's tree: every file's bytes, and
	// every directory (empty ones too), as slash paths relative to dir.
	Load(dir string) (files map[string][]byte, dirs []string, err error)
	// Write creates or replaces name (making its parent directories); the
	// replacement is atomic per file (OPFS createWritable + close).
	Write(dir, name string, data []byte) error
	// Rename moves the file oldname to newname, replacing newname.
	Rename(dir, oldname, newname string) error
	// Remove deletes a file or an empty directory.
	Remove(dir, name string) error
}

// Caps on a project the playground loads: entries are files and
// directories together, depth the directories along a path.
const (
	MaxBrowserEntries = 10000
	MaxBrowserDepth   = 32
	MaxBrowserBytes   = 256 << 20
)

// CodeLocked is the problem code of a write in a tab that does not hold the
// project's lock (another tab has it open).
const CodeLocked = "project.read_only"

// Locked is the error writes return in a read-only tab.
func Locked(name string) *contract.Error {
	return contract.Fail(contract.ExitConflict, CodeLocked,
		"project "+name+" is open in another tab, so this tab is read-only",
		"close the other tab; this one becomes writable when it does")
}

// Browser is a core.Files over a Backend, write-through over a snapshot:
// Open loads the tree once, reads are served from memory, and every write
// goes to the backend first and changes memory only when it succeeded, so
// a failed write is the error the operation reports. A Browser lives for
// one command (the bridge opens one per Run), so it never serves a tree
// another tab has changed since. OPFS has no symbolic links, so nothing is
// ever written through one: Lstat is Stat (O(1), so model.Lstat never
// lists a directory per write here) and ReadLink says no name is a link.
type Browser struct {
	b      Backend
	dir    string
	files  map[string][]byte
	dirs   map[string]bool
	locked error // non-nil: every write fails with it
	wrote  bool  // a write reached the backend
}

var (
	_ core.Files    = (*Browser)(nil)
	_ fs.ReadLinkFS = (*Browser)(nil)
)

// OpenBrowser loads dir from b. With locked set, the files are read-only
// and every write returns locked.
func OpenBrowser(b Backend, dir string, locked error) (*Browser, error) {
	files, dirs, err := b.Load(dir)
	if err != nil {
		return nil, err
	}
	if n := len(files) + len(dirs); n > MaxBrowserEntries {
		return nil, TooLarge(dir, strconv.Itoa(n)+" files and directories, over "+strconv.Itoa(MaxBrowserEntries))
	}
	total := 0
	f := &Browser{b: b, dir: dir, files: make(map[string][]byte, len(files)), dirs: map[string]bool{".": true}, locked: locked}
	for name, data := range files {
		if !fs.ValidPath(name) || name == "." {
			return nil, fmt.Errorf("load %s: bad path %q", dir, name)
		}
		if depth(name) > MaxBrowserDepth {
			return nil, TooLarge(dir, "nested over "+strconv.Itoa(MaxBrowserDepth)+" directories deep")
		}
		if total += len(data); total > MaxBrowserBytes {
			return nil, TooLarge(dir, "over "+strconv.Itoa(MaxBrowserBytes>>20)+" MiB")
		}
		f.files[name] = data
		f.addParents(name)
	}
	for _, d := range dirs {
		if !fs.ValidPath(d) {
			return nil, fmt.Errorf("load %s: bad path %q", dir, d)
		}
		if depth(d)+1 > MaxBrowserDepth {
			return nil, TooLarge(dir, "nested over "+strconv.Itoa(MaxBrowserDepth)+" directories deep")
		}
		f.dirs[d] = true
		f.addParents(d)
	}
	return f, nil
}

// depth is how many directories a path is under: a.yaml 0, a/b.yaml 1.
func depth(name string) int { return strings.Count(name, "/") }

// TooLarge is a project over the caps (exit 2).
func TooLarge(dir, why string) error {
	return contract.Fail(contract.ExitUsage, "project.too_large", "project "+dir+" is too large: "+why,
		"the playground loads at most "+strconv.Itoa(MaxBrowserEntries)+" files and directories, "+
			strconv.Itoa(MaxBrowserDepth)+" deep, "+strconv.Itoa(MaxBrowserBytes>>20)+" MiB")
}

// NotFound is a project directory that is not in the browser's storage.
func NotFound(dir string) error {
	return contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound,
		"project "+dir+" is not in this browser's storage", "pick or create a project")
}

// Unreadable is a project the browser's storage could not read (exit 4).
func Unreadable(dir, why string) error {
	return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
		"cannot read project "+dir+" from this browser's storage: "+why, "run the command again")
}

// Wrote reports whether a write, rename or remove reached the backend.
func (f *Browser) Wrote() bool { return f.wrote }

func (f *Browser) addParents(name string) {
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		f.dirs[d] = true
	}
}

func pathErr(op, name string, err error) error { return &fs.PathError{Op: op, Path: name, Err: err} }

// check refuses a write to a bad path or in a read-only tab.
func (f *Browser) check(op, name string) error {
	if f.locked != nil {
		return f.locked
	}
	if !fs.ValidPath(name) || name == "." {
		return pathErr(op, name, fs.ErrInvalid)
	}
	return nil
}

// Open implements fs.FS.
func (f *Browser) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("open", name, fs.ErrInvalid)
	}
	if data, ok := f.files[name]; ok {
		return &memFile{info: memInfo{name: path.Base(name), size: int64(len(data))}, r: bytes.NewReader(data)}, nil
	}
	if f.dirs[name] {
		return &memDir{info: memInfo{name: path.Base(name), dir: true}, entries: f.entries(name)}, nil
	}
	return nil, pathErr("open", name, fs.ErrNotExist)
}

// entries lists a directory, sorted by name.
func (f *Browser) entries(dir string) []fs.DirEntry {
	var out []fs.DirEntry
	child := func(p string) (string, bool) {
		if dir == "." {
			return p, !strings.Contains(p, "/")
		}
		rest, ok := strings.CutPrefix(p, dir+"/")
		return rest, ok && !strings.Contains(rest, "/")
	}
	for p, data := range f.files {
		if n, ok := child(p); ok {
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: n, size: int64(len(data))}))
		}
	}
	for p := range f.dirs {
		if p == "." {
			continue
		}
		if n, ok := child(p); ok {
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: n, dir: true}))
		}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

// Lstat implements fs.ReadLinkFS: OPFS has no links, so it is Stat.
func (f *Browser) Lstat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("lstat", name, fs.ErrInvalid)
	}
	if data, ok := f.files[name]; ok {
		return memInfo{name: path.Base(name), size: int64(len(data))}, nil
	}
	if f.dirs[name] {
		return memInfo{name: path.Base(name), dir: true}, nil
	}
	return nil, pathErr("lstat", name, fs.ErrNotExist)
}

// ReadLink implements fs.ReadLinkFS: no name is a link.
func (f *Browser) ReadLink(name string) (string, error) {
	if _, err := f.Lstat(name); err != nil {
		return "", pathErr("readlink", name, fs.ErrNotExist)
	}
	return "", pathErr("readlink", name, fs.ErrInvalid)
}

// ReadFile implements fs.ReadFileFS; the caller owns the copy.
func (f *Browser) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("read", name, fs.ErrInvalid)
	}
	data, ok := f.files[name]
	if !ok {
		if f.dirs[name] {
			return nil, pathErr("read", name, errors.New("is a directory"))
		}
		return nil, pathErr("read", name, fs.ErrNotExist)
	}
	return bytes.Clone(data), nil
}

// WriteFile creates or replaces name, making its parent directories.
func (f *Browser) WriteFile(name string, data []byte) error {
	if err := f.check("write", name); err != nil {
		return err
	}
	if f.dirs[name] {
		return pathErr("write", name, errors.New("is a directory"))
	}
	if err := f.parentsAreDirs("write", name); err != nil {
		return err
	}
	f.wrote = true // even a failed write may have changed something
	if err := f.b.Write(f.dir, name, data); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	f.files[name] = bytes.Clone(data)
	f.addParents(name)
	return nil
}

// parentsAreDirs refuses a path under a file.
func (f *Browser) parentsAreDirs(op, name string) error {
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		if _, isFile := f.files[d]; isFile {
			return pathErr(op, name, errors.New("not a directory: "+d))
		}
	}
	return nil
}

// WriteNew creates name only if nothing is there. OPFS has no exclusive
// create, so this is the snapshot's check; it holds because the tab owns
// the project's lock and runs one command at a time.
func (f *Browser) WriteNew(name string, data []byte) error {
	if err := f.check("write", name); err != nil {
		return err
	}
	if _, ok := f.files[name]; ok || f.dirs[name] {
		return pathErr("write", name, fs.ErrExist)
	}
	return f.WriteFile(name, data)
}

// Rename moves the file oldname to newname, replacing newname.
func (f *Browser) Rename(oldname, newname string) error {
	if err := f.check("rename", oldname); err != nil {
		return err
	}
	if err := f.check("rename", newname); err != nil {
		return err
	}
	data, ok := f.files[oldname]
	if !ok {
		if f.dirs[oldname] {
			return pathErr("rename", oldname, errors.New("renaming a directory is not supported here"))
		}
		return pathErr("rename", oldname, fs.ErrNotExist)
	}
	if f.dirs[newname] {
		return pathErr("rename", newname, errors.New("is a directory"))
	}
	if err := f.parentsAreDirs("rename", newname); err != nil {
		return err
	}
	if oldname == newname {
		return nil
	}
	f.wrote = true
	if err := f.b.Rename(f.dir, oldname, newname); err != nil {
		return fmt.Errorf("rename %s to %s: %w", oldname, newname, err)
	}
	delete(f.files, oldname)
	f.files[newname] = data
	f.addParents(newname)
	return nil
}

// Remove deletes name, a file or an empty directory.
func (f *Browser) Remove(name string) error {
	if err := f.check("remove", name); err != nil {
		return err
	}
	_, isFile := f.files[name]
	switch {
	case isFile:
	case f.dirs[name]:
		if len(f.entries(name)) > 0 {
			return pathErr("remove", name, errors.New("directory not empty"))
		}
	default:
		return pathErr("remove", name, fs.ErrNotExist)
	}
	f.wrote = true
	if err := f.b.Remove(f.dir, name); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	delete(f.files, name)
	delete(f.dirs, name)
	return nil
}

type memInfo struct {
	name string
	size int64
	dir  bool
}

func (i memInfo) Name() string { return i.name }
func (i memInfo) Size() int64  { return i.size }
func (i memInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return i.dir }
func (i memInfo) Sys() any           { return nil }

type memFile struct {
	info memInfo
	r    *bytes.Reader
}

func (m *memFile) Stat() (fs.FileInfo, error) { return m.info, nil }
func (m *memFile) Read(b []byte) (int, error) { return m.r.Read(b) }
func (m *memFile) Close() error               { return nil }

type memDir struct {
	info    memInfo
	entries []fs.DirEntry
	off     int
}

func (d *memDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *memDir) Read([]byte) (int, error) {
	return 0, pathErr("read", d.info.name, errors.New("is a directory"))
}
func (d *memDir) Close() error { return nil }

// ReadDir implements fs.ReadDirFile.
func (d *memDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rest := d.entries[d.off:]
	if n <= 0 {
		d.off = len(d.entries)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	n = min(n, len(rest))
	d.off += n
	return rest[:n], nil
}
