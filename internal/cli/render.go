package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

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
		// --quiet hides warnings and info, never an error
		// (docs/contract.md, Output).
		writeProblemsFolded(a.stderr, a.shown(problems), a.confirmWith(), !a.verbose)
		if !ok {
			return nil
		}
		if e, isEdit := data.(core.EditOut); isEdit {
			return renderEdit(w, e, toResolve(problems))
		}
		return renderText(w, data, a.verbose)
	}
}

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

// renderError reports an error that no operation rendered: a usage error, or
// a configuration error from setup.
func (a *app) renderError(err error) {
	env := contract.Failure[struct{}](err)
	_ = a.render(a.stdout, env, false, env.Problems, nil)
}

// shown is the problems text mode writes: with --quiet, the errors only.
func (a *app) shown(ps []contract.Problem) []contract.Problem {
	if !a.quiet {
		return ps
	}
	var out []contract.Problem
	for _, p := range ps {
		if p.Severity == contract.SeverityError {
			out = append(out, p)
		}
	}
	return out
}

// confirmWith is the flags that confirm the operation run (--yes before
// one ran).
func (a *app) confirmWith() string {
	if a.yesFlags == "" {
		return yesFlag
	}
	return a.yesFlags
}

// advisoryCodes are the info notes a run repeats whatever was asked:
// text mode folds each code's second and later ones into a count
// (docs/contract.md, Output). A code joins the list there first.
var advisoryCodes = map[string]bool{
	gen.CodeRuleExtension: true, gen.CodeRuleDocs: true, model.CodeMissingTerm: true,
}

// writeProblems writes problems for a terminal; a confirm.required one is
// followed by the flags that confirm it (core's messages name no flag).
func writeProblems(w io.Writer, ps []contract.Problem, yes string) {
	writeProblemsFolded(w, ps, yes, false)
}

// writeProblemsFolded is writeProblems; with fold, the advisory info
// problems of one code after the first are one line, a count.
func writeProblemsFolded(w io.Writer, ps []contract.Problem, yes string, fold bool) {
	counts := map[string]int{}
	if fold {
		for _, p := range ps {
			if p.Severity == contract.SeverityInfo && advisoryCodes[p.Code] {
				counts[p.Code]++
			}
		}
	}
	// Only infos fold and only they mark their code seen: a warning (or
	// error) sharing an advisory code always prints and hides no info.
	seen := map[string]bool{}
	for _, p := range ps {
		folds := counts[p.Code] > 1 && p.Severity == contract.SeverityInfo
		if folds {
			if seen[p.Code] {
				continue
			}
			seen[p.Code] = true
		}
		writeProblem(w, p, yes)
		if folds {
			_, _ = fmt.Fprintf(w, "  … and %d more %s (--verbose lists them)\n", counts[p.Code]-1, p.Code)
		}
	}
}

