//go:build !js

package tui

// The lifecycle editor: the verbs on a state machine that the Domain
// object's Lifecycle tab and the Flows workspace share. Each takes the
// machine it acts on (machTarget), the row an inline sentence form is drawn
// in place of, and where to put the cursor after the write (lcSelect), so
// both views run the same forms, the same core operations and log the same
// command lines: one implementation, two places to reach it.

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// machTarget is the machine an editing verb acts on: its context, object
// and machine, from the snapshot.
type machTarget struct {
	c    *model.DocContext
	o    *model.DocObject
	mach *model.DocMachine
}

func (t machTarget) obj() string                          { return objRef(t.c, t.o) }
func (t machTarget) ref() string                          { return t.obj() + "#" + t.mach.Name }
func (t machTarget) stateRef(name string) string          { return t.ref() + "/" + name }
func (t machTarget) trRef(tr *model.DocTransition) string { return t.ref() + "/" + trKey(tr) }

// lcSelect puts the cursor of the view a verb came from on the state or
// transition the write made or changed, by name, through the reload.
type lcSelect struct {
	state      func(m *Model, name string)
	transition func(m *Model, key string)
}

// stateForm opens the inline form that adds a state to t's machine. The
// first state is initial by default.
func (m *Model) stateForm(t machTarget, at string, sel lcSelect) tea.Cmd {
	mref := t.ref()
	initial := !slices.ContainsFunc(t.mach.States, func(s *model.DocState) bool { return deref(s.Initial) })
	m.form = &form{create: true, row: true, sentence: true, at: at, title: "New state of " + mref,
		fields: []*formField{{label: "State"}, {label: "initial", toggle: true, on: initial}, {label: "terminal", toggle: true}},
		hint:   "tab next " + m.g.dot + " space toggles " + m.g.dot + " enter add " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.MachineStateAddIn{Machine: mref, Name: v[0], Initial: v[1] == "true", Terminal: v[2] == "true"}
			return runOp(m, core.MachineStateAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added state "+v[0], func(m *Model) { sel.state(m, v[0]) }),
				fail: formFail,
			})
		}}
	return nil
}

// transitionForm opens the transition form of t's machine, the brief's
// sentence: From [state] → To [state] on [event] if [guard]. Its defaults
// never depend on which transition the cursor is on, so the same keys
// always add the same transition: From is from (the focused state), else
// the machine's initial state; To is empty until chosen; on is a picker
// over the context's events whose "+ create new event" row must be chosen
// explicitly; if is a CEL guard, type-checked as it is typed.
//
// From a's "add a transition from the focused state" (toFirst), the form
// starts on To, since From is chosen.
func (m *Model) transitionForm(t machTarget, from, at string, sel lcSelect, toFirst bool) tea.Cmd {
	if len(t.mach.States) == 0 {
		return m.say("Add the lifecycle's states first: n on the add-a-state row")
	}
	mref := t.ref()
	var states []string
	initial := ""
	for _, s := range t.mach.States {
		states = append(states, s.Name)
		if initial == "" && deref(s.Initial) {
			initial = s.Name
		}
	}
	if from == "" || !slices.Contains(states, from) {
		from = initial
	}
	if from == "" {
		from = states[0]
	}
	to := choiceField(m.g.arrow+" To", states, "")
	to.choice, to.unset = -1, true
	on := &formField{label: "on", choices: m.eventChoices(t.c, t.mach), choice: -1, create: "event"}
	guard := &formField{label: "if", tokens: true, check: &exprCheck{object: t.obj(), event: func(f *form) string { return f.fields[2].value() }, newEvent: true}}
	guard.complete = func(text string) []string {
		if m.form == nil {
			return nil
		}
		return m.guardScope(t, m.form.fields[2].value()).complete(text)
	}
	m.form = &form{create: true, row: true, sentence: true, at: at, title: "New transition of " + mref,
		fields: []*formField{choiceField("From", states, from), to, on, guard},
		hint:   "on: an event of " + t.c.Name + " (" + m.g.updown + " picks; + create new makes one) " + m.g.dot + " if: an optional CEL guard " + m.g.dot + " enter add " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			// core's event rule, inline before sending (a name that is not
			// one, a non-event, an unknown context), with core's message.
			if err := m.checkEvent(t.c, v[2]); err != nil {
				m.form.busy, m.form.err, m.form.cur = false, contract.ProblemsOf(err)[0].Message, 2
				return nil
			}
			in := core.MachineTransitionAddIn{Machine: mref, From: v[0], To: v[1], Event: v[2], Guard: v[3]}
			return runOp(m, core.MachineTransitionAdd(), in, opSpec[core.EditOut]{
				then: func(m *Model, out core.EditOut) tea.Cmd {
					// The transition as core named it (an own-context
					// Context.Event is stored bare).
					key := v[0] + ":" + v[2] + ":" + v[1]
					if i := strings.LastIndexByte(out.Element, '/'); i >= 0 {
						key = out.Element[i+1:]
					}
					ev := v[2]
					if p := strings.SplitN(key, ":", 3); len(p) == 3 {
						ev = p[1]
					}
					m.recentEvents = append([]string{ev}, slices.DeleteFunc(m.recentEvents, func(e string) bool { return e == ev })...)
					if len(m.recentEvents) > 8 {
						m.recentEvents = m.recentEvents[:8]
					}
					return m.edited("Added "+v[0]+" "+m.g.arrow+" "+v[1]+" on "+ev, func(m *Model) { sel.transition(m, key) })(m, out)
				},
				fail: formFail,
			})
		}}
	if toFirst {
		m.form.cur = 1
	}
	return nil
}

