package cli

// The text forms of the show, check and list outputs that had none
// (docs/contract.md, Text output): a headline, aligned key/value rows in
// the struct's order, then a section per list; empty values, false flags
// and empty lists left out; meta URIs only with --verbose.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// sheet collects a text form: rows, then sections, written at once.
type sheet struct {
	w       io.Writer
	verbose bool
	rows    [][2]string
	parts   []func(io.Writer)
}

func newSheet(w io.Writer, verbose bool, headline string) *sheet {
	_, _ = fmt.Fprintln(w, headline)
	return &sheet{w: w, verbose: verbose}
}

// row adds a key/value row; an empty value is left out.
func (s *sheet) row(key, value string) {
	if value != "" {
		s.rows = append(s.rows, [2]string{key, printable(value)})
	}
}

// list adds a row joining values; none is left out.
func (s *sheet) list(key string, values []string) { s.row(key, strings.Join(values, ", ")) }

// uri adds the uri row with --verbose only.
func (s *sheet) uri(u string) {
	if s.verbose {
		s.row("uri", u)
	}
}

// table adds a section: its heading and a table indented two spaces; no
// rows, no section.
func (s *sheet) table(heading, header string, n int, row func(i int) []string) {
	if n == 0 {
		return
	}
	s.parts = append(s.parts, func(w io.Writer) {
		_, _ = fmt.Fprintln(w, heading+":")
		var b bytes.Buffer
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "  "+header)
		for i := range n {
			cells := row(i)
			for j := range cells {
				cells[j] = printable(cells[j])
			}
			_, _ = fmt.Fprintln(tw, "  "+strings.Join(cells, "\t"))
		}
		_ = tw.Flush()
		writeTrimmed(w, &b)
	})
}

// col is a column of a section's table: its header and its cell per
// row. An optional column whose every cell is empty is left out, as an
// empty row is (docs/contract.md, Text output); a verbose one prints only
// with --verbose.
type col struct {
	head     string
	cell     func(i int) string
	optional bool
	verbose  bool
}

// always is a column always shown, optional one left out when empty,
// verboseOnly one shown only with --verbose (and then left out when
// empty).
func always(head string, cell func(i int) string) col { return col{head: head, cell: cell} }
func optional(head string, cell func(i int) string) col {
	return col{head: head, cell: cell, optional: true}
}
func verboseOnly(head string, cell func(i int) string) col {
	return col{head: head, cell: cell, verbose: true, optional: true}
}

// columns adds a section of n rows over cols, leaving out the optional
// columns with nothing in them and, without --verbose, the verbose ones.
func (s *sheet) columns(heading string, n int, cols ...col) {
	var keep []col
	for _, cl := range cols {
		if cl.verbose && !s.verbose {
			continue
		}
		if cl.optional {
			empty := true
			for i := range n {
				if cl.cell(i) != "" {
					empty = false
					break
				}
			}
			if empty {
				continue
			}
		}
		keep = append(keep, cl)
	}
	heads := make([]string, len(keep))
	for j, cl := range keep {
		heads[j] = cl.head
	}
	s.table(heading, strings.Join(heads, "\t"), n, func(i int) []string {
		cells := make([]string, len(keep))
		for j, cl := range keep {
			cells[j] = cl.cell(i)
		}
		return cells
	})
}

// lines adds a section of one line per item.
func (s *sheet) lines(heading string, items []string) {
	if len(items) == 0 {
		return
	}
	s.parts = append(s.parts, func(w io.Writer) {
		_, _ = fmt.Fprintln(w, heading+":")
		for _, it := range items {
			_, _ = fmt.Fprintln(w, "  "+printable(it))
		}
	})
}

// text adds a section of free text, indented.
func (s *sheet) text(heading, body string) {
	if strings.TrimSpace(body) == "" {
		return
	}
	s.parts = append(s.parts, func(w io.Writer) {
		_, _ = fmt.Fprintln(w, heading+":")
		for l := range strings.SplitSeq(strings.TrimRight(body, "\n"), "\n") {
			_, _ = fmt.Fprintln(w, "  "+printable(l))
		}
	})
}

func (s *sheet) done() error {
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, r := range s.rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", r[0], r[1])
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	writeTrimmed(s.w, &b)
	for _, p := range s.parts {
		p(s.w)
	}
	return nil
}

