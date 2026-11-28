//go:build !js

package schemadb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

func miniVocab(t *testing.T) *schemaorg.Vocab {
	t.Helper()
	f, err := os.Open("../schemaorg/testdata/mini.jsonld")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	return v
}

// buildMini builds the fixture database with the fake embedder (or none).
func buildMini(t *testing.T, emb embedding.Embedder) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mini.db")
	require.NoError(t, Build(context.Background(), path, miniVocab(t), emb, BuildInfo{
		SchemaOrgVersion: "0.test", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	}))
	return path
}

func openMini(t *testing.T, opts Options) *DB {
	t.Helper()
	db, err := Open(buildMini(t, embeddingtest.Fake{}), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func fakeEmbedder(f embeddingtest.Fake) EmbedderFunc {
	return func(context.Context, embedding.Model) (embedding.Embedder, error) { return f, nil }
}

func ids(hits []core.SchemaHit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, h.ID)
	}
	return out
}

func TestBuildMeta(t *testing.T) {
	db := openMini(t, Options{})
	assert.Equal(t, "0.test", db.Meta(MetaSchemaOrg))
	assert.Equal(t, "fake", db.Model().ID)
	assert.Equal(t, 64, db.Model().Dims)
	assert.Equal(t, embedding.DocumentFormat, db.Meta(MetaDocumentFormat))
	assert.Equal(t, schemaorg.Licence, db.Meta(MetaLicence))
	assert.Equal(t, "21", db.Meta(MetaTerms))
}

func TestBuildRefusesExistingFile(t *testing.T) {
	path := buildMini(t, nil)
	err := Build(context.Background(), path, miniVocab(t), nil, BuildInfo{})
	require.ErrorContains(t, err, "file exists")
}

func TestKeywordSearch(t *testing.T) {
	db := openMini(t, Options{})
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "billing address", Limit: 3, Mode: core.ModeKeyword})
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode)
	require.NotEmpty(t, res.Hits)
	assert.Equal(t, "schema:billingAddress", res.Hits[0].ID, "camel-case labels match split words")
	assert.Equal(t, []string{"exact", "keyword"}, res.Hits[0].Signals)
	assert.Equal(t, "property", res.Hits[0].Kind)
}

func TestKeywordSearchIgnoresFTSSyntaxAndSuperseded(t *testing.T) {
	db := openMini(t, Options{})
	res, err := db.Search(context.Background(), core.SearchQuery{Text: `payment" OR due*`, Limit: 10, Mode: core.ModeKeyword, Pending: true})
	require.NoError(t, err)
	assert.Contains(t, ids(res.Hits), "schema:paymentDueDate")
	assert.NotContains(t, ids(res.Hits), "schema:paymentDue", "superseded terms are not search results")
}

// Pending terms are left out unless asked for; an exact label that is
// pending says so.
func TestSearchLeavesOutPendingTerms(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	for _, mode := range []string{core.ModeKeyword, core.ModeHybrid, core.ModeSemantic} {
		res, err := db.Search(context.Background(), core.SearchQuery{Text: "payment due date", Limit: 20, Mode: mode})
		require.NoError(t, err, mode)
		assert.NotContains(t, ids(res.Hits), "schema:paymentDueDate", mode)
		require.Len(t, res.Problems, 1, mode)
		assert.Equal(t, "search.pending_hidden", res.Problems[0].Code)
		assert.Contains(t, res.Problems[0].Message, "1 pending term ", mode)
		assert.Contains(t, res.Problems[0].Hint, "--pending")
		res, err = db.Search(context.Background(), core.SearchQuery{Text: "payment due date", Limit: 20, Mode: mode, Pending: true})
		require.NoError(t, err, mode)
		require.NotEmpty(t, res.Hits, mode)
		assert.Equal(t, "schema:paymentDueDate", res.Hits[0].ID, mode)
		assert.Equal(t, "pending", res.Hits[0].Section)
		assert.Empty(t, res.Problems, mode)
	}
}

