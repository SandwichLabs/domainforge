//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// TestParity_CLIAndMCPReturnTheSameEnvelope runs each operation through the
// generated CLI command (--json) and the generated MCP tool, and asserts the
// two payloads are the same JSON.
//
// Not covered: inputs the MCP SDK rejects before our handler runs (a missing
// required argument, an unknown property). Those come back as plain-text
// tool errors with no envelope.
func TestParity_CLIAndMCPReturnTheSameEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		schema  func(*testing.T) core.SchemaDB
		cliArgs []string
		tool    string
		toolIn  map[string]any
	}{
		{"version", none, []string{"version"}, "version", map[string]any{}},
		{"search hits", fake, []string{"schema", "search", "order", "--limit", "1"},
			"schema_search", map[string]any{"query": "order", "limit": 1}},
		{"search defaults", fake, []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search no database", notInstalled, []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search bad limit", fake, []string{"schema", "search", "order", "--limit", "500"},
			"schema_search", map[string]any{"query": "order", "limit": 500}},
		{"search hybrid database", fixtureDB, []string{"schema", "search", "order status", "-n", "3"},
			"schema_search", map[string]any{"query": "order status", "limit": 3}},
		{"search prefixes", fixtureDB, []string{"schema", "search", "k: sub:Order prop:order", "-n", "3"},
			"schema_search", map[string]any{"query": "k: sub:Order prop:order", "limit": 3}},
		{"search mid-sentence prefix", fixtureDB, []string{"schema", "search", "customer type: order", "-n", "3"},
			"schema_search", map[string]any{"query": "customer type: order", "limit": 3}},
		{"search flags", fixtureDB, []string{"schema", "search", "payment due", "--mode", "keyword", "--scope", "property", "--sub", "Order", "--pending", "--why"},
			"schema_search", map[string]any{"query": "payment due", "mode": "keyword", "scope": "property", "sub": "Order", "pending": true, "why": true}},
		{"search prefix conflict", fixtureDB, []string{"schema", "search", "k: order", "--mode", "semantic"},
			"schema_search", map[string]any{"query": "k: order", "mode": "semantic"}},
		{"show", fixtureDB, []string{"schema", "show", "Order"}, "schema_show", map[string]any{"id": "Order"}},
		{"show not found", fixtureDB, []string{"schema", "show", "Nope"}, "schema_show", map[string]any{"id": "Nope"}},
		{"show bad id", fixtureDB, []string{"schema", "show", "foaf:Person"}, "schema_show", map[string]any{"id": "foaf:Person"}},
		{"tree", fixtureDB, []string{"schema", "tree", "Intangible", "--depth", "2"},
			"schema_tree", map[string]any{"id": "Intangible", "depth": 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Each side gets its own instance: Run closes the one it used.
			cli := run(t, tc.schema(t), append(tc.cliArgs, "--json")...)

			res := callTool(t, core.Deps{Build: testBuild, Schema: tc.schema(t), Log: discard()}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)

			assert.JSONEq(t, cli.stdout, string(got))
			var env struct{ OK bool }
			require.NoError(t, json.Unmarshal(got, &env))
			assert.Equal(t, !env.OK, res.IsError, "IsError must be set exactly when ok is false")
		})
	}
}

// TestParity_SchemaSuggest compares schema suggest over the CLI and MCP
// against the fixture database (fake embedder), each with its own copy of
// the example.
func TestParity_SchemaSuggest(t *testing.T) {
	cases := []struct {
		name    string
		cliArgs []string
		toolIn  map[string]any
	}{
		{"fields", []string{"schema", "suggest", "Ordering.Order"}, map[string]any{"object": "Ordering.Order"}},
		{"types", []string{"schema", "suggest", "Ordering.OrderPlaced", "-n", "3"}, map[string]any{"object": "Ordering.OrderPlaced", "limit": 3}},
		{"with type", []string{"schema", "suggest", "Payment", "--type", "Invoice"}, map[string]any{"object": "Payment", "type": "Invoice"}},
		{"property is not a type", []string{"schema", "suggest", "Payment", "--type", "customer"}, map[string]any{"object": "Payment", "type": "customer"}},
		{"batch all", []string{"schema", "suggest", "--all", "-n", "2"}, map[string]any{"all": true, "limit": 2}},
		{"batch context", []string{"schema", "suggest", "--context", "Payments"}, map[string]any{"context": "Payments"}},
		{"batch and object", []string{"schema", "suggest", "Payment", "--all"}, map[string]any{"object": "Payment", "all": true}},
		{"batch with type", []string{"schema", "suggest", "--context", "Ordering", "--type", "Order"}, map[string]any{"context": "Ordering", "type": "Order"}},
		{"no target", []string{"schema", "suggest"}, map[string]any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t, copyExample(t))
			p.schema = fixtureDB(t)
			cli := p.run(append(tc.cliArgs, "--json")...)
			mcpDir := copyExample(t)
			res := callTool(t, core.Deps{
				Build: testBuild, Schema: fixtureDB(t), Log: discard(),
				Files: func() (core.Files, error) { return store.Open(mcpDir) },
			}, "schema_suggest", tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, cli.stdout, string(got))
		})
	}
}

