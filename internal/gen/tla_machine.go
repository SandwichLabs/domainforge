package gen

// The TLA+ of a state machine: its status variables, Init, Next and its actions, reachability.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// eventOf is the event object a transition of o names, or nil.
func (g *generator) eventOf(o *model.Object, t *model.Transition) *model.Object {
	if t.Event == "" {
		return nil
	}
	return g.r.Object(o, t.Event)
}

// stateProblem says why a machine cannot be modelled with its status
// field's value as its state: two states share one value (Placed and
// placed, OnHold and On_Hold: machine simulate tells them apart, a value
// cannot), or the field is not text (its value is not a state name). ""
// when it can.
func (g *generator) stateProblem(c *model.Context, o *model.Object, mc *model.Machine) string {
	ref := c.Name + "." + model.MachineRef(o, mc)
	if f := model.FieldNamed(o, mc.Field); f != nil {
		ft, err := model.ParseType(f.Type)
		if err != nil || ft.List || ft.Ref || !slices.Contains([]string{"string", "text", "uuid", "uri", "email"}, ft.Primitive) {
			return fmt.Sprintf("%s is bound to %s.%s, which is not text, so its states are not values of it: the tla target writes no module of it (machine.field_type)", ref, o.Name, f.Name)
		}
	}
	for _, other := range o.Machines {
		if other != mc && other.Field != "" && other.Field == mc.Field {
			return fmt.Sprintf("%s and %s.%s are both bound to %s.%s, so one value would be two machines' states: the tla target writes no module of either (machine.shared_field)",
				ref, c.Name, model.MachineRef(o, other), o.Name, mc.Field)
		}
	}
	by := map[string][]string{}
	var order []string
	for _, s := range mc.States {
		v := model.StateValue(o, mc, s.Name)
		if by[v] == nil {
			order = append(order, v)
		}
		by[v] = append(by[v], s.Name)
	}
	for _, v := range order {
		if len(by[v]) > 1 {
			return fmt.Sprintf("%s's states %s share the status value %q, so the tla target cannot tell them apart and writes no module of it; give each its own value (machine.state_mismatch)",
				ref, strings.Join(by[v], " and "), v)
		}
	}
	return ""
}

// statusVars maps each machine's status field to its state variable.
func statusVars(o *model.Object, vars map[*model.Machine]string) map[string]string {
	out := map[string]string{}
	for _, mc := range o.Machines {
		if v, ok := vars[mc]; ok && mc.Field != "" && model.FieldNamed(o, mc.Field) != nil {
			if _, taken := out[mc.Field]; !taken {
				out[mc.Field] = v
			}
		}
	}
	return out
}

