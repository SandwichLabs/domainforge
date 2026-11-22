//go:build browser

package playground

// The problems list's quick fixes (the TUI's quickFixFor and
// ruleQuickFix) in the playground: each fix end to end on a project made
// to have its problem, the write's line and bytes against the native CLI
// running the same command, undo; the element removed in another tab, busy,
// the read-only tab, the palette, and Fields' . (toggle custom).

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixDoc has one problem of each kind a quick fix knows: an entity whose
// only possible aggregate is plain (Billing.Line) and one with two
// (Shop.Item), an unknown schema term (Shop.Order.total), forbidden
// synonyms (Shop.Basket, Shop.Order.basket), aggregates not in the
// glossary (Basket, Invoice), a guard that does not type-check (the second
// transition; the first's is fine), a rule that does not type-check
// (R-001, and R-003 with hostile text), a failing case and an undeclared
// payload key (R-002), and a problem with no fix (req.unknown).
const fixDoc = `project:
  name: Fix
  namespace: com.example.fix
  schemaorg_version: "30.1"
glossary:
  - name: Order
    definition: An order.
    forbidden: [Basket]
contexts:
  - name: Shop
    objects:
      - name: Order
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string}
          - {name: total, type: integer, schema: "schema:notATerm"}
          - {name: basket, type: string}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Draft, initial: true}
              - {name: Placed}
              - {name: Done, terminal: true}
            transitions:
              - {from: Draft, to: Placed, event: OrderPlaced, guard: "self.total > 0"}
              - {from: Placed, to: Done, event: OrderPlaced, guard: "self.nope > 1"}
        rules:
          - id: R-001
            expression: "self.missing == 1"
          - id: R-002
            expression: "total > 0"
            tests:
              - {name: neg, expect: pass, payload: {total: -1}}
              - {name: odd, expect: pass, payload: {total: 1, bogus: 2}}
      - name: Basket
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
      - name: Item
        kind: entity
        fields:
          - {name: id, type: uuid, identity: true}
      - name: OrderPlaced
        kind: event
  - name: Billing
    objects:
      - name: Invoice
        kind: aggregate
        requirements: [REQ-999]
        fields:
          - {name: id, type: uuid, identity: true}
        rules:
          - id: R-004
            expression: "self.zz == 1\n"
          - id: R-005
            expression: "self.zz\n  == 1"
          - id: R-003
            expression: "\"<img src=x onerror=alert(1)>\u202e\" == self.nope"
      - name: Line
        kind: entity
        fields:
          - {name: id, type: uuid, identity: true}
`

// applied makes a project from an apply document through the command bar
// and opens the Domain workspace.
func (b tab) applied(name, doc string) {
	b.t.Helper()
	b.create(name)
	b.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), doc))
	ok(b.t, b.run("apply -f - --json"))
	b.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	b.domain()
}

// problems opens the problems list from the Domain workspace.
func (b tab) problems() {
	b.t.Helper()
	b.do(chromedp.Focus(chromedp.ID("l-contexts")))
	b.keys("!")
	b.dialog("Problems")
}

// fixRow focuses the problems list's row with code whose text contains sub.
func (b tab) fixRow(code, sub string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`(() => {
		const b = [...document.querySelectorAll("dialog[open] li[data-code='%s'] button")].find((x) => x.textContent.includes(%q));
		if (!b) return false;
		b.focus();
		return true;
	})()`, code, sub)), "row %s %s", code, sub)
}

// rowFix is the fix text a row shows.
func (b tab) rowFix(code, sub string) string {
	b.t.Helper()
	return eval[string](b, fmt.Sprintf(`(() => {
		const b = [...document.querySelectorAll("dialog[open] li[data-code='%s'] button")].find((x) => x.textContent.includes(%q));
		const f = b && b.querySelector(".fix");
		return f ? f.textContent : "";
	})()`, code, sub))
}

