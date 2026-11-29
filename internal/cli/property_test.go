//go:build !js

package cli

// Generic property tests (s10b): every operation in core.Operations and every
// element kind in core.ElementKinds goes through the same checks, driven by
// the operation catalog (agent describe), so a new operation or kind cannot
// skip them. This file holds the harness and the fixture table; the
// properties are in property_*_test.go:
//
//	property_writes_test.go     1 dry run equals the real run, 2 a second run changes nothing,
//	                            6 filesystem reality (links, case-folding disks, a project in a repo)
//	property_roundtrip_test.go  3 export -> apply, after random edit sequences
//	property_parity_test.go     4 CLI and MCP agree, inputs generated from the input schemas
//	property_hostile_test.go    5 hostile input is refused without panics, exit 70 or runaway allocation
//	property_envelope_test.go   7 envelope invariants, exit codes and hints
//
// The suite runs in `task test`. DF_PROPERTY=full (not a DOMAINFORGE_
// variable: isolate clears those) widens it: more random-edit seeds, every
// hostile corpus entry on every field, links at every written file. CI runs
// it in that mode too.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/SandwichLabs/domainforge/internal/projects"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// fullProperties is DF_PROPERTY=full: the slow, wide variant.
var fullProperties = os.Getenv("DF_PROPERTY") == "full"

// specDir is the dogfood project, resolved before any test changes directory.
var specDir = func() string {
	d, err := filepath.Abs(filepath.Join("..", "..", "spec"))
	if err != nil {
		panic(err)
	}
	return d
}()

// catalog is the operation catalog, as agent describe returns it.
var catalog = sync.OnceValue(func() core.Catalog {
	res, err := core.AgentDescribe().Run(context.Background(), core.Deps{Build: testBuild}, core.AgentDescribeIn{})
	if err != nil {
		panic(err)
	}
	return res.Data
})

// catalogOp returns the catalog entry of an operation.
func catalogOp(t testing.TB, name string) core.CatalogOp {
	t.Helper()
	for _, op := range catalog().Operations {
		if op.Name == name {
			return op
		}
	}
	t.Fatalf("no operation %q in the catalog", name)
	return core.CatalogOp{}
}

// properties returns an operation's input schema properties that the
// command line also takes: name to type ("string", "integer", "boolean",
// "number", "array"). An MCP-only input (machine_simulate's flow run) is
// left out: the CLI's form of it is another operation's (flow simulate).
func properties(op core.CatalogOp) map[string]string {
	out := map[string]string{}
	s, _ := op.InputSchema.(map[string]any)
	ps, _ := s["properties"].(map[string]any)
	bound := map[string]bool{}
	for _, f := range op.Flags {
		bound[f.Property] = true
	}
	for _, a := range op.Args {
		bound[a.Property] = true
	}
	for name, v := range ps {
		if !bound[name] {
			continue
		}
		p, _ := v.(map[string]any)
		switch ty := p["type"].(type) {
		case string:
			out[name] = ty
		case []any:
			for _, x := range ty {
				if x != "null" {
					out[name], _ = x.(string)
				}
			}
		}
	}
	return out
}

