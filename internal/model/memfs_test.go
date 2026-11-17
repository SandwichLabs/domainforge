package model

import (
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing/fstest"
)

// memFS is an in-memory FS. Directories exist while they hold files, like
// fstest.MapFS, so removing an empty directory always succeeds.
type memFS struct {
	files map[string][]byte
	// caseless makes names match regardless of case, keeping the case a file
	// was created with, as macOS does.
	caseless bool
}

// key returns the stored name a lookup of name finds.
func (m *memFS) key(name string) string {
	if !m.caseless {
		return name
	}
	for k := range m.files {
		if strings.EqualFold(k, name) {
			return k
		}
	}
	return name
}

var _ FS = (*memFS)(nil)

func newMemFS(files map[string]string) *memFS {
	m := &memFS{files: map[string][]byte{}}
	for k, v := range files {
		m.files[k] = []byte(v)
	}
	return m
}

func (m *memFS) mapFS() fstest.MapFS {
	out := fstest.MapFS{}
	for k, v := range m.files {
		out[k] = &fstest.MapFile{Data: v}
	}
	return out
}

func (m *memFS) Open(name string) (fs.File, error)    { return m.mapFS().Open(m.key(name)) }
func (m *memFS) ReadFile(name string) ([]byte, error) { return fs.ReadFile(m.mapFS(), m.key(name)) }

func (m *memFS) WriteFile(name string, data []byte) error {
	m.files[m.key(name)] = slices.Clone(data)
	return nil
}

func (m *memFS) Remove(name string) error {
	name = m.key(name)
	if _, ok := m.files[name]; ok {
		delete(m.files, name)
		return nil
	}
	for k := range m.files {
		if strings.HasPrefix(k, name+"/") {
			return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
		}
	}
	return nil
}

func (m *memFS) paths() []string { return slices.Sorted(maps.Keys(m.files)) }
