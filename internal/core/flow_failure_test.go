package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

func TestFailureIndex(t *testing.T) {
	fs := []*model.Failure{{When: "The order has no lines"}, {When: "Second"}, {When: "\u00852"}, {When: " padded "}, {When: "7"}}
	for ref, want := range map[string]int{
		"The order has no lines":   0,
		"  The order has no lines": 0, // trimmed
		"\u00852":                  2, // exact: never trimmed into an index
		"2":                        2, // the trimmed when "\u00852" is 2: named, not an index
		" 2":                       2,
		"3":                        2, // no when is 3 either way: the third
		"+2":                       -1,
		"-1":                       -1,
		"padded":                   3,
		" padded ":                 3,
		"7":                        4, // a when that is a number wins over the position
		"5":                        4,
		"6":                        -1,
		"":                         -1,
		"99999999999999999999":     -1,
	} {
		assert.Equal(t, want, failureIndex(fs, ref), "%q", ref)
	}
}

// A failure whose when has white space around it (U+0085 is space to Go,
// not to JS) is removed by its text, never read as the index its trimmed
// text spells: the bomb the browser found.
func TestFlowFailureRm_NeverAnIndexForANamedFailure(t *testing.T) {
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	path := filepath.Join(dir, "contexts", "ordering", "flows", "place-order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	src := strings.Replace(string(b), "        compensation: Keep the order in Draft\n",
		"        compensation: Keep the order in Draft\n      - when: Second\n      - when: \"\\u00852\"\n", 1)
	require.NotEqual(t, string(b), src)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))

	// validate warns about the when with space around it.
	res, err := Validate().Run(ctx, d, ValidateIn{})
	require.NoError(t, err)
	found := false
	for _, p := range res.Problems {
		if p.Code == model.CodeFlowFailureSpace {
			found = true
			assert.Equal(t, "failures/2/when", p.Field)
		}
	}
	assert.True(t, found, "flow.failure_space")

	_, err = FlowFailureRm().Run(ctx, d, FlowFailureRmIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "\u00852", Yes: true})
	require.NoError(t, err)
	p, err := model.Load(os.DirFS(dir))
	require.NoError(t, err)
	var whens []string
	for _, f := range p.Contexts[0].Flows {
		for _, s := range f.Steps {
			if s.Command == "PlaceOrder" {
				for _, fl := range s.Failures {
					whens = append(whens, fl.When)
				}
			}
		}
	}
	assert.Equal(t, []string{"The order has no lines", "Second"}, whens, "the named failure went, not the second")
}
