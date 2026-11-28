package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// renderBehaviour renders the machine, flow and rule outputs that have a
// text form; done is false for the rest.
func renderBehaviour(w io.Writer, data any) (done bool, err error) {
	switch d := data.(type) {
	case core.MachineListOut:
		return true, table(w, "MACHINE\tFIELD\tINITIAL\tSTATES\tTRANSITIONS", len(d.Machines), func(i int) string {
			m := d.Machines[i]
			return fmt.Sprintf("%s\t%s\t%s\t%d\t%d", printable(m.Machine), printable(m.Field), printable(m.Initial), m.States, m.Transitions)
		})
	case core.FlowListOut:
		return true, table(w, "FLOW\tSTEPS\tDESCRIPTION", len(d.Flows), func(i int) string {
			f := d.Flows[i]
			return fmt.Sprintf("%s\t%d\t%s", printable(f.Flow), f.Steps, printable(f.Description))
		})
	case core.RuleListOut:
		return true, table(w, "ID\tKIND\tENFORCEMENT\tSEVERITY\tRULE", len(d.Rules), func(i int) string {
			r := d.Rules[i]
			text := r.Expression
			if text == "" {
				text = r.Message
			}
			return fmt.Sprintf("%s\t%s\t%s\t%s\t%s", printable(r.ID), r.Kind, r.Enforcement, r.Severity, printable(text))
		})
	case model.SimOutput:
		if d.Run != nil {
			renderFlowRun(w, *d.Run)
			return true, nil
		}
		return true, renderSimulation(w, d)
	case model.FlowRunOutput:
		renderFlowRun(w, d)
		return true, nil
	case core.RuleTestOut:
		return true, renderRuleTest(w, d)
	case core.RuleReportOut:
		// With traces only: without, the report is the YAML it always was.
		if !reportTraced(d.Rules) {
			return false, nil
		}
		return true, renderRuleRuns(w, d.Rules, d.Passed, d.Failed)
	}
	return false, nil
}

// renderSimulation shows each event and what it did: the transition that
// fired, or why none did, with each candidate's guard.
func renderSimulation(w io.Writer, d model.SimOutput) error {
	_, _ = fmt.Fprintf(w, "%s from %s:\n", printable(d.Machine), printable(d.Start))
	for _, s := range d.Steps {
		renderSimStep(w, s)
	}
	if len(d.StartRules) > 0 {
		_, _ = fmt.Fprintln(w, "At the start:")
		for _, rr := range d.StartRules {
			_, _ = fmt.Fprintln(w, "  "+ruleLine(rr))
		}
	}
	for _, u := range d.Unchecked {
		_, _ = fmt.Fprintf(w, "Rule %s not checked: the object leaves out %s.\n", printable(u.Rule), printable(strings.Join(u.Missing, ", ")))
	}
	if d.Note != "" {
		_, _ = fmt.Fprintln(w, printable(d.Note)+".")
	}
	end := "Ended in " + printable(d.Final)
	if d.Terminal {
		end += " (terminal)"
	}
	if !d.Completed {
		end += "; not every event fired a transition"
	}
	_, err := fmt.Fprintln(w, end+".")
	return err
}

// renderSimStep shows one event: what fired or why not, the guards,
// the changes, the other machines and the rules that changed.
func renderSimStep(w io.Writer, s model.SimStep) {
	head := fmt.Sprintf("  %s: %s -> %s", printable(s.Event), printable(s.From), printable(s.To))
	if s.Outcome != model.SimFired {
		head = fmt.Sprintf("  %s: %s in %s", printable(s.Event), s.Outcome, printable(s.From))
	}
	if s.Note != "" {
		head += " (" + printable(s.Note) + ")"
	}
	_, _ = fmt.Fprintln(w, head)
	for _, c := range s.Candidates {
		if c.Guard == "" {
			if c.Error != "" { // an effect that errs
				_, _ = fmt.Fprintf(w, "      effects of %s: %s: %s\n", printable(c.Transition), c.Result, printable(c.Error))
			}
			continue
		}
		line := fmt.Sprintf("      guard of %s: %s: %s", printable(c.Transition), printable(c.Guard), c.Result)
		if c.Error != "" {
			line += ": " + printable(c.Error)
		}
		_, _ = fmt.Fprintln(w, line)
	}
	for _, ch := range s.Changes {
		_, _ = fmt.Fprintf(w, "      set %s: %s → %s\n", printable(ch.Path), simValue(ch.Before), simValue(ch.After))
	}
	for _, o := range s.Others {
		line := fmt.Sprintf("      with %s: %s -> %s", printable(o.Machine), printable(o.From), printable(o.To))
		if o.Outcome != model.SimFired {
			line = fmt.Sprintf("      with %s: %s in %s", printable(o.Machine), o.Outcome, printable(o.From))
		}
		_, _ = fmt.Fprintln(w, line)
	}
	for _, rr := range s.Rules {
		_, _ = fmt.Fprintln(w, "      "+ruleLine(rr))
	}
}

