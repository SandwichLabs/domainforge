//go:build browser

package playground

// The lifecycle review's cases: form options and fields resolved by identity at
// submit, core's event rule inline, the guard editor's overwrite refusal
// and live event, completion after typing, Escape on a list, write toasts
// that carry the problems a write introduced, the lists never covering the
// form's buttons, the expression cap and the picker's window.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A state renamed while the new-transition form is open is written by its
// new name; one removed is refused inline and nothing is sent; a field
// renamed while the machine form is open likewise.
func TestBrowser_LifecycleFormOptionsByIdentity(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-options")
	one.lifecycleOf("Ordering", "Order")

	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.setField("from", "Placed")
	one.setField("to", "Shipped")
	one.typeIn("on", "OrderShipped", false)
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.value === "OrderShipped"`, wait)
	one.behind("rename", "Ordering.Order#lifecycle/Placed", "Submitted", "--kind", "state")
	one.ping()
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "transition", "add", "Ordering.Order#lifecycle", "Submitted", "Shipped", "--event", "OrderShipped"}), one.lastLine())

	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.setField("to", "Refunded")
	one.typeIn("on", "OrderRefunded", false)
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.value === "OrderRefunded"`, wait)
	one.behind("rm", "Ordering.Order#lifecycle/Refunded", "--kind", "state", "--yes")
	one.ping()
	n := one.actions()
	one.submit()
	assert.Contains(t, one.formError(), "state Refunded is gone")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.escForm()
	one.idle()

	one.lifecycleOf("Ordering", "Customer")
	one.keys("n")
	one.dialog("New lifecycle of Ordering.Customer")
	one.setField("field", "email")
	one.behind("object", "field", "rename", "Ordering.Customer.email", "mail")
	one.ping()
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "add", "Ordering.Customer#lifecycle", "--field", "mail"}), one.lastLine())
	one.keys("u")
	one.keys("n")
	one.dialog("New lifecycle of Ordering.Customer")
	one.setField("field", "name")
	one.behind("object", "field", "rm", "Ordering.Customer.name", "--yes")
	one.ping()
	one.submit()
	assert.Contains(t, one.formError(), "field name is gone")
	one.escForm()
}

