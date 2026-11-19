//go:build browser

package playground

// The busy rule as a closed matrix: every way input reaches the Domain
// workspace during a write (a verb key, a click, a toolbar button, a
// palette command, the g prefix, filter text, s) against every kind of
// write or reload it can wait behind (the workspace's own forward edit,
// undo, redo, a ping from another tab's write, the lock arriving, a
// command-bar write). Real CDP keys and clicks; the worker's replies are
// held while the input is typed. Each cell asserts the writes sent (count
// and line) and the notice.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (b tab) actions() int {
	return eval[int](b, `document.querySelectorAll("#output .entry.action").length`)
}

type busyCause struct {
	name   string
	writes int // the workspace writes the cause itself sends
	prep   func(one tab)
	start  func(one tab)
	drops  string // the notice when the queue is dropped; "" for forward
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
	undoable := func(one tab) { one.keys("j", "j", " ", "<", "j") } // lines toggled; back on customer
	return []busyCause{
		{name: "forward", writes: 1, prep: func(one tab) { one.keys("j") }, start: key(" ")},
		{name: "undo", writes: 1, prep: undoable, start: key("u"), drops: "An undo or redo ran first"},
		{name: "redo", writes: 1, prep: func(one tab) { undoable(one); one.keys("u") }, start: key("U"), drops: "An undo or redo ran first"},
		{name: "ping", prep: func(one tab) { one.keys("j") }, start: func(one tab) { status(one, `{files: "changed"}`) }, drops: "changed outside the workspace"},
		{name: "lock", prep: func(one tab) { one.keys("j") }, start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }, drops: "changed outside the workspace"},
		{name: "cmdbar", prep: func(one tab) { one.keys("j") }, start: func(one tab) {
			one.do(chromedp.SetValue(chromedp.ID("cmd"), "term add Zed"), chromedp.Click(chromedp.ID("run")))
			poll[bool](one, `!!dfPage.running`, wait)
			one.rawClick(`#ws-tab-domain`)
			one.do(chromedp.Focus(chromedp.ID("d-grid")))
		}, drops: "changed outside the workspace"},
	}
}

const mvCustomer = "domainforge object field mv Ordering.Order.customer --after lines"

type busyTrigger struct {
	name  string
	input func(one tab)
	// forward: what replaying it does behind a forward edit; writes is the
	// writes it sends.
	writes  int
	forward func(t *testing.T, one tab)
}

func busyTriggers() []busyTrigger {
	return []busyTrigger{
		{name: "verb", input: func(one tab) { one.press("J") }, writes: 1, forward: func(t *testing.T, one tab) {
			assert.Equal(t, mvCustomer, one.lastLine())
		}},
		{name: "click", input: func(one tab) { one.rawClick(`#l-objects [data-name="Money"]`) }, forward: func(t *testing.T, one tab) {
			assert.Equal(t, "Ordering.Money", one.state().Ref)
		}},
		{name: "toolbar", input: func(one tab) { one.rawClick(`#tb-down`) }, writes: 1, forward: func(t *testing.T, one tab) {
			assert.Equal(t, mvCustomer, one.lastLine())
		}},
		{name: "palette", input: func(one tab) {
			one.do(chromedp.KeyEvent(":Move field down"))
			one.press(kb.Enter)
		}, writes: 1, forward: func(t *testing.T, one tab) {
			assert.Equal(t, mvCustomer, one.lastLine())
			assert.False(t, one.dialogOpen())
		}},
		{name: "gprefix", input: func(one tab) { one.press("g", "c") }, forward: func(t *testing.T, one tab) {
			assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
		}},
		{name: "text", input: func(one tab) { one.do(chromedp.KeyEvent("/Ord")) }, forward: func(t *testing.T, one tab) {
			assert.Equal(t, "Ord", one.state().Filter["objects"])
		}},
		{name: "s", input: func(one tab) { one.press("s", "j") }, forward: func(t *testing.T, one tab) {
			assert.Contains(t, one.state().Toast, "The focus left the workspace: 1 held event dropped")
			assert.Equal(t, "schema search type:Order --for Ordering.Order", eval[string](one, `document.getElementById("cmd").value`))
		}},
	}
}

func TestBrowser_DomainBusyMatrix(t *testing.T) {
	s := newSession(t)
	for _, c := range busyCauses() {
		one := s.tab(t, nil)
		for _, tr := range busyTriggers() {
			name := c.name + "-" + tr.name
			t.Run(name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.checkout(strings.ToLower(name))
				one.click(`#l-objects [data-name="Order"]`)
				one.keys(kb.Enter)
				c.prep(one)
				require.Equal(t, "Ordering.Order.customer", one.state().Ref)
				before := one.actions()
				one.hold()
				c.start(one)
				tr.input(one)
				require.Greater(t, one.state().Queued, 0, "held")
				one.release()
				one.idle()
				st := one.state()
				if c.drops == "" {
					assert.Equal(t, before+c.writes+tr.writes, one.actions(), "writes")
					tr.forward(t, one)
					if tr.name != "s" {
						assert.NotContains(t, st.Toast, "dropped")
					}
					return
				}
				assert.Equal(t, before+c.writes, one.actions(), "only the cause wrote")
				assert.NotContains(t, one.lastLine(), "field mv")
				assert.Contains(t, st.Toast, c.drops)
				assert.Contains(t, st.Toast, "dropped")
				assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
				assert.Equal(t, "", st.Filter["objects"])
				assert.NotEqual(t, "Ordering.Money", st.Ref)
				assert.False(t, one.dialogOpen())
				if tr.name == "s" {
					assert.NotContains(t, eval[string](one, `document.getElementById("cmd").value`), "schema search")
				}
			})
		}
	}
}

// A g pending from before the write is not the held input's prefix: the
// held g is, so the space after it is its argument, not a write. Past the
// cap everything is dropped until idle, so text after an overflow never
// turns into verbs.
func TestBrowser_DomainBusyPrefixAndOverflow(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("prefix")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j")
	before := one.actions()
	one.hold()
	one.press("g") // pending, then a write from the toolbar
	one.rawClick(`#tb-required`)
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.do(chromedp.Focus(chromedp.ID("d-grid"))) // space on the button would press it
	one.press("g", " ")
	one.release()
	one.idle()
	assert.Equal(t, before+1, one.actions(), "only the toolbar's write")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))

	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.do(chromedp.KeyEvent("/" + strings.Repeat("x", 64) + "d"))
	assert.Contains(t, one.state().Toast, "Too much input")
	one.release()
	one.idle()
	assert.False(t, one.dialogOpen(), "the d after the overflow is not a delete")
	assert.Equal(t, "", one.state().Filter["objects"])
	assert.Equal(t, before+2, one.actions(), fmt.Sprintf("toggles only: %s", one.lastLine()))
}
