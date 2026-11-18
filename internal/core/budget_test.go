package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// rootFiles is a Files over a directory (os.Root), as store.OSFiles is.
type rootFiles struct {
	root *os.Root
	fs.ReadFileFS
}

func openRoot(t *testing.T, dir string) rootFiles {
	t.Helper()
	r, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	rfs, ok := r.FS().(fs.ReadFileFS)
	require.True(t, ok)
	return rootFiles{r, rfs}
}

func (f rootFiles) WriteFile(name string, data []byte) error {
	if dir := path.Dir(name); dir != "." {
		if err := f.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return f.root.WriteFile(name, data, 0o644)
}
func (f rootFiles) WriteNew(name string, data []byte) error {
	if _, err := f.root.Lstat(name); err == nil {
		return fs.ErrExist
	}
	return f.WriteFile(name, data)
}
func (f rootFiles) Rename(oldname, newname string) error { return f.root.Rename(oldname, newname) }
func (f rootFiles) Remove(name string) error             { return f.root.Remove(name) }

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
	dir := t.TempDir()
	files := openRoot(t, dir)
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
	_, err := model.Save(p, files, model.SystemULIDs())
	require.NoError(t, err)

	calls := 0
	d := Deps{
		Files:       func() (Files, error) { return files, nil },
		Expressions: slowEngine{fast: 7, calls: &calls},
		RuleBudget:  20 * time.Millisecond,
	}
	res, err := TermAdd().Run(context.Background(), d, TermAddIn{Name: "Widget"})
	require.NoError(t, err)
	assert.Equal(t, 9, calls, "after reused the 7 before ran and tried the next")
	for _, pr := range res.Problems {
		assert.NotContains(t, pr.Code, "rule.", "%+v", pr)
	}
	assert.Equal(t, 1, res.Data.Totals.Warnings, "the one rule.unchecked warning")
}
