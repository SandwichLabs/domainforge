//go:build browser

package playground

// The busy rule in Schema, closed-ended as Domain's
// (domain_busy_browser_test.go): every way input reaches the Schema
// workspace (a verb, a navigation key, a click on a result, a search mode,
// the disabled Map button, a Properties checkbox, a palette command, the g
// prefix, /) while it is busy for each reason (its own write, undo, redo,
// a ping from another tab's write, the lock arriving, a command-bar run
// that writes and one that does not). The worker's replies are held while
// the input is sent; the input is ignored: no write, no change of
// selection, query, mode, checkbox or workspace, a count in the status;
// once idle, input works.

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrowser_SchemaBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	w := busyOn{state: "schema", wsTab: "ws-tab-schema", focus: "sc-props"}
	key := w.key
	toggled := func(one tab) { one.skeys("<", " ", "m") } // an undo entry
	causes := append([]cause{
		{name: "own", writes: 1, prep: func(one tab) { one.skeys("<", " ") }, start: key("m")},
		{name: "undo", writes: 1, prep: toggled, start: key("u")},
		{name: "redo", writes: 1, prep: func(one tab) { toggled(one); one.skeys("u") }, start: key("U")},
	}, w.common(nil)...)
	triggers := []trigger{
		{name: "verb", counted: true, input: func(one tab) { one.press("a") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", kb.ArrowLeft, "1") }},
		{name: "result", counted: true, input: func(one tab) { one.rawClick(`#l-results [data-id="schema:OrderItem"]`) }},
		{name: "mode", counted: true, input: func(one tab) { one.rawClick(`#modes [data-mode="keyword"]`) }},
		{name: "mapbutton", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("sc-map").disabled`), "write buttons are disabled")
			one.rawClick(`#sc-map`)
		}},
		{name: "checkbox", counted: true, input: func(one tab) { one.rawClick(`#pc-1`) }},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Accept all"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "d") }},
		{name: "problems", counted: true, input: func(one tab) { one.press("!") }},
		{name: "slash", counted: true, input: func(one tab) { one.do(chromedp.KeyEvent("/Ord")) }},
	}
	busyMatrix(t, causes, triggers, 70, func(c cause) tab {
		one := s.tab(t, nil)
		one.mappingView("sbusy-" + c.name)
		return one
	}, func(one tab, c cause, tr trigger) {
		t := one.t
		one.do(chromedp.Focus(chromedp.ID("sc-props")))
		if c.prep != nil {
			c.prep(one)
		}
		one.skeys("<")
		st := one.sch()
		require.Equal(t, "main", st.Focus)
		require.Equal(t, "Properties", st.Tab)
		require.Equal(t, "orderNumber", st.Rows[1].Field)
		query, mode, sel, want1 := st.Query, st.Mode, st.Sel, st.Rows[1].Want
		before := one.actions()
		one.hold()
		c.start(one)
		tr.input(one)
		st = one.sch()
		if tr.counted {
			assert.Greater(t, st.Ignored, 0)
			assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
		}
		assert.False(t, one.dialogOpen(), "nothing opened")
		one.release()
		one.settled()
		poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
		st = one.sch()
		assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
		assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`))
		assert.Equal(t, query, st.Query)
		assert.Equal(t, mode, st.Mode)
		assert.Equal(t, sel, st.Sel, "the selected result did not move")
		assert.Equal(t, 0, st.Prow, "the Properties cursor did not move")
		assert.Equal(t, "main", st.Focus)
		assert.Equal(t, want1, st.Rows[1].Want, "the checkbox did not change")
		assert.NotEqual(t, "q", eval[string](one, `document.activeElement.id`))
		assert.False(t, one.dialogOpen())
		assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
		// Idle again: input works.
		one.skeys("j")
		assert.Equal(t, 1, one.sch().Prow)
	})
}
