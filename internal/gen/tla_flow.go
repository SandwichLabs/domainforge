package gen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A flow's module (docs/project-format.md, What a flow means): the
// machines it drives are inlined, one state variable each, with one record
// variable per object for the fields their guards read, and pc over the
// steps, then done, failed or stuck.

// flowMachine is a machine a flow drives.
type flowMachine struct {
	o                  *model.Object
	c                  *model.Context
	mc                 *model.Machine
	v                  string // its state variable
	vals               *tlaValues
	states, term, init string // the names of its sets
}

// taker is a machine that has a transition on an event delivered to its
// object, with the operators Take (it can) and Fire (it does).
type taker struct {
	fm         *flowMachine
	take, fire string
}

// delivery is an event delivered to an object's machines.
type delivery struct {
	binds   []string // \E bindings of this use: the payload (when a guard reads it) and the unknowns
	args    string   // this use's arguments to Take and Fire (its bound names)
	params  string   // the operators' parameters, as defined
	formals []string // the parameters, one by one, with sets: their sets
	sets    []string
	takers  []taker
	defs    []tlaLine
	blocked bool // no machine of the object has a transition on the event
}

// flowGen writes one flow's module.
type flowGen struct {
	g        *generator
	m        *tlaModule
	b        tlaBounds
	c        *model.Context
	f        *model.Flow
	pc       string
	end      map[string]string
	label    map[*model.Step]string
	objs     []*model.Object
	recVar   map[*model.Object]string
	machines map[*model.Object][]*flowMachine
	states   []string // every state variable
	recs     []string // the record variables, known once the steps are built
	// delivered memoises deliver: Take and Fire are defined once per
	// object and event in a module, whatever steps and failures deliver it.
	delivered map[[2]*model.Object]*delivery
	// delivers are the witnesses StepDelivers_<Step>: the step's pc after
	// it took its event.
	delivers []stepWitness
	skip     string // why the module is not written
}

// stepWitness is a step whose event some machine can take: reaching next
// shows it did.
type stepWitness struct {
	s    *model.Step
	next string
}

// flowStep is a step's operators and lines, written once the record
// variables are known (UNCHANGED needs them).
type flowStep struct {
	s     *model.Step
	name  string
	defs  []tlaLine
	lines []func() tlaLine
}

// tlaFlow writes a flow's module.
func (g *generator) tlaFlow(b tlaBounds, c *model.Context, f *model.Flow, name string) tlaMod {
	fg := &flowGen{g: g, m: g.newTLAModule(b), b: b, c: c, f: f, end: map[string]string{}, label: map[*model.Step]string{},
		recVar: map[*model.Object]string{}, machines: map[*model.Object][]*flowMachine{}, delivered: map[[2]*model.Object]*delivery{}}
	fg.pc = fg.m.names.take("pc")
	labels := newTLAValues()
	for _, k := range []string{"done", "failed", "stuck"} {
		fg.end[k] = labels.lit(k)
	}
	for _, s := range f.Steps {
		fg.label[s] = labels.fresh(s.Command)
	}
	fg.collect()
	if fg.skip != "" {
		return tlaMod{skip: fg.skip}
	}
	var steps []flowStep
	for i, s := range f.Steps {
		steps = append(steps, fg.step(i, s))
	}
	for _, o := range fg.objs {
		if len(fg.m.used[o]) > 0 {
			fg.recs = append(fg.recs, fg.recVar[o])
		}
	}
	fg.header()
	var names []string
	for _, st := range steps {
		fg.write(st)
		names = append(names, st.name)
	}
	cw := fg.checks(names)
	mod := fg.m.render(name, g.src.flow(c, f))
	if why := fg.m.rangeProblem(g.src.flow(c, f)); why != "" {
		return tlaMod{skip: why, skipCode: CodeTLAOutOfRange}
	}
	return tlaMod{mod: mod, checks: cw[0], wit: cw[1], notes: fg.m.notes()}
}

