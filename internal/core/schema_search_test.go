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
	t.Parallel()
	s := &recordingSearcher{}
	res, err := SchemaSearch().Run(context.Background(), Deps{Schema: s}, SchemaSearchIn{Query: "  order  "})
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Text: "order", Limit: 10, Mode: ModeHybrid}, s.got)
	assert.Equal(t, []string{"domainforge schema show schema:Order"}, res.Next)
}

func TestSchemaSearch_RejectsBadInput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   SchemaSearchIn
		code string
	}{
		{"empty query", SchemaSearchIn{Query: "  "}, "schema.search.empty_query"},
		{"limit too high", SchemaSearchIn{Query: "x", Limit: 101}, "schema.search.bad_limit"},
		{"negative limit", SchemaSearchIn{Query: "x", Limit: -1}, "schema.search.bad_limit"},
		{"unknown mode", SchemaSearchIn{Query: "x", Mode: "fuzzy"}, "schema.search.bad_mode"},
		{"unknown scope", SchemaSearchIn{Query: "x", Scope: "thing"}, "schema.search.bad_scope"},
		{"prefix against flag", SchemaSearchIn{Query: "k: x", Mode: ModeSemantic}, "schema.search.conflict"},
		{"only prefixes", SchemaSearchIn{Query: "k: type:"}, "schema.search.empty_query"},
		{"bad branch", SchemaSearchIn{Query: "sub:a/b x"}, "schema.bad_id"},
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
	t.Parallel()
	_, err := SchemaSearch().Run(context.Background(), Deps{Schema: failingSearcher{}}, SchemaSearchIn{Query: "x"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

type failingSearcher struct{ SchemaDB }

func (failingSearcher) Search(context.Context, SearchQuery) (SearchResult, error) {
	return SearchResult{}, contract.Fail(contract.ExitUnavailable, "db.unavailable", "no db", "")
}

func TestOperations_HaveUniqueNames(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, d := range Operations() {
		name := d.Describe().Name
		assert.False(t, seen[name], "duplicate operation %q", name)
		seen[name] = true
	}
}

func TestParseSearchQuery(t *testing.T) {
	t.Parallel()
	cases := []struct {
		line string
		want SchemaSearchIn
	}{
		{"customer order", SchemaSearchIn{Query: "customer order"}},
		{"  k:   customer  order ", SchemaSearchIn{Query: "customer order", Mode: ModeKeyword}},
		{"s:purchase", SchemaSearchIn{Query: "purchase", Mode: ModeSemantic}},
		{"type:order", SchemaSearchIn{Query: "order", Scope: ScopeType}},
		{"PROP: sub:Order date", SchemaSearchIn{Query: "date", Scope: ScopeProperty, Sub: "Order"}},
		{"prop:date sub:Order", SchemaSearchIn{Query: "date sub:Order", Scope: ScopeProperty}},
		{"contact type: phone", SchemaSearchIn{Query: "contact type: phone"}},
		{"k: contact s: phone", SchemaSearchIn{Query: "contact s: phone", Mode: ModeKeyword}},
		{"sub: Intangible status", SchemaSearchIn{Query: "status", Sub: "Intangible"}},
		{"p: due date", SchemaSearchIn{Query: "due date", Pending: true}},
		{"k: s: x", SchemaSearchIn{Query: "x", Mode: ModeSemantic}},
		{"https://schema.org/Order ratio 3:2", SchemaSearchIn{Query: "https://schema.org/Order ratio 3:2"}},
		{"ratio 3:2", SchemaSearchIn{Query: "ratio 3:2"}},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, ParseSearchQuery(tc.line), tc.line)
	}
}

func TestSchemaSearch_PrefixesAndFlagsReachTheSeam(t *testing.T) {
	t.Parallel()
	s := &recordingSearcher{}
	_, err := SchemaSearch().Run(context.Background(), Deps{Schema: s}, SchemaSearchIn{Query: "k: sub:Order prop:date", Pending: true, Why: true})
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Text: "date", Limit: 10, Mode: ModeKeyword, Scope: ScopeProperty, Sub: "schema:Order", Pending: true, Why: true}, s.got)
	_, err = SchemaSearch().Run(context.Background(), Deps{Schema: s}, SchemaSearchIn{Query: "date", Mode: ModeKeyword, Scope: ScopeType, Sub: "schema:Thing"})
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Text: "date", Limit: 10, Mode: ModeKeyword, Scope: ScopeType, Sub: "schema:Thing"}, s.got)
}
