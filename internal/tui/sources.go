//go:build !js

package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Sources (docs/project-format.md, Sources): the citations and code
// locations of the ten element kinds that carry them, shown in Domain's
// Sources tab (a context's own and its flows' and steps'; an object's own
// and its fields', machines', transitions' and rules'; a term's; a
// requirement's) and in the Rules workspace's Sources tab (the rule's),
// and edited through the source commands: add appends one, an edit or a
// removal of one is source set with the whole list as shown, a removal
// of the last one and x are source clear. One write per save, through
// runOp. Sources have no identity, so a row is keyed by its element's
// identity and the source's values with their occurrence, and every
// write is sourcesGuarded: under the write lock the element must still be
// the one shown (by identity, under the same reference) and, for set and
// clear, hold the very list shown, else tui.changed_since_shown.

// srcHolder is one element that carries sources, as the snapshot has it.
type srcHolder struct {
	kind  string // core's kind word: context, object, field, term, requirement, machine, transition, rule, flow, step
	ref   string // the reference the source commands take (as rm names it)
	key   string // its identity: kind and URI fragment, else kind and ref
	meta  *model.DocMeta
	srcs  []model.Source
	depth int // 0 the tab's own element, 1 an element inside it
}

// label is how the holder is shown: "field Ordering.Order.total".
func (h srcHolder) label() string { return h.kind + " " + h.ref }

func holder(kind, ref string, meta *model.DocMeta, srcs []model.Source, depth int) srcHolder {
	key := kind + ":" + ref
	if f := fragment(meta); f != "" {
		key = kind + "#" + f
	}
	return srcHolder{kind: kind, ref: ref, key: key, meta: meta, srcs: srcs, depth: depth}
}

func termHolder(t *model.DocTerm) srcHolder {
	return holder(core.KindTerm, t.Name, t.Meta, t.Sources, 0)
}

func reqHolder(q *model.DocRequirement) srcHolder {
	return holder(core.KindRequirement, q.ID, nil, q.Sources, 0)
}

// ctxHolders are a context and its flows and steps (its objects have their
// own tab).
func ctxHolders(c *model.DocContext) []srcHolder {
	out := []srcHolder{holder(core.KindContext, c.Name, c.Meta, c.Sources, 0)}
	for _, f := range c.Flows {
		fref := c.Name + "." + f.Name
		out = append(out, holder(core.KindFlow, fref, f.Meta, f.Sources, 1))
		for _, s := range f.Steps {
			out = append(out, holder(core.KindStep, fref+"/"+s.Command, s.Meta, s.Sources, 1))
		}
	}
	return out
}

// objHolders are an object and its fields, machines, transitions and rules.
func objHolders(c *model.DocContext, o *model.DocObject) []srcHolder {
	oref := objRef(c, o)
	out := []srcHolder{holder(core.KindObject, oref, o.Meta, o.Sources, 0)}
	for _, f := range o.Fields {
		out = append(out, holder(core.KindField, oref+"."+f.Name, f.Meta, f.Sources, 1))
	}
	for _, mc := range o.Machines {
		mref := oref + "#" + mc.Name
		out = append(out, holder(core.KindMachine, mref, mc.Meta, mc.Sources, 1))
		for _, t := range mc.Transitions {
			out = append(out, holder(core.KindTransition, mref+"/"+trKey(t), t.Meta, t.Sources, 1))
		}
	}
	for _, r := range o.Rules {
		out = append(out, holder(core.KindRule, r.ID, r.Meta, r.Sources, 1))
	}
	return out
}

// rulesSources is the Rules workspace's Sources tab of entry e: a rule's,
// a field constraint's field's, a guard's transition's.
func (m *Model) rulesSources(e ruleEntry) srcPane {
	var h srcHolder
	switch e.kind {
	case rkField:
		h = holder(core.KindField, e.ref(), e.fld.Meta, e.fld.Sources, 0)
	case rkGuard:
		h = holder(core.KindTransition, e.ref(), e.tr.Meta, e.tr.Sources, 0)
	default:
		h = holder(core.KindRule, e.rule.ID, e.rule.Meta, e.rule.Sources, 0)
	}
	return srcPane{holders: []srcHolder{h}, cur: &m.rw.srcCur}
}

