//go:build browser

package playground

// The effects editor's review cases: bounded on open (a hand-written
// transition over model.MaxEffects, checks only for the rows in view), a
// key that names no field (read-only, never sent), the picker scrolling
// only its own list inside a scrolled dialog, and e as one action.

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plantEffects gives effTr the effect total = total (by the CLI), then
// writes lines after it in the file that holds it (hand-written, as a
// user might): the planted file's path and content.
func (b tab) plantEffects(project string, lines func(indent string) string, fields string) (string, string) {
	b.t.Helper()
	const after = "  - name: placedAt\n    type: datetime\n    schema: schema:orderDate\n"
	b.behind("machine", "transition", "edit", effTr, "--effects-clear", "--effect", "total=total")
	re := regexp.MustCompile(`(?m)^( +)total: total\n`)
	for p, c := range b.files() {
		m := re.FindStringSubmatchIndex(c)
		if m == nil {
			continue
		}
		indent := c[m[2]:m[3]]
		out := c[:m[1]] + lines(indent) + c[m[1]:]
		if fields != "" {
			require.Contains(b.t, out, after)
			out = strings.Replace(out, after, after+fields, 1)
		}
		b.plant(project, p, []byte(out))
		b.ping()
		return p, out
	}
	b.t.Fatalf("no file holds the effect total: total")
	return "", ""
}

// xFields are n Money fields x01… for Order's file, as a hand-written
// file lists them.
func xFields(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "  - name: x%02d\n    type: Money\n", i)
	}
	return b.String()
}

// effRuns is how many rule checks the open form's expression fields ran.
func (b tab) effRuns() int {
	b.t.Helper()
	return eval[int](b, `dfPage.domain.exprStates.reduce((a, s) => a + s.runs, 0)`)
}

// A transition with 70 hand-written effects: the editor draws 64 rows and
// says so; only the rows in view are checked at open (the rest as they
// are scrolled to); a field's long list scrolls only itself in the
// scrolled dialog; Save is refused until the rest are dropped or all are
// removed, then is one write; a change to a row not shown is still
// refused as stale.
func TestBrowser_EffectsBounded(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-many")
	path, planted := one.plantEffects("effects-many", func(in string) string {
		var b strings.Builder
		for i := 1; i <= 69; i++ {
			fmt.Fprintf(&b, "%sx%02d: total\n", in, i)
		}
		return b.String()
	}, xFields(69))
	one.lifecycleOf("Ordering", "Order")
	one.lcTo(effRow)
	n := one.actions()

	one.keys("e")
	one.dialog("Effects of " + effTr)
	assert.Equal(t, 64, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row").length`), "64 rows drawn")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] .effect-more").textContent`), "has 70 effects")
	one.exprSettled()
	runs := one.effRuns()
	assert.Greater(t, runs, 0, "the rows in view are checked")
	assert.Less(t, runs, 32, "never one check per row at open")
	last := `dfPage.domain.exprStates.find((s) => s.text === "total" && document.getElementById(s.id).name === "expr-63")`
	assert.Equal(t, 0, eval[int](one, last+`.runs`), "a row out of view is not checked")
	// Scrolled to the end: the last rows are checked then.
	eval[bool](one, `(() => { const f = document.querySelector("dialog[open] .fields"); f.scrollTop = f.scrollHeight; return true })()`)
	poll[bool](one, last+`.runs === 1`, wait)
	one.exprSettled()
	assert.Less(t, one.effRuns(), 64)

	// A field's list (68 choices) near the bottom of the scrolled form:
	// ArrowDown keeps the chosen option in the list's visible part, the
	// form and the dialog never scroll, and Save stays under its own
	// center.
	// The 30th row's (x30) list in the middle of the scrolled form, then
	// a new row's at its end.
	pickerScrollsOnlyItself(t, one, "field-30", 0.75)
	assert.Equal(t, "x60", eval[string](one, `document.querySelector("dialog[open] [name=field-30]").closest(".picker-wrap").querySelector("[aria-selected=true]").dataset.value`))
	// The 10th row's (x10) list opens below it, at 40% of the form; the
	// form then moves under it (a result line appearing above).
	pickerScrollsOnlyItself(t, one, "field-10", 0.4)
	assert.Equal(t, "x40", eval[string](one, `document.querySelector("dialog[open] [name=field-10]").closest(".picker-wrap").querySelector("[aria-selected=true]").dataset.value`))
	// ✕ on the last row gives the focus to the row before, whose list
	// opens; a click on "+ add an effect" below it is the button's (the
	// list never grew the form, so closing it moved nothing under the
	// pointer).
	one.click(`dialog[open] .effect-row[data-row="63"] .effect-rm`)
	require.Equal(t, 63, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row").length`))
	one.click(`dialog[open] .effect-add`)
	require.Equal(t, 64, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row").length`), "the click on + add an effect landed")
	require.Equal(t, "field-64", eval[string](one, `document.activeElement.name`))
	pickerScrollsOnlyItself(t, one, "field-64", 0)
	assert.Equal(t, "x26", eval[string](one, `document.querySelector("dialog[open] [name=field-64]").closest(".picker-wrap").querySelector("[aria-selected=true]").dataset.value`))
	one.escForm()

	// Save is refused while rows are not shown.
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.exprSettled()
	one.submit()
	assert.Contains(t, one.formError(), "drop the 6 effects not shown")
	assert.Equal(t, n, one.actions(), "nothing sent")

	// A change behind the form to a row it does not show: refused.
	one.plant("effects-many", path, []byte(strings.Replace(planted, "x69: total", "x69: total.amount", 1)))
	one.ping()
	one.click(`dialog[open] .effect-drop`)
	one.submit()
	assert.Contains(t, one.formError(), "changed since the form opened")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.escForm()
	one.plant("effects-many", path, []byte(planted))
	one.ping()

	// Drop the rest: one write, the 64 rows shown.
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.exprSettled()
	one.click(`dialog[open] .effect-drop`)
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] .effect-more").textContent`), "Saving drops the 6 effects not shown")
	argv := []string{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", "total=total"}
	for i := 1; i <= 63; i++ {
		argv = append(argv, "--effect", fmt.Sprintf("x%02d=total", i))
	}
	one.submitted()
	one.idle()
	assert.Equal(t, n+1, one.actions(), "one write")
	assert.Equal(t, expectLine(argv), one.lastLine())
	got := one.files()[path]
	assert.Contains(t, got, "x63: total")
	assert.NotContains(t, got, "x64: total")

	// Remove all: one write with the rows kept after it.
	one.plant("effects-many", path, []byte(planted))
	one.ping()
	n = one.actions()
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.click(`dialog[open] .effect-clear`)
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row").length`))
	one.pickIn("field-64", "placedA", "placedAt")
	one.typeIn("expr-64", effStamp, false)
	one.exprSettled()
	one.submitted()
	one.idle()
	assert.Equal(t, n+1, one.actions(), "one write")
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", "placedAt=" + effStamp}), one.lastLine())
	assert.NotContains(t, one.files()[path], "x01: total")
}

