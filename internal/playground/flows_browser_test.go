//go:build browser

package playground

// The Flows workspace (g f): the TUI's Flows workspace in the browser, by
// real keys and clicks on the checkout example. Every wait is a bounded
// poll; Flows' reads (the layout, Analysis, Source, the simulator) are in
// dfPage.busy and its settled.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/diagram"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// writeLines are the workspace's writes as the Log shows them (reads, a
// simulation, are entries of their own).
func (b tab) writeLines() []string {
	return eval[[]string](b, `[...document.querySelectorAll("#output .entry.action:not(.failed):not(.read) .cmdline")].map(e => e.textContent.slice(2))`)
}

// replayNative runs lines on a native copy of the checkout example and
// returns its export.
func replayNative(t *testing.T, s session, name string, lines []string) string {
	t.Helper()
	dir := filepath.Join(s.tmp, "native", name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	_, code := native(t, s.bin, s.env, dir, "init", name)
	require.Equal(t, 0, code)
	modelPath, err := filepath.Abs(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	_, code = native(t, s.bin, s.env, dir, "apply", "-f", modelPath)
	require.Equal(t, 0, code)
	for _, l := range lines {
		args, err := cliform.Split(l)
		require.NoError(t, err)
		out, code := native(t, s.bin, s.env, dir, args...)
		require.Equal(t, 0, code, "%s: %s", l, out)
	}
	want, _ := native(t, s.bin, s.env, dir, "export", "--json")
	return want
}

func TestBrowser_FlowsJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("flows")
	before := one.files()
	one.flows()

	// [1] every machine; [2] its states then transitions; [3] the flows.
	st := one.fw()
	assert.Equal(t, "Ordering.Order#lifecycle", st.Machine)
	assert.Equal(t, "s:Draft", st.Row, "a machine starts at its initial state")
	assert.Contains(t, st.Rows, "t:Placed:PaymentReceived:Paid")
	assert.Equal(t, []string{"Ordering.PlaceOrder", "+f"}, st.Flows)
	assert.Equal(t, "Diagram", st.Tab)
	assert.True(t, st.Layout, "the layout came from the bridge")
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "OrderPlaced")

	// A state through the shared editor (n on [2]'s add row).
	one.fkeys("2")
	one.fTo("+s", false)
	one.keys("n")
	one.dialog("New state of Ordering.Order#lifecycle")
	one.typeIn("name", "OnHold", false)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"machine", "state", "add", "Ordering.Order#lifecycle", "OnHold"}), one.lastLine())
	assert.Equal(t, "s:OnHold", one.fw().Row, "the cursor is on the new state")
	// a: a transition from it (From prefilled), an existing event.
	one.keys("a")
	one.dialog("New transition of Ordering.Order#lifecycle")
	assert.Equal(t, "OnHold", eval[string](one, `document.querySelector("dialog[open] [name=from]").value`))
	one.setField("to", "Placed")
	one.pickIn("on", "OrderPlac", "OrderPlaced")
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"machine", "transition", "add", "Ordering.Order#lifecycle", "OnHold", "Placed", "--event", "OrderPlaced"}), one.lastLine())
	assert.Equal(t, "t:OnHold:OrderPlaced:Placed", one.fw().Row)
	assert.Equal(t, []string{"OrderPlaced"}, one.fw().Recent)
	// T marks a state terminal; I/T through the shared editor.
	one.fTo("s:OnHold", false)
	one.keys("T")
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Order#lifecycle/OnHold", "--terminal"}), one.lastLine())
	one.keys("T")
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Order#lifecycle/OnHold", "--terminal=false"}), one.lastLine())

	// [3]: the flow's Swimlane; a step with pickers (no + create new,
	// (none) first), then a failure path.
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	st = one.fw()
	assert.Equal(t, "Swimlane", st.Tab)
	assert.Equal(t, "main", st.Focus)
	assert.Equal(t, []string{"s:PlaceOrder", "f:PlaceOrder\x00The order has no lines", "s:CapturePayment", "f:CapturePayment\x00The amount received is not the payment's amount", "s:MarkPaid", "f:MarkPaid\x00The amount does not match the order total", "+s"}, st.Steps)
	one.fTo("+s", true)
	one.keys("n")
	one.dialog("New step of Ordering.PlaceOrder")
	assert.Equal(t, "(none)", eval[string](one, `document.querySelector("dialog[open] [name=aggregate]").closest(".picker-wrap").querySelector("[role=option]").dataset.value`), "optional pickers lead with (none)")
	one.typeIn("command", "ShipOrder", false)
	one.typeIn("actor", "Warehouse", false)
	one.pickIn("aggregate", "Order", "Order")
	one.typeIn("event", "NoSuchEvent", true)
	assert.False(t, eval[bool](one, `!!document.querySelector("dialog[open] [data-create]")`), "no + create new row")
	one.pickIn("event", "OrderShipp", "OrderShipped")
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "add", "Ordering.PlaceOrder", "ShipOrder", "--actor", "Warehouse", "--aggregate", "Order", "--event", "OrderShipped"}), one.lastLine())
	assert.Equal(t, "s:ShipOrder", one.fw().Step)
	one.keys("F")
	one.dialog("New failure of Ordering.PlaceOrder/ShipOrder")
	one.typeIn("when", "The parcel is lost", false)
	one.typeIn("compensation", "Refund the order", false)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "add", "Ordering.PlaceOrder/ShipOrder", "--when", "The parcel is lost", "--compensation", "Refund the order"}), one.lastLine())
	assert.Equal(t, "f:ShipOrder\x00The parcel is lost", one.fw().Step)
	// enter edits the step with only what changed; e there is the
	// effects action's notice (a step is no transition).
	one.fTo("s:ShipOrder", true)
	one.keys("e")
	assert.False(t, one.dialogOpen(), "e never edits a step")
	assert.Contains(t, one.fw().Toast, "Select a transition")
	one.keys(kb.Enter)
	one.dialog("Edit step Ordering.PlaceOrder/ShipOrder")
	one.typeIn("policy", "When it ships, tell the customer", false)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "step", "edit", "Ordering.PlaceOrder/ShipOrder", "--policy", "When it ships, tell the customer"}), one.lastLine())
	// d on a failure removes it by its when text, after the confirm.
	one.fTo("f:PlaceOrder\x00The order has no lines", true)
	one.keys("d")
	one.dialog(`Delete failure "The order has no lines" of Ordering.PlaceOrder/PlaceOrder?`)
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "rm", "Ordering.PlaceOrder/PlaceOrder", "The order has no lines", "--yes"}), one.lastLine())
	assert.NotContains(t, one.fw().Steps, "f:PlaceOrder\x00The order has no lines")

	// n in [3]: flow add.
	one.fkeys("3")
	one.keys("n")
	one.dialog("New flow")
	one.typeIn("name", "ReturnOrder", false)
	one.submitted()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "add", "Ordering.ReturnOrder"}), one.lastLine())
	assert.Equal(t, "Ordering.ReturnOrder", one.fw().Flow)

	// Every write, line by line: the native CLI doing the same makes the
	// same model.
	lines := one.writeLines()
	require.Len(t, lines, 9, "%q", lines)
	after := one.files()
	want := replayNative(t, s, "flows", lines)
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
}

