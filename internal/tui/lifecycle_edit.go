//go:build !js

package tui

// The lifecycle editor: the verbs on a state machine that the Domain
// object's Lifecycle tab and the Flows workspace share. Each takes the
// machine it acts on (machTarget), the row an inline sentence form is drawn
// in place of, and where to put the cursor after the write (lcSelect), so
// both views run the same forms, the same core operations and log the same
// command lines: one implementation, two places to reach it.

import (
	"maps"
	"slices"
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
// its result under it; then a row that adds one, a picker over the fields
// an effect can set (not an identity, not any machine's status field, not
// one already set). Emptying an expression removes its effect. Saving is
// one machine transition edit with an --effect per change (FIELD=EXPR,
// FIELD= to remove), so one log line and one undo step; nothing changed
// writes nothing.
func (m *Model) effectsForm(t machTarget, tr *model.DocTransition, at string, sel lcSelect) tea.Cmd {
	ref, key, ev := t.trRef(tr), trKey(tr), tr.Event
	was := maps.Clone(tr.Effects)
	names := slices.Sorted(maps.Keys(was))
	if len(names) > model.MaxEffects {
		// Hand-written past the cap (validate says so): the first rows
		// only; the others are left as they are.
		names = names[:model.MaxEffects]
	}
	writable := effectTargets(t.o)
	free := slices.DeleteFunc(slices.Clone(writable), func(n string) bool { _, ok := was[n]; return ok })
	if len(names) == 0 && len(free) == 0 {
		return m.say(t.o.Name + " has no field an effect can set (identities and status fields are not set by effects)")
	}
	complete := func(text string) []string { return m.guardScope(t, ev).complete(text) }
	exprField := func(label, val string, field func(*form) string, fixed bool) *formField {
		fl := &formField{label: label, in: newInput(val), tokens: true,
			check: &exprCheck{object: t.obj(), event: func(*form) string { return ev }, field: field, fixed: fixed}}
		fl.complete = complete
		return fl
	}
	var fields []*formField
	for _, n := range names {
		fields = append(fields, exprField(truncRight(oneLine(n), 24, m.g.ellipsis)+" =", was[n], func(*form) string { return n }, true))
	}
	// What each row held when the form opened, as the form reads it: a
	// row is a change only when it differs (an expression written with
	// spaces round it, or none, is not sent again untouched).
	opened := make([]string, len(fields))
	for i, fl := range fields {
		opened[i] = fl.value()
	}
	var pick *formField
	if len(free) > 0 && len(was) < model.MaxEffects {
		pick = choiceField("+ set", append([]string{noneChoice}, free...), noneChoice)
		pick.optional = true
		fields = append(fields, pick, exprField("  =", "", func(*form) string { return pick.value() }, false))
	}
	m.form = &form{anyChange: true, checkInline: true, at: at, title: "Effects of " + ref, fields: fields,
		note: func([]string) string {
			return "CEL values read before it fires: the fields, self and event (the " + ev + " payload)"
		},
		hint: "empty removes one " + m.g.dot + " tab move " + m.g.dot + " enter on the last saves " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			var args []string
			for i, n := range names {
				if v[i] != opened[i] {
					args = append(args, n+"="+v[i]) // n= removes it
				}
			}
			if pick != nil {
				i := len(names)
				f, e := v[i], v[i+1]
				switch {
				case f == "" && e != "":
					m.form.busy, m.form.err, m.form.cur = false, "choose the field this effect sets", i
					return nil
				case f != "" && e == "":
					m.form.busy, m.form.err, m.form.cur = false, "give the expression that sets "+oneLine(f), i+1
					return nil
				case f != "":
					args = append(args, f+"="+e)
				}
			}
			if len(args) == 0 {
				m.closeFormNow()
				return m.say("The effects are unchanged")
			}
			in := core.MachineTransitionEditIn{Transition: ref, Effect: args}
			return runOp(m, core.MachineTransitionEdit(), in, opSpec[core.EditOut]{
				then: m.edited("Effects of "+key+" saved", func(m *Model) { sel.transition(m, key) }),
				fail: formFail,
			})
		}}
	// The current effects are checked at once: their problems show before
	// any typing.
	var cmds []tea.Cmd
	for _, fl := range fields[:min(len(names), maxOpenChecks)] {
		fl.check.seq++
		cmds = append(cmds, m.startExprCheck(m.form, fl))
	}
	return tea.Batch(cmds...)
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
