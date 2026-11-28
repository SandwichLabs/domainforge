//go:build !js

package tui

// The Flows workspace's Swimlane tab: a flow's instances, steps, failures and interruptions, with their locks and targets.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// swimlane draws a flow: its declared instances (name, aggregate, start
// state) above the steps, the steps (actor | command | aggregate or
// instance | event | policy, the failures indented under their step,
// broken references marked ✖ in their cell), then its interruptions
// below them. Instances and interruptions are read-only here (the CLI
// edits them: flow instance, flow interruption).
func (m *Model) swimlane(f flowEntry, iw, ih int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	ln := lane{m: m, f: f, iw: iw, cw: laneWidths(f, iw), run: m.flowRunShown(f)}
	head := pad(4)
	if ln.run != nil {
		head += pad(2) // the run column
	}
	for i, c := range []string{"Actor", "Command", "Aggregate", "Event"} {
		head += fit(c, ln.cw[i], "")
	}
	var lines []string
	cursorAt := 0
	for i, r := range m.stepRows() {
		cur := fw.focus == focusMain && i == fw.stepCur.row
		if i == fw.stepCur.row {
			cursorAt = len(lines)
		}
		mk := st.on(st.text, cur).Render("  ")
		if i == fw.stepCur.row {
			mk = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		switch {
		case r.step == nil:
			lines = append(lines, " "+m.row(mk+st.on(st.muted, cur).Render(" + add a step (n)"), "", iw-2, cur))
		case r.fail >= 0:
			lines = append(lines, ln.failure(mk, r.step, r.fail, cur))
		default:
			lines = append(lines, ln.step(mk, r.step, cur))
		}
	}
	// The run's lines (its end, the instances' states) come off the top;
	// the steps keep at least three rows (or all of them); the instances
	// and interruptions share what is left, each cut with a "+N more" row.
	runL := m.runLines(f, iw)
	if len(runL) > max(ih-6, 0) {
		runL = runL[:max(ih-6, 0)]
	}
	avail := max(ih-3-len(runL), 2)
	extra := max(avail-min(len(lines), 3), 0)
	nIns, nInt := 0, len(f.f.Interruptions)
	if len(f.f.Instances) > 0 {
		nIns = len(f.f.Instances) + 1 // and the heading
	}
	if nIns+nInt > extra {
		nInt = min(nInt, extra/2)
		nIns = extra - nInt
		if nIns < 2 { // a heading alone says nothing
			nIns, nInt = 0, min(len(f.f.Interruptions), extra)
		}
	}
	ins := ln.instances(f, nIns)
	ints := ln.interruptions(f, nInt)
	var out []string
	out = append(out, ins...)
	out = append(out, " "+st.muted.Render(fitStyled(head+"Policy", iw-2, g.ellipsis)))
	// The steps scroll to keep the cursor in view and are cut at their
	// budget, so the interruptions below them stay on screen.
	stepH := max(avail-len(ins)-len(ints), 2)
	lines = keepInView(lines, cursorAt, stepH)
	if len(ints) > 0 && len(lines) > stepH {
		lines = lines[:stepH]
	}
	out = append(out, lines...)
	out = append(out, ints...)
	hint := "enter shows the steps: n adds one, e edits, F adds a failure, d deletes " + g.dot + " x runs the flow, p its payloads"
	if fw.focus == focusMain {
		hint = "n add step " + g.dot + " e edit " + g.dot + " F add failure " + g.dot + " r rename " + g.dot + " d delete " + g.dot + " x run " + g.dot + " p payloads " + g.dot + " y copy"
	}
	return append(append(append(out, ""), runL...), " "+st.muted.Render(fitStyled(g.text(hint), iw-2, g.ellipsis)))
}

// capRows keeps at most n of rows, the last of them saying how many more
// there are; nothing when n < 1.
func (ln lane) capRows(rows []string, n int) []string {
	if n < 1 {
		return nil
	}
	if len(rows) <= n {
		return rows
	}
	more := len(rows) - n + 1
	return append(rows[:n-1:n-1], "   "+ln.m.st.muted.Render(fitStyled("+"+strconv.Itoa(more)+" more", ln.iw-4, ln.m.g.ellipsis)))
}

// instances are the flow's declared instances, one row each: name,
// aggregate, the state it starts in, shared and its with: values, marked
// by validate's problems on their field (instances/<i>/aggregate,
// instances/<i>/start, instances/<i>/with[/<field>]); at most n rows, the
// first a heading.
func (ln lane) instances(f flowEntry, n int) []string {
	st, g := ln.m.st, ln.m.g
	if len(f.f.Instances) == 0 || n < 2 {
		return nil
	}
	rows := []string{" " + st.muted.Render(fitStyled("Instances", ln.iw-2, g.ellipsis))}
	var body []string
	for i, in := range f.f.Instances {
		at := "instances/" + strconv.Itoa(i)
		agg, asty := ln.marked(oneLine(in.Aggregate), st.accent, ln.refMark(nil, at+"/aggregate"))
		if in.Aggregate == "" {
			agg = g.dash
		}
		start, ssty := "initial", st.muted
		if in.Start != "" {
			start, ssty = ln.marked(oneLine(in.Start), st.text, ln.refMark(nil, at+"/start"))
		}
		text := st.accent.Render(g.instance+" ") + st.bold.Render(oneLine(in.Name)) + st.muted.Render(": ") + asty.Render(agg) +
			st.muted.Render(" (starts ") + ssty.Render(start) + st.muted.Render(")")
		if in.Shared {
			// One aggregate every run drives (the tla target's runs).
			text += st.muted.Render("  ") + st.accent.Render("shared")
		}
		if len(in.With) > 0 {
			text += st.muted.Render("  with ") + ln.withPairs(in.With, at+"/with", ln.iw-4-width(text))
		}
		body = append(body, "   "+fitStyled(text, ln.iw-4, g.ellipsis))
	}
	return append(rows, ln.capRows(body, n-1)...)
}

// withPairs is an instance's with: values (read-only: the CLI edits them,
// flow instance edit --with) as field=value pairs, each value compact
// JSON as payloads are written (null as such) and cut to maxWithValue
// cells. A pair is marked by validate's problems on its field
// (at/<field>), and the marked pairs come first, then the others, each
// group by field, so a row cut at the pane's edge keeps the marks; a
// problem on the whole (at: too large) marks the list. Pairs stop once
// they pass room cells, so a large map is never drawn whole each frame.
func (ln lane) withPairs(with map[string]any, at string, room int) string {
	st, g := ln.m.st, ln.m.g
	keys := withKeys(with)
	sevs := make(map[string]contract.Severity, len(keys))
	for _, k := range keys {
		sevs[k] = ln.refMark(nil, at+"/"+k)
	}
	slices.SortStableFunc(keys, func(a, b string) int {
		ma, mb := sevs[a] != "", sevs[b] != ""
		switch {
		case ma == mb:
			return 0
		case ma:
			return -1
		}
		return 1
	})
	var parts []string
	lead, used := "", 0
	if mark, sty := ln.marked("", st.text, ln.refMark(nil, at)); mark != "" {
		lead, used = sty.Render(mark), width(mark)
	}
	for _, k := range keys {
		if used > room {
			break
		}
		pair, sty := ln.marked(withPair(k, with[k], g.ellipsis), st.text, sevs[k])
		parts = append(parts, sty.Render(pair))
		used += width(pair) + 2
	}
	return lead + strings.Join(parts, st.muted.Render(", "))
}

// withKeys are an instance's with: fields, sorted (as core lists them).
func withKeys(with map[string]any) []string {
	keys := make([]string, 0, len(with))
	for k := range with {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// withPair is one with: value as field=value: the value compact JSON
// (null as such), cut to maxWithValue cells; both on one line.
func withPair(k string, v any, ell string) string {
	var b strings.Builder
	const budget = 4 * maxWithValue
	cutJSON(&b, v, budget)
	val := truncRight(oneLine(b.String()), maxWithValue, ell)
	if b.Len() > budget && !strings.HasSuffix(val, ell) {
		val += ell // stopped early, though what it wrote fits
	}
	return truncRight(oneLine(k), maxWithValue, ell) + "=" + val
}

// cutJSON writes v as compact JSON (map keys sorted) to b, stopping once
// b holds more than budget bytes: a hand-written with: of a megabyte is
// never encoded whole to draw its first cells. The caller cuts the text.
func cutJSON(b *strings.Builder, v any, budget int) {
	if b.Len() > budget {
		return
	}
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case string:
		if len(x) > budget {
			x = x[:budget+1] // cut further by the caller; a split rune is replaced
		}
		writeJSON(b, x)
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if b.Len() > budget {
				return
			}
			if i > 0 {
				b.WriteByte(',')
			}
			cutJSON(b, e, budget)
		}
		if b.Len() <= budget {
			b.WriteByte(']')
		}
	case map[string]any:
		b.WriteByte('{')
		for i, k := range withKeys(x) {
			if b.Len() > budget {
				return
			}
			if i > 0 {
				b.WriteByte(',')
			}
			cutJSON(b, k, budget)
			b.WriteByte(':')
			cutJSON(b, x[k], budget)
		}
		if b.Len() <= budget {
			b.WriteByte('}')
		}
	default:
		writeJSON(b, x)
	}
}

// writeJSON writes one value as compact JSON, as payloads are written
// (no HTML escaping), or as Go prints it when it has no JSON form.
func writeJSON(b *strings.Builder, v any) {
	var e bytes.Buffer
	enc := json.NewEncoder(&e)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		b.WriteString(fmt.Sprint(v))
		return
	}
	b.Write(bytes.TrimSuffix(e.Bytes(), []byte("\n")))
}

