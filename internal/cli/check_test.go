//go:build !js

package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// The CI checks (docs/contract.md, Checks; REQ-041, issue #47): gen diff
// --check, apply --check (--check-unchanged, its old name), rule test with
// no rule, rule report --check, validate --check (--strict) and flow
// simulate --check.

// happyFlow is the inputs of a PlaceOrder run that ends done.
var happyFlow = []string{"--instance-payload", `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`,
	"--instance-payload", `payment={"amount": {"amount": 10, "currency": "EUR"}}`, "--payload", `CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}`}

// badRef is the example with a field whose type names nothing (an error).
var badRef = with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"})

const refundYAML = "contexts:\n  - name: Payments\n    objects:\n      - {name: Refund, kind: value_object}\n"

// stale is the example with a field added and gen/ not regenerated.
var stale = with([]string{"object", "field", "add", "Ordering.Order", "note", "text"})

// failingRule is the example with a case of R-001 that fails.
var failingRule = with([]string{"rule", "case", "add", "R-001", "--name", "wrong", "--expect", "fail",
	"--payload", `{"total": {"amount": 10, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`})

// exported is the example with its export on stdin.
func exported(t *testing.T) *project {
	p := example(t)
	r := p.run("export")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	p.stdin = r.stdout
	return p
}

// withStdin gives the case's command document on stdin.
func withStdin(setup func(*testing.T) *project, document string) func(*testing.T) *project {
	return func(t *testing.T) *project {
		p := setup(t)
		p.stdin = document
		return p
	}
}

