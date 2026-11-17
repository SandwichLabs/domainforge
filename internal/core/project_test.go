package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// showOnly is a SchemaDB whose Show knows some terms and fails with err
// otherwise.
type showOnly struct {
	SchemaDB
	known map[string]bool
	err   error
}

func (s showOnly) Show(_ context.Context, id string) (SchemaTerm, error) {
	if s.err != nil {
		return SchemaTerm{}, s.err
	}
	if !s.known[id] {
		return SchemaTerm{}, TermNotFound(id)
	}
	return SchemaTerm{TermRef: TermRef{ID: id}}, nil
}

func TestSchemaLookup(t *testing.T) {
	ctx := context.Background()
	assert.Nil(t, schemaLookup(ctx, Deps{}), "no database seam")

	missing := contract.Fail(contract.ExitUnavailable, "db.unavailable", "not installed", "domainforge db pull")
	assert.Nil(t, schemaLookup(ctx, Deps{Schema: showOnly{err: missing}}), "an unavailable database is a skipped check, not a failure")

	l := schemaLookup(ctx, Deps{Schema: showOnly{known: map[string]bool{"schema:Order": true}}})
	require.NotNil(t, l)
	for id, want := range map[string]bool{"schema:Order": true, "Order": true, "schema:Nope": false, "foaf:Person": false} {
		got, err := l.HasTerm(ctx, id)
		require.NoError(t, err, id)
		assert.Equal(t, want, got, id)
	}
}

func TestInit_NeedsProjectStorage(t *testing.T) {
	_, err := Init().Run(context.Background(), Deps{}, InitIn{Name: "Shop"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

func TestQuote(t *testing.T) {
	assert.Equal(t, "Checkout", quote("Checkout"))
	assert.Equal(t, "'My Shop'", quote("My Shop"))
	assert.Equal(t, `'it'\''s'`, quote("it's"))
}
