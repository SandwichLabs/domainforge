//go:build !js

package tui

// The Flows workspace: state machines (the lifecycle of an aggregate) and
// flows (a context's use cases), read from the snapshot (export carries
// every machine, state, transition, flow, step and failure; validate's
// problems mark them), edited through the same core operations as the
// CLI. The machine verbs are the lifecycle editor Domain's Lifecycle tab
// uses (lifecycle_edit.go); the Analysis, Simulate and Source tabs are
// reads (machine analyze, machine simulate, object show --source).
//
// Panels: [1] Machines, [2] States of the focused machine, [3] its
// Transitions, [4] Flows of its context (every flow when there is no
// machine). Every cursor is anchored by identity (the element's URI
// fragment, then its name), so it survives reloads, renames and other
// elements appearing. enter (or l) drills into the main pane; o opens the
// machine, state or transition in Domain (its object's Lifecycle tab),
// and esc there comes back.

import (
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Flows panels.
const (
	fMachines = iota
	fStates
	fTransitions
	fFlows
	numFlowPanels
)

var flowPanelTitles = [numFlowPanels]string{"Machines", "States", "Transitions", "Flows"}

// A machine's main-pane tabs.
var machineTabs = []string{"Diagram", "Table", "Simulate", "Analysis", "Source"}

const (
	mtDiagram = iota
	mtTable
	mtSimulate
	mtAnalysis
	mtSource
)

// machEntry is one machine of the snapshot.
type machEntry struct {
	c    *model.DocContext
	o    *model.DocObject
	mach *model.DocMachine
}

func (e machEntry) target() machTarget { return machTarget(e) }
func (e machEntry) ref() string        { return objRef(e.c, e.o) + "#" + e.mach.Name }
func (e machEntry) sel() selection     { return selection{fragment(e.mach.Meta), e.ref()} }

// flowEntry is one flow of the snapshot.
type flowEntry struct {
	c *model.DocContext
	f *model.DocFlow
}

func (e flowEntry) ref() string    { return e.c.Name + "." + e.f.Name }
func (e flowEntry) sel() selection { return selection{fragment(e.f.Meta), e.ref()} }

// flowWS is the Flows workspace's state, a value on Model.
type flowWS struct {
	focus, last int
	cur         [numFlowPanels]cursor[selection]
	// flowShown: the main pane describes the flow under [4] (the last list
	// focused was Flows), else the machine.
	flowShown  bool
	tab        int
	hoff, voff int  // the main pane's scroll: columns (Diagram, Table) and rows
	follow     bool // the next layout scrolls the focused state into view
	// The swimlane's cursor: a step ("s:Command"), a failure
	// ("f:Command\x00when") or the add row ("+s"), by identity.
	stepCur cursor[string]
	// onTr: the main pane's Diagram or Table highlights [3]'s transition
	// (it was focused from [3]) rather than the state under [2]'s cursor;
	// j/k there move the state and clear it.
	onTr bool
	an   analysisRun
	sim  simRun
	run  flowRun // the swimlane's run of the whole flow (x on a flow)
}

// analysisRun is the Analysis tab's machine analyze, for one machine and
// snapshot.
type analysisRun struct {
	mach  string
	snap  int
	busy  bool
	out   *core.MachineAnalyzeOut
	probs []contract.Problem
	err   []contract.Problem
	row   int
}

func newFlowWS() flowWS { return flowWS{an: analysisRun{snap: -1}} }

// fwMachines lists every machine, by context and object in directory
// order.
func (m *Model) fwMachines() []machEntry {
	var out []machEntry
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			for _, mc := range o.Machines {
				out = append(out, machEntry{c, o, mc})
			}
		}
	}
	return out
}

func (m *Model) fwMachine() *machEntry {
	ms := m.fwMachines()
	if i := m.fw.cur[fMachines].row; i >= 0 && i < len(ms) {
		return &ms[i]
	}
	return nil
}

func (m *Model) fwStates() []*model.DocState {
	if e := m.fwMachine(); e != nil {
		return e.mach.States
	}
	return nil
}