// guardForm opens the guard editor of a transition: one CEL expression,
// type-checked against the object and the event's payload on each pause
// in typing (rule check), its problem shown under it as it is typed.
// Saving is machine transition edit --guard; an empty guard clears it.
func (m *Model) guardForm(t machTarget, tr *model.DocTransition, at string, sel lcSelect) tea.Cmd {
	ref, key, was := t.trRef(tr), trKey(tr), deref(tr.Guard)
	ev := tr.Event
	f := &formField{label: m.g.guard + " if", in: newInput(was), tokens: true, check: &exprCheck{object: t.obj(), event: func(*form) string { return ev }}}
	f.complete = func(text string) []string { return m.guardScope(t, ev).complete(text) }
	m.form = &form{row: true, sentence: true, anyChange: true, at: at, title: "Guard of " + ref, fields: []*formField{f},
		hint: "a CEL condition over the fields, self and event (the " + oneLine(ev) + " payload); empty clears " + m.g.dot + " enter save " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == was {
				m.closeFormNow()
				return m.say("The guard is unchanged")
			}
			in := core.MachineTransitionEditIn{Transition: ref, Guard: &v[0]}
			msg := "Guard of " + key + " saved"
			if v[0] == "" {
				msg = "Guard of " + key + " cleared"
			}
			return runOp(m, core.MachineTransitionEdit(), in, opSpec[core.EditOut]{
				then: m.edited(msg, func(m *Model) { sel.transition(m, key) }),
				fail: formFail,
			})
		}}
	// The current guard is checked at once: its problem shows before any
	// typing.
	f.check.seq++
	return m.startExprCheck(m.form, f)
}