// ruleLine is a rule whose result changed: rule R-001 fails (message).
func ruleLine(rr model.SimRuleResult) string {
	var line string
	switch rr.Result {
	case model.ResultError:
		line = fmt.Sprintf("rule %s cannot be evaluated: %s", printable(rr.Rule), printable(rr.Error))
	case model.ResultPass:
		line = fmt.Sprintf("rule %s holds again", printable(rr.Rule))
		if rr.Was == model.ResultUnchecked {
			line = fmt.Sprintf("rule %s now holds", printable(rr.Rule))
		}
	case model.ResultUnchecked:
		line = fmt.Sprintf("rule %s is not checked: the object leaves out %s", printable(rr.Rule), printable(strings.Join(rr.Missing, ", ")))
	default:
		line = fmt.Sprintf("rule %s fails", printable(rr.Rule))
	}
	if rr.Message != "" {
		line += " (" + printable(rr.Message) + ")"
	}
	return line
}

// simValue is a simulated value on one line: JSON, absent as "(absent)".
func simValue(v any) string {
	if v == nil {
		return "(absent)"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return printable(fmt.Sprint(v))
	}
	return printable(string(b))
}

func renderRuleTest(w io.Writer, d core.RuleTestOut) error {
	if d.Rule == "" {
		// Every rule's cases (rule test with no rule).
		return renderRuleRuns(w, d.Rules, d.Passed, d.Failed)
	}
	if err := renderRuleResults(w, d.Rule, d.Expression, d.Results); err != nil {
		return err
	}
	if d.Evaluated > 0 && len(d.Results) == 1 && d.Results[0].Expect == "" {
		// A payload with no expectation: nothing was checked.
		what := "it holds"
		if d.Results[0].Result != model.ResultPass {
			what = "it does not hold"
		}
		_, err := fmt.Fprintf(w, "No expectation: %s (--expect pass or fail makes it a check).\n", what)
		return err
	}
	_, err := fmt.Fprintf(w, "%d passed, %d failed.\n", d.Passed, d.Failed)
	return err
}

// renderRuleRuns writes rule runs (rule test with no rule, rule report
// with traces) and the totals.
func renderRuleRuns(w io.Writer, runs []core.RuleRun, passed, failed int) error {
	for _, run := range runs {
		if err := renderRuleResults(w, run.Rule+" ("+run.Object+")", run.Expression, run.Results); err != nil {
			return err
		}
		for _, is := range run.Issues {
			_, _ = fmt.Fprintf(w, "  does not type-check: %s (line %d, column %d)\n", printable(is.Message), is.Line, is.Column)
		}
		if run.Unchecked > 0 {
			_, _ = fmt.Fprintf(w, "  %d not run\n", run.Unchecked)
		}
	}
	_, err := fmt.Fprintf(w, "%d %s: %d passed, %d failed.\n", len(runs), textsafe.Plural(len(runs), "rule", "rules"), passed, failed)
	return err
}

func reportTraced(runs []core.RuleRun) bool {
	for _, run := range runs {
		for _, r := range run.Results {
			if r.Trace != nil {
				return true
			}
		}
	}
	return false
}

// traceWidth is the widest line a trace prints, and traceText the widest
// text column.
const (
	traceWidth = 100
	traceText  = 60
)

