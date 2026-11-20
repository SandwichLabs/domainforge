package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// renderCatalog lists the commands, or describes the one asked for.
func renderCatalog(w io.Writer, c core.Catalog) error {
	if len(c.Operations) != 1 {
		return table(w, "COMMAND\tMCP TOOL\tSUMMARY", len(c.Operations), func(i int) string {
			op := c.Operations[i]
			tool := "-"
			if op.Tool != nil {
				tool = *op.Tool
			}
			return op.Command + "\t" + tool + "\t" + op.Summary
		})
	}
	op := c.Operations[0]
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n  %s\n", op.Usage, op.Summary)
	if op.Tool != nil {
		fmt.Fprintf(&b, "  MCP tool: %s\n", *op.Tool)
	}
	switch {
	case op.ReadOnly:
		b.WriteString("  Read-only.\n")
	case op.Destructive:
		b.WriteString("  Destructive: its removals (and overwrites of hand edits) need --yes.\n")
	}
	if len(op.Flags) > 0 {
		b.WriteString("\nFlags:\n")
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, f := range op.Flags {
			name := "--" + f.Name
			if f.Short != "" {
				name = "-" + f.Short + ", " + name
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", name, f.Type, f.Usage)
		}
		_ = tw.Flush()
	}
	fmt.Fprintf(&b, "\nOutput: %s (--json for the schemas)\n", op.OutputType)
	_, err := io.WriteString(w, b.String())
	return err
}

func renderAgentInit(w io.Writer, d core.AgentInitOut) error {
	head := ""
	if d.Action == core.ActionUnchanged {
		head = "Agent guidance is up to date.\n"
	}
	var b strings.Builder
	b.WriteString("\nConnect an MCP client:\n")
	for _, m := range d.MCP {
		fmt.Fprintf(&b, "  %s", m.Client)
		if m.File != "" {
			fmt.Fprintf(&b, " (%s)", m.File)
		}
		b.WriteString(":\n")
		if m.Command != "" {
			fmt.Fprintf(&b, "    %s\n", m.Command)
		}
		if m.Config != "" && m.Command == "" {
			for _, line := range strings.Split(strings.TrimRight(m.Config, "\n"), "\n") {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
	}
	if d.Action == core.ActionUnchanged {
		_, err := io.WriteString(w, head+b.String())
		return err
	}
	if err := renderChanges(w, head, nil, d.Files, d.DryRun); err != nil {
		return err
	}
	_, err := io.WriteString(w, b.String())
	return err
}