// effectsForm opens the effects editor of a transition: a row per effect,
// field = CEL expression, each type-checked as a value of its field (rule
// check --field, with the transition's event) on each pause in typing,
// its result under it; then add rows, each a picker over the fields an
// effect can set (not an identity, not any machine's status field, not
// one already set) and its expression: filling the last add row adds
// another, so several effects are added at one opening. Emptying an
// expression removes its effect. A key that is not a field name (written
// by hand: validate reports it) is a read-only row, never sent.
//
// Saving is one machine transition edit (one log line, one undo step),
// as the save picker above the rows says (there when it has effects):
//   - edit: an --effect per change (FIELD=EXPR, FIELD= to remove);
//     nothing changed writes nothing;
//   - rewrite: --effects-clear, then the rows kept (each sendable row
//     not emptied) and the new ones. It is the only save, with clear all,
//     of a transition that core refuses to edit otherwise: more than
//     model.MaxEffects effects (only the first rows are listed; the rest
//     go) or a key that is not a field name;
//   - clear all: --effects-clear, then the new rows only.
//
// The save is refused, inline, when the transition's effects are no
// longer those the form opened with (in the snapshot, and again under the
// write lock: effectsGuarded).
func (m *Model) effectsForm(t machTarget, tr *model.DocTransition, at string, sel lcSelect) tea.Cmd {
	ed := newEffectsEd(m, t, tr)
	if len(ed.rows) == 0 && len(ed.free) == 0 {
		return m.say(t.o.Name + " has no field an effect can set (identities and status fields are not set by effects)")
	}
	fields := ed.fields(m)
	cur := 0
	if ed.mode != nil {
		cur = 1
	}
	for cur < len(fields)-1 && fields[cur].readOnly {
		cur++
	}
	m.form = &form{anyChange: true, checkInline: true, at: at, title: "Effects of " + ed.ref, fields: fields, cur: cur,
		note:   func([]string) string { return ed.note() },
		hint:   "empty removes one " + m.g.dot + " filling the add row adds another " + m.g.dot + " tab move " + m.g.dot + " enter on the last filled row saves " + m.g.dot + " esc cancel",
		submit: func(m *Model, _ []string) tea.Cmd { return ed.save(m, sel) },
		saveAt: ed.saveAt,
		grow:   ed.grow,
	}
	// The current effects are checked at once: their problems show before
	// any typing.
	var cmds []tea.Cmd
	for _, r := range ed.rows {
		if r.fl.check == nil {
			continue
		}
		if len(cmds) == maxOpenChecks {
			break
		}
		r.fl.check.seq++
		cmds = append(cmds, m.startExprCheck(m.form, r.fl))
	}
	return tea.Batch(cmds...)
}

// effectsEd is an open effects editor: the transition as it opened, its
// rows and add rows.
type effectsEd struct {
	t             machTarget
	ref, key, ev  string
	was           map[string]string
	over, blocked bool     // past the cap; core refuses an edit row by row
	writable      []string // the fields an effect can set
	free          []string // those not set yet
	mode          *formField
	rows          []effRow
	adds          []effAdd
	exprField     func(label, val string, field func(*form) string, fixed bool) *formField
}

// effRow is a row of an effect the transition has.
type effRow struct {
	name string
	fl   *formField
	was  string // the row's value when the form opened, as the form reads it
}

// effAdd is an add row: the field's picker and its expression.
type effAdd struct{ pick, expr *formField }

func newEffectsEd(m *Model, t machTarget, tr *model.DocTransition) *effectsEd {
	ed := &effectsEd{t: t, ref: t.trRef(tr), key: trKey(tr), ev: tr.Event, was: maps.Clone(tr.Effects), writable: effectTargets(t.o)}
	names := slices.Sorted(maps.Keys(ed.was))
	ed.over = len(names) > model.MaxEffects
	ed.blocked = ed.over || slices.ContainsFunc(names, func(n string) bool { return !model.IsIdentifier(n) })
	if ed.over {
		// Hand-written past the cap (validate says so): the first rows
		// only; a rewrite keeps at most these.
		names = names[:model.MaxEffects]
	}
	ed.free = slices.DeleteFunc(slices.Clone(ed.writable), func(n string) bool { _, ok := ed.was[n]; return ok })
	ev := ed.ev
	complete := func(text string) []string { return m.guardScope(t, ev).complete(text) }
	ed.exprField = func(label, val string, field func(*form) string, fixed bool) *formField {
		fl := &formField{label: label, in: newInput(val), tokens: true,
			check: &exprCheck{object: t.obj(), event: func(*form) string { return ev }, field: field, fixed: fixed}}
		fl.complete = complete
		return fl
	}
	for _, n := range names {
		label := truncRight(oneLine(effectKey(n)), 24, m.g.ellipsis) + " ="
		var fl *formField
		if model.IsIdentifier(n) {
			fl = ed.exprField(label, ed.was[n], func(*form) string { return n }, true)
		} else {
			// Not a field name: FIELD=… with it would be another command
			// (an = inside, spaces round it, nothing at all).
			fl = &formField{label: label, in: newInput(oneLine(ed.was[n])), readOnly: true}
		}
		// A row is a change only when it differs from what it read as it
		// opened (an expression written with spaces round it, or none, is
		// not sent again untouched).
		ed.rows = append(ed.rows, effRow{n, fl, fl.value()})
	}
	return ed
}