func (m *Model) fwState() *model.DocState {
	ss := m.fwStates()
	if i := m.fw.cur[fStates].row; i >= 0 && i < len(ss) {
		return ss[i]
	}
	return nil
}

func (m *Model) fwTransitions() []*model.DocTransition {
	if e := m.fwMachine(); e != nil {
		return e.mach.Transitions
	}
	return nil
}

func (m *Model) fwTransition() *model.DocTransition {
	ts := m.fwTransitions()
	if i := m.fw.cur[fTransitions].row; i >= 0 && i < len(ts) {
		return ts[i]
	}
	return nil
}

// fwFlows lists the focused machine's context's flows, or every flow when
// there is no machine.
func (m *Model) fwFlows() []flowEntry {
	var out []flowEntry
	e := m.fwMachine()
	for _, c := range m.snap.doc.Contexts {
		if e != nil && c != e.c {
			continue
		}
		for _, f := range c.Flows {
			out = append(out, flowEntry{c, f})
		}
	}
	return out
}

func (m *Model) fwFlow() *flowEntry {
	fs := m.fwFlows()
	if i := m.fw.cur[fFlows].row; i >= 0 && i < len(fs) {
		return &fs[i]
	}
	return nil
}

// fwItems are a panel's items as selections, in order.
func (m *Model) fwItems(p int) []selection {
	var out []selection
	switch p {
	case fMachines:
		for _, e := range m.fwMachines() {
			out = append(out, e.sel())
		}
	case fStates:
		for _, s := range m.fwStates() {
			out = append(out, selection{fragment(s.Meta), s.Name})
		}
	case fTransitions:
		for _, t := range m.fwTransitions() {
			out = append(out, selection{fragment(t.Meta), trKey(t)})
		}
	case fFlows:
		for _, f := range m.fwFlows() {
			out = append(out, f.sel())
		}
	}
	return out
}

// syncFlows records the items under the cursors (machines first: the
// other lists are the machine's).
func (m *Model) syncFlows() {
	fw := &m.fw
	for p := range numFlowPanels {
		fw.cur[p].sync(m.fwItems(p))
	}
	m.syncSteps()
}

// restoreFlows puts every cursor back on its element by identity (then
// name) after a reload, in panel order.
func (m *Model) restoreFlows() {
	fw := &m.fw
	if fw.cur[fMachines].key == (selection{}) {
		// The first time: the first machine, on its initial state.
		m.fwMachineChanged()
	}
	for p := range numFlowPanels {
		// Each panel's items are the earlier panels' (the machine's).
		fw.cur[p].reanchor(m.fwItems(p))
	}
	fw.stepCur.restore(m.stepKeys())
}

// fwMachineChanged moves the other cursors to the new machine: States to
// its initial state, Transitions to its first, Flows kept when the flow is
// still listed.
func (m *Model) fwMachineChanged() {
	fw := &m.fw
	fw.cur[fStates].row, fw.cur[fTransitions].row = 0, 0
	for i, s := range m.fwStates() {
		if deref(s.Initial) {
			fw.cur[fStates].row = i
			break
		}
	}
	if i := find(m.fwItems(fFlows), fw.cur[fFlows].key); i >= 0 {
		fw.cur[fFlows].row = i
	} else {
		fw.cur[fFlows].row = 0
	}
	fw.hoff, fw.voff, fw.follow = 0, 0, true
}

// fwFocus focuses a panel (or the main pane).
func (m *Model) fwFocus(p int) {
	fw := &m.fw
	if p == focusMain && fw.focus != focusMain {
		fw.onTr = fw.focus == fTransitions
	}
	fw.focus = p
	if p != focusMain {
		fw.last = p
		fw.flowShown = p == fFlows
	}
	fw.follow = true
}

