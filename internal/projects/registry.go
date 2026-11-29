//go:build !js

// Package projects is the native list of known projects (core.Projects): a
// JSON file, projects.json, in the user's data directory. Every change is a
// read-modify-write under a lock (projects.json.lock beside it: flock where
// the platform has it, an exclusive lock file elsewhere), so two processes
// never lose each other's updates; the write itself is a temporary file
// created exclusively (it never follows a link) and renamed over the list,
// mode 0600. A list that does not read at all (corrupt, too large, or a
// symbolic link) is a projects.unreadable warning and read as empty; an
// entry that does not read is skipped with a warning and the rest kept.
// Either way the file stays as it is until a write replaces it, and that
// write first copies it aside under a new name
// (projects.json.unreadable-<time>), never over an earlier copy. A list
// written by a newer DomainForge (version above Version) is read for what
// parses, with a warning, and never written (projects.newer_version).
// Fields this version does not know, in the file or in an entry, are kept
// when it is rewritten.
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
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

const (
	// FileName is the list's file in the data directory.
	FileName = "projects.json"
	// Version is the list format this DomainForge writes.
	Version = 1
	// MaxEntries caps the list: past it the least recently opened go,
	// archived ones last.
	MaxEntries = 200
	// MaxBytes caps the file read: a larger one is unreadable.
	MaxBytes = 1 << 20
	// maxField caps a path or name in the file.
	maxField = 4096
	// lockWait bounds waiting for another process's lock.
	lockWait = 5 * time.Second
	// timeLayout is last_opened as written: RFC 3339 in UTC with a fixed
	// nine-digit fraction, so fast switches still order.
	timeLayout = "2006-01-02T15:04:05.000000000Z07:00"
)

// Codes of the native list.
const (
	// CodeNewerVersion: the list was written by a newer DomainForge; it is
	// read for what parses and never written (exit 5).
	CodeNewerVersion = "projects.newer_version"
	// CodeLocked: another process held the list's lock past the wait
	// (exit 4).
	CodeLocked = "projects.locked"
	// CodeUnlocked: the lock could not be taken for a reason other than
	// another process holding it (a file system without locks): changes
	// went ahead unlocked (a warning on list).
	CodeUnlocked = "projects.unlocked"
)

// Registry is the list in one directory. It is safe for concurrent use,
// within a process (a mutex) and between processes (the lock file).
type Registry struct {
	dir  string
	now  func() time.Time
	wait time.Duration
	// tryLock takes the lock file (lockFile natively; tests replace it).
	tryLock func(name string) (unlock func(), busy bool, err error)
	mu      sync.Mutex // the read-modify-write in this process, taken once the lock file is held
	// unlocked is why the last change ran without the lock file, if it
	// did: list reports it.
	unlocked string
}

var _ core.Projects = (*Registry)(nil)

// Open returns the list kept in dir (made on the first write). now is the
// clock for last-opened times; nil is time.Now.
func Open(dir string, now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{dir: dir, now: now, wait: lockWait, tryLock: lockFile}
}

// Path is the list's file.
func (r *Registry) Path() string { return filepath.Join(r.dir, FileName) }

// record is one entry with the fields this version does not know.
type record struct {
	core.ProjectEntry
	extra map[string]json.RawMessage
}

// knownKeys are an entry's fields this version reads.
var knownKeys = []string{"path", "name", "last_opened", "archived"}

func (rec record) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(rec.ProjectEntry)
	if err != nil || len(rec.extra) == 0 {
		return b, err
	}
	return appendExtra(b, rec.extra)
}

// appendExtra adds extra's keys, sorted, to the JSON object b.
func appendExtra(b []byte, extra map[string]json.RawMessage) ([]byte, error) {
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := bytes.TrimSuffix(bytes.TrimSpace(b), []byte("}"))
	for _, k := range keys {
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(append(append(out, kb...), ':'), extra[k]...)
	}
	return append(out, '}'), nil
}

// state is the list as read: its records, warnings, and whether a write
// must keep the file aside first (bad) or is refused (newer).
type state struct {
	recs  []record
	warn  []contract.Problem
	bad   bool
	newer int
	extra map[string]json.RawMessage // the file's own unknown fields
}

func (s *state) entries() []core.ProjectEntry {
	out := make([]core.ProjectEntry, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, r.ProjectEntry)
	}
	return out
}

// find is the entry for the canonical path p: one stored as p, else one
// whose stored path resolves to p now (a project moved and linked back
// from its old name).
func (s *state) find(p string) int {
	if i := slices.IndexFunc(s.recs, func(r record) bool { return r.Path == p }); i >= 0 {
		return i
	}
	return slices.IndexFunc(s.recs, func(r record) bool {
		c, err := Canon(r.Path)
		return err == nil && c == p
	})
}

