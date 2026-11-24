//go:build browser

package playground

// The Flows workspace's simulator, its busy rule, stale targets, the
// navigation to and from Domain, the problems list's jump, the read-only
// tab, hostile text, a phone and accessibility.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// submitPayload sets the open dialog's textarea name and submits.
func (b tab) setText(name, text string) {
	b.t.Helper()
	raw, _ := json.Marshal(text)
	require.True(b.t, eval[bool](b, fmt.Sprintf(`(() => { const el = document.querySelector("dialog[open] [name=%s]"); el.value = %s; el.dispatchEvent(new Event("input", {bubbles: true})); return true })()`, name, raw)))
}

// simObject is an order with one line and its total: both guards on the
// way to Paid read it.
const simObject = `{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`

// The same event twice sends one payload per step (issue #47): a short
// payment is blocked, then the full one fires; natively the same.
func TestBrowser_FlowsSimulatorRepeatedEvent(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("simrep")
	one.flows()
	one.fkeys("2")
	one.fTo("s:Placed", false)
	one.keys("x")
	one.dialog("Next event in Placed")
	one.escForm()
	one.keys("E")
	one.dialog("Object payload of Ordering.Order#lifecycle")
	one.setText("object", simObject)
	one.submitted()
	one.fsettled()
	for _, amount := range []string{"5", "10"} {
		one.keys("n")
		one.dialog("Next event in Placed")
		one.pickIn("event", "PaymentRec", "PaymentReceived")
		one.setText("payload", `{"amount": {"amount": `+amount+`, "currency": "EUR"}}`)
		one.submitted()
		one.fsettled()
	}
	sim := one.fw().Sim
	require.NotNil(t, sim)
	assert.Equal(t, []string{"blocked", "fired"}, sim.Outcomes)
	assert.Equal(t, "Paid", sim.Final)
	var events []string
	for i, a := range sim.Argv {
		if a == "--event" && i+1 < len(sim.Argv) {
			events = append(events, sim.Argv[i+1])
		}
	}
	assert.Equal(t, []string{`PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}`, `PaymentReceived={"amount": {"amount": 10, "currency": "EUR"}}`}, events,
		"one --event per step, each with its own payload")
	nat, code := native(t, s.bin, s.env, nativeCheckout(t, s, "simrep"), append(sim.Argv, "--json")...)
	require.Equal(t, 0, code, nat)
	var env struct {
		Data struct {
			Final string `json:"final"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(nat), &env))
	assert.Equal(t, "Paid", env.Data.Final)
}

func TestBrowser_FlowsSimulator(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("sim")
	before := one.files()
	one.flows()
	one.fkeys("2")
	require.Equal(t, "s:Draft", one.fw().Row)

	// x from Draft: the next-event form over the events allowed there.
	one.keys("x")
	one.dialog("Next event in Draft")
	assert.Equal(t, []string{"OrderPlaced", "OrderCancelled"}, eval[[]string](one, `[...document.querySelectorAll("dialog[open] [role=option]")].map(e => e.dataset.value)`))
	one.submitted()
	one.fsettled()
	sim := one.fw().Sim
	require.NotNil(t, sim)
	assert.Equal(t, "Simulate", one.fw().Tab)
	// Draft:OrderPlaced:Placed's guard reads lines, which an empty object
	// does not set: blocked, the guard's error shown.
	assert.Equal(t, []string{"blocked"}, sim.Outcomes)
	assert.Equal(t, "Draft", sim.Now)
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "no such attribute(s): lines")

	// E with a line: the history runs again and the order is placed.
	one.keys("E")
	one.dialog("Object payload of Ordering.Order#lifecycle")
	one.setText("object", `{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	assert.Equal(t, []string{"fired"}, sim.Outcomes)
	assert.Equal(t, "Placed", sim.Now)

	// n: an event with a payload; the guard reads total, which the
	// object's payload does not set: blocked, the guard's error shown.
	one.keys("n")
	one.dialog("Next event in Placed")
	one.pickIn("event", "PaymentRec", "PaymentReceived")
	one.setText("payload", `{"amount": {"amount": 10, "currency": "EUR"}}`)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	assert.Equal(t, []string{"fired", "blocked"}, sim.Outcomes)
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "no such attribute(s): total")

	// E: the object's payload; the history runs again on it and fires.
	one.keys("E")
	one.dialog("Object payload of Ordering.Order#lifecycle")
	one.setText("object", simObject)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	assert.Equal(t, []string{"fired", "fired"}, sim.Outcomes)
	assert.Equal(t, "Paid", sim.Final)

	// The same argv natively gives the same steps.
	nat, code := native(t, s.bin, s.env, nativeCheckout(t, s, "sim"), append(sim.Argv, "--json")...)
	require.Equal(t, 0, code, nat)
	var env struct {
		Data struct {
			Final string `json:"final"`
			Steps []struct {
				Outcome string `json:"outcome"`
			} `json:"steps"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(nat), &env))
	assert.Equal(t, "Paid", env.Data.Final)
	assert.Len(t, env.Data.Steps, 2)

	// A payload that does not read: the run fails, the payload stays as it
	// was, the text is kept as a draft E opens again; the error shows.
	one.keys("E")
	one.dialog("Object payload")
	one.setText("object", `{`)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	assert.Equal(t, simObject, sim.Object, "the payload stays")
	assert.Equal(t, "{", sim.Draft)
	assert.NotEmpty(t, sim.Err)
	assert.Equal(t, []string{"fired", "fired"}, sim.Outcomes, "the last good result stays")
	one.keys("E")
	one.dialog("Object payload")
	assert.Equal(t, "{", eval[string](one, `document.querySelector("dialog[open] [name=object]").value`), "the draft reopens")
	one.escForm()

	// A failing event payload: the event just added is taken back.
	one.keys("n")
	one.dialog("Next event in Paid")
	one.setText("payload", `[1, 2`)
	one.submitted()
	one.fsettled()
	sim = one.fw().Sim
	assert.Len(t, sim.Events, 2, "the failed event is taken back")
	assert.NotEmpty(t, sim.Err)
	assert.Equal(t, "[1, 2", sim.EvDraft, "its payload is kept as a draft")
	one.keys("n")
	one.dialog("Next event in Paid")
	assert.Equal(t, "[1, 2", eval[string](one, `document.querySelector("dialog[open] [name=payload]").value`), "the next-event form offers it again")
	one.escForm()

	// backspace takes one back.
	one.fkeys(kb.Backspace)
	assert.Equal(t, []string{"OrderPlaced"}, one.fw().Sim.Events)
	assert.Equal(t, "Placed", one.fw().Sim.Now)

	// While a step is in flight its keys are ignored with a notice (no
	// queue); nothing runs after.
	one.keys("n")
	one.dialog("Next event in Placed")
	one.hold()
	one.rawClick(`dialog[open] button[type=submit]`)
	poll[bool](one, `dfPage.flows.state.sim.busy && !document.querySelector("dialog[open]")`, wait)
	one.press("n", kb.Backspace, "E", "x")
	assert.Contains(t, one.fw().Toast, "The simulation is running")
	assert.False(t, one.dialogOpen(), "no form opened")
	one.release()
	one.fsettled()
	assert.Len(t, one.fw().Sim.Events, 2, "the held keys did nothing")
	assert.False(t, one.dialogOpen())

	// One Log entry per simulation, its line the whole history; nothing
	// written, nothing on Last: or the undo stack.
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("#output .entry.read").length`))
	assert.Contains(t, eval[string](one, `document.querySelector("#output .entry.read .cmdline").textContent`), "machine simulate 'Ordering.Order#lifecycle' --from Draft")
	assert.Equal(t, before, one.files())
	assert.Equal(t, 0, one.state().Undo)
	// x restarts: a new simulation, a new Log entry; the object's payload kept.
	one.fkeys("2")
	one.fTo("s:Placed", false)
	one.keys("x")
	one.dialog("Next event in Placed")
	one.escForm()
	assert.Equal(t, simObject, one.fw().Sim.Object)
	assert.Empty(t, one.fw().Sim.Events)
}

// nativeCheckout is a native copy of the checkout example.
func nativeCheckout(t *testing.T, s session, name string) string {
	t.Helper()
	replayNative(t, s, name, nil)
	return s.tmp + "/native/" + name
}

func flowsCauses() []cause {
	status := func(one tab, msg string) {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: Object.assign({type: "status"}, `+msg+`)}); return true })()`)
		poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	}
	key := func(k string) func(tab) {
		return func(one tab) {
			one.press(k)
			poll[bool](one, `dfPage.domain.state.writing`, wait)
		}
	}
	cmd := func(line string) func(tab) {
		return func(one tab) {
			one.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
			poll[bool](one, `!!dfPage.running`, wait)
			one.rawClick(`#ws-tab-flows`)
			one.do(chromedp.Focus(chromedp.ID("l-fstates")))
		}
	}
	marked := func(one tab) { one.keys("T") }
	return []cause{
		{name: "own", writes: 1, start: key("T")},
		{name: "undo", writes: 1, prep: marked, start: key("u")},
		{name: "ping", start: func(one tab) { status(one, `{files: "changed"}`) }},
		{name: "lock", start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }},
		{name: "cmdwrite", start: cmd("term add Zed")},
		{name: "cmdread", start: cmd("validate")},
	}
}

