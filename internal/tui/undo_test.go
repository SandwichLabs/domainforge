//go:build !js

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Undo and redo of several edits (a field added, an object renamed with
// its references, an object deleted) restore the files byte for byte.
func TestUndoRedo_RestoresTheFiles(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	start := modelFiles(t, h.dir)
	addNotes(h)
	h.selectObject("Ordering", "Money")
	h.press("r", "ctrl+u")
	h.typ("Amount")
	h.press("enter")
	require.True(t, h.exists("contexts/ordering/objects/amount.yaml"))
	h.selectObject("Payments", "Payment")
	h.press("d", "tab", "enter")
	require.False(t, h.exists("contexts/payments/objects/payment.yaml"))
	end := modelFiles(t, h.dir)
	require.Len(t, h.m.undo, 3)

	h.press("u")
	assert.Contains(t, h.lastLog(), "(undo: restore 2 files: contexts/ordering/flows/place-order.yaml, contexts/payments/objects/payment.yaml)")
	assert.Contains(t, h.m.toast, "Undid: object rm Payments.Payment --yes")
	h.press("u", "u")
	assert.Equal(t, start, modelFiles(t, h.dir), "three undos: as it was")
	assert.Empty(t, h.m.undo)
	require.Len(t, h.m.redo, 3)
	_, o := h.m.selObject()
	require.NotNil(t, o)

	h.press("ctrl+r", "ctrl+r", "ctrl+r")
	assert.Equal(t, end, modelFiles(t, h.dir), "three redos: as it was after")
	h.press("ctrl+r")
	assert.Equal(t, "Nothing to redo", h.m.toast)
	h.press("u", "u", "u")
	assert.Equal(t, start, modelFiles(t, h.dir))

	// A new edit drops what could be redone.
	addNotes(h)
	assert.Empty(t, h.m.redo)
}

// Undo is refused, and the history cleared, when a file it would restore
// changed on disk: at once if the poll has not noticed, with a toast when
// it has.
func TestUndo_RefusedAfterAnExternalChange(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	changed := h.read("contexts/ordering/objects/order.yaml") + "# by hand\n"
	h.write("contexts/ordering/objects/order.yaml", changed)
	h.press("u")
	assert.Contains(t, h.m.toast, "Can't undo")
	assert.Contains(t, h.m.toast, "changed")
	assert.Equal(t, changed, h.read("contexts/ordering/objects/order.yaml"), "nothing restored")
	assert.Empty(t, h.m.undo)

	h2 := newHarness(t, "checkout", 120, 36)
	addNotes(h2)
	h2.write("contexts/ordering/objects/order.yaml", h2.read("contexts/ordering/objects/order.yaml")+"# by hand\n")
	h2.send(pollTickMsg{})
	assert.Contains(t, h2.m.toast, "Undo history cleared: contexts/ordering/objects/order.yaml changed on disk")
	h2.press("u")
	assert.Equal(t, "Nothing to undo", h2.m.toast)
}
