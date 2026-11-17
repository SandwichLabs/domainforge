package model

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// CodeReservedName is the problem code for a context named glossary or
// requirements.
const CodeReservedName = "model.reserved_name"

// Load reads a whole project from fsys, whose root is the project root.
//
// Problems that stop the project being read (a missing domainforge.yaml,
// YAML that does not parse, an unknown key, a reserved context name) come
// back together as one *contract.Error, and no project is returned, so a
// partly read model can never be saved over the files.
func Load(fsys fs.FS) (*Project, error) {
	l := &loader{fsys: fsys}
	p, err := l.project()
	if err != nil {
		return nil, err
	}
	p.Glossary = l.glossary()
	p.Requirements = l.requirements()
	p.Contexts = l.contexts()
	if len(l.probs) > 0 {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: l.probs}
	}
	return p, nil
}

type loader struct {
	fsys  fs.FS
	probs []contract.Problem
}

func (l *loader) dec(file string) decoder { return decoder{file: file, probs: &l.probs} }

// read returns a file's root node; ok is false when the file is missing.
func (l *loader) read(file string) (root *yaml.Node, ok bool, err error) {
	data, err := fs.ReadFile(l.fsys, file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", file, err)
	}
	return l.dec(file).parse(data), true, nil
}

func (l *loader) project() (*Project, error) {
	root, ok, err := l.read(ProjectFile)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notAProject("there is no " + ProjectFile + " here")
	}
	d := l.dec(ProjectFile)
	top := d.mapping(root, ProjectFile) // other keys are tool config
	if len(l.probs) > 0 {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: l.probs}
	}
	pn := top["project"]
	if pn == nil {
		return nil, notAProject(ProjectFile + " has no project: section")
	}
	pv := d.mapping(pn, "project", "name", "namespace", "schemaorg_version")
	mv := d.mapping(top["meta"], "meta", "uri")
	p := &Project{
		Name:             d.str(pv["name"], "project.name"),
		Namespace:        d.str(pv["namespace"], "project.namespace"),
		SchemaorgVersion: d.str(pv["schemaorg_version"], "project.schemaorg_version"),
		URI:              d.str(mv["uri"], "meta.uri"),
		Pos:              Pos{File: ProjectFile, Line: pn.Line},
	}
	p.ID = Fragment(p.URI)
	return p, nil
}

func notAProject(why string) *contract.Error {
	return contract.Fail(contract.ExitNotFound, CodeProjectNotFound,
		"not a DomainForge project: "+why, "domainforge init")
}

func (l *loader) glossary() []*Term {
	root, ok, err := l.read(GlossaryFile)
	if !l.ok(ok, err) {
		return nil
	}
	d := l.dec(GlossaryFile)
	top := d.mapping(root, GlossaryFile, "terms", "meta")
	ids := d.strMap(d.mapping(top["meta"], "meta", "terms")["terms"], "meta.terms")
	var terms []*Term
	for _, n := range d.seq(top["terms"], "terms") {
		v := d.mapping(n, "a term", "name", "definition", "synonyms", "forbidden")
		t := &Term{
			Name:       d.str(v["name"], "term name"),
			Definition: d.str(v["definition"], "definition"),
			Synonyms:   d.strs(v["synonyms"], "synonyms"),
			Forbidden:  d.strs(v["forbidden"], "forbidden"),
			Pos:        Pos{File: GlossaryFile, Line: n.Line},
		}
		t.URI = ids[t.Name]
		t.ID = Fragment(t.URI)
		terms = append(terms, t)
	}
	return terms
}

// ok records a read error and reports whether there is a root to decode.
func (l *loader) ok(found bool, err error) bool {
	if err != nil {
		l.probs = append(l.probs, contract.Problem{
			Code: CodeParseError, Severity: contract.SeverityError, Message: err.Error(),
		})
		return false
	}
	return found
}

func (l *loader) requirements() []*Requirement {
	root, ok, err := l.read(RequirementsFile)
	if !l.ok(ok, err) {
		return nil
	}
	d := l.dec(RequirementsFile)
	top := d.mapping(root, RequirementsFile, "requirements")
	var reqs []*Requirement
	for _, n := range d.seq(top["requirements"], "requirements") {
		v := d.mapping(n, "a requirement", "id", "title", "status", "body", "acceptance")
		reqs = append(reqs, &Requirement{
			ID:         d.str(v["id"], "id"),
			Title:      d.str(v["title"], "title"),
			Status:     d.str(v["status"], "status"),
			Body:       d.str(v["body"], "body"),
			Acceptance: d.strs(v["acceptance"], "acceptance"),
			Pos:        Pos{File: RequirementsFile, Line: n.Line},
		})
	}
	return reqs
}