// pickerScrollsOnlyItself drives the open form's field picker name (an
// empty one) with the form scrolled to its end, Save in view: ArrowDown
// keeps the chosen option in the list's visible part, the form and the
// dialog never scroll, and Save stays under its own center.
// at > 0 puts the field at that fraction of the form's visible height
// (focused as a click would, without a scroll); 0 scrolls the form to its
// end. Below half, the form then moves 200px under the open list.
func pickerScrollsOnlyItself(t *testing.T, one tab, name string, at float64) {
	mid := at > 0
	t.Helper()
	sel := `document.querySelector("dialog[open] [name=` + name + `]")`
	require.True(t, eval[bool](one, fmt.Sprintf(`((mid) => {
		const f = document.querySelector("dialog[open] .fields");
		const el = %s;
		if (mid) {
			f.scrollTop = el.getBoundingClientRect().top - f.getBoundingClientRect().top + f.scrollTop - f.clientHeight * %v;
			el.focus({preventScroll: true});
		} else f.scrollTop = f.scrollHeight;
		return f.scrollTop > 0 && document.activeElement === el;
	})(%v)`, sel, at, mid)), "the form is scrolled and the field has the focus")
	// The rows scrolled into view are checked; their results (lines under
	// them, which the browser's scroll anchoring may follow) land first.
	eval[bool](one, `new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`)
	one.exprSettled()
	scrolls := `(() => { const d = document.querySelector("dialog[open]"); return [d.scrollTop, d.querySelector(".fields").scrollTop]; })()`
	before := eval[[]float64](one, scrolls)
	// Measured after two frames, as a user sees it (the list refits each
	// frame when what is around it moved).
	visible := `new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))).then(() => {
		const ul = ` + sel + `.closest(".picker-wrap").querySelector(".picker");
		const on = ul.querySelector("[aria-selected=true]");
		if (ul.hidden || !on) return "no list or no chosen option";
		const f = document.querySelector("dialog[open] .fields").getBoundingClientRect();
		const l = ul.getBoundingClientRect();
		const top = Math.max(l.top + ul.clientTop, f.top, 0), bottom = Math.min(l.top + ul.clientTop + ul.clientHeight, f.bottom, innerHeight);
		const o = on.getBoundingClientRect();
		return o.top >= top - 0.5 && o.bottom <= bottom + 0.5 ? "" : on.dataset.value + " at " + o.top + "–" + o.bottom + " outside " + top + "–" + bottom;
	})`
	for i := range 30 {
		one.do(chromedp.KeyEvent(kb.ArrowDown))
		require.Empty(t, eval[string](one, visible), "after %d ArrowDown", i+1)
		require.Equal(t, before, eval[[]float64](one, scrolls), "the form and the dialog did not scroll (after %d)", i+1)
	}
	if mid && at < 0.5 {
		// The form moves under the open list (a check's result line
		// appears above the field): the chosen option stays in view.
		eval[bool](one, `(() => {
			const row = `+sel+`.closest(".effect-row");
			// No scroll anchoring: the content really moves (it does when
			// the anchor the browser picked is above the line that grew).
			document.querySelector("dialog[open] .fields").style.overflowAnchor = "none";
			row.before(Object.assign(document.createElement("div"), {id: "shift", style: "height: 200px"}));
			return true;
		})()`)
		assert.Empty(t, eval[string](one, visible), "after the form moved under the list")
		eval[bool](one, `(() => { document.getElementById("shift").remove(); document.querySelector("dialog[open] .fields").style.overflowAnchor = ""; return true })()`)
		assert.Empty(t, eval[string](one, visible), "after it moved back")
	}
	if mid {
		return // Save is further down, out of view
	}
	assert.Empty(t, eval[string](one, `(() => {
		const b = document.querySelector("dialog[open] button[type=submit]");
		const r = b.getBoundingClientRect();
		const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
		return at === b ? "" : "Save at " + JSON.stringify(r) + " (viewport " + innerHeight + ") is under " + (at ? at.outerHTML.slice(0, 200) : "nothing");
	})()`), "Save is under its own center")
}

