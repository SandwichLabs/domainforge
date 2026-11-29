//go:build !js

package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

const moneyFile = "contexts/ordering/objects/money.yaml"

// toRules opens Rules (g r) and puts [2] on the rule ref (selecting its
// object's set first when it is not listed).
func toRules(h *harness, ref string) {
	h.t.Helper()
	if h.m.ws != wsRules {
		h.press("g", "r")
	}
	for _, s := range []string{"1", "<"} {
		h.press(s)
	}
	for range 20 {
		h.press("2", "<")
		for range 30 {
			if r := h.m.rwRule(); r != nil && r.ref() == ref {
				return
			}
			h.press("j")
		}
		h.press("1", "j")
	}
	h.t.Fatalf("rule %s not found", ref)
}

// rulesBroken writes a rule that does not type-check (R-003 on Money) and
// a failing case of R-002, then reloads.
func rulesBroken(h *harness) {
	h.t.Helper()
	h.write(moneyFile, strings.Replace(h.read(moneyFile), "meta:", "rules:\n  - id: R-003\n    expression: amount >= 'zero'\n    message: Amounts are not negative.\nmeta:", 1))
	h.write(orderFile, strings.Replace(h.read(orderFile), "      - name: mixed currencies\n        expect: fail", "      - name: mixed currencies\n        expect: pass", 1))
	h.press("R")
}

// The workspace reads everything from the snapshot: entering it, moving
// through it and switching tabs (but Output) runs no operation, logs
// nothing and builds no expression scope.
func TestRules_EnteringRunsNothing(t *testing.T) {
	var scopes atomic.Int32
	h := newHarness(t, "checkout", 120, 36, func(o *Options) { o.Deps.Expressions = countingExprs{expr.New(), &scopes} })
	before := scopes.Load()
	h.press("g", "r", "2", "j", "j", "enter", "]", "]", "]", "3", "1", "j")
	assert.Equal(t, int32(0), scopes.Load()-before, "no expression was compiled")
	assert.Empty(t, h.m.log)
	assert.Equal(t, 0, h.m.reading)
}

// [2]'s rows are rule list's: the same references, in the same order,
// with the same enforcement (so the glyph never lies).
func TestRules_RowsAgreeWithRuleList(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	res, err := core.RuleList().Run(context.Background(), h.m.o.Deps, core.RuleListIn{})
	require.NoError(t, err)
	var got, want []string
	for _, c := range h.m.snap.doc.Contexts {
		for _, e := range (setEntry{c: c}).rules() {
			got = append(got, e.ref()+" "+e.enforcement()+" "+e.severity())
		}
	}
	for _, r := range res.Data.Rules {
		want = append(want, r.ID+" "+r.Enforcement+" "+r.Severity)
	}
	assert.Equal(t, want, got)

	// Sets: each context, then its objects with rules.
	var sets []string
	for _, s := range h.m.rwSets() {
		sets = append(sets, s.ref())
	}
	assert.Equal(t, []string{"Ordering", "Ordering.OrderLine", "Ordering.Order", "Payments", "Payments.Payment"}, sets)
}

