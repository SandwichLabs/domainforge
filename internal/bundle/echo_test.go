package bundle

import (
	"testing"

	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
)

// FuzzShown: an entry name the zip import's messages repeat is printable
// UTF-8 within its cap, however hostile the name (it used to be cut at
// byte 120, mid-rune).
func FuzzShown(f *testing.F) {
	for _, s := range textsafetest.Seeds() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		textsafetest.CheckEcho(t, name, shown(name), 4*120+5)
	})
}
