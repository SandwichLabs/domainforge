package model

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Validation problem codes (docs/project-format.md, validate).
const (
	CodeDuplicateName          = "model.duplicate_name"
	CodeInvalidName            = "model.bad_name"
	CodeInvalid                = "model.invalid"
	CodeUnknownType            = "model.unknown_type"
	CodeUnknownContext         = "model.unknown_context"
	CodeSchemaUnknown          = "model.schema_unknown"
	CodeSchemaUnchecked        = "model.schema_unchecked"
	CodeFormatUnchecked        = "model.format_unchecked"
	CodeMultipleIdentity       = "ddd.multiple_identity"
	CodeEntityWithoutAggregate = "ddd.entity_without_aggregate"
	CodeAggregateByValue       = "ddd.aggregate_by_value"
	CodeValueObjectIdentity    = "ddd.value_object_identity"
	CodeForbiddenSynonym       = "glossary.forbidden_synonym"
	CodeMissingTerm            = "glossary.missing_term"
	CodeReqUnknown             = "req.unknown"
	CodeRelationMismatch       = "model.relation_mismatch"
	CodeDuplicateRelation      = "model.duplicate_relation"
	CodeInvalidType            = "model.bad_type"
	CodeSchemaVersionMismatch  = "model.schema_version_mismatch"
)

// Structural reports whether an error with this code leaves the model
// unsavable or ambiguous: files that would collide or not read back, names
// that are not names, values outside their vocabulary. Writes refuse a
// model with a structural error. Every other error (an unknown type,
// context, requirement or schema term) is semantic: reported, but a write
// goes ahead, so a model can pass through incomplete states (a field typed
// ref X before X exists).
func Structural(code string) bool {
	switch code {
	case CodeParseError, CodeInvalidName, CodeReservedName, CodeDuplicateName, CodeDuplicateRelation, CodeInvalid, CodeInvalidType, CodeTooLarge:
		return true
	}
	return false
}

// BlocksWrite reports whether any problem is a structural error.
func BlocksWrite(probs []contract.Problem) bool {
	return slices.ContainsFunc(probs, func(p contract.Problem) bool {
		return p.Severity == contract.SeverityError && Structural(p.Code)
	})
}

// AnnotateURIs sets the uri of each problem whose location is an element of
// p (as Validate and apply write locations) to that element's meta URI, so
// a front end can find the element whatever its line is now. Elements
// without an identity yet get none.
func AnnotateURIs(p *Project, probs []contract.Problem) []contract.Problem {
	index := map[string]string{}
	add := func(loc, id, uri string) {
		if IsULID(id) || (id != "" && uri != "") {
			if _, dup := index[loc]; !dup {
				index[loc] = uri
			}
		}
	}
	add(location(orFile(p.Pos, ProjectFile), "project"), p.ID, ProjectURI(p))
	for _, t := range p.Glossary {
		add(location(orFile(t.Pos, TermFile(p, t)), t.Name), t.ID, TermURI(p, t))
	}
	for _, q := range p.Requirements {
		add(location(orFile(q.Pos, RequirementFile(p, q)), q.ID), q.ID, RequirementURI(p, q))
	}
	for _, c := range p.Contexts {
		uri := ContextURI(p, c)
		add(ctxLoc(c), c.ID, uri)
		for _, r := range c.Relations {
			add(location(orFile(r.Pos, ContextFile(c)), c.Name+" -> "+r.To), c.ID, uri)
			add(location(r.Pos, c.Name), c.ID, uri)
		}
		for _, o := range c.Objects {
			annotateObject(add, p, c, o)
		}
		for _, f := range c.Flows {
			add(flowLoc(c, f), f.ID, FlowURI(p, c, f))
			for _, s := range f.Steps {
				add(stepLoc(c, f, s), s.ID, StepURI(p, c, f, s))
			}
		}
	}
	for i := range probs {
		if probs[i].URI == "" {
			probs[i].URI = index[probs[i].Location]
		}
	}
	return probs
}

