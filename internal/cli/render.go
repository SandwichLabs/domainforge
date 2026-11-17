package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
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
		_, _ = fmt.Fprintf(w, "%s: %s\n", p.Severity, p.Message)
		if p.Location != "" {
			_, _ = fmt.Fprintf(w, "  at:  %s\n", p.Location)
		}
		if p.Hint != "" {
			_, _ = fmt.Fprintf(w, "  fix: %s\n", p.Hint)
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
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%.2f\t%s\n", h.ID, h.Kind, h.Score, strings.Join(h.Signals, ","))
		}
		return tw.Flush()
	default:
		return yamlEncode(w, data)
	}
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
