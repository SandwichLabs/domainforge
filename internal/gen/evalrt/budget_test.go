package evalrt

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// compiled is src (a node's JSON) compiled.
func compiled(t *testing.T, src string) *enode {
	t.Helper()
	var n Node
	require.NoError(t, json.Unmarshal([]byte(src), &n))
	count := 0
	en, err := compileNode(&n, 0, &count)
	require.NoError(t, err)
	return en
}

func call(fn, ov string, args ...string) string {
	o := ""
	if ov != "" {
		o = `,"ov":["` + ov + `"]`
	}
	return `{"k":"call","fn":"` + fn + `"` + o + `,"args":[` + strings.Join(args, ",") + `]}`
}

func ints(ns ...int) string {
	var parts []string
	for _, n := range ns {
		parts = append(parts, fmt.Sprintf(`{"k":"lit","t":"int","v":"%d"}`, n))
	}
	return `{"k":"list","args":[` + strings.Join(parts, ",") + `]}`
}

const varMS = `{"k":"var","name":"ms"}`

// The step counts the TypeScript runtime must give too
// (docs/project-behaviour.md, Limits and errors): one per node, the length
// of each list or map built, and one per pair of values an equality
// compares (== stops at the first unequal pair, @dec.eq walks them all), an
// in on a list counting each element compared and a lookup costing nothing.
func TestSteps_ExactCounts(t *testing.T) {
	lit := func(n int) string { return fmt.Sprintf(`{"k":"lit","t":"int","v":"%d"}`, n) }
	cases := []struct {
		name  string
		node  string
		steps int
		want  Value
	}{
		// call 1, each list 1 + 2 literals + 2 built, then the pair and 2 element pairs.
		{"equal lists", call("_==_", "", ints(1, 2), ints(1, 2)), 1 + 5 + 5 + 3, true},
		{"unequal last", call("_==_", "", ints(1, 2), ints(1, 3)), 1 + 5 + 5 + 3, false},
		{"unequal first stops", call("_==_", "", ints(1, 2), ints(3, 2)), 1 + 5 + 5 + 2, false},
		{"sizes differ", call("_==_", "", ints(1, 2), ints(1)), 1 + 5 + 3 + 1, false},
		{"!= the same walk", call("_!=_", "", ints(1, 2), ints(3, 2)), 1 + 5 + 5 + 2, true},
		{"dec.eq walks every pair", call("@dec.eq", "@dec.eq", ints(1, 2), ints(3, 2)), 1 + 5 + 5 + 3, false},
		{"in counts to the match", call("@in", "in_list", lit(2), ints(1, 2, 3)), 1 + 1 + 7 + 2, true},
		{"in counts every element", call("@in", "in_list", lit(9), ints(1, 2, 3)), 1 + 1 + 7 + 3, false},
		{"dec.in", call("@dec.in", "@dec.in", lit(9), ints(1, 2, 3)), 1 + 1 + 7 + 3, false},
		// call 1, map 1 + key + value + 1 built, the key 1: the lookup is free.
		{"index a map", call("_[_]", "", `{"k":"map","keys":[{"k":"lit","t":"string","v":"\"a\""}],"args":[`+lit(1)+`]}`,
			`{"k":"lit","t":"string","v":"\"a\""}`), 1 + 4 + 1, int64(1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &run{vars: map[string]Value{}}
			got := r.evaluate(compiled(t, c.node))
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.steps, r.steps)
		})
	}
}

// balanced is n copies of term joined by && as a balanced tree (as CEL's
// parser joins a chain).
func balanced(n int, term string) string {
	if n == 1 {
		return term
	}
	return call("_&&_", "", balanced(n/2, term), balanced(n-n/2, term))
}

// fiveMaps is the reviewer's payload: five maps of 1024 keys.
func fiveMaps() []Value {
	var ms []Value
	for range 5 {
		m := newMap(1024)
		for i := range 1024 {
			m.set(fmt.Sprintf("k%03x", i), true)
		}
		ms = append(ms, m)
	}
	return ms
}

// An equality's cost is its size: ms == ms over five maps of 1024 keys is
// 5129 steps, so 511 of them are past the budget, wherever they are.
func TestSteps_EqualityOfLargeValuesIsCharged(t *testing.T) {
	for _, fn := range []string{"_==_", "@dec.eq"} {
		t.Run(fn, func(t *testing.T) {
			ov := ""
			if fn == "@dec.eq" {
				ov = fn
			}
			one := call(fn, ov, varMS, varMS)
			r := &run{vars: map[string]Value{"ms": fiveMaps()}}
			require.Equal(t, true, r.evaluate(compiled(t, one)))
			assert.Equal(t, 3+1+5+5*1024, r.steps)

			all := balanced(511, one)
			r = &run{vars: map[string]Value{"ms": fiveMaps()}}
			got := r.evaluate(compiled(t, all))
			e, ok := got.(*Error)
			require.True(t, ok, "%v", got)
			assert.Equal(t, KindTooCostly, e.Kind)
			// It stopped at the budget: within one map's walk of it.
			assert.Greater(t, r.steps, StepBudget)
			assert.LessOrEqual(t, r.steps, StepBudget+1)
		})
	}
}

