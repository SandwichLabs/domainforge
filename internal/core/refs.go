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
//	Ordering.Order#lifecycle    a state machine of an object (machine:Ordering.Order#lifecycle)
//	Ordering.Order#lifecycle/Draft
//	                            a state of a machine
//	Ordering.Order#lifecycle/Draft:OrderPlaced:Placed
//	                            a transition, From:Event:To; From:To or From:Event when that is unique
//	R-001, rule:R-001           a rule of an object
//	Ordering.PlaceOrder         a flow (flow:Ordering.PlaceOrder; a bare PlaceOrder if unique)
//	Ordering.PlaceOrder/PlaceOrder
//	                            a step of a flow, named by its command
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
	KindMachine     = "machine"
	KindState       = "state"
	KindTransition  = "transition"
	KindRule        = "rule"
	KindFlow        = "flow"
	KindStep        = "step"
)

// ElementKinds lists the kinds, in the order candidates are listed.
func ElementKinds() []string {
	return []string{KindContext, KindObject, KindField, KindTerm, KindRequirement, KindRelation,
		KindMachine, KindState, KindTransition, KindRule, KindFlow, KindStep}
}

// element is a resolved reference.
type element struct {
	kind  string
	ctx   *model.Context
	obj   *model.Object
	fld   *model.Field
	term  *model.Term
	req   *model.Requirement
	rel   *model.Relation
	mach  *model.Machine
	state *model.State
	tr    *model.Transition
	rule  *model.Rule
	flow  *model.Flow
	step  *model.Step
}

// Labels of the behaviour elements, as apply and the edit commands write
// them.
func machineRef(c *model.Context, o *model.Object, m *model.Machine) string {
	return c.Name + "." + model.MachineRef(o, m)
}
func flowRef(c *model.Context, f *model.Flow) string { return c.Name + "." + f.Name }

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
	case KindMachine:
		return "machine " + machineRef(e.ctx, e.obj, e.mach)
	case KindState:
		return "state " + machineRef(e.ctx, e.obj, e.mach) + "/" + e.state.Name
	case KindTransition:
		return "transition " + machineRef(e.ctx, e.obj, e.mach) + "/" + e.tr.Key()
	case KindRule:
		return "rule " + e.rule.ID
	case KindFlow:
		return "flow " + flowRef(e.ctx, e.flow)
	case KindStep:
		return "step " + flowRef(e.ctx, e.flow) + "/" + e.step.Command
	default:
		return relLabel(e.ctx, e.rel.To)
	}
}

// name is the element's reference without its kind: what the commands take.
func (e element) name() string { return strings.TrimPrefix(e.label(), e.kind+" ") }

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
	case KindMachine:
		return model.MachineURI(p, e.ctx, e.obj, e.mach)
	case KindState:
		return model.StateURI(p, e.ctx, e.obj, e.mach, e.state)
	case KindTransition:
		return model.TransitionURI(p, e.ctx, e.obj, e.mach, e.tr)
	case KindRule:
		return model.RuleURI(p, e.ctx, e.obj, e.rule)
	case KindFlow:
		return model.FlowURI(p, e.ctx, e.flow)
	case KindStep:
		return model.StepURI(p, e.ctx, e.flow, e.step)
	}
	return ""
}