// yesNo is a table cell's flag: a blank cell would read as a column
// shifted left.
// writeTrimmed writes b's lines without the blanks a table pads its last
// columns with.
func writeTrimmed(w io.Writer, b *bytes.Buffer) {
	if b.Len() == 0 {
		return
	}
	for l := range strings.SplitSeq(strings.TrimSuffix(b.String(), "\n"), "\n") {
		_, _ = fmt.Fprintln(w, strings.TrimRight(l, " "))
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

// oneJSON is v as one line of JSON, clipped at max columns.
func oneJSON(v any, maxCols int) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return textsafe.ClipRunes(string(b), maxCols)
}

func refLines(refs []model.Reference, verbose bool) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		l := r.From + " → " + r.To
		if r.Text != "" {
			l += " (" + r.Text + ")"
		}
		if verbose && r.URI != "" {
			l += "  " + r.URI
		}
		out = append(out, l)
	}
	return out
}

func sourceText(src model.Source) string {
	var parts []string
	if src.Ref != "" {
		parts = append(parts, src.Ref)
	}
	if src.Path != "" {
		p := src.Path
		if src.Line != nil {
			p += ":" + strconv.Itoa(*src.Line)
		}
		parts = append(parts, p)
	}
	if src.Symbol != "" {
		parts = append(parts, src.Symbol)
	}
	if src.URL != "" {
		parts = append(parts, src.URL)
	}
	if src.Note != "" {
		parts = append(parts, "("+src.Note+")")
	}
	return strings.Join(parts, " ")
}

func sourceLines(srcs []model.Source) []string {
	out := make([]string, 0, len(srcs))
	for _, s := range srcs {
		out = append(out, sourceText(s))
	}
	return out
}

// renderShow writes the outputs of this file; done is false for the rest.
func renderShow(w io.Writer, data any, verbose bool) (done bool, err error) {
	switch d := data.(type) {
	case core.ContextShowOut:
		return true, renderContextShow(w, d, verbose)
	case core.ObjectShowOut:
		return true, renderObjectShow(w, d, verbose)
	case core.TermShowOut:
		return true, renderTermShow(w, d, verbose)
	case core.ReqShowOut:
		return true, renderReqShow(w, d, verbose)
	case core.MachineShowOut:
		return true, renderMachineShow(w, d, verbose)
	case core.FlowShowOut:
		return true, renderFlowShow(w, d, verbose)
	case core.RuleShowOut:
		return true, renderRuleShow(w, d, verbose)
	case core.ObjectCheckOut:
		return true, renderObjectCheck(w, d, verbose)
	case core.MachineAnalyzeOut:
		return true, renderMachineAnalyze(w, d, verbose)
	case core.RuleCheckOut:
		return true, renderTypecheck(w, d, verbose)
	case core.RuleScaffoldOut:
		return true, renderScaffold(w, d, verbose)
	case core.SourceListOut:
		return true, renderSourceList(w, d, verbose)
	case core.ImportListOut:
		return true, renderImportList(w, d, verbose)
	case core.GenLocateOut:
		return true, renderGenLocate(w, d, verbose)
	case core.GenSettingsOut:
		return true, renderGenSettings(w, d, verbose)
	case core.DBInfo:
		return true, renderDBInfo(w, d, verbose)
	case core.ModelInfo:
		return true, renderModelInfo(w, d, verbose)
	}
	return false, nil
}

func renderContextShow(w io.Writer, d core.ContextShowOut, verbose bool) error {
	head := "context " + printable(d.Name)
	if d.Import != "" {
		head += " (import " + printable(d.Import) + ")"
	}
	s := newSheet(w, verbose, head)
	s.row("description", d.Description)
	s.uri(d.URI)
	s.row("file", d.File)
	s.table("Relations", "TO\tKIND\tROLE\tNOTE", len(d.Relations), func(i int) []string {
		r := d.Relations[i]
		return []string{"→ " + r.To, r.Kind, r.Role, r.Note}
	})
	s.table("Related by", "FROM\tKIND\tROLE\tNOTE", len(d.RelatedBy), func(i int) []string {
		r := d.RelatedBy[i]
		return []string{r.From + " →", r.Kind, r.Role, r.Note}
	})
	obj := func(i int) core.ObjectSummary { return d.Objects[i] }
	s.columns("Objects", len(d.Objects),
		always("NAME", func(i int) string { return obj(i).Name }),
		always("KIND", func(i int) string {
			if o := obj(i); o.Aggregate != "" {
				return o.Kind + " in " + o.Aggregate
			}
			return obj(i).Kind
		}),
		always("FIELDS", func(i int) string { return strconv.Itoa(obj(i).Fields) }),
		optional("SCHEMA", func(i int) string { return obj(i).Schema }),
		verboseOnly("URI", func(i int) string { return obj(i).URI }))
	return s.done()
}

