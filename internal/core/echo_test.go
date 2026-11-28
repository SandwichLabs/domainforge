package core

import (
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
	"github.com/stretchr/testify/assert"
)

// Printable text keeps the shell quoting these messages always had; only
// text over the cap or with something unprintable goes through Echo.
func TestEcho_FlowMessages(t *testing.T) {
	for in, want := range map[string]string{
		"order": "order", "a b": "'a b'", `{"id":1}`: `'{"id":1}'`, `back\slash`: `'back\slash'`,
		"esc\x1b[2J": `"esc\x1b[2J"`, "bad\xc3": `"bad\xc3"`,
		strings.Repeat("é", 50): `"` + strings.Repeat("é", 40) + `…"`,
	} {
		assert.Equal(t, want, echo(in), "%q", in)
	}
}

// FuzzEcho_FlowMessages: what flow simulate's and flow edit's messages
// repeat of user text (echo) is printable UTF-8 within its cap, however
// hostile the text.
func FuzzEcho_FlowMessages(f *testing.F) {
	for _, s := range textsafetest.Seeds() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		textsafetest.CheckEcho(t, s, echo(s), 4*maxEcho+5)
	})
}
