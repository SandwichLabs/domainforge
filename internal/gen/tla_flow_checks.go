package gen

// A flow module's header, its runs note, the checks it writes and their witness lines.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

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
	fg.m.header = append(fg.m.header, tlaComment("Locks (docs/project-behaviour.md, Locks): "+strings.Join(held, "; "))+".",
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
