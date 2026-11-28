//go:build browser

package playground

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rules-trace.js's conversion from a trace's code point spans to UTF-16
// offsets, astral characters included (one code point, two units), and
// its clamps; valueText's null against an absent value.
func TestBrowser_RulesTraceSpans(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	bad := eval[string](one, `(async () => {
		const m = await import(new URL("rules-trace.js", location.href).href);
		const bad = [];
		const eq = (name, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push(name + ": " + JSON.stringify(got) + ", want " + JSON.stringify(want)); };
		eq("offsets", m.u16Offsets("a😀b"), [0, 1, 3, 4]);
		eq("ascii", m.spanU16("abc", 1, 2), [1, 2]);
		eq("after astral", m.spanU16("😀ab", 1, 3), [2, 4]);
		eq("the astral itself", m.spanU16("😀ab", 0, 1), [0, 2]);
		const src = 'status == "😀" || status == "x"';
		const [a, b] = m.spanU16(src, 17, 30);
		eq("span", [a, b], [18, 31]);
		eq("slice", src.slice(a, b), 'status == "x"');
		eq("two astrals", m.spanU16("𝔸𝔹c", 2, 3), [4, 5]);
		eq("past the end", m.spanU16("😀", 0, 5), [0, 2]);
		eq("end before start", m.spanU16("abc", 2, 1), [2, 2]);
		eq("negative", m.spanU16("abc", -3, 1), [0, 1]);
		eq("not integers", m.spanU16("abc", "1", 2.5), [0, 0]);
		eq("empty", m.spanU16("", 0, 3), [0, 0]);
		eq("null value", m.valueText({ state: "value", value: null }), "null");
		eq("no value", m.valueText({ state: "value" }), "");
		eq("skipped", m.valueText({ state: "skipped" }), "skipped");
		eq("error", m.valueText({ state: "error", error: "no such key" }), "error: no such key");
		eq("cut", m.valueText({ state: "value", value: "[1,… (truncated: over 256 bytes)", truncated: true }), "[1,… (truncated: over 256 bytes)");
		const ns = [{ id: 1, parent: 0, decided: true }, { id: 2, parent: 1, decided: true }, { id: 3, parent: 1, decided: false }, { id: 4, parent: 3, decided: false }];
		eq("default node", m.defaultNode(ns), 2);
		eq("visible", m.visibleNodes(ns, new Set()).length, 4);
		eq("folded", m.visibleNodes(ns, new Set([1])).length, 1);
		eq("decided only", m.visibleNodes(ns, new Set(), true).map((n) => n.id), [1, 2]);
		return bad.length + (bad.length ? ": " + bad.join("; ") : "");
	})()`)
	assert.Equal(t, "0", bad)
}

// whyBox is the trace's text in the Advanced box.
func (b tab) whyBox() string {
	return eval[string](b, `(document.getElementById("rw-why") || {}).textContent || ""`)
}

// marked is the text a trace's source view marks (the mark is split where
// the lexer's roles change).
func (b tab) marked(id string) string {
	return eval[string](b, `[...document.querySelectorAll("#`+id+` mark")].map((m) => m.textContent).join("")`)
}