// fields are the form's fields as it opens: the save picker (when the
// transition has effects), a row per effect, an add row.
func (ed *effectsEd) fields(m *Model) []*formField {
	var out []*formField
	if len(ed.was) > 0 {
		choices := []string{effEdit, effClear}
		if ed.blocked {
			choices = []string{effRewrite, effClear}
		}
		ed.mode = choiceField("save", choices, choices[0])
		out = append(out, ed.mode)
	}
	for _, r := range ed.rows {
		out = append(out, r.fl)
	}
	return append(out, ed.newAdd()...)
}

// newAdd is another add row, while the cap leaves room and a field is
// left to pick (those picked in other add rows are not offered).
func (ed *effectsEd) newAdd() []*formField {
	taken := map[string]bool{}
	for _, a := range ed.adds {
		taken[a.pick.value()] = true
	}
	choices := []string{noneChoice}
	for _, n := range ed.free {
		if !taken[n] {
			choices = append(choices, n)
		}
	}
	if len(choices) == 1 || len(ed.adds) >= model.MaxEffects-len(ed.was) {
		return nil
	}
	pick := choiceField("+ set", choices, noneChoice)
	pick.optional = true
	a := effAdd{pick, ed.exprField("  =", "", func(*form) string { return pick.value() }, false)}
	ed.adds = append(ed.adds, a)
	return []*formField{a.pick, a.expr}
}

// grow adds an add row once the last is filled.
func (ed *effectsEd) grow(f *form) {
	if n := len(ed.adds); n > 0 && ed.adds[n-1].pick.value() != "" && ed.adds[n-1].expr.value() != "" {
		f.fields = append(f.fields, ed.newAdd()...)
	}
}

// saveAt: enter saves from the last filled row, since what follows is
// the empty add row.
func (ed *effectsEd) saveAt(f *form) bool {
	if len(ed.adds) == 0 {
		return false
	}
	a := ed.adds[len(ed.adds)-1]
	at := slices.Index(f.fields, a.pick)
	return at >= 0 && a.pick.value() == "" && a.expr.value() == "" && f.cur >= at-1
}

// modeIs reports whether the save picker says mode.
func (ed *effectsEd) modeIs(mode string) bool { return ed.mode != nil && ed.mode.value() == mode }

// kept are the rows a rewrite sends: a field name an effect can set, not
// emptied.
func (ed *effectsEd) kept() []string {
	var out []string
	for _, r := range ed.rows {
		if v := r.fl.value(); !r.fl.readOnly && v != "" && slices.Contains(ed.writable, r.name) {
			out = append(out, r.name+"="+v)
		}
	}
	return out
}

// added are the filled add rows as --effect arguments, or why they cannot
// be sent and the field to focus.
func (ed *effectsEd) added(f *form) ([]string, string, int) {
	var out []string
	seen := map[string]bool{}
	for _, a := range ed.adds {
		fl, e := a.pick.value(), a.expr.value()
		i := slices.Index(f.fields, a.pick)
		switch {
		case fl == "" && e != "":
			return nil, "choose the field this effect sets", i
		case fl != "" && e == "":
			return nil, "give the expression that sets " + oneLine(fl), i + 1
		case fl != "" && seen[fl]:
			return nil, oneLine(fl) + " is set by two rows: change or empty one", i
		case fl != "":
			seen[fl] = true
			out = append(out, fl+"="+e)
		}
	}
	return out, "", 0
}

