//go:build browser

package playground

// The Lifecycle tab's busy rule, stale targets, read-only tab, hostile text,
// the live check's latest-wins and cancel, and accessibility.

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lcCauses() []cause {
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
			one.rawClick(`#ws-tab-domain`)
			one.do(chromedp.Focus(chromedp.ID("d-lc")))
		}
	}
	marked := func(one tab) { one.keys("T") } // an undo entry
	return []cause{
		{name: "own", writes: 1, start: key("T")},
		{name: "undo", writes: 1, prep: marked, start: key("u")},
		{name: "redo", writes: 1, prep: func(one tab) { marked(one); one.keys("u") }, start: key("U")},
		{name: "ping", start: func(one tab) { status(one, `{files: "changed"}`) }},
		{name: "lock", start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }},
		{name: "cmdwrite", start: cmd("term add Zed")},
		{name: "cmdread", start: cmd("validate")},
	}
}

func lcTriggers() []trigger {
	return []trigger{
		{name: "mark", counted: true, input: func(one tab) { one.press("I") }},
		{name: "add", counted: true, input: func(one tab) { one.press("n") }},
		{name: "enter", counted: true, input: func(one tab) { one.press(kb.Enter) }},
		{name: "remove", counted: true, input: func(one tab) { one.press("d") }},
		{name: "rename", counted: true, input: func(one tab) { one.press("r") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", "k", "k") }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#d-lc [data-lc="s:lifecycle/Paid"]`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("tb-lc-initial").disabled`), "write buttons are disabled")
			one.rawClick(`#tb-lc-initial`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Initial"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "l") }},
	}
}

// Every way input reaches the Lifecycle tab while it is busy for each
// reason is ignored, counted, and has no effect afterwards.
func TestBrowser_LifecycleBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for _, c := range lcCauses() {
		one := s.tab(t, nil)
		one.checkout("lc-busy-" + c.name)
		one.lifecycleOf("Ordering", "Order")
		for _, tr := range lcTriggers() {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.do(chromedp.Focus(chromedp.ID("d-lc")))
				one.idle()
				one.lcTo("s:lifecycle/Placed")
				if c.prep != nil {
					c.prep(one)
				}
				require.Equal(t, "s:lifecycle/Placed", one.lc().Lc)
				before := one.actions()
				one.hold()
				c.start(one)
				tr.input(one)
				st := one.state()
				if tr.counted {
					assert.Greater(t, st.Ignored, 0)
					assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
				}
				assert.False(t, one.dialogOpen(), "nothing opened")
				one.release()
				one.idle()
				assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
				assert.Equal(t, "s:lifecycle/Placed", one.lc().Lc, "the cursor did not move")
				assert.Equal(t, "main", one.state().Focus)
				assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
				assert.False(t, one.dialogOpen())
				assert.NotContains(t, one.state().Toast, "input ignored", "the status clears when idle")
				one.keys("j")
				assert.Equal(t, "s:lifecycle/Paid", one.lc().Lc, "idle again: keys work")
			})
		}
	}
}

