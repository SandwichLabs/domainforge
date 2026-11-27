package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// genMarks are the TUI's file statuses.
var genMarks = map[string]string{"new": "+", "changed": "~", "unchanged": "=", "removed": "-", "stale": "!"}

// renderGen writes a generation: a summary, one line per file and, for a
// dry run, the diffs.
func renderGen(w io.Writer, d core.GenOut) error {
	var b strings.Builder
	t := d.Totals
	stale := ""
	if t.Stale > 0 {
		stale = fmt.Sprintf(", %d stale (left alone: remove by hand)", t.Stale)
	}
	fmt.Fprintf(&b, "%s: %d new, %d changed, %d unchanged, %d removed%s.\n",
		wouldBe(d.DryRun, "Generated", "Would generate"), t.New, t.Changed, t.Unchanged, t.Removed, stale)
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, f := range d.Files {
		note := ""
		switch {
		case f.Edited:
			note = "\tedited by hand"
		case f.Status == "stale":
			note = "\tstale: its target writes elsewhere now; left alone"
		}
		_, _ = fmt.Fprintf(tw, "  %s %s\t+%d -%d%s\n", genMarks[f.Status], printable(f.Path), f.Added, f.Removed, note)
	}
	for _, dir := range d.Dirs {
		_, _ = fmt.Fprintf(tw, "  - %s/\tempty directory\n", printable(dir.Path))
	}
	_ = tw.Flush()
	for _, f := range d.Files {
		if f.FullDiff != "" {
			b.WriteString("\n")
			b.WriteString(f.FullDiff)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// renderTrace writes where a generated line comes from: the element and
// each enclosing one, with its file and line; or, for a whole file, each
// run of lines.
func renderTrace(w io.Writer, d core.TraceOut) error {
	var b strings.Builder
	if d.Line > 0 {
		fmt.Fprintf(&b, "%s:%d  %s\n", printable(d.File), d.Line, printable(strings.TrimSpace(d.Text)))
	}
	for i, s := range d.Sources {
		fmt.Fprintf(&b, "%s%s  %s\n", strings.Repeat("  ", i+1), printable(s.Label), sourceAt(s.File, s.Line))
	}
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, r := range d.Ranges {
		_, _ = fmt.Fprintf(tw, "%d-%d\t%s\t%s\n", r.From, r.To, printable(r.Label), sourceAt(r.File, r.Line))
	}
	_ = tw.Flush()
	_, err := io.WriteString(w, b.String())
	return err
}

func sourceAt(file string, line int) string {
	if line > 0 {
		return fmt.Sprintf("%s:%d", printable(file), line)
	}
	return printable(file)
}

// renderGenCheck writes a gen check: the totals, a line per check, then
// the trace of each check that failed (a should-hold check violated) and
// what stopped each one that did not finish.
func renderGenCheck(w io.Writer, d core.GenCheckOut) error {
	var b strings.Builder
	t := d.Totals
	verdict := "Passed"
	if !d.Passed {
		verdict = "Failed"
	}
	unchecked := ""
	if t.Unchecked > 0 {
		unchecked = fmt.Sprintf(", %d unchecked", t.Unchecked)
	}
	fmt.Fprintf(&b, "%s: %d %s in %d %s: %d %s, %d %s reached, %d violated, %d unreached, %d not finished%s.\n",
		verdict, t.Checks, plural(t.Checks, "check", "checks"), len(d.Modules), plural(len(d.Modules), "module", "modules"),
		t.Holds, plural(t.Holds, "holds", "hold"), t.Reached, plural(t.Reached, "witness", "witnesses"), t.Violated, t.Unreached, t.Errors, unchecked)
	if d.Stale {
		b.WriteString("(gen/tla on disk is not what the model generates now: what it generates was checked.)\n")
	}
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "MODULE\tCHECK\tEXPECT\tVERDICT\tSTATES\tDEPTH\tTRUST")
	for _, m := range d.Modules {
		for _, c := range m.Checks {
			depth := "-"
			if c.Depth > 0 {
				depth = fmt.Sprint(c.Depth)
			}
			mark := ""
			if !c.Passed {
				mark = "  !"
			}
			name := printable(c.Name)
			if c.Derived {
				name += " (derived)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s%s\t%d\t%s\t%s\n", printable(m.Module), name, c.Expect, c.Verdict, mark,
				c.States, depth, c.Trust)
		}
	}
	_ = tw.Flush()
	for _, m := range d.Modules {
		for _, c := range m.Checks {
			switch {
			case c.Derived:
			case c.Verdict == "violated" && c.Expect == "holds":
				fmt.Fprintf(&b, "\n%s of %s (%s) is violated, %s:\n", printable(c.Name), printable(m.Module), printable(c.Source), c.Trust)
				writeCheckTrace(&b, c)
			case c.Verdict == "error" || c.Verdict == "unchecked":
				fmt.Fprintf(&b, "\n%s of %s was not checked to the end: %s\n", printable(c.Name), printable(m.Module), printable(c.Message))
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeCheckTrace(b *strings.Builder, c core.GenCheckRun) {
	for i, s := range c.Trace {
		if i > 0 && s.Index > c.Trace[i-1].Index+1 {
			fmt.Fprintf(b, "  ... %d states left out ...\n", s.Index-c.Trace[i-1].Index-1)
		}
		act := "Init"
		if s.Action != "" {
			act = s.Action
			if s.Line > 0 {
				act = fmt.Sprintf("%s (line %d)", s.Action, s.Line)
			}
		}
		mark := ""
		if c.Kind == "property" && s.Index-1 == c.Loop && !c.Stutter {
			mark = "  <- the cycle starts here"
		}
		fmt.Fprintf(b, "  %d. %s%s\n", s.Index, printable(act), mark)
		for _, v := range s.Changed {
			fmt.Fprintf(b, "       %s = %s\n", printable(v.Name), printable(v.Value))
		}
	}
	if c.Truncated {
		b.WriteString("  (the trace is cut: --report --json has the same cut; the long values end in ...)\n")
	}
	switch {
	case c.Kind == "property" && c.Stutter:
		b.WriteString("  then stutters forever\n")
	case c.Kind == "property" && c.Loop >= 0:
		fmt.Fprintf(b, "  then back to state %d\n", c.Loop+1)
	}
}
