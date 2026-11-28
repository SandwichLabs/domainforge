package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestYAMLEncode_Numbers: the YAML fallback (text output with no renderer
// of its own, and -o yaml) writes whole numbers as integers, never in
// exponent form (db status's bytes read 14274560, not 1.427456e+07), and
// keeps fractions.
func TestYAMLEncode_Numbers(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	require.NoError(t, yamlEncode(&b, map[string]any{
		"bytes":      int64(14274560),
		"big":        int64(1) << 53,
		"similarity": 0.9998371,
		"list":       []any{int64(309855456), 1.5},
		"nested":     map[string]any{"count": 0},
	}))
	assert.Equal(t, "big: 9007199254740992\nbytes: 14274560\nlist:\n  - 309855456\n  - 1.5\nnested:\n  count: 0\nsimilarity: 0.9998371\n", b.String())
}
