package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

func TestTermID(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Order":                     "schema:Order",
		"schema:Order":              "schema:Order",
		" https://schema.org/Order": "schema:Order",
		"http://schema.org/Order":   "schema:Order",
	} {
		got, err := TermID(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, bad := range []string{"", "schema:", "two words", "a/b", "foaf:Person"} {
		_, err := TermID(bad)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), bad)
	}
}

type treeRecorder struct {
	SchemaDB
	got TreeQuery
}

func (r *treeRecorder) Tree(_ context.Context, q TreeQuery) (SchemaTreeOut, error) {
	r.got = q
	return SchemaTreeOut{Term: TermRef{ID: q.ID}}, nil
}

func TestSchemaTreeDepth(t *testing.T) {
	t.Parallel()
	r := &treeRecorder{}
	res, err := SchemaTree().Run(context.Background(), Deps{Schema: r}, SchemaTreeIn{ID: "Order"})
	require.NoError(t, err)
	assert.Equal(t, TreeQuery{ID: "schema:Order", Depth: 1}, r.got)
	assert.Equal(t, []string{"domainforge schema show schema:Order"}, res.Next)

	for _, d := range []int{-1, 6} {
		_, err := SchemaTree().Run(context.Background(), Deps{Schema: r}, SchemaTreeIn{ID: "Order", Depth: d})
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), d)
	}
}

type showStub struct {
	SchemaDB
	term SchemaTerm
}

func (s showStub) Show(context.Context, string) (SchemaTerm, error) { return s.term, nil }

func TestSchemaShowSuggestsReplacement(t *testing.T) {
	t.Parallel()
	stub := showStub{term: SchemaTerm{TermRef: TermRef{ID: "schema:paymentDue"}, SupersededBy: "schema:paymentDueDate"}}
	res, err := SchemaShow().Run(context.Background(), Deps{Schema: stub}, SchemaShowIn{ID: "paymentDue"})
	require.NoError(t, err)
	assert.Equal(t, []string{"domainforge schema show schema:paymentDueDate", "domainforge schema tree schema:paymentDue"}, res.Next)
}

func TestAssetOpsWithoutAssetsAreUnavailable(t *testing.T) {
	t.Parallel()
	_, err := DBStatus().Run(context.Background(), Deps{}, EmptyIn{})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	assert.Equal(t, "assets.unavailable", contract.ProblemsOf(err)[0].Code)
	_, err = EmbedPull().Run(context.Background(), Deps{}, EmptyIn{})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}
