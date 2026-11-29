package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

const (
	usdLine  = `{"lines": [{"quantity": 1, "price": {"amount": 5, "currency": "USD"}}], "total": {"amount": 5, "currency": "EUR"}}`
	eurLine  = `{"lines": [{"quantity": 1, "price": {"amount": 5, "currency": "EUR"}}], "total": {"amount": 5, "currency": "EUR"}}`
	badIndex = `{"lines": [], "total": {"amount": 5, "currency": "EUR"}}`
)

// failingCaseDir is the checkout with a case of R-001 that fails.
func failingCaseDir(t *testing.T) string {
	t.Helper()
	dir := copyTree(t)
	_, err := RuleCaseAdd().Run(context.Background(), storeDeps(t, dir), RuleCaseAddIn{Rule: "R-001", Name: "wrong", Expect: "fail",
		Payload: `{"total": {"amount": 10, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`})
	require.NoError(t, err)
	return dir
}

// untraced is out's JSON with every trace removed.
func untraced(t *testing.T, out any) string {
	t.Helper()
	b, err := json.Marshal(out)
	require.NoError(t, err)
	var v any
	require.NoError(t, json.Unmarshal(b, &v))
	var strip func(any)
	strip = func(x any) {
		switch y := x.(type) {
		case map[string]any:
			delete(y, "trace")
			for _, e := range y {
				strip(e)
			}
		case []any:
			for _, e := range y {
				strip(e)
			}
		}
	}
	strip(v)
	b, err = json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// runBoth runs rule test with and without trace and checks the two agree
// on everything but the traces and the why: exit code, problems, data.
func runBoth(t *testing.T, d Deps, in RuleTestIn) (Result[RuleTestOut], error) {
	t.Helper()
	ctx := context.Background()
	plain, perr := RuleTest().Run(ctx, d, in)
	in.Trace = true
	traced, terr := RuleTest().Run(ctx, d, in)
	assert.Equal(t, contract.ExitCode(perr), contract.ExitCode(terr), "the exit code")
	pp, tp := contract.ProblemsOf(perr), contract.ProblemsOf(terr)
	require.Len(t, tp, len(pp))
	for i := range pp {
		assert.Equal(t, pp[i].Code, tp[i].Code)
		assert.True(t, strings.HasPrefix(tp[i].Message, pp[i].Message), "the message only gains the why: %q", tp[i].Message)
		assert.Equal(t, pp[i].Hint, tp[i].Hint)
	}
	assert.Equal(t, untraced(t, plain.Data), untraced(t, traced.Data), "the data less its traces")
	assert.Equal(t, plain.Problems, traced.Problems)
	return traced, terr
}

// trace changes no verdict and no exit code: a payload that passes,
// fails or errs, with and without expect, a rule's cases (passing and
// failing), a field's constraints, a guard, an ad-hoc expression, and
// every rule's gate.
func TestRuleTest_TraceChangesNoVerdict(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, copyTree(t))
	failing := dirDeps(t, failingCaseDir(t))
	guard := "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"
	for _, c := range []struct {
		name string
		d    Deps
		in   RuleTestIn
	}{
		{"payload passes", d, RuleTestIn{Rule: "R-002", Payload: eurLine}},
		{"payload fails", d, RuleTestIn{Rule: "R-002", Payload: usdLine}},
		{"payload fails, expected pass", d, RuleTestIn{Rule: "R-002", Payload: usdLine, Expect: "pass"}},
		{"payload fails, expected fail", d, RuleTestIn{Rule: "R-002", Payload: usdLine, Expect: "fail"}},
		{"payload errs", d, RuleTestIn{Rule: "Ordering.Order", Expression: "lines[0].quantity > 0", Payload: badIndex}},
		{"cases pass", d, RuleTestIn{Rule: "R-001"}},
		{"a case fails", failing, RuleTestIn{Rule: "R-001"}},
		{"field constraints", d, RuleTestIn{Rule: "Ordering.OrderLine.quantity", Payload: `{"quantity": 100}`}},
		{"a guard", d, RuleTestIn{Rule: guard, Payload: `{"total": {"amount": 5, "currency": "EUR"}, "event": {"amount": {"amount": 4, "currency": "EUR"}}}`, Expect: "pass"}},
		{"every rule", d, RuleTestIn{}},
		{"every rule, failing", failing, RuleTestIn{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := runBoth(t, c.d, c.in)
			var cf *CheckFailure
			if errors.As(err, &cf) {
				out, ok := cf.Report.(RuleTestOut)
				require.True(t, ok)
				res.Data = out
			}
			for _, r := range allResults(res.Data) {
				require.NotNil(t, r.Trace, "every result has its trace")
				assert.Empty(t, r.Trace.Omitted)
				assert.NotEmpty(t, r.Trace.Why)
			}
		})
	}
}

