package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Flow instances and interruptions (docs/project-behaviour.md, Instances and
// interruptions, and What a flow means): which instance a step drives,
// where an instance starts, and the checks validate makes of them.

// StepTarget is one instance a step drives: a declared one (In), or the
// implicit instance of its aggregate (In nil); O is the instance's
// object, nil when it does not resolve.
type StepTarget struct {
	In *Instance
	O  *Object
}

// StepTargets are the instances step s of f drives, in the order it
// names them: the implicit instance of its aggregate, or each declared
// instance it names. ok is false when the step names its target badly
// (two of aggregate, instance and instances; a name the flow does not
// declare, or names twice): nothing about it can be settled. A step that
// names nothing drives nothing (none, ok).
func StepTargets(r *Resolution, f *Flow, s *Step) (out []StepTarget, ok bool) {
	names := s.Targets()
	switch {
	case s.Aggregate != "" && len(names) > 0, s.Instance != "" && len(s.Instances) > 0:
		return nil, false
	case s.Aggregate != "":
		return []StepTarget{{O: r.FlowObject(f, s.Aggregate)}}, true
	}
	targets, ok := DeclaredTargets(r, f, names)
	return targets, ok
}

// DeclaredTargets are the declared instances names name, in order; ok
// is false when one is no instance of f or is named twice.
func DeclaredTargets(r *Resolution, f *Flow, names []string) ([]StepTarget, bool) {
	var out []StepTarget
	seen := map[string]bool{}
	for _, name := range names {
		in := InstanceNamed(f, name)
		if in == nil || seen[name] {
			return nil, false
		}
		seen[name] = true
		t := StepTarget{In: in}
		if in.Aggregate != "" {
			t.O = r.FlowObject(f, in.Aggregate)
		}
		out = append(out, t)
	}
	return out, true
}

// InstanceStart is the state m starts in for instance in (nil: the
// implicit instance) of object o: the state its start names when the start
// names m, else "" (m's initial states).
func InstanceStart(o *Object, m *Machine, in *Instance) string {
	if in == nil || in.Start == "" {
		return ""
	}
	if sm, st := StartState(o, in.Start); sm == m {
		return st
	}
	return ""
}

// InstanceStarts are the start states instance in names for o's
// machines, by machine name: only those its start names (the others start
// in their initial states). machine simulate --flow --instance and flow
// simulate both start an instance here.
func InstanceStarts(o *Object, in *Instance) map[string]string {
	out := map[string]string{}
	for _, mm := range o.Machines {
		if st := InstanceStart(o, mm, in); st != "" {
			out[mm.Name] = st
		}
	}
	return out
}

// InstanceObject is the object instance in starts with: its with: values
// (copied), under payload, which wins key by key at the top level (a field
// given there replaces the instance's whole value). Without with: values
// it is payload as given.
func InstanceObject(in *Instance, payload map[string]any) map[string]any {
	if in == nil || len(in.With) == 0 {
		return payload
	}
	obj := map[string]any{}
	for k, v := range in.With {
		obj[k] = ClonePayload(v)
	}
	for k, v := range payload {
		obj[k] = v
	}
	return obj
}

// InterruptionIndex finds the interruption ref names, like a failure: its
// when exactly, else trimmed on either side, else (a plain ASCII number)
// its position, 1 the first. -1 when none.
func InterruptionIndex(its []*Interruption, ref string) int {
	if i := slices.IndexFunc(its, func(x *Interruption) bool { return x.When == ref }); i >= 0 {
		return i
	}
	t := strings.TrimSpace(ref)
	if i := slices.IndexFunc(its, func(x *Interruption) bool { return x.When == t || strings.TrimSpace(x.When) == t }); i >= 0 {
		return i
	}
	if ref == "" || len(ref) > 9 || strings.Trim(ref, "0123456789") != "" {
		return -1
	}
	n, err := strconv.Atoi(ref)
	if err != nil || n < 1 || n > len(its) {
		return -1
	}
	return n - 1
}

// checkStepTarget checks what a step names as its target: an aggregate,
// an instance or several, exactly one; and its failure paths' targets.
func (v *validator) checkStepTarget(c *Context, f *Flow, s *Step, sloc string) {
	field := func(name string) { v.probs[len(v.probs)-1].Field = name }
	sref := textsafe.ShellQuote(c.Name + "." + f.Name + "/" + s.Command)
	named := 0
	for _, set := range []bool{s.Aggregate != "", s.Instance != "", len(s.Instances) > 0} {
		if set {
			named++
		}
	}
	switch {
	case named > 1:
		what := []string{}
		if s.Aggregate != "" {
			what = append(what, "the aggregate "+s.Aggregate)
		}
		if s.Instance != "" {
			what = append(what, "the instance "+s.Instance)
		}
		at := "instance"
		if len(s.Instances) > 0 {
			what = append(what, "the instances "+strings.Join(s.Instances, ", "))
			at = "instances"
		}
		clear := "--aggregate ''" // the hint clears the field that must go
		if s.Aggregate == "" {
			clear = "--instance ''"
		}
		v.add(CodeFlowBadStep, contract.SeverityError, sloc, "domainforge flow step edit "+sref+" "+clear,
			"step %s of %s names %s; name one", s.Command, f.Name, strings.Join(what, " and "))
		field(at)
	case named == 0 && len(s.Locks()) > 0:
		// A step that only takes or lets go of locks drives nothing on
		// purpose (docs/project-behaviour.md, Locks).
	case named == 0:
		v.add(CodeFlowBadStep, contract.SeverityWarning, sloc, "domainforge flow step edit "+sref+" --aggregate <Object>",
			"step %s of %s names no aggregate or instance, so it drives nothing and just completes", s.Command, f.Name)
		field("aggregate")
	case s.Instance != "" || len(s.Instances) > 0:
		v.checkTargets(c, f, sloc, "step "+s.Command+" of "+f.Name, "", s.Instance, s.Instances, CodeFlowBadStep)
	default:
		o := v.r.FlowObject(f, s.Aggregate)
		if o == nil {
			break
		}
		var names []string
		for _, in := range f.Instances {
			if in.Aggregate != "" && v.r.FlowObject(f, in.Aggregate) == o {
				names = append(names, in.Name)
			}
		}
		if len(names) > 0 {
			v.add(CodeFlowBadStep, contract.SeverityWarning, sloc, "domainforge flow step edit "+sref+" --instance "+textsafe.ShellQuote(names[0]),
				"step %s of %s names the aggregate %s while the flow declares instances of it (%s): the step drives another %s, the flow's implicit one; name the instance instead",
				s.Command, f.Name, s.Aggregate, strings.Join(names, ", "), o.Name)
			field("aggregate")
		}
	}
	for i, fl := range s.Failures {
		v.checkCompTargets(c, f, sloc, fmt.Sprintf("step %s of %s: failure %d", s.Command, f.Name, i+1), "failures/"+strconv.Itoa(i)+"/",
			"domainforge flow failure edit "+sref+" "+textsafe.ShellQuote(strconv.Itoa(i+1))+" --instance ''", fl.Instance, fl.Instances)
	}
}

// checkCompTargets checks where a failure path's or interruption's event
// goes: one instance or several, not both (flow.bad_target, hint fix),
// each declared and named once.
func (v *validator) checkCompTargets(c *Context, f *Flow, loc, what, at, fix, one string, several []string) {
	if one != "" && len(several) > 0 {
		v.add(CodeFlowBadTarget, contract.SeverityError, loc, fix,
			"%s names both the instance %s and the instances %s; name one", what, one, strings.Join(several, ", "))
		v.probs[len(v.probs)-1].Field = at + "instances"
		return
	}
	v.checkTargets(c, f, loc, what, at, one, several, CodeFlowBadTarget)
}

// checkTargets checks the instances a step, failure path or
// interruption names (one, or several): each a declared instance of f,
// none repeated (dup is the code of a repeat). at prefixes the problems'
// field.
func (v *validator) checkTargets(c *Context, f *Flow, loc, what, at, one string, several []string, dup string) {
	field := func(name string) { v.probs[len(v.probs)-1].Field = at + name }
	fref := textsafe.ShellQuote(c.Name + "." + f.Name)
	if one != "" {
		if InstanceNamed(f, one) == nil {
			v.add(CodeFlowUnknownInst, contract.SeverityError, loc, "domainforge flow instance add "+fref+" "+textsafe.ShellQuote(one)+" --aggregate <Object>",
				"%s names the instance %s, which the flow does not declare", what, one)
			field("instance")
		}
		return
	}
	seen := map[string]bool{}
	for j, name := range several {
		switch {
		case seen[name]:
			v.add(dup, contract.SeverityError, loc, "",
				"%s names the instance %s twice in its instances; each instance takes an event once", what, name)
		case InstanceNamed(f, name) == nil:
			v.add(CodeFlowUnknownInst, contract.SeverityError, loc, "domainforge flow instance add "+fref+" "+textsafe.ShellQuote(name)+" --aggregate <Object>",
				"%s names the instance %s, which the flow does not declare", what, name)
		default:
			seen[name] = true
			continue
		}
		field("instances/" + strconv.Itoa(j))
		seen[name] = true
	}
}

// checkInstances checks a flow's instances (their aggregates and start
// states) and its interruptions (their events and when texts).
func (v *validator) checkInstances(c *Context, f *Flow) {
	floc := flowLoc(c, f)
	fref := c.Name + "." + f.Name
	for i, in := range f.Instances {
		at := "instances/" + strconv.Itoa(i)
		if in.Aggregate == "" {
			v.add(CodeFlowUnknownObject, contract.SeverityError, floc, "domainforge flow instance edit "+textsafe.ShellQuote(fref)+" "+textsafe.ShellQuote(in.Name)+" --aggregate <Object>",
				"flow %s: the instance %s names no aggregate", f.Name, in.Name)
			v.probs[len(v.probs)-1].Field = at + "/aggregate"
			continue
		}
		o := v.r.FlowObject(f, in.Aggregate)
		if o == nil {
			home, obj, qualified := cutQualified(in.Aggregate)
			if !qualified {
				home = c.Name
			}
			v.add(CodeFlowUnknownObject, contract.SeverityError, floc, "domainforge object add "+textsafe.ShellQuote(home+"."+obj)+" --kind aggregate",
				"flow %s: the instance %s's aggregate %s is not an object in %s", f.Name, in.Name, in.Aggregate, home)
			v.probs[len(v.probs)-1].Field = at + "/aggregate"
			continue
		}
		if o.Kind != KindAggregate && o.Kind != KindEntity {
			v.add(CodeFlowWrongKind, contract.SeverityWarning, floc, "",
				"flow %s: the instance %s's aggregate %s is %s, not aggregate or entity", f.Name, in.Name, in.Aggregate, aType(o.Kind))
			v.probs[len(v.probs)-1].Field = at + "/aggregate"
		}
		v.checkWith(c, f, in, o, at)
		if in.Start == "" {
			continue
		}
		m, st := StartState(o, in.Start)
		switch {
		case len(o.Machines) == 0:
			v.add(CodeFlowUnknownState, contract.SeverityError, floc, "domainforge flow instance edit "+textsafe.ShellQuote(fref)+" "+textsafe.ShellQuote(in.Name)+" --start ''",
				"flow %s: the instance %s starts in %s, but %s has no machine", f.Name, in.Name, in.Start, o.Name)
		case m == nil && !strings.Contains(in.Start, "/"):
			v.add(CodeFlowUnknownState, contract.SeverityError, floc, "domainforge flow instance edit "+textsafe.ShellQuote(fref)+" "+textsafe.ShellQuote(in.Name)+" --start "+textsafe.ShellQuote(o.Machines[0].Name+"/"+in.Start),
				"flow %s: the instance %s starts in %s, but %s has %d machines: write Machine/State", f.Name, in.Name, in.Start, o.Name, len(o.Machines))
		case m == nil:
			v.add(CodeFlowUnknownState, contract.SeverityError, floc, "domainforge machine list --object "+textsafe.ShellQuote(v.r.QualifiedName(c, o)),
				"flow %s: the instance %s starts in %s, but %s has no machine %s", f.Name, in.Name, in.Start, o.Name, strings.SplitN(in.Start, "/", 2)[0])
		case StateNamed(m, st) == nil:
			v.add(CodeFlowUnknownState, contract.SeverityError, floc, "domainforge machine show "+textsafe.ShellQuote(v.r.QualifiedName(c, o)+"#"+m.Name),
				"flow %s: the instance %s starts in %s, which is not a state of %s", f.Name, in.Name, in.Start, MachineRef(o, m))
		default:
			continue
		}
		v.probs[len(v.probs)-1].Field = at + "/start"
	}
	for i, it := range f.Interruptions {
		at := "interruptions/" + strconv.Itoa(i)
		v.checkCompTargets(c, f, floc, fmt.Sprintf("flow %s: interruption %d", f.Name, i+1), at+"/",
			"domainforge flow interruption edit "+textsafe.ShellQuote(fref)+" "+textsafe.ShellQuote(strconv.Itoa(i+1))+" --instance ''", it.Instance, it.Instances)
		if it.When != strings.TrimFunc(it.When, unicode.IsSpace) {
			v.add(CodeFlowFailureSpace, contract.SeverityWarning, floc, "",
				"flow %s: interruption %d's when %q has white space around it; remove it (in the flow's file) so the interruption can be named", f.Name, i+1, it.When)
			v.probs[len(v.probs)-1].Field = at + "/when"
		}
		if it.Event == "" {
			continue
		}
		t := v.r.FlowObject(f, it.Event)
		if t == nil {
			home, obj, qualified := cutQualified(it.Event)
			if !qualified {
				home = c.Name
			}
			v.add(CodeFlowUnknownObject, contract.SeverityError, floc, "domainforge object add "+textsafe.ShellQuote(home+"."+obj)+" --kind event",
				"flow %s: interruption %d's event %s is not an object in %s", f.Name, i+1, it.Event, home)
		} else if t.Kind != KindEvent {
			v.add(CodeFlowWrongKind, contract.SeverityWarning, floc, "",
				"flow %s: interruption %d's event %s is %s, not event", f.Name, i+1, it.Event, aType(t.Kind))
		} else {
			continue
		}
		v.probs[len(v.probs)-1].Field = at + "/event"
	}
}

// maxCombos caps the combinations of machine states the failure check
// follows for one instance: past it, it settles nothing.
const maxCombos = 4096

// instKey names an instance: a declared one, or the implicit instance of
// an object (in nil).
type instKey struct {
	in *Instance
	o  *Object
}

// combos are the combinations of states (one per machine of the
// instance's object) an instance can be in before the next step that
// drives it; unsettled once anything cannot be followed exactly.
type combos struct {
	sets    [][]string
	settled bool
}

// checkUnreachableFailures warns of a step whose failure paths can never
// be taken: its delivery can never be blocked (docs/project-behaviour.md, A
// failure path no guard can take). Anything it cannot settle exactly is
// left alone. One pass over the steps: each instance's combinations
// follow the steps that drive it (alone or among a step's instances).
func (v *validator) checkUnreachableFailures(c *Context, f *Flow) {
	at := map[instKey]*combos{}
	keys, bad, later := v.stepKeys(f)
	unsettled := false // an earlier step whose target does not resolve
	held := HeldNames(f)
	for i, s := range f.Steps {
		if bad[i] {
			unsettled = true // it might be any instance's
			continue
		}
		// A step that holds or releases a held instance may be blocked by
		// another run's lock, whatever it drives (docs/project-format.md,
		// Locks): it settles nothing, a step that just completes too.
		locked := slices.ContainsFunc(s.Locks(), func(n string) bool { return held[n] })
		if len(keys[i]) == 0 {
			continue
		}
		var ev *Object
		if s.Event != "" {
			if ev = v.r.FlowObject(f, s.Event); ev == nil {
				continue // it just completes, but nothing is settled about it
			}
		}
		never := v.neverBlockedAll(at, keys[i], ev, s.Event == "") && !locked
		if len(s.Failures) > 0 && !unsettled && never {
			v.add(CodeFlowFailureUnreach, contract.SeverityWarning, stepLoc(c, f, s), "",
				"step %s of %s has failure paths that are never taken: %s, so the step always succeeds; give a transition a guard that says when it is blocked",
				s.Command, f.Name, neverWhy(keys[i], ev))
			v.probs[len(v.probs)-1].Field = "failures"
		}
		if ev != nil {
			for _, key := range keys[i] {
				if later[i][key] && at[key] != nil {
					v.advance(key.o, ev, at[key])
				}
			}
		}
	}
}

// neverBlockedAll reports whether a step is provably never blocked at
// any of its instances (keys), starting each one's combinations as first
// met. A shared instance settles nothing: another run may move it.
func (v *validator) neverBlockedAll(at map[instKey]*combos, keys []instKey, ev *Object, noEvent bool) bool {
	never := true
	for _, key := range keys {
		if key.in != nil && key.in.Shared {
			never = false
			continue
		}
		cb := at[key]
		if cb == nil {
			cb = v.startCombos(key.o, key.in)
			at[key] = cb
		}
		never = never && v.neverBlocked(key.o, ev, noEvent, cb)
	}
	return never
}

// stepKeys are each step's instances (keys), whether its target cannot
// be settled (bad), and later[i][k]: a step after step i on instance k
// has failure paths, so step i's moves of k matter (else advancing is
// skipped).
func (v *validator) stepKeys(f *Flow) (keys [][]instKey, bad []bool, later []map[instKey]bool) {
	keys = make([][]instKey, len(f.Steps))
	bad = make([]bool, len(f.Steps))
	later = make([]map[instKey]bool, len(f.Steps))
	pending := map[instKey]bool{}
	for i := len(f.Steps) - 1; i >= 0; i-- {
		s := f.Steps[i]
		targets, ok := StepTargets(v.r, f, s)
		if !ok || slices.ContainsFunc(targets, func(t StepTarget) bool { return t.O == nil }) {
			bad[i] = true
			continue
		}
		later[i] = map[instKey]bool{}
		for _, t := range targets {
			k := instKey{t.In, t.O}
			keys[i] = append(keys[i], k)
			later[i][k] = pending[k]
		}
		for _, k := range keys[i] {
			pending[k] = pending[k] || len(s.Failures) > 0
		}
	}
	return keys, bad, later
}

// neverWhy says why a step's delivery is never blocked.
func neverWhy(keys []instKey, ev *Object) string {
	o := keys[0].o
	switch {
	case len(keys) > 1 && ev != nil:
		return "no guard can stop its event at any of its instances, and every state each can be in then takes it"
	case len(keys) == 1 && len(o.Machines) == 0:
		return o.Name + " has no machine"
	case ev != nil:
		return "no guard can stop its event, and every state the instance can be in then takes it"
	}
	return "it delivers no event"
}

// startCombos are an instance's combinations before its first step: its
// start, else its machines' initial states.
func (v *validator) startCombos(o *Object, in *Instance) *combos {
	if in != nil && in.Start != "" {
		if sm, st := StartState(o, in.Start); sm == nil || StateNamed(sm, st) == nil {
			return &combos{} // a start that names no state: settle nothing
		}
	}
	out := &combos{sets: [][]string{{}}, settled: true}
	for _, m := range o.Machines {
		var states []string
		if st := InstanceStart(o, m, in); st != "" {
			if StateNamed(m, st) != nil {
				states = []string{st}
			}
		} else {
			for _, s := range m.States {
				if s.Initial {
					states = append(states, s.Name)
				}
			}
		}
		if len(states) == 0 || len(out.sets)*len(states) > maxCombos {
			return &combos{}
		}
		var next [][]string
		for _, cb := range out.sets {
			for _, st := range states {
				next = append(next, append(slices.Clone(cb), st))
			}
		}
		out.sets = next
	}
	return out
}

// neverBlocked reports whether delivering ev (none: noEvent) to o's
// machines, in any of the combinations, provably always succeeds.
func (v *validator) neverBlocked(o, ev *Object, noEvent bool, cb *combos) bool {
	if noEvent || len(o.Machines) == 0 {
		return true // the step just completes
	}
	if ev == nil || !cb.settled || len(cb.sets) == 0 {
		return false // unsettled, or the step is never reached
	}
	takes := func(t *Transition) bool { return v.r.Object(o, t.Event) == ev }
	// The machines with a transition on the event: each must take it.
	var listening []int
	for k, m := range o.Machines {
		for _, t := range m.Transitions {
			if takes(t) {
				if strings.TrimSpace(t.Guard) != "" || len(t.Effects) > 0 {
					return false // a guard may fail, an effect may err
				}
				if !slices.Contains(listening, k) {
					listening = append(listening, k)
				}
			}
		}
	}
	if len(listening) == 0 {
		return false // blocked from every state
	}
	for _, set := range cb.sets {
		for _, k := range listening {
			m := o.Machines[k]
			if !slices.ContainsFunc(m.Transitions, func(t *Transition) bool { return t.From == set[k] && takes(t) }) {
				return false
			}
		}
	}
	return true
}

// advance moves an instance's combinations through a step that delivers
// ev: each machine with a transition on it fires every unguarded one from
// its state (a guarded one unsettles it); a combination no machine can
// take it from is dropped (the flow ends there).
func (v *validator) advance(o, ev *Object, cb *combos) {
	if !cb.settled {
		return
	}
	var next [][]string
	seen := map[string]bool{}
	listens := false
	for _, set := range cb.sets {
		outs := [][]string{slices.Clone(set)}
		for k, m := range o.Machines {
			tos, has, guarded := v.targets(o, ev, m, set[k])
			if guarded {
				*cb = combos{}
				return
			}
			if !has {
				continue // this machine ignores the event
			}
			listens = true
			if len(outs)*len(tos) > maxCombos {
				*cb = combos{} // past the cap: settle nothing
				return
			}
			outs = grow(outs, k, tos) // none: blocked here
		}
		for _, out := range outs {
			if key := strings.Join(out, "\x00"); !seen[key] {
				seen[key] = true
				next = append(next, out)
			}
		}
		if len(next) > maxCombos {
			*cb = combos{}
			return
		}
	}
	if !listens && len(o.Machines) > 0 {
		next = nil // blocked from every state: later steps are never reached
	}
	cb.sets = next
}

// targets are the states m's transitions on ev lead to from the state
// from; has says whether m has any transition on ev, guarded whether one
// from there has a guard (which unsettles the instance).
func (v *validator) targets(o, ev *Object, m *Machine, from string) (tos []string, has, guarded bool) {
	for _, t := range m.Transitions {
		if v.r.Object(o, t.Event) != ev {
			continue
		}
		has = true
		if t.From != from {
			continue
		}
		if strings.TrimSpace(t.Guard) != "" || len(t.Effects) > 0 {
			return nil, true, true
		}
		tos = append(tos, t.To)
	}
	return tos, has, false
}

// grow is every combination of outs with machine k moved to one of tos.
func grow(outs [][]string, k int, tos []string) [][]string {
	var grown [][]string
	for _, out := range outs {
		for _, to := range tos {
			g := slices.Clone(out)
			g[k] = to
			grown = append(grown, g)
		}
	}
	return grown
}

// StartsIn lists the flow instances of o that start in a state of m:
// the state called state, or any of m's when state is empty.
func StartsIn(p *Project, o *Object, m *Machine, state string) []Reference {
	r := Resolve(p)
	out := []Reference{}
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			for _, in := range f.Instances {
				if in.Start == "" || in.Aggregate == "" || r.FlowObject(f, in.Aggregate) != o {
					continue
				}
				if sm, st := StartState(o, in.Start); sm == m && (state == "" || st == state) {
					out = append(out, Reference{From: "instance " + c.Name + "." + f.Name + "/" + in.Name, To: "state " + MachineRef(o, m) + "/" + st,
						Text: "start: " + in.Start, URI: FlowURI(p, c, f)})
				}
			}
		}
	}
	return out
}

