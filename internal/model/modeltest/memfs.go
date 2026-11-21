// Package modeltest holds the writable file systems the tests share: an
// in-memory one (MemFS), one over a directory (DirFS), one over an os.Root
// (RootFS), and CopyTree. It does not import internal/model, so model's own
// tests can use it.
package modeltest

import (
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing/fstest"
)

// MemFS is an in-memory FS with real directories: WriteFile creates
// parents, Remove refuses a directory that is not empty, and an empty
// directory stays until it is removed. With Caseless set it matches names
// regardless of case and keeps the case a file or directory was created
// with, as macOS does. FailWrite, when set, can fail a WriteFile or Rename.
//
// Links holds symbolic links (name: target, relative to the link's
// directory): listings show them as links, Open and Stat follow them, a
// write goes through one, WriteNew refuses one, Remove and Rename replace
// the link itself. MemFS has no Lstat, so it is the FS that cannot tell a
// link but by its listing; LinkFS adds Lstat and ReadLink (fs.ReadLinkFS).
type MemFS struct {
	Files     map[string][]byte
	Dirs      map[string]bool
	Links     map[string]string
	Caseless  bool
	FailWrite func(name string) error
}

// LinkFS is a MemFS that is an fs.ReadLinkFS, like the native store.
type LinkFS struct{ *MemFS }

// Lstat implements fs.ReadLinkFS.
func (l LinkFS) Lstat(name string) (fs.FileInfo, error) { return l.mapFS().Lstat(l.resolve(name)) }

// ReadLink implements fs.ReadLinkFS.
func (l LinkFS) ReadLink(name string) (string, error) { return l.mapFS().ReadLink(l.resolve(name)) }

// Link adds a symbolic link at name to target and returns m.
func (m *MemFS) Link(name, target string) *MemFS {
	if m.Links == nil {
		m.Links = map[string]string{}
	}
	m.mkdirs(path.Dir(name))
	m.Links[name] = target
	return m
}

// NewMemFS is a MemFS holding files, by slash-separated path.
func NewMemFS(files map[string]string) *MemFS {
	m := &MemFS{Files: map[string][]byte{}, Dirs: map[string]bool{}}
	for k, v := range files {
		m.mkdirs(path.Dir(k))
		m.Files[k] = []byte(v)
	}
	return m
}

// resolve maps name to the stored spelling, segment by segment.
func (m *MemFS) resolve(name string) string {
	if !m.Caseless || name == "." {
		return name
	}
	out := ""
	for _, seg := range strings.Split(name, "/") {
		cand := path.Join(out, seg)
		for k := range m.Dirs {
			if strings.EqualFold(k, cand) {
				cand = k
			}
		}
		for k := range m.Files {
			if strings.EqualFold(k, cand) {
				cand = k
			}
		}
		out = cand
	}
	return out
}

func (m *MemFS) mkdirs(dir string) {
	for d := dir; d != "." && d != "/" && d != ""; d = path.Dir(d) {
		m.Dirs[m.resolve(d)] = true
	}
}

func (m *MemFS) mapFS() fstest.MapFS {
	out := fstest.MapFS{}
	for k, v := range m.Files {
		out[k] = &fstest.MapFile{Data: v}
	}
	for d := range m.Dirs {
		out[d] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	}
	for l, target := range m.Links {
		out[l] = &fstest.MapFile{Mode: fs.ModeSymlink | 0o777, Data: []byte(target)}
	}
	return out
}

// through is where a write to name lands: a link's target, else name.
func (m *MemFS) through(name string) string {
	for range 8 {
		target, ok := m.Links[name]
		if !ok {
			return name
		}
		name = path.Join(path.Dir(name), target)
	}
	return name
}

func (m *MemFS) Open(name string) (fs.File, error) { return m.mapFS().Open(m.resolve(name)) }
func (m *MemFS) ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(m.mapFS(), m.resolve(name))
}

func (m *MemFS) WriteFile(name string, data []byte) error {
	if m.FailWrite != nil {
		if err := m.FailWrite(name); err != nil {
			return err
		}
	}
	name = m.through(name)
	m.mkdirs(path.Dir(name))
	m.Files[m.resolve(name)] = slices.Clone(data)
	return nil
}

func (m *MemFS) WriteNew(name string, data []byte) error {
	if _, ok := m.Files[m.resolve(name)]; ok || m.Dirs[m.resolve(name)] || m.Links[name] != "" {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrExist}
	}
	return m.WriteFile(name, data)
}

func (m *MemFS) Rename(oldname, newname string) error {
	if m.FailWrite != nil {
		if err := m.FailWrite(newname); err != nil {
			return err
		}
	}
	oldname = m.resolve(oldname)
	data, ok := m.Files[oldname]
	if !ok {
		return &fs.PathError{Op: "rename", Path: oldname, Err: fs.ErrNotExist}
	}
	if dir := path.Dir(newname); dir != "." && !m.Dirs[m.resolve(dir)] {
		return &fs.PathError{Op: "rename", Path: newname, Err: fs.ErrNotExist}
	}
	delete(m.Files, oldname)
	delete(m.Links, newname)
	m.Files[m.resolve(newname)] = data
	return nil
}

func (m *MemFS) Remove(name string) error {
	if _, ok := m.Links[name]; ok {
		delete(m.Links, name)
		return nil
	}
	name = m.resolve(name)
	if _, ok := m.Files[name]; ok {
		delete(m.Files, name)
		return nil
	}
	if !m.Dirs[name] {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	for k := range m.Files {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
		}
	}
	for k := range m.Dirs {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
		}
	}
	for k := range m.Links {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
		}
	}
	delete(m.Dirs, name)
	return nil
}

func (m *MemFS) Paths() []string { return slices.Sorted(maps.Keys(m.Files)) }
