package core

import (
	"testing"

	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
)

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
