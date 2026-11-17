package model

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Validation problem codes (docs/project-format.md, validate).
const (
	CodeDuplicateName          = "model.duplicate_name"
	CodeInvalidName            = "model.invalid_name"
	CodeInvalid                = "model.invalid"
	CodeUnknownType            = "model.unknown_type"
	CodeUnknownContext         = "model.unknown_context"
	CodeSchemaUnknown          = "model.schema_unknown"
	CodeSchemaUnchecked        = "model.schema_unchecked"
	CodeEntityWithoutAggregate = "ddd.entity_without_aggregate"
	CodeAggregateByValue       = "ddd.aggregate_by_value"
	CodeValueObjectIdentity    = "ddd.value_object_identity"
	CodeForbiddenSynonym       = "glossary.forbidden_synonym"
	CodeMissingTerm            = "glossary.missing_term"
	CodeReqUnknown             = "req.unknown"
)

// SchemaLookup checks schema.org mappings (schema:Order) against the pinned
// database. Validate skips the check, with a warning, when it is nil.
type SchemaLookup interface {
	HasTerm(ctx context.Context, id string) (bool, error)
}

// Options configure Validate.
type Options struct {
	Schema SchemaLookup
}

// Validate runs every check in the spec's validate table and returns the
// problems found, in a fixed order. Errors mean the model is invalid;
// warnings and info do not.
func Validate(ctx context.Context, p *Project, opts Options) []contract.Problem {
	r := Resolve(p)
	v := &validator{p: p, r: r, probs: []contract.Problem{}}
	v.probs = append(v.probs, layoutProblems(p)...)
	v.checkProject()
	v.checkIdentifiers()
	v.checkValues()
	for _, c := range p.Contexts {
		v.checkRelations(c)
		for _, o := range c.Objects {
			v.checkFieldTypes(c, o)
			v.checkDDD(c, o)
			v.checkRequirementLinks(c, o)
		}
	}
	v.checkGlossary()
	v.checkSchema(ctx, opts.Schema)
	v.probs = append(v.probs, r.Problems()...)
	return v.probs
}

// HasErrors reports whether any problem is an error.
func HasErrors(probs []contract.Problem) bool {
	return slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Severity == contract.SeverityError })
}

type validator struct {
	p     *Project
	r     *Resolution
	probs []contract.Problem
}

func (v *validator) add(code string, sev contract.Severity, loc, hint, format string, args ...any) {
	v.probs = append(v.probs, contract.Problem{
		Code: code, Severity: sev, Message: fmt.Sprintf(format, args...), Location: loc, Hint: hint,
	})
}

// location formats where an element is: file:line (Element.field). A
// problem's location names both the file to open and the element in it.
func location(pos Pos, elem string) string {
	loc := pos.File
	if pos.Line > 0 {
		loc += ":" + strconv.Itoa(pos.Line)
	}
	if elem == "" {
		return loc
	}
	if loc == "" {
		return elem
	}
	return loc + " (" + elem + ")"
}

// orFile fills in the file an element will be written to when it was built
// in memory rather than read.
func orFile(pos Pos, file string) Pos {
	if pos.File == "" {
		return Pos{File: file}
	}
	return pos
}

func objLoc(c *Context, o *Object) string {
	return location(orFile(o.Pos, ObjectFile(c, o)), o.Name)
}

func fieldLoc(c *Context, o *Object, f *Field) string {
	return location(orFile(f.Pos, ObjectFile(c, o)), o.Name+"."+f.Name)
}

func ctxLoc(c *Context) string { return location(orFile(c.Pos, ContextFile(c)), c.Name) }

// layoutProblems are the problems that stop Save: two elements that would
// share a file or a meta key, a name that gives no file name, or a reserved
// context name.
func layoutProblems(p *Project) []contract.Problem {
	var probs []contract.Problem
	dup := func(loc, format string, args ...any) {
		probs = append(probs, contract.Problem{
			Code: CodeDuplicateName, Severity: contract.SeverityError, Message: fmt.Sprintf(format, args...), Location: loc,
		})
	}
	empty := func(loc, what string) {
		probs = append(probs, contract.Problem{
			Code: CodeInvalidName, Severity: contract.SeverityError, Message: what + " has no name", Location: loc,
		})
	}
	ctxFiles := map[string]string{}
	for _, c := range p.Contexts {
		switch {
		case Kebab(c.Name) == "":
			empty(ctxLoc(c), "a context")
		case IsReservedContextName(c.Name):
			probs = append(probs, reservedProblem(c.Name, orFile(c.Pos, ContextFile(c))))
		case ctxFiles[Kebab(c.Name)] != "":
			dup(ctxLoc(c), "contexts %s and %s share the directory %s", ctxFiles[Kebab(c.Name)], c.Name, ContextDir(c))
		default:
			ctxFiles[Kebab(c.Name)] = c.Name
		}
		objFiles := map[string]string{}
		for _, o := range c.Objects {
			switch k := Kebab(o.Name); {
			case k == "":
				empty(objLoc(c, o), "an object in "+c.Name)
			case objFiles[k] != "":
				dup(objLoc(c, o), "objects %s and %s in %s share the file %s", objFiles[k], o.Name, c.Name, ObjectFile(c, o))
			default:
				objFiles[k] = o.Name
			}
			seen := map[string]bool{}
			for _, f := range o.Fields {
				switch {
				case f.Name == "":
					empty(fieldLoc(c, o, f), "a field of "+o.Name)
				case seen[f.Name]:
					dup(fieldLoc(c, o, f), "%s has two fields named %s", o.Name, f.Name)
				}
				seen[f.Name] = true
			}
		}
	}
	terms := map[string]bool{}
	for _, t := range p.Glossary {
		switch {
		case t.Name == "":
			empty(location(orFile(t.Pos, GlossaryFile), ""), "a glossary term")
		case terms[t.Name]:
			dup(location(orFile(t.Pos, GlossaryFile), t.Name), "the glossary has two terms named %s", t.Name)
		}
		terms[t.Name] = true
	}
	reqs := map[string]bool{}
	for _, q := range p.Requirements {
		if reqs[q.ID] {
			dup(location(orFile(q.Pos, RequirementsFile), q.ID), "two requirements have the ID %s", q.ID)
		}
		reqs[q.ID] = true
	}
	return probs
}

