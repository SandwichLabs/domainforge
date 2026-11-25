package gen

import (
	"fmt"
	"slices"
	"strconv"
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
	orig     *flowInst // a later run's copy: run 1's instance (whose sets it shares)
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
	g     *generator
	m     *tlaModule
	b     tlaBounds
	c     *model.Context
	f     *model.Flow
	pc    string // the current run's pc
	end   map[string]string
	label map[*model.Step]string
	insts []*flowInst // every instance of every run, run 1's first
	// Runs (docs/generation.md, Several runs): runs copies of the flow;
	// run is the one being built (0 the first), pcs each one's pc,
	// runInsts each one's instances (a shared one in every run), and
	// implicit and declared each run's instances by object and by
	// declaration.
	runs     int
	run      int
	pcs      []string
	runInsts [][]*flowInst
	implicit []map[*model.Object]*flowInst
	declared []map[*model.Instance]*flowInst
	states   []string // every state variable
	recs     []string // the record variables, known once the steps are built
	// delivered memoises deliver: Take and Fire are defined once per
	// instance and event in a module, whatever steps, failures and
	// interruptions deliver it.
	delivered map[deliveryKey]*deliveryMemo
	// delivers are the witnesses StepDelivers_<Step>: the step's pc after
	// it took its event.
	delivers []stepWitness
	skip     string // why the module is not written
	// locks are the held instances' lock variables (docs/generation.md,
	// Locks in several runs): none at one run.
	locks []lockVar
}

// lockVar is a held instance's lock: 0 when free, else the run that
// holds it.
type lockVar struct {
	in *model.Instance
	v  string
}

type deliveryKey struct {
	inst     *flowInst
	ev       *model.Object
	collapse bool // every guard collapsed (a step with several instances past the cap)
}

// deliveryMemo is a delivery and whether its operators are defined yet
// (by the first use that writes them).
type deliveryMemo struct {
	d       delivery
	emitted bool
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
	cites []model.Source // a step's sources, written above its action
}

