package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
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
			writeProblems(a.stderr, problems, a.confirmWith())
		}
		if !ok {
			return nil
		}
		if e, isEdit := data.(core.EditOut); isEdit {
			return renderEdit(w, e, toResolve(problems))
		}
		return renderText(w, data)
	}
}

// renderError reports an error that no operation rendered: a usage error, or
// a configuration error from setup.
// cancelled is err as run.cancelled when it is an untyped context
// cancellation: a cancelled run is not a bug (exit 70) and is not logged
// as one. Nil otherwise.
func cancelled(err error) *contract.Error {
	var ce *contract.Error
	if err == nil || errors.As(err, &ce) || !errors.Is(err, context.Canceled) {
		return nil
	}
	return contract.Cancelled(err)
}

func (a *app) renderError(err error) {
	env := contract.Failure[struct{}](err)
	_ = a.render(a.stdout, env, false, env.Problems, nil)
}

// confirmWith is the flags that confirm the operation run (--yes before
// one ran).
func (a *app) confirmWith() string {
	if a.yesFlags == "" {
		return yesFlag
	}
	return a.yesFlags
}

// writeProblems writes problems for a terminal; a confirm.required one is
// followed by the flags that confirm it (core's messages name no flag).
func writeProblems(w io.Writer, ps []contract.Problem, yes string) {
	for _, p := range ps {
		msg := p.Message
		if p.Code == core.CodeConfirmRequired {
			msg += " (" + yes + ")"
		}
		_, _ = fmt.Fprintf(w, "%s: %s\n", p.Severity, printable(msg))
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
	case core.ProjectListOut:
		return table(w, "NAME\tPATH\tLAST OPENED\tSTATE", len(d.Projects), func(i int) string {
			p := d.Projects[i]
			state := "active"
			switch {
			case !p.Exists:
				state = "missing"
			case p.Archived:
				state = "archived"
			}
			return printable(p.Name) + "\t" + printable(p.Path) + "\t" + p.LastOpened + "\t" + state
		})
	case core.ProjectShowOut:
		return renderProjectShow(w, d)
	case core.ProjectRegOut:
		state := "not in the list"
		switch {
		case d.Registered && d.Archived:
			state = "archived"
		case d.Registered:
			state = "in the list"
		}
		verb := wouldBe(d.DryRun, "Now", "Would be")
		if !d.Changed {
			verb = "Unchanged:"
		}
		_, err := fmt.Fprintf(w, "%s %s (%s): %s.\n", verb, printable(d.Path), printable(d.Name), state)
		return err
	case core.ProjectDuplicateOut:
		return renderChanges(w, fmt.Sprintf("%s %s as the project %s in %s (namespace %s).\n",
			wouldBe(d.DryRun, "Copied", "Would copy"), printable(d.Source), printable(d.Name), printable(d.Path), printable(d.Namespace)), nil, d.Files, d.DryRun)
	case core.ProjectDeleteOut:
		head := fmt.Sprintf("%s the project %s: %d %s", wouldBe(d.DryRun, "Deleted", "Would delete"), printable(d.Name),
			len(d.Files), plural(len(d.Files), "file", "files"))
		if len(d.Dirs) > 0 {
			head += fmt.Sprintf(" and %d empty %s", len(d.Dirs), plural(len(d.Dirs), "directory", "directories"))
		}
		return renderChanges(w, head+".\n", nil, d.Files, d.DryRun)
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
	case core.GenOut:
		return renderGen(w, d)
	case core.GenTargetsOut:
		return table(w, "TARGET\tENABLED\tOUTPUT\tFILES\tSTATE", len(d.Targets), func(i int) string {
			t := d.Targets[i]
			return fmt.Sprintf("%s\t%t\t%s\t%d\t%s", t.Name, t.Enabled, printable(t.Output), t.Files, strings.ReplaceAll(t.State, "_", " "))
		})
	case core.TraceOut:
		return renderTrace(w, d)
	case core.ValidateOut:
		_, err := fmt.Fprintf(w, "OK: %d files checked, %d %s, %d info.\n",
			d.Files, d.Warnings, plural(d.Warnings, "warning", "warnings"), d.Info)
		return err
	case core.EditOut:
		return renderEdit(w, d, 0)
	case core.ContextListOut:
		return table(w, "NAME\tOBJECTS\tRELATIONS\tDESCRIPTION", len(d.Contexts), func(i int) string {
			c := d.Contexts[i]
			return fmt.Sprintf("%s\t%d\t%d\t%s", printable(c.Name), c.Objects, c.Relations, printable(c.Description))
		})
	case core.ObjectListOut:
		return table(w, "OBJECT\tKIND\tFIELDS\tSCHEMA", len(d.Objects), func(i int) string {
			o := d.Objects[i]
			return fmt.Sprintf("%s.%s\t%s\t%d\t%s", printable(o.Context), printable(o.Name), o.Kind, o.Fields, printable(o.Schema))
		})
	case core.TermListOut:
		return table(w, "TERM\tDEFINITION", len(d.Terms), func(i int) string {
			return printable(d.Terms[i].Name) + "\t" + printable(d.Terms[i].Definition)
		})
	case core.ReqListOut:
		return table(w, "ID\tSTATUS\tTITLE", len(d.Requirements), func(i int) string {
			q := d.Requirements[i]
			return q.ID + "\t" + printable(q.Status) + "\t" + printable(q.Title)
		})
	case core.SchemaSuggestOut:
		return renderSuggest(w, d)
	case core.Catalog:
		return renderCatalog(w, d)
	case core.AgentInitOut:
		return renderAgentInit(w, d)
	case core.ConfigSetting:
		_, err := fmt.Fprintf(w, "%s  (%s)\n", printable(d.Value), d.Source)
		return err
	case core.ConfigListOut:
		return table(w, "KEY\tVALUE\tSOURCE", len(d.Settings), func(i int) string {
			c := d.Settings[i]
			return c.Key + "\t" + printable(c.Value) + "\t" + c.Source
		})
	case core.ConfigSetOut:
		verb := map[string]string{core.ActionCreated: "Created %s with %s = %s.\n", core.ActionUpdated: "Set %[2]s = %[3]s in %[1]s.\n",
			core.ActionUnchanged: "Unchanged: %[2]s is already %[3]s in %[1]s.\n"}[d.Action]
		if d.DryRun && d.Action != core.ActionUnchanged {
			verb = "Would set %[2]s = %[3]s in %[1]s.\n"
		}
		_, err := fmt.Fprintf(w, verb, printable(d.Path), d.Key, printable(d.Value))
		return err
	case core.ConfigPathOut:
		_, err := fmt.Fprintf(w, "user     %s  (%s, %s)\nproject  %s\n", printable(d.User), d.UserFrom, existsWord(d.UserExists),
			projectPathLine(d))
		return err
	case model.Document:
		b, err := model.EncodeDocument(&d)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	default:
		if done, err := renderBehaviour(w, data); done {
			return err
		}
		return yamlEncode(w, data)
	}
}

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

