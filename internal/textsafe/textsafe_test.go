package textsafe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOneLineAndClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain":            "plain",
		"a\nb\r\nc":        "a\\nb\\nc",
		"tab\there":        "tab here",
		"esc\x1b[31mred":   "esc[31mred",
		"bidi\u202eevil":   "bidi\\u202eevil",
		"zero\u200bwidth":  "zero\\u200bwidth",
		"line\u2028sep":    "line\\u2028sep",
		"c1\u0085control":  "c1control",
		"soft\u00adhyphen": "soft\\u00adhyphen",
	} {
		assert.Equal(t, want, OneLine(in), in)
	}
	assert.Equal(t, "a\nb\n    c\\u202e", Clean("a\r\nb\n\tc\u202e"))
	assert.Equal(t, "keep", Clean("keep"))
}

// vectors is testdata/vectors.json: the escapes web/dom.js must match
// (internal/playground's TestBrowser_EscapeVectors runs the same file in
// the page).
type vectors struct {
	Cases []struct {
		Name    string  `json:"name"`
		In      string  `json:"in"`
		OneLine string  `json:"oneLine"`
		Clean   *string `json:"clean"`
	} `json:"cases"`
}

func TestVectors(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "vectors.json"))
	require.NoError(t, err)
	var v vectors
	require.NoError(t, json.Unmarshal(b, &v))
	require.NotEmpty(t, v.Cases)
	for _, c := range v.Cases {
		assert.Equal(t, c.OneLine, OneLine(c.In), c.Name)
		if c.Clean != nil {
			assert.Equal(t, *c.Clean, Clean(c.In), c.Name)
		}
	}
}
