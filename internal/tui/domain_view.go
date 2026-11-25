//go:build !js

package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

func (m *Model) objectOverview(iw int) []string {
	st, g := m.st, m.g
	c, o := m.selObject()
	gl, code := g.kind(deref(o.Kind))
	lines := []string{m.kv("Kind", st.accent.Render(gl+" "+kindLabel(deref(o.Kind)))+st.muted.Render(" ("+code+")"))}
	if a := deref(o.Aggregate); a != "" {
		lines = append(lines, m.kv("Aggregate", st.text.Render(oneLine(a))))
	}
	schema := st.muted.Render(g.dash + " unmapped (s finds a type)")
	if s := deref(o.Schema); s != "" {
		schema = st.success.Render(g.mapped + " " + s)
	}
	lines = append(lines, m.kv("schema.org", schema))
	if len(o.Requirements) > 0 {
		lines = append(lines, m.kv("Requirements", st.text.Render(m.markImported(o.Requirements))))
	}
	lines = append(lines, m.kv("Fields", st.text.Render(strconv.Itoa(len(o.Fields)))))
	if len(o.Machines) > 0 {
		var ms []string
		for _, mc := range o.Machines {
			ms = append(ms, mc.Name)
		}
		lines = append(lines, m.kv("Machines", st.text.Render(strings.Join(ms, ", "))))
	}
	if len(o.Rules) > 0 {
		var rs []string
		for _, r := range o.Rules {
			rs = append(rs, r.ID)
		}
		lines = append(lines, m.kv("Rules", st.text.Render(strings.Join(rs, ", "))))
	}
	if d := m.detailFor(); d.object != nil {
		lines = append(lines, m.kv("File", st.muted.Render(truncPath(d.object.File, iw-16, g.ellipsis))))
	}
	lines = append(lines, m.kv("Reference", st.link.Render(oneLine(objRef(c, o)))), "")
	desc := deref(o.Description)
	if desc == "" {
		lines = append(lines, " "+st.muted.Render("No description "+g.dash+" e edits it, E opens $EDITOR."))
	} else {
		for _, l := range wrap(desc, iw-2) {
			lines = append(lines, " "+st.text.Render(l))
		}
	}
	return lines
}

func (m *Model) objectRelations() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.object == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.bold.Render("Refers to")}
	if len(d.object.References) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing"))
	}
	for _, r := range d.object.References {
		to := strings.TrimPrefix(r.To, "object ")
		if imp, ok := m.importedName(r.Text); ok && !strings.Contains(to, ":") {
			to = imp + ":" + to // an imported object, named as this project writes it
		}
		lines = append(lines, "   "+st.accent.Render(g.arrow)+" "+st.link.Render(m.markImported([]string{to}))+
			st.muted.Render("  "+r.From+" "+g.dot+" "+r.Text))
	}
	lines = append(lines, "", " "+st.bold.Render("Referred to by"))
	if len(d.object.ReferencedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing"))
	}
	for _, r := range d.object.ReferencedBy {
		lines = append(lines, "   "+st.muted.Render(g.arrow)+" "+st.link.Render(oneLine(r.From))+st.muted.Render("  "+oneLine(r.Text)))
	}
	return lines
}

func (m *Model) source() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.object == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.muted.Render(oneLine(d.object.File)+"  "+g.dot+"  read-only here; E opens it in $EDITOR"), ""}
	for _, l := range strings.Split(strings.TrimRight(clean(d.object.Source), "\n"), "\n") {
		k, rest, ok := strings.Cut(l, ":")
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "#"):
			lines = append(lines, " "+st.muted.Render(l))
		case ok && !strings.ContainsAny(k, "\"'"):
			lines = append(lines, " "+st.accent.Render(k)+st.muted.Render(":")+st.text.Render(rest))
		default:
			lines = append(lines, " "+st.text.Render(l))
		}
	}
	return lines
}