func none(*testing.T) core.SchemaDB         { return nil }
func fake(*testing.T) core.SchemaDB         { return fixtureSearcher{} }
func notInstalled(*testing.T) core.SchemaDB { return schemadb.NotInstalled("") }

func callTool(t *testing.T, d core.Deps, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	ctx := context.Background()
	clientT, serverT := sdk.NewInMemoryTransports()
	ss, err := mcp.NewServer(d).Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })

	client := sdk.NewClient(&sdk.Implementation{Name: "parity-test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestParity_ProjectOperations runs the project operations through the CLI
// and MCP, each against its own copy of the same project with the same
// identity source, and compares the envelopes. The CLI reads the apply
// document from a file or stdin; MCP passes it inline.
func TestParity_ProjectOperations(t *testing.T) {
	modelYAML, err := os.ReadFile(filepath.Join(exampleDir, "model.yaml"))
	require.NoError(t, err)
	// A line in another currency: R-002 fails (the trace cases).
	const tracePayload = `{"total": {"amount": 5, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 5, "currency": "USD"}}]}`
	const exactPayload = `{"total": {"amount": 0.3, "currency": "EUR"}, "lines": [{"quantity": 2, "price": {"amount": 0.1, "currency": "EUR"}}, {"quantity": 1, "price": {"amount": 0.1, "currency": "EUR"}}]}`
	const finePayload = `{"total": {"amount": 0.305, "currency": "EUR"}, "lines": []}`
	// Past the decimal type (45 places; 1e-400): refused, never rounded.
	const longPayload = `{"total": {"amount": 0.250000000000000000000000000000000000000000001, "currency": "EUR"}, "lines": []}`
	const tinyPayload = `{"total": {"amount": 1e-400, "currency": "EUR"}, "lines": []}`
	const refund = "contexts:\n  - name: Payments\n    objects:\n      - {name: Refund, kind: value_object}\n"
	const lifecycle = "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        machines:\n          - name: lifecycle\n            transitions:\n"
	const newEvent = lifecycle + "              - {from: Paid, to: Refunded, event: RefundIssued}\n"
	const withShard = "shard: payments\nglossary:\n  - {name: Refund, definition: money back}\n  - {name: Chargeback, shard: disputes}\n  - {name: Order, shard: payments}\n"
	const badShard = "glossary:\n  - {name: Refund, shard: Not_A_Shard}\n"
	copySharded := func(t *testing.T) string {
		dir := copyExample(t)
		pf := filepath.Join(dir, model.ProjectFile)
		data, err := os.ReadFile(pf)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(pf, append(data, "layout:\n  glossary: dir\n"...), 0o600))
		require.NoError(t, os.Mkdir(filepath.Join(dir, "glossary"), 0o755))
		require.NoError(t, os.Rename(filepath.Join(dir, model.GlossaryFile), filepath.Join(dir, "glossary", "ordering.yaml")))
		return dir
	}
	const withSources = "requirements:\n  - {id: REQ-001, external_id: MCC-13-72, sources: [{ref: \"MCC § 13-72\", url: \"https://example.org/m\"}]}\ncontexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        sources: [{path: app/order.ts, line: 4}]\n"
	const badSource = "glossary:\n  - {name: Order, sources: [{url: \"javascript:alert(1)\"}]}\n"
	const badEvent = newEvent + "              - {from: Paid, to: Cancelled, event: Customer}\n              - {from: Paid, to: Cancelled, event: \"x y\"}\n"
	enumDoc := func(enum string) string {
		return `{"contexts":[{"name":"Ordering","objects":[{"name":"Order","fields":[{"name":"mood","type":"string","enum":` + enum + `}]}]}]}`
	}
	empty := func(t *testing.T) string { return t.TempDir() }
	missing := func(t *testing.T) string { return filepath.Join(t.TempDir(), "new", "project") }
	initialised := func(t *testing.T) string {
		dir := t.TempDir()
		p := newProject(t, dir)
		p.ids = seededIDs(3)
		require.Equal(t, contract.ExitOK, p.run("init", "Checkout").code)
		return dir
	}
	// A flow with an instance starting part way and an interruption
	// (REQ-039, G1).
	const instancesDoc = "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        instances:\n          - {name: second, aggregate: Order, start: Nowhere}\n" +
		"        interruptions:\n          - {when: The customer leaves, event: OrderCancelled}\n"
	// withEffects: Placed -> Paid sets the total from the payment, and the
	// instance second starts placed with a total.
	withEffects := func(t *testing.T) string {
		dir := copyExample(t)
		p := newProject(t, dir)
		for _, args := range [][]string{
			{"machine", "transition", "edit", "Ordering.Order#lifecycle/Placed:Paid", "--guard", "", "--effect", "total=event.amount"},
			{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed",
				"--with", `total={"amount": 5, "currency": "EUR"}`, "--with", `lines=[]`},
		} {
			require.Equal(t, contract.ExitOK, p.run(args...).code, args)
		}
		return dir
	}
	effectsDoc := `contexts:
  - name: Ordering
    objects:
      - name: Order
        machines:
          - name: lifecycle
            transitions:
              - {from: Paid, to: Shipped, event: OrderShipped, effects: {total: "{'amount': total.amount, 'currency': 'EUR'}", lines: "[]"}}
`
	withDoc := `contexts:
  - name: Ordering
    flows:
      - name: PlaceOrder
        instances:
          - {name: second, aggregate: Order, start: Placed, with: {total: {amount: 5, currency: EUR}, lines: [], placedAt: null}}
`
	withInstance := func(t *testing.T) string {
		dir := copyExample(t)
		p := newProject(t, dir)
		for _, args := range [][]string{
			{"flow", "instance", "add", "Ordering.PlaceOrder", "second", "--aggregate", "Order", "--start", "Placed"},
			{"flow", "step", "add", "Ordering.PlaceOrder", "Settle", "--instance", "second", "--event", "PaymentReceived"},
			{"flow", "interruption", "add", "Ordering.PlaceOrder", "--when", "The customer leaves", "--event", "OrderCancelled"},
		} {
			require.Equal(t, contract.ExitOK, p.run(args...).code, args)
		}
		return dir
	}
	// REQ-044: the order shared and held by PlaceOrder, the failure path
	// cancelling it (a compensation the lock skips).
	withLock := func(t *testing.T) string {
		dir := copyExample(t)
		p := newProject(t, dir)
		for _, args := range [][]string{
			{"flow", "instance", "edit", "Ordering.PlaceOrder", "order", "--shared"},
			{"flow", "step", "edit", "Ordering.PlaceOrder/PlaceOrder", "--holds", "order"},
			{"flow", "failure", "edit", "Ordering.PlaceOrder/PlaceOrder", "1", "--event", "OrderCancelled"},
		} {
			require.Equal(t, contract.ExitOK, p.run(args...).code, args)
		}
		return dir
	}
	cases := []struct {
		name    string
		dir     func(*testing.T) string
		schema  core.SchemaDB
		cliArgs []string
		stdin   string
		tool    string
		toolIn  map[string]any
	}{
		{"init", empty, nil, []string{"init", "Checkout"}, "", "project_init", map[string]any{"name": "Checkout"}},
		{"init dry run", empty, nil, []string{"init", "Shop", "--namespace", "com.example.shop", "--dry-run"}, "",
			"project_init", map[string]any{"name": "Shop", "namespace": "com.example.shop", "dry_run": true}},
		{"init dry run in a missing directory", missing, nil, []string{"init", "Shop", "--dry-run"}, "",
			"project_init", map[string]any{"name": "Shop", "dry_run": true}},
		{"init exists", copyExample, nil, []string{"init", "Checkout"}, "", "project_init", map[string]any{"name": "Checkout"}},
		{"init bad template", empty, nil, []string{"init", "Checkout", "--template", "x"}, "",
			"project_init", map[string]any{"name": "Checkout", "template": "x"}},
		{"validate", copyExample, nil, []string{"validate"}, "", "validate", map[string]any{}},
		{"validate errors", copyExample, fixtureSearcher{}, []string{"validate"}, "", "validate", map[string]any{}},
		{"validate no project", empty, nil, []string{"validate"}, "", "validate", map[string]any{}},
		{"export", copyExample, nil, []string{"export"}, "", "model_get", map[string]any{}},
		{"apply model.yaml", initialised, knownTerms{}, []string{"apply", "-f", "-"}, string(modelYAML),
			"model_apply", map[string]any{"document": string(modelYAML)}},
		{"apply dry run", copyExample, nil, []string{"apply", "-f", "-", "--dry-run"}, refund,
			"model_apply", map[string]any{"document": refund, "dry_run": true}},
		{"apply bad event", copyExample, nil, []string{"apply", "-f", "-"}, badEvent,
			"model_apply", map[string]any{"document": badEvent}},
		{"apply unknown bare event", copyExample, nil, []string{"apply", "-f", "-"}, newEvent,
			"model_apply", map[string]any{"document": newEvent}},
		{"apply no document", copyExample, nil, []string{"apply"}, "", "model_apply", map[string]any{"document": ""}},
		{"apply sources", copyExample, nil, []string{"apply", "-f", "-"}, withSources,
			"model_apply", map[string]any{"document": withSources}},
		{"apply bad source", copyExample, nil, []string{"apply", "-f", "-"}, badSource,
			"model_apply", map[string]any{"document": badSource}},
		{"apply enum null", copyExample, nil, []string{"apply", "-f", "-"}, enumDoc(`["a",null]`),
			"model_apply", map[string]any{"document": enumDoc(`["a",null]`)}},
		{"apply enum bool", copyExample, nil, []string{"apply", "-f", "-"}, enumDoc(`[true]`),
			"model_apply", map[string]any{"document": enumDoc(`[true]`)}},
		{"apply enum empty value", copyExample, nil, []string{"apply", "-f", "-"}, enumDoc(`["a",""]`),
			"model_apply", map[string]any{"document": enumDoc(`["a",""]`)}},
		{"apply enum duplicate", copyExample, nil, []string{"apply", "-f", "-"}, enumDoc(`["a","b","a"]`),
			"model_apply", map[string]any{"document": enumDoc(`["a","b","a"]`)}},
		{"apply enum numbers", copyExample, nil, []string{"apply", "-f", "-"}, enumDoc(`[1,2.5]`),
			"model_apply", map[string]any{"document": enumDoc(`[1,2.5]`)}},
		{"export sharded", copySharded, nil, []string{"export"}, "", "model_get", map[string]any{}},
		{"apply shard", copySharded, nil, []string{"apply", "-f", "-"}, withShard,
			"model_apply", map[string]any{"document": withShard}},
		{"apply bad shard", copySharded, nil, []string{"apply", "-f", "-"}, badShard,
			"model_apply", map[string]any{"document": badShard}},
		{"apply parse error", copyExample, nil, []string{"apply", "-f", "-"}, "contexts: {}\n",
			"model_apply", map[string]any{"document": "contexts: {}\n"}},
		{"fmt", copyExample, nil, []string{"fmt", "--dry-run"}, "", "model_fmt", map[string]any{"dry_run": true}},
		{"rm needs yes", copyExample, nil, []string{"rm", "Ordering.Money"}, "", "model_rm", map[string]any{"ref": "Ordering.Money"}},
		{"rm", copyExample, nil, []string{"rm", "Ordering.Money", "--yes"}, "", "model_rm", map[string]any{"ref": "Ordering.Money", "yes": true}},
		{"rm dry run", copyExample, nil, []string{"rm", "REQ-002", "--dry-run"}, "", "model_rm", map[string]any{"ref": "REQ-002", "dry_run": true}},
		// also_refs with their relation: what goes with a machine and a flow.
		{"rm machine", copyExample, nil, []string{"rm", "Ordering.Order#lifecycle", "--kind", "machine", "--yes"}, "",
			"model_rm", map[string]any{"ref": "Ordering.Order#lifecycle", "kind": "machine", "yes": true}},
		{"rm flow dry run", copyExample, nil, []string{"rm", "Ordering.PlaceOrder", "--kind", "flow", "--dry-run"}, "",
			"model_rm", map[string]any{"ref": "Ordering.PlaceOrder", "kind": "flow", "dry_run": true}},
		{"simulate in a flow", withInstance, nil, []string{"machine", "simulate", "Ordering.Order#lifecycle", "--flow", "PlaceOrder", "--instance", "second",
			"--interrupt", "The customer leaves"}, "", "machine_simulate",
			map[string]any{"machine": "Ordering.Order#lifecycle", "flow": "PlaceOrder", "instance": "second", "interrupt": "The customer leaves"}},
		{"simulate an unknown interruption", withInstance, nil, []string{"machine", "simulate", "Ordering.Order#lifecycle", "--flow", "PlaceOrder", "--interrupt", "x"}, "",
			"machine_simulate", map[string]any{"machine": "Ordering.Order#lifecycle", "flow": "PlaceOrder", "interrupt": "x"}},
		// A flow run is flow simulate on the CLI and machine_simulate with a flow
		// and no machine on MCP; the CLI's data is the tool's data.run.
		{"simulate a flow run", withInstance, nil, []string{"flow", "simulate", "PlaceOrder", "--instance-payload", `second={"total": {"amount": 5, "currency": "EUR"}}`,
			"--payload", `Settle={"amount": {"amount": 5, "currency": "EUR"}}`, "--interrupt", "The customer leaves", "--interrupt-at", "3"}, "", "machine_simulate",
			map[string]any{"flow": "PlaceOrder", "instance_payload": []any{`second={"total": {"amount": 5, "currency": "EUR"}}`},
				"payload": []any{`Settle={"amount": {"amount": 5, "currency": "EUR"}}`}, "interrupt": "The customer leaves", "interrupt_at": "3"}},
		// G3: several instances and compensation targets (CLI only: the
		// MCP side is model_apply, so parity here is each op's own JSON).
		{"a flow run whose step delivers to several instances", copyExample, nil, []string{"flow", "simulate", "PlaceOrder",
			"--instance-payload", `payment={"amount": {"amount": 10, "currency": "EUR"}}`, "--instance-payload", `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 9, "currency": "EUR"}}`,
			"--payload", `CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}`, "--expect", "failed@CapturePayment"}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "instance_payload": []any{`payment={"amount": {"amount": 10, "currency": "EUR"}}`, `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 9, "currency": "EUR"}}`},
				"payload": []any{`CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}`}, "expect": "failed@CapturePayment"}},
		{"simulate a flow run that is not what it expects", copyExample, nil, []string{"flow", "simulate", "PlaceOrder", "--expect", "done"}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "expect": "done"}},
		{"simulate a flow run with a failure path and its payload", copyExample, nil, []string{"flow", "simulate", "PlaceOrder",
			"--instance-payload", `payment={"amount": {"amount": 10, "currency": "EUR"}}`, "--instance-payload", `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`,
			"--payload", `CapturePayment={"amount": {"amount": 9, "currency": "EUR"}}`, "--failure", "CapturePayment=1", "--failure-payload", "CapturePayment={}", "--expect", "failed@2"}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "instance_payload": []any{`payment={"amount": {"amount": 10, "currency": "EUR"}}`, `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`},
				"payload": []any{`CapturePayment={"amount": {"amount": 9, "currency": "EUR"}}`}, "failure": []any{"CapturePayment=1"}, "failure_payload": []any{"CapturePayment={}"}, "expect": "failed@2"}},
		{"simulate a flow run with a blank expect", copyExample, nil, []string{"flow", "simulate", "PlaceOrder", "--expect", ""}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "expect": ""}},
		{"simulate a flow run another run holds a lock of", withLock, nil, []string{"flow", "simulate", "PlaceOrder", "--held", "order", "--expect", "failed@PlaceOrder"}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "held": []any{"order"}, "expect": "failed@PlaceOrder"}},
		{"simulate a flow run holding an instance with no lock", copyExample, nil, []string{"flow", "simulate", "PlaceOrder", "--held", "order"}, "",
			"machine_simulate", map[string]any{"flow": "PlaceOrder", "held": []any{"order"}}},
		{"apply instances", copyExample, nil, []string{"apply", "-f", "-"}, instancesDoc, "model_apply", map[string]any{"document": instancesDoc}},
		// Effects: simulate shows what they set and the rules that fail
		// after; apply writes them; rm lists the transitions that set a field.
		{"simulate with effects", withEffects, nil, []string{"machine", "simulate", "Ordering.Order#lifecycle", "--flow", "PlaceOrder", "--instance", "second",
			"--event", `PaymentReceived={"amount": {"amount": 7, "currency": "EUR"}}`}, "", "machine_simulate",
			map[string]any{"machine": "Ordering.Order#lifecycle", "flow": "PlaceOrder", "instance": "second", "event": []any{`PaymentReceived={"amount": {"amount": 7, "currency": "EUR"}}`}}},
		{"apply effects", copyExample, nil, []string{"apply", "-f", "-"}, effectsDoc, "model_apply", map[string]any{"document": effectsDoc}},
		{"rm a field effects set", withEffects, nil, []string{"rm", "Ordering.Order.total", "--dry-run"}, "",
			"model_rm", map[string]any{"ref": "Ordering.Order.total", "dry_run": true}},
		{"apply with: values", copyExample, nil, []string{"apply", "-f", "-"}, withDoc, "model_apply", map[string]any{"document": withDoc}},
		{"apply with: values breached inside", copyExample, nil, []string{"apply", "-f", "-"}, withNestedDoc, "model_apply", map[string]any{"document": withNestedDoc}},
		{"rename a field effects and with: name", withEffects, nil, []string{"rename", "Ordering.Order.total", "due"}, "",
			"model_rename", map[string]any{"ref": "Ordering.Order.total", "new_name": "due"}},
		// Exact decimals (issue #59): a sum of cents equals its total, and a
		// payload with more places than Money.amount's scale is refused.
		{"rule test exact decimals", copyExample, nil, []string{"rule", "test", "R-001", "--payload", exactPayload, "--expect", "pass"}, "",
			"rule_test", map[string]any{"rule": "R-001", "payload": exactPayload, "expect": "pass"}},
		{"rule test past the scale", copyExample, nil, []string{"rule", "test", "R-001", "--payload", finePayload}, "",
			"rule_test", map[string]any{"rule": "R-001", "payload": finePayload}},
		{"rule test past the decimal type", copyExample, nil, []string{"rule", "test", "R-001", "--payload", longPayload}, "",
			"rule_test", map[string]any{"rule": "R-001", "payload": longPayload}},
		{"rule test below the decimal type", copyExample, nil, []string{"rule", "test", "R-001", "--payload", tinyPayload}, "",
			"rule_test", map[string]any{"rule": "R-001", "payload": tinyPayload}},
		// Rules unchecked only by evaluation (issue #110): a payload with no
		// expectation is evaluated, not passed; a simulation lists the field
		// each unchecked rule needed.
		{"rule test no expectation", copyExample, nil, []string{"rule", "test", "R-002", "--payload", tracePayload}, "",
			"rule_test", map[string]any{"rule": "R-002", "payload": tracePayload}},
		{"machine simulate unchecked by evaluation", copyExample, nil, []string{"machine", "simulate", "Ordering.Order#lifecycle", "--object", `{"total": {"amount": 5, "currency": "EUR"}}`}, "",
			"machine_simulate", map[string]any{"machine": "Ordering.Order#lifecycle", "object": `{"total": {"amount": 5, "currency": "EUR"}}`}},
		// Traces (L5A): a failing payload's trace, and a failing gate's why.
		{"rule test trace", copyExample, nil, []string{"rule", "test", "R-002", "--payload", tracePayload, "--trace"}, "",
			"rule_test", map[string]any{"rule": "R-002", "payload": tracePayload, "trace": true}},
		{"rule test trace a failing gate", copyExample, nil, []string{"rule", "test", "R-002", "--payload", tracePayload, "--expect", "pass", "--trace"}, "",
			"rule_test", map[string]any{"rule": "R-002", "payload": tracePayload, "expect": "pass", "trace": true}},
		{"rm ambiguous", copyExample, nil, []string{"rm", "Order"}, "", "model_rm", map[string]any{"ref": "Order"}},
		{"rm by uri", copyExample, nil, []string{"rm", "df://com.example.checkout/glossary/Payment#01M7N59SS6W50447GKZ9A93FEV", "--yes"}, "",
			"model_rm", map[string]any{"ref": "df://com.example.checkout/glossary/Payment#01M7N59SS6W50447GKZ9A93FEV", "yes": true}},
		{"rename", copyExample, nil, []string{"rename", "Ordering.Customer", "Client"}, "", "model_rename", map[string]any{"ref": "Ordering.Customer", "new_name": "Client"}},
		{"rename move", copyExample, nil, []string{"rename", "Ordering.Money", "Payments.Money", "--dry-run"}, "",
			"model_rename", map[string]any{"ref": "Ordering.Money", "new_name": "Payments.Money", "dry_run": true}},
		{"rename taken", copyExample, nil, []string{"rename", "Payments", "Ordering"}, "", "model_rename", map[string]any{"ref": "Payments", "new_name": "Ordering"}},
		{"schema map", copyExample, knownTerms{}, []string{"schema", "map", "Ordering.OrderPlaced", "schema:Order"}, "",
			"schema_map", map[string]any{"target": "Ordering.OrderPlaced", "term": "schema:Order"}},
		{"schema map fields", copyExample, knownTerms{}, []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue", "--dry-run"}, "",
			"schema_map", map[string]any{"target": "Ordering.Order", "term": "schema:Order", "field": []any{"id=schema:orderNumber", "total=schema:totalPaymentDue"}, "dry_run": true}},
		{"schema map fields write", copyExample, knownTerms{}, []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue"}, "",
			"schema_map", map[string]any{"target": "Ordering.Order", "term": "schema:Order", "field": []any{"id=schema:orderNumber", "total=schema:totalPaymentDue"}}},
		{"schema map fields unchecked", copyExample, nil, []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "id=orderNumber"}, "",
			"schema_map", map[string]any{"target": "Ordering.Order", "term": "schema:Order", "field": []any{"id=orderNumber"}}},
		{"schema map unchecked", copyExample, nil, []string{"schema", "map", "Ordering.OrderLine.price", "price"}, "",
			"schema_map", map[string]any{"target": "Ordering.OrderLine.price", "term": "price"}},
		{"search for", copyExample, fixtureSearcher{}, []string{"schema", "search", "order", "--for", "Ordering.Order", "-n", "1"}, "",
			"schema_search", map[string]any{"query": "order", "for": "Ordering.Order", "limit": 1}},
		{"search for missing", copyExample, fixtureSearcher{}, []string{"schema", "search", "order", "--for", "Ordering.Nope"}, "",
			"schema_search", map[string]any{"query": "order", "for": "Ordering.Nope"}},
		{"schema unmap", copyExample, nil, []string{"schema", "unmap", "Ordering.Order.status", "--custom"}, "",
			"schema_unmap", map[string]any{"target": "Ordering.Order.status", "custom": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t, tc.dir(t))
			p.ids, p.schema, p.stdin = seededIDs(9), tc.schema, tc.stdin
			cli := p.run(append(tc.cliArgs, "--json")...)

			mcpDir := tc.dir(t)
			res := callTool(t, core.Deps{
				Build: testBuild, Schema: tc.schema, Log: discard(), IDs: seededIDs(9),
				Files: func() (core.Files, error) {
					files, err := store.Open(mcpDir)
					if err != nil { // as setup reports it
						return nil, contract.Fail(contract.ExitNotFound, "project.not_found", "cannot open project directory: "+err.Error(), "")
					}
					return files, nil
				},
			}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			if tc.cliArgs[0] == "flow" && tc.cliArgs[1] == "simulate" {
				got = flowRunOf(t, got)
			}

			assert.JSONEq(t, cli.stdout, string(got))
			var env struct{ OK bool }
			require.NoError(t, json.Unmarshal(got, &env))
			assert.Equal(t, !env.OK, res.IsError, "IsError must be set exactly when ok is false")
		})
	}
}