// An action acts on what was shown: removed in another tab while its form
// or confirm is open, it is refused and nothing is sent; renamed, it
// follows the identity. An event chosen from the list that no longer
// exists is refused rather than created.
func TestBrowser_LifecycleStaleTarget(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-stale")
	one.lifecycleOf("Ordering", "Order")
	sent := func() int { return one.actions() }

	// The rename form of a state removed meanwhile.
	one.lcTo("s:lifecycle/Shipped")
	one.keys("r")
	one.dialog("Rename state Ordering.Order#lifecycle/Shipped")
	one.behind("rm", "Ordering.Order#lifecycle/Shipped", "--kind", "state", "--yes")
	one.ping()
	files, n := one.files(), sent()
	one.typeIn("name", "Sent", true)
	one.submit()
	assert.Contains(t, one.formError(), "is gone")
	assert.Contains(t, one.state().Toast, "state Ordering.Order#lifecycle/Shipped is gone")
	one.escForm()
	one.idle()
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Equal(t, n, sent(), "nothing sent")

	// The remove confirm of a transition removed meanwhile.
	one.lcTo("t:lifecycle/Draft:OrderCancelled:Cancelled")
	one.keys("d")
	one.dialog("Remove transition Ordering.Order#lifecycle/Draft:OrderCancelled:Cancelled?")
	one.behind("rm", "Ordering.Order#lifecycle/Draft:OrderCancelled:Cancelled", "--kind", "transition", "--yes")
	one.ping()
	files, n = one.files(), sent()
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Contains(t, one.state().Toast, "is gone")
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, sent(), "no write was sent")

	// The guard editor of a transition whose From was renamed meanwhile:
	// the edit follows the identity.
	one.lcTo("t:lifecycle/Paid:OrderRefunded:Refunded")
	one.keys("c")
	one.dialog("Guard of Ordering.Order#lifecycle/Paid:OrderRefunded:Refunded")
	one.behind("rename", "Ordering.Order#lifecycle/Paid", "Settled", "--kind", "state")
	one.ping()
	one.typeIn("guard", "self.total.amount > 0", true)
	one.exprSettled()
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Settled:OrderRefunded:Refunded", "--guard", "self.total.amount > 0"}), one.lastLine())

	// An event picked from the list, removed meanwhile: refused, not
	// created behind the user's back.
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.setField("to", "Cancelled")
	one.typeIn("on", "OrderDeliv", false)
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.value === "OrderDelivered"`, wait)
	one.behind("object", "rm", "Ordering.OrderDelivered", "--yes")
	one.ping()
	n = sent()
	one.submit()
	assert.Contains(t, one.formError(), "event OrderDelivered does not exist")
	assert.Equal(t, n, sent())
	one.escForm()
	one.idle()
	assert.NotContains(t, one.rows("objects"), "OrderDelivered")
}

// A second tab on the project is read-only: the lifecycle shows and
// navigates, every verb is refused with the reason, the write buttons are
// disabled, and nothing opens.
func TestBrowser_LifecycleReadOnlyTab(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-shared")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "lc-shared" && !dfPage.writable`, wait)
	two.domain()
	two.lifecycleOf("Ordering", "Order")
	assert.True(t, eval[bool](two, `[...document.querySelectorAll("#d-toolbar button[data-action^=lc-]")].every(b => b.disabled)`), "every lifecycle write button is disabled")
	two.lcTo("s:lifecycle/Placed")
	for _, k := range []string{"n", "I", "T", "r", "d", kb.Enter} {
		two.keys(k)
		assert.Contains(t, two.state().Toast, "Read-only", k)
		assert.False(t, two.dialogOpen(), k)
	}
	two.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
	two.keys("c")
	assert.False(t, two.dialogOpen(), "no guard editor")
	two.keys("e")
	assert.Contains(t, two.state().Toast, "Read-only")
	assert.False(t, two.dialogOpen(), "no effects editor")
	two.keys("j")
	assert.Equal(t, "t:lifecycle/Paid:OrderShipped:Shipped", two.lc().Lc, "navigation works")
}