// note is the line under the rows: what the save does.
func (ed *effectsEd) note() string {
	switch {
	case ed.modeIs(effClear):
		return "clear all: saving removes every effect (then sets new rows)"
	case ed.modeIs(effRewrite):
		k := len(ed.kept())
		why := "a key is not a field name"
		if ed.over {
			why = strconv.Itoa(len(ed.was)) + " effects, over " + strconv.Itoa(model.MaxEffects)
		}
		return why + ": saving keeps " + plainCount(k, "row") + ", drops " + strconv.Itoa(len(ed.was)-k)
	}
	return "CEL values read before it fires: the fields, self and event (the " + oneLine(ed.ev) + " payload)"
}

// save is the form's submit: the stale rule, then one machine transition
// edit as the save picker says.
func (ed *effectsEd) save(m *Model, sel lcSelect) tea.Cmd {
	f := m.form
	fail := func(msg string, at int) tea.Cmd {
		f.busy, f.err, f.cur = false, msg, at
		return nil
	}
	// The effects the form opened with must still be the transition's: a
	// save over others would mix two edits.
	now := m.snapTransition(ed.t, ed.key)
	if now == nil {
		return fail("the transition "+oneLine(ed.key)+" is gone since the form opened; nothing was written: esc", f.cur)
	}
	if !maps.Equal(now.Effects, ed.was) {
		return fail(staleEffects(ed.key, now.Effects, m.g.ellipsis), f.cur)
	}
	added, msg, i := ed.added(f)
	if msg != "" {
		return fail(msg, i)
	}
	in := core.MachineTransitionEditIn{Transition: ed.ref}
	done := "Effects of " + ed.key + " saved"
	switch {
	case ed.modeIs(effClear):
		in.EffectsClear, in.Effect = true, added
		done = "Effects of " + ed.key + " cleared"
		if len(added) > 0 {
			done = "Effects of " + ed.key + " replaced"
		}
	case ed.modeIs(effRewrite):
		in.EffectsClear, in.Effect = true, append(ed.kept(), added...)
	default:
		for _, r := range ed.rows {
			if v := r.fl.value(); !r.fl.readOnly && v != r.was {
				in.Effect = append(in.Effect, r.name+"="+v) // name= removes it
			}
		}
		in.Effect = append(in.Effect, added...)
		if len(in.Effect) == 0 {
			m.closeFormNow()
			return m.say("The effects are unchanged")
		}
	}
	key := ed.key
	return runOp(m, effectsGuarded(core.MachineTransitionEdit(), ed.t.ref(), key, ed.was, m.g.ellipsis), in, opSpec[core.EditOut]{
		then: m.edited(done, func(m *Model) { sel.transition(m, key) }),
		fail: formFail,
	})
}

// The effects editor's saves (its save picker).
const (
	effEdit    = "edit"
	effRewrite = "rewrite"
	effClear   = "clear all"
)

// effectKey is an effect's key as a row names it: a field name as it is,
// anything else quoted (an empty key shows as "").
func effectKey(n string) string {
	if model.IsIdentifier(n) {
		return n
	}
	return strconv.Quote(n)
}

// snapTransition is t's transition key in the current snapshot, found by
// name (the snapshot t came from may have been replaced since).
func (m *Model) snapTransition(t machTarget, key string) *model.DocTransition {
	for _, c := range m.snap.doc.Contexts {
		if c.Name != t.c.Name {
			continue
		}
		for _, o := range c.Objects {
			if o.Name != t.o.Name {
				continue
			}
			for _, mc := range o.Machines {
				if mc.Name != t.mach.Name {
					continue
				}
				for _, tr := range mc.Transitions {
					if trKey(tr) == key {
						return tr
					}
				}
			}
		}
	}
	return nil
}

