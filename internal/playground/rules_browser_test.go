//go:build browser

package playground

// The Rules workspace (g r): the TUI's Rules workspace in the browser, by
// real keys and clicks on the checkout example. Every wait is a bounded
// poll; Rules' reads (rule test --report, rule scaffold, gen locate, the lexer)
// are in dfPage.busy and its settled.

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrowser_RulesJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rules")
	before := one.files()
	one.rules()

	// [1] each context then its objects with rules; [2] the set's entries
	// in rule list's order; the main pane on the first.
	st := one.rw()
	assert.Equal(t, []string{"Ordering", "Ordering.OrderLine", "Ordering.Order", "Payments", "Payments.Payment"}, st.Sets, "objects in directory order")
	assert.Equal(t, "Ordering", st.Set)
	assert.Equal(t, []string{"Ordering.OrderLine.quantity", "R-001", "R-002", "Ordering.Order#lifecycle/Draft:OrderPlaced:Placed", "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"}, st.Rules)
	assert.Equal(t, []string{"✓", "~", "~", "~", "~"}, eval[[]string](one, `[...document.querySelectorAll("#l-rrules .row .glyph")].map(e => e.textContent)`), "the enforcement glyph leads each row")
	assert.Contains(t, one.rBody(), "Constraints of Ordering.OrderLine.quantity (read-only here)")
	one.toSet("Ordering.Order")
	st = one.rw()
	assert.Equal(t, []string{"R-001", "R-002", "Ordering.Order#lifecycle/Draft:OrderPlaced:Placed", "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"}, st.Rules)
	assert.Equal(t, "R-001", st.Rule)
	assert.Contains(t, eval[string](one, `document.getElementById("r-enf").textContent`), "extension: only x-domainforge aware generators enforce it")
	assert.Contains(t, one.rBody(), "total.amount == lines.map")
	assert.Contains(t, one.rBody(), "✓ type-checks")

	// n: a new rule with a type error, then fixed (the live check).
	one.rkeys("n")
	one.dialog("New rule")
	one.setField("object", "Ordering.OrderLine")
	one.typeIn("expression", "quantity <= nope", false)
	one.exprSettled()
	ex := one.exprs()
	require.Len(t, ex, 1)
	assert.Contains(t, ex[0].Result, "✖", "the type error shows as it is typed")
	// Completion from the chosen object's fields.
	one.typeIn("expression", "qua", true)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Completions, "quantity")
	one.typeIn("expression", "quantity <= 50", true)
	one.exprSettled()
	assert.Equal(t, "✓ type-checks", one.exprs()[0].Result)
	// Another object: checked again against it (Order has no quantity).
	one.setField("object", "Ordering.Order")
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "✖")
	one.setField("object", "Ordering.OrderLine")
	one.exprSettled()
	assert.Equal(t, "✓ type-checks", one.exprs()[0].Result)
	one.typeIn("message", "At most fifty", false)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "add", "Ordering.OrderLine", "--expression", "quantity <= 50", "--message", "At most fifty"}), one.lastLine())
	st = one.rw()
	assert.Equal(t, "R-003", st.Rule, "the cursor is on the new rule")
	assert.Contains(t, []string{"Ordering", "Ordering.OrderLine"}, st.Set)

	// c: cases by hand; an all-digit name is refused inline.
	one.rkeys("c")
	one.dialog("New test case of R-003")
	one.typeIn("payload", `{"quantity": 3}`, true)
	one.typeIn("name", "small", false)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "add", "R-003", "--payload", `{"quantity": 3}`, "--expect", "pass", "--name", "small"}), one.lastLine())
	assert.Equal(t, "Tests", one.rw().Tab)
	one.rkeys("c")
	one.dialog("New test case of R-003")
	one.typeIn("payload", `{"quantity": 90}`, true)
	one.setField("expect", "fail")
	one.typeIn("name", "42", false)
	one.submit()
	assert.Contains(t, one.formError(), "may not be a number")
	one.typeIn("name", "", true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "add", "R-003", "--payload", `{"quantity": 90}`, "--expect", "fail"}), one.lastLine())
	assert.Equal(t, []string{"small", "#2"}, one.cases("R-003"))

	// S then a: the proposal accepted as one write (all or none).
	one.rkeys("S")
	st = one.rw()
	require.NotNil(t, st.Scaf)
	require.True(t, st.Scaf.OK, "the proposal landed")
	assert.Contains(t, one.rBody(), "Proposed cases")
	n := one.actions()
	one.rkeys("a")
	one.dialog("Scaffolded cases of R-003")
	one.submitted()
	one.rsettled()
	assert.Equal(t, n+1, one.actions(), "one write")
	assert.True(t, strings.HasPrefix(one.lastLine(), "domainforge rule case add R-003 --case "), one.lastLine())
	assert.Len(t, one.cases("R-003"), 4)

	// e: the rule editor sends only what changed.
	one.rkeys("2", "e")
	one.dialog("Edit rule R-003 of Ordering.OrderLine")
	one.exprSettled()
	assert.Equal(t, "✓ type-checks", one.exprs()[0].Result, "the saved expression is checked at once")
	one.typeIn("message", "At most fifty items", true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "edit", "R-003", "--message", "At most fifty items"}), one.lastLine())

	// t and T: results current for this snapshot, stale after an edit.
	one.rkeys("t")
	st = one.rw()
	require.NotNil(t, st.Run, "the run is the current snapshot's")
	assert.Equal(t, 0, st.Run.Failed, "%+v", st.Run)
	assert.Equal(t, 4, st.Run.Passed)
	assert.Contains(t, eval[string](one, `document.querySelector("#l-rrules [data-ref='R-003']").textContent`), "✓ 4/4")
	one.rkeys("T")
	assert.NotNil(t, one.rw().Run)
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	require.NotNil(t, one.rw().Run, "T ran every rule")
	assert.Equal(t, 2, one.rw().Run.Passed)
	one.toSet("Ordering.OrderLine")
	one.toRule("R-003")

	// L links a requirement (a delta), which makes the runs stale.
	title := eval[string](one, `dfPage.session.doc().requirements.find(q => q.id === "REQ-002").title`)
	one.rkeys("L")
	one.dialog("Link R-003 to a requirement")
	one.pickIn("req", "REQ-002", "REQ-002  "+title)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "link", "R-003", "REQ-002"}), one.lastLine())
	assert.Nil(t, one.rw().Run, "an edit makes the run stale")
	assert.NotContains(t, eval[string](one, `document.querySelector("#l-rrules [data-ref='R-003']").textContent`), "4/4")
	// d on the Links tab unlinks, after a confirm naming it.
	one.rTab("Links")
	one.rkeys("d")
	one.dialog("Unlink R-003 from REQ-002?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "unlink", "R-003", "REQ-002"}), one.lastLine())

	// d on a case: a named one, then an unnamed one (by its number).
	one.rTab("Tests")
	// Unlinked, the files are as they were when t ran: the run is current
	// again (runs are kept by the snapshot's stamp).
	assert.Contains(t, one.rBody(), "✓ 4/4 pass")
	one.toCase(0)
	one.rkeys("d")
	one.dialog("Delete case small of R-003?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "rm", "R-003", "small", "--yes"}), one.lastLine())
	one.toCase(0)
	one.rkeys("d")
	one.dialog("Delete case 1 of R-003")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "rm", "R-003", "1", "--yes"}), one.lastLine())
	assert.Len(t, one.cases("R-003"), 2)

	// d in [2]: the rule, with its cases.
	one.rkeys("2", "d")
	one.dialog("Delete rule R-003?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "2 test cases")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rm", "R-003", "--kind", "rule", "--yes"}), one.lastLine())
	assert.NotContains(t, one.rw().Rules, "R-003")

	// Every write, line by line: the native CLI doing the same makes the
	// same model.
	lines := one.writeLines()
	require.Len(t, lines, 10, "%q", lines)
	after := one.files()
	want := replayNative(t, s, "rules", lines)
	got := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, got))

	// Undo every step back to the original bytes; redo them all.
	for range len(lines) {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the original bytes")
	for range len(lines) {
		one.keys("U")
	}
	assert.Equal(t, after, one.files(), "redo puts every write back")
	_ = kb.Enter
}
