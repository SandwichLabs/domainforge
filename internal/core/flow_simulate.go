package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// flow simulate (docs/project-behaviour.md, Analysis and simulation): run a
// flow's steps end to end with model.RunFlow, the simulator machine
// simulate uses. Over MCP it is machine_simulate with a flow and no
// machine (the tool policy: docs/contract.md, MCP).

// CodeFlowUnexpectedEnd is a flow run whose end is not the one expect
// names (exit 1: a check, docs/contract.md, Checks).
const CodeFlowUnexpectedEnd = "flow.unexpected_end"

// CodeFlowStepBlocked is a blocked step of a flow run (info: a report).
const CodeFlowStepBlocked = "flow.step_blocked"

// CodeFlowInputIgnored is an input a flow run did not use (info): an
// object for an instance whose aggregate does not resolve, a payload for
// a step that just completes, a failure path for a step that was not
// blocked.
const CodeFlowInputIgnored = "flow.input_ignored"

// FlowSimulateIn is a flow run.
type FlowSimulateIn struct {
	Flow             string   `json:"flow" arg:"flow" jsonschema:"the flow: Ordering.PlaceOrder, a bare name unique across contexts, or a meta URI"`
	InstancePayload  []string `json:"instance_payload,omitempty" flag:"instance-payload" payload:"keyed" jsonschema:"an instance's starting object, one per instance: INSTANCE=PAYLOAD, the payload as JSON or YAML over the instance's with: values (key by key at the top level); INSTANCE is a declared instance's name, or an object a step names as aggregate (Order, Payments.Payment) for its implicit instance"`
	Payload          []string `json:"payload,omitempty" flag:"payload" payload:"keyed" jsonschema:"a step's event payload, one per step: STEP=PAYLOAD, STEP its command or number (1 the first), the payload as JSON or YAML"`
	Failure          []string `json:"failure,omitempty" flag:"failure" jsonschema:"the failure path a step takes when it is blocked, one per step: STEP=WHEN, WHEN the failure's when text or number (default: the step's first)"`
	FailurePayload   []string `json:"failure_payload,omitempty" flag:"failure-payload" payload:"keyed" jsonschema:"the payload of the event a step's failure path delivers, one per step: STEP=PAYLOAD, as JSON or YAML (default: empty)"`
	Interrupt        string   `json:"interrupt,omitempty" flag:"interrupt" jsonschema:"the flow's interruption that happens (its when text, or its number), in place of the step {{interrupt_at}} names: its event is delivered as compensation to every instance and the run ends interrupted"`
	InterruptAt      string   `json:"interrupt_at,omitempty" flag:"interrupt-at" jsonschema:"the step the interruption takes the place of: its command or number (1: before the first step); needed with {{interrupt}}"`
	InterruptPayload string   `json:"interrupt_payload,omitempty" flag:"interrupt-payload" payload:"value" jsonschema:"the payload of the interruption's event, as JSON or YAML"`
	Held             []string `json:"held,omitempty" flag:"held" jsonschema:"a held instance (one a step holds: holds:) whose lock another run holds throughout, one per instance: a step that names it is blocked (refused), and a failure path's or interruption's event skips it"`
	Expect           *string  `json:"expect,omitempty" flag:"expect" jsonschema:"make the run a check: the end it must have, done, failed, stuck or interrupted, optionally @STEP (failed@2, stuck@CapturePayment) for the step it ends at; another end fails (exit 1); {{expect}} alone is the gate"`
	Check            bool     `json:"check,omitempty" flag:"check" jsonschema:"make the run a check (docs/contract.md, Checks): with {{expect}}, the same; without it, the run must end done"`
}