// allHolders lists every element that carries sources in doc, in model
// order: what the write guard finds the shown element in.
func allHolders(doc *model.Document) []srcHolder {
	var out []srcHolder
	for _, q := range doc.Requirements {
		out = append(out, reqHolder(q))
	}
	for _, t := range doc.Glossary {
		out = append(out, termHolder(t))
	}
	for _, c := range doc.Contexts {
		out = append(out, ctxHolders(c)...)
		for _, o := range c.Objects {
			out = append(out, objHolders(c, o)...)
		}
	}
	return out
}

// findHolder is the holder with key in hs.
func findHolder(hs []srcHolder, key string) (srcHolder, bool) {
	for _, h := range hs {
		if h.key == key {
			return h, true
		}
	}
	return srcHolder{}, false
}

// tabHolders are the holders the Sources tab of Domain's selection lists.
func (m *Model) tabHolders() []srcHolder {
	switch m.selKind() {
	case kindContext:
		return ctxHolders(m.selContext())
	case kindObject:
		c, o := m.selObject()
		return objHolders(c, o)
	case kindTerm:
		return []srcHolder{termHolder(m.selTerm())}
	case kindReq:
		return []srcHolder{reqHolder(m.selReq())}
	}
	return nil
}

// srcRow is one source row of a Sources tab.
type srcRow struct {
	h   srcHolder
	i   int // its index in h.srcs
	key string
}

// sourceKey is a source's values but its note (as source add
// --if-not-exists compares them).
func sourceKey(s model.Source) string {
	line := ""
	if s.Line != nil {
		line = strconv.Itoa(*s.Line)
	}
	return strings.Join([]string{s.Ref, s.Path, line, s.Symbol, s.URL}, "\x1f")
}

// sourceRows flattens hs into rows, each keyed by its holder's identity,
// its values and their occurrence among the holder's sources (two equal
// sources are the first and the second, never an index that moves).
func sourceRows(hs []srcHolder) []srcRow {
	var out []srcRow
	for _, h := range hs {
		seen := map[string]int{}
		for i, s := range h.srcs {
			k := sourceKey(s)
			seen[k]++
			out = append(out, srcRow{h: h, i: i, key: h.key + "\x00" + k + "\x00#" + strconv.Itoa(seen[k])})
		}
	}
	return out
}

func srcKeys(rows []srcRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.key
	}
	return out
}

// inSources reports whether Domain's main pane is focused on a Sources tab.
func (m *Model) inSources() bool {
	return m.ws == wsDomain && m.focus == focusMain && m.selKind() != "" && m.curTabName() == "Sources"
}

// srcPane is one Sources tab: its holders and the cursor it moves.
type srcPane struct {
	holders []srcHolder
	cur     *cursor[string]
}

func (m *Model) domainSources() srcPane { return srcPane{holders: m.tabHolders(), cur: &m.srcCur} }

// restoreSources puts the Sources cursors back on their rows by identity
// after a reload.
func (m *Model) restoreSources() {
	if m.snap.state != stateReady {
		return
	}
	if m.selKind() != "" {
		m.srcCur.reanchor(srcKeys(sourceRows(m.tabHolders())))
	}
	if r := m.rwRule(); r != nil {
		m.rw.srcCur.reanchor(srcKeys(sourceRows(m.rulesSources(*r).holders)))
	}
}

// sourcesKey handles a focused Sources tab's keys; ok is false for keys it
// leaves to the workspace.
func (m *Model) sourcesKey(p srcPane, k tea.KeyPressMsg) (tea.Cmd, bool) {
	rows := sourceRows(p.holders)
	if d, ok := rowMove(k.String()); ok {
		p.cur.row = moveRow(p.cur.row, d, len(rows))
		p.cur.sync(srcKeys(rows))
		return nil, true
	}
	var r *srcRow
	if p.cur.row < len(rows) {
		r = &rows[p.cur.row]
	}
	switch k.String() {
	case "n":
		return m.sourceForm(p, nil), true
	case "e", "enter":
		if r == nil {
			return m.say("No source here: n adds one"), true
		}
		return m.sourceForm(p, r), true
	case "E":
		if r == nil {
			return m.say("No source here: n adds one"), true
		}
		return m.sourceNote(p, *r), true
	case "d":
		if r == nil {
			return m.say("No source to delete"), true
		}
		return m.removeSource(p, *r), true
	case "x":
		if r == nil {
			return m.say("No sources to clear"), true
		}
		return m.clearSources(p, r.h), true
	case "o":
		if r == nil {
			return m.say("No source here"), true
		}
		return m.openSource(r.h.srcs[r.i]), true
	case "y":
		if r == nil {
			return nil, true
		}
		return m.copyRef(r.h.ref), true
	}
	return nil, false
}