// x (Why?) on a failing case: the why, the nodes, the decided ones marked
// and the span highlighted; a node selected, folded and unfolded. Held:
// a reselected case, a reselected rule and a write while it runs never
// attach it elsewhere (it lands on its own case, or is dropped), and x
// while busy is ignored and counted.
func TestBrowser_RulesWhy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-why")
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	one.rTab("Tests")
	one.toCase(1)
	logged := one.entries()
	one.rkeys("x")
	st := one.rw()
	require.NotNil(t, st.Why)
	w := st.Why
	assert.True(t, w.Shown)
	assert.False(t, w.Running)
	assert.Equal(t, "total too low", w.Case)
	assert.Equal(t, "fail", w.Result)
	require.NotEmpty(t, w.Why)
	assert.Contains(t, w.Why[0], "is false")
	assert.Equal(t, 5, w.Nodes)
	assert.Equal(t, 5, w.Rows)
	assert.Positive(t, w.Decided)
	assert.Equal(t, "total.amount", w.Sel, "the first decided leaf")
	assert.Equal(t, "total.amount", w.Mark)
	assert.Equal(t, "total.amount", one.marked("rw-why-src"))
	assert.Contains(t, eval[string](one, `document.getElementById("rw-why-lines").textContent`), "is false")
	assert.Equal(t, 5, eval[int](one, `document.querySelectorAll("#rw-why-tree [role=treeitem]").length`))
	assert.Equal(t, "1 2 2 3 4", eval[string](one, `[...document.querySelectorAll("#rw-why-tree [role=treeitem]")].map((li) => li.getAttribute("aria-level")).join(" ")`))
	assert.Equal(t, w.Decided, eval[int](one, `document.querySelectorAll("#rw-why-tree .t-decided").length`))
	assert.Contains(t, eval[string](one, `document.getElementById("rw-why-n-1").getAttribute("aria-label")`), "decided")
	assert.Equal(t, logged+1, one.entries(), "one Log entry: the read")

	// A node selected: its span is marked.
	one.click("#rw-why-n-1")
	one.rsettled()
	assert.Equal(t, "total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()", one.rw().Why.Mark)
	// Folded: its subtree hides; unfolded with Expand all.
	one.click("#rw-why-f-3")
	one.rsettled()
	assert.Equal(t, 3, one.rw().Why.Rows)
	assert.Equal(t, "false", eval[string](one, `document.querySelector("#rw-why-tree [data-id='3']").getAttribute("aria-expanded")`))
	one.click("#rw-why-all")
	one.rsettled()
	assert.Equal(t, 5, one.rw().Why.Rows)
	assert.Equal(t, 0, one.rw().Why.Folded)
	assert.Nil(t, one.rw().Run, "x traces the case alone: no rule run")
	// The toolbar's CLI form of x: the case alone.
	assert.Equal(t, "domainforge rule test R-001 --payload PAYLOAD --trace", eval[string](one, `document.getElementById("rb-why").title`))

	// x only where the case is shown and selected (the Tests tab, its
	// cursor): from [2], or on another tab, it says so and reads nothing.
	before := one.entries()
	one.rkeys("2", "x")
	assert.Contains(t, one.rw().Toast, "x works on a case")
	one.rTab("Expression")
	one.rkeys("x")
	assert.Contains(t, one.rw().Toast, "x works on a case")
	assert.Equal(t, before, one.entries(), "no read")
	assert.Equal(t, "Expression", one.rw().Tab, "the tab did not change")
	require.NotNil(t, one.rw().Why)
	assert.False(t, one.rw().Why.Running)
	one.rTab("Tests")

	// Held, the case reselected: the trace lands on the case it was asked
	// for, never on the one now under the cursor.
	one.toCase(1)
	one.hold()
	one.press("x")
	poll[bool](one, `!!dfPage.rules.state.why && dfPage.rules.state.why.running`, wait)
	one.press("k")
	assert.Equal(t, 0, one.rw().CaseCur, "a read never holds input")
	one.release()
	one.rsettled()
	st = one.rw()
	require.NotNil(t, st.Why)
	assert.True(t, st.Why.Shown)
	assert.Equal(t, "total too low", st.Why.Case)
	assert.Equal(t, 0, st.CaseCur)
	assert.Contains(t, one.whyBox(), "total too low")
	assert.NotContains(t, one.whyBox(), "lines add up")

	// Held, the rule reselected: nothing shows on R-002; back on R-001 it
	// is there.
	one.toCase(1)
	one.hold()
	one.press("x")
	poll[bool](one, `!!dfPage.rules.state.why && dfPage.rules.state.why.running`, wait)
	one.press("2", "j")
	one.release()
	one.rsettled()
	st = one.rw()
	assert.Equal(t, "R-002", st.Rule)
	require.NotNil(t, st.Why)
	assert.False(t, st.Why.Shown, "not on another rule")
	one.rTab("Tests")
	assert.Empty(t, one.whyBox())
	one.toRule("R-001")
	one.rTab("Tests")
	st = one.rw()
	require.NotNil(t, st.Why)
	assert.True(t, st.Why.Shown)
	assert.Equal(t, "total too low", st.Why.Case)

	// Held, a write behind it: the trace ran on the files before the
	// write, so it is dropped, never drawn on the new version.
	one.toCase(1)
	one.hold()
	one.press("x")
	poll[bool](one, `!!dfPage.rules.state.why && dfPage.rules.state.why.running`, wait)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "rule case edit R-001 'total too low' --name 'too low'"), chromedp.Click(chromedp.ID("run")))
	one.release()
	one.rsettled()
	one.rules()
	st = one.rw()
	assert.True(t, st.Why == nil || !st.Why.Shown, "dropped: %+v", st.Why)
	assert.Empty(t, one.whyBox())
	assert.Equal(t, []string{"lines add up", "too low"}, one.cases("R-001"))
	// x again traces the new version.
	one.rTab("Tests")
	one.toCase(1)
	one.rkeys("x")
	require.NotNil(t, one.rw().Why)
	assert.True(t, one.rw().Why.Shown)
	assert.Equal(t, "too low", one.rw().Why.Case)

	// Busy (a write held): x is ignored and counted, and reads nothing.
	n := one.entries()
	one.hold()
	eval[bool](one, `(() => { dfPage.session.write(["object", "edit", "Ordering.Order", "--description", "held"]); return true })()`)
	poll[bool](one, `dfPage.session.S.writing`, wait)
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.press("x")
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	assert.False(t, one.rw().Why.Running, "no new trace")
	one.release()
	one.rsettled()
	assert.True(t, one.rw().Why == nil || !one.rw().Why.Shown, "the write moved the stamp")
	assert.Equal(t, n+1, one.entries(), "only the write's entry")
}