// fix presses . on a row and waits for the page to be idle.
func (b tab) fix(code, sub string) {
	b.t.Helper()
	b.fixRow(code, sub)
	b.do(chromedp.KeyEvent("."))
	b.idle()
}

// replay runs argv natively on a copy of files and returns the result.
func (s session) replay(t *testing.T, files map[string]string, argv ...string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	out, code := native(t, s.bin, s.env, dir, argv...)
	require.Equal(t, 0, code, out)
	return localFiles(t, dir)
}

// The fixes that write: one op each, the line the CLI prints, the bytes
// the native CLI writes for the same command, one undo step.
func TestBrowser_QuickFixWrites(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-writes", fixDoc)

	cases := []struct {
		code, row, toast string
		argv             []string
	}{
		{"ddd.entity_without_aggregate", "the entity Line", "Billing.Line belongs to Invoice",
			[]string{"object", "edit", "Billing.Line", "--aggregate", "Invoice"}},
		{"model.schema_unknown", "schema:notATerm", "Shop.Order.total is custom",
			[]string{"object", "field", "edit", "Shop.Order.total", "--custom"}},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			before := one.files()
			n := one.actions()
			count := func() int {
				return eval[int](one, fmt.Sprintf(`dfPage.session.S.snap.problems.filter((p) => p.code === %q).length`, c.code))
			}
			had := count()
			one.problems()
			assert.Contains(t, one.rowFix(c.code, c.row), "press . to")
			one.fix(c.code, c.row)
			assert.False(t, one.dialogOpen(), "the list closes")
			assert.Equal(t, n+1, one.actions(), "one write")
			assert.Equal(t, expectLine(c.argv), one.lastLine())
			assert.Contains(t, one.state().Toast, c.toast)
			assert.Equal(t, s.replay(t, before, c.argv...), one.files(), "the native CLI writes the same bytes")
			assert.Equal(t, had-1, count(), "fixed")
			one.keys("u")
			assert.Equal(t, before, one.files(), "undo restores the bytes")
			one.keys("U")
			one.keys("u")
		})
	}

	// Fields' . is the TUI's toggle custom: the same op.
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j", "j", "j") // the Fields table, on basket
	require.Equal(t, "basket", one.state().Field)
	before := one.files()
	one.keys(".")
	argv := []string{"object", "field", "edit", "Shop.Order.basket", "--custom"}
	assert.Equal(t, expectLine(argv), one.lastLine())
	assert.Equal(t, s.replay(t, before, argv...), one.files())
	one.keys(".")
	assert.Equal(t, expectLine([]string{"object", "field", "edit", "Shop.Order.basket", "--custom=false"}), one.lastLine())
}

