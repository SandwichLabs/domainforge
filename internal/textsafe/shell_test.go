package textsafe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ShellQuote is the one quoter (cliform's FuzzSplit_InvertsLine proves its
// words split back through the command bar's tokenizer).
func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"Checkout": "Checkout", "Ordering.Order": "Ordering.Order", "R-001": "R-001",
		"flow:Ordering.Checkout": "flow:Ordering.Checkout", "a/b": "a/b", "total=": "total=",
		"a,b@c+d%e": "a,b@c+d%e",
		"":          "''", "My Shop": "'My Shop'", "it's": `'it'\''s'`, "a#b": "'a#b'",
		"=cmd": "'=cmd'", "Order#m/a": "'Order#m/a'", "$HOME": "'$HOME'", "a*": "'a*'",
		"é": "'é'", "a\nb": "'a\nb'",
	} {
		assert.Equal(t, want, ShellQuote(in), "%q", in)
	}
}
