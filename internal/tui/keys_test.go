//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only esc leaves Domain for the workspace a jump came from: h and left
// move from the main pane to the lists, as without a jump, and stay.
func TestKeys_OnlyEscLeavesDomainAfterAJump(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("f", "3", "enter", "o") // a transition, opened in Domain
	require.Equal(t, wsDomain, h.m.ws)
	require.Equal(t, wsFlows, h.m.backWS)
	require.Equal(t, focusMain, h.m.focus)
	h.press("h")
	assert.Equal(t, wsDomain, h.m.ws, "h stays in Domain")
	assert.NotEqual(t, focusMain, h.m.focus, "h leaves the main pane for the lists")
	h.press("left")
	assert.Equal(t, wsDomain, h.m.ws, "left stays in Domain")
	assert.Equal(t, wsFlows, h.m.backWS, "the way back is kept")
	h.press("esc")
	assert.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, -1, h.m.backWS)
}

// The stubs are gone: D in Domain and / in Flows do nothing (no "later
// slice" toast, no filter that filters nothing), and the help has no
// Later slices section.
func TestKeys_NoStubs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("D")
	assert.Empty(t, h.m.toast)
	h.press("g", "f", "/")
	assert.False(t, h.m.filtering, "/ does not start a filter in Flows")
	assert.Equal(t, modeNormal, h.m.mode())
	assert.Empty(t, h.m.toast)
	help := stripANSI(strings.Join(h.m.helpLines(), "\n"))
	assert.NotContains(t, help, "Later slices")
	assert.NotContains(t, help, "later")
}

// ? opens the help at the workspace's section; page keys scroll it, home
// and end go to the top and the last page.
func TestKeys_HelpOpensAtTheWorkspace(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	for _, c := range []struct {
		goTo, title string
	}{{"p", "Projects"}, {"d", "Domain"}, {"f", "Flows"}, {"r", "Rules"}} {
		h.press("g", c.goTo, "?")
		require.Equal(t, overlayHelp, h.m.overlay)
		lines := h.m.helpLines()
		assert.Equal(t, h.m.helpAt(h.m.ws), h.m.ovScroll, c.title)
		assert.True(t, strings.HasPrefix(stripANSI(lines[h.m.ovScroll]), " "+c.title), "%s: %q", c.title, stripANSI(lines[h.m.ovScroll]))
		assert.Contains(t, h.frame(), " "+c.title)
		h.press("esc")
	}
	h.press("g", "d", "?", "home")
	assert.Zero(t, h.m.ovScroll)
	h.press("pgdown")
	page := h.m.ovScroll
	assert.Equal(t, h.m.ovPage(), page)
	h.press("pgdown", "pgup")
	assert.Equal(t, page, h.m.ovScroll)
	h.press("end")
	last := h.m.ovScroll
	assert.Equal(t, len(h.m.helpLines())-(36-4-2), last, "end: the last page, clamped by the layout")
	h.press("pgdown")
	assert.Equal(t, last, h.m.ovScroll, "past the end stays on the last page")
	// Generate's section is near the end: the layout pass clamps it.
	h.press("esc", "g", "o", "?")
	assert.LessOrEqual(t, h.m.ovScroll, h.m.helpAt(wsGenerate))
	assert.Contains(t, h.frame(), " Generate")
}

// With no query the palette lists the commands by workspace: the one
// shown first, the others in tab order, Everywhere last; a query ranks
// the matches as one group, as before.
func TestKeys_PaletteGroupsByWorkspace(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	groups := func() []string {
		var out []string
		for _, it := range h.m.paletteItems() {
			if len(out) == 0 || out[len(out)-1] != it.group {
				out = append(out, it.group)
			}
		}
		return out
	}
	h.press(":")
	assert.Equal(t, []string{"Domain", "Schema", "Generate", "Everywhere"}, groups())
	h.press("esc", "g", "o", ":")
	got := groups()
	require.NotEmpty(t, got)
	assert.Equal(t, "Generate", got[0], "the workspace shown first")
	assert.Equal(t, "Everywhere", got[len(got)-1])
	for _, it := range h.m.paletteItems() {
		if strings.HasPrefix(it.key, "g ") {
			assert.Equal(t, grpEverywhere, it.group, "go-to is listed with Everywhere: %s", it.label)
		}
	}
	h.typ("dry")
	assert.Equal(t, []string{grpCommands}, groups()[:1], "a query ranks the commands as one group")
}