// withFile writes name (relative to the project) before the case.
func withFile(setup func(*testing.T) *project, name, content string) func(*testing.T) *project {
	return func(t *testing.T) *project {
		p := setup(t)
		path := filepath.Join(p.dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		return p
	}
}

// tlaOn is the example with the tla target on, written (gen tla), as
// tla-check.sh sets it up; deadEnd adds a state Payment cannot leave.
var (
	tlaOn   = with([]string{"gen", "enable", "tla"}, []string{"gen", "set", "tla", "decimal_scale", "2"}, []string{"gen", "tla"})
	deadEnd = with([]string{"gen", "enable", "tla"}, []string{"gen", "set", "tla", "decimal_scale", "2"},
		[]string{"machine", "state", "add", "Payments.Payment#lifecycle", "Stuck"},
		[]string{"object", "field", "edit", "Payments.Payment.status", "--enum", "pending,captured,declined,stuck"},
		[]string{"machine", "transition", "add", "Payments.Payment#lifecycle", "Pending", "Stuck", "--event", "PaymentStuck"},
		[]string{"machine", "transition", "add", "Payments.Payment#lifecycle", "Stuck", "Captured", "--event", "PaymentUnstuck", "--guard", "false"})
)

// splitRule is a rules module of one rule whose three conjuncts each read
// their own two fields (issue #128): its check is past a small state cap.
func splitRule(t *testing.T) *project {
	t.Helper()
	p := example(t)
	p.stdin = "contexts:\n  - name: Split\n    objects:\n      - name: T\n        kind: aggregate\n        fields:\n" +
		"          - {name: a, type: integer, required: true}\n          - {name: b, type: integer, required: true}\n" +
		"          - {name: c, type: integer, required: true}\n          - {name: d, type: integer, required: true}\n" +
		"          - {name: e, type: integer, required: true}\n          - {name: f, type: integer, required: true}\n" +
		"        rules:\n          - {id: R-900, expression: \"a == b + 1 && c == d * 2 && e == f - 1\"}\n"
	for _, args := range [][]string{{"apply", "-f", "-"}, {"gen", "enable", "tla"}} {
		r := p.run(args...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s%s", args, r.stdout, r.stderr)
	}
	p.stdin = ""
	return p
}

func TestCheck_Golden(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(*testing.T) *project
		args     []string
		wantCode int
	}{
		{"gen_diff.json", example, []string{"gen", "run", "--check", "--json"}, contract.ExitOK},
		{"gen_diff_stale.json", stale, []string{"gen", "run", "--check", "--json"}, contract.ExitInvalid},
		{"gen_diff_stale.txt", stale, []string{"gen", "run", "--check"}, contract.ExitInvalid},
		{"gen_diff_writes.json", example, []string{"gen", "run", "--check", "--write", "--json"}, contract.ExitUsage},
		{"gen_diff_blocked.json", with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"}),
			[]string{"gen", "run", "--check", "--target", "jsonschema", "--json"}, contract.ExitInvalid},
		{"apply.json", exported, []string{"apply", "-f", "-", "--check", "--json"}, contract.ExitOK},
		{"apply_changes.json", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check", "--json"}, contract.ExitInvalid},
		{"apply_changes.txt", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid},
		{"rule_test.txt", example, []string{"rule", "test"}, contract.ExitOK},
		{"rule_test.json", example, []string{"rule", "test", "--json"}, contract.ExitOK},
		{"rule_test_failing.json", failingRule, []string{"rule", "test", "--json"}, contract.ExitInvalid},
		{"rule_test_failing.txt", failingRule, []string{"rule", "test"}, contract.ExitInvalid},
		{"rule_test_payload.json", example, []string{"rule", "test", "--payload", "{}", "--json"}, contract.ExitUsage},
		{"gen_check.txt", tlaOn, []string{"gen", "check", "--workers", "1"}, contract.ExitOK},
		{"gen_check_disabled.json", example, []string{"gen", "check", "--json"}, contract.ExitUsage},
		{"gen_check_violated.json", deadEnd, []string{"gen", "check", "--module", "Payments_Payment_lifecycle", "--json"}, contract.ExitInvalid},
		{"gen_check_violated.txt", deadEnd, []string{"gen", "check", "--module", "Payments_Payment_lifecycle"}, contract.ExitInvalid},
		{"gen_check_split.txt", splitRule, []string{"gen", "check", "--module", "Split_T_rules", "--max-states", "1000", "--workers", "1"}, contract.ExitInvalid},
		{"gen_check_unknown_module.json", tlaOn, []string{"gen", "check", "--module", "Nope", "--json"}, contract.ExitNotFound},
		// One gate idiom: --check, its report printed in text mode.
		{"validate_check_errors.txt", badRef, []string{"validate"}, contract.ExitInvalid},
		{"apply_check_changes.txt", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid},
		{"flow_simulate_check.txt", example, []string{"flow", "simulate", "PlaceOrder", "--check"}, contract.ExitInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			out := r.stdout
			if strings.HasSuffix(tc.name, ".txt") {
				out += "--- stderr\n" + r.stderr
			}
			golden(t, "check_"+tc.name, out)
		})
	}
}

// TestCheck_ExitCodes is each check's exit code, and the first problem
// that says why, in each state it can find.
func TestCheck_ExitCodes(t *testing.T) {
	handEdited := func(t *testing.T) *project {
		p := example(t)
		f := filepath.Join(p.dir, "gen", "schemas", "Money.json")
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(f, append(data, '\n'), 0o644))
		return p
	}
	missing := func(t *testing.T) *project {
		p := example(t)
		require.NoError(t, os.Remove(filepath.Join(p.dir, "gen", "schemas", "Money.json")))
		return p
	}
	extra := with([]string{"object", "add", "Ordering.Note", "--kind", "value_object"}, []string{"gen", "all"},
		[]string{"object", "rm", "Ordering.Note", "--yes"})
	cases := []struct {
		name  string
		setup func(*testing.T) *project
		args  []string
		code  int
		first string // the first problem's code, when it fails
	}{
		{"gen up to date", example, []string{"gen", "run", "--check"}, contract.ExitOK, ""},
		{"gen out of date", stale, []string{"gen", "run", "--check"}, contract.ExitInvalid, core.CodeGenOutOfDate},
		{"gen file missing", missing, []string{"gen", "run", "--check"}, contract.ExitInvalid, core.CodeGenOutOfDate},
		{"gen file no longer generated", extra, []string{"gen", "run", "--check"}, contract.ExitInvalid, core.CodeGenOutOfDate},
		{"gen file edited by hand", handEdited, []string{"gen", "run", "--check"}, contract.ExitInvalid, core.CodeGenOutOfDate},
		{"gen unmanaged files are not extra", withFile(withFile(example, "gen/README", "notes\n"), "gen/extra/notes.txt", "x\n"),
			[]string{"gen", "run", "--check"}, contract.ExitOK, ""},
		{"gen unmanaged json beside the schemas", withFile(example, "gen/schemas/Hand.json", "{}\n"), []string{"gen", "run", "--check"}, contract.ExitOK, ""},
		{"gen model errors", with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"}),
			[]string{"gen", "run", "--check"}, contract.ExitInvalid, core.CodeGenBlocked},
		{"gen check that writes", example, []string{"gen", "run", "--check", "--write"}, contract.ExitUsage, model.CodeBadValue},
		{"gen without the check", stale, []string{"gen", "run"}, contract.ExitOK, ""},
		{"apply export", exported, []string{"apply", "-f", "-", "--check"}, contract.ExitOK, ""},
		{"apply partial document of what is there", withStdin(example, "contexts:\n  - name: Payments\n    objects:\n      - {name: Payment, kind: aggregate}\n"),
			[]string{"apply", "-f", "-", "--check"}, contract.ExitOK, ""},
		{"apply new element", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply changed element", withStdin(example, "contexts:\n  - name: Payments\n    description: Changed.\n"),
			[]string{"apply", "-f", "-", "--check"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply export over a hand edit fmt undoes", func(t *testing.T) *project {
			p := exported(t)
			handEdit(t, p.dir)
			return p
		}, []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply check with dry run", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check", "--dry-run"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply bad document", withStdin(example, "contexts: {}\n"), []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid, "model.parse_error"},
		{"rule test every rule", example, []string{"rule", "test"}, contract.ExitOK, ""},
		{"rule test a failing case", failingRule, []string{"rule", "test"}, contract.ExitInvalid, "rule.test_failed"},
		{"rule test a rule that does not type-check", with([]string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'"},
			[]string{"rule", "case", "add", "R-003", "--expect", "pass", "--payload", `{"amount": 1}`}),
			[]string{"rule", "test"}, contract.ExitInvalid, "rule.type_error"},
		{"rule test one rule still narrows", failingRule, []string{"rule", "test", "R-002"}, contract.ExitOK, ""},
		{"rule test with an expectation and no rule", example, []string{"rule", "test", "--expect", "pass", "--payload", "{}"}, contract.ExitUsage, model.CodeBadValue},
		{"rule test with an expression and no rule", example, []string{"rule", "test", "--expression", "true"}, contract.ExitUsage, model.CodeBadValue},
		{"validate", example, []string{"validate"}, contract.ExitOK, ""},
		{"validate errors", with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"}), []string{"validate"}, contract.ExitInvalid, "model.unknown_type"},
		{"validate report with errors", badRef, []string{"validate", "--report"}, contract.ExitOK, ""},
		{"validate has no check: it is a gate", example, []string{"validate", "--check"}, contract.ExitUsage, "usage"},
		{"validate has no strict", example, []string{"validate", "--strict"}, contract.ExitUsage, "usage"},
		{"apply check export", exported, []string{"apply", "-f", "-", "--check"}, contract.ExitOK, ""},
		{"apply check new element", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply check with dry run off", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check", "--dry-run=false"}, contract.ExitInvalid, core.CodeApplyWouldChange},
		{"apply has no check-unchanged", exported, []string{"apply", "-f", "-", "--check-unchanged"}, contract.ExitUsage, "usage"},
		{"rule test report reports", failingRule, []string{"rule", "test", "--report"}, contract.ExitOK, ""},
		{"rule test report of a failing rule", failingRule, []string{"rule", "test", "R-001", "--report"}, contract.ExitOK, ""},
		{"rule test narrowed to an object", failingRule, []string{"rule", "test", "--object", "Ordering.Order"}, contract.ExitInvalid, "rule.test_failed"},
		{"rule test report a rule that does not type-check", with([]string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'"},
			[]string{"rule", "case", "add", "R-003", "--expect", "pass", "--payload", `{"amount": 1}`}),
			[]string{"rule", "test", "--report"}, contract.ExitOK, ""},
		{"rule report is gone", example, []string{"rule", "report"}, contract.ExitUsage, "usage"},
		{"rule typecheck reports", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "nope > 1"}, contract.ExitOK, ""},
		{"rule typecheck check", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "nope > 1", "--check"}, contract.ExitInvalid, "rule.type_error"},
		{"rule typecheck check passes", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "true", "--check"}, contract.ExitOK, ""},
		{"gen run writes", stale, []string{"gen", "run", "--write"}, contract.ExitOK, ""},
		{"gen run has no dry-run", example, []string{"gen", "run", "--dry-run"}, contract.ExitUsage, "usage"},
		{"flow simulate check, run ends done", example, append([]string{"flow", "simulate", "PlaceOrder", "--check"}, happyFlow...), contract.ExitOK, ""},
		{"flow simulate check, run does not end done", example, []string{"flow", "simulate", "PlaceOrder", "--check"}, contract.ExitInvalid, core.CodeFlowUnexpectedEnd},
		{"flow simulate check with expect", example, append([]string{"flow", "simulate", "PlaceOrder", "--check", "--expect", "done"}, happyFlow...), contract.ExitOK, ""},
		{"flow simulate expect alone is the gate", example, []string{"flow", "simulate", "PlaceOrder", "--expect", "done"}, contract.ExitInvalid, core.CodeFlowUnexpectedEnd},
		{"flow simulate without check", example, []string{"flow", "simulate", "PlaceOrder"}, contract.ExitOK, ""},
		{"machine simulate has no check: a flow run is flow simulate's", example, []string{"machine", "simulate", "Ordering.Order", "--check"}, contract.ExitUsage, "usage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(append(tc.args, "--json")...)
			require.Equal(t, tc.code, r.code, r.stdout)
			env := envelope(t, r)
			assert.Equal(t, tc.code == contract.ExitOK, env.OK)
			if tc.first != "" {
				require.NotEmpty(t, env.Problems)
				assert.Equal(t, tc.first, env.Problems[0].Code, r.stdout)
				assert.Equal(t, "null", string(env.Data))
			}
		})
	}
}

