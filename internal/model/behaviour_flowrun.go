package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A flow run (flow simulate, docs/project-behaviour.md, Analysis and
// simulation): the flow's steps in order, each step's event delivered to
// its instance's machines by the rules of What a flow means, with the
// simulator machine simulate uses (one per instance), so the two never
// differ on what an event does.

// Flow run ends.
const (
	FlowDone        = "done"
	FlowFailed      = "failed"
	FlowStuck       = "stuck"
	FlowInterrupted = "interrupted"
)

// FlowEnds lists the ends a flow run can have.
func FlowEnds() []string { return []string{FlowDone, FlowFailed, FlowStuck, FlowInterrupted} }

// Flow step outcomes: fired (the instance's machines took the event),
// completed (the step drives nothing: it just completes) and blocked.
const (
	FlowStepFired     = SimFired
	FlowStepCompleted = "completed"
	FlowStepBlocked   = SimBlocked
)

// RunInstance is an instance a flow run drives: a declared one, or the
// implicit instance of an object its steps name as aggregate.
type RunInstance struct {
	// Name is the declared instance's name, or for an implicit instance
	// its object's qualified name (Ordering.Order), which no declared
	// instance can have (an identifier has no dot).
	Name     string
	Implicit bool
	Decl     *Instance // nil for an implicit instance
	Object   *Object   // nil when the aggregate does not resolve
	Context  *Context  // the object's context
}

// FlowRunInstances lists the instances a run of f drives: the declared
// ones in order, then the implicit ones in the order of the first step
// that names each.
func FlowRunInstances(r *Resolution, f *Flow) []RunInstance {
	var out []RunInstance
	for _, in := range f.Instances {
		ri := RunInstance{Name: in.Name, Decl: in}
		if in.Aggregate != "" {
			ri.Object = r.FlowObject(f, in.Aggregate)
		}
		if ri.Object != nil {
			ri.Context = r.ContextOf(ri.Object)
		}
		out = append(out, ri)
	}
	seen := map[*Object]bool{}
	for _, s := range f.Steps {
		if s.Aggregate == "" {
			continue
		}
		targets, ok := StepTargets(r, f, s)
		if !ok || len(targets) != 1 || targets[0].O == nil || seen[targets[0].O] {
			continue
		}
		o := targets[0].O
		seen[o] = true
		c := r.ContextOf(o)
		out = append(out, RunInstance{Name: c.Name + "." + o.Name, Implicit: true, Object: o, Context: c})
	}
	return out
}

// RunTargetsOf are the indexes in insts of the instances step s drives,
// in the order it names them; none when it drives none (no aggregate or
// instance, an unknown instance, two targets named).
func RunTargetsOf(r *Resolution, f *Flow, insts []RunInstance, s *Step) []int {
	targets, ok := StepTargets(r, f, s)
	if !ok {
		return nil
	}
	return runIndexes(insts, targets)
}

// runIndexes are the indexes in insts of targets (those that are run
// instances).
func runIndexes(insts []RunInstance, targets []StepTarget) []int {
	var out []int
	for _, t := range targets {
		for i, ri := range insts {
			if (t.In != nil && ri.Decl == t.In) || (t.In == nil && t.O != nil && ri.Implicit && ri.Object == t.O) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// FlowRunInput is what a flow run starts from and the choices it makes.
type FlowRunInput struct {
	// Objects are the instances' starting objects, by RunInstance.Name:
	// over the instance's with: values, key by key at the top level.
	Objects map[string]map[string]any
	// Payloads are the steps' event payloads, by step index.
	Payloads map[int]map[string]any
	// Failures are the failure path a blocked step takes, by step index
	// (default: its first).
	Failures map[int]int
	// FailurePayloads are the payloads of the failure paths' events, by
	// step index (default empty).
	FailurePayloads map[int]map[string]any
	// Interrupt, when set, is the interruption that happens in place of
	// a step.
	Interrupt *FlowRunInterrupt
	// Held are held instances (Held) whose lock another run holds
	// throughout (docs/project-behaviour.md, Locks): a step that names one is
	// blocked, and a compensation skips it.
	Held []string
}

// FlowRunInterrupt is an interruption of a flow run: the flow's
// interruption Index, in place of step At (0 the first), with its event's
// payload.
type FlowRunInterrupt struct {
	Index   int
	At      int
	Payload map[string]any
}

// FlowRunState is one machine's state.
type FlowRunState struct {
	Machine  string `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	State    string `json:"state" jsonschema:"its state"`
	Terminal bool   `json:"terminal,omitempty" jsonschema:"the state is terminal"`
}

// FlowRunInstance is an instance as the run starts it.
type FlowRunInstance struct {
	Instance   string          `json:"instance" jsonschema:"the instance: a declared instance's name, or the implicit instance's object (Ordering.Order)"`
	Aggregate  string          `json:"aggregate" jsonschema:"its object, as the flow names it"`
	Implicit   bool            `json:"implicit,omitempty" jsonschema:"the implicit instance of the object (a step names it as aggregate)"`
	Machines   []FlowRunState  `json:"machines" jsonschema:"each machine's start state"`
	StartRules []SimRuleResult `json:"start_rules,omitempty" jsonschema:"the object's rules that fail, or cannot be evaluated, on the object as it starts"`
	Note       string          `json:"note,omitempty" jsonschema:"why the instance drives nothing, when it does not (its aggregate does not resolve, or has no machine)"`
}

// FlowRunMachine is what one machine did with an event.
type FlowRunMachine struct {
	Machine    string         `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	From       string         `json:"from" jsonschema:"its state before the event"`
	To         string         `json:"to" jsonschema:"its state after it"`
	Outcome    string         `json:"outcome" jsonschema:"fired, rejected (no transition from its state on the event) or blocked (no guard passed, one or an effect could not be evaluated, or another machine of the object could not take it)"`
	Fired      string         `json:"fired,omitempty" jsonschema:"the transition that fired: From:Event:To"`
	Candidates []SimCandidate `json:"candidates" jsonschema:"every transition from its state on the event, in order, with its guard's result; the first that passes fires"`
	Note       string         `json:"note,omitempty" jsonschema:"why it did not fire, or anything worth knowing"`
}

// FlowRunDelivery is an event delivered as compensation to one instance.
type FlowRunDelivery struct {
	Instance string           `json:"instance" jsonschema:"the instance"`
	Event    string           `json:"event" jsonschema:"the event, as the instance's object names it"`
	Machines []FlowRunMachine `json:"machines" jsonschema:"each machine with a transition on the event: what it did (each moves on its own; one that cannot take it stays)"`
	Changes  []SimChange      `json:"changes,omitempty" jsonschema:"the values the fired transitions' effects changed"`
	Rules    []SimRuleResult  `json:"rules,omitempty" jsonschema:"the instance's rules whose result changed"`
	Note     string           `json:"note,omitempty" jsonschema:"anything worth knowing: no machine takes it, its effects could not be applied"`
	Skipped  string           `json:"skipped,omitempty" jsonschema:"locked: the event was not delivered, since another run holds the instance's lock (held)"`
}

// FlowRunFailure is the failure path a blocked step took.
type FlowRunFailure struct {
	When         string           `json:"when" jsonschema:"the failure path: what went wrong"`
	Number       int              `json:"number" jsonschema:"its number among the step's failure paths (1 the first)"`
	Event        string           `json:"event,omitempty" jsonschema:"the event it delivers as compensation, as the flow names it; empty when none"`
	Compensation string           `json:"compensation,omitempty" jsonschema:"the compensation, as prose"`
	Delivery     *FlowRunDelivery `json:"delivery,omitempty" jsonschema:"what its event did to its (first) target: the step's instance, or the instance it names; absent when it has no event or the event does not resolve"`
	// Deliveries, with several targets, are what its event did to each.
	Deliveries []FlowRunDelivery `json:"deliveries,omitempty" jsonschema:"with several targets (the step's instances, or the instances it names): what its event did to each, in order"`
}

// FlowRunStep is what one step did.
type FlowRunStep struct {
	Step     int              `json:"step" jsonschema:"its number (1 the first)"`
	Command  string           `json:"command" jsonschema:"the step's command: its name"`
	Instance string           `json:"instance,omitempty" jsonschema:"the instance it drives; empty when none"`
	Event    string           `json:"event,omitempty" jsonschema:"its event, as the flow names it"`
	Outcome  string           `json:"outcome" jsonschema:"fired (the instance's machines took the event), completed (it drives nothing, so it just completes) or blocked"`
	Machines []FlowRunMachine `json:"machines" jsonschema:"each machine of the instance with a transition on the event: what it did (they take an event together, or none moves)"`
	Changes  []SimChange      `json:"changes,omitempty" jsonschema:"the values the fired transitions' effects changed, by path, before and after (a value over 256 bytes is cut and marked truncated)"`
	Rules    []SimRuleResult  `json:"rules,omitempty" jsonschema:"the instance's rules whose result changed with the step: a report, not a stop"`
	Note     string           `json:"note,omitempty" jsonschema:"why it was blocked or just completed, or anything worth knowing"`
	Locked   string           `json:"locked,omitempty" jsonschema:"the held instance whose lock another run holds (held), which blocked the step"`
	Holding  []string         `json:"holding,omitempty" jsonschema:"the instances whose lock the run holds after the step (holds:, releases:); absent when none"`
	Failure  *FlowRunFailure  `json:"failure,omitempty" jsonschema:"the failure path the blocked step took; absent when it has none (the flow is stuck)"`
	// Instances are what each instance did, for a step with several.
	Instances []FlowRunStepInstance `json:"instances,omitempty" jsonschema:"for a step with several instances: what each did with its one event, in the step's order (the step's own instance, machines, changes and rules are the first's)"`
}

// FlowRunStepInstance is what one of a step's several instances did.
type FlowRunStepInstance struct {
	Instance string           `json:"instance" jsonschema:"the instance"`
	Event    string           `json:"event,omitempty" jsonschema:"the event, as the instance's object names it"`
	Machines []FlowRunMachine `json:"machines" jsonschema:"each machine of the instance with a transition on the event: what it did"`
	Changes  []SimChange      `json:"changes,omitempty" jsonschema:"the values its fired transitions' effects changed"`
	Rules    []SimRuleResult  `json:"rules,omitempty" jsonschema:"its rules whose result changed"`
	Note     string           `json:"note,omitempty" jsonschema:"why it did not take the event, or anything worth knowing"`
}

// FlowRunInterruption is the interruption that ended a run.
type FlowRunInterruption struct {
	When         string            `json:"when" jsonschema:"the interruption: what happened"`
	Number       int               `json:"number" jsonschema:"its number among the flow's interruptions (1 the first)"`
	Event        string            `json:"event,omitempty" jsonschema:"the event it delivers as compensation, as the flow names it; empty when none"`
	Compensation string            `json:"compensation,omitempty" jsonschema:"the compensation, as prose"`
	Deliveries   []FlowRunDelivery `json:"deliveries" jsonschema:"what its event did to each instance whose machines have a transition on it"`
}

// FlowRunObject is an instance at the end of a run.
type FlowRunObject struct {
	Instance  string             `json:"instance" jsonschema:"the instance"`
	Machines  []FlowRunState     `json:"machines" jsonschema:"each machine's final state"`
	Object    any                `json:"object,omitempty" jsonschema:"the object at the end, as a payload: the values given, with: values, the status fields and what effects set; absent when the instance's aggregate does not resolve; once the final objects pass 64 KiB, cut and shown as text (truncated)"`
	Truncated bool               `json:"truncated,omitempty" jsonschema:"the object is cut: the final objects passed 64 KiB"`
	Unchecked []SimRuleUnchecked `json:"unchecked,omitempty" jsonschema:"rules not checked at the end: evaluating them needed a field the object leaves out"`
}

// FlowRunOutput is a flow run's result.
type FlowRunOutput struct {
	Flow         string               `json:"flow" jsonschema:"the flow: Ordering.PlaceOrder"`
	Instances    []FlowRunInstance    `json:"instances" jsonschema:"the instances it drives, as they start: the declared ones, then the implicit ones"`
	Steps        []FlowRunStep        `json:"steps" jsonschema:"the steps run, in order, up to the one it ended at"`
	End          string               `json:"end" jsonschema:"done (every step succeeded), failed (a blocked step took a failure path), stuck (a blocked step has none) or interrupted"`
	At           int                  `json:"at,omitempty" jsonschema:"the step it ended at (1 the first): the one that failed or was stuck, or whose place the interruption took; absent when done"`
	AtStep       string               `json:"at_step,omitempty" jsonschema:"that step's command"`
	Interruption *FlowRunInterruption `json:"interruption,omitempty" jsonschema:"the interruption that ended it, when it did"`
	Final        []FlowRunObject      `json:"final" jsonschema:"each instance at the end"`
	ChangesCut   bool                 `json:"changes_cut,omitempty" jsonschema:"the changes passed 64 KiB: later ones are not listed"`
	Note         string               `json:"note,omitempty" jsonschema:"anything worth knowing about the whole run"`
	// Limited marks a run in which an evaluation stopped at the engine's
	// cost or time limit (ErrEvalLimit): some result in it is not the
	// expression's. Not on the wire.
	Limited bool `json:"-"`
}

// runInstance is an instance's simulator and object during a run.
type runInstance struct {
	RunInstance
	sim *simulator // nil: it drives nothing
	obj map[string]any
}

// RunFlow runs f's steps in order (docs/project-behaviour.md, What a flow
// means): each step's event goes to its instance's machines, which take
// it together (machine simulate's delivery); a blocked step takes its
// failure path (in.Failures, default its first), whose event goes to the
// same instance's machines as compensation, and the flow ends failed, or
// with none it is stuck; an interruption in place of step in.Interrupt.At
// delivers its event to every instance as compensation and ends it
// interrupted. Payloads are bounded and the run has one deadline
// (SimTimeout) and one changes budget, whatever its instances.
func RunFlow(ctx context.Context, p *Project, sc *Scope, c *Context, f *Flow, in FlowRunInput) (FlowRunOutput, error) {
	return runFlow(ctx, p, sc, c, f, in, nil)
}

// runFlow is RunFlow; beforeCompensate, when set, runs as each
// compensation is delivered (the tests' seam for a deadline that passes
// there).
func runFlow(ctx context.Context, p *Project, sc *Scope, c *Context, f *Flow, in FlowRunInput, beforeCompensate func()) (out FlowRunOutput, err error) {
	out = FlowRunOutput{Flow: c.Name + "." + f.Name, Instances: []FlowRunInstance{}, Steps: []FlowRunStep{}, Final: []FlowRunObject{}}
	if len(f.Steps) > MaxSimEvents || len(f.Instances) > MaxSimEvents {
		return out, &LimitError{fmt.Sprintf("a flow run takes at most %d steps and %d instances; this flow has %d steps and %d instances",
			MaxSimEvents, MaxSimEvents, len(f.Steps), len(f.Instances))}
	}
	ctx, cancel := context.WithTimeout(ctx, SimTimeout)
	defer cancel()
	run := flowRun{ctx: ctx, r: Resolve(p), f: f, budget: &simBudget{}, beforeCompensate: beforeCompensate, elsewhere: map[string]bool{}, held: HeldNames(f)}
	for _, n := range in.Held {
		run.elsewhere[n] = true
	}
	if out.Instances, err = run.start(ctx, sc, c, in.Objects); err != nil {
		return out, err
	}
	defer func() { run.finish(&out) }()
	for i, s := range f.Steps {
		if ctx.Err() != nil {
			return out, run.timeout(i)
		}
		if it := in.Interrupt; it != nil && it.At == i {
			ir, err := run.interrupt(f.Interruptions[it.Index], it.Index, it.Payload)
			if err != nil {
				return out, err
			}
			if ctx.Err() != nil {
				return out, run.timeout(i)
			}
			out.Interruption, out.End, out.At, out.AtStep = ir, FlowInterrupted, i+1, s.Command
			return out, nil
		}
		step, err := run.step(i, s, in.Payloads[i])
		if err != nil {
			return out, err
		}
		if step.Outcome != FlowStepBlocked {
			run.lock(s, &step)
		}
		if ctx.Err() != nil {
			return out, run.timeout(i)
		}
		if step.Outcome == FlowStepBlocked {
			if err := run.blocked(&out, &step, i, s, in); err != nil {
				return out, err
			}
			out.Steps = append(out.Steps, step)
			if ctx.Err() != nil {
				return out, run.timeout(i)
			}
			return out, nil
		}
		out.Steps = append(out.Steps, step)
	}
	out.End = FlowDone
	return out, nil
}

// start makes every instance's simulator, and reports each as it starts.
func (fr *flowRun) start(ctx context.Context, sc *Scope, c *Context, objects map[string]map[string]any) ([]FlowRunInstance, error) {
	out := []FlowRunInstance{}
	for _, ri := range FlowRunInstances(fr.r, fr.f) {
		inst := &runInstance{RunInstance: ri}
		fi := FlowRunInstance{Instance: ri.Name, Implicit: ri.Implicit, Machines: []FlowRunState{}}
		if ri.Decl != nil {
			fi.Aggregate = ri.Decl.Aggregate
		} else {
			fi.Aggregate = fr.r.QualifiedName(c, ri.Object)
		}
		switch {
		case ri.Object == nil:
			fi.Note = "its aggregate does not resolve: its steps just complete"
		case len(ri.Object.Machines) == 0:
			fi.Note = ri.Object.Name + " has no machine: its steps just complete"
		}
		if ri.Object != nil {
			if err := inst.start(ctx, fr.r, sc, fr.budget, objects[ri.Name]); err != nil {
				return out, err
			}
			fi.Machines = inst.states()
			fi.StartRules = inst.sim.baseline(inst.obj)
		}
		fr.insts = append(fr.insts, inst)
		out = append(out, fi)
	}
	return out, nil
}

// MaxRunFinal is the most bytes (as JSON) of a run's final objects
// listed whole: past it each is cut like a change's value.
const MaxRunFinal = 64 << 10

// finish reports each instance at the end (the final objects bounded),
// and the changes cut.
func (fr *flowRun) finish(out *FlowRunOutput) {
	shown, cut := 0, false
	for _, inst := range fr.insts {
		fo := FlowRunObject{Instance: inst.Name, Machines: []FlowRunState{}}
		if inst.sim != nil {
			out.Limited = out.Limited || inst.sim.limits > 0
			inst.sim.setStatus(inst.obj)
			fo.Machines, fo.Object, fo.Unchecked = inst.states(), shapedValue(inst.obj, inst.sim.shape), inst.sim.uncheckedRules()
			n := jsonLen(fo.Object)
			if cut || shown+n > MaxRunFinal {
				cut = true
				fo.Object, fo.Truncated = clipValue(fo.Object, false)
			} else {
				shown += n
			}
		}
		out.Final = append(out.Final, fo)
	}
	out.ChangesCut = fr.budget.cut
	if fr.budget.cut {
		out.Note = strings.TrimPrefix(out.Note+"; "+fmt.Sprintf("the changes passed %d KiB; later ones are not listed", MaxSimChanges>>10), "; ")
	}
	if cut {
		out.Note = strings.TrimPrefix(out.Note+"; "+fmt.Sprintf("the final objects passed %d KiB; later ones are cut", MaxRunFinal>>10), "; ")
	}
}

func (fr *flowRun) timeout(i int) error {
	return &LimitError{fmt.Sprintf("the simulation took longer than %s (at step %d of %d)", SimTimeout, i+1, len(fr.f.Steps))}
}

// blocked ends the run at blocked step i: its failure path (in.Failures,
// default its first) and failed, or stuck with none.
func (fr *flowRun) blocked(out *FlowRunOutput, step *FlowRunStep, i int, s *Step, in FlowRunInput) error {
	out.End, out.At, out.AtStep = FlowStuck, i+1, s.Command
	if len(s.Failures) > 0 {
		fi := in.Failures[i]
		if fi < 0 || fi >= len(s.Failures) {
			fi = 0
		}
		payload := in.FailurePayloads[i]
		if err := CheckPayload(payload, "the payload of step "+s.Command+"'s failure path"); err != nil {
			return &LimitError{err.Error()}
		}
		step.Failure = fr.failure(s, fi, payload)
		out.End = FlowFailed
	}
	if it := in.Interrupt; it != nil && it.At > i {
		out.Note = fmt.Sprintf("the flow ended %s at step %d, before the interruption at step %d", out.End, i+1, it.At+1)
	}
	return nil
}

// start makes the instance's simulator: its machines' start states (the
// instance's start, else the initial ones) and its object (its with:
// values under the payload given).
func (inst *runInstance) start(ctx context.Context, r *Resolution, sc *Scope, budget *simBudget, payload map[string]any) error {
	o := inst.Object
	inst.sim = newSimulator(ctx, r, sc, inst.Context, o, nil, budget)
	if err := inst.sim.starts(nil, SimInput{Starts: InstanceStarts(o, inst.Decl)}); err != nil {
		return fmt.Errorf("the instance %s: %w", inst.Name, err)
	}
	obj := InstanceObject(inst.Decl, payload)
	if obj == nil {
		obj = map[string]any{}
	}
	if err := CheckPayload(obj, "the object of the instance "+inst.Name); err != nil {
		return &LimitError{err.Error()}
	}
	bound, err := inst.sim.bindObject(obj)
	if err != nil {
		var limit *LimitError
		if errors.As(err, &limit) {
			return err
		}
		return fmt.Errorf("the object of the instance %s: %w", inst.Name, err)
	}
	inst.obj = bound
	inst.sim.setStatus(inst.obj)
	return nil
}

// states are the instance's machines' current states, in model order.
func (inst *runInstance) states() []FlowRunState {
	out := []FlowRunState{}
	for _, mm := range inst.Object.Machines {
		st, ok := inst.sim.states[mm]
		if !ok {
			continue
		}
		fs := FlowRunState{Machine: inst.Context.Name + "." + MachineRef(inst.Object, mm), State: st}
		if s := StateNamed(mm, st); s != nil {
			fs.Terminal = s.Terminal
		}
		out = append(out, fs)
	}
	return out
}

// flowRun is a run in progress.
type flowRun struct {
	ctx    context.Context
	r      *Resolution
	f      *Flow
	insts  []*runInstance
	budget *simBudget // the changes listed, across the instances
	// beforeCompensate is the tests' seam: it runs as each compensation
	// is delivered.
	beforeCompensate func()
	// elsewhere are the held instances another run holds (--held);
	// holding those this run holds, in the order taken.
	elsewhere map[string]bool
	holding   []string
	held      map[string]bool // the flow's held instances (HeldNames)
}

// lockedBy is the first instance step s names whose lock another run
// holds, or "".
func (fr *flowRun) lockedBy(s *Step) string {
	for _, n := range s.Named() {
		if fr.elsewhere[n] {
			return n
		}
	}
	return ""
}

// lock takes and lets go of the locks of succeeded step s (holds, then
// releases), and reports what the run holds after it.
func (fr *flowRun) lock(s *Step, step *FlowRunStep) {
	for _, n := range s.Holds {
		if fr.held[n] && !slices.Contains(fr.holding, n) {
			fr.holding = append(fr.holding, n)
		}
	}
	for _, n := range s.Releases {
		fr.holding = slices.DeleteFunc(fr.holding, func(x string) bool { return x == n })
	}
	if len(fr.holding) > 0 {
		step.Holding = slices.Clone(fr.holding)
	}
}

// skipped is the delivery a compensation to inst does not make, since
// another run holds its lock.
func skipped(inst *runInstance, ev string) FlowRunDelivery {
	return FlowRunDelivery{Instance: inst.Name, Event: ev, Machines: []FlowRunMachine{}, Skipped: "locked",
		Note: "another run holds the lock of " + inst.Name + ": its event is not delivered there"}
}

// event is the event a flow names, spelt as inst's object reads it, or
// "" when it names nothing.
func (fr *flowRun) event(inst *runInstance, name string) string {
	if name == "" {
		return ""
	}
	target := fr.r.FlowObject(fr.f, name)
	if target == nil {
		return ""
	}
	return fr.r.QualifiedName(inst.Context, target)
}

// machines turns an event's deliveries into what each machine did.
func (inst *runInstance) machines(all []delivery) []FlowRunMachine {
	out := []FlowRunMachine{}
	for _, d := range all {
		out = append(out, FlowRunMachine{Machine: inst.Context.Name + "." + MachineRef(inst.Object, d.mach), From: d.step.From, To: d.step.To,
			Outcome: d.step.Outcome, Fired: d.step.Fired, Candidates: d.step.Candidates, Note: d.step.Note})
	}
	return out
}

// step runs step i: its event to its instance's machines, together;
// with several instances, to each of them, all or none.
func (fr *flowRun) step(i int, s *Step, payload map[string]any) (FlowRunStep, error) {
	step := FlowRunStep{Step: i + 1, Command: s.Command, Event: s.Event, Outcome: FlowStepCompleted, Machines: []FlowRunMachine{}}
	if err := CheckPayload(payload, "the payload of step "+s.Command); err != nil {
		return step, &LimitError{err.Error()}
	}
	at := RunTargetsOf(fr.r, fr.f, runInstances(fr.insts), s)
	if n := fr.lockedBy(s); n != "" {
		if len(at) > 0 {
			step.Instance = fr.insts[at[0]].Name
		}
		step.Outcome, step.Locked = FlowStepBlocked, n
		step.Note = "another run holds the lock of " + n + " (held), so the step is refused"
		return step, nil
	}
	if len(at) == 0 {
		step.Note = "it drives no instance (no aggregate, or an instance the flow does not declare), so it just completes"
		return step, nil
	}
	if len(at) > 1 {
		return fr.stepMany(step, s, at, payload), nil
	}
	inst := fr.insts[at[0]]
	step.Instance = inst.Name
	if why := fr.drivesNothing(inst, s); why != "" {
		step.Note = why
		return step, nil
	}
	ev := fr.event(inst, s.Event)
	t := inst.sim.event(SimEvent{Name: ev, Payload: payload}, inst.obj)
	step.Machines, step.Changes, step.Rules = inst.machines(t.all), t.changes, t.rules
	if t.taken {
		step.Outcome = FlowStepFired
		step.Note = firedNote(step.Machines)
		return step, nil
	}
	step.Outcome = FlowStepBlocked
	step.Note = blockedNote(inst, ev, t, step.Machines)
	return step, nil
}

// drivesNothing says why step s just completes on inst, or "".
func (fr *flowRun) drivesNothing(inst *runInstance, s *Step) string {
	switch {
	case inst.sim == nil:
		return "its instance's aggregate does not resolve, so it just completes"
	case len(inst.Object.Machines) == 0:
		return inst.Object.Name + " has no machine, so it just completes"
	case s.Event == "":
		return "it has no event, so it just completes"
	case fr.event(inst, s.Event) == "":
		return "its event " + s.Event + " does not resolve, so it just completes"
	}
	return ""
}

func firedNote(ms []FlowRunMachine) string {
	var notes []string
	for _, m := range ms {
		if m.Note != "" {
			notes = append(notes, MachineName(m.Machine)+": "+m.Note)
		}
	}
	return strings.Join(notes, "; ")
}

func blockedNote(inst *runInstance, ev string, t taking, ms []FlowRunMachine) string {
	switch {
	case t.why != "":
		return t.why
	case len(ms) == 0:
		return fmt.Sprintf("no machine of %s has a transition on %s", inst.Object.Name, ev)
	}
	for _, m := range ms {
		if m.Outcome != SimFired && m.Note != "" {
			return MachineName(m.Machine) + " " + m.Outcome + " in " + m.From + ": " + m.Note
		}
	}
	return ""
}

// stepPart is one instance of a step with several: what it decided.
type stepPart struct {
	inst *runInstance
	ev   string
	t    taking
	ok   bool
	pre  *prepared
	why  string // it drives nothing: why
}

// stepMany runs a step with several instances: one event, one payload,
// each instance deciding on its object before the step; it fires only
// when every one that it drives takes it (all or none).
func (fr *flowRun) stepMany(step FlowRunStep, s *Step, at []int, payload map[string]any) FlowRunStep {
	step.Instance = fr.insts[at[0]].Name
	parts, drives, refused := fr.decideAll(s, at, payload)
	switch {
	case drives > 0 && refused < 0:
		for _, p := range parts {
			if p.pre != nil {
				p.t.changes, p.t.rules = p.inst.sim.commit(p.pre, p.inst.obj)
				p.t.taken = true
			}
		}
		step.Outcome = FlowStepFired
	case drives > 0:
		step.Outcome = FlowStepBlocked
		r := parts[refused]
		why := fmt.Sprintf("the instance %s does not take %s: the instances of a step take its event together, so none moves", r.inst.Name, r.ev)
		for k, p := range parts {
			if k != refused && p.why == "" {
				p.t.block(why)
			}
		}
	}
	var notes []string
	for k, p := range parts {
		si := p.report(step.Outcome, k == refused)
		if k == 0 {
			step.Machines, step.Changes, step.Rules = si.Machines, si.Changes, si.Rules
		}
		if si.Note != "" && (step.Outcome != FlowStepBlocked || k == refused) {
			notes = append(notes, p.inst.Name+": "+si.Note)
		}
		step.Instances = append(step.Instances, si)
	}
	step.Note = strings.Join(notes, "; ")
	if step.Outcome == FlowStepCompleted {
		step.Note = "none of its instances is driven (" + parts[0].why + ")"
	}
	return step
}

// decideAll has each instance of a step decide on the event and prepare
// its moves, applying nothing: how many it drives, and the first that
// refuses (-1: none).
func (fr *flowRun) decideAll(s *Step, at []int, payload map[string]any) ([]*stepPart, int, int) {
	parts := make([]*stepPart, len(at))
	drives, refused := 0, -1
	for k, idx := range at {
		inst := fr.insts[idx]
		p := &stepPart{inst: inst}
		parts[k] = p
		if p.why = fr.drivesNothing(inst, s); p.why != "" {
			continue
		}
		drives++
		p.ev = fr.event(inst, s.Event)
		p.t, p.ok = inst.sim.decide(SimEvent{Name: p.ev, Payload: payload}, inst.obj)
		if p.ok {
			var why string
			if p.pre, why = inst.sim.prepare(p.t.all, inst.obj, p.ev); why != "" {
				p.t.block(why)
				p.ok = false
			}
		}
		if !p.ok && refused < 0 {
			refused = k
		}
	}
	return parts, drives, refused
}

// report is what one instance of a step did.
func (p *stepPart) report(outcome string, refused bool) FlowRunStepInstance {
	si := FlowRunStepInstance{Instance: p.inst.Name, Event: p.ev, Machines: []FlowRunMachine{}}
	if p.why != "" {
		si.Note = p.why
		return si
	}
	si.Machines, si.Changes, si.Rules = p.inst.machines(p.t.all), p.t.changes, p.t.rules
	switch {
	case outcome == FlowStepFired:
		si.Note = firedNote(si.Machines)
	case !p.ok || refused:
		si.Note = blockedNote(p.inst, p.ev, p.t, si.Machines)
	default:
		si.Note = p.t.why
	}
	return si
}

// MachineName is the machine's name from its reference
// (Ordering.Order#lifecycle: lifecycle).
func MachineName(ref string) string {
	if _, name, ok := strings.Cut(ref, "#"); ok {
		return name
	}
	return ref
}

func runInstances(insts []*runInstance) []RunInstance {
	out := make([]RunInstance, len(insts))
	for i, inst := range insts {
		out[i] = inst.RunInstance
	}
	return out
}

// compensate delivers a compensation event (a failure path's, an
// interruption's) to inst: each machine that can take it moves on its
// own.
func (fr *flowRun) compensate(inst *runInstance, ev string, payload map[string]any) FlowRunDelivery {
	if fr.beforeCompensate != nil {
		fr.beforeCompensate()
	}
	t := inst.sim.compensate(SimEvent{Name: ev, Payload: payload}, inst.obj)
	d := FlowRunDelivery{Instance: inst.Name, Event: ev, Machines: inst.machines(t.all), Changes: t.changes, Rules: t.rules}
	switch {
	case t.why != "":
		d.Note = t.why
		for i := range d.Machines {
			if d.Machines[i].Outcome == SimFired {
				d.Machines[i].Outcome, d.Machines[i].To, d.Machines[i].Fired, d.Machines[i].Note = SimBlocked, d.Machines[i].From, "", t.why
			}
		}
	case len(d.Machines) == 0:
		d.Note = fmt.Sprintf("no machine of %s has a transition on %s: nothing moves", inst.Object.Name, ev)
	case !t.taken:
		d.Note = "no machine can take it now: nothing moves"
	}
	return d
}

// failure takes failure path fi of the blocked step s: its event, if
// any, goes as compensation to the instances it names, else to the
// step's.
func (fr *flowRun) failure(s *Step, fi int, payload map[string]any) *FlowRunFailure {
	fp := s.Failures[fi]
	out := &FlowRunFailure{When: fp.When, Number: fi + 1, Event: fp.Event, Compensation: fp.Compensation}
	insts := runInstances(fr.insts)
	var at []int
	if names := fp.Targets(); len(names) > 0 {
		if targets, ok := DeclaredTargets(fr.r, fr.f, names); ok {
			at = runIndexes(insts, targets)
		}
	} else {
		at = RunTargetsOf(fr.r, fr.f, insts, s)
	}
	if len(at) == 0 || fp.Event == "" {
		return out
	}
	for _, idx := range at {
		inst := fr.insts[idx]
		ev := fr.event(inst, fp.Event)
		if ev == "" || inst.sim == nil {
			continue
		}
		if fr.elsewhere[inst.Name] && inst.Decl != nil {
			out.Deliveries = append(out.Deliveries, skipped(inst, ev))
			continue
		}
		out.Deliveries = append(out.Deliveries, fr.compensate(inst, ev, payload))
	}
	if len(out.Deliveries) > 0 {
		out.Delivery = &out.Deliveries[0]
	}
	if len(out.Deliveries) < 2 {
		out.Deliveries = nil
	}
	return out
}

// interrupt delivers interruption it's event to every instance whose
// machines have a transition on it, each moving on its own.
func (fr *flowRun) interrupt(it *Interruption, index int, payload map[string]any) (*FlowRunInterruption, error) {
	out := &FlowRunInterruption{When: it.When, Number: index + 1, Event: it.Event, Compensation: it.Compensation, Deliveries: []FlowRunDelivery{}}
	if it.Event == "" {
		return out, nil
	}
	if err := CheckPayload(payload, "the payload of the interruption's event"); err != nil {
		return out, &LimitError{err.Error()}
	}
	targets := fr.insts
	if names := it.Targets(); len(names) > 0 {
		targets = nil
		if ts, ok := DeclaredTargets(fr.r, fr.f, names); ok {
			for _, idx := range runIndexes(runInstances(fr.insts), ts) {
				targets = append(targets, fr.insts[idx])
			}
		}
	}
	for _, inst := range targets {
		if inst.sim == nil {
			continue
		}
		ev := fr.event(inst, it.Event)
		if ev == "" {
			break // the event does not resolve: it moves nothing anywhere
		}
		if fr.elsewhere[inst.Name] && inst.Decl != nil {
			// Listed as an unlocked delivery would be: only when some
			// machine of the instance has a transition on the event.
			if t, _ := inst.sim.decide(SimEvent{Name: ev, Payload: payload}, inst.obj); len(t.all) > 0 {
				out.Deliveries = append(out.Deliveries, skipped(inst, ev))
			}
			continue
		}
		if d := fr.compensate(inst, ev, payload); len(d.Machines) > 0 {
			out.Deliveries = append(out.Deliveries, d)
		}
		if fr.ctx.Err() != nil {
			return out, &LimitError{fmt.Sprintf("the simulation took longer than %s (delivering the interruption %q)", SimTimeout, it.When)}
		}
	}
	return out, nil
}