// withText is an instance's with: values as plain pairs, stopping once
// they pass room cells (the line is cut where it is drawn).
func withText(with map[string]any, ell string, room int) string {
	var parts []string
	used := 0
	for _, k := range withKeys(with) {
		if used > room {
			break
		}
		p := withPair(k, with[k], ell)
		parts = append(parts, p)
		used += width(p) + 2
	}
	return strings.Join(parts, ", ")
}

// maxWithValue is how many cells of one with: value is drawn.
const maxWithValue = 32

// interruptions are what may cut the flow short at any step, one row
// each: when, the event delivered as compensation, the compensation;
// marked by their field (interruptions/<i>/when, interruptions/<i>/event);
// at most n rows.
func (ln lane) interruptions(f flowEntry, n int) []string {
	st, g := ln.m.st, ln.m.g
	if len(f.f.Interruptions) == 0 || n < 1 {
		return nil
	}
	var body []string
	for i, it := range f.f.Interruptions {
		at := "interruptions/" + strconv.Itoa(i)
		when, wsty := ln.marked(oneLine(it.When), st.text, ln.refMark(nil, at+"/when"))
		text := st.er.Render(g.interrupt+" ") + st.muted.Render("interruption: ") + wsty.Render(when)
		if it.Event != "" {
			ev, sty := ln.marked(g.event+" "+oneLine(it.Event), st.warning, ln.refMark(nil, at+"/event"))
			text += st.muted.Render("  raises ") + sty.Render(ev)
		}
		if t, sty, ok := ln.targetList(nil, at+"/", it.Instance, it.Instances); ok {
			text += st.muted.Render(" to ") + sty.Render(t)
		}
		if it.Compensation != "" {
			text += st.muted.Render("  "+g.arrow+" ") + st.text.Render(oneLine(it.Compensation))
		}
		body = append(body, "   "+fitStyled(text, ln.iw-4, g.ellipsis))
	}
	return ln.capRows(body, n)
}