// Spans count code points: past an astral character the mark is still
// the node's text. Hostile text (markup, a format character) in a case's
// name and a value is shown as text, escaped as every row escapes it.
func TestBrowser_RulesWhyAstralAndHostile(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-why-astral")
	ok(t, one.run(`rule add Ordering.Order --expression 'status == "😀" || status == "x"'`))
	ok(t, one.run(`rule case add R-003 --payload '{"status":"draft"}' --expect fail --name astral`))
	ok(t, one.run(`rule case add R-003 --payload '{"status":"<img src=x onerror=alert(1)>\u202e"}' --expect fail --name '<b>bold</b>'`))
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-003")
	one.rTab("Tests")
	one.toCase(0)
	one.rkeys("x")
	w := one.rw().Why
	require.NotNil(t, w)
	require.True(t, w.Shown)
	assert.Equal(t, 5, w.Nodes, "the two literals are left out")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#rw-why-n-4, #rw-why-n-7").length`), "no literal node is drawn")
	one.click("#rw-why-n-5")
	one.rsettled()
	assert.Equal(t, `status == "x"`, one.rw().Why.Sel)
	assert.Equal(t, `status == "x"`, one.rw().Why.Mark)
	assert.Equal(t, `status == "x"`, one.marked("rw-why-src"))
	one.click("#rw-why-n-6")
	one.rsettled()
	assert.Equal(t, `status`, one.rw().Why.Sel)
	assert.Equal(t, `status`, one.marked("rw-why-src"), "the second status, past the astral character")

	// The hostile case: shown as text.
	one.toCase(1)
	one.rkeys("x")
	w = one.rw().Why
	require.NotNil(t, w)
	require.True(t, w.Shown)
	assert.Equal(t, "<b>bold</b>", w.Case)
	box := one.whyBox()
	assert.Contains(t, box, "<b>bold</b>")
	assert.Contains(t, box, `<img src=x onerror=alert(1)>\u202e`, "the format character escaped")
	assert.NotContains(t, box, "\u202e")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#rw-why img, #rw-why b:not(.why-head > b)").length`))
}