// StepsOn lists the steps of f that name the instance called name
// (alone, or among their instances).
func StepsOn(f *Flow, name string) []*Step {
	var out []*Step
	for _, s := range f.Steps {
		if slices.Contains(s.Named(), name) {
			out = append(out, s)
		}
	}
	return out
}

// RenameInstance renames f's instance from to name and rewrites every
// instance: and instances: that names it (steps, failure paths,
// interruptions). It returns the steps it rewrote and the failure paths
// and interruptions (TargetsOn's labels, under the old name).
func RenameInstance(f *Flow, in *Instance, name string) (steps []*Step, values []string) {
	old := in.Name
	steps, values = StepsOn(f, old), TargetsOn(f, old)
	rw := func(one *string, several []string) {
		if *one == old {
			*one = name
		}
		for i, x := range several {
			if x == old {
				several[i] = name
			}
		}
	}
	for _, s := range f.Steps {
		rw(&s.Instance, s.Instances)
		rw(new(string), s.Holds)
		rw(new(string), s.Releases)
		for _, fl := range s.Failures {
			rw(&fl.Instance, fl.Instances)
		}
	}
	for _, it := range f.Interruptions {
		rw(&it.Instance, it.Instances)
	}
	in.Name = name
	return steps, values
}

// TargetsOn lists what else of f names the instance called name as
// where its event goes: "step S failure N (when)" and "interruption N
// (when)".
func TargetsOn(f *Flow, name string) []string {
	var out []string
	for _, s := range f.Steps {
		for i, fl := range s.Failures {
			if slices.Contains(fl.Targets(), name) {
				out = append(out, fmt.Sprintf("step %s failure %d (%s)", s.Command, i+1, Clip(fl.When)))
			}
		}
	}
	for i, it := range f.Interruptions {
		if slices.Contains(it.Targets(), name) {
			out = append(out, fmt.Sprintf("interruption %d (%s)", i+1, Clip(it.When)))
		}
	}
	return out
}

