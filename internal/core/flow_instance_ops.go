package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A flow's instances and interruptions (docs/project-behaviour.md, Instances
// and interruptions): values of the flow, named by name and by when. The
// commands are CLI only; agents write them through model_apply.

// InstanceView is one instance a flow declares.
type InstanceView struct {
	Name      string     `json:"name" jsonschema:"its name, which steps name with instance:"`
	Aggregate string     `json:"aggregate" jsonschema:"the object it is an instance of"`
	Start     string     `json:"start" jsonschema:"the state its machine starts in (Machine/State with several machines); empty: the initial state"`
	With      []WithView `json:"with" jsonschema:"the field values it starts with, by field; the others may hold any value"`
	Shared    bool       `json:"shared" jsonschema:"one aggregate every run of the flow drives, when several runs are checked together (the tla target's runs)"`
}

// WithView is one field value an instance starts with.
type WithView struct {
	Field string `json:"field" jsonschema:"the field"`
	Value any    `json:"value" jsonschema:"its value, as a payload writes it"`
}

// withViews lists an instance's with: values, by field.
func withViews(in *model.Instance) []WithView {
	out := []WithView{}
	keys := make([]string, 0, len(in.With))
	for k := range in.With {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, WithView{Field: k, Value: in.With[k]})
	}
	return out
}

// InterruptionView is what may cut a flow short at any step.
type InterruptionView struct {
	When         string   `json:"when" jsonschema:"what happens; it names the interruption"`
	Event        string   `json:"event" jsonschema:"the event delivered as compensation, if any"`
	Instances    []string `json:"instances" jsonschema:"the instances its event goes to (instance: or instances:); empty: every instance"`
	Compensation string   `json:"compensation" jsonschema:"what is left, and how it is put right"`
}

// instanceEl is a flow and one of its instances, for labels and refs.
func instanceLabel(el element, name string) string {
	return "instance " + flowRef(el.ctx, el.flow) + "/" + name
}

// FlowInstanceAddIn adds an instance to a flow.
type FlowInstanceAddIn struct {
	Flow        string   `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	Name        string   `json:"name" arg:"name" jsonschema:"the instance's name, an identifier unique in the flow: old"`
	Aggregate   string   `json:"aggregate" flag:"aggregate" jsonschema:"the object it is an instance of: an aggregate of the flow's context, or Context.Name"`
	Start       string   `json:"start,omitempty" flag:"start" jsonschema:"the state its machine starts in (Machine/State when the object has several machines); default: the initial state"`
	With        []string `json:"with,omitempty" flag:"with" jsonschema:"a field value it starts with: FIELD=VALUE, VALUE a YAML or JSON value (repeat the flag for more): conflicts=0"`
	Shared      bool     `json:"shared,omitempty" flag:"shared" jsonschema:"one aggregate every run of the flow drives when several runs are checked together (the tla target's runs): two tabs on one directory"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the flow already has an instance with this name"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowInstanceAdd declares an instance of an object in a flow.
func FlowInstanceAdd() Op[FlowInstanceAddIn, EditOut] {
	return Op[FlowInstanceAddIn, EditOut]{
		Meta: Meta{Name: "flow.instance.add", Path: []string{"flow", "instance", "add"},
			Summary: "Declare an instance a flow drives: an object and the state it starts in (two instances of one object are two)"},
		Run: func(ctx context.Context, d Deps, in FlowInstanceAddIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			agg := strings.TrimSpace(in.Aggregate)
			if agg == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "an instance needs the object it is an instance of", "domainforge flow instance add "+quote(in.Flow)+" "+quote(name)+" --aggregate <Object>")
			}
			with, err := parseWith(in.With)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				if model.InstanceNamed(el.flow, name) != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(instanceLabel(el, name), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
				}
				inst := &model.Instance{Name: name, Aggregate: agg, Start: strings.TrimSpace(in.Start), Shared: in.Shared}
				if len(with) > 0 {
					if err := applyWith(model.Resolve(p).FlowObject(el.flow, agg), inst, with, false); err != nil {
						return err
					}
				}
				el.flow.Instances = append(el.flow.Instances, inst)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			ref := el.ref(e.p)
			return e.result(in.DryRun, ActionUpdated, ref, nil,
				[]string{"domainforge flow step add " + quote(flowRef(el.ctx, el.flow)) + " <Command> --instance " + quote(name) + " --event <Event>"}), nil
		},
	}
}

