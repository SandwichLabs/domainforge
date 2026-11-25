package model

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised by resolution.
const (
	CodeStaleName   = "meta.stale_name"
	CodeDangling    = "meta.dangling"
	CodeDuplicateID = "meta.duplicate_id"
	CodeInvalidID   = "meta.invalid_id"
)

const fmtHint = "domainforge fmt"

// Resolution is what every name in a project refers to. Names resolve
// through meta.refs first, by the URI fragment, so a reference still finds an
// element renamed by hand; a name with no meta entry, or whose fragment no
// longer exists, resolves by name.
//
// Unqualified object names resolve in the referring object's own context;
// other contexts' objects are written Context.Name.
type Resolution struct {
	p         *Project
	byID      map[string]element
	ctxByName map[string]*Context
	objByName map[*Context]map[string]*Object
	ctxOf     map[*Object]*Context
	reqs      map[string]*Requirement
	objRefs   map[*Object]map[string]refResult[*Object]
	flowRefs  map[*Flow]map[string]refResult[*Object]
	flowCtx   map[*Flow]*Context
	ctxRefs   map[*Context]map[string]refResult[*Context]
	probs     []contract.Problem
	// imports are p's imports by name; owner says which loaded import an
	// imported object or context belongs to (nil: p's own).
	imports  map[string]*Import
	owner    map[*Object]*Import
	ownerCtx map[*Context]*Import
	ires     map[*Import]*Resolution // each loaded import's own resolution
}

type element struct {
	ctx   *Context
	obj   *Object
	field *Field
	term  *Term
	// sub is set for the elements inside an object or context file that
	// are not fields: a *Machine, *State, *Transition, *Rule, *Flow or
	// *Step.
	sub any
}

// isObject and isContext say what an element found by fragment is.
func (e element) isObject() bool  { return e.obj != nil && e.field == nil && e.sub == nil }
func (e element) isContext() bool { return e.ctx != nil && e.obj == nil && e.sub == nil }

type refResult[T any] struct {
	target T
	stale  bool // resolved by fragment to an element whose name has changed
}

// Resolve resolves every reference in p. It does not change p.
func Resolve(p *Project) *Resolution {
	r := &Resolution{
		p:         p,
		byID:      map[string]element{},
		ctxByName: map[string]*Context{},
		objByName: map[*Context]map[string]*Object{},
		ctxOf:     map[*Object]*Context{},
		reqs:      map[string]*Requirement{},
		objRefs:   map[*Object]map[string]refResult[*Object]{},
		flowRefs:  map[*Flow]map[string]refResult[*Object]{},
		flowCtx:   map[*Flow]*Context{},
		ctxRefs:   map[*Context]map[string]refResult[*Context]{},
		imports:   map[string]*Import{},
		owner:     map[*Object]*Import{},
		ownerCtx:  map[*Context]*Import{},
		ires:      map[*Import]*Resolution{},
	}
	for _, i := range p.Imports {
		if _, dup := r.imports[i.Name]; dup {
			continue
		}
		r.imports[i.Name] = i
		if !i.Loaded() {
			continue
		}
		r.ires[i] = i.resolution()
		for _, c := range i.Project.Contexts {
			r.ownerCtx[c] = i
			for _, o := range c.Objects {
				r.owner[o] = i
			}
		}
	}
	r.index()
	r.checkElementURIs()
	for _, c := range p.Contexts {
		r.resolveRelations(c)
		for _, o := range c.Objects {
			r.objRefs[o] = r.resolveRefs(c, o.Refs, objectNames(o))
		}
		for _, f := range c.Flows {
			r.flowCtx[f] = c
			r.flowRefs[f] = r.resolveRefs(c, f.Refs, flowNames(f))
		}
	}
	return r
}

// ImportOf returns the import an object belongs to, or nil for one of the
// project's own.
func (r *Resolution) ImportOf(o *Object) *Import { return r.owner[o] }

