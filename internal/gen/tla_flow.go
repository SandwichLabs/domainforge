package gen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A flow's module (docs/project-format.md, What a flow means): the
// machines of each instance it drives are inlined, one state variable
// each, with one record variable per instance for the fields their guards
// read, and pc over the steps, then done, failed, stuck or interrupted.

// flowInst is an instance a flow drives: a declared one (in) or the
// implicit instance of an object its steps name (in nil).
type flowInst struct {
	in       *model.Instance
	o        *model.Object
	c        *model.Context // the object's context
	base     string         // what its variables are named after: the object, or the instance
	rec      string         // its record variable
	machines []*flowMachine
}

// flowMachine is a machine of an instance a flow drives.
type flowMachine struct {
	o                  *model.Object
	c                  *model.Context
	mc                 *model.Machine
	v                  string // its state variable
	vals               *tlaValues
	states, term, init string // the names of its sets
	start              string // the state its instance's start names for it; "" its initial states
}

// taker is a machine that has a transition on an event delivered to its
// object, with the operators Take (it can) and Fire (it does).
type taker struct {
	fm         *flowMachine
	take, fire string
	writes     string // the instance's record, when its Fire sets it (the one machine with effects on the event)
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
	event   bool // the first formal is the event's payload
	// anyRec is set when several machines of the instance have effects on
	// the event: wherever it fires, the fields they set take any value
	// (one record update per action), as this conjunct says.
	anyRec string
	rec    string // the instance's record, when anyRec is set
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
	insts    []*flowInst
	implicit map[*model.Object]*flowInst
	declared map[*model.Instance]*flowInst
	states   []string // every state variable
	recs     []string // the record variables, known once the steps are built
	// delivered memoises deliver: Take and Fire are defined once per
	// instance and event in a module, whatever steps, failures and
	// interruptions deliver it.
	delivered map[deliveryKey]*delivery
	// delivers are the witnesses StepDelivers_<Step>: the step's pc after
	// it took its event.
	delivers []stepWitness
	skip     string // why the module is not written
}

type deliveryKey struct {
	inst *flowInst
	ev   *model.Object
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
	src   *Source
	label string // the trace comment's text
	name  string
	defs  []tlaLine
	lines []func() tlaLine
}