// qualifiers is the parenthesis of a headline: the non-empty parts.
func qualifiers(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		return ""
	}
	return " (" + printable(strings.Join(keep, ", ")) + ")"
}

func renderObjectShow(w io.Writer, d core.ObjectShowOut, verbose bool) error {
	agg := ""
	switch {
	case d.Aggregate != "":
		agg = "in " + d.Aggregate
	case d.Kind == model.KindAggregate:
		agg = "aggregate root"
	}
	imp := ""
	if d.Import != "" {
		imp = "import " + d.Import
	}
	s := newSheet(w, verbose, printable(d.Kind)+" "+printable(d.Context+"."+d.Name)+qualifiers(agg, d.Schema, imp))
	s.row("description", d.Description)
	s.list("requirements", d.Requirements)
	s.list("machines", d.Machines)
	s.list("rules", d.Rules)
	s.row("source", d.Source)
	s.uri(d.URI)
	s.row("file", d.File)
	fld := func(i int) core.FieldView { return d.Fields[i] }
	s.columns("Fields", len(d.Fields),
		always("NAME", func(i int) string { return fld(i).Name }),
		always("TYPE", func(i int) string { return fld(i).Type }),
		always("REQUIRED", func(i int) string {
			f := fld(i)
			var req []string
			for _, x := range []struct {
				on   bool
				name string
			}{{f.Required, "required"}, {f.Identity, "identity"}, {f.Custom, "custom"}} {
				if x.on {
					req = append(req, x.name)
				}
			}
			return strings.Join(req, ", ")
		}),
		always("SCHEMA", func(i int) string { return fld(i).Schema }),
		always("CONSTRAINTS", func(i int) string { return fieldConstraints(fld(i)) }),
		optional("DESCRIPTION", func(i int) string { return fld(i).Description }),
		verboseOnly("URI", func(i int) string { return fld(i).URI }))
	s.lines("References", refLines(d.References, verbose))
	s.lines("Referenced by", refLines(d.ReferencedBy, verbose))
	return s.done()
}

// fieldConstraints is a field's constraints on one line: min 1, max_length
// 40, enum a|b.
func fieldConstraints(f core.FieldView) string {
	var c []string
	num := func(name string, v *float64) {
		if v != nil {
			c = append(c, name+" "+strconv.FormatFloat(*v, 'g', -1, 64))
		}
	}
	whole := func(name string, v *int) {
		if v != nil {
			c = append(c, name+" "+strconv.Itoa(*v))
		}
	}
	num("min", f.Min)
	num("max", f.Max)
	whole("scale", f.Scale)
	whole("min_length", f.MinLength)
	whole("max_length", f.MaxLength)
	if f.Pattern != "" {
		c = append(c, "pattern "+f.Pattern)
	}
	if f.Format != "" {
		c = append(c, "format "+f.Format)
	}
	if len(f.Enum) > 0 {
		c = append(c, "enum "+strings.Join(f.Enum, "|"))
	}
	return strings.Join(c, ", ")
}

func renderTermShow(w io.Writer, d core.TermShowOut, verbose bool) error {
	imp := ""
	if d.Import != "" {
		imp = "import " + d.Import
	}
	s := newSheet(w, verbose, "term "+printable(d.Name)+qualifiers(imp))
	s.row("definition", d.Definition)
	s.list("synonyms", d.Synonyms)
	s.list("forbidden", d.Forbidden)
	s.row("shard", d.Shard)
	s.uri(d.URI)
	s.lines("Used by", d.UsedBy)
	s.lines("Forbidden uses", d.ForbiddenUses)
	s.lines("Sources", sourceLines(d.Sources))
	return s.done()
}

func renderReqShow(w io.Writer, d core.ReqShowOut, verbose bool) error {
	imp := ""
	if d.Import != "" {
		imp = "import " + d.Import
	}
	s := newSheet(w, verbose, printable(d.ID)+" "+printable(d.Title)+qualifiers(d.Status, imp))
	s.row("external id", d.ExternalID)
	s.row("shard", d.Shard)
	s.uri(d.URI)
	s.text("Body", d.Body)
	s.lines("Acceptance", d.Acceptance)
	s.lines("Linked by", refLines(d.LinkedBy, verbose))
	s.lines("Sources", sourceLines(d.Sources))
	return s.done()
}