// The fixes that open what fixes them: the edit form when the entity has
// more than one possible aggregate, the rename of a forbidden synonym (an
// object, a field), the new-term form prefilled; the . never types into
// the form it opens. Each form's write is the op the CLI prints.
func TestBrowser_QuickFixForms(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-forms", fixDoc)

	// wrote checks a form's write: its line, the native CLI's bytes for
	// the same argv, and one undo step back to before (then redo).
	wrote := func(before map[string]string, argv ...string) {
		t.Helper()
		assert.Equal(t, expectLine(argv), one.lastLine())
		after := one.files()
		assert.Equal(t, s.replay(t, before, argv...), after, "the native CLI writes the same bytes")
		one.keys("u")
		assert.Equal(t, before, one.files(), "undo restores the bytes")
		one.keys("U")
		assert.Equal(t, after, one.files())
	}

	// Two aggregates in Shop: the edit form of Item, nothing written.
	n := one.actions()
	before := one.files()
	one.problems()
	assert.Contains(t, one.rowFix("ddd.entity_without_aggregate", "the entity Item"), "edit form")
	one.fixRow("ddd.entity_without_aggregate", "the entity Item")
	one.do(chromedp.KeyEvent("."))
	one.dialog("Edit Shop.Item")
	assert.Equal(t, n, one.actions())
	assert.Equal(t, "Shop.Item", one.state().Ref)
	one.fill(map[string]string{"agg": "Order"})
	one.closed()
	wrote(before, "object", "edit", "Shop.Item", "--aggregate", "Order")

	// A forbidden synonym on an object: its rename.
	before = one.files()
	one.problems()
	one.fixRow("glossary.forbidden_synonym", "the object Basket")
	one.do(chromedp.KeyEvent("."))
	one.dialog("Rename object Shop.Basket")
	assert.Equal(t, "Basket", eval[string](one, `document.querySelector("dialog[open] [name=name]").value`), "the . typed nothing")
	one.fill(map[string]string{"name": "Cart"})
	one.closed()
	wrote(before, "object", "rename", "Shop.Basket", "Cart")

	// On a field: the field's rename, in the Fields table.
	before = one.files()
	one.problems()
	one.fixRow("glossary.forbidden_synonym", "basket")
	one.do(chromedp.KeyEvent("."))
	one.dialog("Rename field Shop.Order.basket")
	assert.Equal(t, "Fields", one.state().Tab)
	one.fill(map[string]string{"name": "cart"})
	one.closed()
	wrote(before, "object", "field", "rename", "Shop.Order.basket", "cart")

	// A missing term: the new-term form, prefilled; the write matches the
	// native CLI's (less meta: the term's identity is minted).
	before = one.files()
	one.problems()
	assert.Contains(t, one.rowFix("glossary.missing_term", "Invoice"), "add Invoice to the glossary")
	one.fixRow("glossary.missing_term", "Invoice")
	one.do(chromedp.KeyEvent("."))
	one.dialog("New term")
	assert.Equal(t, "Invoice", eval[string](one, `document.querySelector("dialog[open] [name=name]").value`))
	assert.Equal(t, "terms", one.state().Focus)
	one.do(chromedp.Click(chromedp.CSS(`dialog[open] button[type=submit]`)))
	one.closed()
	one.idle()
	assert.Equal(t, "domainforge term add Invoice", one.lastLine())
	dir := t.TempDir()
	writeFiles(t, dir, before)
	_, code := native(t, s.bin, s.env, dir, "term", "add", "Invoice")
	require.Equal(t, 0, code)
	want, _ := native(t, s.bin, s.env, dir, "export", "--json")
	got := one.run("export --json")
	assert.Equal(t, exportJSON(t, want), exportJSON(t, got.Stdout))
}