// tlaMachine writes a machine's module.
func (g *generator) tlaMachine(b tlaBounds, c *model.Context, o *model.Object, mc *model.Machine, name string) tlaMod {
	m := g.newTLAModule(b)
	msrc := g.src.machine(c, o, mc)
	vals := m.vals
	if why := g.stateProblem(c, o, mc); why != "" {
		return tlaMod{skip: why}
	}
	status := m.names.take("status")
	self := m.names.take("self")
	env := tlaEnv{self: o, selfVar: self, status: statusVars(o, map[*model.Machine]string{mc: status}), present: m.presentFunc(o, self)}
	stateVal := func(s string) string { return vals.lit(model.StateValue(o, mc, s)) }

	// The actions first: their guards decide which fields are read.
	type action struct {
		t    *model.Transition
		name string
		text string
		upd  string // with effects: the whole step, guard and record update under one \E
	}
	var acts []action
	readsSelf := false
	for _, t := range mc.Transitions {
		tsrc := g.src.transition(c, o, mc, t)
		an := m.names.take(t.From + "_" + t.Event + "_" + t.To)
		guard, upd := g.machineAction(m, b, tsrc, c, o, mc, t, env, func() string { return "(" + status + "' = " + stateVal(t.To) + ")" })
		acts = append(acts, action{t: t, name: an, text: guard, upd: upd})
	}
	readsSelf = readsSelf || len(m.used[o]) > 0
	havoc := g.havocFields(m, o, mc)
	vars := []string{status}
	if readsSelf {
		vars = append(vars, self)
	}
	frozen := vars[1:]

	var states, terminal, initial []string
	for _, s := range mc.States {
		v := stateVal(s.Name)
		states = append(states, v)
		if s.Terminal {
			terminal = append(terminal, v)
		}
		if s.Initial {
			initial = append(initial, v)
		}
	}
	set := func(vs []string) string { return "{" + strings.Join(slices.Compact(slices.Clone(vs)), ", ") + "}" }
	m.line(msrc, "")
	m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
	m.line(msrc, "States == "+set(states))
	m.line(msrc, "Terminal == "+set(terminal))
	m.line(msrc, "Initial == "+set(initial))
	m.line(msrc, "ASSUME Initial /= {}")
	if len(initial) == 0 {
		g.find(CodeTLAEmptyDomain, contract.SeverityWarning, msrc, fmt.Sprintf(
			"%s has no initial state: its tla module's ASSUME fails and TLC explores nothing", c.Name+"."+model.MachineRef(o, mc)))
	}
	m.line(msrc, "")
	m.line(msrc, "VARIABLES "+strings.Join(vars, ", "))
	m.line(msrc, "vars == "+tlaTuple(vars)+"")
	m.line(msrc, "")
	typeOK := "(" + status + " \\in States)"
	init := "(" + status + " \\in Initial)"
	if readsSelf {
		d := m.dom(o)
		td := d
		if len(m.typed[o]) > 0 {
			td = m.typeDom(o)
		}
		typeOK += " /\\ (" + self + " \\in " + td + ")"
		init = strings.Join(append([]string{init, "(" + self + " \\in " + d + ")"}, m.presenceInit(o, self, nil)...), " /\\ ")
	}
	m.line(msrc, "TypeOK == "+typeOK)
	m.line(msrc, "Init == "+init)
	if m.bounded {
		m.line(msrc, "\\* Effects may compute values outside the bounds: TLC explores only states within them.")
		m.line(msrc, "InBounds == "+self+" \\in "+m.dom(o))
	}
	var names []string
	for _, a := range acts {
		tsrc := g.src.transition(c, o, mc, a.t)
		m.line(tsrc, "")
		m.cite(tsrc, a.t.Sources)
		m.line(tsrc, "\\* @df "+tlaComment(tsrc.Label))
		m.line(tsrc, a.name+" ==")
		if a.upd != "" {
			m.line(tsrc, "  ("+status+" = "+stateVal(a.t.From)+") /\\")
			m.line(tsrc, "  "+a.upd)
			names = append(names, a.name)
			continue
		}
		m.line(tsrc, "  ("+status+" = "+stateVal(a.t.From)+") /\\")
		if a.text != "" {
			m.line(tsrc, "  "+a.text+" /\\")
		}
		last := "  (" + status + "' = " + stateVal(a.t.To) + ")"
		if u := unchanged(frozen); u != "" {
			last += " /\\ " + u
		}
		m.line(tsrc, last)
		names = append(names, a.name)
	}
	move := g.nextActions(m, msrc, o, havoc, names, self, status)
	m.line(msrc, "Spec == Init /\\ [][Next]_vars /\\ WF_vars("+move+")")
	m.line(msrc, "")
	// NoDeadEnd counts a transition back to the same state as a way on;
	// NoTrap does not, so a state whose only way on is a self loop (for
	// every value of the fields) violates it alone.
	m.holdWitness(msrc, "\\* A state that is not terminal can always fire a transition (NoDeadEnd), and one to another state (NoTrap: a self loop is no way out).")
	m.line(msrc, "NoDeadEnd == ("+status+" \\in Terminal) \\/ (ENABLED "+move+")")
	m.line(msrc, "NoTrap == ("+status+" \\in Terminal) \\/ ENABLED ("+move+" /\\ "+status+"' /= "+status+")")
	checks := []tlaLine{{msrc, "INVARIANT TypeOK"}, {msrc, "INVARIANT NoDeadEnd"}, {msrc, "INVARIANT NoTrap"}}
	if m.bounded {
		checks = append([]tlaLine{{msrc, "CONSTRAINT InBounds"}, {msrc, "INVARIANT InBounds"}}, checks...)
	}
	if b.liveness && len(terminal) > 0 {
		m.holdWitness(msrc, "\\* Every run ends in a terminal state: any cycle through two or more states violates it "+selfLoop(m.hasEffects)+".")
		m.line(msrc, "AlwaysTerminates == <>("+status+" \\in Terminal)")
		checks = append(checks, tlaLine{msrc, "PROPERTY AlwaysTerminates"})
	}
	var wit []tlaLine
	if b.witnesses {
		wit = g.reachable(m, c, o, mc, status, stateVal)
		if m.bounded && len(wit) > 0 {
			wit = append([]tlaLine{{msrc, "CONSTRAINT InBounds"}}, wit...)
		}
	}
	m.subject = mc.Sources
	mod := m.render(name, msrc)
	if why := m.rangeProblem(msrc); why != "" {
		return tlaMod{skip: why, skipCode: CodeTLAOutOfRange}
	}
	return tlaMod{mod: mod, checks: checks, wit: wit, notes: m.notes(), effects: m.hasEffects, havoc: m.havoc, trust: m.trust()}
}

