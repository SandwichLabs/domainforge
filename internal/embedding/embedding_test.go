package embedding

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
