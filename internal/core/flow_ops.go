package core

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Flows (docs/project-format.md, Flows): a context's use cases, one file
// each, as ordered steps that name real objects.

// FlowSummary is one flow in a list.
type FlowSummary struct {
	Flow        string `json:"flow" jsonschema:"the flow: Ordering.PlaceOrder"`
	Context     string `json:"context" jsonschema:"the context it belongs to"`
	Name        string `json:"name" jsonschema:"its name"`
	Description string `json:"description" jsonschema:"what it is for"`
	Steps       int    `json:"steps" jsonschema:"how many steps it has"`
	URI         string `json:"uri" jsonschema:"its meta URI"`
}

// FlowListOut lists flows.
type FlowListOut struct {
	Flows []FlowSummary `json:"flows" jsonschema:"flows, by context in directory order"`
}

// FailureView is what can go wrong at a step.
type FailureView struct {
	When         string   `json:"when" jsonschema:"what goes wrong"`
	Event        string   `json:"event" jsonschema:"the event raised, if any"`
	Instances    []string `json:"instances" jsonschema:"the instances its event goes to (instance: or instances:); empty: the step's"`
	Compensation string   `json:"compensation" jsonschema:"how it is put right"`
}

// StepView is one step of a flow.
type StepView struct {
	Command   string        `json:"command" jsonschema:"the command, which names the step"`
	Actor     string        `json:"actor" jsonschema:"who or what sends it"`
	Aggregate string        `json:"aggregate" jsonschema:"the object that handles it"`
	Instance  string        `json:"instance" jsonschema:"or the flow's instance that does"`
	Instances []string      `json:"instances" jsonschema:"or the flow's instances that take its event together (instances:)"`
	Holds     []string      `json:"holds" jsonschema:"the shared instances whose lock the step takes for its run (holds:)"`
	Releases  []string      `json:"releases" jsonschema:"the instances whose lock the step lets go of (releases:)"`
	Event     string        `json:"event" jsonschema:"the event that results"`
	Policy    string        `json:"policy" jsonschema:"what happens next"`
	Failures  []FailureView `json:"failures" jsonschema:"what can go wrong, and the compensation"`
	URI       string        `json:"uri" jsonschema:"its meta URI"`
}

// FlowShowOut describes a flow.
type FlowShowOut struct {
	Flow          string             `json:"flow" jsonschema:"the flow: Ordering.PlaceOrder"`
	Description   string             `json:"description" jsonschema:"what it is for"`
	Requirements  []string           `json:"requirements" jsonschema:"requirements it links"`
	Instances     []InstanceView     `json:"instances" jsonschema:"the instances it declares"`
	Steps         []StepView         `json:"steps" jsonschema:"its steps, in order"`
	Interruptions []InterruptionView `json:"interruptions" jsonschema:"what may cut it short at any step"`
	URI           string             `json:"uri" jsonschema:"its meta URI"`
	File          string             `json:"file" jsonschema:"its file"`
}

