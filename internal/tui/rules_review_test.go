//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// numberNamedCase makes R-002's first case a hand-written number name
// ('3') and adds an unnamed third case, whose number is that name.
func numberNamedCase(h *harness) {
	h.t.Helper()
	y := strings.Replace(h.read(orderFile), "      - name: one currency", "      - name: '3'", 1)
	y = strings.Replace(y, "      - name: mixed currencies\n        expect: fail", "      - expect: pass\n        payload: {lines: []}\n      - name: mixed currencies\n        expect: fail", 1)
	h.write(orderFile, y)
	h.press("R")
}

// e and d on an unnamed case whose number is a sibling's name would hit
// that sibling (names are matched first): both refuse, naming the case to
// rename, and the palette leaves them out. The named one is still edited.
func TestRules_UnnamedCaseNumberCollision(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	numberNamedCase(h)
	toRules(h, "R-002")
	h.press("enter", "]")
	r := h.m.rwRule()
	require.Len(t, r.rule.Tests, 3)
	require.Equal(t, "", r.rule.Tests[1].Name)
	// The unnamed case is the second: its number is 2, no collision. Move
	// it to be the third by hand order: the file lists '3', unnamed, mixed.
	h.press("j")
	require.Equal(t, 1, h.m.rw.caseRow)
	h.press("e")
	require.NotNil(t, h.m.form, "case 2 is free to name by its number")
	h.press("esc")

	// Swap: the unnamed case third, so its number 3 is case 1's name.
	y := h.read(orderFile)
	y = strings.Replace(y, "      - expect: pass\n        payload: {lines: []}\n", "", 1)
	y = strings.Replace(y, "            - price: {amount: 10, currency: USD}\n              quantity: 1\n          total: {amount: 10, currency: EUR}\n",
		"            - price: {amount: 10, currency: USD}\n              quantity: 1\n          total: {amount: 10, currency: EUR}\n      - expect: pass\n        payload: {lines: []}\n", 1)
	h.write(orderFile, y)
	h.press("R")
	r = h.m.rwRule()
	require.Equal(t, "", r.rule.Tests[2].Name)
	h.press("j") // from case 2, where the cursor stayed
	require.Equal(t, 2, h.m.rw.caseRow)
	before := len(h.m.log)
	for _, k := range []string{"e", "d"} {
		h.press(k)
		assert.Nil(t, h.m.form, k)
		assert.Nil(t, h.m.confirm, k)
		assert.Contains(t, h.m.toast, `case 3 has no name, and case 1 is named "3"`, k)
		assert.Contains(t, h.m.toast, "give case 1 a name first", k)
	}
	assert.Len(t, h.m.log, before, "nothing ran")
	for _, it := range h.m.paletteCommands() {
		assert.NotContains(t, it.label, "case 3 of", "the palette leaves the colliding verbs out")
	}

	// Validate warns of the name; e on case 1 renames it, and then the
	// unnamed case can be removed.
	assert.True(t, hasCode(h.m.snap.problems, model.CodeInvalidName))
	h.press("k", "k", "e", "tab", "tab", "ctrl+u")
	h.typ("first")
	h.press("enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge rule case edit R-002 3 --name first", h.lastLog())
	h.press("j", "j", "d")
	require.NotNil(t, h.m.confirm, "no collision now")
	assert.Contains(t, h.m.confirm.title, "case 3 of R-002")
}

// A write made from [3] (fixing the rule its problem is about) leaves [2]
// on that rule after the reload, even though [3]'s cursor slides to
// another rule's problem; moving [3]'s cursor follows again.
func TestRules_FixFromProblemsKeepsTheRule(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	h.press("3", "<")
	require.Equal(t, "R-003", h.m.rwRule().ref())
	h.press("e", "ctrl+u")
	h.typ("amount >= 0.0")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge rule edit R-003 --expression 'amount >= 0.0'", h.lastLog())
	require.Len(t, h.m.rwProblems(), 1, "the type error is gone; R-002's failing case is left")
	assert.Equal(t, rProblems, h.m.rw.focus)
	assert.Equal(t, "R-003", h.m.rwRule().ref(), "[2] stays on the rule the write fixed")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete rule R-003?", h.m.confirm.title, "the verbs act on what [2] shows")
	h.press("esc", "j", "k")
	assert.Equal(t, "R-002", h.m.rwRule().ref(), "a cursor move follows [3] again")
}

