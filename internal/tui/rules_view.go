//go:build !js

package tui

import (
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// rulesBody draws Rules: Rule sets, Rules and Problems on the left, the
// focused rule on the right.
func (m *Model) rulesBody(w, h, y int) []string {
	if m.snap.state != stateReady {
		return m.stateBody(w, h)
	}
	rw := &m.rw
	m.rects = [5]rect{}
	defer m.rulesHits()
	if m.single() || m.screen == screenFull {
		if rw.focus == focusMain || m.form != nil {
			// A form is drawn in the main pane: it shows while open.
			m.rects[focusMain] = rect{0, y, w, h}
			return m.rwMain(w, h)
		}
		m.rects[rw.focus] = rect{0, y, w, h}
		return m.rwPanel(rw.focus, w, h)
	}
	lw := m.leftWidth(w)
	want := make([]int, numRulePanels)
	for p := range want {
		want[p] = max(len(m.rwRows(p, lw-2)), 1) + 2
	}
	grow := rw.focus
	if grow == focusMain {
		grow = rw.last
	}
	hs := stackHeights(want, grow, h)
	var left []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(left), lw, hs[p]}
		left = append(left, m.rwPanel(p, lw, hs[p])...)
	}
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(left[:min(len(left), h)], m.rwMain(w-lw, h))
}

// rwPanel draws one numbered list panel of Rules.
func (m *Model) rwPanel(p, w, h int) []string {
	st, g := m.st, m.g
	rw := &m.rw
	title := "[" + strconv.Itoa(p+1) + "] " + rulePanelTitles[p]
	if s := m.rwSet(); p == rRules && s != nil {
		title += " " + g.dot + " " + s.ref()
	}
	if m.loading {
		title = m.spinGlyph() + " " + title
	}
	rows := m.rwRows(p, w-2)
	n := len(m.rwItems(p))
	right := "0"
	if n > 0 {
		right = strconv.Itoa(rw.cur[p]+1) + "/" + strconv.Itoa(n)
	}
	if n > 0 {
		rows = rows[window(rw.cur[p], 0, len(rows), h-2):]
	}
	return panel{title: " " + title + " ", right: right, lines: rows, focused: rw.focus == p}.render(st, g, w, h)
}

// rwRows are a Rules panel's rows.
func (m *Model) rwRows(p, w int) []string {
	switch p {
	case rSets:
		return m.setRows(w)
	case rRules:
		return m.ruleEntryRows(w)
	}
	items := make([]problemItem, 0)
	for _, q := range m.rwProblems() {
		items = append(items, problemItem{p: q})
	}
	if len(items) == 0 {
		return []string{" " + m.st.success.Render(m.g.check+" no rule problems")}
	}
	focused := 0
	if m.rw.focus == rProblems {
		focused = 1
	}
	var out []string
	for _, r := range m.problemRowsOf(items, m.rw.cur[rProblems], w, false, focused) {
		out = append(out, r.text)
	}
	return out
}

// rowMark is a Rules list row's cursor mark, and whether it is the
// focused cursor row.
func (m *Model) rowMark(p, i int) (string, bool) {
	st, rw := m.st, &m.rw
	cur := rw.focus == p && i == rw.cur[p]
	if i == rw.cur[p] {
		return st.on(st.accent, cur).Render(fit(m.g.cursor, 2, "")), cur
	}
	return st.on(st.text, cur).Render("  "), cur
}

// entryFails reports whether e fails: validate's errors about it (a type
// error, a failing case), or its last test run (current) failed.
func (m *Model) entryFails(e ruleEntry) bool {
	for _, p := range m.entryProblems(e) {
		if p.Severity == contract.SeverityError {
			return true
		}
	}
	if e.kind == rkRule {
		if run, ok := m.runShown(e.rule.ID); ok && !run.running && (run.failed > 0 || run.errored) {
			return true
		}
	}
	return false
}

