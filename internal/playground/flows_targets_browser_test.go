//go:build browser

package playground

// Several instances (REQ-039, slice G3): a step that delivers its one event
// to several instances, a failure path's and an interruption's targets, a
// shared instance; the step and failure forms that name them, the failure
// edit (enter on a failure row), and the run view's per-instance results
// and deliveries.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// laneAttr is the aria-label of the Swimlane row with data-key key.
func (b tab) laneAttr(key string) string {
	b.t.Helper()
	return eval[string](b, fmt.Sprintf(`[...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === %q)?.getAttribute("aria-label") || ""`, key))
}

// laneText is the text of the Swimlane row with data-key key, or of css
// inside it.
func (b tab) laneText(key, css string) string {
	b.t.Helper()
	return eval[string](b, fmt.Sprintf(`(() => { const li = [...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === %q); if (!li) return ""; const el = %q ? li.querySelector(%q) : li; return el ? el.textContent : ""; })()`, key, css, css))
}

// laneMarks are the marked parts (✖ or ⚠ and the text) of css in the row
// with data-key key.
func (b tab) laneMarks(key, css string) []string {
	b.t.Helper()
	return eval[[]string](b, fmt.Sprintf(`(() => { const li = [...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === %q); return li ? [...li.querySelectorAll(%q + " .err-t, " + %q + " .warn-t")].map(e => e.textContent) : []; })()`, key, css, css))
}

