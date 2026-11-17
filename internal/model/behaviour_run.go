package model

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Rule kinds (docs/project-format.md, Rules).
const (
	RuleKindField      = "field"       // a field constraint, or an expression that reads one field
	RuleKindCrossField = "cross_field" // an expression over several fields: endDate > startDate
	RuleKindInvariant  = "invariant"   // an expression that reaches into lists or embedded objects
	RuleKindGuard      = "guard"       // a transition's guard
)

// RuleKinds lists the rule kinds.
func RuleKinds() []string {
	return []string{RuleKindField, RuleKindCrossField, RuleKindInvariant, RuleKindGuard}
}

// Enforcement says how generated artefacts can enforce a rule.
const (
	// EnforceNative: JSON Schema and OpenAPI express it (minimum, maximum,
	// minLength, maxLength, minItems, maxItems, pattern, format).
	EnforceNative = "native"
	// EnforceExtension: it has a CEL expression with no JSON Schema
	// equivalent; generators emit it as an x-domainforge extension, which
	// only aware tools honour.
	EnforceExtension = "extension"
	// EnforceDocs: it has no expression; it is documentation only, and code
	// must implement it.
	EnforceDocs = "docs"
)

// Enforcements lists the enforcement classes.
func Enforcements() []string { return []string{EnforceNative, EnforceExtension, EnforceDocs} }

// RuleInfo is any rule, as rule list and rule show report it: a rule of an
// object, a field's constraints, or a transition's guard.
type RuleInfo struct {
	ID           string   `json:"id" jsonschema:"the rule's ID: R-001 for an object's rule, the field (Ordering.OrderLine.quantity) for a field's constraints, the transition (Ordering.Order#lifecycle/Placed:PaymentReceived:Paid) for a guard"`
	Kind         string   `json:"kind" jsonschema:"field, cross_field, invariant or guard"`
	Enforcement  string   `json:"enforcement" jsonschema:"native (JSON Schema expresses it), extension (an x-domainforge CEL extension only aware tools honour) or docs (documentation only; code must implement it)"`
	Target       string   `json:"target" jsonschema:"what it constrains: object Ordering.Order, field Ordering.OrderLine.quantity, transition Ordering.Order#lifecycle/…"`
	Severity     string   `json:"severity" jsonschema:"error, warning or info"`
	Expression   string   `json:"expression" jsonschema:"its CEL expression (for a field, the constraints as CEL; empty for a prose rule)"`
	Message      string   `json:"message" jsonschema:"what it says, as people read it"`
	Requirements []string `json:"requirements" jsonschema:"requirements it links"`
	Tests        int      `json:"tests" jsonschema:"how many sample payloads it has"`
	URI          string   `json:"uri" jsonschema:"the meta URI of the rule, field or transition"`
	File         string   `json:"file" jsonschema:"the file that holds it"`
}

// ConstraintExpression writes a field's constraints as CEL (format, which
// CEL cannot check, is left out); empty when it has none to write.
func ConstraintExpression(f *Field) string {
	var parts []string
	num := func(v float64) string {
		if f.Type == "integer" && v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return formatFloat(v)
	}
	if f.Min != nil {
		parts = append(parts, f.Name+" >= "+num(*f.Min))
	}
	if f.Max != nil {
		parts = append(parts, f.Name+" <= "+num(*f.Max))
	}
	if f.MinLength != nil {
		parts = append(parts, "size("+f.Name+") >= "+strconv.Itoa(*f.MinLength))
	}
	if f.MaxLength != nil {
		parts = append(parts, "size("+f.Name+") <= "+strconv.Itoa(*f.MaxLength))
	}
	if f.Pattern != "" {
		parts = append(parts, f.Name+".matches("+strconv.Quote(f.Pattern)+")")
	}
	return strings.Join(parts, " && ")
}

// constraintCheck is what rule test evaluates for a field: its constraints,
// holding when the field is absent (required is a separate matter).
func constraintCheck(f *Field) string {
	e := ConstraintExpression(f)
	if e == "" {
		return ""
	}
	return "!has(" + VarSelf + "." + f.Name + ") || (" + e + ")"
}

func constraintMessage(f *Field) string {
	var parts []string
	add := func(k string, v any) { parts = append(parts, fmt.Sprintf("%s %v", k, v)) }
	if f.Min != nil {
		add("min", *f.Min)
	}
	if f.Max != nil {
		add("max", *f.Max)
	}
	if f.MinLength != nil {
		add("min_length", *f.MinLength)
	}
	if f.MaxLength != nil {
		add("max_length", *f.MaxLength)
	}
	if f.Pattern != "" {
		add("pattern", strconv.Quote(f.Pattern))
	}
	if f.Format != "" {
		add("format", f.Format)
	}
	return f.Name + ": " + strings.Join(parts, ", ")
}