// setRows draws [1]: each context, then its objects with rules, indented,
// each with its count and ✖ when a rule there fails.
func (m *Model) setRows(w int) []string {
	st, g := m.st, m.g
	sets := m.rwSets()
	if len(sets) == 0 {
		return []string{" " + st.muted.Render("No contexts yet.")}
	}
	var out []string
	for i, s := range sets {
		mk, cur := m.rowMark(rSets, i)
		rules := s.rules()
		fails := false
		for _, e := range rules {
			fails = fails || m.entryFails(e)
		}
		var label string
		if s.o == nil {
			label = st.on(st.bold, cur).Render(oneLine(s.c.Name))
		} else {
			gl, _ := g.kind(deref(s.o.Kind))
			label = st.on(st.text, cur).Render("  ") + st.on(st.accent, cur).Render(gl+" ") + st.on(st.text, cur).Render(oneLine(s.o.Name))
		}
		right := st.on(st.muted, cur).Render(strconv.Itoa(len(rules)))
		if fails {
			right += st.on(st.text, cur).Render(" ") + st.on(st.er, cur).Render(g.errG)
		}
		out = append(out, m.row(mk+label, right+st.on(st.text, cur).Render(" "), w, cur))
	}
	return out
}

// ruleEntryRows draws [2]: the enforcement glyph first, the ID, the
// summary; the kind (or object) and severity muted at the right, then the
// test state.
func (m *Model) ruleEntryRows(w int) []string {
	st, g := m.st, m.g
	s := m.rwSet()
	rules := m.rwRules()
	if len(rules) == 0 {
		where := "this context"
		if s != nil {
			where = s.ref()
		}
		var out []string
		for _, l := range wrap(g.text("No rules in "+where+" "+g.dash+" n adds one: a CEL condition every valid object meets."), w-2) {
			out = append(out, " "+st.muted.Render(l))
		}
		return out
	}
	multi := s != nil && s.o == nil
	var out []string
	for i, e := range rules {
		mk, cur := m.rowMark(rRules, i)
		sp := st.on(st.text, cur).Render(" ")
		head := mk + m.enforcementGlyph(e.enforcement(), cur) + sp
		if i == m.rw.cur[rRules] {
			head += st.on(st.bold, cur).Render(oneLine(e.id()))
		} else {
			head += st.on(st.text, cur).Render(oneLine(e.id()))
		}
		if multi && e.kind != rkField {
			head += st.on(st.muted, cur).Render(" " + oneLine(e.o.Name))
		}
		mark := ""
		if ps := m.entryProblems(e); len(ps) > 0 {
			mark = sp + m.probMark(ps, cur)
		}
		sev := st.on(st.muted, cur).Render(e.severity())
		state := ""
		if e.kind == rkRule {
			state = sp + m.ruleState(e.rule, cur)
		} else {
			state = sp + st.on(st.muted, cur).Render(e.kindName())
		}
		// The ID always shows: the right side gives way first (the state,
		// then the severity), then the summary.
		right := sev + state + mark
		for _, r := range []string{sev + state + mark, sev + mark, mark} {
			right = r
			if width(head)+width(r)+3 <= w {
				break
			}
		}
		left := head + st.on(st.muted, cur).Render(" "+oneLine(e.summary()))
		out = append(out, m.row(left, right+sp, w, cur))
	}
	return out
}

// enforcementLine says what the enforcement glyph means for this rule:
// the screen's most important signal.
func (m *Model) enforcementLine(e ruleEntry) string {
	st, g := m.st, m.g
	var what string
	switch e.enforcement() {
	case model.EnforceNative:
		what = "native: the generated schemas enforce it"
	case model.EnforceExtension:
		what = "extension: only x-domainforge aware generators enforce it"
	default:
		what = "docs only: written into descriptions; your code must implement it"
	}
	return m.enforcementGlyph(e.enforcement(), false) + " " + st.text.Render(g.text(what))
}

