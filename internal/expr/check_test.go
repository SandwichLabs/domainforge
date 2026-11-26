package expr

import (
	"testing"

	"cel.dev/cel-go/common/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// CheckValue types an effect's value as CompileValue does: the field's
// type is the root's expected type, so literal typing, assignability and
// the growth functions agree.
func TestChecker_CheckValue(t *testing.T) {
	money := []model.ExprField{{Name: "amount", Type: model.ExprType{Kind: model.ExprDecimal}}, {Name: "currency", Type: model.ExprType{Kind: model.ExprString}}}
	objects := map[string][]model.ExprField{"Ordering.Money": money}
	ch, err := NewChecker(objects)
	require.NoError(t, err)
	sc, err := New().NewScope(objects)
	require.NoError(t, err)
	vc, ok := sc.(model.ValueCompiler)
	require.True(t, ok)
	vars := []model.ExprVar{
		{Name: "n", Type: model.ExprType{Kind: model.ExprInt}},
		{Name: "x", Type: model.ExprType{Kind: model.ExprDouble}},
		{Name: "d", Type: model.ExprType{Kind: model.ExprDecimal}},
		{Name: "s", Type: model.ExprType{Kind: model.ExprString}},
		{Name: "m", Type: model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}},
	}
	dbl := model.ExprType{Kind: model.ExprDouble}
	dec := model.ExprType{Kind: model.ExprDecimal}
	cases := []struct {
		name string
		want model.ExprType
		src  string
		ok   bool
		out  *types.Type // the root's type, when it checks
	}{
		{"literal into a number is a double", dbl, "0.1 + 0.2", true, types.DoubleType},
		{"literal into a decimal is a decimal", dec, "0.1 + 0.2", true, DecimalType},
		{"decimal arithmetic", dec, "d * 3.0", true, DecimalType},
		{"int into a number", dbl, "n * 2", true, types.IntType},
		{"double into a decimal", dec, "x", true, types.DoubleType},
		{"map into an object", model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}, "{'amount': 1.5, 'currency': 'EUR'}", true, nil},
		{"never a double into an int", model.ExprType{Kind: model.ExprInt}, "x", false, nil},
		{"a string is no int", model.ExprType{Kind: model.ExprInt}, "s", false, nil},
		{"growth refused", model.ExprType{Kind: model.ExprString}, "s.replace('a', 'b')", false, nil},
		{"does not parse", dbl, "1 +", false, nil},
		{"a bad regex literal checks in both (it errs when run)", model.ExprType{Kind: model.ExprString}, "s.matches('[') ? 'a' : 'b'", true, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, iss := ch.CheckValue(vars, c.src, c.want)
			_, compileIss := vc.CompileValue(vars, c.src, c.want)
			assert.Equal(t, len(compileIss) == 0, len(iss) == 0, "CheckValue and CompileValue agree: %v / %v", iss, compileIss)
			require.Equal(t, c.ok, len(iss) == 0, "%v", iss)
			if !c.ok {
				assert.Nil(t, a)
				return
			}
			require.NotNil(t, a)
			if c.out != nil {
				assert.True(t, a.GetType(a.Expr().ID()).IsExactType(c.out), "root type %v", a.GetType(a.Expr().ID()))
			}
		})
	}
}