// Rule findings: a guard's type error opens the Lifecycle guard editor on
// that transition (not the other one); a rule's type error opens its
// editor in Rules, and a failing case or an unknown payload key its Tests
// tab with a run (the TUI's ruleQuickFix); esc in Rules comes back.
func TestBrowser_QuickFixRules(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-rules", fixDoc)
	n := one.actions()

	one.problems()
	assert.Contains(t, one.rowFix("rule.type_error", "the guard of"), "edit the guard")
	one.fix("rule.type_error", "the guard of")
	one.dialog("Guard of Shop.Order#lifecycle/Placed:OrderPlaced:Done")
	assert.Equal(t, "t:lifecycle/Placed:OrderPlaced:Done", one.lc().Lc)
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Equal(t, "self.nope > 1", eval[string](one, `document.querySelector("dialog[open] input").value`), "the . typed nothing")
	one.escForm()
	assert.Equal(t, n, one.actions())

	// A rule's type error: its editor in Rules, the live check on it.
	one.problems()
	assert.Contains(t, one.rowFix("rule.type_error", "rule R-001"), "edit R-001 in Rules")
	one.fix("rule.type_error", "rule R-001")
	one.dialog("Edit rule R-001 of Shop.Order")
	assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "R-001", one.rw().Rule)
	assert.Equal(t, "self.missing == 1", eval[string](one, `document.querySelector("dialog[open] input[name=expression]").value`), "the . typed nothing")
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "✖", "checked at once")
	one.escForm()
	assert.Equal(t, n, one.actions(), "nothing written")
	one.keys(kb.Escape, kb.Escape)
	poll[bool](one, `dfPage.workspace === "domain"`, wait)

	// A failing case and an unknown payload key: Tests with a run (a read).
	for _, code := range []string{"rule.test_failed", "model.unknown_payload_key"} {
		one.problems()
		assert.Contains(t, one.rowFix(code, "R-002"), "run R-002's tests in Rules", code)
		one.fix(code, "R-002")
		one.rsettled()
		assert.False(t, one.dialogOpen())
		st := one.rw()
		assert.Equal(t, "R-002", st.Rule, code)
		assert.Equal(t, "Tests", st.Tab, code)
		require.NotNil(t, st.Run, code)
		assert.Equal(t, 1, st.Run.Failed, "%s: %+v", code, st.Run)
		assert.Equal(t, n, one.actions(), "a read, not a write")
		one.keys(kb.Escape, kb.Escape)
		poll[bool](one, `dfPage.workspace === "domain"`, wait)
	}

	// enter on a rule's row goes to Rules on that rule (Tests for a
	// failing case), esc comes back.
	one.problems()
	one.fixRow("rule.test_failed", "R-002")
	one.do(chromedp.KeyEvent(kb.Enter))
	one.rsettled()
	assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Tests", one.rw().Tab)
	assert.Equal(t, "R-002", one.rw().Rule)
	one.keys(kb.Escape, kb.Escape)
	poll[bool](one, `dfPage.workspace === "domain"`, wait)

	// Anything else: the problem's own hint.
	one.problems()
	assert.Contains(t, one.rowFix("req.unknown", "REQ-999"), "req unlink REQ-999")
	one.fix("req.unknown", "REQ-999")
	assert.True(t, one.dialogOpen(), "no fix: the list stays")
	assert.Contains(t, one.state().Toast, "No quick fix here; on the command line:")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

// A fix acts on its row's problem, whose element it finds by identity when
// . is pressed: removed in another tab since the list opened, it is
// refused and nothing is sent. While busy, . is ignored (counted) and the
// list stays; in a read-only tab every writing fix is refused.
func TestBrowser_QuickFixStaleBusyReadOnly(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-stale", fixDoc)

	// Removed behind the list's back.
	one.problems()
	one.behind("object", "rm", "Billing.Line", "--yes")
	one.ping()
	require.True(t, one.dialogOpen())
	assert.Contains(t, eval[string](one, `document.getElementById("problems-note").textContent`), "changed since this list opened")
	files, n := one.files(), one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.state().Toast, "gone")
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Equal(t, files, one.files())
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Removed, and a namesake made since (a new identity): the old row's
	// fix is refused, never applied to the namesake.
	one.behind("object", "add", "Billing.Line", "--kind", "entity")
	one.ping()
	one.problems()
	one.behind("object", "rm", "Billing.Line", "--yes")
	one.behind("object", "add", "Billing.Line", "--kind", "entity")
	one.ping()
	require.Equal(t, 2, eval[int](one, `dfPage.session.S.snap.problems.filter((p) => p.code === "ddd.entity_without_aggregate").length`), "Item, and the namesake")
	n = one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.state().Toast, "gone")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	files = one.files()

	// Busy: a reload held in flight.
	one.problems()
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press(".", ".")
	st := one.state()
	assert.Equal(t, 2, st.Ignored)
	assert.Contains(t, st.Toast, "Busy — input ignored (2)")
	assert.True(t, one.dialogOpen(), "the list stays")
	one.release()
	one.idle()
	assert.Equal(t, n, one.actions(), "nothing from the busy .")
	assert.True(t, one.dialogOpen())
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// A second tab is read-only: the writing fixes are refused, nothing
	// opens; a rule's tests still run.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "qf-stale" && !dfPage.writable`, wait)
	two.domain()
	for _, c := range [][2]string{{"model.schema_unknown", "schema:notATerm"}, {"glossary.forbidden_synonym", "the object Basket"}, {"rule.type_error", "the guard of"}} {
		two.problems()
		two.fix(c[0], c[1])
		assert.Contains(t, two.state().Toast, "Read-only", c[0])
		assert.True(t, two.dialogOpen(), "nothing opened instead")
		assert.Equal(t, 1, eval[int](two, `document.querySelectorAll("dialog[open]").length`))
		two.do(chromedp.KeyEvent(kb.Escape))
		two.closed()
	}
	// A rule's type error opens its editor, which writes: refused; its
	// failing case runs its tests, a read: it works read-only.
	two.problems()
	two.fix("rule.type_error", "rule R-001")
	assert.Contains(t, two.state().Toast, "Read-only")
	assert.True(t, two.dialogOpen(), "nothing opened instead")
	two.do(chromedp.KeyEvent(kb.Escape))
	two.closed()
	two.problems()
	two.fix("rule.test_failed", "R-002")
	two.rsettled()
	require.NotNil(t, two.rw().Run)
	assert.Equal(t, 1, two.rw().Run.Failed)
	assert.Equal(t, files, two.files())
}