// required lists an operation's required input properties.
func required(op core.CatalogOp) []string {
	s, _ := op.InputSchema.(map[string]any)
	var out []string
	for _, r := range asSlice(s["required"]) {
		if name, ok := r.(string); ok {
			out = append(out, name)
		}
	}
	// An argument the CLI requires though MCP does not (mcp:"optional").
	for _, a := range op.Args {
		if !a.Optional && !slices.Contains(out, a.Property) {
			out = append(out, a.Property)
		}
	}
	return out
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func hasProperty(op core.CatalogOp, name string) bool {
	_, ok := properties(op)[name]
	return ok
}

// isWrite reports whether an operation can change files: not read only.
func isWrite(op core.CatalogOp) bool { return !op.ReadOnly }

// ---- fixtures -------------------------------------------------------------

// fixture is a valid call of one operation: its input, by input schema
// property (what MCP takes; a file flag's property holds the content), and
// the project it runs against.
type fixture struct {
	label   string
	project string // "checkout" (default), "spec", "empty"
	schema  func() core.SchemaDB
	// prep changes the project copy first (a hand edit fmt can undo, a
	// deleted generated file gen can restore).
	prep func(t *testing.T, dir string)
	// in is the input; inFn, when set, builds it from the prepared copy.
	in   map[string]any
	inFn func(t *testing.T, dir string) map[string]any
	// fails is set for a fixture that is expected to fail (a read with no
	// database, say): the envelope checks still run, the write properties
	// skip it.
	fails bool
	// writesOutside is the one file outside the project an operation writes
	// (relative to the sandbox): config set's user config, or the list of
	// projects for the project list's commands.
	writesOutside string
	// registry puts the list of projects in the sandbox (data/), where the
	// snapshots see it; otherwise it is beside the sandbox, so an init or a
	// duplicate that adds itself to the list writes only the project.
	registry bool
	// deletesProject is set for project delete: there is no model after
	// it, and it refuses to run while any file it did not write (a planted
	// link included) is among the project's, by design.
	deletesProject bool
}

func (f fixture) input(t *testing.T, dir string) map[string]any {
	in := map[string]any{}
	for k, v := range f.in {
		in[k] = v
	}
	if f.inFn != nil {
		for k, v := range f.inFn(t, dir) {
			in[k] = v
		}
	}
	return in
}

func (f fixture) name(op string) string {
	if f.label == "" {
		return op
	}
	return op + "/" + f.label
}

func searcher() core.SchemaDB { return fixtureSearcher{} }
func allTerms() core.SchemaDB { return knownTerms{} }

const refundDoc = "contexts:\n  - name: Payments\n    objects:\n      - {name: Refund, kind: value_object}\n"

// exemptOps are operations no fixture runs, with the reason.
var exemptOps = map[string]string{
	"db.pull":    "installs the schema database: network and the data directory, covered by db_test.go",
	"embed.pull": "reports the embedding server, network only, covered by db_test.go",
}

// fixtures has at least one valid call of every operation not in exemptOps
// (TestProperty_EveryOperationHasAFixture keeps it complete), against the
// checkout example unless said otherwise.
var fixtures = map[string][]fixture{
	"version":       {{}},
	"schema.search": {{in: map[string]any{"query": "order", "limit": 1}, schema: searcher}},
	"schema.show":   {{in: map[string]any{"id": "Order"}, schema: allTerms}},
	"schema.tree":   {{in: map[string]any{"id": "Order"}, schema: searcher, fails: true}},
	"db.status":     {{fails: true}}, // no assets seam in tests: db.unavailable
	"embed.status":  {{fails: true}},
	"init":          {{project: "empty", in: map[string]any{"name": "Shop"}}},
	"validate":      {{}},
	"export":        {{}},
	"apply": {{in: map[string]any{"document": refundDoc}},
		// The check (docs/contract.md, Checks): a document that would change the project fails it.
		{label: "check", in: map[string]any{"document": refundDoc, "check": true}, fails: true}},
	"fmt":                  {{prep: handEdit, in: map[string]any{}}},
	"project.restore":      {{inFn: restoreGlossary, in: map[string]any{"yes": true}}},
	"import.list":          {{prep: withImport}},
	"import.add":           {{in: map[string]any{"name": "Hud", "path": "../hud", "namespace": "gov.hud"}}},
	"import.rm":            {{prep: withImport, in: map[string]any{"name": "Rlto", "yes": true}}},
	"import.pin":           {{prep: withImport, in: map[string]any{"name": "Rlto"}, fails: true}}, // no import opener in tests
	"context.add":          {{in: map[string]any{"name": "Shipping", "description": "Getting orders to customers."}}},
	"context.list":         {{}},
	"context.show":         {{in: map[string]any{"context": "Ordering"}}},
	"context.edit":         {{in: map[string]any{"context": "Ordering", "description": "Orders."}}},
	"context.rename":       {{in: map[string]any{"context": "Payments", "new_name": "Billing"}}},
	"context.rm":           {{in: map[string]any{"context": "Payments", "yes": true}}},
	"context.relate":       {{in: map[string]any{"from": "Payments", "to": "Ordering", "kind": "conformist", "role": "downstream"}}},
	"context.unrelate":     {{in: map[string]any{"from": "Ordering", "to": "Payments"}}},
	"object.add":           {{in: map[string]any{"object": "Ordering.Coupon", "kind": "value_object", "description": "A discount."}}},
	"object.list":          {{in: map[string]any{"context": "Ordering"}}},
	"object.show":          {{in: map[string]any{"object": "Ordering.Order"}}},
	"object.check":         {{in: map[string]any{"object": "Ordering.Order", "payload": `{"lines": [], "total": {"amount": 0, "currency": "EUR"}}`, "report": true}}},
	"object.edit":          {{in: map[string]any{"object": "Ordering.Customer", "description": "Someone who buys."}}},
	"object.rename":        {{in: map[string]any{"object": "Ordering.Customer", "new_name": "Client"}}},
	"object.mv":            {{in: map[string]any{"object": "Ordering.Money", "context": "Payments"}}},
	"object.rm":            {{in: map[string]any{"object": "Ordering.OrderRefunded", "yes": true}}},
	"object.field.add":     {{in: map[string]any{"object": "Ordering.Order", "name": "note", "type": "text", "max_length": "500"}}},
	"object.field.edit":    {{in: map[string]any{"field": "Ordering.Order.placedAt", "description": "When it was placed."}}},
	"object.field.rename":  {{in: map[string]any{"field": "Ordering.Order.placedAt", "new_name": "orderedAt"}}},
	"object.field.reorder": {{in: map[string]any{"field": "Ordering.Order.placedAt", "before": "id"}}},
	"object.field.rm":      {{in: map[string]any{"field": "Ordering.Customer.email", "yes": true}}},
	"term.add":             {{in: map[string]any{"name": "Refund", "definition": "Money returned.", "synonyms": []any{"Chargeback"}}}},
	"term.list":            {{}},
	"term.show":            {{in: map[string]any{"term": "Order"}}},
	"term.edit":            {{in: map[string]any{"term": "Order", "definition": "A request to buy."}}},
	"term.rename":          {{in: map[string]any{"term": "Payment", "new_name": "Charge"}}},
	"term.rm":              {{in: map[string]any{"term": "Payment", "yes": true}}},
	"req.add":              {{in: map[string]any{"title": "Refund an order", "acceptance": []any{"The payment is returned."}}}},
	"req.list":             {{}},
	"req.show":             {{in: map[string]any{"id": "REQ-001"}}},
	"req.edit":             {{in: map[string]any{"id": "REQ-002", "status": "accepted"}}},
	"req.link":             {{in: map[string]any{"id": "REQ-002", "object": "Ordering.Customer"}}},
	"req.unlink":           {{in: map[string]any{"id": "REQ-001", "object": "Ordering.Order"}}},
	"req.rm":               {{in: map[string]any{"id": "REQ-002", "yes": true}}},
	"source.add":           {{in: map[string]any{"ref": "Ordering.Order", "source": []any{`{ref: "RFC 9457 §3", url: "https://example.org/rfc9457"}`}}}},
	"source.set":           {{in: map[string]any{"ref": "REQ-001", "source": []any{`{path: app/order.ts, line: 3}`}}}},
	"source.clear": {{prep: func(t *testing.T, dir string) {
		f := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(f, append(data, "sources:\n  - ref: RFC 9457\n"...), 0o600))
	}, in: map[string]any{"ref": "Ordering.Order"}}},
	"source.list":        {{in: map[string]any{"ref": "RFC"}}},
	"schema.map":         {{in: map[string]any{"target": "Ordering.OrderPlaced", "term": "schema:Order"}, schema: allTerms}},
	"schema.unmap":       {{in: map[string]any{"target": "Ordering.Order.status", "custom": true}}},
	"schema.suggest":     {{in: map[string]any{"object": "Ordering.Order"}, schema: searcher, fails: true}},
	"machine.add":        {{in: map[string]any{"machine": "Payments.Payment#method", "field": "method"}}},
	"machine.list":       {{}},
	"machine.show":       {{in: map[string]any{"machine": "Ordering.Order#lifecycle"}}},
	"machine.edit":       {{in: map[string]any{"machine": "Ordering.Order#lifecycle", "description": "Checkout to delivery."}}},
	"machine.state.add":  {{in: map[string]any{"machine": "Ordering.Order#lifecycle", "name": "Returned", "terminal": true}}},
	"machine.state.edit": {{in: map[string]any{"state": "Ordering.Order#lifecycle/Placed", "description": "Placed, not paid."}}},
	"machine.transition.add": {{in: map[string]any{"machine": "Ordering.Order#lifecycle", "from": "Shipped", "to": "Refunded",
		"event": "OrderRefunded", "command": "refund"}}, {in: map[string]any{"machine": "Ordering.Order#lifecycle", "from": "Shipped", "to": "Refunded",
		"event": "OrderRefunded", "effect": []any{"total={'amount': 0.0, 'currency': total.currency}"}}}},
	"machine.transition.edit": {{in: map[string]any{"transition": "Ordering.Order#lifecycle/Paid:OrderShipped:Shipped", "command": "dispatch"}},
		{in: map[string]any{"transition": "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", "effect": []any{"total=event.amount", "placedAt=placedAt"}}}},
	"machine.analyze":       {{in: map[string]any{"machine": "Ordering.Order#lifecycle"}}},
	"machine.simulate":      {{in: map[string]any{"machine": "Ordering.Order#lifecycle", "event": []any{"OrderPlaced"}}}},
	"machine.rm":            {{in: map[string]any{"machine": "Payments.Payment#lifecycle", "yes": true}}},
	"machine.state.rm":      {{in: map[string]any{"state": "Payments.Payment#lifecycle/Declined", "yes": true}}},
	"machine.transition.rm": {{in: map[string]any{"transition": "Ordering.Order#lifecycle/Paid:OrderShipped:Shipped", "yes": true}}},
	"rule.rm":               {{in: map[string]any{"rule": "R-002", "yes": true}}},
	"flow.rm":               {{in: map[string]any{"flow": "Ordering.PlaceOrder", "yes": true}}},
	"flow.step.rm":          {{in: map[string]any{"step": "Ordering.PlaceOrder/CapturePayment", "yes": true}}},
	"flow.simulate": {{in: map[string]any{"flow": "Ordering.PlaceOrder", "instance_payload": []any{`order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`,
		`payment={"amount": {"amount": 10, "currency": "EUR"}}`}, "payload": []any{`CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}`},
		"expect": "done"}},
		{label: "a run that does not end as expected", in: map[string]any{"flow": "Ordering.PlaceOrder", "expect": "done"}, fails: true}},
	"flow.add":      {{in: map[string]any{"flow": "Ordering.Refund", "description": "Give the money back."}}},
	"flow.list":     {{}},
	"flow.show":     {{in: map[string]any{"flow": "Ordering.PlaceOrder"}}},
	"flow.step.add": {{in: map[string]any{"flow": "Ordering.PlaceOrder", "command": "ShipOrder", "actor": "Warehouse"}}},
	"flow.step.edit": {{in: map[string]any{"step": "Ordering.PlaceOrder/PlaceOrder", "actor": "Clerk"}},
		{in: map[string]any{"step": "Ordering.PlaceOrder/PlaceOrder", "instances": []any{"order", "payment"}}}},
	"flow.failure.add": {{in: map[string]any{"step": "Ordering.PlaceOrder/PlaceOrder", "when": "Out of stock", "compensation": "Tell the customer"}},
		{in: map[string]any{"step": "Ordering.PlaceOrder/PlaceOrder", "when": "Out of stock", "event": "OrderCancelled", "instances": []any{"order", "payment"}}}},
	"flow.failure.edit": {{in: map[string]any{"step": "Ordering.PlaceOrder/CapturePayment", "failure": "1", "instance": "payment"}},
		{in: map[string]any{"step": "Ordering.PlaceOrder/PlaceOrder", "failure": "The order has no lines", "when": "Empty", "compensation": ""}}},
	"flow.failure.rm": {{in: map[string]any{"step": "Ordering.PlaceOrder/CapturePayment", "failure": "The amount received is not the payment's amount or the order's total", "yes": true}}},
	"flow.instance.add": {{in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "aggregate": "Order", "start": "Placed"}},
		{in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "aggregate": "Order", "with": []any{`total={"amount": 5, "currency": "EUR"}`, "lines=[]"}}}},
	"flow.instance.edit": {{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "start": "Paid"}},
		{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "with": []any{"lines=[]"}}},
		{in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "order", "shared": true}}},
	"flow.instance.rm": {{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "yes": true}}},
	"flow.interruption.add": {{in: map[string]any{"flow": "Ordering.PlaceOrder", "when": "The customer leaves", "event": "OrderCancelled",
		"compensation": "Cancel the order"}}},
	"flow.interruption.edit": {{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "interruption": "1", "instances": []any{"second", "order"}}},
		{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "interruption": "The customer leaves", "instance": "", "compensation": "Nothing to put right"}}},
	"flow.interruption.rm": {{prep: withInstance, in: map[string]any{"flow": "Ordering.PlaceOrder", "interruption": "The customer leaves", "yes": true}}},
	"rule.add":             {{in: map[string]any{"object": "Ordering.OrderLine", "expression": "quantity > 0", "message": "Lines have a quantity."}}},
	"rule.list":            {{}},
	"rule.show":            {{in: map[string]any{"rule": "R-001"}}},
	"rule.edit":            {{in: map[string]any{"rule": "R-002", "severity": "error"}}},
	"rule.case.add": {{in: map[string]any{"rule": "R-001", "expect": "pass", "name": "empty order",
		"payload": `{"total": {"amount": 0, "currency": "EUR"}, "lines": []}`}}},
	"rule.case.edit": {{in: map[string]any{"rule": "R-001", "case": "lines add up", "name": "sums match"}}},
	"rule.case.rm":   {{in: map[string]any{"rule": "R-002", "case": "one currency", "yes": true}}},
	"rule.test":      {{in: map[string]any{"rule": "R-001"}}, {label: "every rule", in: map[string]any{}}, {label: "report", in: map[string]any{"report": true}}, {label: "report of a rule", in: map[string]any{"rule": "R-001", "report": true}}},
	"rule.typecheck": {{in: map[string]any{"object": "Ordering.Order", "expression": "event.amount == total", "event": "PaymentReceived"}}},
	"rule.scaffold":  {{in: map[string]any{"rule": "R-001"}}},
	"rule.link":      {{in: map[string]any{"rule": "R-002", "id": "REQ-001"}}},
	"rule.unlink":    {{in: map[string]any{"rule": "R-001", "id": "REQ-001"}}},
	"gen.openapi":    {{prep: modelChanged, in: map[string]any{}}},
	"gen.jsonschema": {{prep: modelChanged, in: map[string]any{}}},
	"gen.tla":        {{prep: modelChanged, in: map[string]any{}}},
	"gen.docs":       {{prep: modelChanged, in: map[string]any{}}},
	"gen.eval":       {{prep: modelChanged, in: map[string]any{}}},
	"gen.all":        {{prep: modelChanged, in: map[string]any{}}},
	"gen.run": {{prep: modelChanged, in: map[string]any{"write": true}},
		{label: "check stale", prep: modelChanged, in: map[string]any{"check": true}, fails: true}},
	"gen.trace":    {{in: map[string]any{"location": "gen/openapi.yaml:12"}}},
	"gen.targets":  {{}},
	"gen.settings": {{}},
	"gen.enable":   {{prep: disableJSONSchema, in: map[string]any{"target": "jsonschema"}}},
	"gen.disable":  {{in: map[string]any{"target": "jsonschema"}}},
	"gen.set": {{in: map[string]any{"target": "openapi", "key": "version", "value": "3.1.1"}},
		{in: map[string]any{"target": "jsonschema", "key": "output", "value": "gen/json"}}},
	"gen.unset":  {{prep: setOpenAPIVersion, in: map[string]any{"target": "openapi", "key": "version"}}},
	"gen.locate": {{in: map[string]any{"element": "Ordering.Order"}}},
	"gen.check": {{prep: enableTLA, in: map[string]any{"modules": []any{"Payments_Payment_lifecycle"}, "workers": 1}},
		{label: "report", prep: enableTLA, in: map[string]any{"report": true, "max_states": 100000}},
		// The tla target is off in the example: gen check refuses (tla.disabled).
		{label: "disabled", in: map[string]any{}, fails: true}},
	"rename":          {{in: map[string]any{"ref": "Ordering.Customer", "new_name": "Client"}}},
	"rm":              {{in: map[string]any{"ref": "Ordering.Money", "yes": true}}},
	"agent.describe":  {{in: map[string]any{"op": "object add"}}},
	"agent.init":      {{in: map[string]any{"skill": true}}},
	"config.get":      {{in: map[string]any{"key": "output"}}},
	"config.set":      {{in: map[string]any{"key": "db.auto_pull", "value": "false"}, writesOutside: configFile}},
	"config.list":     {{}},
	"config.path":     {{}},
	"project.list":    {{registry: true, prep: register}},
	"project.show":    {{}, {inFn: dirIn}},
	"project.open":    {{registry: true, writesOutside: registryFile, inFn: dirIn}},
	"project.edit":    {{in: map[string]any{"name": "Shop", "namespace": "com.example.shop"}}},
	"project.archive": {{registry: true, writesOutside: registryFile, prep: register, inFn: dirIn}},
	"project.unarchive": {{registry: true, writesOutside: registryFile, prep: func(t *testing.T, dir string) {
		register(t, dir)
		_, _, err := sandboxRegistry(filepath.Dir(dir), true).Update(context.Background(), dir, func(e *core.ProjectEntry) { e.Archived = true })
		require.NoError(t, err)
	}, inFn: dirIn}},
	"project.forget": {{registry: true, writesOutside: registryFile, prep: register, inFn: dirIn}},
	// duplicate copies a checkout beside the sandbox's empty project into
	// it, so every write lands in proj/.
	"project.duplicate": {{project: "empty", prep: checkoutBeside, inFn: func(_ *testing.T, dir string) map[string]any {
		return map[string]any{"source": filepath.Join(filepath.Dir(dir), "source"), "dest": dir, "name": "Shop"}
	}}},
	"project.delete": {{deletesProject: true, in: map[string]any{"yes": true, "confirm_name": "Checkout"}, inFn: dirIn}},
}

