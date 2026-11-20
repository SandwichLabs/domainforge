//go:build !js

package tui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// paletteLabels are the palette's commands for what is focused, with their
// keys.
func paletteLabels(h *harness) string {
	h.t.Helper()
	h.press(":")
	var labels []string
	for _, it := range h.m.paletteItems() {
		labels = append(labels, it.label+" | "+it.cli)
	}
	h.press("esc")
	return strings.Join(labels, "\n")
}

// The palette names the element each Lifecycle and Rules verb acts on,
// and offers no verb whose key does something else in the tab.
func TestPalette_LifecycleAndRulesVerbs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press("j") // Placed
	labels := func() []string {
		var out []string
		for _, c := range h.m.domainCommands() {
			out = append(out, c.label+" ["+c.key+"]")
		}
		return out
	}
	l := labels()
	assert.Contains(t, l, "Add a state to Ordering.Order#lifecycle [n]")
	assert.Contains(t, l, "Toggle terminal on Ordering.Order#lifecycle/Placed [T]")
	assert.Contains(t, l, "Delete state Ordering.Order#lifecycle/Placed [d]")
	for _, x := range l {
		assert.NotContains(t, x, "New object", "n adds a state here")
		assert.NotContains(t, x, "Delete object", "d removes the state here")
	}
	h.press("]")
	l = labels()
	assert.Contains(t, l, "Add a rule to Ordering.Order [n]")
	assert.Contains(t, l, "Run R-001's tests [t]")
	for _, x := range l {
		assert.NotContains(t, x, "Spec lines", "t runs the tests here")
		assert.NotContains(t, x, "(Trace)")
	}
}

// Palette verbs are labelled from the element the key acts on: from
// Generate, the Domain selection; in the Fields table, the field.
func TestPalette_VerbsNameWhatTheyActOn(t *testing.T) {
	find := func(h *harness, key string) palItem {
		h.t.Helper()
		for _, it := range h.m.paletteCommands() {
			if it.key == key && strings.HasPrefix(it.id, "cmd:"+strconv.Itoa(wsDomain)+":") {
				return it
			}
		}
		h.t.Fatalf("no %s command", key)
		return palItem{}
	}
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Money")
	h.press("g", "o", ":")
	it := find(h, "d")
	assert.Equal(t, "Delete object Ordering.Money", it.label)
	assert.Equal(t, "domainforge rm Ordering.Money --yes", it.cli)
	h.typ("delete object ordering.money")
	h.press("enter")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete object Ordering.Money?", h.m.confirm.title)
	h.press("esc")

	h2 := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h2)
	h2.press("g", "o", ":")
	it = find(h2, "d")
	assert.Equal(t, "Delete field Ordering.Order.placedAt", it.label)
	assert.Equal(t, "domainforge rm Ordering.Order.placedAt --yes", it.cli)
	assert.Equal(t, "Rename field Ordering.Order.placedAt", find(h2, "r").label)
	h2.typ("delete field")
	h2.press("enter")
	require.NotNil(t, h2.m.confirm)
	assert.Equal(t, "Delete field Ordering.Order.placedAt?", h2.m.confirm.title)
	h2.press("esc")

	// A term: no object verbs.
	h3 := newHarness(t, "checkout", 120, 36)
	h3.press("3", ":")
	for _, it := range h3.m.paletteCommands() {
		assert.NotEqual(t, "m", it.key, it.label)
	}
}

// Undo in the palette shows what the log will.
func TestPalette_UndoShowsTheLogLine(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	h.press(":")
	h.typ("undo")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "u", items[0].key)
	assert.Equal(t, "(undo: restore 1 file: contexts/ordering/objects/order.yaml)", items[0].cli)
	h.press("enter")
	assert.Equal(t, items[0].cli, h.lastLog())
}

// The palette lists Flows' verbs for what the keys would act on, with
// their CLI forms, and runs them as the key.
func TestPalette_FlowsVerbs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press(":")
	var labels []string
	for _, it := range h.m.paletteItems() {
		labels = append(labels, it.label+" | "+it.cli)
	}
	all := strings.Join(labels, "\n")
	assert.Contains(t, all, "Add a transition from Ordering.Order#lifecycle/Placed | domainforge machine transition add 'Ordering.Order#lifecycle' Placed '<To>' --event '<Event>'")
	assert.Contains(t, all, "Simulate from Ordering.Order#lifecycle/Placed | domainforge machine simulate 'Ordering.Order#lifecycle' --from Placed --event '<Event>'")
	assert.Contains(t, all, "Rename state Ordering.Order#lifecycle/Placed")
	assert.Contains(t, all, "Go to Flows")
	h.typ("simulate from")
	h.press("enter")
	assert.Nil(t, h.m.pal)
	require.NotNil(t, h.m.form, "it ran x")
	assert.Equal(t, "Next event in Placed", h.m.form.title)
}

// The palette: fuzzy over commands (key and CLI form) and elements; enter
// runs a command as its key or jumps to an element; q is text in it.
func TestPalette_RunAndJump(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press(":")
	assert.Equal(t, modePalette, h.m.mode())
	h.typ("dry run every")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Dry run every target", items[0].label)
	assert.Equal(t, "domainforge gen all --dry-run", items[0].cli)
	assert.Contains(t, h.frame(), "PALETTE")
	h.press("enter")
	assert.Nil(t, h.m.pal)
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.Equal(t, "domainforge gen all --dry-run", h.lastLog())

	h.press("ctrl+p")
	h.typ("orderline q")
	assert.False(t, h.quit, "q is text in the palette")
	for range 2 {
		h.press("backspace")
	}
	items = h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Ordering.OrderLine", items[0].label, "fuzzy")
	h.press("enter")
	assert.Equal(t, wsDomain, h.m.ws)
	_, o := h.m.selObject()
	assert.Equal(t, "OrderLine", o.Name)

	h.press(":")
	items = h.m.paletteItems()
	assert.Equal(t, grpRecent, items[0].group, "recent picks first")
	assert.Equal(t, "Ordering.OrderLine", items[0].label)
	h.press("esc")
	assert.Nil(t, h.m.pal)
}

// tab previews an element behind the palette without closing it.
func TestPalette_TabPreviews(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press(":")
	h.typ("REQ-002")
	h.press("tab")
	require.NotNil(t, h.m.pal)
	assert.Equal(t, "REQ-002", h.m.selRef())
}

// A palette command waits like its key: w from the palette after a model
// change writes the dry run of the change, not the one shown before it.
func TestPalette_CommandWaitsForTheDryRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "g", "d")
	addNotes(h)
	h.press(":")
	h.typ("write the generated")
	h.press("enter")
	assert.Contains(t, h.read("gen/openapi.yaml"), "notes:")
}