func flowsTriggers() []trigger {
	return []trigger{
		{name: "mark", counted: true, input: func(one tab) { one.press("I") }},
		{name: "add", counted: true, input: func(one tab) { one.press("n") }},
		{name: "from", counted: true, input: func(one tab) { one.press("a") }},
		{name: "effects", counted: true, input: func(one tab) { one.press("e") }},
		{name: "remove", counted: true, input: func(one tab) { one.press("d") }},
		{name: "simulate", counted: true, input: func(one tab) { one.press("x") }},
		{name: "open", counted: true, input: func(one tab) { one.press("o") }},
		{name: "sources", counted: true, input: func(one tab) { one.press("w") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", "k", "k", "3") }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#l-fstates [data-key="s:Paid"]`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("fb-initial").disabled`), "write buttons are disabled")
			one.rawClick(`#fb-initial`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Initial"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "l") }},
	}
}

// Every way input reaches Flows while it is busy for each reason is
// ignored, counted, and has no effect afterwards.
func TestBrowser_FlowsBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for _, c := range flowsCauses() {
		one := s.tab(t, nil)
		one.checkout("fw-busy-" + c.name)
		one.flows()
		for _, tr := range flowsTriggers() {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.fkeys("2")
				one.fTo("s:Placed", false)
				if c.prep != nil {
					c.prep(one)
					one.fsettled()
				}
				require.Equal(t, "s:Placed", one.fw().Row)
				before := one.actions()
				one.hold()
				c.start(one)
				tr.input(one)
				st := one.fw()
				if tr.counted {
					assert.Greater(t, st.Ignored, 0)
					assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
				}
				assert.False(t, one.dialogOpen(), "nothing opened")
				one.release()
				one.fsettled()
				assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
				st = one.fw()
				assert.Equal(t, "s:Placed", st.Row, "the cursor did not move")
				assert.Equal(t, "states", st.Focus)
				assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`))
				assert.Nil(t, st.Sim, "no simulation started")
				assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
				one.fkeys("j")
				assert.Equal(t, "s:Paid", one.fw().Row, "idle again: keys work")
			})
		}
	}
}

// o opens the machine, state or transition in Domain's Lifecycle tab and
// esc comes back; Domain's f opens the object's machine in Flows (on the
// Lifecycle row) and esc goes back; an object without one opens its
// Lifecycle tab.
func TestBrowser_FlowsDomainRoundTrips(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("nav")
	one.flows()
	one.fkeys("2")
	one.fTo("t:Placed:PaymentReceived:Paid", false)
	one.keys("o")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", one.lc().Lc)
	assert.Equal(t, "d-lc", eval[string](one, `document.activeElement.id`))
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys(kb.Escape)
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`), "esc comes back")
	assert.Equal(t, "t:Placed:PaymentReceived:Paid", one.fw().Row)
	// o on the machine in [1].
	one.fkeys("1", "o")
	assert.Equal(t, "m:lifecycle", one.lc().Lc)

	// Domain's f: the Lifecycle row's state in Flows.
	one.lcTo("s:lifecycle/Shipped")
	one.keys("f")
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`))
	st := one.fw()
	assert.Equal(t, "Ordering.Order#lifecycle", st.Machine)
	assert.Equal(t, "s:Shipped", st.Row)
	assert.Equal(t, "states", st.Focus)
	one.keys(kb.Escape)
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`), "esc in a panel goes back")
	// An object without a machine: its Lifecycle tab, in Domain.
	one.lifecycleOf("Ordering", "Customer")
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys("f")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Contains(t, one.state().Toast, "No lifecycle yet")
	// h never leaves Flows.
	one.flows()
	one.fkeys("1", "h")
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`))
}

// The problems list's jump goes to Flows for a flow or machine problem:
// a step whose event no longer exists, marked in the Swimlane.
func TestBrowser_FlowsProblemsJump(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-problems")
	one.behind("rm", "Ordering.PaymentReceived", "--yes")
	one.ping()
	one.flows()
	one.fkeys("!")
	one.dialog("Problems")
	one.click(`dialog[open] li[data-code="flow.unknown_object"] button`)
	one.closed()
	one.fsettled()
	st := one.fw()
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Swimlane", st.Tab)
	assert.Equal(t, "Ordering.PlaceOrder", st.Flow)
	assert.Equal(t, "s:CapturePayment", st.Step)
	assert.True(t, eval[bool](one, `!!document.querySelector("#fw-lane [data-key='s:CapturePayment'] .err-t")`), "the broken event is marked")
	// From another workspace, esc goes back there.
	one.domain()
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("!")
	one.dialog("Problems")
	one.click(`dialog[open] li[data-code="flow.unknown_object"] button`)
	one.closed()
	one.fsettled()
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`))
	one.fkeys(kb.Escape, kb.Escape)
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
}

