package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Simulation (machine simulate, docs/project-behaviour.md, Analysis and
// simulation). An event is delivered to every machine of the object, as
// in a flow: each machine with a transition on it must take it, and they
// move together, every fired transition's effects evaluated on the object
// before the event; the output follows the machine asked for and lists
// what the others did.

// SimEvent is one event fed to a simulation, with its payload.
type SimEvent struct {
	Name    string
	Payload map[string]any
}

// SimInput is what to simulate: the state to start from (default the
// initial state), the object's payload, and the events in order.
type SimInput struct {
	From string
	// Starts are the other machines' start states, by machine name
	// (default: their initial states).
	Starts map[string]string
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
	// Note says why its event is not delivered (it names other
	// instances), when it is not.
	Note string
}

// SimInterruption is what an interruption did at the end of a simulation.
type SimInterruption struct {
	When  string   `json:"when" jsonschema:"the interruption: what happened"`
	Event string   `json:"event" jsonschema:"the event it delivered as compensation; empty when it has none"`
	Step  *SimStep `json:"step,omitempty" jsonschema:"what its event did to the machine (one that cannot take it stays); absent when it has no event"`
	Note  string   `json:"note,omitempty" jsonschema:"why its event was not delivered: the interruption names other instances"`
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
	// MaxSimValue is the most bytes (as JSON) of one value a change shows;
	// a longer one is cut, marked truncated.
	MaxSimValue = 256
	// MaxSimChanges is the most bytes (as JSON) of a run's changes: past
	// it no more are listed, and the output says so.
	MaxSimChanges = 64 << 10
)

// SimCandidate is one transition that could have fired, and its guard.
type SimCandidate struct {
	Transition string `json:"transition" jsonschema:"the transition: From:Event:To"`
	To         string `json:"to" jsonschema:"the state it leads to"`
	Guard      string `json:"guard" jsonschema:"its guard, empty when it has none"`
	Result     string `json:"result" jsonschema:"pass (no guard, or the guard holds), fail, or error (it could not be evaluated, or an effect of it could not)"`
	Error      string `json:"error,omitempty" jsonschema:"why the guard or an effect could not be evaluated"`
	// Limit marks an Error that is the engine's cost or time limit
	// (ErrEvalLimit): the result is not the guard's. Not on the wire.
	Limit bool `json:"-"`
}

// SimStep is what one event did.
type SimStep struct {
	Event      string         `json:"event" jsonschema:"the event"`
	From       string         `json:"from" jsonschema:"the state before it"`
	To         string         `json:"to" jsonschema:"the state after it (from, unless a transition fired)"`
	Outcome    string         `json:"outcome" jsonschema:"fired, rejected (no transition from this state on this event) or blocked (no guard passed, one could not be evaluated, or another machine of the object could not take it)"`
	Fired      string         `json:"fired,omitempty" jsonschema:"the transition that fired: From:Event:To"`
	Candidates []SimCandidate `json:"candidates" jsonschema:"every transition from the state on the event, in order, with its guard's result; the first that passes fires"`
	// Others are the object's other machines with a transition on the
	// event: they take it together with this one, or none moves.
	Others []SimOther `json:"others,omitempty" jsonschema:"the object's other machines that have a transition on the event: what each did (the machines of one object take an event together)"`
	// Changes and Rules are set only when the event was taken.
	Changes []SimChange     `json:"changes,omitempty" jsonschema:"the values the fired transitions' effects changed, by path, with their values before and after (a value over 256 bytes is cut and marked truncated)"`
	Rules   []SimRuleResult `json:"rules,omitempty" jsonschema:"the object's rules whose result changed with this step (now fail, cannot be evaluated, hold again, now hold, or are no longer checked): a report, not a stop"`
	Note    string          `json:"note,omitempty" jsonschema:"anything worth knowing: several transitions could fire, the state reached is terminal"`
}

// SimOther is what another machine of the object did with an event.
type SimOther struct {
	Machine string `json:"machine" jsonschema:"the machine: Ordering.Order#payment"`
	From    string `json:"from" jsonschema:"its state before the event"`
	To      string `json:"to" jsonschema:"its state after it"`
	Outcome string `json:"outcome" jsonschema:"fired, rejected or blocked, as for the machine simulated"`
	Fired   string `json:"fired,omitempty" jsonschema:"its transition that fired"`
	Note    string `json:"note,omitempty" jsonschema:"why it did not fire, when it did not"`
}

// SimRuleResult is a rule whose result changed with a step.
type SimRuleResult struct {
	Rule    string   `json:"rule" jsonschema:"the rule's ID: R-001"`
	Result  string   `json:"result" jsonschema:"pass (it holds: again after fail or error, now after unchecked), fail (it does not hold), error (it could not be evaluated) or unchecked (evaluating it needed a field the object leaves out)"`
	Was     string   `json:"was,omitempty" jsonschema:"its result before the step: pass, fail, error or unchecked; empty only in start_rules"`
	Missing []string `json:"missing,omitempty" jsonschema:"with unchecked: the field whose absence it needed"`
	Message string   `json:"message,omitempty" jsonschema:"the rule's message"`
	Error   string   `json:"error,omitempty" jsonschema:"why it could not be evaluated"`
	// Limit marks an Error that is the engine's cost or time limit
	// (ErrEvalLimit). Not on the wire.
	Limit bool `json:"-"`
}

// SimRuleUnchecked is a rule a simulation could not check: evaluating
// it needed a field the object leaves out.
type SimRuleUnchecked struct {
	Rule    string   `json:"rule" jsonschema:"the rule's ID"`
	Missing []string `json:"missing" jsonschema:"the field the object leaves out that evaluating it needed"`
}

// SimOutput is a simulation's result.
type SimOutput struct {
	Machine string    `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Start   string    `json:"start" jsonschema:"the state it started in"`
	Steps   []SimStep `json:"steps" jsonschema:"one per event, in order"`
	Final   string    `json:"final" jsonschema:"the state it ended in"`
	Object  any       `json:"object" jsonschema:"the object at the end, as a payload: the values given, the status fields and what effects set"`
	// StartRules are the rules that do not hold on the starting object:
	// the baseline a step's rules are compared with.
	StartRules []SimRuleResult `json:"start_rules,omitempty" jsonschema:"the rules that fail, or cannot be evaluated, on the object as it starts"`
	// Unchecked are the rules whose last evaluation needed a field the
	// object leaves out.
	Unchecked  []SimRuleUnchecked `json:"unchecked,omitempty" jsonschema:"rules not checked at the end: evaluating them needed a field the object leaves out"`
	ChangesCut bool               `json:"changes_cut,omitempty" jsonschema:"the changes passed 64 KiB: later ones are not listed"`
	Terminal   bool               `json:"terminal" jsonschema:"the final state is terminal"`
	Completed  bool               `json:"completed" jsonschema:"every event fired a transition"`
	Note       string             `json:"note,omitempty" jsonschema:"anything worth knowing about the whole run"`
	// Interruption and Interrupted are set only by a run with an
	// interruption (machine simulate --flow --interrupt).
	Interruption *SimInterruption `json:"interruption,omitempty" jsonschema:"the flow's interruption delivered after the events, when one was asked for"`
	Interrupted  bool             `json:"interrupted,omitempty" jsonschema:"the run ended interrupted"`
	// Run is a flow run's result (machine simulate with a flow and no
	// machine: flow simulate); the fields above are then empty.
	Run *FlowRunOutput `json:"run,omitempty" jsonschema:"with a flow and no machine: the flow run, step by step (flow simulate's output); the fields above are then empty"`
}

// Simulate steps m through the events: from the start state, each event
// fires the first transition from the current state on it whose guard
// holds (one without a guard always does), evaluated on the object's
// payload (with its status fields set to the current states) and the
// event's payload. The object's other machines take the event with it:
// each one with a transition on the event must take it, else none moves
// (blocked). A rejected, unknown or blocked event leaves the states as
// they were. A guard or effect that cannot be evaluated stops the event
// there: later transitions are not tried. The object's payload is bounded
// and converted once, each event's payload once, and the whole run has
// one deadline (SimTimeout); more than MaxSimEvents events is an error.
func Simulate(ctx context.Context, p *Project, sc *Scope, c *Context, o *Object, m *Machine, in SimInput) (SimOutput, error) {
	return simulate(ctx, p, sc, c, o, m, in, nil)
}

// simulate is Simulate; beforeCompensate, when set, runs as the
// interruption's event is delivered (the tests' seam).
func simulate(ctx context.Context, p *Project, sc *Scope, c *Context, o *Object, m *Machine, in SimInput, beforeCompensate func()) (out SimOutput, err error) {
	out = SimOutput{Machine: c.Name + "." + MachineRef(o, m), Steps: []SimStep{}}
	if len(in.Events) > MaxSimEvents {
		return out, &LimitError{fmt.Sprintf("a simulation takes at most %d events; this one has %d", MaxSimEvents, len(in.Events))}
	}
	ctx, cancel := context.WithTimeout(ctx, SimTimeout)
	defer cancel()
	sim := newSimulator(ctx, Resolve(p), sc, c, o, m, &simBudget{})
	if err := sim.starts(m, in); err != nil {
		return out, err
	}
	out.Start = sim.states[m]
	obj, err := sim.bindObject(in.Object)
	if err != nil {
		return out, err
	}
	sim.setStatus(obj)
	out.StartRules = sim.baseline(obj)
	defer func() {
		sim.setStatus(obj)
		out.Object = shapedValue(obj, sim.shape)
		out.Unchecked, out.ChangesCut = sim.uncheckedRules(), sim.budget.cut
		if sim.budget.cut {
			out.Note = fmt.Sprintf("the changes passed %d KiB; later ones are not listed", MaxSimChanges>>10)
		}
	}()
	for i, ev := range in.Events {
		if ctx.Err() != nil {
			return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (at event %d of %d)", SimTimeout, i+1, len(in.Events))}
		}
		if err := CheckPayload(ev.Payload, "the payload of event "+ev.Name); err != nil {
			return out, &LimitError{err.Error()}
		}
		out.Steps = append(out.Steps, sim.step(ev, obj))
		if ctx.Err() != nil {
			return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (at event %d of %d)", SimTimeout, i+1, len(in.Events))}
		}
	}
	out.Completed = !slices.ContainsFunc(out.Steps, func(s SimStep) bool { return s.Outcome != SimFired })
	if it := in.Interrupt; it != nil {
		out.Interruption, out.Interrupted = &SimInterruption{When: it.When, Event: it.Event.Name, Note: it.Note}, true
		if it.Event.Name != "" {
			if err := CheckPayload(it.Event.Payload, "the payload of the interruption's event"); err != nil {
				return out, &LimitError{err.Error()}
			}
			if beforeCompensate != nil {
				beforeCompensate()
			}
			step := sim.compensateStep(it.Event, obj)
			out.Interruption.Step = &step
			if ctx.Err() != nil {
				return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (delivering the interruption %q)", SimTimeout, it.When)}
			}
		}
	}
	out.Final = sim.states[m]
	if s := StateNamed(m, out.Final); s != nil {
		out.Terminal = s.Terminal
	}
	return out, nil
}

// LimitError is a simulation or payload over the limits (model.too_large).
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

// simulator evaluates an object's machines, compiling each guard, effect
// and rule once.
type simulator struct {
	ctx context.Context
	r   *Resolution
	sc  *Scope
	c   *Context
	o   *Object
	m   *Machine // the machine simulated; nil in a flow run (every machine alike)
	// shape is where the object's declared types make a value a date.
	shape  *valueShape
	guards map[*Transition]*Check
	issues map[*Transition]string
	// effects are each transition's compiled effects (or why they do not
	// compile). Rules compile through the scope's memo (Scope.Compile).
	effects      map[*Transition][]*Effect
	effectIssues map[*Transition]string
	ruleVars     []ExprVar // the object's rules' variables (RuleVars), built once
	ruleKey      string    // their typesKey
	// states are every machine's current state.
	states map[*Machine]string
	// ruleWas is each rule's last result (pass, fail, error, unchecked);
	// unchecked the rules whose last evaluation was unchecked, with the
	// fields missing.
	ruleWas   map[*Rule]string
	unchecked map[*Rule][]string
	// dropped are top-level fields object check left out for a type or
	// scale issue: a rule that reads one is unchecked, never evaluated.
	dropped []string
	// budget is the run's changes listed so far (shared by a flow run's
	// instances).
	budget *simBudget
	// events are the bound payloads of the event being delivered, by
	// type: its candidates share them. They are the current delivery's
	// only (step resets them): the same event given twice carries its
	// own payload each time.
	events map[string]map[string]any
	// limits counts the evaluations that stopped at the engine's cost or
	// time limit (evalErr): what they decided is marked Limit.
	limits int
}

// evalErr is an evaluation error's text, counting it in limits when it
// is the engine's limit (ErrEvalLimit).
func (s *simulator) evalErr(err error) string {
	if errors.Is(err, ErrEvalLimit) {
		s.limits++
	}
	return err.Error()
}

// simBudget is the bytes of changes a run listed so far; cut is set once
// they pass MaxSimChanges.
type simBudget struct {
	shown int
	cut   bool
}

func newSimulator(ctx context.Context, r *Resolution, sc *Scope, c *Context, o *Object, m *Machine, budget *simBudget) *simulator {
	return &simulator{ctx: ctx, r: r, sc: sc, c: c, o: o, m: m, shape: objectShape(r, o), guards: map[*Transition]*Check{}, issues: map[*Transition]string{},
		effects: map[*Transition][]*Effect{}, effectIssues: map[*Transition]string{},
		states: map[*Machine]string{}, ruleWas: map[*Rule]string{}, unchecked: map[*Rule][]string{}, budget: budget}
}

// starts sets every machine's start state: m's from in.From (default its
// initial state), the others' from in.Starts (default theirs).
func (s *simulator) starts(m *Machine, in SimInput) error {
	for _, mm := range s.o.Machines {
		st := in.Starts[mm.Name]
		if mm == m {
			st = in.From
		}
		if st == "" {
			init := InitialState(mm)
			if init == nil {
				if mm != m || m == nil {
					continue // validate reports it; this machine then never moves
				}
				return fmt.Errorf("%s has no initial state; give the state to start from", s.c.Name+"."+MachineRef(s.o, mm))
			}
			st = init.Name
		}
		if StateNamed(mm, st) == nil {
			return fmt.Errorf("%s has no state %s", s.c.Name+"."+MachineRef(s.o, mm), st)
		}
		s.states[mm] = st
	}
	return nil
}

// setStatus writes every machine's state into its status field.
func (s *simulator) setStatus(obj map[string]any) {
	for _, mm := range s.o.Machines {
		if st, ok := s.states[mm]; ok && mm.Field != "" {
			obj[mm.Field] = StateValue(s.o, mm, st)
		}
	}
}

// bindObject bounds and converts the object's payload once: its fields to
// their types. The status fields are then set per step (strings).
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
	v, err := s.sc.Coerce(self, PayloadOrEmpty(payload), "object")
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
		return ResultError, s.evalErr(err)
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
			v, err := s.sc.Coerce(evType, PayloadOrEmpty(ev.Payload), "event")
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

// effectValues evaluates t's effects on the object before the event and
// returns the values they set, or why one errs.
func (s *simulator) effectValues(t *Transition, obj map[string]any, ev SimEvent) (map[string]any, string) {
	es, why := s.compileEffects(t)
	if why != "" {
		return nil, why
	}
	vars, err := s.vars(s.eventType(t), obj, ev)
	if err != nil {
		return nil, err.Error()
	}
	set := make(map[string]any, len(es))
	for _, e := range es {
		v, err := e.Eval(s.ctx, vars)
		if err != nil {
			return nil, "the effect on " + e.Field + ": " + s.evalErr(err)
		}
		set[e.Field] = v
	}
	return set, ""
}

// candidate evaluates t's guard and, when it passes and t would fire
// (first), its effects: the values they set, or an error that stops the
// event like an erring guard.
func (s *simulator) candidate(t *Transition, obj map[string]any, ev SimEvent, first bool) (SimCandidate, map[string]any, bool) {
	cand := SimCandidate{Transition: t.Key(), To: t.To, Guard: t.Guard, Result: ResultPass}
	limits := s.limits
	if t.Guard != "" {
		cand.Result, cand.Error = s.guard(t, obj, ev)
		cand.Limit = s.limits > limits
	}
	if cand.Result != ResultPass || !first || len(t.Effects) == 0 {
		return cand, nil, false
	}
	set, why := s.effectValues(t, obj, ev)
	if why != "" {
		cand.Result, cand.Error, cand.Limit = ResultError, why, s.limits > limits
		return cand, nil, true
	}
	return cand, set, false
}

// delivery is one machine's part of an event.
type delivery struct {
	mach   *Machine
	step   SimStep
	set    map[string]any // the values its fired transition's effects set
	listen bool           // the machine has a transition on the event (from any state)
}

// takes reports whether t is on the event ev names (target: its object).
func (s *simulator) takes(t *Transition, ev SimEvent, target *Object) bool {
	return t.Event == ev.Name || (target != nil && s.r.Object(s.o, t.Event) == target)
}

// deliver works out what machine mm does with ev, on the object before
// the event: nothing is applied.
func (s *simulator) deliver(mm *Machine, ev SimEvent, obj map[string]any) delivery {
	state := s.states[mm]
	d := delivery{mach: mm, step: SimStep{Event: ev.Name, From: state, To: state, Candidates: []SimCandidate{}}}
	step := &d.step
	target := s.r.Object(s.o, ev.Name)
	d.listen = slices.ContainsFunc(mm.Transitions, func(t *Transition) bool { return s.takes(t, ev, target) })
	passed, stopped, effectErr := 0, "", false
	for _, t := range mm.Transitions {
		if t.From != state || !s.takes(t, ev, target) {
			continue
		}
		if stopped != "" {
			break
		}
		cand, set, erred := s.candidate(t, obj, ev, step.Fired == "")
		if set != nil {
			d.set = set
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
		step.Outcome = SimFired
		if passed > 1 {
			step.Note = fmt.Sprintf("%d transitions could fire; the first listed did", passed)
		}
		if st := StateNamed(mm, step.To); st != nil && st.Terminal {
			step.Note = strings.TrimPrefix(step.Note+"; "+step.To+" is terminal", "; ")
		}
	case stopped != "":
		step.Outcome = SimBlocked
		step.Note = "the guard of " + stopped + " could not be evaluated, so no later transition was tried"
		if effectErr {
			step.Note = "an effect of " + stopped + " could not be evaluated, so no later transition was tried"
		}
	case target == nil && !d.listen:
		step.Outcome = SimUnknown
		step.Note = fmt.Sprintf("%s is not an event object of %s, and no transition is fired by it", ev.Name, s.c.Name)
	case len(step.Candidates) == 0:
		step.Outcome = SimRejected
		step.Note = fmt.Sprintf("no transition leaves %s on %s", state, ev.Name)
	default:
		step.Outcome = SimBlocked
		step.Note = "no guard passed"
	}
	return d
}

// taking is what one event did to an object's machines.
type taking struct {
	all     []delivery // each machine's part: the simulated one first, then the others with a transition on the event
	taken   bool       // the event was taken: a machine fired and none with a transition on it refused
	changes []SimChange
	rules   []SimRuleResult
	why     string // why the fired transitions could not be applied, when they could not
}

// event delivers ev to every machine of the object: each with a
// transition on it must take it, else none moves; then every fired
// transition's effects apply at once, from the values before the event.
func (s *simulator) event(ev SimEvent, obj map[string]any) taking {
	t, ok := s.decide(ev, obj)
	if !ok {
		return t
	}
	pre, why := s.prepare(t.all, obj, ev.Name)
	if why != "" {
		t.block(why)
		return t
	}
	t.changes, t.rules = s.commit(pre, obj)
	t.taken = true
	return t
}

// block marks every machine of t that fired as blocked, for why.
func (t *taking) block(why string) {
	t.why = why
	for i := range t.all {
		if t.all[i].step.Outcome == SimFired {
			t.all[i].step.Outcome, t.all[i].step.To, t.all[i].step.Fired, t.all[i].step.Note = SimBlocked, t.all[i].step.From, "", why
		}
	}
}

// decide works out what every machine of the object does with ev, on the
// object before it, applying nothing: ok when they take it together
// (some machine fires and none with a transition on it refuses); else
// the machines that would have fired are marked blocked.
func (s *simulator) decide(ev SimEvent, obj map[string]any) (taking, bool) {
	s.events = nil // a new delivery: its payload is bound afresh
	all := s.deliverAll(ev, obj)
	refuser := -1 // the first machine with a transition on the event that does not take it
	anyFired := false
	for i, d := range all {
		if d.listen && d.step.Outcome != SimFired && refuser < 0 {
			refuser = i
		}
		anyFired = anyFired || d.step.Outcome == SimFired
	}
	if refuser >= 0 && anyFired {
		// The machines of one object take an event together: none moves.
		why := fmt.Sprintf("%s does not take %s in %s (%s): the machines of %s take an event together, so none moves",
			MachineRef(s.o, all[refuser].mach), ev.Name, all[refuser].step.From, all[refuser].step.Note, s.o.Name)
		for i := range all {
			if all[i].step.Outcome == SimFired {
				all[i].step.Outcome, all[i].step.To, all[i].step.Fired, all[i].step.Note = SimBlocked, all[i].step.From, "", why
			}
		}
	}
	return taking{all: all}, refuser < 0 && anyFired
}

// step is one event of machine simulate: the simulated machine's part,
// with the others' as Others.
func (s *simulator) step(ev SimEvent, obj map[string]any) SimStep {
	t := s.event(ev, obj)
	step := t.all[0].step
	for _, d := range t.all[1:] {
		step.Others = append(step.Others, s.other(d))
	}
	step.Changes, step.Rules = t.changes, t.rules
	return step
}

// deliverAll works out what each machine does with ev: the simulated
// machine's first (when there is one), then the others that have a
// transition on it.
func (s *simulator) deliverAll(ev SimEvent, obj map[string]any) []delivery {
	var all []delivery
	if s.m != nil {
		all = append(all, s.deliver(s.m, ev, obj))
	}
	for _, mm := range s.o.Machines {
		if mm == s.m {
			continue
		}
		if _, ok := s.states[mm]; !ok {
			continue
		}
		if d := s.deliver(mm, ev, obj); d.listen {
			all = append(all, d)
		}
	}
	return all
}

func (s *simulator) other(d delivery) SimOther {
	return SimOther{Machine: s.c.Name + "." + MachineRef(s.o, d.mach), From: d.step.From, To: d.step.To, Outcome: d.step.Outcome, Fired: d.step.Fired, Note: d.step.Note}
}

// apply moves the machines that fired and sets their effects' values at
// once, then lists the changes and the rules whose result changed. It
// returns why the event cannot be taken (the object would pass the payload
// limits), else "".
func (s *simulator) apply(ds []delivery, obj map[string]any, event string) ([]SimChange, []SimRuleResult, string) {
	pre, why := s.prepare(ds, obj, event)
	if why != "" {
		return nil, nil, why
	}
	changes, rules := s.commit(pre, obj)
	return changes, rules, ""
}

// prepared is an event's fired transitions, worked out and checked, not
// yet applied.
type prepared struct {
	ds    []delivery
	next  map[string]any
	moved map[*Machine]string
}

// prepare works out the object after the fired transitions of ds (their
// effects at once, the status fields) and checks it against the payload
// limits: why the event cannot be taken when it would pass them.
func (s *simulator) prepare(ds []delivery, obj map[string]any, event string) (*prepared, string) {
	next := make(map[string]any, len(obj))
	for k, v := range obj {
		next[k] = v
	}
	moved := map[*Machine]string{}
	for _, d := range ds {
		if d.step.Outcome != SimFired {
			continue
		}
		moved[d.mach] = d.step.To
		for k, v := range d.set {
			next[k] = v
		}
	}
	for mm, to := range moved {
		if mm.Field != "" {
			next[mm.Field] = StateValue(s.o, mm, to)
		}
	}
	if err := CheckPayload(shapedValue(next, s.shape), "the object after the effects"); err != nil {
		return nil, "the effects of " + event + " cannot be applied: " + err.Error()
	}
	return &prepared{ds: ds, next: next, moved: moved}, ""
}

// commit applies a prepared event to obj and the machines' states, and
// lists the changes and the rules whose result changed.
func (s *simulator) commit(pre *prepared, obj map[string]any) ([]SimChange, []SimRuleResult) {
	ds, next, moved := pre.ds, pre.next, pre.moved
	changed := map[string]bool{}
	for k, v := range next {
		if !sameValueJSON(PayloadValue(obj[k]), PayloadValue(v)) {
			changed[k] = true
		}
	}
	var effectFields []string
	for _, d := range ds {
		for k := range d.set {
			effectFields = append(effectFields, k)
		}
	}
	changes := s.changes(obj, next, effectFields)
	for k, v := range next {
		obj[k] = v
	}
	for mm, to := range moved {
		s.states[mm] = to
	}
	return changes, s.ruleChanges(obj, changed)
}

// changes lists what the effects changed (only the fields they set),
// fields in declaration order, then other keys sorted; each value is cut
// at MaxSimValue, and nothing is listed once the run's changes pass
// MaxSimChanges.
func (s *simulator) changes(before, after map[string]any, fields []string) []SimChange {
	set := map[string]bool{}
	for _, f := range fields {
		set[f] = true
	}
	var names []string
	for _, f := range s.o.Fields {
		if set[f.Name] {
			names = append(names, f.Name)
			delete(set, f.Name)
		}
	}
	var rest []string
	for k := range set {
		rest = append(rest, k)
	}
	slices.Sort(rest)
	var out []SimChange
	for _, k := range append(names, rest...) {
		for _, ch := range changes(k, before[k], after[k], s.shape.field(k)) {
			if s.budget.cut {
				return out
			}
			ch.Before, ch.Truncated = clipValue(ch.Before, ch.Truncated)
			ch.After, ch.Truncated = clipValue(ch.After, ch.Truncated)
			n := len(ch.Path) + jsonLen(ch.Before) + jsonLen(ch.After)
			if s.budget.shown+n > MaxSimChanges {
				s.budget.cut = true
				return out
			}
			s.budget.shown += n
			out = append(out, ch)
		}
	}
	return out
}

func jsonLen(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(b)
}

// clipValue cuts a value whose JSON is over MaxSimValue bytes to the
// first bytes of that JSON, marked.
func clipValue(v any, truncated bool) (any, bool) {
	b, err := json.Marshal(v)
	if err != nil || len(b) <= MaxSimValue {
		return v, truncated
	}
	cut := b[:MaxSimValue]
	for len(cut) > 0 && cut[len(cut)-1]&0xC0 == 0x80 {
		cut = cut[:len(cut)-1] // never split a UTF-8 sequence
	}
	if len(cut) > 0 && cut[len(cut)-1] >= 0xC0 {
		cut = cut[:len(cut)-1]
	}
	return fmt.Sprintf("%s… (truncated: %d bytes)", cut, len(b)), true
}

// compensate delivers an event as compensation (an interruption's, a
// failure path's): each machine that can take it moves on its own (one
// that cannot stays), effects from the values before.
func (s *simulator) compensate(ev SimEvent, obj map[string]any) taking {
	s.events = nil
	t := taking{all: s.deliverAll(ev, obj)}
	if !slices.ContainsFunc(t.all, func(d delivery) bool { return d.step.Outcome == SimFired }) {
		return t
	}
	t.changes, t.rules, t.why = s.apply(t.all, obj, ev.Name)
	t.taken = t.why == ""
	return t
}

// compensateStep is an interruption's event in machine simulate: the
// simulated machine's part, with the others' as Others.
func (s *simulator) compensateStep(ev SimEvent, obj map[string]any) SimStep {
	t := s.compensate(ev, obj)
	step := t.all[0].step
	for _, d := range t.all[1:] {
		step.Others = append(step.Others, s.other(d))
	}
	step.Changes, step.Rules = t.changes, t.rules
	if t.why != "" {
		step.Outcome, step.To, step.Fired, step.Note = SimBlocked, step.From, "", t.why
	}
	return step
}

// rule is rl compiled (nil when it does not type-check), once per scope.
func (s *simulator) rule(rl *Rule) *Check {
	if s.ruleVars == nil {
		s.ruleVars = RuleVars(s.r, s.c, s.o)
		s.ruleKey = s.sc.typesKey(s.ruleVars)
	}
	e, _ := s.sc.compileKeyed(s.ruleKey, s.ruleVars, rl.Expression)
	return e
}

// evalRule is a rule's result on the object: pass, fail, error, or
// unchecked when it reads a dropped field or its evaluation ended in an
// absent-field error (recorded, with the fields missing, in unchecked):
// docs/project-behaviour.md, A rule on an object.
func (s *simulator) evalRule(rl *Rule, obj map[string]any) (string, string) {
	delete(s.unchecked, rl)
	e := s.rule(rl)
	if e == nil {
		return ResultError, "it does not type-check"
	}
	var dropped []string
	for _, f := range e.Fields() {
		if slices.Contains(s.dropped, f) {
			dropped = append(dropped, f)
		}
	}
	if len(dropped) > 0 {
		s.unchecked[rl] = dropped
		return ResultUnchecked, ""
	}
	holds, err := e.EvalBound(s.ctx, ObjectVars(obj))
	var absent *AbsentFieldError
	switch {
	case errors.As(err, &absent) && s.absent(absent, obj):
		s.unchecked[rl] = []string{absent.Field}
		return ResultUnchecked, ""
	case err != nil:
		return ResultError, s.evalErr(err)
	case !holds:
		return ResultFail, ""
	}
	return ResultPass, ""
}

// absent reports whether an engine's absent-field error names a declared
// top-level field obj leaves out: through self only when self is the
// object (no field is named self).
func (s *simulator) absent(e *AbsentFieldError, obj map[string]any) bool {
	if _, has := obj[e.Field]; has || FieldNamed(s.o, e.Field) == nil {
		return false
	}
	return !e.ViaSelf || FieldNamed(s.o, VarSelf) == nil
}

// exprRules are o's rules with an expression, when they can be evaluated.
func (s *simulator) exprRules() []*Rule {
	if s.sc == nil {
		return nil
	}
	var out []*Rule
	for _, rl := range s.o.Rules {
		if strings.TrimSpace(rl.Expression) != "" {
			out = append(out, rl)
		}
	}
	return out
}

// baseline evaluates the rules on the starting object and lists those
// that do not hold there.
func (s *simulator) baseline(obj map[string]any) []SimRuleResult {
	var out []SimRuleResult
	for _, rl := range s.exprRules() {
		limits := s.limits
		res, why := s.evalRule(rl, obj)
		s.ruleWas[rl] = res
		if res == ResultFail || res == ResultError {
			out = append(out, SimRuleResult{Rule: rl.ID, Result: res, Message: rl.Message, Error: why, Limit: s.limits > limits})
		}
	}
	return out
}

// ruleChanges evaluates again the rules that read a field the step
// changed, and lists those whose result changed (unchecked included).
func (s *simulator) ruleChanges(obj map[string]any, changed map[string]bool) []SimRuleResult {
	var out []SimRuleResult
	for _, rl := range s.exprRules() {
		e := s.rule(rl)
		if e != nil && !slices.ContainsFunc(e.Fields(), func(f string) bool { return changed[f] }) && !(e.Deep() && len(e.Fields()) == 0) {
			continue // the step changed nothing it reads
		}
		limits := s.limits
		res, why := s.evalRule(rl, obj)
		was := s.ruleWas[rl]
		s.ruleWas[rl] = res
		if res == was {
			continue
		}
		rr := SimRuleResult{Rule: rl.ID, Result: res, Was: was, Message: rl.Message, Error: why, Limit: s.limits > limits}
		if res == ResultUnchecked {
			rr.Missing = slices.Clone(s.unchecked[rl])
		}
		out = append(out, rr)
	}
	return out
}

// uncheckedRules lists the rules whose last evaluation was unchecked,
// by ID.
func (s *simulator) uncheckedRules() []SimRuleUnchecked {
	var out []SimRuleUnchecked
	for _, rl := range s.o.Rules {
		if missing, ok := s.unchecked[rl]; ok {
			out = append(out, SimRuleUnchecked{Rule: rl.ID, Missing: missing})
		}
	}
	return out
}