// dirIn names the sandbox's project directory.
func dirIn(_ *testing.T, dir string) map[string]any { return map[string]any{"dir": dir} }

// checkoutBeside copies the checkout example to source/, beside proj/.
func checkoutBeside(t *testing.T, dir string) {
	t.Helper()
	modeltest.CopyProject(t, exampleDir, filepath.Join(filepath.Dir(dir), "source"))
}

// kindSamples names one element of each kind in the checkout example, and
// a new name for it where it has one: the generic rm and rename run on
// every kind (TestProperty_EveryKindHasASample keeps it complete).
var kindSamples = map[string]struct{ ref, newName string }{
	core.KindContext:     {"Payments", "Billing"},
	core.KindObject:      {"Ordering.Customer", "Client"},
	core.KindField:       {"Ordering.Order.placedAt", "orderedAt"},
	core.KindTerm:        {"Customer", "Buyer"},
	core.KindRequirement: {"REQ-002", ""},
	core.KindRelation:    {"Ordering -> Payments", ""},
	core.KindMachine:     {"Ordering.Order#lifecycle", "flow"},
	core.KindState:       {"Ordering.Order#lifecycle/Shipped", "Dispatched"},
	core.KindTransition:  {"Ordering.Order#lifecycle/Paid:OrderShipped:Shipped", ""},
	core.KindRule:        {"R-002", "R-009"},
	core.KindFlow:        {"Ordering.PlaceOrder", "Checkout"},
	core.KindStep:        {"Ordering.PlaceOrder/CapturePayment", "TakePayment"},
}

