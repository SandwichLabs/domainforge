//go:build browser

package playground

// Transition effects (G2) in the playground: the shared lifecycle editor's
// effects form (Domain's Lifecycle tab and Flows), the rows and details
// that show them, the quick fix on an effect's finding, and the
// simulator's field changes and failing rules per step.

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	effTr    = "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"
	effRow   = "t:lifecycle/Placed:PaymentReceived:Paid"
	effStamp = `timestamp("2026-01-01T00:00:00Z")`
)

// fieldChoices are the choices the open dialog's field picker name holds
// (its list is drawn whether or not it shows).
func (b tab) fieldChoices(name string) []string {
	b.t.Helper()
	return eval[[]string](b, `[...document.querySelector("dialog[open] [name=`+name+`]").closest(".picker-wrap").querySelectorAll("[role=option]")].map(e => e.dataset.value)`)
}

// rowFields are the fields the open effects form's rows have chosen.
func (b tab) rowFields() []string {
	b.t.Helper()
	return eval[[]string](b, `[...document.querySelectorAll("dialog[open] .effect-row")].map(r => r.querySelector("[name^=field-]").closest(".picker-wrap").querySelector("[aria-selected=true]")?.dataset.value || "")`)
}

// The effects form on Domain's Lifecycle tab: the writable fields offered,
// the live check against the field's type, completion, one write for the
// save (the same bytes natively), the rows and the detail showing the
// effects, unchanged saves nothing, undo restores the bytes.
func TestBrowser_EffectsJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects")
	before := one.files()
	one.lifecycleOf("Ordering", "Order")
	one.lcTo(effRow)
	n := one.actions()

	one.keys("e")
	one.dialog("Effects of " + effTr)
	// One empty row; its field picker has the focus and offers the
	// writable fields: never id (identity) nor status (the machine's).
	assert.Equal(t, "field-0", eval[string](one, `document.activeElement.name`))
	assert.Equal(t, []string{"customer", "lines", "total", "placedAt"}, one.fieldChoices("field-0"))

	// An int where a datetime is declared: the live check says so.
	one.pickIn("field-0", "placedA", "placedAt")
	one.typeIn("expr-0", "1", false)
	one.exprSettled()
	ex := one.exprs()
	require.Len(t, ex, 1)
	assert.Contains(t, ex[0].Result, "✖")
	assert.NotContains(t, ex[0].Result, "col 0")
	one.typeIn("expr-0", effStamp, true)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "type-checks")

	// A second row: completion over the event's payload, then the check
	// for total (a Money).
	one.click(`dialog[open] .effect-add`)
	assert.Equal(t, "field-1", eval[string](one, `document.activeElement.name`))
	one.pickIn("field-1", "tot", "total")
	one.typeIn("expr-1", "event.am", false)
	one.exprSettled()
	assert.Equal(t, []string{"event.amount"}, one.exprs()[1].Completions)
	one.typeIn("expr-1", "event.amount", true)
	one.exprSettled()
	assert.Contains(t, one.exprs()[1].Result, "type-checks")

	// A row with a field and no expression is refused inline.
	one.click(`dialog[open] .effect-add`)
	one.pickIn("field-2", "lin", "lines")
	one.submit()
	assert.Contains(t, one.formError(), "give the effect on lines an expression")
	assert.Equal(t, n, one.actions(), "nothing sent")
	// The same field twice too.
	one.pickIn("field-2", "tot", "total")
	one.typeIn("expr-2", "total", false)
	one.exprSettled()
	one.submit()
	assert.Contains(t, one.formError(), "total is set twice")
	one.click(`dialog[open] .effect-row[data-row="2"] .effect-rm`)
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row[data-row='2']").length`))

	// Save: one write, every effect in one command.
	argv := []string{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", "placedAt=" + effStamp, "--effect", "total=event.amount"}
	one.submitted()
	one.idle()
	assert.Equal(t, n+1, one.actions(), "one write")
	assert.Equal(t, expectLine(argv), one.lastLine())
	assert.Equal(t, effRow, one.lc().Lc, "the cursor stays on the transition")
	after := one.files()
	assert.Equal(t, s.replay(t, before, argv...), after, "the same bytes natively")

	// The row and the detail show them (sorted by field).
	row := eval[string](one, `document.querySelector('#d-lc [data-lc="`+effRow+`"]').textContent`)
	assert.Contains(t, row, "set placedAt = "+effStamp)
	assert.Contains(t, row, "total = event.amount")
	assert.Contains(t, eval[string](one, `document.querySelector('#d-lc [data-lc="`+effRow+`"]').getAttribute("aria-label")`), "sets placedAt = ")
	assert.Equal(t, []string{"placedAt", "total"}, eval[[]string](one, `[...document.querySelectorAll("#lc-effects li")].map(e => e.dataset.field)`))

	// Opened again: the rows as written; saved unchanged, nothing is sent.
	one.keys("e")
	one.dialog("Effects of " + effTr)
	assert.Equal(t, []string{"placedAt", "total"}, one.rowFields())
	assert.Equal(t, "expr-0", eval[string](one, `document.activeElement.name`), "the first expression has the focus")
	// "+ add an effect" clicked with a field's list open over it: a row is
	// added, no field changed; ✕ takes it away again.
	one.do(chromedp.Focus(chromedp.CSS(`dialog[open] [name=field-0]`)))
	one.click(`dialog[open] .effect-add`)
	assert.Equal(t, []string{"placedAt", "total", ""}, one.rowFields())
	one.click(`dialog[open] .effect-row[data-row="2"] .effect-rm`)
	one.exprSettled()
	for _, e := range one.exprs() {
		assert.Contains(t, e.Result, "type-checks", "checked at once")
	}
	one.submitted()
	assert.Contains(t, one.state().Toast, "unchanged")
	assert.Equal(t, n+1, one.actions())

	// Removing every row clears them: --effects-clear alone.
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.click(`dialog[open] .effect-row[data-row="0"] .effect-rm`)
	one.click(`dialog[open] .effect-row[data-row="1"] .effect-rm`)
	one.submitted()
	one.idle()
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", effTr, "--effects-clear"}), one.lastLine())
	assert.Equal(t, before, one.files(), "cleared: the original bytes")

	// Undo: back to the effects; undo again: the original bytes.
	one.keys("u")
	one.idle()
	assert.Equal(t, after, one.files())
	one.keys("u")
	one.idle()
	assert.Equal(t, before, one.files())
}

