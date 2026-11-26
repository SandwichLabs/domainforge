package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// The eval target on a real disk: enabled, gen all writes bundle.json and
// the Go package in gen/eval/go, a second run changes nothing, the check
// passes; tests off removes eval_test.go; strict, with the checkout's
// unsupported rules, writes nothing and removes the files it wrote.
func TestGenEval_EnableRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenEnable().Run(ctx, d, GenToggleIn{Target: gen.TargetEval})
	require.NoError(t, err)
	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 11, run.Data.Totals.New, "bundle.json, go/: bundle.json, bundle.go, eval_test.go and 7 runtime files")
	assert.True(t, slices.ContainsFunc(run.Problems, func(p contract.Problem) bool { return p.Code == gen.CodeEvalUnsupported }))
	_, err = os.Stat(filepath.Join(dir, "gen", "eval", "go", "eval_test.go"))
	require.NoError(t, err)
	again, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
	chk, err := GenDiff().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err)
	assert.True(t, chk.Data.UpToDate)

	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "tests", Value: "false"})
	require.NoError(t, err)
	run, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Data.Totals.Removed)
	_, err = os.Stat(filepath.Join(dir, "gen", "eval", "go", "eval_test.go"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "strict", Value: "true"})
	require.NoError(t, err)
	run, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err, "strict refusals are error findings, not a failed run")
	assert.Equal(t, 10, run.Data.Totals.Removed)
	assert.True(t, slices.ContainsFunc(run.Problems, func(p contract.Problem) bool {
		return p.Code == gen.CodeEvalUnsupported && p.Severity == contract.SeverityError
	}))
	_, err = os.Stat(filepath.Join(dir, "gen", "eval"))
	if err == nil {
		entries, _ := os.ReadDir(filepath.Join(dir, "gen", "eval", "go"))
		assert.Empty(t, entries)
	}
}