// resolve finds what ref names, narrowed to kind when it is not empty.
func resolve(p *model.Project, ref, kind string) (element, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return element{}, usage(CodeBadReference, "a reference is required: Context, Context.Object, Context.Object.field, a term, REQ-nnn, Context.Object#machine[/State], R-nnn, Context.Flow[/Command] or a meta URI", "")
	}
	if kind != "" && !slices.Contains(ElementKinds(), kind) {
		return element{}, usage(CodeBadValue, fmt.Sprintf("kind %q is not one of %s", kind, strings.Join(ElementKinds(), ", ")), "")
	}
	if imp := declaredImport(p, ref); imp != nil {
		// An imported element (or a name into an import): the read
		// commands resolve it through resolveRead; every other command
		// refuses it, loaded or not. A local element of that name (a term
		// written by hand, Lib:Foo) is the one meant unless the import
		// really holds the name too.
		local := byName(p, ref, kind)
		switch held := importHolds(p, imp, ref, kind); {
		case len(local) > 0 && held:
			return element{}, ambiguousWithImport(ref, imp, local[0])
		case len(local) == 0:
			return element{}, usage(model.CodeImportReadOnly,
				fmt.Sprintf("%s is an element of the import %s, which is read-only here: change it in its own project", ref, imp.Name), "")
		}
	}
	var found []element
	switch {
	case strings.HasPrefix(ref, model.URIScheme):
		found = byURI(p, ref)
	case strings.HasPrefix(ref, "rule:"):
		found = rulesNamed(p, strings.TrimPrefix(ref, "rule:"))
	case strings.HasPrefix(ref, "flow:"):
		found = flowsNamed(p, strings.TrimPrefix(ref, "flow:"))
	case strings.HasPrefix(ref, "machine:"):
		found = machinesNamed(p, machineDefault(strings.TrimPrefix(ref, "machine:")))
	default:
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
		if e.kind == KindRule {
			// Two objects with one rule ID (a copied file): say whose, and
			// how to name each.
			labels[i] += " of " + objRef(e.ctx, e.obj) + " (" + e.uri(p) + ")"
		}
	}
	hint := ""
	if found[0].kind == KindRule && found[1].kind == KindRule {
		hint = "name it by its meta URI"
	} else if kind == "" && found[0].kind != found[1].kind {
		hint = "add --kind " + found[0].kind
	} else if found[0].ctx != nil {
		hint = "qualify it: " + strings.TrimPrefix(labels[0], found[0].kind+" ")
	}
	return element{}, usage(CodeAmbiguous,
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
	case KindMachine, KindState, KindTransition:
		return "domainforge machine list"
	case KindRule:
		return "domainforge rule list"
	case KindFlow, KindStep:
		return "domainforge flow list"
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
	parts := strings.Split(path, "/")
	marked := func(i int, marker string) bool { return len(parts) > i && strings.HasPrefix(parts[i], marker) }
	shapeOK := func(e element) bool {
		switch e.kind {
		case KindTerm:
			return inGlossary
		case KindContext:
			return segments == 1 && !inGlossary
		case KindObject:
			return segments == 2 && !inGlossary && !marked(1, "flow:")
		case KindField:
			return segments == 3 && !marked(1, "flow:") && !marked(2, "machine:") && !marked(2, "rule:")
		case KindMachine:
			return segments == 3 && marked(2, "machine:")
		case KindState, KindTransition:
			return segments == 4 && marked(2, "machine:")
		case KindRule:
			return segments == 3 && marked(2, "rule:")
		case KindFlow:
			return segments == 2 && marked(1, "flow:")
		case KindStep:
			return segments == 3 && marked(1, "flow:")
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
	l, ok := model.Locate(p, frag)
	if !ok {
		return nil
	}
	return []element{{kind: l.Kind, ctx: l.Context, obj: l.Object, fld: l.Field, term: l.Term,
		mach: l.Machine, state: l.State, tr: l.Transition, rule: l.Rule, flow: l.Flow, step: l.Step}}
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
	if strings.Contains(ref, "#") {
		out = append(out, machinesNamed(p, ref)...)
	}
	if model.IsRuleID(strings.ToUpper(ref)) {
		out = append(out, rulesNamed(p, ref)...)
	}
	return append(out, flowsNamed(p, ref)...)
}

// machinesNamed: Object#machine, then /State or /From:Event:To (or a
// unique From:To or From:Event).
func machinesNamed(p *model.Project, ref string) []element {
	objPart, rest, ok := strings.Cut(ref, "#")
	if !ok {
		return nil
	}
	name, sub, hasSub := strings.Cut(rest, "/")
	if name == "" {
		name = model.DefaultMachineName
	}
	var out []element
	for _, oe := range objectsNamed(p, strings.TrimSpace(objPart)) {
		m := model.MachineNamed(oe.obj, strings.TrimSpace(name))
		if m == nil {
			continue
		}
		e := element{kind: KindMachine, ctx: oe.ctx, obj: oe.obj, mach: m}
		switch {
		case !hasSub:
			out = append(out, e)
		case !strings.Contains(sub, ":"):
			if s := model.StateNamed(m, strings.TrimSpace(sub)); s != nil {
				e.kind, e.state = KindState, s
				out = append(out, e)
			}
		default:
			for _, t := range transitionsMatching(m, strings.ReplaceAll(sub, " ", "")) {
				e.kind, e.tr = KindTransition, t
				out = append(out, e)
			}
		}
	}
	return out
}

// transitionsMatching finds From:Event:To exactly, else the transitions
// whose From:To or From:Event it is.
func transitionsMatching(m *model.Machine, key string) []*model.Transition {
	if t := model.TransitionKeyed(m, key); t != nil {
		return []*model.Transition{t}
	}
	parts := strings.Split(key, ":")
	if len(parts) != 2 {
		return nil
	}
	var out []*model.Transition
	for _, t := range m.Transitions {
		if t.From == parts[0] && (t.To == parts[1] || t.Event == parts[1]) {
			out = append(out, t)
		}
	}
	return out
}

// rulesNamed: R-001 (two objects may have one, after a copy).
func rulesNamed(p *model.Project, id string) []element {
	id = strings.ToUpper(strings.TrimSpace(id))
	var out []element
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if r.ID == id {
					out = append(out, element{kind: KindRule, ctx: c, obj: o, rule: r})
				}
			}
		}
	}
	return out
}