func (m *Model) contextOverview(iw int) []string {
	st, g := m.st, m.g
	c := m.selContext()
	var lines []string
	desc := deref(c.Description)
	if desc == "" {
		lines = append(lines, " "+st.muted.Render("No description "+g.dash+" e edits it, E opens $EDITOR."))
	}
	for _, l := range wrap(desc, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	counts := map[string]int{}
	for _, o := range c.Objects {
		counts[deref(o.Kind)]++
	}
	lines = append(lines, "", " "+st.bold.Render("Objects"))
	for _, k := range model.Kinds() {
		if counts[k] > 0 {
			gl, _ := g.kind(k)
			lines = append(lines, "   "+st.accent.Render(gl)+" "+st.text.Render(fmt.Sprintf("%d %s", counts[k], kindLabel(k))))
		}
	}
	if len(c.Objects) == 0 {
		lines = append(lines, "   "+st.muted.Render("none yet "+g.dash+" focus [2] and press n"))
	}
	lines = append(lines, "", " "+st.bold.Render("Relations"))
	if len(c.Relations) == 0 {
		lines = append(lines, "   "+st.muted.Render("none (domainforge context relate "+c.Name+" <other> --kind customer_supplier)"))
	}
	for _, r := range c.Relations {
		lines = append(lines, "   "+st.text.Render(oneLine(c.Name+" "+g.arrow+" "+r.To))+st.muted.Render("  "+oneLine(deref(r.Kind)+" "+deref(r.Role))))
	}
	return lines
}

// contextMap draws the context's relations, both ways, as ASCII boxes.
func (m *Model) contextMap(iw int) []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.context == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	rels := append(slices.Clone(d.context.Relations), d.context.RelatedBy...)
	if len(rels) == 0 {
		return []string{" " + st.muted.Render(d.context.Name+" relates to no other context."),
			" " + st.muted.Render("domainforge context relate "+d.context.Name+" <other> --kind customer_supplier --role upstream")}
	}
	box := func(name string) [3]string {
		in := " " + oneLine(name) + " "
		return [3]string{g.tl + strings.Repeat(g.h, width(in)) + g.tr, g.v + in + g.v, g.bl + strings.Repeat(g.h, width(in)) + g.br}
	}
	var lines []string
	for _, r := range rels {
		a, b := box(r.From), box(r.To)
		label := " " + strings.ReplaceAll(r.Kind, "_", " ") + " "
		gap := max(width(label)+6, 16)
		gap = min(gap, max(iw-width(a[0])-width(b[0])-4, 6))
		arrow := strings.Repeat(g.h, gap-1) + ">"
		switch r.Role {
		case "downstream":
			arrow = "<" + strings.Repeat(g.h, gap-1)
		case "":
			arrow = strings.Repeat(g.h, gap)
		}
		lpad := (gap - width(label)) / 2
		mid := fit(strings.Repeat(" ", max(lpad, 0))+label, gap, "")
		role := r.Role
		if role != "" {
			role = r.From + " " + role
		}
		lines = append(lines,
			" "+st.text.Render(a[0])+st.muted.Render(mid)+st.text.Render(b[0]),
			" "+st.bold.Render(a[1])+st.accent.Render(arrow)+st.bold.Render(b[1]),
			" "+st.text.Render(a[2])+st.muted.Render(fit(" "+role, gap, g.ellipsis))+st.text.Render(b[2]),
		)
		if r.Note != "" {
			lines = append(lines, "   "+st.muted.Render(oneLine(r.Note)))
		}
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) termDefinition(iw int) []string {
	st, g := m.st, m.g
	t := m.selTerm()
	var lines []string
	def := deref(t.Definition)
	if def == "" {
		lines = append(lines, " "+st.muted.Render("No definition "+g.dash+" e edits it, E opens $EDITOR."))
	}
	for _, l := range wrap(def, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	lines = append(lines, "")
	syn := st.muted.Render(g.dash)
	if len(t.Synonyms) > 0 {
		syn = st.text.Render(oneLine(strings.Join(t.Synonyms, ", ")))
	}
	forb := st.muted.Render(g.dash)
	if len(t.Forbidden) > 0 {
		forb = st.warning.Render(oneLine(strings.Join(t.Forbidden, ", ")))
	}
	lines = append(lines, m.kv("Synonyms", syn), m.kv("Forbidden", forb))
	if sh := deref(t.Shard); sh != "" {
		lines = append(lines, m.kv("Shard", st.text.Render(oneLine(sh))+st.muted.Render("  "+model.ShardFile(model.GlossaryDir, oneLine(sh)))))
	}
	return append(lines, m.sourcesSummary(t.Sources)...)
}

func (m *Model) termUsage() []string {
	st, g := m.st, m.g
	ts, ok := m.snap.terms[m.selTerm().Name]
	if !ok {
		return []string{" " + st.muted.Render("Usage unknown.")}
	}
	lines := []string{" " + st.bold.Render("Used by") + st.muted.Render("  objects and fields named like the term or a synonym")}
	if len(ts.UsedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing yet"))
	}
	for _, u := range ts.UsedBy {
		lines = append(lines, "   "+st.link.Render(oneLine(u)))
	}
	if len(ts.ForbiddenUses) > 0 {
		lines = append(lines, "", " "+st.warning.Render(g.warn+" Named with a forbidden synonym"))
		for _, u := range ts.ForbiddenUses {
			lines = append(lines, "   "+st.warning.Render(oneLine(u)))
		}
	}
	return lines
}

func (m *Model) reqBody(iw int) []string {
	st, g := m.st, m.g
	q := m.selReq()
	var lines []string
	if ext := deref(q.ExternalID); ext != "" {
		lines = append(lines, m.kv("External ID", st.text.Render(oneLine(ext))))
	}
	if sh := deref(q.Shard); sh != "" {
		lines = append(lines, m.kv("Shard", st.text.Render(oneLine(sh))+st.muted.Render("  "+model.ShardFile(model.RequirementsDir, oneLine(sh)))))
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	body := deref(q.Body)
	if body == "" {
		lines = append(lines, " "+st.muted.Render("No body "+g.dash+" E writes it in $EDITOR (When "+g.ellipsis+" the system shall "+g.ellipsis+")."))
	}
	for _, l := range wrap(body, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	if len(q.Acceptance) > 0 {
		lines = append(lines, "", " "+st.bold.Render("Acceptance"))
		for _, a := range q.Acceptance {
			for i, l := range wrap(a, iw-6) {
				lead := st.muted.Render("   " + g.dot + " ")
				if i > 0 {
					lead = "     "
				}
				lines = append(lines, lead+st.text.Render(l))
			}
		}
	}
	return lines
}

func (m *Model) reqLinks() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.req == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.bold.Render("Linked by")}
	if len(d.req.LinkedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing yet "+g.dash+" L links an object"))
	}
	for _, r := range d.req.LinkedBy {
		lines = append(lines, "   "+st.link.Render(strings.TrimPrefix(r.From, "object ")))
	}
	return lines
}

// reqCoverage lists what realises the requirement: the objects that link
// it, and the rules and flows that name it.
func (m *Model) reqCoverage() []string {
	st, g := m.st, m.g
	id := m.selReq().ID
	var objs, rules, flows []string
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			if slices.Contains(o.Requirements, id) {
				objs = append(objs, objRef(c, o))
			}
			for _, r := range o.Rules {
				if slices.Contains(r.Requirements, id) {
					rules = append(rules, r.ID+" ("+objRef(c, o)+")")
				}
			}
		}
		for _, f := range c.Flows {
			if slices.Contains(f.Requirements, id) {
				flows = append(flows, c.Name+"."+f.Name)
			}
		}
	}
	section := func(title string, xs []string) []string {
		out := []string{" " + st.bold.Render(title) + st.muted.Render(fmt.Sprintf("  %d", len(xs)))}
		if len(xs) == 0 {
			out = append(out, "   "+st.muted.Render("none"))
		}
		for _, x := range xs {
			out = append(out, "   "+st.link.Render(oneLine(x)))
		}
		return append(out, "")
	}
	lines := section("Objects", objs)
	lines = append(lines, section("Rules", rules)...)
	lines = append(lines, section("Flows", flows)...)
	if len(objs)+len(rules)+len(flows) == 0 {
		lines = append(lines, " "+st.warning.Render(g.warn+" Not covered: nothing in the model realises it yet (L links an object)."))
	}
	return lines
}