func allResults(out RuleTestOut) []model.TestResult {
	rs := append([]model.TestResult{}, out.Results...)
	for _, run := range out.Rules {
		rs = append(rs, run.Results...)
	}
	return rs
}

// A failing payload's trace: the comprehension and its range decided,
// the why naming them; a field's constraints are traced as rule test
// evaluates them (source is the checked text).
func TestRuleTest_TraceShowsWhy(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, copyTree(t))
	res, err := RuleTest().Run(context.Background(), d, RuleTestIn{Rule: "R-002", Payload: usdLine, Trace: true})
	require.NoError(t, err)
	tr := res.Data.Results[0].Trace
	require.NotNil(t, tr)
	assert.Equal(t, "lines.all(l, l.price.currency == total.currency)", tr.Source)
	require.Len(t, tr.Nodes, 2)
	assert.Equal(t, "all", tr.Nodes[0].Op)
	assert.Equal(t, "lines", tr.Nodes[1].Text)
	assert.True(t, tr.Nodes[1].Decided)
	assert.Equal(t, []string{`lines.all(l, l.price.currency == total.currency) is false (lines = [{"price":{"amount":"5","currency":"USD"},"quantity":1}])`}, tr.Why)

	res, err = RuleTest().Run(context.Background(), d, RuleTestIn{Rule: "Ordering.OrderLine.quantity", Payload: `{"quantity": 100}`, Trace: true})
	require.NoError(t, err)
	tr = res.Data.Results[0].Trace
	assert.Equal(t, "!has(self.quantity) || (quantity >= 1 && quantity <= 99)", tr.Source)
	assert.Equal(t, "quantity >= 1 && quantity <= 99", res.Data.Expression, "the reported expression is the constraints'")
	assert.Equal(t, []string{"!has(self.quantity) is false (has(self.quantity) = true)", "quantity <= 99 is false (quantity = 100)"}, tr.Why)
}

// A failing gate: data is null, the message ends with the why, the
// report (for text mode) carries the traces; an error's why names it.
func TestRuleTest_TraceGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, err := RuleTest().Run(ctx, dirDeps(t, failingCaseDir(t)), RuleTestIn{Rule: "R-001", Trace: true})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	ps := contract.ProblemsOf(err)
	require.Len(t, ps, 1)
	assert.True(t, strings.HasPrefix(ps[0].Message, "R-001: case 3 (wrong) expects fail but the rule holds: "), ps[0].Message)
	assert.Contains(t, ps[0].Message, "is true (total.amount = 10")
	assert.Empty(t, ps[0].Hint)
	var cf *CheckFailure
	require.ErrorAs(t, err, &cf)
	out, ok := cf.Report.(RuleTestOut)
	require.True(t, ok)
	require.Len(t, out.Results, 3)
	assert.NotNil(t, out.Results[2].Trace)

	// A payload with no expectation is an evaluation, never a gate: an
	// error is its result (exit 0), and the trace's why names it.
	res, err := RuleTest().Run(ctx, dirDeps(t, copyTree(t)), RuleTestIn{Rule: "Ordering.Order", Expression: "lines[0].quantity > 0", Payload: badIndex, Trace: true})
	require.NoError(t, err)
	require.Len(t, res.Data.Results, 1)
	assert.Equal(t, model.ResultError, res.Data.Results[0].Result)
	assert.Equal(t, 1, res.Data.Evaluated)
	require.NotNil(t, res.Data.Results[0].Trace)
	assert.Contains(t, res.Data.Results[0].Trace.WhyClause(), "lines[0] could not be evaluated: CEL: index out of bounds: 0")
}

