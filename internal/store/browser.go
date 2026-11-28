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
	"unicode"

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

// TreeLoader is a Backend whose storage can hold what OPFS cannot: symbolic
// links, entries it does not read, and names that fold case (a project
// directory on disk, docs/playground.md, Disk projects). OpenBrowser uses
// LoadTree instead of Load when a Backend has it.
type TreeLoader interface {
	LoadTree(dir string) (Tree, error)
}

// Tree is what a TreeLoader's Load saw.
type Tree struct {
	Files map[string][]byte
	Dirs  []string
	// Links maps each symbolic link's path to its target; none is read
	// or followed.
	Links map[string]string
	// Skipped are the entries listed by name and never read.
	Skipped []Skipped
	// CaseInsensitive: the storage folds case, so every lookup does.
	CaseInsensitive bool
	// ModTimes are the files' modification times, where the storage has
	// them (a disk; OPFS has none: the zero time). project show's
	// generation time is the manifest's.
	ModTimes map[string]time.Time
}

// Skipped is an entry a Load listed and did not read.
type Skipped struct {
	Path string
	Kind SkipKind
	Size int64
	Why  string // "dot file", "dot directory", "not a regular file", ...
}

// SkipKind is what a skipped entry is.
type SkipKind int

// A skipped entry is a file (a dot file, one over the size cap), a
// directory (a dot directory, node_modules: its contents not walked) or
// something else (a FIFO, a device, a socket).
const (
	SkipFile SkipKind = iota
	SkipDir
	SkipOther
)

