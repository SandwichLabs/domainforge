package gen

import (
	"go/format"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Go the eval target emits (bundle.go, the runtime and the test) is
// what gofmt would write: the generator aligns its const blocks by hand
// (it does not import go/format).
func TestEval_GoOutputIsGofmtClean(t *testing.T) {
	t.Parallel()
	names := projectFrom(t, `
contexts:
  - name: Ev
    objects:
      - name: Check
        kind: aggregate
        fields: [{name: q, type: integer}]
        rules:
          - {id: Result, expression: "q > 0"}
          - {id: R-1, expression: "q > 1"}
          - {id: "R 1", expression: "q > 3"}
          - {id: LongerRuleIdentifier, expression: "q > 4"}
  - name: E
    objects:
      - name: vCheck
        kind: value_object
        fields: [{name: q, type: integer}]
`)
	fixtures := append(evalFixtures(t),
		evalFixture{"names", names},
		evalFixture{"flows", evalFlowsFixture(t)},
		evalFixture{"checkout", loadExample(t)})
	goFiles := 0
	bundles := 0
	for _, fx := range fixtures {
		evalOn(fx.p, map[string]string{"languages": "go"})
		for path, data := range evalFiles(generate(t, fx.p, nil)) {
			if !strings.HasSuffix(path, ".go") {
				continue
			}
			goFiles++
			if strings.HasSuffix(path, "/bundle.go") {
				bundles++
			}
			got, err := format.Source(data)
			require.NoError(t, err, "%s: %s", fx.name, path)
			assert.Equal(t, string(data), string(got), "%s: %s is not gofmt-clean", fx.name, path)
		}
	}
	assert.GreaterOrEqual(t, bundles, len(fixtures))
	assert.Greater(t, goFiles, bundles)
}
