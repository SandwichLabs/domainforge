//go:build !js

package tui

// Run flow: x on a flow runs its steps end to end (flow simulate, one
// read), and the swimlane marks each step with what it did (✓ fired, ·
// completed, ✖ failed, ⊘ stuck, ⌁ interrupted in its place) and the
// failure path taken; a line under it says how the run ended and where
// each instance is. p edits the run's inputs in one stacked form: each
// instance's starting object and each step's event payload (JSON or YAML,
// as the CLI takes them), then runs again. A run reads, never writes; the
// latest run's result wins (seq), and the log keeps one line per flow,
// the CLI form. The step-by-step simulator (x on a state) is unchanged.

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// flowRun is the swimlane's run of a whole flow: its inputs (kept while
// the same flow is shown) and the last run's result.
type flowRun struct {
	flow     string            // the flow's reference
	frag     string            // its identity (URI fragment)
	objects  map[string]string // an instance's starting object, by the key the CLI takes
	payloads map[string]string // a step's event payload, by command
	out      *model.FlowRunOutput
	probs    []contract.Problem
	err      []contract.Problem
	busy     bool
	seq      int    // results of an older run are dropped
	stamp    string // the project stamp the result is for
}

// runFor is the run of flow f: its inputs and result, kept for the same
// flow (by identity, then reference), else a fresh one.
func (m *Model) runFor(f flowEntry) *flowRun {
	r := &m.fw.run
	if r.frag != fragment(f.f.Meta) || (r.frag == "" && r.flow != f.ref()) || r.flow == "" {
		*r = flowRun{flow: f.ref(), frag: fragment(f.f.Meta), objects: map[string]string{}, payloads: map[string]string{}, seq: r.seq + 1}
	}
	r.flow = f.ref()
	return r
}

// flowRunShown is the run whose result the swimlane of f marks, or nil.
func (m *Model) flowRunShown(f flowEntry) *flowRun {
	r := &m.fw.run
	if r.out == nil || r.frag != fragment(f.f.Meta) || r.flow != f.ref() {
		return nil
	}
	return r
}

// runKeys are the instance keys of f's run, as the CLI takes them: each
// declared instance's name, then each aggregate a step names (as the
// step spells it) for its implicit instance.
func runKeys(f *model.DocFlow) []string {
	var keys []string
	for _, in := range f.Instances {
		keys = append(keys, in.Name)
	}
	for _, s := range f.Steps {
		if a := deref(s.Aggregate); a != "" && deref(s.Instance) == "" && !slices.Contains(keys, a) {
			keys = append(keys, a)
		}
	}
	return keys
}

// flowRunIn is the run's input to core.
func (r *flowRun) in(f *model.DocFlow) core.FlowSimulateIn {
	in := core.FlowSimulateIn{Flow: r.flow}
	given := func(s string) bool { s = strings.TrimSpace(s); return s != "" && s != "{}" }
	for _, k := range runKeys(f) {
		if v := r.objects[k]; given(v) {
			in.Object = append(in.Object, k+"="+strings.TrimSpace(v))
		}
	}
	for _, s := range f.Steps {
		if v := r.payloads[s.Command]; given(v) && deref(s.Event) != "" {
			in.Payload = append(in.Payload, s.Command+"="+strings.TrimSpace(v))
		}
	}
	return in
}

// runFlow is x on a flow: run it with its inputs.
func (m *Model) runFlow() tea.Cmd {
	f := m.fwFlow()
	if f == nil {
		return m.say("Select a flow ([4]): x runs it")
	}
	return m.runFlowCmd(m.runFor(*f), *f, "")
}

// runFlowCmd runs r's flow (one read); only the latest run's result is
// kept. toast is said when it lands.
func (m *Model) runFlowCmd(r *flowRun, f flowEntry, toast string) tea.Cmd {
	r.seq++
	r.busy = true
	seq, stamp, frag := r.seq, m.snap.stamp, r.frag
	ref := r.flow
	return readOp(m, m.ctx, core.FlowSimulate(), r.in(f.f), func(m *Model, res core.Result[model.FlowRunOutput], err error, line string) tea.Cmd {
		r := &m.fw.run
		if r.seq != seq || r.frag != frag || r.flow != ref {
			return nil // a newer run, or another flow's
		}
		r.busy = false
		m.logLine(line, err != nil, "domainforge flow simulate "+quoteRef(ref))
		if err != nil {
			r.err = contract.ProblemsOf(err)
			if len(r.err) == 0 {
				r.err = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			return nil
		}
		out := res.Data
		r.out, r.probs, r.err, r.stamp = &out, res.Problems, nil, stamp
		if toast != "" {
			return m.say(toast)
		}
		return nil
	})
}

// runInputs is p on a flow: one stacked form of the run's inputs (each
// instance's object, each step's payload), then a run.
func (m *Model) runInputs() tea.Cmd {
	f := m.fwFlow()
	if f == nil {
		return m.say("Select a flow ([4]): p gives its run's payloads")
	}
	r := m.runFor(*f)
	keys := runKeys(f.f)
	var fields []*formField
	for _, k := range keys {
		fields = append(fields, textField("object of "+k, orEmpty(r.objects[k])))
	}
	var steps []string
	for _, s := range f.f.Steps {
		if deref(s.Event) != "" {
			steps = append(steps, s.Command)
			fields = append(fields, textField("payload of "+s.Command, orEmpty(r.payloads[s.Command])))
		}
	}
	if len(fields) == 0 {
		return m.say("This flow has no instance or event to give a payload")
	}
	frag, ref := r.frag, r.flow
	m.form = &form{title: "Run " + ref + ": payloads", fields: fields,
		hint: "each instance's starting object and each step's event payload, as JSON or YAML " + m.g.dot + " enter runs " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			m.closeFormNow()
			r := &m.fw.run
			f := m.fwFlow()
			if f == nil || r.frag != frag || r.flow != ref || f.ref() != ref {
				return m.say("The flow changed: nothing was run")
			}
			for i, k := range keys {
				r.objects[k] = v[i]
			}
			for i, c := range steps {
				r.payloads[c] = v[len(keys)+i]
			}
			return m.runFlowCmd(r, *f, "")
		}}
	return nil
}

func orEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// runStep is what the shown run did at step command: its result, the
// mark for it, and whether the run reached it.
func runStep(out *model.FlowRunOutput, command string) (*model.FlowRunStep, bool) {
	for i := range out.Steps {
		if out.Steps[i].Command == command {
			return &out.Steps[i], true
		}
	}
	return nil, false
}

// runMark is a step row's mark in the run column: ✓ fired, · completed,
// ✖ failed (a failure path taken), ⊘ stuck, ⌁ the interruption took its
// place; blank when the run did not reach it.
func (ln lane) runMark(run *flowRun, s *model.DocStep, cur bool) string {
	st, g := ln.m.st, ln.m.g
	if run == nil {
		return ""
	}
	out := run.out
	text, sty := " ", st.muted
	if step, ok := runStep(out, s.Command); ok {
		switch {
		case step.Outcome == model.FlowStepFired:
			text, sty = g.check, st.success
		case step.Outcome == model.FlowStepCompleted:
			text, sty = g.dot, st.muted
		case step.Failure != nil:
			text, sty = g.errG, st.er
		default:
			text, sty = g2(g, "⊘", "o"), st.er
		}
	} else if out.End == model.FlowInterrupted && out.AtStep == s.Command {
		text, sty = g.interrupt, st.warning
	}
	return st.on(sty, cur).Render(fit(text, 2, ""))
}

// runFailureMark marks the failure path the run took on its row.
func (ln lane) runFailureMark(run *flowRun, s *model.DocStep, i int, cur bool) string {
	st, g := ln.m.st, ln.m.g
	if run == nil {
		return ""
	}
	if step, ok := runStep(run.out, s.Command); ok && step.Failure != nil && step.Failure.Number == i+1 {
		return st.on(st.er, cur).Render(fit(g.arrow, 2, ""))
	}
	return st.on(st.text, cur).Render("  ")
}

// runLines are the lines under the swimlane: how the last run ended (or
// that it is running, or failed to run), then each instance's states.
func (m *Model) runLines(f flowEntry, iw int) []string {
	st, g := m.st, m.g
	r := &m.fw.run
	if r.frag != fragment(f.f.Meta) || r.flow != f.ref() {
		return nil
	}
	var out []string
	for _, p := range r.err {
		out = append(out, " "+st.er.Render(fitStyled(g.errG+" "+oneLine(p.Message), iw-2, g.ellipsis)))
	}
	if r.busy {
		out = append(out, " "+st.muted.Render(fitStyled(g.text("Running "+oneLine(r.flow)+"…"), iw-2, g.ellipsis)))
	}
	if r.out == nil {
		return out
	}
	o := r.out
	end := "Run: " + o.End
	sty := st.success
	switch o.End {
	case model.FlowFailed, model.FlowStuck:
		sty = st.er
	case model.FlowInterrupted:
		sty = st.warning
	}
	if o.At > 0 {
		end += " at step " + strconv.Itoa(o.At) + " (" + oneLine(o.AtStep) + ")"
		if s := o.Steps; len(s) > 0 && s[len(s)-1].Command == o.AtStep && s[len(s)-1].Note != "" {
			end += ": " + oneLine(s[len(s)-1].Note)
		}
	}
	if r.stamp != m.snap.stamp {
		end += "  " + g.warn + " the model changed since: x runs again"
	}
	out = append(out, " "+sty.Render(fitStyled(g.text(end), iw-2, g.ellipsis)))
	var parts []string
	for _, fo := range o.Final {
		var states []string
		for _, ms := range fo.Machines {
			s := oneLine(ms.State)
			if ms.Terminal {
				s += " " + g.terminal
			}
			states = append(states, s)
		}
		if len(states) == 0 {
			states = []string{g.dash}
		}
		parts = append(parts, oneLine(fo.Instance)+" "+strings.Join(states, ", "))
	}
	if len(parts) > 0 {
		out = append(out, " "+st.muted.Render(fitStyled(g.text("now "+strings.Join(parts, " · ")), iw-2, g.ellipsis)))
	}
	return out
}
