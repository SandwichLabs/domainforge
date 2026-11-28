//go:build !js

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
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

// toLifecycle shows the selected object's Lifecycle tab, focused, by its
// tab keys (f opens a lifecycle in Flows).
func toLifecycle(h *harness) {
	h.t.Helper()
	if h.m.focus != focusMain {
		h.press("enter")
	}
	for range len(tabsFor[kindObject]) {
		if h.m.curTabName() == "Lifecycle" {
			return
		}
		h.press("]")
	}
	require.Equal(h.t, "Lifecycle", h.m.curTabName())
}

// flowsAnalysis adds an unreachable state and shows the Analysis tab.
func flowsAnalysis(h *harness) {
	toFlows(h, fStates, "Paid")
	h.press("n")
	h.typ("OnHold")
	h.press("enter", "]", "]", "]", "l", "j")
}

// guardTyped opens the guard editor and types a guard that does not
// type-check, then lets the pause's check land.
func guardTyped(h *harness) {
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c", "ctrl+u")
	h.typ("event.amont == total")
	fl := h.m.form.fields[0]
	h.send(exprTickMsg{f: h.m.form, fl: fl, seq: fl.check.seq})
}

// rulesPanels shows the Rules workspace with a rule that does not
// type-check and a failing case: [1] marks their sets, [3] lists them.
func rulesPanels(h *harness) {
	h.press("g", "r")
	rulesBroken(h)
	h.press("2", "j", "j")
}

// rulesEditor opens R-001's editor and types a field that does not exist;
// the pause's check lands.
func rulesEditor(h *harness) {
	toRules(h, "R-001")
	h.press("e", "ctrl+e")
	h.typ(" && total.amont > 0.0")
	fl := h.m.form.fields[0]
	h.send(exprTickMsg{f: h.m.form, fl: fl, seq: fl.check.seq})
}

// rulesComplete types a path in the editor: the completion is open.
func rulesComplete(h *harness) {
	toRules(h, "R-002")
	h.press("e", "ctrl+u")
	h.typ("lines.all(l, true) && total.")
}

// rulesTests runs R-002's tests with one failing case.
func rulesTests(h *harness) {
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-002")
	h.press("enter", "]", "t", "j")
}

// rulesOutput shows where R-001 lands in the generated files.
func rulesOutput(h *harness) {
	toRules(h, "R-001")
	h.press("enter", "]", "]", "j")
}

// rulesLinks shows R-001's requirement links.
func rulesLinks(h *harness) {
	toRules(h, "R-001")
	h.press("enter", "[")
}

// rulesScaffold proposes samples for R-001 and opens the accept form.
func rulesScaffold(h *harness) {
	toRules(h, "R-001")
	h.press("S", "a")
}

type goldenCase struct {
	name    string
	project string
	w, h    int
	opts    []opt
	drive   func(h *harness)
}

