//go:build !js

package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// TestText_ShowGolden pins each text form that replaced a YAML dump
// (docs/contract.md, Text output), on the checkout example, short and
// with --verbose (the meta URIs).
func TestText_ShowGolden(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code int
	}{
		{"context_show", []string{"context", "show", "Ordering"}, contract.ExitOK},
		{"object_show", []string{"object", "show", "Ordering.Order"}, contract.ExitOK},
		{"object_show_verbose", []string{"object", "show", "Ordering.Order", "--verbose"}, contract.ExitOK},
		{"term_show", []string{"term", "show", "Order"}, contract.ExitOK},
		{"req_show", []string{"req", "show", "REQ-001"}, contract.ExitOK},
		{"machine_show", []string{"machine", "show", "Ordering.Order#lifecycle"}, contract.ExitOK},
		{"flow_show", []string{"flow", "show", "Ordering.PlaceOrder"}, contract.ExitOK},
		{"rule_show", []string{"rule", "show", "R-001"}, contract.ExitOK},
		{"machine_analyze", []string{"machine", "analyze", "Ordering.Order#lifecycle"}, contract.ExitOK},
		{"object_check_valid", []string{"object", "check", "Ordering.Order", "--payload",
			`{"id": "00000000-0000-4000-8000-000000000001", "customer": "00000000-0000-4000-8000-0000000000c1", "lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`}, contract.ExitOK},
		{"rule_typecheck", []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "total.amount > nope"}, contract.ExitOK},
		{"rule_typecheck_valid", []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "total.amount > 0.0"}, contract.ExitOK},
		{"rule_scaffold", []string{"rule", "scaffold", "R-002"}, contract.ExitOK},
		{"rule_test_report_one", []string{"rule", "test", "R-001", "--report"}, contract.ExitOK},
		{"source_list", []string{"source", "list"}, contract.ExitOK},
		{"import_list", []string{"import", "list"}, contract.ExitOK},
		{"gen_locate", []string{"gen", "locate", "Ordering.Order.total"}, contract.ExitOK},
		{"gen_locate_machine", []string{"gen", "locate", "Ordering.Order#lifecycle"}, contract.ExitOK},
		{"gen_locate_none", []string{"gen", "locate", "REQ-002"}, contract.ExitOK},
		{"gen_settings", []string{"gen", "settings"}, contract.ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := example(t).run(tc.args...)
			assert.Equal(t, tc.code, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			assert.NotContains(t, r.stdout, ": []\n", "no YAML dump")
			assert.False(t, strings.Contains(r.stdout, "df://") && !strings.Contains(tc.name, "verbose"), "a meta URI only with --verbose")
			golden(t, "text_"+tc.name+".txt", r.stdout)
		})
	}
}