// An action acts on what was shown: a state removed (or a failure, or a
// step) behind the page while its form or confirm is open is refused and
// nothing is sent; a failure that cannot be told apart is refused.
func TestBrowser_FlowsStaleTargets(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-stale")
	one.flows()
	sent := func() int { return one.actions() }

	// The rename form of a state removed in another tab.
	one.fkeys("2")
	one.fTo("s:Shipped", false)
	one.keys("r")
	one.dialog("Rename state Ordering.Order#lifecycle/Shipped")
	one.behind("rm", "Ordering.Order#lifecycle/Shipped", "--kind", "state", "--yes")
	one.ping()
	files, n := one.files(), sent()
	one.typeIn("name", "Sent", true)
	one.submit()
	assert.Contains(t, one.formError(), "is gone")
	one.escForm()
	one.fsettled()
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Equal(t, n, sent())

	// A failure's confirm, the failure removed meanwhile.
	one.fkeys("3", kb.Enter)
	one.fTo("f:CapturePayment\x00"+captureWhen, true)
	one.keys("d")
	one.dialog(`Delete failure "` + captureWhen + `"`)
	one.behind("flow", "failure", "rm", "Ordering.PlaceOrder/CapturePayment", captureWhen, "--yes")
	one.ping()
	files, n = one.files(), sent()
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.Contains(t, one.fw().Toast, "is gone")
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, sent())

	// An all-digit when is removed by its text, never read as a number
	// (core would take "2" as the second failure if no text matched).
	one.behind("flow", "failure", "add", "Ordering.PlaceOrder/PlaceOrder", "--when", "2")
	one.ping()
	one.fTo("f:PlaceOrder\x002", true)
	one.keys("d")
	one.dialog(`Delete failure "2"`)
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"flow", "failure", "rm", "Ordering.PlaceOrder/PlaceOrder", "2", "--yes"}), one.lastLine())
	assert.Contains(t, one.fw().Steps, "f:PlaceOrder\x00The order has no lines", "the first failure stays")
	assert.NotContains(t, one.fw().Steps, "f:PlaceOrder\x002")
}

