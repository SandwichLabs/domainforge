package model

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// The checks of imports (docs/project-format.md, Federation: imports).

// checkImports reports each import's load problem and stale pin, then the
// imported closure this project reaches.
func (v *validator) checkImports() {
	for _, i := range v.p.Imports {
		if i.Problem != nil {
			v.probs = append(v.probs, *i.Problem)
		}
		if i.Changed() {
			v.add(CodeImportChanged, contract.SeverityWarning, importLoc(i), "domainforge import pin "+i.Name,
				"import %s changed since it was pinned: its fingerprint is %s, the pin %s", i.Name, i.Fingerprint, i.Pin)
		}
	}
	v.checkImportClosure()
}

// importHint names the import a name could have meant, ignoring case.
func (v *validator) importHint(name string) string {
	if i := v.p.importFold(name); i != nil {
		return "the import is named " + i.Name
	}
	return "domainforge import list"
}

// checkImportedType checks a field type that names an import's object.
func (v *validator) checkImportedType(c *Context, o *Object, f *Field, t FieldType) {
	loc := fieldLoc(c, o, f)
	imp := v.r.Import(t.Import)
	switch {
	case imp == nil:
		v.add(CodeImportUnknown, contract.SeverityError, loc, v.importHint(t.Import),
			"%s.%s: type %s names the import %s, which the project does not declare", o.Name, f.Name, f.Type, t.Import)
		return
	case !imp.Loaded():
		return // the import's own problem stands for its references
	}
	target := v.r.Object(o, t.Target())
	switch {
	case target == nil:
		v.add(CodeUnknownType, contract.SeverityError, loc, "domainforge export --import "+imp.Name,
			"%s.%s: type %s names no object of the import %s", o.Name, f.Name, f.Type, imp.Name)
	case !t.Ref && target.Kind != KindValueObject:
		v.add(CodeImportNotImportable, contract.SeverityError, loc,
			"domainforge object field edit "+shellQuote(c.Name+"."+o.Name+"."+f.Name)+" --type "+shellQuote(FieldType{List: t.List, Ref: true, Import: t.Import, Context: t.Context, Name: t.Name}.String()),
			"%s.%s embeds %s, a %s; only value objects are embedded from an import (hold others by ref)", o.Name, f.Name, t.Target(), target.Kind)
	}
}

// importLink checks a requirement link that names an import's
// requirement; it reports whether id was one (handled).
func (v *validator) importLink(loc, owner, id string) bool {
	impName, rest, ok := SplitImport(id)
	if !ok {
		return false
	}
	imp := v.r.Import(impName)
	switch {
	case imp == nil:
		v.add(CodeImportUnknown, contract.SeverityError, loc, v.importHint(impName),
			"%s links %s, which names the import %s, which the project does not declare", owner, id, impName)
	case !imp.Loaded():
	case !IsRequirementID(rest):
		v.add(CodeImportNotImportable, contract.SeverityError, loc, "",
			"%s links %s, which is not a requirement ID of the import (Import:REQ-nnn)", owner, id)
	case v.r.Requirement(id) == nil:
		v.add(CodeReqUnknown, contract.SeverityError, loc, "domainforge export --import "+imp.Name,
			"%s links %s, which is not a requirement of the import %s", owner, id, imp.Name)
	}
	return true
}

