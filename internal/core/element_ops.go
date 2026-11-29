package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// RmIn is the input to rm: remove any element by reference.
type RmIn struct {
	Ref    string `json:"ref" arg:"ref" jsonschema:"what to remove: Context, Context.Object, Context.Object.field, a term, REQ-nnn, 'From -> To' (a relation), Context.Object#machine, Context.Object#machine/State, Context.Object#machine/From:Event:To (a transition), R-nnn (a rule), Context.Flow, Context.Flow/Command (a step) or a meta URI"`
	Kind   string `json:"kind,omitempty" flag:"kind" jsonschema:"narrow the reference to one kind: context, object, field, term, requirement, relation, machine, state, transition, rule, flow or step"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal; without it nothing is removed and the problems it would leave are listed"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// Rm removes any model element. The per-noun rm commands are this with the
// kind fixed.
func Rm() Op[RmIn, EditOut] {
	return Op[RmIn, EditOut]{
		Meta: Meta{Name: "rm", Examples: []Example{{Args: `rm REQ-002 --dry-run`, Comment: "what removing an element would break, without writing"}}, Destructive: true, Path: []string{"rm"}, Tool: "model_rm",
			Summary: "Remove a context, object, field, term, requirement, relation, machine, state, transition, rule, flow or step by reference; needs {{yes}}"},
		Run: func(ctx context.Context, d Deps, in RmIn) (Result[EditOut], error) {
			return remove(ctx, d, in, "rm")
		},
	}
}

// remove resolves the reference, removes the element and reports what went
// with it. References it breaks stay, and are reported as problems.
// verb is the CLI command the hints name: rm, or object rm and friends
// (which leave out --kind).
func remove(ctx context.Context, d Deps, in RmIn, verb string) (Result[EditOut], error) {
	var target ElementRef
	var also []ElementRef
	needsYes := true
	opts := editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
		what: func() string {
			if !needsYes {
				return ""
			}
			return "removing " + target.Label
		},
		confirm: func() string { return rmCommand(in, verb, true) }}
	e, err := edit(ctx, d, opts, func(p *model.Project) error {
		el, err := resolve(p, in.Ref, in.Kind)
		if err != nil {
			return err
		}
		target = el.ref(p)
		switch el.kind {
		case KindContext:
			for _, o := range el.ctx.Objects {
				also = append(also, relate(RelRemoved, objEl(el.ctx, o).ref(p))...)
			}
			for _, f := range el.ctx.Flows {
				also = append(also, relate(RelRemoved, element{kind: KindFlow, ctx: el.ctx, flow: f}.ref(p))...)
			}
			also = append(also, relate(RelBroken, referenceRefs(p, model.ReferencesToContext(p, el.ctx))...)...)
			return model.RemoveContext(p, el.ctx)
		case KindMachine:
			also = contained(p, el)
			also = append(also, relate(RelBroken, referenceRefs(p, model.StartsIn(p, el.obj, el.mach, ""))...)...)
			return model.RemoveMachine(el.obj, el.mach)
		case KindState:
			for _, t := range model.TransitionsWith(el.mach, el.state) {
				also = append(also, relate(RelBroken, element{kind: KindTransition, ctx: el.ctx, obj: el.obj, mach: el.mach, tr: t}.ref(p))...)
			}
			also = append(also, relate(RelBroken, referenceRefs(p, model.StartsIn(p, el.obj, el.mach, el.state.Name))...)...)
			return model.RemoveState(el.mach, el.state)
		case KindTransition:
			return model.RemoveTransition(el.mach, el.tr)
		case KindRule:
			return model.RemoveRule(el.obj, el.rule)
		case KindFlow:
			also = contained(p, el)
			return model.RemoveFlow(el.ctx, el.flow)
		case KindStep:
			return model.RemoveStep(el.flow, el.step)
		case KindObject:
			also = relate(RelBroken, referenceRefs(p, model.ReferencesTo(p, el.obj))...)
			return model.RemoveObject(p, el.obj)
		case KindField:
			for _, m := range el.obj.Machines {
				if m.Field == el.fld.Name {
					also = append(also, relate(RelBroken, element{kind: KindMachine, ctx: el.ctx, obj: el.obj, mach: m}.ref(p))...)
				}
			}
			also = append(also, relate(RelBroken, readersOf(p, el)...)...)
			return model.RemoveField(el.obj, el.fld)
		case KindTerm:
			return model.RemoveTerm(p, el.term)
		case KindRequirement:
			links := model.RequirementLinks(p, el.req.ID)
			if _, err := model.RemoveRequirement(p, el.req); err != nil {
				return err
			}
			for _, l := range referenceRefs(p, links) {
				l.Kind, l.Label, l.Relation = "link", "link "+el.req.ID+" from "+l.Label, RelRemoved
				also = append(also, l)
			}
			return nil
		default:
			// Nothing refers to a relation: removing one needs no yes.
			needsYes = false
			return model.RemoveRelation(el.ctx, el.rel)
		}
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	next := []string{"domainforge validate"}
	if in.DryRun {
		next = []string{rmCommand(in, verb, needsYes)}
	}
	return e.result(in.DryRun, ActionRemoved, target, also, next), nil
}

// contained lists the elements that go with a removed machine (its states
// and transitions) or flow (its steps, and with them their failure paths).
func contained(p *model.Project, el element) []ElementRef {
	var out []ElementRef
	switch el.kind {
	case KindMachine:
		for _, st := range el.mach.States {
			out = append(out, element{kind: KindState, ctx: el.ctx, obj: el.obj, mach: el.mach, state: st}.ref(p))
		}
		for _, t := range el.mach.Transitions {
			out = append(out, element{kind: KindTransition, ctx: el.ctx, obj: el.obj, mach: el.mach, tr: t}.ref(p))
		}
	case KindFlow:
		for _, st := range el.flow.Steps {
			out = append(out, element{kind: KindStep, ctx: el.ctx, flow: el.flow, step: st}.ref(p))
		}
	}
	return relate(RelRemoved, out...)
}

// rmCommand is the CLI command for a removal, confirmed or not.
func rmCommand(in RmIn, verb string, yes bool) string {
	cmd := "domainforge " + verb + " " + quote(in.Ref)
	if in.Kind != "" && verb == "rm" {
		cmd += " --kind " + in.Kind
	}
	if yes {
		cmd += " --yes"
	}
	return cmd
}

// RenameIn is the input to rename.
type RenameIn struct {
	Ref     string `json:"ref" arg:"ref" jsonschema:"what to rename: Context, Context.Object, Context.Object.field, a term, Context.Object#machine, Context.Object#machine/State, R-nnn (a rule's ID), Context.Flow, Context.Flow/Command (a step's command) or a meta URI"`
	NewName string `json:"new_name" arg:"new-name" jsonschema:"the new name; for an object, Context.Name moves it to another context too"`
	Kind    string `json:"kind,omitempty" flag:"kind" jsonschema:"narrow the reference to one kind: context, object, field, term, machine, state, rule, flow or step"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
	// moveTo, set by object mv, moves the object to this context under its
	// own name; NewName is then unused.
	moveTo string
}