func goldenCases() []goldenCase {
	return []goldenCase{
		{"empty_project_120x36", "", 120, 36, []opt{withShownDir("/work/new")}, func(*harness) {}},
		{"generate_check_120x36", "checkout", 120, 36, nil, func(h *harness) { enableTLA(h); h.press("g", "o", "C", "j", "j", "j", "j", "j") }},
		{"generate_check_80x24", "checkout", 80, 24, nil, func(h *harness) { enableTLA(h); h.press("g", "o", "C", "j", "j", "j", "j", "j") }},
		{"generate_check_70x20", "checkout", 70, 20, nil, func(h *harness) { enableTLA(h); h.press("g", "o", "C", "j", "j", "j", "j", "j") }},
		{"empty_project_80x24", "", 80, 24, []opt{withShownDir("/work/new")}, func(*harness) {}},
		{"init_form_80x24", "", 80, 24, []opt{withShownDir("/work/new")}, func(h *harness) { h.press("n"); h.typ("Shop") }},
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
		{"sources_120x36", "checkout", 120, 36, nil, sourcesShown},
		{"sources_80x24", "checkout", 80, 24, nil, sourcesShown},
		{"sources_70x20", "checkout", 70, 20, nil, sourcesShown},
		{"sources_form_80x24", "checkout", 80, 24, nil, func(h *harness) { sourcesShown(h); h.press("e") }},
		{"sources_many_80x24", "checkout", 80, 24, nil, manySources},
		{"sources_many_120x36", "checkout", 120, 36, nil, manySources},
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
		// The Rules workspace: sets, rules and problems (named before it
		// existed, when it was a note).
		{"rules_note_80x24", "checkout", 80, 24, nil, rulesPanels},
		{"rules_note_120x36", "checkout", 120, 36, nil, rulesPanels},
		{"rules_note_70x20", "checkout", 70, 20, nil, rulesPanels},
		{"rules_editor_120x36", "checkout", 120, 36, nil, rulesEditor},
		{"rules_editor_80x24", "checkout", 80, 24, nil, rulesEditor},
		{"rules_editor_70x20", "checkout", 70, 20, nil, rulesEditor},
		{"rules_complete_120x36", "checkout", 120, 36, nil, rulesComplete},
		{"rules_complete_80x24", "checkout", 80, 24, nil, rulesComplete},
		{"rules_complete_70x20", "checkout", 70, 20, nil, rulesComplete},
		{"rules_tests_120x36", "checkout", 120, 36, nil, rulesTests},
		{"rules_tests_80x24", "checkout", 80, 24, nil, rulesTests},
		{"rules_tests_70x20", "checkout", 70, 20, nil, rulesTests},
		{"rules_explain_120x36", "checkout", 120, 36, nil, rulesExplain},
		{"rules_explain_80x24", "checkout", 80, 24, nil, rulesExplain},
		{"rules_explain_70x20", "checkout", 70, 20, nil, rulesExplain},
		{"rules_explain_folded_120x36", "checkout", 120, 36, nil, rulesExplainSkipped},
		{"rules_explain_folded_80x24", "checkout", 80, 24, nil, rulesExplainSkipped},
		{"rules_explain_all_80x24", "checkout", 80, 24, nil, func(h *harness) { rulesExplainSkipped(h); h.press("z") }},
		{"rules_output_120x36", "checkout", 120, 36, nil, rulesOutput},
		{"rules_output_80x24", "checkout", 80, 24, nil, rulesOutput},
		{"rules_output_70x20", "checkout", 70, 20, nil, rulesOutput},
		{"rules_links_120x36", "checkout", 120, 36, nil, rulesLinks},
		{"rules_links_80x24", "checkout", 80, 24, nil, rulesLinks},
		{"rules_links_70x20", "checkout", 70, 20, nil, rulesLinks},
		{"rules_scaffold_120x36", "checkout", 120, 36, nil, rulesScaffold},
		{"rules_scaffold_80x24", "checkout", 80, 24, nil, rulesScaffold},
		{"rules_scaffold_70x20", "checkout", 70, 20, nil, rulesScaffold},
		{"rules_guard_80x24", "checkout", 80, 24, nil, func(h *harness) { toRules(h, "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"); h.press("enter") }},
		{"rules_field_80x24", "checkout", 80, 24, nil, func(h *harness) { toRules(h, "Ordering.OrderLine.quantity"); h.press("enter") }},
		{"rules_mono_ascii_120x36", "checkout", 120, 36, []opt{withTheme(ThemeMono, GlyphsASCII)}, rulesPanels},
		{"rules_mono_ascii_tests_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, rulesTests},
		{"rules_mono_ascii_editor_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, rulesEditor},
		{"flows_note_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press("g", "f") }},
		{"flows_note_80x24", "checkout", 80, 24, nil, func(h *harness) { h.press("g", "f") }},
		{"flows_note_70x20", "checkout", 70, 20, nil, func(h *harness) { h.press("g", "f") }},
		{"flows_diagram_120x36", "checkout", 120, 36, nil, func(h *harness) { toFlows(h, fTransitions, "Placed:PaymentReceived:Paid") }},
		{"flows_diagram_80x24", "checkout", 80, 24, nil, func(h *harness) { toFlows(h, fTransitions, "Placed:PaymentReceived:Paid") }},
		{"flows_diagram_70x20", "checkout", 70, 20, nil, func(h *harness) { toFlows(h, fTransitions, "Placed:PaymentReceived:Paid"); h.press("l") }},
		{"flows_table_120x36", "checkout", 120, 36, nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("]") }},
		{"flows_table_80x24", "checkout", 80, 24, nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("]") }},
		{"flows_table_70x20", "checkout", 70, 20, nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("]", "l") }},
		{"flows_simulate_120x36", "checkout", 120, 36, nil, simulateToCancelled},
		{"flows_simulate_80x24", "checkout", 80, 24, nil, simulateToCancelled},
		{"flows_simulate_70x20", "checkout", 70, 20, nil, simulateToCancelled},
		{"flows_analysis_120x36", "checkout", 120, 36, nil, flowsAnalysis},
		{"flows_analysis_80x24", "checkout", 80, 24, nil, flowsAnalysis},
		{"flows_analysis_70x20", "checkout", 70, 20, nil, flowsAnalysis},
		{"flows_swimlane_120x36", "checkout", 120, 36, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "j") }},
		{"flows_swimlane_80x24", "checkout", 80, 24, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "j") }},
		{"flows_swimlane_70x20", "checkout", 70, 20, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "j") }},
		// Run flow: x marks the steps; the run's lines and the key hint stay
		// on screen at every size.
		{"flows_run_120x36", "checkout", 120, 36, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "x") }},
		{"flows_run_80x24", "checkout", 80, 24, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "x") }},
		{"flows_run_70x20", "checkout", 70, 20, nil, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "x") }},
		{"flows_mono_ascii_run_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "x") }},
		{"flows_guard_120x36", "checkout", 120, 36, nil, guardTyped},
		{"flows_guard_80x24", "checkout", 80, 24, nil, guardTyped},
		{"flows_guard_70x20", "checkout", 70, 20, nil, guardTyped},
		{"flows_mono_ascii_120x36", "checkout", 120, 36, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(h *harness) { toFlows(h, fTransitions, "Placed:PaymentReceived:Paid") }},
		{"flows_mono_ascii_analysis_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, flowsAnalysis},
		// The State column stays while the events scroll sideways.
		{"flows_table_scrolled_70x20", "checkout", 70, 20, nil, func(h *harness) { toFlows(h, fStates, "Placed"); h.press("]", "l", "right", "right") }},
		// Deleting a machine says what goes with it.
		{"flows_delete_machine_80x24", "checkout", 80, 24, nil, func(h *harness) { h.press("g", "f", "1", "d") }},
		{"flows_instances_120x36", "checkout", 120, 36, nil, func(h *harness) { toRefund(h, refundFlow) }},
		{"flows_instances_80x24", "checkout", 80, 24, nil, func(h *harness) { toRefund(h, refundFlow) }},
		{"flows_mono_ascii_instances_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(h *harness) { toRefund(h, refundFlow) }},
		{"flows_with_120x36", "checkout", 120, 36, nil, func(h *harness) { toRefund(h, withFlow()) }},
		{"flows_with_80x24", "checkout", 80, 24, nil, func(h *harness) { toRefund(h, withFlow()) }},
		{"flows_with_run_form_120x36", "checkout", 120, 36, nil, func(h *harness) { toRefund(h, withFlow()); h.press("p") }},
		{"flows_with_run_form_80x24", "checkout", 80, 24, nil, func(h *harness) { toRefund(h, withFlow()); h.press("p") }},
		{"flows_mono_ascii_swimlane_80x24", "checkout", 80, 24, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(h *harness) { toFlows(h, fFlows, "Ordering.PlaceOrder"); h.press("enter", "j") }},
		{"projects_120x36", "checkout", 120, 36, []opt{withShownDir("/work/checkout")}, func(h *harness) { h.press("g", "p") }},
		{"projects_80x24", "checkout", 80, 24, []opt{withShownDir("/work/checkout")}, func(h *harness) { h.press("g", "p") }},
		{"projects_70x20", "checkout", 70, 20, []opt{withShownDir("/work/checkout")}, func(h *harness) { h.press("g", "p") }},
		{"empty_project_70x20", "", 70, 20, []opt{withShownDir("/work/new")}, func(*harness) {}},
		{"too_small_39x10", "checkout", 39, 10, nil, func(*harness) {}},
		{"too_small_60x9", "checkout", 60, 9, nil, func(*harness) {}},
		{"minimum_40x10", "checkout", 40, 10, nil, orderFields},
		{"lifecycle_edit_80x24", "checkout", 80, 24, nil, func(h *harness) {
			orderFields(h)
			toLifecycle(h)
			h.press(">", "n", "tab", "tab")
			h.typ("OrderRe")
		}},
		{"lifecycle_state_form_120x36", "checkout", 120, 36, nil, func(h *harness) {
			orderFields(h)
			toLifecycle(h)
			h.press("n")
			h.typ("OnHold")
			h.press("tab")
		}},
		{"lifecycle_guard_80x24", "checkout", 80, 24, nil, func(h *harness) {
			// The transition already exists: the form stays, with the reason.
			orderFields(h)
			toLifecycle(h)
			h.press(">", "n", "tab")
			h.typ("Placed")
			h.press("tab")
			h.typ("OrderPlaced")
			h.press("tab")
			h.typ("total.amount > 0")
			h.press("enter")
		}},
		{"rules_120x36", "checkout", 120, 36, nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press("]") }},
		{"rules_80x24", "checkout", 80, 24, nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press("]") }},
		{"rules_70x20", "checkout", 70, 20, nil, func(h *harness) { orderFields(h); toLifecycle(h); h.press("]") }},
		{"which_key_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.press("g")
			h.send(whichMsg{seq: h.m.gSeq})
		}},
		{"banner_80x24", "checkout", 80, 24, nil, func(h *harness) {
			h.press("3", "n")
			addTerm(h.t, h, "Basket")
			h.send(pollTickMsg{})
		}},
		{"toast_120x36", "checkout", 120, 36, nil, func(h *harness) {
			orderFields(h)
			h.press("n")
			h.typ("notes")
			h.press("tab")
			h.typ("text")
			h.press("enter")
		}},
		{"problems_long_80x24", "checkout", 80, 24, nil, func(h *harness) {
			h.m.snap.problems = append(h.m.snap.problems, contract.Problem{
				Code: "model.example", Severity: contract.SeverityWarning,
				Message:  "a long message that has to wrap inside the problems box rather than being cut off at its edge, so all of it can be read " + strings.Repeat("word ", 20),
				Location: "contexts/ordering/objects/order.yaml:12 (Order.total)", Hint: "domainforge object field edit Ordering.Order.total --custom",
			})
			h.press("!", ">")
		}},
		{"log_multiline_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.selectObject("Ordering", "Customer")
			h.text = "A person who buys.\nSecond line of the description, long enough to need the log to wrap it onto another line."
			h.press("E")
			h.send(toastMsg{seq: h.m.toastSeq})
		}},
		{"coverage_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press("4", "enter", "]", "]") }},
		{"generate_120x36", "checkout", 120, 36, nil, genDiff},
		{"generate_80x24", "checkout", 80, 24, nil, genDiff},
		{"generate_side_150x40", "checkout", 150, 40, nil, func(h *harness) { genDiff(h); h.press("enter", "s", "J", "j") }},
		{"generate_single_70x20", "checkout", 70, 20, nil, func(h *harness) { genDiff(h); h.press("enter") }},
		{"generate_preview_120x36", "checkout", 120, 36, nil, func(h *harness) { genDiff(h); h.press("enter", "j", "j", "]") }},
		{"generate_trace_120x36", "checkout", 120, 36, nil, func(h *harness) { genDiff(h); h.press("enter", "j", "j", "j", "t") }},
		{"generate_lint_120x36", "checkout", 120, 36, nil, func(h *harness) { genDiff(h); h.press("enter", "]", "]", "]") }},
		{"generate_settings_80x24", "checkout", 80, 24, nil, func(h *harness) { genDiff(h); h.press("enter", "[", "[") }},
		{"generate_settings_120x36", "checkout", 120, 36, nil, func(h *harness) {
			toSettings(h, "path_style")
			h.press("e", "down", "enter", "j", "j")
		}},
		{"generate_settings_70x20", "checkout", 70, 20, nil, func(h *harness) { toSettings(h, "pagination") }},
		{"generate_settings_broken_80x24", "checkout", 80, 24, nil, brokenGen},
		{"generate_stale_output_80x24", "checkout", 80, 24, nil, staleOutput},
		{"generate_setting_picker_120x36", "checkout", 120, 36, nil, func(h *harness) { toSettings(h, "transitions"); h.press("e", "down") }},
		{"generate_setting_text_80x24", "checkout", 80, 24, nil, func(h *harness) {
			toSettings(h, "server")
			h.press("e", "ctrl+u")
			h.typ("ftp://nope")
			h.press("enter")
		}},
		{"generate_setting_text_70x20", "checkout", 70, 20, nil, func(h *harness) { toSettings(h, "api_version"); h.press("e") }},
		{"generate_blocked_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.write("contexts/ordering/objects/money.yaml", strings.Replace(h.read("contexts/ordering/objects/money.yaml"), "type: decimal", "type: Nope", 1))
			h.press("R", "g", "o")
		}},
		{"generate_handedit_120x36", "checkout", 120, 36, nil, func(h *harness) {
			h.write("gen/openapi.yaml", h.read("gen/openapi.yaml")+"# my note\n")
			h.press("g", "o", "w")
		}},
		{"generate_mono_ascii_120x36", "checkout", 120, 36, []opt{withTheme(ThemeMono, GlyphsASCII)}, genDiff},
		{"palette_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press(":"); h.typ("order") }},
		{"palette_empty_80x24", "checkout", 80, 24, nil, func(h *harness) { h.press(":") }},
		{"domain_trace_120x36", "checkout", 120, 36, nil, func(h *harness) { orderFields(h); h.press("]", "]", "]", "]", "j") }},
		{"problems_filter_120x36", "checkout", 120, 36, nil, func(h *harness) { h.press("g", "o", "!", "f", "f", "f") }},
	}
}

