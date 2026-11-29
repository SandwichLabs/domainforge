package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// The eval target on a real disk: enabled, gen all writes bundle.json and
// the Go package in gen/eval/go, a second run changes nothing, the check
// passes; tests off removes eval_test.go; strict, with the checkout's
// unsupported rules, removes the files it wrote and fails (exit 1), every
// run and check after it too, until strict is off.
func TestGenEval_EnableRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	// A rule the evaluator refuses (map over a mapping): the checkout's
	// own all lower since E4.
	order := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	data, err := os.ReadFile(order)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(order, []byte(strings.Replace(string(data), "rules:\n", evalRefusedRule, 1)), 0o644))
	d := storeDeps(t, dir)
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: gen.TargetEval})
	require.NoError(t, err)
	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 38, run.Data.Totals.New, "a format uses matches, so the TS regex part is emitted: bundle.json, go/: bundle.json, bundle.go, eval_test.go and 15 runtime files, ts/: bundle.ts, index.ts, eval.test.ts and 15 runtime files (11 core, standard.ts among them, the time, decimal, machine and flow parts)")
	assert.True(t, slices.ContainsFunc(run.Problems, func(p contract.Problem) bool { return p.Code == gen.CodeEvalUnsupported }))
	_, err = os.Stat(filepath.Join(dir, "gen", "eval", "go", "eval_test.go"))
	require.NoError(t, err)
	again, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
	chk, err := GenRun().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err)
	assert.True(t, chk.Data.UpToDate)

	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "tests", Value: "false"})
	require.NoError(t, err)
	run, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 2, run.Data.Totals.Removed, "eval_test.go and eval.test.ts")
	_, err = os.Stat(filepath.Join(dir, "gen", "eval", "go", "eval_test.go"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(filepath.Join(dir, "gen", "eval", "ts", "eval.test.ts"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "strict", Value: "true"})
	require.NoError(t, err)
	strictFails(t, func() error { _, err := GenAll().Run(ctx, d, GenAllIn{}); return err }, 36)
	// The directories those removals emptied go too; the output stays.
	entries, err := os.ReadDir(filepath.Join(dir, "gen", "eval"))
	require.NoError(t, err)
	assert.Empty(t, entries, "go/, ts/ and ts/runtime/ are removed with their files")
	// Again, with nothing left to remove: it still fails, and nothing
	// calls it up to date.
	strictFails(t, func() error { _, err := GenAll().Run(ctx, d, GenAllIn{}); return err }, 0)
	strictFails(t, func() error { _, err := GenEval().Run(ctx, d, GenTargetIn{}); return err }, 0)
	strictFails(t, func() error { _, err := GenRun().Run(ctx, d, GenerateIn{Check: true}); return err }, 0)
	dry, err := GenRun().Run(ctx, d, GenerateIn{})
	require.NoError(t, err, "a dry run reports, as with a model that has errors")
	assert.False(t, dry.Data.UpToDate)
	assert.True(t, slices.ContainsFunc(dry.Problems, func(p contract.Problem) bool {
		return p.Code == gen.CodeEvalUnsupported && p.Severity == contract.SeverityError
	}))
	tg, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	i := slices.IndexFunc(tg.Data.Targets, func(ti GenTargetInfo) bool { return ti.Name == gen.TargetEval })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, StateFailing, tg.Data.Targets[i].State)

	// strict off: written again, up to date.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "strict", Value: "false"})
	require.NoError(t, err)
	_, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	chk, err = GenRun().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err)
	assert.True(t, chk.Data.UpToDate)
}

// evalRefusedRule starts a rules list with a rule the eval target refuses.
const evalRefusedRule = "rules:\n  - id: R-099\n    expression: \"{'a': 1}.map(k, k).size() == 1\"\n"

// strictFails runs a generation under strict: exit 1, the refusals as
// error findings, the report saying what it removed and not up to date.
func strictFails(t *testing.T, run func() error, removed int) {
	t.Helper()
	err := run()
	var cf *CheckFailure
	require.ErrorAs(t, err, &cf)
	assert.Equal(t, contract.ExitInvalid, cf.Err.Exit)
	assert.True(t, slices.ContainsFunc(cf.Err.Problems, func(p contract.Problem) bool {
		return p.Code == gen.CodeEvalUnsupported && p.Severity == contract.SeverityError
	}))
	rep, ok := cf.Report.(GenOut)
	require.True(t, ok)
	assert.False(t, rep.UpToDate)
	assert.Equal(t, removed, rep.Totals.Removed)
}