// openSource opens a source's url: only one that passes the model's check
// (http or https, a host, nothing hidden): a hand-written javascript: or
// file: link is refused, never opened.
func (m *Model) openSource(s model.Source) tea.Cmd {
	switch {
	case s.URL == "":
		return m.say("This source has no url")
	case !model.SourceURLOK(s.URL):
		return m.say("Not opened: " + oneLine(model.Clip(s.URL)) + " is not an http or https link")
	}
	return m.openLink(s.URL)
}

// sourceJSON is a source as --source takes it.
func sourceJSON(s model.Source) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func sourcesJSON(ss []model.Source) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = sourceJSON(s)
	}
	return out
}

// sourcesGuarded is op refused, under the write lock, unless the element
// is still the one shown: found by identity under the same reference and,
// with same, holding exactly the sources shown (so set never overwrites a
// list that changed on disk, and an add never lands on another element now
// named so).
func sourcesGuarded[In any](op core.Op[In, core.EditOut], h srcHolder, same bool) core.Op[In, core.EditOut] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[core.EditOut], error) {
		exp, err := core.Export().Run(ctx, d, core.ExportIn{})
		if err != nil {
			return core.Result[core.EditOut]{}, err
		}
		if why := sourcesStale(allHolders(&exp.Data), h, same); why != "" {
			return core.Result[core.EditOut]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown, why, "")
		}
		return run(ctx, d, in)
	}
	return op
}

// sourcesStale says why h is no longer what was shown in hs, or "".
func sourcesStale(hs []srcHolder, h srcHolder, same bool) string {
	now, ok := findHolder(hs, h.key)
	switch {
	case !ok:
		return h.label() + " is gone since its sources were shown; nothing was written"
	case now.ref != h.ref:
		return h.label() + " is " + now.ref + " now; nothing was written"
	case same && !model.SourcesEqual(now.srcs, h.srcs):
		return fmt.Sprintf("the sources of %s changed since they were shown (now %d); nothing was written", h.label(), len(now.srcs))
	}
	return ""
}

// staleInline refuses a save at once when the snapshot already shows h
// changed (a reload landed under the form); the write guard checks again.
func (m *Model) staleInline(h srcHolder, same bool) string {
	return sourcesStale(allHolders(&m.snap.doc), h, same)
}

// sourceForm opens the source form: a new source (r nil: on the holder
// picked, the row's or the tab's element first) or the edit of r's.
func (m *Model) sourceForm(p srcPane, r *srcRow) tea.Cmd {
	if len(p.holders) == 0 {
		return nil
	}
	var was model.Source
	var on *formField
	fields := []*formField{}
	if r == nil {
		if on = onPicker(p); on != nil {
			fields = append(fields, on)
		}
	} else {
		was = r.h.srcs[r.i]
	}
	line := ""
	if was.Line != nil {
		line = strconv.Itoa(*was.Line)
	}
	ref, path, ln, sym, url := textField("Ref", was.Ref), textField("Path", was.Path), textField("Line", line),
		textField("Symbol", was.Symbol), textField("URL", was.URL)
	note := textField("Note", was.Note)
	if strings.ContainsAny(was.Note, "\n\t") {
		// A note of several lines is not flattened into one: E edits it in
		// $EDITOR, and the save keeps it as it is.
		note.readOnly = true
	}
	fields = append(fields, ref, path, ln, sym, url, note)
	holders := p.holders
	title, hint := "New source", "ref, path or url · enter next · esc cancel"
	if r != nil {
		title, hint = "Edit source of "+r.h.label(), "ref, path or url · E edits the note in $EDITOR · esc cancel"
	} else if on == nil {
		title = "New source of " + p.holders[0].label()
	}
	row := r
	m.form = &form{title: oneLine(title), fields: fields, hint: hint, anyChange: true, create: r == nil,
		// A read-only note last (several lines): enter saves from the URL.
		saveAt: func(f *form) bool { return note.readOnly && f.field() == url },
		submit: func(m *Model, _ []string) tea.Cmd {
			s, why := editedSource(was, line, ref, path, ln, sym, url, note)
			if why != "" {
				m.refuseInline(why)
				return nil
			}
			if row == nil {
				return m.addSource(pickHolder(holders, on), s)
			}
			if model.SourcesEqual([]model.Source{s}, []model.Source{was}) {
				m.form = nil
				return m.say("Nothing changed")
			}
			next := append([]model.Source{}, row.h.srcs...)
			next[row.i] = s
			return m.setSources(row.h, next, "Updated a source of "+row.h.ref, true)
		}}
	return nil
}