// Hostile text in a lifecycle (a guard and a description that look like
// markup, bidi and zero-width characters) is shown as text, escaped, in
// the rows and in the guard editor.
func TestBrowser_LifecycleHostileText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-hostile")
	one.behind("machine", "transition", "edit", "Ordering.Order#lifecycle/Draft:OrderPlaced:Placed", "--guard", "\"<img src=x onerror=window.__pwned=1>\" == \"\u202e\"")
	one.behind("machine", "edit", "Ordering.Order#lifecycle", "--description", "<b>bold</b>\u200b")
	one.ping()
	one.lifecycleOf("Ordering", "Order")
	assert.Zero(t, eval[int](one, `document.querySelectorAll("#d-body img, #d-body b").length`), "no markup")
	body := one.bodyText()
	assert.Contains(t, body, `<img src=x onerror=window.__pwned=1>`)
	assert.Contains(t, body, "\\u202e")
	assert.Contains(t, body, "\\u200b")
	one.lcTo("t:lifecycle/Draft:OrderPlaced:Placed")
	one.keys("c")
	one.dialog("Guard of Ordering.Order#lifecycle/Draft:OrderPlaced:Placed")
	one.exprSettled()
	assert.Zero(t, eval[int](one, `document.querySelectorAll("dialog[open] img").length`))
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] .expr-mirror").textContent`), "<img src=x")
	assert.True(t, eval[bool](one, `window.__pwned === undefined`))
	// A guard over the cap is refused by core, not lexed.
	assert.Equal(t, "too_large", eval[string](one, `dfPage.send("exprLex", {text: "x".repeat(5000), cursor: 0}).then(r => r.error || "")`))
	one.escForm()
}

// The live check: a burst of typing runs one check; with the replies held,
// a newer edit's check wins and the older result never shows; a reload
// starting (a write in another tab) cancels the check in flight, which then
// shows nothing.
func TestBrowser_LifecycleCheckLatestWins(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-check")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
	one.keys("c")
	one.dialog("Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	one.exprSettled()
	runs := one.exprs()[0].Runs
	one.typeIn("guard", "self.total.amount > 0 && true", true)
	one.exprSettled()
	assert.Equal(t, runs+1, one.exprs()[0].Runs, "a burst of keys runs one check")

	// Held: the first edit's check starts, a second edit's replaces it.
	one.hold()
	one.typeIn("guard", "self.nope", true)
	poll[bool](one, `dfPage.domain.exprStates[0].result === "checking…"`, wait)
	one.do(chromedp.KeyEvent(" == 1"))
	poll[bool](one, `dfPage.domain.exprStates[0].runs >= `+fmt.Sprint(runs+3), wait)
	one.release()
	one.exprSettled()
	st := one.exprs()[0]
	assert.Equal(t, "self.nope == 1", st.Text)
	assert.Equal(t, st.Seq, st.RanSeq, "the result shown is the latest edit's")
	assert.Contains(t, st.Result, "undefined field 'nope'")

	// A reload starting cancels the check in flight: nothing shows.
	one.hold()
	one.typeIn("guard", "self.total.amount > 1", true)
	poll[bool](one, `dfPage.domain.exprStates[0].result === "checking…"`, wait)
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	assert.Equal(t, "", one.exprs()[0].Result, "a cancelled check shows nothing")
	one.release()
	one.idle()
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "type-checks", "the reload checks it again")
	one.escForm()
}