func writeProblem(w io.Writer, p contract.Problem, yes string) {
	{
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

// renderText writes an operation's data for humans. A new output type
// needs a case (docs/contract.md, Text output; TestText_NoYAMLFallback
// fails without one).
func renderText(w io.Writer, data any, verbose bool) error {
	return renderTextOr(w, data, verbose, yamlEncode)
}

// renderTextOr is renderText with the fallback for data that has no text
// form: YAML, a safety net only (TestText_NoYAMLFallback gives a fallback
// that fails).
func renderTextOr(w io.Writer, data any, verbose bool, fallback func(io.Writer, any) error) error {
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
			len(d.Files), textsafe.Plural(len(d.Files), "file", "files"))
		if len(d.Dirs) > 0 {
			head += fmt.Sprintf(" and %d empty %s", len(d.Dirs), textsafe.Plural(len(d.Dirs), "directory", "directories"))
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
		head := fmt.Sprintf("Created %d %s, updated %d.\n", len(d.Created), textsafe.Plural(len(d.Created), "element", "elements"), len(d.Updated))
		if d.DryRun {
			head = fmt.Sprintf("Would create %d %s and update %d.\n", len(d.Created), textsafe.Plural(len(d.Created), "element", "elements"), len(d.Updated))
		}
		return renderChanges(w, head, []string{b.String()}, d.Files, d.DryRun)
	case core.FmtOut:
		head := ""
		if d.Renamed > 0 {
			head = fmt.Sprintf("%s %d stale %s.\n", wouldBe(d.DryRun, "Rewrote", "Would rewrite"), d.Renamed, textsafe.Plural(d.Renamed, "name", "names"))
		}
		return renderChanges(w, head, nil, d.Files, d.DryRun)
	case core.GenOut:
		return renderGen(w, d, verbose)
	case core.GenTargetsOut:
		return table(w, "TARGET\tENABLED\tOUTPUT\tGENERATES\tON DISK\tSTATE", len(d.Targets), func(i int) string {
			t := d.Targets[i]
			return fmt.Sprintf("%s\t%t\t%s\t%d\t%d\t%s", t.Name, t.Enabled, printable(t.Output), t.Files, t.OnDisk, strings.ReplaceAll(t.State, "_", " "))
		})
	case core.TraceOut:
		return renderTrace(w, d)
	case core.GenCheckOut:
		return renderGenCheck(w, d)
	case core.ValidateOut:
		return renderValidate(w, d)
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
		return renderOther(w, data, verbose, fallback)
	}
}

// renderOther is renderTextOr's rest: the behaviour and show outputs,
// else the fallback.
func renderOther(w io.Writer, data any, verbose bool, fallback func(io.Writer, any) error) error {
	if done, err := renderBehaviour(w, data); done {
		return err
	}
	if done, err := renderShow(w, data, verbose); done {
		return err
	}
	return fallback(w, data)
}

// printable escapes control characters (an ANSI escape in a name, a
// carriage return) in user text before it reaches a terminal, as Go
// quotes them (\x1b, \r), and format characters as textsafe does.
func printable(s string) string {
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		case isControl(r):
			// A format character or a line or paragraph separator: \u and at
			// least four hex digits, past the BMP too (\ue0001), the one
			// escape internal/textsafe and the playground's dom.js write
			// (internal/textsafe/testdata/vectors.json pins all three).
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isControl reports a rune text output escapes: model.HiddenRune (a
// control character, a line or paragraph separator, or a format character)
// that would make a hand-written name read as something else.
func isControl(r rune) bool { return model.HiddenRune(r) }

func wouldBe(dryRun bool, done, would string) string {
	if dryRun {
		return would
	}
	return done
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
		fmt.Fprintf(&b, "%s %d %s:\n", wouldBe(dryRun, "Wrote", "Would write"), len(files), textsafe.Plural(len(files), "file", "files"))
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
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return err
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(yamlNumbers(generic)); err != nil {
		return err
	}
	return enc.Close()
}

// yamlNumbers turns the json.Numbers of a decoded document into int64
// where they are whole and fit, else float64, so a size reads 14274560 and
// not 1.427456e+07.
func yamlNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = yamlNumbers(e)
		}
	case []any:
		for i, e := range t {
			t[i] = yamlNumbers(e)
		}
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return n
		}
		f, _ := t.Float64()
		return f
	}
	return v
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
		// Written, with problems the write introduced (listed on stderr,
		// in no fixed order with stdout): say so, so an error line is not
		// read as a failure.
		head = fmt.Sprintf("%s %s; %d %s to resolve.\n", wouldBe(d.DryRun, v[0], v[1]), printable(d.Element),
			problems, textsafe.Plural(problems, "error", "errors"))
	}
	if normalisedOnly(d) {
		// gen enable|disable|set|unset that left domainforge.yaml as it
		// was but wrote the project's pending normalisation (a hand
		// rename moves a file).
		n := len(d.Files)
		head = fmt.Sprintf("%s %d %s; %s unchanged.\n", wouldBe(d.DryRun, "Normalised", "Would normalise"), n, textsafe.Plural(n, "file", "files"),
			printable(d.Element))
	}
	var b strings.Builder
	for i, e := range d.Also {
		rel := ""
		if i < len(d.AlsoRefs) && d.AlsoRefs[i].Relation != "" {
			rel = " (" + d.AlsoRefs[i].Relation + ")"
			if d.AlsoRefs[i].Relation == core.RelCreated {
				// Only an event a transition or step names is created
				// alongside, always empty: its guard's event.F does not
				// type-check until the field is added (docs/project-format.md, Hints).
				rel = " (created, no fields)"
			}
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

// renderValidate is validate's line; with errors it is the report of a
// failed validate --check (docs/contract.md, Checks).
func renderValidate(w io.Writer, d core.ValidateOut) error {
	if d.Errors > 0 {
		_, err := fmt.Fprintf(w, "Failed: %d files checked, %d %s, %d %s, %d info.\n",
			d.Files, d.Errors, textsafe.Plural(d.Errors, "error", "errors"), d.Warnings, textsafe.Plural(d.Warnings, "warning", "warnings"), d.Info)
		return err
	}
	_, err := fmt.Fprintf(w, "OK: %d files checked, %d %s, %d info.\n",
		d.Files, d.Warnings, textsafe.Plural(d.Warnings, "warning", "warnings"), d.Info)
	return err
}