// ImportOfContext returns the import a context belongs to, or nil.
func (r *Resolution) ImportOfContext(c *Context) *Import { return r.ownerCtx[c] }

// Import returns the project's import called name exactly, or nil.
func (r *Resolution) Import(name string) *Import { return r.imports[name] }

// ObjectURIOf is an object's meta URI in its own project (an imported
// object's carries its project's namespace).
func (r *Resolution) ObjectURIOf(o *Object) string {
	if i := r.owner[o]; i != nil {
		return ObjectURI(i.Project, r.ires[i].ContextOf(o), o)
	}
	return ObjectURI(r.p, r.ctxOf[o], o)
}

// ExprName is an object's name as an expression type: Context.Object, or
// Import:Context.Object for an imported one.
func (r *Resolution) ExprName(o *Object) string {
	c := r.ContextOf(o)
	if c == nil {
		return o.Name
	}
	if i := r.owner[o]; i != nil {
		return i.Name + ":" + c.Name + "." + o.Name
	}
	return c.Name + "." + o.Name
}

// unloadedImport reports a qualified name whose import is declared but not
// loaded: its meta.refs entry is kept as it is.
func (r *Resolution) unloadedImport(name string) bool {
	imp, _, ok := SplitImport(name)
	if !ok {
		return false
	}
	i := r.imports[imp]
	return i != nil && !i.Loaded()
}

// importedObject is what Import:Context.Object names in a loaded import.
func (r *Resolution) importedObject(name string) *Object {
	imp, rest, ok := SplitImport(name)
	if !ok {
		return nil
	}
	i := r.imports[imp]
	if !i.Loaded() {
		return nil
	}
	if _, _, qualified := cutQualified(rest); !qualified {
		return nil
	}
	return r.ires[i].lookupObject(nil, rest)
}

// FlowObject returns the object name, as written in flow f, refers to, or
// nil.
func (r *Resolution) FlowObject(f *Flow, name string) *Object {
	if res, ok := r.flowRefs[f][name]; ok {
		return res.target
	}
	return r.lookupObject(r.flowCtx[f], name)
}

// ContextOfFlow returns the context a flow belongs to.
func (r *Resolution) ContextOfFlow(f *Flow) *Context { return r.flowCtx[f] }

// ContextNamed returns the context called name, or nil.
func (r *Resolution) ContextNamed(name string) *Context { return r.ctxByName[name] }

// Problems returns the meta.* problems resolution found.
func (r *Resolution) Problems() []contract.Problem { return r.probs }

// Object returns what name, as written in from, refers to, or nil.
func (r *Resolution) Object(from *Object, name string) *Object {
	if i := r.owner[from]; i != nil {
		// An imported object's names resolve in its own project (whose own
		// imports are never loaded: no transitive imports).
		return r.ires[i].Object(from, name)
	}
	if res, ok := r.objRefs[from][name]; ok {
		return res.target
	}
	return r.lookupObject(r.ctxOf[from], name)
}

// Context returns the context a relation of from names, or nil.
func (r *Resolution) Context(from *Context, name string) *Context {
	if res, ok := r.ctxRefs[from][name]; ok {
		return res.target
	}
	return r.ctxByName[name]
}

// ContextOf returns the context an object belongs to.
func (r *Resolution) ContextOf(o *Object) *Context {
	if i := r.owner[o]; i != nil {
		return r.ires[i].ContextOf(o)
	}
	return r.ctxOf[o]
}

// Requirement returns the requirement with the given ID (Import:REQ-nnn
// for an imported one), or nil.
func (r *Resolution) Requirement(id string) *Requirement {
	if imp, rest, ok := SplitImport(id); ok {
		if i := r.imports[imp]; i.Loaded() {
			return r.ires[i].reqs[rest]
		}
		return nil
	}
	return r.reqs[id]
}