// machine_simulate with neither a machine nor a flow is a bad value whose
// hint lists the machines: MCP only, since the CLI's machine simulate takes
// <machine> and flow simulate <flow> (docs/contract.md, MCP-only inputs).
func TestMCP_MachineSimulateWithNothing(t *testing.T) {
	dir := copyExample(t)
	res := callTool(t, core.Deps{Build: testBuild, Log: discard(),
		Files: func() (core.Files, error) { return store.Open(dir) }}, "machine_simulate", map[string]any{})
	require.True(t, res.IsError)
	b, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	env := envelope(t, result{stdout: string(b)})
	assert.False(t, env.OK)
	require.Len(t, env.Problems, 1)
	assert.Equal(t, "model.bad_value", env.Problems[0].Code)
	assert.Equal(t, "domainforge machine list", env.Problems[0].Hint)
}

// flowRunOf is machine_simulate's envelope of a flow run as flow simulate's:
// its data is the tool's data.run, whose other fields are empty
// (docs/contract.md, MCP-only inputs).
func flowRunOf(t *testing.T, env []byte) []byte {
	t.Helper()
	var e map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(env, &e))
	if string(e["data"]) != "null" {
		var data struct {
			Steps []any           `json:"steps"`
			Run   json.RawMessage `json:"run"`
		}
		require.NoError(t, json.Unmarshal(e["data"], &data))
		assert.Empty(t, data.Steps, "a flow run's other fields are empty")
		e["data"] = data.Run
	}
	out, err := json.Marshal(e)
	require.NoError(t, err)
	return out
}

