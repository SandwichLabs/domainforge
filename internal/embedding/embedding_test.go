package embedding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormats(t *testing.T) {
	assert.Equal(t, "task: search result | query: customer order", Query("customer order"))
	assert.Equal(t, "title: Order | text: A receipt.", Document("Order", "A receipt."))
}

func TestNormalizeAndDot(t *testing.T) {
	v := []float32{3, 4}
	Normalize(v)
	assert.InDelta(t, 1.0, Dot(v, v), 1e-6)
	z := []float32{0, 0}
	Normalize(z)
	assert.Equal(t, []float32{0, 0}, z)
}

func TestFakeIsDeterministicAndSimilar(t *testing.T) {
	f := Fake{}
	vs, err := f.Embed(context.Background(), []string{
		Query("customer orders"), Document("Order", "a customer order"), Document("Person", "a human being"),
	})
	require.NoError(t, err)
	again, err := f.Embed(context.Background(), []string{Query("customer orders")})
	require.NoError(t, err)
	assert.Equal(t, vs[0], again[0])
	assert.Greater(t, Dot(vs[0], vs[1]), Dot(vs[0], vs[2]))
	assert.Equal(t, 64, f.Model().Dims)
}
