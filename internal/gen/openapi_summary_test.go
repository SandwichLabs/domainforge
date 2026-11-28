package gen

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
)

// An event operation's summary is its command in words, whatever case the
// command is written in (docs/generation.md, The OpenAPI mapping): never
// "HandOut an order"; the path and operationId keep the command.
func TestOpenAPI_CommandSummaryInWords(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"cancel", "Cancel"}, {"handOut", "Hand out"}, {"HandOut", "Hand out"}, {"hand_out", "Hand out"},
		{"placeHTTPOrder", "Place http order"}, {"refund2Card", "Refund2 card"},
	} {
		assert.Equal(t, c.want, commandWords(c.in), c.in)
	}
	p := loadExample(t)
	commands := map[string]string{"pay": "takePayment", "ship": "ShipOut", "deliver": "hand_over"}
	for _, ctx := range p.Contexts {
		for _, o := range ctx.Objects {
			for _, m := range o.Machines {
				for _, tr := range m.Transitions {
					if c, ok := commands[tr.Command]; ok {
						tr.Command = c
					}
				}
			}
		}
	}
	out := generate(t, p, nil)
	var doc string
	for _, f := range out.Files {
		if f.Path == "gen/openapi.yaml" {
			doc = string(f.Data)
		}
	}
	require.NotEmpty(t, doc)
	var lines []string
	re := regexp.MustCompile(`^\s+(summary|operationId): .*$|^  /\S+:$`)
	for _, l := range strings.Split(doc, "\n") {
		if re.MatchString(l) {
			lines = append(lines, l)
		}
	}
	goldentest.File(t, filepath.Join("testdata", "openapi_summaries.golden"), strings.Join(lines, "\n")+"\n", "go test ./internal/gen -update")
}