// rwMain is the main pane: the rule's header, enforcement line, tabs and
// tab; a sentence form above the tab, a stacked one in place of it.
func (m *Model) rwMain(w, h int) []string {
	st, g := m.st, m.g
	rw := &m.rw
	iw, ih := w-2, h-2
	focused := rw.focus == focusMain
	e := m.rwRule()
	if e == nil {
		msg := []string{" " + st.muted.Render(g.text("No rule selected "+g.dash+" n adds one; [1] picks a context or object."))}
		if m.form != nil && !m.form.row {
			msg = nil
			for _, l := range m.form.render(st, g, iw-2) {
				msg = append(msg, " "+l)
			}
		}
		m.tabSpans = nil
		return panel{lines: msg, focused: focused || m.form != nil}.render(st, g, w, h)
	}
	head := m.enforcementGlyph(e.enforcement(), false) + " " + st.bold.Render(oneLine(e.id())) + "  " + st.muted.Render(oneLine(e.kindName()+" of "+objRef(e.c, e.o)+" "+g.dot+" "+e.severity()))
	if ps := m.entryProblems(*e); len(ps) > 0 {
		errs, warns := count(ps)
		if errs > 0 {
			head += "  " + st.er.Render(g.errG+" "+strconv.Itoa(errs))
		}
		if warns > 0 {
			head += "  " + st.warning.Render(g.warn+" "+strconv.Itoa(warns))
		}
	}
	lines := []string{" " + fitStyled(head, iw-1, g.ellipsis), " " + fitStyled(m.enforcementLine(*e), iw-1, g.ellipsis), " " + m.tabRow(ruleTabs, rw.tab, iw), st.border.Render(strings.Repeat(g.h, iw))}
	var body []string
	switch f := m.form; {
	case f != nil && f.row:
		lines = append(lines, " "+st.bold.Render(fitStyled(oneLine(f.title), iw-2, g.ellipsis)))
		lines = append(lines, f.sentenceLines(st, g, iw-3, "  ")...)
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
	case f != nil:
		if strings.HasPrefix(f.at, "scaffold:") {
			// The proposal stays in view above its accept form.
			body = append(m.scaffoldLines(iw), "")
		}
		for _, l := range f.render(st, g, iw-2) {
			body = append(body, " "+l)
		}
	}
	strip := m.problemStrip(append(m.entryProblems(*e), m.opProbs...), iw)
	avail := max(ih-len(lines)-len(strip), 0)
	if len(strip) > 0 {
		avail = max(avail-1, 0)
	}
	if m.form == nil || m.form.row {
		body = m.ruleTab(*e, iw, avail)
	} else {
		body = keepInView(body, len(body)-1, avail)
	}
	if len(body) > avail {
		body = body[:avail]
	}
	lines = append(lines, body...)
	if len(strip) > 0 {
		for len(lines) < ih-len(strip)-1 {
			lines = append(lines, "")
		}
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
		lines = append(lines, strip...)
	}
	return panel{lines: lines, focused: focused}.render(st, g, w, h)
}

// tabRow is a tab row: full labels, else the active one only; it records
// the tabs' spans for the mouse.
func (m *Model) tabRow(tabs []string, cur, iw int) string {
	st, g := m.st, m.g
	var parts []string
	for i, t := range tabs {
		if i == cur {
			parts = append(parts, st.activeTab.Render(" "+t+" "))
		} else {
			parts = append(parts, st.muted.Render(" "+t+" "))
		}
	}
	row := strings.Join(parts, " ")
	m.tabSpans = spans(0, parts, 1)
	if width(row)+2 > iw {
		row = strings.Join(parts, "")
		m.tabSpans = spans(0, parts, 0)
	}
	if width(row)+2 > iw {
		row = st.muted.Render(g.ellipsis) + parts[cur] + st.muted.Render(g.ellipsis)
		m.tabSpans = make([][2]int, len(parts))
		e := width(g.ellipsis)
		m.tabSpans[cur] = [2]int{e, e + width(parts[cur])}
	}
	return fitStyled(row, iw-1, g.ellipsis)
}

// ruleTab draws the shown tab of a rule.
func (m *Model) ruleTab(e ruleEntry, iw, ih int) []string {
	switch m.rw.tab {
	case rtTests:
		return m.testsTab(e, iw, ih)
	case rtOutput:
		return m.outputTab(e, iw, ih)
	case rtLinks:
		return m.linksTab(e, iw, ih)
	}
	lines := m.editorTab(e, iw)
	if over := len(lines) - ih; over > 0 {
		m.rw.scroll = min(m.rw.scroll, over)
		lines = lines[m.rw.scroll:]
	}
	return lines
}