// Completion knows a closed string from an open one by the lexer: a
// string holding the other quote, or an escaped quote, is closed.
func TestExprScope_CompleteAfterStrings(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	c, o := h.m.objectNamed("Ordering.Order")
	sc := h.m.ruleScope(c, o)
	for _, text := range []string{
		`status == "it's" && tot`,
		`status == 'say "hi"' && tot`,
		`status == 'a\'b' && tot`,
		`status == "a\"b" && tot`,
	} {
		assert.Equal(t, []string{"total"}, sc.complete(text), text)
	}
	for _, text := range []string{`status == "tot`, `status == 'it\'s tot`, `"a" + "tot`} {
		assert.Empty(t, sc.complete(text), "inside a string: %s", text)
	}
}

// In an expression field up and down pick completions and never leave
// the field; with none they do nothing. tab and enter move on.
func TestRules_UpDownStayInTheExpression(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("e", "ctrl+u")
	f := h.m.form
	require.NotNil(t, f)
	h.typ("total == x")
	require.Empty(t, f.field().sugg)
	h.press("down", "down", "up")
	assert.Equal(t, 0, f.cur, "still the expression")
	assert.Equal(t, "total == x", f.field().in.String())
	h.press("backspace")
	h.typ("tot")
	h.press("down")
	assert.Equal(t, 0, f.cur)
	assert.Equal(t, "total == total", f.field().in.String())
	h.press("tab")
	assert.Equal(t, 1, f.cur, "tab moves on")
	h.press("shift+tab", "enter")
	assert.Equal(t, 1, f.cur, "enter moves on")
	assert.Contains(t, h.frame(), "picks a completion")
}

// Domain's t: the toast names no tab Domain lacks, and a failing case
// reaches the problem strip there; ✓ only when every case ran and passed.
func TestRules_DomainTestToastAndFailures(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write(orderFile, strings.Replace(h.read(orderFile), "      - name: mixed currencies\n        expect: fail", "      - name: mixed currencies\n        expect: pass", 1))
	h.press("R")
	h.selectObject("Ordering", "Order")
	h.press("enter")
	for range len(tabsFor[kindObject]) {
		if h.m.curTabName() == "Rules" {
			break
		}
		h.press("]")
	}
	require.True(t, h.m.inTab("Rules"))
	h.press("<", "j")
	require.Equal(t, "r:R-002", h.m.ruleSel)
	h.press("t")
	assert.Equal(t, "domainforge rule report --rule R-002", h.lastLog())
	assert.Contains(t, h.m.toast, "Ran R-002: 1 passed, 1 failed (o opens it in Rules)")
	assert.NotContains(t, h.m.toast, "Tests tab")
	require.True(t, h.m.opFailed, "the failure reaches the problem strip")
	require.NotEmpty(t, h.m.opProbs)
	assert.Equal(t, model.CodeRuleTestFailed, h.m.opProbs[0].Code)

	// In Rules the same run marks the Tests tab instead.
	h.m.opProbs, h.m.opFailed = nil, false
	toRules(h, "R-002")
	h.press("t")
	assert.Contains(t, h.m.toast, "(its Tests tab shows which)")
	assert.False(t, h.m.opFailed)
}