// RequirementOf returns the requirement id names as written in from's
// project (an imported object's links are its own project's).
func (r *Resolution) RequirementOf(from *Object, id string) *Requirement {
	if i := r.owner[from]; i != nil {
		return r.ires[i].Requirement(id)
	}
	return r.Requirement(id)
}

// RequirementURIOf is the meta URI of a requirement id names (an imported
// one carries its project's namespace), or "".
func (r *Resolution) RequirementURIOf(id string) string {
	q := r.Requirement(id)
	if q == nil {
		return ""
	}
	if imp, _, ok := SplitImport(id); ok {
		return RequirementURI(r.imports[imp].Project, q)
	}
	return RequirementURI(r.p, q)
}

// QualifiedName is how an object of context from writes t: its bare name in
// the same context, Context.Name across contexts, Import:Context.Name for
// an object of an import (from this project).
func (r *Resolution) QualifiedName(from *Context, t *Object) string {
	if i := r.owner[t]; i != nil {
		if r.ownerCtx[from] == i {
			return r.ires[i].QualifiedName(from, t)
		}
		return i.Name + ":" + r.ires[i].ContextOf(t).Name + "." + t.Name
	}
	if c := r.ctxOf[t]; c != nil && c != from {
		return c.Name + "." + t.Name
	}
	return t.Name
}

// index records every identity and name. A fragment two elements carry (a
// copied file) is a warning; see losers for which keeps it.
func (r *Resolution) index() {
	cs := claims(r.p)
	lost := losers(cs)
	for _, c := range cs {
		switch {
		case *c.id == "" && Fragment(c.uri) != "":
			r.warn(CodeInvalidID, c.pos, c.elem,
				fmt.Sprintf("%s has the identity %q, which is not a ULID; it gets a new one on the next write", c.what, Fragment(c.uri)), fmtHint)
		case *c.id == "":
		case lostID(lost, c.id):
			k := lost[c.id]
			r.warn(CodeDuplicateID, c.pos, c.elem,
				fmt.Sprintf("%s (%s) has the identity %s, which %s (%s) keeps (a copied file?); it gets a new one on the next write",
					c.what, c.pos.File, *c.id, k.what, k.pos.File), duplicateHint(c, k))
		default:
			r.byID[*c.id] = c.ref
		}
	}
	for _, c := range r.p.Contexts {
		if _, ok := r.ctxByName[c.Name]; !ok {
			r.ctxByName[c.Name] = c
		}
		byName := map[string]*Object{}
		r.objByName[c] = byName
		for _, o := range c.Objects {
			r.ctxOf[o] = c
			if _, ok := byName[o.Name]; !ok {
				byName[o.Name] = o
			}
		}
	}
	for _, q := range r.p.Requirements {
		if _, ok := r.reqs[q.ID]; !ok {
			r.reqs[q.ID] = q
		}
	}
}

// duplicateHint is the hint on a meta.duplicate_id warning: fmt, which
// keeps the identity with k. Which of the two is the copy is a guess from
// the files (see losers), so when they are in different files the hint
// also says how to choose the other.
func duplicateHint(c, k claim) string {
	if k.pos.File == "" || c.pos.File == "" || k.pos.File == c.pos.File {
		return fmtHint
	}
	return fmt.Sprintf("%s; if %s is the original, first remove the meta: block from %s, the copy", fmtHint, c.what, k.pos.File)
}