// FlowSimulate runs a flow's steps end to end.
func FlowSimulate() Op[FlowSimulateIn, model.FlowRunOutput] {
	return Op[FlowSimulateIn, model.FlowRunOutput]{
		Meta: Meta{Name: "flow.simulate", Examples: []Example{{Args: `flow simulate Ordering.PlaceOrder --instance-payload 'order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}' --instance-payload 'payment={"amount": {"amount": 10, "currency": "EUR"}}' --payload 'CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}' --expect done`, Comment: "run the checkout flow with each instance's starting object and a step's payload; exit 1 unless it ends done"}}, Path: []string{"flow", "simulate"}, ReadOnly: true,
			Summary: "Run a flow's steps end to end with sample payloads: each step's transitions, failure paths, the end and the final objects"},
		Run: func(ctx context.Context, d Deps, in FlowSimulateIn) (Result[model.FlowRunOutput], error) {
			res, err := runFlow(ctx, d, in, func(out model.FlowRunOutput) any { return out })
			if err != nil {
				return Result[model.FlowRunOutput]{}, err
			}
			return Result[model.FlowRunOutput]{Data: res.out, Problems: res.probs, Next: res.next}, nil
		},
	}
}

// flowRunResult is a flow run's output and its problems.
type flowRunResult struct {
	out   model.FlowRunOutput
	probs []contract.Problem
	next  []string
}

// maxRunArgs caps each repeatable flow run input (objects, payloads,
// failures): a flow cannot use more than a simulation's events.
const maxRunArgs = model.MaxSimEvents

// runFlow runs in's flow; report wraps the output as the report a failed
// expect carries (the op's own data type).
func runFlow(ctx context.Context, d Deps, in FlowSimulateIn, report func(model.FlowRunOutput) any) (flowRunResult, error) {
	for _, c := range []struct {
		what string
		n    int
	}{{"objects", len(in.InstancePayload)}, {"payloads", len(in.Payload)}, {"failure choices", len(in.Failure)}, {"failure payloads", len(in.FailurePayload)}, {"held locks", len(in.Held)}} {
		if c.n > maxRunArgs {
			return flowRunResult{}, usage(model.CodeTooLarge, fmt.Sprintf("a flow run takes at most %d %s; this one has %d", maxRunArgs, c.what, c.n), "")
		}
	}
	if in.Check && in.Expect == nil {
		done := model.FlowDone
		in.Expect = &done
	}
	expEnd, expAt, err := parseExpect(in.Expect)
	if err != nil {
		return flowRunResult{}, err
	}
	p, _, err := loadProject(d)
	if err != nil {
		return flowRunResult{}, err
	}
	el, err := findFlow(p, in.Flow)
	if err != nil {
		return flowRunResult{}, err
	}
	sc, err := newScope(d, p)
	if err != nil {
		return flowRunResult{}, err
	}
	a := runArgs{f: el.flow, fref: flowRef(el.ctx, el.flow), r: model.Resolve(p), sc: sc}
	a.show = "domainforge flow show " + quote(a.fref)
	a.insts = model.FlowRunInstances(a.r, a.f)
	run, err := a.input(in)
	if err != nil {
		return flowRunResult{}, err
	}
	if expAt != "" {
		i, err := flowStepIndex(a.f, expAt, a.fref, a.show)
		if err != nil {
			return flowRunResult{}, err
		}
		expAt = strconv.Itoa(i + 1)
	}
	out, err := model.RunFlow(ctx, p, sc, el.ctx, a.f, run)
	var limit *model.LimitError
	switch {
	case err != nil && ctx.Err() != nil:
		// The caller cancelled (a write queued in the worker): run.cancelled,
		// never a run over the limits.
		return flowRunResult{}, ctx.Err()
	case errors.As(err, &limit):
		return flowRunResult{}, usage(model.CodeTooLarge, limit.Msg, "")
	case err != nil:
		return flowRunResult{}, usage(model.CodeBadValue, err.Error(), a.show)
	}
	probs := append(append(a.objectWarnings(sc, run), a.warns...), a.ignored(run, out)...)
	probs = append(probs, flowRunProblems(el, out)...)
	next := []string{a.show}
	if out.End != model.FlowDone && out.At > 0 {
		next = []string{"domainforge flow show " + quote(a.fref+"/"+out.AtStep)}
	}
	if finding, ok := unexpectedEnd(el, out, a, expEnd, expAt); ok {
		return flowRunResult{}, checkFailed(report(out), []contract.Problem{finding}, probs)
	}
	return flowRunResult{out: out, probs: probs, next: next}, nil
}