// n adds a rule: the object is picked, the expression is checked once per
// pause (an older pause's tick is void, a result for an older edit is
// dropped), and the cursor lands on the new rule in its object's set.
func TestRules_AddRuleWithLiveCheck(t *testing.T) {
	var scopes atomic.Int32
	h := newHarness(t, "checkout", 120, 36, func(o *Options) { o.Deps.Expressions = countingExprs{expr.New(), &scopes} })
	toRules(h, "R-001")
	h.press("1", "j", "j")
	require.Equal(t, "Ordering.Order", h.m.rwSet().ref())
	h.press("n")
	f := h.m.form
	require.NotNil(t, f)
	assert.Equal(t, "Ordering.Order", f.fields[0].value(), "the focused set's object")
	h.typ("Money")
	assert.Equal(t, "Ordering.Money", f.fields[0].value())
	h.press("enter")
	fl := f.fields[1]
	h.typ("amount >= 'x'")
	before := scopes.Load()
	for seq := 1; seq < fl.check.seq; seq++ {
		h.send(exprTickMsg{f: f, fl: fl, seq: seq})
	}
	assert.Equal(t, 0, fl.check.runs, "older pauses run nothing")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Equal(t, 1, fl.check.runs, "one check for the burst")
	assert.Equal(t, int32(1), scopes.Load()-before)
	assert.Contains(t, h.frame(), "✖ found no matching overload")

	// A result that lands after a newer edit is dropped.
	h.hold()
	h.press("ctrl+u")
	h.typ("amount >= 0.0")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	h.typ(" ")
	h.release()
	assert.False(t, fl.check.current(), "a result for older text is not shown")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Contains(t, h.frame(), "✓ type-checks")

	h.press("enter")
	h.typ("Amounts are not negative.")
	h.press("enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, `domainforge rule add Ordering.Money --expression 'amount >= 0.0' --message 'Amounts are not negative.'`, h.lastLog())
	assert.Contains(t, h.read(moneyFile), "id: R-003")
	r := h.m.rwRule()
	require.NotNil(t, r)
	assert.Equal(t, "R-003", r.ref(), "the cursor is on the new rule")
	assert.Equal(t, "Ordering.Money", h.m.rwSet().ref())
}

// e edits a rule: the expression is completed from the object's field
// paths (a nested embedded object's too), checked as it is typed, and
// saved with rule edit (only what changed).
func TestRules_EditWithCompletion(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("e")
	f := h.m.form
	require.NotNil(t, f)
	fl := f.fields[0]
	assert.Contains(t, h.frame(), "✓ type-checks", "the saved expression is checked at once")
	h.press("ctrl+u")
	h.typ("tot")
	assert.Equal(t, []string{"total"}, fl.sugg)
	h.press("down")
	assert.Equal(t, "total", fl.in.String())
	h.typ(".cur")
	assert.Equal(t, []string{"total.currency"}, fl.sugg, "an embedded object's fields")
	h.press("down")
	assert.Equal(t, "total.currency", fl.in.String())
	h.press("up")
	assert.Equal(t, "total.cur", fl.in.String(), "past the list: the word as typed")
	h.press("down")
	h.typ(" == 'EUR'")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Contains(t, h.frame(), "✓ type-checks")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, `domainforge rule edit R-002 --expression 'total.currency == '\''EUR'\'''`, h.lastLog())
	assert.Contains(t, h.read(orderFile), "expression: total.currency == 'EUR'")
	assert.Equal(t, "R-002", h.m.rwRule().ref())

	// Unchanged: nothing is written.
	h.press("e", "enter", "enter", "enter")
	assert.Contains(t, h.m.toast, "R-002 is unchanged")
}

// Completion: self, event (guards), nested paths, nothing inside a string
// or after a number.
func TestExprScope_Complete(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	c, o := h.m.objectNamed("Ordering.Order")
	require.NotNil(t, o)
	sc := h.m.ruleScope(c, o)
	assert.Equal(t, []string{"total", "self"}[:1], sc.complete("tot"))
	assert.Equal(t, []string{"self"}, sc.complete("x && se"))
	assert.Equal(t, []string{"self.total"}, sc.complete("self.to"))
	assert.Equal(t, []string{"total.amount"}, sc.complete("total.a"))
	assert.Empty(t, sc.complete("lines.pr"), "a list ends a path")
	assert.Empty(t, sc.complete("customer.na"), "a reference ends a path")
	assert.Empty(t, sc.complete("status == 'dr"), "inside a string")
	assert.Empty(t, sc.complete("x // it's self.to"), "inside a comment")
	assert.Equal(t, []string{"self.total"}, sc.complete("x // c\nself.to"), "the comment ended")
	assert.Empty(t, sc.complete("1"))
	assert.Empty(t, sc.complete("event.am"), "a rule has no event")
	_, ev := h.m.objectNamed("Ordering.PaymentReceived")
	require.NotNil(t, ev)
	sc.guard, sc.event = true, ev
	assert.Equal(t, []string{"event.amount"}, sc.complete("event.am"))
	assert.Equal(t, []string{"event.amount.currency"}, sc.complete("event.amount.cu"))
}

