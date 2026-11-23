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

// RenameField renames a field of o. A machine bound to it follows; rule
// and guard expressions are not rewritten (validation reports them as
// rule.type_error; see ExpressionReaders). meta.fields follows on the next
// write.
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
	if err := renameFieldKeys(p, c, o, f, name); err != nil {
		return err
	}
	for _, m := range o.Machines {
		if m.Field == f.Name {
			m.Field = name
		}
	}
	f.Name = name
	return nil
}

// renameFieldKeys renames the effect keys on o's transitions and the
// with: keys of o's instances from f's name to name, refusing first when a
// key of that name is already there (a hand-written one naming no field):
// renaming onto it would drop one of the two.
func renameFieldKeys(p *Project, c *Context, o *Object, f *Field, name string) error {
	r := Resolve(p)
	refuse := func(msg string) error { return renameRefused(CodeDuplicateName, fieldLoc(c, o, f), msg) }
	var trs []*Transition
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			if _, from := t.Effects[f.Name]; from {
				if _, onto := t.Effects[name]; onto {
					return refuse(fmt.Sprintf("transition %s already has an effect on %s; remove one first", t.Key(), name))
				}
				trs = append(trs, t)
			}
		}
	}
	var ins []*Instance
	for _, fl := range WithUsers(p, o, f.Name) {
		for _, in := range fl.Instances {
			if _, from := in.With[f.Name]; !from || r.FlowObject(fl, in.Aggregate) != o {
				continue
			}
			if _, onto := in.With[name]; onto {
				return refuse(fmt.Sprintf("instance %s of flow %s already starts with %s; remove one first", in.Name, fl.Name, name))
			}
			ins = append(ins, in)
		}
	}
	for _, t := range trs {
		t.Effects[name] = t.Effects[f.Name]
		delete(t.Effects, f.Name)
	}
	for _, in := range ins {
		in.With[name] = in.With[f.Name]
		delete(in.With, f.Name)
	}
	return nil
}

// RenameTerm renames a glossary term. Nothing refers to terms by name.
func RenameTerm(p *Project, t *Term, name string) error {
	if !containsPtr(p.Glossary, t) {
		return notFound("term " + t.Name)
	}
	loc := location(orFile(t.Pos, TermFile(p, t)), t.Name)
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
		return contract.Problems(contract.ExitInvalid, b.probs)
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
	r     *Resolution
	p     *Project
	objs  map[*Object]map[string]*Object   // referring object -> written name -> target
	flows map[*Flow]map[string]*Object     // referring flow -> written name -> target
	rels  map[*Context]map[string]*Context // context -> relation to: -> target
}

func snapshot(p *Project) *refSnapshot {
	s := &refSnapshot{r: Resolve(p), p: p, objs: map[*Object]map[string]*Object{}, flows: map[*Flow]map[string]*Object{}, rels: map[*Context]map[string]*Context{}}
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
		for _, f := range c.Flows {
			s.flows[f] = map[string]*Object{}
			for _, n := range flowNames(f) {
				if t := s.r.FlowObject(f, n.name); t != nil {
					s.flows[f][n.name] = t
				}
			}
		}
	}
	return s
}

// keepForm is how a reference written as written names t after a rename:
// qualified when it was, bare otherwise.
func (s *refSnapshot) keepForm(written string, t *Object) string {
	if _, _, qualified := cutQualified(written); qualified {
		return s.r.ContextOf(t).Name + "." + t.Name
	}
	return t.Name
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
			renameInObject(o, s.renames(s.objs[o], affected))
		}
		for _, f := range c.Flows {
			renameInFlow(f, s.renames(s.flows[f], affected))
		}
	}
}

func (s *refSnapshot) renames(written map[string]*Object, affected func(*Object) bool) map[string]string {
	out := map[string]string{}
	for w, t := range written {
		if !affected(t) {
			continue
		}
		if now := s.keepForm(w, t); now != w {
			out[w] = now
		}
	}
	return out
}

// rewriteStarts rewrites the start of every flow instance whose aggregate
// is o and whose start names machine m (a bare start names o's only
// machine): with names the machine's and state's names after the change.
func rewriteStarts(p *Project, o *Object, m *Machine, oldState, newMachine, newState string) {
	r := Resolve(p)
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			for _, in := range f.Instances {
				if in.Start == "" || in.Aggregate == "" || r.FlowObject(f, in.Aggregate) != o {
					continue
				}
				mn, st, qualified := strings.Cut(in.Start, "/")
				switch {
				case qualified && mn == m.Name && oldState == "":
					in.Start = newMachine + "/" + st
				case qualified && mn == m.Name && st == oldState:
					in.Start = newMachine + "/" + newState
				case !qualified && len(o.Machines) == 1 && o.Machines[0] == m && oldState != "" && in.Start == oldState:
					in.Start = newState
				}
			}
		}
	}
}

