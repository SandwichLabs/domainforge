package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/SandwichLabs/domainforge/internal/core"
)

func renderTerm(w io.Writer, t core.SchemaTerm) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  (%s, %s)\n", t.ID, t.Kind, t.Section)
	if t.SupersededBy != "" {
		fmt.Fprintf(&b, "superseded by %s\n", t.SupersededBy)
	}
	if t.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", t.Description)
	}
	if len(t.Parents) > 0 {
		fmt.Fprintf(&b, "\nParents: %s\n", joinRefs(t.Parents))
	}
	writeProps := func(title string, props []core.PropertyRef) {
		fmt.Fprintf(&b, "\n%s\n", title)
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, p := range props {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\n", p.Label, strings.Join(trimSchema(p.Range), ", "))
		}
		_ = tw.Flush()
	}
	if len(t.Properties) > 0 {
		writeProps("Properties:", t.Properties)
	}
	for _, in := range t.Inherited {
		writeProps("From "+in.From.Label+":", in.Properties)
	}
	if len(t.Members) > 0 {
		fmt.Fprintf(&b, "\nMembers: %s\n", joinRefs(t.Members))
	}
	if len(t.Domain) > 0 {
		fmt.Fprintf(&b, "\nUsed on: %s\n", joinRefs(t.Domain))
	}
	if len(t.Range) > 0 {
		fmt.Fprintf(&b, "Values:  %s\n", joinRefs(t.Range))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func renderTree(w io.Writer, t core.SchemaTreeOut) error {
	var b strings.Builder
	for _, path := range t.Ancestors {
		fmt.Fprintf(&b, "%s >\n", joinRefsWith(path, " > "))
	}
	fmt.Fprintf(&b, "%s  (%s)\n", t.Term.Label, t.Term.Kind)
	for _, d := range t.Descendants {
		fmt.Fprintf(&b, "%s%s\n", strings.Repeat("  ", d.Depth), d.Label)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func joinRefs(refs []core.TermRef) string { return joinRefsWith(refs, ", ") }

func joinRefsWith(refs []core.TermRef, sep string) string {
	labels := make([]string, len(refs))
	for i, r := range refs {
		labels[i] = r.Label
	}
	return strings.Join(labels, sep)
}

func trimSchema(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strings.TrimPrefix(id, "schema:")
	}
	return out
}

func renderSuggest(w io.Writer, d core.SchemaSuggestOut) error {
	var b strings.Builder
	if d.Batch {
		return renderSuggestBatch(w, d)
	}
	if d.Type == "" {
		fmt.Fprintf(&b, "Types for %s (%s):\n", printable(d.For), d.Mode)
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, h := range d.Types {
			_, _ = fmt.Fprintf(tw, "  %s\t%.3f\n", h.ID, h.Score)
		}
		_ = tw.Flush()
		_, err := io.WriteString(w, b.String())
		return err
	}
	fmt.Fprintf(&b, "%s as %s (%s):\n", printable(d.For), d.Type, d.Mode)
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, f := range d.Fields {
		now := f.Schema
		if f.Custom {
			now = "custom"
		}
		cands := make([]string, len(f.Candidates))
		for i, c := range f.Candidates {
			cands[i] = fmt.Sprintf("%s %.2f", c.ID, c.Score)
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", printable(f.Field), printable(f.Type), printable(now), strings.Join(cands, ", "))
	}
	_ = tw.Flush()
	_, err := io.WriteString(w, b.String())
	return err
}

// renderSuggestBatch is one line per row: an object's best types, or a
// field's best properties of its object's type.
func renderSuggestBatch(w io.Writer, d core.SchemaSuggestOut) error {
	var b strings.Builder
	scope := "every object"
	if d.For != "" {
		scope = printable(d.For)
	}
	rows := "rows"
	if len(d.Targets) == 1 {
		rows = "row"
	}
	fmt.Fprintf(&b, "Suggestions for %s (%s, %d %s):\n", scope, d.Mode, len(d.Targets), rows)
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, t := range d.Targets {
		var cands []string
		what := "types"
		if t.Kind == "field" {
			what = "as " + t.Type
			for _, c := range t.Candidates {
				cands = append(cands, fmt.Sprintf("%s %.2f", c.ID, c.Score))
			}
		} else {
			for _, h := range t.Types {
				cands = append(cands, fmt.Sprintf("%s %.2f", h.ID, h.Score))
			}
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", printable(t.Target), printable(what), strings.Join(cands, ", "))
	}
	_ = tw.Flush()
	_, err := io.WriteString(w, b.String())
	return err
}