// The highlighter gives each rune its role.
func TestExprRoles(t *testing.T) {
	src := `size(name) > 0 && total.amount >= 1.5e2 || s == "a\"b" in ['x']`
	roles := exprRoles([]rune(src))
	at := func(sub string) uint8 { return roles[len([]rune(src[:strings.Index(src, sub)]))] }
	assert.Equal(t, hlFunc, at("size"))
	assert.Equal(t, hlIdent, at("name"))
	assert.Equal(t, hlOp, at(">"))
	assert.Equal(t, hlNumber, at("0 &&"))
	assert.Equal(t, hlIdent, at("total"))
	assert.Equal(t, hlNumber, at("1.5e2"))
	assert.Equal(t, hlString, at(`"a\"b"`))
	assert.Equal(t, hlString, at(`b" in`), "an escaped quote stays in the string")
	assert.Equal(t, hlOp, at("in ["))
	assert.Equal(t, hlString, at("'x'"))
	assert.Len(t, roles, len([]rune(src)))
	assert.Empty(t, exprRoles(nil))
	assert.Equal(t, []uint8{hlString, hlString}, exprRoles([]rune(`"a`)), "an open string runs to the end")
}

// A multi-line expression is lexed as written, then put on one line: the
// line break ends a // comment (the \n shown for it is plain), and the
// exact rules hold (a raw string's backslash escapes nothing).
func TestExprLineRoles(t *testing.T) {
	r, roles := exprLineRoles("x // c\r\n&& r\"\\\" == y")
	assert.Equal(t, `x // c\n&& r"\" == y`, string(r))
	assert.Equal(t, oneLine("x // c\r\n&& r\"\\\" == y"), string(r))
	var b strings.Builder
	for _, x := range roles {
		b.WriteByte('0' + x)
	}
	assert.Equal(t, "10000000330444403301", b.String())
}

// The Tests tab: n adds a case, e edits it, d removes it (after the
// confirm); t runs the rule's cases with each result, T every rule's.
func TestRules_CasesAndRuns(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]")
	require.Equal(t, rtTests, h.m.rw.tab)

	h.press("n", "ctrl+u")
	h.typ(`{"total": {"currency": "EUR"}}`)
	h.press("enter", "enter")
	h.typ("no lines")
	h.press("enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, `domainforge rule case add R-002 --payload '{"total": {"currency": "EUR"}}' --expect pass --name 'no lines'`, h.lastLog())

	// t: each case's result; the CEL error of the one without a total is
	// shown under it.
	h.press("t")
	assert.Equal(t, "domainforge rule test R-002 --report", h.lastLog())
	run, ok := h.m.runShown("R-002")
	require.True(t, ok)
	require.Len(t, run.results, 3)
	assert.Equal(t, 2, run.passed)
	frame := h.frame()
	assert.Contains(t, frame, "✖ 2/3 pass")
	assert.Contains(t, frame, "✖ no lines")
	assert.Contains(t, frame, "got error")
	assert.Contains(t, frame, "no such attribute(s): lines", "the CEL error, wrapped under the case")

	// e edits the case under the cursor (by its name).
	h.press(">", "k")
	require.Equal(t, "no lines", h.m.rw.caseCur.key)
	h.press("e", "ctrl+u")
	h.typ(`{"lines": [], "total": {"amount": 1, "currency": "EUR"}}`)
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, `domainforge rule case edit R-002 'no lines' --payload '{"lines": [], "total": {"amount": 1, "currency": "EUR"}}'`, h.lastLog())
	assert.Contains(t, h.read(orderFile), "currency: EUR")
	assert.Equal(t, "no lines", h.m.rw.caseCur.key, "the cursor stays on the case")
	assert.NotContains(t, h.frame(), "2/3 pass", "the run was for another version")

	h.press("t")
	run, _ = h.m.runShown("R-002")
	assert.Equal(t, 3, run.passed)

	// d removes it, after the confirm.
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete case no lines of R-002?", h.m.confirm.title)
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rule case rm R-002 'no lines' --yes", h.lastLog())
	assert.NotContains(t, h.read(orderFile), "no lines")

	// T runs every rule's cases.
	h.press("T")
	assert.Equal(t, "domainforge rule test --report", h.lastLog())
	for _, id := range []string{"R-001", "R-002"} {
		run, ok := h.m.runShown(id)
		require.True(t, ok, id)
		assert.Equal(t, 2, run.passed, id)
	}
	assert.Contains(t, h.m.toast, "2 rules: 4 cases passed, 0 failed")
}

