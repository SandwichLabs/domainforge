package model

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// CodeNotFound is the problem code for a rename of an element that is not
// in the project.
const CodeNotFound = "model.not_found"

// The rename helpers keep the element's identity and rewrite every
// reference that resolved to it, whether it resolved by name or through a
// meta fragment. They resolve before renaming, so they work on a project
// with no meta: (written by hand) and on elements added in memory. The new
// name is checked as Plan would check it; a bad one is a *contract.Error
// (exit 1) and nothing changes.

// RenameObject renames o. References keep their form: Order becomes
// Purchase, Ordering.Order becomes Ordering.Purchase.
func RenameObject(p *Project, o *Object, name string) error {
	c := contextOf(p, o)
	if c == nil {
		return notFound("object " + o.Name)
	}
	if err := checkRename(objLoc(c, o), "an object in "+c.Name, name); err != nil {
		return err
	}
	if IsReservedObjectName(name) {
		return renameRefused(CodeReservedName, objLoc(c, o), fmt.Sprintf("the object name %q is reserved: it would read as a field type", name))
	}
	for _, other := range c.Objects {
		if other != o && (other.Name == name || Kebab(other.Name) == Kebab(name)) {
			return renameRefused(CodeDuplicateName, objLoc(c, o), fmt.Sprintf("%s already has an object %s (file %s)", c.Name, other.Name, ObjectFile(c, other)))
		}
	}
	refs := snapshot(p)
	o.Name = name
	refs.rewrite(func(t *Object) bool { return t == o }, nil)
	return nil
}

// RenameContext renames c. Qualified references to its objects
// (Ordering.Order) and relations to it follow.
func RenameContext(p *Project, c *Context, name string) error {
	found := false
	for _, other := range p.Contexts {
		found = found || other == c
	}
	if !found {
		return notFound("context " + c.Name)
	}
	if err := checkRename(ctxLoc(c), "a context", name); err != nil {
		return err
	}
	if IsReservedContextName(name) {
		return renameRefused(CodeReservedName, ctxLoc(c), fmt.Sprintf("context %q is reserved: %q and %q are URI segments", name, ReservedGlossary, ReservedRequirements))
	}
	for _, other := range p.Contexts {
		if other != c && (other.Name == name || Kebab(other.Name) == Kebab(name)) {
			return renameRefused(CodeDuplicateName, ctxLoc(c), fmt.Sprintf("there is already a context %s (directory %s)", other.Name, ContextDir(other)))
		}
	}
	refs := snapshot(p)
	c.Name = name
	refs.rewrite(func(t *Object) bool { return refs.r.ContextOf(t) == c }, c)
	return nil
}

// RenameField renames a field of o. Nothing refers to fields by name, so
// only the field changes; meta.fields follows on the next write.
func RenameField(p *Project, o *Object, f *Field, name string) error {
	c := contextOf(p, o)
	if c == nil || !containsPtr(o.Fields, f) {
		return notFound("field " + o.Name + "." + f.Name)
	}
	if err := checkRename(fieldLoc(c, o, f), "a field of "+o.Name, name); err != nil {
		return err
	}
	for _, other := range o.Fields {
		if other != f && other.Name == name {
			return renameRefused(CodeDuplicateName, fieldLoc(c, o, f), fmt.Sprintf("%s already has a field %s", o.Name, name))
		}
	}
	f.Name = name
	return nil
}

// RenameTerm renames a glossary term. Nothing refers to terms by name.
func RenameTerm(p *Project, t *Term, name string) error {
	if !containsPtr(p.Glossary, t) {
		return notFound("term " + t.Name)
	}
	loc := location(orFile(t.Pos, GlossaryFile), t.Name)
	if strings.TrimSpace(name) == "" {
		return renameRefused(CodeInvalidName, loc, "a glossary term needs a name")
	}
	for _, other := range p.Glossary {
		if other != t && other.Name == name {
			return renameRefused(CodeDuplicateName, loc, "the glossary already has a term "+name)
		}
	}
	t.Name = name
	return nil
}

func containsPtr[T any](s []*T, x *T) bool {
	for _, e := range s {
		if e == x {
			return true
		}
	}
	return false
}

func contextOf(p *Project, o *Object) *Context {
	for _, c := range p.Contexts {
		if containsPtr(c.Objects, o) {
			return c
		}
	}
	return nil
}

func checkRename(loc, what, name string) error {
	b := &blocker{}
	if b.name(loc, what, name) {
		return &contract.Error{Exit: contract.ExitInvalid, Problems: b.probs}
	}
	return nil
}

func renameRefused(code, loc, msg string) error {
	return &contract.Error{Exit: contract.ExitInvalid, Problems: []contract.Problem{{
		Code: code, Severity: contract.SeverityError, Message: msg, Location: loc,
	}}}
}

func notFound(what string) error {
	return contract.Fail(contract.ExitNotFound, CodeNotFound, what+" is not in this project", "")
}

// refSnapshot is what every reference resolved to before a rename.
type refSnapshot struct {
	r    *Resolution
	p    *Project
	objs map[*Object]map[string]*Object   // referring object -> written name -> target
	rels map[*Context]map[string]*Context // context -> relation to: -> target
}

func snapshot(p *Project) *refSnapshot {
	s := &refSnapshot{r: Resolve(p), p: p, objs: map[*Object]map[string]*Object{}, rels: map[*Context]map[string]*Context{}}
	for _, c := range p.Contexts {
		s.rels[c] = map[string]*Context{}
		for _, rel := range c.Relations {
			if t := s.r.Context(c, rel.To); t != nil {
				s.rels[c][rel.To] = t
			}
		}
		for _, o := range c.Objects {
			s.objs[o] = map[string]*Object{}
			for _, n := range objectNames(o) {
				if t := s.r.Object(o, n.name); t != nil {
					s.objs[o][n.name] = t
				}
			}
		}
	}
	return s
}

// rewrite renames every object reference whose target is affected, keeping
// its qualified or bare form, and every relation to ctx.
func (s *refSnapshot) rewrite(affected func(*Object) bool, ctx *Context) {
	for _, c := range s.p.Contexts {
		renames := map[string]string{}
		for written, t := range s.rels[c] {
			if t == ctx && written != ctx.Name {
				renames[written] = ctx.Name
			}
		}
		for _, rel := range c.Relations {
			if to, ok := renames[rel.To]; ok {
				rel.To = to
			}
		}
		c.Refs = renameKeys(c.Refs, renames)
		for _, o := range c.Objects {
			renames := map[string]string{}
			for written, t := range s.objs[o] {
				if !affected(t) {
					continue
				}
				now := t.Name
				if _, _, qualified := cutQualified(written); qualified {
					now = s.r.ContextOf(t).Name + "." + t.Name
				}
				if now != written {
					renames[written] = now
				}
			}
			renameInObject(o, renames)
		}
	}
}