// highlightLines is an expression, highlighted by role, wrapped into lines
// of w cells at spaces where it can (the roles come from the whole text,
// so a string literal across a break keeps its color).
func (st styles) highlightLines(s string, w int) []string {
	r := []rune(oneLine(s))
	roles := exprRoles(r)
	w = max(w, 8)
	var out []string
	for i := 0; i < len(r); {
		j := min(i+w, len(r))
		if j < len(r) {
			if k := lastSpace(r[i:j]); k > 0 {
				j = i + k + 1
			}
		}
		out = append(out, st.runs(r[i:j], roles[i:j], -1))
		i = j
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func lastSpace(r []rune) int {
	for k := len(r) - 1; k > 0; k-- {
		if r[k] == ' ' {
			return k
		}
	}
	return -1
}

// checkMark is what validate says of an expression: its type error, else
// that it type-checks.
func (m *Model) checkMark(e ruleEntry) string {
	st, g := m.st, m.g
	for _, p := range m.entryProblems(e) {
		if p.Code == model.CodeRuleTypeError {
			return st.er.Render(g.errG + " " + oneLine(p.Message))
		}
	}
	return st.success.Render(g.check + " type-checks")
}

// editorTab draws the Editor tab: the expression highlighted, whether it
// type-checks, and the rule's message and severity (e edits them).
func (m *Model) editorTab(e ruleEntry, iw int) []string {
	st, g := m.st, m.g
	kv := func(k, v string) string {
		return " " + st.muted.Render(fit(k, 11, "")) + fitStyled(st.text.Render(oneLine(v)), iw-13, g.ellipsis)
	}
	var lines []string
	switch e.kind {
	case rkField:
		lines = append(lines, " "+st.muted.Render("Constraints of "+objRef(e.c, e.o)+"."+e.fld.Name+" (read-only here)"))
		for _, part := range strings.Split(strings.TrimPrefix(constraintWords(e.fld), e.fld.Name+": "), ", ") {
			lines = append(lines, "   "+st.text.Render(oneLine(part)))
		}
		lines = append(lines, "", kv("Type", deref(e.fld.Type)),
			"", " "+st.muted.Render(g.text("Edit them in Domain "+g.crumb+" Fields: o opens the field there (esc comes back).")))
		return lines
	case rkGuard:
		lines = append(lines, " "+st.muted.Render("Guard of "+e.machine().trRef(e.tr)))
		for _, l := range st.highlightLines(e.expression(), iw-4) {
			lines = append(lines, "   "+l)
		}
		lines = append(lines, "   "+fitStyled(m.checkMark(e), iw-4, g.ellipsis), "",
			kv("Event", e.tr.Event+" (its payload is event)"), kv("Reads", "the fields, self and event"),
			"", " "+st.muted.Render(g.text("e edits it (the guard editor Flows and the Lifecycle tab share); empty clears it.")))
		return lines
	}
	r := e.rule
	if x := deref(r.Expression); x != "" {
		lines = append(lines, " "+st.muted.Render("Expression"))
		for _, l := range st.highlightLines(x, iw-4) {
			lines = append(lines, "   "+l)
		}
		lines = append(lines, "   "+fitStyled(m.checkMark(e), iw-4, g.ellipsis))
	} else {
		lines = append(lines, " "+st.muted.Render("Expression"), "   "+st.warning.Render(g.text("none: a rule in prose only "+g.dash+" e adds a CEL expression")))
	}
	msg := deref(r.Message)
	if msg == "" {
		msg = "(none)"
	}
	reqs := strings.Join(r.Requirements, " ")
	if reqs == "" {
		reqs = "(none: L links one)"
	}
	lines = append(lines, "", kv("Message", msg), kv("Severity", e.severity()), kv("Satisfies", reqs),
		kv("Cases", plainCount(len(r.Tests), "case")),
		"", " "+st.muted.Render(g.text("e edits (the expression is checked as you type; "+g.updown+" completes a field)")))
	return lines
}

// testsTab draws the Tests tab: each case with what it expects and, after
// t, what the rule made of it (the CEL error wrapped under it), the add
// row, then S's proposal.
func (m *Model) testsTab(e ruleEntry, iw, ih int) []string {
	st, g := m.st, m.g
	if e.kind != rkRule {
		var out []string
		for _, l := range wrap(g.text("Only object rules have stored test cases. On the command line, domainforge rule test "+e.ref()+" --payload '{…}' evaluates one."), iw-2) {
			out = append(out, " "+st.muted.Render(l))
		}
		return out
	}
	r := e.rule
	focused := m.rw.focus == focusMain
	run, ran := m.runShown(r.ID)
	state := st.muted.Render("not run on this version " + g.dash + " t runs them")
	switch {
	case ran && run.running:
		state = st.accent.Render(m.spinGlyph() + " testing")
	case ran && run.failure != "":
		state = st.er.Render(g.errG + " " + oneLine(run.failure))
	case ran && len(run.issues) > 0:
		state = st.er.Render(g.errG + " does not type-check: " + oneLine(run.issues[0].Message))
	case ran && run.failed > 0:
		state = st.er.Render(g.errG + " " + strconv.Itoa(run.passed) + "/" + strconv.Itoa(run.passed+run.failed) + " pass")
	case ran:
		state = st.success.Render(g.check + " " + strconv.Itoa(run.passed) + "/" + strconv.Itoa(run.passed+run.failed) + " pass")
	}
	if ran && run.unchecked > 0 {
		state += st.warning.Render(" " + strconv.Itoa(run.unchecked) + " not run: time ran out")
	}
	lines := []string{" " + m.row(st.muted.Render(plainCount(len(r.Tests), "case")+" "+g.dot+" t runs "+g.dot+" S scaffolds"), state, iw-2, false)}
	cursorAt := 0
	for i, t := range r.Tests {
		if i == m.rw.caseRow {
			cursorAt = len(lines)
		}
		var res *model.TestResult
		if ran && !run.running && i < len(run.results) {
			res = &run.results[i]
		}
		lines = append(lines, m.caseLines(t, i, res, focused, iw)...)
	}
	addCur := focused && m.rw.caseRow >= len(r.Tests)
	if m.rw.caseRow >= len(r.Tests) {
		cursorAt = len(lines)
	}
	lines = append(lines, " "+m.row(st.on(st.muted, addCur).Render("  + add a test case (n)"), "", iw-2, addCur))
	lines = append(lines, m.scaffoldLines(iw)...)
	return keepInView(lines, cursorAt, ih)
}

// caseLines are one case of the Tests tab: its result (after a run), name
// and expectation, its payload, and an evaluation's error wrapped under.
func (m *Model) caseLines(t *model.DocRuleTest, i int, res *model.TestResult, focused bool, iw int) []string {
	st, g := m.st, m.g
	cur := focused && i == m.rw.caseRow
	mark := st.on(st.text, cur).Render("  ")
	if i == m.rw.caseRow {
		mark = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
	}
	glyph, got, errLine := st.on(st.muted, cur).Render(g.dot), "", ""
	if res != nil {
		glyph = st.on(st.er, cur).Render(g.errG)
		if res.OK {
			glyph = st.on(st.success, cur).Render(g.check)
		}
		got, errLine = " "+g.dot+" got "+res.Result, res.Error
	}
	name := t.Name
	if name == "" {
		name = "case " + strconv.Itoa(i+1)
	}
	left := mark + glyph + st.on(st.text, cur).Render(" "+oneLine(name))
	right := st.on(st.muted, cur).Render("expects "+t.Expect+got) + st.on(st.text, cur).Render(" ")
	lines := []string{" " + m.row(left, right, iw-2, cur), "     " + fitStyled(st.muted.Render(oneLine(payloadText(t.Payload))), iw-7, g.ellipsis)}
	if errLine != "" {
		for _, l := range wrap(errLine, iw-9) {
			lines = append(lines, "     "+st.er.Render(l))
		}
	}
	return lines
}

// scaffoldLines draw S's proposal: each sample, what the rule makes of
// it, and what it could not satisfy.
func (m *Model) scaffoldLines(iw int) []string {
	st, g := m.st, m.g
	sc := m.scaffoldShown()
	if sc == nil {
		return nil
	}
	lines := []string{""}
	switch {
	case sc.busy:
		return append(lines, " "+st.accent.Render(m.spinGlyph()+" scaffolding samples"+g.ellipsis))
	case sc.out == nil:
		msg := "the proposal did not run"
		if len(sc.err) > 0 {
			msg = sc.err[0].Message
		}
		for _, l := range wrap(g.errG+" "+msg, iw-4) {
			lines = append(lines, " "+st.er.Render(l))
		}
		return lines
	}
	out := sc.out
	lines = append(lines, " "+st.bold.Render("Proposed cases")+st.muted.Render(g.text(" (S: from the field types and constraints) "+g.dot+" a adds them")))
	sample := func(s core.ScaffoldSample) {
		res := st.success.Render("the rule: " + s.Result)
		switch s.Result {
		case model.ResultFail:
			res = st.warning.Render("the rule: fail")
		case model.ResultError:
			res = st.er.Render("the rule: error " + g.dash + " not offered")
		}
		lines = append(lines, "   "+m.row(st.text.Render(oneLine(s.Name)), res, iw-4, false))
		lines = append(lines, "     "+fitStyled(st.muted.Render(oneLine(payloadText(s.Payload))), iw-7, g.ellipsis))
		if s.Error != "" {
			for _, l := range wrap(s.Error, iw-9) {
				lines = append(lines, "     "+st.er.Render(l))
			}
		}
	}
	sample(out.Valid)
	if out.Invalid != nil {
		sample(*out.Invalid)
	}
	for _, n := range out.Notes {
		for _, l := range wrap(g.warn+" "+n, iw-6) {
			lines = append(lines, "   "+st.warning.Render(l))
		}
	}
	return lines
}

// locWhat says how a generated line carries the rule, from its pointer.
func locWhat(l core.GenLocation) string {
	p := l.Pointer
	switch {
	case strings.Contains(p, "/x-domainforge-rules"):
		return "x-domainforge-rules entry"
	case strings.Contains(p, "/x-domainforge-lifecycle"):
		return "x-domainforge-lifecycle transition"
	case strings.Contains(p, "/x-domainforge-transitions"):
		return "x-domainforge-transitions entry"
	case strings.HasSuffix(p, "/description"):
		return "description line"
	case strings.Contains(p, "/required/"):
		return "required"
	case strings.Contains(p, "/properties/"):
		return "native keywords"
	}
	return p
}

// outputTab draws the Output tab: where the rule appears in each
// generated file (gen locate), by file then line; enter opens one in
// Generate's Preview.
func (m *Model) outputTab(e ruleEntry, iw, ih int) []string {
	st, g := m.st, m.g
	tr := &m.rw.out
	lines := []string{" " + st.muted.Render(fitStyled(g.text("Where "+e.id()+" appears in the generated files "+g.dot+" enter opens one in Generate"), iw-2, g.ellipsis))}
	out := m.rwOutput()
	switch {
	case out == nil && len(tr.err) > 0 && tr.ref == e.ref():
		return append(lines, " "+st.er.Render(fitStyled(g.errG+" "+oneLine(tr.err[0].Message), iw-2, g.ellipsis)))
	case out == nil:
		return append(lines, " "+st.accent.Render(m.spinGlyph()+" locating"+g.ellipsis))
	case len(out.Locations) == 0:
		return append(lines, " "+st.muted.Render(g.text("No generated line comes from it "+g.dash+" docs only, or no target enabled.")))
	}
	focused := m.rw.focus == focusMain
	cursorAt, file := 0, ""
	for i, l := range out.Locations {
		if l.File != file {
			file = l.File
			lines = append(lines, " "+st.bold.Render(oneLine(l.File))+st.muted.Render("  "+oneLine(l.Target)))
		}
		cur := focused && i == tr.row
		if i == tr.row {
			cursorAt = len(lines)
		}
		mark := st.on(st.text, cur).Render("  ")
		if i == tr.row {
			mark = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		at := strconv.Itoa(l.From)
		if l.To > l.From {
			at += "-" + strconv.Itoa(l.To)
		}
		left := mark + st.on(st.text, cur).Render(fit(at, 10, "")) + st.on(st.accent, cur).Render(fit(locWhat(l), 26, g.ellipsis)) +
			st.on(st.muted, cur).Render(" "+oneLine(strings.TrimSpace(l.Text)))
		lines = append(lines, " "+m.row(left, "", iw-2, cur))
	}
	return keepInView(lines, cursorAt, ih)
}

// linksTab draws the Links tab: the requirements the rule satisfies.
func (m *Model) linksTab(e ruleEntry, iw, ih int) []string {
	st, g := m.st, m.g
	if e.kind != rkRule {
		var out []string
		for _, l := range wrap(g.text("Only object rules (R-nnn) link requirements; "+objRef(e.c, e.o)+" itself links them in Domain (L on [2] Objects)."), iw-2) {
			out = append(out, " "+st.muted.Render(l))
		}
		return out
	}
	r := e.rule
	lines := []string{" " + st.muted.Render(g.text("Requirements "+r.ID+" satisfies "+g.dot+" L links one "+g.dot+" d unlinks"))}
	if len(r.Requirements) == 0 {
		return append(lines, " "+st.muted.Render("None yet: L links one."))
	}
	focused := m.rw.focus == focusMain
	cursorAt := 0
	for i, id := range r.Requirements {
		cur := focused && i == m.rw.linkRow
		if i == m.rw.linkRow {
			cursorAt = len(lines)
		}
		mark := st.on(st.text, cur).Render("  ")
		if i == m.rw.linkRow {
			mark = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		title, status := st.on(st.er, cur).Render(g.errG+" no such requirement"), ""
		for _, q := range m.snap.doc.Requirements {
			if q.ID == id {
				title, status = st.on(st.text, cur).Render(oneLine(deref(q.Title))), deref(q.Status)
			}
		}
		left := mark + st.on(st.bold, cur).Render(fit(oneLine(id), 9, "")) + title
		lines = append(lines, " "+m.row(left, st.on(st.muted, cur).Render(status+" "), iw-2, cur))
	}
	return keepInView(lines, cursorAt, ih)
}

// rulesHints are Rules' footer keys.
func (m *Model) rulesHints() [][2]string {
	rw := &m.rw
	var back [][2]string
	if m.backWS >= 0 && rw.focus != focusMain {
		back = [][2]string{{"esc", "back to " + workspaceNames[m.backWS]}}
	}
	if rw.focus == focusMain {
		switch rw.tab {
		case rtTests:
			h := [][2]string{{"n", "add case"}, {"e", "edit case"}, {"d", "remove case"}, {"t", "run"}, {"S", "scaffold"}}
			if sc := m.scaffoldShown(); sc != nil && sc.out != nil {
				h = append(h, [2]string{"a", "accept"})
			}
			return append(h, [2]string{"[ ]", "tabs"}, [2]string{"esc", "back"})
		case rtOutput:
			return [][2]string{{"j/k", "select"}, {"enter", "open in Generate"}, {"[ ]", "tabs"}, {"esc", "back"}}
		case rtLinks:
			return [][2]string{{"L", "link req"}, {"d", "unlink"}, {"j/k", "select"}, {"[ ]", "tabs"}, {"esc", "back"}}
		}
		return [][2]string{{"e", "edit"}, {"t", "test"}, {"S", "scaffold"}, {"o", "in Domain"}, {"[ ]", "tabs"}, {"esc", "back"}}
	}
	var h [][2]string
	switch rw.focus {
	case rProblems:
		h = [][2]string{{"enter", "go to rule"}, {".", "quick fix"}, {"T", "run all tests"}}
	case rSets:
		h = [][2]string{{"n", "new rule"}, {"T", "run all tests"}, {"enter", "open"}}
	default:
		h = [][2]string{{"n", "new rule"}, {"e", "edit"}, {"t", "test"}, {"T", "all tests"}, {"S", "scaffold"}, {"d", "delete"}, {"o", "in Domain"}, {"enter", "open"}}
	}
	return append(append(back, h...), [2]string{"[ ]", "tabs"}, [2]string{"y", "copy ref"}, [2]string{":", "palette"})
}

// rulesHelp is the help overlay's Rules section.
func (m *Model) rulesHelp() []string {
	st, g := m.st, m.g
	rows := [][2]string{
		{"1-3", "Rule sets, Rules, Problems; enter, l or tab the main pane, [ ] its tabs"},
		{"glyph", g.native + " native: the schemas enforce it  " + g.extension + " extension: only x- aware tools  " + g.docs + " docs: your code must"},
		{"n", "new rule: its object, a CEL expression (checked as you type), message, severity"},
		{"e", "edit the rule (or a guard: the shared guard editor); field constraints: o, in Domain"},
		{"t / T", "run this rule's test cases / every rule's (each case's result, its CEL error)"},
		{"S", "scaffold a valid and an invalid sample from the object's types; a adds them"},
		{"Tests tab", "n adds a case, e edits it, d removes it"},
		{"Links tab", "L links a requirement the rule satisfies, d unlinks"},
		{"Output tab", "where the rule lands in each generated file; enter opens it in Generate"},
		{"enter / .", "on [3], go to the problem's rule / apply its quick fix"},
		{"o", "open the rule, field or transition in Domain (esc comes back)"},
		{"d", "delete the rule and its cases, after a confirm"},
	}
	out := []string{" " + st.bold.Render("Rules") + st.muted.Render("  (g r, or o on a rule in Domain's Rules tab)")}
	for _, r := range rows {
		out = append(out, "   "+st.key.Render(fit(r[0], 11, ""))+st.text.Render(g.text(r[1])))
	}
	return append(out, "")
}
