package core

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// dirDeps reads the project in dir, never writing.
func dirDeps(t *testing.T, dir string) Deps {
	t.Helper()
	fsys, ok := os.DirFS(dir).(fs.ReadFileFS)
	require.True(t, ok)
	return Deps{Files: func() (Files, error) { return readOnlyFiles{fsys}, nil }}
}

// rule check agrees with validate: a guard it calls valid has no
// rule.type_error, one it does not has, at the same position.
func TestRuleCheck_AgreesWithValidate(t *testing.T) {
	ctx := context.Background()
	for _, guard := range []string{
		"event.amount == total",           // the example's own
		"event.amount.amount >= 0.0",      // valid, deeper
		"event.amount.amont == total",     // an unknown field of the event
		"total > 0",                       // Money compared with an int
		"size(lines) > 0 && event.amount", // not a condition
		"self.total == event.amount",      // valid through self
		"lines.exists(l, l.quantity > 0)", // a comprehension
		"total.amount ==",                 // does not parse
	} {
		t.Run(guard, func(t *testing.T) {
			dir := copyTree(t)
			path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			y := strings.Replace(string(b), "guard: event.amount == total", "guard: '"+strings.ReplaceAll(guard, "'", "''")+"'", 1)
			require.NoError(t, os.WriteFile(path, []byte(y), 0o644))
			d := dirDeps(t, dir)

			res, err := RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Event: "PaymentReceived", Expr: guard})
			require.NoError(t, err)
			var typeErrs []contract.Problem
			val, err := Validate().Run(ctx, d, EmptyIn{})
			probs := val.Problems
			if err != nil {
				probs = contract.ProblemsOf(err)
			}
			for _, p := range probs {
				if p.Code == model.CodeRuleTypeError && strings.Contains(p.URI, "machine:lifecycle/") {
					typeErrs = append(typeErrs, p)
				}
			}
			assert.Equal(t, res.Data.Valid, len(typeErrs) == 0, "check %v, validate %v", res.Data.Issues, typeErrs)
			assert.Equal(t, len(res.Data.Issues), len(res.Problems))
			for i, is := range res.Data.Issues {
				assert.Positive(t, is.Line)
				assert.Positive(t, is.Column)
				if i < len(typeErrs) {
					assert.Contains(t, typeErrs[i].Message, is.Message, "the same issue")
				}
			}
			if res.Data.Valid {
				assert.NotEmpty(t, res.Data.Reads)
			}
		})
	}
}

// The expression is bounded before anything is loaded or compiled, and an
// empty one is refused.
func TestRuleCheck_Limits(t *testing.T) {
	d := dirDeps(t, copyTree(t))
	ctx := context.Background()
	_, err := RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expr: strings.Repeat("(", MaxCheckExpr+1)})
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	// A deeply nested expression at the cap fails in the engine, not by
	// exhausting the stack.
	res, err := RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expr: strings.Repeat("(", MaxCheckExpr/2) + "true" + strings.Repeat(")", MaxCheckExpr/2-4)})
	require.NoError(t, err)
	assert.False(t, res.Data.Valid)
	_, err = RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expr: "  "})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}