// checkElementURIs warns when a context or object URI path no longer matches
// its name: the element was renamed or moved by hand. Field and term URIs
// are keyed by name in meta, so they cannot drift on their own.
func (r *Resolution) checkElementURIs() {
	for _, c := range r.p.Contexts {
		if c.URI != "" && uriPath(c.URI) != Kebab(c.Name) {
			r.warn(CodeStaleName, c.Pos, c.Name,
				fmt.Sprintf("context %s: its meta URI still says %q (renamed by hand?); the next write updates it", c.Name, uriPath(c.URI)), fmtHint)
		}
		for _, o := range c.Objects {
			if want := Kebab(c.Name) + "/" + o.Name; o.URI != "" && uriPath(o.URI) != want {
				r.warn(CodeStaleName, o.Pos, o.Name,
					fmt.Sprintf("object %s: its meta URI still says %q (renamed or moved by hand?); the next write updates it", o.Name, uriPath(o.URI)), fmtHint)
			}
		}
		for _, f := range c.Flows {
			if want := Kebab(c.Name) + "/flow:" + f.Name; f.URI != "" && uriPath(f.URI) != want {
				r.warn(CodeStaleName, f.Pos, f.Name,
					fmt.Sprintf("flow %s: its meta URI still says %q (renamed or moved by hand?); the next write updates it", f.Name, uriPath(f.URI)), fmtHint)
			}
		}
	}
}

func (r *Resolution) lookupObject(from *Context, name string) *Object {
	if _, _, ok := SplitImport(name); ok {
		return r.importedObject(name)
	}
	ctxName, objName, qualified := cutQualified(name)
	c := from
	if qualified {
		c = r.ctxByName[ctxName]
	}
	if c == nil {
		return nil
	}
	return r.objByName[c][objName]
}

func cutQualified(name string) (ctx, obj string, qualified bool) {
	ctx, obj, qualified = strings.Cut(name, ".")
	if !qualified {
		return "", name, false
	}
	return ctx, obj, true
}

// namedRef is a name an object writes, with where it first appears.
type namedRef struct {
	name string
	pos  Pos
	elem string
	// field marks a field type's target: the only place an imported
	// object resolves (aggregates, events and flows' objects never do).
	field bool
}

// namer collects names in first-appearance order.
type namer struct {
	out  []namedRef
	seen map[string]bool
}

func (nm *namer) add(n string, pos Pos, elem string) { nm.addAs(n, pos, elem, false) }

func (nm *namer) addAs(n string, pos Pos, elem string, field bool) {
	if nm.seen == nil {
		nm.seen = map[string]bool{}
	}
	if n != "" && !nm.seen[n] {
		nm.seen[n] = true
		nm.out = append(nm.out, namedRef{name: n, pos: pos, elem: elem, field: field})
	}
}

// objectNames lists the object names o writes, in meta.refs order: its
// aggregate, then field type targets in field order, then the events of
// its machines' transitions.
func objectNames(o *Object) []namedRef {
	nm := &namer{}
	nm.add(o.Aggregate, o.Pos, o.Name)
	for _, f := range o.Fields {
		if t, err := ParseType(f.Type); err == nil && t.Primitive == "" {
			nm.addAs(t.Target(), f.Pos, o.Name+"."+f.Name, true)
		}
	}
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			nm.add(t.Event, t.Pos, o.Name+"#"+m.Name+"/"+t.Key())
		}
	}
	return nm.out
}

// flowNames lists the object names a flow writes, in meta.refs order: each
// step's aggregate and event, then the events of its failures; then each
// instance's aggregate and each interruption's event (after the steps', so
// a flow without them keeps its meta.refs).
func flowNames(f *Flow) []namedRef {
	nm := &namer{}
	for _, s := range f.Steps {
		elem := f.Name + "/" + s.Command
		nm.add(s.Aggregate, s.Pos, elem)
		nm.add(s.Event, s.Pos, elem)
		for _, fl := range s.Failures {
			nm.add(fl.Event, s.Pos, elem)
		}
	}
	for _, in := range f.Instances {
		nm.add(in.Aggregate, f.Pos, f.Name)
	}
	for _, it := range f.Interruptions {
		nm.add(it.Event, f.Pos, f.Name)
	}
	return nm.out
}