// checkLocks checks the steps' holds and releases (docs/project-format.md,
// Locks): each a declared instance (flow.unknown_instance), named once in
// its list (flow.bad_lock); a held one shared (flow.lock_unshared); a
// release of what the run holds there, in declared order
// (flow.lock_not_held); a hold of what it already holds, or a hold and
// release of one of the step's own targets (flow.lock_redundant).
func (v *validator) checkLocks(c *Context, f *Flow) {
	fref := textsafe.ShellQuote(c.Name + "." + f.Name)
	held := map[string]bool{} // what the run holds before the step
	for _, s := range f.Steps {
		if len(s.Holds) == 0 && len(s.Releases) == 0 {
			continue
		}
		sloc := stepLoc(c, f, s)
		sref := textsafe.ShellQuote(c.Name + "." + f.Name + "/" + s.Command)
		what := "step " + Clip(s.Command) + " of " + Clip(f.Name)
		known := func(list, name string, j int) bool {
			at := list + "/" + strconv.Itoa(j)
			seen := slices.Index(fieldOf(s, list), name)
			switch {
			case seen < j:
				v.add(CodeFlowBadLock, contract.SeverityError, sloc, "",
					"%s names the instance %s twice in its %s", what, Clip(name), list)
			case InstanceNamed(f, name) == nil:
				v.add(CodeFlowUnknownInst, contract.SeverityError, sloc, "domainforge flow instance add "+fref+" "+textsafe.ShellQuote(name)+" --aggregate <Object>",
					"%s %s the instance %s, which the flow does not declare", what, list, Clip(name))
			default:
				return true
			}
			v.probs[len(v.probs)-1].Field = at
			return false
		}
		for j, name := range s.Holds {
			if known("holds", name, j) {
				v.checkHold(f, s, sloc, sref, fref, what, name, j, held)
			}
		}
		for j, name := range s.Releases {
			if !known("releases", name, j) {
				continue
			}
			if held[name] || slices.Contains(s.Holds, name) {
				continue
			}
			v.add(CodeFlowLockNotHeld, contract.SeverityWarning, sloc, "domainforge flow step edit "+sref+" --releases ''",
				"%s releases the instance %s, which its run does not hold there (no earlier step holds it since it was last released): nothing is released", what, Clip(name))
			v.probs[len(v.probs)-1].Field = "releases/" + strconv.Itoa(j)
		}
		for _, name := range s.Holds {
			if InstanceNamed(f, name) != nil {
				held[name] = true // an unshared one too: releasing it is no warning (its hold is, lock_unshared)
			}
		}
		for _, name := range s.Releases {
			delete(held, name)
		}
	}
}