// tlaFlow writes a flow's module.
func (g *generator) tlaFlow(b tlaBounds, c *model.Context, f *model.Flow, name string) tlaMod {
	fg := &flowGen{g: g, m: g.newTLAModule(b), b: b, c: c, f: f, end: map[string]string{}, label: map[*model.Step]string{},
		implicit: map[*model.Object]*flowInst{}, declared: map[*model.Instance]*flowInst{}, delivered: map[deliveryKey]*delivery{}}
	fg.pc = fg.m.names.take("pc")
	labels := newTLAValues()
	for _, k := range fg.ends() {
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
	if fg.interruptible() {
		for _, it := range f.Interruptions {
			steps = append(steps, fg.interruption(it))
		}
	}
	for _, fi := range fg.insts {
		if len(fg.m.used[fi.o]) > 0 {
			fg.recs = append(fg.recs, fi.rec)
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
	return tlaMod{mod: mod, checks: cw[0], wit: cw[1], notes: fg.m.notes(), effects: fg.m.hasEffects, trust: fg.m.trust()}
}

// ends are the flow's end labels: done, failed and stuck, and
// interrupted when it has interruptions and steps (a flow with no steps is
// done at once: nothing can interrupt it).
func (fg *flowGen) ends() []string {
	if fg.interruptible() {
		return []string{"done", "failed", "stuck", "interrupted"}
	}
	return []string{"done", "failed", "stuck"}
}

// collect finds the instances the flow drives, with their machines: the
// declared ones (whose aggregate has a machine) in order, then the
// implicit instance of each object the steps name as aggregate, in order.
func (fg *flowGen) collect() {
	for _, in := range fg.f.Instances {
		if in.Aggregate == "" || fg.declared[in] != nil {
			continue
		}
		if o := fg.g.r.FlowObject(fg.f, in.Aggregate); o != nil {
			if fi := fg.newInst(in, o, in.Name); fi != nil {
				fg.declared[in] = fi
			}
		}
	}
	for _, s := range fg.f.Steps {
		if s.Instance != "" {
			continue
		}
		o := fg.g.r.FlowObject(fg.f, s.Aggregate)
		if s.Aggregate == "" || o == nil || fg.implicit[o] != nil {
			continue
		}
		if fi := fg.newInst(nil, o, o.Name); fi != nil {
			fg.implicit[o] = fi
		}
	}
}

// newInst names an instance's variables and sets, or returns nil when its
// object has no machine (it is never driven).
func (fg *flowGen) newInst(in *model.Instance, o *model.Object, base string) *flowInst {
	m := fg.m
	oc := fg.g.r.ContextOf(o)
	if len(o.Machines) == 0 || oc == nil {
		return nil
	}
	fi := &flowInst{in: in, o: o, c: oc, base: base, rec: m.names.take(base)}
	for _, mc := range o.Machines {
		if why := fg.g.stateProblem(oc, o, mc); why != "" && fg.skip == "" {
			fg.skip = "flow " + fg.c.Name + "." + fg.f.Name + " drives " + why
		}
		fm := &flowMachine{o: o, c: oc, mc: mc, v: m.names.take(base + "_" + mc.Name), vals: m.vals, start: model.InstanceStart(o, mc, in)}
		if fm.start != "" && model.StateNamed(mc, fm.start) == nil {
			fm.start = "" // flow.unknown_state blocks generation; never reached
		}
		fm.states = m.names.take("States_" + base + "_" + mc.Name)
		fm.term = m.names.take("Terminal_" + base + "_" + mc.Name)
		fm.init = m.names.take("Initial_" + base + "_" + mc.Name)
		fi.machines = append(fi.machines, fm)
		fg.states = append(fg.states, fm.v)
	}
	fg.insts = append(fg.insts, fi)
	return fi
}

// instOf is the instance step s drives, or nil when it drives none with a
// machine (it just completes).
func (fg *flowGen) instOf(s *model.Step) *flowInst {
	in, o := model.StepInstance(fg.g.r, fg.f, s)
	if o == nil {
		return nil
	}
	if in != nil {
		return fg.declared[in]
	}
	return fg.implicit[o]
}

func (fg *flowGen) val(fm *flowMachine, s string) string {
	return fm.vals.lit(model.StateValue(fm.o, fm.mc, s))
}

func (fg *flowGen) envOf(fi *flowInst) tlaEnv {
	vars := map[*model.Machine]string{}
	for _, fm := range fi.machines {
		vars[fm.mc] = fm.v
	}
	return tlaEnv{self: fi.o, selfVar: fi.rec, status: statusVars(fi.o, vars)}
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
	upd   string   // the record update its effects make (rec' = …), or rec' = rec for a writer without effects; "" when its machine writes no record
	binds []string // the values of its effects not translated exactly
	// effEvent: its effects read the event (its payload stays a formal
	// when the guards are collapsed).
	effEvent bool
}

// deliver delivers ev to an instance's machines: for each that has a
// transition on it, Take and Fire over the payload and the guards'
// unknowns.
func (fg *flowGen) deliver(src *Source, fi *flowInst, ev *model.Object) delivery {
	return fg.deliverEv(src, fi, ev, "")
}

// deliverEv is deliver with the event's payload bound by the caller as
// evArg (one event delivered to several instances has one payload); ""
// binds it fresh like the unknowns.
func (fg *flowGen) deliverEv(src *Source, fi *flowInst, ev *model.Object, evArg string) delivery {
	key := deliveryKey{fi, ev}
	d, ok := fg.delivered[key]
	if !ok {
		once := fg.deliverOnce(src, fi, ev, fi.base+"_"+ev.Name)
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
		if i == 0 && d.event && evArg != "" {
			args = append(args, evArg)
			continue
		}
		b := fg.m.names.take(f)
		out.binds = append(out.binds, b+" \\in "+d.sets[i])
		args = append(args, b)
	}
	if len(args) > 0 {
		out.args = "(" + strings.Join(args, ", ") + ")"
	}
	return out
}

func (fg *flowGen) deliverOnce(src *Source, fi *flowInst, ev *model.Object, prefix string) delivery {
	m, g := fg.m, fg.g
	o := fi.o
	var d delivery
	env := fg.envOf(fi)
	if ev != nil {
		env.event, env.eventText = ev, m.names.take("ev")
	}
	byMachine := map[*flowMachine][]alt{}
	var unknowns []string
	readsEvent := false
	// The machines with effects on the event: one writes the record in
	// its Fire; several make the fields they set take any value.
	writers := fg.writers(fi, ev)
	for _, fm := range fi.machines {
		for _, t := range fm.mc.Transitions {
			if ev == nil || g.eventOf(o, t) != ev {
				continue
			}
			a, us, reads := fg.alternative(fi, fm, t, env, len(writers) == 1 && writers[0] == fm)
			unknowns = append(unknowns, us...)
			readsEvent = readsEvent || reads
			byMachine[fm] = append(byMachine[fm], a)
		}
	}
	if len(writers) > 1 {
		d.anyRec, d.rec = fg.anyRecord(fi, ev, writers), fi.rec
	}
	if len(unknowns) > tlaMaxUnknowns {
		unknowns = fg.collapse(src, fi, ev, byMachine)
		// The guards are unknowns now; an effect may still read the event.
		readsEvent = false
		for _, alts := range byMachine {
			for _, a := range alts {
				readsEvent = readsEvent || a.effEvent
			}
		}
	}
	var params []string
	if readsEvent {
		d.event = true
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
	for _, fm := range fi.machines {
		if alts := byMachine[fm]; len(alts) > 0 {
			tk := fg.operators(&d, src, prefix, fm, alts)
			if len(writers) == 1 && writers[0] == fm {
				tk.writes = fi.rec
			}
			d.takers = append(d.takers, tk)
		}
	}
	d.blocked = ev != nil && len(fi.machines) > 0 && len(d.takers) == 0
	return d
}

// writers are the machines of fi with effects on ev.
func (fg *flowGen) writers(fi *flowInst, ev *model.Object) []*flowMachine {
	var out []*flowMachine
	for _, fm := range fi.machines {
		for _, t := range fm.mc.Transitions {
			if ev != nil && fg.g.eventOf(fi.o, t) == ev && hasEffects(fi.o, t) && !slices.Contains(out, fm) {
				out = append(out, fm)
			}
		}
	}
	return out
}

// alternative translates transition t of fm as a delivery's alternative:
// its guard, the record update when fm is the one writer, and an error
// boolean when the guard or an effect may err. It returns the unknowns it
// takes and whether it reads the event.
func (fg *flowGen) alternative(fi *flowInst, fm *flowMachine, t *model.Transition, env tlaEnv, writer bool) (alt, []string, bool) {
	m, g, o := fg.m, fg.g, fi.o
	a := alt{t: t}
	var unknowns []string
	reads, mayErr := false, false
	if strings.TrimSpace(t.Guard) != "" {
		res := m.translate(model.GuardVars(g.r, fm.c, o, t), t.Guard, env)
		g.report(g.src.transition(fm.c, o, fm.mc, t), "the guard of transition "+fm.c.Name+"."+model.MachineRef(o, fm.mc)+"/"+t.Key(), res, fg.b.scale)
		unknowns = append(unknowns, res.unknowns...)
		reads = res.event
		a.guard = paren(res.text)
		mayErr = len(res.unknowns) > 0
	}
	if !writer && hasEffects(o, t) && !fg.exactEffects(fm, t, env) {
		mayErr = true // several writers: any value, but an effect that is not exact may still err
	}
	if writer {
		a.upd = "(" + fi.rec + "' = " + fi.rec + ")"
		if hasEffects(o, t) {
			eff := m.effectsOf(fm.c, o, fm.mc, t, env, fi.rec)
			reads = reads || eff.event
			a.upd, a.binds, a.effEvent = eff.text, eff.binds, eff.event
			mayErr = mayErr || eff.inexact // an effect that is not exact may err
		}
	}
	if mayErr {
		a.err = m.unknown()
		unknowns = append(unknowns, a.err)
	}
	return a, unknowns, reads
}

// exactEffects reports whether every effect of t translates exactly (so
// it cannot err), translated in a scratch module: nothing of it is used.
func (fg *flowGen) exactEffects(fm *flowMachine, t *model.Transition, env tlaEnv) bool {
	scratch := fg.g.newTLAModule(fg.b)
	for _, name := range t.EffectFields() {
		f := model.FieldNamed(fm.o, name)
		if code, _ := model.EffectTarget(fm.o, name); f == nil || code != "" {
			continue
		}
		if scratch.translateValue(model.GuardVars(fg.g.r, fm.c, fm.o, t), t.Effects[name], env, fm.o, f).text == "" {
			return false
		}
	}
	return true
}

// anyRecord is the update of an instance's record when several of its
// machines have effects on ev: every field they set takes any value of
// its domain (gen.tla_untranslated), so the alternatives, chosen per
// machine, need one record update.
func (fg *flowGen) anyRecord(fi *flowInst, ev *model.Object, writers []*flowMachine) string {
	m, g := fg.m, fg.g
	var fields []string
	for _, fm := range writers {
		for _, t := range fm.mc.Transitions {
			if g.eventOf(fi.o, t) != ev {
				continue
			}
			for _, name := range t.EffectFields() {
				if code, _ := model.EffectTarget(fi.o, name); code == "" && !slices.Contains(fields, name) {
					fields = append(fields, name)
				}
			}
		}
	}
	slices.Sort(fields)
	var binds, sets []string
	for _, name := range fields {
		f := model.FieldNamed(fi.o, name)
		n := m.names.take("n_" + name)
		binds = append(binds, n+" \\in "+m.fieldSet(fi.o, f))
		sets = append(sets, "!."+m.recField(fi.o, name)+" = "+n)
	}
	m.inexact++
	m.hasEffects = true
	g.find(CodeTLAUntranslated, contract.SeverityWarning, g.src.object(fi.c, fi.o), fmt.Sprintf(
		"several machines of %s have effects on %s: the tla target lets the fields they set (%s) take any value of their domains when it is delivered", fi.o.Name, ev.Name, strings.Join(fields, ", ")))
	return quant(binds, "("+fi.rec+"' = ["+fi.rec+" EXCEPT "+strings.Join(sets, ", ")+"])")
}

// collapse makes a delivery past the cap on unknowns (every guard bound
// in one step's \E: each doubles the states explored) one unknown, with
// one error boolean, per machine whose transitions on the event have
// guards, and returns them: each machine still takes the event or not on
// its own (a compensation may move one and leave another), and an
// unguarded transition stays unguarded.
func (fg *flowGen) collapse(src *Source, fi *flowInst, ev *model.Object, byMachine map[*flowMachine][]alt) []string {
	var out []string
	for _, fm := range fi.machines {
		alts := byMachine[fm]
		if !slices.ContainsFunc(alts, func(a alt) bool { return a.guard != "" }) {
			continue
		}
		u, e := fg.m.unknown(), ""
		out = append(out, u)
		if slices.ContainsFunc(alts, func(a alt) bool { return a.err != "" }) {
			e = fg.m.unknown()
			out = append(out, e)
		}
		for i := range alts {
			if alts[i].guard != "" {
				alts[i].guard = u
			}
			if alts[i].err != "" {
				alts[i].err = e
			}
		}
	}
	fg.g.find(CodeTLAUntranslated, contract.SeverityWarning, src, fmt.Sprintf(
		"delivering %s to %s takes more than %d unknown booleans: the tla target checks each machine's guards on it as one", ev.Name, fi.o.Name, tlaMaxUnknowns))
	return out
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
			text := conj(parts...)
			if op == tk.fire {
				parts = append(parts, "("+fm.v+"' = "+fg.val(fm, a.t.To)+")", a.upd)
				text = quant(a.binds, conj(parts...))
			}
			d.defs = append(d.defs, tlaLine{g.src.transition(fm.c, fm.o, fm.mc, a.t), "  " + text + sep})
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
	st := flowStep{src: ssrc, label: ssrc.Label, name: fg.m.names.take("Step_" + s.Command)}
	if s.Instance != "" {
		st.label += " (instance " + s.Instance + ")"
	}
	at := "(" + pc + " = " + fg.label[s] + ")"
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, st.name + " =="} })
	fi := fg.instOf(s)
	var ev *model.Object
	if s.Event != "" {
		ev = g.r.FlowObject(f, s.Event)
	}
	if fi == nil || ev == nil {
		// The step just completes.
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "  " + strings.Join(drop(at, "("+pc+"' = "+next+")", unchanged(fg.others())), " /\\ ")}
		})
		return st
	}
	d := fg.deliver(ssrc, fi, ev)
	st.defs = d.defs
	if !d.blocked {
		fg.delivers = append(fg.delivers, stepWitness{s, next})
	}
	var changed, takes, fires []string
	for _, tk := range d.takers {
		changed = append(changed, tk.fm.v)
		if tk.writes != "" {
			changed = append(changed, tk.writes)
		}
		takes = append(takes, tk.take+d.args)
		fires = append(fires, tk.fire+d.args)
	}
	if d.anyRec != "" {
		fires = append(fires, d.anyRec)
		changed = append(changed, d.rec)
	}
	fails := fg.failures(&st, ssrc, fi, s)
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
func (fg *flowGen) failures(st *flowStep, ssrc *Source, fi *flowInst, s *model.Step) []func() string {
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
		fd := fg.deliver(ssrc, fi, fev)
		st.defs = append(st.defs, fd.defs...)
		fails = append(fails, func() string {
			comp, ch := compensate(fd)
			return quant(fd.binds, conj(append(comp, "("+pc+"' = "+failed+")", unchanged(fg.others(ch...)))...))
		})
	}
	return fails
}