// Caps on a project the playground loads: entries are files and
// directories together, depth the directories along a path.
const (
	MaxBrowserEntries = model.MaxTreeEntries
	MaxBrowserDepth   = model.MaxTreeDepth
	MaxBrowserBytes   = model.MaxTreeBytes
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
// another tab has changed since.
//
// OPFS has no symbolic links, so there Lstat is Stat (O(1), so model.Lstat
// never lists a directory per write here) and ReadLink says no name is a
// link. A TreeLoader may report links and skipped entries: Lstat and
// ReadDir show them as they are, ReadLink gives a link's target, and
// opening, reading or writing one, or a path through one, is
// project.unreadable, never "missing" (nothing is ever followed or
// written through). With CaseInsensitive every lookup folds case, as the
// storage does, so a name is found under its spelling there.
type Browser struct {
	b       Backend
	dir     string
	label   string // how messages name the project: dir, or a Namer's name
	files   map[string][]byte
	dirs    map[string]bool
	links   map[string]string
	skipped map[string]Skipped
	mtimes  map[string]time.Time // a loaded file's, until it is written
	fold    bool
	index   map[string]string // fold key -> the stored spelling, when fold
	locked  error             // non-nil: every write fails with it
	wrote   bool              // a write reached the backend
}

var (
	_ core.Files    = (*Browser)(nil)
	_ fs.ReadLinkFS = (*Browser)(nil)
	_ fs.StatFS     = (*Browser)(nil)
)

// OpenBrowser loads dir from b. With locked set, the files are read-only
// and every write returns locked.
func OpenBrowser(b Backend, dir string, locked error) (*Browser, error) {
	t, err := loadTree(b, dir)
	if err != nil {
		return nil, err
	}
	label := dir
	if nm, ok := b.(Namer); ok {
		label = nm.ProjectName(dir)
	}
	if n := len(t.Files) + len(t.Dirs) + len(t.Links) + len(t.Skipped); n > MaxBrowserEntries {
		return nil, TooLarge(label, strconv.Itoa(n)+" files and directories, over "+strconv.Itoa(MaxBrowserEntries))
	}
	f := &Browser{
		b: b, dir: dir, label: label, files: make(map[string][]byte, len(t.Files)), dirs: map[string]bool{".": true},
		links: map[string]string{}, skipped: map[string]Skipped{}, mtimes: map[string]time.Time{}, fold: t.CaseInsensitive, locked: locked,
	}
	if f.fold {
		f.index = map[string]string{}
	}
	if err := f.fill(t); err != nil {
		return nil, err
	}
	if err := f.oneKindPerName(); err != nil {
		return nil, err
	}
	return f, nil
}

// loadTree is b's LoadTree when it has one, else its Load.
func loadTree(b Backend, dir string) (Tree, error) {
	if tl, ok := b.(TreeLoader); ok {
		return tl.LoadTree(dir)
	}
	files, dirs, err := b.Load(dir)
	return Tree{Files: files, Dirs: dirs}, err
}

// entry refuses a loaded path that is bad, too deep, or a second spelling
// of a name on a folding storage.
func (f *Browser) entry(name string, dirDepth int) error {
	if !fs.ValidPath(name) || name == "." {
		return badLoad(f.label, "it names a bad path "+strconv.Quote(name), "run the command again")
	}
	if depth(name)+dirDepth > MaxBrowserDepth {
		return TooLarge(f.label, "nested over "+strconv.Itoa(MaxBrowserDepth)+" directories deep")
	}
	if f.fold {
		if other, ok := f.index[foldKey(name)]; ok && other != name {
			return twoSpellings(f.label, other, name)
		}
	}
	return nil
}

// fill takes t into memory, checking each entry and the byte cap.
func (f *Browser) fill(t Tree) error {
	add := func(name string, dirDepth int, put func()) error {
		if err := f.entry(name, dirDepth); err != nil {
			return err
		}
		put()
		f.note(name)
		return f.loadParents(name)
	}
	total := 0
	for name, data := range t.Files {
		if total += len(data); total > MaxBrowserBytes {
			return TooLarge(f.label, "over "+strconv.Itoa(MaxBrowserBytes>>20)+" MiB")
		}
		if err := add(name, 0, func() { f.files[name] = data; f.mtimes[name] = t.ModTimes[name] }); err != nil {
			return err
		}
	}
	for _, d := range t.Dirs {
		if err := add(d, 1, func() { f.dirs[d] = true }); err != nil {
			return err
		}
	}
	for name, target := range t.Links {
		if err := add(name, 0, func() { f.links[name] = target }); err != nil {
			return err
		}
	}
	for _, s := range t.Skipped {
		if err := add(s.Path, 0, func() { f.skipped[s.Path] = s }); err != nil {
			return err
		}
	}
	return nil
}

// oneKindPerName refuses a load that lists a path as two kinds: a backend
// that does is broken.
func (f *Browser) oneKindPerName() error {
	for p := range f.links {
		if _, ok := f.files[p]; ok || f.dirs[p] {
			return badLoad(f.label, strconv.Quote(p)+" is listed as a link and as something else", "run the command again")
		}
	}
	for p := range f.skipped {
		_, isLink := f.links[p]
		if _, ok := f.files[p]; ok || f.dirs[p] || isLink {
			return badLoad(f.label, strconv.Quote(p)+" is listed as skipped and as something else", "run the command again")
		}
	}
	return nil
}

// badLoad is a load the Browser refuses (exit 4, project.unreadable),
// naming the project as messages do (its label: a disk project's name).
func badLoad(label, why, hint string) error {
	return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot load project "+label+": "+why, hint)
}

// twoSpellings is a load holding two spellings of one name on a folding
// disk.
func twoSpellings(label, a, b string) error {
	return badLoad(label, strconv.Quote(a)+" and "+strconv.Quote(b)+" are one name on a case-insensitive disk",
		"rename one of them on disk")
}

// depth is how many directories a path is under: a.yaml 0, a/b.yaml 1.
func depth(name string) int { return strings.Count(name, "/") }

// TooLarge is a project over the caps (exit 2).
func TooLarge(dir, why string) error {
	return contract.Fail(contract.ExitUsage, model.CodeProjectTooLarge, "project "+dir+" is too large: "+why,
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

// notFollowed is a path the playground does not read or write: a link, or
// an entry the backend skipped (exit 4).
func notFollowed(name, why string) *contract.Error {
	return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
		name+" "+why, "open the project with the CLI or the TUI")
}

// Wrote reports whether a write, rename or remove reached the backend.
func (f *Browser) Wrote() bool { return f.wrote }

// foldKey is name with every rune replaced by the smallest of its simple
// case folding orbit: two names have one key exactly when
// strings.EqualFold says they are equal.
func foldKey(name string) string {
	return strings.Map(func(r rune) rune {
		m := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			m = min(m, f)
		}
		return m
	}, name)
}

// note records name's spelling for folded lookups.
func (f *Browser) note(name string) {
	if f.fold {
		f.index[foldKey(name)] = name
	}
}

// forget drops name's spelling, if it is the one recorded.
func (f *Browser) forget(name string) {
	if f.fold && f.index[foldKey(name)] == name {
		delete(f.index, foldKey(name))
	}
}

// loadParents is addParents for a loaded path, refusing a directory the
// load already holds under another spelling on a folding storage
// (A/x.yaml and a/y.yaml with neither directory listed).
func (f *Browser) loadParents(name string) error {
	if f.fold {
		for d := path.Dir(name); d != "."; d = path.Dir(d) {
			if other, ok := f.index[foldKey(d)]; ok && other != d {
				return twoSpellings(f.label, other, d)
			}
		}
	}
	f.addParents(name)
	return nil
}

// addParents records name's directories. A write's name is real(), so its
// directories already have their stored spelling.
func (f *Browser) addParents(name string) {
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		if !f.dirs[d] {
			f.dirs[d] = true
			f.note(d)
		}
	}
}

