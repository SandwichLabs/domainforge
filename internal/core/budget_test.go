package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// slowEngine's first fast evaluations pass at once; later ones run until
// the validation's budget is spent.
type slowEngine struct {
	fast  int
	calls *int
}

func (e slowEngine) NewScope(map[string][]model.ExprField) (model.ExprScope, error) { return e, nil }
func (e slowEngine) Compile([]model.ExprVar, string) (model.Expression, []model.ExprIssue) {
	return slowExpr{e}, nil
}

type slowExpr struct{ e slowEngine }

func (slowExpr) Fields() []string { return nil }
func (slowExpr) Deep() bool       { return false }
func (x slowExpr) Eval(ctx context.Context, _ map[string]any) (bool, error) {
	if *x.e.calls++; *x.e.calls > x.e.fast {
		<-ctx.Done()
		return false, errors.New("it took too long to evaluate; simplify it")
	}
	return true, nil
}

// An edit on a project whose rule cases outrun the validation budget does
// not run them twice: "after" reuses what "before" ran and tries only the
// cases "before" did not reach, within its own budget. No rule problem is
// new: the cases neither reached are one rule.unchecked warning.
func TestEdit_RuleBudgetIsPaidOnceAndAgrees(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := modeltest.OpenRoot(t, dir)
	o := &model.Object{Name: "Item", Kind: model.KindAggregate, Fields: []*model.Field{{Name: "n", Type: "integer"}}}
	for i := range 4 {
		r := &model.Rule{ID: fmt.Sprintf("R-%03d", i+1), Expression: "n >= 0"}
		for j := range 5 {
			r.Tests = append(r.Tests, &model.RuleTest{Expect: model.ExpectPass, Payload: map[string]any{"n": int64(i*5 + j)}})
		}
		o.Rules = append(o.Rules, r)
	}
	p := &model.Project{Name: "Big", Namespace: "com.example.big", Glossary: []*model.Term{{Name: "Item"}},
		Contexts: []*model.Context{{Name: "Bulk", Objects: []*model.Object{o}}}}
	_, err := saveProject(p, files, model.SystemULIDs())
	require.NoError(t, err)

	calls := 0
	d := Deps{
		Files:       func() (Files, error) { return files, nil },
		Expressions: slowEngine{fast: 7, calls: &calls},
		ruleBudget:  20 * time.Millisecond,
	}
	res, err := TermAdd().Run(context.Background(), d, TermAddIn{Name: "Widget"})
	require.NoError(t, err)
	assert.Equal(t, 9, calls, "after reused the 7 before ran and tried the next")
	for _, pr := range res.Problems {
		assert.NotContains(t, pr.Code, "rule.", "%+v", pr)
	}
	assert.Equal(t, 1, res.Data.Totals.Warnings, "the one rule.not_run warning")

	// validate counts the cases not run in its data (not_run) and says so
	// once, by code: a warning, so the gate passes on it.
	calls = 0
	val, err := Validate().Run(context.Background(), d, ValidateIn{})
	require.NoError(t, err)
	assert.Positive(t, val.Data.NotRun)
	var notRun []contract.Problem
	for _, pr := range val.Problems {
		if pr.Code == model.CodeRuleNotRun {
			notRun = append(notRun, pr)
		}
	}
	require.Len(t, notRun, 1)
	assert.Equal(t, contract.SeverityWarning, notRun[0].Severity)
	assert.Contains(t, notRun[0].Message, fmt.Sprintf("%d rule cases not run", val.Data.NotRun))
}

// cancellingExpr cancels the validation's caller after its first
// evaluation, as a write does to a badge read (project show) on the TUI's
// project lane.
type cancellingEngine struct {
	cancel context.CancelFunc
	calls  *int
}

func (e cancellingEngine) NewScope(map[string][]model.ExprField) (model.ExprScope, error) {
	return e, nil
}
func (e cancellingEngine) Compile([]model.ExprVar, string) (model.Expression, []model.ExprIssue) {
	return cancellingExpr{e}, nil
}

type cancellingExpr struct{ e cancellingEngine }

func (cancellingExpr) Fields() []string { return nil }
func (cancellingExpr) Deep() bool       { return false }
func (x cancellingExpr) Eval(context.Context, map[string]any) (bool, error) {
	*x.e.calls++
	x.e.cancel()
	return true, nil
}

// A validation honours its caller's cancellation between rule cases: a
// project show cancelled after one case runs no more, so a write never
// waits behind the rule budget.
func TestProjectShow_StopsRunningCasesWhenCancelled(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := modeltest.OpenRoot(t, dir)
	o := &model.Object{Name: "Item", Kind: model.KindAggregate, Fields: []*model.Field{{Name: "n", Type: "integer"}}}
	r := &model.Rule{ID: "R-001", Expression: "n >= 0"}
	for j := range 50 {
		r.Tests = append(r.Tests, &model.RuleTest{Expect: model.ExpectPass, Payload: map[string]any{"n": int64(j)}})
	}
	o.Rules = append(o.Rules, r)
	p := &model.Project{Name: "Big", Namespace: "com.example.big", Glossary: []*model.Term{{Name: "Item"}},
		Contexts: []*model.Context{{Name: "Bulk", Objects: []*model.Object{o}}}}
	_, err := saveProject(p, files, model.SystemULIDs())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	d := Deps{Files: func() (Files, error) { return files, nil }, Expressions: cancellingEngine{cancel: cancel, calls: &calls}}
	res, err := ProjectShow().Run(ctx, d, ProjectShowIn{})
	require.NoError(t, err)
	assert.Equal(t, 1, calls, "no case runs after the cancellation")
	assert.Equal(t, 1, res.Data.Problems.Warnings, "the cases not run are one rule.unchecked warning")
}

// The budget's problems key apart: the rule.not_run count of cases is
// one key whatever the count, but a with: value the budget did not check
// is a flow.with_value error of its own, so an edit reports a new one.
func TestNewProblems_WithUncheckedIsNew(t *testing.T) {
	t.Parallel()
	cases := func(n int) contract.Problem {
		return contract.Problem{Code: model.CodeRuleNotRun, Severity: contract.SeverityWarning,
			Message: fmt.Sprintf("%d rule cases not run: %s", n, model.BudgetRanOut)}
	}
	with := contract.Problem{Code: model.CodeWithValue, Severity: contract.SeverityError, URI: "df://x/ordering/PlaceOrder#01",
		Message: "flow PlaceOrder: the instance order starts with lines: " + model.WithUnchecked + model.BudgetRanOut}
	assert.Empty(t, newProblems([]contract.Problem{cases(3)}, []contract.Problem{cases(5)}, nil), "a changed count is not new")
	assert.Equal(t, []contract.Problem{with}, newProblems([]contract.Problem{cases(3)}, []contract.Problem{cases(5), with}, nil))
	assert.Empty(t, newProblems([]contract.Problem{cases(3), with}, []contract.Problem{with}, nil))
}

// saveProject writes p as model's tests' Save does: AssignIDs, Plan, Commit
// (production writes go through core's edit).
func saveProject(p *model.Project, fsys model.FS, ids model.IDs) (*model.Changes, error) {
	if err := model.AssignIDs(p, ids); err != nil {
		return nil, err
	}
	ch, err := model.Plan(p, fsys)
	if err != nil {
		return nil, err
	}
	return model.Commit(p, fsys, ch)
}
