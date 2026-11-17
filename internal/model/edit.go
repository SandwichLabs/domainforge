package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The edit helpers below are what the CRUD commands (context, object,
// field, term and req) use on a loaded project. Like the rename helpers they
// change p in memory only; core validates and writes it. Removal never
// rewrites the references it breaks: they stay, and validation reports them
// (model.unknown_type, model.unknown_context, ddd.entity_without_aggregate),
// so nothing a person wrote disappears silently. The one exception is a
// requirement's links, which belong to the requirement and go with it.

// RefreshURIs sets each context's and object's meta URI to what the next
// write gives it, so validation after an in-memory rename or move does not
// report it as a hand rename (meta.stale_name). Elements without an
// identity keep none.
func RefreshURIs(p *Project) { refreshURIs(p) }

// ContextNamed returns the context called name, or nil.
func ContextNamed(p *Project, name string) *Context {
	for _, c := range p.Contexts {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ObjectNamed returns c's object called name, or nil.
func ObjectNamed(c *Context, name string) *Object { return objectNamed(c, name) }

// FieldNamed returns o's field called name, or nil.
func FieldNamed(o *Object, name string) *Field {
	for _, f := range o.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// TermNamed returns the glossary term called name, or nil.
func TermNamed(p *Project, name string) *Term {
	for _, t := range p.Glossary {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// RequirementWithID returns the requirement with the given ID, or nil.
func RequirementWithID(p *Project, id string) *Requirement {
	for _, q := range p.Requirements {
		if q.ID == id {
			return q
		}
	}
	return nil
}

// ContextOf returns the context o belongs to, or nil.
func ContextOf(p *Project, o *Object) *Context { return contextOf(p, o) }

// NextRequirementID is the ID req add gives a new requirement: one more
// than the highest number in use, at least three digits (REQ-001).
func NextRequirementID(p *Project) string {
	n := 0
	for _, q := range p.Requirements {
		if digits, ok := strings.CutPrefix(q.ID, "REQ-"); ok {
			if v, err := strconv.Atoi(digits); err == nil && v > n {
				n = v
			}
		}
	}
	return fmt.Sprintf("REQ-%03d", n+1)
}

// MoveObject moves o into the context to, under name (which may be its
// current name). It keeps its identity, and every reference to it, and
// every reference it makes, is rewritten in the form its new place needs:
// bare within one context, Context.Name across contexts. An entity that
// moves away from its aggregate (or an aggregate away from its entities)
// is left for validation to report.
func MoveObject(p *Project, o *Object, to *Context, name string) error {
	from := contextOf(p, o)
	if from == nil {
		return notFound("object " + o.Name)
	}
	if !containsPtr(p.Contexts, to) {
		return notFound("context " + to.Name)
	}
	if err := checkRename(objLoc(from, o), "an object in "+to.Name, name); err != nil {
		return err
	}
	if IsReservedObjectName(name) {
		return renameRefused(CodeReservedName, objLoc(from, o), fmt.Sprintf("the object name %q is reserved: it would read as a field type", name))
	}
	for _, other := range to.Objects {
		if other != o && (other.Name == name || Kebab(other.Name) == Kebab(name)) {
			return renameRefused(CodeDuplicateName, objLoc(from, o), fmt.Sprintf("%s already has an object %s (file %s)", to.Name, other.Name, ObjectFile(to, other)))
		}
	}
	refs := snapshot(p)
	o.Name = name
	if from != to {
		from.Objects = slices.DeleteFunc(from.Objects, func(x *Object) bool { return x == o })
		to.Objects = append(to.Objects, o)
	}
	for _, c := range p.Contexts {
		for _, x := range c.Objects {
			renames := map[string]string{}
			for written, t := range refs.objs[x] {
				if t != o && x != o {
					continue
				}
				now := t.Name
				if tc := contextOf(p, t); tc != c {
					now = tc.Name + "." + t.Name
				}
				if now != written {
					renames[written] = now
				}
			}
			renameInObject(x, renames)
		}
	}
	return nil
}

// RemoveContext removes c and its objects.
func RemoveContext(p *Project, c *Context) error {
	if !containsPtr(p.Contexts, c) {
		return notFound("context " + c.Name)
	}
	p.Contexts = slices.DeleteFunc(p.Contexts, func(x *Context) bool { return x == c })
	gone := map[string]bool{c.ID: true}
	for _, o := range c.Objects {
		gone[o.ID] = true
	}
	forgetRefs(p, gone)
	return nil
}

// forgetRefs drops meta.refs entries that point to removed elements, so the
// names left behind resolve by name (and are reported as unknown) instead
// of as dangling fragments.
func forgetRefs(p *Project, gone map[string]bool) {
	delete(gone, "")
	drop := func(refs map[string]string) {
		for k, uri := range refs {
			if gone[Fragment(uri)] {
				delete(refs, k)
			}
		}
	}
	for _, c := range p.Contexts {
		drop(c.Refs)
		for _, o := range c.Objects {
			drop(o.Refs)
		}
	}
}

// RemoveObject removes o from its context.
func RemoveObject(p *Project, o *Object) error {
	c := contextOf(p, o)
	if c == nil {
		return notFound("object " + o.Name)
	}
	c.Objects = slices.DeleteFunc(c.Objects, func(x *Object) bool { return x == o })
	forgetRefs(p, map[string]bool{o.ID: true})
	return nil
}

// RemoveField removes f from o.
func RemoveField(o *Object, f *Field) error {
	if !containsPtr(o.Fields, f) {
		return notFound("field " + o.Name + "." + f.Name)
	}
	o.Fields = slices.DeleteFunc(o.Fields, func(x *Field) bool { return x == f })
	return nil
}

// MoveField moves f to just before (or after) other, both fields of o.
func MoveField(o *Object, f, other *Field, after bool) error {
	if !containsPtr(o.Fields, f) {
		return notFound("field " + o.Name + "." + f.Name)
	}
	if !containsPtr(o.Fields, other) {
		return notFound("field " + o.Name + "." + other.Name)
	}
	if f == other {
		return nil
	}
	o.Fields = slices.DeleteFunc(o.Fields, func(x *Field) bool { return x == f })
	i := slices.Index(o.Fields, other)
	if after {
		i++
	}
	o.Fields = slices.Insert(o.Fields, i, f)
	return nil
}

// RemoveTerm removes a glossary term. Nothing refers to terms.
func RemoveTerm(p *Project, t *Term) error {
	if !containsPtr(p.Glossary, t) {
		return notFound("term " + t.Name)
	}
	p.Glossary = slices.DeleteFunc(p.Glossary, func(x *Term) bool { return x == t })
	return nil
}

// RemoveRequirement removes a requirement and every object's link to it,
// and returns the objects it was unlinked from.
func RemoveRequirement(p *Project, q *Requirement) ([]*Object, error) {
	if !containsPtr(p.Requirements, q) {
		return nil, notFound("requirement " + q.ID)
	}
	p.Requirements = slices.DeleteFunc(p.Requirements, func(x *Requirement) bool { return x == q })
	var unlinked []*Object
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if slices.Contains(o.Requirements, q.ID) {
				o.Requirements = slices.DeleteFunc(o.Requirements, func(id string) bool { return id == q.ID })
				unlinked = append(unlinked, o)
			}
		}
	}
	return unlinked, nil
}

// RelationTo returns c's relation to the context named to, or nil.
func RelationTo(c *Context, to string) *Relation {
	for _, r := range c.Relations {
		if r.To == to {
			return r
		}
	}
	return nil
}

// RemoveRelation removes c's relation r.
func RemoveRelation(c *Context, r *Relation) error {
	if !containsPtr(c.Relations, r) {
		return notFound("relation " + c.Name + " -> " + r.To)
	}
	c.Relations = slices.DeleteFunc(c.Relations, func(x *Relation) bool { return x == r })
	return nil
}

// Reference is one place in the project that names an element.
type Reference struct {
	// From is the referring element, as a label: "field Ordering.Order.customer",
	// "object Ordering.OrderLine" (its aggregate), "relation Payments -> Ordering",
	// "object Payments.Payment" (a requirement link).
	From string `json:"from" jsonschema:"the referring element, e.g. field Ordering.Order.customer"`
	// To is the element referred to: "object Ordering.Customer".
	To string `json:"to" jsonschema:"the element referred to, e.g. object Ordering.Customer"`
	// What it says: the field type, aggregate name, relation target or ID.
	Text string `json:"text" jsonschema:"what it writes: a field type, aggregate: name, relation target or requirement ID"`
	URI  string `json:"uri,omitempty" jsonschema:"the referring element's meta URI"`
}

// ReferencesTo lists every reference to o from other objects (field types
// and aggregate:), resolved as validation resolves them.
func ReferencesTo(p *Project, o *Object) []Reference {
	return referencesWhere(p, func(t *Object) bool { return t == o }, func(x *Object) bool { return x == o })
}

// ReferencesFrom lists what o itself refers to: its aggregate and the
// objects its fields hold or embed, as resolved.
func ReferencesFrom(p *Project, o *Object) []Reference {
	c := contextOf(p, o)
	return referencesWhere(p, func(*Object) bool { return true }, func(x *Object) bool { return x != o || c == nil })
}

// ReferencesToContext lists every reference into c from outside it:
// relations of other contexts to it, and other contexts' objects that
// name its objects.
func ReferencesToContext(p *Project, c *Context) []Reference {
	r := Resolve(p)
	out := []Reference{}
	for _, other := range p.Contexts {
		if other == c {
			continue
		}
		for _, rel := range other.Relations {
			if r.Context(other, rel.To) == c {
				out = append(out, Reference{From: "relation " + other.Name + " -> " + rel.To, To: "context " + c.Name, Text: rel.To, URI: ContextURI(p, other)})
			}
		}
	}
	inC := func(t *Object) bool { return r.ContextOf(t) == c }
	return append(out, referencesWhere(p, inC, inC)...)
}

// referencesWhere lists references whose target matches, skipping
// referring objects that skip says to.
func referencesWhere(p *Project, target, skip func(*Object) bool) []Reference {
	r := Resolve(p)
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if skip(o) {
				continue
			}
			if o.Aggregate != "" {
				if t := r.Object(o, o.Aggregate); t != nil && target(t) {
					out = append(out, Reference{From: "object " + c.Name + "." + o.Name, To: objectLabel(r, t),
						Text: "aggregate: " + o.Aggregate, URI: ObjectURI(p, c, o)})
				}
			}
			for _, f := range o.Fields {
				ft, err := ParseType(f.Type)
				if err != nil || ft.Primitive != "" {
					continue
				}
				if t := r.Object(o, ft.Target()); t != nil && target(t) {
					out = append(out, Reference{From: "field " + c.Name + "." + o.Name + "." + f.Name, To: objectLabel(r, t),
						Text: f.Type, URI: FieldURI(p, c, o, f)})
				}
			}
		}
	}
	return out
}

func objectLabel(r *Resolution, t *Object) string {
	if c := r.ContextOf(t); c != nil {
		return "object " + c.Name + "." + t.Name
	}
	return "object " + t.Name
}

// RequirementLinks lists the objects that link requirement id.
func RequirementLinks(p *Project, id string) []Reference {
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if slices.Contains(o.Requirements, id) {
				out = append(out, Reference{From: "object " + c.Name + "." + o.Name, To: "requirement " + id, Text: id, URI: ObjectURI(p, c, o)})
			}
		}
	}
	return out
}

// FindByFragment returns the element whose identity is frag: one of a
// context, an object (with its context), a field (with both) or a term.
// All are nil when no element has it.
func FindByFragment(p *Project, frag string) (c *Context, o *Object, f *Field, t *Term) {
	if frag == "" {
		return nil, nil, nil, nil
	}
	for _, term := range p.Glossary {
		if term.ID == frag {
			return nil, nil, nil, term
		}
	}
	for _, cc := range p.Contexts {
		if cc.ID == frag {
			return cc, nil, nil, nil
		}
		for _, oo := range cc.Objects {
			if oo.ID == frag {
				return cc, oo, nil, nil
			}
			for _, ff := range oo.Fields {
				if ff.ID == frag {
					return cc, oo, ff, nil
				}
			}
		}
	}
	return nil, nil, nil, nil
}

// FieldLocation is where validation locates a problem about field f of o:
// its file and line, then the element (Order.total).
func FieldLocation(c *Context, o *Object, f *Field) string { return fieldLoc(c, o, f) }