// A second tab is read-only: every Flows write is refused at the gate, the
// toolbar's write buttons are disabled; the simulator, a read, still runs.
func TestBrowser_FlowsReadOnly(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-ro")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "fw-ro" && !dfPage.writable`, wait)
	two.flows()
	files := two.files()
	two.fkeys("2")
	assert.True(t, eval[bool](two, `[...document.querySelectorAll("#f-toolbar button")].filter(b => ["new", "initial", "terminal", "rename", "delete", "from"].includes(b.dataset.action)).every(b => b.disabled)`))
	for _, k := range []string{"n", "a", "I", "d", "r"} {
		two.fkeys(k)
		assert.False(t, two.dialogOpen(), k)
		assert.Contains(t, two.fw().Toast, "Read-only", k)
	}
	two.keys("x")
	two.dialog("Next event in Draft")
	two.submitted()
	two.fsettled()
	assert.Equal(t, []string{"blocked"}, two.fw().Sim.Outcomes, "the simulator runs read-only (blocked: the guard reads lines, which no object payload sets)")
	// Run flow is a read too.
	two.fkeys("3", kb.Enter)
	two.keys("x")
	two.fsettled()
	require.NotNil(t, two.fw().Run)
	assert.Equal(t, "failed", two.fw().Run.End, "x on a flow runs read-only")
	assert.Equal(t, files, two.files())
}

