package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised by ApplyDocument (docs/project-format.md, apply and
// export).
const (
	CodeNotInDocument = "apply.not_in_document"
	CodeIDInUse       = "apply.id_in_use"
)

// ApplyResult is what ApplyDocument did.
type ApplyResult struct {
	// Created and Updated name the document's elements that were added or
	// changed: "context Ordering", "object Ordering.Order", "field
	// Ordering.Order.total", "term Order", "requirement REQ-001",
	// "project". A relation change counts as a change to its context; a
	// change to meta.refs alone is not a change.
	Created []string
	Updated []string
	// Problems are warnings: apply.not_in_document and apply.id_in_use.
	Problems []contract.Problem
	// Events are the event names the document wrote or changed (a new
	// transition or one whose event changed, a step's event, a new
	// failure's), transitions first; names the project already had are not
	// listed. The caller refuses one no command can write (core: apply
	// and createProject refuse machine.bad_event).
	Events []EventUse
	// Refused are what the document writes that no command can (exit 2,
	// the caller refuses the whole apply): a source it writes or changes
	// that is source.empty, bad_url, bad_path or bad_line, and a shard
	// name that is not one (model.bad_value).
	Refused []contract.Problem
}

// EventUse is one event name an apply document wrote or changed.
type EventUse struct {
	Event    string // as the model now holds it
	Location string // the document line: document:12 (Order#lifecycle/...)
}

// ApplyDocument merges doc into p in memory (docs/project-format.md, apply
// and export). It works on a copy and replaces p's contents only when the
// whole document applies, so on an error p is unchanged.
//
// Renames come first: an element whose meta fragment matches one in the
// project under another name is renamed with RenameContext, RenameObject,
// RenameField or RenameTerm, which rewrite every reference to it. Then
// elements match by fragment, else by name within their parent
// (requirements by ID, relations by to:); matched elements take the
// attributes the document gives (absent or null keeps) and unmatched ones
// are created, keeping the document's fragment as identity when no other
// element has it. References the document writes (field types, aggregate:,
// relation to:) are resolved last, against the renamed model: a name that
// no longer exists but is the old name of an element this document
// renames (its old name in the project, or the name in its meta URI) is
// rewritten to the new one, so a rename document applies the same way
// twice. Nothing is ever removed; see the spec for apply.not_in_document.
func ApplyDocument(p *Project, doc *Document) (ApplyResult, error) {
	q := Clone(p)
	a := &applier{
		p: q, whole: doc.Project != nil, ids: map[string]string{}, claimed: map[string]bool{},
		before: map[any]snap{}, made: map[any]bool{}, initial: map[any]string{},
		ctxAlias: map[string]*Context{}, objAlias: map[*Context]map[string]*Object{},
		stateAlias: map[*Machine]map[string]*State{}, machAlias: map[*Object]map[string]*Machine{},
	}
	for _, c := range claims(q) {
		if *c.id != "" {
			a.ids[*c.id] = c.what
		}
	}
	a.snapshot()
	a.docShard = doc.Shard
	if doc.Shard != nil && !IsShardName(*doc.Shard) {
		a.refused = append(a.refused, contract.Problem{Code: "model.bad_value", Severity: contract.SeverityError, Location: DocumentName,
			Message: fmt.Sprintf("the document's shard %q is not a shard name: lower-case letters, digits and hyphens, at most %d", clipAt(*doc.Shard, 64), MaxShardName)})
		a.docShard = nil
	}
	if doc.shardsFault != "" {
		a.refused = append(a.refused, contract.Problem{Code: "model.bad_value", Severity: contract.SeverityError, Location: DocumentName,
			Message: "the document's " + doc.shardsFault})
	}
	a.renames(doc)
	if len(a.errs) == 0 {
		a.projectMeta(doc.Meta)
		a.project(doc.Project)
		a.imports(doc.Imports)
		a.glossary(doc.Glossary)
		a.requirements(doc.Requirements)
		a.contexts(doc.Contexts)
		a.references()
		a.checkExternalIDs()
	}
	if len(a.errs) > 0 {
		return ApplyResult{}, contract.Problems(contract.ExitInvalid, AnnotateURIs(p, append(a.errs, a.warns...)))
	}
	RewriteStaleNames(q)
	refreshURIs(q)
	*p = *q
	res := ApplyResult{Created: a.created, Updated: []string{}, Problems: AnnotateURIs(p, a.warns), Events: append(a.events, a.flowEvents...), Refused: a.refused}
	for _, key := range a.order {
		if was, ok := a.initial[key]; ok && ownJSON(key) != was {
			res.Updated = append(res.Updated, a.before[key].label())
		}
	}
	if a.importsChanged {
		res.Updated = append(res.Updated, "imports")
	}
	if res.Created == nil {
		res.Created = []string{}
	}
	if res.Problems == nil {
		res.Problems = []contract.Problem{}
	}
	return res, nil
}

// refreshURIs sets each context's and object's meta URI to what the next
// write gives it, so validation after an apply does not report the apply's
// own renames as meta.stale_name. Elements without an identity keep none.
func refreshURIs(p *Project) {
	if IsULID(p.ID) {
		p.URI = ProjectURI(p)
	}
	for _, c := range p.Contexts {
		if IsULID(c.ID) {
			c.URI = ContextURI(p, c)
		}
		for _, o := range c.Objects {
			if IsULID(o.ID) {
				o.URI = ObjectURI(p, c, o)
			}
		}
		for _, f := range c.Flows {
			if IsULID(f.ID) {
				f.URI = FlowURI(p, c, f)
			}
		}
	}
}

// snap is a matched element's label, worked out after the apply (a rename
// changes it).
type snap struct{ label func() string }

type applier struct {
	p        *Project
	whole    bool
	ids      map[string]string // fragment -> the element that has it, before the apply
	claimed  map[string]bool   // fragments matched or adopted so far
	before   map[any]snap      // matched elements
	made     map[any]bool      // elements the document created
	initial  map[any]string    // every element's own attributes before the apply
	order    []any             // matched elements, in document order
	created  []string
	warns    []contract.Problem
	errs     []contract.Problem
	ctxAlias map[string]*Context             // old context name or URI label -> renamed context
	objAlias map[*Context]map[string]*Object // per context: old object name -> object
	// stateAlias is, per machine, old state names -> renamed state.
	stateAlias map[*Machine]map[string]*State
	// machAlias is, per object, old machine names -> renamed machine.
	machAlias  map[*Object]map[string]*Machine
	pending    []func() // reference updates, run after every element exists
	events     []EventUse
	flowEvents []EventUse // recorded by pending, after every transition's
	refused    []contract.Problem
	docShard   *string
	// extIDs are the requirements whose external ID the document set to a
	// new value: apply refuses a duplicate only among them.
	extIDs []*Requirement
	// importsChanged says the document added or changed an import.
	importsChanged bool
}

func (a *applier) snapshot() {
	a.initial[a.p] = ownJSON(a.p)
	for _, t := range a.p.Glossary {
		a.initial[t] = ownJSON(t)
	}
	for _, q := range a.p.Requirements {
		a.initial[q] = ownJSON(q)
	}
	for _, c := range a.p.Contexts {
		a.initial[c] = ownJSON(c)
		for _, o := range c.Objects {
			a.initial[o] = ownJSON(o)
			for _, f := range o.Fields {
				a.initial[f] = ownJSON(f)
			}
			for _, m := range o.Machines {
				a.initial[m] = ownJSON(m)
				for _, st := range m.States {
					a.initial[st] = ownJSON(st)
				}
				for _, t := range m.Transitions {
					a.initial[t] = ownJSON(t)
				}
			}
			for _, r := range o.Rules {
				a.initial[r] = ownJSON(r)
			}
		}
		for _, f := range c.Flows {
			a.initial[f] = ownJSON(f)
			for _, st := range f.Steps {
				a.initial[st] = ownJSON(st)
			}
		}
	}
}

// ownJSON is an element's own attributes as JSON: children, positions and
// meta (URI, refs) are left out, so a change to a field is not also a
// change to its object, and refreshed refs are not a change at all.
func ownJSON(e any) string {
	switch v := e.(type) {
	case *Context:
		c := *v
		c.Objects, c.Flows, c.Refs, c.URI = nil, nil, nil, ""
		e = &c
	case *Object:
		o := *v
		o.Fields, o.Machines, o.Rules, o.Refs, o.URI = nil, nil, nil, nil, ""
		e = &o
	case *Machine:
		m := *v
		m.States, m.Transitions, m.URI = nil, nil, ""
		e = &m
	case *State:
		st := *v
		st.URI = ""
		e = &st
	case *Transition:
		t := *v
		t.URI = ""
		e = &t
	case *Rule:
		r := *v
		r.URI = ""
		e = &r
	case *Flow:
		f := *v
		f.Steps, f.Refs, f.URI = nil, nil, ""
		e = &f
	case *Step:
		st := *v
		st.URI = ""
		e = &st
	case *Field:
		f := *v
		f.URI = ""
		e = &f
	case *Term:
		t := *v
		t.URI = ""
		e = &t
	case *Project:
		e = [4]string{v.ID, v.Name, v.Namespace, v.SchemaorgVersion}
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

// failErr records a rename helper's refusal at the document's line.
func (a *applier) failErr(err error, line int) {
	for _, pr := range contract.ProblemsOf(err) {
		pr.Location = a.docLoc(line, "") + " -> " + pr.Location
		a.errs = append(a.errs, pr)
	}
}

// matched records a matched element, once; a second document element that
// matches it (or one the document created) is an error.
func (a *applier) matched(e any, label func() string, line int, elem string) bool {
	if _, seen := a.before[e]; seen || a.made[e] {
		a.fail(CodeDuplicateName, line, elem, "the document lists %s twice", label())
		return false
	}
	a.before[e] = snap{label: label}
	a.order = append(a.order, e)
	return true
}

func fragmentOf(meta *DocMeta) string {
	if meta == nil {
		return ""
	}
	if f := Fragment(meta.URI); IsULID(f) {
		return f
	}
	return ""
}

// byFragment is the element of items with the document element's fragment.
func byFragment[T any](items []*T, meta *DocMeta, id func(*T) string) *T {
	frag := fragmentOf(meta)
	if frag == "" {
		return nil
	}
	for _, it := range items {
		if id(it) == frag {
			return it
		}
	}
	return nil
}

func ctxID(c *Context) string { return c.ID }
func objID(o *Object) string  { return o.ID }
func fieldID(f *Field) string { return f.ID }
func termID(t *Term) string   { return t.ID }

func (a *applier) contextNamed(name string) *Context {
	for _, c := range a.p.Contexts {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func objectNamed(c *Context, name string) *Object {
	for _, o := range c.Objects {
		if o.Name == name {
			return o
		}
	}
	return nil
}

// lastSegment is the last path segment of a meta URI: the name an object
// had when the URI was written.
func lastSegment(uri string) string {
	p := uriPath(uri)
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// rename is one rename the document asks for: run renames the element,
// rewriting references to it.
type rename struct {
	to   string
	line int
	run  func(name string) error
}

// renames renames the elements the document matches by fragment under
// another name, and records the names they had for references. All renames
// are collected first and then made in two phases, each element through a
// temporary name, so swaps (A and B exchanging names) and chains (A to B, B
// to C) work in any document order; a final name that collides is still
// refused by the rename helper.
func (a *applier) renames(doc *Document) {
	var plan []rename
	for _, dc := range doc.Contexts {
		c, r := a.renameContext(dc)
		plan = append(plan, r...)
		if c == nil {
			continue
		}
		for _, do := range dc.Objects {
			plan = append(plan, a.renameObject(c, do)...)
		}
		for _, df := range dc.Flows {
			plan = append(plan, a.renameFlow(c, df)...)
		}
	}
	for _, dt := range doc.Glossary {
		if t := byFragment(a.p.Glossary, dt.Meta, termID); t != nil && dt.Name != "" && dt.Name != t.Name {
			plan = append(plan, rename{dt.Name, dt.line, func(n string) error { return RenameTerm(a.p, t, n) }})
		}
	}
	for i, r := range plan {
		if err := r.run(fmt.Sprintf("DomainforgeRenaming%dX", i)); err != nil {
			a.failErr(err, r.line)
			return
		}
	}
	for _, r := range plan {
		if err := r.run(r.to); err != nil {
			a.failErr(err, r.line)
		}
	}
}

// renameContext finds the context dc stands for (nil when it is new) and
// the rename it asks for, if any.
func (a *applier) renameContext(dc *DocContext) (*Context, []rename) {
	c := byFragment(a.p.Contexts, dc.Meta, ctxID)
	if c == nil {
		if dc.Name == "" {
			return nil, nil
		}
		return a.contextNamed(dc.Name), nil
	}
	a.ctxAlias[uriPath(dc.Meta.URI)] = c // the kebab-case directory label
	if dc.Name == "" || dc.Name == c.Name {
		return c, nil
	}
	a.ctxAlias[c.Name] = c
	return c, []rename{{dc.Name, dc.line, func(n string) error { return RenameContext(a.p, c, n) }}}
}

// renameObject lists the renames the document asks for an object of c and
// its fields.
func (a *applier) renameObject(c *Context, do *DocObject) []rename {
	var plan []rename
	o := byFragment(c.Objects, do.Meta, objID)
	switch {
	case o != nil:
		a.objAliasFor(c)[lastSegment(do.Meta.URI)] = o
		if do.Name != "" && do.Name != o.Name {
			a.objAliasFor(c)[o.Name] = o
			plan = append(plan, rename{do.Name, do.line, func(n string) error { return RenameObject(a.p, o, n) }})
		}
	case do.Name != "":
		o = objectNamed(c, do.Name)
	}
	if o == nil {
		return plan
	}
	for _, df := range do.Fields {
		if f := byFragment(o.Fields, df.Meta, fieldID); f != nil && df.Name != "" && df.Name != f.Name {
			plan = append(plan, rename{df.Name, df.line, func(n string) error { return RenameField(a.p, o, f, n) }})
		}
	}
	return append(plan, a.renameMachines(o, do)...)
}

func (a *applier) objAliasFor(c *Context) map[string]*Object {
	m := a.objAlias[c]
	if m == nil {
		m = map[string]*Object{}
		a.objAlias[c] = m
	}
	return m
}

// contextRef resolves a context name the document writes: by name, else
// as the old name (or URI label) of a context this document renamed.
func (a *applier) contextRef(name string) (*Context, bool) {
	if c := a.contextNamed(name); c != nil {
		return c, false
	}
	if c := a.ctxAlias[name]; c != nil {
		return c, true
	}
	if c := a.ctxAlias[Kebab(name)]; c != nil && Kebab(name) != "" {
		return c, true
	}
	return nil, false
}

// objectRef rewrites an object name the document writes in context c
// (Name or Context.Name) to what it names after the renames.
func (a *applier) objectRef(c *Context, name string) string {
	ctxName, objName, qualified := cutQualified(name)
	tc, renamedCtx := c, false
	if qualified {
		tc, renamedCtx = a.contextRef(ctxName)
		if tc == nil {
			return name
		}
	}
	prefix := ""
	if qualified {
		prefix = tc.Name + "."
	}
	if objectNamed(tc, objName) != nil {
		if renamedCtx {
			return prefix + objName
		}
		return name
	}
	if o := a.objAlias[tc][objName]; o != nil {
		return prefix + o.Name
	}
	if renamedCtx {
		return prefix + objName
	}
	return name
}

// references runs the reference updates the merge deferred.
func (a *applier) references() {
	for _, f := range a.pending {
		f()
	}
}

// find matches a document element among its parent's children: by the
// fragment of its meta URI, else by name. A fragment some other element
// has (or that the document already used) is reported and ignored.
func find[T any](a *applier, items []*T, meta *DocMeta, name string, id func(*T) string, nameOf func(*T) string, line int, label string) (*T, string) {
	frag := fragmentOf(meta)
	if frag != "" {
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

// projectMeta adopts the document's project identity when no other element
// has it, so an export applied to a new project reproduces it.
func (a *applier) projectMeta(meta *DocMeta) {
	frag := fragmentOf(meta)
	if frag == "" || frag == a.p.ID {
		return
	}
	// A project that has an identity and content keeps its identity: the
	// document is another project's, or an old export.
	if IsULID(a.p.ID) && (len(a.p.Contexts) > 0 || len(a.p.Glossary) > 0 || len(a.p.Requirements) > 0) {
		a.warns = append(a.warns, contract.Problem{
			Code: CodeIDInUse, Severity: contract.SeverityWarning, Location: a.docLoc(0, "project"),
			Message: "the document's project meta URI differs from this project's identity, which is kept: only a new, empty project takes the document's",
		})
		return
	}
	if owner, used := a.ids[frag]; used {
		a.warns = append(a.warns, contract.Problem{
			Code: CodeIDInUse, Severity: contract.SeverityWarning, Location: a.docLoc(0, "project"),
			Message: fmt.Sprintf("the project's meta URI is the identity of %s; the project keeps its own", owner),
		})
		return
	}
	a.p.ID = frag
	a.claimed[frag] = true
	if _, seen := a.before[a.p]; !seen {
		a.matched(a.p, func() string { return "project" }, 0, "project")
	}
}

func (a *applier) project(dp *DocProject) {
	if dp == nil {
		return
	}
	if _, seen := a.before[a.p]; !seen {
		a.matched(a.p, func() string { return "project" }, 0, "project")
	}
	setStr(&a.p.Name, dp.Name)
	setStr(&a.p.Namespace, dp.Namespace)
	setStr(&a.p.SchemaorgVersion, dp.SchemaorgVersion)
}

// imports adds and updates the project's imports by name. One the
// document leaves out is kept, with a warning (removing one is import rm,
// which confirms).
func (a *applier) imports(list []*DocImport) {
	if list == nil {
		return
	}
	seen := map[*Import]bool{}
	for _, di := range list {
		i := a.p.ImportNamed(di.Name)
		if i == nil {
			if di.Path == nil || di.Namespace == nil {
				a.fail(CodeInvalid, di.line, "import "+di.Name, "the new import %s needs a path and a namespace", Clip(di.Name))
				continue
			}
			i = &Import{Name: di.Name}
			a.p.Imports = append(a.p.Imports, i)
			a.importsChanged = true
		} else if seen[i] {
			a.fail(CodeDuplicateName, di.line, "import "+di.Name, "the document names the import %s twice", Clip(di.Name))
			continue
		}
		seen[i] = true
		was := *i
		setStr(&i.Path, di.Path)
		setStr(&i.Namespace, di.Namespace)
		setStr(&i.Pin, di.Pin)
		if was.Path != i.Path || was.Namespace != i.Namespace {
			// Another directory or namespace: what was loaded is not it.
			i.SetProject(nil)
			i.Fingerprint, i.Problem, i.Tried = "", nil, false
		}
		if was.Path != i.Path || was.Namespace != i.Namespace || was.Pin != i.Pin {
			a.importsChanged = true
		}
	}
	for _, i := range a.p.Imports {
		if !seen[i] {
			a.missing(importLoc(i), "import "+i.Name, i.Namespace, "domainforge import rm "+QuoteArg(i.Name))
		}
	}
}

func (a *applier) glossary(terms []*DocTerm) {
	seen := map[*Term]bool{}
	for _, dt := range terms {
		label := "term " + dt.Name
		t, frag := find(a, a.p.Glossary, dt.Meta, dt.Name, termID, func(t *Term) string { return t.Name }, dt.line, label)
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
		setStr(&t.Definition, dt.Definition)
		setList(&t.Synonyms, dt.Synonyms)
		setList(&t.Forbidden, dt.Forbidden)
		a.setSources(&t.Sources, dt.Sources, dt.line, t.Name)
		a.shard(&t.Shard, dt.Shard, a.made[t], GlossaryDir, dt.line, "term "+t.Name)
	}
	if a.whole {
		for _, t := range a.p.Glossary {
			if !seen[t] {
				a.missing(location(orFile(t.Pos, TermFile(a.p, t)), t.Name), "term "+t.Name, TermURI(a.p, t), "domainforge term rm "+QuoteArg(t.Name))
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
		if dq.ExternalID != nil && *dq.ExternalID != q.ExternalID {
			q.ExternalID = *dq.ExternalID
			a.extIDs = append(a.extIDs, q)
		}
		a.setSources(&q.Sources, dq.Sources, dq.line, q.ID)
		a.shard(&q.Shard, dq.Shard, a.made[q], RequirementsDir, dq.line, "requirement "+q.ID)
		setStr(&q.Title, dq.Title)
		setStr(&q.Status, dq.Status)
		setStr(&q.Body, dq.Body)
		setList(&q.Acceptance, dq.Acceptance)
	}
	if a.whole {
		for _, q := range a.p.Requirements {
			if !seen[q] {
				a.missing(location(orFile(q.Pos, RequirementFile(a.p, q)), q.ID), "requirement "+q.ID, RequirementURI(a.p, q), "domainforge req rm "+q.ID)
			}
		}
	}
}

func (a *applier) contexts(ctxs []*DocContext) {
	seen := map[*Context]bool{}
	for _, dc := range ctxs {
		label := "context " + dc.Name
		c, frag := find(a, a.p.Contexts, dc.Meta, dc.Name, ctxID, func(c *Context) string { return c.Name }, dc.line, label)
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
		setStr(&c.Description, dc.Description)
		a.setSources(&c.Sources, dc.Sources, dc.line, c.Name)
		c, dc := c, dc
		a.pending = append(a.pending, func() { a.relations(c, dc) })
		a.objects(c, dc)
		a.flows(c, dc)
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
		to := dr.To
		if t, _ := a.contextRef(dr.To); t != nil {
			to = t.Name
		}
		var r *Relation
		for _, have := range c.Relations {
			if have.To == to && !seen[have] {
				r = have
				break
			}
		}
		if r == nil {
			r = &Relation{To: to}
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
				Message:  fmt.Sprintf("the relation %s -> %s is not in the document; apply keeps it", c.Name, r.To),
				Hint:     "domainforge context unrelate " + QuoteArg(c.Name) + " " + QuoteArg(r.To),
			})
		}
	}
}

func (a *applier) objects(c *Context, dc *DocContext) {
	seen := map[*Object]bool{}
	for _, do := range dc.Objects {
		label := "object " + c.Name + "." + do.Name
		o, frag := find(a, c.Objects, do.Meta, do.Name, objID, func(o *Object) string { return o.Name }, do.line, label)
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
		setStr(&o.Kind, do.Kind)
		setStr(&o.Description, do.Description)
		setStr(&o.Schema, do.Schema)
		setList(&o.Requirements, do.Requirements)
		a.setSources(&o.Sources, do.Sources, do.line, o.Name)
		if do.Aggregate != nil {
			o, agg := o, *do.Aggregate
			a.pending = append(a.pending, func() { o.Aggregate = a.objectRef(c, agg) })
		}
		a.fields(c, o, do)
		a.machines(c, o, do)
		a.rules(c, o, do)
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
		f, frag := find(a, o.Fields, df.Meta, df.Name, fieldID, func(f *Field) string { return f.Name }, df.line, label)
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
		if df.Type != nil {
			f, typ := f, *df.Type
			a.pending = append(a.pending, func() { f.Type = a.typeRef(c, typ) })
		}
		setBool(&f.Required, df.Required)
		setBool(&f.Identity, df.Identity)
		setStr(&f.Description, df.Description)
		setStr(&f.Schema, df.Schema)
		setBool(&f.Custom, df.Custom)
		setList(&f.Enum, df.Enum)
		if df.Min != nil {
			f.Min = clonePtr(df.Min)
		}
		if df.Max != nil {
			f.Max = clonePtr(df.Max)
		}
		if df.Scale != nil {
			f.Scale = clonePtr(df.Scale)
		}
		if df.MinLength != nil {
			f.MinLength = clonePtr(df.MinLength)
		}
		if df.MaxLength != nil {
			f.MaxLength = clonePtr(df.MaxLength)
		}
		setStr(&f.Pattern, df.Pattern)
		setStr(&f.Format, df.Format)
		a.setSources(&f.Sources, df.Sources, df.line, f.Name)
	}
	if do.Fields == nil && !a.whole {
		return
	}
	for _, f := range o.Fields {
		if !seen[f] {
			a.missing(fieldLoc(c, o, f), "field "+c.Name+"."+o.Name+"."+f.Name, FieldURI(a.p, c, o, f),
				"domainforge object field rm "+c.Name+"."+o.Name+"."+f.Name)
		}
	}
}

// typeRef rewrites the object a field type names, keeping its form.
func (a *applier) typeRef(c *Context, typ string) string {
	t, err := ParseType(typ)
	if err != nil || t.Primitive != "" {
		return typ
	}
	now := a.objectRef(c, t.Target())
	if now == t.Target() {
		return typ
	}
	t.Context, t.Name, _ = cutQualified(now)
	return t.String()
}

// missing reports an element the document leaves out.
func (a *applier) missing(loc, label, uri, hint string) {
	a.warns = append(a.warns, contract.Problem{
		Code: CodeNotInDocument, Severity: contract.SeverityWarning, Location: loc, Hint: hint,
		Message: fmt.Sprintf("%s (%s) is not in the document; apply keeps it", label, uri),
	})
}

// QuoteArg quotes a shell argument that needs it: one made of letters,
// digits, '-', '_' and '.' stays as it is, anything else (the empty string
// included) is single-quoted.
func QuoteArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// setSources replaces an element's sources with a present list from the
// document, recording each source it writes or changes that no command
// could write (Refused). An unchanged list is never refused.
func (a *applier) setSources(dst *[]Source, v []Source, line int, elem string) {
	if v == nil {
		return
	}
	if SourcesEqual(*dst, v) {
		return
	}
	for i, s := range v {
		if SourceFault(s) != "" {
			continue // structural: validation refuses it
		}
		for _, is := range CheckSource(s) {
			if is.Code == CodeSourceURLToken {
				continue
			}
			a.refused = append(a.refused, contract.Problem{Code: is.Code, Severity: contract.SeverityError,
				Location: a.docLoc(line, elem), Message: fmt.Sprintf("source %d of %s: %s", i+1, elem, is.Message)})
		}
	}
	*dst = nil
	if len(v) > 0 {
		*dst = cloneSources(v)
	}
}

// shard places a term or requirement (docs/project-format.md, Sharded
// glossary and requirements): in the file layout a shard is ignored with
// one warning per kind; in the dir layout a present shard places a new
// element or moves a matched one, and a new one without falls back to the
// document's shard, then the first shard by name (model.shard_default).
func (a *applier) shard(dst *string, v *string, isNew bool, dir string, line int, label string) {
	inDir := (dir == GlossaryDir && a.p.GlossaryInDir()) || (dir == RequirementsDir && a.p.RequirementsInDir())
	if !inDir {
		if v != nil || a.docShard != nil {
			a.ignoredShard(dir)
		}
		return
	}
	pick := v
	if pick == nil && isNew {
		pick = a.docShard
	}
	if pick != nil {
		if !IsShardName(*pick) {
			a.refused = append(a.refused, contract.Problem{Code: "model.bad_value", Severity: contract.SeverityError, Location: a.docLoc(line, label),
				Message: fmt.Sprintf("%s names the shard %q; a shard's name is lower-case letters, digits and hyphens, at most %d", label, clipAt(*pick, 64), MaxShardName)})
			return
		}
		*dst = *pick
		return
	}
	if !isNew || *dst != "" {
		return
	}
	shards := ProjectShards(a.p, dir)
	*dst = FallbackShard(shards)
	a.warns = append(a.warns, ShardDefaultProblem(label, dir, *dst, shards, a.docLoc(line, "")))
}

// ShardDefaultProblem is the model.shard_default info for an element
// placed by the fallback.
func ShardDefaultProblem(label, dir, chosen string, shards []string, loc string) contract.Problem {
	list := "none yet"
	if len(shards) > 0 {
		list = strings.Join(shards, ", ")
	}
	return contract.Problem{Code: CodeShardDefault, Severity: contract.SeverityInfo, Location: loc,
		Message: fmt.Sprintf("%s goes to the shard %s (%s): no shard was named; the shards are: %s", label, chosen, ShardFile(dir, chosen), list)}
}

func (a *applier) ignoredShard(dir string) {
	what := "terms"
	if dir == RequirementsDir {
		what = "requirements"
	}
	for _, w := range a.warns {
		if w.Code == CodeShardIgnored && strings.Contains(w.Message, what) {
			return
		}
	}
	a.warns = append(a.warns, contract.Problem{Code: CodeShardIgnored, Severity: contract.SeverityWarning, Location: DocumentName,
		Message: fmt.Sprintf("the document's shard: keys for %s are ignored: the project keeps them in one file (layout: in %s)", what, ProjectFile)})
}

// checkExternalIDs refuses an external ID the document set that another
// requirement has, in the model the apply would write (so swaps work).
func (a *applier) checkExternalIDs() {
	for _, q := range a.extIDs {
		if q.ExternalID == "" || ExternalIDFault(q.ExternalID) != "" {
			continue
		}
		if other := ExternalIDOwner(a.p, q.ExternalID, q); other != nil {
			a.fail(CodeExists, 0, q.ID, "the external ID %s is already %s's; give %s another", q.ExternalID, other.ID, q.ID)
		}
	}
}

// CodeShardIgnored: an apply document's shard keys in the file layout.
const CodeShardIgnored = "apply.shard_ignored"
