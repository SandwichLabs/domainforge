//go:build !js

package tui

import (
	"image/color"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// luminance is a color's WCAG 2 relative luminance.
func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrast is the WCAG 2 contrast ratio of two colors.
func contrast(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func TestContrast_KnownValues(t *testing.T) {
	assert.InDelta(t, 21.0, contrast(color.White, color.Black), 0.01)
	assert.InDelta(t, 1.0, contrast(color.White, color.White), 0.001)
}

// Every foreground role reads on the theme's ground and on the cursor
// row's background: text and muted at 4.5:1 (WCAG AA), the signal colors
// at 3:1 (they always come with a glyph); chips (the mode, the active tab)
// draw the ground color on a signal color, at 4.5:1. High contrast holds
// AAA: 7:1 for text and muted, 4.5:1 for the rest.
func TestThemes_Contrast(t *testing.T) {
	for _, r := range []roles{darkRoles, lightRoles, highContrastRoles} {
		t.Run(r.name, func(t *testing.T) {
			textMin, signalMin := 4.5, 3.0
			if r.name == ThemeHighContrast {
				textMin, signalMin = 7.0, 4.5
			}
			fg := []struct {
				role string
				c    color.Color
				min  float64
			}{
				{"text", r.text, textMin}, {"muted", r.muted, textMin},
				{"accent", r.accent, signalMin}, {"success", r.success, signalMin},
				{"warning", r.warning, signalMin}, {"error", r.err, signalMin},
			}
			for _, bg := range []struct {
				name string
				c    color.Color
			}{{"ground", r.ground}, {"cursor row", r.cursor}} {
				for _, f := range fg {
					got := contrast(f.c, bg.c)
					t.Logf("%-8s on %-10s %5.2f:1", f.role, bg.name, got)
					assert.GreaterOrEqual(t, got, f.min, "%s on the %s: %.2f:1, needs %.1f:1", f.role, bg.name, got, f.min)
				}
			}
			for _, chip := range []struct {
				name string
				c    color.Color
			}{{"accent", r.accent}, {"success", r.success}, {"warning", r.warning}, {"error", r.err}} {
				got := contrast(r.ground, chip.c)
				assert.GreaterOrEqual(t, got, 4.5, "the ground on a %s chip: %.2f:1", chip.name, got)
			}
		})
	}
}

// NO_COLOR selects mono, whatever the theme asked for; mono draws with no
// color at all.
func TestThemes_NoColorIsMono(t *testing.T) {
	for _, theme := range []string{ThemeAuto, ThemeDark, ThemeLight, ThemeHighContrast} {
		m := New(Options{Theme: theme, Getenv: func(k string) string {
			if k == "NO_COLOR" {
				return "1"
			}
			return ""
		}})
		require.Equal(t, ThemeMono, m.themeName, theme)
		assert.True(t, m.st.r.mono, theme)
		m.w, m.h = 80, 24
		m.frame()
		assert.NotRegexp(t, `\x1b\[[0-9;]*[34]8;`, m.Render(), "no 256-color or true-color escapes in mono")
	}
}