// isControl reports a rune text output escapes: a control character, a
// line or paragraph separator, or a format character (Cf: bidirectional
// controls, zero-width characters, a byte order mark) that would make a
// hand-written name read as something else.
func isControl(r rune) bool {
	return unicode.IsControl(r) || r == 0x2028 || r == 0x2029 || unicode.Is(unicode.Cf, r)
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

// table writes a header and n rows, tab-separated columns aligned.
func table(w io.Writer, header string, n int, row func(i int) string) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, header)
	for i := range n {
		_, _ = fmt.Fprintln(tw, row(i))
	}
	return tw.Flush()
}

// renderEdit reports a CRUD write: what happened to which element, then
// the files (with diffs on a dry run).
// toResolve counts the errors a successful write reported: semantic
// problems it introduced (a reference to an object not made yet).
func toResolve(ps []contract.Problem) int {
	n := 0
	for _, p := range ps {
		if p.Severity == contract.SeverityError {
			n++
		}
	}
	return n
}

func renderEdit(w io.Writer, d core.EditOut, problems int) error {
	verbs := map[string][2]string{
		core.ActionCreated:   {"Created", "Would create"},
		core.ActionUpdated:   {"Updated", "Would update"},
		core.ActionRenamed:   {"Renamed", "Would rename"},
		core.ActionMoved:     {"Moved", "Would move"},
		core.ActionRemoved:   {"Removed", "Would remove"},
		core.ActionUnchanged: {"Unchanged:", "Unchanged:"},
	}
	v := verbs[d.Action]
	head := fmt.Sprintf("%s %s.\n", wouldBe(d.DryRun, v[0], v[1]), printable(d.Element))
	if problems > 0 && d.Action != core.ActionUnchanged {
		// Written, with problems the write introduced (shown above on
		// stderr): say so, so an error line is not read as a failure.
		head = fmt.Sprintf("%s %s, with %d %s to resolve (shown above).\n", wouldBe(d.DryRun, v[0], v[1]), printable(d.Element),
			problems, plural(problems, "error", "errors"))
	}
	if normalisedOnly(d) {
		// gen enable|disable|set|unset that left domainforge.yaml as it
		// was but wrote the project's pending normalisation (a hand
		// rename moves a file).
		n := len(d.Files)
		head = fmt.Sprintf("%s %d %s; %s unchanged.\n", wouldBe(d.DryRun, "Normalised", "Would normalise"), n, plural(n, "file", "files"),
			printable(d.Element))
	}
	var b strings.Builder
	for i, e := range d.Also {
		rel := ""
		if i < len(d.AlsoRefs) && d.AlsoRefs[i].Relation != "" {
			rel = " (" + d.AlsoRefs[i].Relation + ")"
		}
		fmt.Fprintf(&b, "  also %s%s\n", printable(e), rel)
	}
	if d.Action == core.ActionUnchanged {
		_, err := io.WriteString(w, head+b.String())
		return err
	}
	return renderChanges(w, head, []string{b.String()}, d.Files, d.DryRun)
}