// A test run's result is the rule's it ran for, whatever the cursor is on
// when it lands; one for an older version is not shown.
func TestRules_RunLandsOnItsRule(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.hold()
	h.press("t", "j") // R-002 is under the cursor when the run lands
	h.release()
	run, ok := h.m.runShown("R-001")
	require.True(t, ok)
	assert.Equal(t, 2, run.passed)
	_, ok = h.m.runShown("R-002")
	assert.False(t, ok)
	assert.Equal(t, "R-002", h.m.rwRule().ref())
}

// S proposes a valid and an invalid sample; a (typed while the proposal
// is on its way: it waits) opens the accept form with the expectations
// prefilled from the rule's outcomes, and enter adds both in one rule case
// add: one write, one log line, one undo step. The Tests cursor lands on
// the first new case.
func TestRules_ScaffoldAccept(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.hold()
	h.press("S", "a")
	assert.Nil(t, h.m.form, "a waits for the proposal")
	h.release()
	f := h.m.form
	require.NotNil(t, f, "a replayed once the proposal landed")
	require.Len(t, f.fields, 4)
	assert.Equal(t, "Add valid sample", f.fields[0].label)
	assert.True(t, f.fields[0].on)
	assert.Equal(t, "pass", f.fields[1].value())
	assert.Equal(t, "Add invalid: lines[0].quantity is below its min 1", f.fields[2].label)
	assert.True(t, f.fields[2].on, "the rule fails it: offered ticked")
	assert.Equal(t, "fail", f.fields[3].value())
	frame := h.frame()
	assert.Contains(t, frame, "Proposed cases")
	assert.Contains(t, frame, "the rule: fail")
	logs, undos := len(h.m.log), len(h.m.undo)
	h.press("enter", "enter", "enter", "enter")
	require.Nil(t, h.m.form)
	require.Len(t, h.m.log, logs+1, "one write")
	assert.Len(t, h.m.undo, undos+1, "one undo step")
	line := h.lastLog()
	assert.True(t, strings.HasPrefix(line, "domainforge rule case add R-001 --case '{\"name\":\"valid sample\",\"expect\":\"pass\""), line)
	assert.Contains(t, line, `--case '{"name":"invalid: lines[0].quantity is below its min 1","expect":"fail"`)
	y := h.read(orderFile)
	assert.Contains(t, y, "name: valid sample")
	assert.Contains(t, y, "name: 'invalid: lines[0].quantity is below its min 1'")
	assert.Nil(t, h.m.scaffoldShown(), "the proposal is spent")
	assert.Empty(t, h.m.snap.problems, "both cases hold")
	assert.Equal(t, 2, h.m.rw.caseCur.row, "the cursor is on the first new case")
	assert.Equal(t, "valid sample", h.m.rw.caseCur.key)

	// u undoes both at once.
	h.press("u")
	assert.NotContains(t, h.read(orderFile), "valid sample")
}