// rule report traces every result, and its failed cases' problems carry
// the why; without trace it is as it was.
func TestRuleReport_Trace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := dirDeps(t, failingCaseDir(t))
	plain, err := RuleTest().Run(ctx, d, RuleTestIn{Report: true})
	require.NoError(t, err)
	traced, err := RuleTest().Run(ctx, d, RuleTestIn{Trace: true, Report: true})
	require.NoError(t, err)
	assert.Equal(t, untraced(t, plain.Data), untraced(t, traced.Data))
	assert.NotContains(t, toJSON(t, plain.Data), `"trace"`)
	n := 0
	for _, run := range traced.Data.Rules {
		for _, r := range run.Results {
			require.NotNil(t, r.Trace)
			assert.Empty(t, r.Trace.Omitted)
			n++
		}
	}
	assert.Equal(t, 5, n)
	require.Len(t, traced.Problems, 1)
	assert.Contains(t, traced.Problems[0].Message, "the rule holds: ")

	one, err := RuleTest().Run(ctx, d, RuleTestIn{Rule: "R-002", Trace: true, Report: true})
	require.NoError(t, err)
	require.Empty(t, one.Data.Rules, "a rule named has one shape, report or gate")
	assert.NotNil(t, one.Data.Results[0].Trace)

	// --check: the same exit and problems' codes with and without.
	_, perr := RuleTest().Run(ctx, d, RuleTestIn{})
	_, terr := RuleTest().Run(ctx, d, RuleTestIn{Trace: true})
	assert.Equal(t, contract.ExitCode(perr), contract.ExitCode(terr))
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(terr))
}

// The output's budget: failures are traced first, so a failing case
// that comes last in model order is traced though passing cases before
// it fill the budget; those it does not reach say so.
func TestRuleReport_TraceOutputBudget(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	var b strings.Builder
	b.WriteString("name: Note\nkind: value_object\nfields:\n  - name: text\n    type: string\nrules:\n  - id: R-091\n    expression: >-\n      ")
	b.WriteString(strings.TrimSuffix(strings.Repeat("text != 'x' && ", 120), " && "))
	b.WriteString("\n    tests:\n")
	for i := range 16 {
		fmt.Fprintf(&b, "      - {name: long %d, expect: pass, payload: {text: '%s'}}\n", i, strings.Repeat("y", 400+i))
	}
	b.WriteString("  - id: R-092\n    expression: size(text) > 5\n    tests:\n      - {name: short, expect: pass, payload: {text: 'ab'}}\n")
	writeObject(t, dir, "note.yaml", b.String())
	res, err := RuleTest().Run(context.Background(), dirDeps(t, dir), RuleTestIn{Object: "Ordering.Note", Trace: true, Report: true})
	require.NoError(t, err)
	require.Len(t, res.Data.Rules, 2)
	failing := res.Data.Rules[1].Results[0]
	require.False(t, failing.OK)
	require.NotNil(t, failing.Trace)
	assert.Empty(t, failing.Trace.Omitted, "the failure is traced first")
	assert.NotEmpty(t, failing.Trace.Why)
	total, spent := 0, 0
	for _, r := range res.Data.Rules[0].Results {
		require.NotNil(t, r.Trace)
		total += len(toJSON(t, r.Trace))
		if r.Trace.Omitted == model.TraceOmittedOutput {
			spent++
		}
	}
	assert.Positive(t, spent, "the budget ran out")
	assert.Less(t, spent, 16, "some passing cases were traced")
	assert.LessOrEqual(t, total, model.MaxTraceOutput)
	// The ones left out are the last in order.
	rs := res.Data.Rules[0].Results
	for i := 1; i < len(rs); i++ {
		if rs[i-1].Trace.Omitted == model.TraceOmittedOutput {
			assert.Equal(t, model.TraceOmittedOutput, rs[i].Trace.Omitted, "in order")
		}
	}
}

// slowTraces is CEL whose traces run until their budget is done.
type slowTraces struct{ model.Expressions }

func (e slowTraces) NewScope(objects map[string][]model.ExprField) (model.ExprScope, error) {
	sc, err := e.Expressions.NewScope(objects)
	return slowTraceScope{sc}, err
}

type slowTraceScope struct{ model.ExprScope }

func (s slowTraceScope) Compile(vars []model.ExprVar, src string) (model.Expression, []model.ExprIssue) {
	x, issues := s.ExprScope.Compile(vars, src)
	if x == nil {
		return nil, issues
	}
	return slowTraceExpr{x}, issues
}

type slowTraceExpr struct{ model.Expression }

