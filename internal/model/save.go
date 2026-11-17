package model

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// FS is a writable project directory, the same shape as core.Files: names
// are slash-separated and relative to the project root, WriteFile creates
// parent directories, and Remove deletes a file or an empty directory.
type FS interface {
	fs.ReadFileFS
	WriteFile(name string, data []byte) error
	Remove(name string) error
}

// Changes are the file operations a Save makes: files whose bytes change,
// then model files no element maps to any more (a rename moves a file).
// Files whose bytes would not change are left alone.
type Changes struct {
	Writes  []FileWrite `json:"writes"`
	Removes []string    `json:"removes"`
}

// FileWrite is one file to create or replace.
type FileWrite struct {
	Path string `json:"path"`
	Data []byte `json:"-"`
}

// Empty reports whether there is nothing to do.
func (c *Changes) Empty() bool { return len(c.Writes) == 0 && len(c.Removes) == 0 }

// Save writes p to fsys and returns what it changed. See Plan.
func Save(p *Project, fsys FS, ids IDs) (*Changes, error) {
	ch, err := Plan(p, fsys, ids)
	if err != nil {
		return nil, err
	}
	if err := Apply(fsys, ch); err != nil {
		return nil, err
	}
	return ch, nil
}

// Plan computes the files that represent p and compares them with fsys.
//
// It refuses (a *contract.Error, exit 1) a project whose files would
// collide: duplicate names, names that map to the same file, empty names, or
// reserved context names. Otherwise it brings p's identity up to date, which
// changes p: elements without an identity, or with one an earlier element
// already holds, get a new ULID from ids, and every URI and refs map is set
// to what is written. It does not rewrite stale names in references; see
// RewriteStaleNames.
//
// Output is deterministic: fixed key order, lists in model order, meta:
// last, no timestamps. Model files are machine-formatted, so comments in
// them are not kept. domainforge.yaml is edited in place: only project: and
// meta: change, and the file is not rewritten when they have not.
func Plan(p *Project, fsys fs.FS, ids IDs) (*Changes, error) {
	if probs := layoutProblems(p); len(probs) > 0 {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	if err := assignIDs(p, ids); err != nil {
		return nil, err
	}
	r := Resolve(p)
	want := map[string][]byte{}
	add := func(file string, n *yaml.Node) error {
		data, err := encode(n)
		if err != nil {
			return fmt.Errorf("render %s: %w", file, err)
		}
		want[file] = data
		return nil
	}
	if err := add(GlossaryFile, renderGlossary(p)); err != nil {
		return nil, err
	}
	if err := add(RequirementsFile, renderRequirements(p)); err != nil {
		return nil, err
	}
	for _, c := range p.Contexts {
		if err := add(ContextFile(c), renderContext(p, r, c)); err != nil {
			return nil, err
		}
		for _, o := range c.Objects {
			if err := add(ObjectFile(c, o), renderObject(p, r, c, o)); err != nil {
				return nil, err
			}
		}
	}
	current, err := readOptional(fsys, ProjectFile)
	if err != nil {
		return nil, err
	}
	pf, err := renderProjectFile(current, p)
	if err != nil {
		return nil, err
	}
	want[ProjectFile] = pf
	return diff(fsys, want)
}

func readOptional(fsys fs.FS, name string) ([]byte, error) {
	data, err := fs.ReadFile(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return data, nil
}

func diff(fsys fs.FS, want map[string][]byte) (*Changes, error) {
	ch := &Changes{Writes: []FileWrite{}, Removes: []string{}}
	paths := make([]string, 0, len(want))
	for k := range want {
		paths = append(paths, k)
	}
	slices.Sort(paths)
	for _, name := range paths {
		cur, err := readOptional(fsys, name)
		if err != nil {
			return nil, err
		}
		if cur == nil || !bytes.Equal(cur, want[name]) {
			ch.Writes = append(ch.Writes, FileWrite{Path: name, Data: want[name]})
		}
	}
	existing, err := modelFiles(fsys)
	if err != nil {
		return nil, err
	}
	folded := map[string]string{}
	for name := range want {
		folded[strings.ToLower(name)] = name
	}
	for _, name := range existing {
		if _, ok := want[name]; ok {
			continue
		}
		ch.Removes = append(ch.Removes, name)
		// contexts/Ordering/context.yaml on a case-insensitive disk is the
		// file contexts/ordering/context.yaml reads back: Apply removes it
		// first, so the write must happen even if the bytes matched.
		if w, ok := folded[strings.ToLower(name)]; ok && !slices.ContainsFunc(ch.Writes, func(f FileWrite) bool { return f.Path == w }) {
			ch.Writes = append(ch.Writes, FileWrite{Path: w, Data: want[w]})
		}
	}
	slices.SortFunc(ch.Writes, func(a, b FileWrite) int { return strings.Compare(a.Path, b.Path) })
	return ch, nil
}

// modelFiles lists the context and object files present in fsys.
func modelFiles(fsys fs.FS) ([]string, error) {
	dirs, err := fs.ReadDir(fsys, ContextsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list contexts: %w", err)
	}
	var out []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := ContextsDir + "/" + d.Name()
		if _, err := fs.Stat(fsys, dir+"/context.yaml"); err == nil {
			out = append(out, dir+"/context.yaml")
		}
		objs, err := fs.ReadDir(fsys, dir+"/objects")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list objects in %s: %w", dir, err)
		}
		for _, o := range objs {
			if !o.IsDir() && path.Ext(o.Name()) == ".yaml" {
				out = append(out, dir+"/objects/"+o.Name())
			}
		}
	}
	return out, nil
}