// fieldsTab is the editable Fields table.
func (m *Model) fieldsTab(iw, ih int) []string {
	st, g := m.st, m.g
	_, o := m.selObject()
	t := m.tableLayout(iw)
	sp := pad(t.gap)
	w := t.widths
	header := " " + st.muted.Render(fit("Field", w[colField], "")+sp+fit("Type", w[colType], "")+sp+fit("Req", w[colReq], "")+sp+
		fit("Card", w[colCard], "")+sp+fit("schema.org", w[colSchema], "")+sp+fmt.Sprintf("%*s", w[colRules], "Rules"))
	lines := []string{header, " " + st.border.Render(strings.Repeat(g.h, iw-2))}
	fsm := map[string]bool{}
	for _, mc := range o.Machines {
		fsm[deref(mc.Field)] = true
	}
	editing := m.form != nil && m.form.row
	for i, f := range o.Fields {
		lines = append(lines, m.fieldRowLine(t, i, f, fsm[f.Name], iw))
		if editing && m.form.rowIdx == i {
			lines = append(lines, m.form.field().extra(st, g, 1+w[colField]+t.gap, iw)...)
		}
	}
	if len(o.Fields) == 0 && !editing {
		lines = append(lines, " "+st.muted.Render("No fields yet."))
	}
	lines = append(lines, m.tableFooter(t, iw)...)
	// Keep the cursor row in view.
	if over := m.fieldCur.row + 3 - ih; over > 0 && m.inFields() {
		lines = append(lines[:2], lines[2+min(over, len(lines)-2):]...)
	}
	return lines
}