// read loads the list. A missing file is an empty list; one that does not
// read is an empty list and a warning (bad); an entry that does not read
// is skipped with a warning (bad too: the file is kept aside before it is
// rewritten without it).
func (r *Registry) read() *state {
	st := &state{}
	p := r.Path()
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return st
	case err != nil:
		return st.unreadable(p, err.Error())
	case info.Mode()&fs.ModeSymlink != 0:
		return st.unreadable(p, "it is a symbolic link, which DomainForge never follows")
	case !info.Mode().IsRegular():
		return st.unreadable(p, "it is not a regular file")
	case info.Size() > MaxBytes:
		return st.unreadable(p, fmt.Sprintf("it is larger than %d KiB", MaxBytes>>10))
	}
	f, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return st.unreadable(p, err.Error())
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(f, MaxBytes+1)); err != nil {
		return st.unreadable(p, err.Error())
	}
	if buf.Len() > MaxBytes {
		return st.unreadable(p, fmt.Sprintf("it is larger than %d KiB", MaxBytes>>10))
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &top); err != nil || top == nil {
		why := "it is not a JSON object"
		if err != nil {
			why = err.Error()
		}
		return st.unreadable(p, "it is not a list of projects: "+why)
	}
	var version int
	if v, ok := top["version"]; ok {
		if err := json.Unmarshal(v, &version); err != nil {
			return st.unreadable(p, "its version is not a number")
		}
	}
	var raws []json.RawMessage
	if v, ok := top["projects"]; ok {
		if err := json.Unmarshal(v, &raws); err != nil {
			return st.unreadable(p, "its projects are not a list")
		}
	}
	delete(top, "version")
	delete(top, "projects")
	if len(top) > 0 {
		st.extra = top
	}
	if version > Version {
		st.newer = version
		st.warn = append(st.warn, contract.Problem{Code: CodeNewerVersion, Severity: contract.SeverityWarning, Location: p,
			Message: fmt.Sprintf("the list of projects was written by a newer DomainForge (version %d; this one writes %d): it is shown as far as it reads, and not changed", version, Version),
			Hint:    "upgrade DomainForge"})
	}
	seen := map[string]bool{}
	skipped := 0
	for _, raw := range raws {
		var rec record
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &rec.ProjectEntry) != nil || json.Unmarshal(raw, &fields) != nil || !valid(rec.ProjectEntry) || seen[rec.Path] {
			skipped++
			continue
		}
		for _, k := range knownKeys {
			delete(fields, k)
		}
		if len(fields) > 0 {
			rec.extra = fields
		}
		seen[rec.Path] = true
		st.recs = append(st.recs, rec)
	}
	if skipped > 0 {
		st.bad = true
		st.warn = append(st.warn, contract.Problem{Code: core.CodeProjectsUnreadable, Severity: contract.SeverityWarning, Location: p,
			Message: fmt.Sprintf("%d %s of the list of projects %s malformed or repeated, so %s left out; the file is kept aside as %s.unreadable-<time> when the list is next changed",
				skipped, textsafe.Plural(skipped, "entry", "entries"), textsafe.Plural(skipped, "is", "are"), textsafe.Plural(skipped, "it is", "they are"), FileName)})
	}
	sortRecords(st.recs)
	return st
}

func (st *state) unreadable(p, why string) *state {
	st.recs, st.bad = nil, true
	st.warn = append(st.warn, contract.Problem{Code: core.CodeProjectsUnreadable, Severity: contract.SeverityWarning, Location: p,
		Message: "the list of projects does not read (" + why + "), so it starts empty; it is kept until the list is next changed, as " +
			FileName + ".unreadable-<time>",
	})
	return st
}

func valid(e core.ProjectEntry) bool {
	if e.Path == "" || len(e.Path) > maxField || len(e.Name) > maxField || !filepath.IsAbs(e.Path) || filepath.Clean(e.Path) != e.Path ||
		!utf8.ValidString(e.Path) || !utf8.ValidString(e.Name) || strings.ContainsAny(e.Path+e.Name, "\x00\n\r") {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, e.LastOpened)
	return err == nil
}

// opened is an entry's last-opened time (zero when it does not parse).
func opened(e core.ProjectEntry) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, e.LastOpened)
	return t
}