// fwMove moves the focused panel's cursor, or the main pane's.
func (m *Model) fwMove(d int) {
	fw := &m.fw
	p := fw.focus
	if p == focusMain {
		m.fwMainMove(d)
		return
	}
	n := len(m.fwItems(p))
	if n == 0 {
		return
	}
	was := fw.cur[fMachines].key
	fw.cur[p].row = moveRow(fw.cur[p].row, d, n)
	if p == fMachines && m.fwItems(fMachines)[fw.cur[p].row] != was {
		m.fwMachineChanged()
	}
	if p == fStates {
		m.fwTransitionsFollow()
	}
	if p == fFlows {
		fw.stepCur.row = 0
	}
	fw.follow = true
	m.syncFlows()
}

// fwTransitionsFollow puts [3]'s cursor on the first transition out of the
// focused state.
func (m *Model) fwTransitionsFollow() {
	if s := m.fwState(); s != nil {
		if i := slices.IndexFunc(m.fwTransitions(), func(t *model.DocTransition) bool { return t.From == s.Name }); i >= 0 {
			m.fw.cur[fTransitions].row = i
		}
	}
}

// fwMainMove moves within the main pane: the swimlane's rows, the focused
// state (Diagram, Table: [3] follows it, as from [2]), the history, the
// findings or the text.
func (m *Model) fwMainMove(d int) {
	fw := &m.fw
	if fw.flowShown {
		fw.stepCur.row = moveRow(fw.stepCur.row, d, len(m.stepRows()))
		m.syncSteps()
		return
	}
	switch fw.tab {
	case mtDiagram, mtTable:
		fw.cur[fStates].row = moveRow(fw.cur[fStates].row, d, len(m.fwStates()))
		fw.onTr, fw.follow = false, true
		m.fwTransitionsFollow()
		m.syncFlows()
	case mtSimulate:
		fw.sim.row = moveRow(fw.sim.row, d, len(fw.sim.events))
	case mtAnalysis:
		fw.an.row = moveRow(fw.an.row, d, len(fw.an.probs))
	default:
		fw.voff = max(min(fw.voff+d, 1<<20), 0)
	}
}

// fwTarget is the focused machine as the lifecycle editor takes it.
func (m *Model) fwTarget() (machTarget, bool) {
	e := m.fwMachine()
	if e == nil {
		return machTarget{}, false
	}
	return e.target(), true
}

// fwSelect puts the Flows cursors on what a write made, by name.
func (m *Model) fwSelect() lcSelect {
	return lcSelect{
		state:      func(m *Model, s string) { m.fw.cur[fStates].key = selection{name: s} },
		transition: func(m *Model, k string) { m.fw.cur[fTransitions].key = selection{name: k} },
	}
}

// flowsKey handles a key in the Flows workspace.
func (m *Model) flowsKey(k tea.KeyPressMsg) tea.Cmd {
	if m.snap.state != stateReady {
		return nil
	}
	fw := &m.fw
	if fw.focus == focusMain {
		if cmd, ok := m.flowsMainKey(k); ok {
			return cmd
		}
	}
	if d, ok := rowMove(k.String()); ok {
		m.fwMove(d)
		return nil
	}
	s := k.String()
	switch s {
	case "tab":
		m.fwFocus((fw.focus + 1) % (numFlowPanels + 1))
	case "shift+tab":
		m.fwFocus((fw.focus + numFlowPanels) % (numFlowPanels + 1))
	case "1", "2", "3", "4":
		m.fwFocus(int(s[0] - '1'))
	case "[", "]":
		if !fw.flowShown {
			d := 1
			if s == "[" {
				d = len(machineTabs) - 1
			}
			fw.tab = (fw.tab + d) % len(machineTabs)
			fw.voff, fw.follow = 0, true
		}
	case "esc", "h", "left":
		// Out of the main pane to its list; only esc leaves Flows, back
		// where a jump (Domain's f) came from.
		switch {
		case fw.focus == focusMain:
			fw.focus = fw.last
		case s == "esc" && m.backWS >= 0:
			m.ws, m.backWS = m.backWS, -1
		}
	case "enter", "l", "right":
		// Drill in: the main pane shows the panel's element.
		if fw.focus != focusMain && (fw.focus != fFlows || m.fwFlow() != nil) {
			m.fwFocus(focusMain)
		}
	case "o":
		return m.fwToDomain()
	case "n":
		return m.fwNew()
	case "a":
		return m.fwAddFrom()
	case "c":
		return m.fwGuard()
	case "x":
		// On a flow, x runs it end to end; on a state, the step-by-step
		// simulator starts from it.
		if fw.flowShown {
			return m.runFlow()
		}
		return m.simStart()
	case "p":
		if fw.flowShown {
			return m.runInputs()
		}
	case "I", "T":
		return m.fwMark(s == "I")
	case "d":
		return m.fwDelete()
	case "r":
		return m.fwRename()
	case "e":
		// In a flow's steps (the main pane, its cursor drawn) e edits the
		// step or failure under the cursor; anywhere else it is the highlighted
		// transition's effects, or says to select one: never a step the
		// cursor is not drawn on ([4] focused).
		if fw.flowShown && fw.focus == focusMain {
			if r := m.stepRowAt(); r == nil || r.step == nil {
				return m.say("Select a step: e edits it (n adds one)")
			}
			return m.editStep()
		}
		return m.fwEffects()
	case "F":
		return m.addFailure()
	case "E":
		return m.fwEditor()
	case "y":
		return m.copyRef(m.fwRef())
	}
	return nil
}