// contexts reads contexts/*/context.yaml and contexts/*/objects/*.yaml, in
// directory order. A directory with no context.yaml and no objects (what a
// context rename can leave behind) is skipped.
func (l *loader) contexts() []*Context {
	entries, err := fs.ReadDir(l.fsys, ContextsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !l.ok(true, err) {
		return nil
	}
	var out []*Context
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if c := l.context(path.Join(ContextsDir, e.Name())); c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (l *loader) context(dir string) *Context {
	objFiles := l.objectFiles(dir)
	file := dir + "/context.yaml"
	root, ok, err := l.read(file)
	if !l.ok(ok, err) {
		if err == nil && len(objFiles) > 0 {
			l.dec(dir).fail(nil, "has objects but no context.yaml")
		}
		return nil
	}
	d := l.dec(file)
	top := d.mapping(root, "context.yaml", "name", "description", "relations", "meta")
	mv := d.mapping(top["meta"], "meta", "uri", "refs")
	c := &Context{
		Name:        d.str(top["name"], "name"),
		Description: d.str(top["description"], "description"),
		URI:         d.str(mv["uri"], "meta.uri"),
		Refs:        d.strMap(mv["refs"], "meta.refs"),
		Pos:         Pos{File: file, Line: lineOf(root)},
	}
	c.ID = Fragment(c.URI)
	if dirName := path.Base(dir); IsReservedContextName(dirName) || IsReservedContextName(c.Name) {
		l.probs = append(l.probs, reservedProblem(c.Name, Pos{File: file, Line: lineOf(top["name"])}))
	}
	for _, n := range d.seq(top["relations"], "relations") {
		v := d.mapping(n, "a relation", "to", "kind", "role", "note")
		c.Relations = append(c.Relations, &Relation{
			To:   d.str(v["to"], "to"),
			Kind: d.str(v["kind"], "kind"),
			Role: d.str(v["role"], "role"),
			Note: d.str(v["note"], "note"),
			Pos:  Pos{File: file, Line: n.Line},
		})
	}
	for _, f := range objFiles {
		if o := l.object(f); o != nil {
			c.Objects = append(c.Objects, o)
		}
	}
	return c
}

func reservedProblem(name string, pos Pos) contract.Problem {
	return contract.Problem{
		Code: CodeReservedName, Severity: contract.SeverityError,
		Message:  fmt.Sprintf("context %q is reserved: %q and %q are URI segments, not context names", name, ReservedGlossary, ReservedRequirements),
		Location: location(pos, name),
	}
}

func lineOf(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

func (l *loader) objectFiles(dir string) []string {
	entries, err := fs.ReadDir(l.fsys, dir+"/objects")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if !l.ok(true, err) {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			out = append(out, dir+"/objects/"+e.Name())
		}
	}
	return out
}

func (l *loader) object(file string) *Object {
	root, _, err := l.read(file)
	if !l.ok(true, err) {
		return nil
	}
	d := l.dec(file)
	top := d.mapping(root, "an object", "name", "kind", "aggregate", "description", "schema", "requirements", "fields", "meta")
	mv := d.mapping(top["meta"], "meta", "uri", "fields", "refs")
	fieldURIs := d.strMap(mv["fields"], "meta.fields")
	o := &Object{
		Name:         d.str(top["name"], "name"),
		Kind:         d.str(top["kind"], "kind"),
		Aggregate:    d.str(top["aggregate"], "aggregate"),
		Description:  d.str(top["description"], "description"),
		Schema:       d.str(top["schema"], "schema"),
		Requirements: d.strs(top["requirements"], "requirements"),
		URI:          d.str(mv["uri"], "meta.uri"),
		Refs:         d.strMap(mv["refs"], "meta.refs"),
		Pos:          Pos{File: file, Line: lineOf(root)},
	}
	o.ID = Fragment(o.URI)
	for _, n := range d.seq(top["fields"], "fields") {
		v := d.mapping(n, "a field", "name", "type", "required", "identity", "description", "schema", "custom", "enum")
		f := &Field{
			Name:        d.str(v["name"], "field name"),
			Type:        d.str(v["type"], "type"),
			Required:    d.boolean(v["required"], "required"),
			Identity:    d.boolean(v["identity"], "identity"),
			Description: d.str(v["description"], "description"),
			Schema:      d.str(v["schema"], "schema"),
			Custom:      d.boolean(v["custom"], "custom"),
			Enum:        d.strs(v["enum"], "enum"),
			Pos:         Pos{File: file, Line: n.Line},
		}
		f.URI = fieldURIs[f.Name]
		f.ID = Fragment(f.URI)
		o.Fields = append(o.Fields, f)
	}
	return o
}