// Scope and branch filter before the limit, in both searches.
func TestSearchScopeAndBranch(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	for _, mode := range []string{core.ModeKeyword, core.ModeHybrid, core.ModeSemantic} {
		res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 20, Mode: mode, Scope: core.ScopeProperty})
		require.NoError(t, err, mode)
		require.NotEmpty(t, res.Hits, mode)
		for _, h := range res.Hits {
			assert.Equal(t, "property", h.Kind, "%s: %s", mode, h.ID)
		}
		res, err = db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 20, Mode: mode, Scope: core.ScopeType})
		require.NoError(t, err, mode)
		for _, h := range res.Hits {
			assert.Contains(t, []string{"type", "enumeration", "datatype"}, h.Kind, "%s: %s", mode, h.ID)
		}
		res, err = db.Search(context.Background(), core.SearchQuery{Text: "order status", Limit: 20, Mode: mode, Sub: "schema:Enumeration"})
		require.NoError(t, err, mode)
		require.NotEmpty(t, res.Hits, mode)
		for _, h := range res.Hits {
			assert.NotContains(t, []string{"schema:Order", "schema:Thing"}, h.ID, mode)
		}
	}
	_, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 5, Mode: core.ModeKeyword, Sub: "schema:Nope"})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

// Each hit carries both searches' ranks, its parent and section, the words
// the keyword query matched and its closest sentence.
func TestSearchExplainsHits(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "orders placed by a customer", Limit: 5, Mode: core.ModeHybrid})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	assert.GreaterOrEqual(t, res.Total, len(res.Hits))
	assert.Equal(t, "0.test", res.Version)
	for _, h := range res.Hits {
		assert.Equal(t, h.KeywordRank > 0, len(h.MatchedTerms) > 0, h.ID)
		assert.Equal(t, slices.Contains(h.Signals, "keyword"), h.KeywordRank > 0, h.ID)
		assert.Equal(t, slices.Contains(h.Signals, "semantic"), h.SemanticRank > 0, h.ID)
		assert.NotNil(t, h.MatchedTerms, h.ID)
		assert.NotEmpty(t, h.Section, h.ID)
	}
	order := res.Hits[slices.IndexFunc(res.Hits, func(h core.SchemaHit) bool { return h.ID == "schema:Order" })]
	assert.Equal(t, "Intangible", order.Parent)
	assert.Contains(t, order.MatchedTerms, "order", "the stemmer matched orders")
	assert.NotEmpty(t, order.ClosestSentence)
	assert.NotContains(t, order.ClosestSentence, "\x02")

	why, err := db.Search(context.Background(), core.SearchQuery{Text: "orders placed by a customer", Limit: 5, Mode: core.ModeHybrid, Why: true})
	require.NoError(t, err)
	for _, h := range why.Hits {
		assert.NotEmpty(t, h.ClosestSentence, h.ID)
	}

	kw, err := db.Search(context.Background(), core.SearchQuery{Text: "billing address", Limit: 3, Mode: core.ModeKeyword})
	require.NoError(t, err)
	assert.Equal(t, 1, kw.Hits[0].KeywordRank)
	assert.Equal(t, 0, kw.Hits[0].SemanticRank)
	assert.Equal(t, []string{"billing", "address"}, kw.Hits[0].MatchedTerms[:2])
}

func TestSentences(t *testing.T) {
	assert.Equal(t, []string{"One thing.", "Another thing, e.g. this.", "3 more."},
		sentences("One thing.  Another thing, e.g. this. 3 more."))
	assert.Equal(t, []string{"A \x02match\x03.", "\x02Next\x03 one."},
		sentences("A \x02match\x03. \x02Next\x03 one."))
	assert.Equal(t, []string{"Para one", "Para two."}, sentences("Para one\n\nPara two."))
	assert.Empty(t, sentences(""))
}

