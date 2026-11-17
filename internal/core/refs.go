package core

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// References name model elements on the command line and over MCP:
//
//	Ordering                    a context
//	Ordering.Order, Order       an object; the bare name when only one context has it
//	Ordering.Order.total,       a field
//	Order.total
//	Order                       a glossary term (by its full name; it may hold spaces or dots)
//	REQ-001                     a requirement
//	Ordering -> Payments        a relation (rm only)
//	df://…#01JD…                any element, by its meta URI's fragment (what problems carry in uri)
//
// A reference that names nothing is model.not_found (exit 3); one that
// names more than one element is model.ambiguous (exit 2), listing them.

// Element kinds a reference can be narrowed to.
const (
	KindContext     = "context"
	KindObject      = "object"
	KindField       = "field"
	KindTerm        = "term"
	KindRequirement = "requirement"
	KindRelation    = "relation"
)

// ElementKinds lists the kinds, in the order candidates are listed.
func ElementKinds() []string {
	return []string{KindContext, KindObject, KindField, KindTerm, KindRequirement, KindRelation}
}

// element is a resolved reference.
type element struct {
	kind string
	ctx  *model.Context
	obj  *model.Object
	fld  *model.Field
	term *model.Term
	req  *model.Requirement
	rel  *model.Relation
}

func (e element) label() string {
	switch e.kind {
	case KindContext:
		return ctxLabel(e.ctx)
	case KindObject:
		return objLabel(e.ctx, e.obj)
	case KindField:
		return fieldLabel(e.ctx, e.obj, e.fld)
	case KindTerm:
		return termLabel(e.term)
	case KindRequirement:
		return reqLabel(e.req)
	default:
		return relLabel(e.ctx, e.rel.To)
	}
}

// uri is the element's meta URI (none for a relation).
func (e element) uri(p *model.Project) string {
	switch e.kind {
	case KindContext:
		return model.ContextURI(p, e.ctx)
	case KindObject:
		return model.ObjectURI(p, e.ctx, e.obj)
	case KindField:
		return model.FieldURI(p, e.ctx, e.obj, e.fld)
	case KindTerm:
		return model.TermURI(p, e.term)
	case KindRequirement:
		return model.RequirementURI(p, e.req)
	}
	return ""
}

// resolve finds what ref names, narrowed to kind when it is not empty.
func resolve(p *model.Project, ref, kind string) (element, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return element{}, usage(CodeBadReference, "a reference is required: Context, Context.Object, Context.Object.field, a term, REQ-nnn or a meta URI", "")
	}
	if kind != "" && !slices.Contains(ElementKinds(), kind) {
		return element{}, usage(CodeBadValue, fmt.Sprintf("kind %q is not one of %s", kind, strings.Join(ElementKinds(), ", ")), "")
	}
	var found []element
	if strings.HasPrefix(ref, model.URIScheme) {
		found = byURI(p, ref)
	} else {
		found = byName(p, ref, kind)
	}
	if kind != "" {
		found = slices.DeleteFunc(found, func(e element) bool { return e.kind != kind })
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		what := ref
		if kind != "" {
			what = kind + " " + ref
		}
		return element{}, notFound(what, listHint(kind))
	}
	labels := make([]string, len(found))
	for i, e := range found {
		labels[i] = e.label()
	}
	hint := ""
	if kind == "" && found[0].kind != found[1].kind {
		hint = "add --kind " + found[0].kind
	} else if found[0].ctx != nil {
		hint = "qualify it: " + strings.TrimPrefix(labels[0], found[0].kind+" ")
	}
	return element{}, contract.Fail(contract.ExitUsage, CodeAmbiguous,
		fmt.Sprintf("%q names more than one element: %s", ref, strings.Join(labels, ", ")), hint)
}

func listHint(kind string) string {
	switch kind {
	case KindContext:
		return "domainforge context list"
	case KindObject, KindField:
		return "domainforge object list"
	case KindTerm:
		return "domainforge term list"
	case KindRequirement:
		return "domainforge req list"
	}
	return "domainforge export"
}

