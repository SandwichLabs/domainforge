package gen

// The eval target's machines (docs/project-behaviour.md, Machines outside
// DomainForge): each machine's states with the value its status field
// takes, its transitions with their guards and effects lowered, the names
// the object writes with what they resolve to, and examples: one step
// per transition's state and event, as model.Simulate gives it, which the
// emitted tests replay.

import (
	"context"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalName is a name an object writes and the object it resolves to
// ("" for none).
type evalName struct {
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
}

type evalMachine struct {
	Name        string           `json:"name"`
	Field       string           `json:"field,omitempty"`
	States      []evalState      `json:"states"`
	Transitions []evalTransition `json:"transitions"`
	Examples    []evalExample    `json:"examples,omitempty"`
}

type evalState struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Initial  bool   `json:"initial,omitempty"`
	Terminal bool   `json:"terminal,omitempty"`
}

type evalTransition struct {
	From    string       `json:"from"`
	To      string       `json:"to"`
	Event   string       `json:"event"`
	Target  string       `json:"target,omitempty"`
	Command string       `json:"command,omitempty"`
	Guard   *evalExpr    `json:"guard,omitempty"`
	Effects []evalEffect `json:"effects,omitempty"`
}

type evalEffect struct {
	Field string   `json:"field"`
	Expr  evalExpr `json:"expr"`
}

// evalExample is one step from a state on an event, with an empty state
// and payload, as model.Simulate gives it: the followed machine's outcome
// and state after.
type evalExample struct {
	From    string `json:"from"`
	Event   string `json:"event"`
	Outcome string `json:"outcome"`
	To      string `json:"to"`
}

// machines lowers o's machines, and lists the names o writes with what
// each resolves to (Resolution.Object), so a runtime resolves an event's
// name as DomainForge does.
func (b *evalBuild) machines(eo *evalObject, c *model.Context, o *model.Object) {
	if len(o.Machines) == 0 {
		return
	}
	eo.Names = b.evalNames(o)
	shadow := ""
	for _, name := range []string{model.VarSelf, model.VarEvent} {
		if model.FieldNamed(o, name) != nil {
			shadow = "the object has a field named " + name + ", which shadows the variable"
		}
	}
	for _, m := range o.Machines {
		em := evalMachine{Name: m.Name, Field: m.Field, States: []evalState{}, Transitions: []evalTransition{}}
		for _, s := range m.States {
			em.States = append(em.States, evalState{Name: s.Name, Value: model.StateValue(o, m, s.Name), Initial: s.Initial, Terminal: s.Terminal})
		}
		for _, t := range m.Transitions {
			em.Transitions = append(em.Transitions, b.transition(eo, c, o, m, t, shadow))
		}
		em.Examples = b.examples(c, o, m)
		eo.Machines = append(eo.Machines, em)
	}
}

// evalNames are the names o writes (its aggregate, its fields' types,
// its transitions' events) with what each resolves to.
func (b *evalBuild) evalNames(o *model.Object) []evalName {
	r := b.g.r
	out := []evalName{}
	written := []string{o.Aggregate}
	for _, f := range o.Fields {
		if t, err := model.ParseType(f.Type); err == nil && t.Primitive == "" {
			written = append(written, t.Target())
		}
	}
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			written = append(written, t.Event)
		}
	}
	slices.Sort(written)
	for _, n := range slices.Compact(written) {
		if n == "" {
			continue
		}
		en := evalName{Name: n}
		if t := r.Object(o, n); t != nil {
			en.Target = r.ExprName(t)
		}
		out = append(out, en)
	}
	return out
}