func TestHybridFusesBothSignals(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "orders placed by a customer", Limit: 5, Mode: core.ModeHybrid})
	require.NoError(t, err)
	assert.Equal(t, core.ModeHybrid, res.Mode)
	assert.Empty(t, res.Problems)
	require.NotEmpty(t, res.Hits)
	assert.ElementsMatch(t, []string{"keyword", "semantic"}, res.Hits[0].Signals)
	for i, h := range res.Hits {
		assert.NotEmpty(t, h.Signals, "hit %d (%s) carries its signals", i, h.ID)
		assert.Subset(t, []string{"keyword", "semantic"}, h.Signals, "hit %d (%s)", i, h.ID)
		if i > 0 {
			assert.GreaterOrEqual(t, res.Hits[i-1].Score, h.Score)
		}
	}
}

func TestHybridFallsBackToKeyword(t *testing.T) {
	cases := map[string]struct {
		opts Options
		code string
	}{
		"no provider":    {Options{}, "search.semantic_disabled"},
		"model mismatch": {Options{Embedder: fakeEmbedder(embeddingtest.Fake{ModelID: "other"})}, "search.semantic_disabled"},
		"not installed": {Options{Embedder: func(context.Context, embedding.Model) (embedding.Embedder, error) {
			return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable", "model not installed", "domainforge embed pull")
		}}, "search.semantic_disabled"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := openMini(t, tc.opts)
			res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 5, Mode: core.ModeHybrid})
			require.NoError(t, err)
			assert.Equal(t, core.ModeKeyword, res.Mode)
			require.Len(t, res.Problems, 1)
			assert.Equal(t, tc.code, res.Problems[0].Code)
			assert.Equal(t, contract.SeverityWarning, res.Problems[0].Severity)
			assert.NotEmpty(t, res.Hits)
		})
	}
}

func TestSemanticModeFailsWithoutModel(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{ModelID: "other"})})
	_, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 5, Mode: core.ModeSemantic})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	assert.Equal(t, "embed.model_mismatch", contract.ProblemsOf(err)[0].Code)
}

func TestKeywordOnlyDatabase(t *testing.T) {
	db, err := Open(buildMini(t, nil), Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	assert.Equal(t, 0, db.Model().Dims)
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 5, Mode: core.ModeHybrid})
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode)
}

func TestShowType(t *testing.T) {
	db := openMini(t, Options{})
	term, err := db.Show(context.Background(), "schema:Order")
	require.NoError(t, err)
	assert.Equal(t, "type", term.Kind)
	assert.Contains(t, term.Description, "represented by an Offer")
	assert.Equal(t, []core.TermRef{{ID: "schema:Intangible", Kind: "type", Label: "Intangible"}}, term.Parents)
	var props []string
	for _, p := range term.Properties {
		props = append(props, p.ID)
	}
	assert.Equal(t, []string{"schema:billingAddress", "schema:customer", "schema:orderedItem", "schema:orderStatus", "schema:paymentDueDate"}, props,
		"own properties, superseded ones excluded, sorted by label")
	assert.Equal(t, []string{"schema:Offer", "schema:OrderItem"}, term.Properties[2].Range)
	assert.Empty(t, term.Inherited, "Intangible and Thing define no properties in the fixture")
	assert.Empty(t, term.Members)
}

func TestShowEnumerationAndProperty(t *testing.T) {
	db := openMini(t, Options{})
	enum, err := db.Show(context.Background(), "schema:OrderStatus")
	require.NoError(t, err)
	assert.Equal(t, "enumeration", enum.Kind)
	require.Len(t, enum.Members, 2)
	assert.Equal(t, "schema:OrderCancelled", enum.Members[0].ID)

	prop, err := db.Show(context.Background(), "schema:paymentDue")
	require.NoError(t, err)
	assert.Equal(t, "schema:paymentDueDate", prop.SupersededBy)
	assert.Len(t, prop.Domain, 2)
	assert.Equal(t, "schema:Text", prop.Range[0].ID)
}

func TestShowNotFound(t *testing.T) {
	db := openMini(t, Options{})
	_, err := db.Show(context.Background(), "schema:Nope")
	require.Error(t, err)
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
	assert.Equal(t, "schema.not_found", contract.ProblemsOf(err)[0].Code)
}