// checkImportPositions reports qualified names where an import may not
// stand: an entity's aggregate, a transition's event, a flow's objects
// and events, a relation's context.
func (v *validator) checkImportPositions(c *Context) {
	bad := func(loc, what, name string) {
		if _, _, ok := SplitImport(name); ok {
			v.add(CodeImportNotImportable, contract.SeverityError, loc, "",
				"%s names %s; an import's elements cannot stand there (behaviour and aggregates stay in the project that owns them)", what, name)
		}
	}
	for _, rel := range c.Relations {
		bad(ctxLoc(c), "the relation of "+c.Name, rel.To)
	}
	for _, o := range c.Objects {
		bad(objLoc(c, o), "the aggregate of "+o.Name, o.Aggregate)
		for _, m := range o.Machines {
			for _, t := range m.Transitions {
				bad(objLoc(c, o), "the transition "+o.Name+"#"+m.Name+"/"+t.Key(), t.Event)
			}
		}
	}
	for _, f := range c.Flows {
		loc := location(orFile(f.Pos, FlowFile(c, f)), f.Name)
		for _, s := range f.Steps {
			bad(loc, "the step "+f.Name+"/"+s.Command, s.Aggregate)
			bad(loc, "the step "+f.Name+"/"+s.Command, s.Event)
			for _, fl := range s.Failures {
				bad(loc, "a failure of "+f.Name+"/"+s.Command, fl.Event)
			}
		}
		for _, in := range f.Instances {
			bad(loc, "an instance of "+f.Name, in.Aggregate)
		}
		for _, it := range f.Interruptions {
			bad(loc, "an interruption of "+f.Name, it.Event)
		}
	}
}

// checkImportClosure follows every imported object this project embeds
// (and those they embed, within their own project): each field's type must
// resolve there, or its schema would accept anything. A name into the
// import's own imports is import.transitive (an error: it is needed);
// another name that does not resolve is import.broken. An import whose
// project declares imports of its own, not needed here, is one
// import.transitive warning.
func (v *validator) checkImportClosure() {
	w := &closureWalk{v: v, needed: map[*Import]bool{}, seen: map[*Object]bool{}}
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				t, err := ParseType(f.Type)
				if err != nil || t.Import == "" || t.Ref {
					continue
				}
				imp := v.r.Import(t.Import)
				target := v.r.Object(o, t.Target())
				if imp.Loaded() && target != nil && target.Kind == KindValueObject {
					w.walk(fieldLoc(c, o, f), o.Name+"."+f.Name, imp, target)
				}
			}
		}
	}
	needed := w.needed
	v.importedLinkTokens()
	for _, imp := range ImportsNamed(v.p) {
		if !imp.Loaded() || needed[imp] || len(imp.Project.Imports) == 0 {
			continue
		}
		names := make([]string, 0, len(imp.Project.Imports))
		for _, x := range imp.Project.Imports {
			names = append(names, x.Name)
		}
		v.add(CodeImportTransitive, contract.SeverityWarning, importLoc(imp), "",
			"%s has imports of its own (%s), which are not followed here: its elements that name them are unresolved", imp.Name, strings.Join(names, ", "))
	}
}

// importTerms are the loaded imports' term names and synonyms, lower-case:
// they satisfy glossary.missing_term (only that).
func (v *validator) importTerms() map[string]bool {
	out := map[string]bool{}
	for _, i := range v.p.Imports {
		if !i.Loaded() {
			continue
		}
		for _, t := range i.Project.Glossary {
			out[strings.ToLower(t.Name)] = true
			for _, s := range t.Synonyms {
				out[strings.ToLower(s)] = true
			}
		}
	}
	return out
}

// colonTermIsImport reports a local term whose name, before its first
// colon, is an import's name (ignoring case): term.reserved_colon is then
// an error.
func colonTermIsImport(p *Project, name string) bool {
	imp, _, ok := strings.Cut(name, ":")
	return ok && slices.ContainsFunc(p.Imports, func(i *Import) bool { return strings.EqualFold(i.Name, imp) })
}

// ImportedTerm returns the term an Import:Term reference names, or nil.
func ImportedTerm(p *Project, ref string) (*Import, *Term) {
	impName, rest, ok := SplitImport(ref)
	imp := p.ImportNamed(impName)
	if !ok || !imp.Loaded() {
		return imp, nil
	}
	for _, t := range imp.Project.Glossary {
		if t.Name == rest {
			return imp, t
		}
	}
	return imp, nil
}