// Model text is shown as text: a failure's when and a step's policy with
// markup and format characters reach the DOM escaped, never parsed.
func TestBrowser_FlowsHostileText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-hostile")
	one.behind("flow", "failure", "add", "Ordering.PlaceOrder/PlaceOrder", "--when", "<img src=x onerror=window.__pwned=1>\u202eevil", "--compensation", "<script>window.__pwned=1</script>")
	one.behind("flow", "add", "Ordering.Proto", "--description", "__proto__ <b>bold</b>")
	one.ping()
	one.flows()
	one.fkeys("3", kb.Enter)
	body := eval[string](one, `document.getElementById("f-body").textContent`)
	assert.Contains(t, body, "<img src=x onerror=window.__pwned=1>\\u202eevil")
	assert.Contains(t, body, "<script>window.__pwned=1</script>")
	assert.False(t, eval[bool](one, `!!document.querySelector("#f-body img, #f-body script, #f-body b") || !!window.__pwned`))
	one.fkeys("3")
	one.fTo2Flow("Ordering.Proto")
	one.fkeys(kb.Enter)
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "__proto__ <b>bold</b>")
	// The failure is removed by its exact text.
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	one.fTo("f:PlaceOrder\x00<img src=x onerror=window.__pwned=1>\u202eevil", true)
	one.keys("d")
	one.dialog("Delete failure")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.NotContains(t, one.fw().Steps, "f:PlaceOrder\x00<img src=x onerror=window.__pwned=1>\u202eevil")
	assert.False(t, eval[bool](one, `!!window.__pwned`))
}

// At phone width the workspace stacks without a horizontal page scroll;
// the diagram scrolls inside its own box. Accessibility basics: the
// panels are labelled listboxes, the diagram a focusable labelled listbox
// with an active state, every button at least 44 px.
func TestBrowser_FlowsPhoneAndA11y(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-phone")
	one.flows()
	for _, id := range []string{"l-fmachines", "l-fstates", "l-fflows"} {
		assert.Equal(t, "listbox", eval[string](one, `document.getElementById("`+id+`").getAttribute("role")`))
		assert.NotEmpty(t, eval[string](one, `document.getElementById("`+id+`").getAttribute("aria-labelledby")`))
	}
	one.fkeys("2", kb.Enter)
	assert.Equal(t, "fw-diagram", eval[string](one, `document.activeElement.id`), "enter focuses the diagram")
	assert.NotEmpty(t, eval[string](one, `document.getElementById("fw-diagram").getAttribute("aria-label")`))
	assert.True(t, eval[bool](one, `!!document.getElementById(document.getElementById("fw-diagram").getAttribute("aria-activedescendant"))`))
	one.fkeys("j")
	assert.Equal(t, "s:Placed", one.fw().Row, "j moves the diagram's state")
	assert.Equal(t, "Placed", eval[string](one, `document.getElementById(document.getElementById("fw-diagram").getAttribute("aria-activedescendant")).dataset.state`))
	small := eval[[]string](one, `[...document.querySelectorAll("#ws-flows button")].filter(b => b.offsetParent && (b.getBoundingClientRect().height < 44 || b.getBoundingClientRect().width < 44)).map(b => b.id || b.textContent)`)
	assert.Empty(t, small)
	for _, tab := range []string{"Table", "Swimlane", "Simulate", "Analysis", "Source"} {
		one.fkeys("]")
		assert.Equal(t, tab, one.fw().Tab)
	}
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "machines:")
	one.fkeys("[")
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "unreachable")

	one.do(chromedp.EmulateViewport(390, 844))
	one.fkeys("[", "[", "[", "[")
	assert.Equal(t, "Diagram", one.fw().Tab)
	assert.True(t, eval[bool](one, `document.documentElement.scrollWidth <= window.innerWidth`), "no horizontal page scroll")
	assert.True(t, eval[bool](one, `(() => { const d = document.querySelector("#f-body .d-scroll"); return d.scrollWidth > d.clientWidth })()`), "the diagram scrolls in its box")
	assert.True(t, strings.Contains(eval[string](one, `getComputedStyle(document.querySelector("#f-body .d-scroll")).overflowX`), "auto"))
}

