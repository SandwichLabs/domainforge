//go:build browser

package playground

// The busy rule, closed-ended: every way input reaches the Domain
// workspace (a verb key, a navigation key, a click on a row, a toolbar
// button, a palette command, the g prefix, /) while it is busy for each
// reason (its own write, undo, redo, a ping from another tab's write, the
// lock arriving, a command-bar run that writes and one that does not).
// Real CDP keys and clicks; the worker's replies are held while the input
// is sent. The input is ignored: no write, no change of selection,
// workspace or filter, a count in the status; once idle, input works.

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawClick clicks with real mouse events without waiting for idle (the
// worker's replies may be held).
func (b tab) rawClick(css string) {
	b.t.Helper()
	require.NoError(b.t, clickCSS(b.ctx, css), "click %s", css)
}

func (b tab) actions() int {
	return eval[int](b, `document.querySelectorAll("#output .entry.action").length`)
}

type busyCause struct {
	name   string
	writes int // the workspace writes the cause itself sends
	prep   func(one tab)
	start  func(one tab)
}

func busyCauses() []busyCause {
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
			one.do(chromedp.Focus(chromedp.ID("d-grid")))
		}
	}
	toggled := func(one tab) { one.keys("j", "j", " ", "<", "j") } // an undo entry; back on customer
	return []busyCause{
		{name: "own", writes: 1, prep: func(one tab) { one.keys("j") }, start: key(" ")},
		{name: "undo", writes: 1, prep: toggled, start: key("u")},
		{name: "redo", writes: 1, prep: func(one tab) { toggled(one); one.keys("u") }, start: key("U")},
		{name: "ping", prep: func(one tab) { one.keys("j") }, start: func(one tab) { status(one, `{files: "changed"}`) }},
		{name: "lock", prep: func(one tab) { one.keys("j") }, start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }},
		{name: "cmdwrite", prep: func(one tab) { one.keys("j") }, start: cmd("term add Zed")},
		{name: "cmdread", prep: func(one tab) { one.keys("j") }, start: cmd("validate")},
	}
}

type busyTrigger struct {
	name    string
	input   func(one tab)
	counted bool // its events reach the workspace (a disabled button gets none)
}

func busyTriggers() []busyTrigger {
	return []busyTrigger{
		{name: "verb", counted: true, input: func(one tab) { one.press("J") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", kb.ArrowLeft) }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#l-objects [data-name="Money"]`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("tb-down").disabled`), "write buttons are disabled")
			one.rawClick(`#tb-down`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Move field down"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "l") }},
		{name: "filter", counted: true, input: func(one tab) { one.do(chromedp.KeyEvent("/Ord")) }},
	}
}

func TestBrowser_DomainBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for _, c := range busyCauses() {
		one := s.tab(t, nil)
		one.checkout("busy-" + c.name)
		for _, tr := range busyTriggers() {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.click(`#l-contexts [data-name="Ordering"]`)
				one.click(`#l-objects [data-name="Order"]`)
				one.keys(kb.Enter, "<")
				c.prep(one)
				require.Equal(t, "Ordering.Order.customer", one.state().Ref)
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
				st = one.state()
				assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
				assert.NotContains(t, one.lastLine(), "field mv")
				assert.Equal(t, "Ordering.Order.customer", st.Ref, "the selection did not move")
				assert.Equal(t, "main", st.Focus)
				assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
				assert.Equal(t, "", st.Filter["objects"])
				assert.False(t, one.dialogOpen())
				assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
				// Idle again: input works.
				one.keys("j")
				assert.Equal(t, "Ordering.Order.lines", one.state().Ref)
			})
		}
	}
}

// / from the Fields grid shows the filtered list's actions; a toolbar
// click that writes leaves the focus on the row, not the page; a jump to
// another object's field keeps the cursor of the object it left.
func TestBrowser_DomainToolbarAndJumps(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("toolbar")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j", "j")
	require.Equal(t, "lines", one.state().Field)
	one.keys("/")
	assert.Equal(t, "+ New n", eval[string](one, `document.querySelector("#d-toolbar [data-action=new]").textContent`), "the toolbar is the list's")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.idle()

	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter)
	require.Equal(t, "lines", one.state().Field)
	one.click(`#tb-required`)
	assert.Equal(t, 1, one.state().Undo)
	active := eval[string](one, `document.activeElement.id`)
	assert.Contains(t, []string{"d-grid", "tb-required"}, active, "not the page")

	// A field problem in Customer; the problems list jumps to it.
	one.behind("object", "field", "add", "Ordering.Customer", "bad", "NoSuchType")
	one.ping()
	one.keys("!")
	one.dialog("Problems")
	one.click(`dialog[open] .problems li.error button`)
	one.closed()
	require.Equal(t, "Ordering.Customer.bad", one.state().Ref)
	one.keys(kb.Escape)
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter)
	assert.Equal(t, "lines", one.state().Field, "Order kept its row")
}
