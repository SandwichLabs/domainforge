package store

import (
	"bytes"
	"errors"
	"io/fs"
	"path"
	"strings"
	"sync"
)

// MemBackend is a Backend in memory, with OPFS's semantics as the spike
// found them (no links, case-sensitive names, a write replaces a file
// whole, rename replaces its target). Tests use it to run real commands
// over the browser's Files; Fail injects a failure.
type MemBackend struct {
	mu    sync.Mutex
	files map[string][]byte // dir + "/" + name
	dirs  map[string]bool
	// Fail, when set, is asked before each change (op is write, rename or
	// remove); its error fails the call and nothing changes.
	Fail func(op, name string) error
}

// NewMemBackend returns an empty MemBackend.
func NewMemBackend() *MemBackend {
	return &MemBackend{files: map[string][]byte{}, dirs: map[string]bool{}}
}

func key(dir, name string) string { return path.Join(dir, name) }

// Mkdir makes a project directory (the picker's create).
func (m *MemBackend) Mkdir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dirs[path.Clean(dir)] = true
}

// Load implements Backend.
func (m *MemBackend) Load(dir string) (map[string][]byte, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir = path.Clean(dir)
	if !m.dirs[dir] {
		return nil, nil, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrNotExist}
	}
	files := map[string][]byte{}
	var dirs []string
	for k, v := range m.files {
		if rest, ok := strings.CutPrefix(k, dir+"/"); ok {
			files[rest] = bytes.Clone(v)
		}
	}
	for d := range m.dirs {
		if rest, ok := strings.CutPrefix(d, dir+"/"); ok {
			dirs = append(dirs, rest)
		}
	}
	return files, dirs, nil
}

func (m *MemBackend) fail(op, name string) error {
	if m.Fail != nil {
		return m.Fail(op, name)
	}
	return nil
}

// Write implements Backend.
func (m *MemBackend) Write(dir, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("write", name); err != nil {
		return err
	}
	for d := path.Dir(key(dir, name)); d != path.Clean(dir) && d != "/" && d != "."; d = path.Dir(d) {
		m.dirs[d] = true
	}
	m.files[key(dir, name)] = bytes.Clone(data)
	return nil
}

// Rename implements Backend.
func (m *MemBackend) Rename(dir, oldname, newname string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("rename", oldname); err != nil {
		return err
	}
	data, ok := m.files[key(dir, oldname)]
	if !ok {
		return fs.ErrNotExist
	}
	delete(m.files, key(dir, oldname))
	m.files[key(dir, newname)] = data
	return nil
}

// Remove implements Backend.
func (m *MemBackend) Remove(dir, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("remove", name); err != nil {
		return err
	}
	k := key(dir, name)
	if _, ok := m.files[k]; ok {
		delete(m.files, k)
		return nil
	}
	if !m.dirs[k] {
		return fs.ErrNotExist
	}
	for o := range m.files {
		if strings.HasPrefix(o, k+"/") {
			return errors.New("directory not empty")
		}
	}
	delete(m.dirs, k)
	return nil
}