// kindFixtures adds an rm and, where the kind has a name, a rename of every
// kind's sample to the fixture list.
func allFixtures() map[string][]fixture {
	out := map[string][]fixture{}
	for k, v := range fixtures {
		out[k] = slices.Clone(v)
	}
	for _, kind := range core.ElementKinds() {
		s := kindSamples[kind]
		out["rm"] = append(out["rm"], fixture{label: "kind " + kind,
			in: map[string]any{"ref": s.ref, "kind": kind, "yes": true}})
		if s.newName != "" {
			out["rename"] = append(out["rename"], fixture{label: "kind " + kind,
				in: map[string]any{"ref": s.ref, "kind": kind, "new_name": s.newName}})
		}
	}
	// The spec project too: one add, one edit, one rename, one removal.
	out["object.add"] = append(out["object.add"], fixture{label: "spec", project: "spec",
		in: map[string]any{"object": "Modelling.Snapshot", "kind": "value_object"}})
	out["object.field.add"] = append(out["object.field.add"], fixture{label: "spec", project: "spec",
		in: map[string]any{"object": "Modelling.Term", "name": "note", "type": "text"}})
	out["rename"] = append(out["rename"], fixture{label: "spec", project: "spec",
		in: map[string]any{"ref": "Generation.Target", "new_name": "Generator"}})
	out["rm"] = append(out["rm"], fixture{label: "spec", project: "spec",
		in: map[string]any{"ref": "Generation.TraceEntry", "yes": true}})
	return out
}