func renderMachineShow(w io.Writer, d core.MachineShowOut, verbose bool) error {
	s := newSheet(w, verbose, "machine "+printable(d.Machine)+qualifiers("field "+d.Field))
	s.row("description", d.Description)
	s.uri(d.URI)
	s.row("file", d.File)
	st := func(i int) core.StateView { return d.States[i] }
	s.columns("States", len(d.States),
		always("STATE", func(i int) string { return st(i).Name }),
		always("INITIAL", func(i int) string { return yesNo(st(i).Initial) }),
		always("TERMINAL", func(i int) string { return yesNo(st(i).Terminal) }),
		always("REACHABLE", func(i int) string { return yesNo(st(i).Reachable) }),
		optional("DESCRIPTION", func(i int) string { return st(i).Description }),
		verboseOnly("URI", func(i int) string { return st(i).URI }))
	tr := func(i int) core.TransitionView { return d.Transitions[i] }
	s.columns("Transitions", len(d.Transitions),
		always("FROM", func(i int) string { return tr(i).From }),
		always("EVENT", func(i int) string { return tr(i).Event }),
		always("TO", func(i int) string { return tr(i).To }),
		optional("COMMAND", func(i int) string { return tr(i).Command }),
		always("GUARD", func(i int) string { return tr(i).Guard }),
		always("EFFECTS", func(i int) string {
			var eff []string
			for _, e := range tr(i).Effects {
				eff = append(eff, e.Field+" = "+e.Expression)
			}
			return strings.Join(eff, "; ")
		}),
		optional("ACTIONS", func(i int) string { return strings.Join(tr(i).Actions, "; ") }),
		optional("DESCRIPTION", func(i int) string { return tr(i).Description }),
		verboseOnly("URI", func(i int) string { return tr(i).URI }))
	return s.done()
}

func renderFlowShow(w io.Writer, d core.FlowShowOut, verbose bool) error {
	s := newSheet(w, verbose, "flow "+printable(d.Flow))
	s.row("description", d.Description)
	s.list("requirements", d.Requirements)
	s.uri(d.URI)
	s.row("file", d.File)
	s.table("Instances", "NAME\tAGGREGATE\tSTART\tWITH", len(d.Instances), func(i int) []string {
		in := d.Instances[i]
		var with []string
		for _, wv := range in.With {
			with = append(with, wv.Field+"="+oneJSON(wv.Value, 40))
		}
		name := in.Name
		if in.Shared {
			name += " (shared)"
		}
		return []string{name, in.Aggregate, in.Start, strings.Join(with, ", ")}
	})
	step := func(i int) core.StepView { return d.Steps[i] }
	s.columns("Steps", len(d.Steps),
		always("#", func(i int) string { return strconv.Itoa(i + 1) }),
		always("COMMAND", func(i int) string { return step(i).Command }),
		always("ACTOR", func(i int) string { return step(i).Actor }),
		optional("AGGREGATE", func(i int) string { return step(i).Aggregate }),
		optional("INSTANCE", func(i int) string {
			st := step(i)
			names := st.Instances
			if st.Instance != "" {
				names = append([]string{st.Instance}, names...)
			}
			return strings.Join(names, ", ")
		}),
		always("EVENT", func(i int) string { return step(i).Event }),
		optional("HOLDS", func(i int) string { return strings.Join(step(i).Holds, ", ") }),
		optional("RELEASES", func(i int) string { return strings.Join(step(i).Releases, ", ") }),
		optional("POLICY", func(i int) string { return step(i).Policy }),
		verboseOnly("URI", func(i int) string { return step(i).URI }))
	type stepFailure struct {
		step int
		f    core.FailureView
	}
	var fails []stepFailure
	for i, st := range d.Steps {
		for _, f := range st.Failures {
			fails = append(fails, stepFailure{i + 1, f})
		}
	}
	fl := func(i int) stepFailure { return fails[i] }
	s.columns("Failures", len(fails),
		always("STEP", func(i int) string { return strconv.Itoa(fl(i).step) }),
		always("WHEN", func(i int) string { return fl(i).f.When }),
		optional("EVENT", func(i int) string { return fl(i).f.Event }),
		optional("INSTANCES", func(i int) string { return strings.Join(fl(i).f.Instances, ", ") }),
		optional("COMPENSATION", func(i int) string { return fl(i).f.Compensation }))
	s.table("Interruptions", "WHEN\tEVENT\tINSTANCES\tCOMPENSATION", len(d.Interruptions), func(i int) []string {
		in := d.Interruptions[i]
		return []string{in.When, in.Event, strings.Join(in.Instances, ", "), in.Compensation}
	})
	return s.done()
}

