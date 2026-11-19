package model

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised by Plan, Apply and Save.
const (
	CodeConflict       = "model.conflict"
	CodeRenderMismatch = "model.render_mismatch"
	CodeWriteFailed    = "project.write_failed"
)

const reloadHint = "reload the project and run the command again"

// FS is a writable project directory, the same shape as core.Files: names
// are slash-separated and relative to the project root, Open lists
// directories, WriteFile creates parent directories, WriteNew creates a
// file that must not exist yet (fs.ErrExist for anything there, a symbolic
// link included: it never follows one), Rename replaces its target, and
// Remove deletes a file or an empty directory.
type FS interface {
	fs.ReadFileFS
	WriteFile(name string, data []byte) error
	WriteNew(name string, data []byte) error
	Rename(oldname, newname string) error
	Remove(name string) error
}

// Change operations.
const (
	OpCreate = "create" // a new file
	OpUpdate = "update" // new bytes for an existing file
	OpMove   = "move"   // a renamed context or object: From is removed, Path written
	OpDelete = "delete" // a loaded file nothing maps to any more
)

// Change is one file operation. Old and Data hold the bytes before and
// after, so a caller can show a unified diff: Old is nil for a create, Data
// is nil for a delete, and for a move Old is From's bytes.
type Change struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	From string `json:"from,omitempty"`
	Old  []byte `json:"-"`
	Data []byte `json:"-"`
}

// Changes are the file operations that bring a project directory in line
// with a model, sorted by path.
type Changes struct {
	Files []Change `json:"files"`

	source   *Project          // the project the plan was made from
	next     *Project          // the planned model, URIs and positions settled
	baseline map[string]string // the load baseline once applied
}

// Empty reports whether there is nothing to do.
func (c *Changes) Empty() bool { return len(c.Files) == 0 }

// Save gives new elements identities from ids (AssignIDs), plans the write
// (Plan) and applies it (Apply). Afterwards p's URIs, refs and positions
// describe the files as written, and its load baseline is the new files, so
// it can be changed and saved again. On a failed Apply it returns what was
// applied with the error, and p's URIs and positions are left as they were.
func Save(p *Project, fsys FS, ids IDs) (*Changes, error) {
	if err := AssignIDs(p, ids); err != nil {
		return nil, err
	}
	ch, err := Plan(p, fsys)
	if err != nil {
		return nil, err
	}
	return Commit(p, fsys, ch)
}

// Commit applies a plan made from p (Apply) and brings p up to date with
// what was written, so a caller can show a Plan as a dry run and then
// commit that same plan. On success p's URIs, refs and positions describe
// the written files and its load baseline is the new files. On a failure
// partway, the baseline takes in the changes that were applied (so the
// same project saves again once the cause is fixed) and the error is
// returned with them. A plan made from another project is refused.
func Commit(p *Project, fsys FS, ch *Changes) (*Changes, error) {
	if ch.source != p {
		return nil, &contract.Error{Exit: contract.ExitInternal, Problems: []contract.Problem{{
			Code: CodeMissingID, Severity: contract.SeverityError,
			Message: "Commit was given a plan made from a different project; call Plan on this project first",
		}}}
	}
	done, err := Apply(fsys, ch)
	if err != nil {
		p.loaded = foldApplied(p.loaded, done)
		return done, err
	}
	adopt(p, ch.next)
	p.loaded = ch.baseline
	return done, nil
}

// foldApplied returns the baseline after the changes in done: written files
// at the hash of their new bytes, removed ones gone.
func foldApplied(base map[string]string, done *Changes) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for _, c := range done.Files {
		switch c.Op {
		case OpDelete:
			delete(out, c.Path)
		case OpMove:
			delete(out, c.From)
			out[c.Path] = hashOf(c.Data)
		default:
			out[c.Path] = hashOf(c.Data)
		}
	}
	return out
}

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
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	if err := checkIDs(p); err != nil {
		return nil, err
	}
	next := Clone(p)
	files, err := render(next, fsys)
	if err != nil {
		return nil, err
	}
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
		return nil, &contract.Error{Exit: contract.ExitInternal, Problems: bad}
	}
	ch, err := diff(fsys, p.loaded, files)
	if err != nil {
		return nil, err
	}
	ch.source, ch.next = p, next
	return ch, nil
}