// handEdit leaves the glossary in a form fmt rewrites: a comment and a
// flow-style list.
// withImport declares an import (which no opener in these tests reads).
func withImport(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "domainforge.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, []byte("imports:\n  - name: Rlto\n    path: ../rlto\n    namespace: gov.chicago.rlto\n")...), 0o644))
}

func handEdit(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "glossary.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append([]byte("# written by hand\n"), data...), 0o644))
}

// withInstance declares an instance and an interruption in checkout's
// PlaceOrder flow, and adds a step, Settle, on the instance.
func withInstance(t *testing.T, dir string) {
	t.Helper()
	for _, c := range []struct {
		op string
		in map[string]any
	}{
		{"flow.instance.add", map[string]any{"flow": "Ordering.PlaceOrder", "name": "second", "aggregate": "Order", "start": "Placed"}},
		{"flow.step.add", map[string]any{"flow": "Ordering.PlaceOrder", "command": "Settle", "instance": "second", "event": "PaymentReceived"}},
		{"flow.interruption.add", map[string]any{"flow": "Ordering.PlaceOrder", "when": "The customer leaves", "event": "OrderCancelled"}},
	} {
		r := cliRun(t, dir, c.op, c.in, nil)
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
	}
}

// modelChanged adds a field, so the generated files are stale.
func modelChanged(t *testing.T, dir string) {
	t.Helper()
	r := cliRun(t, dir, "object.field.add", map[string]any{"object": "Ordering.Order", "name": "note", "type": "text"}, nil)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
}