// renderRuleTrace writes a result's trace under it: the why, then each node
// but literals (their text is their value), indented by depth, * for a
// decided node, - for a skipped one, ! for an error, its value in one
// column; text and values cut to fit (the JSON has them whole).
func renderRuleTrace(w io.Writer, t *model.Trace) {
	if t.Omitted != "" {
		_, _ = fmt.Fprintf(w, "    no trace: %s\n", printable(t.Omitted))
		return
	}
	for _, y := range t.Why {
		_, _ = fmt.Fprintf(w, "    why: %s\n", printable(y))
	}
	type line struct{ text, value string }
	var lines []line
	col := 0
	for _, n := range t.Nodes {
		if n.Op == "literal" {
			continue
		}
		glyph := " "
		value := n.Shown
		switch {
		case n.State == model.TraceSkipped:
			glyph, value = "-", "not evaluated"
		case n.State == model.TraceError:
			glyph, value = "!", "error: "+strings.Join(strings.Fields(n.Error), " ")
		case n.Decided:
			glyph = "*"
		}
		if n.State == model.TraceError && n.Decided {
			glyph = "!"
		}
		one := n.TextLine
		if one == "" {
			one = strings.Join(strings.Fields(n.Text), " ")
		}
		text := glyph + " " + strings.Repeat("  ", n.Depth) + one
		text = clipText(printable(text), traceText)
		col = max(col, utf8.RuneCountInString(text))
		lines = append(lines, line{text, printable(value)})
	}
	for _, l := range lines {
		pad := strings.Repeat(" ", col-utf8.RuneCountInString(l.text))
		_, _ = fmt.Fprintln(w, clipText("    "+l.text+pad+"   "+l.value, traceWidth))
	}
	if t.Truncated != "" {
		_, _ = fmt.Fprintf(w, "    (the trace is cut: %s)\n", t.Truncated)
	}
}

// clipText cuts s to n code points, the last one ….
func clipText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// renderRuleResults writes one rule's (or payload's) results.
func renderRuleResults(w io.Writer, rule, expr string, results []model.TestResult) error {
	_, _ = fmt.Fprintf(w, "%s: %s\n", printable(rule), printable(expr))
	for i, r := range results {
		name := fmt.Sprint(i + 1)
		if r.Name != "" {
			name += " " + printable(r.Name)
		}
		line := "  " + name + ": " + r.Result
		if r.Expect != "" {
			line += " (expected " + r.Expect + ")"
		}
		if r.Error != "" {
			line += ": " + printable(r.Error)
		}
		_, _ = fmt.Fprintln(w, line)
		if r.Trace != nil {
			renderRuleTrace(w, r.Trace)
		}
	}
	return nil
}

// renderFlowRun shows a flow run: each instance's start, each step with
// what each machine did, the failure path or interruption, the end and
// the final objects.
func renderFlowRun(w io.Writer, d model.FlowRunOutput) {
	_, _ = fmt.Fprintf(w, "%s:\n", printable(d.Flow))
	for _, in := range d.Instances {
		line := "  " + printable(in.Instance)
		if in.Implicit {
			line += " (implicit)"
		}
		line += " starts " + flowStates(in.Machines)
		if in.Note != "" {
			line += " (" + printable(in.Note) + ")"
		}
		_, _ = fmt.Fprintln(w, line)
		for _, rr := range in.StartRules {
			_, _ = fmt.Fprintln(w, "      at the start: "+ruleLine(rr))
		}
	}
	for _, s := range d.Steps {
		renderFlowStep(w, s)
	}
	if it := d.Interruption; it != nil {
		line := fmt.Sprintf("  interruption %d: %s", it.Number, printable(it.When))
		if it.Compensation != "" {
			line += " (" + printable(it.Compensation) + ")"
		}
		_, _ = fmt.Fprintln(w, line)
		for _, dl := range it.Deliveries {
			renderFlowDelivery(w, "      ", dl)
		}
	}
	if d.Note != "" {
		_, _ = fmt.Fprintln(w, printable(d.Note)+".")
	}
	end := "Ended " + d.End
	if d.At > 0 {
		end += fmt.Sprintf(" at step %d (%s)", d.At, printable(d.AtStep))
	}
	_, _ = fmt.Fprintln(w, end+".")
	for _, fo := range d.Final {
		line := "  " + printable(fo.Instance) + ": " + flowStates(fo.Machines)
		if fo.Object != nil {
			line += " " + simValue(fo.Object)
		}
		_, _ = fmt.Fprintln(w, line)
		for _, u := range fo.Unchecked {
			_, _ = fmt.Fprintf(w, "      rule %s not checked: the object leaves out %s\n", printable(u.Rule), printable(strings.Join(u.Missing, ", ")))
		}
	}
}