// tlaFlow writes a flow's module.
func (g *generator) tlaFlow(b tlaBounds, c *model.Context, f *model.Flow, name string) tlaMod {
	fg := &flowGen{g: g, m: g.newTLAModule(b), b: b, c: c, f: f, end: map[string]string{}, label: map[*model.Step]string{},
		delivered: map[deliveryKey]*deliveryMemo{}, runs: max(1, b.runs)}
	if why := fg.tooLarge(); why != "" {
		return tlaMod{skip: why, skipCode: CodeTLATooLarge}
	}
	fg.pc = fg.m.names.take("pc")
	fg.pcs = []string{fg.pc}
	for r := 2; r <= fg.runs; r++ {
		fg.pcs = append(fg.pcs, fg.m.names.take("pc_"+strconv.Itoa(r)))
	}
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
	if fg.runs > 1 {
		for _, in := range model.Held(f) {
			fg.locks = append(fg.locks, lockVar{in: in, v: fg.m.names.take(in.Name + "_holder")})
		}
	}
	var steps []flowStep
	for r := 0; r < fg.runs; r++ {
		fg.run, fg.pc = r, fg.pcs[r]
		for i, s := range f.Steps {
			steps = append(steps, fg.step(i, s))
		}
		if fg.interruptible() {
			for _, it := range f.Interruptions {
				steps = append(steps, fg.interruption(it))
			}
		}
	}
	fg.run, fg.pc = 0, fg.pcs[0]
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
	fg.m.subject = f.Sources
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

// tlaMaxFlowWork caps a flow module's work before it is built: runs ×
// (steps + failure paths + interruptions) × instances.
const tlaMaxFlowWork = 200_000

// tooLarge says why the flow's module is not built (its runs, steps and
// instances past tlaMaxFlowWork), or "".
func (fg *flowGen) tooLarge() string {
	parts := len(fg.f.Steps) + len(fg.f.Interruptions)
	for _, s := range fg.f.Steps {
		parts += len(s.Failures)
	}
	insts := max(1, len(fg.f.Instances)+len(fg.f.Steps))
	if work := fg.runs * parts * insts; work > tlaMaxFlowWork {
		return fmt.Sprintf("the tla module of flow %s.%s would interleave %d runs of %d steps, failure paths and interruptions over up to %d instances (%d, past %d), so it is not written; lower runs or split the flow",
			fg.c.Name, fg.f.Name, fg.runs, parts, insts, work, tlaMaxFlowWork)
	}
	return ""
}

// collect finds the instances the flow drives, with their machines, run
// by run: the declared ones (whose aggregate has a machine) in order,
// then the implicit instance of each object the steps name as aggregate,
// in order. A later run copies each but the shared ones, which every
// run drives.
func (fg *flowGen) collect() {
	fg.runInsts = make([][]*flowInst, fg.runs)
	fg.declared = make([]map[*model.Instance]*flowInst, fg.runs)
	fg.implicit = make([]map[*model.Object]*flowInst, fg.runs)
	for r := 0; r < fg.runs; r++ {
		fg.collectRun(r)
	}
}

// collectRun finds run r's instances (r > 0: copies of run 1's, the
// shared ones run 1's own).
func (fg *flowGen) collectRun(r int) {
	fg.declared[r], fg.implicit[r] = map[*model.Instance]*flowInst{}, map[*model.Object]*flowInst{}
	suffix := ""
	if r > 0 {
		suffix = "_" + strconv.Itoa(r+1)
	}
	add := func(fi *flowInst) { fg.runInsts[r] = append(fg.runInsts[r], fi) }
	for _, in := range fg.f.Instances {
		if in.Aggregate == "" || fg.declared[r][in] != nil {
			continue
		}
		if r > 0 && in.Shared {
			if fi := fg.declared[0][in]; fi != nil {
				fg.declared[r][in] = fi
				add(fi)
			}
			continue
		}
		if o := fg.g.r.FlowObject(fg.f, in.Aggregate); o != nil {
			if fi := fg.newInst(in, o, in.Name+suffix, fg.declared[0][in]); fi != nil {
				fg.declared[r][in] = fi
				add(fi)
			}
		}
	}
	for _, s := range fg.f.Steps {
		if s.Aggregate == "" || len(s.Targets()) > 0 {
			continue
		}
		o := fg.g.r.FlowObject(fg.f, s.Aggregate)
		if o == nil || fg.implicit[r][o] != nil {
			continue
		}
		if fi := fg.newInst(nil, o, o.Name+suffix, fg.implicit[0][o]); fi != nil {
			fg.implicit[r][o] = fi
			add(fi)
		}
	}
}

// newInst names an instance's variables and sets, or returns nil when its
// object has no machine (it is never driven). A later run's copy (orig
// set) shares run 1's sets.
func (fg *flowGen) newInst(in *model.Instance, o *model.Object, base string, orig *flowInst) *flowInst {
	m := fg.m
	oc := fg.g.r.ContextOf(o)
	if len(o.Machines) == 0 || oc == nil {
		return nil
	}
	fi := &flowInst{in: in, o: o, c: oc, base: base, rec: m.names.take(base), orig: orig}
	for k, mc := range o.Machines {
		if why := fg.g.stateProblem(oc, o, mc); why != "" && fg.skip == "" {
			fg.skip = "flow " + fg.c.Name + "." + fg.f.Name + " drives " + why
		}
		fm := &flowMachine{o: o, c: oc, mc: mc, v: m.names.take(base + "_" + mc.Name), vals: m.vals, start: model.InstanceStart(o, mc, in)}
		if fm.start != "" && model.StateNamed(mc, fm.start) == nil {
			fm.start = "" // flow.unknown_state blocks generation; never reached
		}
		if orig != nil {
			fm.states, fm.term, fm.init = orig.machines[k].states, orig.machines[k].term, orig.machines[k].init
		} else {
			fm.states = m.names.take("States_" + base + "_" + mc.Name)
			fm.term = m.names.take("Terminal_" + base + "_" + mc.Name)
			fm.init = m.names.take("Initial_" + base + "_" + mc.Name)
		}
		fi.machines = append(fi.machines, fm)
		fg.states = append(fg.states, fm.v)
	}
	fg.insts = append(fg.insts, fi)
	return fi
}

// instsOf are the instances step s drives that have a machine, in the
// order it names them, in the current run; none when it drives none (it
// just completes).
func (fg *flowGen) instsOf(s *model.Step) []*flowInst {
	targets, ok := model.StepTargets(fg.g.r, fg.f, s)
	if !ok {
		return nil
	}
	var out []*flowInst
	for _, t := range targets {
		if t.O == nil {
			continue
		}
		fi := fg.implicit[fg.run][t.O]
		if t.In != nil {
			fi = fg.declared[fg.run][t.In]
		}
		if fi != nil {
			out = append(out, fi)
		}
	}
	return out
}

// namedInsts are the current run's instances names name (those with a
// machine), in order.
func (fg *flowGen) namedInsts(names []string) []*flowInst {
	var out []*flowInst
	for _, name := range names {
		if in := model.InstanceNamed(fg.f, name); in != nil {
			if fi := fg.declared[fg.run][in]; fi != nil && !slices.Contains(out, fi) {
				out = append(out, fi)
			}
		}
	}
	return out
}

func (fg *flowGen) val(fm *flowMachine, s string) string {
	return fm.vals.lit(model.StateValue(fm.o, fm.mc, s))
}

func (fg *flowGen) envOf(fi *flowInst) tlaEnv {
	vars := map[*model.Machine]string{}
	for _, fm := range fi.machines {
		vars[fm.mc] = fm.v
	}
	return tlaEnv{self: fi.o, selfVar: fi.rec, status: statusVars(fi.o, vars), present: fg.m.presentFunc(fi.o, fi.rec)}
}

// others are the variables a step of the run whose pc is pc leaves
// alone: the other runs' pcs, and every state and record variable but
// changed.
func (fg *flowGen) others(pc string, changed ...string) []string {
	var out []string
	for _, v := range fg.pcs {
		if v != pc {
			out = append(out, v)
		}
	}
	for _, v := range append(append(slices.Clone(fg.states), fg.recs...), fg.lockVars()...) {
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
	// errCond, when set, is the condition under which err cannot hold:
	// every unknown of the guard stands for a read of a field not known
	// written, so with those flags it is exact and cannot err.
	errCond string
	upd     string   // the record update its effects make (rec' = …), or rec' = rec for a writer without effects; "" when its machine writes no record
	binds   []string // the values of its effects not translated exactly
	// effEvent: its effects read the event (its payload stays a formal
	// when the guards are collapsed).
	effEvent bool
}

// errText is whether a's guard errs: its error boolean, held only while
// some field it reads is not known written when that is all its
// unknowns stand for.
func (a alt) errText() string {
	if a.errCond == "" {
		return a.err
	}
	return "(" + a.err + " /\\ ~" + paren(a.errCond) + ")"
}

// deliver delivers ev to an instance's machines: for each that has a
// transition on it, Take and Fire over the payload and the guards'
// unknowns.
func (fg *flowGen) deliver(src *Source, fi *flowInst, ev *model.Object) delivery {
	return fg.deliverEv(src, fi, ev, "", false)
}

// memo is the delivery of ev to fi (made once), its guards all collapsed
// when collapse is set.
func (fg *flowGen) memo(src *Source, fi *flowInst, ev *model.Object, collapse bool) *deliveryMemo {
	key := deliveryKey{fi, ev, collapse}
	dm, ok := fg.delivered[key]
	if !ok {
		prefix := fi.base + "_" + ev.Name
		if collapse {
			prefix += "_all"
		}
		dm = &deliveryMemo{d: fg.deliverOnce(src, fi, ev, prefix, collapse)}
		fg.delivered[key] = dm
	}
	return dm
}

// deliverEv is deliver with the event's payload bound by the caller as
// evArg (one event delivered to several instances has one payload); ""
// binds it fresh like the unknowns.
func (fg *flowGen) deliverEv(src *Source, fi *flowInst, ev *model.Object, evArg string, collapse bool) delivery {
	dm := fg.memo(src, fi, ev, collapse)
	d := &dm.d
	out := *d
	if dm.emitted {
		out.defs = nil // defined where first delivered
	}
	dm.emitted = true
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

func (fg *flowGen) deliverOnce(src *Source, fi *flowInst, ev *model.Object, prefix string, collapse bool) delivery {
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
	if len(unknowns) > tlaMaxUnknowns || collapse && len(unknowns) > 0 {
		fg.m.unused += len(unknowns) // replaced: none of them is in the module
		unknowns = fg.collapse(src, fi, ev, byMachine, len(unknowns) <= tlaMaxUnknowns)
		// The guards are unknowns now; an effect may still read the event.
		readsEvent = effectsReadEvent(byMachine)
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

// effectsReadEvent reports whether an effect of the alternatives reads
// the event.
func effectsReadEvent(byMachine map[*flowMachine][]alt) bool {
	for _, alts := range byMachine {
		for _, a := range alts {
			if a.effEvent {
				return true
			}
		}
	}
	return false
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
	reads, mayErr, onlyPresence := false, false, ""
	if strings.TrimSpace(t.Guard) != "" {
		res := m.translate(model.GuardVars(g.r, fm.c, o, t), t.Guard, env)
		g.report(g.src.transition(fm.c, o, fm.mc, t), "the guard of transition "+fm.c.Name+"."+model.MachineRef(o, fm.mc)+"/"+t.Key(), res, fg.b.scale)
		unknowns = append(unknowns, res.unknowns...)
		reads = res.event
		a.guard = paren(res.text)
		mayErr = len(res.unknowns) > 0
		onlyPresence = res.presenceOnly()
	}
	guardErr := mayErr
	effectErr := false
	if !writer && hasEffects(o, t) && !fg.exactEffects(fm, t, env) {
		mayErr, effectErr = true, true // several writers: any value, but an effect that is not exact may still err
	}
	if writer {
		a.upd = "(" + fi.rec + "' = " + fi.rec + ")"
		if hasEffects(o, t) {
			eff := m.effectsOf(fm.c, o, fm.mc, t, env, fi.rec)
			reads = reads || eff.event
			a.upd, a.binds, a.effEvent = eff.text, eff.binds, eff.event
			mayErr = mayErr || eff.inexact // an effect that is not exact may err
			effectErr = effectErr || eff.inexact
		}
	}
	if mayErr {
		a.err = m.unknown()
		unknowns = append(unknowns, a.err)
		if guardErr && mayErr && onlyPresence != "" && !effectErr {
			a.errCond = onlyPresence
		}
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
func (fg *flowGen) collapse(src *Source, fi *flowInst, ev *model.Object, byMachine map[*flowMachine][]alt, together bool) []string {
	var out []string
	for _, fm := range fi.machines {
		alts := byMachine[fm]
		guarded := slices.ContainsFunc(alts, func(a alt) bool { return a.guard != "" })
		if !guarded && !slices.ContainsFunc(alts, func(a alt) bool { return a.err != "" }) {
			continue
		}
		// A machine with no guard may still err (an effect that is not
		// exact): its error boolean stays, one for the machine.
		u, e := "", ""
		if guarded {
			u = fg.m.unknown()
			out = append(out, u)
		}
		if slices.ContainsFunc(alts, func(a alt) bool { return a.err != "" }) {
			e = fg.m.unknown()
			out = append(out, e)
		}
		for i := range alts {
			if alts[i].guard != "" {
				alts[i].guard = u
			}
			if alts[i].err != "" {
				alts[i].err, alts[i].errCond = e, ""
			}
		}
	}
	msg := fmt.Sprintf("delivering %s to %s takes more than %d unknown booleans: the tla target checks each machine's guards on it as one", ev.Name, fi.o.Name, tlaMaxUnknowns)
	if together {
		msg = fmt.Sprintf("the step delivers %s to several instances whose guards take more than %d unknown booleans together: the tla target checks each instance's machines' guards on it as one", ev.Name, tlaMaxUnknowns)
	}
	fg.g.find(CodeTLAUntranslated, contract.SeverityWarning, src, msg)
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
				parts = append(parts, "(~"+a.errText()+")")
			}
			// An earlier candidate's erring guard stops the event.
			for _, b := range alts[:i] {
				if b.err != "" {
					parts = append(parts, "(~(("+fm.v+" = "+fg.val(fm, b.t.From)+") /\\ "+b.errText()+"))")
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

// step builds step i of the current run.
func (fg *flowGen) step(i int, s *model.Step) flowStep {
	g, f, pc := fg.g, fg.f, fg.pc
	ssrc := g.src.step(fg.c, f, s)
	next := fg.end["done"]
	if i+1 < len(f.Steps) {
		next = fg.label[f.Steps[i+1]]
	}
	name := "Step_" + s.Command
	if fg.run > 0 {
		name += "_" + strconv.Itoa(fg.run+1)
	}
	st := flowStep{src: ssrc, label: ssrc.Label, name: fg.m.names.take(name), cites: s.Sources}
	switch {
	case s.Instance != "":
		st.label += " (instance " + s.Instance + ")"
	case len(s.Instances) > 0:
		st.label += " (instances " + strings.Join(s.Instances, ", ") + ")"
	}
	if held := fg.realLocks(s.Holds); len(held) > 0 {
		st.label += " (holds " + strings.Join(held, ", ") + ")"
	}
	if released := fg.realLocks(s.Releases); len(released) > 0 {
		st.label += " (releases " + strings.Join(released, ", ") + ")"
	}
	if fg.run > 0 {
		st.label += " (run " + strconv.Itoa(fg.run+1) + ")"
	}
	at := "(" + pc + " = " + fg.label[s] + ")"
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, st.name + " =="} })
	fis := fg.instsOf(s)
	var ev *model.Object
	if s.Event != "" {
		ev = g.r.FlowObject(f, s.Event)
	}
	// Its locks (none at one run): the test that no other run holds what
	// it names, and what it takes and lets go of when it succeeds.
	test := fg.lockTest(s)
	moves, moved := fg.lockMoves(s, next == fg.end["done"])
	if len(fis) == 0 || ev == nil {
		// The step just completes.
		if test == "" {
			st.lines = append(st.lines, func() tlaLine {
				return tlaLine{ssrc, "  " + strings.Join(drop(append(append([]string{at}, moves...), "("+pc+"' = "+next+")", unchanged(fg.others(pc, moved...)))...), " /\\ ")}
			})
			return st
		}
		// Unless another run holds a lock it names: then it is blocked.
		fails := fg.failures(&st, ssrc, fis, s)
		st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "  " + at + " /\\"} }, func() tlaLine {
			return tlaLine{ssrc, "  (" + conj(append(append([]string{test}, moves...), "("+pc+"' = "+next+")", unchanged(fg.others(pc, moved...)))...) + " \\/"}
		})
		fg.blockedLines(&st, ssrc, "(~"+test+")", fails)
		return st
	}
	ds, binds := fg.stepDeliveries(ssrc, fis, ev)
	blocked := false
	var changed, takes, fires []string
	for _, d := range ds {
		st.defs = append(st.defs, d.defs...)
		blocked = blocked || d.blocked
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
	}
	if !blocked && fg.run == 0 {
		fg.delivers = append(fg.delivers, stepWitness{s, next})
	}
	fails := fg.failures(&st, ssrc, fis, s)
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "  " + at + " /\\"} }, func() tlaLine {
		if len(binds) == 0 {
			return tlaLine{ssrc, "  ("}
		}
		return tlaLine{ssrc, "  (\\E " + strings.Join(binds, ", ") + " :"}
	})
	isBlocked := "TRUE"
	if !blocked {
		isBlocked = "(~(" + strings.Join(drop(append([]string{test}, takes...)...), " /\\ ") + "))"
		changed = append(changed, moved...)
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "    " + conj(append(append(append(drop(test), fires...), moves...), "("+pc+"' = "+next+")", unchanged(fg.others(pc, changed...)))...) + " \\/"}
		})
	}
	fg.blockedLines(&st, ssrc, isBlocked, fails)
	return st
}

