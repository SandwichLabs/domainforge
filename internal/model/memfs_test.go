package model

import (
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing/fstest"
)

// memFS is an in-memory FS with real directories: WriteFile creates
// parents, Remove refuses a directory that is not empty, and an empty
// directory stays until it is removed. With caseless set it matches names
// regardless of case and keeps the case a file or directory was created
// with, as macOS does. failWrite, when set, can fail a WriteFile or Rename.
type memFS struct {
	files     map[string][]byte
	dirs      map[string]bool
	caseless  bool
	failWrite func(name string) error
}

var _ FS = (*memFS)(nil)

func newMemFS(files map[string]string) *memFS {
	m := &memFS{files: map[string][]byte{}, dirs: map[string]bool{}}
	for k, v := range files {
		m.mkdirs(path.Dir(k))
		m.files[k] = []byte(v)
	}
	return m
}

// resolve maps name to the stored spelling, segment by segment.
func (m *memFS) resolve(name string) string {
	if !m.caseless || name == "." {
		return name
	}
	out := ""
	for _, seg := range strings.Split(name, "/") {
		cand := path.Join(out, seg)
		for k := range m.dirs {
			if strings.EqualFold(k, cand) {
				cand = k
			}
		}
		for k := range m.files {
			if strings.EqualFold(k, cand) {
				cand = k
			}
		}
		out = cand
	}
	return out
}

func (m *memFS) mkdirs(dir string) {
	for d := dir; d != "." && d != "/" && d != ""; d = path.Dir(d) {
		m.dirs[m.resolve(d)] = true
	}
}

func (m *memFS) mapFS() fstest.MapFS {
	out := fstest.MapFS{}
	for k, v := range m.files {
		out[k] = &fstest.MapFile{Data: v}
	}
	for d := range m.dirs {
		out[d] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	}
	return out
}

func (m *memFS) Open(name string) (fs.File, error) { return m.mapFS().Open(m.resolve(name)) }
func (m *memFS) ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(m.mapFS(), m.resolve(name))
}

func (m *memFS) WriteFile(name string, data []byte) error {
	if m.failWrite != nil {
		if err := m.failWrite(name); err != nil {
			return err
		}
	}
	m.mkdirs(path.Dir(name))
	m.files[m.resolve(name)] = slices.Clone(data)
	return nil
}

func (m *memFS) WriteNew(name string, data []byte) error {
	if _, ok := m.files[m.resolve(name)]; ok || m.dirs[m.resolve(name)] {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrExist}
	}
	return m.WriteFile(name, data)
}

func (m *memFS) Rename(oldname, newname string) error {
	if m.failWrite != nil {
		if err := m.failWrite(newname); err != nil {
			return err
		}
	}
	oldname = m.resolve(oldname)
	data, ok := m.files[oldname]
	if !ok {
		return &fs.PathError{Op: "rename", Path: oldname, Err: fs.ErrNotExist}
	}
	if dir := path.Dir(newname); dir != "." && !m.dirs[m.resolve(dir)] {
		return &fs.PathError{Op: "rename", Path: newname, Err: fs.ErrNotExist}
	}
	delete(m.files, oldname)
	m.files[m.resolve(newname)] = data
	return nil
}

func (m *memFS) Remove(name string) error {
	name = m.resolve(name)
	if _, ok := m.files[name]; ok {
		delete(m.files, name)
		return nil
	}
	if !m.dirs[name] {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	for k := range m.files {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
		}
	}
	for k := range m.dirs {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
		}
	}
	delete(m.dirs, name)
	return nil
}

func (m *memFS) paths() []string { return slices.Sorted(maps.Keys(m.files)) }