// flowsMainKey handles the keys of the main pane's view; ok is false for
// the keys it leaves to the workspace.
func (m *Model) flowsMainKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	fw := &m.fw
	s := k.String()
	if fw.flowShown {
		switch s {
		case "enter":
			return m.editStep(), true
		case "d":
			return m.deleteStepRow(), true
		}
		return nil, false
	}
	switch fw.tab {
	case mtDiagram, mtTable:
		switch s {
		case "left", "right":
			d := 8
			if s == "left" {
				d = -8
			}
			fw.hoff, fw.follow = max(fw.hoff+d, 0), false
			return nil, true
		}
	case mtSimulate:
		switch s {
		case "enter", "n":
			return m.simNext(), true
		case "E":
			return m.simObjectPayload(), true
		case "backspace":
			return m.simBack(), true
		}
	case mtAnalysis:
		if s == "enter" {
			return m.analysisJump(), true
		}
	}
	return nil, false
}

// fwRef is the focused element's reference, as the CLI takes it.
func (m *Model) fwRef() string {
	fw := &m.fw
	if fw.flowShown || fw.focus == fFlows {
		f := m.fwFlow()
		if f == nil {
			return ""
		}
		if r := m.stepRowAt(); r != nil && r.step != nil && fw.focus == focusMain {
			return f.ref() + "/" + r.step.Command
		}
		return f.ref()
	}
	e := m.fwMachine()
	if e == nil {
		return ""
	}
	t := e.target()
	switch m.fwList() {
	case fStates:
		if s := m.fwState(); s != nil {
			return t.stateRef(s.Name)
		}
	case fTransitions:
		if tr := m.fwTransition(); tr != nil {
			return t.trRef(tr)
		}
	}
	return t.ref()
}

// fwList is the list whose element the verbs act on, and that the main
// pane highlights: the focused panel; in the main pane's Diagram and Table,
// the state under its cursor (or, until j/k moves it, [3]'s transition
// when it was focused from [3]); in the other tabs, the last panel
// focused.
func (m *Model) fwList() int {
	fw := &m.fw
	switch {
	case fw.focus != focusMain:
		return fw.focus
	case !fw.flowShown && (fw.tab == mtDiagram || fw.tab == mtTable):
		if fw.onTr {
			return fTransitions
		}
		return fStates
	}
	return fw.last
}

