package expr

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// An absent-field error is decided by where cel-go's error arose: a read
// chain whose root field the variables leave out (docs/project-behaviour.md,
// A rule on an object).
func TestEval_AbsentFieldError(t *testing.T) {
	money := obj("C.Money")
	fields := []model.ExprField{
		{Name: "x", Type: ty(model.ExprInt)}, {Name: "y", Type: ty(model.ExprInt)}, {Name: "a", Type: ty(model.ExprInt)},
		{Name: "zero", Type: ty(model.ExprInt)}, {Name: "i", Type: ty(model.ExprInt)},
		{Name: "d", Type: ty(model.ExprDecimal)}, {Name: "xs", Type: list(ty(model.ExprInt))},
		{Name: "total", Type: money}, {Name: "m", Type: ty(model.ExprDyn)}, {Name: "status", Type: ty(model.ExprString)},
		{Name: "n", Type: ty(model.ExprInt)}, {Name: "k", Type: ty(model.ExprString)}, {Name: "z", Type: ty(model.ExprString)},
	}
	sc, err := model.NewScopeFor(New(), map[string][]model.ExprField{
		"C.Money": {{Name: "amount", Type: ty(model.ExprDecimal)}, {Name: "n", Type: ty(model.ExprInt)}},
		"C.O":     fields,
	})
	require.NoError(t, err)
	vars := make([]model.ExprVar, 0, len(fields)+1)
	for _, f := range fields {
		vars = append(vars, model.ExprVar(f))
	}
	vars = append(vars, model.ExprVar{Name: "self", Type: obj("C.O")})
	cases := []struct {
		src     string
		payload map[string]any
		want    string // pass, fail, error, or the absent field (self. when via self)
	}{
		{"!has(self.x) || x > 0", nil, "pass"},
		{"x > 0 || !has(self.x)", nil, "pass"},
		{"x > 0", nil, "x"},
		{"self.x > 0", nil, "self.x"},
		{"x > 0 && y > 0", nil, "x"},
		{"y > 0 && x > 0", nil, "y"},
		{"x + y > 0", map[string]any{"x": 1}, "y"},
		{"1 / zero > 0 || x > 0", map[string]any{"zero": 0}, "error"},
		{"status != 'resolved' || x > 0", map[string]any{"status": "open"}, "pass"},
		{"status != 'resolved' || x > 0", map[string]any{"status": "resolved"}, "x"},
		{"d > 1.5", nil, "d"},
		{"d > 1.5", map[string]any{"d": nil}, "error"},
		{"total.amount > 1.0", nil, "total"},
		{"total.amount > 1.0", map[string]any{"total": map[string]any{}}, "error"},
		{"total.amount > 1.0", map[string]any{"total": nil}, "error"},
		{"self.total.amount > 1.0", nil, "self.total"},
		{"self.total.amount > 1.0", map[string]any{"total": map[string]any{}}, "error"},
		{"has(self.total.amount)", nil, "self.total"},
		{"has(self.total.amount)", map[string]any{"total": map[string]any{}}, "fail"},
		{"has(self.total.amount)", map[string]any{"total": nil}, "fail"},
		{"xs[0] > 0", nil, "xs"},
		{"xs[0] > 0", map[string]any{"xs": []any{}}, "error"},
		{"xs[i] > 0", map[string]any{"xs": []any{1}}, "i"},
		{"xs[i] > 0", nil, "xs"},
		{"xs[i + 1] > 0", map[string]any{"xs": []any{1}}, "i"},
		{"m['k'] > 0", nil, "m"},
		{"m['k'] > 0", map[string]any{"m": map[string]any{}}, "error"},
		{"xs.filter(v, v > a).size() > 0", map[string]any{"xs": []any{1, 2}}, "a"},
		{"xs.all(v, v > a)", map[string]any{"xs": []any{1, 2}}, "a"},
		{"[1].all(x, x > 0)", nil, "pass"},
		{"[1].all(x, x > y)", nil, "y"},
		{"xs.exists(x, x > 0)", nil, "xs"},
		{"dyn(self).x > 0", nil, "error"},
		{"[self][0].x > 0", nil, "error"},
		{"x > 0 ? true : y > 0", map[string]any{"x": 1}, "pass"},
		{"x > 0 ? true : y > 0", map[string]any{"x": 0}, "y"},
		{"(x > 0 ? y : -y) > 0", map[string]any{"x": 1}, "y"},
		{"(x > 0 ? y : 1 / zero) > 0", map[string]any{"x": 0, "zero": 0}, "error"},
		{"(x > 0 ? self.y : 1) > 0", map[string]any{"x": 1}, "self.y"},
		{"(x > 0 ? xs : [1])[0] > 0", map[string]any{"x": 1}, "xs"},
		{"(x > 0 ? 1 : 2) > 0", nil, "x"},
		{"[y][0] > 0", nil, "y"},
		// A fused conditional: only the branch taken counts, so a deeper
		// key missing in it is no absent top-level field of the same name.
		{"(has(self.total) ? total.n : self.n) > 0", map[string]any{"total": map[string]any{}}, "error"},
		{"(has(self.total) ? total.n : self.n) > 0", nil, "self.n"},
		{"(x > 0 ? m['y'] : self.y) > 0", map[string]any{"x": 1, "m": map[string]any{}}, "error"},
		{"(x > 0 ? m['y'] : self.y) > 0", map[string]any{"x": 0}, "self.y"},
		{"(x > 0 ? m['y'] : self.y) > 0", map[string]any{"x": 1}, "m"},
		{"self.m[x > 0 ? self.k : self.z] > 0", map[string]any{"x": 1, "k": "z", "m": map[string]any{}}, "error"},
		{"self.m[x > 0 ? self.k : self.z] > 0", map[string]any{"x": 1, "m": map[string]any{}}, "self.k"},
		{"self.m[x > 0 ? self.k : self.z] > 0", map[string]any{"x": 0, "k": "z", "m": map[string]any{}}, "self.z"},
		{"(x > 0 ? (y > 0 ? self.k : self.z) : self.k) == ''", map[string]any{"x": 1, "y": 0, "k": ""}, "self.z"},
	}
	for _, tc := range cases {
		t.Run(tc.src, func(t *testing.T) {
			chk, issues := sc.Compile(vars, tc.src)
			require.Empty(t, issues)
			holds, err := chk.Eval(context.Background(), model.ObjectVars(tc.payload))
			var absent *model.AbsentFieldError
			switch {
			case errors.As(err, &absent):
				got := absent.Field
				if absent.ViaSelf {
					got = "self." + got
				}
				assert.Equal(t, tc.want, got, "%v", err)
			case err != nil:
				assert.Equal(t, tc.want, "error", "%v", err)
			case holds:
				assert.Equal(t, tc.want, "pass")
			default:
				assert.Equal(t, tc.want, "fail")
			}
		})
	}
}