// onPicker is the new-source form's element picker, on the row's element
// (else the tab's own); nil when the tab has one element.
func onPicker(p srcPane) *formField {
	if len(p.holders) < 2 {
		return nil
	}
	var choices []string
	for _, h := range p.holders {
		choices = append(choices, h.label())
	}
	def := p.holders[0].label()
	if rows := sourceRows(p.holders); p.cur.row < len(rows) {
		def = rows[p.cur.row].h.label()
	}
	return choiceField("On", choices, def)
}

// pickHolder is the holder on names (the tab's own without a picker).
func pickHolder(hs []srcHolder, on *formField) srcHolder {
	if on != nil {
		for _, x := range hs {
			if x.label() == on.value() {
				return x
			}
		}
	}
	return hs[0]
}

// editedSource is was with what the fields changed (an untouched or
// read-only field keeps its value byte for byte), or why it cannot be.
func editedSource(was model.Source, wasLine string, ref, path, ln, sym, url, note *formField) (model.Source, string) {
	s := was
	set := func(dst *string, f *formField) {
		if v := f.value(); !f.readOnly && v != strings.TrimSpace(*dst) {
			*dst = v
		}
	}
	set(&s.Ref, ref)
	set(&s.Path, path)
	set(&s.Symbol, sym)
	set(&s.URL, url)
	set(&s.Note, note)
	switch v := ln.value(); {
	case v == "":
		s.Line = nil
	case v != wasLine:
		n, err := strconv.Atoi(v)
		if err != nil {
			return s, "Line: " + oneLine(v) + " is not a number"
		}
		s.Line = &n
	}
	return s, ""
}

// addSource appends s to h: source add.
func (m *Model) addSource(h srcHolder, s model.Source) tea.Cmd {
	if why := m.staleInline(h, false); why != "" {
		m.refuseInline(why)
		return nil
	}
	in := core.SourceAddIn{Ref: h.ref, Kind: h.kind, Source: []string{sourceJSON(s)}}
	return runOp(m, sourcesGuarded(core.SourceAdd(), h, false), in, opSpec[core.EditOut]{
		then: m.edited("Added a source to "+h.ref, m.srcSelect(h, s, len(h.srcs))), fail: formFail})
}

// setSources replaces h's sources with next (the list shown, changed in
// one place): source set, or source clear when next is empty.
func (m *Model) setSources(h srcHolder, next []model.Source, msg string, inForm bool) tea.Cmd {
	if why := m.staleInline(h, true); why != "" {
		if inForm {
			m.refuseInline(why)
			return nil
		}
		return m.say(why)
	}
	spec := opSpec[core.EditOut]{then: m.edited(msg, nil)}
	if inForm {
		spec.fail = formFail
		if i := len(next) - 1; i >= 0 {
			// The edited source keeps the cursor: it is the one that differs.
			for j := range next {
				if j >= len(h.srcs) || !model.SourcesEqual(next[j:j+1], h.srcs[j:j+1]) {
					i = j
					break
				}
			}
			spec.then = m.edited(msg, m.srcSelect(h, next[i], i))
		}
	}
	if len(next) == 0 {
		return runOp(m, sourcesGuarded(core.SourceClear(), h, true), core.SourceClearIn{Ref: h.ref, Kind: h.kind}, spec)
	}
	return runOp(m, sourcesGuarded(core.SourceSet(), h, true), core.SourceEditIn{Ref: h.ref, Kind: h.kind, Source: sourcesJSON(next)}, spec)
}