// An invalid sample the rule does not catch, and one it cannot evaluate,
// are offered unticked, saying why, in the proposal and in the form.
func TestRules_ScaffoldOffersOnlyWhatTheRuleCatches(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002") // reads lines and total: the quantity's min is no concern of it
	h.press("S")
	sc := h.m.scaffoldShown()
	require.NotNil(t, sc)
	require.NotNil(t, sc.out)
	require.NotNil(t, sc.out.Invalid)
	require.Equal(t, model.ResultPass, sc.out.Invalid.Result, "%+v", sc.out.Invalid)
	assert.Contains(t, h.frame(), "the rule does not catch this: offered unticked")
	h.press("a")
	f := h.m.form
	require.NotNil(t, f)
	assert.True(t, f.fields[0].on)
	assert.False(t, f.fields[2].on, "not ticked")
	assert.Contains(t, f.fields[2].label, "(the rule does not catch this)")
	h.press("enter", "enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Contains(t, h.lastLog(), "valid sample")
	assert.NotContains(t, h.lastLog(), "invalid:", "only the ticked one")
	assert.NotContains(t, h.read(orderFile), "invalid:")

	// v shows the samples in full.
	h.press("S", "v")
	assert.True(t, h.m.rw.scafFull)
	assert.Contains(t, h.frame(), `"currency": "sample"`)
}

// a after a scaffold that failed says why: a rule that does not
// type-check is to be fixed first.
func TestRules_AcceptAfterAFailedScaffold(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-003")
	h.press("S", "a")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "R-003 does not type-check")
	assert.Contains(t, h.m.toast, "fix the rule first (e)")
}

// L links a requirement (picked from those not linked), d in Links
// unlinks the one under the cursor: rule link and rule unlink.
func TestRules_LinkUnlink(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("L")
	require.NotNil(t, h.m.form)
	assert.Equal(t, rtLinks, h.m.rw.tab)
	h.typ("REQ-002")
	h.press("enter")
	assert.Equal(t, "domainforge rule link R-002 REQ-002", h.lastLog())
	assert.Contains(t, h.frame(), "Pay for an order")
	h.press("enter", "d")
	require.NotNil(t, h.m.confirm, "unlinking asks first")
	assert.Equal(t, "Unlink R-002 from REQ-002?", h.m.confirm.title)
	assert.False(t, h.m.confirm.yes, "Cancel is the default")
	h.press("enter")
	assert.Contains(t, h.read(orderFile), "REQ-002", "Cancel unlinks nothing")
	h.press("d", "tab", "enter")
	assert.Equal(t, "domainforge rule unlink R-002 REQ-002", h.lastLog())
	assert.NotContains(t, h.read(orderFile), "REQ-002")
}

// d on a link to a requirement that is gone (✖) unlinks it: rule unlink
// takes it as written.
func TestRules_UnlinkDangling(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write(orderFile, strings.Replace(h.read(orderFile), "    requirements: [REQ-001]", "    requirements: [REQ-001, REQ-077]", 1))
	h.press("R")
	toRules(h, "R-001")
	h.press("enter", "]", "]", "]")
	require.Equal(t, rtLinks, h.m.rw.tab)
	h.press("j")
	require.Equal(t, "REQ-077", h.m.rw.linkCur.key)
	assert.Contains(t, h.frame(), "✖ no such requirement")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, strings.Join(h.m.confirm.lines, " "), "not in the project")
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rule unlink R-001 REQ-077", h.lastLog())
	assert.False(t, h.m.opFailed)
	assert.Contains(t, h.read(orderFile), "requirements: [REQ-001]")
}