// laneWidths are the swimlane's column widths (actor, command, aggregate
// or instance, event), from the steps, capped for the pane.
func laneWidths(f flowEntry, iw int) []int {
	cw := []int{5, 7, 9, 5}
	for _, s := range f.f.Steps {
		cw[0] = max(cw[0], width(oneLine(deref(s.Actor))))
		cw[1] = max(cw[1], width(oneLine(s.Command)))
		cw[2] = max(cw[2], width(oneLine(stepTarget(s)))+2)
		cw[3] = max(cw[3], width(oneLine(deref(s.Event)))+2)
	}
	limits := []int{14, 20, 20, 20}
	if iw < 90 {
		limits = []int{10, 14, 14, 14}
	}
	for i := range cw {
		cw[i] = min(cw[i], limits[i]) + 2
	}
	return cw
}

// stepTarget is what the aggregate column shows: the instance a step
// names (with its glyph's room), else its aggregate.
func stepTarget(s *model.DocStep) string {
	if len(s.Instances) > 0 {
		names := s.Instances
		if i := deref(s.Instance); i != "" {
			names = append([]string{i}, names...)
		}
		return "  " + strings.Join(names, ", ")
	}
	if i := deref(s.Instance); i != "" {
		return "  " + i
	}
	return deref(s.Aggregate)
}