func (x slowTraceExpr) Trace(ctx context.Context, _ map[string]any) (*model.Trace, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A trace budget that runs out leaves the traces out and every verdict,
// unchecked count and exit code as without trace.
func TestRuleReport_TraceBudgetIsNoVerdict(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, failingCaseDir(t))
	d.Expressions = slowTraces{expr.New()}
	d.traceBudget = time.Nanosecond // spent before the first trace; the verdicts keep theirs
	ctx := context.Background()
	plain, err := RuleTest().Run(ctx, d, RuleTestIn{Report: true})
	require.NoError(t, err)
	traced, err := RuleTest().Run(ctx, d, RuleTestIn{Trace: true, Report: true})
	require.NoError(t, err)
	assert.Equal(t, untraced(t, plain.Data), untraced(t, traced.Data))
	assert.Equal(t, plain.Data.NotRun, traced.Data.NotRun)
	for _, run := range traced.Data.Rules {
		for _, r := range run.Results {
			require.NotNil(t, r.Trace)
			assert.Equal(t, model.TraceOmittedTime, r.Trace.Omitted)
		}
	}
	_, perr := RuleTest().Run(ctx, d, RuleTestIn{})
	_, terr := RuleTest().Run(ctx, d, RuleTestIn{Trace: true})
	assert.Equal(t, contract.ExitCode(perr), contract.ExitCode(terr))
	_, perr = RuleTest().Run(ctx, d, RuleTestIn{})
	_, terr = RuleTest().Run(ctx, d, RuleTestIn{Trace: true})
	assert.Equal(t, contract.ExitCode(perr), contract.ExitCode(terr))
}

// Thousands of failing cases: the output's traces and the whys their
// messages repeat stay within the budget, and past it each result is the
// fixed stub.
func TestRuleReport_TraceOutputBudgetThousands(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	var b strings.Builder
	b.WriteString("name: Note\nkind: value_object\nfields:\n  - name: text\n    type: string\nrules:\n  - id: R-091\n    expression: size(text) > 500 && text != 'x'\n    tests:\n")
	const n = 3000
	for i := range n {
		fmt.Fprintf(&b, "      - {name: c%d, expect: pass, payload: {text: '%s'}}\n", i, strings.Repeat("y", 1+i%200))
	}
	writeObject(t, dir, "note.yaml", b.String())
	res, err := RuleTest().Run(context.Background(), dirDeps(t, dir), RuleTestIn{Rule: "R-091", Trace: true, Report: true})
	require.NoError(t, err)
	require.Len(t, res.Data.Results, n, "a rule named: its results, not rules[]")
	require.Empty(t, res.Data.Rules)
	require.Len(t, res.Problems, n)
	stub := toJSON(t, &model.Trace{Omitted: model.TraceOmittedOutput})
	traced, stubs, whys := 0, 0, 0
	for i, r := range res.Data.Results {
		require.NotNil(t, r.Trace)
		if r.Trace.Omitted == model.TraceOmittedOutput {
			assert.Equal(t, stub, toJSON(t, r.Trace))
			stubs++
			continue
		}
		traced += len(toJSON(t, r.Trace))
		whys += len(r.Trace.WhyClause())
		assert.Contains(t, res.Problems[i].Message, r.Trace.WhyClause())
	}
	assert.Positive(t, stubs)
	assert.LessOrEqual(t, traced+whys, model.MaxTraceOutput)
	assert.LessOrEqual(t, len(toJSON(t, res.Data))-len(toJSON(t, untracedReport(t, res.Data))), model.MaxTraceOutput+n*(len(stub)+len(`,"trace":`)))
}

func untracedReport(t *testing.T, out RuleTestOut) RuleTestOut {
	t.Helper()
	var v RuleTestOut
	require.NoError(t, json.Unmarshal([]byte(untraced(t, out)), &v))
	return v
}

// Tracing twice gives the same output.
func TestRuleTest_TraceIsDeterministic(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, failingCaseDir(t))
	ctx := context.Background()
	first, err := RuleTest().Run(ctx, d, RuleTestIn{Trace: true, Report: true})
	require.NoError(t, err)
	for range 5 {
		again, err := RuleTest().Run(ctx, d, RuleTestIn{Trace: true, Report: true})
		require.NoError(t, err)
		assert.Equal(t, toJSON(t, first.Data), toJSON(t, again.Data))
	}
}