// bigMachineDoc is an apply document with one object whose machine has n
// states in a chain (and a back edge from each), m flows of k steps.
func bigMachineDoc(n int) string {
	var st, tr []string
	for i := range n {
		init := ""
		if i == 0 {
			init = `, "initial": true`
		}
		st = append(st, fmt.Sprintf(`{"name": "S%d"%s}`, i, init))
		if i > 0 {
			tr = append(tr, fmt.Sprintf(`{"from": "S%d", "to": "S%d", "event": "Go"}`, i-1, i), fmt.Sprintf(`{"from": "S%d", "to": "S0", "event": "Back"}`, i))
		}
	}
	return `{"contexts": [{"name": "Big", "objects": [
		{"name": "Go", "kind": "event"}, {"name": "Back", "kind": "event"},
		{"name": "Thing", "kind": "aggregate", "fields": [{"name": "id", "type": "uuid", "identity": true}, {"name": "status", "type": "string"}],
		 "machines": [{"name": "lifecycle", "field": "status", "states": [` + strings.Join(st, ",") + `], "transitions": [` + strings.Join(tr, ",") + `]}]}]}]}`
}

// A long machine stays bounded: [2] and the Table draw a window of 100
// rows that follows the cursor; the diagram draws; one over the bridge's
// caps says to use the Table.
func TestBrowser_FlowsWindowing(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("fw-big")
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), bigMachineDoc(250)))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.flows()
	st := one.fw()
	require.Equal(t, "Big.Thing#lifecycle", st.Machine)
	require.Len(t, st.Rows, 250+1+498+1)
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#l-fstates [role=option]").length`), 100)
	assert.True(t, st.Layout, "250 states lay out")
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#f-body .d-row").length`), 400, "the drawing is a window of rows")
	one.fkeys("2", ">")
	assert.Equal(t, "+t", one.fw().Row)
	assert.True(t, eval[bool](one, `!!document.querySelector("#l-fstates [data-key='+t']")`), "the window follows the cursor")
	one.fkeys("<", "]")
	assert.Equal(t, "Table", one.fw().Tab)
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#fw-table tbody tr").length`), 100)

	// Over the caps: the diagram says so, the Table still lists it.
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), strings.Replace(bigMachineDoc(301), `"Big"`, `"Huge"`, 1)))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.flows()
	one.click(`#l-fmachines [data-ref="Huge.Thing#lifecycle"]`)
	one.fsettled()
	one.fkeys("[")
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "too large to draw")
}

// The Swimlane's and the simulator's verbs under the busy rule: ignored
// and counted, nothing opened, nothing run after.
func TestBrowser_FlowsBusyLaneAndSim(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-busy-lane")
	one.flows()
	ping := func(one tab) {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
		poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	}
	check := func(t *testing.T, one tab, keys ...string) {
		before := one.actions()
		one.hold()
		ping(one)
		one.press(keys...)
		st := one.fw()
		assert.Greater(t, st.Ignored, 0)
		assert.False(t, one.dialogOpen(), "nothing opened")
		one.release()
		one.fsettled()
		assert.Equal(t, before, one.actions(), "no write from the busy input")
		assert.False(t, one.dialogOpen())
	}
	one.fkeys("3", kb.Enter)
	one.fTo("s:CapturePayment", true)
	for _, k := range []string{"e", "F", "d", "n", "r", kb.Enter} {
		t.Run("lane-"+k, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			check(t, one, k)
			assert.Equal(t, "s:CapturePayment", one.fw().Step)
		})
	}
	// enter on a failure row (its edit form) is ignored too.
	one.fTo("f:CapturePayment\x00"+captureWhen, true)
	t.Run("lane-failure-enter", func(t *testing.T) {
		one := tab{t: t, ctx: one.ctx}
		check(t, one, kb.Enter)
		assert.Equal(t, "f:CapturePayment\x00"+captureWhen, one.fw().Step)
	})
	// The simulator, one event in.
	one.fkeys("2")
	one.fTo("s:Draft", false)
	one.keys("x")
	one.dialog("Next event in Draft")
	one.submitted()
	one.fsettled()
	for _, k := range []string{"n", kb.Backspace, "E", "x"} {
		t.Run("sim-"+k, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			check(t, one, k)
			assert.Equal(t, []string{"OrderPlaced"}, one.fw().Sim.Events, "the simulation did not move")
		})
	}
}