// A new event follows core's rule before anything is sent: a name that is
// not one, an object that is not an event, an unknown context are refused
// inline with core's message.
func TestBrowser_LifecycleEventRule(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-event-rule")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.setField("to", "Cancelled")
	n := one.actions()
	files := one.files()
	for typed, want := range map[string]string{
		"Money":        "Money in Ordering is value_object, not an event",
		"Bad Name":     "is not an event name",
		"Nowhere.Gone": "there is no context Nowhere",
	} {
		one.typeIn("on", typed, true)
		poll[bool](one, `!!document.querySelector("dialog[open] [data-create=true]")`, wait)
		one.do(chromedp.KeyEvent(kb.ArrowDown))
		poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.create === "true"`, wait)
		one.submit()
		assert.Contains(t, one.formError(), want, typed)
		assert.True(t, one.dialogOpen(), typed)
	}
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Equal(t, files, one.files())
	one.escForm()
}

// The guard editor reads the live event (a reload checks again) and
// refuses to write over a guard changed since it opened, showing it.
func TestBrowser_LifecycleGuardChangedBehind(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-guard-behind")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
	one.keys("c")
	one.dialog("Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	one.exprSettled()
	require.Contains(t, one.exprs()[0].Result, "type-checks")
	// The event changes behind the form: the result is checked again for
	// the live event, whose payload has no amount.
	one.behind("machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", "--event", "OrderShipped")
	one.ping()
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "undefined field 'amount'")
	// The guard changes behind it: refused, showing the guard now.
	one.behind("machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:OrderShipped:Paid", "--guard", "true")
	one.ping()
	n := one.actions()
	one.typeIn("guard", "self.total.amount > 0", true)
	one.exprSettled()
	one.submit()
	assert.Contains(t, one.formError(), "it is now: true")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.escForm()
}

// Completion acts only on a lex of what the input holds: typing past the
// list, an arrow before the new lex lands replaces nothing. Escape closes
// an open list first (completion and picker), then the dialog. The lists
// never cover the form's buttons. The expression cap shows inline.
func TestBrowser_LifecycleCompletionAndLists(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-lists")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.typeIn("guard", "self.to", false)
	one.exprSettled()
	require.Equal(t, []string{"self.total"}, one.exprs()[0].Completions)
	one.hold() // the lex of the next key stays in flight
	one.do(chromedp.KeyEvent("x"))
	one.do(chromedp.KeyEvent(kb.ArrowDown))
	assert.Equal(t, "self.tox", eval[string](one, `document.querySelector("dialog[open] [name=guard]").value`), "a stale list picks nothing")
	one.release()
	one.exprSettled()

	// Escape: the list, then the dialog.
	one.typeIn("guard", "s", true)
	one.exprSettled()
	poll[bool](one, `!document.querySelector("dialog[open] .completions").hidden`, wait)
	// The buttons are above the list: a click there is the button's.
	assert.True(t, eval[bool](one, `(() => {
		const b = document.querySelector("dialog[open] button[type=submit]").getBoundingClientRect();
		const el = document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2);
		return !!el && !!el.closest("button[type=submit]");
	})()`), "the submit button is not covered")
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `document.querySelector("dialog[open] .completions").hidden`, wait)
	assert.True(t, one.dialogOpen(), "Escape closed the list, not the dialog")
	one.typeIn("on", "Order", false)
	poll[bool](one, `!document.querySelector("dialog[open] .picker").hidden`, wait)
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `document.querySelector("dialog[open] .picker").hidden`, wait)
	assert.True(t, one.dialogOpen())

	// The cap: maxlength on the input, and a clear message past it in
	// bytes (core.MaxCheckExpr).
	assert.Equal(t, 4096, eval[int](one, `document.querySelector("dialog[open] [name=guard]").maxLength`))
	eval[bool](one, `(() => { const el = document.querySelector("dialog[open] [name=guard]"); el.value = "é".repeat(3000); el.dispatchEvent(new Event("input", {bubbles: true})); return true })()`)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "at most 4096 bytes")
	one.escForm()
}

// The picker windows its rows: past 50 the chosen row is still drawn and
// is the active descendant.
func TestBrowser_LifecyclePickerWindow(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-window")
	var doc strings.Builder
	doc.WriteString("contexts:\n  - name: Ordering\n    objects:\n")
	for i := range 70 {
		fmt.Fprintf(&doc, "      - {name: Ev%02d, kind: event}\n", i)
	}
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), doc.String()))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.domain()
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.typeIn("on", "Ev", false)
	for range 60 {
		one.do(chromedp.KeyEvent(kb.ArrowDown))
	}
	id := eval[string](one, `document.querySelector("dialog[open] [name=on]").getAttribute("aria-activedescendant") || ""`)
	require.NotEmpty(t, id)
	assert.True(t, eval[bool](one, fmt.Sprintf(`!!document.getElementById(%q) && document.getElementById(%q).getAttribute("aria-selected") === "true"`, id, id)))
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("dialog[open] .picker [role=option]").length`), 51)
	one.escForm()
}

// A write that goes ahead with problems it introduced says so: ⚠, the
// count and the first, not ✓ (Domain, Lifecycle).
func TestBrowser_WriteToastWarns(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("toast-warns")
	one.click(`#l-objects [data-name="Customer"]`)
	one.keys(kb.Enter, "n")
	one.dialog("New field of Ordering.Customer")
	one.fill(map[string]string{"name": "bad", "type": "NoSuchType"})
	one.closed()
	st := one.state().Toast
	assert.True(t, strings.HasPrefix(st, "⚠ "), st)
	assert.Contains(t, st, "1 problem it introduced")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("s:lifecycle/Shipped")
	one.keys("d")
	one.dialog("Remove state Ordering.Order#lifecycle/Shipped?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	st = one.state().Toast
	assert.True(t, strings.HasPrefix(st, "⚠ Removed state"), st)
	assert.Contains(t, st, "problems it introduced")
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.keys("e")
	one.dialog("Edit context Ordering")
	one.fill(map[string]string{"desc": "Orders."})
	one.closed()
	assert.True(t, strings.HasPrefix(one.state().Toast, "✓ "), one.state().Toast)
}