// rendered is one file as it should be. from is the file its element was
// loaded from, when that differs (a rename); verify parses data back,
// compares it with the model, and records the elements' new positions.
type rendered struct {
	path   string
	from   string
	data   []byte
	verify func(data []byte) string
}

func render(p *Project, fsys fs.FS) ([]rendered, error) {
	r := Resolve(p)
	var files []rendered
	add := func(file, from string, n *yaml.Node, verify func([]byte) string) error {
		data, err := encode(n)
		if err != nil {
			return &contract.Error{Exit: contract.ExitInternal, Err: err, Problems: []contract.Problem{{
				Code: CodeRenderMismatch, Severity: contract.SeverityError, Location: file,
				Message: fmt.Sprintf("render %s: %v", file, err),
			}}}
		}
		if from == file {
			from = ""
		}
		files = append(files, rendered{path: file, from: from, data: data, verify: verify})
		return nil
	}
	if err := add(GlossaryFile, "", renderGlossary(p), verifyGlossary(p)); err != nil {
		return nil, err
	}
	if err := add(RequirementsFile, "", renderRequirements(p), verifyRequirements(p)); err != nil {
		return nil, err
	}
	for _, c := range p.Contexts {
		from := c.Pos.File
		if err := add(ContextFile(c), from, renderContext(p, r, c), verifyContext(c)); err != nil {
			return nil, err
		}
		for _, o := range c.Objects {
			from := o.Pos.File
			if err := add(ObjectFile(c, o), from, renderObject(p, r, c, o), verifyObject(o)); err != nil {
				return nil, err
			}
		}
		for _, f := range c.Flows {
			from := f.Pos.File
			if err := add(FlowFile(c, f), from, renderFlow(p, r, c, f), verifyFlow(f)); err != nil {
				return nil, err
			}
		}
	}
	current, err := readOptional(fsys, ProjectFile)
	if err != nil {
		return nil, err
	}
	if current == nil {
		current = p.seed
	}
	pf, err := renderProjectFile(current, p)
	if err != nil {
		return nil, err
	}
	files = append(files, rendered{path: ProjectFile, data: pf, verify: verifyProject(p)})
	slices.SortFunc(files, func(a, b rendered) int { return strings.Compare(a.path, b.path) })
	return files, nil
}

// sameJSON compares two values as their JSON: what people write, with
// positions left out and nil and empty lists alike.
func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// readBack parses one rendered file strictly, as Load would.
func readBack(file string, data []byte) (*yaml.Node, decoder, func() string) {
	var probs []contract.Problem
	d := decoder{file: file, probs: &probs}
	root := d.parse(data)
	return root, d, func() string {
		if len(probs) > 0 {
			return probs[0].Message
		}
		return ""
	}
}

func verifyObject(o *Object) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		got := decodeObject(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, o) {
			return "object " + o.Name + " reads back differently"
		}
		o.Pos.Line = got.Pos.Line
		for i, f := range o.Fields {
			f.Pos.Line = got.Fields[i].Pos.Line
		}
		for i, m := range o.Machines {
			gm := got.Machines[i]
			m.Pos.Line = gm.Pos.Line
			for j, st := range m.States {
				st.Pos.Line = gm.States[j].Pos.Line
			}
			for j, t := range m.Transitions {
				t.Pos.Line = gm.Transitions[j].Pos.Line
			}
		}
		for i, rl := range o.Rules {
			rl.Pos.Line = got.Rules[i].Pos.Line
			for j, t := range rl.Tests {
				t.Pos.Line = got.Rules[i].Tests[j].Pos.Line
			}
		}
		return ""
	}
}

func verifyFlow(f *Flow) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		got := decodeFlow(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, f) {
			return "flow " + f.Name + " reads back differently"
		}
		f.Pos.Line = got.Pos.Line
		for i, s := range f.Steps {
			s.Pos.Line = got.Steps[i].Pos.Line
		}
		return ""
	}
}

