package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// rule test on a field with a format runs the format check, as it runs a
// pattern: a field with only a format no longer has "no constraint rule
// test can check".
func TestRuleTest_FieldFormat(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	file := filepath.Join(dir, "contexts", "ordering", "objects", "customer.yaml")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(data), "type: email\n")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(data), "type: email\n", "type: email\n    format: email\n", 1)), 0o644))
	d := dirDeps(t, dir)
	for payload, want := range map[string]string{
		`{"email": "a@b.co"}`:  model.ResultPass,
		`{"email": "nobody"}`:  model.ResultFail,
		`{"email": "a@b.co "}`: model.ResultFail,
	} {
		res, err := RuleTest().Run(ctx, d, RuleTestIn{Rule: "Ordering.Customer.email", Payload: payload})
		require.NoError(t, err, payload)
		require.Len(t, res.Data.Results, 1)
		assert.Equal(t, want, res.Data.Results[0].Result, payload)
	}
}