// Accessibility: the rows are a labelled listbox of 44 px options whose
// aria-activedescendant follows the cursor; text contrast of 4.5:1 in
// light and dark, the guard editor's highlighting included; a phone has
// no horizontal scroll.
func TestBrowser_LifecycleAccessibility(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-a11y")
	one.lifecycleOf("Ordering", "Order")
	assert.Equal(t, "Lifecycle of Order", eval[string](one, `document.getElementById("d-lc").getAttribute("aria-label")`))
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("#d-lc [role=option], #d-toolbar button")].every(b => b.getBoundingClientRect().height >= 44)`), "44 px targets")
	one.keys("j")
	assert.Equal(t, "lc-1", eval[string](one, `document.getElementById("d-lc").getAttribute("aria-activedescendant")`))
	assert.Equal(t, "true", eval[string](one, `document.getElementById("lc-1").getAttribute("aria-selected")`))
	one.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
	for _, theme := range []string{"light", "dark"} {
		eval[bool](one, fmt.Sprintf(`(() => { document.documentElement.dataset.theme = %q; return true })()`, theme))
		for _, open := range []bool{false, true} {
			if open {
				one.keys("c")
				one.dialog("Guard of")
				one.exprSettled()
			}
			got := eval[string](one, contrast)
			var w struct {
				Ratio float64 `json:"ratio"`
				Where string  `json:"where"`
			}
			require.NoError(t, json.Unmarshal([]byte(got), &w))
			assert.GreaterOrEqual(t, w.Ratio, 4.5, "%s (form %v): %s", theme, open, w.Where)
			if open {
				assert.True(t, eval[bool](one, `[...document.querySelectorAll("dialog[open] input, dialog[open] select")].every(e => e.labels && e.labels.length)`), "labelled")
				one.escForm()
				one.idle()
			}
		}
	}
	one.do(chromedp.EmulateViewport(375, 800))
	one.idle()
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), 375)
}

// A second machine on an object that has one: the name field starts empty
// (lifecycle is taken) and is required; n on a machine row adds a state to
// it, r renames it, d removes it; a click, a toolbar button and a palette
// command act on the row shown; every step undoes back to the original
// bytes.
func TestBrowser_LifecycleMachinesAndClicks(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-machines")
	before := one.files()
	one.lifecycleOf("Ordering", "Order")

	// An idle click on a row puts the cursor there, the focus on the rows.
	one.click(`#d-lc [data-lc="s:lifecycle/Shipped"]`)
	assert.Equal(t, "s:lifecycle/Shipped", one.lc().Lc)
	assert.Equal(t, "main", one.state().Focus)
	assert.Equal(t, "d-lc", eval[string](one, `document.activeElement.id`))
	// A toolbar button acts on it.
	one.click(`#tb-lc-terminal`)
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Order#lifecycle/Shipped", "--terminal"}), one.lastLine())
	assert.Equal(t, "s:lifecycle/Shipped", one.lc().Lc)
	// A palette command too, with its CLI form for the row.
	one.do(chromedp.Focus(chromedp.ID("d-lc")))
	one.keys(":")
	one.dialog("Command palette")
	assert.Contains(t, eval[[]string](one, `[...document.querySelectorAll("#palette-list .cli")].map(e => e.title || e.textContent)`), expectLine([]string{"machine", "state", "edit", "Ordering.Order#lifecycle/Shipped", "--terminal=false"}), "the CLI form says what the command does now, as the Last: line shows it")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Terminal"))
	poll[bool](one, `document.querySelector("#palette-list [aria-selected=true]").textContent.includes("Terminal")`, wait)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.closed()
	one.idle()
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Order#lifecycle/Shipped", "--terminal=false"}), one.lastLine())

	// A second machine: the name is required, lifecycle being taken.
	one.lcTo("+m")
	one.keys("n")
	one.dialog("New lifecycle of Ordering.Order")
	assert.Equal(t, "", eval[string](one, `document.querySelector("dialog[open] [name=name]").value`))
	assert.Equal(t, "status", eval[string](one, `document.querySelector("dialog[open] [name=field]").value`))
	one.submit()
	assert.Contains(t, one.formError(), "give the machine a name")
	one.typeIn("name", "billing", false)
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "add", "Ordering.Order#billing", "--field", "status"}), one.lastLine())
	assert.Equal(t, "+s:billing", one.lc().Lc)
	one.lcTo("m:billing")
	one.keys("n")
	one.dialog("New state of Ordering.Order#billing")
	one.typeIn("name", "Open", false)
	one.submitted()
	assert.Equal(t, "s:billing/Open", one.lc().Lc)
	one.lcTo("m:billing")
	one.keys("r")
	one.dialog("Rename machine Ordering.Order#billing")
	one.typeIn("name", "payment", true)
	one.submitted()
	assert.Equal(t, expectLine([]string{"rename", "Ordering.Order#billing", "payment", "--kind", "machine"}), one.lastLine())
	assert.Equal(t, "m:payment", one.lc().Lc)
	one.keys("d")
	one.dialog("Remove machine Ordering.Order#payment?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "Removes 1 state with it.")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Equal(t, expectLine([]string{"rm", "Ordering.Order#payment", "--kind", "machine", "--yes"}), one.lastLine())
	assert.NotContains(t, one.lc().LcRows, "m:payment")

	n := one.state().Undo
	require.Equal(t, 6, n)
	for range n {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the original bytes")
}

// The verbs on a transition row while busy: c, e, d and n are ignored too.
func TestBrowser_LifecycleBusyOnTransition(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	causes := lcCauses()
	for _, c := range []cause{causes[3], causes[6]} { // ping, cmdread
		one := s.tab(t, nil)
		one.checkout("lc-tbusy-" + c.name)
		one.lifecycleOf("Ordering", "Order")
		for _, k := range []string{"c", "e", "d", "n"} {
			t.Run(c.name+"-"+k, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.do(chromedp.Focus(chromedp.ID("d-lc")))
				one.idle()
				one.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
				before := one.actions()
				one.hold()
				c.start(one)
				one.press(k)
				assert.Greater(t, one.state().Ignored, 0)
				assert.False(t, one.dialogOpen())
				one.release()
				one.idle()
				assert.False(t, one.dialogOpen(), "nothing opened afterwards")
				assert.Equal(t, before, one.actions())
				assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", one.lc().Lc)
			})
		}
	}
}