// nextActions writes Next: the machine's transitions, and with havoc
// fields (another machine's effects set them) one action each that sets
// it to any value of its domain; it returns the action the checks are
// about (Move with havoc, else Next).
func (g *generator) nextActions(m *tlaModule, msrc *Source, o *model.Object, havoc []*model.Field, names []string, self, status string) string {
	move := "Next"
	if len(havoc) > 0 {
		// The fields the object's other machines' effects set may change
		// at any step: one action each, any value of its domain. Move is
		// this machine's own transitions, which the checks are about.
		move = m.names.take("Move")
		var hs []string
		for _, f := range havoc {
			h := m.names.take("Havoc_" + f.Name)
			n := m.names.take("v_" + f.Name)
			m.line(msrc, "")
			m.line(msrc, "\\* @df "+tlaComment(msrc.Label)+": another machine of "+tlaComment(o.Name)+" may set "+tlaComment(f.Name))
			m.line(msrc, h+" ==")
			m.line(msrc, "  (\\E "+n+" \\in "+m.fieldSet(o, f)+" : "+self+"' = ["+self+" EXCEPT !."+m.recField(o, f.Name)+" = "+n+"]) /\\ UNCHANGED "+status)
			hs = append(hs, h)
		}
		m.line(msrc, "")
		m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
		m.disjunction(move, msrc, names)
		m.disjunction("Next", msrc, append([]string{move}, hs...))
	} else {
		m.line(msrc, "")
		m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
		m.disjunction("Next", msrc, names)
	}
	return move
}

// havocFields are the fields of the record that another machine of o
// sets in an effect, in field order: in a machine module they may change
// at any step.
func (g *generator) havocFields(m *tlaModule, o *model.Object, mc *model.Machine) []*model.Field {
	set := map[string]bool{}
	for _, other := range o.Machines {
		if other == mc {
			continue
		}
		for _, t := range other.Transitions {
			for _, name := range t.EffectFields() {
				if code, _ := model.EffectTarget(o, name); code == "" {
					set[name] = true
				}
			}
		}
	}
	var out []*model.Field
	for _, f := range o.Fields {
		if set[f.Name] && slices.Contains(m.used[o], f.Name) {
			out = append(out, f)
		}
	}
	if len(out) > 0 {
		m.inexact++
		m.havoc = true
	}
	return out
}

// selfLoop says what a self loop is to AlwaysTerminates: a stutter, unless
// effects change the record.
func selfLoop(effects bool) string {
	if effects {
		return "(a self loop is a stutter only when its effects change nothing)"
	}
	return "(a self loop is a stutter)"
}

// machineAction translates a transition's guard and effects: the guard
// alone (under its \E), or with effects the whole move, guard, the state's
// change (to) and the record update under one \E.
func (g *generator) machineAction(m *tlaModule, b tlaBounds, tsrc *Source, c *model.Context, o *model.Object, mc *model.Machine, t *model.Transition, env tlaEnv, to func() string) (string, string) {
	effects := hasEffects(o, t)
	if strings.TrimSpace(t.Guard) == "" && !effects {
		return "", ""
	}
	ev := g.eventOf(o, t)
	genv := env
	if ev != nil {
		genv.event, genv.eventText = ev, m.names.take("ev")
	}
	res := tlaResult{text: "TRUE"}
	if strings.TrimSpace(t.Guard) != "" {
		res = m.translate(model.GuardVars(g.r, c, o, t), t.Guard, genv)
		g.report(tsrc, "the guard of transition "+c.Name+"."+model.MachineRef(o, mc)+"/"+t.Key(), res, b.scale)
	}
	var eff tlaUpdate
	if effects {
		eff = m.effectsOf(c, o, mc, t, genv, env.selfVar)
	}
	var binds []string
	if res.event || eff.event {
		binds = append(binds, genv.eventText+" \\in "+m.dom(ev))
	}
	binds = append(binds, unknownBinds(res.unknowns)...)
	if eff.text == "" {
		return quant(binds, paren(res.text)), ""
	}
	return "", quant(append(binds, eff.binds...), conj(res.text, to(), eff.text))
}

// reachable writes a machine's Reachable_<State> witnesses, one per
// state value.
func (g *generator) reachable(m *tlaModule, c *model.Context, o *model.Object, mc *model.Machine, status string, stateVal func(string) string) []tlaLine {
	var wit []tlaLine
	for _, s := range mc.States {
		ssrc := g.src.state(c, o, mc, s)
		v := stateVal(s.Name)
		wn := m.names.take("Reachable_" + s.Name)
		m.witness(ssrc, "\\* @df "+tlaComment(ssrc.Label)+": violated when reachable")
		m.line(ssrc, wn+" == ~("+status+" = "+v+")")
		wit = append(wit, tlaLine{ssrc, "INVARIANT " + wn})
	}
	return wit
}

// disjunction writes name == a \/ b \/ …, one per line (FALSE for none).
func (m *tlaModule) disjunction(name string, src *Source, items []string) {
	if len(items) == 0 {
		m.line(src, name+" == FALSE")
		return
	}
	m.line(src, name+" ==")
	for i, it := range items {
		sep := " \\/"
		if i == len(items)-1 {
			sep = ""
		}
		m.line(src, "  "+it+sep)
	}
}