func disableJSONSchema(t *testing.T, dir string) {
	t.Helper()
	r := cliRun(t, dir, "gen.disable", map[string]any{"target": "jsonschema"}, nil)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
}

func enableTLA(t *testing.T, dir string) {
	t.Helper()
	r := cliRun(t, dir, "gen.enable", map[string]any{"target": "tla"}, nil)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
}

func setOpenAPIVersion(t *testing.T, dir string) {
	t.Helper()
	r := cliRun(t, dir, "gen.set", map[string]any{"target": "openapi", "key": "version", "value": "3.1.1"}, nil)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
}

// restoreGlossary is a restore document that puts the glossary a term rm
// leaves in place of the current one.
func restoreGlossary(t *testing.T, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "glossary.yaml"))
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	other := newSandbox(t, "checkout")
	r := cliRun(t, other.dir, "term.rm", map[string]any{"term": "Payment", "yes": true}, nil)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	content, err := os.ReadFile(filepath.Join(other.dir, "glossary.yaml"))
	require.NoError(t, err)
	doc, err := json.Marshal(core.RestoreDoc{Files: []core.RestoreDocFile{{
		Path: "glossary.yaml", SHA256: hex.EncodeToString(sum[:]), Content: new(string(content)),
	}}})
	require.NoError(t, err)
	return map[string]any{"document": string(doc)}
}

// knownBugs are property failures found and minimised, by subtest key; each
// is skipped with its one-line description until it is fixed (the report
// of the s10b property pass has the repros).
var knownBugs = map[string]string{}

// knownBug skips a subtest whose property is a known, minimised bug.
func knownBug(t *testing.T, key string) {
	t.Helper()
	if why, ok := knownBugs[key]; ok {
		t.Skip("BUG: " + why + " — see report")
	}
}

// ---- sandboxes and runs ---------------------------------------------------

// sandbox is one fixture's world: the project under proj/, the user config
// file under config/, and an outside/ directory nothing may touch. Snapshots
// cover all of it.
type sandbox struct {
	root, dir string
}

func (s sandbox) configFile() string { return filepath.Join(s.root, "config", "config.yaml") }