// fwNew is n: a state or a transition of the focused machine (by the
// panel), or a step of the focused flow.
func (m *Model) fwNew() tea.Cmd {
	if m.fw.flowShown || m.fw.focus == fFlows {
		return m.newStep()
	}
	t, ok := m.fwTarget()
	if !ok {
		return m.say("No lifecycle yet: in Domain, f on an aggregate with a status field, then n, adds one")
	}
	if m.fwList() == fTransitions {
		return m.transitionForm(t, "", "flows", m.fwSelect(), false)
	}
	return m.stateForm(t, "flows", m.fwSelect())
}

// fwAddFrom is a: a transition from the focused state.
func (m *Model) fwAddFrom() tea.Cmd {
	t, ok := m.fwTarget()
	s := m.fwState()
	if !ok || s == nil {
		return m.say("Select a state: a adds a transition from it")
	}
	return m.transitionForm(t, s.Name, "flows", m.fwSelect(), true)
}

// fwGuard is c: the guard editor of the focused transition.
func (m *Model) fwGuard() tea.Cmd {
	t, ok := m.fwTarget()
	tr := m.fwTransition()
	if !ok || tr == nil || m.fw.flowShown || m.fwList() != fTransitions {
		return m.say("Select a transition ([3]): c edits its guard")
	}
	return m.guardForm(t, tr, "flows", m.fwSelect())
}

// fwEffects is e: the effects editor of the focused transition.
func (m *Model) fwEffects() tea.Cmd {
	t, ok := m.fwTarget()
	tr := m.fwTransition()
	if !ok || tr == nil || m.fwList() != fTransitions {
		return m.say("Select a transition ([3]): e edits its effects, c its guard; r renames a state; E opens the file (Source tab)")
	}
	return m.effectsForm(t, tr, "flows", m.fwSelect())
}

// fwMark is I and T on the focused state.
func (m *Model) fwMark(initial bool) tea.Cmd {
	t, ok := m.fwTarget()
	s := m.fwState()
	if !ok || s == nil || m.fw.flowShown {
		return m.say("Select a state ([2]): I marks it initial, T terminal")
	}
	return m.markState(t, s, initial)
}

// fwDelete is d: the element fwList names (the focused state, transition,
// machine or flow; in the main pane's Diagram and Table the highlighted
// state, or in the swimlane the step or failure under the cursor), after
// the confirm.
func (m *Model) fwDelete() tea.Cmd {
	t, ok := m.fwTarget()
	switch m.fwList() {
	case fStates:
		if s := m.fwState(); ok && s != nil {
			return m.removeState(t, s)
		}
	case fTransitions:
		if tr := m.fwTransition(); ok && tr != nil {
			return m.removeTransition(t, tr)
		}
	case fFlows:
		if f := m.fwFlow(); f != nil {
			ref, n := f.ref(), 0
			for _, s := range f.f.Steps {
				n += len(s.Failures)
			}
			// Failure paths, instances and interruptions are values of the
			// flow (no element, so not in rm's also_refs): counted here.
			return confirmRemove(m, "flow "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "flow", DryRun: true}, core.RmIn{Ref: ref, Kind: "flow", Yes: true},
				plainCount(n, "failure path"), plainCount(len(f.f.Instances), "instance"), plainCount(len(f.f.Interruptions), "interruption"))
		}
	case fMachines:
		if ok {
			ref := t.ref()
			return confirmRemove(m, "machine "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "machine", DryRun: true}, core.RmIn{Ref: ref, Kind: "machine", Yes: true})
		}
	}
	return m.say("Select a state, transition, flow or step to delete it")
}

// fwRename is r: the focused state (or, in the swimlane, step).
func (m *Model) fwRename() tea.Cmd {
	if m.fw.flowShown {
		return m.renameStep()
	}
	t, ok := m.fwTarget()
	s := m.fwState()
	if !ok || s == nil || m.fwList() != fStates {
		return m.say("Select a state ([2]): r renames it")
	}
	return m.renameStateForm(t, s, "flows", m.fwSelect())
}

