//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The golden frames are the rendered view with ANSI stripped (one keeps
// its escapes, written as \e, to catch theme regressions). Rewrite them
// with go test ./internal/tui -update.

// orderFields selects Ordering.Order and focuses its Fields tab.
func orderFields(h *harness) {
	h.selectObject("Ordering", "Order")
	h.press("enter")
	require.Equal(h.t, "Fields", h.m.curTabName())
}

func TestGolden_Frames(t *testing.T) {
	cases := []struct {
		name    string
		project string
		w, h    int
		opts    []opt
		drive   func(h *harness)
	}{
		{"empty_project_120x36", "", 120, 36, nil, func(*harness) {}},
		{"empty_project_80x24", "", 80, 24, nil, func(*harness) {}},
		{"init_form_80x24", "", 80, 24, nil, func(h *harness) { h.press("n"); h.typ("Shop") }},
		{"checkout_contexts_120x36", "checkout", 120, 36, nil, func(*harness) {}},
		{"checkout_fields_120x36", "checkout", 120, 36, nil, orderFields},
		{"checkout_fields_80x24", "checkout", 80, 24, nil, orderFields},
		{"checkout_single_70x20", "checkout", 70, 20, nil, func(h *harness) { h.selectObject("Ordering", "Order") }},
		{"checkout_single_main_70x20", "checkout", 70, 20, nil, orderFields},
		{"help_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press("?") }},
		{"help_80x24", "checkout", 80, 24, nil, func(h *harness) { h.press("?") }},
		{"confirm_delete_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.selectObject("Ordering", "Money")
			h.press("d")
		}},
		{"confirm_delete_80x24", "checkout", 80, 24, nil, func(h *harness) {
			h.selectObject("Ordering", "Money")
			h.press("d")
		}},
		{"form_new_object_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.press("2", "n")
			h.typ("Basket")
			h.press("tab", "right")
		}},
		{"form_new_field_120x36", "checkout", 120, 36, nil, func(h *harness) {
			orderFields(h)
			h.press("n")
			h.typ("notes")
			h.press("tab")
			h.typ("te")
		}},
		{"mono_ascii_120x36", "checkout", 120, 36, []opt{withTheme(ThemeMono, GlyphsASCII)}, orderFields},
		{"mono_unicode_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsUnicode)}, orderFields},
		{"lifecycle_120x36", "checkout", 120, 36, nil, func(h *harness) {
			orderFields(h)
			h.press("]", "]")
		}},
		{"source_80x24", "checkout", 80, 24, nil, func(h *harness) {
			orderFields(h)
			h.press("[", "[")
		}},
		{"context_map_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press("enter", "]") }},
		{"problems_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.selectObject("Ordering", "Money")
			h.press("d", "tab", "enter", "!")
		}},
		{"schema_placeholder_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.selectObject("Ordering", "Order")
			h.press("s")
		}},
		{"flows_note_80x24", "checkout", 80, 24, nil, func(h *harness) { h.press("}", "}", "}") }},
		{"which_key_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.press("g")
			h.send(whichMsg{seq: h.m.gSeq})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.project, tc.w, tc.h, tc.opts...)
			tc.drive(h)
			golden(t, tc.name+".txt", h.frame())
		})
	}
}

// One frame keeps its ANSI escapes, so a change to the theme's roles or
// how they are applied shows up in review.
func TestGolden_DarkThemeEscapes(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.frame() // checks the size
	got := strings.ReplaceAll(h.m.Render(), "\x1b", `\e`)
	golden(t, "checkout_fields_120x36.ansi", got)
}
