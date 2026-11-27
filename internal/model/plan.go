package model

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Plan computes the files that represent p and compares them with fsys. It
// does not change p or fsys, so two plans of the same state are identical.
//
// It refuses:
//   - (exit 1) a model whose files would collide or that cannot be written:
//     duplicate names, names that map to the same file, empty or
//     non-identifier names, reserved names, or invalid UTF-8;
//   - (exit 70, a caller bug) an element with no identity: call AssignIDs;
//   - (exit 5, model.conflict) a write that would lose someone's work: a
//     loaded file changed or deleted since Load, a file it would overwrite
//     that Load never read, or a model file that appeared since Load in a
//     directory it writes. It never removes a file Load did not read.
//
// Output is deterministic: fixed key order, lists in model order, meta:
// last, no timestamps. Every rendered file is parsed back and compared with
// the model before anything is planned (model.render_mismatch, exit 70,
// otherwise). Model files are machine-formatted, so comments in them are
// not kept. domainforge.yaml is edited in place: only project: and meta:
// change, and the file is left alone when they have not.
//
// It does not rewrite stale names in references; see RewriteStaleNames.
func Plan(p *Project, fsys fs.FS) (*Changes, error) {
	if probs := blockingProblems(p); len(probs) > 0 {
		return nil, contract.Problems(contract.ExitInvalid, probs)
	}
	if err := checkIDs(p); err != nil {
		return nil, err
	}
	next := Clone(p)
	files, err := render(next, fsys)
	if err != nil {
		return nil, err
	}
	return planRendered(p, next, fsys, files)
}

// planRendered is Plan after rendering: every file must read back as the
// model (model.render_mismatch otherwise, before anything is planned),
// then the files are checked against the load baseline.
func planRendered(p, next *Project, fsys fs.FS, files []rendered) (*Changes, error) {
	var bad []contract.Problem
	for _, f := range files {
		if msg := f.verify(f.data); msg != "" {
			bad = append(bad, contract.Problem{
				Code: CodeRenderMismatch, Severity: contract.SeverityError, Location: f.path,
				Message: "DomainForge would write " + f.path + " in a form it cannot read back (" + msg + "); nothing was written. This is a bug: please report it",
			})
		}
	}
	if len(bad) > 0 {
		return nil, contract.Problems(contract.ExitInternal, bad)
	}
	ch, err := diff(fsys, p.loaded, files)
	if err != nil {
		return nil, err
	}
	ch.source, ch.next = p, next
	return ch, nil
}