// QualifyStarts rewrites the bare starts of o's flow instances (which name
// o's only machine) as Machine/State, before o gains a second machine, so
// each keeps naming the state it named. It returns the instances it
// rewrote.
func QualifyStarts(p *Project, o *Object) []Reference {
	out := []Reference{}
	if len(o.Machines) != 1 {
		return out
	}
	m := o.Machines[0]
	r := Resolve(p)
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			for _, in := range f.Instances {
				if in.Start == "" || strings.Contains(in.Start, "/") || in.Aggregate == "" || r.FlowObject(f, in.Aggregate) != o {
					continue
				}
				in.Start = m.Name + "/" + in.Start
				out = append(out, Reference{From: "instance " + c.Name + "." + f.Name + "/" + in.Name, To: "state " + MachineRef(o, m) + "/" + strings.TrimPrefix(in.Start, m.Name+"/"),
					Text: "start: " + in.Start, URI: FlowURI(p, c, f)})
			}
		}
	}
	return out
}

// RenameMachine renames a machine of o. Flow instances that start in one
// of its states as Machine/State follow.
func RenameMachine(p *Project, o *Object, m *Machine, name string) error {
	c := contextOf(p, o)
	if c == nil || !containsPtr(o.Machines, m) {
		return notFound("machine " + MachineRef(o, m))
	}
	if err := checkRename(machineLoc(c, o, m), "a machine of "+o.Name, name); err != nil {
		return err
	}
	if other := MachineNamed(o, name); other != nil && other != m {
		return renameRefused(CodeDuplicateName, machineLoc(c, o, m), fmt.Sprintf("%s already has a machine %s", o.Name, name))
	}
	rewriteStarts(p, o, m, "", name, "")
	m.Name = name
	return nil
}

// RenameState renames a state of m; m's transitions follow.
func RenameState(p *Project, o *Object, m *Machine, s *State, name string) error {
	c := contextOf(p, o)
	if c == nil || !containsPtr(o.Machines, m) || !containsPtr(m.States, s) {
		return notFound("state " + MachineRef(o, m) + "/" + s.Name)
	}
	if err := checkRename(stateLoc(c, o, m, s), "a state of "+MachineRef(o, m), name); err != nil {
		return err
	}
	if other := StateNamed(m, name); other != nil && other != s {
		return renameRefused(CodeDuplicateName, stateLoc(c, o, m, s), fmt.Sprintf("%s already has a state %s", MachineRef(o, m), name))
	}
	for _, t := range m.Transitions {
		if t.From == s.Name {
			t.From = name
		}
		if t.To == s.Name {
			t.To = name
		}
	}
	rewriteStarts(p, o, m, s.Name, m.Name, name)
	s.Name = name
	return nil
}

// RenameFlow renames a flow; its file moves. Nothing refers to flows.
func RenameFlow(p *Project, f *Flow, name string) error {
	c := FlowOf(p, f)
	if c == nil {
		return notFound("flow " + f.Name)
	}
	if err := checkRename(flowLoc(c, f), "a flow of "+c.Name, name); err != nil {
		return err
	}
	for _, other := range c.Flows {
		if other != f && (other.Name == name || Kebab(other.Name) == Kebab(name)) {
			return renameRefused(CodeDuplicateName, flowLoc(c, f), fmt.Sprintf("%s already has a flow %s (file %s)", c.Name, other.Name, FlowFile(c, other)))
		}
	}
	f.Name = name
	return nil
}

// RenameStep changes the command that names a step of f.
func RenameStep(p *Project, f *Flow, s *Step, cmd string) error {
	c := FlowOf(p, f)
	if c == nil || !containsPtr(f.Steps, s) {
		return notFound("step " + f.Name + "/" + s.Command)
	}
	if err := checkRename(stepLoc(c, f, s), "a step of "+f.Name, cmd); err != nil {
		return err
	}
	if other := StepNamed(f, cmd); other != nil && other != s {
		return renameRefused(CodeDuplicateName, stepLoc(c, f, s), fmt.Sprintf("%s already has a step %s", f.Name, cmd))
	}
	s.Command = cmd
	return nil
}

// RenameRule gives a rule a new ID (R-001). Its identity is its ULID, so
// nothing else changes; the ID must be free.
func RenameRule(p *Project, r *Rule, id string) error {
	var c *Context
	var o *Object
	for _, cc := range p.Contexts {
		for _, oo := range cc.Objects {
			if containsPtr(oo.Rules, r) {
				c, o = cc, oo
			}
		}
	}
	if o == nil {
		return notFound("rule " + r.ID)
	}
	if !IsRuleID(id) {
		return renameRefused(CodeInvalid, ruleLoc(c, o, r), fmt.Sprintf("rule ID %q must have the form R-001", id))
	}
	if _, _, other := RuleWithID(p, id); other != nil && other != r {
		return renameRefused(CodeDuplicateName, ruleLoc(c, o, r), "there is already a rule "+id)
	}
	r.ID = id
	return nil
}