// byURI finds the element a meta URI names: by its fragment, provided the
// URI is of this project (its namespace) and has the shape of the element's
// kind (df://ns/ctx, /ctx/Object, /ctx/Object/field, /glossary/Term,
// /requirements/REQ-nnn).
func byURI(p *model.Project, uri string) []element {
	rest, ok := strings.CutPrefix(uri, model.URIScheme+p.Namespace)
	if !ok || (rest != "" && rest[0] != '/' && rest[0] != '#') {
		return nil
	}
	path, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "#")
	segments := 0
	if path != "" {
		segments = strings.Count(path, "/") + 1
	}
	inGlossary := strings.HasPrefix(path, model.ReservedGlossary+"/")
	shapeOK := func(e element) bool {
		switch e.kind {
		case KindTerm:
			return inGlossary
		case KindContext:
			return segments == 1 && !inGlossary
		case KindObject:
			return segments == 2 && !inGlossary
		case KindField:
			return segments == 3
		}
		return true
	}
	return slices.DeleteFunc(byFragment(p, uri), func(e element) bool { return !shapeOK(e) })
}

func byFragment(p *model.Project, uri string) []element {
	frag := model.Fragment(uri)
	if frag == "" {
		// Requirements have no fragment: their URI ends in the ID.
		id := uri[strings.LastIndexByte(uri, '/')+1:]
		if q := model.RequirementWithID(p, id); q != nil && strings.Contains(uri, "/"+model.ReservedRequirements+"/") {
			return []element{{kind: KindRequirement, req: q}}
		}
		return nil
	}
	c, o, f, t := model.FindByFragment(p, frag)
	switch {
	case t != nil:
		return []element{{kind: KindTerm, term: t}}
	case f != nil:
		return []element{{kind: KindField, ctx: c, obj: o, fld: f}}
	case o != nil:
		return []element{{kind: KindObject, ctx: c, obj: o}}
	case c != nil:
		return []element{{kind: KindContext, ctx: c}}
	}
	return nil
}

// byName lists every element ref could name. "From -> To" is read as a
// relation only when kind allows one; a term may hold "->" too.
func byName(p *model.Project, ref, kind string) []element {
	var out []element
	if from, to, ok := strings.Cut(ref, "->"); ok && (kind == "" || kind == KindRelation) {
		if c := model.ContextNamed(p, strings.TrimSpace(from)); c != nil {
			if r := model.RelationTo(c, strings.TrimSpace(to)); r != nil {
				out = append(out, element{kind: KindRelation, ctx: c, rel: r})
			}
		}
	}
	if q := model.RequirementWithID(p, strings.ToUpper(ref)); q != nil {
		out = append(out, element{kind: KindRequirement, req: q})
	}
	if c := model.ContextNamed(p, ref); c != nil {
		out = append(out, element{kind: KindContext, ctx: c})
	}
	out = append(out, objectsNamed(p, ref)...)
	out = append(out, fieldsNamed(p, ref)...)
	if t := model.TermNamed(p, ref); t != nil {
		out = append(out, element{kind: KindTerm, term: t})
	}
	return out
}

// objectsNamed: Context.Object, or Object in any context.
func objectsNamed(p *model.Project, ref string) []element {
	parts := strings.Split(ref, ".")
	var out []element
	switch len(parts) {
	case 1:
		for _, c := range p.Contexts {
			if o := model.ObjectNamed(c, parts[0]); o != nil {
				out = append(out, element{kind: KindObject, ctx: c, obj: o})
			}
		}
	case 2:
		if c := model.ContextNamed(p, parts[0]); c != nil {
			if o := model.ObjectNamed(c, parts[1]); o != nil {
				out = append(out, element{kind: KindObject, ctx: c, obj: o})
			}
		}
	}
	return out
}

