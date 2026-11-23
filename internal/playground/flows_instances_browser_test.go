//go:build browser

package playground

// The Swimlane on a flow's instances and interruptions (REQ-039, slice
// G1; read-only in the page): the instances above the steps with their
// start states, a step on an instance labelled with it, the interruptions
// under the steps, validate's marks by code and field, the step edit that
// keeps an instance, the flow delete's counts, hostile names and many
// interruptions.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markPaid is a step MarkPaid on the instance inst, appended after
// checkout's last step, with a failure path whose transition has a guard.
func markPaid(src, inst string) string {
	return strings.Replace(src, "meta: #", "  - command: MarkPaid\n    actor: Ordering\n    instance: "+inst+
		"\n    event: PaymentReceived\n    failures:\n      - when: The amount does not match the order total\n        event: OrderCancelled\nmeta: #", 1)
}

// withInstances is checkout's PlaceOrder flow with four more instances
// before its order and payment (one on an unknown object, one starting in
// an unknown state), PlaceOrder on the implicit Order (beside the declared
// ones: flow.bad_step), a step MarkPaid driving the instance old, a step
// Abandon on the instance fresh whose failure path is never taken
// (OrderCancelled leaves Draft unguarded), a step Ghost naming an instance
// the flow lacks, and two interruptions (one with white space around its
// when and an unknown event).
func withInstances(src string) string {
	src = strings.Replace(src, "\ninstances:\n", `
instances:
  - name: old
    aggregate: Order
    start: Placed
  - name: fresh
    aggregate: Order
  - name: ghost
    aggregate: Nope
  - name: lost
    aggregate: Order
    start: Nowhere
`, 1)
	src = strings.Replace(src, "    actor: Customer\n    instance: order\n", "    actor: Customer\n    aggregate: Order\n", 1)
	src = markPaid(src, "old")
	// Abandon comes before Ghost: a step whose instance does not resolve
	// settles nothing after it.
	src = strings.Replace(src, "  - command: CapturePayment\n", "  - command: Abandon\n    instance: fresh\n    event: OrderCancelled\n    failures:\n      - when: The order is gone\n"+
		"  - command: Ghost\n    instance: missing\n  - command: CapturePayment\n", 1)
	return strings.Replace(src, "meta: #", `interruptions:
  - when: The tab closes
    event: OrderCancelled
    compensation: What is left is listed as incomplete
  - when: " spaced "
    event: NoSuchEvent
meta: #`, 1)
}