// renderFlowStep shows one step of a run and the failure path it took.
func renderFlowStep(w io.Writer, s model.FlowRunStep) {
	head := fmt.Sprintf("  %d %s", s.Step, printable(s.Command))
	if s.Event != "" {
		head += ": " + printable(s.Event)
	}
	switch {
	case len(s.Instances) > 0:
		names := make([]string, len(s.Instances))
		for i, si := range s.Instances {
			names[i] = printable(si.Instance)
		}
		head += " to " + strings.Join(names, " and ")
	case s.Instance != "":
		head += " to " + printable(s.Instance)
	}
	head += ": " + s.Outcome
	if s.Note != "" {
		head += " (" + printable(s.Note) + ")"
	}
	_, _ = fmt.Fprintln(w, head)
	if len(s.Holding) > 0 {
		_, _ = fmt.Fprintln(w, "      holding the locks of "+printable(strings.Join(s.Holding, ", ")))
	}
	if len(s.Instances) > 0 {
		for _, si := range s.Instances {
			_, _ = fmt.Fprintln(w, "      "+printable(si.Instance)+":")
			renderFlowMachines(w, "          ", si.Machines, si.Changes, si.Rules)
		}
	} else {
		renderFlowMachines(w, "      ", s.Machines, s.Changes, s.Rules)
	}
	f := s.Failure
	if f == nil {
		return
	}
	line := fmt.Sprintf("      failure path %d: %s", f.Number, printable(f.When))
	if f.Compensation != "" {
		line += " (" + printable(f.Compensation) + ")"
	}
	_, _ = fmt.Fprintln(w, line)
	switch {
	case len(f.Deliveries) > 0:
		for _, dl := range f.Deliveries {
			renderFlowDelivery(w, "          ", dl)
		}
	case f.Delivery != nil:
		renderFlowDelivery(w, "          ", *f.Delivery)
	}
}

// flowStates is machines' states on one line: lifecycle Draft, payment Due.
func flowStates(ms []model.FlowRunState) string {
	if len(ms) == 0 {
		return "with no machine"
	}
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = printable(model.MachineName(m.Machine)) + " " + printable(m.State)
		if m.Terminal {
			parts[i] += " (terminal)"
		}
	}
	return strings.Join(parts, ", ")
}

// renderFlowDelivery shows a compensation event delivered to an instance.
func renderFlowDelivery(w io.Writer, indent string, dl model.FlowRunDelivery) {
	line := indent + printable(dl.Event) + " to " + printable(dl.Instance)
	if dl.Note != "" {
		line += " (" + printable(dl.Note) + ")"
	}
	_, _ = fmt.Fprintln(w, line)
	renderFlowMachines(w, indent+"    ", dl.Machines, dl.Changes, dl.Rules)
}

// renderFlowMachines shows what each machine did with an event, its
// guards, then the changes and rules.
func renderFlowMachines(w io.Writer, indent string, ms []model.FlowRunMachine, changes []model.SimChange, rules []model.SimRuleResult) {
	for _, m := range ms {
		line := fmt.Sprintf("%s%s: %s -> %s", indent, printable(model.MachineName(m.Machine)), printable(m.From), printable(m.To))
		if m.Outcome != model.SimFired {
			line = fmt.Sprintf("%s%s: %s in %s", indent, printable(model.MachineName(m.Machine)), m.Outcome, printable(m.From))
		}
		_, _ = fmt.Fprintln(w, line)
		for _, c := range m.Candidates {
			if c.Guard == "" && c.Error == "" {
				continue
			}
			if c.Guard == "" {
				_, _ = fmt.Fprintf(w, "%s    effects of %s: %s: %s\n", indent, printable(c.Transition), c.Result, printable(c.Error))
				continue
			}
			g := fmt.Sprintf("%s    guard of %s: %s: %s", indent, printable(c.Transition), printable(c.Guard), c.Result)
			if c.Error != "" {
				g += ": " + printable(c.Error)
			}
			_, _ = fmt.Fprintln(w, g)
		}
	}
	for _, ch := range changes {
		_, _ = fmt.Fprintf(w, "%sset %s: %s → %s\n", indent, printable(ch.Path), simValue(ch.Before), simValue(ch.After))
	}
	for _, rr := range rules {
		_, _ = fmt.Fprintln(w, indent+ruleLine(rr))
	}
}