func renderRuleShow(w io.Writer, d core.RuleShowOut, verbose bool) error {
	s := newSheet(w, verbose, printable(d.ID)+" "+printable(d.Kind)+" on "+printable(d.Target)+qualifiers(d.Severity, d.Enforcement))
	s.row("expression", d.Expression)
	s.row("message", d.Message)
	s.list("requirements", d.Requirements)
	s.uri(d.URI)
	s.row("file", d.File)
	s.table("Cases", "#\tNAME\tEXPECT\tPAYLOAD", len(d.Cases), func(i int) []string {
		c := d.Cases[i]
		return []string{strconv.Itoa(i + 1), c.Name, c.Expect, oneJSON(c.Payload, 80)}
	})
	return s.done()
}

func renderObjectCheck(w io.Writer, d core.ObjectCheckOut, verbose bool) error {
	n := len(d.Fields)
	for _, r := range d.Rules {
		if r.Severity == "error" && (r.Result == model.ResultFail || r.Result == model.ResultError) {
			n++
		}
	}
	head := printable(d.Object) + ": valid"
	if !d.OK {
		head = fmt.Sprintf("%s: %d %s", printable(d.Object), n, textsafe.Plural(n, "issue", "issues"))
	}
	s := newSheet(w, verbose, head)
	s.table("Field issues", "PATH\tKIND\tMESSAGE", len(d.Fields), func(i int) []string {
		f := d.Fields[i]
		return []string{f.Path, f.Kind, strings.TrimPrefix(f.Message, f.Path+": ")}
	})
	if d.Truncated {
		s.lines("Field issues left out", []string{"… and more (over 1000 issues)"})
	}
	rl := func(i int) model.InstanceRule { return d.Rules[i] }
	s.columns("Rules", len(d.Rules),
		always("ID", func(i int) string { return rl(i).ID }),
		always("SEVERITY", func(i int) string { return rl(i).Severity }),
		always("RESULT", func(i int) string {
			r := rl(i)
			if len(r.Missing) > 0 {
				return r.Result + " (missing " + strings.Join(r.Missing, ", ") + ")"
			}
			return r.Result
		}),
		always("MESSAGE", func(i int) string {
			r := rl(i)
			switch {
			case r.Error != "" && r.Message != "":
				return r.Message + " (" + r.Error + ")"
			case r.Error != "":
				return r.Error
			}
			return r.Message
		}),
		verboseOnly("REQUIREMENTS", func(i int) string { return strings.Join(rl(i).Requirements, ", ") }))
	return s.done()
}

func renderMachineAnalyze(w io.Writer, d core.MachineAnalyzeOut, verbose bool) error {
	s := newSheet(w, verbose, fmt.Sprintf("%s: %d %s, %d %s", printable(d.Machine),
		d.Errors, textsafe.Plural(d.Errors, "error", "errors"), d.Warnings, textsafe.Plural(d.Warnings, "warning", "warnings")))
	dead := map[string]bool{}
	for _, x := range d.DeadEnds {
		dead[x] = true
	}
	st := func(i int) core.StateView { return d.States[i] }
	s.columns("States", len(d.States),
		always("STATE", func(i int) string { return st(i).Name }),
		always("REACHABLE", func(i int) string { return yesNo(st(i).Reachable) }),
		always("DEAD END", func(i int) string { return yesNo(dead[st(i).Name]) }),
		verboseOnly("URI", func(i int) string { return st(i).URI }))
	return s.done()
}

