package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

type recordingSearcher struct {
	SchemaDB // unused methods panic
	got      SearchQuery
}

func (r *recordingSearcher) Search(_ context.Context, q SearchQuery) (SearchResult, error) {
	r.got = q
	return SearchResult{Mode: q.Mode, Hits: []SchemaHit{{ID: "schema:Order", Kind: "type", Score: 1}}}, nil
}

func TestSchemaSearch_AppliesDefaults(t *testing.T) {
	s := &recordingSearcher{}
	res, err := SchemaSearch().Run(context.Background(), Deps{Schema: s}, SchemaSearchIn{Query: "  order  "})
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Text: "order", Limit: 10, Mode: ModeHybrid}, s.got)
	assert.Equal(t, []string{"domainforge schema show schema:Order"}, res.Next)
}

func TestSchemaSearch_RejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		in   SchemaSearchIn
		code string
	}{
		{"empty query", SchemaSearchIn{Query: "  "}, "schema.search.empty_query"},
		{"limit too high", SchemaSearchIn{Query: "x", Limit: 101}, "schema.search.bad_limit"},
		{"negative limit", SchemaSearchIn{Query: "x", Limit: -1}, "schema.search.bad_limit"},
		{"unknown mode", SchemaSearchIn{Query: "x", Mode: "fuzzy"}, "schema.search.bad_mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SchemaSearch().Run(context.Background(), Deps{Schema: &recordingSearcher{}}, tc.in)
			require.Error(t, err)
			assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
			assert.Equal(t, tc.code, contract.ProblemsOf(err)[0].Code)
		})
	}
}

func TestSchemaSearch_KeepsTheSeamsExitCode(t *testing.T) {
	_, err := SchemaSearch().Run(context.Background(), Deps{Schema: failingSearcher{}}, SchemaSearchIn{Query: "x"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

type failingSearcher struct{ SchemaDB }

func (failingSearcher) Search(context.Context, SearchQuery) (SearchResult, error) {
	return SearchResult{}, contract.Fail(contract.ExitUnavailable, "db.unavailable", "no db", "")
}

func TestOperations_HaveUniqueNames(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Operations() {
		name := d.Describe().Name
		assert.False(t, seen[name], "duplicate operation %q", name)
		seen[name] = true
	}
}
