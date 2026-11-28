package model

import (
	"fmt"
	"regexp"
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
	// The form each reference needs from where it is written now.
	formFrom := func(c *Context, written map[string]*Object, self bool) map[string]string {
		renames := map[string]string{}
		for w, t := range written {
			if t != o && !self {
				continue
			}
			now := t.Name
			if tc := contextOf(p, t); tc != c {
				now = tc.Name + "." + t.Name
			}
			if now != w {
				renames[w] = now
			}
		}
		return renames
	}
	for _, c := range p.Contexts {
		for _, x := range c.Objects {
			renameInObject(x, formFrom(c, refs.objs[x], x == o))
		}
		for _, f := range c.Flows {
			renameInFlow(f, formFrom(c, refs.flows[f], false))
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
		for _, f := range c.Flows {
			drop(f.Refs)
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
	drop := func(ids *[]string) bool {
		if !slices.Contains(*ids, q.ID) {
			return false
		}
		*ids = slices.DeleteFunc(*ids, func(id string) bool { return id == q.ID })
		return true
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if drop(&o.Requirements) {
				unlinked = append(unlinked, o)
			}
			for _, r := range o.Rules {
				drop(&r.Requirements)
			}
		}
		for _, f := range c.Flows {
			drop(&f.Requirements)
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
	is := func(t *Object) bool { return t == o }
	out := referencesWhere(p, is, is)
	return append(out, flowReferences(p, Resolve(p), is, func(*Flow) bool { return false })...)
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
	out = append(out, referencesWhere(p, inC, inC)...)
	return append(out, flowReferences(p, r, inC, func(f *Flow) bool { return r.ContextOfFlow(f) == c })...)
}

// referencesWhere lists references whose target matches, skipping
// referring objects that skip says to.
func referencesWhere(p *Project, target, skip func(*Object) bool) []Reference {
	r := Resolve(p)
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if !skip(o) {
				out = append(out, objectReferences(p, r, c, o, target)...)
			}
		}
	}
	return out
}

// objectReferences lists what o names that target matches: its aggregate,
// its field types and its transitions' events.
func objectReferences(p *Project, r *Resolution, c *Context, o *Object, target func(*Object) bool) []Reference {
	var out []Reference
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
	for _, m := range o.Machines {
		for _, tr := range m.Transitions {
			if t := r.Object(o, tr.Event); tr.Event != "" && t != nil && target(t) {
				out = append(out, Reference{From: "transition " + c.Name + "." + MachineRef(o, m) + "/" + tr.Key(), To: objectLabel(r, t),
					Text: "event: " + tr.Event, URI: TransitionURI(p, c, o, m, tr)})
			}
		}
	}
	return out
}

// flowReferences lists the steps that name a matching object, in flows
// skip does not skip.
func flowReferences(p *Project, r *Resolution, target func(*Object) bool, skip func(*Flow) bool) []Reference {
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			if !skip(f) {
				out = append(out, flowRefs(p, r, c, f, target)...)
			}
		}
	}
	return out
}