// resolveRefs resolves the object names an element of context c writes,
// through its meta.refs.
func (r *Resolution) resolveRefs(c *Context, refs map[string]string, names []namedRef) map[string]refResult[*Object] {
	res := map[string]refResult[*Object]{}
	for _, n := range names {
		if _, _, imported := SplitImport(n.name); imported && !n.field {
			res[n.name] = refResult[*Object]{} // import.not_importable: never resolved
			continue
		}
		byName := r.lookupObject(c, n.name)
		uri, has := refs[n.name]
		if !has {
			res[n.name] = refResult[*Object]{target: byName}
			continue
		}
		if imp, _, ok := SplitImport(n.name); ok {
			r.resolveImportedRef(c, n, imp, uri, byName, res)
			continue
		}
		if e, ok := r.byID[Fragment(uri)]; ok && Fragment(uri) != "" && e.isObject() {
			// An unqualified name is local to the context. When its fragment
			// points into another context (a copied context) and the name
			// exists here, the local element wins; the write corrects refs.
			if _, _, qualified := cutQualified(n.name); !qualified && byName != nil && e.ctx != c {
				res[n.name] = refResult[*Object]{target: byName}
				continue
			}
			stale := e.obj != byName
			if stale {
				r.warn(CodeStaleName, n.pos, n.elem,
					fmt.Sprintf("%s refers to %s, which is now named %s (renamed by hand?)", n.elem, n.name, r.QualifiedName(c, e.obj)), fmtHint)
			}
			res[n.name] = refResult[*Object]{target: e.obj, stale: stale}
			continue
		}
		r.warn(CodeDangling, n.pos, n.elem,
			fmt.Sprintf("%s: the element %s last resolved to (%s) no longer exists; resolving %s by name", n.elem, n.name, uri, n.name), fmtHint)
		res[n.name] = refResult[*Object]{target: byName}
	}
	return res
}

// resolveImportedRef resolves an imported name through its meta.refs entry:
// by fragment in that import only (whose namespace the URI must carry), so
// a rename there resolves here and warns meta.stale_name. An entry whose
// import is not loaded resolves to nothing and is kept by the next write.
func (r *Resolution) resolveImportedRef(c *Context, n namedRef, imp, uri string, byName *Object, res map[string]refResult[*Object]) {
	i := r.imports[imp]
	if !i.Loaded() {
		res[n.name] = refResult[*Object]{target: nil}
		return
	}
	ir := r.ires[i]
	if e, ok := ir.byID[Fragment(uri)]; ok && Fragment(uri) != "" && e.isObject() && uriAuthority(uri) == i.Namespace {
		stale := e.obj != byName
		if stale {
			r.warn(CodeStaleName, n.pos, n.elem,
				fmt.Sprintf("%s refers to %s, which is now named %s (renamed in the import?)", n.elem, n.name, r.QualifiedName(c, e.obj)), fmtHint)
		}
		res[n.name] = refResult[*Object]{target: e.obj, stale: stale}
		return
	}
	r.warn(CodeDangling, n.pos, n.elem,
		fmt.Sprintf("%s: the element %s last resolved to (%s) is not in the import %s; resolving %s by name", n.elem, n.name, uri, imp, n.name), fmtHint)
	res[n.name] = refResult[*Object]{target: byName}
}

func (r *Resolution) resolveRelations(c *Context) {
	res := map[string]refResult[*Context]{}
	r.ctxRefs[c] = res
	for _, rel := range c.Relations {
		name := rel.To
		if _, done := res[name]; done || name == "" {
			continue
		}
		byName := r.ctxByName[name]
		uri, has := c.Refs[name]
		if !has {
			res[name] = refResult[*Context]{target: byName}
			continue
		}
		if e, ok := r.byID[Fragment(uri)]; ok && Fragment(uri) != "" && e.isContext() {
			stale := e.ctx != byName
			if stale {
				r.warn(CodeStaleName, rel.Pos, c.Name,
					fmt.Sprintf("context %s relates to %s, which is now named %s (renamed by hand?)", c.Name, name, e.ctx.Name), fmtHint)
			}
			res[name] = refResult[*Context]{target: e.ctx, stale: stale}
			continue
		}
		r.warn(CodeDangling, rel.Pos, c.Name,
			fmt.Sprintf("context %s: the context %s last resolved to (%s) no longer exists; resolving %s by name", c.Name, name, uri, name), fmtHint)
		res[name] = refResult[*Context]{target: byName}
	}
}