// sortRecords orders by last opened, newest first (by time, not text:
// fractions of a second differ in length), then path.
func sortRecords(rs []record) {
	slices.SortStableFunc(rs, func(a, b record) int {
		if c := opened(b.ProjectEntry).Compare(opened(a.ProjectEntry)); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
}

// capRecords drops entries past MaxEntries: the least recently opened that
// are not archived first, archived ones only when nothing else is left;
// never keep (the entry just touched).
func capRecords(rs []record, keep string) []record {
	for len(rs) > MaxEntries {
		i := -1
		for j := len(rs) - 1; j >= 0; j-- {
			if !rs[j].Archived && rs[j].Path != keep {
				i = j
				break
			}
		}
		if i < 0 {
			for j := len(rs) - 1; j >= 0; j-- {
				if rs[j].Path != keep {
					i = j
					break
				}
			}
		}
		rs = slices.Delete(rs, i, i+1)
	}
	return rs
}

type file struct {
	Version  int      `json:"version"`
	Projects []record `json:"projects"`
}

// write replaces the list: a temporary file created exclusively in the
// same directory, then renamed over it. A list that did not read is
// copied aside first under a name of its own; a symbolic link at the
// list's name is refused, and so is a list a newer version wrote. The
// caller holds the lock.
func (r *Registry) write(st *state, keep string) error {
	p := r.Path()
	if st.newer > 0 {
		return contract.Fail(contract.ExitConflict, CodeNewerVersion,
			fmt.Sprintf("%s was written by a newer DomainForge (version %d), so this one does not change it", p, st.newer), "upgrade DomainForge")
	}
	if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return contract.Fail(contract.ExitConflict, core.CodeProjectsUnreadable,
			p+" is a symbolic link; DomainForge never writes through one", "remove the link, then try again")
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return failed(p, err)
	}
	recs := st.recs
	sortRecords(recs)
	recs = capRecords(recs, keep)
	if recs == nil {
		recs = []record{}
	}
	data, err := json.Marshal(file{Version: Version, Projects: recs})
	if err == nil && len(st.extra) > 0 {
		data, err = appendExtra(data, st.extra)
	}
	var ind bytes.Buffer
	if err == nil {
		err = json.Indent(&ind, data, "", "  ")
	}
	if err != nil {
		return failed(p, err)
	}
	data = append(ind.Bytes(), '\n')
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
	if werr == nil && st.bad {
		werr = r.keepAside()
	}
	if werr != nil {
		_ = os.Remove(name)
		return failed(p, werr)
	}
	if err := os.Rename(name, p); err != nil {
		_ = os.Remove(name)
		return failed(p, err)
	}
	return nil
}

// keepAside copies the list that did not read to a new file,
// projects.json.unreadable-<time>[-n], created exclusively: an earlier
// copy is never overwritten.
func (r *Registry) keepAside() error {
	p := r.Path()
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return nil // nothing (or nothing DomainForge reads) to keep
	}
	src, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	base := p + ".unreadable-" + r.now().UTC().Format("20060102T150405.000000000Z")
	for n := 0; n < 1000; n++ {
		name := base
		if n > 0 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		dst, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, cerr := io.Copy(dst, src)
		if err := dst.Close(); cerr == nil {
			cerr = err
		}
		return cerr
	}
	return errors.New("too many copies of the unreadable list are kept beside it")
}

func failed(p string, err error) error {
	return contract.Fail(contract.ExitUnavailable, core.CodeProjectsUnreadable, "cannot write "+p+": "+err.Error(), "")
}

// abs is dir as the list keeps it: absolute, clean, with symbolic links
// resolved (Canon), so an alias of a listed project is the same entry.
func abs(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" || strings.ContainsAny(dir, "\x00\n\r") || !utf8.ValidString(dir) || len(dir) > maxField {
		return "", contract.Fail(contract.ExitUsage, core.CodeProjectBadDir, fmt.Sprintf("%q is not a directory name", dir), "")
	}
	a, err := Canon(dir)
	if err != nil {
		return "", contract.Fail(contract.ExitUsage, core.CodeProjectBadDir, "cannot resolve "+dir+": "+err.Error(), "")
	}
	return a, nil
}

// Canon is dir's canonical name: absolute, clean, and with every symbolic
// link resolved. A path that does not exist (yet) resolves its deepest
// existing ancestor and keeps the rest as given.
func Canon(dir string) (string, error) {
	a, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	a = filepath.Clean(a)
	var rest []string
	for cur := a; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{r}, rest...)...), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return a, nil
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// change runs f on the list under the lock and writes it when f reports a
// change. The lock file is waited for without holding r.mu, so a list or
// find in this process never waits behind another process's lock.
func (r *Registry) change(ctx context.Context, f func(st *state) (changed bool, keep string, err error)) error {
	unlock, err := r.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.read()
	changed, keep, err := f(st)
	if err != nil || !changed {
		return err
	}
	return r.write(st, keep)
}