// normalisedOnly reports whether a gen: write left domainforge.yaml as it
// was and wrote only other files.
func normalisedOnly(d core.EditOut) bool {
	if d.Action == core.ActionUnchanged || (d.ElementRef.Kind != "setting" && d.ElementRef.Kind != "target") || len(d.Files) == 0 {
		return false
	}
	for _, f := range d.Files {
		if f.Path == "domainforge.yaml" || f.From == "domainforge.yaml" {
			return false
		}
	}
	return true
}

func renderSuggest(w io.Writer, d core.SchemaSuggestOut) error {
	var b strings.Builder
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

func existsWord(ok bool) string {
	if ok {
		return "exists"
	}
	return "missing"
}

func projectPathLine(d core.ConfigPathOut) string {
	if d.Project == "" {
		return "(no project directory)"
	}
	return printable(d.Project) + "  (" + existsWord(d.ProjectExists) + ")"
}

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

// renderSimulation shows each event and what it did: the transition that
// fired, or why none did, with each candidate's guard.
func renderSimulation(w io.Writer, d model.SimOutput) error {
	_, _ = fmt.Fprintf(w, "%s from %s:\n", printable(d.Machine), printable(d.Start))
	for _, s := range d.Steps {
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
				continue
			}
			line := fmt.Sprintf("      guard of %s: %s: %s", printable(c.Transition), printable(c.Guard), c.Result)
			if c.Error != "" {
				line += ": " + printable(c.Error)
			}
			_, _ = fmt.Fprintln(w, line)
		}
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

func renderRuleTest(w io.Writer, d core.RuleTestOut) error {
	_, _ = fmt.Fprintf(w, "%s: %s\n", printable(d.Rule), printable(d.Expression))
	for i, r := range d.Results {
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
	_, err := fmt.Fprintf(w, "%d passed, %d failed.\n", d.Passed, d.Failed)
	return err
}

func renderProjectShow(w io.Writer, d core.ProjectShowOut) error {
	c := d.Counts
	var b strings.Builder
	fmt.Fprintf(&b, "%s  (%s, schema.org %s)\n", printable(d.Name), printable(d.Namespace), printable(d.SchemaorgVersion))
	n := func(k int, one, many string) string { return fmt.Sprintf("%d %s", k, plural(k, one, many)) }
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