// fwEditor is E: the machine's object file in $EDITOR (the Source tab
// shows it).
func (m *Model) fwEditor() tea.Cmd {
	e := m.fwMachine()
	if e == nil || m.fw.flowShown {
		return m.say("E opens a machine's file: select one, Source tab")
	}
	d, ok := m.details[kindObject+":"+objRef(e.c, e.o)]
	if !ok || d.object == nil {
		return m.say("Loading the file" + m.g.ellipsis + " press E again")
	}
	return m.runEditor(m.o.EditFile(filepath.Join(m.o.Dir, filepath.FromSlash(d.object.File)), 0), nil, nil)
}

// fwToDomain is o on a machine, state or transition: its object in
// Domain, on the Lifecycle tab's row; esc there comes back.
func (m *Model) fwToDomain() tea.Cmd {
	e := m.fwMachine()
	if m.fw.flowShown || m.fw.focus == fFlows {
		return m.say("A flow has no page in Domain: enter shows its steps here")
	}
	if e == nil {
		return m.say("No machine to go to")
	}
	m.lcCur.row, m.lcCur.key = 0, ""
	switch m.fwList() {
	case fStates:
		if s := m.fwState(); s != nil {
			m.lcCur.key = "s:" + e.mach.Name + "/" + s.Name
		}
	case fTransitions:
		if t := m.fwTransition(); t != nil {
			m.lcCur.key = "t:" + e.mach.Name + "/" + trKey(t)
		}
	}
	m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Lifecycle")
	m.selectTarget(target{ctx: e.c, obj: e.o})
	return m.detailCmd(m.selKey())
}

// openFlows is Domain's f on an object with a lifecycle: Flows, with that
// machine focused (and the state or transition under the Lifecycle
// cursor); esc in a panel comes back (h and left do not leave Flows).
func (m *Model) openFlows(c *model.DocContext, o *model.DocObject, mach *model.DocMachine, state, tr string) {
	fw := &m.fw
	m.backWS, m.ws, m.jumping = wsDomain, wsFlows, true
	fw.cur[fMachines].key = machEntry{c, o, mach}.sel()
	if i := find(m.fwItems(fMachines), fw.cur[fMachines].key); i >= 0 && i != fw.cur[fMachines].row {
		fw.cur[fMachines].row = i
		m.fwMachineChanged()
	}
	p := fMachines
	switch {
	case state != "":
		fw.cur[fStates].key, p = selection{name: state}, fStates
		if i := find(m.fwItems(fStates), fw.cur[fStates].key); i >= 0 {
			fw.cur[fStates].row = i
		}
	case tr != "":
		fw.cur[fTransitions].key, p = selection{name: tr}, fTransitions
		if i := find(m.fwItems(fTransitions), fw.cur[fTransitions].key); i >= 0 {
			fw.cur[fTransitions].row = i
		}
	}
	fw.flowShown, fw.tab = false, mtDiagram
	m.fwFocus(p)
	m.syncFlows()
}

// lifecycleToFlows is Domain's f: the selected object's machine in Flows
// (the one under the Lifecycle cursor). An object without one opens the
// Lifecycle tab, where n adds it.
func (m *Model) lifecycleToFlows() tea.Cmd {
	if m.selKind() != kindObject {
		return m.say("Select an object to open its lifecycle in Flows")
	}
	c, o := m.selObject()
	if len(o.Machines) == 0 {
		m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Lifecycle")
		m.focus, m.scroll = focusMain, 0
		return m.say("No lifecycle yet: n adds one here; then f opens it in Flows")
	}
	mach, state, tr := o.Machines[0], "", ""
	if m.inTab("Lifecycle") {
		if rows := m.lcRows(); m.lcCur.row < len(rows) && rows[m.lcCur.row].mach != nil {
			r := rows[m.lcCur.row]
			mach = r.mach
			switch r.kind {
			case lcState:
				state = r.state.Name
			case lcTransition:
				tr = trKey(r.tr)
			}
		}
	}
	m.openFlows(c, o, mach, state, tr)
	return nil
}