// exists reports whether name, spelled as stored, is any entry.
func (f *Browser) exists(name string) bool {
	if name == "." || f.dirs[name] {
		return true
	}
	if _, ok := f.files[name]; ok {
		return true
	}
	if _, ok := f.links[name]; ok {
		return true
	}
	_, ok := f.skipped[name]
	return ok
}

// real is name as the storage spells it: unchanged unless the storage
// folds case, where each leading part that exists under another spelling
// takes that spelling (contexts/ordering/new.yaml under a stored
// contexts/Ordering is contexts/Ordering/new.yaml), as the disk would
// resolve it.
func (f *Browser) real(name string) string {
	if !f.fold || name == "." || f.exists(name) {
		return name
	}
	if s, ok := f.index[foldKey(name)]; ok {
		return s
	}
	segs := strings.Split(name, "/")
	actual := "."
	for i, seg := range segs {
		p := path.Join(actual, seg)
		if s, ok := f.index[foldKey(p)]; ok {
			p = s
		} else if !f.exists(p) {
			return path.Join(append([]string{actual}, segs[i:]...)...)
		}
		actual = p
	}
	return actual
}

// through refuses name when it, or (with parents only) one of its
// directories, is a link or a skipped entry. name is spelled as stored.
func (f *Browser) through(op, name string, parentsOnly bool) error {
	p := name
	if parentsOnly {
		p = path.Dir(name)
	}
	for ; p != "." && p != "/" && p != ""; p = path.Dir(p) {
		if target, ok := f.links[p]; ok {
			return pathErr(op, name, notFollowed(p, "is a symbolic link (to "+target+"): the playground does not follow links"))
		}
		if s, ok := f.skipped[p]; ok {
			return pathErr(op, name, notFollowed(p, "is not read by the playground ("+s.Why+")"))
		}
	}
	return nil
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

// Skipped reports whether name is an entry the backend listed and did not
// read (a dot entry, node_modules, an oversized or irregular file): it is
// there, and never read. bundle's walks leave it out of what they read.
func (f *Browser) Skipped(name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	_, ok := f.skipped[f.real(name)]
	return ok
}

// Stat implements fs.StatFS: a skipped entry is described (it is there), a
// link is refused (Stat follows, and nothing is followed here).
func (f *Browser) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("stat", name, fs.ErrInvalid)
	}
	r := f.real(name)
	if err := f.through("stat", r, true); err != nil {
		return nil, err
	}
	if s, ok := f.skipped[r]; ok {
		return skippedInfo(path.Base(name), s), nil
	}
	if _, ok := f.links[r]; ok {
		return nil, f.through("stat", r, false)
	}
	return f.Lstat(name)
}