// annotateObject indexes the locations of o and what its file holds.
func annotateObject(add func(loc, id, uri string), p *Project, c *Context, o *Object) {
	add(objLoc(c, o), o.ID, ObjectURI(p, c, o))
	for _, f := range o.Fields {
		add(fieldLoc(c, o, f), f.ID, FieldURI(p, c, o, f))
	}
	for _, m := range o.Machines {
		add(machineLoc(c, o, m), m.ID, MachineURI(p, c, o, m))
		for _, s := range m.States {
			add(stateLoc(c, o, m, s), s.ID, StateURI(p, c, o, m, s))
		}
		for _, t := range m.Transitions {
			add(transitionLoc(c, o, m, t), t.ID, TransitionURI(p, c, o, m, t))
		}
	}
	for _, r := range o.Rules {
		add(ruleLoc(c, o, r), r.UID, RuleURI(p, c, o, r))
	}
}

// SchemaLookup checks schema.org mappings (schema:Order) against the pinned
// database. Validate skips the check, with a warning, when it is nil.
type SchemaLookup interface {
	HasTerm(ctx context.Context, id string) (bool, error)
}

// Options configure Validate.
type Options struct {
	Schema SchemaLookup
	// SchemaHint is the fix model.schema_unchecked offers when Schema is
	// nil: the Schema seam's (only it knows db.url); empty is db pull.
	SchemaHint string
	// Expressions checks rule and guard expressions and runs rule tests;
	// nil skips them, with one rule.unchecked warning when there are any.
	Expressions Expressions
	// RuleBudget bounds running every rule case in one validation; zero
	// is ValidateTimeout. Cases the budget does not reach are not run and
	// are counted in one rule.not_run warning.
	RuleBudget time.Duration
	// NotRun, when set, gets the count of rule cases the budget did not
	// reach (validate's data.not_run).
	NotRun *int
	// WithBudget bounds evaluating the constraints of the flow instances'
	// with: values, from the first one: zero (every front end) is
	// RuleBudget's budget on its own clock; tests set it, negative for one
	// already spent. A value it does not reach is a flow.with_value error
	// that says it was not checked.
	WithBudget time.Duration
	// Cases, when set, remembers rule case outcomes (not run included)
	// and with: value outcomes (checked to the end only) across
	// validations of versions of one project, so an unchanged case or
	// value is run once and comes out the same each time. nil runs every
	// one.
	Cases *CaseMemo
}

// Validate runs every check in the spec's validate table and returns the
// problems found, in a fixed order. Errors mean the model is invalid;
// warnings and info do not.
func Validate(ctx context.Context, p *Project, opts Options) []contract.Problem {
	r := Resolve(p)
	v := &validator{p: p, r: r, probs: []contract.Problem{}, exprs: opts.Expressions, ctx: ctx, opts: opts}
	defer func() {
		if v.withCancel != nil {
			v.withCancel()
		}
	}()
	v.probs = append(v.probs, blockingProblems(p)...)
	v.checkProject()
	v.checkValues()
	for _, c := range p.Contexts {
		v.checkRelations(c)
		v.checkImportPositions(c)
		for _, o := range c.Objects {
			v.checkFieldTypes(c, o)
			v.checkConstraints(c, o)
			v.checkDDD(c, o)
			v.checkRequirementLinks(c, o)
			v.checkBehaviourValues(c, o)
			v.checkRuleLinks(c, o)
			for _, m := range o.Machines {
				v.checkMachine(c, o, m)
			}
			v.checkSharedFields(c, o)
			v.checkEffectConflicts(c, o)
		}
		for _, f := range c.Flows {
			v.checkFlow(c, f)
		}
	}
	v.checkRuleIDs()
	v.checkImports()
	v.checkGlossary()
	v.checkSources()
	v.checkExternalIDs()
	v.checkExpressions(ctx, opts)
	v.checkSchema(ctx, opts.Schema)
	v.probs = append(v.probs, r.Problems()...)
	v.probs = append(v.probs, p.notes...)
	return AnnotateURIs(p, v.probs)
}