// newSandbox copies a project (checkout, spec or empty) into a fresh
// sandbox.
func newSandbox(t *testing.T, project string) sandbox {
	t.Helper()
	root := t.TempDir()
	s := sandbox{root: root, dir: filepath.Join(root, "proj")}
	require.NoError(t, os.MkdirAll(s.dir, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o755))
	require.NoError(t, os.WriteFile(s.configFile(), []byte("# user config\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "outside"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "outside", "keep.txt"), []byte("outside\n"), 0o644))
	switch project {
	case "", "checkout":
		modeltest.CopyProject(t, exampleDir, s.dir)
	case "spec":
		modeltest.CopyTree(t, specDir, s.dir, func(string) bool { return true })
	case "empty":
	default:
		t.Fatalf("unknown project %q", project)
	}
	return s
}

// prepared is a sandbox with the fixture's prep applied, and its input.
func prepared(t *testing.T, f fixture) (sandbox, map[string]any) {
	t.Helper()
	s := newSandbox(t, f.project)
	if f.prep != nil {
		f.prep(t, s.dir)
	}
	return s, f.input(t, s.dir)
}

// runOpts are the seams one run uses.
type runOpts struct {
	schema core.SchemaDB
	ids    model.IDs
	files  func(dir string) (core.Files, error)
	config string // the user config file (--config)
	// registry puts the list of projects in the sandbox (fixture.registry).
	registry bool
}

// cliArgs builds the command line for an operation and an input given by
// property, the way a user would type it. A file flag's content goes to
// stdin (--file -).
func cliArgs(t testing.TB, op core.CatalogOp, in map[string]any) (args []string, stdin string) {
	t.Helper()
	args = append(args, strings.Fields(op.Command)...)
	used := map[string]bool{}
	for _, f := range op.Flags {
		v, ok := in[f.Property]
		if !ok {
			continue
		}
		used[f.Property] = true
		if f.File {
			args = append(args, "--"+f.Name, "-")
			stdin = fmt.Sprint(v)
			continue
		}
		switch f.Type {
		case "bool":
			b, ok := v.(bool)
			if !ok {
				t.Fatalf("%s: %s is not a bool: %v", op.Name, f.Property, v)
			}
			args = append(args, "--"+f.Name+"="+strconv.FormatBool(b))
		case "strings":
			for _, x := range toStrings(v) {
				args = append(args, "--"+f.Name+"="+x)
			}
		case "int":
			args = append(args, "--"+f.Name+"="+fmt.Sprint(v))
		default:
			args = append(args, "--"+f.Name+"="+fmt.Sprint(v))
		}
	}
	var pos []string
	for _, a := range op.Args {
		v, ok := in[a.Property]
		if !ok {
			continue
		}
		used[a.Property] = true
		pos = append(pos, fmt.Sprint(v))
	}
	for k := range in {
		if !used[k] {
			t.Fatalf("%s: input property %q has no argument or flag", op.Name, k)
		}
	}
	return append(append(args, "--"), pos...), stdin
}

func toStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, len(x))
		for i, e := range x {
			out[i] = fmt.Sprint(e)
		}
		return out
	default:
		return []string{fmt.Sprint(x)}
	}
}

// cliRun runs an operation through the CLI with --json against a project
// directory, with a fresh seeded identity source unless o says otherwise.
func cliRun(t testing.TB, dir, opName string, in map[string]any, o *runOpts) result {
	t.Helper()
	if o == nil {
		o = &runOpts{}
	}
	op := catalogOp(t, opName)
	args, stdin := cliArgs(t, op, in)
	ids := o.ids
	if ids == nil {
		ids = seededIDs(9)
	}
	files := o.files
	if files == nil {
		files = func(dir string) (core.Files, error) { return store.Open(dir) }
	}
	cfg := o.config
	if cfg == "" {
		cfg = filepath.Join(filepath.Dir(dir), "config", "config.yaml")
	}
	schema := o.schema
	global := []string{"--json", "--project", dir, "--config", cfg}
	// Globals go first: everything after the "--" is positional.
	full := append(append(append([]string{}, args[:len(strings.Fields(op.Command))]...), global...), args[len(strings.Fields(op.Command)):]...)
	var out, errb bytes.Buffer
	root := filepath.Dir(dir)
	code := Run(context.Background(), full, &out, &errb, Options{
		Build:     testBuild,
		Seams:     SchemaOnly(func(Env) core.SchemaDB { return schema }),
		OpenFiles: files,
		MakeDir:   jailedMkdir(root),
		Projects:  func(Env) core.Projects { return sandboxRegistry(root, o.registry) },
		IDs:       ids,
		Stdin:     strings.NewReader(stdin),
	})
	return result{code, out.String(), errb.String()}
}

// The files outside the project that fixtures write.
const (
	configFile   = "config/config.yaml"
	registryFile = "data/projects.json"
)