// A failed check never writes, and in text mode prints its report on
// stdout unless --quiet.
func TestCheck_FailingCheckWritesNothingAndReportsUnlessQuiet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T) *project
		args  []string
		shown string // in the report on stdout
	}{
		{"gen", stale, []string{"gen", "run", "--check"}, "--- a/gen/openapi.yaml"},
		{"apply", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--check"}, "+++ b/contexts/payments/objects/refund.yaml"},
		{"rule", failingRule, []string{"rule", "test"}, "3 wrong: pass (expected fail)"},
		// A named rule's gate prints its run too, traced or not.
		{"one rule", failingRule, []string{"rule", "test", "R-001"}, "3 wrong: pass (expected fail)"},
		{"one rule that does not type-check", with([]string{"rule", "add", "Ordering.Money", "--expression", "amount >= 'zero'"}),
			[]string{"rule", "test", "R-003"}, "amount >= 'zero'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.setup(t)
			before := treeOf(t, p.dir)
			r := p.run(tc.args...)
			require.Equal(t, contract.ExitInvalid, r.code)
			assert.Contains(t, r.stdout, tc.shown)
			assert.Contains(t, r.stderr, "error: ")
			q := p.run(append(tc.args, "--quiet")...)
			require.Equal(t, contract.ExitInvalid, q.code)
			assert.Empty(t, q.stdout, "--quiet prints no report")
			assert.Contains(t, q.stderr, "error: ", "--quiet still prints the errors")
			assert.Equal(t, before, treeOf(t, p.dir), "a check writes nothing")
		})
	}
}