// The palette lists the quick fixes with their CLI forms; choosing one
// applies it, re-derived when chosen.
func TestBrowser_QuickFixPalette(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-palette", fixDoc)
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys(":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Quick fix: the entity Line"))
	poll[bool](one, `[...document.querySelectorAll("dialog[open] [role=option]")].some((o) => o.textContent.includes("domainforge object edit Billing.Line --aggregate Invoice"))`, wait)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.idle()
	assert.Equal(t, "domainforge object edit Billing.Line --aggregate Invoice", one.lastLine())
}

// Hostile text in a problem (markup and a bidi control in a rule's
// expression) is shown escaped in the row, never parsed; the rule editor
// gets the expression as it is.
func TestBrowser_QuickFixHostile(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-hostile", fixDoc)
	one.problems()
	assert.False(t, eval[bool](one, `!!document.querySelector("dialog[open] img")`))
	one.fix("rule.type_error", "rule R-003")
	one.dialog("Edit rule R-003 of Billing.Invoice")
	assert.Equal(t, `"<img src=x onerror=alert(1)>`+"\u202e"+`" == self.nope`, eval[string](one, `document.querySelector("dialog[open] input[name=expression]").value`))
	assert.False(t, eval[bool](one, `!!document.querySelector("img")`))
	one.escForm()
	// The Expression tab shows it escaped, as the CLI prints it.
	body := one.rBody()
	assert.Contains(t, body, `<img src=x onerror=alert(1)>\u202e`)
	assert.NotContains(t, body, "\u202e")
	assert.False(t, eval[bool](one, `!!document.querySelector("img")`))
}

func (b tab) note() string {
	return eval[string](b, `(() => { const n = document.querySelector("dialog[open] #problems-note"); return n && n.offsetParent ? n.textContent : "" })()`)
}