// Open implements fs.FS.
func (f *Browser) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("open", name, fs.ErrInvalid)
	}
	r := f.real(name)
	if err := f.through("open", r, false); err != nil {
		return nil, err
	}
	if data, ok := f.files[r]; ok {
		return &memFile{info: memInfo{name: path.Base(name), size: int64(len(data)), mod: f.mtimes[r]}, r: bytes.NewReader(data)}, nil
	}
	if f.dirs[r] {
		return &memDir{info: memInfo{name: path.Base(name), dir: true}, entries: f.entries(r)}, nil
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
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: n, size: int64(len(data)), mod: f.mtimes[p]}))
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
	for p := range f.links {
		if n, ok := child(p); ok {
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: n, typ: fs.ModeSymlink}))
		}
	}
	for p, s := range f.skipped {
		if n, ok := child(p); ok {
			out = append(out, fs.FileInfoToDirEntry(skippedInfo(n, s)))
		}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

// skippedInfo describes a skipped entry as it is: a file with its size, a
// directory, or something irregular.
func skippedInfo(name string, s Skipped) memInfo {
	switch s.Kind {
	case SkipFile:
		return memInfo{name: name, size: s.Size}
	case SkipDir:
		return memInfo{name: name, dir: true}
	}
	return memInfo{name: name, typ: fs.ModeIrregular}
}

// Lstat implements fs.ReadLinkFS: name itself is described, a link or a
// skipped entry included, never followed.
func (f *Browser) Lstat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("lstat", name, fs.ErrInvalid)
	}
	r := f.real(name)
	if err := f.through("lstat", r, true); err != nil {
		return nil, err
	}
	base := path.Base(name)
	if data, ok := f.files[r]; ok {
		return memInfo{name: base, size: int64(len(data)), mod: f.mtimes[r]}, nil
	}
	if f.dirs[r] {
		return memInfo{name: base, dir: true}, nil
	}
	if _, ok := f.links[r]; ok {
		return memInfo{name: base, typ: fs.ModeSymlink}, nil
	}
	if s, ok := f.skipped[r]; ok {
		return skippedInfo(base, s), nil
	}
	return nil, pathErr("lstat", name, fs.ErrNotExist)
}

// ReadLink implements fs.ReadLinkFS: a link's target; any other name is
// not a link.
func (f *Browser) ReadLink(name string) (string, error) {
	if _, err := f.Lstat(name); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) && errors.Is(pe.Err, fs.ErrNotExist) {
			return "", pathErr("readlink", name, fs.ErrNotExist)
		}
		return "", err
	}
	if target, ok := f.links[f.real(name)]; ok {
		return target, nil
	}
	return "", pathErr("readlink", name, fs.ErrInvalid)
}

// ReadFile implements fs.ReadFileFS; the caller owns the copy.
func (f *Browser) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, pathErr("read", name, fs.ErrInvalid)
	}
	r := f.real(name)
	if err := f.through("read", r, false); err != nil {
		return nil, err
	}
	data, ok := f.files[r]
	if !ok {
		if f.dirs[r] {
			return nil, pathErr("read", name, errors.New("is a directory"))
		}
		return nil, pathErr("read", name, fs.ErrNotExist)
	}
	return bytes.Clone(data), nil
}