// FlowAddIn adds a flow.
type FlowAddIn struct {
	Flow        string   `json:"flow" arg:"flow" jsonschema:"the new flow as Context.Name: Ordering.PlaceOrder"`
	Description string   `json:"description,omitempty" flag:"description" jsonschema:"what it is for"`
	Requirement []string `json:"requirement,omitempty" flag:"requirement" jsonschema:"a requirement it realises, REQ-nnn (repeat the flag for more)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the context already has the flow"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowAdd adds a flow to a context.
func FlowAdd() Op[FlowAddIn, EditOut] {
	return Op[FlowAddIn, EditOut]{
		Meta: Meta{Name: "flow.add", Path: []string{"flow", "add"}, Summary: "Add a flow (a use case of ordered steps) to a context"},
		Run: func(ctx context.Context, d Deps, in FlowAddIn) (Result[EditOut], error) {
			ctxName, name, err := splitNew(in.Flow, "new flow", "Context.Name, e.g. Ordering.PlaceOrder")
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				c, err := findContext(p, ctxName)
				if err != nil {
					if contract.ExitCode(err) == contract.ExitNotFound {
						return notFound("context "+ctxName, "domainforge context add "+quote(ctxName))
					}
					return err
				}
				el = element{kind: KindFlow, ctx: c}
				if el.flow = model.FlowNamed(c, name); el.flow != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(el.label(), "domainforge flow show "+quote(el.name()))
				}
				el.flow = &model.Flow{Name: name, Description: strings.TrimSpace(in.Description), Requirements: upperList(in.Requirement)}
				c.Flows = append(c.Flows, el.flow)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), nil,
				[]string{"domainforge flow step add " + quote(el.name()) + " <Command> --actor <Actor> --aggregate <Object> --event <Event>"}), nil
		},
	}
}

func upperList(vs []string) []string {
	out := cleanList(vs)
	for i, v := range out {
		out[i] = strings.ToUpper(v)
	}
	return out
}

// FlowListIn filters the flow list.
type FlowListIn struct {
	Context string `json:"context,omitempty" flag:"context" jsonschema:"only this context's flows"`
}

// FlowList lists flows.
func FlowList() Op[FlowListIn, FlowListOut] {
	return Op[FlowListIn, FlowListOut]{
		Meta: Meta{Name: "flow.list", Path: []string{"flow", "list"}, Summary: "List flows, optionally of one context", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in FlowListIn) (Result[FlowListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[FlowListOut]{}, err
			}
			ctxs := p.Contexts
			if in.Context != "" {
				c, err := findContext(p, in.Context)
				if err != nil {
					return Result[FlowListOut]{}, err
				}
				ctxs = []*model.Context{c}
			}
			out := FlowListOut{Flows: []FlowSummary{}}
			for _, c := range ctxs {
				for _, f := range c.Flows {
					out.Flows = append(out.Flows, FlowSummary{Flow: flowRef(c, f), Context: c.Name, Name: f.Name,
						Description: f.Description, Steps: len(f.Steps), URI: model.FlowURI(p, c, f)})
				}
			}
			next := []string{}
			if len(out.Flows) > 0 {
				next = append(next, "domainforge flow show "+quote(out.Flows[0].Flow))
			}
			return Result[FlowListOut]{Data: out, Next: next}, nil
		},
	}
}

// FlowShowIn names a flow.
type FlowShowIn struct {
	Flow string `json:"flow" arg:"flow" jsonschema:"the flow: Ordering.PlaceOrder, a bare name unique across contexts, or a meta URI"`
}

// FlowShow describes a flow and the problems validation finds in it.
func FlowShow() Op[FlowShowIn, FlowShowOut] {
	return Op[FlowShowIn, FlowShowOut]{
		Meta: Meta{Name: "flow.show", Path: []string{"flow", "show"}, Summary: "Show a flow: its steps and the objects they name", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, in FlowShowIn) (Result[FlowShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[FlowShowOut]{}, err
			}
			el, err := findFlow(p, in.Flow)
			if err != nil {
				return Result[FlowShowOut]{}, err
			}
			f := el.flow
			out := FlowShowOut{Flow: el.name(), Description: f.Description, Requirements: nonNilStrings(f.Requirements),
				Instances: []InstanceView{}, Steps: []StepView{}, Interruptions: []InterruptionView{}, URI: model.FlowURI(p, el.ctx, f), File: model.FlowFile(el.ctx, f)}
			for _, in := range f.Instances {
				out.Instances = append(out.Instances, InstanceView{Name: in.Name, Aggregate: in.Aggregate, Start: in.Start, With: withViews(in), Shared: in.Shared})
			}
			for _, it := range f.Interruptions {
				out.Interruptions = append(out.Interruptions, InterruptionView{When: it.When, Event: it.Event, Instances: nonNilStrings(it.Targets()), Compensation: it.Compensation})
			}
			for _, s := range f.Steps {
				sv := StepView{Command: s.Command, Actor: s.Actor, Aggregate: s.Aggregate, Instance: s.Instance, Instances: nonNilStrings(s.Instances),
					Holds: nonNilStrings(s.Holds), Releases: nonNilStrings(s.Releases), Event: s.Event, Policy: s.Policy,
					Failures: []FailureView{}, URI: model.StepURI(p, el.ctx, f, s)}
				for _, fl := range s.Failures {
					sv.Failures = append(sv.Failures, FailureView{When: fl.When, Event: fl.Event, Instances: nonNilStrings(fl.Targets()), Compensation: fl.Compensation})
				}
				out.Steps = append(out.Steps, sv)
			}
			probs := problemsUnder(validateProject(ctx, d, p), out.File, nil)
			return Result[FlowShowOut]{Data: out, Problems: probs,
				Next: []string{"domainforge flow step add " + quote(el.name()) + " <Command> --aggregate <Object> --event <Event>"}}, nil
		},
	}
}

// FlowStepAddIn adds a step.
type FlowStepAddIn struct {
	Flow        string   `json:"flow" arg:"flow" jsonschema:"the flow: Ordering.PlaceOrder"`
	Command     string   `json:"command" arg:"command" jsonschema:"the command, an identifier that names the step: PlaceOrder"`
	Actor       string   `json:"actor,omitempty" flag:"actor" jsonschema:"who or what sends the command: Customer"`
	Aggregate   string   `json:"aggregate,omitempty" flag:"aggregate" jsonschema:"the object that handles it: an aggregate of the flow's context, or Context.Name"`
	Instance    string   `json:"instance,omitempty" flag:"instance" jsonschema:"or the flow's instance that handles it (flow instance add), instead of aggregate"`
	Instances   []string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"or several of the flow's instances that take its one event together, comma-separated: payment,order"`
	Holds       []string `json:"holds,omitempty" flag:"holds" split:"," jsonschema:"shared instances whose lock the step takes for its run when it succeeds, comma-separated: old"`
	Releases    []string `json:"releases,omitempty" flag:"releases" split:"," jsonschema:"instances whose lock the step lets go of when it succeeds, comma-separated: old"`
	Event       string   `json:"event,omitempty" flag:"event" jsonschema:"the event that results: an event object, or Context.Name"`
	Policy      string   `json:"policy,omitempty" flag:"policy" jsonschema:"what happens next, as prose: when an order is placed, request payment"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the flow already has a step with this command"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowStepAdd appends a step to a flow.
func FlowStepAdd() Op[FlowStepAddIn, EditOut] {
	return Op[FlowStepAddIn, EditOut]{
		Meta: Meta{Name: "flow.step.add", Path: []string{"flow", "step", "add"}, Summary: "Add a step to a flow: actor, command, aggregate, resulting event and policy"},
		Run: func(ctx context.Context, d Deps, in FlowStepAddIn) (Result[EditOut], error) {
			cmd := strings.TrimSpace(in.Command)
			one, several, err := targetArgs(in.Instance, in.Instances, model.CodeFlowBadStep)
			if err != nil {
				return Result[EditOut]{}, err
			}
			if strings.TrimSpace(in.Aggregate) != "" && (one != "" || len(several) > 0) {
				return Result[EditOut]{}, usage(model.CodeFlowBadStep, "a step names its aggregate or its instances, not both", "")
			}
			holds, err := lockArgs(in.Holds, "holds")
			if err != nil {
				return Result[EditOut]{}, err
			}
			releases, err := lockArgs(in.Releases, "releases")
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				el.kind = KindStep
				if el.step = model.StepNamed(el.flow, cmd); el.step != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(el.label(), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
				}
				ev, err := flowEvent(p, el, in.Event)
				if err != nil {
					return err
				}
				el.step = &model.Step{Command: cmd, Actor: strings.TrimSpace(in.Actor), Aggregate: strings.TrimSpace(in.Aggregate),
					Instance: one, Instances: several, Holds: holds, Releases: releases, Event: ev, Policy: strings.TrimSpace(in.Policy)}
				el.flow.Steps = append(el.flow.Steps, el.step)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), nil,
				[]string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowFailureAddIn adds a failure path to a step.
type FlowFailureAddIn struct {
	Step         string   `json:"step" arg:"step" jsonschema:"the step: Ordering.PlaceOrder/CapturePayment"`
	When         string   `json:"when" flag:"when" jsonschema:"what goes wrong: The card is declined"`
	Event        string   `json:"event,omitempty" flag:"event" jsonschema:"the event raised when it does, if any: an event object, or Context.Name"`
	Instance     string   `json:"instance,omitempty" flag:"instance" jsonschema:"the instance its event goes to (default: the step's instances)"`
	Instances    []string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"or several instances its event goes to, comma-separated: order,payment"`
	Compensation string   `json:"compensation,omitempty" flag:"compensation" jsonschema:"how it is put right: Cancel the order"`
	IfNotExists  bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the step already has a failure with this when"`
	DryRun       bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowFailureAdd adds what can go wrong at a step and its compensation.
func FlowFailureAdd() Op[FlowFailureAddIn, EditOut] {
	return Op[FlowFailureAddIn, EditOut]{
		Meta: Meta{Name: "flow.failure.add", Path: []string{"flow", "failure", "add"}, Summary: "Add a failure path to a flow step: what goes wrong, the event raised and the compensation"},
		Run: func(ctx context.Context, d Deps, in FlowFailureAddIn) (Result[EditOut], error) {
			when := strings.TrimSpace(in.When)
			if when == "" {
				return Result[EditOut]{}, usage(CodeBadValue, "a failure needs to say what goes wrong", "domainforge flow failure add "+quote(in.Step)+" --when '…'")
			}
			one, several, err := targetArgs(in.Instance, in.Instances, model.CodeFlowBadTarget)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.Step, KindStep); err != nil {
					return err
				}
				for _, fl := range el.step.Failures {
					if fl.When == when {
						if in.IfNotExists {
							return nil
						}
						return exists("the failure "+quote(when)+" of "+el.label(), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
					}
				}
				ev, err := flowEvent(p, el, in.Event)
				if err != nil {
					return err
				}
				el.step.Failures = append(el.step.Failures, &model.Failure{When: when, Event: ev, Instance: one, Instances: several,
					Compensation: strings.TrimSpace(in.Compensation)})
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil,
				[]string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowStepEditIn changes a step.
type FlowStepEditIn struct {
	Step      string    `json:"step" arg:"step" jsonschema:"the step: Ordering.PlaceOrder/PlaceOrder"`
	Actor     *string   `json:"actor,omitempty" flag:"actor" jsonschema:"who or what sends the command; empty clears"`
	Aggregate *string   `json:"aggregate,omitempty" flag:"aggregate" jsonschema:"the object that handles it (clears instance); empty clears"`
	Instance  *string   `json:"instance,omitempty" flag:"instance" jsonschema:"the flow's instance that handles it (clears aggregate and instances); empty clears"`
	Instances *[]string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"several of the flow's instances that take its event together, comma-separated (clears aggregate and instance); empty clears"`
	Holds     *[]string `json:"holds,omitempty" flag:"holds" split:"," jsonschema:"shared instances whose lock the step takes for its run, comma-separated; empty clears"`
	Releases  *[]string `json:"releases,omitempty" flag:"releases" split:"," jsonschema:"instances whose lock the step lets go of, comma-separated; empty clears"`
	Event     *string   `json:"event,omitempty" flag:"event" jsonschema:"the event that results; empty clears"`
	Policy    *string   `json:"policy,omitempty" flag:"policy" jsonschema:"what happens next; empty clears"`
	DryRun    bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowStepEdit changes a step's actor, aggregate, event or policy.
func FlowStepEdit() Op[FlowStepEditIn, EditOut] {
	return Op[FlowStepEditIn, EditOut]{
		Meta: Meta{Name: "flow.step.edit", Path: []string{"flow", "step", "edit"}, Summary: "Change a flow step's actor, aggregate or instance, event or policy"},
		Run: func(ctx context.Context, d Deps, in FlowStepEditIn) (Result[EditOut], error) {
			if in.Actor == nil && in.Aggregate == nil && in.Instance == nil && in.Instances == nil && in.Holds == nil && in.Releases == nil && in.Event == nil && in.Policy == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of actor, aggregate, instance, instances, holds, releases, event, policy", "")
			}
			locks, err := lockEdit(in.Holds, in.Releases)
			if err != nil {
				return Result[EditOut]{}, err
			}
			tg, err := targetEdit(in.Instance, in.Instances, model.CodeFlowBadStep)
			if err != nil {
				return Result[EditOut]{}, err
			}
			if in.Aggregate != nil && strings.TrimSpace(*in.Aggregate) != "" && tg.names() {
				return Result[EditOut]{}, usage(model.CodeFlowBadStep, "a step names its aggregate or its instances, not both", "")
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.Step, KindStep); err != nil {
					return err
				}
				setPtr(&el.step.Actor, in.Actor)
				setPtr(&el.step.Aggregate, in.Aggregate)
				tg.apply(&el.step.Instance, &el.step.Instances)
				locks.apply(el.step)
				// Naming one clears the others, so no command writes two.
				if in.Aggregate != nil && el.step.Aggregate != "" {
					el.step.Instance, el.step.Instances = "", nil
				}
				if tg.names() {
					el.step.Aggregate = ""
				}
				if in.Event != nil {
					ev, err := flowEvent(p, el, *in.Event)
					if err != nil {
						return err
					}
					el.step.Event = ev
				}
				setPtr(&el.step.Policy, in.Policy)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// targetArgs reads the instances a new step, failure path or
// interruption names: one (instance), or several (instances; one there
// is written as instance), never both; a name given twice is code.
func targetArgs(instance string, instances []string, code string) (string, []string, error) {
	one := strings.TrimSpace(instance)
	var several []string
	for _, n := range instances {
		if n = strings.TrimSpace(n); n != "" {
			several = append(several, n)
		}
	}
	if one != "" && len(several) > 0 {
		return "", nil, usage(code, "name one instance or several, not both", "")
	}
	for i, n := range several {
		if slices.Contains(several[:i], n) {
			return "", nil, usage(code, "the instance "+clip(n)+" is named twice", "")
		}
	}
	if len(several) > model.MaxTargets {
		return "", nil, usage(model.CodeTooLarge, fmt.Sprintf("at most %d instances", model.MaxTargets), "")
	}
	if len(several) == 1 {
		return several[0], nil, nil
	}
	return one, several, nil
}

// lockArgs reads a step's holds or releases (list names which): names
// trimmed, empty ones dropped, none twice (flow.bad_lock), at most
// MaxTargets. Nil when none is left.
func lockArgs(names []string, list string) ([]string, error) {
	var out []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		if slices.Contains(out, n) {
			return nil, usage(model.CodeFlowBadLock, "the instance "+clip(n)+" is named twice in "+list, "")
		}
		out = append(out, n)
	}
	if len(out) > model.MaxTargets {
		return nil, usage(model.CodeTooLarge, fmt.Sprintf("at most %d instances in %s", model.MaxTargets, list), "")
	}
	return out, nil
}

// lockChange is an edit of a step's holds and releases: each set only
// when given.
type lockChange struct {
	holds, releases *[]string
}

// lockEdit reads the holds and releases an edit gives (lockArgs).
func lockEdit(holds, releases *[]string) (lockChange, error) {
	var out lockChange
	for _, x := range []struct {
		in   *[]string
		out  **[]string
		list string
	}{{holds, &out.holds, "holds"}, {releases, &out.releases, "releases"}} {
		if x.in == nil {
			continue
		}
		names, err := lockArgs(*x.in, x.list)
		if err != nil {
			return out, err
		}
		*x.out = &names
	}
	return out, nil
}

// apply writes the edit to s.
func (l lockChange) apply(s *model.Step) {
	if l.holds != nil {
		s.Holds = *l.holds
	}
	if l.releases != nil {
		s.Releases = *l.releases
	}
}

// targetChange is an edit of what a step, failure path or interruption
// names: set says it changes, and to one or several (none: cleared).
type targetChange struct {
	set     bool
	one     string
	several []string
}

// names reports whether the edit names some instance.
func (t targetChange) names() bool { return t.one != "" || len(t.several) > 0 }

// apply writes the edit (instance and instances: one of them, or
// neither).
func (t targetChange) apply(instance *string, instances *[]string) {
	if t.set {
		*instance, *instances = t.one, t.several
	}
}

// targetEdit reads an edit's instance and instances (pointers: given or
// not); given empty, each clears both.
func targetEdit(instance *string, instances *[]string, code string) (targetChange, error) {
	if instance == nil && instances == nil {
		return targetChange{}, nil
	}
	one, list := "", []string(nil)
	if instance != nil {
		one = *instance
	}
	if instances != nil {
		list = *instances
	}
	o, s, err := targetArgs(one, list, code)
	return targetChange{set: true, one: o, several: s}, err
}

// valueEdit is an edit of a failure path or an interruption: each field
// given changes (when trimmed, never empty; event resolved; targets one
// or several; compensation).
type valueEdit struct {
	when, event, comp *string
	tg                targetChange
}

// newValueEdit checks an edit's input: something to change, a when that
// is not empty (empty says), targets that are one or several.
func newValueEdit(when, event, instance *string, instances *[]string, comp *string, empty string) (valueEdit, error) {
	if when == nil && event == nil && instance == nil && instances == nil && comp == nil {
		return valueEdit{}, usage(CodeNothingToChange, "give at least one of when, event, instance, instances, compensation", "")
	}
	if when != nil && strings.TrimSpace(*when) == "" {
		return valueEdit{}, usage(CodeBadValue, empty, "")
	}
	tg, err := targetEdit(instance, instances, model.CodeFlowBadTarget)
	return valueEdit{when: when, event: event, comp: comp, tg: tg}, err
}

// apply writes the edit; taken refuses a when another value has.
func (ve valueEdit) apply(p *model.Project, el element, taken func(string) error, when, event, instance *string, instances *[]string, comp *string) error {
	if ve.when != nil {
		w := strings.TrimSpace(*ve.when)
		if err := taken(w); err != nil {
			return err
		}
		*when = w
	}
	if ve.event != nil {
		ev, err := flowEvent(p, el, *ve.event)
		if err != nil {
			return err
		}
		*event = ev
	}
	ve.tg.apply(instance, instances)
	setPtr(comp, ve.comp)
	return nil
}

// FlowFailureEditIn changes a failure path.
type FlowFailureEditIn struct {
	Step         string    `json:"step" arg:"step" jsonschema:"the step: Ordering.PlaceOrder/CapturePayment"`
	Failure      string    `json:"failure" arg:"failure" jsonschema:"the failure: its when text, or its number (1 is the first)"`
	When         *string   `json:"when,omitempty" flag:"when" jsonschema:"what goes wrong (it names the failure)"`
	Event        *string   `json:"event,omitempty" flag:"event" jsonschema:"the event raised; empty clears"`
	Instance     *string   `json:"instance,omitempty" flag:"instance" jsonschema:"the instance its event goes to (clears instances); empty: the step's"`
	Instances    *[]string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"several instances its event goes to, comma-separated (clears instance); empty: the step's"`
	Compensation *string   `json:"compensation,omitempty" flag:"compensation" jsonschema:"how it is put right; empty clears"`
	DryRun       bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowFailureEdit changes a failure path of a step.
func FlowFailureEdit() Op[FlowFailureEditIn, EditOut] {
	return Op[FlowFailureEditIn, EditOut]{
		Meta: Meta{Name: "flow.failure.edit", Path: []string{"flow", "failure", "edit"},
			Summary: "Change a failure path of a flow step: what goes wrong, its event, where the event goes, the compensation"},
		Run: func(ctx context.Context, d Deps, in FlowFailureEditIn) (Result[EditOut], error) {
			ve, err := newValueEdit(in.When, in.Event, in.Instance, in.Instances, in.Compensation, "a failure needs to say what goes wrong")
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.Step, KindStep); err != nil {
					return err
				}
				i, err := findFailure(el, in.Failure)
				if err != nil {
					return err
				}
				fl := el.step.Failures[i]
				taken := func(when string) error {
					for k, other := range el.step.Failures {
						if k != i && other.When == when {
							return exists("the failure "+quote(when)+" of "+el.label(), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
						}
					}
					return nil
				}
				return ve.apply(p, el, taken, &fl.When, &fl.Event, &fl.Instance, &fl.Instances, &fl.Compensation)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowFailureRmIn removes a failure path.
type FlowFailureRmIn struct {
	Step    string `json:"step" arg:"step" jsonschema:"the step: Ordering.PlaceOrder/CapturePayment"`
	Failure string `json:"failure" arg:"failure" jsonschema:"the failure: its when text, or its number (1 is the first)"`
	Yes     bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing (needs no yes)"`
}

// FlowFailureRm removes one failure path from a step.
func FlowFailureRm() Op[FlowFailureRmIn, EditOut] {
	return Op[FlowFailureRmIn, EditOut]{
		Meta: Meta{Name: "flow.failure.rm", Path: []string{"flow", "failure", "rm"}, Destructive: true, Summary: "Remove a failure path from a flow step"},
		Run: func(ctx context.Context, d Deps, in FlowFailureRmIn) (Result[EditOut], error) {
			var el element
			label := ""
			opts := editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
				what: func() string { return "removing " + label },
				confirm: func() string {
					return "domainforge flow failure rm " + quote(in.Step) + " " + quote(in.Failure) + " --yes"
				}}
			e, err := edit(ctx, d, opts, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.Step, KindStep); err != nil {
					return err
				}
				i, err := findFailure(el, in.Failure)
				if err != nil {
					return err
				}
				label = fmt.Sprintf("failure %d (%s) of %s", i+1, el.step.Failures[i].When, el.label())
				el.step.Failures = slices.Delete(el.step.Failures, i, i+1)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// failureIndex finds the failure ref names: a failure whose when is ref
// exactly; else one whose when equals ref with the white space around
// either trimmed; only when no when matches either way, and ref is a plain
// ASCII number (no space, no sign), the failure at that position (1 is the
// first). So a when with space around it (U+0085 included: TrimSpace
// strips it) is never read as an index, and a failure that is named is
// the one removed. -1 when none.
func failureIndex(fs []*model.Failure, ref string) int {
	if m := failureMatches(fs, ref); len(m) > 0 {
		return m[0]
	}
	return -1
}

// failureMatches are the failures ref names, by the first rule that
// matches any: its when exactly, else trimmed, else (a plain ASCII
// number) its position. Two or more: the text is ambiguous (two failure
// paths with one when, flow.duplicate_failure).
func failureMatches(fs []*model.Failure, ref string) []int {
	var out []int
	for i, f := range fs {
		if f.When == ref {
			out = append(out, i)
		}
	}
	if len(out) > 0 {
		return out
	}
	t := strings.TrimSpace(ref)
	for i, f := range fs {
		if f.When == t || strings.TrimSpace(f.When) == t {
			out = append(out, i)
		}
	}
	if len(out) > 0 || ref == "" || len(ref) > 9 || strings.Trim(ref, "0123456789") != "" {
		return out
	}
	n, err := strconv.Atoi(ref)
	if err != nil || n < 1 || n > len(fs) {
		return nil
	}
	return []int{n - 1}
}

// findFailure is the failure ref names of el's step: not found, or
// ambiguous (exit 2, listing their numbers) when its text names several.
func findFailure(el element, ref string) (int, error) {
	m := failureMatches(el.step.Failures, ref)
	switch len(m) {
	case 0:
		return -1, notFound(fmt.Sprintf("failure %s of %s", quote(ref), el.label()), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
	case 1:
		return m[0], nil
	}
	var nums []string
	for _, i := range m {
		nums = append(nums, strconv.Itoa(i+1))
	}
	return -1, usage(CodeAmbiguous, fmt.Sprintf("%s names failures %s of %s, which have one when; give its number", quote(ref), strings.Join(nums, " and "), el.label()), "")
}

// flowEvent settles the event a flow step or failure names (eventIn: an
// existing event object, never created; empty is none).
func flowEvent(p *model.Project, el element, ev string) (string, error) {
	if strings.TrimSpace(ev) == "" {
		return "", nil
	}
	f := el.flow
	if _, _, err := eventIn(p, el.ctx, func(r *model.Resolution, n string) *model.Object { return r.FlowObject(f, n) }, ev, false); err != nil {
		return "", err
	}
	return strings.TrimSpace(ev), nil // as written: flows keep their spelling
}
