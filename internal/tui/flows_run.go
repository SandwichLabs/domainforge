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
	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// flowRun is the swimlane's run of a whole flow: its inputs (kept while
// the same flow is shown) and the last run's result.
type flowRun struct {
	flow     string            // the flow's reference
	frag     string            // its identity (URI fragment)
	objects  map[string]string // an instance's starting object, by its key (runKeys)
	payloads map[string]string // a step's event payload, by command
	failures map[string]string // the failure path a blocked step takes, by command (its when)
	// interrupt is the interruption (its when) that takes the place of the
	// step interruptAt (its command); "" none.
	interrupt, interruptAt string
	out                    *model.FlowRunOutput
	probs                  []contract.Problem
	err                    []contract.Problem
	pending                int    // the seq of the run in flight; 0 none
	seq                    int    // results of an older run are dropped
	stamp                  string // the project stamp the result is for
}

// busy reports whether a run is in flight.
func (r *flowRun) busy() bool { return r.pending != 0 }

// runFor is the run of flow f: its inputs and result, kept for the same
// flow (by identity, then reference), else a fresh one.
func (m *Model) runFor(f flowEntry) *flowRun {
	r := &m.fw.run
	if r.frag != fragment(f.f.Meta) || (r.frag == "" && r.flow != f.ref()) || r.flow == "" {
		*r = flowRun{flow: f.ref(), frag: fragment(f.f.Meta), objects: map[string]string{}, payloads: map[string]string{}, failures: map[string]string{}, seq: r.seq + 1}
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

// runKeys are the instance keys of f's run (of context c), as the CLI
// takes them, one per instance: each declared instance's name, then each
// object a step names as aggregate, qualified (Ordering.Order), for its
// implicit instance, so a declared instance named like an object never
// hides the implicit one.
func runKeys(c *model.DocContext, f *model.DocFlow) []string {
	var keys []string
	for _, in := range f.Instances {
		keys = append(keys, in.Name)
	}
	for _, s := range f.Steps {
		a := deref(s.Aggregate)
		if a == "" || deref(s.Instance) != "" || len(s.Instances) > 0 {
			continue
		}
		if !strings.Contains(a, ".") {
			a = c.Name + "." + a
		}
		if !slices.Contains(keys, a) {
			keys = append(keys, a)
		}
	}
	return keys
}

// flowRunIn is the run's input to core.
func (r *flowRun) in(c *model.DocContext, f *model.DocFlow) core.FlowSimulateIn {
	in := core.FlowSimulateIn{Flow: r.flow}
	given := func(s string) bool { s = strings.TrimSpace(s); return s != "" && s != "{}" }
	for _, k := range runKeys(c, f) {
		if v := r.objects[k]; given(v) {
			in.InstancePayload = append(in.InstancePayload, k+"="+strings.TrimSpace(v))
		}
	}
	for _, s := range f.Steps {
		if v := r.payloads[s.Command]; given(v) && deref(s.Event) != "" {
			in.Payload = append(in.Payload, s.Command+"="+strings.TrimSpace(v))
		}
		if w, ok := r.failures[s.Command]; ok && slices.ContainsFunc(s.Failures, func(fl *model.DocFailure) bool { return fl.When == w }) {
			in.Failure = append(in.Failure, s.Command+"="+w)
		}
	}
	if r.interrupt != "" && slices.ContainsFunc(f.Interruptions, func(it *model.DocFailure) bool { return it.When == r.interrupt }) {
		in.Interrupt, in.InterruptAt = r.interrupt, r.interruptAt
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
	r.pending = r.seq
	seq, stamp, frag := r.seq, m.snap.stamp, r.frag
	ref := r.flow
	return readOp(m, m.ctx, core.FlowSimulate(), r.in(f.c, f.f), func(m *Model, res core.Result[model.FlowRunOutput], err error, line string) tea.Cmd {
		r := &m.fw.run
		if r.frag != frag || r.flow != ref {
			return nil // another flow's (its run started afresh)
		}
		if r.pending == seq {
			r.pending = 0 // this run is no longer in flight, kept or not
		}
		if r.seq != seq {
			return nil // a newer run, or inputs changed since (p)
		}
		m.logLine(line, err != nil, "domainforge flow simulate "+quoteRef(ref))
		if err != nil {
			// The last good run's marks no longer describe the inputs: they
			// go, and the error says why.
			r.out, r.probs = nil, nil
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
// instance's object, each step's payload, failure paths and the
// interruption), then a run.
func (m *Model) runInputs() tea.Cmd {
	f := m.fwFlow()
	if f == nil {
		return m.say("Select a flow ([4]): p gives its run's payloads")
	}
	r := m.runFor(*f)
	fields, sets := runFormFields(*f, r, m.g.ellipsis)
	if len(fields) == 0 {
		return m.say("This flow has no instance or event to give a payload")
	}
	// What the form opens on is what the next run uses: a run in flight
	// with the old inputs is dropped.
	r.seq++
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
			for i, set := range sets {
				set(r, v[i])
			}
			return m.runFlowCmd(r, *f, "")
		}}
	return nil
}

// runFormFields are the run form's fields, each with what it sets.
func runFormFields(f flowEntry, r *flowRun, ell string) ([]*formField, []func(*flowRun, string)) {
	var fields []*formField
	var sets []func(*flowRun, string)
	add := func(fl *formField, set func(*flowRun, string)) {
		fields = append(fields, fl)
		sets = append(sets, set)
	}
	with := map[string]map[string]any{}
	for _, in := range f.f.Instances {
		if _, dup := with[in.Name]; !dup {
			with[in.Name] = in.With // the first of a name, as core takes it
		}
	}
	for _, k := range runKeys(f.c, f.f) {
		fl := textField("object of "+k, orEmpty(r.objects[k]))
		if w := with[k]; len(w) > 0 {
			// Read-only here: flow instance edit --with changes them.
			fl.sub = "starts with " + withText(w, ell, 200)
		}
		add(fl, func(r *flowRun, v string) { r.objects[k] = v })
	}
	for _, s := range f.f.Steps {
		if deref(s.Event) != "" {
			c := s.Command
			add(textField("payload of "+c, orEmpty(r.payloads[c])), func(r *flowRun, v string) { r.payloads[c] = v })
		}
	}
	// The failure path each step with several takes, and the interruption
	// (none, or one in place of a step): the → and ⌁ marks.
	for _, s := range f.f.Steps {
		if len(s.Failures) <= 1 {
			continue
		}
		c, choices := s.Command, []string{firstChoice}
		byShown := map[string]string{}
		for _, fl := range s.Failures {
			choices = append(choices, oneLine(fl.When))
			byShown[oneLine(fl.When)] = fl.When
		}
		add(choiceField("failure of "+c, choices, pickOr(choices, r.failures[c], firstChoice)), func(r *flowRun, v string) {
			if w, ok := byShown[v]; ok {
				r.failures[c] = w
			} else {
				delete(r.failures, c)
			}
		})
	}
	if len(f.f.Interruptions) == 0 || len(f.f.Steps) == 0 {
		return fields, sets
	}
	whens, byShown := []string{noneChoice}, map[string]string{}
	for _, it := range f.f.Interruptions {
		whens = append(whens, oneLine(it.When))
		byShown[oneLine(it.When)] = it.When
	}
	var cmds []string
	for _, s := range f.f.Steps {
		cmds = append(cmds, s.Command)
	}
	add(choiceField("interruption", whens, pickOr(whens, r.interrupt, noneChoice)), func(r *flowRun, v string) { r.interrupt = byShown[v] })
	add(choiceField("in place of step", cmds, pickOr(cmds, r.interruptAt, cmds[0])), func(r *flowRun, v string) { r.interruptAt = v })
	return fields, sets
}

// firstChoice is a step's default failure path in the run's form.
const firstChoice = "(its first)"

// pickOr is cur when it is one of choices (shown as oneLine), else def.
func pickOr(choices []string, cur, def string) string {
	if cur != "" && slices.Contains(choices, oneLine(cur)) {
		return oneLine(cur)
	}
	return def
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
	// By the failure's when, never its number: a failure added or removed
	// since the run moves the numbers.
	if step, ok := runStep(run.out, s.Command); ok && step.Failure != nil && step.Failure.When == s.Failures[i].When {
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
	if r.busy() {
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
		// First, so a long end never cuts it off.
		end = g.warn + " the model changed since: x runs again " + g.dot + " " + end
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
	return append(out, m.runDetail(o, iw)...)
}

// runDetail is what the run did at the swimlane's row under the cursor
// (the steps focused): a step's instances, one line each (every one of
// a step with several: its Instances), the deliveries of the failure path
// taken on its row (each target's, Deliveries), and the interruption's
// on the step whose place it took.
func (m *Model) runDetail(o *model.FlowRunOutput, iw int) []string {
	r := m.stepRowAt()
	if m.fw.focus != focusMain || r == nil || r.step == nil {
		return nil
	}
	st, g := m.st, m.g
	var out []string
	line := func(sty lipgloss.Style, text string) {
		out = append(out, "   "+sty.Render(fitStyled(g.text(text), iw-4, g.ellipsis)))
	}
	deliveries := func(ds []model.FlowRunDelivery) {
		for _, d := range ds {
			line(st.muted, runTarget(g, d.Instance, d.Event)+": "+runMachines(g, d.Machines, d.Note))
		}
	}
	step, ok := runStep(o, r.step.Command)
	switch {
	case !ok && o.End == model.FlowInterrupted && o.AtStep == r.step.Command && o.Interruption != nil && r.fail < 0:
		deliveries(o.Interruption.Deliveries)
	case !ok:
	case r.fail >= 0:
		fl := step.Failure
		if fl == nil || fl.When != r.step.Failures[r.fail].When {
			return nil
		}
		ds := fl.Deliveries
		if len(ds) == 0 && fl.Delivery != nil {
			ds = []model.FlowRunDelivery{*fl.Delivery}
		}
		deliveries(ds)
	case len(step.Instances) > 0:
		for _, in := range step.Instances {
			line(st.muted, runTarget(g, in.Instance, in.Event)+": "+runMachines(g, in.Machines, in.Note))
		}
	case step.Instance != "":
		line(st.muted, runTarget(g, step.Instance, step.Event)+": "+runMachines(g, step.Machines, step.Note))
	}
	return out
}

// runTarget names an instance and the event it was given, as its object
// names it.
func runTarget(g glyphs, inst, event string) string {
	t := g.instance + " " + oneLine(inst)
	if event != "" {
		t += " " + g.event + " " + oneLine(event)
	}
	return t
}

// runMachines says what each machine did: moved (From → To), or its
// outcome where it stayed; the note only when none is listed (the end
// line already says why a step was blocked).
func runMachines(g glyphs, ms []model.FlowRunMachine, note string) string {
	var parts []string
	for _, mc := range ms {
		name := mc.Machine
		if i := strings.LastIndex(name, "#"); i >= 0 {
			name = name[i+1:]
		}
		p := oneLine(name) + " "
		if mc.Outcome == "fired" {
			p += oneLine(mc.From) + " " + g.arrow + " " + oneLine(mc.To)
		} else {
			p += oneLine(mc.Outcome) + " in " + oneLine(mc.From)
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		if note != "" {
			return oneLine(note)
		}
		return g.dash
	}
	return strings.Join(parts, ", ")
}
