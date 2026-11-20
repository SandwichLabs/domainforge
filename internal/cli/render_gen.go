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
