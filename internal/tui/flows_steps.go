//go:build !js

package tui

// A flow in the main pane: a vertical swimlane, one row per step (actor,
// command, aggregate, resulting event, policy), each failure indented
// under its step, then the add row. The cursor is anchored by identity:
// a step by its command, a failure by its step and its when text (a
// failure has no ID). n adds a step, e (or enter) edits the step or the
// failure under the cursor, F adds a failure to it, r renames it, d
// deletes the step or the failure after the usual confirm. A step, and a
// failure's event, may name several instances (Instances, comma-separated). The aggregate and event pickers list
// the model's aggregates and events; flow step add never creates an
// object, so they have no "+ create new" row.

import (
	"slices"
	"strconv"
	"strings"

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
		// A when another failure of the step has before it
		// (flow.duplicate_failure) takes its occurrence, so each row has
		// its own key.
		when, n := r.step.Failures[r.fail].When, 1
		for _, x := range r.step.Failures[:r.fail] {
			if x.When == when {
				n++
			}
		}
		if n > 1 {
			return "f:" + r.step.Command + "\x00" + when + "\x00#" + strconv.Itoa(n)
		}
		return "f:" + r.step.Command + "\x00" + when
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

// commaList is a comma-separated list of names as typed: each trimmed,
// the empty ones left out (nil for none).
func commaList(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// listChange is the edit of a comma-separated list field: nil when the
// text is what the form opened with or names the same list in the same
// order (order matters), else the new list (empty: cleared).
func listChange(was []string, shown, v string) *[]string {
	if v == shown {
		return nil
	}
	l := commaList(v)
	if slices.Equal(l, was) {
		return nil
	}
	if l == nil {
		l = []string{}
	}
	return &l
}

// instancesField is the text field of several instances, comma-separated.
func instancesField(cur string) *formField { return textField("Instances", cur) }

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
	}
	// A flow that declares instances offers them too (a step names an
	// aggregate, one instance, or several that take its one event
	// together; core refuses two of them).
	withInst := len(f.f.Instances) > 0
	hint := "the command names the step; aggregate and event pick objects of the model (type to filter) "
	if withInst {
		fields = append(fields, optionalChoice("Instance", instanceChoices(f.f, ""), ""), instancesField(""))
		hint = "the command names the step; it is handled by an aggregate, one of the flow's instances, or several (comma-separated) "
	}
	iEv := len(fields)
	fields = append(fields, optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, ""), ""), textField("Policy", ""))
	m.form = &form{create: true, title: "New step of " + ref, fields: fields,
		hint: hint + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.FlowStepAddIn{Flow: ref, Command: v[0], Actor: v[1], Aggregate: v[2], Event: v[iEv], Policy: v[iEv+1]}
			if withInst {
				in.Instance, in.Instances = v[3], commaList(v[4])
			}
			return runOp(m, core.FlowStepAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added step "+v[0]+" to "+ref, m.stepSelect("s:"+v[0])),
				fail: formFail,
			})
		}}
	return nil
}

// editStep opens the edit of the step under the swimlane's cursor (the
// add row adds one; a failure row edits that failure).
func (m *Model) editStep() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil {
		return nil
	}
	if r.step == nil {
		return m.newStep()
	}
	if r.fail >= 0 {
		return m.editFailure()
	}
	s := r.step
	ref := f.ref() + "/" + s.Command
	was := []string{deref(s.Actor), deref(s.Aggregate), deref(s.Event), deref(s.Policy), deref(s.Instance)}
	wasList := strings.Join(s.Instances, ", ")
	fields := []*formField{
		textField("Actor", was[0]),
		optionalChoice("Aggregate", m.objectChoices(f.c, model.KindAggregate, was[1]), was[1]),
	}
	// The instance picker and the instances field show when the flow
	// declares instances or the step names one or several (even ones the
	// flow lacks: they stay unless changed). Each of aggregate, instance
	// and instances is sent only when it changed, so a step that uses an
	// instance never gets an aggregate it was not given (core clears the
	// others when one is set).
	withInst := len(f.f.Instances) > 0 || was[4] != "" || len(s.Instances) > 0
	if withInst {
		fields = append(fields, optionalChoice("Instance", instanceChoices(f.f, was[4]), was[4]), instancesField(wasList))
	}
	iEv := len(fields)
	fields = append(fields,
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, was[2]), was[2]),
		textField("Policy", was[3]))
	hint := ""
	if withInst {
		hint = "Instances: several, comma-separated, take its one event together (empty clears) " + m.g.dot + " enter next " + m.g.dot + " esc cancel"
	}
	m.form = &form{anyChange: true, title: "Edit step " + ref, fields: fields, hint: hint, submit: func(m *Model, v []string) tea.Cmd {
		in := core.FlowStepEditIn{Step: ref, Actor: changed(was[0], v[0]), Aggregate: changed(was[1], v[1]),
			Event: changed(was[2], v[iEv]), Policy: changed(was[3], v[iEv+1])}
		if withInst {
			in.Instance = changed(was[4], v[2])
			in.Instances = listChange(s.Instances, wasList, v[3])
		}
		if in.Actor == nil && in.Aggregate == nil && in.Instance == nil && in.Instances == nil && in.Event == nil && in.Policy == nil {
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

// failureKey is the swimlane's row key of a failure: its step and its
// when text (a failure has no ID), as core stores it (trimmed).
func failureKey(command, when string) string {
	return "f:" + command + "\x00" + strings.TrimSpace(when)
}

// failureTargets are a failure path's named instances as its form shows
// them (instance, then instances).
func failureTargets(fl *model.DocFailure) []string {
	var out []string
	if fl.Instance != "" {
		out = append(out, fl.Instance)
	}
	return append(out, fl.Instances...)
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
	fields := []*formField{
		textField("When", ""),
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, ""), ""),
	}
	// Where its event goes (default: the step's instances), when the flow
	// declares instances.
	withInst := len(f.f.Instances) > 0
	hint := "what goes wrong, the event raised (if any) and how it is put right "
	if withInst {
		fields = append(fields, instancesField(""))
		hint = "what goes wrong, the event raised (if any), the instances it goes to (comma-separated; empty: the step's) and how it is put right "
	}
	fields = append(fields, textField("Compensation", ""))
	m.form = &form{create: true, title: "New failure of " + ref, fields: fields,
		hint: hint + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.FlowFailureAddIn{Step: ref, When: v[0], Event: v[1], Compensation: v[len(v)-1]}
			if withInst {
				in.Instances = commaList(v[2])
			}
			return runOp(m, core.FlowFailureAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added a failure to "+s.Command, m.stepSelect(failureKey(s.Command, v[0]))),
				fail: formFail,
			})
		}}
	return nil
}

