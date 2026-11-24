//go:build !js

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// at finds text on the screen, from line from on, and returns the cell
// where it starts.
func (h *harness) at(text string, from int) (int, int) {
	h.t.Helper()
	for y, l := range strings.Split(h.frame(), "\n") {
		if y < from {
			continue
		}
		if i := strings.Index(l, text); i >= 0 {
			return ansi.StringWidth(l[:i]), y
		}
	}
	h.t.Fatalf("%q is not on the screen:\n%s", text, h.frame())
	return 0, 0
}

// click clicks the first cell of text (searched from line from on).
func (h *harness) click(text string, from int) {
	h.t.Helper()
	x, y := h.at(text, from)
	h.send(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
}

func (h *harness) wheel(text string, from int, down bool) {
	h.t.Helper()
	x, y := h.at(text, from)
	b := tea.MouseWheelUp
	if down {
		b = tea.MouseWheelDown
	}
	h.send(tea.MouseWheelMsg{X: x + 1, Y: y, Button: b})
}

func TestMouse_WorkspaceTabsAndCounts(t *testing.T) {
	for _, sz := range [][2]int{{120, 36}, {80, 24}, {60, 20}} {
		h := newHarness(t, "checkout", sz[0], sz[1])
		for i, n := range workspaceNames {
			label := n
			if sz[0] < 64 {
				label = n[:4]
			}
			h.click(" "+label+" ", 1)
			assert.Equal(t, i, h.m.ws, "%d×%d: a click on %s", sz[0], sz[1], n)
		}
		h.press("g", "s")
		x, _ := h.at("✖ 0", 0)
		h.send(tea.MouseClickMsg{X: x, Y: 0, Button: tea.MouseLeft})
		assert.Equal(t, overlayProblems, h.m.overlay, "%d×%d: the header's counts open the problems", sz[0], sz[1])
	}
}

func TestMouse_Domain(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	// A main tab: it focuses the main pane on that tab.
	h.click(" Rules ", 3)
	assert.Equal(t, "Rules", h.m.curTabName())
	assert.Equal(t, focusMain, h.m.focus)
	h.click(" Life ", 3)
	require.True(t, h.m.inTab("Lifecycle"))
	h.wheel("Draft", 5, true)
	assert.Equal(t, 1, h.m.lcCur.row, "the wheel moves the lifecycle's cursor")
	// A row of a list: it focuses the list and selects the row.
	h.click("Money", 3)
	assert.Equal(t, pObjects, h.m.focus)
	_, o := h.m.selObject()
	assert.Equal(t, "Money", o.Name)

	// Short labels at 80 columns, side by side.
	h = newHarness(t, "checkout", 80, 24)
	orderFields(h)
	h.click(" Life ", 3)
	assert.Equal(t, "Lifecycle", h.m.curTabName())
	// Eight tabs do not fit: the row shows the run around the active one.
	h.click(" Srcs ", 3)
	assert.Equal(t, "Sources", h.m.curTabName())
}

func TestMouse_Schema(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "Order")
	h.press("s")
	require.NotEmpty(t, h.m.sch.res)
	require.Greater(t, len(h.m.sch.res), 1)
	second := h.m.sch.res[1].Label
	x, y := h.at("  "+second+" ", 5)
	h.send(tea.MouseClickMsg{X: x + 3, Y: y, Button: tea.MouseLeft})
	assert.Equal(t, sSearch, h.m.sch.focus)
	assert.Equal(t, 1, h.m.sch.cursor)
	h.send(tea.MouseWheelMsg{X: x + 3, Y: y, Button: tea.MouseWheelDown})
	assert.Equal(t, 2, h.m.sch.cursor)

	// The main pane's tabs.
	h.press("<")
	tabs := h.m.schemaTabs()
	require.Greater(t, len(tabs), 1)
	h.click(" "+tabs[1]+" ", 3)
	assert.Equal(t, focusMain, h.m.sch.focus)
	assert.Equal(t, tabs[1], h.m.curSchemaTab())

	// In this project lists the mapped terms: a click selects one.
	h.click("[3] In this project", 2)
	assert.Equal(t, sProject, h.m.sch.focus)
	rows := h.m.projectRows()
	require.Greater(t, len(rows), 1)
	h.click(rows[1].id, h.m.rects[sProject].y)
	assert.Equal(t, 1, h.m.sch.pCursor)
	assert.Equal(t, sProject, h.m.sch.focus)
}