// Typed ahead while an unlink is in flight, d aimed at the link being
// removed is dropped once the reload shows it gone, with the keys typed
// after it: no other link is ever unlinked unseen. A d d d burst opens one
// confirm and removes nothing.
func TestRules_UnlinkTypeAheadIsDropped(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write(orderFile, strings.Replace(h.read(orderFile), "    requirements: [REQ-001]", "    requirements: [REQ-001, REQ-002]", 1))
	h.press("R")
	toRules(h, "R-001")
	h.press("enter", "]", "]", "]")
	require.Equal(t, "REQ-001", h.m.rw.linkCur.key)

	h.press("d", "d", "d")
	require.NotNil(t, h.m.confirm, "one confirm")
	h.press("esc")
	assert.Contains(t, h.read(orderFile), "[REQ-001, REQ-002]", "d d d removed nothing")

	h.press("d", "tab")
	h.hold()
	h.press("enter") // the unlink is in flight
	h.press("d", "tab", "enter")
	require.Len(t, h.m.keybuf, 3)
	h.release()
	assert.Nil(t, h.m.confirm, "the second d was dropped")
	assert.Contains(t, h.m.toast, "d dropped: the link from R-001 to REQ-001 is gone (and the 2 keys typed after it)")
	assert.Contains(t, h.read(orderFile), "requirements: [REQ-002]", "only the confirmed link went")
	assert.Equal(t, rtLinks, h.m.rw.tab)
	assert.Equal(t, focusMain, h.m.rw.focus, "the dropped tab did not move the focus")
}

// e on a guard is the shared guard editor; its write changes the right
// transition, and the cursor stays on the guard.
func TestRules_GuardEditFromRules(t *testing.T) {
	const guard = "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, guard)
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Guard of "+guard, h.m.form.title)
	assert.Contains(t, h.frame(), "✓ type-checks")
	h.press("ctrl+u")
	h.typ("event.amount.amount > 0.0")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition edit '"+guard+"' --guard 'event.amount.amount > 0.0'", h.lastLog())
	assert.Contains(t, h.read(orderFile), "guard: event.amount.amount > 0.0")
	assert.Equal(t, guard, h.m.rwRule().ref())
}

// o on a field constraint opens the field in Domain's Fields table; esc
// there comes back. Domain's o on a rule opens it here.
func TestRules_FieldConstraintOpensDomainFields(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "Ordering.OrderLine.quantity")
	h.press("e")
	assert.Contains(t, h.m.toast, "Domain › Fields")
	h.press("o")
	require.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, "Fields", h.m.curTabName())
	require.NotNil(t, h.m.selField())
	assert.Equal(t, "quantity", h.m.selField().Name)
	h.press("esc")
	assert.Equal(t, wsRules, h.m.ws)

	// A rule: Domain's Rules tab, on the rule; o there comes back.
	toRules(h, "R-002")
	h.press("o")
	require.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, "Rules", h.m.curTabName())
	assert.Equal(t, "r:R-002", h.m.ruleCur.key)
	h.press("esc")
	require.Equal(t, wsRules, h.m.ws)
	h.press("g", "d")
	require.True(t, h.m.inTab("Rules"), "Domain kept the rule's tab")
	h.press("<", "j", "o")
	require.Equal(t, wsRules, h.m.ws)
	assert.Equal(t, "R-002", h.m.rwRule().ref())
	h.press("esc")
	assert.Equal(t, wsDomain, h.m.ws, "esc goes back to Domain")
}

// [3] lists the rule problems project-wide; its cursor selects the
// problem's rule; enter goes to it, . applies its quick fix: the editor
// for a type error, the tests for a failing case.
func TestRules_ProblemsJumpAndQuickFix(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	h.press("3", "<")
	ps := h.m.rwProblems()
	require.Len(t, ps, 2)
	assert.Equal(t, model.CodeRuleTypeError, ps[0].Code, "model order: money.yaml first")
	assert.Equal(t, "R-003", h.m.rwRule().ref(), "the cursor follows to the problem's rule (by location: R-003 has no identity yet)")
	h.press("j")
	assert.Equal(t, model.CodeRuleTestFailed, h.m.rwProblems()[1].Code)
	assert.Equal(t, "R-002", h.m.rwRule().ref())
	assert.Contains(t, h.frame(), "✖")

	h.press("enter")
	assert.Equal(t, focusMain, h.m.rw.focus)
	assert.Equal(t, rtTests, h.m.rw.tab, "a failing case: its Tests")

	h.press("3", "k", ".")
	require.NotNil(t, h.m.form, ". on a type error opens the editor")
	assert.Equal(t, "Edit rule R-003 of Ordering.Money", h.m.form.title)
	h.press("esc", "3", "j", ".")
	assert.Equal(t, rtTests, h.m.rw.tab)
	assert.Equal(t, "domainforge rule test R-002 --report", h.lastLog())
	run, ok := h.m.runShown("R-002")
	require.True(t, ok)
	assert.Equal(t, 1, run.failed)

	// The ! panel's quick fix is the same.
	h.press("g", "d", "!")
	for range 20 {
		if items := h.m.problemList(); h.m.ovCursor < len(items) && items[h.m.ovCursor].Code == model.CodeRuleTypeError {
			break
		}
		h.press("j")
	}
	h.press(".")
	assert.Equal(t, wsRules, h.m.ws)
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit rule R-003 of Ordering.Money", h.m.form.title)
}