// flowRefs lists what of one flow names a matching object: its instances'
// aggregates, its interruptions' events, then its steps'.
func flowRefs(p *Project, r *Resolution, c *Context, f *Flow, target func(*Object) bool) []Reference {
	var out []Reference
	hit := func(name string) *Object {
		if name == "" {
			return nil
		}
		if t := r.FlowObject(f, name); t != nil && target(t) {
			return t
		}
		return nil
	}
	fref := c.Name + "." + f.Name
	for _, in := range f.Instances {
		if t := hit(in.Aggregate); t != nil {
			out = append(out, Reference{From: "instance " + fref + "/" + in.Name, To: objectLabel(r, t),
				Text: "aggregate: " + in.Aggregate, URI: FlowURI(p, c, f)})
		}
	}
	for i, it := range f.Interruptions {
		if t := hit(it.Event); t != nil {
			out = append(out, Reference{From: fmt.Sprintf("interruption %d (%s) of flow %s", i+1, Clip(it.When), fref), To: objectLabel(r, t),
				Text: "interruption event: " + it.Event, URI: FlowURI(p, c, f)})
		}
	}
	for _, s := range f.Steps {
		names := []struct{ what, name string }{{"aggregate: ", s.Aggregate}, {"event: ", s.Event}}
		for _, fl := range s.Failures {
			names = append(names, struct{ what, name string }{"failure event: ", fl.Event})
		}
		for _, n := range names {
			if t := hit(n.name); t != nil {
				out = append(out, Reference{From: "step " + fref + "/" + s.Command, To: objectLabel(r, t),
					Text: n.what + n.name, URI: StepURI(p, c, f, s)})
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

// RequirementLinks lists the objects, rules and flows that link
// requirement id.
func RequirementLinks(p *Project, id string) []Reference {
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if slices.Contains(o.Requirements, id) {
				out = append(out, Reference{From: "object " + c.Name + "." + o.Name, To: "requirement " + id, Text: id, URI: ObjectURI(p, c, o)})
			}
			for _, r := range o.Rules {
				if slices.Contains(r.Requirements, id) {
					out = append(out, Reference{From: "rule " + r.ID, To: "requirement " + id, Text: id, URI: RuleURI(p, c, o, r)})
				}
			}
		}
		for _, f := range c.Flows {
			if slices.Contains(f.Requirements, id) {
				out = append(out, Reference{From: "flow " + c.Name + "." + f.Name, To: "requirement " + id, Text: id, URI: FlowURI(p, c, f)})
			}
		}
	}
	return out
}

// Located is an element found by its identity: Kind says which pointers
// are set (a field has its context and object too, a state its machine).
type Located struct {
	Kind       string // context, object, field, term, machine, state, transition, rule, flow or step
	Context    *Context
	Object     *Object
	Field      *Field
	Term       *Term
	Machine    *Machine
	State      *State
	Transition *Transition
	Rule       *Rule
	Flow       *Flow
	Step       *Step
}

// Locate finds the element whose identity is frag (a ULID), of any kind;
// ok is false when none has it.
func Locate(p *Project, frag string) (Located, bool) {
	if frag == "" {
		return Located{}, false
	}
	cs := claims(p)
	lost := losers(cs) // a copy's element is not the one its identity names
	for _, c := range cs {
		if *c.id == frag && c.what != "the project" && !lostID(lost, c.id) {
			return located(c.ref), true
		}
	}
	return Located{}, false
}

func located(e element) Located {
	l := Located{Context: e.ctx, Object: e.obj, Field: e.field, Term: e.term}
	switch s := e.sub.(type) {
	case *Machine:
		l.Kind, l.Machine = "machine", s
	case *State:
		l.Kind, l.State = "state", s
		l.Machine = machineHolding(e.obj, func(m *Machine) bool { return containsPtr(m.States, s) })
	case *Transition:
		l.Kind, l.Transition = "transition", s
		l.Machine = machineHolding(e.obj, func(m *Machine) bool { return containsPtr(m.Transitions, s) })
	case *Rule:
		l.Kind, l.Rule = "rule", s
	case *Flow:
		l.Kind, l.Flow = "flow", s
	case *Step:
		l.Kind, l.Step = "step", s
		for _, f := range e.ctx.Flows {
			if containsPtr(f.Steps, s) {
				l.Flow = f
			}
		}
	default:
		switch {
		case e.term != nil:
			l.Kind = "term"
		case e.field != nil:
			l.Kind = "field"
		case e.obj != nil:
			l.Kind = "object"
		default:
			l.Kind = "context"
		}
	}
	return l
}

func machineHolding(o *Object, holds func(*Machine) bool) *Machine {
	for _, m := range o.Machines {
		if holds(m) {
			return m
		}
	}
	return nil
}

// RemoveMachine removes a machine of o, with its states and transitions.
func RemoveMachine(o *Object, m *Machine) error {
	if !containsPtr(o.Machines, m) {
		return notFound("machine " + MachineRef(o, m))
	}
	o.Machines = slices.DeleteFunc(o.Machines, func(x *Machine) bool { return x == m })
	return nil
}

// RemoveState removes a state of m. Transitions from or to it stay, and
// validation reports them (machine.unknown_state).
func RemoveState(m *Machine, s *State) error {
	if !containsPtr(m.States, s) {
		return notFound("state " + s.Name)
	}
	m.States = slices.DeleteFunc(m.States, func(x *State) bool { return x == s })
	return nil
}

// RemoveTransition removes a transition of m.
func RemoveTransition(m *Machine, t *Transition) error {
	if !containsPtr(m.Transitions, t) {
		return notFound("transition " + t.Key())
	}
	m.Transitions = slices.DeleteFunc(m.Transitions, func(x *Transition) bool { return x == t })
	return nil
}

// RemoveRule removes a rule of o.
func RemoveRule(o *Object, r *Rule) error {
	if !containsPtr(o.Rules, r) {
		return notFound("rule " + r.ID)
	}
	o.Rules = slices.DeleteFunc(o.Rules, func(x *Rule) bool { return x == r })
	return nil
}

// RemoveFlow removes a flow of c.
func RemoveFlow(c *Context, f *Flow) error {
	if !containsPtr(c.Flows, f) {
		return notFound("flow " + f.Name)
	}
	c.Flows = slices.DeleteFunc(c.Flows, func(x *Flow) bool { return x == f })
	return nil
}

// RemoveStep removes a step of f.
func RemoveStep(f *Flow, s *Step) error {
	if !containsPtr(f.Steps, s) {
		return notFound("step " + s.Command)
	}
	f.Steps = slices.DeleteFunc(f.Steps, func(x *Step) bool { return x == s })
	return nil
}

// TransitionsWith lists the transitions of m from or to state s.
func TransitionsWith(m *Machine, s *State) []*Transition {
	var out []*Transition
	for _, t := range m.Transitions {
		if t.From == s.Name || t.To == s.Name {
			out = append(out, t)
		}
	}
	return out
}

// Reader is a rule or a guard whose expression may read a field.
type Reader struct {
	Context    *Context
	Object     *Object
	Rule       *Rule       // a rule, or
	Machine    *Machine    // the machine and
	Transition *Transition // transition of a guard
}

// ExpressionReaders lists the rules and guards whose expressions mention
// the field name of o, wherever they are: o's own; those of objects that
// embed o (Order's rules read total.amount, a Money field); and guards of
// transitions o fires as an event (event.amount). A textual match, so it
// may list a rule that names a variable of that name; renaming or removing
// the field leaves them for validation to report.
func ExpressionReaders(p *Project, o *Object, name string) []Reader {
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_])`)
	r := Resolve(p)
	var out []Reader
	for _, c := range p.Contexts {
		for _, x := range c.Objects {
			out = append(out, readersIn(r, re, name, c, x, o)...)
		}
	}
	return out
}

// readersIn lists x's rules and guards that may read a field of o.
func readersIn(r *Resolution, re *regexp.Regexp, name string, c *Context, x, o *Object) []Reader {
	var out []Reader
	embeds := x == o || embedsObject(r, x, o)
	if embeds {
		for _, rl := range x.Rules {
			if re.MatchString(rl.Expression) {
				out = append(out, Reader{Context: c, Object: x, Rule: rl})
			}
		}
	}
	for _, m := range x.Machines {
		for _, t := range m.Transitions {
			fired := t.Event != "" && r.Object(x, t.Event) == o
			reads := re.MatchString(t.Guard)
			for f, e := range t.Effects {
				// An effect on the field (its key) is the field's own.
				reads = reads || re.MatchString(e) || (x == o && f == name)
			}
			if (embeds || fired) && reads {
				out = append(out, Reader{Context: c, Object: x, Machine: m, Transition: t})
			}
		}
	}
	return out
}

// WithUsers lists the flows with an instance of o whose with: sets the
// field name.
func WithUsers(p *Project, o *Object, name string) []*Flow {
	r := Resolve(p)
	var out []*Flow
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			for _, in := range f.Instances {
				if _, ok := in.With[name]; ok && r.FlowObject(f, in.Aggregate) == o {
					out = append(out, f)
					break
				}
			}
		}
	}
	return out
}

// embedsObject reports whether one of x's fields embeds o (by value, or a
// list of it): its expressions can reach o's fields.
func embedsObject(r *Resolution, x, o *Object) bool {
	for _, f := range x.Fields {
		if t, err := ParseType(f.Type); err == nil && !t.Ref && t.Primitive == "" && r.Object(x, t.Target()) == o {
			return true
		}
	}
	return false
}

// FieldLocation is where validation locates a problem about field f of o:
// its file and line, then the element (Order.total).
func FieldLocation(c *Context, o *Object, f *Field) string { return fieldLoc(c, o, f) }

// ObjectLocation is where validation locates a problem about object o.
func ObjectLocation(c *Context, o *Object) string { return objLoc(c, o) }

// RuleLocation is where validation locates a problem about rule r of o.
func RuleLocation(c *Context, o *Object, r *Rule) string { return ruleLoc(c, o, r) }
