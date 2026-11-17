package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised by ApplyDocument (docs/project-format.md, apply and
// export).
const (
	CodeNotInDocument = "apply.not_in_document"
	CodeIDInUse       = "apply.id_in_use"
)

// DocumentName is the file name problems in an apply document are reported
// against (document:12).
const DocumentName = "document"

// Document is a model, whole or in part, as one YAML or JSON document: what
// export writes and apply reads. Its shapes are the project files' shapes,
// nested (contexts[].objects[]), with each element's meta URI in a meta:
// beside it so identity round-trips.
//
// Absent and present are different things. A nil list or pointer means the
// document does not mention it, and apply keeps what the project has; a
// present one, even empty ("description: ”", "enum: []", "required:
// false"), sets it. Export sets only what is non-empty, like the files.
type Document struct {
	Project      *DocProject       `json:"project,omitempty" jsonschema:"project settings; their presence marks the document as a whole model"`
	Meta         *DocMeta          `json:"meta,omitempty" jsonschema:"the project's meta URI"`
	Glossary     []*DocTerm        `json:"glossary,omitempty" jsonschema:"glossary terms"`
	Requirements []*DocRequirement `json:"requirements,omitempty" jsonschema:"requirements"`
	Contexts     []*DocContext     `json:"contexts,omitempty" jsonschema:"bounded contexts, each with its objects"`
}

// DocMeta is an element's identity in a document.
type DocMeta struct {
	URI string `json:"uri" jsonschema:"the element's meta URI; its fragment is the identity"`
}

// DocProject is the project: section.
type DocProject struct {
	Name             *string `json:"name,omitempty"`
	Namespace        *string `json:"namespace,omitempty"`
	SchemaorgVersion *string `json:"schemaorg_version,omitempty"`
}

// DocContext is a bounded context and its objects.
type DocContext struct {
	Name        string         `json:"name,omitempty"`
	Description *string        `json:"description,omitempty"`
	Relations   []*DocRelation `json:"relations,omitempty"`
	Objects     []*DocObject   `json:"objects,omitempty"`
	Meta        *DocMeta       `json:"meta,omitempty"`
	line        int
}

// DocRelation is one relation of a context. Relations have no identity;
// apply matches them by to:.
type DocRelation struct {
	To   string  `json:"to"`
	Kind *string `json:"kind,omitempty"`
	Role *string `json:"role,omitempty"`
	Note *string `json:"note,omitempty"`
	line int
}

// DocObject is an object and its fields.
type DocObject struct {
	Name         string      `json:"name,omitempty"`
	Kind         *string     `json:"kind,omitempty"`
	Aggregate    *string     `json:"aggregate,omitempty"`
	Description  *string     `json:"description,omitempty"`
	Schema       *string     `json:"schema,omitempty"`
	Requirements []string    `json:"requirements,omitempty"`
	Fields       []*DocField `json:"fields,omitempty"`
	Meta         *DocMeta    `json:"meta,omitempty"`
	line         int
}

// DocField is one field of an object.
type DocField struct {
	Name        string   `json:"name,omitempty"`
	Type        *string  `json:"type,omitempty"`
	Required    *bool    `json:"required,omitempty"`
	Identity    *bool    `json:"identity,omitempty"`
	Description *string  `json:"description,omitempty"`
	Schema      *string  `json:"schema,omitempty"`
	Custom      *bool    `json:"custom,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Meta        *DocMeta `json:"meta,omitempty"`
	line        int
}

// DocTerm is a glossary term.
type DocTerm struct {
	Name       string   `json:"name,omitempty"`
	Definition *string  `json:"definition,omitempty"`
	Synonyms   []string `json:"synonyms,omitempty"`
	Forbidden  []string `json:"forbidden,omitempty"`
	Meta       *DocMeta `json:"meta,omitempty"`
	line       int
}

// DocRequirement is a requirement; its ID is its identity.
type DocRequirement struct {
	ID         string   `json:"id"`
	Title      *string  `json:"title,omitempty"`
	Status     *string  `json:"status,omitempty"`
	Body       *string  `json:"body,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	line       int
}

// Export returns the whole project as one document, with each element's
// current meta URI (elements without an identity yet have no meta:).
func Export(p *Project) *Document {
	doc := &Document{
		Project: &DocProject{
			Name:             opt(p.Name),
			Namespace:        opt(p.Namespace),
			SchemaorgVersion: opt(p.SchemaorgVersion),
		},
		Meta:         docMeta(p.ID, ProjectURI(p)),
		Glossary:     []*DocTerm{},
		Requirements: []*DocRequirement{},
		Contexts:     []*DocContext{},
	}
	for _, t := range p.Glossary {
		doc.Glossary = append(doc.Glossary, &DocTerm{
			Name: t.Name, Definition: opt(t.Definition),
			Synonyms: optList(t.Synonyms), Forbidden: optList(t.Forbidden),
			Meta: docMeta(t.ID, TermURI(p, t)),
		})
	}
	for _, q := range p.Requirements {
		doc.Requirements = append(doc.Requirements, &DocRequirement{
			ID: q.ID, Title: opt(q.Title), Status: opt(q.Status), Body: opt(q.Body),
			Acceptance: optList(q.Acceptance),
		})
	}
	for _, c := range p.Contexts {
		dc := &DocContext{Name: c.Name, Description: opt(c.Description), Meta: docMeta(c.ID, ContextURI(p, c))}
		for _, r := range c.Relations {
			dc.Relations = append(dc.Relations, &DocRelation{To: r.To, Kind: opt(r.Kind), Role: opt(r.Role), Note: opt(r.Note)})
		}
		for _, o := range c.Objects {
			do := &DocObject{
				Name: o.Name, Kind: opt(o.Kind), Aggregate: opt(o.Aggregate),
				Description: opt(o.Description), Schema: opt(o.Schema),
				Requirements: optList(o.Requirements), Meta: docMeta(o.ID, ObjectURI(p, c, o)),
			}
			for _, f := range o.Fields {
				do.Fields = append(do.Fields, &DocField{
					Name: f.Name, Type: opt(f.Type), Required: optTrue(f.Required), Identity: optTrue(f.Identity),
					Description: opt(f.Description), Schema: opt(f.Schema), Custom: optTrue(f.Custom),
					Enum: optList(f.Enum), Meta: docMeta(f.ID, FieldURI(p, c, o, f)),
				})
			}
			dc.Objects = append(dc.Objects, do)
		}
		doc.Contexts = append(doc.Contexts, dc)
	}
	return doc
}

func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optTrue(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func optList(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return slices.Clone(s)
}

func docMeta(id, uri string) *DocMeta {
	if !IsULID(id) {
		return nil
	}
	return &DocMeta{URI: uri}
}

// EncodeDocument writes doc as YAML in the project files' style: keys in
// the files' order, meta: last in each element, short string lists inline.
// The output is a valid apply document.
func EncodeDocument(doc *Document) ([]byte, error) {
	root := mapNode()
	if pr := doc.Project; pr != nil {
		m := mapNode()
		putOpt(m, "name", pr.Name)
		putOpt(m, "namespace", pr.Namespace)
		putOpt(m, "schemaorg_version", pr.SchemaorgVersion)
		put(root, "project", m)
	}
	putDocMeta(root, doc.Meta)
	if doc.Glossary != nil {
		s := seqNode(len(doc.Glossary) == 0)
		for _, t := range doc.Glossary {
			m := mapNode()
			putStr(m, "name", t.Name)
			putOpt(m, "definition", t.Definition)
			putList(m, "synonyms", t.Synonyms, true)
			putList(m, "forbidden", t.Forbidden, true)
			putDocMeta(m, t.Meta)
			s.Content = append(s.Content, m)
		}
		put(root, "glossary", s)
	}
	if doc.Requirements != nil {
		s := seqNode(len(doc.Requirements) == 0)
		for _, q := range doc.Requirements {
			m := mapNode()
			putStr(m, "id", q.ID)
			putOpt(m, "title", q.Title)
			putOpt(m, "status", q.Status)
			putOpt(m, "body", q.Body)
			putList(m, "acceptance", q.Acceptance, false)
			s.Content = append(s.Content, m)
		}
		put(root, "requirements", s)
	}
	if doc.Contexts != nil {
		s := seqNode(len(doc.Contexts) == 0)
		for _, c := range doc.Contexts {
			s.Content = append(s.Content, encodeDocContext(c))
		}
		put(root, "contexts", s)
	}
	return encode(root)
}

func encodeDocContext(c *DocContext) *yaml.Node {
	m := mapNode()
	putStr(m, "name", c.Name)
	putOpt(m, "description", c.Description)
	if c.Relations != nil {
		rels := seqNode(len(c.Relations) == 0)
		for _, r := range c.Relations {
			rm := mapNode()
			putStr(rm, "to", r.To)
			putOpt(rm, "kind", r.Kind)
			putOpt(rm, "role", r.Role)
			putOpt(rm, "note", r.Note)
			rels.Content = append(rels.Content, rm)
		}
		put(m, "relations", rels)
	}
	if c.Objects != nil {
		objs := seqNode(len(c.Objects) == 0)
		for _, o := range c.Objects {
			objs.Content = append(objs.Content, encodeDocObject(o))
		}
		put(m, "objects", objs)
	}
	putDocMeta(m, c.Meta)
	return m
}

func encodeDocObject(o *DocObject) *yaml.Node {
	m := mapNode()
	putStr(m, "name", o.Name)
	putOpt(m, "kind", o.Kind)
	putOpt(m, "aggregate", o.Aggregate)
	putOpt(m, "description", o.Description)
	putOpt(m, "schema", o.Schema)
	putList(m, "requirements", o.Requirements, true)
	if o.Fields != nil {
		fields := seqNode(len(o.Fields) == 0)
		for _, f := range o.Fields {
			fm := mapNode()
			putStr(fm, "name", f.Name)
			putOpt(fm, "type", f.Type)
			putOptBool(fm, "required", f.Required)
			putOptBool(fm, "identity", f.Identity)
			putOpt(fm, "description", f.Description)
			putOpt(fm, "schema", f.Schema)
			putOptBool(fm, "custom", f.Custom)
			putList(fm, "enum", f.Enum, true)
			putDocMeta(fm, f.Meta)
			fields.Content = append(fields.Content, fm)
		}
		put(m, "fields", fields)
	}
	putDocMeta(m, o.Meta)
	return m
}

func putOpt(m *yaml.Node, key string, v *string) {
	if v != nil {
		put(m, key, strNode(*v))
	}
}

func putOptBool(m *yaml.Node, key string, v *bool) {
	if v != nil {
		put(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(*v)})
	}
}

// putList writes a present list, empty or not.
func putList(m *yaml.Node, key string, vs []string, flow bool) {
	if vs == nil {
		return
	}
	s := seqNode(flow || len(vs) == 0)
	for _, v := range vs {
		s.Content = append(s.Content, strNode(v))
	}
	put(m, key, s)
}

func putDocMeta(m *yaml.Node, meta *DocMeta) {
	if meta == nil {
		return
	}
	mm := mapNode()
	put(mm, "uri", strNode(meta.URI))
	put(m, "meta", mm)
}

// ParseDocument reads an apply document, YAML or JSON (JSON is read as
// YAML). It is as strict as Load: an unknown key, a repeated key or a value
// of the wrong shape is a model.parse_error at document:line, and all of
// them come back together as one *contract.Error (exit 1).
func ParseDocument(data []byte) (*Document, error) {
	var probs []contract.Problem
	d := decoder{file: DocumentName, probs: &probs}
	root := d.parse(data)
	doc := &Document{}
	if root != nil {
		top := d.mapping(root, "the document", "project", "meta", "glossary", "requirements", "contexts")
		if n := top["project"]; n != nil {
			v := d.mapping(n, "project", "name", "namespace", "schemaorg_version")
			doc.Project = &DocProject{
				Name:             d.optStr(v["name"], "project.name"),
				Namespace:        d.optStr(v["namespace"], "project.namespace"),
				SchemaorgVersion: d.optStr(v["schemaorg_version"], "project.schemaorg_version"),
			}
		}
		doc.Meta = d.docMeta(top["meta"])
		if n := top["glossary"]; n != nil {
			doc.Glossary = []*DocTerm{}
			for _, tn := range d.seq(n, "glossary") {
				v := d.mapping(tn, "a term", "name", "definition", "synonyms", "forbidden", "meta")
				doc.Glossary = append(doc.Glossary, &DocTerm{
					Name: d.str(v["name"], "term name"), Definition: d.optStr(v["definition"], "definition"),
					Synonyms: d.optStrs(v["synonyms"], "synonyms"), Forbidden: d.optStrs(v["forbidden"], "forbidden"),
					Meta: d.docMeta(v["meta"]), line: tn.Line,
				})
			}
		}
		if n := top["requirements"]; n != nil {
			doc.Requirements = []*DocRequirement{}
			for _, qn := range d.seq(n, "requirements") {
				v := d.mapping(qn, "a requirement", "id", "title", "status", "body", "acceptance")
				doc.Requirements = append(doc.Requirements, &DocRequirement{
					ID: d.str(v["id"], "id"), Title: d.optStr(v["title"], "title"),
					Status: d.optStr(v["status"], "status"), Body: d.optStr(v["body"], "body"),
					Acceptance: d.optStrs(v["acceptance"], "acceptance"), line: qn.Line,
				})
			}
		}
		if n := top["contexts"]; n != nil {
			doc.Contexts = []*DocContext{}
			for _, cn := range d.seq(n, "contexts") {
				doc.Contexts = append(doc.Contexts, d.docContext(cn))
			}
		}
	}
	if len(probs) > 0 {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	return doc, nil
}

func (d decoder) docContext(n *yaml.Node) *DocContext {
	v := d.mapping(n, "a context", "name", "description", "relations", "objects", "meta")
	c := &DocContext{
		Name: d.str(v["name"], "context name"), Description: d.optStr(v["description"], "description"),
		Meta: d.docMeta(v["meta"]), line: n.Line,
	}
	if rn := v["relations"]; rn != nil {
		c.Relations = []*DocRelation{}
		for _, r := range d.seq(rn, "relations") {
			rv := d.mapping(r, "a relation", "to", "kind", "role", "note")
			c.Relations = append(c.Relations, &DocRelation{
				To: d.str(rv["to"], "to"), Kind: d.optStr(rv["kind"], "kind"),
				Role: d.optStr(rv["role"], "role"), Note: d.optStr(rv["note"], "note"), line: r.Line,
			})
		}
	}
	if on := v["objects"]; on != nil {
		c.Objects = []*DocObject{}
		for _, o := range d.seq(on, "objects") {
			c.Objects = append(c.Objects, d.docObject(o))
		}
	}
	return c
}

func (d decoder) docObject(n *yaml.Node) *DocObject {
	v := d.mapping(n, "an object", "name", "kind", "aggregate", "description", "schema", "requirements", "fields", "meta")
	o := &DocObject{
		Name: d.str(v["name"], "object name"), Kind: d.optStr(v["kind"], "kind"),
		Aggregate: d.optStr(v["aggregate"], "aggregate"), Description: d.optStr(v["description"], "description"),
		Schema: d.optStr(v["schema"], "schema"), Requirements: d.optStrs(v["requirements"], "requirements"),
		Meta: d.docMeta(v["meta"]), line: n.Line,
	}
	if fn := v["fields"]; fn != nil {
		o.Fields = []*DocField{}
		for _, f := range d.seq(fn, "fields") {
			fv := d.mapping(f, "a field", "name", "type", "required", "identity", "description", "schema", "custom", "enum", "meta")
			o.Fields = append(o.Fields, &DocField{
				Name: d.str(fv["name"], "field name"), Type: d.optStr(fv["type"], "type"),
				Required: d.optBool(fv["required"], "required"), Identity: d.optBool(fv["identity"], "identity"),
				Description: d.optStr(fv["description"], "description"), Schema: d.optStr(fv["schema"], "schema"),
				Custom: d.optBool(fv["custom"], "custom"), Enum: d.optStrs(fv["enum"], "enum"),
				Meta: d.docMeta(fv["meta"]), line: f.Line,
			})
		}
	}
	return o
}

func (d decoder) optStr(n *yaml.Node, what string) *string {
	if n == nil {
		return nil
	}
	s := d.str(n, what)
	return &s
}

func (d decoder) optBool(n *yaml.Node, what string) *bool {
	if n == nil {
		return nil
	}
	b := d.boolean(n, what)
	return &b
}

// optStrs is nil when the key is absent and non-nil (perhaps empty) when it
// is present.
func (d decoder) optStrs(n *yaml.Node, what string) []string {
	if n == nil {
		return nil
	}
	out := []string{}
	for _, c := range d.seq(n, what) {
		out = append(out, d.str(c, what+" entries"))
	}
	return out
}

func (d decoder) docMeta(n *yaml.Node) *DocMeta {
	if n == nil {
		return nil
	}
	v := d.mapping(n, "meta", "uri")
	return &DocMeta{URI: d.str(v["uri"], "meta.uri")}
}

// ApplyResult is what ApplyDocument did.
type ApplyResult struct {
	// Created and Updated name the document's elements that were added or
	// changed: "context Ordering", "object Ordering.Order", "field
	// Ordering.Order.total", "term Order", "requirement REQ-001",
	// "project". A relation change counts as a change to its context.
	Created []string
	Updated []string
	// Problems are warnings: apply.not_in_document and apply.id_in_use.
	Problems []contract.Problem
}

// ApplyDocument merges doc into p in memory (docs/project-format.md, apply
// and export). Elements match by their meta URI fragment, else by name
// within their parent (requirements by ID, relations by to:); matched
// elements take the attributes the document gives and keep the rest, and
// unmatched ones are created, keeping the document's fragment as their
// identity when no other element has it. Nothing is ever removed: each
// element the document leaves out is an apply.not_in_document warning,
// for children when the document lists that kind of child for their parent
// or is a whole model (has project:), and for contexts, terms and
// requirements only in a whole model. Finally stale names are rewritten
// (RewriteStaleNames), so references follow a rename made in the document.
//
// A document that cannot be applied (an element with no name, or two that
// match the same element) is a *contract.Error (exit 1), and p is then
// partly changed: load it again before using it.
func ApplyDocument(p *Project, doc *Document) (ApplyResult, error) {
	a := &applier{p: p, whole: doc.Project != nil, ids: map[string]string{}, claimed: map[string]bool{}, before: map[any]snap{}, made: map[any]bool{}}
	for _, c := range claims(p) {
		if *c.id != "" {
			a.ids[*c.id] = c.what
		}
	}
	a.project(doc.Project)
	a.glossary(doc.Glossary)
	a.requirements(doc.Requirements)
	a.contexts(doc.Contexts)
	if len(a.errs) > 0 {
		return ApplyResult{}, &contract.Error{Exit: contract.ExitInvalid, Problems: append(a.errs, a.warns...)}
	}
	RewriteStaleNames(p)
	res := ApplyResult{Created: a.created, Updated: []string{}, Problems: a.warns}
	for _, key := range a.order {
		s := a.before[key]
		if ownJSON(key) != s.json {
			res.Updated = append(res.Updated, s.label())
		}
	}
	if res.Created == nil {
		res.Created = []string{}
	}
	if res.Problems == nil {
		res.Problems = []contract.Problem{}
	}
	return res, nil
}

// snap is a matched element's attributes before the apply, and how to name
// it after (a rename changes its label).
type snap struct {
	label func() string
	json  string
}

type applier struct {
	p       *Project
	whole   bool
	ids     map[string]string // fragment -> the element that has it, before the apply
	claimed map[string]bool   // fragments matched or adopted so far
	before  map[any]snap      // matched element -> its label and attributes before
	made    map[any]bool      // elements the document created
	order   []any             // matched elements, in document order
	created []string
	warns   []contract.Problem
	errs    []contract.Problem
}

// ownJSON is an element's own attributes as JSON: children are left out,
// so a change to a field is not also a change to its object.
func ownJSON(e any) string {
	switch v := e.(type) {
	case *Context:
		c := *v
		c.Objects = nil
		e = &c
	case *Object:
		o := *v
		o.Fields = nil
		e = &o
	case *Project:
		e = [3]string{v.Name, v.Namespace, v.SchemaorgVersion}
	}
	b, _ := json.Marshal(e)
	return string(b)
}

func (a *applier) docLoc(line int, elem string) string {
	return location(Pos{File: DocumentName, Line: line}, elem)
}

func (a *applier) fail(code string, line int, elem, format string, args ...any) {
	a.errs = append(a.errs, contract.Problem{
		Code: code, Severity: contract.SeverityError, Message: fmt.Sprintf(format, args...), Location: a.docLoc(line, elem),
	})
}

// matched records a matched element, once; a second document element that
// matches it is an error.
func (a *applier) matched(e any, label func() string, line int, elem string) bool {
	if _, seen := a.before[e]; seen || a.made[e] {
		a.fail(CodeDuplicateName, line, elem, "the document lists %s twice", label())
		return false
	}
	a.before[e] = snap{label: label, json: ownJSON(e)}
	a.order = append(a.order, e)
	return true
}

// find matches a document element among its parent's children: by the
// fragment of its meta URI, else by name. A fragment some other element
// has (or that the document already used) is reported and ignored.
func find[T any](a *applier, items []*T, meta *DocMeta, name string, id func(*T) string, nameOf func(*T) string, line int, label string) (*T, string) {
	frag := ""
	if meta != nil {
		frag = Fragment(meta.URI)
	}
	if IsULID(frag) {
		for _, it := range items {
			if id(it) == frag {
				if a.claimed[frag] {
					break
				}
				a.claimed[frag] = true
				return it, ""
			}
		}
		if owner, used := a.ids[frag]; used || a.claimed[frag] {
			if owner == "" {
				owner = "another element of the document"
			}
			a.warns = append(a.warns, contract.Problem{
				Code: CodeIDInUse, Severity: contract.SeverityWarning, Location: a.docLoc(line, label),
				Message: fmt.Sprintf("the meta URI of %s is the identity of %s; it is matched by name instead, and gets a new identity if it is new", label, owner),
			})
			frag = ""
		}
	} else {
		frag = ""
	}
	if name != "" {
		for _, it := range items {
			if nameOf(it) == name {
				return it, ""
			}
		}
	}
	if frag != "" {
		a.claimed[frag] = true
	}
	return nil, frag
}

func setStr(dst *string, v *string) {
	if v != nil {
		*dst = *v
	}
}

func setBool(dst *bool, v *bool) {
	if v != nil {
		*dst = *v
	}
}

func setList(dst *[]string, v []string) {
	if v == nil {
		return
	}
	*dst = nil
	if len(v) > 0 {
		*dst = slices.Clone(v)
	}
}

func (a *applier) project(dp *DocProject) {
	if dp == nil {
		return
	}
	a.matched(a.p, func() string { return "project" }, 0, "project")
	setStr(&a.p.Name, dp.Name)
	setStr(&a.p.Namespace, dp.Namespace)
	setStr(&a.p.SchemaorgVersion, dp.SchemaorgVersion)
}

func (a *applier) glossary(terms []*DocTerm) {
	seen := map[*Term]bool{}
	for _, dt := range terms {
		label := "term " + dt.Name
		t, frag := find(a, a.p.Glossary, dt.Meta, dt.Name,
			func(t *Term) string { return t.ID }, func(t *Term) string { return t.Name }, dt.line, label)
		switch {
		case t != nil:
			if !a.matched(t, func() string { return "term " + t.Name }, dt.line, dt.Name) {
				continue
			}
		case dt.Name == "":
			a.fail(CodeInvalidName, dt.line, "", "a glossary term in the document has no name")
			continue
		default:
			t = &Term{Name: dt.Name, ID: frag}
			a.p.Glossary = append(a.p.Glossary, t)
			a.made[t] = true
			a.created = append(a.created, label)
		}
		seen[t] = true
		if dt.Name != "" {
			t.Name = dt.Name
		}
		setStr(&t.Definition, dt.Definition)
		setList(&t.Synonyms, dt.Synonyms)
		setList(&t.Forbidden, dt.Forbidden)
	}
	if a.whole {
		for _, t := range a.p.Glossary {
			if !seen[t] {
				a.missing(location(orFile(t.Pos, GlossaryFile), t.Name), "term "+t.Name, TermURI(a.p, t), "domainforge term rm "+quoteArg(t.Name))
			}
		}
	}
}

func (a *applier) requirements(reqs []*DocRequirement) {
	seen := map[*Requirement]bool{}
	for _, dq := range reqs {
		if dq.ID == "" {
			a.fail(CodeInvalid, dq.line, "", "a requirement in the document has no id")
			continue
		}
		var q *Requirement
		for _, r := range a.p.Requirements {
			if r.ID == dq.ID {
				q = r
			}
		}
		if q != nil {
			if !a.matched(q, func() string { return "requirement " + q.ID }, dq.line, dq.ID) {
				continue
			}
		} else {
			q = &Requirement{ID: dq.ID}
			a.p.Requirements = append(a.p.Requirements, q)
			a.made[q] = true
			a.created = append(a.created, "requirement "+q.ID)
		}
		seen[q] = true
		setStr(&q.Title, dq.Title)
		setStr(&q.Status, dq.Status)
		setStr(&q.Body, dq.Body)
		setList(&q.Acceptance, dq.Acceptance)
	}
	if a.whole {
		for _, q := range a.p.Requirements {
			if !seen[q] {
				a.missing(location(orFile(q.Pos, RequirementsFile), q.ID), "requirement "+q.ID, RequirementURI(a.p, q), "domainforge req rm "+q.ID)
			}
		}
	}
}

func (a *applier) contexts(ctxs []*DocContext) {
	seen := map[*Context]bool{}
	for _, dc := range ctxs {
		label := "context " + dc.Name
		c, frag := find(a, a.p.Contexts, dc.Meta, dc.Name,
			func(c *Context) string { return c.ID }, func(c *Context) string { return c.Name }, dc.line, label)
		switch {
		case c != nil:
			if !a.matched(c, func() string { return "context " + c.Name }, dc.line, dc.Name) {
				continue
			}
		case dc.Name == "":
			a.fail(CodeInvalidName, dc.line, "", "a context in the document has no name")
			continue
		default:
			c = &Context{Name: dc.Name, ID: frag}
			a.p.Contexts = append(a.p.Contexts, c)
			a.made[c] = true
			a.created = append(a.created, label)
		}
		seen[c] = true
		if dc.Name != "" {
			c.Name = dc.Name
		}
		setStr(&c.Description, dc.Description)
		a.relations(c, dc)
		a.objects(c, dc)
	}
	if a.whole {
		for _, c := range a.p.Contexts {
			if !seen[c] {
				a.missing(ctxLoc(c), "context "+c.Name, ContextURI(a.p, c), "domainforge context rm "+c.Name)
			}
		}
	}
}

func (a *applier) relations(c *Context, dc *DocContext) {
	seen := map[*Relation]bool{}
	for _, dr := range dc.Relations {
		if dr.To == "" {
			a.fail(CodeInvalid, dr.line, c.Name, "a relation of %s in the document has no to:", c.Name)
			continue
		}
		var r *Relation
		for _, have := range c.Relations {
			if have.To == dr.To && !seen[have] {
				r = have
				break
			}
		}
		if r == nil {
			r = &Relation{To: dr.To}
			c.Relations = append(c.Relations, r)
		}
		seen[r] = true
		setStr(&r.Kind, dr.Kind)
		setStr(&r.Role, dr.Role)
		setStr(&r.Note, dr.Note)
	}
	if dc.Relations == nil && !a.whole {
		return
	}
	for _, r := range c.Relations {
		if !seen[r] {
			a.warns = append(a.warns, contract.Problem{
				Code: CodeNotInDocument, Severity: contract.SeverityWarning,
				Location: location(orFile(r.Pos, ContextFile(c)), c.Name+" -> "+r.To),
				Message:  fmt.Sprintf("the relation %s -> %s is not in the document; apply keeps it (remove it from %s by hand)", c.Name, r.To, ContextFile(c)),
			})
		}
	}
}

func (a *applier) objects(c *Context, dc *DocContext) {
	seen := map[*Object]bool{}
	for _, do := range dc.Objects {
		label := "object " + c.Name + "." + do.Name
		o, frag := find(a, c.Objects, do.Meta, do.Name,
			func(o *Object) string { return o.ID }, func(o *Object) string { return o.Name }, do.line, label)
		switch {
		case o != nil:
			if !a.matched(o, func() string { return "object " + c.Name + "." + o.Name }, do.line, o.Name) {
				continue
			}
		case do.Name == "":
			a.fail(CodeInvalidName, do.line, c.Name, "an object of %s in the document has no name", c.Name)
			continue
		default:
			o = &Object{Name: do.Name, ID: frag}
			c.Objects = append(c.Objects, o)
			a.made[o] = true
			a.created = append(a.created, label)
		}
		seen[o] = true
		if do.Name != "" {
			o.Name = do.Name
		}
		setStr(&o.Kind, do.Kind)
		setStr(&o.Aggregate, do.Aggregate)
		setStr(&o.Description, do.Description)
		setStr(&o.Schema, do.Schema)
		setList(&o.Requirements, do.Requirements)
		a.fields(c, o, do)
	}
	if dc.Objects == nil && !a.whole {
		return
	}
	for _, o := range c.Objects {
		if !seen[o] {
			a.missing(objLoc(c, o), "object "+c.Name+"."+o.Name, ObjectURI(a.p, c, o), "domainforge object rm "+c.Name+"."+o.Name)
		}
	}
}

func (a *applier) fields(c *Context, o *Object, do *DocObject) {
	seen := map[*Field]bool{}
	for _, df := range do.Fields {
		label := "field " + c.Name + "." + o.Name + "." + df.Name
		f, frag := find(a, o.Fields, df.Meta, df.Name,
			func(f *Field) string { return f.ID }, func(f *Field) string { return f.Name }, df.line, label)
		switch {
		case f != nil:
			if !a.matched(f, func() string { return "field " + c.Name + "." + o.Name + "." + f.Name }, df.line, o.Name+"."+f.Name) {
				continue
			}
		case df.Name == "":
			a.fail(CodeInvalidName, df.line, o.Name, "a field of %s in the document has no name", o.Name)
			continue
		default:
			f = &Field{Name: df.Name, ID: frag}
			o.Fields = append(o.Fields, f)
			a.made[f] = true
			a.created = append(a.created, label)
		}
		seen[f] = true
		if df.Name != "" {
			f.Name = df.Name
		}
		setStr(&f.Type, df.Type)
		setBool(&f.Required, df.Required)
		setBool(&f.Identity, df.Identity)
		setStr(&f.Description, df.Description)
		setStr(&f.Schema, df.Schema)
		setBool(&f.Custom, df.Custom)
		setList(&f.Enum, df.Enum)
	}
	if do.Fields == nil && !a.whole {
		return
	}
	for _, f := range o.Fields {
		if !seen[f] {
			a.missing(fieldLoc(c, o, f), "field "+c.Name+"."+o.Name+"."+f.Name, FieldURI(a.p, c, o, f),
				"domainforge field rm "+c.Name+"."+o.Name+"."+f.Name)
		}
	}
}

// missing reports an element the document leaves out.
func (a *applier) missing(loc, label, uri, hint string) {
	a.warns = append(a.warns, contract.Problem{
		Code: CodeNotInDocument, Severity: contract.SeverityWarning, Location: loc, Hint: hint,
		Message: fmt.Sprintf("%s (%s) is not in the document; apply keeps it", label, uri),
	})
}

// quoteArg quotes a shell argument that needs it.
func quoteArg(s string) string {
	for _, r := range s {
		if !(r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}