// runArgs reads a flow run's command-line inputs against its flow.
type runArgs struct {
	f          *model.Flow
	fref, show string
	r          *model.Resolution
	sc         *model.Scope
	insts      []model.RunInstance
	warns      []contract.Problem // payload keys the events do not declare
}

// input is the run's input: objects, payloads, failure paths and the
// interruption, each checked against the flow.
func (a *runArgs) input(in FlowSimulateIn) (model.FlowRunInput, error) {
	run := model.FlowRunInput{Objects: map[string]map[string]any{}, Payloads: map[int]map[string]any{}, Failures: map[int]int{}, FailurePayloads: map[int]map[string]any{}}
	for _, arg := range in.InstancePayload {
		if err := a.object(run, arg); err != nil {
			return run, err
		}
	}
	for _, arg := range in.Payload {
		if err := a.payload(run, arg); err != nil {
			return run, err
		}
	}
	for _, arg := range in.Failure {
		if err := a.failure(run, arg); err != nil {
			return run, err
		}
	}
	for _, arg := range in.FailurePayload {
		if err := a.failurePayload(run, arg); err != nil {
			return run, err
		}
	}
	for _, arg := range in.Held {
		if err := a.held(&run, arg); err != nil {
			return run, err
		}
	}
	it, err := a.interrupt(in)
	run.Interrupt = it
	return run, err
}

// held reads a held instance another run holds: a declared instance
// (else not found, listing them), with a lock (else a bad value: no step
// holds it, or it is not shared), named once.
func (a runArgs) held(run *model.FlowRunInput, arg string) error {
	name := strings.TrimSpace(arg)
	in := model.InstanceNamed(a.f, name)
	if in == nil {
		var names []string
		for _, x := range a.f.Instances {
			names = append(names, x.Name)
		}
		return notFound("the instance "+echo(name)+" of "+a.fref+" (its instances: "+strings.Join(names, ", ")+")", a.show)
	}
	if !model.IsHeld(a.f, name) {
		return usage(model.CodeBadValue, "the instance "+name+" has no lock: no step holds it, or it is not shared", a.show)
	}
	if slices.Contains(run.Held, name) {
		return usage(model.CodeBadValue, "the instance "+name+" is held twice", "")
	}
	run.Held = append(run.Held, name)
	return nil
}

// object reads INSTANCE=PAYLOAD.
func (a runArgs) object(run model.FlowRunInput, arg string) error {
	key, text, ok := strings.Cut(arg, "=")
	key = strings.TrimSpace(key)
	if !ok || key == "" {
		return usage(model.CodeBadValue, fmt.Sprintf("the object %s: give INSTANCE=PAYLOAD", echo(arg)), a.show)
	}
	name, err := runInstanceNamed(a.r, a.f, a.insts, key, a.fref, a.show)
	if err != nil {
		return err
	}
	if _, dup := run.Objects[name]; dup {
		return usage(model.CodeBadValue, "the instance "+name+" is given two objects", "")
	}
	obj, err := payloadMap(text, "the object of the instance "+name)
	if err != nil {
		return err
	}
	if obj == nil {
		obj = map[string]any{}
	}
	run.Objects[name] = obj
	return nil
}

// payload reads STEP=PAYLOAD.
func (a *runArgs) payload(run model.FlowRunInput, arg string) error {
	key, text, ok := strings.Cut(arg, "=")
	if !ok {
		return usage(model.CodeBadValue, fmt.Sprintf("the payload %s: give STEP=PAYLOAD", echo(arg)), a.show)
	}
	i, err := flowStepIndex(a.f, key, a.fref, a.show)
	if err != nil {
		return err
	}
	s := a.f.Steps[i]
	if s.Event == "" {
		return usage(model.CodeBadValue, "step "+s.Command+" has no event to carry a payload", a.show)
	}
	if _, dup := run.Payloads[i]; dup {
		return usage(model.CodeBadValue, "step "+s.Command+" is given two payloads", "")
	}
	payload, err := payloadMap(text, "the payload of step "+s.Command)
	if err != nil {
		return err
	}
	if err := a.check(s.Event, payload, "the payload of step "+s.Command); err != nil {
		return err
	}
	run.Payloads[i] = payload
	return nil
}