// staleEffects says a transition's effects changed since the form opened,
// naming what they are now (at most a few, cut).
func staleEffects(key string, now map[string]string, ell string) string {
	list := "none"
	if len(now) > 0 {
		var parts []string
		names := slices.Sorted(maps.Keys(now))
		for i, n := range names {
			if i == maxSpanEffects {
				parts = append(parts, "+"+strconv.Itoa(len(names)-i)+" more")
				break
			}
			parts = append(parts, truncRight(oneLine(effectKey(n)), 24, ell)+" = "+truncRight(oneLine(now[n]), 40, ell))
		}
		list = strings.Join(parts, "; ")
	}
	return "the effects of " + oneLine(key) + " changed since the form opened; now: " + list + ". Nothing was written: esc, then e again"
}

// effectsGuarded refuses the effects editor's save, under the write lock,
// when the transition's effects are no longer was (machine show of mach),
// so a save never lands on effects changed on disk since the form opened.
func effectsGuarded(op core.Op[core.MachineTransitionEditIn, core.EditOut], mach, key string, was map[string]string, ell string) core.Op[core.MachineTransitionEditIn, core.EditOut] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in core.MachineTransitionEditIn) (core.Result[core.EditOut], error) {
		show, err := core.MachineShow().Run(ctx, d, core.MachineShowIn{Machine: mach})
		if err != nil {
			return core.Result[core.EditOut]{}, err
		}
		i := slices.IndexFunc(show.Data.Transitions, func(tv core.TransitionView) bool { return tv.Transition == key })
		if i < 0 {
			return core.Result[core.EditOut]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown,
				"the transition "+oneLine(key)+" is gone since the form opened; nothing was written", "")
		}
		now := map[string]string{}
		for _, e := range show.Data.Transitions[i].Effects {
			now[e.Field] = e.Expression
		}
		if !maps.Equal(now, was) {
			return core.Result[core.EditOut]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown, staleEffects(key, now, ell), "")
		}
		return run(ctx, d, in)
	}
	return op
}

// maxOpenChecks is how many of a transition's effects the effects editor
// checks as it opens (the rest are checked when edited).
const maxOpenChecks = 16

// effectTargets are the fields of o an effect can set, in field order:
// not an identity, not the status field of any of its machines.
func effectTargets(o *model.DocObject) []string {
	status := map[string]bool{}
	for _, mc := range o.Machines {
		status[deref(mc.Field)] = true
	}
	var out []string
	for _, f := range o.Fields {
		if !deref(f.Identity) && !status[f.Name] {
			out = append(out, f.Name)
		}
	}
	return out
}

// isEffectProblem reports whether p is about one effect of a transition.
func isEffectProblem(p contract.Problem) bool { return strings.HasPrefix(p.Field, "effects/") }

// effectProblems are the problems among ps on an effect (Problem.Field
// effects/<field>), by field.
func effectProblems(ps []contract.Problem) map[string][]contract.Problem {
	out := map[string][]contract.Problem{}
	for _, p := range ps {
		if f, ok := strings.CutPrefix(p.Field, "effects/"); ok {
			out[f] = append(out[f], p)
		}
	}
	return out
}

// guardScope is the expression scope of a guard of t's machine on event
// ev: the object's fields, self and the event's payload as event.
func (m *Model) guardScope(t machTarget, ev string) exprScope {
	sc := m.ruleScope(t.c, t.o)
	sc.guard = true
	ctx, name, ok := strings.Cut(ev, ".")
	if !ok {
		ctx, name = "", ev
	}
	sc.event, _ = docObject(&m.snap.doc, t.c, ctx, name)
	return sc
}