// frameCase is one golden state of any of the golden tables (goldenCases,
// schemaGoldenCases, pjCases): run opens its harness, with extra options
// last, and drives it to the state drawn.
type frameCase struct {
	name string
	run  func(t *testing.T, extra ...opt) *harness
}

// frames turns a golden table's rows into frame cases.
func frames[C interface{ frame() frameCase }](cases []C) []frameCase {
	out := make([]frameCase, 0, len(cases))
	for _, c := range cases {
		out = append(out, c.frame())
	}
	return out
}

func (tc goldenCase) frame() frameCase {
	return frameCase{tc.name, func(t *testing.T, extra ...opt) *harness {
		h := newHarness(t, tc.project, tc.w, tc.h, append(tc.opts, extra...)...)
		tc.drive(h)
		return h
	}}
}

// goldenFrames checks each case twice from one drive: the frame against
// its golden file, and the same state with ASCII glyphs, which must be
// pure ASCII (nothing the TUI draws itself bypasses the glyph table) and
// exactly w×h after Update's layout pass has run again with them
// (rectangles, scroll offsets, cuts at ASCII widths). A state that took a
// glyph in when it was made (a toast, a dialog, a form's hint, said with
// the Unicode table) is not pure ASCII redrawn, so that case alone is
// driven again in ASCII mode and its frame checked, as before: a glyph
// baked in never passes.
func goldenFrames(t *testing.T, cases []frameCase) {
	again := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.run(t)
			got := h.frame()
			if !isASCII(asciiRedraw(h)) {
				again++
				f := tc.run(t, withTheme(ThemeDark, GlyphsASCII)).frame()
				if i := strings.IndexFunc(f, notASCII); i >= 0 {
					t.Errorf("non-ASCII %q at %d in:\n%s", []rune(f[i:])[0], i, f)
				}
			}
			golden(t, tc.name+".txt", got)
		})
	}
	t.Logf("%d cases, %d driven again in ASCII mode", len(cases), again)
}