// A click on a search result waits while the results shown are not the
// current query's, like the keys that act on a result.
func TestMouse_SchemaClickWaitsForResults(t *testing.T) {
	o, db := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "Order")
	h.press("s")
	require.Greater(t, len(h.m.sch.res), 1)
	second := h.m.sch.res[1].Label
	x, y := h.at(second, 4)
	before := db.searches.Load()
	h.press("/")
	h.hold()
	h.typ("x") // the query changed: the results shown are stale
	h.press("esc")
	h.send(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	assert.NotEmpty(t, h.m.keybuf, "the click waits for the current query's results")
	h.release()
	h.send(searchTickMsg{seq: h.m.sch.seq})
	assert.Greater(t, db.searches.Load(), before)
	assert.Empty(t, h.m.keybuf)
}

func TestMouse_Generate(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	genDiff(h)
	files := h.m.genFiles()
	require.Greater(t, len(files), 1)
	h.click(files[1].Path, 3)
	assert.Equal(t, gOutputs, h.m.gw.focus)
	assert.Equal(t, files[1].Path, h.m.gw.outCur.key)
	h.click(" Lint ", 2)
	assert.Equal(t, tabLint, h.m.gw.tab)
	assert.Equal(t, focusMain, h.m.gw.focus)
	h.click(" Diff ", 2)
	assert.Equal(t, tabDiff, h.m.gw.tab)
	h.click(files[0].Path, 3) // a changed file: its diff has rows
	row := h.m.gw.row
	x, y := h.at(" Diff ", 2)
	h.send(tea.MouseWheelMsg{X: x + 10, Y: y + 4, Button: tea.MouseWheelDown})
	assert.Equal(t, row+1, h.m.gw.row, "the wheel moves the diff's cursor")
	h.click("[1] Targets", 2)
	assert.Equal(t, gTargets, h.m.gw.focus)
}

// The mouse does nothing while a form, dialog or overlay is open.
func TestMouse_OnlyInNormalMode(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("2", "n")
	require.NotNil(t, h.m.form)
	h.send(tea.MouseClickMsg{X: 5, Y: 1, Button: tea.MouseLeft})
	assert.Equal(t, wsDomain, h.m.ws)
	h.press("esc")
	h.press("?")
	h.send(tea.MouseClickMsg{X: 5, Y: 1, Button: tea.MouseLeft})
	assert.Equal(t, wsDomain, h.m.ws)
}

// Each kind of item keeps the main tab it was last on for the session, in
// every workspace: another item of the kind opens on it, other kinds keep
// theirs, and switching workspaces forgets nothing.
func TestTabs_RememberedPerItemKind(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "Order")
	h.press("enter")
	toLifecycle(h)
	h.press("]") // Rules
	require.Equal(t, "Rules", h.m.curTabName())
	h.press("1", "enter", "]") // a context: its own tabs
	require.Equal(t, "Context map", h.m.curTabName())

	h.press("g", "s")
	h.press("enter", "]") // the type's Properties
	schemaTab := h.m.curSchemaTab()
	require.NotEqual(t, "Definition", schemaTab)
	h.press("g", "o")
	h.press("enter", "]", "]", "]") // Lint
	require.Equal(t, tabLint, h.m.gw.tab)

	h.press("g", "d")
	h.selectObject("Ordering", "Customer")
	h.press("enter")
	assert.Equal(t, "Rules", h.m.curTabName(), "another object opens on the object tab last used")
	h.press("1", "enter")
	assert.Equal(t, "Context map", h.m.curTabName())
	h.press("g", "s")
	assert.Equal(t, schemaTab, h.m.curSchemaTab())
	h.press("g", "o")
	assert.Equal(t, tabLint, h.m.gw.tab)
}

// The wheel waits behind a write like a key: it acts on what the write
// leaves, in order.
func TestMouse_WheelWaitsBehindAWrite(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	require.Equal(t, "s:lifecycle/Draft", h.m.lcCur.key)
	h.press("n")
	h.typ("OnHold")
	h.hold()
	h.press("enter")
	x, y := h.at("Placed", 5)
	h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})
	require.Len(t, h.m.keybuf, 1, "held")
	h.release()
	assert.Equal(t, "s:lifecycle/Refunded", h.m.lcCur.key, "the wheel moved up from the new state, after the write")
}

// A wheel flood while busy never pushes typed keys out of the buffer.
func TestMouse_WheelFloodKeepsKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press("n")
	h.typ("OnHold")
	h.hold()
	h.press("enter")
	x, y := h.at("Placed", 5)
	for range maxHeld + 50 {
		h.send(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})
	}
	h.press("T")
	assert.Len(t, h.m.keybuf, maxWheelHeld+1, "16 wheel notches and the key")
	assert.Empty(t, h.m.toast, "nothing was dropped but wheel notches")
	h.release()
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Draft' --terminal", h.lastLog(),
		"the held T ran, on the state the wheel reached")
}