// Round trips: a check passes after the command it checks ran for real,
// and a second real run changes nothing; export then apply with the check
// passes on the example and on the spec.
func TestCheck_RoundTrips(t *testing.T) {
	t.Run("gen all then gen diff --check", func(t *testing.T) {
		p := stale(t)
		dry := p.run("gen", "run", "--json")
		require.Equal(t, contract.ExitOK, dry.code)
		assert.False(t, genOut(t, dry).UpToDate)
		real := p.run("gen", "all", "--json")
		require.Equal(t, contract.ExitOK, real.code, real.stdout)
		assert.Equal(t, genOut(t, dry).Totals, genOut(t, real).Totals, "the dry run is the real run")
		assert.False(t, genOut(t, real).UpToDate)
		again := p.run("gen", "all", "--json")
		assert.True(t, genOut(t, again).UpToDate, "a second run changes nothing")
		assert.Equal(t, contract.ExitOK, p.run("gen", "run", "--check").code)
	})
	t.Run("apply then apply --check-unchanged", func(t *testing.T) {
		p := withStdin(example, refundYAML)(t)
		require.Equal(t, contract.ExitInvalid, p.run("apply", "-f", "-", "--check").code)
		require.Equal(t, contract.ExitOK, p.run("apply", "-f", "-").code)
		assert.Equal(t, contract.ExitOK, p.run("apply", "-f", "-", "--check").code)
	})
	for name, src := range map[string]string{"checkout": exampleDir, "spec": specDir} {
		t.Run("export then apply --check-unchanged: "+name, func(t *testing.T) {
			dir := t.TempDir()
			modeltest.CopyProject(t, src, dir)
			p := newProject(t, dir)
			r := p.run("export")
			require.Equal(t, contract.ExitOK, r.code, r.stderr)
			p.stdin = r.stdout
			before := treeOf(t, dir)
			c := p.run("apply", "-f", "-", "--check", "--json")
			assert.Equal(t, contract.ExitOK, c.code, c.stdout)
			assert.Equal(t, before, treeOf(t, dir))
			if name == "checkout" { // spec/ commits no gen/
				assert.Equal(t, contract.ExitOK, p.run("gen", "run", "--check").code, "the committed gen/ is up to date")
			}
			assert.Equal(t, contract.ExitOK, p.run("rule", "test").code, "every rule's cases pass")
		})
	}
}