// compensate delivers d as compensation: each machine that takes it
// moves (and sets the record, when its Fire does), one that cannot stays;
// it returns the conjuncts and the variables they change.
func compensate(d delivery) (comp, changed []string) {
	for _, tk := range d.takers {
		changed = append(changed, tk.fm.v)
		stay := tk.fm.v
		if tk.writes != "" {
			changed = append(changed, tk.writes)
			stay = "<<" + tk.fm.v + ", " + tk.writes + ">>"
		}
		comp = append(comp, "(IF "+tk.take+d.args+" THEN "+tk.fire+d.args+" ELSE UNCHANGED "+stay+")")
	}
	if d.anyRec != "" {
		comp = append(comp, d.anyRec)
		changed = append(changed, d.rec)
	}
	return comp, changed
}

// interruption builds an interruption's action: enabled until the flow
// ends, it delivers its event, if any, to every instance's machines as
// compensation (each moves on its own, or stays) and ends the flow
// interrupted.
func (fg *flowGen) interruption(it *model.Interruption) flowStep {
	fsrc := fg.g.src.flow(fg.c, fg.f)
	pc := fg.pc
	st := flowStep{src: fsrc, label: fsrc.Label + ": interruption " + strconvQuote(it.When), name: fg.m.names.take("Interrupt_" + clipName(it.When))}
	var ends []string
	for _, k := range fg.ends() {
		ends = append(ends, fg.end[k])
	}
	var ev *model.Object
	if it.Event != "" {
		ev = fg.g.r.FlowObject(fg.f, it.Event)
	}
	// The event happens once: one payload for every instance (bound
	// outside), and each instance's unknowns bound in its own conjunct.
	var binds, comp, changed []string
	if ev != nil {
		const evArg = "\x00ev\x00" // named once some instance reads it
		reads := false
		for _, fi := range fg.insts {
			d := fg.deliverEv(fsrc, fi, ev, evArg)
			st.defs = append(st.defs, d.defs...)
			reads = reads || d.event
			mine, ch := compensate(d)
			changed = append(changed, ch...)
			if len(mine) > 0 {
				comp = append(comp, quant(d.binds, conj(mine...)))
			}
		}
		if reads {
			name := fg.m.names.take("ev")
			for i := range comp {
				comp[i] = strings.ReplaceAll(comp[i], evArg, name)
			}
			binds = []string{name + " \\in " + fg.m.dom(ev)}
		}
	}
	st.lines = append(st.lines, func() tlaLine { return tlaLine{fsrc, st.name + " =="} }, func() tlaLine {
		return tlaLine{fsrc, "  (" + pc + " \\notin {" + strings.Join(ends, ", ") + "}) /\\"}
	}, func() tlaLine {
		return tlaLine{fsrc, "  " + quant(binds, conj(append(comp, "("+pc+"' = "+fg.end["interrupted"]+")", unchanged(fg.others(changed...)))...))}
	})
	return st
}