// tableLayout is the Fields table's column widths.
type tableLayout struct {
	widths [numCols]int
	gap    int
}

func (m *Model) tableLayout(iw int) tableLayout {
	const reqW, cardW, rulesW = 3, 4, 6
	gap := 2
	if iw < 70 {
		gap = 1
	}
	rest := iw - 2 - reqW - cardW - rulesW - 5*gap
	fw, tw := max(rest*7/20, 6), max(rest*7/20, 6)
	if iw >= 70 {
		fw, tw = max(rest*3/10, 6), max(rest*3/10, 6)
	}
	return tableLayout{widths: [numCols]int{fw, tw, reqW, cardW, max(rest-fw-tw, 4), rulesW}, gap: gap}
}

// fieldRowLine draws one field's row, with the cell cursor or the cell
// being edited.
func (m *Model) fieldRowLine(t tableLayout, i int, f *model.DocField, fsm bool, iw int) string {
	st, g := m.st, m.g
	cur := m.inFields() && i == m.fieldCur.row
	editing := m.form != nil && m.form.row && m.form.rowIdx == i
	cells := m.fieldCells(f, fsm, cur)
	parts := make([]string, 0, numCols)
	for col, cell := range cells {
		cw := t.widths[col]
		text := fit(cell, cw, g.ellipsis)
		if col == colRules {
			text = pad(cw-width(cell)) + cell
		}
		switch {
		case editing && m.form.col == col:
			text = m.form.field().view(st, g, true, cw)
		case cur && col == m.fieldCol:
			text = st.on(st.link, true).Render(stripANSI(text))
		}
		parts = append(parts, text)
	}
	line := st.on(st.text, cur).Render(" ") + strings.Join(parts, st.on(st.text, cur).Render(pad(t.gap)))
	if cur {
		return line + st.on(st.text, true).Render(pad(iw-width(line)))
	}
	return line
}