func renderTypecheck(w io.Writer, d core.RuleCheckOut, verbose bool) error {
	head := printable(d.Object) + ": valid"
	if !d.Valid {
		head = fmt.Sprintf("%s: %d %s", printable(d.Object), len(d.Issues), textsafe.Plural(len(d.Issues), "issue", "issues"))
	}
	s := newSheet(w, verbose, head)
	s.row("expression", d.Expression)
	s.row("event", d.Event)
	s.row("field", d.Field)
	s.table("Issues", "AT\tMESSAGE", len(d.Issues), func(i int) []string {
		is := d.Issues[i]
		at := ""
		if is.Line > 0 {
			at = strconv.Itoa(is.Line) + ":" + strconv.Itoa(is.Column)
		}
		return []string{at, is.Message}
	})
	s.list("reads", d.Reads)
	return s.done()
}

func renderScaffold(w io.Writer, d core.RuleScaffoldOut, verbose bool) error {
	s := newSheet(w, verbose, printable(d.Rule)+" on "+printable(d.Object))
	s.row("expression", d.Expression)
	sample := func(heading string, x core.ScaffoldSample) {
		if x.Name != "" {
			heading += " (" + x.Name + ")"
		}
		var body []string
		res := x.Result
		if x.Error != "" {
			res += ": " + x.Error
		}
		body = append(body, "result: "+res)
		if x.Violates != "" {
			body = append(body, "violates: "+x.Violates)
		}
		b, err := json.MarshalIndent(x.Payload, "", "  ")
		if err == nil {
			body = append(body, strings.Split(string(b), "\n")...)
		}
		s.lines(heading, body)
	}
	sample("Valid sample", d.Valid)
	if d.Invalid != nil {
		sample("Invalid sample", *d.Invalid)
	}
	s.lines("Notes", d.Notes)
	return s.done()
}

func renderSourceList(w io.Writer, d core.SourceListOut, verbose bool) error {
	s := newSheet(w, verbose, "base "+printable(d.Base))
	s.row("note", d.Note)
	if len(d.Sources) == 0 {
		s.lines("Sources", []string{"No sources."})
		return s.done()
	}
	src := func(i int) core.SourceRow { return d.Sources[i] }
	s.columns("Sources", len(d.Sources),
		always("ELEMENT", func(i int) string { return src(i).Element.Label }),
		always("#", func(i int) string { return strconv.Itoa(src(i).Index) }),
		always("SOURCE", func(i int) string { return sourceText(src(i).Source) }),
		verboseOnly("URI", func(i int) string { return src(i).Element.URI }))
	return s.done()
}

func renderImportList(w io.Writer, d core.ImportListOut, verbose bool) error {
	if len(d.Imports) == 0 {
		_, err := fmt.Fprintln(w, "No imports.")
		return err
	}
	im := func(i int) core.ImportView { return d.Imports[i] }
	s := &sheet{w: w, verbose: verbose}
	s.columns("Imports", len(d.Imports),
		always("NAME", func(i int) string { return im(i).Name }),
		always("PATH", func(i int) string { return im(i).Path }),
		always("NAMESPACE", func(i int) string { return im(i).Namespace }),
		always("PIN", func(i int) string { return im(i).Pin }),
		always("STATE", func(i int) string { return im(i).State }),
		always("USES", func(i int) string { return strconv.Itoa(len(im(i).Uses)) }),
		optional("TERMS", func(i int) string {
			if n := im(i).TermCount; n > 0 {
				return strconv.Itoa(n)
			}
			return ""
		}),
		verboseOnly("FINGERPRINT", func(i int) string { return im(i).Fingerprint }))
	for _, x := range d.Imports {
		if x.Message != "" {
			s.lines(x.Name, []string{x.Message})
		}
	}
	if verbose {
		for _, x := range d.Imports {
			use := func(i int) core.ImportUse { return x.Uses[i] }
			s.columns(x.Name+" uses", len(x.Uses),
				always("NAME", func(i int) string { return use(i).Name }),
				always("AS", func(i int) string { return use(i).As }),
				always("BY", func(i int) string { return use(i).By.Label }),
				optional("URI", func(i int) string { return use(i).By.URI }))
			term := func(i int) core.ImportTerm { return x.Terms[i] }
			s.columns(x.Name+" terms", len(x.Terms),
				always("TERM", func(i int) string { return term(i).Qualified }),
				optional("SYNONYMS", func(i int) string { return strings.Join(term(i).Synonyms, ", ") }),
				optional("DEFINITION", func(i int) string { return term(i).Definition }))
		}
	}
	return s.done()
}