// sandboxRegistry is a sandbox's list of projects, with a fixed clock: in
// it (data/) for the list's own commands, else beside it, where the
// snapshots never see it (internal/projects has its tests).
func sandboxRegistry(root string, inside bool) *projects.Registry {
	dir := root + ".data"
	if inside {
		dir = filepath.Join(root, "data")
	}
	return projects.Open(dir, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
}

// register adds the sandbox's project to the list of projects in it.
func register(t *testing.T, dir string) {
	t.Helper()
	_, err := sandboxRegistry(filepath.Dir(dir), true).Touch(context.Background(), dir, "Checkout")
	require.NoError(t, err)
}

// jailedMkdir makes directories only inside the sandbox: a hostile or
// relative path never makes one where the tests run.
func jailedMkdir(root string) func(string) error {
	return func(dir string) error {
		if !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Clean(dir), root+string(filepath.Separator)) {
			return fmt.Errorf("the tests make directories only inside the sandbox, not %q", dir)
		}
		return os.MkdirAll(dir, 0o755)
	}
}

// runFixture runs a fixture's input in a sandbox through the CLI.
func runFixture(t testing.TB, s sandbox, opName string, f fixture, in map[string]any, ids model.IDs) result {
	t.Helper()
	var schema core.SchemaDB
	if f.schema != nil {
		schema = f.schema()
	}
	return cliRun(t, s.dir, opName, in, &runOpts{schema: schema, ids: ids, config: s.configFile(), registry: f.registry})
}

// cleanEnv clears DOMAINFORGE_* variables for a test and its parallel
// subtests (t.Setenv would forbid t.Parallel), restoring them after.
func cleanEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "DOMAINFORGE_") {
			require.NoError(t, os.Unsetenv(k))
			t.Cleanup(func() { _ = os.Setenv(k, v) })
		}
	}
}

// ---- trees ----------------------------------------------------------------

// tree is a snapshot of a directory: every file's bytes, every link as
// "-> target", every directory as "/" (so an empty directory shows).
type tree map[string]string

func snapshot(t testing.TB, root string) tree {
	t.Helper()
	out := tree{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "-> " + target
		case d.IsDir():
			if rel != "." {
				out[rel+"/"] = "/"
			}
		default:
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = string(data)
		}
		return nil
	}))
	return out
}

// change is one path that differs between two snapshots.
type change struct {
	path     string
	old, new *string
}

func (a tree) diff(b tree) []change {
	var out []change
	for p, v := range a {
		w, ok := b[p]
		switch {
		case !ok:
			out = append(out, change{path: p, old: new(v)})
		case v != w:
			out = append(out, change{path: p, old: new(v), new: new(w)})
		}
	}
	for p, w := range b {
		if _, ok := a[p]; !ok {
			out = append(out, change{path: p, new: new(w)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// files drops directory entries from a change list.
func filesOnly(cs []change) []change {
	var out []change
	for _, c := range cs {
		if !strings.HasSuffix(c.path, "/") {
			out = append(out, c)
		}
	}
	return out
}

func describe(cs []change) []string {
	var out []string
	for _, c := range cs {
		switch {
		case c.old == nil:
			out = append(out, "+ "+c.path)
		case c.new == nil:
			out = append(out, "- "+c.path)
		default:
			out = append(out, "~ "+c.path)
		}
	}
	return out
}

// ---- envelopes ------------------------------------------------------------

// rawEnvelope is an envelope with its parts kept raw, so null and [] differ.
type rawEnvelope struct {
	OK       *bool           `json:"ok"`
	Data     json.RawMessage `json:"data"`
	Problems json.RawMessage `json:"problems"`
	Next     json.RawMessage `json:"next"`
}

func decodeEnvelope(t testing.TB, stdout string) rawEnvelope {
	t.Helper()
	var env rawEnvelope
	dec := json.NewDecoder(strings.NewReader(stdout))
	require.NoError(t, dec.Decode(&env), "stdout is not one JSON envelope: %.500s", stdout)
	require.False(t, dec.More(), "stdout holds more than one envelope: %.500s", stdout)
	return env
}

// plannedFile is a file a result lists: an edit's FileChange or a
// generation's GenFile.
type plannedFile struct {
	Op        string `json:"op"`
	Status    string `json:"status"`
	Path      string `json:"path"`
	From      string `json:"from"`
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

// listedFiles walks a result's data for file entries: objects with a path
// and an op (edits) or a status (generation).
func listedFiles(t testing.TB, data json.RawMessage) []plannedFile {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(data, &v))
	var out []plannedFile
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			_, hasPath := x["path"].(string)
			_, hasOp := x["op"].(string)
			_, hasStatus := x["status"].(string)
			if hasPath && (hasOp || hasStatus) {
				raw, _ := json.Marshal(x)
				var f plannedFile
				require.NoError(t, json.Unmarshal(raw, &f))
				out = append(out, f)
				return
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// outside reports whether path (relative to the sandbox) is the file the
// fixture writes outside the project: the list of projects comes with its
// lock file.
func (fx fixture) outside(path string) bool {
	return path == fx.writesOutside || (fx.writesOutside == registryFile && path == registryFile+".lock")
}
