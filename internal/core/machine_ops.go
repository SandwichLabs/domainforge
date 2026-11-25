package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// State machines (docs/project-format.md, Machines): the lifecycle of an
// object, in its file. A machine is named Context.Object#name; a bare
// Context.Object means its lifecycle machine.

// MachineSummary is one machine in a list.
type MachineSummary struct {
	Machine     string `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Object      string `json:"object" jsonschema:"the object it belongs to: Ordering.Order"`
	Field       string `json:"field" jsonschema:"the field that holds its state"`
	Initial     string `json:"initial" jsonschema:"its initial state"`
	States      int    `json:"states" jsonschema:"how many states it has"`
	Transitions int    `json:"transitions" jsonschema:"how many transitions it has"`
	URI         string `json:"uri" jsonschema:"its meta URI"`
}

// MachineListOut lists machines.
type MachineListOut struct {
	Machines []MachineSummary `json:"machines" jsonschema:"machines, by context and object in directory order"`
}

// StateView is one state of a machine.
type StateView struct {
	Name        string `json:"name" jsonschema:"the state's name"`
	Initial     bool   `json:"initial" jsonschema:"a new object starts here"`
	Terminal    bool   `json:"terminal" jsonschema:"there is no way out"`
	Reachable   bool   `json:"reachable" jsonschema:"some chain of transitions leads here from the initial state"`
	Description string `json:"description" jsonschema:"what it means"`
	URI         string `json:"uri" jsonschema:"its meta URI"`
}

// TransitionView is one transition of a machine.
type TransitionView struct {
	Transition  string       `json:"transition" jsonschema:"its name: From:Event:To"`
	From        string       `json:"from" jsonschema:"the state it leaves"`
	To          string       `json:"to" jsonschema:"the state it enters"`
	Event       string       `json:"event" jsonschema:"the domain event that fires it"`
	Command     string       `json:"command" jsonschema:"the verb that asks for it (cancel), naming its generated operation; empty when it has none"`
	Guard       string       `json:"guard" jsonschema:"a CEL condition that must hold, if any"`
	Effects     []EffectView `json:"effects" jsonschema:"the fields it sets as it fires, each from a CEL expression evaluated on the object before it, by field"`
	Actions     []string     `json:"actions" jsonschema:"what the system does as it fires"`
	Description string       `json:"description" jsonschema:"what it means"`
	URI         string       `json:"uri" jsonschema:"its meta URI"`
}

// MachineShowOut describes a machine.
type MachineShowOut struct {
	Machine     string           `json:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Object      string           `json:"object" jsonschema:"the object it belongs to"`
	Field       string           `json:"field" jsonschema:"the field that holds its state"`
	Description string           `json:"description" jsonschema:"what it models"`
	States      []StateView      `json:"states" jsonschema:"its states, in order"`
	Transitions []TransitionView `json:"transitions" jsonschema:"its transitions, in order"`
	URI         string           `json:"uri" jsonschema:"its meta URI"`
	File        string           `json:"file" jsonschema:"the object file that holds it"`
}

func machineShow(p *model.Project, el element) MachineShowOut {
	m := el.mach
	reach := reachable(m)
	out := MachineShowOut{
		Machine: machineRef(el.ctx, el.obj, m), Object: objRef(el.ctx, el.obj), Field: m.Field, Description: m.Description,
		States: []StateView{}, Transitions: []TransitionView{},
		URI: model.MachineURI(p, el.ctx, el.obj, m), File: model.ObjectFile(el.ctx, el.obj),
	}
	for _, s := range m.States {
		out.States = append(out.States, StateView{Name: s.Name, Initial: s.Initial, Terminal: s.Terminal, Reachable: reach[s.Name],
			Description: s.Description, URI: model.StateURI(p, el.ctx, el.obj, m, s)})
	}
	for _, t := range m.Transitions {
		out.Transitions = append(out.Transitions, TransitionView{Transition: t.Key(), From: t.From, To: t.To, Event: t.Event, Command: t.Command,
			Guard: t.Guard, Effects: effectViews(t), Actions: nonNilStrings(t.Actions), Description: t.Description, URI: model.TransitionURI(p, el.ctx, el.obj, m, t)})
	}
	return out
}

// reachable is the states a chain of transitions from an initial state
// reaches.
func reachable(m *model.Machine) map[string]bool {
	out := map[string]bool{}
	var queue []string
	for _, s := range m.States {
		if s.Initial {
			out[s.Name] = true
			queue = append(queue, s.Name)
		}
	}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		for _, t := range m.Transitions {
			if t.From == from && !out[t.To] {
				out[t.To] = true
				queue = append(queue, t.To)
			}
		}
	}
	return out
}