// failurePayload reads STEP=PAYLOAD for the step's failure path's event
// (the one --failure picks, else its first).
func (a *runArgs) failurePayload(run model.FlowRunInput, arg string) error {
	key, text, ok := strings.Cut(arg, "=")
	if !ok {
		return usage(model.CodeBadValue, fmt.Sprintf("the failure payload %s: give STEP=PAYLOAD", echo(arg)), a.show)
	}
	i, err := flowStepIndex(a.f, key, a.fref, a.show)
	if err != nil {
		return err
	}
	s := a.f.Steps[i]
	if _, dup := run.FailurePayloads[i]; dup {
		return usage(model.CodeBadValue, "step "+s.Command+" is given two failure payloads", "")
	}
	fi := run.Failures[i]
	if len(s.Failures) == 0 || s.Failures[fi].Event == "" {
		return usage(model.CodeBadValue, "step "+s.Command+"'s failure path has no event to carry a payload", a.show)
	}
	what := "the payload of step " + s.Command + "'s failure path"
	payload, err := payloadMap(text, what)
	if err != nil {
		return err
	}
	if err := a.check(s.Failures[fi].Event, payload, what); err != nil {
		return err
	}
	run.FailurePayloads[i] = payload
	return nil
}

// check converts a payload to the fields of the event the flow names
// (model.bad_value when a value does not fit) and notes the keys it does
// not declare (a warning, as for an object).
func (a *runArgs) check(event string, payload map[string]any, what string) error {
	probs, err := eventPayloadCheck(a.sc, a.r, a.r.FlowObject(a.f, event), payload, what)
	a.warns = append(a.warns, probs...)
	return err
}

// failure reads STEP=WHEN.
func (a runArgs) failure(run model.FlowRunInput, arg string) error {
	key, ref, ok := strings.Cut(arg, "=")
	if !ok {
		return usage(model.CodeBadValue, fmt.Sprintf("the failure %s: give STEP=WHEN", echo(arg)), a.show)
	}
	i, err := flowStepIndex(a.f, key, a.fref, a.show)
	if err != nil {
		return err
	}
	s := a.f.Steps[i]
	m := failureMatches(s.Failures, ref)
	if len(m) == 0 {
		return notFound(fmt.Sprintf("failure %s of step %s", echo(ref), s.Command), a.show)
	}
	if len(m) > 1 {
		return usage(CodeAmbiguous, fmt.Sprintf("failure %s of step %s names %d failure paths with one when; give its number", echo(ref), s.Command, len(m)), a.show)
	}
	fi := m[0]
	if _, dup := run.Failures[i]; dup {
		return usage(model.CodeBadValue, "step "+s.Command+" is given two failure paths", "")
	}
	run.Failures[i] = fi
	return nil
}

