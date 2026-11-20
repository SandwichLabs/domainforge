//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The problems overlay: enter goes to the element, . applies a fix.
func TestProblems_JumpAndQuickFix(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("2", "n")
	h.typ("Basket")
	h.press("enter", "right", "enter", "tab", "enter") // an entity with no aggregate
	h.press("!")
	ps := h.m.problemList()
	i := -1
	for j, p := range ps {
		if p.Code == "ddd.entity_without_aggregate" {
			i = j
		}
	}
	require.GreaterOrEqual(t, i, 0)
	for range i {
		h.press("j")
	}
	h.press("enter")
	assert.Equal(t, overlayNone, h.m.overlay)
	assert.Equal(t, focusMain, h.m.focus)
	_, o := h.m.selObject()
	assert.Equal(t, "Basket", o.Name)

	h.press("!")
	for range i {
		h.press("j")
	}
	h.press(".") // Ordering has two aggregates: the edit form opens
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit Ordering.Basket", h.m.form.title)
}

// The problems panel lists gen.* findings after validate's; enter on one
// opens Generate's Lint; f filters by severity.
func TestProblems_PanelGenFindingsAndFilter(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "!")
	ps := h.m.problemList()
	i := -1
	for j, p := range ps {
		if strings.HasPrefix(p.Code, "gen.") {
			i = j
			break
		}
	}
	require.GreaterOrEqual(t, i, 0, "the dry run's findings are listed")
	assert.Contains(t, h.frame(), "generate")
	for range i {
		h.press("j")
	}
	h.press("enter")
	assert.Equal(t, overlayNone, h.m.overlay)
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.Equal(t, tabLint, h.m.gw.tab)

	h.press("!", "f")
	assert.Equal(t, "errors", probFilters[h.m.probF].name)
	assert.Empty(t, h.m.problemList())
	assert.Contains(t, h.frame(), "No errors")
	h.press("f", "f")
	assert.Equal(t, "info", probFilters[h.m.probF].name)
	for _, p := range h.m.problemList() {
		assert.Equal(t, "info", string(p.Severity))
	}
}

func TestProblemsOverlayListsTheFailure(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("r", "ctrl+u")
	h.typ("Customer") // taken
	h.press("enter")
	require.NotNil(t, h.m.form)
	h.press("esc", "!")
	f := h.frame()
	assert.Contains(t, f, "The last command failed")
	h.press("esc")
	assert.Equal(t, overlayNone, h.m.overlay)
}
