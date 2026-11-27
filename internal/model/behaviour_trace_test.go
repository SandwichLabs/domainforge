package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// traceEngine's expressions evaluate to verdict and trace with a root of
// value root (or fail to trace with err).
type traceEngine struct {
	verdict bool
	root    string
	err     error
}

func (e traceEngine) NewScope(map[string][]ExprField) (ExprScope, error) { return e, nil }
func (e traceEngine) Compile([]ExprVar, string) (Expression, []ExprIssue) {
	return traceExpr(e), nil
}

type traceExpr traceEngine

func (x traceExpr) Fields() []string { return nil }
func (x traceExpr) Deep() bool       { return false }
func (x traceExpr) Eval(context.Context, map[string]any) (bool, error) {
	return x.verdict, nil
}
func (x traceExpr) Trace(_ context.Context, vars map[string]any) (*Trace, error) {
	if x.err != nil {
		return nil, x.err
	}
	var v any = json.RawMessage(x.root)
	return &Trace{Source: "n > 0", Nodes: []TraceNode{{ID: 1, State: TraceValue, Value: &v, Decided: true}}}, nil
}

func traceCheck(t *testing.T, e Expressions) *Check {
	t.Helper()
	sc, err := NewScopeFor(e, map[string][]ExprField{"C.O": {{Name: "n", Type: ExprType{Kind: ExprInt}}}})
	require.NoError(t, err)
	chk, issues := sc.Compile([]ExprVar{{Name: "n", Type: ExprType{Kind: ExprInt}}, {Name: VarSelf, Type: ExprType{Kind: ExprObject, Object: "C.O"}}}, "n > 0")
	require.Empty(t, issues)
	return chk
}

// TraceResult keeps a trace that agrees with the result and leaves out,
// with the reason, one that disagrees, one that cannot be made, one an
// engine cannot give, one whose payload does not bind and one past the
// time budget. It never changes the result.
func TestTraceResult(t *testing.T) {
	ctx := context.Background()
	vars := ObjectVars(map[string]any{"n": int64(1)})
	cases := []struct {
		name    string
		engine  Expressions
		vars    map[string]any
		omitted string
	}{
		{"agrees", traceEngine{verdict: true, root: "true"}, vars, ""},
		{"disagrees", traceEngine{verdict: true, root: "false"}, vars, TraceOmittedDisagreed},
		{"a non-bool root is an error, not a pass", traceEngine{verdict: true, root: `"yes"`}, vars, TraceOmittedDisagreed},
		{"cannot be made", traceEngine{verdict: true, err: errors.New("boom")}, vars, TraceOmittedErred + "boom"},
		{"no tracer", slowEngine{fast: 10, calls: new(int)}, vars, TraceOmittedEngine},
		{"does not bind", traceEngine{verdict: true, root: "true"}, ObjectVars(map[string]any{"n": "x"}), TraceOmittedBind},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chk := traceCheck(t, c.engine)
			res := Evaluate(ctx, chk, c.vars)
			before := res
			tr := TraceResult(ctx, chk, c.vars, res)
			require.NotNil(t, tr)
			assert.Equal(t, before, res, "the result is untouched")
			if c.omitted == "" {
				assert.Empty(t, tr.Omitted)
				assert.Len(t, tr.Nodes, 1)
				return
			}
			assert.Contains(t, tr.Omitted, c.omitted)
			assert.Empty(t, tr.Nodes)
		})
	}
	t.Run("past the budget", func(t *testing.T) {
		chk := traceCheck(t, traceEngine{verdict: true, root: "true"})
		res := Evaluate(ctx, chk, vars)
		done, cancel := context.WithCancel(ctx)
		cancel()
		assert.Equal(t, TraceOmittedTime, TraceResult(done, chk, vars, res).Omitted)
	})
}

// Without a trace, a result's JSON is what it was: the field is omitted.
func TestTestResult_NoTraceKeepsJSON(t *testing.T) {
	b, err := json.Marshal(TestResult{Name: "small", Expect: ExpectPass, Result: ResultFail})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"small","expect":"pass","result":"fail","ok":false}`, string(b))
}