// x draws core's own values and text (in process: shown, text_line), as
// the TUI does: a decimal reads 7.5, not "7.5", and the literals are left
// out; the why lines say the same.
func TestBrowser_RulesWhyShownValues(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-why-shown")
	ok(t, one.run(`rule add Ordering.Order --expression 'total.amount == total.amount && status != "x"'`))
	ok(t, one.run(`rule case add R-003 --payload '{"total":{"amount":"7.5","currency":"EUR"},"status":"draft"}' --expect pass --name dec`))
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-003")
	one.rTab("Tests")
	one.toCase(0)
	one.rkeys("x")
	w := one.rw().Why
	require.NotNil(t, w)
	require.True(t, w.Shown)
	assert.Equal(t, "pass", w.Result)
	assert.Equal(t, 6, w.Nodes, "the literal \"x\" is left out")
	assert.Equal(t, 6, eval[int](one, `document.querySelectorAll("#rw-why-tree [role=treeitem]").length`))
	assert.Equal(t, "7.5", eval[string](one, `document.querySelector("#rw-why-n-3 .tval").textContent`), "core's shown value")
	assert.Equal(t, `"draft"`, eval[string](one, `document.querySelector("#rw-why-n-6 .tval").textContent`))
	assert.Contains(t, eval[string](one, `document.getElementById("rw-why-lines").textContent`), "total.amount = 7.5")
}

// A read-only tab traces too (a read).
func TestBrowser_RulesWhyReadOnly(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-why-ro")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "rw-why-ro" && !dfPage.writable`, wait)
	two.rules()
	two.toSet("Ordering.Order")
	two.toRule("R-001")
	files := two.files()
	two.rTab("Tests")
	two.toCase(1)
	two.rkeys("x")
	require.NotNil(t, two.rw().Why)
	assert.True(t, two.rw().Why.Shown)
	assert.NotEmpty(t, two.rw().Why.Why)
	assert.Equal(t, files, two.files())
}

// Simplified: a case card's Why? opens a sheet with the why and the
// decided nodes, Show all shows every node; closing it while the trace is
// held drops it, and the reply opens nothing.
func TestBrowser_SimplifiedRulesWhy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("mrules-why")
	one.rules()
	one.blur()
	one.size(390, 844, "simple")
	one.click(`#l-rsets [data-ref="Ordering.Order"]`)
	poll[bool](one, `document.getElementById("ws-rules").dataset.show === "rules"`, wait)
	one.click(`#l-rrules [data-ref="R-001"]`)
	poll[bool](one, `document.getElementById("ws-rules").dataset.detail === "1" && !!document.getElementById("rc-why-1")`, wait)
	one.click("#rc-why-1")
	one.rsettled()
	one.dialog("Why? R-001 · total too low")
	st := one.rw()
	require.NotNil(t, st.Why)
	require.True(t, st.Why.Shown)
	assert.Equal(t, 1, st.CaseCur)
	assert.Equal(t, st.Why.Decided, st.Why.Rows, "the decided nodes")
	assert.Contains(t, eval[string](one, `document.getElementById("rs-why-lines").textContent`), "is false")
	assert.Equal(t, "total.amount", one.marked("rs-why-src"))
	assert.Empty(t, one.small("#rs-why button"))
	assert.Empty(t, one.small("#r-body .why-btn"))
	one.click("#rs-why-all")
	one.rsettled()
	assert.Equal(t, st.Why.Nodes, one.rw().Why.Rows, "show all")
	assert.True(t, one.rw().Why.All)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	poll[bool](one, `dfPage.rules.state.why === null`, wait) // closing drops it (the close event comes a task later)

	// Held: the sheet says it is tracing; closed before the reply, the
	// reply attaches nowhere and opens nothing.
	one.click("#rs-test")
	one.rsettled()
	one.hold()
	one.rawClick("#rc-why-0")
	poll[bool](one, `!!document.querySelector("dialog[open] #rs-why") && dfPage.rules.state.why && dfPage.rules.state.why.running`, wait)
	assert.Contains(t, eval[string](one, `document.getElementById("rs-why").textContent`), "tracing")
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `!document.querySelector("dialog[open]")`, wait)
	one.release()
	one.rsettled()
	assert.False(t, one.dialogOpen(), "a reply never opens a dialog")
	assert.Nil(t, one.rw().Why)
	one.noHScroll("rule after Why at 390")
}
