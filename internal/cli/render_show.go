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

func refLines(refs []model.Reference) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		l := r.From + " → " + r.To
		if r.Text != "" {
			l += " (" + r.Text + ")"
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
		return true, renderImportList(w, d)
	case core.GenLocateOut:
		return true, renderGenLocate(w, d, verbose)
	case core.GenSettingsOut:
		return true, renderGenSettings(w, d)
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
	s.table("Objects", "NAME\tKIND\tFIELDS", len(d.Objects), func(i int) []string {
		o := d.Objects[i]
		kind := o.Kind
		if o.Aggregate != "" {
			kind += " in " + o.Aggregate
		}
		return []string{o.Name, kind, strconv.Itoa(o.Fields)}
	})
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
	cols := "NAME\tTYPE\tREQUIRED\tSCHEMA\tCONSTRAINTS"
	if verbose {
		cols += "\tURI"
	}
	s.table("Fields", cols, len(d.Fields), func(i int) []string {
		f := d.Fields[i]
		var req []string
		for _, x := range []struct {
			on   bool
			name string
		}{{f.Required, "required"}, {f.Identity, "identity"}, {f.Custom, "custom"}} {
			if x.on {
				req = append(req, x.name)
			}
		}
		row := []string{f.Name, f.Type, strings.Join(req, ", "), f.Schema, fieldConstraints(f)}
		if verbose {
			row = append(row, f.URI)
		}
		return row
	})
	s.lines("References", refLines(d.References))
	s.lines("Referenced by", refLines(d.ReferencedBy))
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
	s.lines("Linked by", refLines(d.LinkedBy))
	s.lines("Sources", sourceLines(d.Sources))
	return s.done()
}

func renderMachineShow(w io.Writer, d core.MachineShowOut, verbose bool) error {
	s := newSheet(w, verbose, "machine "+printable(d.Machine)+qualifiers("field "+d.Field))
	s.row("description", d.Description)
	s.uri(d.URI)
	s.row("file", d.File)
	s.table("States", "STATE\tINITIAL\tTERMINAL\tREACHABLE", len(d.States), func(i int) []string {
		st := d.States[i]
		return []string{st.Name, yesNo(st.Initial), yesNo(st.Terminal), yesNo(st.Reachable)}
	})
	s.table("Transitions", "FROM\tEVENT\tTO\tGUARD\tEFFECTS", len(d.Transitions), func(i int) []string {
		t := d.Transitions[i]
		var eff []string
		for _, e := range t.Effects {
			eff = append(eff, e.Field+" = "+e.Expression)
		}
		return []string{t.From, t.Event, t.To, t.Guard, strings.Join(eff, "; ")}
	})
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
	s.table("Steps", "#\tCOMMAND\tACTOR\tAGGREGATE\tEVENT\tFAILURES", len(d.Steps), func(i int) []string {
		st := d.Steps[i]
		agg := st.Aggregate
		switch {
		case st.Instance != "":
			agg = st.Instance
		case len(st.Instances) > 0:
			agg = strings.Join(st.Instances, ", ")
		}
		var fails []string
		for _, f := range st.Failures {
			fails = append(fails, f.When)
		}
		return []string{strconv.Itoa(i + 1), st.Command, st.Actor, agg, st.Event, strings.Join(fails, "; ")}
	})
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
	s.table("Rules", "ID\tRESULT\tMESSAGE", len(d.Rules), func(i int) []string {
		r := d.Rules[i]
		res := r.Result
		if len(r.Missing) > 0 {
			res += " (missing " + strings.Join(r.Missing, ", ") + ")"
		}
		msg := r.Message
		if r.Error != "" {
			msg = r.Error
		}
		return []string{r.ID, res, msg}
	})
	return s.done()
}

func renderMachineAnalyze(w io.Writer, d core.MachineAnalyzeOut, verbose bool) error {
	s := newSheet(w, verbose, fmt.Sprintf("%s: %d %s, %d %s", printable(d.Machine),
		d.Errors, textsafe.Plural(d.Errors, "error", "errors"), d.Warnings, textsafe.Plural(d.Warnings, "warning", "warnings")))
	dead := map[string]bool{}
	for _, x := range d.DeadEnds {
		dead[x] = true
	}
	s.table("States", "STATE\tREACHABLE\tDEAD END", len(d.States), func(i int) []string {
		st := d.States[i]
		return []string{st.Name, yesNo(st.Reachable), yesNo(dead[st.Name])}
	})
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
	s.table("Sources", "ELEMENT\t#\tSOURCE", len(d.Sources), func(i int) []string {
		r := d.Sources[i]
		return []string{r.Element.Label, strconv.Itoa(r.Index), sourceText(r.Source)}
	})
	return s.done()
}

func renderImportList(w io.Writer, d core.ImportListOut) error {
	if len(d.Imports) == 0 {
		_, err := fmt.Fprintln(w, "No imports.")
		return err
	}
	if err := table(w, "NAME\tPATH\tPIN\tSTATE\tUSES", len(d.Imports), func(i int) string {
		im := d.Imports[i]
		return strings.Join([]string{printable(im.Name), printable(im.Path), printable(im.Pin), printable(im.State), strconv.Itoa(len(im.Uses))}, "\t")
	}); err != nil {
		return err
	}
	for _, im := range d.Imports {
		if im.Message != "" {
			_, _ = fmt.Fprintf(w, "%s: %s\n", printable(im.Name), printable(im.Message))
		}
	}
	return nil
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
	cols := "AT\tTARGET\tLABEL"
	if verbose {
		cols += "\tPOINTER"
	}
	s.table("Locations", cols, len(d.Locations), func(i int) []string {
		l := d.Locations[i]
		at := l.File
		switch {
		case l.To > l.From:
			at += ":" + strconv.Itoa(l.From) + "-" + strconv.Itoa(l.To)
		case l.From > 0:
			at += ":" + strconv.Itoa(l.From)
		}
		lab := l.Label
		if !l.Direct {
			lab += " (inside)"
		}
		row := []string{at, l.Target, lab}
		if verbose {
			row = append(row, l.Pointer)
		}
		return row
	})
	return s.done()
}

func renderGenSettings(w io.Writer, d core.GenSettingsOut) error {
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
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", printable(k.Key), printable(k.Value), printable(k.Kind))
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
	s.table("Installed", "VERSION\tBYTES\tMODEL\tDIMS\tBUILT", len(d.Installed), func(i int) []string {
		x := d.Installed[i]
		dims := ""
		if x.Dims > 0 {
			dims = strconv.Itoa(x.Dims)
		}
		return []string{x.SchemaOrgVersion, strconv.FormatInt(x.Bytes, 10), x.ModelID, dims, x.BuiltAt}
	})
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