func (v *validator) checkProject() {
	loc := location(orFile(v.p.Pos, ProjectFile), "project")
	if v.p.Name == "" {
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the project has no name")
	}
	switch ns := v.p.Namespace; {
	case ns == "":
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the project has no namespace (the URI authority, e.g. com.example.checkout)")
	case strings.ContainsAny(ns, "/#?@: \t"):
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the namespace %q must be a URI authority: no /, #, ?, @, : or spaces", ns)
	}
}

// checkIdentifiers flags names that cannot be written in a field type or
// used as a JSON property. Empty names are a layout problem.
func (v *validator) checkIdentifiers() {
	bad := func(loc, what, name string) {
		v.add(CodeInvalidName, contract.SeverityError, loc, "",
			"%s name %q must start with a letter and contain only letters, digits and underscores", what, name)
	}
	for _, c := range v.p.Contexts {
		if c.Name != "" && !IsIdentifier(c.Name) {
			bad(ctxLoc(c), "context", c.Name)
		}
		for _, o := range c.Objects {
			if o.Name != "" && !IsIdentifier(o.Name) {
				bad(objLoc(c, o), "object", o.Name)
			}
			for _, f := range o.Fields {
				if f.Name != "" && !IsIdentifier(f.Name) {
					bad(fieldLoc(c, o, f), "field", f.Name)
				}
			}
		}
	}
}

// checkValues checks the closed vocabularies: object kinds, relation kinds
// and roles, requirement IDs and statuses.
func (v *validator) checkValues() {
	oneOf := func(loc, what, val string, allowed []string, optional bool) {
		if (optional && val == "") || slices.Contains(allowed, val) {
			return
		}
		v.add(CodeInvalid, contract.SeverityError, loc, "", "%s %q is not one of %s", what, val, strings.Join(allowed, ", "))
	}
	for _, c := range v.p.Contexts {
		for _, rel := range c.Relations {
			loc := location(orFile(rel.Pos, ContextFile(c)), c.Name+" -> "+rel.To)
			oneOf(loc, "relation kind", rel.Kind, RelationKinds(), false)
			oneOf(loc, "relation role", rel.Role, RelationRoles(), true)
		}
		for _, o := range c.Objects {
			oneOf(objLoc(c, o), "kind", o.Kind, Kinds(), false)
		}
	}
	for _, q := range v.p.Requirements {
		loc := location(orFile(q.Pos, RequirementsFile), q.ID)
		if !IsRequirementID(q.ID) {
			v.add(CodeInvalid, contract.SeverityError, loc, "", "requirement ID %q must have the form REQ-001", q.ID)
		}
		oneOf(loc, "requirement status", q.Status, RequirementStatuses(), false)
	}
}

func (v *validator) checkRelations(c *Context) {
	for _, rel := range c.Relations {
		loc := location(orFile(rel.Pos, ContextFile(c)), c.Name+" -> "+rel.To)
		switch {
		case rel.To == "":
			v.add(CodeInvalid, contract.SeverityError, loc, "", "a relation of %s has no to: context", c.Name)
		case v.r.Context(c, rel.To) == nil:
			v.add(CodeUnknownContext, contract.SeverityError, loc, "", "%s relates to %s, which is not a context in this project", c.Name, rel.To)
		}
	}
}

