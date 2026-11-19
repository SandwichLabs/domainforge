//go:build !js

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Format characters from hand-written files are shown escaped, never raw:
// a bidi override or a zero-width space would make a name read as another.
func TestSanitize_EscapesFormatCharacters(t *testing.T) {
	assert.Equal(t, `a\u202eb`, oneLine("a\u202eb"))
	assert.Equal(t, `x\u200by\ufeff\u00ad`, oneLine("x\u200by\ufeff\u00ad"))
	assert.Equal(t, "l1\n"+`\u2066l2`, clean("l1\n\u2066l2"))
	assert.Equal(t, "plain ünïcode", oneLine("plain ünïcode"))
}

// A key with a bidi control under settings: is shown escaped in the
// Settings tab.
func TestGenSettings_HiddenCharactersShownEscaped(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write("domainforge.yaml", h.read("domainforge.yaml")+"gen:\n  openapi:\n    settings:\n      \"evil\\u202ekey\": \"v\\u200bx\"\n")
	h.press("g", "o")
	h.send(pollTickMsg{})
	toTargetSettings(h, "openapi")
	h.press(">")
	f := h.frame()
	assert.Contains(t, f, `evil\u202ekey`)
	assert.Contains(t, f, `v\u200bx`)
	assert.NotContains(t, f, "\u202e")
}
