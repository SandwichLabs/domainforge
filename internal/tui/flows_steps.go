//go:build !js

package tui

// A flow in the main pane: a vertical swimlane, one row per step (actor,
// command, aggregate, resulting event, policy), each failure indented
// under its step, then the add row. The cursor is anchored by identity:
// a step by its command, a failure by its step and its when text (a
// failure has no ID). n adds a step, e (or enter) edits the one under the
// cursor, F adds a failure to it, r renames it, d deletes the step or the
// failure after the usual confirm. The aggregate and event pickers list
// the model's aggregates and events; flow step add never creates an
// object, so they have no "+ create new" row.

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// stepRow is one row of the swimlane: a step, one of its failures, or
// the add row (step nil).
type stepRow struct {
	step *model.DocStep
	fail int // the failure's index, -1 for the step row
}

func (r stepRow) key() string {
	switch {
	case r.step == nil:
		return "+s"
	case r.fail >= 0:
		return "f:" + r.step.Command + "\x00" + r.step.Failures[r.fail].When
	}
	return "s:" + r.step.Command
}

// stepRows lists the focused flow's rows.
func (m *Model) stepRows() []stepRow {
	f := m.fwFlow()
	if f == nil {
		return nil
	}
	var out []stepRow
	for _, s := range f.f.Steps {
		out = append(out, stepRow{step: s, fail: -1})
		for i := range s.Failures {
			out = append(out, stepRow{step: s, fail: i})
		}
	}
	return append(out, stepRow{fail: -1})
}

// syncSteps records the row under the swimlane's cursor.
func (m *Model) syncSteps() { m.fw.stepCur.sync(m.stepKeys()) }

// stepKeys are the swimlane's rows by identity.
func (m *Model) stepKeys() []string {
	rows := m.stepRows()
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = r.key()
	}
	return keys
}

func (m *Model) stepRowAt() *stepRow {
	rows := m.stepRows()
	if i := m.fw.stepCur.row; i >= 0 && i < len(rows) {
		return &rows[i]
	}
	return nil
}

// noneChoice is an optional picker's empty value.
const noneChoice = "(none)"

// objectChoices are the objects of kind a step's picker offers: the flow's
// context's (bare) first, then the others' (Context.Name); cur first when
// it is none of them (a broken reference stays as it is unless changed).
func (m *Model) objectChoices(c *model.DocContext, kind, cur string) []string {
	var own, other []string
	for _, cx := range m.snap.doc.Contexts {
		for _, o := range cx.Objects {
			if deref(o.Kind) != kind {
				continue
			}
			if cx == c {
				own = append(own, o.Name)
			} else {
				other = append(other, cx.Name+"."+o.Name)
			}
		}
	}
	out := append([]string{noneChoice}, append(own, other...)...)
	if cur != "" && !slices.Contains(out, cur) {
		out = append([]string{noneChoice, cur}, out[1:]...)
	}
	return out
}

// instanceChoices are the flow's declared instances, cur first when it
// is none of them (an unknown instance stays as it is unless changed).
func instanceChoices(f *model.DocFlow, cur string) []string {
	out := []string{noneChoice}
	for _, in := range f.Instances {
		out = append(out, in.Name)
	}
	if cur != "" && !slices.Contains(out, cur) {
		out = append([]string{noneChoice, cur}, out[1:]...)
	}
	return out
}

// optionalChoice is a picker that may be left empty.
func optionalChoice(label string, choices []string, cur string) *formField {
	if cur == "" {
		cur = noneChoice
	}
	f := choiceField(label, choices, cur)
	f.optional = true
	return f
}

// stepSelect puts the swimlane's cursor on a row of the flow after a
// write.
func (m *Model) stepSelect(key string) func(m *Model) {
	return func(m *Model) {
		m.fw.stepCur.key, m.fw.flowShown = key, true
	}
}

// newStep opens the form of a new step of the focused flow.
func (m *Model) newStep() tea.Cmd {
	f := m.fwFlow()
	if f == nil {
		return m.say("No flow here: domainforge flow add <Context.Name> adds one")
	}
	ref := f.ref()
	fields := []*formField{
		textField("Command", ""), textField("Actor", ""),
		optionalChoice("Aggregate", m.objectChoices(f.c, model.KindAggregate, ""), ""),
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, ""), ""),
		textField("Policy", ""),
	}
	// A flow that declares instances offers them too (a step names one or
	// an aggregate; core refuses both).
	withInst := len(f.f.Instances) > 0
	hint := "the command names the step; aggregate and event pick objects of the model (type to filter) "
	if withInst {
		fields = slices.Insert(fields, 3, optionalChoice("Instance", instanceChoices(f.f, ""), ""))
		hint = "the command names the step; it is handled by an aggregate or by one of the flow's instances "
	}
	m.form = &form{create: true, title: "New step of " + ref, fields: fields,
		hint: hint + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			inst := ""
			if withInst {
				inst = v[3]
				v = slices.Delete(slices.Clone(v), 3, 4)
			}
			in := core.FlowStepAddIn{Flow: ref, Command: v[0], Actor: v[1], Aggregate: v[2], Instance: inst, Event: v[3], Policy: v[4]}
			return runOp(m, core.FlowStepAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added step "+v[0]+" to "+ref, m.stepSelect("s:"+v[0])),
				fail: formFail,
			})
		}}
	return nil
}

