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

// A field with a long pattern beside a format, at the format's cap: rule test
// joins them in one CEL expression, whose cost must stay in cel-go's limit,
// so a format never ends in constraint_error.
func TestRuleTest_FormatBesidePatternAtTheCap(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	file := filepath.Join(dir, "contexts", "ordering", "objects", "customer.yaml")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	long := "^(?:[a-z0-9]|%[0-9A-F]{2}|[/!])+$"
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(data), "type: email\n", "type: string\n    format: uri-reference\n    pattern: '"+long+"'\n", 1)), 0o644))
	d := dirDeps(t, dir)
	for name, c := range map[string]struct{ value, want string }{
		"ok":           {"//" + strings.Repeat("!", 8190), model.ResultPass},
		"pattern":      {"//" + strings.Repeat("!", 8189) + "A", model.ResultFail},
		"over the cap": {"//" + strings.Repeat("!", 8191), model.ResultFail},
		"format":       {strings.Repeat("a", 8191) + " ", model.ResultFail},
	} {
		res, err := RuleTest().Run(ctx, d, RuleTestIn{Rule: "Ordering.Customer.email", Payload: `{"email": "` + c.value + `"}`})
		require.NoError(t, err, name)
		require.Len(t, res.Data.Results, 1, name)
		assert.Equal(t, c.want, res.Data.Results[0].Result, "%s: %v", name, res.Data.Results[0])
	}
}