// tableFooter is the new-row form, a cell edit's hint, or "+ add field".
func (m *Model) tableFooter(t tableLayout, iw int) []string {
	st, g := m.st, m.g
	if m.form == nil || !m.form.row {
		return []string{" " + st.muted.Render("+ add field (n)")}
	}
	var lines []string
	if m.form.rowIdx == -1 {
		parts := make([]string, 0, numCols)
		for col := range numCols {
			cw := t.widths[col]
			if col < len(m.form.fields) {
				parts = append(parts, fit(m.form.fields[col].view(st, g, col == m.form.cur, cw), cw, ""))
			} else {
				parts = append(parts, pad(cw))
			}
		}
		lines = append(lines, " "+strings.Join(parts, pad(t.gap)))
		if fl := m.form.field(); fl.complete != nil {
			lines = append(lines, fl.extra(st, g, 1+t.widths[colField]+t.gap, iw)...)
		}
	}
	if m.form.err != "" {
		lines = append(lines, " "+st.er.Render(g.errG+" "+m.form.err))
	}
	return append(lines, " "+st.muted.Render(g.text(m.form.hint)))
}

// fieldCells renders a field's six cells.
func (m *Model) fieldCells(f *model.DocField, fsm, cur bool) [numCols]string {
	st, g := m.st, m.g
	t := oneLine(deref(f.Type))
	list := strings.HasPrefix(t, "list ")
	inner := strings.TrimPrefix(t, "list ")
	typ := st.on(st.text, cur).Render(inner)
	if strings.HasPrefix(inner, "ref ") {
		typ = st.on(st.accent, cur).Render(g.ref + " " + strings.TrimPrefix(inner, "ref "))
	}
	if list && !strings.HasPrefix(inner, "ref ") {
		typ = st.on(st.text, cur).Render(inner)
	}
	if _, ok := m.importedName(t); ok {
		// An imported type, marked first so a cut cell keeps the mark:
		// read-only here, edited in its own project.
		typ = st.on(st.muted, cur).Render(g.imported+" ") + typ
	}
	req := deref(f.Required)
	reqCell := ""
	switch {
	case deref(f.Identity):
		reqCell = st.on(st.accent, cur).Render("id")
	case req:
		reqCell = st.on(st.success, cur).Render(g.check)
	}
	card := "0..1"
	switch {
	case list && req:
		card = "1..*"
	case list:
		card = "0..*"
	case req || deref(f.Identity):
		card = "1"
	}
	schema := st.on(st.muted, cur).Render(g.dash)
	switch {
	case deref(f.Schema) != "":
		schema = st.on(st.success, cur).Render(oneLine(strings.TrimPrefix(deref(f.Schema), "schema:")))
	case deref(f.Custom):
		schema = st.on(st.warning, cur).Render(g.dash + " custom")
	}
	n := 0
	if len(f.Enum) > 0 {
		n++
	}
	for _, set := range []bool{f.Min != nil, f.Max != nil, f.MinLength != nil, f.MaxLength != nil, deref(f.Pattern) != "", deref(f.Format) != ""} {
		if set {
			n++
		}
	}
	rules := st.on(st.muted, cur).Render(g.dash)
	switch {
	case fsm:
		rules = st.on(st.accent, cur).Render(g.arrow + " FSM")
	case n > 0:
		rules = st.on(st.text, cur).Render(strconv.Itoa(n))
	}
	return [numCols]string{st.on(st.bold, cur).Render(oneLine(f.Name)), typ, reqCell, st.on(st.muted, cur).Render(card), schema, rules}
}