// Deleting a rule says its cases go with it.
func TestRules_DeleteNamesTheCases(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, strings.Join(h.m.confirm.lines, "\n"), "Removes 2 test cases with it.")
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rm R-001 --kind rule --yes", h.lastLog())
	assert.Equal(t, "R-002", h.m.rwRule().ref())
}

// A case is named by its number when it has no name: removing it refuses
// once the project changed since d (the number may name another case).
func TestRules_UnnamedCaseRemovalRefusesAStaleView(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]", "n", "ctrl+u")
	h.typ(`{"lines": []}`)
	h.press("enter", "enter", "enter")
	h.press(">", "k")
	require.Equal(t, 2, h.m.rw.caseCur.row)
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.title, "case 3 of R-002 (")
	// Someone removes the first case on disk before the confirm.
	y := h.read(orderFile)
	i := strings.Index(y, "      - name: one currency")
	j := strings.Index(y, "      - name: mixed currencies")
	require.True(t, i > 0 && j > i)
	h.write(orderFile, y[:i]+y[j:])
	h.press("tab", "enter")
	require.True(t, h.m.opFailed)
	assert.Equal(t, codeChangedSinceShown, h.m.opProbs[0].Code)
	assert.Contains(t, h.read(orderFile), "mixed currencies", "nothing was removed")
}

// Keys typed while a write is in flight wait and replay in order: a burst
// that adds a rule and then runs its tests ends with both done.
func TestRules_BurstDuringWrite(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]", "n", "ctrl+u")
	h.typ(`{"lines": [], "total": {"amount": 1, "currency": "EUR"}}`)
	h.press("enter", "enter")
	h.hold()
	h.press("enter") // the write is in flight
	h.press("t", "j", "k")
	require.Equal(t, 1, h.m.busy)
	h.release()
	assert.Equal(t, "domainforge rule test R-002 --report", h.lastLog())
	run, ok := h.m.runShown("R-002")
	require.True(t, ok, "t ran after the write, on its result")
	assert.Equal(t, 3, run.passed)
}

// In the editor alt+backspace deletes a word and alt+left moves by one;
// an alt+key does not cancel the form (nor act on the workspace).
func TestRules_AltKeysInTheEditor(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("e", "ctrl+u")
	h.typ("total.currency == x")
	h.send(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	fl := h.m.form.fields[0]
	assert.Equal(t, "total.currency == ", fl.in.String())
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt})
	h.send(tea.KeyPressMsg{Code: 'd', Text: "d", Mod: tea.ModAlt})
	require.NotNil(t, h.m.form, "alt+d is not esc then d")
	assert.Nil(t, h.m.confirm)
	assert.Equal(t, "total.currency == ", fl.in.String())
}