// FlowInstanceEditIn changes an instance.
type FlowInstanceEditIn struct {
	Flow      string   `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	Name      string   `json:"name" arg:"name" jsonschema:"the instance: its name"`
	NewName   *string  `json:"new_name,omitempty" flag:"name" jsonschema:"rename it: every step, failure path and interruption that names it follows"`
	Aggregate *string  `json:"aggregate,omitempty" flag:"aggregate" jsonschema:"the object it is an instance of"`
	Start     *string  `json:"start,omitempty" flag:"start" jsonschema:"the state its machine starts in; empty: the initial state"`
	With      []string `json:"with,omitempty" flag:"with" jsonschema:"a field value it starts with: FIELD=VALUE (repeat the flag for more; FIELD= removes it)"`
	WithClear bool     `json:"with_clear,omitempty" flag:"with-clear" jsonschema:"remove every with value first (with --with: replace them)"`
	Shared    *bool    `json:"shared,omitempty" flag:"shared" jsonschema:"one aggregate every run of the flow drives (true), or each run's own (false)"`
	DryRun    bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowInstanceEdit changes an instance's aggregate or start state.
func FlowInstanceEdit() Op[FlowInstanceEditIn, EditOut] {
	return Op[FlowInstanceEditIn, EditOut]{
		Meta: Meta{Name: "flow.instance.edit", Path: []string{"flow", "instance", "edit"}, Summary: "Change a flow instance's object, the state it starts in, the field values it starts with or whether runs share it"},
		Run: func(ctx context.Context, d Deps, in FlowInstanceEditIn) (Result[EditOut], error) {
			with, err := instanceEditInput(in)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				inst, err := instanceNamed(el, in.Name)
				if err != nil {
					return err
				}
				if err := renameInstance(p, el, inst, in.NewName, &also); err != nil {
					return err
				}
				setPtr(&inst.Aggregate, in.Aggregate)
				setPtr(&inst.Start, in.Start)
				if in.Shared != nil {
					inst.Shared = *in.Shared
				}
				if in.Aggregate != nil {
					also = append(also, droppedWith(p, el, inst)...)
				}
				if len(with) > 0 || in.WithClear {
					return applyWith(model.Resolve(p).FlowObject(el.flow, inst.Aggregate), inst, with, in.WithClear)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), also, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// instanceEditInput checks an instance edit's input and reads its with:
// values.
func instanceEditInput(in FlowInstanceEditIn) ([]withArg, error) {
	if in.NewName == nil && in.Aggregate == nil && in.Start == nil && in.With == nil && !in.WithClear && in.Shared == nil {
		return nil, usage(CodeNothingToChange, "give at least one of new_name, aggregate, start, with, with_clear, shared", "")
	}
	if in.NewName != nil && strings.TrimSpace(*in.NewName) == "" {
		return nil, usage(model.CodeBadValue, "an instance needs a name", "")
	}
	if in.Aggregate != nil && strings.TrimSpace(*in.Aggregate) == "" {
		return nil, usage(model.CodeBadValue, "an instance needs the object it is an instance of", "")
	}
	return parseWith(in.With)
}

// droppedWith drops the with: values inst's (new) aggregate does not
// have, and lists the change.
func droppedWith(p *model.Project, el element, inst *model.Instance) []ElementRef {
	dropped := dropForeignWith(p, el.flow, inst)
	if len(dropped) == 0 {
		return nil
	}
	ref := el.ref(p)
	ref.Label = fmt.Sprintf("%s: instance %s no longer starts with %s (not fields of %s)", ref.Label, inst.Name, strings.Join(dropped, ", "), inst.Aggregate)
	return relate(RelChanged, ref)
}

// renameInstance renames inst (name given and new) and lists what
// followed: each step that names it, and the failure paths and
// interruptions, as rewritten.
func renameInstance(p *model.Project, el element, inst *model.Instance, name *string, also *[]ElementRef) error {
	if name == nil || strings.TrimSpace(*name) == inst.Name {
		return nil
	}
	to := strings.TrimSpace(*name)
	if model.InstanceNamed(el.flow, to) != nil {
		return exists(instanceLabel(el, to), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
	}
	from := inst.Name
	steps, values := model.RenameInstance(el.flow, inst, to)
	for _, s := range steps {
		*also = append(*also, relate(RelRewritten, element{kind: KindStep, ctx: el.ctx, flow: el.flow, step: s}.ref(p))...)
	}
	if len(values) > 0 {
		ref := el.ref(p)
		ref.Label = fmt.Sprintf("%s: %s now name the instance %s (was %s)", ref.Label, strings.Join(values, ", "), to, from)
		*also = append(*also, relate(RelRewritten, ref)...)
	}
	return nil
}

// instanceNamed is el's flow's instance called name (exact, else
// trimmed), or not found.
func instanceNamed(el element, name string) (*model.Instance, error) {
	inst := model.InstanceNamed(el.flow, name)
	if inst == nil {
		inst = model.InstanceNamed(el.flow, strings.TrimSpace(name))
	}
	if inst == nil {
		return nil, notFound(instanceLabel(el, name), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
	}
	return inst, nil
}

// dropForeignWith removes the with: values of in that its (new) aggregate
// does not have as fields, or has as a machine's status field, and
// returns them, sorted.
func dropForeignWith(p *model.Project, f *model.Flow, in *model.Instance) []string {
	o := model.Resolve(p).FlowObject(f, in.Aggregate)
	var dropped []string
	for k := range in.With {
		if o == nil || model.FieldNamed(o, k) == nil || slices.ContainsFunc(o.Machines, func(m *model.Machine) bool { return m.Field == k }) {
			dropped = append(dropped, k)
		}
	}
	slices.Sort(dropped)
	for _, k := range dropped {
		delete(in.With, k)
	}
	if len(in.With) == 0 {
		in.With = nil
	}
	return dropped
}

// FlowInstanceRmIn removes an instance.
type FlowInstanceRmIn struct {
	Flow   string `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	Name   string `json:"name" arg:"name" jsonschema:"the instance: its name"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing (needs no yes)"`
}