// evalStrict is the example with the eval target on under strict, whose
// unsupported rules make generating it fail.
var evalStrict = with([]string{"gen", "enable", "eval"}, []string{"gen", "set", "eval", "strict", "true"})

// TestParity_Checks runs each check through the CLI (--json) and MCP,
// passing and failing, each against its own copy.
func TestParity_Checks(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(*testing.T) *project
		cliArgs []string
		stdin   string
		tool    string
		toolIn  map[string]any
	}{
		{"gen check passes", example, []string{"gen", "run", "--check"}, "", "generate", map[string]any{"check": true}},
		{"gen check fails", stale, []string{"gen", "run", "--check"}, "", "generate", map[string]any{"check": true}},
		{"gen check that writes", example, []string{"gen", "run", "--check", "--write"}, "", "generate", map[string]any{"check": true, "write": true}},
		{"gen dry run carries up_to_date", stale, []string{"gen", "run", "--target", "openapi"}, "", "generate", map[string]any{"targets": []string{"openapi"}}},
		{"gen dry run diffs the manifest with two lines of context", stale, []string{"gen", "run"}, "", "generate", map[string]any{}},
		{"gen docs dry run, off by default", example, []string{"gen", "run", "--target", "docs"}, "", "generate", map[string]any{"targets": []string{"docs"}}},
		{"gen docs check fails while never generated", example, []string{"gen", "run", "--target", "docs", "--check"}, "", "generate", map[string]any{"targets": []string{"docs"}, "check": true}},
		{"gen eval strict check fails", evalStrict, []string{"gen", "run", "--target", "eval", "--check"}, "", "generate",
			map[string]any{"targets": []string{"eval"}, "check": true}},
		{"gen eval strict run fails", evalStrict, []string{"gen", "run", "--target", "eval", "--write"}, "", "generate",
			map[string]any{"targets": []string{"eval"}, "write": true}},
		{"apply check (new name) passes", example, []string{"apply", "-f", "-", "--check"}, "contexts:\n  - name: Payments\n",
			"model_apply", map[string]any{"document": "contexts:\n  - name: Payments\n", "check": true}},
		{"apply check (new name) fails", example, []string{"apply", "-f", "-", "--check"}, refundYAML,
			"model_apply", map[string]any{"document": refundYAML, "check": true}},
		{"validate passes", example, []string{"validate"}, "", "validate", map[string]any{}},
		{"validate fails", badRef, []string{"validate"}, "", "validate", map[string]any{}},
		{"validate report", badRef, []string{"validate", "--report"}, "", "validate", map[string]any{"report": true}},
		{"rule test report", failingRule, []string{"rule", "test", "--report"}, "", "rule_test", map[string]any{"report": true}},
		{"rule test report of one rule", failingRule, []string{"rule", "test", "R-001", "--report"}, "", "rule_test", map[string]any{"rule": "R-001", "report": true}},
		{"rule test narrowed", failingRule, []string{"rule", "test", "--context", "Ordering"}, "", "rule_test", map[string]any{"context": "Ordering"}},
		{"flow simulate check fails", example, []string{"flow", "simulate", "Ordering.PlaceOrder", "--check"}, "",
			"machine_simulate", map[string]any{"flow": "Ordering.PlaceOrder", "check": true}},
		{"rule test every rule", example, []string{"rule", "test"}, "", "rule_test", map[string]any{}},
		{"rule test every rule fails", failingRule, []string{"rule", "test"}, "", "rule_test", map[string]any{}},
		{"rule test payload without a rule", example, []string{"rule", "test", "--payload", "{}"}, "", "rule_test", map[string]any{"payload": "{}"}},
		// gen diff --stat (generate's stat): no diffs, the same counts.
		{"gen diff stat", stale, []string{"gen", "run", "--stat"}, "", "generate", map[string]any{"stat": true}},
		{"gen check stat fails", stale, []string{"gen", "run", "--check", "--stat"}, "", "generate", map[string]any{"check": true, "stat": true}},
		// A payload from stdin on the CLI is the inline payload over MCP
		// (docs/contract.md, Payloads from a file).
		{"rule test payload from stdin", example, []string{"rule", "test", "R-001", "--payload", "-", "--expect", "pass"}, sumPayload,
			"rule_test", map[string]any{"rule": "R-001", "payload": sumPayload, "expect": "pass"}},
		{"rule test payload from stdin, @-", example, []string{"rule", "test", "R-001", "--payload", "@-", "--expect", "pass"}, sumPayload,
			"rule_test", map[string]any{"rule": "R-001", "payload": sumPayload, "expect": "pass"}},
		// A value that is no reference (space first) reaches core, which
		// refuses @ as it does over MCP.
		{"rule test payload starting with @ is refused", example, []string{"rule", "test", "R-001", "--payload", " @order.json"}, "",
			"rule_test", map[string]any{"rule": "R-001", "payload": " @order.json"}},
		{"simulate an event payload from stdin", example, []string{"machine", "simulate", "Ordering.Order#lifecycle", "--event", "OrderPlaced",
			"--event", "PaymentReceived=-"}, `{"amount": {"amount": 7, "currency": "EUR"}}`,
			"machine_simulate", map[string]any{"machine": "Ordering.Order#lifecycle", "event": []any{"OrderPlaced", `PaymentReceived={"amount": {"amount": 7, "currency": "EUR"}}`}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.setup(t)
			p.ids, p.stdin = seededIDs(9), tc.stdin
			cli := p.run(append(tc.cliArgs, "--json")...)
			checkEnvelope(t, "parity", cli)

			m := tc.setup(t)
			res := callTool(t, core.Deps{Build: testBuild, Log: discard(), IDs: seededIDs(9),
				Files: func() (core.Files, error) { return store.Open(m.dir) }}, tc.tool, tc.toolIn)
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

// treeOf is every file under dir with its bytes.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	}))
	return out
}

// sumPayload is an order whose total is its lines' sum: R-001 passes.
const sumPayload = `{"total": {"amount": 0.3, "currency": "EUR"}, "lines": [{"quantity": 2, "price": {"amount": 0.1, "currency": "EUR"}}, {"quantity": 1, "price": {"amount": 0.1, "currency": "EUR"}}]}`

// The manifest's diff has two lines of context (core.ManifestContext): an
// entry is five lines, so a changed entry shows its own path and target
// and never a neighbour's, and no other file reads as changed (issue #136).
func TestCheck_ManifestDiffNamesOnlyChangedFiles(t *testing.T) {
	p := stale(t)
	r := p.run("gen", "run", "--json")
	var env struct {
		Data struct {
			Files []struct {
				Path, Status, Diff string
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &env))
	changed, named := map[string]bool{}, map[string]bool{}
	for _, f := range env.Data.Files {
		if f.Status == "changed" && f.Path != ".manifest" && f.Path != "gen/.manifest" {
			changed[f.Path] = true
		}
		if f.Path == "gen/.manifest" {
			for _, l := range strings.Split(f.Diff, "\n") {
				if _, rest, ok := strings.Cut(l, `"path": "`); ok {
					named[strings.TrimSuffix(strings.TrimSuffix(rest, `",`), `"`)] = true
				}
			}
		}
	}
	require.NotEmpty(t, changed)
	assert.Equal(t, changed, named)
}
