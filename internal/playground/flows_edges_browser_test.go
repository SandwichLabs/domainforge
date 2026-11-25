//go:build browser

package playground

// The Flows review's cases: a failure named by text core would trim into
// an index, duplicate row keys, a when that starts with -, the read-only
// add row, a simulation too long to send, a flow problem with no fragment,
// the highlighted transition announced.

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const flowPath = "contexts/ordering/flows/place-order.yaml"

// plantFlow replaces the PlaceOrder flow's file (a hand edit) and reloads.
func (b tab) plantFlow(project, src string) {
	b.t.Helper()
	b.plant(project, flowPath, []byte(src))
	b.ping()
}

// The repro: whens "The order has no lines", "Second" and "\u00852". Go's
// TrimSpace strips U+0085 (JS's trim keeps it), so core once read the
// third's text as the index 2 and removed "Second". The page refuses it
// (white space around the text), and core now matches it exactly.
func TestBrowser_FlowsFailureNeverAnIndex(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-nel")
	src := strings.Replace(one.files()[flowPath], "        compensation: Keep the order in Draft\n",
		"        compensation: Keep the order in Draft\n      - when: Second\n      - when: \"\\u00852\"\n", 1)
	one.plantFlow("fw-nel", src)
	one.flows()
	one.fkeys("3", kb.Enter)
	steps := one.fw().Steps
	require.Contains(t, steps, "f:PlaceOrder\x00\u00852", "%q", steps)
	files, n := one.files(), one.actions()
	one.fTo("f:PlaceOrder\x00\u00852", true)
	one.keys("d")
	assert.False(t, one.dialogOpen(), "refused before the dry run")
	assert.Contains(t, one.fw().Toast, "white space around its text")
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Equal(t, n, one.actions())
	// validate warns about it (flow.failure_space).
	assert.True(t, eval[bool](one, `dfPage.session.S.snap.problems.some(p => p.code === "flow.failure_space")`))
	// Core, from the command bar, removes the named one, not the second.
	ok(t, one.run("flow failure rm Ordering.PlaceOrder/PlaceOrder \"\u00852\" --yes"))
	one.flows()
	steps = one.fw().Steps
	assert.Contains(t, steps, "f:PlaceOrder\x00Second", "Second stays")
	assert.NotContains(t, steps, "f:PlaceOrder\x00\u00852")
}

// A hand-written duplicate (two steps with one command, two failures with
// one when, two transitions with one key) gets an ordinal in its row key,
// so j moves past it; an action on either is refused as ambiguous.
func TestBrowser_FlowsDuplicateRows(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-dup")
	src := one.files()[flowPath]
	src = strings.Replace(src, "        compensation: Keep the order in Draft\n",
		"        compensation: Keep the order in Draft\n      - when: The order has no lines\n", 1)
	one.plantFlow("fw-dup", src)
	one.flows()
	one.fkeys("3", kb.Enter)
	steps := one.fw().Steps
	require.Contains(t, steps, "f:PlaceOrder\x00The order has no lines#2", "%q", steps)
	one.fTo("s:CapturePayment", true)
	assert.Equal(t, "s:CapturePayment", one.fw().Step, "j moved past the duplicate")
	// A failure with another's when is named by its number
	// (flow.duplicate_failure; TestBrowser_FlowsDuplicateFailureByNumber).
	one.fTo("f:PlaceOrder\x00The order has no lines#2", true)
	files := one.files()
	one.keys("d")
	one.dialog(`Delete failure "The order has no lines" of Ordering.PlaceOrder/PlaceOrder?`)
	one.escForm()
	one.fsettled()
	assert.Equal(t, files, one.files())

	// Two transitions with one From:Event:To in the object's file.
	obj := "contexts/ordering/objects/order.yaml"
	osrc := one.files()[obj]
	i := strings.Index(osrc, "      - from: Draft\n")
	require.GreaterOrEqual(t, i, 0)
	j := strings.Index(osrc[i+1:], "      - from:") + i + 1
	osrc = osrc[:j] + osrc[i:j] + osrc[j:]
	one.plant("fw-dup", obj, []byte(osrc))
	one.ping()
	one.fsettled()
	rows := one.fw().Rows
	require.Contains(t, rows, "t:Draft:OrderPlaced:Placed#2", "%q", rows)
	one.fkeys("2")
	one.fTo("t:Draft:OrderPlaced:Placed#2", false)
	one.keys("c")
	assert.False(t, one.dialogOpen(), "the guard editor of an ambiguous transition does not open")
	assert.Contains(t, one.fw().Toast, "shares its identity")
}

