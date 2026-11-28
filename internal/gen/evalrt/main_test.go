package evalrt

import (
	"os"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
)

// TestMain fails a full run on a golden no test compared (goldentest.Main).
func TestMain(m *testing.M) { os.Exit(goldentest.Main(m, "testdata")) }