// machineProblems keeps the problems about a machine, its states and its
// transitions (guards included).
func machineProblems(p *model.Project, el element, probs []contract.Problem) []contract.Problem {
	uris := map[string]bool{model.MachineURI(p, el.ctx, el.obj, el.mach): true}
	for _, s := range el.mach.States {
		uris[model.StateURI(p, el.ctx, el.obj, el.mach, s)] = true
	}
	for _, t := range el.mach.Transitions {
		uris[model.TransitionURI(p, el.ctx, el.obj, el.mach, t)] = true
	}
	prefix := model.ObjectFile(el.ctx, el.obj)
	label := "(" + model.MachineRef(el.obj, el.mach)
	out := []contract.Problem{}
	for _, pr := range probs {
		if uris[pr.URI] || (pr.URI == "" && strings.HasPrefix(pr.Location, prefix) && strings.Contains(pr.Location, label)) {
			out = append(out, pr)
		}
	}
	return out
}

// MachineAddIn adds a machine to an object.
type MachineAddIn struct {
	Machine     string `json:"machine" arg:"machine" jsonschema:"the object and the machine's name: Ordering.Order#lifecycle (Ordering.Order alone means #lifecycle)"`
	Field       string `json:"field,omitempty" flag:"field" jsonschema:"the object's field that holds the state (default: its status or state field)"`
	Description string `json:"description,omitempty" flag:"description" jsonschema:"what the machine models"`
	IfNotExists bool   `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the object already has the machine"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineAdd adds a state machine to an object.
func MachineAdd() Op[MachineAddIn, EditOut] {
	return Op[MachineAddIn, EditOut]{
		Meta: Meta{Name: "machine.add", Path: []string{"machine", "add"}, Summary: "Add a state machine (a lifecycle) to an object, bound to its status field"},
		Run: func(ctx context.Context, d Deps, in MachineAddIn) (Result[EditOut], error) {
			objPart, name, _ := strings.Cut(machineDefault(in.Machine), "#")
			name = strings.TrimSpace(name)
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				c, o, err := findObject(p, objPart)
				if err != nil {
					return err
				}
				el = element{kind: KindMachine, ctx: c, obj: o}
				if el.mach = model.MachineNamed(o, name); el.mach != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(el.label(), "domainforge machine show "+quote(el.name()))
				}
				field := strings.TrimSpace(in.Field)
				if field == "" {
					for _, cand := range []string{"status", "state"} {
						if model.FieldNamed(o, cand) != nil {
							field = cand
							break
						}
					}
				}
				if field == "" {
					return usage(CodeBadValue, objRef(c, o)+" has no status or state field; name the field that holds the machine's state",
						"domainforge machine add "+quote(in.Machine)+" --field <field>")
				}
				el.mach = &model.Machine{Name: name, Field: field, Description: strings.TrimSpace(in.Description)}
				// A bare start names the only machine: name it before there are two.
				also = relate(RelRewritten, referenceRefs(p, model.QualifyStarts(p, o))...)
				o.Machines = append(o.Machines, el.mach)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), also,
				[]string{"domainforge machine state add " + quote(el.name()) + " <State> --initial"}), nil
		},
	}
}

// MachineListIn filters the machine list.
type MachineListIn struct {
	Context string `json:"context,omitempty" flag:"context" jsonschema:"only this context's machines"`
	Object  string `json:"object,omitempty" flag:"object" jsonschema:"only this object's machines: Context.Object"`
}

// MachineList lists state machines.
func MachineList() Op[MachineListIn, MachineListOut] {
	return Op[MachineListIn, MachineListOut]{
		Meta: Meta{Name: "machine.list", Path: []string{"machine", "list"}, Summary: "List state machines, optionally of one context or object", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in MachineListIn) (Result[MachineListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[MachineListOut]{}, err
			}
			objs, err := objectsIn(p, in.Context, in.Object)
			if err != nil {
				return Result[MachineListOut]{}, err
			}
			out := MachineListOut{Machines: []MachineSummary{}}
			for _, oe := range objs {
				for _, m := range oe.obj.Machines {
					s := MachineSummary{Machine: machineRef(oe.ctx, oe.obj, m), Object: objRef(oe.ctx, oe.obj), Field: m.Field,
						States: len(m.States), Transitions: len(m.Transitions), URI: model.MachineURI(p, oe.ctx, oe.obj, m)}
					if i := model.InitialState(m); i != nil {
						s.Initial = i.Name
					}
					out.Machines = append(out.Machines, s)
				}
			}
			next := []string{}
			if len(out.Machines) > 0 {
				next = append(next, "domainforge machine show "+quote(out.Machines[0].Machine))
			}
			return Result[MachineListOut]{Data: out, Next: next}, nil
		},
	}
}

// objectsIn lists the objects of one object reference, of one context, or
// of the whole project, in directory order.
func objectsIn(p *model.Project, ctxRef, objectRef string) ([]element, error) {
	switch {
	case objectRef != "":
		c, o, err := findObject(p, objectRef)
		return []element{objEl(c, o)}, err
	case ctxRef != "":
		c, err := findContext(p, ctxRef)
		if err != nil {
			return nil, err
		}
		return objectsOf(c), nil
	}
	var out []element
	for _, c := range p.Contexts {
		out = append(out, objectsOf(c)...)
	}
	return out, nil
}

func objectsOf(c *model.Context) []element {
	out := make([]element, 0, len(c.Objects))
	for _, o := range c.Objects {
		out = append(out, objEl(c, o))
	}
	return out
}

// MachineShowIn names a machine.
type MachineShowIn struct {
	Machine string `json:"machine" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle (Ordering.Order alone means #lifecycle), or a meta URI"`
}

// MachineShow describes a machine and the problems validation finds in it.
func MachineShow() Op[MachineShowIn, MachineShowOut] {
	return Op[MachineShowIn, MachineShowOut]{
		Meta: Meta{Name: "machine.show", Path: []string{"machine", "show"}, Summary: "Show a state machine: states, transitions and their problems", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, in MachineShowIn) (Result[MachineShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[MachineShowOut]{}, err
			}
			el, err := findMachine(p, in.Machine)
			if err != nil {
				return Result[MachineShowOut]{}, err
			}
			return Result[MachineShowOut]{Data: machineShow(p, el), Problems: machineProblems(p, el, validateProject(ctx, d, p)),
				Next: []string{"domainforge machine simulate " + quote(el.name()) + " --event <Event>"}}, nil
		},
	}
}

// MachineEditIn changes a machine.
type MachineEditIn struct {
	Machine     string  `json:"machine" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Field       *string `json:"field,omitempty" flag:"field" jsonschema:"the field that holds its state"`
	Description *string `json:"description,omitempty" flag:"description" jsonschema:"what it models; empty clears"`
	DryRun      bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineEdit changes a machine's field or description.
func MachineEdit() Op[MachineEditIn, EditOut] {
	return Op[MachineEditIn, EditOut]{
		Meta: Meta{Name: "machine.edit", Path: []string{"machine", "edit"}, Summary: "Change a state machine's status field or description"},
		Run: func(ctx context.Context, d Deps, in MachineEditIn) (Result[EditOut], error) {
			if in.Field == nil && in.Description == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of field, description", "")
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findMachine(p, in.Machine); err != nil {
					return err
				}
				setPtr(&el.mach.Field, in.Field)
				setPtr(&el.mach.Description, in.Description)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge machine show " + quote(el.name())}), nil
		},
	}
}

// MachineStateAddIn adds a state.
type MachineStateAddIn struct {
	Machine     string `json:"machine" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	Name        string `json:"name" arg:"name" jsonschema:"the state's name, an identifier: Placed"`
	Initial     bool   `json:"initial,omitempty" flag:"initial" jsonschema:"a new object starts in this state (the machine's other states stop being initial)"`
	Terminal    bool   `json:"terminal,omitempty" flag:"terminal" jsonschema:"there is no way out of this state"`
	Description string `json:"description,omitempty" flag:"description" jsonschema:"what the state means"`
	IfNotExists bool   `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the machine already has the state"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineStateAdd adds a state to a machine.
func MachineStateAdd() Op[MachineStateAddIn, EditOut] {
	return Op[MachineStateAddIn, EditOut]{
		Meta: Meta{Name: "machine.state.add", Path: []string{"machine", "state", "add"}, Summary: "Add a state to a state machine"},
		Run: func(ctx context.Context, d Deps, in MachineStateAddIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findMachine(p, in.Machine); err != nil {
					return err
				}
				el.kind = KindState
				if el.state = model.StateNamed(el.mach, name); el.state != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(el.label(), "domainforge machine show "+quote(machineRef(el.ctx, el.obj, el.mach)))
				}
				el.state = &model.State{Name: name, Initial: in.Initial, Terminal: in.Terminal, Description: strings.TrimSpace(in.Description)}
				if in.Initial {
					also = clearInitial(p, el)
				}
				el.mach.States = append(el.mach.States, el.state)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), also,
				[]string{"domainforge machine transition add " + quote(machineRef(el.ctx, el.obj, el.mach)) + " <From> " + quote(name) + " --event <Event>"}), nil
		},
	}
}

// clearInitial makes every state of el's machine but el's not initial, and
// lists those it changed.
func clearInitial(p *model.Project, el element) []ElementRef {
	var out []ElementRef
	for _, s := range el.mach.States {
		if s != el.state && s.Initial {
			s.Initial = false
			out = append(out, element{kind: KindState, ctx: el.ctx, obj: el.obj, mach: el.mach, state: s}.ref(p))
		}
	}
	return relate(RelChanged, out...)
}

// MachineStateEditIn changes a state.
type MachineStateEditIn struct {
	State       string  `json:"state" arg:"state" jsonschema:"the state: Ordering.Order#lifecycle/Placed"`
	Initial     *bool   `json:"initial,omitempty" flag:"initial" jsonschema:"whether a new object starts here (true makes the other states not initial)"`
	Terminal    *bool   `json:"terminal,omitempty" flag:"terminal" jsonschema:"whether there is no way out"`
	Description *string `json:"description,omitempty" flag:"description" jsonschema:"what it means; empty clears"`
	DryRun      bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineStateEdit marks a state initial or terminal, or describes it.
func MachineStateEdit() Op[MachineStateEditIn, EditOut] {
	return Op[MachineStateEditIn, EditOut]{
		Meta: Meta{Name: "machine.state.edit", Path: []string{"machine", "state", "edit"}, Summary: "Mark a state initial or terminal, or change its description"},
		Run: func(ctx context.Context, d Deps, in MachineStateEditIn) (Result[EditOut], error) {
			if in.Initial == nil && in.Terminal == nil && in.Description == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of initial, terminal, description", "")
			}
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.State, KindState); err != nil {
					return err
				}
				setBoolPtr(&el.state.Initial, in.Initial)
				setBoolPtr(&el.state.Terminal, in.Terminal)
				setPtr(&el.state.Description, in.Description)
				if in.Initial != nil && *in.Initial {
					also = clearInitial(p, el)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), also,
				[]string{"domainforge machine show " + quote(machineRef(el.ctx, el.obj, el.mach))}), nil
		},
	}
}

// MachineTransitionAddIn adds a transition.
type MachineTransitionAddIn struct {
	Machine     string   `json:"machine" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
	From        string   `json:"from" arg:"from" jsonschema:"the state it leaves"`
	To          string   `json:"to" arg:"to" jsonschema:"the state it enters"`
	Event       string   `json:"event" flag:"event" jsonschema:"the domain event that fires it: an event object of the machine's context (created, kind event, when it does not exist yet) or Context.Event"`
	Command     string   `json:"command,omitempty" flag:"command" jsonschema:"the verb that asks for it (cancel, pay): it names the generated action operation (POST /orders/{id}/cancel); default the event's name less the object's"`
	Guard       string   `json:"guard,omitempty" flag:"guard" jsonschema:"a CEL condition that must hold for it to fire, over the object's fields, self (the object) and event (the event's payload): event.amount == total"`
	Effect      []string `json:"effect,omitempty" flag:"effect" jsonschema:"a field it sets as it fires: FIELD=EXPR, a CEL expression over the guard's variables evaluated on the object before the transition (repeat the flag for more): attempts=attempts + 1"`
	Action      []string `json:"action,omitempty" flag:"action" jsonschema:"what the system does as it fires (repeat the flag for more)"`
	Description string   `json:"description,omitempty" flag:"description" jsonschema:"what it means"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the machine already has this transition (same states and event)"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineTransitionAdd adds a transition, creating its event when it is new.
func MachineTransitionAdd() Op[MachineTransitionAddIn, EditOut] {
	return Op[MachineTransitionAddIn, EditOut]{
		Meta: Meta{Name: "machine.transition.add", Path: []string{"machine", "transition", "add"},
			Summary: "Add a transition between two states, fired by an event (created when new), with an optional guard"},
		Run: func(ctx context.Context, d Deps, in MachineTransitionAddIn) (Result[EditOut], error) {
			if err := exprTooLarge("a guard", in.Guard); err != nil {
				return Result[EditOut]{}, err
			}
			effects, err := parseEffects(in.Effect)
			if err != nil {
				return Result[EditOut]{}, err
			}
			ev := strings.TrimSpace(in.Event)
			if ev == "" {
				return Result[EditOut]{}, usage(CodeBadValue, "a transition needs the event that fires it",
					"domainforge machine transition add "+quote(in.Machine)+" "+quote(in.From)+" "+quote(in.To)+" --event <Event>")
			}
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findMachine(p, in.Machine); err != nil {
					return err
				}
				el.kind = KindTransition
				ev, created, err := eventRef(p, el.ctx, el.obj, ev, true)
				if err != nil {
					return err
				}
				t := &model.Transition{From: strings.TrimSpace(in.From), To: strings.TrimSpace(in.To), Event: ev, Command: strings.TrimSpace(in.Command),
					Guard: strings.TrimSpace(in.Guard), Actions: cleanList(in.Action), Description: strings.TrimSpace(in.Description)}
				if el.tr = model.TransitionKeyed(el.mach, t.Key()); el.tr != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(el.label(), "domainforge machine show "+quote(machineRef(el.ctx, el.obj, el.mach)))
				}
				if err := applyEffects(el.obj, t, effects, false); err != nil {
					return err
				}
				el.tr = t
				el.mach.Transitions = append(el.mach.Transitions, t)
				if created != nil {
					also = append(also, relate(RelCreated, objEl(el.ctx, created).ref(p))...)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), also,
				[]string{"domainforge machine analyze " + quote(machineRef(el.ctx, el.obj, el.mach))}), nil
		},
	}
}

// CodeBadEvent is an event name that is neither an identifier nor
// Context.Event (usage, exit 2).
const CodeBadEvent = "machine.bad_event"

// eventRef settles the event a transition (or a flow step) of o names, the
// one rule every front end gets: a bare identifier names an object of o's
// context (created, kind event, when create and it names nothing yet);
// Context.Event names an existing object of that context (never created
// there). Anything else is machine.bad_event (exit 2); a context that does
// not exist, or a qualified name that names nothing, is
// machine.unknown_event, and an object that is not an event is
// machine.not_an_event (exit 1: refused, never written). Validate keeps
// reporting hand-written files. It returns the name as written (own-context
// qualified names made bare) and the object it created, if any.
func eventRef(p *model.Project, c *model.Context, o *model.Object, ev string, create bool) (string, *model.Object, error) {
	return eventIn(p, c, func(r *model.Resolution, name string) *model.Object { return r.Object(o, name) }, ev, create)
}

// eventIn is eventRef with the lookup a flow uses (its context's objects).
func eventIn(p *model.Project, c *model.Context, lookup func(*model.Resolution, string) *model.Object, ev string, create bool) (string, *model.Object, error) {
	ev = model.CanonicalEvent(c, strings.TrimSpace(ev))
	r := model.Resolve(p)
	kindOf := func(name string) (string, bool) {
		if e := lookup(r, name); e != nil {
			return e.Kind, true
		}
		return "", false
	}
	must, err := CheckEventName(ev, c.Name, func(n string) bool { return r.ContextNamed(n) != nil }, kindOf, create)
	if err != nil || !must {
		return ev, nil, err
	}
	made := &model.Object{Name: ev, Kind: model.KindEvent}
	c.Objects = append(c.Objects, made)
	return ev, made, nil
}

// applyEvents refuses the event names an apply document wrote or changed
// (model.ApplyResult.Events) that no command can write: neither an
// identifier nor Context.Event (machine.bad_event, exit 2), each at its
// document line. Everything else CheckEventName refuses (an unknown
// context or event, an object that is not an event) is a dangling
// reference like any other here: rm never rewrites references and object
// edit --kind changes what they name, so the commands write such states,
// and an export must apply back (states the commands can write
// round-trip). validate reports them, and the apply goes ahead.
func applyEvents(res model.ApplyResult) error {
	var probs []contract.Problem
	for _, u := range res.Events {
		if err := checkEventSyntax(strings.TrimSpace(u.Event)); err != nil {
			for _, pr := range contract.ProblemsOf(err) {
				pr.Location = u.Location
				probs = append(probs, pr)
			}
		}
	}
	// What else no command can write: a source the document writes or
	// changes that is empty or has a bad url, path or line, and a shard
	// that is not a shard name.
	probs = append(probs, res.Refused...)
	if len(probs) > 0 {
		return contract.Problems(contract.ExitUsage, probs)
	}
	return nil
}

// checkEventSyntax is CheckEventName's first rule: an identifier
// (PaymentReceived) or Context.Event, else machine.bad_event.
func checkEventSyntax(ev string) error {
	ctx, name, qualified := strings.Cut(ev, ".")
	if !qualified {
		name = ev
	}
	if !model.IsIdentifier(name) || (qualified && !model.IsIdentifier(ctx)) {
		return usage(CodeBadEvent, fmt.Sprintf("%q is not an event name: give an identifier (PaymentReceived) or Context.Event", ev), "")
	}
	return nil
}

// CheckEventName is eventRef's rule over what a front end knows, so the
// TUI and the playground refuse inline, before sending, with core's
// message: ev as written (own-context names already bare), the context it
// is named from, whether a context exists, the kind of the object a name
// resolves to (as the transition reads it) and whether a bare new name
// would be created. It reports whether the event must be created.
func CheckEventName(ev, home string, contextExists func(string) bool, kindOf func(string) (string, bool), create bool) (bool, error) {
	if err := checkEventSyntax(ev); err != nil {
		return false, err
	}
	ctx, name, qualified := strings.Cut(ev, ".")
	if !qualified {
		ctx, name = home, ev
	}
	if qualified && !contextExists(ctx) {
		return false, contract.Fail(contract.ExitInvalid, model.CodeUnknownEvent, fmt.Sprintf("there is no context %s for the event %s", ctx, ev), "domainforge context list")
	}
	kind, found := kindOf(ev)
	switch {
	case !found && (qualified || !create):
		return false, contract.Fail(contract.ExitInvalid, model.CodeUnknownEvent, fmt.Sprintf("%s is not an object in %s", name, ctx),
			"domainforge object add "+quote(ctx+"."+name)+" --kind event")
	case !found:
		return true, nil
	case kind != model.KindEvent:
		if kind == "" {
			kind = "an object"
		}
		return false, contract.Fail(contract.ExitInvalid, model.CodeNotAnEvent, fmt.Sprintf("%s in %s is %s, not an event", name, ctx, kind), "")
	}
	return false, nil
}

// MachineTransitionEditIn changes a transition.
type MachineTransitionEditIn struct {
	Transition   string    `json:"transition" arg:"transition" jsonschema:"the transition: Ordering.Order#lifecycle/Placed:PaymentReceived:Paid (or Placed:Paid when unique)"`
	Event        *string   `json:"event,omitempty" flag:"event" jsonschema:"the event that fires it (created when it does not exist yet)"`
	Command      *string   `json:"command,omitempty" flag:"command" jsonschema:"the verb that asks for it (cancel), naming its generated operation; empty clears"`
	Guard        *string   `json:"guard,omitempty" flag:"guard" jsonschema:"a CEL condition that must hold; empty clears"`
	Effect       []string  `json:"effect,omitempty" flag:"effect" jsonschema:"set a field as it fires: FIELD=EXPR (repeat the flag for more; FIELD= removes that effect)"`
	EffectsClear bool      `json:"effects_clear,omitempty" flag:"effects-clear" jsonschema:"remove every effect first (with --effect: replace them)"`
	Action       *[]string `json:"action,omitempty" flag:"action" jsonschema:"what the system does as it fires (repeat; replaces the list; empty clears)"`
	Description  *string   `json:"description,omitempty" flag:"description" jsonschema:"what it means; empty clears"`
	DryRun       bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// MachineTransitionEdit changes a transition's event, guard, actions or
// description.
func MachineTransitionEdit() Op[MachineTransitionEditIn, EditOut] {
	return Op[MachineTransitionEditIn, EditOut]{
		Meta: Meta{Name: "machine.transition.edit", Path: []string{"machine", "transition", "edit"}, Summary: "Change a transition's event, command, guard, effects, actions or description"},
		Run: func(ctx context.Context, d Deps, in MachineTransitionEditIn) (Result[EditOut], error) {
			effects, err := checkTransitionEdit(in)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			var also []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolve(p, in.Transition, KindTransition); err != nil {
					return err
				}
				if in.Event != nil {
					ev, created, err := eventRef(p, el.ctx, el.obj, *in.Event, true)
					if err != nil {
						return err
					}
					el.tr.Event = ev
					if created != nil {
						also = append(also, relate(RelCreated, objEl(el.ctx, created).ref(p))...)
					}
				}
				setPtr(&el.tr.Command, in.Command)
				setPtr(&el.tr.Guard, in.Guard)
				if len(effects) > 0 || in.EffectsClear {
					if err := applyEffects(el.obj, el.tr, effects, in.EffectsClear); err != nil {
						return err
					}
				}
				if in.Action != nil {
					el.tr.Actions = cleanList(*in.Action)
				}
				setPtr(&el.tr.Description, in.Description)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), also,
				[]string{"domainforge machine analyze " + quote(machineRef(el.ctx, el.obj, el.mach))}), nil
		},
	}
}

// checkTransitionEdit refuses an edit that changes nothing, clears the
// event, or has a guard or effect over the limits, before anything loads.
func checkTransitionEdit(in MachineTransitionEditIn) ([]effectArg, error) {
	if in.Event == nil && in.Command == nil && in.Guard == nil && in.Effect == nil && !in.EffectsClear && in.Action == nil && in.Description == nil {
		return nil, usage(CodeNothingToChange, "give at least one of event, command, guard, effect, effects_clear, action, description", "")
	}
	if in.Event != nil && strings.TrimSpace(*in.Event) == "" {
		return nil, usage(CodeBadValue, "a transition needs the event that fires it", "")
	}
	if in.Guard != nil {
		if err := exprTooLarge("a guard", *in.Guard); err != nil {
			return nil, err
		}
	}
	return parseEffects(in.Effect)
}

// MachineAnalyzeOut is a machine's analysis; the findings are the problems.
type MachineAnalyzeOut struct {
	Machine     string      `json:"machine" jsonschema:"the machine"`
	States      []StateView `json:"states" jsonschema:"its states, with whether each can be reached"`
	Unreachable []string    `json:"unreachable" jsonschema:"states no chain of transitions reaches from the initial state"`
	DeadEnds    []string    `json:"dead_ends" jsonschema:"states that are not terminal but have no way out"`
	Errors      int         `json:"errors" jsonschema:"error findings (listed in problems)"`
	Warnings    int         `json:"warnings" jsonschema:"warning findings (listed in problems)"`
}

// MachineAnalyzeIn names the machine to analyse.
type MachineAnalyzeIn struct {
	Machine string `json:"machine" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle"`
}

// MachineAnalyze reports a machine's structural findings: unreachable
// states, dead ends, a missing initial state, overlapping guards, guards
// that do not type-check.
func MachineAnalyze() Op[MachineAnalyzeIn, MachineAnalyzeOut] {
	return Op[MachineAnalyzeIn, MachineAnalyzeOut]{
		Meta: Meta{Name: "machine.analyze", Path: []string{"machine", "analyze"}, ReadOnly: true,
			Summary: "Analyse a state machine: unreachable states, dead ends, a missing initial state, overlapping or ill-typed guards"},
		Run: func(ctx context.Context, d Deps, in MachineAnalyzeIn) (Result[MachineAnalyzeOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[MachineAnalyzeOut]{}, err
			}
			el, err := findMachine(p, in.Machine)
			if err != nil {
				return Result[MachineAnalyzeOut]{}, err
			}
			show := machineShow(p, el)
			out := MachineAnalyzeOut{Machine: show.Machine, States: show.States, Unreachable: []string{}, DeadEnds: []string{}}
			probs := machineProblems(p, el, validateProject(ctx, d, p))
			for _, pr := range probs {
				switch pr.Code {
				case model.CodeUnreachableState, model.CodeDeadEnd:
					_, elem, _ := strings.Cut(pr.Location, "(")
					_, state, _ := strings.Cut(strings.TrimSuffix(elem, ")"), "/")
					if pr.Code == model.CodeUnreachableState {
						out.Unreachable = append(out.Unreachable, state)
					} else {
						out.DeadEnds = append(out.DeadEnds, state)
					}
				}
			}
			out.Errors, out.Warnings, _ = countSeverities(probs)
			next := []string{"domainforge machine simulate " + quote(el.name()) + " --event <Event>"}
			if len(probs) > 0 && probs[0].Hint != "" {
				next = append([]string{probs[0].Hint}, next...)
			}
			return Result[MachineAnalyzeOut]{Data: out, Problems: probs, Next: next}, nil
		},
	}
}

// MachineSimulateIn is a simulation to run.
type MachineSimulateIn struct {
	Machine string   `json:"machine,omitempty" arg:"machine" jsonschema:"the machine: Ordering.Order#lifecycle; left out with flow, the run follows the flow's steps instead (flow simulate)"`
	From    string   `json:"from,omitempty" flag:"from" jsonschema:"the state to start in (default: the initial state)"`
	Event   []string `json:"event,omitempty" flag:"event" jsonschema:"an event to apply, in order (repeat the flag): its name, or Name=PAYLOAD with the event's payload as JSON or YAML, e.g. PaymentReceived={\"amount\": {\"amount\": 25, \"currency\": \"EUR\"}}"`
	Object  string   `json:"object,omitempty" flag:"object" jsonschema:"the object's payload as JSON or YAML (its fields; the status field is set as the machine moves)"`
	Flow    string   `json:"flow,omitempty" flag:"flow" jsonschema:"with a machine: simulate in this flow, starting where it starts the machine (an instance's start state), the events the ones given; with no machine: run the flow's steps end to end (flow simulate), the result in run"`
	// Instance and Interrupt need Flow.
	Instance         string `json:"instance,omitempty" flag:"instance" jsonschema:"the flow's instance whose start state to begin in (default: the implicit instance, which starts in the initial state)"`
	Interrupt        string `json:"interrupt,omitempty" flag:"interrupt" jsonschema:"the flow's interruption to deliver (its when text, or its number): after the events (with a machine) or in place of the step interrupt_at names (a flow run); its event is delivered as compensation and the run ends interrupted"`
	InterruptPayload string `json:"interrupt_payload,omitempty" flag:"interrupt-payload" jsonschema:"the payload of the interruption's event, as JSON or YAML"`
	// A flow run (flow with no machine; flow simulate's input): the
	// output is run.
	InstanceObject []string `json:"instance_object,omitempty" flag:"instance-object" jsonschema:"with flow and no machine: an instance's starting object (repeat the flag), INSTANCE=PAYLOAD over its with: values; INSTANCE a declared instance's name, or an object a step names as aggregate for its implicit instance"`
	Payload        []string `json:"payload,omitempty" flag:"payload" jsonschema:"with flow and no machine: a step's event payload (repeat the flag), STEP=PAYLOAD, STEP its command or number"`
	Failure        []string `json:"failure,omitempty" flag:"failure" jsonschema:"with flow and no machine: the failure path a blocked step takes (repeat the flag), STEP=WHEN (its when or number; default the first)"`
	FailurePayload []string `json:"failure_payload,omitempty" flag:"failure-payload" jsonschema:"with flow and no machine: the payload of the event a step's failure path delivers (repeat the flag), STEP=PAYLOAD (default empty)"`
	InterruptAt    string   `json:"interrupt_at,omitempty" flag:"interrupt-at" jsonschema:"with flow and no machine: the step the interruption takes the place of (its command or number, 1 before the first); needed with interrupt"`
	Expect         *string  `json:"expect,omitempty" flag:"expect" jsonschema:"with flow and no machine: make the run a check, the end it must have (done, failed, stuck or interrupted, optionally @STEP); another end fails (exit 1)"`
	Held           []string `json:"held,omitempty" flag:"held" jsonschema:"with flow and no machine: a held instance (one a step holds) whose lock another run holds throughout (repeat the flag): a step that names it is blocked, a compensation skips it"`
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
		Meta: Meta{Name: "machine.simulate", Path: []string{"machine", "simulate"}, Tool: "machine_simulate", ReadOnly: true,
			Summary: "Step a state machine through events with sample payloads: which transitions fire and which guards pass or fail; with a flow and no machine, run the flow's steps end to end (flow simulate)"},
		Run: func(ctx context.Context, d Deps, in MachineSimulateIn) (Result[model.SimOutput], error) {
			if strings.TrimSpace(in.Machine) == "" {
				return machineSimulateFlow(ctx, d, in)
			}
			if len(in.InstanceObject) > 0 || len(in.Payload) > 0 || len(in.Failure) > 0 || len(in.FailurePayload) > 0 || strings.TrimSpace(in.InterruptAt) != "" || in.Expect != nil || len(in.Held) > 0 {
				return Result[model.SimOutput]{}, usage(CodeBadValue, "instance objects, step payloads, failure paths, the interruption's step, held locks and expect are a flow run's: give the flow and no machine", "")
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
				return Result[model.SimOutput]{}, usage(CodeBadValue, err.Error(), "domainforge machine show "+quote(el.name()))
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
			return nil, usage(CodeBadValue, fmt.Sprintf("event %d has no name: give Name or Name=PAYLOAD", i+1), "")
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
		return Result[model.SimOutput]{}, usage(CodeBadValue, "name the machine to simulate, or a flow alone to run its steps", "domainforge machine list")
	}
	if strings.TrimSpace(in.From) != "" || len(in.Event) > 0 || strings.TrimSpace(in.Object) != "" || strings.TrimSpace(in.Instance) != "" {
		return Result[model.SimOutput]{}, usage(CodeBadValue, "a flow run follows the flow's steps: from, event, object and instance are a machine's (give instance objects and step payloads instead, or name the machine)", "")
	}
	wrap := func(out model.FlowRunOutput) model.SimOutput {
		return model.SimOutput{Steps: []model.SimStep{}, Run: &out}
	}
	res, err := runFlow(ctx, d, FlowSimulateIn{Flow: in.Flow, Object: in.InstanceObject, Payload: in.Payload, Failure: in.Failure, FailurePayload: in.FailurePayload,
		Interrupt: in.Interrupt, InterruptAt: in.InterruptAt, InterruptPayload: in.InterruptPayload, Expect: in.Expect, Held: in.Held}, func(out model.FlowRunOutput) any { return wrap(out) })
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
			if reported[rr.Rule] || rr.Result == model.ResultPass {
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
			Message: fmt.Sprintf("%d %s not checked (%s): the object leaves out %s; give them in the object's payload", len(ids), plural(len(ids), "rule", "rules"),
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
			return usage(CodeBadValue, "an instance or an interruption is a flow's: name the flow too", "domainforge flow list")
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
			return usage(CodeBadValue, fmt.Sprintf("%s is an instance of %s, not of %s", instanceLabel(fl, name), inst.Aggregate, objLabel(el.ctx, el.obj)), "domainforge flow show "+quote(flowRef(fl.ctx, f)))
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
				return usage(CodeBadValue, "the interruption's event does not go to this instance, so it takes no payload", "")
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
		return usage(CodeBadValue, "an interruption's payload needs the interruption", "")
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