// A run whose budget ran out says how many cases did not run, without ✓.
func TestRules_UncheckedRunHasNoCheck(t *testing.T) {
	m := newHarness(t, "", 80, 24).m
	got := m.runSummary("R-001", ruleRun{passed: 3, unchecked: 2}, true)
	assert.Equal(t, "Ran R-001: 3 passed, 0 failed, 2 not run (time ran out)", got)
	assert.NotContains(t, got, "✓")
	assert.Equal(t, "✓ R-001: 3 passed, 0 failed", m.runSummary("R-001", ruleRun{passed: 3}, true))
}

// T runs every rule's cases and stores each rule's result for the
// snapshot it ran on.
func TestRules_TestAllStoresEachRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	h.press("T")
	assert.Equal(t, "domainforge rule report", h.lastLog())
	run, ok := h.m.runShown("R-002")
	require.True(t, ok)
	assert.Equal(t, 1, run.failed)
	_, ok = h.m.runShown("R-003")
	assert.False(t, ok, "R-003 has no cases")
	assert.Contains(t, h.m.toast, "Ran 2 rules: 3 cases passed, 1 failed")
}

// The Output tab locates the rule in the generated files (gen locate),
// once per rule and snapshot; enter opens the line in Generate.
func TestRules_OutputLocates(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.press("enter", "]", "]")
	require.Equal(t, rtOutput, h.m.rw.tab)
	out := h.m.rwOutput()
	require.NotNil(t, out)
	require.NotEmpty(t, out.Locations)
	reads := h.m.reading
	h.press("j", "k")
	assert.Equal(t, reads, h.m.reading, "not located again")
	assert.Contains(t, h.frame(), "x-domainforge-rules entry")
	h.press("enter")
	assert.Equal(t, wsGenerate, h.m.ws)
}

// A case edit by the Tests tab's e changes only what changed.
func TestRules_CaseEditOnlyWhatChanged(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.press("enter", "]", "j", "e", "tab", "right", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge rule case edit R-001 'total too low' --expect pass", h.lastLog())
}

// A pattern holding ", " stays one constraint in the Editor.
func TestRules_ConstraintPartsKeepPatterns(t *testing.T) {
	p, mn := `^a, b$`, 1.0
	f := &model.DocField{Name: "x", Min: &mn, Pattern: &p}
	assert.Equal(t, []string{"min 1", `pattern "^a, b$"`}, constraintParts(f))
	assert.Equal(t, `x: min 1, pattern "^a, b$"`, constraintWords(f))
}

// An expression of wide runes is windowed by display width: the cursor
// cell is always drawn, within w cells.
func TestViewExpr_WideRunes(t *testing.T) {
	h := newHarness(t, "", 80, 24)
	in := newInput(`name == "` + strings.Repeat("漢", 30) + `"`)
	for _, w := range []int{5, 10, 17} {
		got := in.viewExpr(h.m.st, true, w)
		assert.Equal(t, w, width(got), "w=%d", w)
		in.pos = 3
		got = in.viewExpr(h.m.st, true, w)
		assert.Equal(t, w, width(got), "w=%d, cursor early", w)
		in.pos = len(in.val)
	}
	for _, l := range h.m.st.highlightLines(strings.Repeat("漢", 21), 10) {
		assert.LessOrEqual(t, width(l), 10)
	}
}

// At 40 columns [2] keeps each row's severity, cutting the summary and,
// for a long guard, the ID.
func TestRules_NarrowRowsKeepSeverity(t *testing.T) {
	h := newHarness(t, "checkout", 40, 20)
	toRules(h, "R-001")
	h.press("2")
	frame := h.frame()
	for _, want := range []string{"R-001", "R-002", "warning", "Placed:"} {
		assert.Contains(t, frame, want)
	}
	for _, l := range strings.Split(frame, "\n") {
		if strings.Contains(l, "Placed:") {
			assert.Contains(t, l, "error", "the guard's severity stays")
		}
	}
}

// / filters [1] and [2]: typing narrows, esc clears.
func TestRules_Filter(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r", "2", "/")
	require.True(t, h.m.filtering)
	h.typ("R-002")
	assert.Len(t, h.m.rwRules(), 1)
	assert.Equal(t, "R-002", h.m.rwRule().ref())
	assert.Contains(t, h.frame(), "/R-002_")
	h.press("enter")
	assert.False(t, h.m.filtering)
	assert.Equal(t, "R-002", h.m.rwRule().ref(), "the filter is kept")
	h.press("/", "esc")
	assert.Len(t, h.m.rwRules(), 4)
	h.press("1", "/")
	h.typ("pay")
	require.Len(t, h.m.rwSets(), 1)
	assert.Equal(t, "Payments", h.m.rwSet().ref())
	h.press("esc", "3", "/")
	assert.False(t, h.m.filtering, "[3] has no filter")
}

// The footer dims the keys that do nothing on a field constraint; the
// Links tab says how d unlinks from where the focus is; the new-rule form
// is drawn alone; the palette offers a wherever a works.
func TestRules_SmallThings(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "Ordering.OrderLine.quantity")
	var dimmed []string
	for _, k := range h.m.hints() {
		if strings.HasPrefix(k[0], dimKey) {
			dimmed = append(dimmed, k[1])
		}
	}
	assert.Equal(t, []string{"edit", "test", "scaffold", "delete"}, dimmed)

	toRules(h, "R-002")
	h.press("]", "]", "]")
	require.Equal(t, rtLinks, h.m.rw.tab)
	assert.Contains(t, h.frame(), "enter, then d unlinks")
	h.press("enter")
	assert.Contains(t, h.frame(), "L links one · d unlinks")

	h.press("esc", "n")
	require.NotNil(t, h.m.form)
	assert.NotContains(t, h.frame(), "~ R-002  rule of", "no other rule's header above the new rule")
	h.press("esc")

	h.press("S", "1")
	found := false
	for _, it := range h.m.paletteCommands() {
		found = found || (it.key == "a" && strings.HasPrefix(it.label, "Add the scaffolded cases"))
	}
	assert.True(t, found, "a works from [1]; the palette offers it there")
}