// FlowInstanceRm removes an instance from a flow; the steps that name it
// are left (flow.unknown_instance) and listed.
func FlowInstanceRm() Op[FlowInstanceRmIn, EditOut] {
	return Op[FlowInstanceRmIn, EditOut]{
		Meta: Meta{Name: "flow.instance.rm", Path: []string{"flow", "instance", "rm"}, Destructive: true,
			Summary: "Remove an instance from a flow (the steps, failure paths and interruptions that name it are left and reported)"},
		Run: func(ctx context.Context, d Deps, in FlowInstanceRmIn) (Result[EditOut], error) {
			var el element
			var also []ElementRef
			label := ""
			opts := editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
				what: func() string { return "removing " + label },
				confirm: func() string {
					return "domainforge flow instance rm " + quote(in.Flow) + " " + quote(in.Name) + " --yes"
				}}
			e, err := edit(ctx, d, opts, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				name := in.Name
				i := slices.IndexFunc(el.flow.Instances, func(x *model.Instance) bool { return x.Name == name })
				if i < 0 {
					name = strings.TrimSpace(name)
					i = slices.IndexFunc(el.flow.Instances, func(x *model.Instance) bool { return x.Name == name })
				}
				if i < 0 {
					return notFound(instanceLabel(el, in.Name), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
				}
				label = instanceLabel(el, name)
				for _, s := range model.StepsOn(el.flow, name) {
					also = append(also, relate(RelBroken, element{kind: KindStep, ctx: el.ctx, flow: el.flow, step: s}.ref(p))...)
				}
				if on := model.TargetsOn(el.flow, name); len(on) > 0 {
					ref := el.ref(p)
					ref.Label = fmt.Sprintf("%s: the instance %s is still named by %s", ref.Label, name, strings.Join(on, ", "))
					also = append(also, relate(RelBroken, ref)...)
				}
				el.flow.Instances = slices.Delete(el.flow.Instances, i, i+1)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), also, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowInterruptionAddIn adds an interruption to a flow.
type FlowInterruptionAddIn struct {
	Flow         string   `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	When         string   `json:"when" flag:"when" jsonschema:"what happens, at any step: The tab closes"`
	Event        string   `json:"event,omitempty" flag:"event" jsonschema:"the event delivered as compensation, if any: an event object, or Context.Name"`
	Instance     string   `json:"instance,omitempty" flag:"instance" jsonschema:"the instance its event goes to (default: every instance)"`
	Instances    []string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"or several instances its event goes to, comma-separated: old,new"`
	Compensation string   `json:"compensation,omitempty" flag:"compensation" jsonschema:"what is left, and how it is put right"`
	IfNotExists  bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the flow already has an interruption with this when"`
	DryRun       bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowInterruptionAdd adds what may cut a flow short at any step.
func FlowInterruptionAdd() Op[FlowInterruptionAddIn, EditOut] {
	return Op[FlowInterruptionAddIn, EditOut]{
		Meta: Meta{Name: "flow.interruption.add", Path: []string{"flow", "interruption", "add"},
			Summary: "Add an interruption to a flow: what may happen at any step, and the event delivered to its instances"},
		Run: func(ctx context.Context, d Deps, in FlowInterruptionAddIn) (Result[EditOut], error) {
			when := strings.TrimSpace(in.When)
			if when == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "an interruption needs to say what happens", "domainforge flow interruption add "+quote(in.Flow)+" --when '…'")
			}
			one, several, err := targetArgs(in.Instance, in.Instances, model.CodeFlowBadTarget)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				for _, it := range el.flow.Interruptions {
					if it.When == when {
						if in.IfNotExists {
							return nil
						}
						return exists("the interruption "+quote(when)+" of flow "+flowRef(el.ctx, el.flow), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
					}
				}
				ev, err := flowEvent(p, el, in.Event)
				if err != nil {
					return err
				}
				el.flow.Interruptions = append(el.flow.Interruptions, &model.Interruption{When: when, Event: ev, Instance: one, Instances: several, Compensation: strings.TrimSpace(in.Compensation)})
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowInterruptionEditIn changes an interruption.
type FlowInterruptionEditIn struct {
	Flow         string    `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	Interruption string    `json:"interruption" arg:"interruption" jsonschema:"the interruption: its when text, or its number (1 is the first)"`
	When         *string   `json:"when,omitempty" flag:"when" jsonschema:"what happens (it names the interruption)"`
	Event        *string   `json:"event,omitempty" flag:"event" jsonschema:"the event delivered as compensation; empty clears"`
	Instance     *string   `json:"instance,omitempty" flag:"instance" jsonschema:"the instance its event goes to (clears instances); empty: every instance"`
	Instances    *[]string `json:"instances,omitempty" flag:"instances" split:"," jsonschema:"several instances its event goes to, comma-separated (clears instance); empty: every instance"`
	Compensation *string   `json:"compensation,omitempty" flag:"compensation" jsonschema:"what is left, and how it is put right; empty clears"`
	DryRun       bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// FlowInterruptionEdit changes an interruption of a flow.
func FlowInterruptionEdit() Op[FlowInterruptionEditIn, EditOut] {
	return Op[FlowInterruptionEditIn, EditOut]{
		Meta: Meta{Name: "flow.interruption.edit", Path: []string{"flow", "interruption", "edit"},
			Summary: "Change an interruption of a flow: what happens, its event, where the event goes, the compensation"},
		Run: func(ctx context.Context, d Deps, in FlowInterruptionEditIn) (Result[EditOut], error) {
			ve, err := newValueEdit(in.When, in.Event, in.Instance, in.Instances, in.Compensation, "an interruption needs to say what happens")
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				i := model.InterruptionIndex(el.flow.Interruptions, in.Interruption)
				if i < 0 {
					return notFound(fmt.Sprintf("interruption %s of flow %s", quote(in.Interruption), flowRef(el.ctx, el.flow)), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
				}
				it := el.flow.Interruptions[i]
				taken := func(when string) error {
					for k, other := range el.flow.Interruptions {
						if k != i && other.When == when {
							return exists("the interruption "+quote(when)+" of flow "+flowRef(el.ctx, el.flow), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
						}
					}
					return nil
				}
				return ve.apply(p, el, taken, &it.When, &it.Event, &it.Instance, &it.Instances, &it.Compensation)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}

// FlowInterruptionRmIn removes an interruption.
type FlowInterruptionRmIn struct {
	Flow         string `json:"flow" arg:"flow" jsonschema:"the flow: Tooling.RenameProject"`
	Interruption string `json:"interruption" arg:"interruption" jsonschema:"the interruption: its when text, or its number (1 is the first)"`
	Yes          bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun       bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing (needs no yes)"`
}

// FlowInterruptionRm removes one interruption from a flow.
func FlowInterruptionRm() Op[FlowInterruptionRmIn, EditOut] {
	return Op[FlowInterruptionRmIn, EditOut]{
		Meta: Meta{Name: "flow.interruption.rm", Path: []string{"flow", "interruption", "rm"}, Destructive: true, Summary: "Remove an interruption from a flow"},
		Run: func(ctx context.Context, d Deps, in FlowInterruptionRmIn) (Result[EditOut], error) {
			var el element
			label := ""
			opts := editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
				what: func() string { return "removing " + label },
				confirm: func() string {
					return "domainforge flow interruption rm " + quote(in.Flow) + " " + quote(in.Interruption) + " --yes"
				}}
			e, err := edit(ctx, d, opts, func(p *model.Project) error {
				var err error
				if el, err = findFlow(p, in.Flow); err != nil {
					return err
				}
				i := model.InterruptionIndex(el.flow.Interruptions, in.Interruption)
				if i < 0 {
					return notFound(fmt.Sprintf("interruption %s of flow %s", quote(in.Interruption), flowRef(el.ctx, el.flow)), "domainforge flow show "+quote(flowRef(el.ctx, el.flow)))
				}
				label = fmt.Sprintf("interruption %d (%s) of flow %s", i+1, el.flow.Interruptions[i].When, flowRef(el.ctx, el.flow))
				el.flow.Interruptions = slices.Delete(el.flow.Interruptions, i, i+1)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge flow show " + quote(flowRef(el.ctx, el.flow))}), nil
		},
	}
}