// editStep opens the edit of the step under the swimlane's cursor (the
// add row adds one).
func (m *Model) editStep() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil {
		return nil
	}
	if r.step == nil {
		return m.newStep()
	}
	s := r.step
	ref := f.ref() + "/" + s.Command
	was := []string{deref(s.Actor), deref(s.Aggregate), deref(s.Event), deref(s.Policy), deref(s.Instance)}
	fields := []*formField{
		textField("Actor", was[0]),
		optionalChoice("Aggregate", m.objectChoices(f.c, model.KindAggregate, was[1]), was[1]),
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, was[2]), was[2]),
		textField("Policy", was[3]),
	}
	// The instance picker shows when the flow declares instances or the
	// step names one (even one the flow lacks: it stays unless changed).
	// Each of aggregate and instance is sent only when it changed, so a
	// step that uses an instance never gets an aggregate it was not given
	// (core clears the other when one is set).
	withInst := len(f.f.Instances) > 0 || was[4] != ""
	if withInst {
		fields = slices.Insert(fields, 2, optionalChoice("Instance", instanceChoices(f.f, was[4]), was[4]))
	}
	m.form = &form{anyChange: true, title: "Edit step " + ref, fields: fields, submit: func(m *Model, v []string) tea.Cmd {
		inst := ""
		if withInst {
			inst = v[2]
			v = slices.Delete(slices.Clone(v), 2, 3)
		}
		in := core.FlowStepEditIn{Step: ref, Actor: changed(was[0], v[0]), Aggregate: changed(was[1], v[1]),
			Event: changed(was[2], v[2]), Policy: changed(was[3], v[3])}
		if withInst {
			in.Instance = changed(was[4], inst)
		}
		if in.Actor == nil && in.Aggregate == nil && in.Instance == nil && in.Event == nil && in.Policy == nil {
			m.closeFormNow()
			return m.say("Nothing changed")
		}
		return runOp(m, core.FlowStepEdit(), in, opSpec[core.EditOut]{
			then: m.edited("Updated step "+s.Command, m.stepSelect("s:"+s.Command)),
			fail: formFail,
		})
	}}
	return nil
}

// addFailure opens the form of a failure path of the step under the
// cursor (or of a failure's step).
func (m *Model) addFailure() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil || r.step == nil || !m.fw.flowShown || m.fw.focus != focusMain {
		// Only on a step whose row is drawn selected (the steps focused).
		return m.say("Select a step in the flow (enter on [4]): F adds what can go wrong at it")
	}
	s := r.step
	ref := f.ref() + "/" + s.Command
	m.form = &form{create: true, title: "New failure of " + ref, fields: []*formField{
		textField("When", ""),
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, ""), ""),
		textField("Compensation", ""),
	}, hint: "what goes wrong, the event raised (if any) and how it is put right " + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.FlowFailureAddIn{Step: ref, When: v[0], Event: v[1], Compensation: v[2]}
			return runOp(m, core.FlowFailureAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added a failure to "+s.Command, m.stepSelect("f:"+s.Command+"\x00"+v[0])),
				fail: formFail,
			})
		}}
	return nil
}

// renameStep opens the rename of the step under the cursor.
func (m *Model) renameStep() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil || r.step == nil || r.fail >= 0 || m.fw.focus != focusMain {
		// Only on a step whose row is drawn selected (the steps focused).
		return m.say("Select a step (enter on [4]): r renames it (its command)")
	}
	s := r.step
	ref := f.ref() + "/" + s.Command
	m.form = &form{row: true, sentence: true, anyChange: true, at: "flows", title: "Rename step " + ref,
		fields: []*formField{textField("Rename "+s.Command+" to", s.Command)},
		hint:   "enter rename " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == s.Command {
				m.closeFormNow()
				return nil
			}
			return runOp(m, core.Rename(), core.RenameIn{Ref: ref, NewName: v[0], Kind: "step"}, opSpec[core.EditOut]{
				then: m.edited("Renamed step "+s.Command+" to "+v[0], m.stepSelect("s:"+v[0])),
				fail: formFail,
			})
		}}
	return nil
}

// deleteStepRow asks to delete the step or failure under the cursor.
func (m *Model) deleteStepRow() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil || r.step == nil {
		return m.say("Select a step or a failure: d deletes it")
	}
	ref := f.ref() + "/" + r.step.Command
	if r.fail >= 0 {
		when := r.step.Failures[r.fail].When
		return confirmRemove(m, "failure \""+oneLine(when)+"\" of "+ref, core.FlowFailureRm(),
			core.FlowFailureRmIn{Step: ref, Failure: when, DryRun: true}, core.FlowFailureRmIn{Step: ref, Failure: when, Yes: true})
	}
	return confirmRemove(m, "step "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "step", DryRun: true}, core.RmIn{Ref: ref, Kind: "step", Yes: true},
		plainCount(len(r.step.Failures), "failure path"))
}