// checkHold checks step s's j-th hold, name, of a declared instance:
// shared (flow.lock_unshared), not held already, nor held and released as
// one of the step's own targets (flow.lock_redundant).
func (v *validator) checkHold(f *Flow, s *Step, sloc, sref, fref, what, name string, j int, held map[string]bool) {
	in := InstanceNamed(f, name)
	switch {
	case !in.Shared:
		v.add(CodeFlowLockUnshared, contract.SeverityWarning, sloc, "domainforge flow instance edit "+fref+" "+textsafe.ShellQuote(name)+" --shared",
			"%s holds the instance %s, which is not shared: each run has its own, so no other run can contend for it and it has no lock", what, Clip(name))
	case held[name]:
		v.add(CodeFlowLockRedundant, contract.SeverityWarning, sloc, "domainforge flow step edit "+sref+" --holds ''",
			"%s holds the instance %s, which its run already holds there (an earlier step holds it): holding it again changes nothing", what, Clip(name))
	case slices.Contains(s.Releases, name) && slices.Contains(s.Targets(), name):
		v.add(CodeFlowLockRedundant, contract.SeverityWarning, sloc, "domainforge flow step edit "+sref+" --holds '' --releases ''",
			"%s holds and releases the instance %s, one of its own targets: it keeps nothing, and naming it as a target already refuses another run's lock", what, Clip(name))
	default:
		return
	}
	v.probs[len(v.probs)-1].Field = "holds/" + strconv.Itoa(j)
}

// fieldOf is a step's holds or releases.
func fieldOf(s *Step, list string) []string {
	if list == "holds" {
		return s.Holds
	}
	return s.Releases
}