// Rename renames any element, keeping its identity and rewriting every
// reference to it.
func Rename() Op[RenameIn, EditOut] {
	return Op[RenameIn, EditOut]{
		Meta: Meta{Name: "rename", Examples: []Example{{Args: `rename Ordering.Customer Buyer --dry-run`, Comment: "rename an object and see the references it rewrites"}}, Path: []string{"rename"}, Tool: "model_rename",
			Summary: "Rename a context, object, field, term, machine, state, rule, flow or step (or move an object to another context), keeping its identity and rewriting references"},
		Run: rename,
	}
}

func rename(ctx context.Context, d Deps, in RenameIn) (Result[EditOut], error) {
	return renameAs(ctx, d, in, "rename")
}

// renameMachine renames a machine and returns the instances whose start
// names it (Machine/State), rewritten.
func renameMachine(p *model.Project, el element, newName string) ([]ElementRef, error) {
	starts := model.StartsIn(p, el.obj, el.mach, "")
	if err := model.RenameMachine(p, el.obj, el.mach, newName); err != nil {
		return nil, err
	}
	var also []ElementRef
	for _, r := range starts {
		if strings.Contains(strings.TrimPrefix(r.Text, "start: "), "/") {
			also = append(also, relate(RelRewritten, referenceRefs(p, []model.Reference{r})...)...)
		}
	}
	return also, nil
}

// renameState renames a state and returns what it rewrote: the instances
// that start there, then its transitions under their new names.
func renameState(p *model.Project, el element, newName string) ([]ElementRef, error) {
	ts := model.TransitionsWith(el.mach, el.state)
	starts := model.StartsIn(p, el.obj, el.mach, el.state.Name)
	if err := model.RenameState(p, el.obj, el.mach, el.state, newName); err != nil {
		return nil, err
	}
	also := relate(RelRewritten, referenceRefs(p, starts)...)
	for _, t := range ts {
		also = append(also, relate(RelRewritten, element{kind: KindTransition, ctx: el.ctx, obj: el.obj, mach: el.mach, tr: t}.ref(p))...)
	}
	return also, nil
}