func TestBrowser_FlowsInstancesAndInterruptions(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-inst")
	src := withInstances(one.files()[flowPath])
	require.Contains(t, src, "instance: old")
	one.plantFlow("fw-inst", src)
	// fmt gives the hand-written step its identity, so its marks show.
	one.behind("fmt")
	one.ping()
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	assert.Contains(t, eval[string](one, `document.querySelector("#l-fflows [data-ref='Ordering.PlaceOrder']").textContent`), "6 instances · 2 interruptions")
	one.fkeys(kb.Enter)
	require.Equal(t, "Swimlane", one.fw().Tab)
	// The rows the cursor moves over are the steps and failures only.
	assert.Equal(t, []string{"s:PlaceOrder", "f:PlaceOrder\x00The order has no lines", "s:Abandon", "f:Abandon\x00The order is gone", "s:Ghost",
		"s:CapturePayment", "f:CapturePayment\x00" + captureWhen, "s:MarkPaid", "f:MarkPaid\x00The amount does not match the order total", "+s"}, one.fw().Steps)

	text := func(css string) []string {
		return eval[[]string](one, fmt.Sprintf(`[...document.querySelectorAll(%q)].map(e => e.textContent)`, css))
	}
	ins := text("#fw-instances li")
	require.Len(t, ins, 6, "%q", ins)
	assert.Equal(t, "◇ old: Order (starts Placed)", ins[0])
	assert.Equal(t, "◇ fresh: Order (starts in its initial state)", ins[1])
	assert.Contains(t, ins[2], "ghost")
	assert.Contains(t, ins[3], "starts Nowhere")
	// Marks by code and field: the unknown aggregate on ghost, the unknown
	// start on lost; old and fresh are clean.
	marks := eval[[]string](one, `[...document.querySelectorAll("#fw-instances li")].map(li => [...li.querySelectorAll(".err-t, .warn-t")].map(e => e.className + ":" + e.textContent).join("|"))`)
	assert.Equal(t, "", marks[0])
	assert.Equal(t, "", marks[1])
	assert.Equal(t, "err-t:✖ Nope", marks[2])
	assert.Equal(t, "err-t:✖ starts Nowhere", marks[3])
	assert.Equal(t, "", marks[4])
	assert.Equal(t, "", marks[5])

	// MarkPaid is drawn on its instance; Ghost's instance is marked.
	mp := eval[string](one, `document.querySelector("#fw-lane [data-key='s:MarkPaid']").textContent`)
	assert.Contains(t, mp, "◇ old: Order (starts Placed)")
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-lane [data-key='s:MarkPaid']").getAttribute("aria-label")`), "drives instance old (Order, starts Placed)")
	assert.True(t, eval[bool](one, `!!document.querySelector("#fw-lane [data-key='s:Ghost'] .lane-instance .err-t")`), "the unknown instance is marked")
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-lane [data-key='s:Ghost']").getAttribute("aria-label")`), "which the flow does not declare")
	// PlaceOrder's implicit Order beside the declared ones (flow.bad_step,
	// a warning on its aggregate); its failure is reachable (its
	// transition's guard). Abandon's failure no guard can take
	// (flow.failure_unreachable): on the failure row.
	assert.True(t, eval[bool](one, `!!document.querySelector("#fw-lane [data-key='s:PlaceOrder'] .warn-t")`))
	assert.False(t, eval[bool](one, `!![...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === "f:PlaceOrder\u0000The order has no lines")?.querySelector(".unreachable")`), "Draft:OrderPlaced:Placed has a guard")
	assert.True(t, eval[bool](one, `!![...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === "f:Abandon\u0000The order is gone")?.querySelector(".unreachable")`))
	// Every failure row is marked exactly when validate warns
	// flow.failure_unreachable (field failures) at its step's URI.
	assert.Equal(t, "", eval[string](one, `(() => {
		const f = dfPage.session.S.snap.doc.contexts.find(c => c.name === "Ordering").flows.find(x => x.name === "PlaceOrder");
		const warned = new Set(dfPage.session.S.snap.problems.filter(p => p.code === "flow.failure_unreachable" && p.field === "failures").map(p => String(p.uri).split("#")[1]));
		const bad = [];
		for (const st of f.steps) for (const fl of st.failures || []) {
			const li = [...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === "f:" + st.command + "\u0000" + fl.when);
			if (!li) { bad.push("no row " + st.command); continue; }
			if (!!li.querySelector(".unreachable") !== warned.has(String(st.meta.uri).split("#")[1])) bad.push(st.command);
		}
		return bad.join(",");
	})()`))
	require.True(t, eval[bool](one, `[...document.querySelectorAll("#fw-lane li")].some(li => li.dataset.key === "f:MarkPaid\u0000The amount does not match the order total")`))
	assert.False(t, eval[bool](one, `!![...document.querySelectorAll("#fw-lane li")].find(li => li.dataset.key === "f:MarkPaid\u0000The amount does not match the order total")?.querySelector(".unreachable")`), "its transition has a guard")

	ints := text("#fw-interruptions li")
	require.Len(t, ints, 2, "%q", ints)
	assert.Equal(t, "interruption: The tab closes → ↯ OrderCancelled · What is left is listed as incomplete", ints[0])
	imarks := eval[string](one, `[...document.querySelectorAll("#fw-interruptions li")[1].querySelectorAll(".err-t, .warn-t")].map(e => e.className).join(" ")`)
	assert.Equal(t, "warn-t err-t", imarks, "the when's white space warns, the unknown event errs")

	// Marks follow code and field, not message text: messages rewritten
	// in the snapshot draw the same marks.
	before := eval[string](one, `document.getElementById("fw-lane").innerHTML + document.getElementById("fw-instances").innerHTML + document.getElementById("fw-interruptions").innerHTML`)
	eval[bool](one, `(() => { for (const p of dfPage.session.S.snap.problems) p.message = "rewritten"; return true })()`)
	one.fkeys("j", "k")
	after := eval[string](one, `document.getElementById("fw-lane").innerHTML + document.getElementById("fw-instances").innerHTML + document.getElementById("fw-interruptions").innerHTML`)
	assert.Equal(t, strings.Count(before, "err-t"), strings.Count(after, "err-t"))
	assert.Equal(t, strings.Count(before, "warn-t"), strings.Count(after, "warn-t"))
	one.ping()

	// enter on MarkPaid changing only the actor sends no --aggregate: the
	// step keeps its instance. The form says what an aggregate would do.
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	one.fTo("s:MarkPaid", true)
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/MarkPaid")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "drives the flow's instance old")
	one.typeIn("actor", "Billing", true)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/MarkPaid", "--actor", "Billing"}), one.lastLine())
	got := one.files()[flowPath]
	assert.Contains(t, got, "    actor: Billing\n")
	assert.Contains(t, got, "    instance: old\n")
	assert.NotContains(t, one.lastLine(), "--aggregate")
	assert.Equal(t, "s:MarkPaid", one.fw().Step, "the cursor stays on the step")

	// d on the flow counts what goes with it from the snapshot: its
	// failure paths, instances and interruptions (values rm does not list).
	one.fkeys("3")
	one.keys("d")
	one.dialog("Delete flow Ordering.PlaceOrder?")
	dlg := eval[string](one, `document.querySelector("dialog[open]").textContent`)
	assert.Contains(t, dlg, "6 instances")
	assert.Contains(t, dlg, "2 interruptions")
	assert.Contains(t, dlg, "4 failure paths")
	files := one.files()
	one.click(`dialog[open] [data-action=cancel]`)
	one.closed()
	assert.Equal(t, files, one.files(), "kept")
}