// importedURLTokens warns, here, of a credential-like URL in the sources
// of an imported object this project inlines (its sources, its fields',
// rules' and machines'): generation publishes them with this project's
// output.
func (v *validator) importedURLTokens(loc, via, qual string, o *Object) {
	lists := [][]Source{o.Sources}
	for _, f := range o.Fields {
		lists = append(lists, f.Sources)
	}
	for _, r := range o.Rules {
		lists = append(lists, r.Sources)
	}
	for _, m := range o.Machines {
		lists = append(lists, m.Sources)
		for _, t := range m.Transitions {
			lists = append(lists, t.Sources)
		}
	}
	for _, id := range publishedLinks(o) {
		if q := v.r.RequirementOf(o, id); q != nil {
			lists = append(lists, q.Sources)
		}
	}
	for _, l := range lists {
		v.urlTokens(loc, fmt.Sprintf("%s embeds %s, whose sources this project's generated files carry", via, qual), l)
	}
}

// publishedLinks are the requirement links generation writes for an
// object (x-domainforge-requirements): its own, then its emitted rules'.
func publishedLinks(o *Object) []string {
	ids := slices.Clone(o.Requirements)
	for _, r := range o.Rules {
		if r.Expression != "" {
			ids = append(ids, r.Requirements...)
		}
	}
	return ids
}

// urlTokens warns of each credential-like URL among srcs.
func (v *validator) urlTokens(loc, what string, srcs []Source) {
	for _, s := range srcs {
		for _, is := range CheckSource(s) {
			if is.Code == CodeSourceURLToken {
				v.add(CodeSourceURLToken, contract.SeverityWarning, loc, "", "%s: %s", what, is.Message)
			}
		}
	}
}

// importedLinkTokens warns of a credential-like URL in the sources of an
// imported requirement a local object links (generation publishes them in
// its x-domainforge-requirements).
func (v *validator) importedLinkTokens() {
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			seen := map[string]bool{}
			for _, id := range publishedLinks(o) {
				if seen[id] || !IsQualifiedImport(id) {
					continue
				}
				seen[id] = true
				if q := v.r.Requirement(id); q != nil {
					v.urlTokens(objLoc(c, o), fmt.Sprintf("%s links %s, whose sources this project's generated files carry", o.Name, id), q.Sources)
				}
			}
		}
	}
}

// closureWalk follows an imported object's embedded fields within its own
// project (checkImportClosure).
type closureWalk struct {
	v      *validator
	needed map[*Import]bool
	seen   map[*Object]bool
}

func (w *closureWalk) walk(loc, via string, imp *Import, o *Object) {
	if w.seen[o] {
		return
	}
	w.seen[o] = true
	v := w.v
	qual := imp.Name + ":" + v.r.ContextOf(o).Name + "." + o.Name
	v.importedURLTokens(loc, via, qual, o)
	for _, f := range o.Fields {
		t, err := ParseType(f.Type)
		switch {
		case err != nil:
			v.add(CodeImportBroken, contract.SeverityError, loc, "", "%s embeds %s, whose field %s has the type %q, which does not parse", via, qual, f.Name, f.Type)
			continue
		case t.Primitive != "":
			continue
		case t.Import != "":
			w.needed[imp] = true
			v.add(CodeImportTransitive, contract.SeverityError, loc, "",
				"%s embeds %s, whose field %s names %s, an import of %s's own; imports are not followed", via, qual, f.Name, t.Target(), imp.Name)
			continue
		}
		target := v.r.Object(o, t.Target())
		switch {
		case target == nil:
			v.add(CodeImportBroken, contract.SeverityError, loc, "validate the imported project",
				"%s embeds %s, whose field %s has the type %s, which is no object in %s", via, qual, f.Name, f.Type, imp.Name)
		case !t.Ref:
			w.walk(loc, via, imp, target)
		}
	}
}

// ImportPrefixedTerms lists p's terms whose name, before its first colon,
// is an import's name (ignoring case): Lib:Foo reads as the import's term,
// so no command creates one or renames a term to one.
func ImportPrefixedTerms(p *Project) map[string]bool {
	out := map[string]bool{}
	for _, t := range p.Glossary {
		if colonTermIsImport(p, t.Name) {
			out[t.Name] = true
		}
	}
	return out
}
