//go:build !js

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Machines, flows and rules, one golden per case, on the checkout example
// (its Order lifecycle, R-001 and R-002, the quantity constraint and the
// PlaceOrder flow).
func TestBehaviour_Golden(t *testing.T) {
	const machine, guard = "Ordering.Order#lifecycle", "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"
	onHold := with([]string{"machine", "state", "add", machine, "OnHold"})
	failingCase := with([]string{"rule", "case", "add", "R-001", "--name", "wrong", "--expect", "fail",
		"--payload", `{"total": {"amount": 10, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`})
	cases := []struct {
		name     string
		setup    func(t *testing.T) *project
		args     []string
		wantCode int
	}{
		// machine
		{"machine_list.txt", example, []string{"machine", "list"}, contract.ExitOK},
		{"machine_show.json", example, []string{"machine", "show", "Ordering.Order", "--json"}, contract.ExitOK},
		{"machine_show_not_found.json", example, []string{"machine", "show", "Ordering.Customer", "--json"}, contract.ExitNotFound},
		{"machine_add_exists.json", example, []string{"machine", "add", "Ordering.Order", "--json"}, contract.ExitConflict},
		{"machine_add_no_field.json", example, []string{"machine", "add", "Ordering.Customer", "--json"}, contract.ExitUsage},
		{"machine_add.json", example, []string{"machine", "add", "Payments.Payment#settlement", "--field", "method", "--json"}, contract.ExitOK},
		{"machine_state_add.json", example, []string{"machine", "state", "add", machine, "OnHold", "--description", "Waiting for stock.", "--json"}, contract.ExitOK},
		{"machine_state_edit_initial.json", example, []string{"machine", "state", "edit", machine + "/Placed", "--initial", "--json"}, contract.ExitOK},
		{"machine_transition_add.json", onHold, []string{"machine", "transition", "add", machine, "Placed", "OnHold", "--event", "StockShort", "--json"}, contract.ExitOK},
		{"machine_transition_add_dry_run.txt", example, []string{"machine", "transition", "add", machine, "Shipped", "Refunded", "--event", "OrderRefunded", "--guard", "total.amount > 0.0", "--dry-run"}, contract.ExitOK},
		{"machine_transition_edit_bad_guard.json", example, []string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:Paid", "--guard", "event.total == total", "--json"}, contract.ExitOK},
		{"machine_analyze.json", example, []string{"machine", "analyze", machine, "--json"}, contract.ExitOK},
		{"machine_analyze_findings.json", with(
			[]string{"machine", "state", "add", machine, "OnHold"},
			[]string{"machine", "transition", "add", machine, "Placed", "Cancelled", "--event", "PaymentReceived"},
		), []string{"machine", "analyze", machine, "--json"}, contract.ExitOK},
		{"machine_simulate.txt", example, []string{"machine", "simulate", machine, "--object", `{"total": {"amount": 25, "currency": "EUR"}}`,
			"--event", "OrderPlaced", "--event", `PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}`, "--event", "OrderShipped"}, contract.ExitOK},
		{"machine_simulate.json", example, []string{"machine", "simulate", machine, "--from", "Placed", "--event", `PaymentReceived={"amount": {"amount": 1, "currency": "EUR"}}`,
			"--event", "OrderShipped", "--object", `{"total": {"amount": 25, "currency": "EUR"}}`, "--json"}, contract.ExitOK},
		{"machine_simulate_bad_payload.json", example, []string{"machine", "simulate", machine, "--event", "PaymentReceived=[1", "--json"}, contract.ExitUsage},
		// flow
		{"flow_list.txt", example, []string{"flow", "list"}, contract.ExitOK},
		{"flow_show.json", example, []string{"flow", "show", "PlaceOrder", "--json"}, contract.ExitOK},
		{"flow_add.json", example, []string{"flow", "add", "Payments.Refund", "--description", "Money goes back.", "--requirement", "req-002", "--json"}, contract.ExitOK},
		{"flow_step_add_unknown_object.json", example, []string{"flow", "step", "add", "Ordering.PlaceOrder", "ShipOrder", "--actor", "Warehouse",
			"--aggregate", "Shipping.Parcel", "--event", "OrderShipped", "--json"}, contract.ExitOK},
		{"flow_failure_add.json", example, []string{"flow", "failure", "add", "Ordering.PlaceOrder/CapturePayment", "--when", "The bank is down",
			"--compensation", "Retry later", "--json"}, contract.ExitOK},
		// rule
		{"rule_list.txt", example, []string{"rule", "list"}, contract.ExitOK},
		{"rule_list_native.json", example, []string{"rule", "list", "--enforcement", "native", "--json"}, contract.ExitOK},
		{"rule_show.json", example, []string{"rule", "show", "R-001", "--json"}, contract.ExitOK},
		{"rule_add.json", example, []string{"rule", "add", "Ordering.Money", "--expression", "amount >= 0.0", "--message", "Amounts are not negative.", "--json"}, contract.ExitOK},
		{"rule_add_type_error.json", example, []string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'", "--json"}, contract.ExitOK},
		{"rule_case_add.json", example, []string{"rule", "case", "add", "R-002", "--expect", "pass", "--payload", "total: {currency: EUR}\nlines: []\n", "--json"}, contract.ExitOK},
		{"rule_edit.json", example, []string{"rule", "edit", "R-002", "--severity", "error", "--json"}, contract.ExitOK},
		{"rule_test.txt", example, []string{"rule", "test", "R-001"}, contract.ExitOK},
		{"rule_test_failing.json", failingCase, []string{"rule", "test", "R-001", "--json"}, contract.ExitInvalid},
		{"rule_test_field.json", example, []string{"rule", "test", "Ordering.OrderLine.quantity", "--payload", `{"quantity": 100}`, "--json"}, contract.ExitOK},
		{"rule_test_guard.json", example, []string{"rule", "test", guard, "--payload",
			`{"total": {"amount": 5, "currency": "EUR"}, "event": {"amount": {"amount": 5, "currency": "EUR"}}}`, "--expect", "pass", "--json"}, contract.ExitOK},
		{"rule_test_adhoc.json", example, []string{"rule", "test", "Ordering.Order", "--expression", "size(lines) > 0", "--payload", `{"lines": []}`, "--json"}, contract.ExitOK},
		{"rule_test_type_error.json", example, []string{"rule", "test", "Ordering.Order", "--expression", "lines > 0", "--payload", `{}`, "--json"}, contract.ExitInvalid},
		{"rule_check.json", example, []string{"rule", "check", "--object", "Ordering.Order", "--expr", "size(lines) > 0 && total.amount > 0.0", "--json"}, contract.ExitOK},
		{"rule_check_guard_error.json", example, []string{"rule", "check", "--object", "Ordering.Order", "--event", "PaymentReceived", "--expr", "event.amount.amont == total.amount", "--json"}, contract.ExitOK},
		{"rule_check_too_large.json", example, []string{"rule", "check", "--object", "Ordering.Order", "--expr", strings.Repeat("x", core.MaxCheckExpr+1), "--json"}, contract.ExitUsage},
		{"rule_check_new_event.json", example, []string{"rule", "check", "--object", "Ordering.Order", "--event", "OrderHeld", "--new-event", "--expr", "event.amount > 0", "--json"}, contract.ExitOK},
		{"rule_check_no_object.json", example, []string{"rule", "check", "--object", "Ordering.Nope", "--expr", "true", "--json"}, contract.ExitNotFound},
		{"rule_test_not_a_rule.json", example, []string{"rule", "test", "Ordering.Customer", "--json"}, contract.ExitUsage},
		{"rule_report.txt", example, []string{"rule", "report"}, contract.ExitOK},
		{"rule_report_failing.json", failingCase, []string{"rule", "report", "--rule", "R-001", "--json"}, contract.ExitOK},
		{"rule_report_type_error.json", with([]string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'"}),
			[]string{"rule", "report", "--rule", "R-003", "--json"}, contract.ExitOK},
		{"rule_report_prose.json", with([]string{"rule", "add", "Ordering.Money", "--message", "Amounts are fair."}),
			[]string{"rule", "report", "--rule", "R-003", "--json"}, contract.ExitUsage},
		{"rule_scaffold.json", example, []string{"rule", "scaffold", "R-001", "--json"}, contract.ExitOK},
		{"rule_scaffold.txt", example, []string{"rule", "scaffold", "R-002"}, contract.ExitOK},
		{"rule_scaffold_not_found.json", example, []string{"rule", "scaffold", "R-009", "--json"}, contract.ExitNotFound},
		{"rule_link.json", example, []string{"rule", "link", "R-002", "REQ-002", "--json"}, contract.ExitOK},
		{"rule_link_twice.json", example, []string{"rule", "link", "R-001", "req-001", "--json"}, contract.ExitOK},
		{"rule_link_no_req.json", example, []string{"rule", "link", "R-001", "REQ-099", "--json"}, contract.ExitNotFound},
		{"rule_unlink.json", example, []string{"rule", "unlink", "R-001", "REQ-001", "--json"}, contract.ExitOK},
		{"rule_unlink_not_linked.json", example, []string{"rule", "unlink", "R-002", "REQ-001", "--json"}, contract.ExitNotFound},
		{"rule_unlink_dangling.json", with([]string{"rule", "edit", "R-002", "--requirement", "REQ-077"}),
			[]string{"rule", "unlink", "R-002", "REQ-077", "--json"}, contract.ExitOK},
		{"rule_case_add_number_name.json", example, []string{"rule", "case", "add", "R-002", "--name", "3", "--expect", "pass", "--json"}, contract.ExitUsage},
		{"rule_case_add_several.json", example, []string{"rule", "case", "add", "R-002",
			"--case", `{"name": "no lines", "expect": "pass", "payload": {"lines": []}}`,
			"--case", `{"name": "usd line", "expect": "fail", "payload": {"lines": [{"price": {"currency": "USD"}}], "total": {"currency": "EUR"}}}`, "--json"}, contract.ExitOK},
		{"rule_report_two_filters.json", example, []string{"rule", "report", "--rule", "R-001", "--object", "Ordering.Order", "--json"}, contract.ExitUsage},
		// constraints, and the generic rm and rename on the new kinds
		{"field_add_constraints.json", example, []string{"object", "field", "add", "Ordering.Order", "discount", "decimal", "--min", "0", "--max", "100", "--json"}, contract.ExitOK},
		{"field_edit_bad_constraint.json", example, []string{"object", "field", "edit", "Ordering.Customer.email", "--min", "1", "--json"}, contract.ExitOK},
		{"field_edit_not_a_number.json", example, []string{"object", "field", "edit", "Ordering.OrderLine.quantity", "--max", "lots", "--json"}, contract.ExitUsage},
		{"rm_state_needs_yes.json", example, []string{"rm", machine + "/Shipped", "--json"}, contract.ExitUsage},
		{"rm_machine_dry_run.json", example, []string{"rm", "Ordering.Order#lifecycle", "--kind", "machine", "--dry-run", "--json"}, contract.ExitOK},
		{"rm_flow.json", example, []string{"rm", "flow:Ordering.PlaceOrder", "--yes", "--json"}, contract.ExitOK},
		{"rename_state.json", example, []string{"rename", machine + "/Placed", "Submitted", "--json"}, contract.ExitOK},
		{"rename_field_with_readers.json", example, []string{"rename", "Ordering.Order.total", "amount", "--json"}, contract.ExitOK},
		{"rename_transition.json", example, []string{"rename", guard, "X", "--json"}, contract.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, "behaviour_"+tc.name, r.stdout)
		})
	}
}

// The new tools agree with the CLI.
func TestParity_BehaviourTools(t *testing.T) {
	cases := []struct {
		name    string
		cliArgs []string
		tool    string
		toolIn  map[string]any
	}{
		{"simulate", []string{"machine", "simulate", "Ordering.Order", "--event", "OrderPlaced", "--event", `PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}`,
			"--object", `{"total": {"amount": 25, "currency": "EUR"}}`},
			"machine_simulate", map[string]any{"machine": "Ordering.Order", "event": []string{"OrderPlaced", `PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}`},
				"object": `{"total": {"amount": 25, "currency": "EUR"}}`}},
		{"simulate unknown machine", []string{"machine", "simulate", "Ordering.Customer"}, "machine_simulate", map[string]any{"machine": "Ordering.Customer"}},
		{"rule cases", []string{"rule", "test", "R-002"}, "rule_test", map[string]any{"rule": "R-002"}},
		{"rule ad hoc", []string{"rule", "test", "Ordering.Order", "--expression", "status == 'draft'", "--payload", `{"status": "draft"}`, "--expect", "pass"},
			"rule_test", map[string]any{"rule": "Ordering.Order", "expression": "status == 'draft'", "payload": `{"status": "draft"}`, "expect": "pass"}},
		{"rule type error", []string{"rule", "test", "Ordering.Order", "--expression", "nope", "--payload", "{}"},
			"rule_test", map[string]any{"rule": "Ordering.Order", "expression": "nope", "payload": "{}"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := example(t)
			cli := p.run(append(tc.cliArgs, "--json")...)
			res := callTool(t, core.Deps{Build: testBuild, Log: discard(),
				Files: func() (core.Files, error) { return store.Open(p.dir) }}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, cli.stdout, string(got))
		})
	}
}

// The MCP tool list stays small: agents add machines, flows and rules with
// model_apply, and get only rule_test and machine_simulate besides; phase 5
// adds generate and trace (22: the plan's two, which no other tool does).
func TestMCP_ToolCount(t *testing.T) {
	var tools []string
	for _, d := range core.Operations() {
		if m := d.Describe(); m.Tool != "" {
			tools = append(tools, m.Tool)
		}
	}
	assert.LessOrEqual(t, len(tools), 22, strings.Join(tools, ", "))
	assert.Contains(t, tools, "rule_test")
	assert.Contains(t, tools, "machine_simulate")
	// The embedding model's tools are embed_*, never model_* (model_* is the
	// model being designed: model_apply, model_rm, …).
	assert.Contains(t, tools, "embed_status")
	assert.Contains(t, tools, "embed_pull")
	assert.NotContains(t, tools, "model_status")
	assert.NotContains(t, tools, "model_pull")
}

// References name every new kind, by name and by meta URI, and rm and
// rename take them.
func TestBehaviour_References(t *testing.T) {
	p := example(t)
	show := func(args ...string) string {
		t.Helper()
		r := p.run(append(args, "--json")...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
		return r.stdout
	}
	var m core.MachineShowOut
	require.NoError(t, json.Unmarshal(envelope(t, p.run("machine", "show", "Ordering.Order#lifecycle", "--json")).Data, &m))
	// A meta URI finds the element whatever its kind.
	for _, uri := range []string{m.URI, m.States[1].URI, m.Transitions[1].URI} {
		assert.Contains(t, show("machine", "show", m.URI), uri)
	}
	r := p.run("rule", "show", m.Transitions[1].URI, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, r.stdout, `"kind": "guard"`)
	// From:To finds a transition when it is unique; From alone is a state.
	r = p.run("machine", "transition", "edit", "Ordering.Order#lifecycle/Draft:Cancelled", "--description", "Abandoned.", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	// rule:, flow: and bare forms.
	for _, ref := range []string{"rule:R-002", "r-002"} {
		assert.Contains(t, show("rule", "show", ref), `"id": "R-002"`)
	}
	for _, ref := range []string{"flow:Ordering.PlaceOrder", "Ordering.PlaceOrder", "PlaceOrder"} {
		assert.Contains(t, show("flow", "show", ref), `"flow": "Ordering.PlaceOrder"`)
	}
	// Rename a rule's ID, a machine and a step; remove a transition.
	show("rename", "R-002", "R-020")
	show("rename", "Ordering.Order#lifecycle", "fulfilment")
	show("rename", "Ordering.PlaceOrder/CapturePayment", "TakePayment")
	show("rm", "Ordering.Order#fulfilment/Paid:OrderRefunded:Refunded", "--yes")
	r = p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, r.stdout, "Refunded cannot be reached")
	assert.Contains(t, show("rule", "list"), `"id": "R-020"`)
	assert.Contains(t, show("flow", "show", "PlaceOrder"), `"command": "TakePayment"`)
	assert.Contains(t, show("machine", "list"), "Ordering.Order#fulfilment")
}
