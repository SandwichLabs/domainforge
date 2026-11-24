//go:build !js

package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// batchHarness opens Schema on the checkout example with Order unmapped,
// the database ready.
func batchHarness(t *testing.T, w, hgt int) *harness {
	t.Helper()
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", w, hgt, o)
	unmapOrder(t, h)
	h.press("g", "s")
	require.Equal(t, wsSchema, h.m.ws)
	require.Equal(t, dbReady, h.m.sch.status)
	return h
}

func batchTargets(h *harness) []string {
	var out []string
	for _, r := range h.m.sch.batch.rows {
		out = append(out, r.Target)
	}
	return out
}

func TestBatch_SuggestAllThenMapARow(t *testing.T) {
	h := batchHarness(t, 120, 36)
	h.press("b")
	require.NotNil(t, h.m.form)
	h.press("enter") // (all contexts)
	v := &h.m.sch.batch
	require.True(t, v.on)
	assert.Equal(t, "domainforge schema suggest --all", h.lastLog(), "one read, logged")
	require.Contains(t, batchTargets(h), "Ordering.Order", "the unmapped object is a row")
	f := h.frame()
	assert.Contains(t, f, "Suggested mappings")
	assert.Contains(t, f, "Ordering.Order")

	for v.row() == nil || v.row().Target != "Ordering.Order" {
		h.press("j")
	}
	want := batchCands(v.row())[v.shown(v.row())][0]
	h.press("space")
	assert.Equal(t, "domainforge schema map Ordering.Order "+want, h.lastLog())
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "schema: "+want+"\n")
	// The write's reload reads the batch again (not logged): Order is no
	// longer a row, its unmapped fields are.
	assert.True(t, h.m.batchCurrent())
	assert.NotContains(t, batchTargets(h), "Ordering.Order")
	assert.True(t, strings.HasPrefix(v.row().Target, "Ordering."), "the cursor stays near where it was: %s", v.row().Target)
	assert.Equal(t, "domainforge schema map Ordering.Order "+want, h.lastLog())

	// esc leaves it.
	h.press("esc")
	assert.False(t, h.m.sch.batch.on)
}

// TestBatch_HeldSpaceWaitsForTheRows: space typed while the batch is
// loading waits for its rows, then maps the row they show.
func TestBatch_HeldSpaceWaitsForTheRows(t *testing.T) {
	h := batchHarness(t, 120, 36)
	first, err := core.SchemaSuggest().Run(context.Background(), h.m.o.Deps, core.SchemaSuggestIn{All: true})
	require.NoError(t, err)
	require.NotEmpty(t, first.Data.Targets)
	r := first.Data.Targets[0]
	want := batchCands(&r)[0][0]

	h.hold()
	h.press("b", "enter")
	require.True(t, h.m.sch.batch.loading)
	h.press("space")
	for _, e := range h.m.log {
		assert.NotContains(t, e.line, "schema map", "nothing maps before the rows land")
	}
	h.release()
	assert.Contains(t, logLines(h), "domainforge schema map "+r.Target+" "+want, "space mapped the first row as shown")
	assert.NotContains(t, batchTargets(h), r.Target, "read again after the map")
}

// TestBatch_LatestLoadWins: a load superseded by another (a new scope)
// is dropped when it lands, whatever the order.
func TestBatch_LatestLoadWins(t *testing.T) {
	h := batchHarness(t, 120, 36)
	h.hold()
	h.press("b", "enter") // all
	h.press("b")          // the scope form again, while the first load is held
	require.NotNil(t, h.m.form)
	h.press("ctrl+u")
	h.typ("Payments")
	h.press("enter")
	held := h.held
	h.held = nil
	h.holding = false
	// Deliver the second (Payments) first, then the first (all).
	for i := len(held) - 1; i >= 0; i-- {
		h.run(held[i])
	}
	v := &h.m.sch.batch
	assert.Equal(t, "Payments", v.scope)
	for _, tg := range batchTargets(h) {
		assert.True(t, strings.HasPrefix(tg, "Payments."), "only the latest scope's rows: %s", tg)
	}
}

// TestBatch_StaleRowsWaitForTheSnapshot: after a change on disk the rows
// are not the snapshot's: space waits until they are read again.
func TestBatch_StaleRowsWaitForTheSnapshot(t *testing.T) {
	h := batchHarness(t, 120, 36)
	h.press("b", "enter")
	require.True(t, h.m.batchCurrent())
	h.m.snap.gen++ // the snapshot moved (a reload of a change on disk)
	assert.False(t, h.m.batchCurrent())
	assert.True(t, h.m.schWaits(keyMsg("space")), "space waits")
	assert.False(t, h.m.schWaits(keyMsg("esc")), "esc leaves at once")
	h.hold()
	h.send(keyMsg("j")) // any message runs wants(): the batch is read again
	h.release()
	assert.True(t, h.m.batchCurrent())
}

func TestBatch_BudgetWarningAndTooLarge(t *testing.T) {
	h := batchHarness(t, 80, 24)
	h.press("b", "enter")
	v := &h.m.sch.batch
	v.warns = []contract.Problem{{Code: core.CodeSuggestUnfinished, Severity: contract.SeverityWarning, Message: "the 30 s budget ran out: 3 rows not reached"}}
	assert.Contains(t, h.frame(), "budget ran out")

	v.err = []contract.Problem{{Code: core.CodeSuggestTooLarge, Severity: contract.SeverityError, Message: "250 rows; at most 200"}}
	f := h.frame()
	assert.Contains(t, f, "250 rows")
	assert.Contains(t, f, "b picks one context")
}

func TestBatch_SmallTerminals(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {70, 20}} {
		h := batchHarness(t, sz[0], sz[1])
		h.press("b", "enter")
		f := h.frame()
		lines := strings.Split(f, "\n")
		assert.Len(t, lines, sz[1])
		for _, l := range lines {
			assert.LessOrEqual(t, width(l), sz[0])
		}
		assert.Contains(t, f, "Ordering.Ord", "%dx%d", sz[0], sz[1])
	}
}

// TestBatch_Mouse: the wheel over the batch moves its cursor, and a
// stale search never holds space there.
func TestBatch_Mouse(t *testing.T) {
	h := batchHarness(t, 120, 36)
	h.press("b", "enter")
	require.Zero(t, h.m.sch.batch.cur.row)
	h.wheel("Suggested mappings", 0, true)
	assert.Equal(t, 1, h.m.sch.batch.cur.row)
	assert.True(t, h.m.sch.batch.on, "the wheel never leaves the view")
	h.m.sch.debouncing = true // a search edit pending
	assert.False(t, h.m.schWaits(keyMsg("space")), "the batch's rows are current: space acts")
}