// diff turns the rendered files into changes, checking each against the
// load baseline (path -> hash).
func diff(fsys fs.FS, baseline map[string]string, files []rendered) (*Changes, error) {
	pl := &planner{fsys: fsys, dirs: newDirCache(fsys), baseline: baseline, targets: map[string]bool{}, next: map[string]string{}, onDisk: map[string]string{}}
	// Where each loaded file is now, in the disk's spelling: a file loaded
	// or created as contexts/ordering/… may live in contexts/Ordering/….
	for name, h := range baseline {
		loc, exists, err := pl.dirs.locate(name)
		if err != nil {
			return nil, err
		}
		if exists {
			pl.onDisk[loc] = h
		}
	}
	ch := &Changes{Files: []Change{}}
	for _, f := range files {
		c, err := pl.file(f)
		if err != nil {
			return nil, err
		}
		if c != nil {
			ch.Files = append(ch.Files, *c)
		}
	}
	if err := pl.moves(ch); err != nil {
		return nil, err
	}
	if err := pl.deletes(ch); err != nil {
		return nil, err
	}
	if err := pl.newcomers(ch); err != nil {
		return nil, err
	}
	if len(pl.conflicts) > 0 {
		return nil, contract.Problems(contract.ExitConflict, pl.conflicts)
	}
	slices.SortFunc(ch.Files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	ch.baseline = pl.next
	return ch, nil
}

type planner struct {
	fsys      fs.FS
	dirs      *dirCache // Plan reads; nothing writes until Apply
	baseline  map[string]string
	targets   map[string]bool   // on-disk paths the model maps to
	next      map[string]string // the baseline after the write
	moved     map[string]bool   // move sources
	onDisk    map[string]string // baseline by on-disk spelling
	conflicts []contract.Problem
}

func (pl *planner) conflict(file, why string) {
	pl.conflicts = append(pl.conflicts, contract.Problem{
		Code: CodeConflict, Severity: contract.SeverityError, Location: file,
		Message: file + " " + why, Hint: reloadHint,
	})
}

// loaded returns the baseline hash of a file, by its baseline name or by
// where that file is on disk now.
func (pl *planner) loaded(name string) (string, bool) {
	if h, ok := pl.baseline[name]; ok {
		return h, true
	}
	h, ok := pl.onDisk[name]
	return h, ok
}

// file plans one rendered file.
func (pl *planner) file(f rendered) (*Change, error) {
	target, exists, err := pl.dirs.locate(f.path)
	if err != nil {
		return nil, err
	}
	pl.targets[target] = true
	pl.next[target] = HashOf(f.data)
	h, wasLoaded := pl.loaded(target)
	if !exists {
		if _, exact := pl.baseline[target]; exact {
			pl.conflict(target, "was deleted since the project was loaded")
		}
		c := &Change{Op: OpCreate, Path: target, Data: f.data}
		if _, fromLoaded := pl.loaded(f.from); f.from != "" && fromLoaded {
			c.Op, c.From = OpMove, f.from
		}
		return c, nil
	}
	cur, err := readOptional(pl.fsys, target)
	if err != nil {
		return nil, err
	}
	same := bytes.Equal(cur, f.data)
	switch {
	case f.path == ProjectFile && !wasLoaded:
		// Shared with tool config: merged, not overwritten, unless it is
		// already some other project's.
		if hasProjectKey(cur) && !same {
			pl.conflict(target, "already describes a project that was not loaded")
		}
	case !wasLoaded && !same:
		pl.conflict(target, "exists but was not loaded; DomainForge does not overwrite files it did not read")
	case wasLoaded && HashOf(cur) != h:
		pl.conflict(target, "changed since the project was loaded")
	}
	if same {
		return nil, nil
	}
	return &Change{Op: OpUpdate, Path: target, Old: cur, Data: f.data}, nil
}

// moves checks each move's source and records its bytes; a source that is
// itself a target (two names swapped) is not removed, so the change is a
// plain create.
func (pl *planner) moves(ch *Changes) error {
	pl.moved = map[string]bool{}
	for i := range ch.Files {
		c := &ch.Files[i]
		if c.Op != OpMove {
			continue
		}
		cur, err := readOptional(pl.fsys, c.From)
		if err != nil {
			return err
		}
		if cur == nil || pl.targets[c.From] {
			c.Op, c.From = OpCreate, ""
			continue
		}
		if h, _ := pl.loaded(c.From); HashOf(cur) != h {
			pl.conflict(c.From, "changed since the project was loaded")
		}
		c.Old = cur
		pl.moved[c.From] = true
	}
	return nil
}

// deletes removes loaded files the model no longer maps to. Only loaded
// files are ever removed.
func (pl *planner) deletes(ch *Changes) error {
	for _, name := range slices.Sorted(maps.Keys(pl.baseline)) {
		if pl.targets[name] || pl.moved[name] {
			continue
		}
		// The same file under another spelling (a case-insensitive disk)
		// is a target, not an orphan.
		loc, _, err := pl.dirs.locate(name)
		if err != nil {
			return err
		}
		if pl.targets[loc] || pl.moved[loc] {
			continue
		}
		cur, err := readOptional(pl.fsys, name)
		if err != nil {
			return err
		}
		if cur == nil {
			continue // already gone
		}
		if HashOf(cur) != pl.baseline[name] {
			pl.conflict(name, "changed since the project was loaded")
			continue
		}
		ch.Files = append(ch.Files, Change{Op: OpDelete, Path: name, Old: cur})
	}
	return nil
}

// newcomers refuses a write into a directory that holds a model file the
// project did not load: someone else's new context or object.
func (pl *planner) newcomers(ch *Changes) error {
	dirs := map[string]bool{}
	for _, c := range ch.Files {
		for _, p := range []string{c.Path, c.From} {
			// Touching any file of a context touches the whole context:
			// its context.yaml, its objects/ and its flows/.
			if parts := strings.Split(p, "/"); len(parts) >= 3 && parts[0] == ContextsDir {
				dirs[ContextsDir+"/"+parts[1]] = true
				dirs[ContextsDir+"/"+parts[1]+"/objects"] = true
				dirs[ContextsDir+"/"+parts[1]+"/flows"] = true
			} else if isShardPath(p) {
				// A shard written means its directory: a shard that
				// appeared since load is someone else's.
				dirs[path.Dir(p)] = true
			}
		}
	}
	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		entries, err := pl.dirs.readDir(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return unreadable(d, err)
		}
		for _, e := range entries {
			name := d + "/" + e.Name()
			if !isModelFile(name, e) || pl.targets[name] {
				continue
			}
			if _, ok := pl.loaded(name); !ok {
				pl.conflict(name, "appeared since the project was loaded")
			}
		}
	}
	return nil
}