// srcSelect puts the Sources cursor on source s of h (at index i of the
// new list) after the write: its key, its occurrence counted up to i.
func (m *Model) srcSelect(h srcHolder, s model.Source, i int) func(m *Model) {
	n := 0
	k := sourceKey(s)
	for j := 0; j < min(i, len(h.srcs)); j++ {
		if sourceKey(h.srcs[j]) == k {
			n++
		}
	}
	key := h.key + "\x00" + k + "\x00#" + strconv.Itoa(n+1)
	return func(m *Model) {
		if m.ws == wsRules {
			m.rw.srcCur.key = key
		} else {
			m.srcCur.key = key
		}
	}
}

// sourceNote edits a source's note in $EDITOR (it may span lines).
func (m *Model) sourceNote(p srcPane, r srcRow) tea.Cmd {
	was := r.h.srcs[r.i]
	return m.editText(was.Note, func(m *Model, s string) tea.Cmd {
		next := append([]model.Source{}, r.h.srcs...)
		next[r.i].Note = s
		return m.setSources(r.h, next, "Updated a note of "+r.h.ref, false)
	})
}

// removeSource asks, then removes one source: the rest as shown (source
// set), or source clear for the last.
func (m *Model) removeSource(p srcPane, r srcRow) tea.Cmd {
	s := r.h.srcs[r.i]
	next := append(append([]model.Source{}, r.h.srcs[:r.i]...), r.h.srcs[r.i+1:]...)
	m.confirm = &confirmBox{title: "Delete this source of " + oneLine(r.h.ref) + "?", action: "Delete",
		lines: []string{oneLine(model.Clip(sourceText(s))), plainCount(len(next), "source") + " stay."},
		run:   func(m *Model) tea.Cmd { return m.setSources(r.h, next, "Deleted a source of "+r.h.ref, false) }}
	return nil
}

// clearSources asks, then removes every source of h (source clear).
func (m *Model) clearSources(p srcPane, h srcHolder) tea.Cmd {
	m.confirm = &confirmBox{title: "Clear the sources of " + oneLine(h.ref) + "?", action: "Clear",
		lines: []string{"Removes its " + plainCount(len(h.srcs), "source") + " (u undoes it)."},
		run:   func(m *Model) tea.Cmd { return m.setSources(h, nil, "Cleared the sources of "+h.ref, false) }}
	return nil
}

// sourceText is a source on one line: its ref, path:line, symbol and url.
func sourceText(s model.Source) string {
	var parts []string
	if s.Ref != "" {
		parts = append(parts, s.Ref)
	}
	if p := sourcePath(s); p != "" {
		parts = append(parts, p)
	}
	if s.Symbol != "" {
		parts = append(parts, s.Symbol)
	}
	if s.URL != "" {
		parts = append(parts, s.URL)
	}
	if len(parts) == 0 {
		return "(empty)"
	}
	return strings.Join(parts, "  ")
}

func sourcePath(s model.Source) string {
	if s.Path == "" {
		if s.Line != nil {
			return ":" + strconv.Itoa(*s.Line)
		}
		return ""
	}
	if s.Line != nil {
		return s.Path + ":" + strconv.Itoa(*s.Line)
	}
	return s.Path
}

// sourcesSummary is a detail's line counting its element's sources.
func (m *Model) sourcesSummary(ss []model.Source) []string {
	if len(ss) == 0 {
		return nil
	}
	return []string{m.kv("Sources", m.st.text.Render(strconv.Itoa(len(ss)))+m.st.muted.Render("  the Sources tab lists and edits them"))}
}

// sourceProblems are validate's problems on source i of h.
func (m *Model) sourceProblems(h srcHolder, i int) []contract.Problem {
	var out []contract.Problem
	pre := "sources/" + strconv.Itoa(i)
	for _, p := range m.elemProblems(h.meta) {
		if p.Field == pre || strings.HasPrefix(p.Field, pre+"/") {
			out = append(out, p)
		}
	}
	return out
}