// flowsNamed: Context.Flow or a bare Flow (in any context), then /Command
// for a step.
func flowsNamed(p *model.Project, ref string) []element {
	flowPart, cmd, hasStep := strings.Cut(ref, "/")
	ctxName, name, qualified := strings.Cut(strings.TrimSpace(flowPart), ".")
	if !qualified {
		ctxName, name = "", ctxName
	}
	var out []element
	for _, c := range p.Contexts {
		if qualified && c.Name != ctxName {
			continue
		}
		f := model.FlowNamed(c, name)
		if f == nil {
			continue
		}
		e := element{kind: KindFlow, ctx: c, flow: f}
		if hasStep {
			s := model.StepNamed(f, strings.TrimSpace(cmd))
			if s == nil {
				continue
			}
			e.kind, e.step = KindStep, s
		}
		out = append(out, e)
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
	if q, err, ok := externalIDRequirement(p, strings.TrimSpace(ref)); ok {
		return q, err
	}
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
		r.Paths = []string{model.TermFile(p, e.term)}
	case KindRequirement:
		r.Paths = []string{model.RequirementFile(p, e.req)}
	case KindMachine, KindState, KindTransition, KindRule:
		r.Paths = []string{model.ObjectFile(e.ctx, e.obj)}
	case KindFlow, KindStep:
		r.Paths = []string{model.FlowFile(e.ctx, e.flow)}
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
		if l, ok := model.Locate(p, model.Fragment(r.URI)); ok {
			switch {
			case l.Flow != nil:
				er.Paths = []string{model.FlowFile(l.Context, l.Flow)}
			case l.Object != nil:
				er.Paths = []string{model.ObjectFile(l.Context, l.Object)}
			default:
				er.Paths = []string{model.ContextFile(l.Context)}
			}
		}
		out = append(out, er)
	}
	return out
}