// renameStateForm opens the rename of a state (rename --kind state):
// transitions that name it follow.
func (m *Model) renameStateForm(t machTarget, s *model.DocState, at string, sel lcSelect) tea.Cmd {
	ref := t.stateRef(s.Name)
	m.form = &form{row: true, sentence: true, anyChange: true, at: at, title: "Rename state " + ref,
		fields: []*formField{textField("Rename "+s.Name+" to", s.Name)},
		hint:   "transitions that name it follow " + m.g.dot + " enter rename " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == s.Name {
				m.closeFormNow()
				return nil
			}
			return runOp(m, core.Rename(), core.RenameIn{Ref: ref, NewName: v[0], Kind: "state"}, opSpec[core.EditOut]{
				then: m.edited("Renamed state "+s.Name+" to "+v[0], func(m *Model) { sel.state(m, v[0]) }),
				fail: formFail,
			})
		}}
	return nil
}

// closeFormNow closes the open form from its own submit (nothing to run).
func (m *Model) closeFormNow() {
	if m.form != nil {
		m.form.busy = false
	}
	m.form = nil
}

// eventChoices are the events a transition of mc can name: those picked
// this session first, then the machine's own (latest first), then the
// context's other event objects.
func (m *Model) eventChoices(c *model.DocContext, mc *model.DocMachine) []string {
	known := map[string]bool{}
	for _, o := range c.Objects {
		if deref(o.Kind) == model.KindEvent {
			known[o.Name] = true
		}
	}
	for _, t := range mc.Transitions {
		known[t.Event] = true
	}
	out := []string{}
	add := func(e string) {
		if e != "" && known[e] && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	for _, e := range m.recentEvents {
		add(e)
	}
	for i := len(mc.Transitions) - 1; i >= 0; i-- {
		add(mc.Transitions[i].Event)
	}
	for _, o := range c.Objects {
		if deref(o.Kind) == model.KindEvent {
			add(o.Name)
		}
	}
	return out
}

// markState flips a state's initial (I) or terminal (T) mark.
func (m *Model) markState(t machTarget, s *model.DocState, initial bool) tea.Cmd {
	in := core.MachineStateEditIn{State: t.stateRef(s.Name)}
	var msg string
	if initial {
		on := !deref(s.Initial)
		in.Initial = boolPtr(on)
		msg = s.Name + " is initial"
		if !on {
			msg = s.Name + " is no longer initial"
		}
	} else {
		on := !deref(s.Terminal)
		in.Terminal = boolPtr(on)
		msg = s.Name + " is terminal"
		if !on {
			msg = s.Name + " is no longer terminal"
		}
	}
	return runOp(m, core.MachineStateEdit(), in, opSpec[core.EditOut]{then: m.edited(msg, nil)})
}

// removeState and removeTransition ask to remove one, after the dry run
// that lists what it would break.
func (m *Model) removeState(t machTarget, s *model.DocState) tea.Cmd {
	ref := t.stateRef(s.Name)
	return confirmRemove(m, "state "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "state", DryRun: true}, core.RmIn{Ref: ref, Kind: "state", Yes: true})
}

func (m *Model) removeTransition(t machTarget, tr *model.DocTransition) tea.Cmd {
	ref := t.trRef(tr)
	return confirmRemove(m, "transition "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "transition", DryRun: true}, core.RmIn{Ref: ref, Kind: "transition", Yes: true})
}

// checkEvent is core's event rule (core.CheckEventName) over the snapshot:
// the event a transition of an object of c would name, created when it is
// a new bare name.
func (m *Model) checkEvent(c *model.DocContext, ev string) error {
	ev = strings.TrimSpace(ev)
	if rest, ok := strings.CutPrefix(ev, c.Name+"."); ok && model.IsIdentifier(rest) {
		ev = rest
	}
	doc := &m.snap.doc
	exists := func(n string) bool {
		return slices.ContainsFunc(doc.Contexts, func(dc *model.DocContext) bool { return dc.Name == n })
	}
	kindOf := func(n string) (string, bool) {
		ctx, name, ok := strings.Cut(n, ".")
		if !ok {
			ctx, name = "", n
		}
		o, _ := docObject(doc, c, ctx, name)
		if o == nil {
			return "", false
		}
		return deref(o.Kind), true
	}
	_, err := core.CheckEventName(ev, c.Name, exists, kindOf, true)
	return err
}