func TestSteps_InOverLargeListsIsCharged(t *testing.T) {
	ms := fiveMaps()
	var big []Value
	for range 200 {
		big = append(big, ms...)
	}
	// x in a list of 1000 maps, x unequal to each in its last key only.
	x := newMap(1024)
	for i := range 1024 {
		x.set(fmt.Sprintf("k%03x", i), i < 1023)
	}
	r := &run{vars: map[string]Value{"x": x, "big": big}}
	got := r.evaluate(compiled(t, call("@in", "in_list", `{"k":"var","name":"x"}`, `{"k":"var","name":"big"}`)))
	e, ok := got.(*Error)
	require.True(t, ok, "%v", got)
	assert.Equal(t, KindTooCostly, e.Kind)
	assert.LessOrEqual(t, r.steps, StepBudget+1)
}

// errCostly is a new value each time: no run shares another's error.
func TestSteps_CostlyIsNotShared(t *testing.T) {
	a, b := errCostly(), errCostly()
	require.NotSame(t, a, b)
	a.Message = "changed"
	assert.NotEqual(t, a.Message, b.Message)
}

// A map is indexed: setting and finding 4096 keys is linear, and a key of
// another type is another key.
func TestMap_Index(t *testing.T) {
	m := newMap(0)
	for i := range 4096 {
		m.set(fmt.Sprintf("k%d", i), int64(i))
	}
	m.set("k7", int64(-7))
	m.set(int64(7), "int")
	m.set(Uint(7), "uint")
	m.set(true, "bool")
	assert.Equal(t, 4099, m.Len())
	v, ok := m.Get("k7")
	require.True(t, ok)
	assert.Equal(t, int64(-7), v)
	v, ok = m.find(7.0) // a double finds the int key first
	require.True(t, ok)
	assert.Equal(t, "int", v)
	_, ok = m.find([]Value{})
	assert.False(t, ok)
	assert.Equal(t, "k0", m.keys[0])
}

// A payload whose lists all share one child is counted as model.CheckPayload
// counts it, once per item, and refused too_large before it is copied: by
// CheckObject and TestRule, with leaves of text or empty strings (which
// count nothing: the lists' 8 bytes bound it).
func TestReadPayload_SharedStructureIsTooLarge(t *testing.T) {
	ev, err := Load(doc(obj(ruleWith(`{"k":"lit","t":"bool","v":true}`))))
	require.NoError(t, err)
	for _, leaf := range []any{"x", ""} {
		for _, levels := range []int{2, 3, 4, 8} {
			cur := leaf
			for range levels {
				l := make([]any, 1024)
				for i := range l {
					l[i] = cur
				}
				cur = l
			}
			_, err := ev.CheckObject("C.O", map[string]any{"zz": cur})
			if leaf == "" && levels == 2 {
				require.NoError(t, err) // 8 + 1024 × 8 bytes, and the key: within
				continue
			}
			var e *Error
			require.ErrorAs(t, err, &e, "leaf %q, %d levels", leaf, levels)
			assert.Equal(t, KindTooLarge, e.Kind)
			res, err := ev.TestRule("R-1", map[string]any{"zz": cur})
			require.NoError(t, err)
			require.NotNil(t, res.Error)
			assert.Equal(t, KindTooLarge, res.Error.Kind)
		}
	}
}

// The count stops at the first byte over, and visits each value at most
// once per place it appears.
func TestCheckPayload_Counts(t *testing.T) {
	// 8 for the mapping, 1 for the key s, n for the string.
	assert.Nil(t, checkPayload(map[string]any{"s": strings.Repeat("a", MaxPayloadBytes-9)}))
	e := checkPayload(map[string]any{"s": strings.Repeat("a", MaxPayloadBytes-8)})
	require.NotNil(t, e)
	assert.Equal(t, KindTooLarge, e.Kind)
	// Other values are 8 bytes, a json.Number among them.
	l := make([]any, 1024)
	for i := range l {
		l[i] = json.Number("1")
	}
	assert.Nil(t, checkPayload(map[string]any{"l": l}))
	// Too many items, too deep.
	assert.NotNil(t, checkPayload(make([]any, 1025)))
	var inner any = "x"
	for range 32 {
		inner = []any{inner}
	}
	assert.Nil(t, checkPayload(inner))
	assert.NotNil(t, checkPayload([]any{inner}))
}

// One running count across the walk: a value that fills each level to
// just under the limit and nests the next level last (64-byte items of
// 7 × 1024 empty strings, 1000 of them a level, 30 levels) is refused
// after one level's worth of visits, not 30.
func TestCheckPayload_OneRunningCount(t *testing.T) {
	empties := make([]any, 1024)
	for i := range empties {
		empties[i] = ""
	}
	item := []any{empties, empties, empties, empties, empties, empties, empties} // 8 + 7 × 8 = 64 bytes
	var v any = "x"
	for range 30 {
		level := make([]any, 1001)
		for i := range 1000 {
			level[i] = item
		}
		level[1000] = v
		v = level
	}
	var c payloadCount
	e := c.check(v)
	require.NotNil(t, e)
	assert.Equal(t, KindTooLarge, e.Kind)
	// 64 KiB of 64-byte items is 1024 of them, 7,176 visits each.
	assert.Less(t, c.visits, 1100*7176)
}