// relRef is a relation as EditOut reports it (also once removed).
func relRef(c *model.Context, to string) ElementRef {
	return ElementRef{Kind: KindRelation, Label: relLabel(c, to), Paths: []string{model.ContextFile(c)}}
}

func findMachine(p *model.Project, ref string) (element, error) {
	return resolve(p, machineDefault(ref), KindMachine)
}

// machineDefault reads a bare Context.Object as its lifecycle machine.
func machineDefault(ref string) string {
	ref = strings.TrimSpace(ref)
	if !strings.Contains(ref, "#") && !strings.HasPrefix(ref, model.URIScheme) {
		return ref + "#" + model.DefaultMachineName
	}
	return ref
}

func findFlow(p *model.Project, ref string) (element, error) { return resolve(p, ref, KindFlow) }

func findRule(p *model.Project, ref string) (element, error) { return resolve(p, ref, KindRule) }

// declaredImport is the import a reference's qualifier names (Import:…),
// or nil when it has none or the project declares no such import.
func declaredImport(p *model.Project, ref string) *model.Import {
	if strings.HasPrefix(ref, model.URIScheme) {
		return nil
	}
	name, _, ok := model.SplitImport(ref)
	if !ok {
		return nil
	}
	return p.ImportNamed(name)
}

// resolveImported resolves Import:rest in the import's own project, which
// must be loaded (else the import's problem, exit 3). Its element has the
// imported project's contexts and objects.
func resolveImported(p *model.Project, imp *model.Import, ref, kind string) (element, error) {
	if !imp.Loaded() {
		pr := contract.Problem{Code: model.CodeImportUnavailable, Severity: contract.SeverityError,
			Message: ref + " names the import " + imp.Name + ", which does not load here"}
		if imp.Problem != nil {
			pr = *imp.Problem
			pr.Severity = contract.SeverityError
		}
		return element{}, contract.Problems(contract.ExitNotFound, []contract.Problem{pr})
	}
	_, rest, _ := model.SplitImport(ref)
	if kind == "" && !strings.Contains(rest, ".") && !model.IsRequirementID(rest) {
		kind = KindTerm // Import:Name is a term (an object is always Import:Context.Object)
	}
	e, err := resolve(imp.Project, rest, kind)
	if err != nil {
		if probs := contract.ProblemsOf(err); len(probs) > 0 && probs[0].Code == model.CodeNotFound {
			return element{}, contract.Fail(contract.ExitNotFound, model.CodeNotFound, ref+" is not in the import "+imp.Name, "domainforge export --import "+imp.Name)
		}
		return element{}, err
	}
	return e, nil
}

// resolveRead resolves a reference for a read-only command: an imported
// element too, returned with its import (nil for the project's own).
func resolveRead(d Deps, p *model.Project, ref, kind string) (element, *model.Import, error) {
	ref = strings.TrimSpace(ref)
	if imp := declaredImport(p, ref); imp != nil {
		// The model may not name it yet (just added): load it now.
		files, _ := needFiles(d)
		loadImports(d, p, files, []*model.Import{imp})
		local := byName(p, ref, kind)
		switch held := importHolds(p, imp, ref, kind); {
		case len(local) > 0 && held:
			return element{}, nil, ambiguousWithImport(ref, imp, local[0])
		case len(local) == 0:
			e, err := resolveImported(p, imp, ref, kind)
			return e, imp, err
		}
	}
	e, err := resolve(p, ref, kind)
	return e, nil, err
}

// importHolds reports whether a loaded import really holds what ref names.
func importHolds(p *model.Project, imp *model.Import, ref, kind string) bool {
	if !imp.Loaded() {
		return false
	}
	_, err := resolveImported(p, imp, ref, kind)
	return err == nil
}

func ambiguousWithImport(ref string, imp *model.Import, local element) error {
	return usage(CodeAmbiguous, fmt.Sprintf("%q names an element of the import %s and the local %s", ref, imp.Name, local.label()),
		"rename the local "+local.kind)
}
