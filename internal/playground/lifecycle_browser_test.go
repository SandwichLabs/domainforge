//go:build browser

package playground

// The Lifecycle tab (W5): the TUI's lifecycle editing in the Domain
// workspace, by real keys and clicks on the checkout example. Every wait is
// a bounded poll; the live check's debounce is not in dfPage.busy, so its
// waits use exprSettled.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

// lcState is the Lifecycle part of dfPage.domain.state.
type lcState struct {
	Lc     string   `json:"lc"`
	LcRow  int      `json:"lcRow"`
	LcRows []string `json:"lcRows"`
	Recent []string `json:"recent"`
}

func (b tab) lc() lcState {
	b.t.Helper()
	var s lcState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.domain.state)`)), &s))
	return s
}

// exprState is one open expression field's check (expr.js).
type exprState struct {
	Text        string   `json:"text"`
	Seq         int      `json:"seq"`
	RanSeq      int      `json:"ranSeq"`
	Valid       bool     `json:"valid"`
	Runs        int      `json:"runs"`
	Result      string   `json:"result"`
	Completions []string `json:"completions"`
	Roles       string   `json:"roles"`
}

func (b tab) exprs() []exprState {
	b.t.Helper()
	var s []exprState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.domain.exprStates)`)), &s))
	return s
}

// exprSettled waits until every open expression field shows its check for
// what it holds, and the page is idle.
func (b tab) exprSettled() {
	b.t.Helper()
	poll[bool](b, `dfPage.domain.exprSettled && dfPage.busy === 0`, wait)
}

// typeIn types text into the open dialog's field name with real keys,
// replacing what it held when clear.
func (b tab) typeIn(name, text string, clear bool) {
	b.t.Helper()
	sel := fmt.Sprintf(`dialog[open] [name=%q]`, name)
	b.do(chromedp.Focus(chromedp.CSS(sel)))
	if clear {
		eval[bool](b, fmt.Sprintf(`(() => { const el = document.querySelector(%q); el.select(); return true })()`, sel))
		b.do(chromedp.KeyEvent(kb.Backspace))
	}
	if text != "" {
		b.do(chromedp.KeyEvent(text))
	}
}

// setField sets a select or checkbox of the open dialog without submitting.
func (b tab) setField(name, value string) {
	b.t.Helper()
	got := eval[string](b, fmt.Sprintf(`(() => {
		const el = document.querySelector("dialog[open] [name=%s]");
		if (!el) return "no field";
		if (el.type === "checkbox") el.checked = %q === "true"; else el.value = %q;
		el.dispatchEvent(new Event("change", {bubbles: true}));
		return "";
	})()`, name, value, value))
	require.Empty(b.t, got)
}

// submit presses the open dialog's submit button and waits for idle.
func (b tab) submit() {
	b.t.Helper()
	b.click(`dialog[open] button[type=submit]`)
}

// escForm presses Escape until the open dialog closes: the first may
// close an open picker or completion list (at most three).
func (b tab) escForm() {
	b.t.Helper()
	for range 3 {
		b.do(chromedp.KeyEvent(kb.Escape))
		b.idle()
		if !b.dialogOpen() {
			return
		}
	}
	b.closed()
}

// submitted submits the open dialog and waits for it to close (saying why
// when it stays open).
func (b tab) submitted() {
	b.t.Helper()
	b.submit()
	if b.dialogOpen() {
		b.t.Logf("the form stays open: %q (toast %q)", b.formError(), b.state().Toast)
	}
	b.closed()
}

func (b tab) formError() string {
	return eval[string](b, `(document.querySelector("dialog[open] [role=alert]") || {}).textContent || ""`)
}

func (b tab) bodyText() string {
	return eval[string](b, `document.getElementById("d-body").textContent`)
}

// lifecycleOf selects ctx.obj and focuses its Lifecycle tab.
func (b tab) lifecycleOf(ctx, obj string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#l-contexts [data-name=%q]`, ctx))
	b.click(fmt.Sprintf(`#l-objects [data-name=%q]`, obj))
	for range 6 {
		if b.state().Tab == "Lifecycle" {
			break
		}
		b.keys("]")
	}
	require.Equal(b.t, "Lifecycle", b.state().Tab)
	b.keys(kb.Enter)
	require.Equal(b.t, "main", b.state().Focus)
	require.Equal(b.t, "d-lc", eval[string](b, `document.activeElement.id`))
}