// fwProblems are validate's problems about a machine, its states and its
// transitions (by URI, or by the location's element when there is none).
func (m *Model) fwProblems(e machEntry) []contract.Problem {
	frags := map[string]bool{}
	if f := fragment(e.mach.Meta); f != "" {
		frags[f] = true
	}
	for _, s := range e.mach.States {
		if f := fragment(s.Meta); f != "" {
			frags[f] = true
		}
	}
	for _, t := range e.mach.Transitions {
		if f := fragment(t.Meta); f != "" {
			frags[f] = true
		}
	}
	label := "(" + e.o.Name + "#" + e.mach.Name
	var errs, warns []contract.Problem
	for _, p := range m.snap.problems {
		if !frags[model.Fragment(p.URI)] && (p.URI != "" || !strings.Contains(p.Location, label+")") && !strings.Contains(p.Location, label+"/")) {
			continue
		}
		switch p.Severity {
		case contract.SeverityError:
			errs = append(errs, p)
		case contract.SeverityWarning:
			warns = append(warns, p)
		}
	}
	return append(errs, warns...)
}

// fwWants loads what the shown tab needs: the analysis, or the object's
// source.
func (m *Model) fwWants() tea.Cmd {
	fw := &m.fw
	e := m.fwMachine()
	if e == nil || fw.flowShown {
		return nil
	}
	switch fw.tab {
	case mtAnalysis:
		return m.loadAnalysis(*e)
	case mtSource:
		return m.detailCmd(kindObject + ":" + objRef(e.c, e.o))
	}
	return nil
}

// loadAnalysis runs machine analyze for the machine, once per snapshot.
func (m *Model) loadAnalysis(e machEntry) tea.Cmd {
	an := &m.fw.an
	ref := e.ref()
	if an.busy || (an.mach == ref && an.snap == m.snap.gen) || m.busy > 0 || m.reloadW {
		return nil
	}
	an.busy = true
	snap := m.snap.gen
	return readOp(m, m.ctx, core.MachineAnalyze(), core.MachineAnalyzeIn{Machine: ref}, func(m *Model, res core.Result[core.MachineAnalyzeOut], err error, _ string) tea.Cmd {
		an := &m.fw.an
		an.busy = false
		if an.mach != ref {
			an.row = 0
		}
		an.mach, an.snap = ref, snap
		if err != nil {
			an.out, an.probs, an.err = nil, nil, contract.ProblemsOf(err)
			return nil
		}
		out := res.Data
		an.out, an.probs, an.err = &out, res.Problems, nil
		an.row = min(an.row, max(len(an.probs)-1, 0))
		return nil
	})
}

// analysisShown is the analysis of the focused machine, if loaded.
func (m *Model) analysisShown() *analysisRun {
	e := m.fwMachine()
	if e == nil || m.fw.an.mach != e.ref() || (m.fw.an.out == nil && m.fw.an.err == nil) {
		return nil
	}
	return &m.fw.an
}

// analysisJump is enter on a finding: its state or transition, focused in
// [2] or [3].
func (m *Model) analysisJump() tea.Cmd {
	an := m.analysisShown()
	if an == nil || an.row >= len(an.probs) {
		return m.say("No finding to go to")
	}
	p := an.probs[an.row]
	frag := model.Fragment(p.URI)
	elem := ""
	if i := strings.LastIndexByte(p.Location, '('); i >= 0 && strings.HasSuffix(p.Location, ")") {
		elem = p.Location[i+1 : len(p.Location)-1]
	}
	_, after, _ := strings.Cut(elem, "/")
	fw := &m.fw
	for i, t := range m.fwTransitions() {
		if (frag != "" && fragment(t.Meta) == frag) || (frag == "" && after != "" && trKey(t) == after) {
			fw.cur[fTransitions].row = i
			m.fwFocus(fTransitions)
			m.syncFlows()
			return nil
		}
	}
	for i, s := range m.fwStates() {
		if (frag != "" && fragment(s.Meta) == frag) || (frag == "" && after != "" && s.Name == after) {
			fw.cur[fStates].row = i
			m.fwFocus(fStates)
			m.syncFlows()
			return nil
		}
	}
	return m.say("This finding is about the machine itself")
}