// Keys held behind a write are verbs only where they land: g d is a jump
// (then 2 d acts in Domain), / starts a filter whose text is kept, and a
// d aimed at a row the write removed is still dropped after a k.
func TestRules_HeldKeysAreVerbsOnlyWhereTheyLand(t *testing.T) {
	linked := func(h *harness) {
		h.write(orderFile, strings.Replace(h.read(orderFile), "    requirements: [REQ-001]", "    requirements: [REQ-001, REQ-002]", 1))
		h.press("R")
		toRules(h, "R-001")
		h.press("enter", "]", "]", "]")
		require.Equal(t, "REQ-001", h.m.rw.linkSel)
		h.press("d", "tab")
		h.hold()
		h.press("enter") // the unlink is in flight
	}

	h := newHarness(t, "checkout", 120, 36)
	linked(h)
	h.press("g", "d", "2", "d")
	h.release()
	assert.Equal(t, wsDomain, h.m.ws, "g d jumped to Domain")
	require.NotNil(t, h.m.confirm, "2 d asks to delete in Domain")
	assert.Contains(t, h.m.confirm.title, "Delete")
	assert.NotContains(t, h.m.toast, "dropped")

	h = newHarness(t, "checkout", 120, 36)
	linked(h)
	h.press("2", "/")
	h.typ("total")
	h.release()
	assert.Equal(t, "total", h.m.rw.filter[rRules], "the filter text is kept: e and t are text there")
	assert.True(t, h.m.filtering)

	h = newHarness(t, "checkout", 120, 36)
	linked(h)
	h.press("k", "d")
	h.release()
	assert.Nil(t, h.m.confirm, "d aimed at the removed link is dropped")
	assert.Contains(t, h.m.toast, "d dropped: the link from R-001 to REQ-001 is gone")
	assert.Contains(t, h.read(orderFile), "requirements: [REQ-002]")
}