// lcTo moves the Lifecycle cursor to the row with key, by j/k.
func (b tab) lcTo(key string) {
	b.t.Helper()
	st := b.lc()
	want := -1
	for i, k := range st.LcRows {
		if k == key {
			want = i
		}
	}
	require.GreaterOrEqual(b.t, want, 0, "no row %s in %q", key, st.LcRows)
	for st.LcRow != want {
		if st.LcRow < want {
			b.keys("j")
		} else {
			b.keys("k")
		}
		st = b.lc()
	}
	require.Equal(b.t, key, st.Lc)
}

func TestBrowser_LifecycleJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lifecycle")
	before := one.files()

	// Order's lifecycle as rows: the machine, its states (marks), its
	// transitions (From —event→ To with the guard), the add rows.
	one.lifecycleOf("Ordering", "Order")
	rows := one.lc().LcRows
	assert.Equal(t, "m:lifecycle", rows[0])
	assert.Contains(t, rows, "s:lifecycle/Draft")
	assert.Contains(t, rows, "t:lifecycle/Placed:PaymentReceived:Paid")
	assert.Equal(t, "+m", rows[len(rows)-1])
	body := one.bodyText()
	assert.Contains(t, body, "OrderPlaced")
	assert.Contains(t, body, "if event.amount == total")
	assert.Equal(t, "Ordering.Order#lifecycle", one.state().Ref)

	// Completion in the guard editor: the TUI's table (field paths from
	// the snapshot; lists and refs end a path; nothing inside a string).
	one.lcTo("t:lifecycle/Placed:PaymentReceived:Paid")
	one.keys("c")
	one.dialog("Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "type-checks", "the current guard is checked at once")
	assert.Equal(t, "event.amount == total", one.exprs()[0].Text)
	for text, want := range map[string][]string{
		"tot":           {"total"},
		"x && se":       {"self"},
		"self.to":       {"self.total"},
		"total.a":       {"total.amount"},
		"event.am":      {"event.amount"},
		"lines.pr":      {},
		"customer.na":   {},
		"status == 'dr": {},
	} {
		one.typeIn("guard", text, true)
		one.exprSettled()
		got := one.exprs()[0].Completions
		if len(want) == 0 {
			assert.Empty(t, got, text)
		} else {
			assert.Equal(t, want, got, text)
		}
	}
	// A pick replaces the path before the cursor; up past the list is the
	// word as typed.
	one.typeIn("guard", "self.to", true)
	one.exprSettled()
	one.do(chromedp.KeyEvent(kb.ArrowDown))
	poll[bool](one, `document.querySelector("dialog[open] [name=guard]").value === "self.total"`, wait)
	one.do(chromedp.KeyEvent(kb.ArrowDown))
	poll[bool](one, `document.querySelector("dialog[open] [name=guard]").value === "self.to"`, wait)
	one.exprSettled() // the lex of the text shown has landed
	assert.Equal(t, "1111311", one.exprs()[0].Roles, "highlighted: identifiers around the dot operator")
	one.escForm()
	one.idle()
	assert.Equal(t, before, one.files(), "a cancelled guard editor writes nothing")

	// A lifecycle for Customer, which has none.
	one.lifecycleOf("Ordering", "Customer")
	assert.Equal(t, []string{"+m"}, one.lc().LcRows)
	one.keys("n")
	one.dialog("New lifecycle of Ordering.Customer")
	one.setField("field", "name")
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "add", "Ordering.Customer#lifecycle", "--field", "name"}), one.lastLine())
	assert.Equal(t, "+s:lifecycle", one.lc().Lc)
	assert.Equal(t, "d-lc", eval[string](one, `document.activeElement.id`), "the focus is back on the rows")

	// States: the first is initial by default.
	addState := func(name string) {
		one.keys("n")
		one.dialog("New state of Ordering.Customer#lifecycle")
		one.typeIn("name", name, false)
		one.submitted()
		require.Equal(t, "s:lifecycle/"+name, one.lc().Lc)
	}
	addState("Active")
	assert.Equal(t, expectLine([]string{"machine", "state", "add", "Ordering.Customer#lifecycle", "Active", "--initial"}), one.lastLine())
	addState("Closed")
	assert.Equal(t, expectLine([]string{"machine", "state", "add", "Ordering.Customer#lifecycle", "Closed"}), one.lastLine())
	one.keys("T")
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Customer#lifecycle/Closed", "--terminal"}), one.lastLine())
	assert.Equal(t, "s:lifecycle/Closed", one.lc().Lc, "the cursor stays on the state")
	addState("Suspended")
	one.keys("I")
	assert.Equal(t, expectLine([]string{"machine", "state", "edit", "Ordering.Customer#lifecycle/Suspended", "--initial"}), one.lastLine())
	one.lcTo("s:lifecycle/Active")
	one.keys("I")
	assert.Contains(t, one.bodyText(), "initial")

	// enter on a state: a transition from it, with an existing event.
	one.keys(kb.Enter)
	one.dialog("New transition of Ordering.Customer#lifecycle")
	assert.Equal(t, "Active", eval[string](one, `document.querySelector("dialog[open] [name=from]").value`))
	one.setField("to", "Closed")
	one.typeIn("on", "OrderCanc", false)
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.value === "OrderCancelled"`, wait)
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "transition", "add", "Ordering.Customer#lifecycle", "Active", "Closed", "--event", "OrderCancelled"}), one.lastLine())
	assert.Equal(t, "t:lifecycle/Active:OrderCancelled:Closed", one.lc().Lc)
	assert.Equal(t, []string{"OrderCancelled"}, one.lc().Recent)

	// An event that names nothing: enter is refused inline until the
	// create row is chosen explicitly; the guard is checked with
	// --new-event (the created event has no fields).
	writes := one.actions()
	one.lcTo("+t:lifecycle")
	one.keys("n")
	one.dialog("New transition of Ordering.Customer#lifecycle")
	assert.Equal(t, "Active", eval[string](one, `document.querySelector("dialog[open] [name=from]").value`), "From is the initial state")
	one.setField("to", "Suspended")
	one.typeIn("on", "CustomerPaused", false)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.idle()
	assert.True(t, one.dialogOpen(), "the form stays open")
	assert.Contains(t, one.formError(), "no such event")
	assert.Equal(t, writes, one.actions(), "nothing was sent")
	one.do(chromedp.KeyEvent(kb.ArrowDown))
	poll[bool](one, `document.querySelector("dialog[open] [role=option][aria-selected=true]")?.dataset.create === "true"`, wait)
	assert.Equal(t, "pk-", eval[string](one, `document.querySelector("dialog[open] [name=on]").getAttribute("aria-activedescendant").slice(0, 3)`))
	one.typeIn("guard", "event.reason == 'x'", false)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "undefined field 'reason'")
	assert.NotContains(t, one.formError(), "reason", "the check is not the form's error")
	one.typeIn("guard", "self.na", true)
	one.exprSettled()
	assert.Equal(t, []string{"self.name"}, one.exprs()[0].Completions)
	one.do(chromedp.KeyEvent(kb.ArrowDown))
	one.do(chromedp.KeyEvent(" != ''"))
	one.exprSettled()
	assert.Equal(t, "self.name != ''", one.exprs()[0].Text)
	assert.Contains(t, one.exprs()[0].Result, "type-checks")
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "transition", "add", "Ordering.Customer#lifecycle", "Active", "Suspended", "--event", "CustomerPaused", "--guard", "self.name != ''"}), one.lastLine())
	assert.Equal(t, "t:lifecycle/Active:CustomerPaused:Suspended", one.lc().Lc)
	assert.Contains(t, one.rows("objects"), "CustomerPaused", "the event was created")

	// The guard editor: a type error shows live, then clears when fixed.
	one.lcTo("t:lifecycle/Active:OrderCancelled:Closed")
	one.keys("c")
	one.dialog("Guard of Ordering.Customer#lifecycle/Active:OrderCancelled:Closed")
	one.typeIn("guard", "self.nme == 'x'", false)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "undefined field 'nme'")
	one.typeIn("guard", "self.name == 'x'", true)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "type-checks")
	one.submitted()
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", "Ordering.Customer#lifecycle/Active:OrderCancelled:Closed", "--guard", "self.name == 'x'"}), one.lastLine())
	assert.Contains(t, one.bodyText(), "if self.name == 'x'")

	// Rename a state: the transitions that name it follow.
	one.lcTo("s:lifecycle/Suspended")
	one.keys("r")
	one.dialog("Rename state Ordering.Customer#lifecycle/Suspended")
	one.typeIn("name", "Paused", true)
	one.submitted()
	assert.Equal(t, expectLine([]string{"rename", "Ordering.Customer#lifecycle/Suspended", "Paused", "--kind", "state"}), one.lastLine())
	assert.Equal(t, "s:lifecycle/Paused", one.lc().Lc)
	assert.Contains(t, one.lc().LcRows, "t:lifecycle/Active:CustomerPaused:Paused")

	// Remove a transition, then a state (the confirm lists what breaks),
	// Cancel first and default.
	one.lcTo("t:lifecycle/Active:CustomerPaused:Paused")
	one.keys("d")
	one.dialog("Remove transition Ordering.Customer#lifecycle/Active:CustomerPaused:Paused?")
	assert.Equal(t, "cancel", eval[string](one, `document.activeElement.dataset.action || ""`))
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "cannot be reached from the initial state", "the problems it would leave")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Equal(t, expectLine([]string{"rm", "Ordering.Customer#lifecycle/Active:CustomerPaused:Paused", "--kind", "transition", "--yes"}), one.lastLine())
	assert.NotContains(t, one.lc().LcRows, "t:lifecycle/Active:CustomerPaused:Paused")
	one.lcTo("s:lifecycle/Closed")
	one.keys("d")
	one.dialog("Remove state Ordering.Customer#lifecycle/Closed?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "transition Ordering.Customer#lifecycle/Active:OrderCancelled:Closed (broken)")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Equal(t, expectLine([]string{"rm", "Ordering.Customer#lifecycle/Closed", "--kind", "state", "--yes"}), one.lastLine())
	// The broken transition is marked inline (validate's problem by URI).
	poll[bool](one, `!!document.querySelector("#d-lc [data-lc='t:lifecycle/Active:OrderCancelled:Closed'] .err-t")`, wait)
	// A machine's removal lists the states and transitions that go with
	// it; Escape keeps it.
	one.lcTo("m:lifecycle")
	one.keys("d")
	one.dialog("Remove machine Ordering.Customer#lifecycle?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "Removes 2 states, 1 transition with it.")
	one.escForm()
	one.idle()

	// What the workspace did, line by line: the native CLI doing the same
	// steps makes the same model.
	lines := eval[[]string](one, `[...document.querySelectorAll("#output .entry.action:not(.failed) .cmdline")].map(e => e.textContent.slice(2))`)
	require.Len(t, lines, 13, "%q", lines)
	after := one.files()
	nativeDir := filepath.Join(s.tmp, "native", "lifecycle")
	require.NoError(t, os.MkdirAll(nativeDir, 0o755))
	_, code := native(t, s.bin, s.env, nativeDir, "init", "lifecycle")
	require.Equal(t, 0, code)
	modelPath, err := filepath.Abs(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	_, code = native(t, s.bin, s.env, nativeDir, "apply", "-f", modelPath)
	require.Equal(t, 0, code)
	for _, l := range lines {
		args, err := cliform.Split(l)
		require.NoError(t, err)
		out, code := native(t, s.bin, s.env, nativeDir, args...)
		require.Equal(t, 0, code, "%s: %s", l, out)
	}
	want, _ := native(t, s.bin, s.env, nativeDir, "export", "--json")
	got := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, got))

	// Undo every step back to the original bytes; redo them all.
	n := one.state().Undo
	require.Equal(t, 13, n)
	for range n {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the original bytes")
	for range n {
		one.keys("U")
	}
	assert.Equal(t, after, one.files(), "redo puts every write back")
}

// expectLine is the line the CLI prints for argv (cliform.Line), so a test
// need not spell its quoting.
func expectLine(argv []string) string {
	return cliform.Line(argv)
}
