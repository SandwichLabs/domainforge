//go:build !js

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every workspace, with its overlays and inline forms, draws exactly
// w×h at every size from the minimum up: the frame never breaks. Below
// the minimum the screen asks for more room, and input does nothing but
// quit.
func TestResponsive_EveryWorkspaceFitsEverySize(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	states := []struct {
		name    string
		project string
		opts    []opt
		drive   func(h *harness)
	}{
		{"projects-empty", "", nil, func(*harness) {}},
		{"init-form", "", nil, func(h *harness) { h.press("n"); h.typ("Shop") }},
		{"domain", "checkout", nil, func(*harness) {}},
		{"fields", "checkout", nil, orderFields},
		{"lifecycle-form", "checkout", nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press(">", "n") }},
		{"rules", "checkout", nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press("]") }},
		{"rule-form", "checkout", nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press("]", "n") }},
		{"schema", "checkout", []opt{o}, func(h *harness) { h.selectObject("Ordering", "Order"); h.press("s") }},
		{"flows", "checkout", nil, func(h *harness) { h.press("g", "f") }},
		{"flows-diagram", "checkout", nil, func(h *harness) { toFlows(h, fTransitions, "Placed:PaymentReceived:Paid"); h.press("l") }},
		{"flows-table", "checkout", nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("]", "l") }},
		{"flows-simulate", "checkout", nil, simulateToCancelled},
		{"flows-analysis", "checkout", nil, flowsAnalysis},
		{"flows-source", "checkout", nil, func(h *harness) { h.press("g", "f", "[", "l") }},
		{"flows-swimlane", "checkout", nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "j") }},
		{"flows-instances", "checkout", nil, func(h *harness) { toRefund(h, refundFlow) }},
		{"flows-instances-many", "checkout", nil, func(h *harness) { toRefund(h, manyInterruptions()) }},
		{"flows-instance-step-form", "checkout", nil, func(h *harness) { toRefund(h, refundFlow); h.press("e") }},
		{"flows-guard", "checkout", nil, guardTyped},
		{"flows-transition-form", "checkout", nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("a") }},
		{"flows-step-form", "checkout", nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "n") }},
		{"flows-sim-picker", "checkout", nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("x") }},
		{"flows-effects", "checkout", nil, func(h *harness) { manyEffects(h); toFlows(h, fTransitions, "Placed:PaymentReceived:Paid") }},
		{"flows-effects-form", "checkout", nil, func(h *harness) {
			manyEffects(h)
			toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
			h.press("e", "tab", "tab", "tab")
		}},
		{"lifecycle-effects", "checkout", nil, func(h *harness) { manyEffects(h); orderFields(h); toLifecycle(h); h.press(">") }},
		{"lifecycle-effects-form", "checkout", nil, func(h *harness) {
			manyEffects(h)
			orderFields(h)
			toLifecycle(h)
			for range 20 {
				if h.m.lcCur.key == "t:lifecycle/Placed:PaymentReceived:Paid" {
					break
				}
				h.press("j")
			}
			h.press("e")
		}},
		{"rules-ws", "checkout", nil, rulesPanels},
		{"rules-editor", "checkout", nil, rulesEditor},
		{"rules-complete", "checkout", nil, rulesComplete},
		{"rules-tests", "checkout", nil, rulesTests},
		{"rules-output", "checkout", nil, rulesOutput},
		{"rules-links", "checkout", nil, rulesLinks},
		{"rules-scaffold", "checkout", nil, rulesScaffold},
		{"rules-new", "checkout", nil, func(h *harness) { h.press("g", "r", "n") }},
		{"rules-link-form", "checkout", nil, func(h *harness) { toRules(h, "R-002"); h.press("L") }},
		{"rules-guard-form", "checkout", nil, func(h *harness) { toRules(h, "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"); h.press("e") }},
		{"projects", "checkout", nil, func(h *harness) { h.press("g", "p") }},
		{"generate", "checkout", nil, genDiff},
		{"generate-settings", "checkout", nil, func(h *harness) { genDiff(h); h.press("enter", "[", "[") }},
		{"generate-settings-broken", "checkout", nil, brokenGen},
		{"generate-stale-output", "checkout", nil, staleOutput},
		{"generate-setting-picker", "checkout", nil, func(h *harness) { genDiff(h); h.press("enter", "[", "[", "j", "j", "e") }},
		{"generate-setting-text", "checkout", nil, func(h *harness) { genDiff(h); h.press("enter", "[", "[", "j", "j", "j", "e") }},
		{"help", "checkout", nil, func(h *harness) { h.press("?") }},
		{"palette", "checkout", nil, func(h *harness) { h.press(":") }},
		{"problems", "checkout", nil, func(h *harness) { h.press("!") }},
		{"confirm", "checkout", nil, func(h *harness) { h.selectObject("Ordering", "Money"); h.press("d") }},
	}
	sizes := [][2]int{{40, 10}, {44, 12}, {52, 16}, {60, 18}, {70, 20}, {79, 23}, {79, 30}, {80, 23}, {80, 24}, {100, 30}, {119, 35}, {120, 29}, {120, 36}, {160, 48}, {200, 60}}
	for _, s := range states {
		t.Run(s.name, func(t *testing.T) {
			h := newHarness(t, s.project, 120, 36, s.opts...)
			s.drive(h)
			for _, sz := range sizes {
				h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				f := h.frame() // checks w×h
				assert.NotContains(t, f, "Enlarge the terminal", "%d×%d", sz[0], sz[1])
			}
			for _, sz := range [][2]int{{39, 10}, {40, 9}, {20, 5}, {1, 1}} {
				h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				f := h.frame()
				if sz[0] >= 20 {
					assert.Contains(t, strings.ReplaceAll(f, "\n", " "), "Enlarge the terminal", "%d×%d", sz[0], sz[1])
				}
			}
		})
	}
}

func TestResponsive_TooSmallIgnoresInputButQuit(t *testing.T) {
	h := newHarness(t, "checkout", 39, 10)
	assert.Contains(t, h.frame(), "Enlarge the terminal (40×10 minimum)")
	h.press("2", "n", "d", "}")
	assert.Nil(t, h.m.form)
	assert.Nil(t, h.m.confirm)
	assert.Equal(t, wsDomain, h.m.ws)
	h.press("q")
	assert.True(t, h.quit)
}

// The layout bands of the brief: full from 120 columns (command log
// shown from 30 rows), narrow at 80–119 (left stack 28, short tab
// labels, log hidden), single pane under 80×24.
func TestResponsive_Bands(t *testing.T) {
	for _, tc := range []struct {
		w, h          int
		single, log   bool
		left          int
		shortTabLabel bool
	}{
		// An object's eight tabs take short labels at 120 (full ones do not
		// fit its main pane); from 150 they are full.
		{120, 36, false, true, 42, true},
		{150, 40, false, true, 48, false},
		{120, 29, false, false, 42, true},
		{119, 36, false, false, 28, true},
		{80, 24, false, false, 28, true},
		{79, 24, true, false, 0, true},
		{100, 23, true, false, 0, true},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.w, tc.h), func(t *testing.T) {
			h := newHarness(t, "checkout", tc.w, tc.h)
			orderFields(h)
			require.Equal(t, tc.single, h.m.single())
			assert.Equal(t, tc.log, h.m.logShown() && !h.m.single())
			f := h.frame()
			assert.Equal(t, tc.log, strings.Contains(f, "Command log"))
			if !tc.single {
				assert.Equal(t, tc.left, h.m.leftWidth(tc.w))
			}
			assert.Equal(t, tc.shortTabLabel, strings.Contains(f, " Info "), f)
		})
	}
}