func TestBrowser_FlowsSeveralInstancesShown(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-several")
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	require.Equal(t, "Swimlane", one.fw().Tab)
	assert.Equal(t, []string{"s:PlaceOrder", "f:PlaceOrder\x00The order has no lines", "s:CapturePayment", "f:CapturePayment\x00" + captureWhen, "+s"}, one.fw().Steps)

	// CapturePayment delivers its one event to payment and order; its
	// failure path's event goes to order and payment; nothing is marked.
	assert.Equal(t, "◇ payment, order", one.laneText("s:CapturePayment", ".lane-instances"))
	assert.Contains(t, one.laneAttr("s:CapturePayment"), "drives instances payment, order together (one event to each, all or none)")
	assert.Contains(t, one.laneText("s:PlaceOrder", ".lane-instance"), "◇ order: Order (starts in its initial state)")
	fk := "f:CapturePayment\x00" + captureWhen
	assert.Equal(t, "◇ order, payment", one.laneText(fk, ".lane-targets"))
	assert.Contains(t, one.laneAttr(fk), "raises Payments.PaymentDeclined, delivered to order, payment, compensated by")
	assert.Empty(t, one.laneMarks("s:CapturePayment", ".lane-instances"))
	assert.Empty(t, one.laneMarks(fk, ".lane-targets"))
	assert.Equal(t, "", one.laneText("f:PlaceOrder\x00The order has no lines", ".lane-targets"), "no targets named: the step's")

	// A hand-edited flow: payment shared; CapturePayment names ghost (no
	// such instance) and payment twice; its failure names both instance
	// and instances (flow.bad_target), a second failure an unknown one;
	// an interruption delivers to order and an unknown one.
	src := one.files()[flowPath]
	src = strings.Replace(src, "    aggregate: Payments.Payment\n", "    aggregate: Payments.Payment\n    shared: true\n", 1)
	src = strings.Replace(src, "    instances: [payment, order]\n", "    instances: [payment, ghost, payment]\n", 1)
	src = strings.Replace(src, "        instances: [order, payment]\n", "        instance: order\n        instances: [order, payment]\n", 1)
	src = strings.Replace(src, "        compensation: Decline the payment and cancel the order\n", "        compensation: Decline the payment and cancel the order\n"+
		"      - when: Lost\n        event: Payments.PaymentDeclined\n        instances: [order, nobody]\n", 1)
	src = strings.Replace(src, "meta: #", "interruptions:\n  - when: The tab closes\n    event: OrderCancelled\n    instances: [order, nowhere]\n  - when: Everything stops\nmeta: #", 1)
	require.Contains(t, src, "shared: true")
	require.Contains(t, src, "[payment, ghost, payment]")
	one.plantFlow("fw-several", src)
	one.fsettled()

	// Each name marked by its own field (instances/<j>): ghost unknown,
	// the second payment repeated; the step row has no leading glyph for
	// them (they are drawn where they are).
	assert.Equal(t, "◇ payment, ✖ ghost, ✖ payment", one.laneText("s:CapturePayment", ".lane-instances"))
	assert.Equal(t, []string{"✖ ghost", "✖ payment"}, one.laneMarks("s:CapturePayment", ".lane-instances"))
	assert.False(t, eval[bool](one, `!![...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === "s:CapturePayment")?.querySelector(":scope > span[aria-label]")`), "no leading glyph: every problem is drawn inline")
	assert.Contains(t, one.laneAttr("s:CapturePayment"), "ghost (error: names no instance of the flow)")
	// The failure naming both: the list is marked (field instances).
	assert.Equal(t, "◇ ✖ order, order, payment", one.laneText(fk, ".lane-targets"))
	assert.Contains(t, one.laneAttr(fk), "(error: names its targets by both instance and instances, or a name twice)")
	assert.Equal(t, "◇ order, ✖ nobody", one.laneText("f:CapturePayment\x00Lost", ".lane-targets"))
	assert.Contains(t, one.laneAttr("f:CapturePayment\x00Lost"), "delivered to order, nobody (error: names no instance of the flow)")

	// Interruptions: their targets, marked by field on the flow; one
	// naming none goes to every instance.
	ints := eval[[]string](one, `[...document.querySelectorAll("#fw-interruptions li")].map(li => li.textContent)`)
	require.Len(t, ints, 2)
	assert.Equal(t, "interruption: The tab closes → ↯ OrderCancelled to ◇ order, ✖ nowhere", ints[0])
	assert.Equal(t, "interruption: Everything stops", ints[1])
	iAria := eval[[]string](one, `[...document.querySelectorAll("#fw-interruptions li")].map(li => li.getAttribute("aria-label"))`)
	assert.Contains(t, iAria[0], "delivers OrderCancelled to order, nowhere (error: names no instance of the flow)")

	// The shared instance says so, in text and label; order does not.
	inst := eval[[]string](one, `[...document.querySelectorAll("#fw-instances li")].map(li => (li.dataset.shared || "-") + "|" + li.textContent + "|" + li.getAttribute("aria-label"))`)
	require.Len(t, inst, 2)
	assert.True(t, strings.HasPrefix(inst[0], "-|◇ order: Order (starts in its initial state)|"), inst[0])
	assert.NotContains(t, inst[0], "shared")
	assert.Contains(t, inst[1], "true|◇ payment: Payments.Payment (starts in its initial state) shared|")
	assert.Contains(t, inst[1], "shared by every run")

	// The marks follow code and field: every validate problem at a
	// target field is drawn (no silent drop).
	assert.Equal(t, "", eval[string](one, `(() => {
		const f = dfPage.session.S.snap.doc.contexts.find(c => c.name === "Ordering").flows.find(x => x.name === "PlaceOrder");
		const st = f.steps.find(s => s.command === "CapturePayment");
		const id = String(st.meta.uri).split("#")[1];
		const ps = dfPage.session.S.snap.problems.filter(p => String(p.uri).split("#")[1] === id && /^(instances|failures\/\d+\/instances?)/.test(p.field || ""));
		return ps.length >= 4 ? "" : "only " + ps.map(p => p.code + "@" + p.field).join(",");
	})()`))
}