// Hostile instance names and texts (markup, newlines, a prototype key)
// reach the page only as text, and many interruptions and instances are
// bounded: the first 50 drawn, then how many more.
func TestBrowser_FlowsInstancesHostileAndMany(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-inst-h")
	src := one.files()[flowPath]
	var b strings.Builder
	b.WriteString("\ninstances:\n")
	b.WriteString("  - name: \"<img src=x onerror=window.__pwned=1>\\nnext\"\n    aggregate: \"<b>Order</b>\"\n    start: \"<script>window.__pwned=1</script>\"\n")
	b.WriteString("  - name: __proto__\n    aggregate: Order\n")
	b.WriteString("  - name: constructor\n    aggregate: Order\n    start: Placed\n")
	for i := range 60 {
		fmt.Fprintf(&b, "  - name: i%d\n    aggregate: Order\n", i)
	}
	src = strings.Replace(src, "\ninstances:\n", b.String(), 1)
	src = markPaid(src, "constructor")
	src = strings.Replace(src, "  - command: CapturePayment\n", "  - command: Proto\n    instance: __proto__\n  - command: Hasown\n    instance: hasOwnProperty\n  - command: CapturePayment\n", 1)
	var x strings.Builder
	x.WriteString("interruptions:\n  - when: \"<img src=x onerror=window.__pwned=1>\\n\\u202eevil\"\n    compensation: \"<script>window.__pwned=1</script>\"\n")
	for i := range 119 {
		fmt.Fprintf(&x, "  - when: Interruption %d\n", i)
	}
	src = strings.Replace(src, "meta: #", x.String()+"meta: #", 1)
	one.plantFlow("fw-inst-h", src)
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	assert.Contains(t, eval[string](one, `document.querySelector("#l-fflows [data-ref='Ordering.PlaceOrder']").textContent`), "65 instances · 120 interruptions")
	one.fkeys(kb.Enter)
	body := eval[string](one, `document.getElementById("f-body").textContent`)
	assert.Contains(t, body, `◇ <img src=x onerror=window.__pwned=1>\nnext: `)
	assert.Contains(t, body, "<b>Order</b>")
	assert.Contains(t, body, "starts <script>window.__pwned=1</script>")
	assert.Contains(t, body, "interruption: <img src=x onerror=window.__pwned=1>\\n\\u202eevil")
	assert.Contains(t, body, "<script>window.__pwned=1</script>")
	assert.False(t, eval[bool](one, `!!document.querySelector("#f-body img, #f-body script, #f-body b") || !!window.__pwned`))
	// Prototype keys are names like any other: __proto__ and constructor
	// resolve to their instances, hasOwnProperty to none.
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-lane [data-key='s:Proto']").textContent`), "◇ __proto__: Order (starts in its initial state)")
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-lane [data-key='s:MarkPaid']").textContent`), "◇ constructor: Order (starts Placed)")
	hasOwn := eval[string](one, `document.querySelector("#fw-lane [data-key='s:Hasown']").textContent`)
	assert.Contains(t, hasOwn, "◇ hasOwnProperty")
	assert.NotContains(t, hasOwn, "starts")
	// Bounded: 50 of each drawn, then the rest counted.
	assert.Equal(t, 51, eval[int](one, `document.querySelectorAll("#fw-instances li").length`))
	assert.Equal(t, "and 15 more", eval[string](one, `[...document.querySelectorAll("#fw-instances li")].pop().textContent`))
	assert.Equal(t, 51, eval[int](one, `document.querySelectorAll("#fw-interruptions li").length`))
	assert.Equal(t, "and 70 more", eval[string](one, `[...document.querySelectorAll("#fw-interruptions li")].pop().textContent`))
	// The lane still moves and the verbs still name the step.
	one.fTo("s:Proto", true)
	assert.Equal(t, "Ordering.PlaceOrder/Proto", one.fw().Ref)
}
