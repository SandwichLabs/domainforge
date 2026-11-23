package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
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
		return true, renderSimulation(w, d)
	case core.RuleTestOut:
		return true, renderRuleTest(w, d)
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
		for _, run := range d.Rules {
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
		_, err := fmt.Fprintf(w, "%d %s: %d passed, %d failed.\n", len(d.Rules), plural(len(d.Rules), "rule", "rules"), d.Passed, d.Failed)
		return err
	}
	if err := renderRuleResults(w, d.Rule, d.Expression, d.Results); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%d passed, %d failed.\n", d.Passed, d.Failed)
	return err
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
	}
	return nil
}