func isModelFile(name string, e fs.DirEntry) bool {
	if e.IsDir() {
		return false
	}
	if isShardPath(name) {
		return true
	}
	parts := strings.Split(name, "/")
	switch {
	case len(parts) == 3:
		return parts[2] == "context.yaml"
	case len(parts) == 4 && (parts[2] == "objects" || parts[2] == "flows"):
		return strings.HasSuffix(parts[3], ".yaml")
	}
	return false
}

// locate finds where a wanted path is on disk, in the disk's spelling.
// Each leading part that exists is spelled as its directory lists it, so on
// a case-insensitive disk contexts/ordering/… is found as contexts/Ordering/…
// whether or not the file itself exists yet; the file is then written in
// place rather than created again and removed. On a case-sensitive disk a
// differently spelled directory does not exist, and the wanted spelling is
// kept.
func (dc *dirCache) locate(want string) (string, bool, error) {
	segs := strings.Split(want, "/")
	actual := "."
	for i, seg := range segs {
		err := dc.stat(strings.Join(segs[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			return path.Join(append([]string{actual}, segs[i:]...)...), false, nil
		}
		if err != nil {
			return "", false, unreadable(want, err)
		}
		actual = path.Join(actual, dc.listedName(actual, seg))
	}
	return actual, true, nil
}

// listedName is seg as dir's listing spells it: exactly when it can, else
// the entry equal to it ignoring case, else seg.
func (dc *dirCache) listedName(dir, seg string) string {
	entries, err := dc.readDir(dir)
	if err != nil {
		return seg
	}
	match := seg
	for _, e := range entries {
		if e.Name() == seg {
			return seg
		}
		if match == seg && strings.EqualFold(e.Name(), seg) {
			match = e.Name()
		}
	}
	return match
}

// dirCache remembers directory listings and stats for one Plan, which
// would otherwise list a directory once per file in it (quadratic in the
// objects of a context).
type dirCache struct {
	fsys  fs.FS
	dirs  map[string]dirListing
	stats map[string]error
}

type dirListing struct {
	entries []fs.DirEntry
	err     error
}

func newDirCache(fsys fs.FS) *dirCache {
	return &dirCache{fsys: fsys, dirs: map[string]dirListing{}, stats: map[string]error{}}
}

func (dc *dirCache) readDir(dir string) ([]fs.DirEntry, error) {
	l, ok := dc.dirs[dir]
	if !ok {
		l.entries, l.err = fs.ReadDir(dc.fsys, dir)
		dc.dirs[dir] = l
	}
	return l.entries, l.err
}

func (dc *dirCache) stat(name string) error {
	err, ok := dc.stats[name]
	if !ok {
		_, err = fs.Stat(dc.fsys, name)
		dc.stats[name] = err
	}
	return err
}

func hasProjectKey(data []byte) bool {
	var top map[string]any
	return yaml.Unmarshal(data, &top) == nil && top["project"] != nil
}