// An effect's finding marks its transition's row and its line in the
// detail, and . in the problems list opens the effects editor on it; a
// check held behind the worker lands only on its own row; hostile text in
// an expression is shown as text.
func TestBrowser_EffectsProblemsAndChecks(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-probs")
	one.behind("machine", "transition", "edit", effTr, "--effect", "placedAt=1", "--effect", `total="<img src=x onerror=window.__pwned=1>"`)
	one.ping()
	one.lifecycleOf("Ordering", "Order")
	one.lcTo(effRow)
	row := eval[string](one, `document.querySelector('#d-lc [data-lc="`+effRow+`"]').textContent`)
	assert.Contains(t, row, "✖")
	assert.Contains(t, row, `total = "<img src=x onerror=window.__pwned=1>"`)
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#d-body img").length`), "shown as text")
	assert.Contains(t, eval[string](one, `document.querySelector('#lc-effects li[data-field="placedAt"]').textContent`), "placedAt")
	assert.Contains(t, eval[string](one, `document.querySelector('#lc-effects li[data-field="placedAt"]').textContent`), "✖")

	// . on the type error: the effects editor on that transition.
	n := one.actions()
	one.problems()
	assert.Contains(t, one.rowFix("machine.effect_type", "placedAt"), "edit the effects")
	one.fix("machine.effect_type", "placedAt")
	one.dialog("Effects of " + effTr)
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Equal(t, effRow, one.lc().Lc)

	// Two checks held, released together: each row shows its own.
	one.exprSettled()
	one.hold()
	one.typeIn("expr-0", "true", true)
	one.typeIn("expr-1", "1.5", true)
	poll[bool](one, `dfPage.domain.exprStates.length === 2 && dfPage.domain.exprStates.every((s) => s.busy)`, wait)
	one.release()
	one.exprSettled()
	ex := one.exprs()
	require.Len(t, ex, 2)
	assert.Equal(t, "true", ex[0].Text)
	assert.Contains(t, ex[0].Result, "bool")
	assert.Equal(t, "1.5", ex[1].Text)
	assert.Contains(t, ex[1].Result, "✖")
	assert.NotContains(t, ex[1].Result, "bool")
	one.escForm()
	assert.Equal(t, n, one.actions(), "nothing written")
	assert.False(t, eval[bool](one, `!!window.__pwned`))
}

// The effects form refuses a write when its transition's effects changed
// in another tab since it opened, or the transition is gone: nothing is
// sent.
func TestBrowser_EffectsStale(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-stale")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo(effRow)

	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.behind("machine", "transition", "edit", effTr, "--effect", "placedAt="+effStamp)
	one.ping()
	files, n := one.files(), one.actions()
	one.pickIn("field-0", "tot", "total")
	one.typeIn("expr-0", "event.amount", false)
	one.exprSettled()
	one.submit()
	assert.Contains(t, one.formError(), "changed since the form opened")
	assert.Contains(t, one.formError(), "placedAt = "+effStamp)
	one.escForm()
	one.idle()
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, one.actions())

	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.behind("rm", effTr, "--kind", "transition", "--yes")
	one.ping()
	files, n = one.files(), one.actions()
	// Save clicked while the field's list is open over the form: the
	// click is Save's (the form does not move under the pointer as the
	// list closes) and the field is unchanged.
	one.do(chromedp.Focus(chromedp.CSS(`dialog[open] [name=field-0]`)))
	require.True(t, eval[bool](one, `!document.querySelector("dialog[open] [name=field-0]").closest(".picker-wrap").querySelector(".picker").hidden`), "the list is open")
	one.submit()
	assert.Contains(t, one.formError(), "is gone")
	assert.Equal(t, []string{"placedAt"}, one.rowFields())
	one.escForm()
	one.idle()
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, one.actions())
}