// transition lowers t's guard and effects (shadow: why the object's
// fields refuse them all, or "").
func (b *evalBuild) transition(eo *evalObject, c *model.Context, o *model.Object, m *model.Machine, t *model.Transition, shadow string) evalTransition {
	r := b.g.r
	et := evalTransition{From: t.From, To: t.To, Event: t.Event, Command: t.Command}
	if t.Event != "" {
		if tg := r.Object(o, t.Event); tg != nil {
			et.Target = r.ExprName(tg)
		}
	}
	src := b.g.src.transition(c, o, m, t)
	what := "the transition " + eo.Name + "#" + m.Name + "/" + t.Key()
	vars := model.GuardVars(r, c, o, t)
	lower := func(part, text string, want *model.ExprType) evalExpr {
		ex := b.lower(vars, text, want, false, o)
		if shadow != "" && ex.Node != nil {
			ex.Node, ex.Unsupported = nil, shadow
		}
		if ex.Unsupported != "" {
			b.refused(src, part+" of "+what, ex.Unsupported)
		}
		return ex
	}
	if t.Guard != "" {
		ex := lower("the guard", t.Guard, nil)
		et.Guard = &ex
	}
	for _, name := range t.EffectFields() {
		f := model.FieldNamed(o, name)
		if f == nil {
			continue // validate's error: no bundle is written
		}
		want := model.FieldExpr(r, o, f)
		et.Effects = append(et.Effects, evalEffect{Field: name, Expr: lower("the effect on "+name, t.Effects[name], &want)})
	}
	return et
}

// examples steps m once from each state a transition leaves, on that
// transition's event, with an empty state and payload: what
// model.Simulate says, for the emitted tests to replay.
func (b *evalBuild) examples(c *model.Context, o *model.Object, m *model.Machine) []evalExample {
	if b.sc == nil {
		return nil
	}
	var out []evalExample
	seen := map[[2]string]bool{}
	for _, t := range m.Transitions {
		k := [2]string{t.From, t.Event}
		if seen[k] || t.Event == "" {
			continue
		}
		seen[k] = true
		res, err := model.Simulate(context.Background(), b.g.p, b.sc, c, o, m, model.SimInput{From: t.From, Events: []model.SimEvent{{Name: t.Event}}})
		if err != nil || len(res.Steps) != 1 || b.notAuthoritative(c, o, m, t.From, t.Event, res.Steps[0]) {
			continue
		}
		out = append(out, evalExample{From: t.From, Event: t.Event, Outcome: res.Steps[0].Outcome, To: res.Final})
	}
	return out
}

// notAuthoritative reports an example step (m from from on event) that
// DomainForge decided past a cost or time limit: a candidate of m's, or
// of another machine's that took part (the others' candidates are not in
// the step, and their notes never carry the error: each is stepped again,
// followed, from the same states).
func (b *evalBuild) notAuthoritative(c *model.Context, o *model.Object, m *model.Machine, from, event string, s model.SimStep) bool {
	if evalCostly(s.Candidates) {
		return true
	}
	for _, other := range s.Others {
		i := slices.IndexFunc(o.Machines, func(x *model.Machine) bool { return c.Name+"."+model.MachineRef(o, x) == other.Machine })
		if i < 0 {
			return true
		}
		res, err := model.Simulate(context.Background(), b.g.p, b.sc, c, o, o.Machines[i],
			model.SimInput{From: other.From, Starts: map[string]string{m.Name: from}, Events: []model.SimEvent{{Name: event}}})
		if err != nil || len(res.Steps) != 1 || evalCostly(res.Steps[0].Candidates) {
			return true
		}
	}
	return false
}

// evalCostly reports a candidate DomainForge evaluated past its cost or
// time limit.
func evalCostly(cs []model.SimCandidate) bool {
	return slices.ContainsFunc(cs, func(c model.SimCandidate) bool {
		return strings.Contains(c.Error, "too costly") || strings.Contains(c.Error, "took too long")
	})
}

// evalImported names every object of each loaded import, as an event's
// name can resolve to one (Import:Context.Name).
func (b *evalBuild) evalImported() []string {
	var out []string
	for _, i := range b.g.p.Imports {
		if !i.Loaded() {
			continue
		}
		for _, c := range i.Project.Contexts {
			for _, o := range c.Objects {
				out = append(out, i.Name+":"+c.Name+"."+o.Name)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