func (v *validator) checkFieldTypes(c *Context, o *Object) {
	for _, f := range o.Fields {
		loc := fieldLoc(c, o, f)
		if f.Type == "" {
			v.add(CodeUnknownType, contract.SeverityError, loc, "", "%s.%s has no type", o.Name, f.Name)
			continue
		}
		t, err := ParseType(f.Type)
		if err != nil {
			v.add(CodeUnknownType, contract.SeverityError, loc, "", "%s.%s: %v", o.Name, f.Name, err)
			continue
		}
		if t.Primitive != "" {
			continue
		}
		target := v.r.Object(o, t.Target())
		switch {
		case target == nil && t.Context != "" && v.r.ctxByName[t.Context] == nil:
			v.add(CodeUnknownContext, contract.SeverityError, loc, "", "%s.%s: type %s names the context %s, which does not exist", o.Name, f.Name, f.Type, t.Context)
		case target == nil:
			v.add(CodeUnknownType, contract.SeverityError, loc, "", "%s.%s: type %s is neither a primitive nor an object in %s%s",
				o.Name, f.Name, f.Type, c.Name, v.elsewhere(c, t))
		case !t.Ref && target.Kind == KindAggregate:
			v.add(CodeAggregateByValue, contract.SeverityWarning, loc, "", "%s.%s embeds the aggregate %s; reference it by identity instead (type: %s)",
				o.Name, f.Name, target.Name, FieldType{List: t.List, Ref: true, Context: t.Context, Name: t.Name})
		}
	}
}

// elsewhere suggests the qualified name when an unqualified type names an
// object of another context.
func (v *validator) elsewhere(from *Context, t FieldType) string {
	if t.Context != "" {
		return ""
	}
	for _, c := range v.p.Contexts {
		if c != from && v.r.objByName[c][t.Name] != nil {
			return fmt.Sprintf(" (did you mean %s.%s?)", c.Name, t.Name)
		}
	}
	return ""
}

func (v *validator) checkDDD(c *Context, o *Object) {
	loc := objLoc(c, o)
	if o.Kind == KindEntity {
		switch t := v.r.Object(o, o.Aggregate); {
		case o.Aggregate == "":
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, "", "the entity %s has no aggregate: set aggregate: to the aggregate that owns it", o.Name)
		case t == nil:
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, "", "the entity %s names the aggregate %s, which is not an object in %s", o.Name, o.Aggregate, c.Name)
		case t.Kind != KindAggregate:
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, "", "the entity %s names %s as its aggregate, but %s is a %s", o.Name, o.Aggregate, t.Name, t.Kind)
		}
	}
	if o.Kind == KindValueObject {
		for _, f := range o.Fields {
			if f.Identity {
				v.add(CodeValueObjectIdentity, contract.SeverityWarning, fieldLoc(c, o, f), "",
					"the value object %s has an identity field (%s); value objects are compared by value, so make it an entity or drop identity", o.Name, f.Name)
			}
		}
	}
}

func (v *validator) checkRequirementLinks(c *Context, o *Object) {
	for _, id := range o.Requirements {
		if v.r.Requirement(id) == nil {
			v.add(CodeReqUnknown, contract.SeverityError, objLoc(c, o), "", "%s links %s, which is not in %s", o.Name, id, RequirementsFile)
		}
	}
}

func (v *validator) checkGlossary() {
	forbidden := map[string]string{} // lower-case forbidden word -> its term
	known := map[string]bool{}       // lower-case term names and synonyms
	for _, t := range v.p.Glossary {
		known[strings.ToLower(t.Name)] = true
		for _, s := range t.Synonyms {
			known[strings.ToLower(s)] = true
		}
		for _, f := range t.Forbidden {
			forbidden[strings.ToLower(f)] = t.Name
		}
	}
	check := func(loc, what, name string) {
		if term, ok := forbidden[strings.ToLower(name)]; ok {
			v.add(CodeForbiddenSynonym, contract.SeverityWarning, loc, "", "%s %s uses a forbidden synonym of %s; the glossary says to say %s", what, name, term, term)
		}
	}
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			check(objLoc(c, o), "the object", o.Name)
			for _, f := range o.Fields {
				check(fieldLoc(c, o, f), "the field "+o.Name+".", f.Name)
			}
			if o.Kind == KindAggregate && !known[strings.ToLower(o.Name)] {
				v.add(CodeMissingTerm, contract.SeverityInfo, objLoc(c, o), "", "the aggregate %s is not in the glossary", o.Name)
			}
		}
	}
}

// checkSchema checks every schema: mapping against the pinned schema.org
// database, or warns once that it could not.
func (v *validator) checkSchema(ctx context.Context, db SchemaLookup) {
	type mapping struct{ id, loc string }
	var ms []mapping
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			if o.Schema != "" {
				ms = append(ms, mapping{o.Schema, objLoc(c, o)})
			}
			for _, f := range o.Fields {
				if f.Schema != "" {
					ms = append(ms, mapping{f.Schema, fieldLoc(c, o, f)})
				}
			}
		}
	}
	if len(ms) == 0 {
		return
	}
	if db == nil {
		v.add(CodeSchemaUnchecked, contract.SeverityWarning, "", "domainforge db pull",
			"schema.org mappings were not checked: no schema database is installed")
		return
	}
	for _, m := range ms {
		ok, err := db.HasTerm(ctx, m.id)
		if err != nil {
			v.add(CodeSchemaUnchecked, contract.SeverityWarning, "", "", "schema.org mappings were not checked: %v", err)
			return
		}
		if !ok {
			v.add(CodeSchemaUnknown, contract.SeverityError, m.loc, "domainforge schema search "+strconv.Quote(strings.TrimPrefix(m.id, "schema:")),
				"%s is not a term in the pinned schema.org release", m.id)
		}
	}
}
