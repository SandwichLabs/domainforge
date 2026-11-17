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
	ctxRefs   map[*Context]map[string]refResult[*Context]
	probs     []contract.Problem
}

type element struct {
	ctx   *Context
	obj   *Object
	field *Field
	term  *Term
}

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
		ctxRefs:   map[*Context]map[string]refResult[*Context]{},
	}
	r.index()
	r.checkElementURIs()
	for _, c := range p.Contexts {
		r.resolveRelations(c)
		for _, o := range c.Objects {
			r.resolveObjectRefs(c, o)
		}
	}
	return r
}

// Problems returns the meta.* problems resolution found.
func (r *Resolution) Problems() []contract.Problem { return r.probs }

// Object returns what name, as written in from, refers to, or nil.
func (r *Resolution) Object(from *Object, name string) *Object {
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
func (r *Resolution) ContextOf(o *Object) *Context { return r.ctxOf[o] }

// Requirement returns the requirement with the given ID, or nil.
func (r *Resolution) Requirement(id string) *Requirement { return r.reqs[id] }

// QualifiedName is how an object of context from writes t: its bare name in
// the same context, Context.Name across contexts.
func (r *Resolution) QualifiedName(from *Context, t *Object) string {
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
		case lost[c.id]:
			r.warn(CodeDuplicateID, c.pos, c.elem,
				fmt.Sprintf("%s has the identity %s, which another element already has (a copied file?); it gets a new one on the next write", c.what, *c.id), fmtHint)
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
	}
}

func (r *Resolution) lookupObject(from *Context, name string) *Object {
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
}

// objectNames lists the object names o writes, in meta.refs order: its
// aggregate, then field type targets in field order.
func objectNames(o *Object) []namedRef {
	var out []namedRef
	seen := map[string]bool{}
	add := func(n string, pos Pos, elem string) {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, namedRef{n, pos, elem})
		}
	}
	add(o.Aggregate, o.Pos, o.Name)
	for _, f := range o.Fields {
		if t, err := ParseType(f.Type); err == nil && t.Primitive == "" {
			add(t.Target(), f.Pos, o.Name+"."+f.Name)
		}
	}
	return out
}

func (r *Resolution) resolveObjectRefs(c *Context, o *Object) {
	res := map[string]refResult[*Object]{}
	r.objRefs[o] = res
	for _, n := range objectNames(o) {
		byName := r.lookupObject(c, n.name)
		uri, has := o.Refs[n.name]
		if !has {
			res[n.name] = refResult[*Object]{target: byName}
			continue
		}
		if e, ok := r.byID[Fragment(uri)]; ok && Fragment(uri) != "" && e.obj != nil && e.field == nil {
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
		if e, ok := r.byID[Fragment(uri)]; ok && Fragment(uri) != "" && e.ctx != nil && e.obj == nil {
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
	}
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
			t.Context, t.Name, _ = cutQualified(to)
			f.Type = t.String()
			n++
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
