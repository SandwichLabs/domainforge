package core

// machine simulate: step a machine (or a flow's instances) through events, with guards, rules and payload checks.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// MachineSimulateIn is a simulation to run.
type MachineSimulateIn struct {
	Machine string   `json:"machine,omitempty" arg:"machine" mcp:"optional" jsonschema:"the machine: Ordering.Order#lifecycle{{mcp:; left out with flow, the run follows the flow's steps instead (a flow run, the CLI's flow simulate)}}"`
	From    string   `json:"from,omitempty" flag:"from" jsonschema:"the state to start in (default: the initial state)"`
	Event   []string `json:"event,omitempty" flag:"event" payload:"keyed" jsonschema:"an event to apply, one per event in order: its name, or Name=PAYLOAD with the event's payload as JSON or YAML, e.g. PaymentReceived={\"amount\": {\"amount\": 25, \"currency\": \"EUR\"}}"`
	Object  string   `json:"object,omitempty" flag:"object" payload:"value" jsonschema:"the object's payload as JSON or YAML (its fields; the status field is set as the machine moves)"`
	Flow    string   `json:"flow,omitempty" flag:"flow" jsonschema:"simulate in this flow, starting where it starts the machine (an instance's start state), the events the ones given{{mcp:; with no machine: run the flow's steps end to end, the result in run}}"`
	// Instance and Interrupt need Flow.
	Instance         string `json:"instance,omitempty" flag:"instance" jsonschema:"the flow's instance whose start state to begin in (default: the implicit instance, which starts in the initial state)"`
	Interrupt        string `json:"interrupt,omitempty" flag:"interrupt" jsonschema:"the flow's interruption to deliver (its when text, or its number) after the events{{mcp: (with a machine), or in place of the step interrupt_at names (a flow run)}}; its event is delivered as compensation and the run ends interrupted"`
	InterruptPayload string `json:"interrupt_payload,omitempty" flag:"interrupt-payload" payload:"value" jsonschema:"the payload of the interruption's event, as JSON or YAML"`
	// A flow run (flow with no machine; flow simulate's input, which the
	// CLI offers as flow simulate): the output is run.
	InstancePayload []string `json:"instance_payload,omitempty" mcp:"only" jsonschema:"with flow and no machine: an instance's starting object, one per instance, INSTANCE=PAYLOAD over its with: values; INSTANCE a declared instance's name, or an object a step names as aggregate for its implicit instance"`
	Payload         []string `json:"payload,omitempty" mcp:"only" jsonschema:"with flow and no machine: a step's event payload, one per step, STEP=PAYLOAD, STEP its command or number"`
	Failure         []string `json:"failure,omitempty" mcp:"only" jsonschema:"with flow and no machine: the failure path a blocked step takes, one per step, STEP=WHEN (its when or number; default the first)"`
	FailurePayload  []string `json:"failure_payload,omitempty" mcp:"only" jsonschema:"with flow and no machine: the payload of the event a step's failure path delivers, one per step, STEP=PAYLOAD (default empty)"`
	InterruptAt     string   `json:"interrupt_at,omitempty" mcp:"only" jsonschema:"with flow and no machine: the step the interruption takes the place of (its command or number, 1 before the first); needed with interrupt"`
	Expect          *string  `json:"expect,omitempty" mcp:"only" jsonschema:"with flow and no machine: make the run a check, the end it must have (done, failed, stuck or interrupted, optionally @STEP); another end fails"`
	Held            []string `json:"held,omitempty" mcp:"only" jsonschema:"with flow and no machine: a held instance (one a step holds) whose lock another run holds throughout, one per instance: a step that names it is blocked, a compensation skips it"`
	Check           bool     `json:"check,omitempty" mcp:"only" jsonschema:"with flow and no machine: make the run a check; with expect the same, without it the run must end done"`
}

// CodeSimRuleFailed is a rule that does not hold on the simulated object
// after a transition fired (info: a report, not a stop).
const CodeSimRuleFailed = "machine.rule_failed"

// CodeSimRuleUnchecked is one summary of the rules a simulation could not
// check: the object leaves out a field they read (info).
const CodeSimRuleUnchecked = "machine.rule_unchecked"