// withNestedDoc (L3): a with: value is whole, and checked at every level:
// a total without its currency, a line below its quantity's min.
const withNestedDoc = `contexts:
  - name: Ordering
    flows:
      - name: PlaceOrder
        instances:
          - {name: second, aggregate: Order, start: Placed, with: {total: {amount: 5}, lines: [{id: 00000000-0000-4000-8000-0000000000a1, sku: S, quantity: 0, price: {amount: 1, currency: EUR}}]}}
`

// The breaches inside the with: values are written (semantic) and are one
// flow.with_value each, naming the nested field (the parity case "apply
// with: values breached inside" checks MCP gives the same).
func TestApply_WithValuesBreachedInside(t *testing.T) {
	p := newProject(t, copyExample(t))
	p.ids, p.stdin = seededIDs(9), withNestedDoc
	r := p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	var msgs []string
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == model.CodeWithValue {
			msgs = append(msgs, pr.Field+": "+pr.Message)
		}
	}
	assert.Equal(t, []string{
		"instances/0/with/lines: flow PlaceOrder: the instance second starts with lines: lines[0].quantity: it is below its min 1",
		"instances/0/with/total: flow PlaceOrder: the instance second starts with total: total.currency is required and absent",
	}, msgs)
}

// A payload number past the decimal type (45 places, 1e-400) is refused
// where it is read, model.bad_payload and exit 2, on the command line and
// over MCP alike: never rounded to 0.25 or 0.
func TestPayload_PastTheDecimalTypeIsRefused(t *testing.T) {
	for _, payload := range []string{
		`{"total": {"amount": 0.250000000000000000000000000000000000000000001, "currency": "EUR"}, "lines": []}`,
		`{"total": {"amount": 1e-400, "currency": "EUR"}, "lines": []}`,
	} {
		p := newProject(t, copyExample(t))
		r := p.run("rule", "test", "R-001", "--payload", payload, "--json")
		assert.Equal(t, 2, r.code, r.stdout)
		env := envelope(t, r)
		assert.Equal(t, []string{"model.bad_payload"}, contracttest.CodesOf(env.Problems), r.stdout)
		dir := copyExample(t)
		res := callTool(t, core.Deps{Build: testBuild, Log: discard(), Files: func() (core.Files, error) { return store.Open(dir) }},
			"rule_test", map[string]any{"rule": "R-001", "payload": payload})
		assert.True(t, res.IsError)
		got, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		assert.Contains(t, string(got), `"code":"model.bad_payload"`)
		assert.Contains(t, string(got), "cannot be kept exactly")
	}
}