type validator struct {
	p     *Project
	r     *Resolution
	probs []contract.Problem
	// exprs is Options.Expressions; scope (exprScope) is its scope over
	// p, built once per validation for checkExpressions and the with:
	// values.
	exprs      Expressions
	scope      *Scope
	scopeErr   error
	scopeBuilt bool
	// ctx and opts are Validate's; withValues checks the with: values
	// (withCheck) under a budget started with it (withCancel ends it).
	ctx        context.Context
	opts       Options
	withValues *valueCheck
	withCancel context.CancelFunc
}

// exprScope is the expression engine's scope over the project, built
// once; nil without an engine.
func (v *validator) exprScope() (*Scope, error) {
	if !v.scopeBuilt {
		v.scopeBuilt = true
		if v.exprs != nil {
			v.scope, v.scopeErr = NewScope(v.exprs, v.p, v.r)
		}
	}
	return v.scope, v.scopeErr
}

func (v *validator) add(code string, sev contract.Severity, loc, hint, format string, args ...any) {
	v.probs = append(v.probs, contract.Problem{
		Code: code, Severity: sev, Message: fmt.Sprintf(format, args...), Location: loc, Hint: hint,
	})
}

// location formats where an element is: file:line (Element.field). A
// problem's location names both the file to open and the element in it.
//
// Each part is clipped at maxLocPart bytes, which no valid name reaches,
// so an overlong name (model.bad_name) does not fill every problem
// about it with copies of itself.
func location(pos Pos, elem string) string {
	loc, elem := ClipAt(pos.File, maxLocPart), ClipAt(elem, maxLocPart)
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

// blockingProblems are the problems that stop Plan: two elements that would
// share a file or a meta key, a name that gives no file name or cannot be
// written in a type, a reserved name, or text that is not UTF-8.
func blockingProblems(p *Project) []contract.Problem {
	b := &blocker{}
	ctxFiles := map[string]string{}
	for _, c := range p.Contexts {
		loc := ctxLoc(c)
		switch {
		case b.name(loc, "a context", c.Name):
		case IsReservedContextName(c.Name):
			b.probs = append(b.probs, reservedProblem(c.Name, orFile(c.Pos, ContextFile(c))))
		case ctxFiles[Kebab(c.Name)] != "":
			b.dup(loc, "contexts %s and %s share the directory %s", ctxFiles[Kebab(c.Name)], c.Name, ContextDir(c))
		default:
			ctxFiles[Kebab(c.Name)] = c.Name
		}
		b.text(loc, "context "+c.Name, c.Name, c.Description)
		to := map[string]bool{}
		for _, r := range c.Relations {
			b.long(loc, "a relation of "+Clip(c.Name), r.To)
			b.text(loc, "a relation of "+c.Name, r.To, r.Kind, r.Role, r.Note)
			if r.To != "" && to[r.To] {
				b.add(CodeDuplicateRelation, location(orFile(r.Pos, ContextFile(c)), c.Name+" -> "+r.To),
					"%s has two relations to %s; keep one", c.Name, r.To)
			}
			to[r.To] = true
		}
		objFiles := map[string]string{}
		for _, o := range c.Objects {
			b.object(c, o, objFiles)
			b.behaviour(c, o)
		}
		b.flows(c)
	}
	b.ruleIDs(p)
	terms := map[string]bool{}
	for _, t := range p.Glossary {
		loc := location(orFile(t.Pos, TermFile(p, t)), t.Name)
		switch {
		case t.Shard != "" && !IsShardName(t.Shard):
			b.add(CodeInvalid, loc, "the term %s names the shard %q; a shard's name is lower-case letters, digits and hyphens, at most %d", Clip(t.Name), ClipAt(t.Shard, 64), MaxShardName)
		case strings.TrimSpace(t.Name) == "":
			b.add(CodeInvalidName, loc, "a glossary term has no name")
		case len(t.Name) > MaxNameLen:
			b.add(CodeInvalidName, loc, "the glossary term %s is %d bytes long; a name has at most %d", Clip(t.Name), len(t.Name), MaxNameLen)
		case terms[t.Name]:
			b.dup(loc, "the glossary has two terms named %s", t.Name)
		}
		terms[t.Name] = true
		b.text(loc, "term "+t.Name, append(append([]string{t.Name, t.Definition}, t.Synonyms...), t.Forbidden...)...)
	}
	reqs := map[string]bool{}
	for _, q := range p.Requirements {
		loc := location(orFile(q.Pos, RequirementFile(p, q)), q.ID)
		if why := ExternalIDFault(q.ExternalID); why != "" {
			b.add(CodeInvalid, loc, "the external ID of %s %s", Clip(q.ID), why)
		}
		switch {
		case q.Shard != "" && !IsShardName(q.Shard):
			b.add(CodeInvalid, loc, "%s names the shard %q; a shard's name is lower-case letters, digits and hyphens, at most %d", Clip(q.ID), ClipAt(q.Shard, 64), MaxShardName)
		case len(q.ID) > MaxNameLen:
			b.add(CodeInvalidName, loc, "the requirement ID %s is %d bytes long; an ID has at most %d", Clip(q.ID), len(q.ID), MaxNameLen)
		case reqs[q.ID]:
			b.dup(loc, "two requirements have the ID %s", q.ID)
		}
		reqs[q.ID] = true
		b.text(loc, "requirement "+q.ID, append([]string{q.ID, q.ExternalID, q.Title, q.Status, q.Body}, q.Acceptance...)...)
	}
	b.text(location(orFile(p.Pos, ProjectFile), "project"), "the project", p.Name, p.Namespace, p.SchemaorgVersion)
	if why := SourceBaseFault(p.SourceBase); why != "" {
		b.add(CodeInvalid, location(orFile(p.Pos, ProjectFile), "project"), "%s", why)
	}
	b.sources(p)
	b.imports(p)
	for _, dir := range []string{GlossaryDir, RequirementsDir} {
		if (dir == GlossaryDir && !p.GlossaryInDir()) || (dir == RequirementsDir && !p.RequirementsInDir()) {
			continue
		}
		if n := len(ProjectShards(p, dir)); n > MaxShards {
			b.add(CodeTooLarge, dir, "%s would hold %d shards; the limit is %d", dir, n, MaxShards)
		}
	}
	return b.probs
}

type blocker struct{ probs []contract.Problem }

func (b *blocker) add(code, loc, format string, args ...any) {
	b.probs = append(b.probs, contract.Problem{
		Code: code, Severity: contract.SeverityError, Message: fmt.Sprintf(format, args...), Location: loc,
	})
}

func (b *blocker) dup(loc, format string, args ...any) {
	b.add(CodeDuplicateName, loc, format, args...)
}

// name reports an empty, overlong or non-identifier name and whether it
// did.
func (b *blocker) name(loc, what, name string) bool {
	switch {
	case name == "":
		b.add(CodeInvalidName, loc, "%s has no name", what)
	case len(name) > MaxNameLen:
		b.add(CodeInvalidName, loc, "%s name %s is %d bytes long; a name has at most %d", what, Clip(name), len(name), MaxNameLen)
	case !IsIdentifier(name):
		b.add(CodeInvalidName, loc, "%s name %q is not an identifier: start with an ASCII letter and use only ASCII letters, digits and underscores", what, name)
	default:
		return false
	}
	return true
}

// long reports names that are longer than MaxNameLen (glossary terms,
// requirement IDs) and references whose dot-separated parts are (state
// names, events, contexts), the first one only.
func (b *blocker) long(loc, what string, vals ...string) {
	for _, v := range vals {
		if RefTooLong(v) {
			b.add(CodeInvalidName, loc, "%s names %s, %d bytes long; a name has at most %d", what, Clip(v), len(v), MaxNameLen)
			return
		}
	}
}

// text reports strings that are not valid UTF-8.
func (b *blocker) text(loc, what string, vals ...string) {
	for _, v := range vals {
		if !utf8.ValidString(v) {
			b.add(CodeInvalid, loc, "%s has text that is not valid UTF-8: %q", what, v)
			return
		}
	}
}

func (b *blocker) object(c *Context, o *Object, files map[string]string) {
	loc := objLoc(c, o)
	switch k := Kebab(o.Name); {
	case b.name(loc, "an object in "+c.Name, o.Name):
	case IsReservedObjectName(o.Name):
		b.add(CodeReservedName, loc, "the object name %q is reserved: it would read as a field type", o.Name)
	case files[k] != "":
		b.dup(loc, "objects %s and %s in %s share the file %s", files[k], o.Name, c.Name, ObjectFile(c, o))
	default:
		files[k] = o.Name
	}
	b.long(loc, "the aggregate of object "+Clip(o.Name), o.Aggregate)
	b.text(loc, "object "+o.Name, append([]string{o.Name, o.Kind, o.Aggregate, o.Description, o.Schema}, o.Requirements...)...)
	seen := map[string]bool{}
	for _, f := range o.Fields {
		floc := fieldLoc(c, o, f)
		switch {
		case b.name(floc, "a field of "+o.Name, f.Name):
		case seen[f.Name]:
			b.dup(floc, "%s has two fields named %s", o.Name, f.Name)
		}
		seen[f.Name] = true
		b.text(floc, "field "+o.Name+"."+f.Name, append([]string{f.Name, f.Type, f.Description, f.Schema, f.Pattern, f.Format}, f.Enum...)...)
		if len(f.Pattern) > MaxPatternLen {
			b.add(CodeInvalid, floc, "the pattern of %s.%s is %d bytes long; a pattern has at most %d", o.Name, f.Name, len(f.Pattern), MaxPatternLen)
		}
		if len(f.Format) > MaxNameLen {
			b.add(CodeInvalid, floc, "the format of %s.%s is %d bytes long; a format has at most %d", o.Name, f.Name, len(f.Format), MaxNameLen)
		}
	}
}

func (v *validator) checkProject() {
	loc := location(orFile(v.p.Pos, ProjectFile), "project")
	if v.p.Name == "" {
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the project has no name")
	}
	switch ns := v.p.Namespace; {
	case ns == "":
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the project has no namespace (the URI authority, e.g. com.example.checkout)")
	case !IsNamespace(ns):
		v.add(CodeInvalid, contract.SeverityError, loc, "", "the namespace %q must be reverse-DNS style, like com.example.checkout: two or more dot-separated labels of letters, digits and hyphens", ns)
	}
}

// IsNamespace reports whether ns is a reverse-DNS style namespace: two or
// more dot-separated labels of ASCII letters, digits and hyphens, none
// empty or starting or ending with a hyphen.
func IsNamespace(ns string) bool {
	labels := strings.Split(ns, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := range len(l) {
			c := l[i]
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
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
		loc := location(orFile(q.Pos, RequirementFile(v.p, q)), q.ID)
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
		case v.r.Context(c, rel.To) == c:
			v.add(CodeInvalid, contract.SeverityError, loc, "", "a context cannot relate to itself (%s -> %s)", c.Name, rel.To)
		case v.r.Context(c, rel.To) == nil:
			v.add(CodeUnknownContext, contract.SeverityError, loc, "domainforge context add "+textsafe.ShellQuote(rel.To)+"; the relation resolves once it exists",
				"%s relates to %s, which is not a context in this project", c.Name, rel.To)
		default:
			v.checkOtherSide(c, rel, loc)
		}
	}
}

// checkOtherSide compares a relation with the other context's relation
// back, when it declares one: the kind must agree and, for a kind with
// sides, the roles must be one upstream and one downstream. Declaring the
// other side is optional.
func (v *validator) checkOtherSide(c *Context, rel *Relation, loc string) {
	other := v.r.Context(c, rel.To)
	var back *Relation
	for _, r := range other.Relations {
		if v.r.Context(other, r.To) == c {
			back = r
		}
	}
	kinds := RelationKinds()
	if back == nil || c.Name > other.Name || !slices.Contains(kinds, rel.Kind) || !slices.Contains(kinds, back.Kind) {
		return // report each pair once, and a bad kind only as model.invalid
	}
	switch {
	case back.Kind != rel.Kind:
		v.add(CodeRelationMismatch, contract.SeverityWarning, loc, "domainforge context show "+textsafe.ShellQuote(other.Name),
			"%s calls its relation to %s %s, but %s calls it %s", c.Name, other.Name, rel.Kind, other.Name, back.Kind)
	case rel.Role != "" && rel.Role == back.Role && !slices.Contains([]string{"shared_kernel", "partnership", "separate_ways"}, rel.Kind):
		v.add(CodeRelationMismatch, contract.SeverityWarning, loc, "",
			"%s and %s both say they are %s in their %s relation; one side is upstream and the other downstream", c.Name, other.Name, rel.Role, rel.Kind)
	}
}

func (v *validator) checkFieldTypes(c *Context, o *Object) {
	for _, f := range o.Fields {
		loc := fieldLoc(c, o, f)
		if f.Type == "" {
			v.add(CodeUnknownType, contract.SeverityError, loc, "domainforge object field edit "+textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name)+" --type string",
				"%s.%s has no type", o.Name, f.Name)
			continue
		}
		t, err := ParseType(f.Type)
		if err != nil {
			v.add(CodeInvalidType, contract.SeverityError, loc, "", "%s.%s: %v", o.Name, f.Name, err)
			continue
		}
		if t.Primitive != "" {
			continue
		}
		if t.Import != "" {
			v.checkImportedType(c, o, f, t)
			continue
		}
		target := v.r.Object(o, t.Target())
		switch {
		case target == nil && t.Context != "" && v.r.ctxByName[t.Context] == nil:
			v.add(CodeUnknownContext, contract.SeverityError, loc,
				"domainforge context add "+textsafe.ShellQuote(t.Context)+", then domainforge object add "+textsafe.ShellQuote(t.Context+"."+t.Name)+" --kind <kind>; the type resolves once both exist",
				"%s.%s: type %s names the context %s, which does not exist", o.Name, f.Name, f.Type, t.Context)
		case target == nil:
			home := t.Context
			if home == "" {
				home = c.Name
			}
			hint := "domainforge object add " + textsafe.ShellQuote(home+"."+t.Name) + " --kind <kind>; the type resolves once it exists"
			alt := v.elsewhere(c, t)
			if alt != "" {
				hint = "domainforge object field edit " + textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name) + " --type " +
					textsafe.ShellQuote(FieldType{List: t.List, Ref: t.Ref, Context: v.elsewhereContext(c, t), Name: t.Name}.String())
			} else if near, ok := v.nearType(home, t); ok {
				alt = " (did you mean " + near.String() + "?)"
				hint = "domainforge object field edit " + textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name) + " --type " + textsafe.ShellQuote(near.String())
			}
			v.add(CodeUnknownType, contract.SeverityError, loc, hint, "%s.%s: type %s is neither a primitive nor an object in %s%s",
				o.Name, f.Name, f.Type, c.Name, alt)
		case !t.Ref && o.Kind == KindAggregate && target.Kind == KindAggregate:
			v.add(CodeAggregateByValue, contract.SeverityWarning, loc, "", "%s.%s embeds the aggregate %s; reference it by identity instead (type: %s)",
				o.Name, f.Name, target.Name, FieldType{List: t.List, Ref: true, Context: t.Context, Name: t.Name})
		}
	}
}

