package textsafe

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
