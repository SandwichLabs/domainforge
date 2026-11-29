//go:build !js

package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// A failing gate with --trace in text mode: the why on stderr, in the
// problem, and the traces on stdout; without --trace stdout has the
// report untraced, as every failed check prints its report
// (docs/contract.md, Checks).
func TestRuleTest_TraceGateText(t *testing.T) {
	const usdLine = `{"total": {"amount": 5, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 5, "currency": "USD"}}]}`
	p := example(t)
	r := p.run("rule", "test", "R-002", "--payload", usdLine, "--expect", "pass", "--trace")
	assert.Equal(t, contract.ExitInvalid, r.code)
	assert.Contains(t, r.stderr, `error: R-002: case 1 expects pass but the rule does not hold: lines.all(l, l.price.currency == total.currency) is false (lines = [{"price":{"amount":"5","currency":"USD"},"quantity":1}])`)
	assert.Contains(t, r.stdout, "    why: lines.all(")
	assert.Contains(t, r.stdout, "    *   lines ")

	r = p.run("rule", "test", "R-002", "--payload", usdLine, "--expect", "pass")
	assert.Equal(t, contract.ExitInvalid, r.code)
	assert.Contains(t, r.stdout, "1: fail (expected pass)")
	assert.NotContains(t, r.stdout, "why:")
	assert.NotContains(t, r.stderr, "is false (")
}

// Text output collapses whitespace outside strings only: a string's two
// spaces stay two, a line break in a triple-quoted string reads \n.
func TestRuleTest_TraceTextKeepsStrings(t *testing.T) {
	p := example(t)
	r := p.run("rule", "test", "Ordering.Order", "--expression", "status + \"  \" ==\n   '''a\nb'''", "--payload", `{"status": "a"}`, "--trace")
	assert.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Contains(t, r.stdout, `why: status + "  " == '''a\nb''' is false (status + "  " = "a  ")`)
	assert.Contains(t, r.stdout, `*   status + "  "`)
}