func verifyContext(c *Context) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		got, _ := decodeContext(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		want := *c
		want.Objects, want.Flows = nil, nil
		if !sameJSON(got, &want) {
			return "context " + c.Name + " reads back differently"
		}
		c.Pos.Line = got.Pos.Line
		for i, r := range c.Relations {
			r.Pos.Line = got.Relations[i].Pos.Line
		}
		return ""
	}
}

func verifyGlossary(p *Project) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		got := decodeGlossary(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, p.Glossary) && (len(got) > 0 || len(p.Glossary) > 0) {
			return "the glossary reads back differently"
		}
		for i, t := range p.Glossary {
			t.Pos.Line = got[i].Pos.Line
		}
		return ""
	}
}

func verifyRequirements(p *Project) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		got := decodeRequirements(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, p.Requirements) && (len(got) > 0 || len(p.Requirements) > 0) {
			return "the requirements read back differently"
		}
		for i, q := range p.Requirements {
			q.Pos.Line = got[i].Pos.Line
		}
		return ""
	}
}

func verifyProject(p *Project) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack("", data)
		top := d.mapping(root, ProjectFile)
		if msg := failed(); msg != "" {
			return msg
		}
		got := decodeProject(d, top)
		if msg := failed(); msg != "" {
			return msg
		}
		if got.Name != p.Name || got.Namespace != p.Namespace || got.SchemaorgVersion != p.SchemaorgVersion || got.URI != p.URI {
			return "project: or meta: reads back differently"
		}
		for _, t := range p.Gen {
			i := slices.IndexFunc(got.Gen, func(g *GenTarget) bool { return g.Name == t.Name })
			if t.Enabled != nil && (i < 0 || got.Gen[i].Enabled == nil || *got.Gen[i].Enabled != *t.Enabled) {
				return "gen." + t.Name + ".enabled reads back differently"
			}
		}
		p.Pos.Line = got.Pos.Line
		return ""
	}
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
		return nil, &contract.Error{Exit: contract.ExitConflict, Problems: pl.conflicts}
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
	pl.next[target] = hashOf(f.data)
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
	case wasLoaded && hashOf(cur) != h:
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
		if h, _ := pl.loaded(c.From); hashOf(cur) != h {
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
		if hashOf(cur) != pl.baseline[name] {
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

// Apply makes the changes: every write first (each to a temporary file in
// the same directory, then renamed over its target, so a crash leaves the
// old file or the new one, never half of one), then removals (deletes and
// move sources), then directories left empty. A failure stops it; the
// result lists the changes fully applied, and nothing a write would replace
// is lost.
func Apply(fsys FS, ch *Changes) (*Changes, error) {
	done := &Changes{Files: []Change{}}
	pending := map[string]int{} // move source -> index in done
	for _, c := range ch.Files {
		if c.Op == OpDelete {
			continue
		}
		if err := writeAtomic(fsys, c.Path, c.Data); err != nil {
			return done, writeFailed(c.Path, err)
		}
		if c.Op == OpMove {
			pending[c.From] = len(done.Files)
			done.Files = append(done.Files, Change{Op: OpCreate, Path: c.Path, Data: c.Data})
			continue
		}
		done.Files = append(done.Files, c)
	}
	dirs := map[string]bool{}
	for _, c := range ch.Files {
		var gone string
		switch c.Op {
		case OpDelete:
			gone = c.Path
		case OpMove:
			gone = c.From
		default:
			continue
		}
		if err := fsys.Remove(gone); err != nil {
			return done, writeFailed(gone, err)
		}
		if i, ok := pending[gone]; ok {
			done.Files[i] = c
		} else {
			done.Files = append(done.Files, c)
		}
		for d := path.Dir(gone); d != ContextsDir && d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	// Deepest first, so objects/ goes before its context directory.
	for _, d := range slices.SortedFunc(maps.Keys(dirs), func(a, b string) int { return len(b) - len(a) }) {
		entries, err := fs.ReadDir(fsys, d)
		if err != nil || len(entries) > 0 {
			continue
		}
		if err := fsys.Remove(d); err != nil {
			return done, writeFailed(d, err)
		}
	}
	slices.SortFunc(done.Files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return done, nil
}

// writeAtomic writes data to a temporary file beside name and renames it
// over name. Where the FS can tell (fs.ReadLinkFS), a symbolic link is
// written through in place instead, so it stays a link; where it can also
// change modes (Chmod), the replacement keeps the old file's permissions.
func writeAtomic(fsys FS, name string, data []byte) error {
	var mode fs.FileMode
	if lfs, ok := fsys.(fs.ReadLinkFS); ok {
		if info, err := lfs.Lstat(name); err == nil {
			if info.Mode()&fs.ModeSymlink != 0 {
				return fsys.WriteFile(name, data)
			}
			mode = info.Mode().Perm()
		}
	}
	tmp, err := WriteTemp(fsys, name, data)
	if err != nil {
		return err
	}
	if ch, ok := fsys.(interface {
		Chmod(name string, mode fs.FileMode) error
	}); ok && mode != 0 {
		if err := ch.Chmod(tmp, mode); err != nil {
			_ = fsys.Remove(tmp)
			return err
		}
	}
	if err := fsys.Rename(tmp, name); err != nil {
		_ = fsys.Remove(tmp)
		return err
	}
	return nil
}

// WriteTemp writes data to a new temporary file beside name, with a random
// name (.order.yaml.3f9a…tmp), created exclusively: a file or a symbolic
// link already at that name (planted to redirect the write) is never
// written through; another random name is tried. It returns the temporary
// file's name, for the caller to rename over name.
func WriteTemp(fsys FS, name string, data []byte) (string, error) {
	var last error
	for range 8 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		tmp := path.Join(path.Dir(name), "."+path.Base(name)+"."+hex.EncodeToString(b[:])+".tmp")
		err := fsys.WriteNew(tmp, data)
		if err == nil {
			return tmp, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		last = err
	}
	return "", last
}

func writeFailed(name string, err error) *contract.Error {
	return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
		Code: CodeWriteFailed, Severity: contract.SeverityError, Location: name,
		Message: fmt.Sprintf("cannot write %s: %v", name, err),
	}}}
}

func renderGlossary(p *Project) *yaml.Node {
	root := mapNode()
	terms := seqNode(len(p.Glossary) == 0)
	uris := &orderedMap{}
	for _, t := range p.Glossary {
		m := mapNode()
		putStr(m, "name", t.Name)
		putStr(m, "definition", t.Definition)
		putStrs(m, "synonyms", t.Synonyms, true)
		putStrs(m, "forbidden", t.Forbidden, true)
		terms.Content = append(terms.Content, m)
		t.URI = TermURI(p, t)
		t.Pos = Pos{File: GlossaryFile}
		uris.set(t.Name, t.URI)
	}
	put(root, "terms", terms)
	if len(uris.keys) > 0 {
		meta := mapNode()
		put(meta, "terms", uris.node())
		putMeta(root, meta)
	}
	return root
}

func renderRequirements(p *Project) *yaml.Node {
	root := mapNode()
	reqs := seqNode(len(p.Requirements) == 0)
	for _, q := range p.Requirements {
		m := mapNode()
		putStr(m, "id", q.ID)
		putStr(m, "title", q.Title)
		putStr(m, "status", q.Status)
		putStr(m, "body", q.Body)
		putStrs(m, "acceptance", q.Acceptance, false)
		reqs.Content = append(reqs.Content, m)
		q.Pos = Pos{File: RequirementsFile}
	}
	put(root, "requirements", reqs)
	return root
}

func renderContext(p *Project, r *Resolution, c *Context) *yaml.Node {
	root := mapNode()
	putStr(root, "name", c.Name)
	putStr(root, "description", c.Description)
	refs := &orderedMap{}
	if len(c.Relations) > 0 {
		rels := seqNode(false)
		for _, rel := range c.Relations {
			m := mapNode()
			putStr(m, "to", rel.To)
			putStr(m, "kind", rel.Kind)
			putStr(m, "role", rel.Role)
			putStr(m, "note", rel.Note)
			rels.Content = append(rels.Content, m)
			rel.Pos = Pos{File: ContextFile(c)}
			if t := r.Context(c, rel.To); t != nil {
				refs.set(rel.To, ContextURI(p, t))
			}
		}
		put(root, "relations", rels)
	}
	c.URI = ContextURI(p, c)
	c.Refs = refs.asMap()
	c.Pos = Pos{File: ContextFile(c)}
	meta := mapNode()
	putStr(meta, "uri", c.URI)
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

func renderObject(p *Project, r *Resolution, c *Context, o *Object) *yaml.Node {
	file := ObjectFile(c, o)
	root := mapNode()
	putStr(root, "name", o.Name)
	putStr(root, "kind", o.Kind)
	putStr(root, "aggregate", o.Aggregate)
	putStr(root, "description", o.Description)
	putStr(root, "schema", o.Schema)
	putStrs(root, "requirements", o.Requirements, true)
	fieldURIs := &orderedMap{}
	if len(o.Fields) > 0 {
		fields := seqNode(false)
		for _, f := range o.Fields {
			fields.Content = append(fields.Content, renderField(f))
			f.URI = FieldURI(p, c, o, f)
			f.Pos = Pos{File: file}
			fieldURIs.set(f.Name, f.URI)
		}
		put(root, "fields", fields)
	}
	machineMeta := renderMachines(p, c, o, root)
	ruleURIs := renderRules(p, c, o, root)
	refs := &orderedMap{}
	for _, n := range objectNames(o) {
		if t := r.Object(o, n.name); t != nil {
			refs.set(n.name, ObjectURI(p, r.ContextOf(t), t))
		}
	}
	for _, id := range objectRequirements(o) {
		if q := r.Requirement(id); q != nil {
			refs.set(id, RequirementURI(p, q))
		}
	}
	o.URI = ObjectURI(p, c, o)
	o.Refs = refs.asMap()
	o.Pos = Pos{File: file}
	meta := mapNode()
	putStr(meta, "uri", o.URI)
	if len(fieldURIs.keys) > 0 {
		put(meta, "fields", fieldURIs.node())
	}
	if len(machineMeta.Content) > 0 {
		put(meta, "machines", machineMeta)
	}
	if len(ruleURIs.keys) > 0 {
		put(meta, "rules", ruleURIs.node())
	}
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

// renderMachines adds o's machines to root and returns their meta.
func renderMachines(p *Project, c *Context, o *Object, root *yaml.Node) *yaml.Node {
	file := ObjectFile(c, o)
	meta := mapNode()
	if len(o.Machines) == 0 {
		return meta
	}
	machines := seqNode(false)
	for _, m := range o.Machines {
		machines.Content = append(machines.Content, renderMachine(m))
		m.URI = MachineURI(p, c, o, m)
		m.Pos = Pos{File: file}
		states, trans := &orderedMap{}, &orderedMap{}
		for _, st := range m.States {
			st.URI = StateURI(p, c, o, m, st)
			st.Pos = Pos{File: file}
			states.set(st.Name, st.URI)
		}
		for _, t := range m.Transitions {
			t.URI = TransitionURI(p, c, o, m, t)
			t.Pos = Pos{File: file}
			trans.set(t.Key(), t.URI)
		}
		mm := mapNode()
		putStr(mm, "uri", m.URI)
		if len(states.keys) > 0 {
			put(mm, "states", states.node())
		}
		if len(trans.keys) > 0 {
			put(mm, "transitions", trans.node())
		}
		put(meta, m.Name, mm)
	}
	put(root, "machines", machines)
	return meta
}

// renderRules adds o's rules to root and returns their meta URIs.
func renderRules(p *Project, c *Context, o *Object, root *yaml.Node) *orderedMap {
	file := ObjectFile(c, o)
	uris := &orderedMap{}
	if len(o.Rules) == 0 {
		return uris
	}
	rules := seqNode(false)
	for _, rl := range o.Rules {
		rules.Content = append(rules.Content, renderRule(rl))
		rl.URI = RuleURI(p, c, o, rl)
		rl.Pos = Pos{File: file}
		for _, t := range rl.Tests {
			t.Pos = Pos{File: file}
		}
		uris.set(rl.ID, rl.URI)
	}
	put(root, "rules", rules)
	return uris
}

// objectRequirements lists the requirement IDs an object file links: the
// object's own, then its rules', each once.
func objectRequirements(o *Object) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ids []string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(o.Requirements)
	for _, r := range o.Rules {
		add(r.Requirements)
	}
	return out
}

func renderField(f *Field) *yaml.Node {
	m := mapNode()
	putStr(m, "name", f.Name)
	putStr(m, "type", f.Type)
	putTrue(m, "required", f.Required)
	putTrue(m, "identity", f.Identity)
	putStr(m, "description", f.Description)
	putStr(m, "schema", f.Schema)
	putTrue(m, "custom", f.Custom)
	putStrs(m, "enum", f.Enum, true)
	putNumber(m, "min", f.Min)
	putNumber(m, "max", f.Max)
	putCount(m, "min_length", f.MinLength)
	putCount(m, "max_length", f.MaxLength)
	putStr(m, "pattern", f.Pattern)
	putStr(m, "format", f.Format)
	return m
}

// putNumber writes a bound: integers without a decimal point.
func putNumber(m *yaml.Node, key string, v *float64) {
	if v != nil {
		put(m, key, numberNode(*v))
	}
}

func numberNode(v float64) *yaml.Node {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(int64(v), 10)}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: formatFloat(v)}
}

