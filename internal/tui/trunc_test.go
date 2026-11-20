//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A path cut in the middle never panics on wide runes and never overflows
// its width, whatever the width (C1: 11 double-width runes at w=20 cut
// mid-rune and sliced out of range).
func TestTruncPath_WideRunesFit(t *testing.T) {
	wide := strings.Repeat("界", 11)
	for _, s := range []string{wide, "contexts/" + wide + "/order.yaml", "a界b界c界d界e界f界g界h界i界j界k界"} {
		for w := 0; w <= width(s)+1; w++ {
			for _, got := range []string{truncPath(s, w, "…"), truncMid(s, w, "…", 1, 2)} {
				if width(s) <= w {
					assert.Equal(t, s, got)
					continue
				}
				assert.LessOrEqual(t, width(got), w, "%q at %d: %q", s, w, got)
			}
		}
	}
	got := truncPath("contexts/sales/objects/order.yaml", 20, "…")
	assert.Equal(t, 20, width(got))
	assert.True(t, strings.HasSuffix(got, "order.yaml"), got)
}
