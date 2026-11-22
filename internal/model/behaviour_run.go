package model

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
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

// ObjectRuleEnforcement is how far generated artefacts enforce an
// object's rule with this expression: an x- extension when it has one,
// documentation only when it has none. (Only field constraints are
// native.)
func ObjectRuleEnforcement(expression string) string {
	if expression == "" {
		return EnforceDocs
	}
	return EnforceExtension
}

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
func Rules(p *Project, sc *Scope) []RuleInfo {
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

func ruleInfo(p *Project, r *Resolution, sc *Scope, c *Context, o *Object, rl *Rule) RuleInfo {
	info := RuleInfo{
		ID: rl.ID, Target: "object " + c.Name + "." + o.Name, Severity: rl.Severity, Expression: rl.Expression,
		Message: rl.Message, Requirements: slices.Clone(rl.Requirements), Tests: len(rl.Tests),
		URI: RuleURI(p, c, o, rl), File: ObjectFile(c, o), Enforcement: ObjectRuleEnforcement(rl.Expression),
	}
	if info.Severity == "" {
		info.Severity = "error"
	}
	if info.Requirements == nil {
		info.Requirements = []string{}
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
func FieldCheck(p *Project, sc *Scope, c *Context, o *Object, f *Field) (*Check, []ExprIssue) {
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
	// Interrupt, when set, is a flow's interruption, delivered after the
	// events as compensation (Event.Name empty: it delivers nothing).
	Interrupt *SimInterrupt
}

// SimInterrupt is an interruption to deliver after a simulation's events.
type SimInterrupt struct {
	When  string
	Event SimEvent
}

// SimInterruption is what an interruption did at the end of a simulation.
type SimInterruption struct {
	When  string   `json:"when" jsonschema:"the interruption: what happened"`
	Event string   `json:"event" jsonschema:"the event it delivered as compensation; empty when it has none"`
	Step  *SimStep `json:"step,omitempty" jsonschema:"what its event did to the machine (one that cannot take it stays); absent when it has no event"`
}

// Simulation outcomes of one event.
const (
	SimFired    = "fired"    // a transition fired
	SimRejected = "rejected" // no transition leaves the state on this event
	SimBlocked  = "blocked"  // transitions leave on it, but no guard passed (or one could not be evaluated)
	SimUnknown  = "unknown"  // the event names no object, and no transition is fired by that name
)

// Limits on a simulation, whatever the engine.
const (
	MaxSimEvents = 1000             // events in one simulation
	SimTimeout   = 10 * time.Second // the whole simulation, binding payloads included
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
	// Changes and Rules are set only when a transition fired.
	Changes []SimChange     `json:"changes,omitempty" jsonschema:"the values the fired transition's effects changed, by path, with their values before and after"`
	Rules   []SimRuleResult `json:"rules,omitempty" jsonschema:"after a transition fired: the object's rules that fail on it now, or cannot be evaluated (a report, not a stop)"`
	Note    string          `json:"note,omitempty" jsonschema:"anything worth knowing: several transitions could fire, the state reached is terminal"`
}

// SimRuleResult is a rule that does not hold on the object after a
// transition fired.
type SimRuleResult struct {
	Rule    string `json:"rule" jsonschema:"the rule's ID: R-001"`
	Result  string `json:"result" jsonschema:"fail (it does not hold) or error (it could not be evaluated)"`
	Message string `json:"message,omitempty" jsonschema:"the rule's message"`
	Error   string `json:"error,omitempty" jsonschema:"why it could not be evaluated"`
}

// SimOutput is a simulation's result.
type SimOutput struct {
	Machine   string    `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Start     string    `json:"start" jsonschema:"the state it started in"`
	Steps     []SimStep `json:"steps" jsonschema:"one per event, in order"`
	Final     string    `json:"final" jsonschema:"the state it ended in"`
	Object    any       `json:"object" jsonschema:"the object at the end, as a payload: the values given, the status field and what effects set"`
	Terminal  bool      `json:"terminal" jsonschema:"the final state is terminal"`
	Completed bool      `json:"completed" jsonschema:"every event fired a transition"`
	// Interruption and Interrupted are set only by a run with an
	// interruption (machine simulate --flow --interrupt).
	Interruption *SimInterruption `json:"interruption,omitempty" jsonschema:"the flow's interruption delivered after the events, when one was asked for"`
	Interrupted  bool             `json:"interrupted,omitempty" jsonschema:"the run ended interrupted"`
}

// Simulate steps m through the events: from the start state, each event
// fires the first transition from the current state on it whose guard
// holds (one without a guard always does), evaluated on the object's
// payload (with its status field set to the current state) and the event's
// payload. A rejected, unknown or blocked event leaves the state as it
// was. A guard that cannot be evaluated stops the event there: later
// transitions are not tried. The object's payload is bounded and
// converted once, each event's payload once, and the whole run has one
// deadline (SimTimeout); more than MaxSimEvents events is an error.
func Simulate(ctx context.Context, p *Project, sc *Scope, c *Context, o *Object, m *Machine, in SimInput) (out SimOutput, err error) {
	out = SimOutput{Machine: c.Name + "." + MachineRef(o, m), Steps: []SimStep{}}
	if len(in.Events) > MaxSimEvents {
		return out, &LimitError{fmt.Sprintf("a simulation takes at most %d events; this one has %d", MaxSimEvents, len(in.Events))}
	}
	ctx, cancel := context.WithTimeout(ctx, SimTimeout)
	defer cancel()
	r := Resolve(p)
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
	sim := &simulator{ctx: ctx, r: r, sc: sc, c: c, o: o, m: m, guards: map[*Transition]*Check{}, issues: map[*Transition]string{},
		effects: map[*Transition][]*Effect{}, effectIssues: map[*Transition]string{}, rules: map[*Rule]*Check{}}
	obj, err := sim.bindObject(in.Object)
	if err != nil {
		return out, err
	}
	defer func() {
		if m.Field != "" && out.Final != "" {
			obj[m.Field] = StateValue(o, m, out.Final)
		}
		out.Object = PayloadValue(obj)
	}()
	for i, ev := range in.Events {
		if ctx.Err() != nil {
			return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (at event %d of %d)", SimTimeout, i+1, len(in.Events))}
		}
		if err := CheckPayload(ev.Payload, "the payload of event "+ev.Name); err != nil {
			return out, &LimitError{err.Error()}
		}
		if m.Field != "" {
			obj[m.Field] = StateValue(o, m, state)
		}
		step := sim.step(state, ev, obj)
		state = step.To
		out.Steps = append(out.Steps, step)
		if ctx.Err() != nil {
			return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (at event %d of %d)", SimTimeout, i+1, len(in.Events))}
		}
	}
	out.Completed = !slices.ContainsFunc(out.Steps, func(s SimStep) bool { return s.Outcome != SimFired })
	if it := in.Interrupt; it != nil {
		out.Interruption, out.Interrupted = &SimInterruption{When: it.When, Event: it.Event.Name}, true
		if it.Event.Name != "" {
			if err := CheckPayload(it.Event.Payload, "the payload of the interruption's event"); err != nil {
				return out, &LimitError{err.Error()}
			}
			if m.Field != "" {
				obj[m.Field] = StateValue(o, m, state)
			}
			step := sim.step(state, it.Event, obj)
			state = step.To
			out.Interruption.Step = &step
			out.Final = state
		}
	}
	out.Final = state
	if s := StateNamed(m, state); s != nil {
		out.Terminal = s.Terminal
	}
	return out, nil
}

// LimitError is a simulation or payload over the limits (model.too_large).
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

// simulator evaluates one machine's transitions, compiling each guard once.
type simulator struct {
	ctx    context.Context
	r      *Resolution
	sc     *Scope
	c      *Context
	o      *Object
	m      *Machine
	guards map[*Transition]*Check
	issues map[*Transition]string
	// effects are each transition's compiled effects (or why they do not
	// compile); rules the object's compiled rules.
	effects      map[*Transition][]*Effect
	effectIssues map[*Transition]string
	rules        map[*Rule]*Check
	// events are the bound payloads of the event being delivered, by
	// type: its candidates share them. They are the current delivery's
	// only (step resets them): the same event given twice carries its
	// own payload each time.
	events map[string]map[string]any
}

// bindObject bounds and converts the object's payload once: its fields to
// their types. The status field is then set per step (a string).
func (s *simulator) bindObject(payload map[string]any) (map[string]any, error) {
	if err := CheckPayload(payload, "the object's payload"); err != nil {
		return nil, &LimitError{err.Error()}
	}
	out := map[string]any{}
	if s.sc == nil {
		for k, v := range payload {
			out[k] = v
		}
		return out, nil
	}
	self := ExprType{Kind: ExprObject, Object: s.c.Name + "." + s.o.Name}
	v, err := s.sc.Coerce(self, payloadOrEmpty(payload), "object")
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	return m, nil
}

func (s *simulator) compile(t *Transition) (*Check, string) {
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

// guard evaluates t's guard on the bound object and the event's payload,
// converted to the type t's event declares (cached per type, for this
// delivery only).
func (s *simulator) guard(t *Transition, obj map[string]any, ev SimEvent) (string, string) {
	e, why := s.compile(t)
	if e == nil {
		return ResultError, why
	}
	vars, err := s.vars(e.types[VarEvent], obj, ev)
	if err != nil {
		return ResultError, err.Error()
	}
	ok, err := e.EvalBound(s.ctx, vars)
	switch {
	case err != nil:
		return ResultError, err.Error()
	case ok:
		return ResultPass, ""
	}
	return ResultFail, ""
}

// vars binds a guard's or an effect's variables: the object's fields,
// self, and the event's payload converted to evType (cached per type, for
// this delivery only).
func (s *simulator) vars(evType ExprType, obj map[string]any, ev SimEvent) (map[string]any, error) {
	vars := ObjectVars(obj)
	if FieldNamed(s.o, VarEvent) == nil {
		key := evType.Kind + "\x00" + evType.Object
		if s.events == nil {
			s.events = map[string]map[string]any{}
		}
		bound, ok := s.events[key]
		if !ok {
			v, err := s.sc.Coerce(evType, payloadOrEmpty(ev.Payload), "event")
			if err != nil {
				return nil, err
			}
			bound, _ = v.(map[string]any)
			s.events[key] = bound
		}
		vars[VarEvent] = bound
	}
	return vars, nil
}

// eventType is the type t's guard and effects read event as.
func (s *simulator) eventType(t *Transition) ExprType {
	for _, v := range GuardVars(s.r, s.c, s.o, t) {
		if v.Name == VarEvent {
			return v.Type
		}
	}
	return ExprType{Kind: ExprDyn}
}

// compileEffects compiles t's effects once.
func (s *simulator) compileEffects(t *Transition) ([]*Effect, string) {
	if es, ok := s.effects[t]; ok {
		return es, s.effectIssues[t]
	}
	var es []*Effect
	why := ""
	for _, name := range t.EffectFields() {
		if code, msg := EffectTarget(s.o, name); code != "" {
			why = "the effect on " + name + ": " + msg
			break
		}
		if s.sc == nil {
			why = "effects cannot be evaluated here"
			break
		}
		e, iss := CompileEffect(s.sc, s.r, s.c, s.o, t, FieldNamed(s.o, name), t.Effects[name])
		if len(iss) > 0 {
			why = "the effect on " + name + " does not type-check: " + iss[0].Message
			break
		}
		es = append(es, e)
	}
	if why != "" {
		es = nil
	}
	s.effects[t], s.effectIssues[t] = es, why
	return es, why
}

// effectValues evaluates t's effects on the object before the transition
// (simultaneously) and returns the object after them, or why one errs.
func (s *simulator) effectValues(t *Transition, obj map[string]any, ev SimEvent) (map[string]any, string) {
	es, why := s.compileEffects(t)
	if why != "" {
		return nil, why
	}
	vars, err := s.vars(s.eventType(t), obj, ev)
	if err != nil {
		return nil, err.Error()
	}
	next := make(map[string]any, len(obj)+len(es))
	for k, v := range obj {
		next[k] = v
	}
	for _, e := range es {
		v, err := e.Eval(s.ctx, vars)
		if err != nil {
			return nil, "the effect on " + e.Field + ": " + err.Error()
		}
		next[e.Field] = v
	}
	if err := CheckPayload(PayloadValue(next), "the object after its effects"); err != nil {
		return nil, err.Error()
	}
	return next, ""
}

// failingRules evaluates o's rules on the object and lists those that do
// not hold.
func (s *simulator) failingRules(obj map[string]any) []SimRuleResult {
	var out []SimRuleResult
	if s.sc == nil {
		return out
	}
	for _, rl := range s.o.Rules {
		if strings.TrimSpace(rl.Expression) == "" {
			continue
		}
		e, ok := s.rules[rl]
		if !ok {
			e, _ = s.sc.Compile(RuleVars(s.r, s.c, s.o), rl.Expression)
			s.rules[rl] = e
		}
		res := SimRuleResult{Rule: rl.ID, Message: rl.Message}
		if e == nil {
			res.Result, res.Error = ResultError, "it does not type-check"
			out = append(out, res)
			continue
		}
		holds, err := e.EvalBound(s.ctx, ObjectVars(obj))
		switch {
		case err != nil:
			res.Result, res.Error = ResultError, err.Error()
		case !holds:
			res.Result = ResultFail
		default:
			continue
		}
		out = append(out, res)
	}
	return out
}

// changes lists what differs between the object before and after a
// transition's effects: its fields in declaration order, then any other
// key, sorted.
func (s *simulator) changes(before, after map[string]any) []SimChange {
	var out []SimChange
	seen := map[string]bool{}
	for _, f := range s.o.Fields {
		seen[f.Name] = true
		out = append(out, changes(f.Name, before[f.Name], after[f.Name])...)
	}
	var rest []string
	for k := range after {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	for _, k := range rest {
		out = append(out, changes(k, before[k], after[k])...)
	}
	return out
}

// candidate evaluates t's guard and, when it passes and t would fire
// (first), its effects: the object after them, or an error that stops the
// event like an erring guard.
func (s *simulator) candidate(t *Transition, obj map[string]any, ev SimEvent, first bool) (SimCandidate, map[string]any, bool) {
	cand := SimCandidate{Transition: t.Key(), To: t.To, Guard: t.Guard, Result: ResultPass}
	if t.Guard != "" {
		cand.Result, cand.Error = s.guard(t, obj, ev)
	}
	if cand.Result != ResultPass || !first || len(t.Effects) == 0 {
		return cand, nil, false
	}
	after, why := s.effectValues(t, obj, ev)
	if why != "" {
		cand.Result, cand.Error = ResultError, why
		return cand, nil, true
	}
	return cand, after, false
}

// fired applies a fired step to the object: its effects' values (next,
// nil when it has none) and the new state, then the rules that fail now.
func (s *simulator) fired(step *SimStep, obj, next map[string]any, passed int) {
	step.Outcome = SimFired
	if next != nil {
		step.Changes = s.changes(obj, next)
		for k, v := range next {
			obj[k] = v
		}
	}
	if s.m.Field != "" {
		obj[s.m.Field] = StateValue(s.o, s.m, step.To)
	}
	step.Rules = s.failingRules(obj)
	if passed > 1 {
		step.Note = fmt.Sprintf("%d transitions could fire; the first listed did", passed)
	}
	if st := StateNamed(s.m, step.To); st != nil && st.Terminal {
		step.Note = strings.TrimPrefix(step.Note+"; "+step.To+" is terminal", "; ")
	}
}

// step applies one event in state: every transition from it on the event
// is a candidate, in order; the first whose guard passes fires, and one
// whose guard cannot be evaluated stops the search.
func (s *simulator) step(state string, ev SimEvent, obj map[string]any) SimStep {
	s.events = nil // a new delivery: its payload is bound afresh
	step := SimStep{Event: ev.Name, From: state, To: state, Candidates: []SimCandidate{}}
	target := s.r.Object(s.o, ev.Name)
	named := false // some transition of the machine is fired by this event
	for _, t := range s.m.Transitions {
		if t.Event == ev.Name || (target != nil && s.r.Object(s.o, t.Event) == target) {
			named = true
		}
	}
	passed, stopped := 0, ""
	var next map[string]any // the object after the fired transition's effects
	effectErr := false
	for _, t := range s.m.Transitions {
		if t.From != state || !(t.Event == ev.Name || (target != nil && s.r.Object(s.o, t.Event) == target)) {
			continue
		}
		if stopped != "" {
			break
		}
		cand, after, erred := s.candidate(t, obj, ev, step.Fired == "")
		if after != nil {
			next = after
		}
		effectErr = effectErr || erred
		switch cand.Result {
		case ResultPass:
			passed++
			if step.Fired == "" {
				step.Fired, step.To = t.Key(), t.To
			}
		case ResultError:
			if step.Fired == "" {
				stopped = t.Key()
			}
		}
		step.Candidates = append(step.Candidates, cand)
	}
	switch {
	case step.Fired != "":
		s.fired(&step, obj, next, passed)
	case stopped != "":
		step.Outcome = SimBlocked
		step.Note = "the guard of " + stopped + " could not be evaluated, so no later transition was tried"
		if effectErr {
			step.Note = "an effect of " + stopped + " could not be evaluated, so no later transition was tried"
		}
	case target == nil && !named:
		step.Outcome = SimUnknown
		step.Note = fmt.Sprintf("%s is not an event object of %s, and no transition is fired by it", ev.Name, s.c.Name)
	case len(step.Candidates) == 0:
		step.Outcome = SimRejected
		step.Note = fmt.Sprintf("no transition leaves %s on %s", state, ev.Name)
	default:
		step.Outcome = SimBlocked
		step.Note = "no guard passed"
	}
	return step
}
