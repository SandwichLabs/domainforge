//go:build !js

// Package projects is the native list of known projects (core.Projects): a
// JSON file, projects.json, in the user's data directory. Every write is
// a temporary file created exclusively (it never follows a link) and
// renamed over the list, mode 0600. A list that does not read (corrupt,
// too large, or a symbolic link) is reported as a projects.unreadable
// warning and read as empty; it is kept as it is until a write replaces it,
// and that write first keeps the old file as projects.json.unreadable.
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

const (
	// FileName is the list's file in the data directory.
	FileName = "projects.json"
	// MaxEntries caps the list: past it the least recently opened go.
	MaxEntries = 200
	// MaxBytes caps the file read: a larger one is unreadable.
	MaxBytes = 1 << 20
	// maxField caps a path or name in the file.
	maxField = 4096
)

// Registry is the list in one directory. It is safe for concurrent use
// within a process; between processes the last write wins, whole.
type Registry struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
}

var _ core.Projects = (*Registry)(nil)

// Open returns the list kept in dir (made on the first write). now is the
// clock for last-opened times; nil is time.Now.
func Open(dir string, now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{dir: dir, now: now}
}

// Path is the list's file.
func (r *Registry) Path() string { return filepath.Join(r.dir, FileName) }

type file struct {
	Version  int                 `json:"version"`
	Projects []core.ProjectEntry `json:"projects"`
}

// read loads the list. A missing file is an empty list; one that does not
// read is an empty list and a warning (bad is then true).
func (r *Registry) read() (entries []core.ProjectEntry, warn []contract.Problem, bad bool) {
	p := r.Path()
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, false
	case err != nil:
		return nil, unreadable(p, err.Error()), true
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, unreadable(p, "it is a symbolic link, which DomainForge never follows"), true
	case !info.Mode().IsRegular():
		return nil, unreadable(p, "it is not a regular file"), true
	case info.Size() > MaxBytes:
		return nil, unreadable(p, fmt.Sprintf("it is larger than %d KiB", MaxBytes>>10)), true
	}
	f, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, unreadable(p, err.Error()), true
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(f, MaxBytes+1)); err != nil {
		return nil, unreadable(p, err.Error()), true
	}
	if buf.Len() > MaxBytes {
		return nil, unreadable(p, fmt.Sprintf("it is larger than %d KiB", MaxBytes>>10)), true
	}
	var doc file
	dec := json.NewDecoder(&buf)
	if err := dec.Decode(&doc); err != nil {
		return nil, unreadable(p, "it is not a list of projects: "+err.Error()), true
	}
	seen := map[string]bool{}
	for _, e := range doc.Projects {
		if !valid(e) || seen[e.Path] {
			return nil, unreadable(p, "an entry is malformed or repeated"), true
		}
		seen[e.Path] = true
		entries = append(entries, e)
	}
	sortEntries(entries)
	return entries, nil, false
}

func valid(e core.ProjectEntry) bool {
	if e.Path == "" || len(e.Path) > maxField || len(e.Name) > maxField || !filepath.IsAbs(e.Path) || filepath.Clean(e.Path) != e.Path ||
		!utf8.ValidString(e.Path) || !utf8.ValidString(e.Name) || strings.ContainsAny(e.Path+e.Name, "\x00\n\r") {
		return false
	}
	_, err := time.Parse(time.RFC3339, e.LastOpened)
	return err == nil
}

func unreadable(p, why string) []contract.Problem {
	return []contract.Problem{{Code: core.CodeProjectsUnreadable, Severity: contract.SeverityWarning, Location: p,
		Message: "the list of projects does not read (" + why + "), so it starts empty; it is kept until the list is next changed, as " +
			FileName + ".unreadable",
	}}
}

