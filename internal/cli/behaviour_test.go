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
	withSecond := with(
		[]string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed"},
		[]string{"flow", "step", "add", "Ordering.PlaceOrder", "Settle", "--actor", "Ordering", "--instance", "second", "--event", "PaymentReceived"},
		[]string{"flow", "interruption", "add", "Ordering.PlaceOrder", "--when", "The customer leaves", "--event", "OrderCancelled"})
	interruptOrder := with(
		[]string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed"},
		[]string{"flow", "interruption", "add", "Ordering.PlaceOrder", "--when", "The customer leaves", "--event", "OrderCancelled", "--instance", "order"})
	withLock := with(
		[]string{"flow", "instance", "edit", "Ordering.PlaceOrder", "order", "--shared"},
		[]string{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--holds", "order"},
		[]string{"flow", "failure", "edit", "Ordering.PlaceOrder/PlaceOrder", "1", "--event", "OrderCancelled"})
	failingCase := with([]string{"rule", "case", "add", "R-001", "--name", "wrong", "--expect", "fail",
		"--payload", `{"total": {"amount": 10, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`})
	const (
		runOrder   = `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`
		runPayment = `payment={"amount": {"amount": 10, "currency": "EUR"}}`
		runPaid    = `{"amount": {"amount": 10, "currency": "EUR"}}`
		// A line in another currency: R-002 fails.
		usdLine = `{"total": {"amount": 5, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 5, "currency": "USD"}}]}`
	)
	happyRun := []string{"--instance-payload", runOrder, "--instance-payload", runPayment, "--payload", "CapturePayment=" + runPaid, "--expect", "done"}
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
		{"machine_transition_edit_effects.json", example, []string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:Paid",
			"--effect", "total=event.amount", "--effect", "placedAt=1", "--json"}, contract.ExitOK},
		{"machine_transition_add_effect_identity.json", example, []string{"machine", "transition", "add", machine, "Shipped", "Refunded", "--event", "OrderRefunded",
			"--effect", "id='x'", "--json"}, contract.ExitInvalid},
		{"machine_transition_edit_effects_clear.txt", with([]string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:Paid", "--effect", "total=event.amount"}),
			[]string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:Paid", "--effects-clear", "--dry-run"}, contract.ExitOK},
		{"machine_simulate_effects.txt", with([]string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Draft:Placed", "--effect", "placedAt=timestamp('2026-11-22T10:00:00Z')", "--effect", "total={'amount': total.amount * 2.0, 'currency': 'EUR'}"}),
			[]string{"machine", "simulate", machine, "--object", `{"total": {"amount": 25, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 25, "currency": "EUR"}}]}`,
				"--event", "OrderPlaced", "--event", `PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}`, "--event", "OrderShipped"}, contract.ExitOK},
		{"machine_simulate_effect_error.json", with([]string{"machine", "transition", "edit", "Ordering.Order#lifecycle/Paid:Shipped", "--effect", "placedAt=placedAt"}),
			[]string{"machine", "simulate", machine, "--from", "Paid", "--event", "OrderShipped", "--json"}, contract.ExitOK},
		{"machine_analyze.json", example, []string{"machine", "analyze", machine, "--json"}, contract.ExitOK},
		{"machine_analyze_findings.json", with(
			[]string{"machine", "state", "add", machine, "OnHold"},
			[]string{"machine", "transition", "add", machine, "Placed", "Cancelled", "--event", "PaymentReceived"},
		), []string{"machine", "analyze", machine, "--json"}, contract.ExitOK},
		{"machine_simulate.txt", example, []string{"machine", "simulate", machine, "--object", `{"total": {"amount": 25, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 25, "currency": "EUR"}}]}`,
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
		// flow instances and interruptions (REQ-039, G1)
		{"flow_instance_add.json", example, []string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed", "--json"}, contract.ExitOK},
		{"flow_instance_add_unknown_start.json", example, []string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Nowhere", "--json"}, contract.ExitOK},
		{"flow_instance_add_with.json", example, []string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed",
			"--with", `total={"amount": 5, "currency": "EUR"}`, "--with", "lines=[]", "--with", `customer=7`, "--json"}, contract.ExitOK},
		{"flow_instance_edit_with_status.json", withSecond, []string{"flow", "instance", "edit", "Ordering.PlaceOrder", "second", "--with", "status=placed", "--json"}, contract.ExitInvalid},
		{"flow_instance_add_exists.json", withSecond, []string{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--json"}, contract.ExitConflict},
		{"flow_instance_edit.json", withSecond, []string{"flow", "instance", "edit", "Ordering.PlaceOrder", "second", "--start", "", "--json"}, contract.ExitOK},
		{"flow_instance_rm_needs_yes.json", withSecond, []string{"flow", "instance", "rm", "Ordering.PlaceOrder", "second", "--json"}, contract.ExitUsage},
		{"flow_instance_rm.json", withSecond, []string{"flow", "instance", "rm", "Ordering.PlaceOrder", "second", "--yes", "--json"}, contract.ExitOK},
		{"flow_step_edit_instance.json", withSecond, []string{"flow", "step", "edit", "Ordering.PlaceOrder/Settle", "--aggregate", "Order", "--json"}, contract.ExitOK},
		// G3: several instances, compensation targets, shared instances.
		{"flow_step_edit_instances.json", example, []string{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--instances", "order,payment", "--json"}, contract.ExitOK},
		{"flow_step_edit_instances_repeated.json", example, []string{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--instances", "order,order", "--json"}, contract.ExitUsage},
		{"flow_failure_edit.json", example, []string{"flow", "failure", "edit", "Ordering.PlaceOrder/PlaceOrder", "1", "--event", "OrderCancelled", "--instance", "order", "--json"}, contract.ExitOK},
		{"flow_failure_edit_both.json", example, []string{"flow", "failure", "edit", "Ordering.PlaceOrder/PlaceOrder", "1", "--instance", "order", "--instances", "order,payment", "--json"}, contract.ExitUsage},
		{"flow_failure_add_unknown_instance.json", example, []string{"flow", "failure", "add", "Ordering.PlaceOrder/PlaceOrder", "--when", "The customer leaves",
			"--event", "OrderCancelled", "--instances", "order,nobody", "--json"}, contract.ExitOK},
		{"flow_interruption_edit.json", withSecond, []string{"flow", "interruption", "edit", "Ordering.PlaceOrder", "1", "--instances", "second,order", "--json"}, contract.ExitOK},
		{"flow_instance_edit_shared.json", example, []string{"flow", "instance", "edit", "Ordering.PlaceOrder", "order", "--shared", "--json"}, contract.ExitOK},
		{"flow_instance_rm_targeted.json", example, []string{"flow", "instance", "rm", "Ordering.PlaceOrder", "payment", "--yes", "--json"}, contract.ExitOK},
		// REQ-044: locks.
		{"flow_step_edit_holds.json", example, []string{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--holds", "order", "--json"}, contract.ExitOK},
		{"flow_step_edit_holds_repeated.json", example, []string{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--holds", "order,order", "--json"}, contract.ExitUsage},
		{"flow_step_add_holds.json", withLock, []string{"flow", "step", "add", "Ordering.PlaceOrder", "Release", "--releases", "order", "--dry-run", "--json"}, contract.ExitOK},
		{"flow_show_holds.json", withLock, []string{"flow", "show", "PlaceOrder", "--json"}, contract.ExitOK},
		{"flow_simulate_held.txt", withLock, []string{"flow", "simulate", "PlaceOrder", "--held", "order", "--expect", "failed@PlaceOrder"}, contract.ExitOK},
		{"flow_simulate_holding.txt", withLock, append([]string{"flow", "simulate", "PlaceOrder"}, happyRun...), contract.ExitOK},
		{"flow_simulate_held_no_lock.json", example, []string{"flow", "simulate", "PlaceOrder", "--held", "order", "--json"}, contract.ExitUsage},
		{"flow_simulate_held_unknown.json", withLock, []string{"flow", "simulate", "PlaceOrder", "--held", "nobody", "--json"}, contract.ExitNotFound},
		{"flow_step_add_both.json", example, []string{"flow", "step", "add", "Ordering.PlaceOrder", "Ship", "--aggregate", "Order", "--instance", "second", "--json"}, contract.ExitUsage},
		{"flow_interruption_add.json", example, []string{"flow", "interruption", "add", "Ordering.PlaceOrder", "--when", "The customer leaves", "--event", "OrderCancelled",
			"--compensation", "Cancel the order", "--json"}, contract.ExitOK},
		{"flow_interruption_add_unknown_event.json", example, []string{"flow", "interruption", "add", "Ordering.PlaceOrder", "--when", "The customer leaves", "--event", "Nope", "--json"}, contract.ExitInvalid},
		{"flow_interruption_rm.json", withSecond, []string{"flow", "interruption", "rm", "Ordering.PlaceOrder", "1", "--yes", "--json"}, contract.ExitOK},
		{"flow_show_instances.json", withSecond, []string{"flow", "show", "PlaceOrder", "--json"}, contract.ExitOK},
		{"machine_simulate_flow.json", withSecond, []string{"machine", "simulate", machine, "--flow", "PlaceOrder", "--instance", "second", "--interrupt", "The customer leaves", "--json"}, contract.ExitOK},
		{"machine_simulate_flow_interrupt_elsewhere.json", interruptOrder, []string{"machine", "simulate", machine, "--flow", "PlaceOrder", "--instance", "second", "--interrupt", "1", "--json"}, contract.ExitOK},
		{"machine_simulate_flow_interrupt_here.json", interruptOrder, []string{"machine", "simulate", machine, "--flow", "PlaceOrder", "--instance", "order", "--interrupt", "1", "--json"}, contract.ExitOK},
		{"machine_simulate_flow_wrong_instance.json", withSecond, []string{"machine", "simulate", machine, "--flow", "PlaceOrder", "--instance", "nobody", "--json"}, contract.ExitNotFound},
		{"machine_simulate_interrupt_no_flow.json", example, []string{"machine", "simulate", machine, "--interrupt", "1", "--json"}, contract.ExitUsage},
		// flow simulate: a flow run end to end (issue #47).
		{"flow_simulate.txt", example, append([]string{"flow", "simulate", "PlaceOrder"}, happyRun...), contract.ExitOK},
		{"flow_simulate_failed.json", example, []string{"flow", "simulate", "PlaceOrder", "--instance-payload", runOrder, "--instance-payload", runPayment,
			"--payload", `CapturePayment={"amount": {"amount": 9, "currency": "EUR"}}`, "--expect", "failed@CapturePayment", "--json"}, contract.ExitOK},
		{"flow_simulate_expect_failed.txt", example, []string{"flow", "simulate", "PlaceOrder", "--expect", "done"}, contract.ExitInvalid},
		{"flow_simulate_expect_failed.json", example, []string{"flow", "simulate", "PlaceOrder", "--expect", "done", "--json"}, contract.ExitInvalid},
		{"flow_simulate_interrupted.txt", withSecond, append([]string{"flow", "simulate", "PlaceOrder", "--interrupt", "The customer leaves", "--interrupt-at", "Settle",
			"--instance-payload", `second={"total": {"amount": 10, "currency": "EUR"}}`}, happyRun[:6]...), contract.ExitOK},
		{"flow_simulate_unknown_instance.json", example, []string{"flow", "simulate", "PlaceOrder", "--instance-payload", "nobody={}", "--json"}, contract.ExitNotFound},
		{"machine_simulate_flow_run.json", example, []string{"flow", "simulate", "PlaceOrder", "--instance-payload", runOrder,
			"--payload", "1={}", "--expect", "stuck", "--json"}, contract.ExitInvalid},
		{"rename_state_with_start.json", withSecond, []string{"rename", machine + "/Placed", "Ordered", "--json"}, contract.ExitOK},
		{"rm_state_with_start.json", withSecond, []string{"rm", machine + "/Placed", "--yes", "--json"}, contract.ExitOK},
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
		{"rule_check.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "size(lines) > 0 && total.amount > 0.0", "--json"}, contract.ExitOK},
		{"rule_check_guard_error.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--event", "PaymentReceived", "--expression", "event.amount.amont == total.amount", "--json"}, contract.ExitOK},
		{"rule_check_effect.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--event", "PaymentReceived", "--field", "total", "--expression", "event.amount", "--json"}, contract.ExitOK},
		{"rule_check_effect_type_error.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--field", "placedAt", "--expression", "size(lines)", "--json"}, contract.ExitOK},
		{"rule_check_effect_status.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--field", "status", "--expression", "'paid'", "--json"}, contract.ExitOK},
		{"rule_check_too_large.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", strings.Repeat("x", core.MaxCheckExpr+1), "--json"}, contract.ExitUsage},
		{"rule_check_new_event.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--event", "OrderHeld", "--new-event", "--expression", "event.amount > 0", "--json"}, contract.ExitOK},
		{"rule_check_no_object.json", example, []string{"rule", "typecheck", "--object", "Ordering.Nope", "--expression", "true", "--json"}, contract.ExitNotFound},
		// --expression is the name; --expr, the old one, is kept.
		{"rule_check_expression.json", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "size(lines) > 0 && total.amount > 0.0", "--json"}, contract.ExitOK},
		{"rule_test_not_a_rule.json", example, []string{"rule", "test", "Ordering.Customer", "--json"}, contract.ExitUsage},
		{"rule_report.txt", example, []string{"rule", "test", "--report"}, contract.ExitOK},
		{"rule_report_failing.json", failingCase, []string{"rule", "test", "R-001", "--report", "--json"}, contract.ExitOK},
		{"rule_report_type_error.json", with([]string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'"}),
			[]string{"rule", "test", "R-003", "--report", "--json"}, contract.ExitOK},
		{"rule_report_prose.json", with([]string{"rule", "add", "Ordering.Money", "--message", "Amounts are fair."}),
			[]string{"rule", "test", "R-003", "--report", "--json"}, contract.ExitUsage},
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
		{"rule_report_two_filters.json", example, []string{"rule", "test", "R-001", "--report", "--object", "Ordering.Order", "--json"}, contract.ExitUsage},
		// L5A: traces (docs/project-behaviour.md, Why a rule failed: traces).
		{"rule_test_trace.json", example, []string{"rule", "test", "R-002", "--payload", usdLine, "--trace", "--json"}, contract.ExitOK},
		{"rule_test_trace.txt", example, []string{"rule", "test", "R-002", "--payload", usdLine, "--trace"}, contract.ExitOK},
		{"rule_test_trace_error.json", example, []string{"rule", "test", "Ordering.Order", "--expression", "lines[0].quantity > 0",
			"--payload", `{"lines": []}`, "--trace", "--json"}, contract.ExitOK},
		{"rule_test_trace_gate.json", failingCase, []string{"rule", "test", "R-001", "--trace", "--json"}, contract.ExitInvalid},
		{"rule_test_trace_gate.txt", failingCase, []string{"rule", "test", "R-001", "--trace"}, contract.ExitInvalid},
		{"rule_test_trace_field.json", example, []string{"rule", "test", "Ordering.OrderLine.quantity", "--payload", `{"quantity": 100}`, "--trace", "--json"}, contract.ExitOK},
		{"rule_report_trace.txt", failingCase, []string{"rule", "test", "--report", "--trace"}, contract.ExitOK},
		{"rule_report_trace.json", failingCase, []string{"rule", "test", "R-001", "--report", "--trace", "--json"}, contract.ExitOK},
		// object check (docs/project-behaviour.md, Checking an instance)
		{"object_check.json", example, []string{"object", "check", "Ordering.Order", "--report", "--json", "--payload",
			`{"customer": null, "lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 0, "price": {"amount": 10.005, "currency": "EUR"}}, {"quantity": 1.5}, null], "total": {"amount": 10, "currency": "EUR"}, "status": "Placed", "extra": 1}`}, contract.ExitOK},
		{"object_check.txt", example, []string{"object", "check", "Ordering.Order", "--report", "--payload",
			`{"lines": [{"quantity": 100}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"object_check_valid.json", example, []string{"object", "check", "Ordering.Order", "--json", "--payload",
			`{"id": "00000000-0000-4000-8000-000000000001", "customer": "00000000-0000-4000-8000-0000000000c1", "lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"object_check_rule_fails.json", example, []string{"object", "check", "Ordering.Order", "--report", "--json", "--payload",
			`{"id": "00000000-0000-4000-8000-000000000001", "customer": "00000000-0000-4000-8000-0000000000c1", "lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 2, "price": {"amount": 10, "currency": "USD"}}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"object_check_formats.json", example, []string{"object", "check", "Ordering.Order", "--report", "--json", "--payload",
			`{"id": "o1", "customer": "c1", "lines": [{"id": "00000000-0000-4000-8000-0000000000a1 ", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"object_check_formats.txt", example, []string{"object", "check", "Ordering.Order", "--report", "--payload",
			`{"id": "o1", "customer": "c1", "lines": [{"id": "00000000-0000-4000-8000-0000000000a1 ", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"object_check_no_payload.json", example, []string{"object", "check", "Ordering.Order", "--json"}, contract.ExitUsage},
		{"object_check_not_a_mapping.json", example, []string{"object", "check", "Ordering.Order", "--payload", "[1]", "--json"}, contract.ExitUsage},
		{"object_check_null.json", example, []string{"object", "check", "Ordering.Order", "--payload", "null", "--json"}, contract.ExitUsage},
		{"object_check_tilde.json", example, []string{"object", "check", "Ordering.Order", "--payload", "~", "--json"}, contract.ExitUsage},
		{"object_check_too_large.json", example, []string{"object", "check", "Ordering.Order", "--payload", `{"customer": "` + strings.Repeat("x", 70000) + `"}`, "--json"}, contract.ExitUsage},
		{"object_check_not_found.json", example, []string{"object", "check", "Ordering.Nope", "--payload", "{}", "--json"}, contract.ExitNotFound},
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
			"--object", `{"total": {"amount": 25, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 25, "currency": "EUR"}}]}`},
			"machine_simulate", map[string]any{"machine": "Ordering.Order", "event": []string{"OrderPlaced", `PaymentReceived={"amount": {"amount": 25, "currency": "EUR"}}`},
				"object": `{"total": {"amount": 25, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 25, "currency": "EUR"}}]}`}},
		{"simulate unknown machine", []string{"machine", "simulate", "Ordering.Customer"}, "machine_simulate", map[string]any{"machine": "Ordering.Customer"}},
		// The same event twice, each with its own payload (issue #47): blocked, then fired.
		{"simulate a repeated event", []string{"machine", "simulate", "Ordering.Order", "--from", "Placed",
			"--event", `PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}`, "--event", `PaymentReceived={"amount": {"amount": 10, "currency": "EUR"}}`,
			"--object", `{"total": {"amount": 10, "currency": "EUR"}}`},
			"machine_simulate", map[string]any{"machine": "Ordering.Order", "from": "Placed",
				"event":  []string{`PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}`, `PaymentReceived={"amount": {"amount": 10, "currency": "EUR"}}`},
				"object": `{"total": {"amount": 10, "currency": "EUR"}}`}},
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
	t.Parallel()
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

// Renaming a field lists every expression that may read it: in objects
// that embed its object, and guards of transitions its object fires.
func TestRename_ListsExpressionReadersEverywhere(t *testing.T) {
	p := example(t)
	also := func(args ...string) []string {
		var out core.EditOut
		require.NoError(t, json.Unmarshal(p.ok(t, args...).Data, &out))
		return out.Also
	}
	pay := "transition Payments.Payment#lifecycle/Pending:Ordering.PaymentReceived:Captured"
	assert.Equal(t, []string{"rule R-001", "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", pay},
		also("rename", "Ordering.Money.amount", "value", "--dry-run"))
	assert.Equal(t, []string{"transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", pay},
		also("rename", "Ordering.PaymentReceived.amount", "paid", "--dry-run"), "an event's field is read by every guard its event fires, in any context")
	// A state's rename lists its transitions under their new names, and
	// removing the status field lists the machine bound to it.
	assert.Contains(t, also("rename", "Ordering.Order#lifecycle/Placed", "Submitted", "--dry-run"),
		"transition Ordering.Order#lifecycle/Draft:OrderPlaced:Submitted")
	assert.Contains(t, also("rm", "Ordering.Order.status", "--dry-run"), "machine Ordering.Order#lifecycle")
}

// The same event spelt Ordering.PaymentReceived is the transition already
// there, not a second one.
func TestTransition_OwnContextEventIsCanonical(t *testing.T) {
	p := example(t)
	r := p.run("machine", "transition", "add", "machine:Ordering.Order", "Placed", "Paid", "--event", "Ordering.PaymentReceived", "--json")
	assert.Equal(t, contract.ExitConflict, r.code, r.stdout)
	assert.Contains(t, envelope(t, r).Problems[0].Message, "Placed:PaymentReceived:Paid already exists")
}

func TestReviewNits(t *testing.T) {
	p := example(t)
	// Simulate tells an unknown event from one no transition takes.
	var sim struct {
		Steps []struct{ Outcome, Note string }
	}
	require.NoError(t, json.Unmarshal(p.ok(t, "machine", "simulate", "Ordering.Order", "--event", "Nope", "--event", "OrderShipped").Data, &sim))
	assert.Equal(t, "unknown", sim.Steps[0].Outcome)
	assert.Equal(t, "rejected", sim.Steps[1].Outcome)
	// An ad-hoc expression that cannot be evaluated is not a pass: a
	// payload with no expectation is an evaluation, its result error.
	r := p.run("rule", "test", "Ordering.Order", "--expression", "total.amount > 0.0", "--payload", "{}", "--json")
	assert.Equal(t, contract.ExitOK, r.code)
	var ev struct {
		Results []struct{ Result string }
	}
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &ev))
	require.Len(t, ev.Results, 1)
	assert.Equal(t, "error", ev.Results[0].Result)
	// Unknown payload keys are warned about.
	env := p.ok(t, "rule", "test", "Ordering.Order", "--expression", "true", "--payload", `{"totl": 1, "total": {"amont": 1}}`)
	require.Len(t, env.Problems, 1)
	assert.Equal(t, "model.unknown_payload_key", env.Problems[0].Code)
	assert.Contains(t, env.Problems[0].Message, "payload.total.amont, payload.totl")
	// A fractional bound on an integer is refused.
	r = p.run("object", "field", "edit", "Ordering.OrderLine.quantity", "--min", "1.5", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	// Too many events, or too large a payload, is model.too_large.
	args := []string{"machine", "simulate", "Ordering.Order", "--json"}
	for range 1001 {
		args = append(args, "--event", "OrderPlaced")
	}
	r = p.run(args...)
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, "model.too_large", envelope(t, r).Problems[0].Code)
	r = p.run("rule", "test", "R-001", "--payload", `{"x": "`+strings.Repeat("a", 70_000)+`"}`, "--json")
	assert.Equal(t, "model.too_large", envelope(t, r).Problems[0].Code)
}

// The case and failure commands change one case or failure at a time.
func TestCaseAndFailureCommands(t *testing.T) {
	p := example(t)
	p.ok(t, "rule", "case", "edit", "R-001", "total too low", "--name", "short total", "--expect", "fail")
	r := p.run("rule", "case", "rm", "R-001", "short total", "--json")
	assert.Equal(t, contract.ExitUsage, r.code, "a removal needs yes")
	p.ok(t, "rule", "case", "rm", "R-001", "short total", "--yes")
	var rule core.RuleShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "rule", "show", "R-001").Data, &rule))
	assert.Len(t, rule.Cases, 1)
	r = p.run("rule", "case", "rm", "R-001", "7", "--yes", "--json")
	assert.Equal(t, contract.ExitNotFound, r.code)

	p.ok(t, "flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--actor", "Shopper", "--policy", "")
	p.ok(t, "flow", "failure", "rm", "Ordering.PlaceOrder/CapturePayment", "1", "--yes")
	var flow core.FlowShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "flow", "show", "PlaceOrder").Data, &flow))
	assert.Equal(t, "Shopper", flow.Steps[0].Actor)
	assert.Empty(t, flow.Steps[0].Policy)
	assert.Empty(t, flow.Steps[1].Failures)
}

// A second machine on an object makes a bare start ambiguous: machine add
// names the first machine in each bare start first, and lists them.
func TestMachineAdd_SecondMachineQualifiesBareStarts(t *testing.T) {
	p := example(t)
	p.ok(t, "flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed")
	p.ok(t, "flow", "instance", "add", "Ordering.PlaceOrder", "third", "--aggregate", "Order", "--start", "lifecycle/Paid")
	r := p.run("machine", "add", "Ordering.Order#payment", "--field", "status", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out := editOut(t, r)
	require.Len(t, out.AlsoRefs, 1, "only the bare start")
	assert.Equal(t, core.RelRewritten, out.AlsoRefs[0].Relation)
	assert.Equal(t, "instance Ordering.PlaceOrder/second", out.AlsoRefs[0].Label)
	var flow core.FlowShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "flow", "show", "PlaceOrder").Data, &flow))
	assert.Equal(t, "lifecycle/Placed", flow.Instances[2].Start) // after checkout's order and payment
	assert.Equal(t, "lifecycle/Paid", flow.Instances[3].Start)
	// A third machine changes nothing more.
	r = p.run("machine", "add", "Ordering.Order#extra", "--field", "status", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, editOut(t, r).AlsoRefs)
}