// Rules lists every rule in p, in model order: for each object, its
// fields' constraints, its rules, then its machines' guards. A rule's kind
// comes from what its expression reads when sc can compile it, else from
// its object (an aggregate's rules are invariants).
func Rules(p *Project, sc ExprScope) []RuleInfo {
	r := Resolve(p)
	out := []RuleInfo{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			file := ObjectFile(c, o)
			for _, f := range o.Fields {
				if !f.HasConstraints() {
					continue
				}
				out = append(out, RuleInfo{
					ID: c.Name + "." + o.Name + "." + f.Name, Kind: RuleKindField, Enforcement: EnforceNative,
					Target: "field " + c.Name + "." + o.Name + "." + f.Name, Severity: "error",
					Expression: ConstraintExpression(f), Message: constraintMessage(f), Requirements: []string{},
					URI: FieldURI(p, c, o, f), File: file,
				})
			}
			for _, rl := range o.Rules {
				out = append(out, ruleInfo(p, r, sc, c, o, rl))
			}
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					if t.Guard == "" {
						continue
					}
					ref := c.Name + "." + MachineRef(o, m) + "/" + t.Key()
					out = append(out, RuleInfo{
						ID: ref, Kind: RuleKindGuard, Enforcement: EnforceExtension, Target: "transition " + ref,
						Severity: "error", Expression: t.Guard, Message: t.Description, Requirements: []string{},
						URI: TransitionURI(p, c, o, m, t), File: file,
					})
				}
			}
		}
	}
	return out
}

func ruleInfo(p *Project, r *Resolution, sc ExprScope, c *Context, o *Object, rl *Rule) RuleInfo {
	info := RuleInfo{
		ID: rl.ID, Target: "object " + c.Name + "." + o.Name, Severity: rl.Severity, Expression: rl.Expression,
		Message: rl.Message, Requirements: slices.Clone(rl.Requirements), Tests: len(rl.Tests),
		URI: RuleURI(p, c, o, rl), File: ObjectFile(c, o), Enforcement: EnforceExtension,
	}
	if info.Severity == "" {
		info.Severity = "error"
	}
	if info.Requirements == nil {
		info.Requirements = []string{}
	}
	if rl.Expression == "" {
		info.Enforcement = EnforceDocs
	}
	info.Kind = RuleKindCrossField
	if o.Kind == KindAggregate {
		info.Kind = RuleKindInvariant
	}
	if sc == nil || rl.Expression == "" {
		return info
	}
	e, issues := sc.Compile(RuleVars(r, c, o), rl.Expression)
	if len(issues) > 0 {
		return info
	}
	deep := e.Deep()
	for _, name := range e.Fields() {
		if f := FieldNamed(o, name); f != nil {
			if t, err := ParseType(f.Type); err == nil && (t.List || t.Primitive == "") {
				deep = true
			}
		}
	}
	switch {
	case deep:
		info.Kind = RuleKindInvariant
	case len(e.Fields()) >= 2:
		info.Kind = RuleKindCrossField
	case len(e.Fields()) == 1:
		info.Kind = RuleKindField
	}
	return info
}

// FieldCheck compiles the check rule test runs for a field's constraints.
func FieldCheck(p *Project, sc ExprScope, c *Context, o *Object, f *Field) (Expression, []ExprIssue) {
	src := constraintCheck(f)
	if src == "" {
		return nil, []ExprIssue{{Message: fmt.Sprintf("%s.%s has no constraint rule test can check (min, max, min_length, max_length, pattern)", o.Name, f.Name)}}
	}
	return sc.Compile(RuleVars(Resolve(p), c, o), src)
}

// Simulation (machine simulate).

// SimEvent is one event fed to a simulation, with its payload.
type SimEvent struct {
	Name    string
	Payload map[string]any
}

// SimInput is what to simulate: the state to start from (default the
// initial state), the object's payload, and the events in order.
type SimInput struct {
	From   string
	Object map[string]any
	Events []SimEvent
}

// Simulation outcomes of one event.
const (
	SimFired    = "fired"    // a transition fired
	SimRejected = "rejected" // no transition leaves the state on this event
	SimBlocked  = "blocked"  // transitions leave on it, but no guard passed
)

// SimCandidate is one transition that could have fired, and its guard.
type SimCandidate struct {
	Transition string `json:"transition" jsonschema:"the transition: From:Event:To"`
	To         string `json:"to" jsonschema:"the state it leads to"`
	Guard      string `json:"guard" jsonschema:"its guard, empty when it has none"`
	Result     string `json:"result" jsonschema:"pass (no guard, or the guard holds), fail, or error (it could not be evaluated)"`
	Error      string `json:"error,omitempty" jsonschema:"why the guard could not be evaluated"`
}

// SimStep is what one event did.
type SimStep struct {
	Event      string         `json:"event" jsonschema:"the event"`
	From       string         `json:"from" jsonschema:"the state before it"`
	To         string         `json:"to" jsonschema:"the state after it (from, unless a transition fired)"`
	Outcome    string         `json:"outcome" jsonschema:"fired, rejected (no transition from this state on this event) or blocked (no guard passed)"`
	Fired      string         `json:"fired,omitempty" jsonschema:"the transition that fired: From:Event:To"`
	Candidates []SimCandidate `json:"candidates" jsonschema:"every transition from the state on the event, in order, with its guard's result; the first that passes fires"`
	Note       string         `json:"note,omitempty" jsonschema:"anything worth knowing: several transitions could fire, the state reached is terminal"`
}