func (r *Resolution) warn(code string, pos Pos, elem, msg, hint string) {
	r.probs = append(r.probs, contract.Problem{
		Code: code, Severity: contract.SeverityWarning, Message: msg,
		Location: location(pos, elem), Hint: hint,
	})
}

// RewriteStaleNames rewrites every reference that resolved by fragment to a
// renamed element so it names the element as it is now called (ref Customer
// becomes ref Client). It is what fmt and apply do after a hand rename, and
// it returns the number of names rewritten. Save does not do this itself.
//
// Each file's renames are worked out first and applied in one pass, so
// swapped names (A and B renamed to each other) come out right.
func RewriteStaleNames(p *Project) int {
	r := Resolve(p)
	n := 0
	for _, c := range p.Contexts {
		ctxRenames := map[string]string{}
		for name, res := range r.ctxRefs[c] {
			if res.stale {
				ctxRenames[name] = res.target.Name
			}
		}
		for _, rel := range c.Relations {
			if to, ok := ctxRenames[rel.To]; ok {
				rel.To = to
				n++
			}
		}
		c.Refs = renameKeys(c.Refs, ctxRenames)
		for _, o := range c.Objects {
			objRenames := map[string]string{}
			for name, res := range r.objRefs[o] {
				if res.stale {
					objRenames[name] = r.QualifiedName(c, res.target)
				}
			}
			n += renameInObject(o, objRenames)
		}
		for _, f := range c.Flows {
			renames := map[string]string{}
			for name, res := range r.flowRefs[f] {
				if res.stale {
					renames[name] = r.QualifiedName(c, res.target)
				}
			}
			n += renameInFlow(f, renames)
		}
	}
	return n
}

func renameInFlow(f *Flow, renames map[string]string) int {
	if len(renames) == 0 {
		return 0
	}
	n := 0
	swap := func(s *string) {
		if to, ok := renames[*s]; ok && *s != "" {
			*s = to
			n++
		}
	}
	for _, s := range f.Steps {
		swap(&s.Aggregate)
		swap(&s.Event)
		for _, fl := range s.Failures {
			swap(&fl.Event)
		}
	}
	for _, in := range f.Instances {
		swap(&in.Aggregate)
	}
	for _, it := range f.Interruptions {
		swap(&it.Event)
	}
	f.Refs = renameKeys(f.Refs, renames)
	return n
}

func renameInObject(o *Object, renames map[string]string) int {
	if len(renames) == 0 {
		return 0
	}
	n := 0
	if to, ok := renames[o.Aggregate]; ok {
		o.Aggregate = to
		n++
	}
	for _, f := range o.Fields {
		t, err := ParseType(f.Type)
		if err != nil || t.Primitive != "" {
			continue
		}
		if to, ok := renames[t.Target()]; ok {
			t.setTarget(to)
			f.Type = t.String()
			n++
		}
	}
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			if to, ok := renames[t.Event]; ok && t.Event != "" {
				t.Event = to
				n++
			}
		}
	}
	o.Refs = renameKeys(o.Refs, renames)
	return n
}

// renameKeys returns refs with renamed keys; a renamed entry wins over an
// untouched one of the same name.
func renameKeys(refs, renames map[string]string) map[string]string {
	if len(renames) == 0 || len(refs) == 0 {
		return refs
	}
	out := make(map[string]string, len(refs))
	for k, v := range refs {
		if _, renamed := renames[k]; !renamed {
			out[k] = v
		}
	}
	for k, v := range refs {
		if to, renamed := renames[k]; renamed {
			out[to] = v
		}
	}
	return out
}