// A failure whose when starts with - is removed by exactly the palette's
// CLI form: the flags go before the "--".
func TestBrowser_FlowsDashWhen(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-dash")
	one.behind("flow", "failure", "add", "Ordering.PlaceOrder/PlaceOrder", "--when=-oops")
	one.ping()
	one.flows()
	one.fkeys("3", kb.Enter)
	one.fTo("f:PlaceOrder\x00-oops", true)
	want := expectLine([]string{"flow", "failure", "rm", "--yes", "--", "Ordering.PlaceOrder/PlaceOrder", "-oops"})
	assert.Equal(t, want, eval[string](one, `document.getElementById("fb-delete").title`), "the toolbar's CLI form")
	one.keys("d")
	one.dialog(`Delete failure "-oops"`)
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.fsettled()
	assert.Equal(t, want, one.lastLine(), "what ran is the CLI form shown")
	assert.NotContains(t, one.fw().Steps, "f:PlaceOrder\x00-oops")
}

// Enter on [3]'s add row in a read-only tab is refused like n.
func TestBrowser_FlowsReadOnlyAddRow(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-ro-add")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "fw-ro-add" && !dfPage.writable`, wait)
	two.flows()
	two.fkeys("3", ">")
	require.Empty(t, two.fw().Flow, "on the add row")
	two.fkeys(kb.Enter)
	assert.False(t, two.dialogOpen(), "no new-flow form")
	assert.Contains(t, two.fw().Toast, "Read-only")
}

// A simulation whose command line passes the bridge's 64 KiB is refused
// on the page with a plain message; nothing is sent, the event taken back.
func TestBrowser_FlowsSimulationTooLong(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-simlong")
	one.flows()
	one.fkeys("2")
	big := "{" + strings.Repeat(" ", 40000) + "}"
	one.keys("x")
	one.dialog("Next event in Draft")
	one.setText("payload", big)
	one.submitted()
	one.fsettled()
	// Draft:OrderPlaced:Placed's guard reads lines, which no object
	// payload sets: blocked, still in Draft.
	require.Equal(t, []string{"blocked"}, one.fw().Sim.Outcomes)
	reads := eval[int](one, `document.querySelectorAll("#output .entry.read").length`)
	one.keys("n")
	one.dialog("Next event in Draft")
	one.pickIn("event", "OrderCanc", "OrderCancelled")
	one.setText("payload", big)
	one.submitted()
	one.fsettled()
	sim := one.fw().Sim
	assert.Equal(t, []string{"OrderPlaced"}, sim.Events, "the event is taken back")
	require.NotEmpty(t, sim.Err)
	assert.Contains(t, sim.Err[0], "too long")
	assert.Equal(t, reads, eval[int](one, `document.querySelectorAll("#output .entry.read").length`), "nothing ran")
}

// A flow problem with no fragment (a hand-written flow with no meta) goes
// to the flow, never to an object of the same name.
func TestBrowser_FlowsProblemWithoutFragment(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-nofrag")
	one.plant("fw-nofrag", "contexts/ordering/flows/order.yaml", []byte("name: Order\nsteps:\n  - command: Ship\n    aggregate: Nope\n"))
	one.ping()
	one.flows()
	one.fkeys("!")
	one.dialog("Problems")
	sel := `dialog[open] li[data-code="flow.unknown_object"]`
	require.True(t, eval[bool](one, `[...document.querySelectorAll(`+"`"+sel+"`"+`)].some(li => li.textContent.includes("Nope"))`))
	eval[bool](one, `(() => { [...document.querySelectorAll(`+"`"+sel+"`"+`)].find(li => li.textContent.includes("Nope")).querySelector("button").click(); return true })()`)
	one.closed()
	one.fsettled()
	st := one.fw()
	assert.Equal(t, "flows", eval[string](one, `dfPage.workspace`), "not Domain's object Order")
	assert.Equal(t, "Ordering.Order", st.Flow)
	assert.Equal(t, "s:Ship", st.Step)
}

// The highlighted transition is said in a status line, not only drawn.
func TestBrowser_FlowsHighlightAnnounced(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("fw-hl")
	one.flows()
	one.fkeys("2")
	one.fTo("t:Placed:PaymentReceived:Paid", false)
	one.fkeys(kb.Enter)
	assert.Equal(t, "status", eval[string](one, `document.getElementById("fw-highlight").getAttribute("role")`))
	assert.Contains(t, eval[string](one, `document.getElementById("fw-highlight").textContent`), "Highlighted: Placed —PaymentReceived→ Paid")
	one.fkeys("j")
	assert.Empty(t, eval[string](one, `document.getElementById("fw-highlight").textContent`))
	_ = chromedp.KeyEvent
}