// SimOutput is a simulation's result.
type SimOutput struct {
	Machine   string    `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Start     string    `json:"start" jsonschema:"the state it started in"`
	Steps     []SimStep `json:"steps" jsonschema:"one per event, in order"`
	Final     string    `json:"final" jsonschema:"the state it ended in"`
	Terminal  bool      `json:"terminal" jsonschema:"the final state is terminal"`
	Completed bool      `json:"completed" jsonschema:"every event fired a transition"`
}

// Simulate steps m through the events: from the start state, each event
// fires the first transition from the current state on it whose guard
// holds (one without a guard always does), evaluated on the object's
// payload (with its status field set to the current state) and the event's
// payload. A rejected or blocked event leaves the state as it was.
func Simulate(ctx context.Context, p *Project, sc ExprScope, c *Context, o *Object, m *Machine, in SimInput) (SimOutput, error) {
	sim := &simulator{ctx: ctx, r: Resolve(p), sc: sc, c: c, o: o, m: m, guards: map[*Transition]Expression{}, issues: map[*Transition]string{}}
	out := SimOutput{Machine: c.Name + "." + MachineRef(o, m), Steps: []SimStep{}}
	state := in.From
	if state == "" {
		s := InitialState(m)
		if s == nil {
			return out, fmt.Errorf("%s has no initial state; give the state to start from", out.Machine)
		}
		state = s.Name
	}
	if StateNamed(m, state) == nil {
		return out, fmt.Errorf("%s has no state %s", out.Machine, state)
	}
	out.Start = state
	obj := clonePayloadMap(in.Object)
	if obj == nil {
		obj = map[string]any{}
	}
	for _, ev := range in.Events {
		if m.Field != "" {
			obj[m.Field] = StateValue(o, m, state)
		}
		step := sim.step(state, ev, obj)
		state = step.To
		out.Steps = append(out.Steps, step)
	}
	out.Final = state
	if s := StateNamed(m, state); s != nil {
		out.Terminal = s.Terminal
	}
	out.Completed = !slices.ContainsFunc(out.Steps, func(s SimStep) bool { return s.Outcome != SimFired })
	return out, nil
}

// simulator evaluates one machine's transitions, compiling each guard once.
type simulator struct {
	ctx    context.Context
	r      *Resolution
	sc     ExprScope
	c      *Context
	o      *Object
	m      *Machine
	guards map[*Transition]Expression
	issues map[*Transition]string
}

func (s *simulator) compile(t *Transition) (Expression, string) {
	if e, ok := s.guards[t]; ok {
		return e, s.issues[t]
	}
	if s.sc == nil {
		s.guards[t], s.issues[t] = nil, "guards cannot be evaluated here"
		return nil, s.issues[t]
	}
	e, iss := s.sc.Compile(GuardVars(s.r, s.c, s.o, t), t.Guard)
	if len(iss) > 0 {
		s.issues[t] = "the guard does not type-check: " + iss[0].Message
	}
	s.guards[t] = e
	return e, s.issues[t]
}

// step applies one event in state: every transition from it on the event
// is a candidate, and the first whose guard passes fires.
func (s *simulator) step(state string, ev SimEvent, obj map[string]any) SimStep {
	step := SimStep{Event: ev.Name, From: state, To: state, Candidates: []SimCandidate{}}
	target := s.r.Object(s.o, ev.Name)
	vars := ObjectVars(obj)
	if FieldNamed(s.o, VarEvent) == nil {
		vars[VarEvent] = payloadOrEmpty(ev.Payload)
	}
	passed := 0
	for _, t := range s.m.Transitions {
		if t.From != state || !(t.Event == ev.Name || (target != nil && s.r.Object(s.o, t.Event) == target)) {
			continue
		}
		cand := SimCandidate{Transition: t.Key(), To: t.To, Guard: t.Guard, Result: ResultPass}
		if t.Guard != "" {
			if e, why := s.compile(t); e == nil {
				cand.Result, cand.Error = ResultError, why
			} else {
				res := Evaluate(s.ctx, e, vars)
				cand.Result, cand.Error = res.Result, res.Error
			}
		}
		if cand.Result == ResultPass {
			passed++
			if step.Fired == "" {
				step.Fired, step.To = t.Key(), t.To
			}
		}
		step.Candidates = append(step.Candidates, cand)
	}
	switch {
	case step.Fired != "":
		step.Outcome = SimFired
		if passed > 1 {
			step.Note = fmt.Sprintf("%d transitions could fire; the first listed did", passed)
		}
		if st := StateNamed(s.m, step.To); st != nil && st.Terminal {
			step.Note = strings.TrimPrefix(step.Note+"; "+step.To+" is terminal", "; ")
		}
	case len(step.Candidates) == 0:
		step.Outcome = SimRejected
		step.Note = fmt.Sprintf("no transition leaves %s on %s", state, ev.Name)
	default:
		step.Outcome = SimBlocked
		step.Note = "no guard passed"
	}
	return step
}