// interrupt reads the interruption, its step and its payload.
func (a *runArgs) interrupt(in FlowSimulateIn) (*model.FlowRunInterrupt, error) {
	if strings.TrimSpace(in.Interrupt) == "" {
		if strings.TrimSpace(in.InterruptAt) != "" || strings.TrimSpace(in.InterruptPayload) != "" {
			return nil, usage(model.CodeBadValue, "a step or payload for an interruption needs the interruption", a.show)
		}
		return nil, nil
	}
	ii := model.InterruptionIndex(a.f.Interruptions, in.Interrupt)
	if ii < 0 {
		return nil, notFound(fmt.Sprintf("interruption %s of flow %s", echo(in.Interrupt), a.fref), a.show)
	}
	if strings.TrimSpace(in.InterruptAt) == "" {
		return nil, usage(model.CodeBadValue, "an interruption takes the place of a step: name it (its command or number, 1 before the first)", a.show)
	}
	at, err := flowStepIndex(a.f, in.InterruptAt, a.fref, a.show)
	if err != nil {
		return nil, err
	}
	it := &model.FlowRunInterrupt{Index: ii, At: at}
	switch {
	case a.f.Interruptions[ii].Event != "":
		if it.Payload, err = payloadMap(in.InterruptPayload, "the interruption's event"); err != nil {
			return nil, err
		}
		if err := a.check(a.f.Interruptions[ii].Event, it.Payload, "the payload of the interruption's event"); err != nil {
			return nil, err
		}
	case strings.TrimSpace(in.InterruptPayload) != "":
		return nil, usage(model.CodeBadValue, "the interruption "+echo(a.f.Interruptions[ii].When)+" has no event to carry a payload", a.show)
	}
	return it, nil
}

// objectWarnings are the payload keys the instances' objects set that
// their objects do not declare.
func (a runArgs) objectWarnings(sc *model.Scope, run model.FlowRunInput) []contract.Problem {
	probs := []contract.Problem{}
	for _, ri := range a.insts {
		obj, ok := run.Objects[ri.Name]
		if !ok || ri.Object == nil {
			continue
		}
		for _, pr := range unknownKeyWarnings(sc, model.ExprType{Kind: model.ExprObject, Object: ri.Context.Name + "." + ri.Object.Name}, obj, "object") {
			pr.Message = "the instance " + ri.Name + ": " + pr.Message
			probs = append(probs, pr)
		}
	}
	return probs
}

// ignored are info problems for the inputs the run did not use.
func (a runArgs) ignored(run model.FlowRunInput, out model.FlowRunOutput) []contract.Problem {
	var probs []contract.Problem
	say := func(msg string) {
		probs = append(probs, contract.Problem{Code: CodeFlowInputIgnored, Severity: contract.SeverityInfo, Message: msg})
	}
	for _, ri := range a.insts {
		if _, ok := run.Objects[ri.Name]; ok && ri.Object == nil {
			say("the object given for the instance " + ri.Name + " was not used: its aggregate does not resolve")
		}
	}
	ran := map[int]model.FlowRunStep{}
	for _, st := range out.Steps {
		ran[st.Step-1] = st
	}
	for i, s := range a.f.Steps {
		st, reached := ran[i]
		if _, ok := run.Payloads[i]; ok && reached && st.Outcome == model.FlowStepCompleted {
			say("the payload given for step " + s.Command + " was not used: the step just completes (" + st.Note + ")")
		}
		_, chose := run.Failures[i]
		_, paid := run.FailurePayloads[i]
		if (chose || paid) && (!reached || st.Outcome != model.FlowStepBlocked) {
			say("the failure path given for step " + s.Command + " was not used: the step was not blocked")
		}
	}
	return probs
}

// eventPayloadCheck converts payload to target's fields (model.bad_value,
// exit 2, when a value does not fit, as for an object) and warns of the
// keys target does not declare. A target that does not resolve, one in an
// import (no transition resolves to one: project-federation.md), or no
// payload, checks nothing.
func eventPayloadCheck(sc *model.Scope, r *model.Resolution, target *model.Object, payload map[string]any, what string) ([]contract.Problem, error) {
	if sc == nil || target == nil || payload == nil || r.ContextOf(target) == nil || r.ImportOf(target) != nil {
		return nil, nil
	}
	t := model.ExprType{Kind: model.ExprObject, Object: r.ContextOf(target).Name + "." + target.Name}
	if _, err := sc.Coerce(t, payload, "event"); err != nil {
		return nil, usage(model.CodeBadValue, what+": "+err.Error(), "domainforge object show "+quote(t.Object))
	}
	probs := unknownKeyWarnings(sc, t, payload, "event")
	for i := range probs {
		probs[i].Message = what + ": " + probs[i].Message
	}
	return probs, nil
}