// The palette lists Rules' verbs for what each key acts on there, with
// its CLI form: in the Tests tab, the case under the cursor.
func TestRules_PaletteVerbsNameTheTarget(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]", "j")
	byLabel := map[string]palItem{}
	for _, it := range h.m.paletteCommands() {
		byLabel[it.label] = it
	}
	rm, ok := byLabel["Delete case mixed currencies of R-002"]
	require.True(t, ok, "%v", byLabel)
	assert.Equal(t, "d", rm.key)
	assert.Equal(t, "domainforge rule case rm R-002 'mixed currencies' --yes", rm.cli)
	assert.Equal(t, "domainforge rule test R-002 --report", byLabel["Run R-002's tests"].cli)
	assert.Equal(t, "domainforge rule scaffold R-002", byLabel["Scaffold test cases for R-002"].cli)
	assert.Equal(t, "domainforge rule test --report", byLabel["Run every rule's tests"].cli)
	_, ok = byLabel["Delete rule R-002"]
	assert.False(t, ok, "d in the Tests tab removes the case, not the rule")

	// Running one goes through its key: d asks to remove that case.
	h.press(":")
	h.typ("Delete case mixed")
	h.press("enter")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete case mixed currencies of R-002?", h.m.confirm.title)
}

// A proposal lands only on the rule and project it was asked for: S on
// another rule while one is on its way drops the first.
func TestRules_StaleScaffoldIsDropped(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-001")
	h.hold()
	h.press("S", "j", "S")
	h.release()
	sc := h.m.scaffoldShown()
	require.NotNil(t, sc)
	require.NotNil(t, sc.out)
	assert.Equal(t, "R-002", sc.out.Rule)
	h.press("k")
	assert.Nil(t, h.m.scaffoldShown(), "R-001's proposal was dropped")
}

// tab and shift+tab cycle [1], [2], [3] and the main pane.
func TestRules_TabCycles(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	var got []int
	for range 5 {
		got = append(got, h.m.rw.focus)
		h.press("tab")
	}
	assert.Equal(t, []int{rSets, rRules, rProblems, focusMain, rSets}, got)
	got = nil
	for range 5 {
		h.press("shift+tab")
		got = append(got, h.m.rw.focus)
	}
	assert.Equal(t, []int{rSets, focusMain, rProblems, rRules, rSets}, got)
}

// The guard editor completes self, the object's fields and the event's
// payload (event), from Rules as from Flows.
func TestRules_GuardCompletion(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	h.press("e", "ctrl+u")
	h.typ("event.am")
	fl := h.m.form.fields[0]
	assert.Equal(t, []string{"event.amount"}, fl.sugg)
	h.press("down")
	assert.Equal(t, "event.amount", fl.in.String())
	h.typ(" == se")
	assert.Equal(t, []string{"self"}, fl.sugg)
}

// Focusing [3] puts [2] on its problem's rule at once: a verb typed next
// acts on the rule the problem is about, not the one [2] showed before.
func TestRules_ProblemsFocusFollows(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-001")
	h.press("3")
	require.Equal(t, "R-003", h.m.rwRule().ref(), "the highlighted problem's rule")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete rule R-003?", h.m.confirm.title)
}

// One frame of the editor keeps its escapes: the expression is colored by
// role (identifiers, functions, operators, literals).
func TestGolden_RulesEditorEscapes(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	rulesEditor(h)
	h.frame()
	golden(t, "rules_editor_120x36.ansi", strings.ReplaceAll(h.m.Render(), "\x1b", `\e`))
}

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
	require.Equal(t, 1, h.m.rw.caseCur.row)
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
	require.Equal(t, 2, h.m.rw.caseCur.row)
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
	require.Equal(t, "r:R-002", h.m.ruleCur.key)
	h.press("t")
	assert.Equal(t, "domainforge rule test R-002 --report", h.lastLog())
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
	got := m.runSummary("R-001", ruleRun{passed: 3, notRun: 2}, true)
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
	assert.Equal(t, "domainforge rule test --report", h.lastLog())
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
	assert.Len(t, h.m.rwRules(), 5)
	h.press("1", "/")
	h.typ("pay")
	require.Len(t, h.m.rwSets(), 2, "the context and its object with a guard")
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
		if strings.HasPrefix(k.key, dimKey) {
			dimmed = append(dimmed, k.label)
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
		require.Equal(t, "REQ-001", h.m.rw.linkCur.key)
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