// blockedLines end a step's action: when isBlocked, its failure paths,
// else stuck (keeping its run's locks).
func (fg *flowGen) blockedLines(st *flowStep, ssrc *Source, isBlocked string, fails []func() string) {
	pc := fg.pc
	if len(fails) == 0 {
		st.lines = append(st.lines, func() tlaLine {
			return tlaLine{ssrc, "    " + conj(isBlocked, "("+pc+"' = "+fg.end["stuck"]+")", unchanged(fg.others(pc))) + ")"}
		})
		return
	}
	st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "    (" + isBlocked + " /\\ ("} })
	for k, fn := range fails {
		sep := " \\/"
		if k == len(fails)-1 {
			sep = ")))"
		}
		st.lines = append(st.lines, func() tlaLine { return tlaLine{ssrc, "      " + fn() + sep} })
	}
}

// realLocks are the names among names that have a lock (a shared held
// instance), in order.
func (fg *flowGen) realLocks(names []string) []string {
	var out []string
	for _, n := range names {
		if fg.lockOf(n) != "" {
			out = append(out, n)
		}
	}
	return out
}

// lockVars are the lock variables.
func (fg *flowGen) lockVars() []string {
	var out []string
	for _, l := range fg.locks {
		out = append(out, l.v)
	}
	return out
}