// unexpectedEnd is the check's finding when the run did not end as
// expected (expEnd empty: no check).
func unexpectedEnd(el element, out model.FlowRunOutput, a runArgs, expEnd, expAt string) (contract.Problem, bool) {
	if expEnd == "" {
		return contract.Problem{}, false
	}
	got, want := out.End, expEnd
	if expAt != "" {
		got += "@" + strconv.Itoa(out.At)
		want += "@" + expAt
	}
	if got == want {
		return contract.Problem{}, false
	}
	ended := out.End
	if out.At > 0 {
		ended += " at step " + strconv.Itoa(out.At) + " (" + out.AtStep + ")"
	}
	return contract.Problem{Code: CodeFlowUnexpectedEnd, Severity: contract.SeverityError, Location: model.FlowFile(el.ctx, el.flow),
		Message: fmt.Sprintf("flow %s ended %s, not %s", a.fref, ended, expectText(expEnd, expAt)), Hint: a.show}, true
}

// expectText is an expected end as people read it: failed at step 2.
func expectText(end, at string) string {
	if at == "" {
		return end
	}
	return end + " at step " + at
}

// parseExpect reads expect: END or END@STEP (nil: no check; given but
// blank is refused).
func parseExpect(p *string) (end, at string, err error) {
	if p == nil {
		return "", "", nil
	}
	s := strings.TrimSpace(*p)
	if s == "" {
		return "", "", usage(model.CodeBadValue, "expect is empty: give done, failed, stuck or interrupted (optionally @STEP), or leave it out", "")
	}
	end, at, hasAt := strings.Cut(s, "@")
	end, at = strings.TrimSpace(end), strings.TrimSpace(at)
	if !slices.Contains(model.FlowEnds(), end) {
		return "", "", usage(model.CodeBadValue, fmt.Sprintf("expect %s: the end is done, failed, stuck or interrupted (optionally @STEP)", echo(s)), "")
	}
	if hasAt && at == "" {
		return "", "", usage(model.CodeBadValue, "expect "+echo(s)+": name the step after @ (its command or number)", "")
	}
	if end == model.FlowDone && hasAt {
		return "", "", usage(model.CodeBadValue, "a flow that is done ends at no step: expect done alone", "")
	}
	return end, at, nil
}

// flowStepIndex finds a step by its command, else (a plain number) its
// position, 1 the first.
func flowStepIndex(f *model.Flow, ref, fref, hint string) (int, error) {
	t := strings.TrimSpace(ref)
	if i := slices.IndexFunc(f.Steps, func(s *model.Step) bool { return s.Command == t }); i >= 0 {
		return i, nil
	}
	if t != "" && len(t) <= 9 && strings.Trim(t, "0123456789") == "" {
		if n, err := strconv.Atoi(t); err == nil && n >= 1 && n <= len(f.Steps) {
			return n - 1, nil
		}
	}
	return -1, notFound(fmt.Sprintf("step %s of flow %s", echo(ref), fref), hint)
}

// runInstanceNamed finds the instance key names: a declared instance by
// name, else the implicit instance of the object a step names (as the
// step spells it, or Context.Name).
func runInstanceNamed(r *model.Resolution, f *model.Flow, insts []model.RunInstance, key, fref, hint string) (string, error) {
	for _, ri := range insts {
		if !ri.Implicit && ri.Name == key {
			return ri.Name, nil
		}
	}
	for _, ri := range insts {
		if !ri.Implicit {
			continue
		}
		if ri.Name == key {
			return ri.Name, nil
		}
		for _, s := range f.Steps {
			if len(s.Targets()) == 0 && s.Aggregate == key && r.FlowObject(f, s.Aggregate) == ri.Object {
				return ri.Name, nil
			}
		}
	}
	var names []string
	for _, ri := range insts {
		names = append(names, ri.Name)
	}
	what := "none"
	if len(names) > 0 {
		what = strings.Join(names, ", ")
	}
	return "", contract.Fail(contract.ExitNotFound, model.CodeNotFound,
		fmt.Sprintf("instance %s is not one flow %s drives (it drives %s)", echo(key), fref, what), hint)
}

