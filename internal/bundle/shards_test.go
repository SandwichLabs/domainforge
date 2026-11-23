package bundle

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The zip export and import carry a sharded glossary and requirements.
func TestInLayout_Shards(t *testing.T) {
	for _, p := range []string{"glossary/ordering.yaml", "requirements/ch-13-72.yaml"} {
		assert.True(t, InLayout(p), p)
	}
	for _, p := range []string{"glossary/notes.md", "glossary/Bad.yaml", "requirements/sub/x.yaml"} {
		assert.False(t, InLayout(p), p)
	}
}