// WriteFile creates or replaces name, making its parent directories. On a
// case-folding storage an existing file keeps its spelling.
func (f *Browser) WriteFile(name string, data []byte) error {
	if err := f.check("write", name); err != nil {
		return err
	}
	r := f.real(name)
	if err := f.through("write", r, false); err != nil {
		return err
	}
	if f.dirs[r] {
		return pathErr("write", name, errors.New("is a directory"))
	}
	if err := f.parentsAreDirs("write", r); err != nil {
		return err
	}
	f.wrote = true // even a failed write may have changed something
	if err := f.b.Write(f.dir, r, data); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	f.files[r] = bytes.Clone(data)
	delete(f.mtimes, r)
	f.note(r)
	f.addParents(r)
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

// WriteNew creates name only if nothing is there (under any spelling, on a
// case-folding storage; a link or a skipped entry is something). OPFS has
// no exclusive create, so there this is the snapshot's check; it holds
// because the tab owns the project's lock and runs one command at a time.
// A disk project's backend (HTTPBackend) creates exclusively on the
// server under the command's write lease, whatever the Web Lock says.
func (f *Browser) WriteNew(name string, data []byte) error {
	if err := f.check("write", name); err != nil {
		return err
	}
	if f.exists(f.real(name)) {
		return pathErr("write", name, fs.ErrExist)
	}
	return f.WriteFile(name, data)
}

// Rename moves the file oldname to newname, replacing newname. On a
// case-folding storage a newname that is there under another spelling is
// replaced where it is and keeps that spelling; two spellings of one name
// are one file, so renaming it onto itself changes nothing.
func (f *Browser) Rename(oldname, newname string) error {
	if err := f.check("rename", oldname); err != nil {
		return err
	}
	if err := f.check("rename", newname); err != nil {
		return err
	}
	ro, rn := f.real(oldname), f.real(newname)
	if err := f.through("rename", ro, false); err != nil {
		return err
	}
	if err := f.through("rename", rn, false); err != nil {
		return err
	}
	data, ok := f.files[ro]
	if !ok {
		if f.dirs[ro] {
			return pathErr("rename", oldname, errors.New("renaming a directory is not supported here"))
		}
		return pathErr("rename", oldname, fs.ErrNotExist)
	}
	if f.dirs[rn] {
		return pathErr("rename", newname, errors.New("is a directory"))
	}
	if err := f.parentsAreDirs("rename", rn); err != nil {
		return err
	}
	if ro == rn {
		return nil
	}
	f.wrote = true
	spelled := rn
	if sr, ok := f.b.(SpellingRenamer); ok {
		s, err := sr.RenameSpelled(f.dir, ro, rn)
		if err != nil {
			return fmt.Errorf("rename %s to %s: %w", oldname, newname, err)
		}
		if s != rn && f.fold && foldKey(s) == foldKey(rn) {
			spelled = s // the disk kept another spelling: key the file as it does
		}
	} else if err := f.b.Rename(f.dir, ro, rn); err != nil {
		return fmt.Errorf("rename %s to %s: %w", oldname, newname, err)
	}
	delete(f.files, ro)
	f.forget(ro)
	f.mtimes[spelled] = f.mtimes[ro]
	delete(f.mtimes, ro)
	if spelled != rn {
		delete(f.files, rn)
		delete(f.mtimes, rn)
		f.forget(rn)
	}
	f.files[spelled] = data
	f.note(spelled)
	f.addParents(spelled)
	return nil
}

// Remove deletes name, a file or an empty directory (a link or a skipped
// entry in it makes it not empty).
func (f *Browser) Remove(name string) error {
	if err := f.check("remove", name); err != nil {
		return err
	}
	r := f.real(name)
	if err := f.through("remove", r, false); err != nil {
		return err
	}
	_, isFile := f.files[r]
	switch {
	case isFile:
	case f.dirs[r]:
		if len(f.entries(r)) > 0 {
			return pathErr("remove", name, errors.New("directory not empty"))
		}
	default:
		return pathErr("remove", name, fs.ErrNotExist)
	}
	f.wrote = true
	if err := f.b.Remove(f.dir, r); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	delete(f.files, r)
	delete(f.mtimes, r)
	delete(f.dirs, r)
	f.forget(r)
	return nil
}

type memInfo struct {
	name string
	size int64
	dir  bool
	typ  fs.FileMode // a link's or an irregular entry's type bits
	mod  time.Time
}

func (i memInfo) Name() string { return i.name }
func (i memInfo) Size() int64  { return i.size }
func (i memInfo) Mode() fs.FileMode {
	switch {
	case i.dir:
		return fs.ModeDir | 0o755
	case i.typ&fs.ModeSymlink != 0:
		return fs.ModeSymlink | 0o777
	}
	return i.typ | 0o644
}
func (i memInfo) ModTime() time.Time { return i.mod }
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