// flowRunProblems are a flow run's info problems: each blocked step, each
// rule that comes to fail (once per instance), and each instance's rules
// not checked.
func flowRunProblems(el element, out model.FlowRunOutput) []contract.Problem {
	at := model.FlowFile(el.ctx, el.flow)
	rp := runProblems{at: at, reported: map[string]bool{}}
	for _, s := range out.Steps {
		if s.Outcome == model.FlowStepBlocked {
			then := "the flow is stuck"
			if s.Failure != nil {
				then = "it takes the failure path " + quote(s.Failure.When)
			}
			rp.probs = append(rp.probs, contract.Problem{Code: CodeFlowStepBlocked, Severity: contract.SeverityInfo,
				Message: fmt.Sprintf("step %d (%s) is blocked: %s; %s", s.Step, s.Command, s.Note, then), Location: at})
		}
		if len(s.Instances) > 0 {
			for _, si := range s.Instances {
				rp.rules(si.Instance, "step "+s.Command, si.Rules)
			}
		} else {
			rp.rules(s.Instance, "step "+s.Command, s.Rules)
		}
		if s.Failure != nil {
			ds := s.Failure.Deliveries
			if len(ds) == 0 && s.Failure.Delivery != nil {
				ds = []model.FlowRunDelivery{*s.Failure.Delivery}
			}
			for _, d := range ds {
				rp.rules(d.Instance, "the failure path of "+s.Command, d.Rules)
			}
		}
	}
	if out.Interruption != nil {
		for _, d := range out.Interruption.Deliveries {
			rp.rules(d.Instance, "the interruption", d.Rules)
		}
	}
	for _, fo := range out.Final {
		rp.unchecked(fo)
	}
	return rp.probs
}

// runProblems collects a run's problems.
type runProblems struct {
	at       string
	reported map[string]bool // instance + rule
	probs    []contract.Problem
}

// rules reports each rule of inst that came to fail or err, once.
func (rp *runProblems) rules(inst, after string, rs []model.SimRuleResult) {
	for _, rr := range rs {
		if rr.Result == model.ResultPass || rr.Result == model.ResultUnchecked || rp.reported[inst+"\x00"+rr.Rule] {
			continue
		}
		rp.reported[inst+"\x00"+rr.Rule] = true
		why := "no longer holds"
		if rr.Result == model.ResultError {
			why = "cannot be evaluated: " + rr.Error
		}
		rp.probs = append(rp.probs, contract.Problem{Code: CodeSimRuleFailed, Severity: contract.SeverityInfo,
			Message: fmt.Sprintf("after %s: rule %s of the instance %s %s", after, rr.Rule, inst, why), Location: rp.at})
	}
}

// unchecked is one problem for an instance's rules never checked.
func (rp *runProblems) unchecked(fo model.FlowRunObject) {
	if len(fo.Unchecked) == 0 {
		return
	}
	var ids, missing []string
	for _, u := range fo.Unchecked {
		ids = append(ids, u.Rule)
		for _, f := range u.Missing {
			if !slices.Contains(missing, f) {
				missing = append(missing, f)
			}
		}
	}
	rp.probs = append(rp.probs, contract.Problem{Code: CodeSimRuleUnchecked, Severity: contract.SeverityInfo,
		Message: fmt.Sprintf("the instance %s: %d %s not checked (%s): the object leaves out %s; give them in its object", fo.Instance, len(ids), textsafe.Plural(len(ids), "rule", "rules"),
			strings.Join(ids, ", "), strings.Join(missing, ", ")), Location: rp.at})
}

// maxEcho caps the bytes of user text a flow simulate or flow edit message
// repeats.
const maxEcho = 80

// echo is user text as such a message repeats it: shell-quoted (quote)
// when it is printable and fits, else escaped, quoted and cut
// (textsafe.Echo).
func echo(s string) string {
	if textsafe.Printable(s, maxEcho) {
		return quote(s)
	}
	return textsafe.Echo(s, maxEcho)
}