// asciiRedraw switches h to ASCII glyphs (and the keymap's help text
// built from them), runs Update's layout pass again at the same size and
// draws the frame, checked to be w×h (harness.frame).
func asciiRedraw(h *harness) string {
	h.m.g = asciiGlyphs
	h.m.applyTheme()
	h.m.keys = newKeymap(h.m.g)
	h.send(tea.WindowSizeMsg{Width: h.m.w, Height: h.m.h})
	return h.frame()
}

func notASCII(r rune) bool { return r > 0x7e || (r < 0x20 && r != '\n') }

func isASCII(s string) bool { return strings.IndexFunc(s, notASCII) < 0 }

// Golden states, and each pure ASCII with ASCII glyphs.
func TestGolden_Frames(t *testing.T) { goldenFrames(t, frames(goldenCases())) }

// One frame keeps its ANSI escapes, so a change to the theme's roles or
// how they are applied shows up in review.
func TestGolden_DarkThemeEscapes(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.frame() // checks the size
	got := strings.ReplaceAll(h.m.Render(), "\x1b", `\e`)
	golden(t, "checkout_fields_120x36.ansi", got)
	for _, theme := range []string{ThemeLight, ThemeHighContrast} {
		h := newHarness(t, "checkout", 80, 24, withTheme(theme, GlyphsUnicode))
		orderFields(h)
		golden(t, "checkout_fields_80x24_"+theme+".ansi", strings.ReplaceAll(h.m.Render(), "\x1b", `\e`))
	}
}

// sourcesShown is the Order's Sources tab with a source on the object and
// one on a field, the first focused.
func sourcesShown(h *harness) {
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("n")
	fillSource(h, "MCC 13-72-065(A)", "app/src/order.ts", "42", "Order.place", "https://example.org/mcc")
	h.press("n", "ctrl+u")
	h.typ("total")
	fillSource(h, "RFC 9457")
	h.press("k")
	h.send(toastMsg{seq: h.m.toastSeq})
}

// manySources is the Order's Sources tab with 14 sources, the cursor on
// the 12th (scrolled), whose long url and note show whole in the pinned
// detail.
func manySources(h *harness) {
	var y strings.Builder
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&y, "  - ref: MCC 13-72-%03d\n    path: app/src/order.ts\n    line: %d\n", i, i*10)
		if i == 12 {
			y.WriteString("    url: https://example.org/municipal-code/title-13/chapter-72/section-012?view=full&lang=en\n" +
				"    note: \"The relocation fee is paid within seven days of the tenant vacating the unit, per the landlord's notice.\"\n")
		}
	}
	writeObjectSources(h.t, h, y.String())
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	for range 11 {
		h.press("j")
	}
}