// collect finds the objects the steps drive, in order, with their
// machines.
func (fg *flowGen) collect() {
	m := fg.m
	for _, s := range fg.f.Steps {
		o := fg.g.r.FlowObject(fg.f, s.Aggregate)
		if s.Aggregate == "" || o == nil || len(o.Machines) == 0 || fg.recVar[o] != "" {
			continue
		}
		oc := fg.g.r.ContextOf(o)
		if oc == nil {
			continue
		}
		fg.objs = append(fg.objs, o)
		fg.recVar[o] = m.names.take(o.Name)
		for _, mc := range o.Machines {
			if why := fg.g.stateProblem(oc, o, mc); why != "" && fg.skip == "" {
				fg.skip = "flow " + fg.c.Name + "." + fg.f.Name + " drives " + why
			}
			fm := &flowMachine{o: o, c: oc, mc: mc, v: m.names.take(o.Name + "_" + mc.Name), vals: m.vals}
			fm.states = m.names.take("States_" + o.Name + "_" + mc.Name)
			fm.term = m.names.take("Terminal_" + o.Name + "_" + mc.Name)
			fm.init = m.names.take("Initial_" + o.Name + "_" + mc.Name)
			fg.machines[o] = append(fg.machines[o], fm)
			fg.states = append(fg.states, fm.v)
		}
	}
}

func (fg *flowGen) val(fm *flowMachine, s string) string {
	return fm.vals.lit(model.StateValue(fm.o, fm.mc, s))
}

func (fg *flowGen) envOf(o *model.Object) tlaEnv {
	vars := map[*model.Machine]string{}
	for _, fm := range fg.machines[o] {
		vars[fm.mc] = fm.v
	}
	return tlaEnv{self: o, selfVar: fg.recVar[o], status: statusVars(o, vars)}
}

// others are the variables a step leaves alone: all but pc and changed.
func (fg *flowGen) others(changed ...string) []string {
	var out []string
	for _, v := range append(slices.Clone(fg.states), fg.recs...) {
		if !slices.Contains(changed, v) {
			out = append(out, v)
		}
	}
	return out
}

// alt is one transition that takes a delivered event, with its guard
// and, for a guard that may err (one with unknowns: an optional field, an
// untranslated part), the boolean that says it does: an erring guard
// stops the event, so neither it nor any transition after it fires.
type alt struct {
	t     *model.Transition
	guard string
	err   string
}

// deliver delivers ev to o's machines: for each that has a transition on
// it, Take and Fire over the payload and the guards' unknowns.
func (fg *flowGen) deliver(src *Source, o, ev *model.Object) delivery {
	key := [2]*model.Object{o, ev}
	d, ok := fg.delivered[key]
	if !ok {
		once := fg.deliverOnce(src, o, ev, o.Name+"_"+ev.Name)
		d = &once
		fg.delivered[key] = d
	}
	out := *d
	if ok {
		out.defs = nil // defined where first delivered
	}
	// Each use binds fresh names: a step and its own failure path may
	// deliver the same event, one \E inside the other.
	out.binds = nil
	var args []string
	for i, f := range d.formals {
		b := fg.m.names.take(f)
		out.binds = append(out.binds, b+" \\in "+d.sets[i])
		args = append(args, b)
	}
	if len(args) > 0 {
		out.args = "(" + strings.Join(args, ", ") + ")"
	}
	return out
}

func (fg *flowGen) deliverOnce(src *Source, o, ev *model.Object, prefix string) delivery {
	m, g := fg.m, fg.g
	var d delivery
	env := fg.envOf(o)
	if ev != nil {
		env.event, env.eventText = ev, m.names.take("ev")
	}
	byMachine := map[*flowMachine][]alt{}
	var unknowns []string
	readsEvent := false
	for _, fm := range fg.machines[o] {
		for _, t := range fm.mc.Transitions {
			if ev == nil || g.eventOf(o, t) != ev {
				continue
			}
			guard, errs := "", ""
			if strings.TrimSpace(t.Guard) != "" {
				res := m.translate(model.GuardVars(g.r, fm.c, o, t), t.Guard, env)
				g.report(g.src.transition(fm.c, o, fm.mc, t), "the guard of transition "+fm.c.Name+"."+model.MachineRef(o, fm.mc)+"/"+t.Key(), res, fg.b.scale)
				unknowns = append(unknowns, res.unknowns...)
				readsEvent = readsEvent || res.event
				guard = paren(res.text)
				if len(res.unknowns) > 0 {
					errs = m.unknown()
					unknowns = append(unknowns, errs)
				}
			}
			byMachine[fm] = append(byMachine[fm], alt{t, guard, errs})
		}
	}
	if len(unknowns) > tlaMaxUnknowns {
		unknowns, readsEvent = fg.collapse(src, o, ev, byMachine), false
	}
	var params []string
	if readsEvent {
		params = append(params, env.eventText)
		d.formals, d.sets = append(d.formals, env.eventText), append(d.sets, m.dom(ev))
	}
	for _, u := range unknowns {
		d.formals, d.sets = append(d.formals, u), append(d.sets, "BOOLEAN")
	}
	params = append(params, unknowns...)
	if len(params) > 0 {
		d.params = "(" + strings.Join(params, ", ") + ")"
	}
	for _, fm := range fg.machines[o] {
		if alts := byMachine[fm]; len(alts) > 0 {
			d.takers = append(d.takers, fg.operators(&d, src, prefix, fm, alts))
		}
	}
	d.blocked = ev != nil && len(fg.machines[o]) > 0 && len(d.takers) == 0
	return d
}

