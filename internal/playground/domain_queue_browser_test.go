//go:build browser

package playground

// The busy queue's replay rules, driven by real CDP keys and mouse events:
// held verbs act only on the element they were typed for, held clicks
// carry their element, focus leaving the workspace drops the queue, keys
// after a held / or : are text, the key after a held g is its argument.

import (
	"context"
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
	ctx, cancel := context.WithTimeout(b.ctx, wait)
	defer cancel()
	require.NoError(b.t, chromedp.Do(ctx, chromedp.Click(chromedp.CSS(css))), "click %s", css)
}

// movedOrder moves Ordering.Order to Payments and puts the cursor on
// Payments.Order.customer in the Fields grid.
func movedOrder(t *testing.T, one tab) {
	t.Helper()
	one.click(`#l-objects [data-name="Order"]`)
	one.keys("m")
	one.dialog("Move object Ordering.Order")
	one.fill(map[string]string{"to": "Payments"})
	one.closed()
	require.Equal(t, "Payments.Order", one.state().Ref)
	one.keys(kb.Enter, "j")
	require.Equal(t, "Payments.Order.customer", one.state().Ref)
}

// A held verb acts only on the element it was typed for: the undo moves
// Order back to Ordering and the cursor lands on Payments.Payment, so the
// J typed for Payments.Order.customer is dropped, not run on Payment; with
// navigation held before it, the whole queue goes.
func TestBrowser_DomainQueueTarget(t *testing.T) {
	s := newSession(t)
	for _, keys := range []string{"J", "jJ"} {
		one := s.tab(t, nil)
		one.checkout("target" + map[string]string{"J": "a", "jJ": "b"}[keys])
		movedOrder(t, one)
		files := len(eval[[]string](one, `[...document.querySelectorAll("#output .entry.action")].map(e => e.textContent)`))
		one.hold()
		one.press("u")
		poll[bool](one, `dfPage.domain.state.writing`, wait)
		one.do(chromedp.KeyEvent(keys))
		require.Equal(t, len(keys), one.state().Queued)
		one.release()
		one.idle()
		st := one.state()
		assert.Contains(t, one.lastLine(), "(undo: restore", keys)
		assert.NotContains(t, one.lastLine(), "field mv", keys)
		assert.Contains(t, st.Toast, "dropped", keys)
		assert.Equal(t, files+1, len(eval[[]string](one, `[...document.querySelectorAll("#output .entry.action")].map(e => e.textContent)`)), "only the undo ran (%s)", keys)
	}
}

// Clicks during a write are held in order with the keys; one whose element
// went with the write is dropped with what follows it.
func TestBrowser_DomainQueueClicks(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("clicks")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j")
	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.rawClick(`#l-objects [data-name="Money"]`)
	st := one.state()
	assert.Equal(t, 1, st.Queued, "the click is held")
	assert.Equal(t, "Ordering.Order.customer", st.Ref)
	one.release()
	one.idle()
	st = one.state()
	assert.Equal(t, "Ordering.Money", st.Ref, "then it ran")
	assert.Equal(t, "objects", st.Focus)

	// A click on a row the held delete removes.
	one.keys("n")
	one.dialog("New object in Ordering")
	one.fill(map[string]string{"name": "Scratch", "kind": "value_object"})
	one.closed()
	one.keys("d")
	one.dialog("Delete object Ordering.Scratch?")
	one.hold()
	one.rawClick(`dialog[open] [data-action=confirm]`)
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.rawClick(`#l-objects [data-name="Scratch"]`)
	one.press("e")
	require.Equal(t, 2, one.state().Queued)
	one.release()
	one.idle()
	st = one.state()
	assert.False(t, one.dialogOpen(), "the e after it was dropped too")
	assert.Contains(t, st.Toast, "row clicked during the write is gone")
	assert.NotEqual(t, "Ordering.Scratch", st.Ref)
}

// Focus leaving the workspace during the write drops the queue: nothing
// held is replayed, and what is typed in the command bar stays there.
func TestBrowser_DomainQueueFocusLeaves(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("leave")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j")
	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.press("j", "e")
	require.Equal(t, 2, one.state().Queued)
	one.rawClick(`#cmd`)
	one.do(chromedp.KeyEvent("xy"))
	st := one.state()
	assert.Equal(t, 0, st.Queued)
	assert.Contains(t, st.Toast, "focus left the workspace")
	one.release()
	one.idle()
	assert.Equal(t, "customer", one.state().Field, "the held j did not run")
	assert.False(t, one.dialogOpen(), "nor the e")
	assert.Equal(t, "xy", eval[string](one, `document.getElementById("cmd").value`))
}

// After a held / every key is the filter's text (r and d are letters,
// Backspace deletes); after a held : the palette's; after a held g the
// next key is its argument, never a verb.
func TestBrowser_DomainQueueText(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("text")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j") // customer

	one.hold()
	one.press(" ") // a forward edit
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.do(chromedp.KeyEvent("/Orr"))
	one.press(kb.Backspace, "d", "e", "r", kb.Enter)
	one.release()
	one.idle()
	st := one.state()
	assert.Equal(t, "Order", st.Filter["objects"], "the keys after / were its text")
	assert.False(t, one.dialogOpen(), "r and d were letters")
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`), "Enter left the filter")

	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j")
	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.do(chromedp.KeyEvent(":Payments.Payment"))
	one.press(kb.Enter)
	one.release()
	one.idle()
	assert.False(t, one.dialogOpen())
	assert.Equal(t, "Payments.Payment", one.state().Ref, "the palette got the text and the Enter")

	// g d after a delete: the d is the prefix's argument, not a delete
	// of the element that went.
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="Money"]`)
	one.keys("d")
	one.dialog("Delete object Ordering.Money?")
	one.hold()
	one.rawClick(`dialog[open] [data-action=confirm]`)
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.press("g", "d")
	one.release()
	one.idle()
	st = one.state()
	assert.False(t, one.dialogOpen())
	assert.NotContains(t, st.Toast, "dropped")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.True(t, eval[bool](one, `document.getElementById("g-pending").hidden`))
}

// / from the Fields grid shows the filtered list's actions; a toolbar
// click that writes leaves the focus on the row, not the page; a jump to
// another object's field keeps the cursor of the object it left.
func TestBrowser_DomainToolbarAndJumps(t *testing.T) {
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