// nearType is the type a typo'd one probably meant (docs/project-format.md,
// Hints): the nearest primitive (not for a ref) or object of the context
// the type names, by model.Nearest, keeping list, ref and the context as
// written.
func (v *validator) nearType(home string, t FieldType) (FieldType, bool) {
	var cands []string
	if !t.Ref && t.Context == "" {
		cands = append(cands, Primitives()...)
	}
	nPrim := len(cands)
	if hc := v.r.ctxByName[home]; hc != nil {
		names := make([]string, 0, len(hc.Objects))
		for _, ob := range hc.Objects {
			names = append(names, ob.Name)
		}
		slices.Sort(names)
		cands = append(cands, names...)
	}
	best := Nearest(t.Name, cands)
	if best == "" {
		return FieldType{}, false
	}
	if i := slices.Index(cands, best); i < nPrim {
		return FieldType{List: t.List, Primitive: best}, true
	}
	return FieldType{List: t.List, Ref: t.Ref, Context: t.Context, Name: best}, true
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

// elsewhereContext is the context elsewhere found the type in.
func (v *validator) elsewhereContext(from *Context, t FieldType) string {
	for _, c := range v.p.Contexts {
		if c != from && v.r.objByName[c][t.Name] != nil {
			return c.Name
		}
	}
	return ""
}

func (v *validator) checkDDD(c *Context, o *Object) {
	loc := objLoc(c, o)
	if o.Kind == KindEntity {
		root := "<Root>"
		var roots []string
		for _, x := range c.Objects {
			if x.Kind == KindAggregate {
				roots = append(roots, x.Name)
			}
		}
		if len(roots) == 1 {
			root = roots[0]
		}
		ref := textsafe.ShellQuote(c.Name + "." + o.Name)
		if len(roots) == 1 {
			root = textsafe.ShellQuote(root)
		}
		hint := "domainforge object edit " + ref + " --aggregate " + root + " (or --kind aggregate if it is a root itself)"
		switch t := v.r.Object(o, o.Aggregate); {
		case IsQualifiedImport(o.Aggregate):
			// import.not_importable (checkImportPositions)
		case o.Aggregate == "":
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, hint, "the entity %s has no aggregate: set aggregate: to the aggregate that owns it", o.Name)
		case t == nil:
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, hint, "the entity %s names the aggregate %s, which is not an object in %s", o.Name, o.Aggregate, c.Name)
		case v.r.ContextOf(t) != c:
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc, hint, "the entity %s names %s as its aggregate, which is in %s; an entity belongs to an aggregate in its own context", o.Name, o.Aggregate, v.r.ContextOf(t).Name)
		case t.Kind != KindAggregate:
			v.add(CodeEntityWithoutAggregate, contract.SeverityWarning, loc,
				"domainforge object edit "+textsafe.ShellQuote(c.Name+"."+t.Name)+" --kind aggregate (or point "+o.Name+" at another aggregate)",
				"the entity %s names %s as its aggregate, but %s is a %s", o.Name, o.Aggregate, t.Name, t.Kind)
		}
	}
	if ids := identityFields(o); len(ids) > 1 && o.Kind != KindValueObject {
		v.add(CodeMultipleIdentity, contract.SeverityWarning, fieldLoc(c, o, ids[1]), "",
			"%s has %d identity fields (%s); composite identity is not modelled, so a ref to it holds the first, %s", o.Name, len(ids), identityNames(ids), ids[0].Name)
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
		if v.importLink(objLoc(c, o), o.Name, id) {
			continue
		}
		if v.r.Requirement(id) == nil {
			v.add(CodeReqUnknown, contract.SeverityError, objLoc(c, o),
				"add "+id+" (apply requirements: [{id: "+id+", title: …}]), or domainforge req unlink "+id+" "+textsafe.ShellQuote(c.Name+"."+o.Name),
				"%s links %s, which is not in %s", o.Name, id, RequirementsWhere(v.p))
		}
	}
}