// Flows: e on [2]'s transition opens the shared effects editor (e is
// that one action in the Swimlane too), the row and the highlighted line show
// the effects, and the simulator lists each step's field changes, the
// rules that fail after it and an effect that errs.
func TestBrowser_EffectsFlowsAndSimulator(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-sim")
	one.flows()
	one.fkeys("2")
	one.fTo("t:Placed:PaymentReceived:Paid", false)
	n := one.actions()
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.pickIn("field-0", "tot", "total")
	one.typeIn("expr-0", `{"amount": 20.0, "currency": "EUR"}`, false)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "type-checks")
	one.click(`dialog[open] .effect-add`)
	one.pickIn("field-1", "placed", "placedAt")
	one.typeIn("expr-1", effStamp, false)
	one.exprSettled()
	one.submitted()
	one.fsettled()
	assert.Equal(t, n+1, one.actions())
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", `total={"amount": 20.0, "currency": "EUR"}`, "--effect", "placedAt=" + effStamp}), one.lastLine(), "in the rows' order")
	assert.Equal(t, "t:Placed:PaymentReceived:Paid", one.fw().Row)
	row := eval[string](one, `document.querySelector('#l-fstates [data-key="t:Placed:PaymentReceived:Paid"]').textContent`)
	assert.Contains(t, row, "set placedAt = ")
	assert.Contains(t, row, "total = ")
	// enter highlights it in the Diagram: the line says what it sets.
	one.fkeys(kb.Enter)
	assert.Contains(t, eval[string](one, `document.getElementById("fw-highlight").textContent`), "set placedAt = ")
	one.fkeys("2")

	// Simulate from Placed: the payment fires and sets the fields.
	one.fTo("s:Placed", false)
	one.keys("x")
	one.dialog("Next event in Placed")
	one.pickIn("event", "PaymentRec", "PaymentReceived")
	one.setText("payload", `{"amount": {"amount": 10, "currency": "EUR"}}`)
	one.submitted()
	one.fsettled()
	one.keys("E")
	one.dialog("Object payload of Ordering.Order#lifecycle")
	one.setText("object", simObject)
	one.submitted()
	one.fsettled()
	sim := one.fw().Sim
	require.NotNil(t, sim)
	require.Equal(t, []string{"fired"}, sim.Outcomes)
	require.Len(t, sim.Changes, 1)
	// A decimal result is its exact text (project-behaviour.md, Exact decimals).
	assert.Equal(t, []string{`total.amount: "10" → "20"`, `placedAt: (absent) → "2026-01-01T00:00:00Z"`}, sim.Changes[0])
	assert.Equal(t, []string{"R-001 fail"}, sim.Rules[0], "the total no longer matches the lines")
	body := eval[string](one, `document.getElementById("f-body").textContent`)
	assert.Contains(t, body, `set total.amount: "10" → "20"`)
	assert.Contains(t, body, "set placedAt: (absent) → ")
	assert.Contains(t, body, "R-001 fails")
	obj := eval[string](one, `document.getElementById("fw-sim-object").textContent`)
	assert.Contains(t, obj, `"placedAt":"2026-01-01T00:00:00Z"`, "the object as it ends")
	assert.Contains(t, obj, `"amount":"20"`, "a decimal result is its exact text (project-behaviour.md, Exact decimals)")

	// An effect that errs blocks the step and says which.
	one.behind("machine", "transition", "edit", effTr, "--effect", `placedAt=timestamp("not a time")`)
	one.ping()
	one.fsettled()
	one.fTo("s:Placed", false)
	one.keys("x")
	one.dialog("Next event in Placed")
	one.pickIn("event", "PaymentRec", "PaymentReceived")
	one.setText("payload", `{"amount": {"amount": 10, "currency": "EUR"}}`)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	require.Equal(t, []string{"blocked"}, sim.Outcomes)
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "the effect on placedAt")

	// Read-only: e is refused in Flows too.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "effects-sim" && !dfPage.writable`, wait)
	two.flows()
	two.fkeys("2")
	two.fTo("t:Placed:PaymentReceived:Paid", false)
	two.do(chromedp.KeyEvent("e"))
	two.idle()
	assert.False(t, two.dialogOpen(), "no effects editor read-only")
	assert.Contains(t, two.fw().Toast, "Read-only")
}