// MachineSimulate steps a machine through a sequence of events.
func MachineSimulate() Op[MachineSimulateIn, model.SimOutput] {
	return Op[MachineSimulateIn, model.SimOutput]{
		Meta: Meta{Name: "machine.simulate", Path: []string{"machine", "simulate"}, Tool: "machine_simulate", ReadOnly: true, MCPOnlyVia: "flow.simulate",
			Summary: "Step a state machine through events with sample payloads: which transitions fire and which guards pass or fail{{mcp:; with a flow and no machine, run the flow's steps end to end}}",
			Examples: []Example{
				{Args: `machine simulate 'Ordering.Order#lifecycle' --event 'PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}' --object '{"total": {"amount": 25, "currency": "EUR"}}'`, Comment: "pay an order: which transition fires and whether its guard passes"},
			}},
		Run: func(ctx context.Context, d Deps, in MachineSimulateIn) (Result[model.SimOutput], error) {
			if strings.TrimSpace(in.Machine) == "" {
				return machineSimulateFlow(ctx, d, in)
			}
			if len(in.InstancePayload) > 0 || len(in.Payload) > 0 || len(in.Failure) > 0 || len(in.FailurePayload) > 0 || strings.TrimSpace(in.InterruptAt) != "" || in.Expect != nil || in.Check || len(in.Held) > 0 {
				return Result[model.SimOutput]{}, usage(model.CodeBadValue, "instance objects, step payloads, failure paths, the interruption's step, held locks, expect and check are a flow run's: give the flow and no machine", "")
			}
			sim := model.SimInput{From: strings.TrimSpace(in.From)}
			obj, err := payloadMap(in.Object, "object")
			if err != nil {
				return Result[model.SimOutput]{}, err
			}
			sim.Object = obj
			if sim.Events, err = simEvents(in.Event); err != nil {
				return Result[model.SimOutput]{}, err
			}
			p, _, err := loadProject(d)
			if err != nil {
				return Result[model.SimOutput]{}, err
			}
			el, err := findMachine(p, in.Machine)
			if err != nil {
				return Result[model.SimOutput]{}, err
			}
			if err := simInFlow(p, el, in, &sim); err != nil {
				return Result[model.SimOutput]{}, err
			}
			sc, err := newScope(d, p)
			if err != nil {
				return Result[model.SimOutput]{}, err
			}
			evWarns, err := simPayloadChecks(sc, model.Resolve(p), el, sim)
			if err != nil {
				return Result[model.SimOutput]{}, err
			}
			out, err := model.Simulate(ctx, p, sc, el.ctx, el.obj, el.mach, sim)
			var limit *model.LimitError
			switch {
			case err != nil && ctx.Err() != nil:
				return Result[model.SimOutput]{}, ctx.Err() // run.cancelled, not over the limits
			case errors.As(err, &limit):
				return Result[model.SimOutput]{}, usage(model.CodeTooLarge, limit.Msg, "")
			case err != nil:
				return Result[model.SimOutput]{}, usage(model.CodeBadValue, err.Error(), "domainforge machine show "+quote(el.name()))
			}
			probs := unknownKeyWarnings(sc, model.ExprType{Kind: model.ExprObject, Object: el.ctx.Name + "." + el.obj.Name}, sim.Object, "object")
			probs = append(append(probs, evWarns...), simProblems(el, out)...)
			next := []string{"domainforge machine show " + quote(el.name())}
			if len(out.Steps) == 0 {
				next = []string{"domainforge machine simulate " + quote(el.name()) + " --event <Event>"}
			}
			return Result[model.SimOutput]{Data: out, Problems: probs, Next: next}, nil
		},
	}
}

// simEvents reads the events given: Name or Name=PAYLOAD each.
func simEvents(args []string) ([]model.SimEvent, error) {
	if len(args) > model.MaxSimEvents {
		return nil, usage(model.CodeTooLarge, fmt.Sprintf("a simulation takes at most %d events; this one has %d", model.MaxSimEvents, len(args)), "")
	}
	var out []model.SimEvent
	for i, ev := range args {
		name, text, _ := strings.Cut(ev, "=")
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, usage(model.CodeBadValue, fmt.Sprintf("event %d has no name: give Name or Name=PAYLOAD", i+1), "")
		}
		payload, err := payloadMap(text, "event "+name)
		if err != nil {
			return nil, err
		}
		out = append(out, model.SimEvent{Name: name, Payload: payload})
	}
	return out, nil
}

// simPayloadChecks converts each event's payload, and the
// interruption's, to its event's fields before anything runs
// (model.bad_value otherwise); keys an event does not declare are
// warnings, as for the object.
func simPayloadChecks(sc *model.Scope, r *model.Resolution, el element, sim model.SimInput) ([]contract.Problem, error) {
	var warns []contract.Problem
	for i, ev := range sim.Events {
		w, err := eventPayloadCheck(sc, r, r.Object(el.obj, ev.Name), ev.Payload, fmt.Sprintf("the payload of event %d (%s)", i+1, ev.Name))
		if err != nil {
			return nil, err
		}
		warns = append(warns, w...)
	}
	if it := sim.Interrupt; it != nil && it.Event.Name != "" {
		w, err := eventPayloadCheck(sc, r, r.Object(el.obj, it.Event.Name), it.Event.Payload, "the payload of the interruption's event")
		if err != nil {
			return nil, err
		}
		warns = append(warns, w...)
	}
	return warns, nil
}