// Apply makes the changes: writes first, then removals, so an interrupted
// apply leaves a file twice rather than not at all. The exception is a
// removal whose path differs from a write's only in case: on a
// case-insensitive disk (macOS) they are the same file, so it is removed
// before the write instead of after it. Directories left empty by a removal
// are removed too.
func Apply(fsys FS, ch *Changes) error {
	writes := map[string]bool{}
	for _, w := range ch.Writes {
		writes[strings.ToLower(w.Path)] = true
	}
	var first, last []string
	for _, name := range ch.Removes {
		if writes[strings.ToLower(name)] {
			first = append(first, name)
		} else {
			last = append(last, name)
		}
	}
	dirs := map[string]bool{}
	remove := func(names []string) error {
		for _, name := range names {
			if err := fsys.Remove(name); err != nil {
				return fmt.Errorf("remove %s: %w", name, err)
			}
			for d := path.Dir(name); d != ContextsDir && d != "."; d = path.Dir(d) {
				dirs[d] = true
			}
		}
		return nil
	}
	if err := remove(first); err != nil {
		return err
	}
	for _, w := range ch.Writes {
		if err := fsys.WriteFile(w.Path, w.Data); err != nil {
			return fmt.Errorf("write %s: %w", w.Path, err)
		}
	}
	if err := remove(last); err != nil {
		return err
	}
	// Deepest first, so objects/ goes before its context directory.
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	slices.SortFunc(ordered, func(a, b string) int { return len(b) - len(a) })
	for _, d := range ordered {
		entries, err := fs.ReadDir(fsys, d)
		if err != nil || len(entries) > 0 {
			continue
		}
		if err := fsys.Remove(d); err != nil {
			return fmt.Errorf("remove empty directory %s: %w", d, err)
		}
	}
	return nil
}

// assignIDs gives a new ULID to every element without one, or that must
// give up an identity another element keeps (see losers).
func assignIDs(p *Project, ids IDs) error {
	cs := claims(p)
	lost := losers(cs)
	for _, c := range cs {
		if *c.id != "" && !lost[c.id] {
			continue
		}
		id, err := ids.NewID()
		if err != nil {
			return fmt.Errorf("mint identity: %w", err)
		}
		*c.id = id
	}
	return nil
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
			if t := r.Context(c, rel.To); t != nil {
				refs.set(rel.To, ContextURI(p, t))
			}
		}
		put(root, "relations", rels)
	}
	c.URI = ContextURI(p, c)
	c.Refs = refs.asMap()
	moved(&c.Pos, ContextFile(c))
	meta := mapNode()
	putStr(meta, "uri", c.URI)
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

func renderObject(p *Project, r *Resolution, c *Context, o *Object) *yaml.Node {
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
			fieldURIs.set(f.Name, f.URI)
			moved(&f.Pos, ObjectFile(c, o))
		}
		put(root, "fields", fields)
	}
	refs := &orderedMap{}
	for _, n := range objectNames(o) {
		if t := r.Object(o, n.name); t != nil {
			refs.set(n.name, ObjectURI(p, r.ContextOf(t), t))
		}
	}
	for _, id := range o.Requirements {
		if q := r.Requirement(id); q != nil {
			refs.set(id, RequirementURI(p, q))
		}
	}
	o.URI = ObjectURI(p, c, o)
	o.Refs = refs.asMap()
	moved(&o.Pos, ObjectFile(c, o))
	meta := mapNode()
	putStr(meta, "uri", o.URI)
	if len(fieldURIs.keys) > 0 {
		put(meta, "fields", fieldURIs.node())
	}
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

// moved points pos at the file an element is now written to; its line is
// unknown until the file is read again.
func moved(pos *Pos, file string) {
	if pos.File != file {
		*pos = Pos{File: file}
	}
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
	return m
}
