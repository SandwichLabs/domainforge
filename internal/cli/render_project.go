package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

func renderProjectShow(w io.Writer, d core.ProjectShowOut) error {
	c := d.Counts
	var b strings.Builder
	fmt.Fprintf(&b, "%s  (%s, schema.org %s)\n", printable(d.Name), printable(d.Namespace), printable(d.SchemaorgVersion))
	n := func(k int, one, many string) string { return fmt.Sprintf("%d %s", k, textsafe.Plural(k, one, many)) }
	fmt.Fprintf(&b, "  %s, %s, %s, %s, %s, %s, %s\n", n(c.Contexts, "context", "contexts"), n(c.Objects, "object", "objects"),
		n(c.Machines, "machine", "machines"), n(c.Flows, "flow", "flows"), n(c.Rules, "rule", "rules"), n(c.Terms, "term", "terms"),
		n(c.Requirements, "requirement", "requirements"))
	fmt.Fprintf(&b, "  problems: %s, %s, %d info\n", n(d.Problems.Errors, "error", "errors"), n(d.Problems.Warnings, "warning", "warnings"), d.Problems.Info)
	if d.Generation != nil {
		fmt.Fprintf(&b, "  last generated: %s (%d files)\n", d.Generation.At, d.Generation.Files)
	} else {
		b.WriteString("  never generated\n")
	}
	var gens []string
	for _, g := range d.Generators {
		if g.Enabled {
			gens = append(gens, g.Name)
		}
	}
	fmt.Fprintf(&b, "  generators: %s\n", strings.Join(gens, ", "))
	_, err := io.WriteString(w, b.String())
	return err
}