func TestTree(t *testing.T) {
	db := openMini(t, Options{})
	tree, err := db.Tree(context.Background(), core.TreeQuery{ID: "schema:OrderStatus", Depth: 1})
	require.NoError(t, err)
	require.Len(t, tree.Ancestors, 1)
	var path []string
	for _, r := range tree.Ancestors[0] {
		path = append(path, r.ID)
	}
	assert.Equal(t, []string{"schema:Thing", "schema:Intangible", "schema:Enumeration", "schema:StatusEnumeration"}, path)
	require.Len(t, tree.Descendants, 2)
	assert.Equal(t, core.Descendant{
		TermRef: core.TermRef{ID: "schema:OrderCancelled", Kind: "member", Label: "OrderCancelled"},
		Parent:  "schema:OrderStatus", Depth: 1,
	}, tree.Descendants[0])

	deep, err := db.Tree(context.Background(), core.TreeQuery{ID: "schema:Intangible", Depth: 3})
	require.NoError(t, err)
	assert.Equal(t, []string{"schema:Thing"}, []string{deep.Ancestors[0][0].ID})
	var got []string
	for _, d := range deep.Descendants {
		if d.Depth == 3 {
			got = append(got, d.ID)
		}
	}
	assert.Equal(t, []string{"schema:OrderStatus"}, got, "Intangible > Enumeration > StatusEnumeration > OrderStatus")
}

func TestSplitWords(t *testing.T) {
	assert.Equal(t, "ordered Item", SplitWords("orderedItem"))
	assert.Equal(t, "Geo JSON Shape", SplitWords("GeoJSONShape"))
	assert.Equal(t, "Order", SplitWords("Order"))
}

// A model pulled mid-session is used by the next search.
func TestEmbedderRetriedAfterFailure(t *testing.T) {
	calls := 0
	db := openMini(t, Options{Embedder: func(context.Context, embedding.Model) (embedding.Embedder, error) {
		calls++
		if calls == 1 {
			return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable", "not installed", "domainforge embed pull")
		}
		return embeddingtest.Fake{}, nil
	}})
	q := core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid}
	res, err := db.Search(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode)
	res, err = db.Search(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, core.ModeHybrid, res.Mode)
	_, err = db.Search(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "a working embedder is cached")
}

func TestPromptFormatMismatchDisablesSemantic(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	db.meta[MetaQueryFormat] = "query: {query}"
	_, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeSemantic})
	require.Error(t, err)
	assert.Equal(t, "embed.model_mismatch", contract.ProblemsOf(err)[0].Code)
}

func TestExactLabelIsPinnedFirst(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	for _, mode := range []string{core.ModeHybrid, core.ModeKeyword, core.ModeSemantic} {
		res, err := db.Search(context.Background(), core.SearchQuery{Text: "postal  ADDRESS", Limit: 3, Mode: mode})
		require.NoError(t, err)
		require.NotEmpty(t, res.Hits)
		assert.Equal(t, "schema:PostalAddress", res.Hits[0].ID, mode)
		assert.Equal(t, "exact", res.Hits[0].Signals[0], mode)
		assert.InDelta(t, 1.0, res.Hits[0].Score, 1e-9)
		assert.LessOrEqual(t, len(res.Hits), 3)
		assert.Equal(t, 1, countID(res.Hits, "schema:PostalAddress"), "not listed twice")
	}
}

func countID(hits []core.SchemaHit, id string) int {
	n := 0
	for _, h := range hits {
		if h.ID == id {
			n++
		}
	}
	return n
}

// flaky is embeddingtest.Fake that fails on demand, or answers with another model's
// vectors (each reversed).
type flaky struct {
	embeddingtest.Fake
	fail, other bool
}

func (f *flaky) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if f.fail {
		return nil, errors.New("connection refused")
	}
	vecs, err := f.Fake.Embed(ctx, texts)
	if f.other {
		for _, v := range vecs {
			slices.Reverse(v)
		}
	}
	return vecs, err
}

func (f *flaky) Close() error { return nil }

