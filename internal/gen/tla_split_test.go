package gen

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// splitsOf generates a rules module of six integer fields a..f with the
// rules (ID, expression) and returns its Splits, and its rules module
// text (which the advice must not change).
func splitsOf(t *testing.T, rules ...[2]string) ([]TLASplit, string) {
	t.Helper()
	var b strings.Builder
	b.WriteString(`
contexts:
  - name: C
    objects:
      - name: T
        kind: aggregate
        fields:
`)
	for _, f := range []string{"a", "b", "c", "d", "e", "f"} {
		b.WriteString("          - {name: " + f + ", type: integer, required: true}\n")
	}
	b.WriteString("        rules:\n")
	for _, r := range rules {
		b.WriteString("          - {id: " + r[0] + ", expression: \"" + r[1] + "\"}\n")
	}
	p := projectFrom(t, b.String())
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	out, err := Generate(p, cfgs)
	require.NoError(t, err)
	for _, f := range out.Files {
		if f.TLA != nil && strings.HasSuffix(f.Path, "C_T_rules.tla") {
			return f.TLA.Splits, string(f.Data)
		}
	}
	t.Fatal("no rules module")
	return nil, ""
}

func TestTLA_SplitAdvice(t *testing.T) {
	t.Parallel()
	issue := [2]string{"R-1", "a == b + 1 && c == d * 2 && e == f - 1"}
	tests := []struct {
		name  string
		rules [][2]string
		want  []TLASplit
	}{
		{"the issue's rule", [][2]string{issue}, []TLASplit{{"R-1", 3}}},
		{"nested && in the spine counts", [][2]string{{"R-1", "(a > 1 && b > 1) && (c > 1 && (d > 1 || e > 1))"}}, []TLASplit{{"R-1", 4}}},
		{"conjuncts sharing a field still split from the rest", [][2]string{{"R-1", "a == b && b == c && d > 0"}}, []TLASplit{{"R-1", 3}}},
		{"all conjuncts joined", [][2]string{{"R-1", "a == b && b == c && c == a"}}, nil},
		{"no &&", [][2]string{{"R-1", "a == 1 || b == 2"}}, nil},
		{"one conjunct and a constant", [][2]string{{"R-1", "a > 1 && true"}}, nil},
		{"a rule bridging the fields", [][2]string{issue, {"R-2", "a == c && c == e"}}, nil},
		{"another rule bridging only some", [][2]string{issue, {"R-2", "a == c"}}, []TLASplit{{"R-1", 3}}},
		{"a bridge by an || rule", [][2]string{{"R-1", "a > 0 && b > 0"}, {"R-2", "a > 0 || b > 0"}}, nil},
		{"two splittable rules", [][2]string{{"R-1", "a > 0 && b > 0"}, {"R-2", "c > 0 && d > 0 && e > 0"}}, []TLASplit{{"R-1", 2}, {"R-2", 3}}},
		{"a conjunct that reads no field is not counted", [][2]string{{"R-1", "a > 0 && b > 0 && 1 < 2"}}, []TLASplit{{"R-1", 2}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _ := splitsOf(t, tc.rules...)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The advice does not touch the module: the same TLA+ comes out whatever
// the rules' conjuncts are read as.
func TestTLA_SplitAdviceLeavesTheModule(t *testing.T) {
	t.Parallel()
	_, one := splitsOf(t, [2]string{"R-1", "a == b + 1 && c == d * 2 && e == f - 1"})
	assert.Contains(t, one, "R1(")
	assert.NotContains(t, one, "Part_")
}

// Many rules: only the first tlaSplitTried are tried.
func TestTLA_SplitAdviceIsCapped(t *testing.T) {
	t.Parallel()
	o := &model.Object{Name: "T"}
	var atoms [][]tlaAtom
	var parts []*rulesPart
	var ids []string
	for i := range tlaSplitTried + 20 {
		x, y := "x"+strconv.Itoa(i), "y"+strconv.Itoa(i)
		atoms = append(atoms, []tlaAtom{{reads: []tlaPair{{o, x}}, conj: 1}, {reads: []tlaPair{{o, y}}, conj: 2}})
		parts = append(parts, &rulesPart{ops: []int{i}})
		ids = append(ids, "R-"+strconv.Itoa(i))
	}
	got := splitAdvice(o, atoms, ids, parts)
	assert.Len(t, got, tlaSplitTried)
	assert.Equal(t, TLASplit{"R-0", 2}, got[0])
}

// The advice reads the parts as they are after the over-cap fallback: a
// group whose rules bridge each other's fields (R-1's conjuncts a and b,
// R-2 over both) is no advice as one part, and the rule is named once the
// fallback made a part of it alone (splitting it cuts that part).
func TestTLA_SplitAdviceAfterTheFallback(t *testing.T) {
	t.Parallel()
	o := &model.Object{Name: "T"}
	read := func(f string) []tlaPair { return []tlaPair{{o, f}} }
	atoms := [][]tlaAtom{
		{{reads: read("a"), conj: 1}, {reads: read("b"), conj: 2}}, // R-1: a > 0 && b > 0
		{{reads: []tlaPair{{o, "a"}, {o, "b"}}}},                   // R-2: a > b
	}
	ids := []string{"R-1", "R-2"}
	group := []*rulesPart{{ops: []int{0, 1}}}
	assert.Empty(t, splitAdvice(o, atoms, ids, group), "R-2 joins a and b")
	alone := []*rulesPart{{ops: []int{0}}, {ops: []int{1}}}
	assert.Equal(t, []TLASplit{{"R-1", 2}}, splitAdvice(o, atoms, ids, alone), "alone, its part is cut in two")
}