// sourceRowLine is one source row: its ref (else its path or url) first,
// the rest muted, the url as a link.
func (m *Model) sourceRowLine(r srcRow, cur bool, iw int) string {
	st, g := m.st, m.g
	s := r.h.srcs[r.i]
	lead := st.on(st.text, cur).Render("   ")
	if cur {
		lead = st.on(st.text, cur).Render(" ") + st.on(st.accent, cur).Render(fit(g.cursor, 1, "")) + st.on(st.text, cur).Render(" ")
	}
	mark := ""
	if ps := m.sourceProblems(r.h, r.i); len(ps) > 0 {
		mark = m.probMark(ps, cur) + st.on(st.text, cur).Render(" ")
	}
	var rest []string
	if pth := sourcePath(s); pth != "" {
		rest = append(rest, pth)
	}
	if s.Symbol != "" {
		rest = append(rest, s.Symbol)
	}
	head := s.Ref
	if head == "" && len(rest) > 0 {
		head, rest = rest[0], rest[1:]
	}
	text, tail := st.on(st.text, cur).Render(oneLine(head)), ""
	if len(rest) > 0 {
		tail = st.on(st.muted, cur).Render("  " + oneLine(strings.Join(rest, "  ")))
	}
	switch {
	case s.URL != "" && head == "":
		text = st.on(st.link, cur).Render(oneLine(s.URL))
	case s.URL != "":
		tail += st.on(st.link, cur).Render("  " + oneLine(s.URL))
	}
	return m.row(lead+mark+text+tail, "", iw-1, cur)
}

// sourcesLines draws a Sources tab: each holder with sources, its rows,
// then the focused source in full (each url a link).
func (m *Model) sourcesLines(p srcPane, focused bool, what string, iw, ih int) []string {
	st, g := m.st, m.g
	rows := sourceRows(p.holders)
	var lines []string
	if len(rows) == 0 {
		lines = append(lines, " "+st.muted.Render(g.text("No sources yet "+g.dash+" where "+what+" comes from: a statute, a ticket, a file in the code.")))
		hint := "enter focuses the tab, then n adds one"
		if focused {
			hint = "n adds one (ref, path:line, symbol, url, note)"
		}
		return append(lines, "", " "+st.muted.Render(g.text(hint)))
	}
	cursorAt, last := 0, ""
	for i, r := range rows {
		if r.h.key != last {
			if last != "" {
				lines = append(lines, "")
			}
			last = r.h.key
			lines = append(lines, " "+fitStyled(st.bold.Render(oneLine(r.h.label()))+st.muted.Render("  "+plainCount(len(r.h.srcs), "source")), iw-2, g.ellipsis))
		}
		cur := focused && i == p.cur.row
		if cur {
			cursorAt = len(lines)
		}
		lines = append(lines, m.sourceRowLine(r, cur, iw))
	}
	// The footer is pinned: the focused source in full (its problems, the
	// whole url, the note), then the keys; the rows scroll above it.
	hint := "enter focuses the tab: n adds, e edits, d deletes"
	if focused {
		hint = "n add " + g.dot + " e edit " + g.dot + " E note " + g.dot + " d delete " + g.dot + " x clear " + g.dot + " o open url"
	}
	var foot []string
	if r := p.cur.row; focused && r < len(rows) {
		foot = append(foot, " "+st.border.Render(strings.Repeat(g.h, max(iw-3, 1))))
		foot = append(foot, m.sourceDetail(rows[r], iw)...)
	}
	foot = append(foot, " "+st.muted.Render(fitStyled(g.text(hint), iw-2, g.ellipsis)))
	if room := max(ih-3, 1); len(foot) > room {
		// Never more than leaves three rows: the rest of a long note is E's.
		foot = append(foot[:room-1], " "+st.muted.Render(g.ellipsis+" E shows the whole note"))
		if room == 1 {
			foot = foot[len(foot)-1:]
		}
	}
	avail := max(ih-len(foot), 1)
	lines = keepInView(lines, cursorAt, avail)
	if len(lines) > avail {
		lines = lines[:avail]
	}
	for len(lines) < avail {
		lines = append(lines, "")
	}
	return append(lines, foot...)
}