// editFailure opens the edit of the failure path under the cursor: what
// goes wrong, its event, where it goes and the compensation; flow failure
// edit sends only what changed, and the cursor follows the failure by its
// (new) when text.
func (m *Model) editFailure() tea.Cmd {
	f, r := m.fwFlow(), m.stepRowAt()
	if f == nil || r == nil || r.step == nil || r.fail < 0 || !m.fw.flowShown || m.fw.focus != focusMain {
		return m.say("Select a failure in the flow (enter on [4]): e edits it")
	}
	s, fl := r.step, r.step.Failures[r.fail]
	ref, stamp := f.ref()+"/"+s.Command, m.snap.stamp
	tgs := failureTargets(fl)
	shown := strings.Join(tgs, ", ")
	fields := []*formField{
		textField("When", fl.When),
		optionalChoice("Event", m.objectChoices(f.c, model.KindEvent, fl.Event), fl.Event),
	}
	withInst := len(f.f.Instances) > 0 || len(tgs) > 0
	if withInst {
		fields = append(fields, instancesField(shown))
	}
	fields = append(fields, textField("Compensation", fl.Compensation))
	hint := "what goes wrong (it names the failure), the event raised "
	if withInst {
		hint += "and the instances it goes to (comma-separated; empty: the step's) "
	}
	m.form = &form{anyChange: true, title: "Edit failure \"" + oneLine(fl.When) + "\" of " + ref, fields: fields,
		hint: hint + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.FlowFailureEditIn{Step: ref, Failure: fl.When, When: changed(fl.When, v[0]), Event: changed(fl.Event, v[1]),
				Compensation: changed(fl.Compensation, v[len(v)-1])}
			if withInst {
				// Sent as instances (one name is written as instance:),
				// which clears the other.
				in.Instances = listChange(tgs, shown, v[2])
				if in.Instances == nil && fl.Instance != "" && len(fl.Instances) > 0 && v[2] != shown {
					// Both named (flow.bad_target): the same names, sent, settle it.
					l := commaList(v[2])
					in.Instances = &l
				}
			}
			if in.When == nil && in.Event == nil && in.Instances == nil && in.Compensation == nil {
				m.closeFormNow()
				return m.say("Nothing changed")
			}
			when := fl.When
			if in.When != nil {
				when = *in.When
			}
			op := core.FlowFailureEdit()
			if num, byNumber := failureNumber(s, fl); byNumber {
				in.Failure, op = num, stampGuarded(op, stamp) // named by its number: refuse a stale view
			}
			return runOp(m, op, in, opSpec[core.EditOut]{
				then: m.edited("Updated a failure of "+s.Command, m.stepSelect(failureKey(s.Command, when))),
				fail: formFail,
			})
		}}
	return nil
}

// failureNumber is fl's number in s (1 the first), and whether the
// commands must name it so: its when (trimmed) is another failure's too
// (flow.duplicate_failure), or is all digits. Named by number, a write
// holds only while the project is as shown (stampGuarded).
func failureNumber(s *model.DocStep, fl *model.DocFailure) (string, bool) {
	at, dup := -1, false
	w := strings.TrimSpace(fl.When)
	for i, x := range s.Failures {
		if x == fl {
			at = i
		} else if strings.TrimSpace(x.When) == w {
			dup = true
		}
	}
	digits := w != "" && strings.Trim(w, "0123456789") == ""
	return strconv.Itoa(at + 1), at >= 0 && (dup || digits)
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
		fl := r.step.Failures[r.fail]
		name, op := fl.When, core.FlowFailureRm()
		if num, byNumber := failureNumber(r.step, fl); byNumber {
			name, op = num, stampGuarded(op, m.snap.stamp) // named by its number: refuse a stale view
		}
		return confirmRemove(m, "failure \""+oneLine(fl.When)+"\" of "+ref, op,
			core.FlowFailureRmIn{Step: ref, Failure: name, DryRun: true}, core.FlowFailureRmIn{Step: ref, Failure: name, Yes: true})
	}
	return confirmRemove(m, "step "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "step", DryRun: true}, core.RmIn{Ref: ref, Kind: "step", Yes: true},
		plainCount(len(r.step.Failures), "failure path"))
}