// An effect keyed by what names no field (a hand-written file) is a
// read-only row: no picker, no check, never sent as --effect; Save is
// refused until it is removed.
func TestBrowser_EffectsBadKeys(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-keys")
	bad := []string{"a b", "x.y", "k=v", "l\nm", ""}
	one.plantEffects("effects-keys", func(in string) string {
		var b strings.Builder
		for _, k := range bad {
			fmt.Fprintf(&b, "%s%q: total\n", in, k)
		}
		return b.String()
	}, "")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo(effRow)
	n := one.actions()
	one.keys("e")
	one.dialog("Effects of " + effTr)
	one.exprSettled()
	assert.Equal(t, len(bad), eval[int](one, `document.querySelectorAll("dialog[open] .effect-row[data-bad]").length`), "read-only rows")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("dialog[open] .effect-row[data-bad] input").length`), "nothing to edit in them")
	assert.Equal(t, 1, len(one.exprs()), "one expression field: the good row's")
	assert.Equal(t, 1, one.effRuns(), "no check for a key that names no field")
	good := eval[string](one, `document.querySelector("dialog[open] .effect-row:not([data-bad]) [name^=field-]").name`)
	assert.Equal(t, []string{"customer", "lines", "total", "placedAt"}, one.fieldChoices(good), "a key that names no field is never offered")
	one.submit()
	assert.Contains(t, one.formError(), "names no field")
	assert.Equal(t, n, one.actions(), "nothing sent")
	for range bad {
		one.click(`dialog[open] .effect-row[data-bad] .effect-rm`)
	}
	one.submitted()
	one.idle()
	assert.Equal(t, n+1, one.actions())
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", "total=total"}), one.lastLine())
}

// e is one action: on a transition the effects editor, anywhere else a
// notice (Domain's Lifecycle tab, Flows' panels and the Swimlane, where e
// never edits the step: enter does); the Flows palette has one e.
func TestBrowser_EffectsKeyIsOneAction(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-key")
	one.lifecycleOf("Ordering", "Order")
	one.lcTo("s:lifecycle/Placed")
	n := one.actions()
	one.keys("e")
	assert.False(t, one.dialogOpen())
	assert.Contains(t, one.state().Toast, "Select a transition")

	one.flows()
	one.fkeys("2")
	one.fTo("s:Placed", false)
	one.keys("e")
	assert.False(t, one.dialogOpen())
	assert.Contains(t, one.fw().Toast, "Select a transition")
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.fkeys(kb.Enter)
	require.Equal(t, "Swimlane", one.fw().Tab)
	one.fTo("s:PlaceOrder", true)
	one.keys("e")
	assert.False(t, one.dialogOpen(), "e never edits a step")
	assert.Contains(t, one.fw().Toast, "enter edits the step")
	assert.Equal(t, n, one.actions())
	one.do(chromedp.KeyEvent(":"))
	one.dialog("Command palette")
	assert.Equal(t, 1, eval[int](one, `[...document.querySelectorAll("dialog[open] #palette-list .key")].filter((e) => e.textContent === "e").length`), "one palette action for e")
	one.escForm()
}

// The simulator shows what core's machine simulate now reports: the
// object's other machine that took the event too, a change whose value
// was cut (as core cut it, marked), only the rules whose result changed
// (R-003 fails now, was holding), the rules failing at the start, and a
// rule not checked when the object leaves out what it reads.
func TestBrowser_EffectsSimulatorReport(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("effects-report")
	long := strings.Repeat("n", 300)
	for _, argv := range [][]string{
		{"object", "field", "add", "Ordering.Order", "billing", "string", "--enum", "open,settled"},
		{"object", "field", "add", "Ordering.Order", "note", "string"},
		{"machine", "add", "Ordering.Order#billing", "--field", "billing"},
		{"machine", "state", "add", "Ordering.Order#billing", "Open"},
		{"machine", "state", "add", "Ordering.Order#billing", "Settled"},
		{"machine", "state", "edit", "Ordering.Order#billing/Open", "--initial"},
		{"machine", "transition", "add", "Ordering.Order#billing", "Open", "Settled", "--event", "PaymentReceived"},
		{"rule", "add", "Ordering.Order", "--expression", "size(note) < 5", "--message", "short note"},
		{"machine", "transition", "edit", effTr, "--effects-clear", "--effect", `note="` + long + `"`},
	} {
		one.behind(argv...)
	}
	one.ping()
	one.flows()
	one.fkeys("1")
	one.toMachine("Ordering.Order#lifecycle")
	sim := func(object string) *simState {
		one.fTo("s:Placed", false)
		one.keys("x")
		one.dialog("Next event in Placed")
		one.pickIn("event", "PaymentRec", "PaymentReceived")
		one.setText("payload", `{"amount": {"amount": 11, "currency": "EUR"}}`)
		one.submitted()
		one.fsettled()
		one.keys("E")
		one.dialog("Object payload of Ordering.Order#lifecycle")
		one.setText("object", object)
		one.submitted()
		one.fsettled()
		return one.fw().Sim
	}
	// The total does not match the lines from the start (R-001); the
	// effect writes a long note (R-003 fails from then on).
	st := sim(`{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 11, "currency": "EUR"}, "note": "ok"}`)
	require.NotNil(t, st)
	require.Equal(t, []string{"fired"}, st.Outcomes)
	assert.Equal(t, [][]string{{"Ordering.Order#billing fired Open→Settled"}}, st.Others)
	assert.Equal(t, [][]string{{"note"}}, st.Truncated)
	assert.Equal(t, [][]string{{"R-003 fail"}}, st.Rules, "only the rule whose result changed")
	assert.Equal(t, []string{"R-001 fail"}, st.StartRules)
	body := eval[string](one, `document.getElementById("f-body").textContent`)
	assert.Contains(t, body, "also Ordering.Order#billing")
	assert.Contains(t, body, `set note: "ok" → "nnnn`)
	assert.Contains(t, body, "(truncated)")
	assert.Contains(t, body, "R-003 fails (was holding)")
	assert.NotContains(t, body, "R-001 fails (was", "R-001 did not change with the step")
	assert.Contains(t, eval[string](one, `document.getElementById("fw-sim-start").textContent`), "R-001 fails")
	assert.Less(t, len(eval[string](one, `document.querySelector("#f-body .change").textContent`)), 600, "the value is shown cut")

	// No note in the object: R-003 is not checked, and says so.
	st = sim(`{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`)
	require.NotNil(t, st)
	assert.Contains(t, st.Unchecked, "R-003")
	assert.Contains(t, eval[string](one, `document.getElementById("fw-sim-unchecked").textContent`), "R-003 (note)")
}