// A server that fails is checked again when it comes back: it may have been
// restarted with another model.
func TestEmbedderRecheckedAfterFailure(t *testing.T) {
	f := &flaky{}
	calls := 0
	db := openMini(t, Options{Embedder: func(context.Context, embedding.Model) (embedding.Embedder, error) {
		calls++
		return f, nil
	}})
	q := core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid}
	res, err := db.Search(context.Background(), q)
	require.NoError(t, err)
	require.Equal(t, core.ModeHybrid, res.Mode)

	f.fail = true
	_, err = db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeSemantic})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err), "a server failure is exit 4, not 70")

	f.fail, f.other = false, true
	res, err = db.Search(context.Background(), q)
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode, "the restarted server serves another model")
	assert.Equal(t, 2, calls, "the failure dropped the cached embedder, so it was checked again")
}

// A failed server check is reused for a while instead of costing a timeout
// on every search.
func TestFailedServerCheckIsReused(t *testing.T) {
	calls := 0
	db := openMini(t, Options{Embedder: func(context.Context, embedding.Model) (embedding.Embedder, error) {
		calls++
		return &flaky{other: true}, nil
	}})
	for range 3 {
		res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid})
		require.NoError(t, err)
		assert.Equal(t, core.ModeKeyword, res.Mode)
		assert.Equal(t, "search.semantic_disabled", res.Problems[0].Code)
	}
	assert.Equal(t, 1, calls)
}

// MatchProperties lists a type's own and inherited properties and, with a
// working embedder, scores texts against their stored vectors.
func TestMatchProperties(t *testing.T) {
	ctx := context.Background()
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	m, err := db.MatchProperties(ctx, core.PropertyQuery{Type: "schema:Order", Texts: []string{"status of the order", "billing address"}})
	require.NoError(t, err)
	assert.Equal(t, "Order", m.Type.Label)
	var ids []string
	for _, p := range m.Properties {
		ids = append(ids, p.ID)
		assert.Equal(t, "schema:Order", p.From)
	}
	assert.Contains(t, ids, "schema:orderStatus")
	assert.Contains(t, ids, "schema:billingAddress")
	assert.Empty(t, m.Problems)
	require.Len(t, m.Similarity, 2)
	best := func(row []float64) string {
		bi := 0
		for i, v := range row {
			if v > row[bi] {
				bi = i
			}
		}
		return m.Properties[bi].ID
	}
	assert.Equal(t, "schema:orderStatus", best(m.Similarity[0]))
	assert.Equal(t, "schema:billingAddress", best(m.Similarity[1]))

	// Without vectors the properties still come back, with a warning.
	kw, err := Open(buildMini(t, nil), Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	require.NoError(t, err)
	t.Cleanup(func() { _ = kw.Close() })
	m, err = kw.MatchProperties(ctx, core.PropertyQuery{Type: "schema:Order", Texts: []string{"status"}})
	require.NoError(t, err)
	assert.NotEmpty(t, m.Properties)
	assert.Nil(t, m.Similarity)
	require.Len(t, m.Problems, 1)
	assert.Equal(t, "search.semantic_disabled", m.Problems[0].Code)

	_, err = db.MatchProperties(ctx, core.PropertyQuery{Type: "schema:Nope"})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))

	set, err := db.Lookup(ctx, []string{"schema:Order", "schema:orderStatus", "schema:Nope"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"schema:Order": "type", "schema:orderStatus": "property"}, set.Kinds)
}

// A pending term that would rank in the top results but is left out is
// counted, also when the query is not its exact label.
func TestSearchCountsHiddenPendingTerms(t *testing.T) {
	db := openMini(t, Options{Embedder: fakeEmbedder(embeddingtest.Fake{})})
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "when payment is due", Limit: 10, Mode: core.ModeHybrid})
	require.NoError(t, err)
	require.Len(t, res.Problems, 1)
	assert.Equal(t, "search.pending_hidden", res.Problems[0].Code)
	assert.Equal(t, contract.SeverityInfo, res.Problems[0].Severity)
	res, err = db.Search(context.Background(), core.SearchQuery{Text: "billing address", Limit: 3, Mode: core.ModeKeyword})
	require.NoError(t, err)
	assert.Empty(t, res.Problems, "nothing pending ranks for it")
}