// lockOf is the lock variable of the instance called name, or "".
func (fg *flowGen) lockOf(name string) string {
	for _, l := range fg.locks {
		if l.in.Name == name {
			return l.v
		}
	}
	return ""
}

// run is the current run's number, as its lock holds it.
func (fg *flowGen) runNo() string { return strconv.Itoa(fg.run + 1) }

// lockTest says no other run holds a lock step s names (a target, holds
// or releases): "" when it names none.
func (fg *flowGen) lockTest(s *model.Step) string {
	var parts []string
	for _, n := range s.Named() {
		if v := fg.lockOf(n); v != "" {
			parts = append(parts, "("+v+" \\in {0, "+fg.runNo()+"})")
		}
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return "(" + strings.Join(parts, " /\\ ") + ")"
}

// lockMoves are what step s does to the locks when it succeeds: it takes
// what it holds and lets go of what it releases; a step that ends the run
// done lets go of every lock the run holds. It returns the conjuncts and
// the variables they change.
func (fg *flowGen) lockMoves(s *model.Step, done bool) ([]string, []string) {
	if done {
		return fg.releaseAll()
	}
	var parts, changed []string
	for _, l := range fg.locks {
		switch {
		case slices.Contains(s.Releases, l.in.Name):
			parts = append(parts, "("+l.v+"' = 0)")
		case slices.Contains(s.Holds, l.in.Name):
			parts = append(parts, "("+l.v+"' = "+fg.runNo()+")")
		default:
			continue
		}
		changed = append(changed, l.v)
	}
	return parts, changed
}

// releaseAll lets go of every lock the current run holds (its run
// ended done, failed or interrupted; never another run's).
func (fg *flowGen) releaseAll() ([]string, []string) {
	var parts, changed []string
	k := fg.runNo()
	for _, l := range fg.locks {
		parts = append(parts, "("+l.v+"' = IF "+l.v+" = "+k+" THEN 0 ELSE "+l.v+")")
		changed = append(changed, l.v)
	}
	return parts, changed
}

// guardComp keeps a compensation to fi off a held instance while another
// run (not run k) holds its lock: there it is UNCHANGED.
func (fg *flowGen) guardComp(fi *flowInst, k string, comp, changed []string) []string {
	if fi.in == nil || len(comp) == 0 {
		return comp
	}
	v := fg.lockOf(fi.in.Name)
	if v == "" {
		return comp
	}
	return []string{"(IF " + v + " \\in {0, " + k + "} THEN " + conj(comp...) + " ELSE " + unchanged(changed) + ")"}
}

// stepDeliveries delivers a step's event to its instances: to one as a
// one-instance flow always has (its payload and unknowns its own binds);
// to several with one payload, bound once, and every instance's unknowns
// beside it, each instance's guards collapsed when together they pass
// the cap. It returns the deliveries and the step's binds.
func (fg *flowGen) stepDeliveries(ssrc *Source, fis []*flowInst, ev *model.Object) ([]delivery, []string) {
	if len(fis) == 1 {
		d := fg.deliver(ssrc, fis[0], ev)
		return []delivery{d}, d.binds
	}
	total := 0
	for _, fi := range fis {
		total += fg.countUnknowns(ssrc, fi, ev)
	}
	collapse := total > tlaMaxUnknowns
	const evArg = "\x00ev\x00" // named once some instance reads it
	var ds []delivery
	var binds []string
	reads := false
	for _, fi := range fis {
		d := fg.deliverEv(ssrc, fi, ev, evArg, collapse)
		reads = reads || d.event
		binds = append(binds, d.binds...)
		ds = append(ds, d)
	}
	if reads {
		name := fg.m.names.take("ev")
		for k := range ds {
			ds[k].args = strings.ReplaceAll(ds[k].args, evArg, name)
		}
		binds = append([]string{name + " \\in " + fg.m.dom(ev)}, binds...)
	}
	return ds, binds
}

// countUnknowns is how many unknowns delivering ev to fi takes, worked
// out in a scratch module so nothing of it is used in this one (no names
// or unknowns taken, no trust lowered by text the module does not hold).
func (fg *flowGen) countUnknowns(src *Source, fi *flowInst, ev *model.Object) int {
	real := fg.m
	fg.m = fg.g.newTLAModule(fg.b)
	defer func() { fg.m = real }()
	d := fg.deliverOnce(src, fi, ev, fi.base+"_"+ev.Name, false)
	n := len(d.formals)
	if d.event {
		n--
	}
	return n
}

// failures are a blocked step's ways out: each delivers its event, if
// any, as compensation, to its targets (the instances it names, else
// the step's) on the machines that can take it, and ends the flow
// failed.
func (fg *flowGen) failures(st *flowStep, ssrc *Source, fis []*flowInst, s *model.Step) []func() string {
	pc, failed, k := fg.pc, fg.end["failed"], fg.runNo()
	rel, relCh := fg.releaseAll()
	var fails []func() string
	for _, fl := range s.Failures {
		var fev *model.Object
		if fl.Event != "" {
			fev = fg.g.r.FlowObject(fg.f, fl.Event)
		}
		targets := fis
		if names := fl.Targets(); len(names) > 0 {
			targets = fg.namedInsts(names)
		}
		if fev == nil || len(targets) == 0 {
			fails = append(fails, func() string {
				return conj(append(append([]string{"(" + pc + "' = " + failed + ")"}, rel...), unchanged(fg.others(pc, relCh...)))...)
			})
			continue
		}
		if len(targets) == 1 {
			fd, fi := fg.deliver(ssrc, targets[0], fev), targets[0]
			st.defs = append(st.defs, fd.defs...)
			fails = append(fails, func() string {
				comp, ch := compensate(fd)
				comp = fg.guardComp(fi, k, comp, ch)
				return quant(fd.binds, conj(append(append(append(comp, "("+pc+"' = "+failed+")"), rel...), unchanged(fg.others(pc, append(ch, relCh...)...)))...))
			})
			continue
		}
		binds, comp, changed := fg.compensateAll(st, ssrc, targets, fev)
		fails = append(fails, func() string {
			return quant(binds, conj(append(append(append(comp, "("+pc+"' = "+failed+")"), rel...), unchanged(fg.others(pc, append(changed, relCh...)...)))...))
		})
	}
	return fails
}

// compensateAll delivers ev as compensation to several instances: one
// payload (bound outside, when some instance reads it) and each
// instance's unknowns in a conjunct of its own; each machine that takes
// it moves, one that cannot stays. It returns the binds, the conjuncts
// and the variables they change.
func (fg *flowGen) compensateAll(st *flowStep, src *Source, targets []*flowInst, ev *model.Object) (binds, comp, changed []string) {
	const evArg = "\x00ev\x00" // named once some instance reads it
	reads := false
	for _, fi := range targets {
		d := fg.deliverEv(src, fi, ev, evArg, false)
		st.defs = append(st.defs, d.defs...)
		reads = reads || d.event
		mine, ch := compensate(d)
		mine = fg.guardComp(fi, fg.runNo(), mine, ch)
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
	return binds, comp, changed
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

// interruption builds an interruption's action for the current run:
// enabled until the run ends, it delivers its event, if any, to its
// targets (the instances it names, else every instance of the run) as
// compensation (each machine moves on its own, or stays) and ends the
// run interrupted.
func (fg *flowGen) interruption(it *model.Interruption) flowStep {
	fsrc := fg.g.src.flow(fg.c, fg.f)
	pc := fg.pc
	name := "Interrupt_" + clipName(it.When)
	label := fsrc.Label + ": interruption " + strconvQuote(it.When)
	if fg.run > 0 {
		name += "_" + strconv.Itoa(fg.run+1)
		label += " (run " + strconv.Itoa(fg.run+1) + ")"
	}
	st := flowStep{src: fsrc, label: label, name: fg.m.names.take(name)}
	var ends []string
	for _, k := range fg.ends() {
		ends = append(ends, fg.end[k])
	}
	var ev *model.Object
	if it.Event != "" {
		ev = fg.g.r.FlowObject(fg.f, it.Event)
	}
	targets := fg.runInsts[fg.run]
	if names := it.Targets(); len(names) > 0 {
		targets = fg.namedInsts(names)
	}
	// The event happens once: one payload for every instance (bound
	// outside), and each instance's unknowns bound in its own conjunct.
	var binds, comp, changed []string
	if ev != nil {
		binds, comp, changed = fg.compensateAll(&st, fsrc, targets, ev)
	}
	rel, relCh := fg.releaseAll()
	comp, changed = append(comp, rel...), append(changed, relCh...)
	st.lines = append(st.lines, func() tlaLine { return tlaLine{fsrc, st.name + " =="} }, func() tlaLine {
		return tlaLine{fsrc, "  (" + pc + " \\notin {" + strings.Join(ends, ", ") + "}) /\\"}
	}, func() tlaLine {
		return tlaLine{fsrc, "  " + quant(binds, conj(append(comp, "("+pc+"' = "+fg.end["interrupted"]+")", unchanged(fg.others(pc, changed...)))...))}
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

// runsNote adds the header's line on the runs (none for one run).
func (fg *flowGen) runsNote() {
	if fg.runs < 2 {
		return
	}
	var shared []string
	for _, in := range fg.f.Instances {
		if in.Shared && fg.declared[0][in] != nil {
			shared = append(shared, in.Name)
		}
	}
	line := fmt.Sprintf("%d runs of the flow interleave, one step at a time, each with its own pc and its own copy of every instance", fg.runs)
	if len(shared) > 0 {
		line += " but the shared ones (" + strings.Join(shared, ", ") + "), which every run drives"
	}
	fg.m.header = append(fg.m.header, tlaComment(line)+".")
	if len(fg.locks) == 0 {
		return
	}
	var held []string
	for _, l := range fg.locks {
		var by []string
		for _, s := range fg.f.Steps {
			if slices.Contains(s.Holds, l.in.Name) {
				by = append(by, "held by "+s.Command)
			}
			if slices.Contains(s.Releases, l.in.Name) {
				by = append(by, "released by "+s.Command)
			}
		}
		held = append(held, l.in.Name+" ("+l.v+"; "+strings.Join(by, ", ")+")")
	}
	fg.m.header = append(fg.m.header, tlaComment("Locks (docs/project-format.md, Locks): "+strings.Join(held, "; "))+".",
		"Each lock is 0 when free, else the run that holds it. A run's step that names a held instance while another run holds its lock is blocked.",
		"A run lets go of its locks when it ends done, failed or interrupted (a stuck run keeps them), never of another run's.",
		"Declaring holds asserts that every writer of a held instance respects its lock: another run's failure path or interruption skips it",
		"while the lock is another run's. That is an assumption the model makes, not a fact this module checks.")
}

// header writes the labels, each driven machine's sets, the variables,
// TypeOK and Init.
func (fg *flowGen) header() {
	m := fg.m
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
	fg.runsNote()
	for _, fi := range fg.insts {
		if fi.orig != nil {
			continue // a later run's copy: run 1's sets
		}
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
	vars := append(append(append(slices.Clone(fg.pcs), fg.states...), fg.recs...), fg.lockVars()...)
	m.line(fsrc, "")
	m.line(fsrc, "VARIABLES "+strings.Join(vars, ", "))
	m.line(fsrc, "vars == "+tlaTuple(vars))
	m.line(fsrc, "")
	first := fg.end["done"]
	if len(fg.f.Steps) > 0 {
		first = fg.label[fg.f.Steps[0]]
	}
	var typeOK, init []string
	for _, pc := range fg.pcs {
		typeOK = append(typeOK, "("+pc+" \\in Labels)")
		init = append(init, "("+pc+" = "+first+")")
	}
	var inBounds []string
	for _, fi := range fg.insts {
		ty, in, bound := fg.instHeader(fi)
		typeOK, init, inBounds = append(typeOK, ty...), append(init, in...), append(inBounds, bound...)
	}
	for _, l := range fg.locks {
		typeOK = append(typeOK, "("+l.v+" \\in 0.."+strconv.Itoa(fg.runs)+")")
		init = append(init, "("+l.v+" = 0)")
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
	withs, written := m.withInit(fg.c, fg.f, fi.in, fi.o, fi.rec)
	init = append(append(init, withs...), m.presenceInit(fi.o, fi.rec, written)...)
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
	m.cite(ssrc, st.cites)
	m.line(ssrc, "\\* @df "+tlaComment(st.label))
	for _, fn := range st.lines {
		l := fn()
		m.line(l.src, l.text)
	}
}

// checks writes Next, Spec and the properties, and returns the .cfg's
// checks and the witnesses.
func (fg *flowGen) checks(names []string) [][]tlaLine {
	m, pc := fg.m, fg.pcs[0]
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
	m.line(fsrc, "NeverStuck == "+fg.allRuns(func(pc string) string { return pc + " /= " + fg.end["stuck"] }))
	checks := []tlaLine{{fsrc, "INVARIANT TypeOK"}, {fsrc, "INVARIANT NeverStuck"}}
	if len(fg.locks) > 0 {
		m.line(fsrc, "\\* A self-check of the lock translation: a run holds a lock exactly at the steps after it took it and before it let go (and stuck at one of them).")
		m.line(fsrc, "LockHeldByItsRun == "+fg.lockHeldByItsRun())
		checks = append(checks, tlaLine{fsrc, "INVARIANT LockHeldByItsRun"})
	}
	if m.bounded {
		checks = append([]tlaLine{{fsrc, "CONSTRAINT InBounds"}, {fsrc, "INVARIANT InBounds"}}, checks...)
	}
	fg.doneMeansTerminal(fsrc)
	var wit []tlaLine
	if fg.b.witnesses {
		wit = fg.witnessLines(fsrc, pc)
	}
	if m.bounded && len(wit) > 0 {
		wit = append([]tlaLine{{fsrc, "CONSTRAINT InBounds"}}, wit...)
	}
	return [][]tlaLine{checks, wit}
}

// lockHeldByItsRun is, for each lock and run: at a step after the run
// took the lock and before it let go of it, the run holds it; and the
// run holds it only there, or stuck.
func (fg *flowGen) lockHeldByItsRun() string {
	var parts []string
	for _, l := range fg.locks {
		var at []string
		held := false
		for _, s := range fg.f.Steps {
			if held {
				at = append(at, fg.label[s])
			}
			if slices.Contains(s.Holds, l.in.Name) {
				held = true
			}
			if slices.Contains(s.Releases, l.in.Name) {
				held = false
			}
		}
		for r, pc := range fg.pcs {
			k := strconv.Itoa(r + 1)
			if len(at) > 0 {
				parts = append(parts, "(("+pc+" \\in "+tlaSet(at)+") => ("+l.v+" = "+k+"))")
			}
			parts = append(parts, "(("+l.v+" = "+k+") => ("+pc+" \\in "+tlaSet(append(slices.Clone(at), fg.end["stuck"]))+"))")
		}
	}
	return strings.Join(parts, " /\\ ")
}

// witnessLines writes run 1's witnesses (the runs are copies of one
// another) and, with several runs, Reachable_all_done.
func (fg *flowGen) witnessLines(fsrc *Source, pc string) []tlaLine {
	m := fg.m
	var wit []tlaLine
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
	if fg.runs > 1 {
		var all []string
		for _, p := range fg.pcs {
			all = append(all, "("+p+" = "+fg.end["done"]+")")
		}
		wn := "Reachable_all_done"
		m.witness(fsrc, "\\* @df "+tlaComment(fsrc.Label)+": violated when every run can end done")
		m.line(fsrc, wn+" == ~("+strings.Join(all, " /\\ ")+")")
		wit = append(wit, tlaLine{fsrc, "INVARIANT " + wn})
	}

	return wit
}

// allRuns is the conjunction of each run's part (one run's alone, as a
// one-run module writes it).
func (fg *flowGen) allRuns(part func(pc string) string) string {
	var parts []string
	for _, pc := range fg.pcs {
		parts = append(parts, part(pc))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(paren2(parts), " /\\ ")
}

// doneMeansTerminal writes DoneMeansTerminal (not in the .cfg): each run
// that ends done leaves its instances' machines with terminal states in
// one.
func (fg *flowGen) doneMeansTerminal(fsrc *Source) {
	var done []string
	for r, pc := range fg.pcs {
		var terminal []string
		for _, fi := range fg.runInsts[r] {
			for _, fm := range fi.machines {
				if slices.ContainsFunc(fm.mc.States, func(s *model.State) bool { return s.Terminal }) {
					terminal = append(terminal, "("+fm.v+" \\in "+fm.term+")")
				}
			}
		}
		if len(terminal) > 0 {
			done = append(done, "("+pc+" = "+fg.end["done"]+") => ("+strings.Join(terminal, " /\\ ")+")")
		}
	}
	if len(done) == 0 {
		return
	}
	// Not in the .cfg: a use case often ends with its aggregate mid-way
	// through its lifecycle (an order placed and paid, not delivered).
	fg.m.line(fsrc, "\\* Not checked by default: add INVARIANT DoneMeansTerminal to the .cfg when the flow should finish its objects.")
	if len(done) == 1 {
		fg.m.line(fsrc, "DoneMeansTerminal == "+done[0])
	} else {
		fg.m.line(fsrc, "DoneMeansTerminal == "+strings.Join(paren2(done), " /\\ "))
	}
}

// paren2 parenthesises each of xs.
func paren2(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = "(" + x + ")"
	}
	return out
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