// interruptible says whether the flow can be interrupted: it has
// interruptions and a step to interrupt.
func (fg *flowGen) interruptible() bool {
	return len(fg.f.Interruptions) > 0 && len(fg.f.Steps) > 0
}

// clipName is an interruption's when as the start of a TLA+ name: the
// first 40 bytes (the name set escapes the rest).
func clipName(when string) string {
	if len(when) > 40 {
		when = when[:40]
	}
	return when
}

// strconvQuote is when as a quoted comment text.
func strconvQuote(s string) string { return "\"" + s + "\"" }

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
	for _, k := range fg.ends() {
		all = append(all, fg.end[k])
	}
	m.line(fsrc, "Labels == {"+strings.Join(all, ", ")+"}")
	for _, fi := range fg.insts {
		o := fi.o
		for _, fm := range fi.machines {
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
			if fi.in != nil {
				m.line(msrc, "\\* @df "+tlaComment(msrc.Label+" (instance "+fi.in.Name+")"))
			} else {
				m.line(msrc, "\\* @df "+tlaComment(msrc.Label))
			}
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
	var inBounds []string
	for _, fi := range fg.insts {
		ty, in, bound := fg.instHeader(fi)
		typeOK, init, inBounds = append(typeOK, ty...), append(init, in...), append(inBounds, bound...)
	}
	m.line(fsrc, "TypeOK == "+strings.Join(typeOK, " /\\ "))
	m.line(fsrc, "Init == "+strings.Join(init, " /\\ "))
	if m.bounded {
		m.line(fsrc, "\\* Effects may compute values outside the bounds: TLC explores only states within them.")
		m.line(fsrc, "InBounds == "+strings.Join(inBounds, " /\\ "))
	}
}

// instHeader is an instance's parts of TypeOK, Init and InBounds.
func (fg *flowGen) instHeader(fi *flowInst) (typeOK, init, inBounds []string) {
	m := fg.m
	for _, fm := range fi.machines {
		typeOK = append(typeOK, "("+fm.v+" \\in "+fm.states+")")
		if fm.start != "" {
			init = append(init, "("+fm.v+" = "+fg.val(fm, fm.start)+")")
		} else {
			init = append(init, "("+fm.v+" \\in "+fm.init+")")
		}
	}
	if !slices.Contains(fg.recs, fi.rec) {
		return typeOK, init, nil
	}
	d := m.dom(fi.o)
	td := d
	if len(m.typed[fi.o]) > 0 {
		td = m.typeDom(fi.o)
	}
	typeOK = append(typeOK, "("+fi.rec+" \\in "+td+")")
	init = append(init, "("+fi.rec+" \\in "+d+")")
	init = append(init, m.withInit(fg.c, fg.f, fi.in, fi.o, fi.rec)...)
	return typeOK, init, []string{"(" + fi.rec + " \\in " + d + ")"}
}

// write writes a step or an interruption: its operators, then its action.
func (fg *flowGen) write(st flowStep) {
	m := fg.m
	ssrc := st.src
	m.line(ssrc, "")
	if len(st.defs) > 0 {
		m.line(ssrc, "\\* @df "+tlaComment(st.label)+": whether the machines take its event, and their moves")
		for _, l := range st.defs {
			m.line(l.src, l.text)
		}
	}
	m.line(ssrc, "\\* @df "+tlaComment(st.label))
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
	if m.bounded {
		m.holds = map[int]bool{len(m.body): true}
		m.line(fsrc, "\\* The flow never gets stuck.")
	}
	m.line(fsrc, "NeverStuck == "+pc+" /= "+fg.end["stuck"])
	checks := []tlaLine{{fsrc, "INVARIANT TypeOK"}, {fsrc, "INVARIANT NeverStuck"}}
	if m.bounded {
		checks = append([]tlaLine{{fsrc, "CONSTRAINT InBounds"}, {fsrc, "INVARIANT InBounds"}}, checks...)
	}
	var terminal []string
	for _, fi := range fg.insts {
		for _, fm := range fi.machines {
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
		if fg.interruptible() {
			m.witness(fsrc, "\\* @df "+tlaComment(fsrc.Label)+": violated when the flow can end interrupted")
			m.line(fsrc, "Reachable_interrupted == ~("+pc+" = "+fg.end["interrupted"]+")")
			wit = append(wit, tlaLine{fsrc, "INVARIANT Reachable_interrupted"})
		}
	}
	if m.bounded && len(wit) > 0 {
		wit = append([]tlaLine{{fsrc, "CONSTRAINT InBounds"}}, wit...)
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