// The diagram drawn in the page is internal/diagram's layout (the TUI's),
// cell for cell, with the focus drawn as the TUI draws it.
func TestBrowser_FlowsDiagramIsTheTUILayout(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("diagram")
	one.flows()
	var mach model.DocMachine
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify(dfPage.session.doc().contexts.find(c => c.name === "Ordering").objects.find(o => o.name === "Order").machines[0])`)), &mach))
	g := diagram.Glyphs{Guard: "λ", Initial: "▸", Terminal: "◉", Ellipsis: "…"}
	drawn := func() []string {
		return eval[[]string](one, `[...document.querySelectorAll("#f-body .diagram .d-row")].map(r => r.textContent)`)
	}
	canvas := func(cv diagram.Canvas) []string {
		var out []string
		for _, row := range cv.Rows {
			var b strings.Builder
			for _, c := range row {
				b.WriteString(c.S)
			}
			out = append(out, b.String())
		}
		return out
	}
	// The cursor on each state in turn: the focused box heavy.
	for _, name := range []string{"Draft", "Placed", "Refunded"} {
		one.fkeys("2")
		one.fTo("s:"+name, false)
		want := diagram.Layout(&mach, g, textsafe.OneLine, name, "")
		assert.Equal(t, canvas(want.Canvas), drawn(), "focus on %s", name)
	}
	// enter on a transition: the main pane highlights it (heavy path).
	one.fTo("t:Placed:PaymentReceived:Paid", false)
	one.fkeys(kb.Enter)
	require.True(t, one.fw().OnTr)
	want := diagram.Layout(&mach, g, textsafe.OneLine, "Draft", "Placed:PaymentReceived:Paid")
	_ = want
	got := drawn()
	plain := diagram.Layout(&mach, g, textsafe.OneLine, "", "Placed:PaymentReceived:Paid")
	assert.Equal(t, canvas(plain.Canvas), got, "the transition's path heavy")
	// Accessible: the drawing is hidden, the states a labelled listbox.
	assert.Equal(t, "true", eval[string](one, `document.querySelector("#f-body .diagram").getAttribute("aria-hidden")`))
	assert.Equal(t, len(mach.States), eval[int](one, `document.querySelectorAll("#fw-diagram [role=option]").length`))
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-diagram [data-state=Placed]").getAttribute("aria-label")`), "on PaymentReceived to Paid if guarded")
	// A click on a box selects its state.
	one.click(`#fw-diagram [data-state=Shipped]`)
	assert.Equal(t, "s:Shipped", one.fw().Row)
	assert.Equal(t, "fw-diagram", eval[string](one, `document.activeElement.id`))
	assert.Equal(t, canvas(diagram.Layout(&mach, g, textsafe.OneLine, "Shipped", "").Canvas), drawn())
}