// The new-transition form's guard is checked for the event chosen: with
// none it reads no event; choosing PaymentReceived (an existing event, with
// --new-event harmless) makes event.amount type-check without touching the
// guard. The picker's and the completion's lists are 44 px, labelled
// options with contrast in both themes.
func TestBrowser_LifecycleEventRecheckAndLists(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lc-recheck")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Order#lifecycle")
	one.typeIn("guard", "event.amount == total", false)
	one.exprSettled()
	assert.NotContains(t, one.exprs()[0].Result, "type-checks", "no event chosen yet")
	runs := one.exprs()[0].Runs
	one.typeIn("on", "PaymentRec", false)
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.value === "PaymentReceived"`, wait)
	one.exprSettled()
	st := one.exprs()[0]
	assert.Equal(t, "event.amount == total", st.Text)
	assert.Greater(t, st.Runs, runs, "choosing the event checked the guard again")
	assert.Contains(t, st.Result, "type-checks")

	// The lists: the picker's (focused, open) and the completion's.
	for _, theme := range []string{"light", "dark"} {
		eval[bool](one, fmt.Sprintf(`(() => { document.documentElement.dataset.theme = %q; return true })()`, theme))
		for _, list := range []string{"on", "guard"} {
			if list == "on" {
				one.typeIn("on", "Order", true)
			} else {
				one.typeIn("guard", "self.to", true)
				one.exprSettled()
			}
			poll[bool](one, `[...document.querySelectorAll("dialog[open] [role=listbox]")].some(l => !l.hidden && l.querySelector("[role=option]"))`, wait)
			assert.True(t, eval[bool](one, `[...document.querySelectorAll("dialog[open] [role=option]")].filter(o => o.offsetParent).every(o => o.getBoundingClientRect().height >= 44)`), "44 px options")
			assert.True(t, eval[bool](one, `[...document.querySelectorAll("dialog[open] [role=listbox]")].every(l => l.getAttribute("aria-label"))`), "labelled lists")
			assert.True(t, eval[bool](one, `[...document.querySelectorAll("dialog[open] input, dialog[open] select")].every(e => e.labels && e.labels.length)`), "labelled fields")
			got := eval[string](one, contrast)
			var w struct {
				Ratio float64 `json:"ratio"`
				Where string  `json:"where"`
			}
			require.NoError(t, json.Unmarshal([]byte(got), &w))
			assert.GreaterOrEqual(t, w.Ratio, 4.5, "%s %s: %s", theme, list, w.Where)
		}
	}
	one.escForm()
}