func (v *validator) checkGlossary() {
	forbidden := map[string]string{} // lower-case forbidden word -> its term
	known := v.importTerms()         // lower-case term names and synonyms (imported ones too)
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

// SchemaMappings lists the schema: mappings p uses, as written, each once,
// in model order: what a SchemaLookup will be asked about.
func SchemaMappings(p *Project) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			add(o.Schema)
			for _, f := range o.Fields {
				add(f.Schema)
			}
		}
	}
	return out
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
		hint := v.opts.SchemaHint
		if hint == "" {
			hint = "domainforge db pull"
		}
		v.add(CodeSchemaUnchecked, contract.SeverityWarning, "", hint,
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

// Oversized reports whether any name, ID or reference in p is longer than
// MaxNameLen, or a field's pattern longer than MaxPatternLen. It is cheap,
// so a write can refuse such a model (see BlockingProblems) before the
// work that grows with the names: identities, URIs, resolution, plans.
func Oversized(p *Project) bool {
	for _, t := range p.Glossary {
		if tooLong(t.Name) {
			return true
		}
	}
	for _, q := range p.Requirements {
		if tooLong(q.ID) {
			return true
		}
	}
	return slices.ContainsFunc(p.Contexts, oversizedContext)
}

func tooLong(names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return len(n) > MaxNameLen })
}