func renderGenLocate(w io.Writer, d core.GenLocateOut, verbose bool) error {
	label := d.Element.Label
	if label == "" {
		label = d.Element.Kind
	}
	if len(d.Locations) == 0 {
		_, err := fmt.Fprintf(w, "No generated lines come from %s.\n", printable(label))
		return err
	}
	s := newSheet(w, verbose, printable(label))
	s.uri(d.Element.URI)
	s.list("files", d.Element.Paths)
	loc := func(i int) core.GenLocation { return d.Locations[i] }
	s.columns("Locations", len(d.Locations),
		always("AT", func(i int) string {
			l := loc(i)
			at := l.File
			switch {
			case l.To > l.From:
				at += ":" + strconv.Itoa(l.From) + "-" + strconv.Itoa(l.To)
			case l.From > 0:
				at += ":" + strconv.Itoa(l.From)
			}
			return at
		}),
		always("TARGET", func(i int) string { return loc(i).Target }),
		always("LABEL", func(i int) string {
			if l := loc(i); !l.Direct {
				return l.Label + " (inside)"
			}
			return loc(i).Label
		}),
		verboseOnly("KIND", func(i int) string { return loc(i).Kind }),
		verboseOnly("POINTER", func(i int) string { return loc(i).Pointer }),
		verboseOnly("TEXT", func(i int) string { return loc(i).Text }))
	return s.done()
}

func renderGenSettings(w io.Writer, d core.GenSettingsOut, verbose bool) error {
	for i, t := range d.Targets {
		if i > 0 {
			_, _ = fmt.Fprintln(w)
		}
		state := "disabled"
		if t.Enabled {
			state = "enabled"
		}
		_, _ = fmt.Fprintf(w, "%s (%s): %s\n", printable(t.Name), state, printable(t.Summary))
		if t.Problem != "" {
			_, _ = fmt.Fprintf(w, "  problem: %s\n", printable(t.Problem))
		}
		var b bytes.Buffer
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, k := range t.Keys {
			kind := k.Kind
			if verbose && len(k.Values) > 0 {
				kind += " (" + strings.Join(k.Values, "|") + ")"
			}
			if verbose {
				_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", printable(k.Key), printable(k.Value), printable(kind), printable(k.Source), printable(k.Doc))
				continue
			}
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", printable(k.Key), printable(k.Value), printable(kind))
		}
		_ = tw.Flush()
		writeTrimmed(w, &b)
		for _, k := range t.Keys {
			if k.Problem != "" {
				_, _ = fmt.Fprintf(w, "  %s: %s\n", printable(k.Key), printable(k.Problem))
			}
		}
	}
	if len(d.Targets) == 0 {
		_, _ = fmt.Fprintln(w, "No targets.")
	}
	return nil
}

func renderDBInfo(w io.Writer, d core.DBInfo, verbose bool) error {
	head := "no database installed"
	if d.Active != "" {
		head = "active " + printable(d.Active)
	}
	s := newSheet(w, verbose, head)
	s.row("dir", d.Dir)
	in := func(i int) core.DBInstall { return d.Installed[i] }
	s.columns("Installed", len(d.Installed),
		always("VERSION", func(i int) string { return in(i).SchemaOrgVersion }),
		always("BYTES", func(i int) string { return strconv.FormatInt(in(i).Bytes, 10) }),
		always("MODEL", func(i int) string { return in(i).ModelID }),
		always("DIMS", func(i int) string {
			if in(i).Dims > 0 {
				return strconv.Itoa(in(i).Dims)
			}
			return ""
		}),
		always("BUILT", func(i int) string { return in(i).BuiltAt }),
		verboseOnly("PATH", func(i int) string { return in(i).Path }))
	return s.done()
}

func renderModelInfo(w io.Writer, d core.ModelInfo, verbose bool) error {
	head := printable(d.Provider)
	if d.ID != "" {
		head += " " + printable(d.ID)
	}
	if d.Dims > 0 {
		head += fmt.Sprintf(" (%d dims)", d.Dims)
	}
	s := newSheet(w, verbose, strings.TrimSpace(head))
	s.row("server", d.Server)
	s.row("check", d.Check)
	if d.Similarity != 0 {
		s.row("similarity", strconv.FormatFloat(float64(d.Similarity), 'f', 4, 32))
	}
	s.row("path", d.Path)
	s.row("installed", yes(d.Installed))
	if d.Bytes > 0 {
		s.row("bytes", strconv.FormatInt(d.Bytes, 10))
	}
	return s.done()
}
