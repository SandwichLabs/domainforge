//go:build !js

package filesapi

import (
	"testing"

	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
)

// FuzzShown: a path the files API's messages repeat is printable UTF-8
// within its cap, however hostile the path.
func FuzzShown(f *testing.F) {
	for _, s := range textsafetest.Seeds() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		textsafetest.CheckEcho(t, p, shown(p), 4*maxShown+5)
	})
}
