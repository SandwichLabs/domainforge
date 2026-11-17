package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// runOp runs one operation and renders its envelope. Every generated command
// calls it, so all operations report results and errors the same way.
func runOp[In, Out any](cmd *cobra.Command, a *app, op core.Op[In, Out], in In) error {
	env, err := op.Envelope(cmd.Context(), a.deps, in)
	var ce *contract.Error
	if err != nil && !errors.As(err, &ce) {
		a.deps.Log.Error("operation failed", "operation", op.Name, "error", err)
	}
	var data any
	if env.Data != nil {
		data = *env.Data
	}
	a.rendered = true
	if rerr := a.render(cmd.OutOrStdout(), env, env.OK, env.Problems, data); rerr != nil {
		return fmt.Errorf("render output: %w", rerr) // exit 70
	}
	return err
}

// render writes a result in the configured format. In json and yaml modes
// the whole envelope goes to stdout; in text mode the data goes to stdout
// and problems to stderr.
func (a *app) render(w io.Writer, env any, ok bool, problems []contract.Problem, data any) error {
	switch a.cfg.Output {
	case config.OutputJSON:
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(env)
	case config.OutputYAML:
		return yamlEncode(w, env)
	default:
		if !a.quiet || !ok {
			writeProblems(a.stderr, problems)
		}
		if !ok {
			return nil
		}
		return renderText(w, data)
	}
}

// renderError reports an error that no operation rendered: a usage error, or
// a configuration error from setup.
func (a *app) renderError(err error) {
	env := contract.Failure[struct{}](err)
	_ = a.render(a.stdout, env, false, env.Problems, nil)
}

func writeProblems(w io.Writer, ps []contract.Problem) {
	for _, p := range ps {
		_, _ = fmt.Fprintf(w, "%s: %s\n", p.Severity, printable(p.Message))
		if p.Location != "" {
			_, _ = fmt.Fprintf(w, "  at:  %s\n", printable(p.Location))
		}
		if p.Hint != "" {
			_, _ = fmt.Fprintf(w, "  fix: %s\n", printable(p.Hint))
		}
	}
}

// renderText writes an operation's data for humans. Add a case when a new
// output type deserves better than the YAML fallback.
func renderText(w io.Writer, data any) error {
	switch d := data.(type) {
	case buildinfo.Info:
		_, err := fmt.Fprintf(w, "domainforge %s (commit %s, built %s, %s, %s)\n",
			d.Version, d.Commit, d.Date, d.GoVersion, d.Platform)
		return err
	case core.SchemaSearchOut:
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintf(tw, "ID\tKIND\tSCORE\tSIGNALS\n")
		for _, h := range d.Results {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%.3f\t%s\n", h.ID, h.Kind, h.Score, strings.Join(h.Signals, ","))
		}
		return tw.Flush()
	case core.SchemaTerm:
		return renderTerm(w, d)
	case core.SchemaTreeOut:
		return renderTree(w, d)
	case core.InitOut:
		verb := "Created"
		if d.DryRun {
			verb = "Would create"
		}
		return renderChanges(w, fmt.Sprintf("%s the project %s (namespace %s, schema.org %s).\n",
			verb, printable(d.Name), printable(d.Namespace), printable(d.SchemaorgVersion)), nil, d.Files, d.DryRun)
	case core.ApplyOut:
		var b strings.Builder
		for _, e := range d.Created {
			fmt.Fprintf(&b, "  + %s\n", printable(e))
		}
		for _, e := range d.Updated {
			fmt.Fprintf(&b, "  ~ %s\n", printable(e))
		}
		head := fmt.Sprintf("Created %d %s, updated %d.\n", len(d.Created), plural(len(d.Created), "element", "elements"), len(d.Updated))
		if d.DryRun {
			head = fmt.Sprintf("Would create %d %s and update %d.\n", len(d.Created), plural(len(d.Created), "element", "elements"), len(d.Updated))
		}
		return renderChanges(w, head, []string{b.String()}, d.Files, d.DryRun)
	case core.FmtOut:
		head := ""
		if d.Renamed > 0 {
			head = fmt.Sprintf("%s %d stale %s.\n", wouldBe(d.DryRun, "Rewrote", "Would rewrite"), d.Renamed, plural(d.Renamed, "name", "names"))
		}
		return renderChanges(w, head, nil, d.Files, d.DryRun)
	case core.ValidateOut:
		_, err := fmt.Fprintf(w, "OK: %d files checked, %d %s, %d info.\n",
			d.Files, d.Warnings, plural(d.Warnings, "warning", "warnings"), d.Info)
		return err
	case model.Document:
		b, err := model.EncodeDocument(&d)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	default:
		return yamlEncode(w, data)
	}
}

// printable escapes control characters (an ANSI escape in a name, a
// carriage return) in user text before it reaches a terminal.
func printable(s string) string {
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if isControl(r) {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isControl(r rune) bool {
	return unicode.IsControl(r) || r == 0x2028 || r == 0x2029
}

func wouldBe(dryRun bool, done, would string) string {
	if dryRun {
		return would
	}
	return done
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// renderChanges writes a summary line, any extra sections, the files a
// write touched and, for a dry run, their diffs.
func renderChanges(w io.Writer, head string, sections []string, files []core.FileChange, dryRun bool) error {
	var b strings.Builder
	b.WriteString(head)
	for _, s := range sections {
		b.WriteString(s)
	}
	if len(files) == 0 {
		b.WriteString("No files to change.\n")
	} else {
		fmt.Fprintf(&b, "%s %d %s:\n", wouldBe(dryRun, "Wrote", "Would write"), len(files), plural(len(files), "file", "files"))
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, f := range files {
			path := printable(f.Path)
			if f.From != "" {
				path += " (from " + printable(f.From) + ")"
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t+%d -%d\n", f.Op, path, f.Added, f.Removed)
		}
		_ = tw.Flush()
	}
	if dryRun {
		for _, f := range files {
			if f.Diff != "" {
				b.WriteString("\n")
				b.WriteString(f.Diff)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// yamlEncode writes v as YAML using its JSON field names.
func yamlEncode(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var generic any
	if err := json.Unmarshal(b, &generic); err != nil {
		return err
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(generic); err != nil {
		return err
	}
	return enc.Close()
}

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
