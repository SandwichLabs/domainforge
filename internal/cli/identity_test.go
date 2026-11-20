//go:build !js

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// ok runs a command that must succeed and returns its envelope.
type okEnv = struct {
	OK       bool               `json:"ok"`
	Data     json.RawMessage    `json:"data"`
	Problems []contract.Problem `json:"problems"`
	Next     []string           `json:"next"`
}

func (p *project) ok(t *testing.T, args ...string) okEnv {
	t.Helper()
	r := p.run(append(args, "--json")...)
	require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
	return envelope(t, r)
}

func copyFile(t *testing.T, dir, from, to string, edits ...[2]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, from))
	require.NoError(t, err)
	s := string(data)
	for _, e := range edits {
		s = strings.Replace(s, e[0], e[1], 1)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, to), []byte(s), 0o644))
}

// A copy that sorts before its original (invoice.yaml before order.yaml,
// checkout.yaml before place-order.yaml) never takes the original's
// identities: the original's object, fields, machine, states,
// transitions, rules, flow and steps keep theirs through fmt and edits.
func TestCopiesNeverTakeTheOriginalsIdentities(t *testing.T) {
	p := example(t)
	var before core.MachineShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "machine", "show", "Ordering.Order").Data, &before))
	var rule core.RuleShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "rule", "show", "R-001").Data, &rule))
	var flow core.FlowShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "flow", "show", "PlaceOrder").Data, &flow))
	orderFile := string(must(os.ReadFile(filepath.Join(p.dir, "contexts/ordering/objects/order.yaml"))))

	copyFile(t, p.dir, "contexts/ordering/objects/order.yaml", "contexts/ordering/objects/invoice.yaml", [2]string{"name: Order\n", "name: Invoice\n"})
	copyFile(t, p.dir, "contexts/ordering/flows/place-order.yaml", "contexts/ordering/flows/checkout.yaml", [2]string{"name: PlaceOrder\n", "name: Checkout\n"})
	// Before any write, the copy's rules share their IDs (and identities):
	// the copy gets the error, each with its own next ID, and a bare R-001
	// is ambiguous, naming the owners. (After a write both have identities
	// of their own, and the older keeps the ID.)
	r := p.run("validate", "--json")
	require.Equal(t, contract.ExitInvalid, r.code)
	var hints []string
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == "rule.duplicate_id" {
			assert.Contains(t, pr.Message, "give the one in Ordering.Invoice another ID")
			hints = append(hints, pr.Hint)
		}
	}
	require.Len(t, hints, 2)
	assert.Equal(t, []string{"domainforge fmt, then domainforge validate (its hint names the rename)",
		"domainforge fmt, then domainforge validate (its hint names the rename)"}, hints, "the copy has no identity of its own yet")
	r = p.run("rule", "show", "R-001", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Contains(t, envelope(t, r).Problems[0].Message, "rule R-001 of Ordering.Invoice (df://")
	assert.Contains(t, envelope(t, r).Problems[0].Message, "rule R-001 of Ordering.Order (df://")
	p.ok(t, "term", "add", "Invoice", "--definition", "A bill for an order.") // any edit
	p.ok(t, "fmt")

	assert.Equal(t, orderFile, string(must(os.ReadFile(filepath.Join(p.dir, "contexts/ordering/objects/order.yaml")))), "the original is untouched")
	var after core.MachineShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "machine", "show", "Ordering.Order").Data, &after))
	assert.Equal(t, before, after)
	assert.Contains(t, string(p.ok(t, "rule", "show", rule.URI).Data), `"`+rule.URI+`"`)
	var flowAfter core.FlowShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "flow", "show", "Ordering.PlaceOrder").Data, &flowAfter))
	assert.Equal(t, flow, flowAfter)

	var invoice core.MachineShowOut
	require.NoError(t, json.Unmarshal(p.ok(t, "machine", "show", "Ordering.Invoice").Data, &invoice))
	assert.NotEqual(t, before.URI[strings.Index(before.URI, "#"):], invoice.URI[strings.Index(invoice.URI, "#"):])
	assert.NotEqual(t, before.States[0].URI[strings.Index(before.States[0].URI, "#"):], invoice.States[0].URI[strings.Index(invoice.States[0].URI, "#"):])

}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// Rule IDs are project-wide: apply refuses one another object has.
func TestApply_RefusesARuleIDInUse(t *testing.T) {
	p := example(t)
	p.stdin = "contexts:\n  - name: Ordering\n    objects:\n      - name: Customer\n        rules: [{id: R-001, expression: \"name != ''\"}]\n"
	r := p.run("apply", "-f", "-", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)
	pr := envelope(t, r).Problems[0]
	assert.Equal(t, "model.exists", pr.Code)
	assert.Contains(t, pr.Message, "already used by Ordering.Order")
	r = p.run("rule", "add", "Ordering.Customer", "--id", "R-002", "--expression", "name != ''", "--json")
	assert.Equal(t, contract.ExitConflict, r.code)
}

// Once both have identities of their own, each duplicate gets its own
// next free ID. (Which keeps the ID is the older ULID; the tests' clock is
// fixed, so that is not asserted here.)
func TestDuplicateRuleIDs_DistinctHints(t *testing.T) {
	p := example(t)
	p.ok(t, "rule", "add", "Ordering.Customer", "--expression", "name != ''")  // R-003
	p.ok(t, "rule", "add", "Ordering.Customer", "--expression", "email != ''") // R-004
	for _, f := range []string{"contexts/ordering/objects/customer.yaml"} {
		data := string(must(os.ReadFile(filepath.Join(p.dir, f))))
		data = strings.Replace(data, "  - id: R-003\n", "  - id: R-001\n", 1)
		data = strings.Replace(data, "  - id: R-004\n", "  - id: R-002\n", 1)
		require.NoError(t, os.WriteFile(filepath.Join(p.dir, f), []byte(data), 0o644))
	}
	p.ok(t, "fmt") // the hand-edited rules get identities
	r := p.run("validate", "--json")
	var hints []string
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == "rule.duplicate_id" {
			hints = append(hints, pr.Hint[strings.LastIndex(pr.Hint, " ")+1:])
		}
	}
	assert.Len(t, hints, 2)
	assert.NotEqual(t, hints[0], hints[1])
}