// machineSimulateFlow is machine simulate with a flow and no machine: a
// flow run (flow simulate), its output in run.
func machineSimulateFlow(ctx context.Context, d Deps, in MachineSimulateIn) (Result[model.SimOutput], error) {
	if strings.TrimSpace(in.Flow) == "" {
		return Result[model.SimOutput]{}, usage(model.CodeBadValue, "name the machine to simulate, or a flow alone to run its steps", "domainforge machine list")
	}
	if strings.TrimSpace(in.From) != "" || len(in.Event) > 0 || strings.TrimSpace(in.Object) != "" || strings.TrimSpace(in.Instance) != "" {
		return Result[model.SimOutput]{}, usage(model.CodeBadValue, "a flow run follows the flow's steps: from, event, object and instance are a machine's (give instance objects and step payloads instead, or name the machine)", "")
	}
	wrap := func(out model.FlowRunOutput) model.SimOutput {
		return model.SimOutput{Steps: []model.SimStep{}, Run: &out}
	}
	res, err := runFlow(ctx, d, FlowSimulateIn{Flow: in.Flow, InstancePayload: in.InstancePayload, Payload: in.Payload, Failure: in.Failure, FailurePayload: in.FailurePayload,
		Interrupt: in.Interrupt, InterruptAt: in.InterruptAt, InterruptPayload: in.InterruptPayload, Expect: in.Expect, Check: in.Check, Held: in.Held}, func(out model.FlowRunOutput) any { return wrap(out) })
	if err != nil {
		return Result[model.SimOutput]{}, err
	}
	return Result[model.SimOutput]{Data: wrap(res.out), Problems: res.probs, Next: res.next}, nil
}

// simProblems are a simulation's info problems: each event that fired
// nothing, and each rule that fails after a transition fired.
func simProblems(el element, out model.SimOutput) []contract.Problem {
	var probs []contract.Problem
	reported := map[string]bool{} // rules already reported failing
	at := model.ObjectFile(el.ctx, el.obj)
	steps := out.Steps
	if out.Interruption != nil && out.Interruption.Step != nil {
		steps = append(slices.Clone(steps), *out.Interruption.Step)
	}
	for i, s := range steps {
		if s.Outcome != model.SimFired && i < len(out.Steps) {
			probs = append(probs, contract.Problem{Code: "machine.event_" + s.Outcome, Severity: contract.SeverityInfo,
				Message: fmt.Sprintf("%s in %s: %s", s.Event, s.From, s.Note), Location: at})
		}
		for _, rr := range s.Rules {
			if reported[rr.Rule] || rr.Result == model.ResultPass || rr.Result == model.ResultUnchecked {
				continue // the steps list every change; a problem says a failure once
			}
			reported[rr.Rule] = true
			why := "no longer holds"
			if rr.Result == model.ResultError {
				why = "cannot be evaluated: " + rr.Error
			}
			probs = append(probs, contract.Problem{Code: CodeSimRuleFailed, Severity: contract.SeverityInfo,
				Message: fmt.Sprintf("after %s (%s): rule %s %s", s.Event, s.Fired, rr.Rule, why), Location: at})
		}
	}
	if len(out.Unchecked) > 0 {
		var ids, missing []string
		for _, u := range out.Unchecked {
			ids = append(ids, u.Rule)
			for _, f := range u.Missing {
				if !slices.Contains(missing, f) {
					missing = append(missing, f)
				}
			}
		}
		probs = append(probs, contract.Problem{Code: CodeSimRuleUnchecked, Severity: contract.SeverityInfo,
			Message: fmt.Sprintf("%d %s not checked (%s): the object leaves out %s; give them in the object's payload", len(ids), textsafe.Plural(len(ids), "rule", "rules"),
				strings.Join(ids, ", "), strings.Join(missing, ", ")), Location: at})
	}
	return probs
}

// startInstance starts each machine of the object where the instance
// starts it (model.InstanceStarts; the simulated one unless the input
// gives its state; another whose start names no state of it starts in its
// initial state).
func startInstance(el element, inst *model.Instance, sim *model.SimInput) {
	for name, st := range model.InstanceStarts(el.obj, inst) {
		if name == el.mach.Name {
			if sim.From == "" {
				sim.From = st
			}
			continue
		}
		if mm := model.MachineNamed(el.obj, name); mm != nil && model.StateNamed(mm, st) != nil {
			if sim.Starts == nil {
				sim.Starts = map[string]string{}
			}
			sim.Starts[name] = st
		}
	}
}

