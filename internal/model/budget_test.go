package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// slowEngine is an expression engine whose first fast evaluations pass at
// once and whose later ones run until their context is done (the
// validation's budget). The expression "overrun" fails on its own, as an
// evaluation over its own time limit does.
type slowEngine struct {
	fast  int
	calls *int
}

func (e slowEngine) NewScope(map[string][]ExprField) (ExprScope, error) { return e, nil }
func (e slowEngine) Compile(_ []ExprVar, src string) (Expression, []ExprIssue) {
	return slowExpr{e, src}, nil
}

type slowExpr struct {
	e   slowEngine
	src string
}

func (x slowExpr) Fields() []string { return nil }
func (x slowExpr) Deep() bool       { return false }
func (x slowExpr) Eval(ctx context.Context, _ map[string]any) (bool, error) {
	*x.e.calls++
	switch {
	case x.src == "overrun":
		return false, errors.New("it took too long to evaluate; simplify it")
	case *x.e.calls > x.e.fast:
		<-ctx.Done()
		return false, fmt.Errorf("it took too long to evaluate; simplify it: %w", ctx.Err())
	}
	return true, nil
}

// casesProject has one object with rules rules of cases cases each, every
// case expecting pass.
func casesProject(rules, cases int) *Project {
	o := &Object{Name: "Item", Kind: KindAggregate, Fields: []*Field{{Name: "n", Type: "integer"}}}
	for i := range rules {
		r := &Rule{ID: fmt.Sprintf("R-%03d", i+1), Expression: "n >= 0"}
		for j := range cases {
			r.Tests = append(r.Tests, &RuleTest{Name: fmt.Sprintf("case %d", j), Expect: ExpectPass, Payload: map[string]any{"n": int64(i*cases + j)}})
		}
		o.Rules = append(o.Rules, r)
	}
	return &Project{Name: "Big", Namespace: "com.example.big", Glossary: []*Term{{Name: "Item"}},
		Contexts: []*Context{{Name: "Bulk", Objects: []*Object{o}}}}
}

func ruleCodes(ps []contract.Problem) (out []contract.Problem) {
	for _, p := range ps {
		if p.Code == CodeRuleUnchecked || p.Code == CodeRuleTestFailed {
			out = append(out, p)
		}
	}
	return out
}

// Once the budget runs out, the cases it did not reach are one
// rule.unchecked warning, not failures; a case over its own limit still
// fails.
func TestValidate_RuleBudgetRunsOut(t *testing.T) {
	calls := 0
	p := casesProject(4, 5) // 20 cases
	p.Contexts[0].Objects[0].Rules[3].Expression = "overrun"
	probs := ruleCodes(Validate(context.Background(), p, Options{
		Expressions: slowEngine{fast: 7, calls: &calls}, RuleBudget: 20 * time.Millisecond,
	}))
	require.Len(t, probs, 1, "%+v", probs)
	assert.Equal(t, CodeRuleUnchecked, probs[0].Code)
	assert.Equal(t, contract.SeverityWarning, probs[0].Severity)
	// 7 ran, the 8th was cut short by the budget, 12 were never started.
	assert.Equal(t, "13 rule cases not run: the validation time budget ran out", probs[0].Message)
	assert.Equal(t, 8, calls, "nothing runs once the budget is spent")

	// Within the budget, the case over its own limit fails, alone.
	calls = 0
	probs = ruleCodes(Validate(context.Background(), p, Options{Expressions: slowEngine{fast: 100, calls: &calls}}))
	require.Len(t, probs, 5)
	for _, pr := range probs {
		assert.Equal(t, CodeRuleTestFailed, pr.Code)
		assert.Contains(t, pr.Message, "rule R-004")
		assert.Contains(t, pr.Message, "took too long")
	}
}

// Validations that share a CaseMemo run each unchanged case once and agree
// on it, not run included; a changed case runs again.
func TestValidate_CaseMemoSharesOutcomes(t *testing.T) {
	calls := 0
	p := casesProject(4, 5)
	memo := NewCaseMemo()
	opts := Options{Expressions: slowEngine{fast: 7, calls: &calls}, RuleBudget: 20 * time.Millisecond, Cases: memo}
	first := Validate(context.Background(), p, opts)
	require.Equal(t, 8, calls)

	second := Validate(context.Background(), p, opts)
	assert.Equal(t, first, second)
	assert.Equal(t, 8, calls, "every outcome came from the memo")

	// A changed payload runs (and here passes, the engine being fast).
	p.Contexts[0].Objects[0].Rules[3].Tests[4].Payload = map[string]any{"n": int64(99)}
	opts.Expressions = slowEngine{fast: 100, calls: &calls}
	third := ruleCodes(Validate(context.Background(), p, opts))
	assert.Equal(t, 9, calls)
	require.Len(t, third, 1)
	assert.Equal(t, "12 rule cases not run: the validation time budget ran out", third[0].Message)

	// So does a case whose types changed (n is now a decimal).
	p.Contexts[0].Objects[0].Fields[0].Type = "decimal"
	calls = 0
	Validate(context.Background(), p, opts)
	assert.Equal(t, 20, calls)
}