// lockText is what a step's locks say before its policy (read-only
// here: flow step edit --holds and --releases change them): "holds old;
// releases old  ", or "".
func lockText(s *model.DocStep) string {
	var parts []string
	if len(s.Holds) > 0 {
		parts = append(parts, "holds "+strings.Join(s.Holds, ", "))
	}
	if len(s.Releases) > 0 {
		parts = append(parts, "releases "+strings.Join(s.Releases, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + "  "
}

// lane draws the swimlane's rows.
type lane struct {
	m   *Model
	f   flowEntry
	iw  int
	cw  []int
	run *flowRun // the run whose marks it draws; nil for none
}

// laneFields are the problem fields a step's row draws in a cell (the
// others mark the row's lead).
func laneField(field string) bool {
	switch field {
	case "aggregate", "event", "instance", "instances":
		return true
	}
	if strings.HasPrefix(field, "instances/") {
		return true
	}
	if !strings.HasPrefix(field, "failures/") {
		return false
	}
	return strings.HasSuffix(field, "/event") || strings.HasSuffix(field, "/instance") ||
		strings.HasSuffix(field, "/instances") || strings.Contains(field, "/instances/")
}

// targetList is the instances a step, failure path or interruption
// names (one, then several), each marked by validate's problems on its
// own field (at+"instance", at+"instances/<j>"), the whole list by
// at+"instances" (both named, or a step that also names an aggregate);
// styled by the worst of them. ok is false when it names none.
func (ln lane) targetList(step *model.DocStep, at, one string, several []string) (string, lipgloss.Style, bool) {
	st, g := ln.m.st, ln.m.g
	if one == "" && len(several) == 0 {
		return "", st.accent, false
	}
	var worst contract.Severity
	note := func(sev contract.Severity) {
		if sev == contract.SeverityError || (sev == contract.SeverityWarning && worst == "") {
			worst = sev
		}
	}
	var names []string
	name := func(n string, sev contract.Severity) {
		note(sev)
		t, _ := ln.marked(oneLine(n), st.accent, sev)
		names = append(names, t)
	}
	if one != "" {
		name(one, ln.refMark(step, at+"instance"))
	}
	for j, n := range several {
		name(n, ln.refMark(step, at+"instances/"+strconv.Itoa(j)))
	}
	text := g.instance + " " + strings.Join(names, ", ")
	whole := ln.refMark(step, at+"instances")
	note(whole)
	text, _ = ln.marked(text, st.accent, whole)
	switch worst {
	case contract.SeverityError:
		return text, st.er, true
	case contract.SeverityWarning:
		return text, st.warning, true
	}
	return text, st.accent, true
}

// refMark is validate's verdict on one reference drawn in a cell, by the
// problem's field (aggregate, instance, event, failures/<i>/event, a
// flow's instances/<i>/aggregate|start, interruptions/<i>/event|when),
// never its message: the worst severity of the element's problems on that
// field (flow.unknown_object, flow.unknown_instance and flow.unknown_state
// are errors, flow.wrong_kind a warning, flow.bad_step either), "" when
// it is fine.
func (ln lane) refMark(step *model.DocStep, field string) contract.Severity {
	var sev contract.Severity
	for _, p := range ln.m.flowElemProblems(ln.f, step) {
		if p.Field != field {
			continue
		}
		switch p.Severity {
		case contract.SeverityError:
			return contract.SeverityError
		case contract.SeverityWarning:
			sev = contract.SeverityWarning
		}
	}
	return sev
}

// marked is a reference's text with its mark: ✖ (red) when it names no
// object, ⚠ when it names one of the wrong kind.
func (ln lane) marked(text string, sty lipgloss.Style, sev contract.Severity) (string, lipgloss.Style) {
	st, g := ln.m.st, ln.m.g
	switch sev {
	case contract.SeverityError:
		return g.errG + " " + text, st.er
	case contract.SeverityWarning:
		return g.warn + " " + text, st.warning
	}
	return text, sty
}

// cell is one column's cell: the value (or a dash), marked when validate
// says the reference is broken.
func (ln lane) cell(i int, text string, sty lipgloss.Style, sev contract.Severity, cur bool) string {
	st, g := ln.m.st, ln.m.g
	v := oneLine(text)
	switch {
	case v == "" && sev == "":
		v, sty = g.dash, st.muted
	case v == "":
		v, sty = ln.marked(g.dash, sty, sev)
	default:
		v, sty = ln.marked(v, sty, sev)
	}
	return st.on(sty, cur).Render(fit(v, ln.cw[i]-1, g.ellipsis)) + st.on(st.text, cur).Render(" ")
}

func (ln lane) step(mk string, s *model.DocStep, cur bool) string {
	m, st, g := ln.m, ln.m.st, ln.m.g
	ev := deref(s.Event)
	evSev := ln.refMark(s, "event")
	// The target column: the instance the step names (◇ old), else its
	// aggregate; a step that names both (flow.bad_step) shows the instance
	// with the mark.
	target, tSev := deref(s.Aggregate), ln.refMark(s, "aggregate")
	tSty := st.accent
	if in := deref(s.Instance); in != "" {
		target = g.instance + " " + oneLine(in)
		if sv := ln.refMark(s, "instance"); sv != "" {
			tSev = sv
		}
	}
	if len(s.Instances) > 0 {
		// Several instances take its one event: each name marked on its
		// own (instances/<j>), the list by instances.
		target, tSty, _ = ln.targetList(s, "", deref(s.Instance), s.Instances)
		tSev = ""
	}
	lead := st.on(st.text, cur).Render("  ")
	// The lead marks the step's problems that no cell of this row shows
	// (a failure's event is marked on its own row).
	var others []contract.Problem
	for _, p := range m.flowElemProblems(ln.f, s) {
		if !laneField(p.Field) {
			others = append(others, p)
		}
	}
	if len(others) > 0 {
		lead = m.probMark(others, cur) + st.on(st.text, cur).Render(" ")
	}
	evText := ev
	if ev != "" {
		evText = g.event + " " + ev
	}
	line := mk + lead + ln.runMark(ln.run, s, cur) + ln.cell(0, deref(s.Actor), st.text, "", cur) + ln.cell(1, s.Command, st.bold, "", cur) +
		ln.cell(2, target, tSty, tSev, cur) + ln.cell(3, evText, st.warning, evSev, cur) + st.on(st.muted, cur).Render(oneLine(lockText(s)+deref(s.Policy)))
	return " " + m.row(line, "", ln.iw-2, cur)
}

func (ln lane) failure(mk string, s *model.DocStep, i int, cur bool) string {
	m, st, g := ln.m, ln.m.st, ln.m.g
	fl := s.Failures[i]
	on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
	text := on(st.er).Render(g.branch) + on(st.text).Render(oneLine(fl.When))
	if fl.Event != "" {
		ev, sty := ln.marked(g.event+" "+oneLine(fl.Event), st.warning, ln.refMark(s, "failures/"+strconv.Itoa(i)+"/event"))
		text += on(st.muted).Render("  raises ") + on(sty).Render(ev)
	}
	if t, sty, ok := ln.targetList(s, "failures/"+strconv.Itoa(i)+"/", fl.Instance, fl.Instances); ok {
		// Where its event goes, when it names targets (else the step's).
		text += on(st.muted).Render(" to ") + on(sty).Render(t)
	}
	if fl.Compensation != "" {
		text += on(st.muted).Render("  "+g.arrow+" ") + on(st.text).Render(oneLine(fl.Compensation))
	}
	return " " + m.row(mk+ln.runFailureMark(ln.run, s, i, cur)+on(st.text).Render(pad(ln.cw[0]+2))+text, "", ln.iw-2, cur)
}
