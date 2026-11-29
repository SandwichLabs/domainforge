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
	t.Parallel()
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

			res, err := RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Event: "PaymentReceived", Expression: guard})
			require.NoError(t, err)
			var typeErrs []contract.Problem
			val, err := Validate().Run(ctx, d, ValidateIn{})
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
	t.Parallel()
	d := dirDeps(t, copyTree(t))
	ctx := context.Background()
	_, err := RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expression: strings.Repeat("(", MaxCheckExpr+1)})
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	// A deeply nested expression at the cap fails in the engine, not by
	// exhausting the stack.
	res, err := RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expression: strings.Repeat("(", MaxCheckExpr/2) + "true" + strings.Repeat(")", MaxCheckExpr/2-4)})
	require.NoError(t, err)
	assert.False(t, res.Data.Valid)
	_, err = RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expression: "  "})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// A guard for a transition not added yet, on an event that does not exist:
// with new_event the check reads the event the add will create (no
// fields), so it agrees with validate after the add. Without it the event
// reads as dyn and anything goes.
func TestRuleCheck_NewEventAgreesWithValidateAfterTheAdd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		guard string
		valid bool
	}{
		{"event.amount > 0", false},  // the new event has no fields
		{"total.amount > 0.0", true}, // reads only the object
	} {
		t.Run(tc.guard, func(t *testing.T) {
			dir := copyTree(t)
			d := storeDeps(t, dir)
			in := RuleCheckIn{Object: "Ordering.Order", Event: "OrderHeld", Expression: tc.guard}
			loose, err := RuleTypecheck().Run(ctx, d, in)
			require.NoError(t, err)
			assert.True(t, loose.Data.Valid, "an unknown event reads as dyn")
			in.NewEvent = true
			res, err := RuleTypecheck().Run(ctx, d, in)
			require.NoError(t, err)
			assert.Equal(t, tc.valid, res.Data.Valid, "%v", res.Data.Issues)
			in.NewEvent = false
			loose, err = RuleTypecheck().Run(ctx, d, in)
			require.NoError(t, err)
			assert.True(t, loose.Data.Valid, "the check wrote no event")
			in.NewEvent = true

			_, err = MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Placed", To: "Paid", Event: "OrderHeld", Guard: tc.guard})
			require.NoError(t, err)
			val, err := Validate().Run(ctx, d, ValidateIn{})
			probs := val.Problems
			if err != nil {
				probs = contract.ProblemsOf(err)
			}
			var typeErrs []contract.Problem
			for _, p := range probs {
				if p.Code == model.CodeRuleTypeError && strings.Contains(p.Location, "Placed:OrderHeld:Paid") {
					typeErrs = append(typeErrs, p)
				}
			}
			assert.Equal(t, res.Data.Valid, len(typeErrs) == 0, "check %v, validate %v", res.Data.Issues, typeErrs)

			// The check wrote nothing; an event that exists now reads as
			// itself with or without the flag.
			again, err := RuleTypecheck().Run(ctx, d, in)
			require.NoError(t, err)
			assert.Equal(t, res.Data.Valid, again.Data.Valid)
		})
	}
}

// A guard over the cap is refused by transition add and edit before
// anything is loaded or written.
func TestTransitionGuard_Capped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	big := "total.amount > 0.0 && " + strings.Repeat("true && ", MaxCheckExpr/8) + "true"
	_, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Placed", To: "Paid", Event: "OrderHeld", Guard: big})
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", Guard: &big})
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	b, err := os.ReadFile(filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(b), "guard: event.amount == total", "nothing written")
	assert.NoFileExists(t, filepath.Join(dir, "contexts", "ordering", "objects", "order-held.yaml"))
}
