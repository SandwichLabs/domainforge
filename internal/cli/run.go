package cli

import (
	"bufio"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// runOp runs one operation and renders its envelope. Every generated command
// calls it, so all operations report results and errors the same way.
func runOp[In, Out any](cmd *cobra.Command, a *app, op core.Op[In, Out], in In) error {
	if captured(a, op.Name, in) {
		return nil
	}
	a.yesFlags = confirmFlags(in)
	env, err := op.Envelope(cmd.Context(), a.deps, in)
	if err != nil && a.canConfirm(err, in) {
		if shown := contract.ProblemsOf(err)[1:]; a.confirm(cmd, err) && setYes(&in) {
			env, err = op.Envelope(cmd.Context(), a.deps, in)
			// Text mode: what would break was just shown; do not repeat it.
			env.Problems = slices.DeleteFunc(env.Problems, func(p contract.Problem) bool { return slices.Contains(shown, p) })
		} else {
			// Declined: what would break was just shown; report the refusal only.
			env.Problems = env.Problems[:1]
		}
	}
	if c := cancelled(err); c != nil {
		err, env = c, contract.Failure[Out](c)
	}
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
	// A check that did not pass: text mode also shows what it found (the
	// diff), which the envelope does not carry (docs/contract.md, Checks).
	var cf *core.CheckFailure
	if !env.OK && errors.As(err, &cf) && cf.Report != nil && a.cfg.Output == config.OutputText && !a.quiet {
		if rerr := renderText(cmd.OutOrStdout(), cf.Report, a.verbose); rerr != nil {
			return fmt.Errorf("render output: %w", rerr) // exit 70
		}
	}
	if env.OK && a.opts.Results != nil {
		a.opts.Results(op.Name, data)
	}
	return err
}

// canConfirm reports whether the CLI may ask on the terminal to go ahead
// with a destructive write that core refused for want of yes
// (confirm.required): in text mode, without --no-input, with stdin and
// stderr (where the question goes) both terminals. Agents and scripts get
// the error, which lists what would break, and pass --yes. Never for an
// operation that needs more than yes (project delete's typed name): a y/N
// it would then refuse helps no one, so the error names the flags.
func (a *app) canConfirm(err error, in any) bool {
	ps := contract.ProblemsOf(err)
	return len(ps) > 0 && ps[0].Code == core.CodeConfirmRequired && a.opts.Interactive && a.opts.StderrTerminal &&
		!a.cfg.NoInput && a.cfg.Output == config.OutputText && confirmFlags(in) == yesFlag
}

// yesFlag is what confirms a confirm.required problem; confirmFlags adds
// --confirm-name for an input that takes the name typed (project delete).
const yesFlag = "--yes"

// confirmFlags are the flags that confirm in's operation, keyed on its
// input's fields, never on core's wording.
func confirmFlags(in any) string {
	v := reflect.ValueOf(in)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() == reflect.Struct && v.FieldByName("ConfirmName").IsValid() {
		return yesFlag + " --confirm-name NAME"
	}
	return yesFlag
}

// confirm says what needs confirming in a few words (core's message up to
// its first : or ;), lists what it would break, and asks whether to go
// ahead.
func (a *app) confirm(cmd *cobra.Command, err error) bool {
	ps := contract.ProblemsOf(err)
	short := ps[0].Message
	if i := strings.IndexAny(short, ":;"); i > 0 {
		short = short[:i]
	}
	_, _ = fmt.Fprintf(a.stderr, "%s\n", printable(short))
	writeProblems(a.stderr, ps[1:], yesFlag)
	_, _ = fmt.Fprint(a.stderr, "Go ahead? [y/N] ")
	line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// setYes sets an operation input's Yes field, if it has one.
func setYes[In any](in *In) bool {
	v := reflect.ValueOf(in).Elem()
	if v.Kind() != reflect.Struct {
		return false
	}
	f := v.FieldByName("Yes")
	if !f.IsValid() || f.Kind() != reflect.Bool || !f.CanSet() {
		return false
	}
	f.SetBool(true)
	return true
}