// renameAs is rename with the CLI command its hints name.
func renameAs(ctx context.Context, d Deps, in RenameIn, verb string) (Result[EditOut], error) {
	newName := strings.TrimSpace(in.NewName)
	action := ActionRenamed
	var el element
	var also []ElementRef
	rn := &renaming{}
	e, err := edit(ctx, d, editOpts{dryRun: in.DryRun, renamed: rn}, func(p *model.Project) error {
		var err error
		if el, err = resolve(p, in.Ref, in.Kind); err != nil {
			return err
		}
		rn.fragment = model.Fragment(el.uri(p))
		oldForms := el.nameForms()
		defer func() { rn.names = longestFirst(append(oldForms, el.nameForms()...)) }()
		switch el.kind {
		case KindContext:
			also = relate(RelRewritten, referenceRefs(p, model.ReferencesToContext(p, el.ctx))...)
			return model.RenameContext(p, el.ctx, newName)
		case KindObject:
			also = relate(RelRewritten, referenceRefs(p, model.ReferencesTo(p, el.obj))...)
			to := el.ctx
			name := newName
			if in.moveTo != "" {
				if to, err = findContext(p, in.moveTo); err != nil {
					return err
				}
				name = el.obj.Name
			} else if c, n, ok := strings.Cut(newName, "."); ok {
				if to = model.ContextNamed(p, c); to == nil {
					return notFound("context "+c, "domainforge context add "+quote(c))
				}
				name = n
			}
			if to != el.ctx {
				action = ActionMoved
				el.ctx = to
				return model.MoveObject(p, el.obj, to, name)
			}
			return model.RenameObject(p, el.obj, name)
		case KindField:
			also = relate(RelRewritten, readersOf(p, el)...)
			return model.RenameField(p, el.obj, el.fld, newName)
		case KindMachine:
			also, err = renameMachine(p, el, newName)
			return err
		case KindState:
			also, err = renameState(p, el, newName)
			return err
		case KindRule:
			return model.RenameRule(p, el.rule, newName)
		case KindFlow:
			return model.RenameFlow(p, el.flow, newName)
		case KindStep:
			return model.RenameStep(p, el.flow, el.step, newName)
		case KindTransition:
			return usage(CodeBadReference, "a transition is named by its states and event; change them instead",
				"domainforge machine transition edit "+quote(el.name())+" --event <Event>")
		case KindTerm:
			return model.RenameTerm(p, el.term, newName)
		case KindRequirement:
			return usage(CodeBadReference, "a requirement's ID is its identity and cannot be renamed; edit its title instead", "domainforge req edit "+el.req.ID+" --title '…'")
		default:
			return usage(CodeBadReference, "a relation has no name; remove it and relate the contexts again", "")
		}
	})
	if err != nil {
		return Result[EditOut]{}, conflictOnDuplicate(err)
	}
	next := []string{"domainforge validate"}
	if in.DryRun {
		dest := in.NewName
		if in.moveTo != "" {
			dest = in.moveTo
		}
		next = []string{fmt.Sprintf("domainforge %s %s %s", verb, quote(in.Ref), quote(dest))}
	}
	return e.result(in.DryRun, action, el.ref(e.p), also, next), nil
}

// nameForms are the ways problem messages spell an element's name.
func (e element) nameForms() []string {
	switch e.kind {
	case KindContext:
		return []string{e.ctx.Name}
	case KindObject:
		return []string{e.ctx.Name + "." + e.obj.Name, e.obj.Name}
	case KindField:
		return []string{e.obj.Name + "." + e.fld.Name, e.fld.Name}
	case KindTerm:
		return []string{e.term.Name}
	case KindMachine:
		return []string{machineRef(e.ctx, e.obj, e.mach), model.MachineRef(e.obj, e.mach)}
	case KindState:
		return []string{model.MachineRef(e.obj, e.mach) + "/" + e.state.Name, e.state.Name}
	case KindRule:
		return []string{e.rule.ID}
	case KindFlow:
		return []string{flowRef(e.ctx, e.flow), e.flow.Name}
	case KindStep:
		return []string{e.flow.Name + "/" + e.step.Command, e.step.Command}
	}
	return nil
}

// longestFirst sorts names so a qualified one is replaced before its parts.
func longestFirst(names []string) []string {
	slices.SortStableFunc(names, func(a, b string) int { return len(b) - len(a) })
	return slices.DeleteFunc(names, func(s string) bool { return s == "" })
}

// readersOf lists the rules and guards whose expressions name a field, in
// its object, objects that embed it, and guards it fires as an event:
// renaming or removing it leaves them for validation to report
// (rule.type_error); expressions are not rewritten.
func readersOf(p *model.Project, el element) []ElementRef {
	var out []ElementRef
	for _, r := range model.ExpressionReaders(p, el.obj, el.fld.Name) {
		if r.Rule != nil {
			out = append(out, element{kind: KindRule, ctx: r.Context, obj: r.Object, rule: r.Rule}.ref(p))
		} else {
			out = append(out, element{kind: KindTransition, ctx: r.Context, obj: r.Object, mach: r.Machine, tr: r.Transition}.ref(p))
		}
	}
	for _, f := range model.WithUsers(p, el.obj, el.fld.Name) {
		out = append(out, element{kind: KindFlow, ctx: model.FlowOf(p, f), flow: f}.ref(p))
	}
	return out
}
