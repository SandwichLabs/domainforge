package embeddingtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/embedding"
)

func TestFakeIsDeterministicAndSimilar(t *testing.T) {
	f := Fake{}
	vs, err := f.Embed(context.Background(), []string{
		embedding.Query("customer orders"), embedding.Document("Order", "a customer order"), embedding.Document("Person", "a human being"),
	})
	require.NoError(t, err)
	again, err := f.Embed(context.Background(), []string{embedding.Query("customer orders")})
	require.NoError(t, err)
	assert.Equal(t, vs[0], again[0])
	assert.Greater(t, embedding.Dot(vs[0], vs[1]), embedding.Dot(vs[0], vs[2]))
	assert.Equal(t, 64, f.Model().Dims)
}