func putCount(m *yaml.Node, key string, v *int) {
	if v != nil {
		put(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(*v)})
	}
}

func renderMachine(m *Machine) *yaml.Node {
	n := mapNode()
	putStr(n, "name", m.Name)
	putStr(n, "field", m.Field)
	putStr(n, "description", m.Description)
	if len(m.States) > 0 {
		states := seqNode(false)
		for _, s := range m.States {
			sn := mapNode()
			putStr(sn, "name", s.Name)
			putTrue(sn, "initial", s.Initial)
			putTrue(sn, "terminal", s.Terminal)
			putStr(sn, "description", s.Description)
			states.Content = append(states.Content, sn)
		}
		put(n, "states", states)
	}
	if len(m.Transitions) > 0 {
		trans := seqNode(false)
		for _, t := range m.Transitions {
			tn := mapNode()
			putStr(tn, "from", t.From)
			putStr(tn, "to", t.To)
			putStr(tn, "event", t.Event)
			putStr(tn, "command", t.Command)
			putStr(tn, "guard", t.Guard)
			putStrs(tn, "actions", t.Actions, false)
			putStr(tn, "description", t.Description)
			trans.Content = append(trans.Content, tn)
		}
		put(n, "transitions", trans)
	}
	return n
}

func renderRule(r *Rule) *yaml.Node {
	n := mapNode()
	putStr(n, "id", r.ID)
	putStr(n, "severity", r.Severity)
	putStr(n, "expression", r.Expression)
	putStr(n, "message", r.Message)
	putStrs(n, "requirements", r.Requirements, true)
	if len(r.Tests) > 0 {
		tests := seqNode(false)
		for _, t := range r.Tests {
			tn := mapNode()
			putStr(tn, "name", t.Name)
			putStr(tn, "expect", t.Expect)
			if t.Payload != nil {
				put(tn, "payload", payloadNode(t.Payload))
			}
			tests.Content = append(tests.Content, tn)
		}
		put(n, "tests", tests)
	}
	return n
}