// Each state's option lies over its box: the rect of the box's corner
// glyphs (top left, bottom right) as drawn is inside the option's rect.
func TestBrowser_FlowsDiagramOptionsOverBoxes(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-overlay")
	one.flows()
	require.True(t, eval[bool](one, `document.fonts.ready.then(() => new Promise((r) => requestAnimationFrame(() => r(true))))`), "fonts settled")
	bad := eval[[]string](one, `(() => {
		const rows = [...document.querySelectorAll("#f-body .diagram .d-row")];
		// glyph is the client rect of the cell at column x of row y.
		const glyph = (x, y) => {
			const row = rows[y];
			const w = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
			let n = 0, node;
			while ((node = w.nextNode())) {
				const cps = Array.from(node.data);
				if (x < n + cps.length) {
					const off = cps.slice(0, x - n).join("").length;
					const r = document.createRange();
					r.setStart(node, off);
					r.setEnd(node, off + cps[x - n].length);
					return r.getBoundingClientRect();
				}
				n += cps.length;
			}
			return null;
		};
		const out = [];
		for (const li of document.querySelectorAll("#fw-diagram [role=option]")) {
			const o = li.getBoundingClientRect();
			const x = Number(li.dataset.x), y = Number(li.dataset.row);
			const w = Number(li.dataset.w), h = Number(li.dataset.h);
			for (const [cx, cy] of [[x, y], [x + w - 1, y + h - 1]]) {
				const g = glyph(cx, cy);
				const in1 = g && g.left >= o.left - 1 && g.right <= o.right + 1 && g.top >= o.top - 1 && g.bottom <= o.bottom + 1;
				if (!in1) out.push(li.dataset.state + " at " + cx + "," + cy + ": glyph " + (g ? [g.left, g.top, g.right, g.bottom].map(Math.round) : "none") + " option " + [o.left, o.top, o.right, o.bottom].map(Math.round));
			}
		}
		return out;
	})()`)
	assert.Empty(t, bad)
}

// Run flow (issue #47): x on a flow runs it end to end (one read), the
// Swimlane marks each step and says how it ended; p gives the payloads
// and runs again; the run's command line run natively ends the same way.
// While a run is in flight its keys are ignored (no queue), and only the
// latest reply installs.
func TestBrowser_FlowsRunFlow(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("runflow")
	one.flows()
	one.fkeys("3", kb.Enter)
	require.Equal(t, "Swimlane", one.fw().Tab)
	one.keys("x")
	one.fsettled()
	run := one.fw().Run
	require.NotNil(t, run)
	assert.Equal(t, "failed", run.End, "no lines given: the first step's guard errs")
	assert.Equal(t, 1, run.At)
	assert.Equal(t, []string{"✖", " "}, run.Marks)
	assert.Contains(t, eval[string](one, `document.getElementById("fw-run-end").textContent`), "Run: failed at step 1 (PlaceOrder)")
	assert.Contains(t, eval[string](one, `document.querySelector("#fw-lane .lane-failure").getAttribute("aria-label")`), "run: taken")

	one.keys("p")
	one.dialog("Run Ordering.PlaceOrder: payloads")
	ten := `{"amount": {"amount": 10, "currency": "EUR"}}`
	one.setText("o0", simObject)
	one.setText("o1", ten)
	one.setText("p1", ten)
	one.submitted()
	one.fsettled()
	run = one.fw().Run
	require.NotNil(t, run)
	assert.Equal(t, "done", run.End)
	assert.Equal(t, []string{"✓", "✓"}, run.Marks)
	assert.Equal(t, []string{"order Paid", "payment Captured"}, run.Final)
	assert.Equal(t, []string{"flow", "simulate", "Ordering.PlaceOrder", "--object", "order=" + simObject, "--object", "payment=" + ten,
		"--payload", "CapturePayment=" + ten}, run.Argv)
	nat, code := native(t, s.bin, s.env, nativeCheckout(t, s, "runflow"), append(append([]string{}, run.Argv...), "--expect", "done", "--json")...)
	require.Equal(t, 0, code, nat)
	assert.Contains(t, eval[string](one, `document.getElementById("output").textContent`), "domainforge flow simulate Ordering.PlaceOrder")

	// Held: a second x while the run is in flight is ignored, nothing
	// opens; released, the run's reply installs.
	one.hold()
	one.press("x")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	ignored := one.fw().Ignored
	one.press("x", "p")
	assert.False(t, one.dialogOpen(), "p waits while the run is in flight: ignored")
	assert.Equal(t, "The flow is running… (the key was ignored)", one.fw().Toast)
	one.release()
	one.fsettled()
	run = one.fw().Run
	assert.False(t, run.Busy)
	assert.Equal(t, "done", run.End)
	assert.GreaterOrEqual(t, one.fw().Ignored, ignored)

	// The step-by-step simulator is still x on a state.
	one.fkeys("2")
	one.fTo("s:Placed", false)
	one.keys("x")
	one.dialog("Next event in Placed")
	one.escForm()
}