// A row's fix is the one it showed: when another tab's change makes .
// mean something else (the edit form became a write, the write's target
// moved to another context), it is refused, saying so in the list.
func TestBrowser_QuickFixChangedSinceShown(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-changed", fixDoc)

	// A: Item's fix is the edit form (two aggregates); Basket goes, so it
	// would be a write.
	one.problems()
	require.Contains(t, one.rowFix("ddd.entity_without_aggregate", "the entity Item"), "edit form")
	one.behind("object", "rm", "Shop.Basket", "--yes")
	one.ping()
	files, n := one.files(), one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Item")
	assert.Contains(t, one.note(), "The fix changed since it was shown")
	assert.Contains(t, one.note(), "press ! to see it again")
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Equal(t, files, one.files())
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("dialog[open]").length`), "no form instead")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// B: Line's fix is "--aggregate Invoice"; Line moves to Shop, whose
	// only aggregate is Order now.
	one.problems()
	require.Contains(t, one.rowFix("ddd.entity_without_aggregate", "the entity Line"), "to Invoice")
	one.behind("object", "mv", "Billing.Line", "Shop")
	one.ping()
	n = one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.note(), "The fix changed since it was shown")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// The palette's entries the same.
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys(":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Quick fix: the entity Item"))
	poll[bool](one, `[...document.querySelectorAll("dialog[open] [role=option]")].some((o) => o.textContent.includes("--aggregate Order"))`, wait)
	one.behind("object", "add", "Shop.Basket", "--kind", "aggregate")
	one.ping()
	n = one.actions()
	one.do(chromedp.KeyEvent(kb.Enter))
	one.idle()
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Contains(t, one.state().Toast, "The fix changed since it was shown")
}

// The list's refusals show in the list (its status line), not only in
// the toast behind the modal: gone, busy, read-only, no fix.
func TestBrowser_QuickFixRefusalsVisible(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-visible", fixDoc)
	one.problems()
	one.fix("req.unknown", "REQ-999")
	assert.Contains(t, one.note(), "No quick fix here")
	one.behind("object", "rm", "Billing.Line", "--yes")
	one.ping()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.note(), "gone")
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press(".")
	assert.Contains(t, one.note(), "Busy — input ignored (1)")
	one.release()
	one.idle()
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "qf-visible" && !dfPage.writable`, wait)
	two.domain()
	two.problems()
	two.fix("model.schema_unknown", "schema:notATerm")
	assert.Contains(t, two.note(), "Read-only")
}

// A rule's expression with a trailing newline, and a multi-line one, open
// in the rule editor on one line; saved unchanged, nothing is sent.
func TestBrowser_QuickFixExpressionNewlines(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-newlines", fixDoc)
	// A trailing newline (a block scalar's) is not the expression's: the
	// editor opens on one line, and unchanged sends nothing.
	one.domain()
	one.problems()
	one.fix("rule.type_error", "rule R-004")
	one.dialog("Edit rule R-004")
	assert.Equal(t, "self.zz == 1", eval[string](one, `document.querySelector("dialog[open] input[name=expression]").value`))
	n := one.actions()
	one.submitted()
	assert.Equal(t, n, one.actions(), "unchanged: nothing sent")
	assert.Contains(t, one.rw().Toast, "R-004 is unchanged")
	// Several lines would be joined: the editor refuses, pointing at the
	// command bar, and nothing is sent.
	one.domain()
	one.problems()
	one.fix("rule.type_error", "rule R-005")
	one.rsettled()
	assert.False(t, one.dialogOpen(), "no editor for a multi-line expression")
	assert.Contains(t, one.rw().Toast, "more than one line")
	assert.Contains(t, one.rw().Toast, "domainforge rule edit R-005 --expression")
	assert.Equal(t, n, one.actions())
}

var metaBlock = regexp.MustCompile(`(?m)^meta:.*\n(?:[ \t].*\n?)*`)

// Without identities (no meta: in the files), a fix finds its element by
// name, and only among the kinds it acts on: a context named like the
// object never wins (nor makes it ambiguous).
func TestBrowser_QuickFixLocateKinds(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-kinds", fixDoc)
	ok(t, one.run("context add Basket"))
	for path, content := range one.files() {
		if stripped := metaBlock.ReplaceAllString(content, ""); stripped != content {
			one.plant("qf-kinds", path, []byte(stripped))
		}
	}
	one.ping()
	one.domain()
	require.NotContains(t, eval[string](one, `JSON.stringify(dfPage.session.S.snap.problems.filter((p) => p.code === "glossary.forbidden_synonym").map((p) => p.uri || ""))`), "#", "no fragments")
	one.problems()
	assert.Contains(t, one.rowFix("glossary.forbidden_synonym", "the object Basket"), "rename it")
	one.fixRow("glossary.forbidden_synonym", "the object Basket")
	one.do(chromedp.KeyEvent("."))
	one.dialog("Rename object Shop.Basket")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}