// lock takes the list's lock file, waiting while another process holds it,
// at most r.wait and never past ctx. A lock that cannot be taken for any
// other reason (no locks on this file system, a read-only directory) is no
// reason to refuse the change: it goes ahead unlocked, and list says so
// (projects.unlocked).
func (r *Registry) lock(ctx context.Context) (func(), error) {
	name := r.Path() + ".lock"
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		r.setUnlocked(err.Error())
		return func() {}, nil
	}
	deadline := time.Now().Add(r.wait)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		unlock, busy, err := r.tryLock(name)
		switch {
		case err != nil:
			r.setUnlocked(err.Error())
			return func() {}, nil
		case !busy:
			r.setUnlocked("")
			return unlock, nil
		case time.Now().After(deadline):
			return nil, contract.Fail(contract.ExitUnavailable, CodeLocked,
				fmt.Sprintf("another DomainForge has held the list of projects' lock (%s) for more than %s", name, r.wait),
				lockHint(name))
		}
		select {
		case <-ctx.Done():
			return nil, contract.Fail(contract.ExitUnavailable, CodeLocked,
				"stopped waiting for the list of projects' lock ("+name+"): "+ctx.Err().Error(), "")
		case <-tick.C:
		}
	}
}

func (r *Registry) setUnlocked(why string) {
	r.mu.Lock()
	r.unlocked = why
	r.mu.Unlock()
}

// List implements core.Projects.
func (r *Registry) List(context.Context) (core.ProjectEntries, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.read()
	probs := st.warn
	if r.unlocked != "" {
		probs = append(probs, contract.Problem{Code: CodeUnlocked, Severity: contract.SeverityWarning, Location: r.Path() + ".lock",
			Message: "the list of projects was last changed without its lock (" + r.unlocked + "): two DomainForges changing it at once may lose a change"})
	}
	return core.ProjectEntries{Entries: st.entries(), Problems: probs}, nil
}

// Find implements core.Projects.
func (r *Registry) Find(dir string) (core.ProjectEntry, bool, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.read()
	if i := st.find(p); i >= 0 {
		return st.recs[i].ProjectEntry, true, nil
	}
	return core.ProjectEntry{}, false, nil
}

// Touch implements core.Projects.
func (r *Registry) Touch(ctx context.Context, dir, name string) (core.ProjectEntry, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, err
	}
	var out core.ProjectEntry
	err = r.change(ctx, func(st *state) (bool, string, error) {
		rec := record{ProjectEntry: core.ProjectEntry{Path: p}}
		if i := st.find(p); i >= 0 {
			rec = st.recs[i]
			rec.Path = p // by its canonical name from now on
			st.recs = slices.Delete(st.recs, i, i+1)
		}
		rec.Name = storedName(name)
		rec.LastOpened = r.now().UTC().Format(timeLayout)
		st.recs = append([]record{rec}, st.recs...)
		out = rec.ProjectEntry
		return true, p, nil
	})
	if err != nil {
		return core.ProjectEntry{}, err
	}
	return out, nil
}

// Update implements core.Projects.
func (r *Registry) Update(ctx context.Context, dir string, change func(e *core.ProjectEntry)) (core.ProjectEntry, bool, error) {
	p, err := abs(dir)
	if err != nil {
		return core.ProjectEntry{}, false, err
	}
	var out core.ProjectEntry
	found := false
	err = r.change(ctx, func(st *state) (bool, string, error) {
		i := st.find(p)
		if i < 0 {
			return false, "", nil
		}
		found = true
		before := st.recs[i].ProjectEntry
		e := before
		change(&e)
		e.Path, e.LastOpened, e.Name = before.Path, before.LastOpened, storedName(e.Name)
		out = e
		if e == before {
			return false, "", nil // nothing to write
		}
		st.recs[i].ProjectEntry = e
		return true, "", nil
	})
	if err != nil {
		return core.ProjectEntry{}, false, err
	}
	return out, found, nil
}

// Forget implements core.Projects.
func (r *Registry) Forget(ctx context.Context, dir string) (bool, error) {
	p, err := abs(dir)
	if err != nil {
		return false, err
	}
	found := false
	err = r.change(ctx, func(st *state) (bool, string, error) {
		i := st.find(p)
		if i < 0 {
			return false, "", nil
		}
		found = true
		st.recs = slices.Delete(st.recs, i, i+1)
		return true, "", nil
	})
	if err != nil {
		return false, err
	}
	return found, nil
}

// storedName keeps a cached name to one line of at most maxField bytes,
// cut on a rune boundary with no ellipsis. It is a stored value, not an
// echo (so not textsafe.Echo): cutting it again changes nothing, which
// Update's "nothing to write" check relies on.
func storedName(s string) string {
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