func renderFlow(p *Project, r *Resolution, c *Context, f *Flow) *yaml.Node {
	file := FlowFile(c, f)
	root := mapNode()
	putStr(root, "name", f.Name)
	putStr(root, "description", f.Description)
	putStrs(root, "requirements", f.Requirements, true)
	stepURIs := &orderedMap{}
	if len(f.Steps) > 0 {
		steps := seqNode(false)
		for _, s := range f.Steps {
			sn := mapNode()
			putStr(sn, "command", s.Command)
			putStr(sn, "actor", s.Actor)
			putStr(sn, "aggregate", s.Aggregate)
			putStr(sn, "event", s.Event)
			putStr(sn, "policy", s.Policy)
			if len(s.Failures) > 0 {
				fails := seqNode(false)
				for _, fl := range s.Failures {
					fn := mapNode()
					putStr(fn, "when", fl.When)
					putStr(fn, "event", fl.Event)
					putStr(fn, "compensation", fl.Compensation)
					fails.Content = append(fails.Content, fn)
				}
				put(sn, "failures", fails)
			}
			steps.Content = append(steps.Content, sn)
			s.URI = StepURI(p, c, f, s)
			s.Pos = Pos{File: file}
			stepURIs.set(s.Command, s.URI)
		}
		put(root, "steps", steps)
	}
	refs := &orderedMap{}
	for _, n := range flowNames(f) {
		if t := r.FlowObject(f, n.name); t != nil {
			refs.set(n.name, ObjectURI(p, r.ContextOf(t), t))
		}
	}
	for _, id := range f.Requirements {
		if q := r.Requirement(id); q != nil {
			refs.set(id, RequirementURI(p, q))
		}
	}
	f.URI = FlowURI(p, c, f)
	f.Refs = refs.asMap()
	f.Pos = Pos{File: file}
	meta := mapNode()
	putStr(meta, "uri", f.URI)
	if len(stepURIs.keys) > 0 {
		put(meta, "steps", stepURIs.node())
	}
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

// Narrow returns the part of ch that differs from base, two plans of the
// same directory: the files whose outcome (new bytes, or removal) under ch
// is not already their outcome under base. Edit commands plan the project
// as loaded and normalised (base: identities assigned, URIs refreshed) and
// as changed (ch), and write only the narrowed plan, so an edit touches
// the files its own change touches and leaves pending normalisation to
// fmt.
//
// It narrows only when that normalisation is content-only: every change in
// base is an update of a file in place. Anything that changes the layout
// (a create, delete or move: a hand rename, a hand-added file) couples
// files in ways a per-file comparison cannot see, so then ch is returned
// whole and narrowed is false. Either way incidental lists the paths of
// ch's changes that base makes too: left out when narrowed, written anyway
// when not. A left-out file that newly writes an identity a kept file
// refers to (meta.refs) is kept. The narrowed plan commits like ch; its
// load baseline keeps the old hash of every file it leaves alone.
func Narrow(ch, base *Changes) (out *Changes, incidental []string, narrowed bool) {
	kept, left := splitIncidental(ch, base)
	// Content only: every base change updates a file in place, and the file
	// still holds the same element (swapped names keep their files but
	// trade identities).
	contentOnly := !slices.ContainsFunc(base.Files, func(c Change) bool {
		was := ownFragment(c.Old) // none: written by hand, given one now
		return c.Op != OpUpdate || (was != "" && was != ownFragment(c.Data))
	})
	if contentOnly {
		kept, left = pullIn(kept, left)
		narrowed = true
	}
	for _, c := range left {
		incidental = append(incidental, c.Path)
	}
	if !narrowed {
		return ch, incidental, false
	}
	out = &Changes{Files: kept, source: ch.source, next: ch.next, baseline: maps.Clone(ch.baseline)}
	for _, c := range left {
		// Only updates are left out (base, content-only, made only updates).
		out.baseline[c.Path] = hashOf(c.Old)
	}
	return out, incidental, true
}

// splitIncidental separates ch's changes into those that differ from base
// (kept) and those base makes as well (left).
func splitIncidental(ch, base *Changes) (kept, left []Change) {
	type outcome struct {
		data    []byte
		removed bool
	}
	baseOut := map[string]outcome{}
	for _, c := range base.Files {
		switch c.Op {
		case OpDelete:
			baseOut[c.Path] = outcome{removed: true}
		case OpMove:
			baseOut[c.Path] = outcome{data: c.Data}
			baseOut[c.From] = outcome{removed: true}
		default:
			baseOut[c.Path] = outcome{data: c.Data}
		}
	}
	same := func(path string, want outcome) bool {
		got, ok := baseOut[path]
		return ok && got.removed == want.removed && bytes.Equal(got.data, want.data)
	}
	kept = []Change{}
	for _, c := range ch.Files {
		var incidental bool
		switch c.Op {
		case OpDelete:
			incidental = same(c.Path, outcome{removed: true})
		case OpMove:
			incidental = same(c.Path, outcome{data: c.Data}) && same(c.From, outcome{removed: true})
		default:
			incidental = same(c.Path, outcome{data: c.Data})
		}
		if incidental {
			left = append(left, c)
		} else {
			kept = append(kept, c)
		}
	}
	return kept, left
}

// pullIn moves left-out changes into kept until stable: a file that newly
// writes an identity a kept file refers to (meta.refs to an element of a
// hand-written file, given its identity in memory).
func pullIn(kept, left []Change) ([]Change, []Change) {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(left); i++ {
			if refersTo(kept, newFragments(left[i])) {
				kept = append(kept, left[i])
				left = append(left[:i], left[i+1:]...)
				i--
				changed = true
			}
		}
	}
	slices.SortFunc(kept, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return kept, left
}

// ownURIRE matches a file's own meta URI: meta.uri, indented once.
var ownURIRE = regexp.MustCompile(`(?m)^  uri: (\S+)`)

// ownFragment is the identity a model file's meta.uri gives its element,
// or "" when it has none.
func ownFragment(data []byte) string {
	if m := ownURIRE.FindSubmatch(data); m != nil {
		return Fragment(string(m[1]))
	}
	return ""
}

// fragmentRE matches the ULID fragment of a meta URI.
var fragmentRE = regexp.MustCompile(`#[0-9A-HJKMNP-TV-Z]{26}`)

// newFragments are the identities a change writes that its file did not
// hold before.
func newFragments(c Change) []string {
	var out []string
	for _, f := range fragmentRE.FindAll(c.Data, -1) {
		if !bytes.Contains(c.Old, f) {
			out = append(out, string(f))
		}
	}
	return out
}

func refersTo(files []Change, fragments []string) bool {
	for _, c := range files {
		for _, f := range fragments {
			if bytes.Contains(c.Data, []byte(f)) {
				return true
			}
		}
	}
	return false
}

// Identities lists the identities p's elements carry (contexts, objects,
// fields, terms; ULIDs only), each with a label for messages.
func Identities(p *Project) map[string]string {
	out := map[string]string{}
	for _, c := range claims(p) {
		if IsULID(*c.id) && c.what != "the project" {
			out[*c.id] = c.what
		}
	}
	return out
}

// Simulate loads the project as it would be on disk after ch: the files ch
// was planned from, with ch applied, in memory. Edit commands check a plan
// with it before writing.
//
// Paths are resolved as Plan resolves them (locate): each file is kept
// under its spelling on disk, so on a case-insensitive disk a file loaded
// as contexts/ordering/objects/x.yaml and written as
// contexts/ordering/Objects/x.yaml is one file, as it is there. The
// simulated disk is read case-insensitively when a name has no exact
// entry, as fsys was.
func (c *Changes) Simulate(fsys fs.FS) (*Project, error) {
	dirs := newDirCache(fsys)
	at := func(name string) (string, error) {
		loc, _, err := dirs.locate(name)
		return loc, err
	}
	files := fstest.MapFS{}
	for name := range c.source.loaded {
		data, err := readOptional(fsys, name)
		if err != nil {
			return nil, err
		}
		if data == nil {
			continue
		}
		loc, err := at(name)
		if err != nil {
			return nil, err
		}
		files[loc] = &fstest.MapFile{Data: data}
	}
	for _, ch := range c.Files {
		to, err := at(ch.Path)
		if err != nil {
			return nil, err
		}
		switch ch.Op {
		case OpDelete:
			delete(files, to)
		case OpMove:
			from, err := at(ch.From)
			if err != nil {
				return nil, err
			}
			delete(files, from)
			files[to] = &fstest.MapFile{Data: ch.Data}
		default:
			files[to] = &fstest.MapFile{Data: ch.Data}
		}
	}
	return Load(newFoldFS(files))
}

// foldFS reads a simulated disk the way locate finds files: each part of
// a name is the entry spelled exactly so, else the first one equal to it
// ignoring case.
type foldFS struct {
	m    fstest.MapFS
	dirs *dirCache
}

func newFoldFS(m fstest.MapFS) foldFS { return foldFS{m: m, dirs: newDirCache(m)} }

func (f foldFS) Open(name string) (fs.File, error) {
	file, err := f.m.Open(name)
	if !errors.Is(err, fs.ErrNotExist) || name == "." {
		return file, err
	}
	actual := "."
	for seg := range strings.SplitSeq(name, "/") {
		actual = path.Join(actual, f.dirs.listedName(actual, seg))
	}
	return f.m.Open(actual)
}
