package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func TestFindCase(t *testing.T) {
	t.Parallel()
	ts := []*model.RuleTest{{Name: "foo "}, {Name: "foo"}, {Name: " bar"}, {}, {Name: "7"}, {Name: "\u00852"}}
	for ref, want := range map[string]int{
		"foo ": 0, // exact: never trimmed into its sibling
		"foo":  1,
		" foo": 1, // no exact match: the name that is foo trimmed exactly, before a name foo only once trimmed
		"bar":  2, // the trimmed name
		" bar": 2,
		"4":    3, // no name is 4 either way: the fourth
		"7":    4, // a name that is a number wins over the position
		"5":    4,
		"2":    5, // the trimmed name "\u00852" is 2: named, not an index
		"8":    -1,
		"":     -1,
	} {
		assert.Equal(t, want, caseIndex(ts, ref), "%q", ref)
	}
}

// casesDeps is the checkout example with R-002's cases preceded by two
// written by hand: "foo " (space after) and "foo".
func casesDeps(t *testing.T) (string, Deps) {
	t.Helper()
	dir, d := checkoutDeps(t, nil)
	path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	src := strings.Replace(string(b), "    tests:\n      - name: one currency\n",
		"    tests:\n      - name: \"foo \"\n        expect: pass\n        payload: {lines: []}\n      - name: foo\n        expect: pass\n        payload: {lines: []}\n      - name: one currency\n", 1)
	require.NotEqual(t, string(b), src)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
	return dir, d
}

func caseNames(t *testing.T, dir, id string) []string {
	t.Helper()
	p, err := model.Load(os.DirFS(dir))
	require.NoError(t, err)
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if r.ID == id {
					var out []string
					for _, tc := range r.Tests {
						out = append(out, tc.Name)
					}
					return out
				}
			}
		}
	}
	t.Fatalf("no rule %s", id)
	return nil
}

// A case named "foo " is the one rule case rm "foo " removes, never its
// sibling "foo"; validate warns about the name with space around it.
func TestRuleCase_SpaceAroundANameNeverHitsASibling(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := casesDeps(t)
	res, err := Validate().Run(ctx, d, ValidateIn{})
	require.NoError(t, err)
	n := 0
	for _, p := range res.Problems {
		if p.Code == model.CodeCaseNameSpace {
			n++
			assert.Contains(t, p.Message, `"foo "`)
		}
	}
	assert.Equal(t, 1, n, "rule.case_space")

	_, err = RuleCaseRm().Run(ctx, d, RuleCaseRmIn{Rule: "R-002", Case: "foo ", Yes: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"foo", "one currency", "mixed currencies"}, caseNames(t, dir, "R-002"))
}

// rule case edit --name refuses a name another case of the rule has (or
// has with space around it), as rule case add does.
func TestRuleCaseEdit_RefusesASiblingsName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := casesDeps(t)
	for _, name := range []string{"mixed currencies", "foo", " foo "} {
		_, err := RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "one currency", Name: &name})
		var ce *contract.Error
		require.True(t, errors.As(err, &ce), "%q: %v", name, err)
		assert.Equal(t, model.CodeExists, ce.Problems[0].Code, name)
	}
	assert.Equal(t, []string{"foo ", "foo", "one currency", "mixed currencies"}, caseNames(t, dir, "R-002"), "nothing written")
	// Its own name (trimmed) is no sibling's.
	same := "foo"
	_, err := RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "foo ", Name: &same})
	var ce *contract.Error
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, model.CodeExists, ce.Problems[0].Code, "foo is the sibling's name")
	other := "single currency"
	_, err = RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "one currency", Name: &other})
	require.NoError(t, err)
	// add refuses a name a case has with space around it.
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Expect: "pass", Name: "foo"})
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, model.CodeExists, ce.Problems[0].Code)
}