// sortEntries orders by last opened, newest first, then path.
func sortEntries(es []core.ProjectEntry) {
	slices.SortStableFunc(es, func(a, b core.ProjectEntry) int {
		if c := strings.Compare(b.LastOpened, a.LastOpened); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
}

// write replaces the list: a temporary file created exclusively in the
// same directory, then renamed over it. A list that did not read is kept
// as projects.json.unreadable first; a symbolic link at the list's name is
// refused.
func (r *Registry) write(entries []core.ProjectEntry, bad bool) error {
	p := r.Path()
	if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return contract.Fail(contract.ExitConflict, core.CodeProjectsUnreadable,
			p+" is a symbolic link; DomainForge never writes through one", "remove the link, then try again")
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return failed(p, err)
	}
	sortEntries(entries)
	if len(entries) > MaxEntries {
		entries = entries[:MaxEntries]
	}
	if entries == nil {
		entries = []core.ProjectEntry{}
	}
	data, err := json.MarshalIndent(file{Version: 1, Projects: entries}, "", "  ")
	if err != nil {
		return failed(p, err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(r.dir, "."+FileName+".*.tmp") // O_EXCL, mode 0600
	if err != nil {
		return failed(p, err)
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	if serr := tmp.Sync(); werr == nil {
		werr = serr
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o600)
	}
	if werr != nil {
		_ = os.Remove(name)
		return failed(p, werr)
	}
	if bad {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			_ = os.Rename(p, p+".unreadable")
		}
	}
	if err := os.Rename(name, p); err != nil {
		_ = os.Remove(name)
		return failed(p, err)
	}
	return nil
}

func failed(p string, err error) error {
	return contract.Fail(contract.ExitUnavailable, core.CodeProjectsUnreadable, "cannot write "+p+": "+err.Error(), "")
}

// abs is dir as the list keeps it: absolute and clean.
func abs(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" || strings.ContainsAny(dir, "\x00\n\r") || !utf8.ValidString(dir) || len(dir) > maxField {
		return "", contract.Fail(contract.ExitUsage, "project.bad_dir", fmt.Sprintf("%q is not a directory name", dir), "")
	}
	a, err := filepath.Abs(dir)
	if err != nil {
		return "", contract.Fail(contract.ExitUsage, "project.bad_dir", "cannot resolve "+dir+": "+err.Error(), "")
	}
	return filepath.Clean(a), nil
}

// List implements core.Projects.
func (r *Registry) List(context.Context) (core.ProjectEntries, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	es, warn, _ := r.read()
	if es == nil {
		es = []core.ProjectEntry{}
	}
	return core.ProjectEntries{Entries: es, Problems: warn}, nil
}

// Find implements core.Projects.
func (r *Registry) Find(dir string) (core.ProjectEntry, bool, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	es, _, _ := r.read()
	for _, e := range es {
		if e.Path == p {
			return e, true, nil
		}
	}
	return core.ProjectEntry{}, false, nil
}

// Touch implements core.Projects.
func (r *Registry) Touch(dir, name string) (core.ProjectEntry, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	es, _, bad := r.read()
	e := core.ProjectEntry{Path: p}
	if i := slices.IndexFunc(es, func(x core.ProjectEntry) bool { return x.Path == p }); i >= 0 {
		e = es[i]
		es = slices.Delete(es, i, i+1)
	}
	e.Name = clip(name)
	e.LastOpened = r.now().UTC().Format(time.RFC3339)
	if err := r.write(append([]core.ProjectEntry{e}, es...), bad); err != nil {
		return core.ProjectEntry{}, err
	}
	return e, nil
}

// Update implements core.Projects.
func (r *Registry) Update(dir string, change func(e *core.ProjectEntry)) (core.ProjectEntry, bool, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	es, _, bad := r.read()
	i := slices.IndexFunc(es, func(x core.ProjectEntry) bool { return x.Path == p })
	if i < 0 {
		return core.ProjectEntry{}, false, nil
	}
	before := es[i]
	change(&es[i])
	es[i].Path, es[i].LastOpened, es[i].Name = before.Path, before.LastOpened, clip(es[i].Name)
	if es[i] == before {
		return before, true, nil // nothing to write
	}
	if err := r.write(es, bad); err != nil {
		return core.ProjectEntry{}, false, err
	}
	return es[i], true, nil
}

// Forget implements core.Projects.
func (r *Registry) Forget(dir string) (bool, error) {
	p, err := abs(dir)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	es, _, bad := r.read()
	i := slices.IndexFunc(es, func(x core.ProjectEntry) bool { return x.Path == p })
	if i < 0 {
		return false, nil
	}
	if err := r.write(slices.Delete(es, i, i+1), bad); err != nil {
		return false, err
	}
	return true, nil
}

// clip keeps a cached name to one line of at most maxField bytes.
func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	for len(s) > maxField {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}
