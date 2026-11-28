// Package storetest holds the tests' store.Backend in memory, MemBackend:
// a test double, never used outside tests (internal/model/modeltest is the
// same for model's file systems).
package storetest

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"path"
	"strings"
	"sync"

	"github.com/SandwichLabs/domainforge/internal/store"
)

// MemBackend is a store.Backend in memory, with OPFS's semantics as the spike
// found them (no links, case-sensitive names, a write replaces a file
// whole, rename replaces its target). Tests use it to run real commands
// over the browser's Files; Fail injects a failure.
//
// It can also stand in for a project directory on disk (a store.TreeLoader):
// AddLink and AddSkipped plant entries its Load reports and never reads,
// and Fold makes it a case-insensitive disk (a lookup under any spelling
// finds the stored one, and an existing name keeps its spelling).
type MemBackend struct {
	mu      sync.Mutex
	files   map[string][]byte // dir + "/" + name
	dirs    map[string]bool
	links   map[string]string
	skipped map[string]store.Skipped
	// Fold, when set, makes every name fold case, as a case-insensitive
	// disk does; LoadTree reports CaseInsensitive.
	Fold bool
	// Fail, when set, is asked before each change (op is write, rename or
	// remove); its error fails the call and nothing changes.
	Fail func(op, name string) error
}

var _ store.TreeLoader = (*MemBackend)(nil)

// NewMemBackend returns an empty MemBackend.
func NewMemBackend() *MemBackend {
	return &MemBackend{files: map[string][]byte{}, dirs: map[string]bool{}, links: map[string]string{}, skipped: map[string]store.Skipped{}}
}

func key(dir, name string) string { return path.Join(dir, name) }

// Mkdir makes a project directory (the picker's create).
func (m *MemBackend) Mkdir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dirs[path.Clean(dir)] = true
}

// AddLink plants a symbolic link at name, pointing at target.
func (m *MemBackend) AddLink(dir, name, target string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.parents(dir, name)
	m.links[key(dir, name)] = target
}

// AddSkipped plants an entry Load lists and does not read (s.Path is
// relative to dir).
func (m *MemBackend) AddSkipped(dir string, s store.Skipped) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.parents(dir, s.Path)
	m.skipped[key(dir, s.Path)] = s
}

// Load implements store.Backend.
func (m *MemBackend) Load(dir string) (map[string][]byte, []string, error) {
	t, err := m.LoadTree(dir)
	return t.Files, t.Dirs, err
}

// LoadTree implements store.TreeLoader.
func (m *MemBackend) LoadTree(dir string) (store.Tree, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir = m.resolve(path.Clean(dir))
	if !m.dirs[dir] {
		return store.Tree{}, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrNotExist}
	}
	t := store.Tree{Files: map[string][]byte{}, CaseInsensitive: m.Fold}
	for k, v := range m.files {
		if rest, ok := strings.CutPrefix(k, dir+"/"); ok {
			t.Files[rest] = bytes.Clone(v)
		}
	}
	for d := range m.dirs {
		if rest, ok := strings.CutPrefix(d, dir+"/"); ok {
			t.Dirs = append(t.Dirs, rest)
		}
	}
	for k, target := range m.links {
		if rest, ok := strings.CutPrefix(k, dir+"/"); ok {
			if t.Links == nil {
				t.Links = map[string]string{}
			}
			t.Links[rest] = target
		}
	}
	for k, s := range m.skipped {
		if rest, ok := strings.CutPrefix(k, dir+"/"); ok {
			s.Path = rest
			t.Skipped = append(t.Skipped, s)
		}
	}
	return t, nil
}

func (m *MemBackend) fail(op, name string) error {
	if m.Fail != nil {
		return m.Fail(op, name)
	}
	return nil
}

// stored reports whether k, spelled exactly, is any entry.
func (m *MemBackend) stored(k string) bool {
	if m.dirs[k] {
		return true
	}
	if _, ok := m.files[k]; ok {
		return true
	}
	if _, ok := m.links[k]; ok {
		return true
	}
	_, ok := m.skipped[k]
	return ok
}

// resolve is k as stored: with Fold, each leading part that is stored
// under another spelling takes it.
func (m *MemBackend) resolve(k string) string {
	if !m.Fold || m.stored(k) {
		return k
	}
	segs := strings.Split(strings.TrimPrefix(k, "/"), "/")
	actual := ""
	if strings.HasPrefix(k, "/") {
		actual = "/"
	}
	all := func(yield func(string) bool) {
		for _, s := range []func(func(string) bool){maps.Keys(m.files), maps.Keys(m.dirs), maps.Keys(m.links), maps.Keys(m.skipped)} {
			for p := range s {
				if !yield(p) {
					return
				}
			}
		}
	}
	for i, seg := range segs {
		p := path.Join(actual, seg)
		if !m.stored(p) {
			found := ""
			for q := range all {
				if strings.EqualFold(q, p) {
					found = q
					break
				}
			}
			if found == "" {
				return path.Join(append([]string{actual}, segs[i:]...)...)
			}
			p = found
		}
		actual = p
	}
	return actual
}

// parents makes name's directories under dir (spelled as stored).
func (m *MemBackend) parents(dir, name string) {
	top := m.resolve(path.Clean(dir))
	for d := path.Dir(m.resolve(key(dir, name))); d != top && d != "/" && d != "."; d = path.Dir(d) {
		m.dirs[d] = true
	}
}

// Write implements store.Backend.
func (m *MemBackend) Write(dir, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("write", name); err != nil {
		return err
	}
	m.parents(dir, name)
	m.files[m.resolve(key(dir, name))] = bytes.Clone(data)
	return nil
}

// Rename implements store.Backend.
func (m *MemBackend) Rename(dir, oldname, newname string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("rename", oldname); err != nil {
		return err
	}
	from, to := m.resolve(key(dir, oldname)), m.resolve(key(dir, newname))
	data, ok := m.files[from]
	if !ok {
		return fs.ErrNotExist
	}
	if from == to {
		return nil
	}
	delete(m.files, from)
	m.files[to] = data
	return nil
}

// Remove implements store.Backend.
func (m *MemBackend) Remove(dir, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("remove", name); err != nil {
		return err
	}
	k := m.resolve(key(dir, name))
	if _, ok := m.files[k]; ok {
		delete(m.files, k)
		return nil
	}
	if !m.dirs[k] {
		return fs.ErrNotExist
	}
	for _, s := range []map[string]bool{keys(m.files), keys(m.links), keys(m.skipped), m.dirs} {
		for o := range s {
			if strings.HasPrefix(o, k+"/") {
				return errors.New("directory not empty")
			}
		}
	}
	delete(m.dirs, k)
	return nil
}

func keys[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}