// startWith puts an instance's with: values under the simulated object's
// (model.InstanceObject).
func startWith(inst *model.Instance, sim *model.SimInput) {
	sim.Object = model.InstanceObject(inst, sim.Object)
}

// simInFlow sets where a simulation in a flow starts (the instance's start
// state, unless the input gives one) and the interruption it ends with.
func simInFlow(p *model.Project, el element, in MachineSimulateIn, sim *model.SimInput) error {
	flow := strings.TrimSpace(in.Flow)
	if flow == "" {
		if strings.TrimSpace(in.Instance) != "" || strings.TrimSpace(in.Interrupt) != "" || strings.TrimSpace(in.InterruptPayload) != "" {
			return usage(model.CodeBadValue, "an instance or an interruption is a flow's: name the flow too", "domainforge flow list")
		}
		return nil
	}
	fl, err := findFlow(p, flow)
	if err != nil {
		return err
	}
	f := fl.flow
	if name := strings.TrimSpace(in.Instance); name != "" {
		inst := model.InstanceNamed(f, name)
		if inst == nil {
			return notFound(instanceLabel(fl, name), "domainforge flow show "+quote(flowRef(fl.ctx, f)))
		}
		r := model.Resolve(p)
		if inst.Aggregate == "" || r.FlowObject(f, inst.Aggregate) != el.obj {
			return usage(model.CodeBadValue, fmt.Sprintf("%s is an instance of %s, not of %s", instanceLabel(fl, name), inst.Aggregate, objLabel(el.ctx, el.obj)), "domainforge flow show "+quote(flowRef(fl.ctx, f)))
		}
		startInstance(el, inst, sim)
		startWith(inst, sim)
	}
	if ref := in.Interrupt; strings.TrimSpace(ref) != "" {
		i := model.InterruptionIndex(f.Interruptions, ref)
		if i < 0 {
			return notFound(fmt.Sprintf("interruption %s of flow %s", quote(ref), flowRef(fl.ctx, f)), "domainforge flow show "+quote(flowRef(fl.ctx, f)))
		}
		it := f.Interruptions[i]
		sim.Interrupt = &model.SimInterrupt{When: it.When}
		// An interruption that names its instances delivers to those
		// only: the implicit instance (no --instance) is never one.
		if names := it.Targets(); len(names) > 0 && it.Event != "" && !slices.Contains(names, strings.TrimSpace(in.Instance)) {
			sim.Interrupt.Note = "its event " + it.Event + " goes to " + strings.Join(names, ", ") + " only, not this instance: nothing moves"
			if strings.TrimSpace(in.InterruptPayload) != "" {
				return usage(model.CodeBadValue, "the interruption's event does not go to this instance, so it takes no payload", "")
			}
			return nil
		}
		if it.Event != "" {
			payload, err := payloadMap(in.InterruptPayload, "the interruption's event")
			if err != nil {
				return err
			}
			// The flow's spelling, as the machine's object reads it.
			name := it.Event
			if r := model.Resolve(p); r.FlowObject(f, it.Event) != nil {
				name = r.QualifiedName(el.ctx, r.FlowObject(f, it.Event))
			}
			sim.Interrupt.Event = model.SimEvent{Name: name, Payload: payload}
		}
	} else if strings.TrimSpace(in.InterruptPayload) != "" {
		return usage(model.CodeBadValue, "an interruption's payload needs the interruption", "")
	}
	return nil
}

// unknownKeyWarnings warns about the keys of payload t does not declare.
func unknownKeyWarnings(sc *model.Scope, t model.ExprType, payload map[string]any, what string, allow ...string) []contract.Problem {
	out := []contract.Problem{}
	if payload == nil {
		return out
	}
	if keys := sc.UnknownKeys(t, payload, what, allow...); len(keys) > 0 {
		out = append(out, contract.Problem{Code: model.CodeUnknownPayloadKey, Severity: contract.SeverityWarning,
			Message: "the payload sets " + strings.Join(keys, ", ") + ", which the model does not declare (a typo?); expressions cannot read them"})
	}
	return out
}

// payloadMap reads a payload given as text, which must be a mapping.
func payloadMap(text, what string) (map[string]any, error) {
	v, err := model.ParsePayload(text, what)
	if err != nil || v == nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, usage(model.CodePayload, what+" must be a mapping of field names to values, like {\"total\": 1}", "")
	}
	return m, nil
}