// collapse makes a delivery past the cap on unknowns (every guard bound
// in one step's \E: each doubles the states explored) one unknown, with
// one error boolean, and returns them.
func (fg *flowGen) collapse(src *Source, o, ev *model.Object, byMachine map[*flowMachine][]alt) []string {
	u, e := fg.m.unknown(), fg.m.unknown()
	for fm, alts := range byMachine {
		for i := range alts {
			alts[i].guard = u
			if alts[i].err != "" {
				alts[i].err = e
			}
		}
		byMachine[fm] = alts
	}
	fg.g.find(CodeTLAUntranslated, contract.SeverityWarning, src, fmt.Sprintf(
		"delivering %s to %s takes more than %d unknown booleans: the tla target checks the whole delivery as one", ev.Name, o.Name, tlaMaxUnknowns))
	return []string{u, e}
}

// operators writes one machine's Take and Fire for a delivery.
func (fg *flowGen) operators(d *delivery, src *Source, prefix string, fm *flowMachine, alts []alt) taker {
	m, g := fg.m, fg.g
	tk := taker{fm: fm, take: m.names.take("Take_" + prefix + "_" + fm.mc.Name), fire: m.names.take("Fire_" + prefix + "_" + fm.mc.Name)}
	for _, op := range []string{tk.take, tk.fire} {
		d.defs = append(d.defs, tlaLine{src, op + d.params + " =="})
		for i, a := range alts {
			sep := " \\/"
			if i == len(alts)-1 {
				sep = ""
			}
			parts := []string{"(" + fm.v + " = " + fg.val(fm, a.t.From) + ")", a.guard}
			if a.err != "" {
				parts = append(parts, "(~"+a.err+")")
			}
			// An earlier candidate's erring guard stops the event.
			for _, b := range alts[:i] {
				if b.err != "" {
					parts = append(parts, "(~(("+fm.v+" = "+fg.val(fm, b.t.From)+") /\\ "+b.err+"))")
				}
			}
			if op == tk.fire {
				parts = append(parts, "("+fm.v+"' = "+fg.val(fm, a.t.To)+")")
			}
			d.defs = append(d.defs, tlaLine{g.src.transition(fm.c, fm.o, fm.mc, a.t), "  " + conj(parts...) + sep})
		}
	}
	return tk
}

// step builds step i.
func (fg *flowGen) step(i int, s *model.Step) flowStep {
	g, f, pc := fg.g, fg.f, fg.pc
	ssrc := g.src.step(fg.c, f, s)
	next := fg.end["done"]
	if i+1 < len(f.Steps) {
		next = fg.label[f.Steps[i+1]]
	}
	st := flowStep{s: s, name: fg.m.names.take("Step_" + s.Command)}
	at := "(" + pc + " = " + fg.label[s] + ")"
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, st.name + " =="} })
	o := g.r.FlowObject(f, s.Aggregate)
	var ev *model.Object
	if s.Event != "" {
		ev = g.r.FlowObject(f, s.Event)
	}
	if o == nil || s.Aggregate == "" || len(fg.machines[o]) == 0 || ev == nil {
		// The step just completes.
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "  " + strings.Join(drop(at, "("+pc+"' = "+next+")", unchanged(fg.others())), " /\\ ")}
		})
		return st
	}
	d := fg.deliver(ssrc, o, ev)
	st.defs = d.defs
	if !d.blocked {
		fg.delivers = append(fg.delivers, stepWitness{s, next})
	}
	var changed, takes, fires []string
	for _, tk := range d.takers {
		changed = append(changed, tk.fm.v)
		takes = append(takes, tk.take+d.args)
		fires = append(fires, tk.fire+d.args)
	}
	fails := fg.failures(&st, ssrc, o, s)
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "  " + at + " /\\"} }, func() tlaLine {
		if len(d.binds) == 0 {
			return tlaLine{ssrc, "  ("}
		}
		return tlaLine{ssrc, "  (\\E " + strings.Join(d.binds, ", ") + " :"}
	})
	blocked := "TRUE"
	if !d.blocked {
		blocked = "(~(" + strings.Join(takes, " /\\ ") + "))"
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "    " + conj(append(fires, "("+pc+"' = "+next+")", unchanged(fg.others(changed...)))...) + " \\/"}
		})
	}
	if len(fails) == 0 {
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "    " + conj(blocked, "("+pc+"' = "+fg.end["stuck"]+")", unchanged(fg.others())) + ")"}
		})
		return st
	}
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "    (" + blocked + " /\\ ("} })
	for k, fn := range fails {
		sep := " \\/"
		if k == len(fails)-1 {
			sep = ")))"
		}
		st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "      " + fn() + sep} })
	}
	return st
}