// Run flow under writes, reloads and flow switches; and its argument caps.
func TestBrowser_FlowsRunFlowTiming(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("runtiming")
	ok(t, one.run("flow add Ordering.Second --json"))
	one.flows()
	one.fkeys("3", kb.Enter)

	// A reload queued while a run is in flight cancels it, and the run goes
	// again after it: the result is for the model as it is now.
	one.hold()
	one.press("x")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	eval[bool](one, `(() => { window.__orig({data: {type: "status", files: "changed"}}); return true })()`)
	one.release()
	// The cancelled run stays busy until its rerun lands, whether the
	// cancel won or the run finished first.
	poll[bool](one, `!dfPage.flows.state.run.busy && !!dfPage.flows.state.run.end`, wait)
	one.fsettled()
	run := one.fw().Run
	require.NotNil(t, run)
	assert.False(t, run.Busy)
	assert.Equal(t, "failed", run.End)
	assert.False(t, run.Stale, "run again after the reload")

	// The run finished before the cancel reached it (its reply is already
	// on its way when the reload queues): the reply installs nothing, for
	// the model before the reload, and the run goes again.
	one.hold()
	one.press("x")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	poll[bool](one, `window.__held.some((e) => e.data && e.data.id === dfPage.flows.state.run.reqId)`, wait)
	eval[bool](one, `(() => { window.__orig({data: {type: "status", files: "changed"}}); return true })()`)
	one.release()
	poll[bool](one, `!dfPage.flows.state.run.busy && !!dfPage.flows.state.run.end`, wait)
	one.fsettled()
	assert.False(t, one.fw().Run.Stale, "the reply before the reload is not kept: it ran again")

	// A write after the run: the marks stay, said to be stale.
	ok(t, one.run("req add --title Later --json"))
	one.flows()
	one.fsettled()
	assert.True(t, one.fw().Run.Stale)
	assert.True(t, eval[bool](one, `!!document.getElementById("fw-run-stale")`))

	// Another flow shown while a run is held: the reply is the first
	// flow's, never marked on the second; back on the first, it shows.
	one.hold()
	one.press("x")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	one.press("3", "j", kb.Enter) // the reply still held: a run is a read, so navigation goes on
	poll[bool](one, `dfPage.flows.state.flow === "Ordering.Second"`, wait)
	one.release()
	poll[bool](one, `!dfPage.flows.state.run.busy`, wait)
	one.fsettled()
	require.Equal(t, "Ordering.Second", one.fw().Flow)
	assert.False(t, eval[bool](one, `!!document.getElementById("fw-run-end")`), "no run line on another flow")
	assert.Empty(t, one.fw().Run.Marks)
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	assert.Equal(t, []string{"✖", " "}, one.fw().Run.Marks)

	// Caps: one payload over 64 KiB is refused in the form; payloads that
	// pass the bridge's 64 KiB in all are refused before sending.
	big := `{"note": "` + strings.Repeat("a", 66<<10) + `"}`
	one.keys("p")
	one.dialog("Run Ordering.PlaceOrder: payloads")
	one.setText("o0", big)
	one.do(chromedp.Click(`dialog[open] button[type=submit]`))
	poll[bool](one, `document.querySelector("dialog[open]")?.textContent.includes("over 64 KiB")`, wait)
	half := `{"note": "` + strings.Repeat("a", 40<<10) + `"}`
	one.setText("o0", half)
	one.setText("o1", half)
	one.submitted()
	one.fsettled()
	run = one.fw().Run
	require.NotEmpty(t, run.Err)
	assert.Contains(t, run.Err[0], "too long to send here")
}