func refsTooLong(refs ...string) bool { return slices.ContainsFunc(refs, RefTooLong) }

// startTooLong reports an instance start (State or Machine/State) with a
// part over the name limit.
func startTooLong(start string) bool { return tooLong(strings.Split(start, "/")...) }

func oversizedContext(c *Context) bool {
	if tooLong(c.Name) || slices.ContainsFunc(c.Relations, func(r *Relation) bool { return RefTooLong(r.To) }) {
		return true
	}
	return slices.ContainsFunc(c.Objects, oversizedObject) || slices.ContainsFunc(c.Flows, oversizedFlow)
}

func oversizedFlow(f *Flow) bool {
	if tooLong(f.Name) {
		return true
	}
	for _, in := range f.Instances {
		if tooLong(in.Name) || refsTooLong(in.Aggregate) || startTooLong(in.Start) {
			return true
		}
	}
	for _, it := range f.Interruptions {
		if RefTooLong(it.Event) {
			return true
		}
	}
	for _, s := range f.Steps {
		if tooLong(s.Command, s.Instance) || refsTooLong(s.Aggregate, s.Event) {
			return true
		}
		for _, fl := range s.Failures {
			if RefTooLong(fl.Event) {
				return true
			}
		}
	}
	return false
}

func oversizedObject(o *Object) bool {
	if tooLong(o.Name) || refsTooLong(o.Aggregate) {
		return true
	}
	for _, f := range o.Fields {
		if tooLong(f.Name, f.Format) || len(f.Pattern) > MaxPatternLen {
			return true
		}
	}
	for _, m := range o.Machines {
		if tooLong(m.Name) {
			return true
		}
		for _, s := range m.States {
			if tooLong(s.Name) {
				return true
			}
		}
		for _, t := range m.Transitions {
			if refsTooLong(t.From, t.To, t.Event, t.Command) {
				return true
			}
		}
	}
	for _, r := range o.Rules {
		if tooLong(r.ID) {
			return true
		}
	}
	return false
}

// BlockingProblems returns the structural problems Validate starts with:
// names, files and meta keys, and text that is not UTF-8. It does not
// resolve references or run expressions.
func BlockingProblems(p *Project) []contract.Problem {
	return AnnotateURIs(p, blockingProblems(p))
}

func identityFields(o *Object) []*Field {
	var out []*Field
	for _, f := range o.Fields {
		if f.Identity {
			out = append(out, f)
		}
	}
	return out
}

func identityNames(fs []*Field) string {
	var n []string
	for _, f := range fs {
		n = append(n, f.Name)
	}
	return strings.Join(n, ", ")
}
