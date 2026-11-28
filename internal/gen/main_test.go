package gen

import (
	"os"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
)

// TestMain fails a full run on a golden no test compared (goldentest.Main): the
// directories File writes; the others (docs, tla/checkout, tla/plain) are
// written whole by their tests, which count their entries.
func TestMain(m *testing.M) {
	os.Exit(goldentest.Main(m, "testdata/eval/checkout", "testdata/tla/differential"))
}