// sourceDetail is a source in full, with its problems.
func (m *Model) sourceDetail(r srcRow, iw int) []string {
	st, g := m.st, m.g
	s := r.h.srcs[r.i]
	dash := st.muted.Render(g.dash)
	val := func(v string) string {
		if v == "" {
			return dash
		}
		return st.text.Render(fitStyled(oneLine(v), max(iw-16, 4), g.ellipsis))
	}
	var lines []string
	for _, p := range m.sourceProblems(r.h, r.i) {
		gl, sty := g.warn, st.warning
		if p.Severity == contract.SeverityError {
			gl, sty = g.errG, st.er
		}
		lines = append(lines, " "+sty.Render(fitStyled(oneLine(gl+" "+p.Message), iw-2, g.ellipsis)))
	}
	lines = append(lines, m.kv("Ref", val(s.Ref)), m.kv("Path", val(sourcePath(s))), m.kv("Symbol", val(s.Symbol)))
	if s.URL == "" {
		lines = append(lines, m.kv("URL", dash))
	}
	// The url whole, in pieces of the column's width (at most 2048 bytes).
	for i, piece := range chunks(oneLine(s.URL), max(iw-16, 4)) {
		label := ""
		if i == 0 {
			label = "URL"
		}
		lines = append(lines, m.kv(label, st.link.Render(piece)))
	}
	if s.Note == "" {
		lines = append(lines, m.kv("Note", dash))
	} else {
		for i, l := range wrap(s.Note, max(iw-16, 4)) {
			label := ""
			if i == 0 {
				label = "Note"
			}
			lines = append(lines, m.kv(label, st.text.Render(l)))
		}
	}
	return lines
}

// chunks cuts s into pieces of at most w cells.
func chunks(s string, w int) []string {
	var out []string
	cur, cw := []rune{}, 0
	for _, r := range s {
		rw := max(width(string(r)), 1)
		if cw+rw > w && len(cur) > 0 {
			out = append(out, string(cur))
			cur, cw = cur[:0], 0
		}
		cur, cw = append(cur, r), cw+rw
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

// sourcesHints are a focused Sources tab's keys.
func sourcesHints() []hint {
	return []hint{{key: "n", label: "add", write: true}, {key: "e", label: "edit", write: true}, {key: "E", label: "note", write: true},
		{key: "d", label: "delete", write: true}, {key: "x", label: "clear", write: true}, {key: "o", label: "open url"},
		{key: "j/k", label: "select"}, {key: "[ ]", label: "tabs"}}
}

// sourcesCommands are a Sources tab's palette verbs: exactly what its keys
// do there, each naming the element and the source under the cursor.
func (m *Model) sourcesCommands(p srcPane, ws int) []palCmd {
	if len(p.holders) == 0 {
		return nil
	}
	cli := m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, ws, c}) }
	rows := sourceRows(p.holders)
	on := p.holders[0]
	if p.cur.row < len(rows) {
		on = rows[p.cur.row].h
	}
	add("Add a source to "+on.label(), "n", cli("source.add", core.SourceAddIn{Ref: on.ref, Kind: on.kind, Source: []string{`{ref: "…"}`}}))
	if p.cur.row >= len(rows) {
		return out
	}
	r := rows[p.cur.row]
	what := oneLine(model.Clip(sourceText(r.h.srcs[r.i])))
	set := cli("source.set", core.SourceEditIn{Ref: r.h.ref, Kind: r.h.kind, Source: []string{"…"}})
	add("Edit source "+what+" of "+r.h.ref, "e", set)
	add("Edit the note of source "+what, "E", set)
	add("Delete source "+what+" of "+r.h.ref, "d", set)
	add("Clear the sources of "+r.h.label(), "x", cli("source.clear", core.SourceClearIn{Ref: r.h.ref, Kind: r.h.kind}))
	if u := r.h.srcs[r.i].URL; model.SourceURLOK(u) {
		add("Open "+oneLine(u), "o", "")
	}
	add("Copy "+r.h.ref, "y", "")
	return out
}