// failures are a blocked step's ways out: each delivers its event, if
// any, as compensation, to the machines that can take it, and ends the
// flow failed.
func (fg *flowGen) failures(st *flowStep, ssrc *Source, o *model.Object, s *model.Step) []func() string {
	pc, failed := fg.pc, fg.end["failed"]
	var fails []func() string
	for _, fl := range s.Failures {
		var fev *model.Object
		if fl.Event != "" {
			fev = fg.g.r.FlowObject(fg.f, fl.Event)
		}
		if fev == nil {
			fails = append(fails, func() string { return conj("("+pc+"' = "+failed+")", unchanged(fg.others())) })
			continue
		}
		fd := fg.deliver(ssrc, o, fev)
		st.defs = append(st.defs, fd.defs...)
		fails = append(fails, func() string {
			var comp, ch []string
			for _, tk := range fd.takers {
				ch = append(ch, tk.fm.v)
				comp = append(comp, "(IF "+tk.take+fd.args+" THEN "+tk.fire+fd.args+" ELSE UNCHANGED "+tk.fm.v+")")
			}
			return quant(fd.binds, conj(append(comp, "("+pc+"' = "+failed+")", unchanged(fg.others(ch...)))...))
		})
	}
	return fails
}

// header writes the labels, each driven machine's sets, the variables,
// TypeOK and Init.
func (fg *flowGen) header() {
	m, pc := fg.m, fg.pc
	fsrc := fg.g.src.flow(fg.c, fg.f)
	m.line(fsrc, "")
	m.line(fsrc, "\\* @df "+tlaComment(fsrc.Label))
	var all []string
	for _, s := range fg.f.Steps {
		all = append(all, fg.label[s])
	}
	all = append(all, fg.end["done"], fg.end["failed"], fg.end["stuck"])
	m.line(fsrc, "Labels == {"+strings.Join(all, ", ")+"}")
	for _, o := range fg.objs {
		for _, fm := range fg.machines[o] {
			msrc := fg.g.src.machine(fm.c, o, fm.mc)
			var states, terminal, initial []string
			for _, s := range fm.mc.States {
				v := fg.val(fm, s.Name)
				states = append(states, v)
				if s.Terminal {
					terminal = append(terminal, v)
				}
				if s.Initial {
					initial = append(initial, v)
				}
			}
			m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
			m.line(msrc, fm.states+" == "+tlaSet(states))
			m.line(msrc, fm.term+" == "+tlaSet(terminal))
			m.line(msrc, fm.init+" == "+tlaSet(initial))
			m.line(msrc, "ASSUME "+fm.init+" /= {}")
		}
	}
	vars := append(append([]string{pc}, fg.states...), fg.recs...)
	m.line(fsrc, "")
	m.line(fsrc, "VARIABLES "+strings.Join(vars, ", "))
	m.line(fsrc, "vars == "+tlaTuple(vars))
	m.line(fsrc, "")
	first := fg.end["done"]
	if len(fg.f.Steps) > 0 {
		first = fg.label[fg.f.Steps[0]]
	}
	typeOK := []string{"(" + pc + " \\in Labels)"}
	init := []string{"(" + pc + " = " + first + ")"}
	for _, o := range fg.objs {
		for _, fm := range fg.machines[o] {
			typeOK = append(typeOK, "("+fm.v+" \\in "+fm.states+")")
			init = append(init, "("+fm.v+" \\in "+fm.init+")")
		}
		if slices.Contains(fg.recs, fg.recVar[o]) {
			d := m.dom(o)
			typeOK = append(typeOK, "("+fg.recVar[o]+" \\in "+d+")")
			init = append(init, "("+fg.recVar[o]+" \\in "+d+")")
		}
	}
	m.line(fsrc, "TypeOK == "+strings.Join(typeOK, " /\\ "))
	m.line(fsrc, "Init == "+strings.Join(init, " /\\ "))
}