// The step and failure forms name instances: one field, comma-separated,
// in order; only what changed is sent; enter on a failure row edits it
// (flow failure edit) and the cursor follows it by its when. Every write
// replayed natively makes the same model; undo puts the bytes back.
func TestBrowser_FlowsTargetsForms(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-targets")
	before := one.files()
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	field := func(name string) string {
		return eval[string](one, fmt.Sprintf(`document.querySelector("dialog[open] [name=%s]")?.value ?? "(none)"`, name))
	}
	step := func(name string) string {
		f := one.files()[flowPath]
		i := strings.Index(f, "  - command: "+name+"\n")
		require.GreaterOrEqual(t, i, 0, "no step %s", name)
		j := strings.Index(f[i+1:], "  - command: ")
		if j < 0 {
			j = strings.Index(f[i+1:], "meta: #")
		}
		return f[i : i+1+j]
	}

	// A step on several instances: the field is prefilled in order; one
	// name is written instance:, several instances:.
	one.fTo("s:CapturePayment", true)
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	assert.Equal(t, "payment, order", field("instances"))
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "drives the flow's instances payment, order together")
	one.typeIn("instances", "order", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/CapturePayment", "--instances", "order"}), one.lastLine())
	assert.Contains(t, step("CapturePayment"), "    instance: order\n")
	assert.Equal(t, "s:CapturePayment", one.fw().Step)
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	assert.Equal(t, "order", field("instances"))
	one.typeIn("instances", " payment ,order, ", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/CapturePayment", "--instances", "payment,order"}), one.lastLine())
	assert.Contains(t, step("CapturePayment"), "    instances: [payment, order]\n")

	// Refused inline, nothing sent: a name twice; an aggregate and
	// instances both chosen. Untouched, the field sends nothing.
	n := one.actions()
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	one.typeIn("instances", "order, order", true)
	one.submit()
	assert.Contains(t, one.formError(), "named twice")
	one.typeIn("instances", "payment", true)
	one.pickIn("aggregate", "Order", "Order")
	one.submit()
	assert.Contains(t, one.formError(), "not both")
	one.escForm()
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	one.typeIn("actor", "Billing", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/CapturePayment", "--actor", "Billing"}), one.lastLine())
	assert.Contains(t, step("CapturePayment"), "    instances: [payment, order]\n", "kept")

	// A new step on several instances, then a failure path delivered to one.
	one.fTo("+s", true)
	one.keys("n")
	one.dialog("New step of Ordering.PlaceOrder")
	one.typeIn("command", "Refund", false)
	one.typeIn("instances", "order, payment", false)
	one.pickIn("event", "OrderCancel", "OrderCancelled")
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "add", "Ordering.PlaceOrder", "Refund", "--instances", "order,payment", "--event", "OrderCancelled"}), one.lastLine())
	assert.Equal(t, "s:Refund", one.fw().Step)
	assert.Equal(t, "◇ order, payment", one.laneText("s:Refund", ".lane-instances"))
	one.keys("F")
	one.dialog("New failure of Ordering.PlaceOrder/Refund")
	one.typeIn("when", "The refund bounces", false)
	one.typeIn("instances", "order", false)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "add", "Ordering.PlaceOrder/Refund", "--when", "The refund bounces", "--instances", "order"}), one.lastLine())
	assert.Contains(t, step("Refund"), "      - when: The refund bounces\n        instance: order\n")
	assert.Equal(t, "f:Refund\x00The refund bounces", one.fw().Step)

	// enter on a failure: its edit form, only what changed.
	fk := "f:CapturePayment\x00" + captureWhen
	one.fTo(fk, true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "` + captureWhen + `" of Ordering.PlaceOrder/CapturePayment`)
	assert.Equal(t, captureWhen, field("when"))
	assert.Equal(t, "order, payment", field("instances"))
	assert.Equal(t, "Decline the payment and cancel the order", field("compensation"))
	one.typeIn("instances", "payment", true)
	one.typeIn("compensation", "Decline it", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "edit", "Ordering.PlaceOrder/CapturePayment", captureWhen, "--instances", "payment", "--compensation", "Decline it"}), one.lastLine())
	assert.Equal(t, fk, one.fw().Step, "the cursor stays on the failure")
	assert.Contains(t, step("CapturePayment"), "        instance: payment\n        compensation: Decline it\n")
	// Its when: the cursor follows the failure by its new when.
	one.keys(kb.Enter)
	one.dialog(`Edit failure "` + captureWhen + `"`)
	one.typeIn("when", "Declined", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "edit", "Ordering.PlaceOrder/CapturePayment", captureWhen, "--when", "Declined"}), one.lastLine())
	assert.Equal(t, "f:CapturePayment\x00Declined", one.fw().Step)
	// Nothing changed: nothing sent.
	n = one.actions()
	one.keys(kb.Enter)
	one.dialog(`Edit failure "Declined"`)
	one.submitted()
	one.fsettled()
	assert.Equal(t, n, one.actions())
	assert.Equal(t, "Nothing changed", one.fw().Toast)
	// Emptied, the targets clear: the step's instances again.
	one.keys(kb.Enter)
	one.dialog(`Edit failure "Declined"`)
	one.typeIn("instances", "", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "edit", "Ordering.PlaceOrder/CapturePayment", "Declined", "--instances", ""}), one.lastLine())
	got := step("CapturePayment")
	assert.Contains(t, got, "      - when: Declined\n        event: Payments.PaymentDeclined\n        compensation: Decline it\n")
	assert.Equal(t, "", one.laneText("f:CapturePayment\x00Declined", ".lane-targets"))

	// The palette's and the toolbar's CLI form names the failure edit.
	assert.True(t, strings.HasPrefix(eval[string](one, `document.getElementById("fb-edit-failure")?.title || ""`), "domainforge flow failure edit Ordering.PlaceOrder/CapturePayment Declined"))

	// Every write, replayed natively, makes the same model.
	lines := one.writeLines()
	require.Len(t, lines, 8, "%q", lines)
	after := one.files()
	want := replayNative(t, s, "fw-targets", lines)
	gotExport := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, gotExport))
	for range len(lines) {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the original bytes")
	for range len(lines) {
		one.keys("U")
	}
	assert.Equal(t, after, one.files())
}

// The failure edit acts on what was shown: a failure changed or removed
// behind the open form is refused, nothing sent; held, one save is one
// write (a second submit while it is in flight is ignored), workspace keys
// pressed meanwhile are ignored and counted, and the result puts the
// cursor on the failure by its new when.
func TestBrowser_FlowsFailureEditStaleAndHeld(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-fail-edit")
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	fk := "f:CapturePayment\x00" + captureWhen

	// Changed behind the open form: refused.
	one.fTo(fk, true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "` + captureWhen + `"`)
	one.behind("flow", "failure", "edit", "Ordering.PlaceOrder/CapturePayment", captureWhen, "--instances", "order")
	one.ping()
	files, n := one.files(), one.actions()
	one.typeIn("compensation", "Mine", true)
	one.submit()
	assert.Contains(t, one.formError(), "targets changed since the form opened")
	one.escForm()
	one.fsettled()
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Equal(t, n, one.actions())

	// Removed behind the open form: gone.
	one.fTo(fk, true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "` + captureWhen + `"`)
	one.behind("flow", "failure", "rm", "Ordering.PlaceOrder/CapturePayment", captureWhen, "--yes")
	one.ping()
	files, n = one.files(), one.actions()
	one.typeIn("compensation", "Mine", true)
	one.submit()
	assert.Contains(t, one.formError(), "is gone")
	one.escForm()
	one.fsettled()
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, one.actions())

	// Held: two submits, keys pressed while the write is in flight.
	one.behind("flow", "failure", "add", "Ordering.PlaceOrder/CapturePayment", "--when", "Held", "--event", "Payments.PaymentDeclined", "--instances", "order,payment")
	one.ping()
	one.fTo("f:CapturePayment\x00Held", true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "Held"`)
	one.typeIn("when", "Held later", true)
	n = one.actions()
	ignored := one.fw().Ignored
	one.hold()
	one.rawClick(`dialog[open] button[type=submit]`)
	poll[bool](one, `window.__held.length > 0`, wait)
	one.rawClick(`dialog[open] button[type=submit]`)
	one.press(kb.Escape)
	poll[bool](one, `!document.querySelector("dialog[open]")`, wait)
	one.press("k", "k", kb.Enter)
	assert.False(t, one.dialogOpen(), "enter while the write is in flight opens nothing")
	assert.Greater(t, one.fw().Ignored, ignored, "the keys were ignored and counted")
	one.release()
	one.fsettled()
	assert.Equal(t, n+1, one.actions(), "one save, one write")
	assert.Equal(t, expectLine([]string{"flow", "failure", "edit", "Ordering.PlaceOrder/CapturePayment", "Held", "--when", "Held later"}), one.lastLine())
	assert.Equal(t, "f:CapturePayment\x00Held later", one.fw().Step, "the cursor follows the failure")
	assert.Contains(t, one.files()[flowPath], "      - when: Held later\n        event: Payments.PaymentDeclined\n        instances: [order, payment]\n")

	// A hand-written name the field cannot say back (a comma in it): an
	// edit that leaves the field untouched sends no --instances, so the
	// name stays as it is. A name with a quote goes quoted in the flag's
	// CSV value and comes back as typed.
	stepTargets := func() string {
		return eval[string](one, `(() => { const s = dfPage.session.S.snap.doc.contexts.find(c => c.name === "Ordering").flows.find(x => x.name === "PlaceOrder").steps.find(s => s.command === "CapturePayment"); return JSON.stringify([s.instance || "", s.instances || []]); })()`)
	}
	src := strings.Replace(one.files()[flowPath], "    instances: [payment, order]\n", "    instance: \"a, b\"\n", 1)
	require.Contains(t, src, `instance: "a, b"`)
	one.plantFlow("fw-fail-edit", src)
	one.fsettled()
	require.Equal(t, `["a, b",[]]`, stepTargets())
	one.fTo("s:CapturePayment", true)
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	assert.Equal(t, "a, b", eval[string](one, `document.querySelector("dialog[open] [name=instances]").value`))
	one.typeIn("actor", "Billing", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/CapturePayment", "--actor", "Billing"}), one.lastLine())
	assert.Equal(t, `["a, b",[]]`, stepTargets(), "kept as it was")
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/CapturePayment")
	one.typeIn("instances", `pay"ment, order`, true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/CapturePayment", "--instances", `"pay""ment",order`}), one.lastLine())
	assert.Equal(t, `["",["pay\"ment","order"]]`, stepTargets())
	assert.Equal(t, []string{`✖ pay"ment`}, one.laneMarks("s:CapturePayment", ".lane-instances"), "no such instance: marked")

	// A read-only tab refuses the edit at the gate.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "fw-fail-edit" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.flows()
	two.fkeys("3")
	two.fTo2Flow("Ordering.PlaceOrder")
	two.fkeys(kb.Enter)
	two.fTo("f:CapturePayment\x00Held later", true)
	two.keys(kb.Enter)
	assert.False(t, two.dialogOpen(), "read-only: no form")
}

// The run view: a step on several instances lists what its one event did
// to each; a failure path whose event went to several lists each
// delivery; the labels say it too.
func TestBrowser_FlowsRunSeveralInstances(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-run-several")
	one.flows()
	one.fkeys("3", kb.Enter)
	ten := `{"amount": {"amount": 10, "currency": "EUR"}}`
	runWith := func(paid string) *runState {
		one.keys("p")
		one.dialog("Run Ordering.PlaceOrder: payloads")
		labels := eval[[]string](one, `[...document.querySelectorAll("dialog[open] label")].map(l => l.textContent)`)
		assert.Contains(t, strings.Join(labels, "|"), "Object of order")
		assert.Contains(t, strings.Join(labels, "|"), "Object of payment")
		one.setText("o0", simObject)
		one.setText("o1", ten)
		one.setText("p1", paid)
		one.submitted()
		one.fsettled()
		run := one.fw().Run
		require.NotNil(t, run)
		return run
	}

	run := runWith(ten)
	assert.Equal(t, "done", run.End)
	assert.Equal(t, []string{"CapturePayment payment:fired,order:fired"}, run.Together)
	assert.Empty(t, run.Deliveries)
	detail := eval[string](one, `document.getElementById("fw-run-detail").textContent`)
	assert.Contains(t, detail, "step 2 CapturePayment — one event to each, all or none:")
	assert.Contains(t, detail, "✓ ◇ payment: Pending → Captured (↯ Ordering.PaymentReceived)")
	assert.Contains(t, detail, "✓ ◇ order: Placed → Paid")
	assert.Contains(t, one.laneAttr("s:CapturePayment"), "run: fired (payment fired: Pending → Captured; order fired: Placed → Paid)")

	nine := `{"amount": {"amount": 9, "currency": "EUR"}}`
	run = runWith(nine)
	assert.Equal(t, "failed", run.End)
	assert.Equal(t, []string{"CapturePayment payment:blocked,order:blocked"}, run.Together)
	assert.Equal(t, []string{"CapturePayment order:Cancelled,payment:Declined"}, run.Deliveries)
	detail = eval[string](one, `document.getElementById("fw-run-detail").textContent`)
	assert.Contains(t, detail, "its failure path's event went to:")
	assert.Contains(t, detail, "→ ◇ order: Placed → Cancelled (↯ Payments.PaymentDeclined)")
	assert.Contains(t, detail, "→ ◇ payment: Pending → Declined (↯ PaymentDeclined)")
	assert.Contains(t, detail, "the instance payment does not take", "the blocked one's note")
	assert.Contains(t, one.laneAttr("f:CapturePayment\x00"+captureWhen), "run: taken, its event delivered to order (Placed → Cancelled), payment (Pending → Declined)")
	nat, code := native(t, s.bin, s.env, nativeCheckout(t, s, "fw-run-several"), append(append([]string{}, run.Argv...), "--expect", "failed@CapturePayment", "--json")...)
	require.Equal(t, 0, code, nat)
	assert.Contains(t, nat, `"deliveries"`)

	// Held: the flow is left while a run is in flight; its reply, released
	// there, is never shown on the other flow; back, it shows.
	ok(t, one.run("flow add Ordering.Second --json"))
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	one.hold()
	one.press("x")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	one.press("3")
	poll[bool](one, `dfPage.flows.state.focus === "flows"`, wait)
	one.press("j")
	poll[bool](one, `dfPage.flows.state.flow === "Ordering.Second"`, wait)
	one.release()
	one.fsettled()
	one.fkeys(kb.Enter)
	require.Equal(t, "Ordering.Second", one.fw().Flow)
	assert.False(t, eval[bool](one, `!!document.getElementById("fw-run-detail")`), "no run detail on another flow")
	assert.Empty(t, one.fw().Run.Marks)
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	assert.True(t, eval[bool](one, `!!document.getElementById("fw-run-detail")`))
}

// The tla target's runs (how many runs the module interleaves) is a gen
// setting like any other: Generate's Settings tab shows it and sets it.
func TestBrowser_GenerateRunsSetting(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("gen-runs")
	one.generateWS()
	one.gkeys("1", ">", "k", "k") // tla: two before the last (docs, eval)
	one.click("#g-tab-4")
	one.genSettled()
	st := one.gen()
	require.Equal(t, "Settings", st.Tab)
	require.Equal(t, "tla", st.SetTarget)
	keys := map[string]string{}
	for _, r := range st.Settings {
		keys[r.Key] = r.Value
	}
	require.Contains(t, keys, "runs")
	assert.Equal(t, "1", keys["runs"])
	one.click(`#g-settings tr[data-key="runs"]`)
	one.genSettled()
	require.Equal(t, "runs", one.gen().SetKey)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.dialog("Set tla runs")
	one.fill(map[string]string{"value": "2"})
	one.closed()
	one.genSettled()
	assert.Equal(t, "domainforge gen set tla runs 2", one.lastLine())
	assert.Contains(t, one.files()["domainforge.yaml"], `runs: "2"`)
}

// Two failure paths of one step with one when (flow.duplicate_failure):
// enter and delete on the second name it by its number, guarded by the
// stamp it was shown with, so a change behind the view refuses the write.
func TestBrowser_FlowsDuplicateFailureByNumber(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-dup-fail")
	const path = "contexts/ordering/flows/place-order.yaml"
	dup := func() {
		src := one.files()[path]
		next := strings.Replace(src, "        compensation: Keep the order in Draft\n",
			"        compensation: Keep the order in Draft\n      - when: The order has no lines\n        compensation: Again\n", 1)
		require.NotEqual(t, src, next)
		one.plant("fw-dup-fail", path, []byte(next))
		one.ping()
	}
	dup()
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	fk := "f:PlaceOrder\x00The order has no lines#2"

	// Edit the second: named 2.
	one.fTo(fk, true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "The order has no lines"`)
	one.typeIn("compensation", "Second", true)
	one.submitted()
	one.fsettled()
	assert.Contains(t, one.lastLine(), "flow failure edit Ordering.PlaceOrder/PlaceOrder 2 --compensation Second")
	y := one.files()[path]
	assert.Contains(t, y, "compensation: Keep the order in Draft\n")
	assert.Contains(t, y, "compensation: Second\n")

	// Changed behind the view since it was shown: refused, nothing written.
	one.fTo(fk, true)
	one.keys(kb.Enter)
	one.dialog(`Edit failure "The order has no lines"`)
	one.plant("fw-dup-fail", path, []byte(strings.Replace(one.files()[path], "Keep the order in Draft", "Kept", 1)))
	files := one.files()
	one.typeIn("compensation", "Third", true)
	one.submit()
	poll[bool](one, `!!document.querySelector("dialog[open]")?.textContent.includes("changed since")`, wait)
	one.escForm()
	one.fsettled()
	assert.Equal(t, files, one.files(), "nothing written")

	// Delete the second: named 2.
	one.ping()
	one.fTo(fk, true)
	one.keys("d")
	one.dialog(`Delete failure "The order has no lines" of Ordering.PlaceOrder/PlaceOrder?`)
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.Contains(t, one.lastLine(), "flow failure rm Ordering.PlaceOrder/PlaceOrder 2 --yes")
	y = one.files()[path]
	assert.Contains(t, y, "compensation: Kept\n")
	assert.NotContains(t, y, "compensation: Second\n")
}