// fieldsNamed: Context.Object.field, or Object.field in any context.
func fieldsNamed(p *model.Project, ref string) []element {
	i := strings.LastIndexByte(ref, '.')
	if i < 0 {
		return nil
	}
	var out []element
	for _, o := range objectsNamed(p, ref[:i]) {
		if f := model.FieldNamed(o.obj, ref[i+1:]); f != nil {
			out = append(out, element{kind: KindField, ctx: o.ctx, obj: o.obj, fld: f})
		}
	}
	return out
}

// The typed finders below are what the per-noun commands use.

func findContext(p *model.Project, ref string) (*model.Context, error) {
	e, err := resolve(p, ref, KindContext)
	return e.ctx, err
}

func findObject(p *model.Project, ref string) (*model.Context, *model.Object, error) {
	e, err := resolve(p, ref, KindObject)
	return e.ctx, e.obj, err
}

func findField(p *model.Project, ref string) (*model.Context, *model.Object, *model.Field, error) {
	e, err := resolve(p, ref, KindField)
	return e.ctx, e.obj, e.fld, err
}

func findTerm(p *model.Project, ref string) (*model.Term, error) {
	e, err := resolve(p, ref, KindTerm)
	return e.term, err
}

func findRequirement(p *model.Project, ref string) (*model.Requirement, error) {
	e, err := resolve(p, ref, KindRequirement)
	return e.req, err
}

// splitNew parses the target of an add: Context.Name. Both parts must be
// identifiers (checked again, with the model's messages, by validation).
func splitNew(ref, what, example string) (ctx, name string, err error) {
	ctx, name, ok := strings.Cut(strings.TrimSpace(ref), ".")
	if !ok || ctx == "" || name == "" || strings.Contains(name, ".") {
		return "", "", usage(CodeBadReference,
			fmt.Sprintf("%q is not a %s reference; write %s", ref, what, example), "")
	}
	return ctx, name, nil
}

// ref is the element as EditOut reports it.
func (e element) ref(p *model.Project) ElementRef {
	r := ElementRef{Kind: e.kind, Label: e.label(), URI: e.uri(p)}
	switch e.kind {
	case KindContext, KindRelation:
		r.Paths = []string{model.ContextFile(e.ctx)}
	case KindObject, KindField:
		r.Paths = []string{model.ObjectFile(e.ctx, e.obj)}
	case KindTerm:
		r.Paths = []string{model.GlossaryFile}
	case KindRequirement:
		r.Paths = []string{model.RequirementsFile}
	}
	return r
}

// Element constructors for the ops.
func ctxEl(c *model.Context) element { return element{kind: KindContext, ctx: c} }
func objEl(c *model.Context, o *model.Object) element {
	return element{kind: KindObject, ctx: c, obj: o}
}
func termEl(t *model.Term) element       { return element{kind: KindTerm, term: t} }
func reqEl(q *model.Requirement) element { return element{kind: KindRequirement, req: q} }
func fieldEl(c *model.Context, o *model.Object, f *model.Field) element {
	return element{kind: KindField, ctx: c, obj: o, fld: f}
}

// referenceRefs turns references into EditOut entries: the referring
// elements.
func referenceRefs(p *model.Project, refs []model.Reference) []ElementRef {
	out := []ElementRef{}
	for _, r := range refs {
		kind, _, _ := strings.Cut(r.From, " ")
		er := ElementRef{Kind: kind, Label: r.From, URI: r.URI, Paths: []string{}}
		if c, o, _, _ := model.FindByFragment(p, model.Fragment(r.URI)); o != nil {
			er.Paths = []string{model.ObjectFile(c, o)}
		} else if c != nil {
			er.Paths = []string{model.ContextFile(c)}
		}
		out = append(out, er)
	}
	return out
}

// relRef is a relation as EditOut reports it (also once removed).
func relRef(c *model.Context, to string) ElementRef {
	return ElementRef{Kind: KindRelation, Label: relLabel(c, to), Paths: []string{model.ContextFile(c)}}
}