// write writes a step: its operators, then its action.
func (fg *flowGen) write(st flowStep) {
	m := fg.m
	ssrc := fg.g.src.step(fg.c, fg.f, st.s)
	m.line(ssrc, "")
	if len(st.defs) > 0 {
		m.line(ssrc, "\\* @df "+tlaComment(ssrc.Label)+": whether the machines take its event, and their moves")
		for _, l := range st.defs {
			m.line(l.src, l.text)
		}
	}
	m.line(ssrc, "\\* @df "+tlaComment(ssrc.Label))
	for _, fn := range st.lines {
		l := fn()
		m.line(l.src, l.text)
	}
}

// checks writes Next, Spec and the properties, and returns the .cfg's
// checks and the witnesses.
func (fg *flowGen) checks(names []string) [][]tlaLine {
	m, pc := fg.m, fg.pc
	fsrc := fg.g.src.flow(fg.c, fg.f)
	m.line(fsrc, "")
	m.line(fsrc, "\\* @df "+tlaComment(fsrc.Label))
	m.disjunction("Next", fsrc, names)
	m.line(fsrc, "Spec == Init /\\ [][Next]_vars /\\ WF_vars(Next)")
	m.line(fsrc, "")
	m.line(fsrc, "NeverStuck == "+pc+" /= "+fg.end["stuck"])
	checks := []tlaLine{{fsrc, "INVARIANT TypeOK"}, {fsrc, "INVARIANT NeverStuck"}}
	var terminal []string
	for _, o := range fg.objs {
		for _, fm := range fg.machines[o] {
			if slices.ContainsFunc(fm.mc.States, func(s *model.State) bool { return s.Terminal }) {
				terminal = append(terminal, "("+fm.v+" \\in "+fm.term+")")
			}
		}
	}
	if len(terminal) > 0 {
		// Not in the .cfg: a use case often ends with its aggregate mid-way
		// through its lifecycle (an order placed and paid, not delivered).
		m.line(fsrc, "\\* Not checked by default: add INVARIANT DoneMeansTerminal to the .cfg when the flow should finish its objects.")
		m.line(fsrc, "DoneMeansTerminal == ("+pc+" = "+fg.end["done"]+") => ("+strings.Join(terminal, " /\\ ")+")")
	}
	var wit []tlaLine
	if fg.b.witnesses {
		for _, sw := range fg.delivers {
			ssrc := fg.g.src.step(fg.c, fg.f, sw.s)
			wn := m.names.take("StepDelivers_" + sw.s.Command)
			m.witness(ssrc, "\\* @df "+tlaComment(ssrc.Label)+": violated when a machine takes the step's event")
			m.line(ssrc, wn+" == ~("+pc+" = "+sw.next+")")
			wit = append(wit, tlaLine{ssrc, "INVARIANT " + wn})
		}
		m.witness(fsrc, "\\* @df "+tlaComment(fsrc.Label)+": violated when the flow can end done")
		m.line(fsrc, "Reachable_done == ~("+pc+" = "+fg.end["done"]+")")
		wit = append(wit, tlaLine{fsrc, "INVARIANT Reachable_done"})
		if slices.ContainsFunc(fg.f.Steps, func(s *model.Step) bool { return len(s.Failures) > 0 }) {
			m.witness(fsrc, "\\* @df "+tlaComment(fsrc.Label)+": violated when the flow can end failed")
			m.line(fsrc, "Reachable_failed == ~("+pc+" = "+fg.end["failed"]+")")
			wit = append(wit, tlaLine{fsrc, "INVARIANT Reachable_failed"})
		}
	}
	return [][]tlaLine{checks, wit}
}

// tlaSet is {a, b} with repeats left out.
func tlaSet(vs []string) string {
	var out []string
	for _, v := range vs {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return "{" + strings.Join(out, ", ") + "}"
}
