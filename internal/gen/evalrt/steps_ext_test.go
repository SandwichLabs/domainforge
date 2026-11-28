package evalrt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The macros as cel-go v0.33.2 expands them (parser/macro.go,
// ext/lists.go), node by node.

func vr(name string) string { return `{"k":"var","name":"` + name + `"}` }

func litI(n int) string { return fmt.Sprintf(`{"k":"lit","t":"int","v":"%d"}`, n) }

func litS(s string) string { return `{"k":"lit","t":"string","v":` + fmt.Sprintf("%q", s) + `}` }

func litB(b bool) string { return fmt.Sprintf(`{"k":"lit","t":"bool","v":%t}`, b) }

func litD(f float64) string { return fmt.Sprintf(`{"k":"lit","t":"double","v":%v}`, f) }

func listOf(xs ...string) string { return `{"k":"list","args":[` + strings.Join(xs, ",") + `]}` }

func member(fn, ov string, args ...string) string {
	return `{"k":"call","fn":"` + fn + `","ov":["` + ov + `"],"member":true,"args":[` + strings.Join(args, ",") + `]}`
}

func comp(iter, accu, rng, init, cond, step, result string) string {
	return `{"k":"comp","iter":"` + iter + `","accu":"` + accu + `","range":` + rng + `,"init":` + init + `,"cond":` + cond +
		`,"step":` + step + `,"result":` + result + `}`
}

const acc = "@result"

func mAll(rng, x, p string) string {
	return comp(x, acc, rng, litB(true), call("@not_strictly_false", "", vr(acc)), call("_&&_", "", vr(acc), p), vr(acc))
}

func mExists(rng, x, p string) string {
	return comp(x, acc, rng, litB(false), call("@not_strictly_false", "", call("!_", "logical_not", vr(acc))), call("_||_", "", vr(acc), p), vr(acc))
}

func mExistsOne(rng, x, p string) string {
	return comp(x, acc, rng, litI(0), litB(true), call("_?_:_", "", p, call("_+_", "add_int64", vr(acc), litI(1)), vr(acc)),
		call("_==_", "", vr(acc), litI(1)))
}

func mMap(rng, x, f string) string {
	return comp(x, acc, rng, listOf(), litB(true), call("_+_", "add_list", vr(acc), listOf(f)), vr(acc))
}

func mFilter(rng, x, p string) string {
	return comp(x, acc, rng, listOf(), litB(true), call("_?_:_", "", p, call("_+_", "add_list", vr(acc), listOf(vr(x))), vr(acc)), vr(acc))
}

func mSortBy(rng, x, k string) string { return mSortByOv(rng, x, k, "list_int_sortByAssociatedKeys") }

func mSortByOv(rng, x, k, ov string) string {
	in := "@__sortBy_input__"
	return comp("#unused", in, listOf(), rng, litB(false), vr(in),
		member("@sortByAssociatedKeys", ov, vr(in), mMap(vr(in), x, k)))
}

func gt(a, b string) string { return call("_>_", "greater_int64", a, b) }

// extVectors are the comprehensions and the extensions' charges, for the
// golden step vectors (and so the TypeScript runtime).
func extVectors() [][2]string {
	x := vr("x")
	long := strings.Repeat("héllo wörld ", 8) // 112 bytes
	mp := `{"k":"map","keys":[` + litS("a") + `,` + litS("b") + `],"args":[` + litI(0) + `,` + litI(1) + `]}`
	longMap := `{"k":"map","keys":[` + litS(long+"a") + `,` + litS(long+"b") + `],"args":[` + litI(0) + `,` + litI(1) + `]}`
	return append([][2]string{
		{"all stops at false", mAll(ints(1, 0, 2), "x", gt(x, litI(0)))},
		{"all runs out", mAll(ints(1, 2, 3), "x", gt(x, litI(0)))},
		{"all of an empty list", mAll(ints(), "x", gt(x, litI(0)))},
		{"all absorbs an error", mAll(ints(0, 1), "x", gt(call("_/_", "divide_int64", litI(1), x), litI(5)))},
		{"exists stops at true", mExists(ints(0, 3, 4), "x", gt(x, litI(2)))},
		{"exists_one runs out", mExistsOne(ints(1, 2, 3), "x", gt(x, litI(1)))},
		{"exists_one errs", mExistsOne(ints(1, 0), "x", gt(call("_/_", "divide_int64", litI(1), x), litI(0)))},
		{"map appends", mMap(ints(1, 2, 3), "x", call("_*_", "multiply_int64", x, litI(2)))},
		{"filter appends", mFilter(ints(1, 2, 3, 4), "x", gt(x, litI(2)))},
		{"over a mapping", mAll(mp, "k", call("_!=_", "", vr("k"), litS("c")))},
		{"nested", mAll(ints(1, 2), "x", mExists(ints(1, 2), "y", call("_==_", "", vr("y"), x)))},
		{"shadowed", mMap(ints(1, 2), "x", mMap(ints(5), "x", x))},
		{"sortBy", mSortBy(ints(3, 1, 2), "x", call("-_", "negate_int64", x))},
		{"over null", mAll(`{"k":"lit","t":"null"}`, "x", litB(true))},
		{"sort", member("sort", "list_int_sort", ints(5, 3, 9, 1, 3))},
		{"sort ties of mixed types", member("sort", "list_int_sort", listOf(litI(1), litD(1.5)))},
		{"distinct", member("distinct", "list_distinct", ints(1, 2, 1, 3, 2))},
		{"flatten", member("flatten", "list_flatten_int", listOf(ints(1), listOf(ints(2), litI(3))), litI(2))},
		{"slice", member("slice", "list_slice", ints(1, 2, 3, 4), litI(1), litI(3))},
		{"reverse", member("reverse", "list_reverse", ints(1, 2, 3))},
		{"hasAll", member("hasAll", "list_hasAll_list", ints(1, 2, 3), ints(3, 1))},
		{"hasExactly", member("hasExactly", "list_hasExactly_list", ints(1, 2), ints(2, 1, 2))},
		{"sum", member("sum", "list_int_sum", ints(1, 2, 3))},
		{"least of a list", call("math.@min", "math_@min_list_int", ints(4, 2, 7))},
		{"charAt", member("charAt", "string_char_at_int", litS(long), litI(3))},
		{"indexOf", member("indexOf", "string_index_of_string", litS(long), litS("wörld"))},
		{"lastIndexOf", member("lastIndexOf", "string_last_index_of_string", litS(long), litS("wörld"))},
		{"split", member("split", "string_split_string", litS(long), litS(" "))},
		{"upperAscii", member("upperAscii", "string_upper_ascii", litS(long))},
		{"substring", member("substring", "string_substring_int_int", litS(long), litI(2), litI(40))},
		{"quote", call("strings.quote", "strings_quote", litS(long))},
		{"contains a long string", member("contains", "contains_string", litS(long), litS("x"))},
		{"size of a long string", call("size", "size_string", litS(long))},
		{"compare long strings", call("_<_", "less_string", litS(long), litS(long+"!"))},
		{"equal long strings", call("_==_", "", litS(long), litS(long))},
		{"matches", `{"k":"call","fn":"matches","ov":["matches_string"],"member":true,"args":[` + litS(long) + `,` + litS("w.r") +
			`],"re":{"text":"w.r","start":1,"prog":[[5,0,0],[8,2,0,119],[10,3,0],[8,4,0,114],[4,0,0]]}}`},
		// strings of 16 bytes and more: each comparison a sort makes and
		// each hash of a map key is charged its scan
		{"sort long strings", member("sort", "list_string_sort", listOf(litS(long+"c"), litS(long+"a"), litS(long+"b")))},
		{"sortBy long string keys", mSortByOv(listOf(litS(long+"c"), litS(long+"a")), "x", x, "list_string_sortByAssociatedKeys")},
		{"a map literal of long keys", call("size", "size_map", longMap)},
		{"index by a long key", call("_[_]", "", longMap, litS(long+"b"))},
		{"in a map by a long key", call("@in", "in_map", litS(long+"z"), longMap)},
		{"equal maps of long keys", call("_==_", "", longMap, longMap)},
	}, regexVectors()...)
}

// Exact counts of two macros, by hand: the comprehension node; the range;
// the start; each element taken (one) with its condition and step; the
// result.
func TestSteps_ComprehensionCounts(t *testing.T) {
	x := vr("x")
	cases := []struct {
		name  string
		node  string
		steps int
		want  Value
	}{
		// 1 + range 7 + init 1 + (1 + cond 2 + step 5) twice + (1 + cond 2) + result 1.
		{"all stops at false", mAll(ints(1, 0, 2), "x", gt(x, litI(0))), 1 + 7 + 1 + 8 + 8 + 3 + 1, false},
		// 1 + range 5 + init 1 + (1 + cond 1 + _+_ 1 + var 1 + list 5 + append 1) twice + result 1.
		{"map appends", mMap(ints(1, 2), "x", call("_*_", "multiply_int64", x, litI(2))), 1 + 5 + 1 + 10 + 10 + 1, []Value{int64(2), int64(4)}},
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

// A map over 10,000 elements is linear: the append is in place and
// charged its one element, so it stays far below the budget.
func TestSteps_MapIsLinear(t *testing.T) {
	xs := make([]Value, 10000)
	for i := range xs {
		xs[i] = int64(i)
	}
	r := &run{vars: map[string]Value{"xs": xs}}
	got := r.evaluate(compiled(t, mMap(vr("xs"), "x", vr("x"))))
	l, ok := got.([]Value)
	assert.True(t, ok, "%v", got)
	assert.Len(t, l, 10000)
	assert.Equal(t, 1+1+1+10000*8+1, r.steps)
}

// A hand-edited step whose appended list reads the accumulator itself is
// no in-place append: it copies, so no list is changed after it was built;
// and a start that is no empty literal (a shared list) is never appended
// to.
func TestComp_AppendReadingTheAccumulatorCopies(t *testing.T) {
	node := comp("x", acc, ints(1, 2, 3), listOf(), litB(true), call("_+_", "add_list", vr(acc), listOf(vr(acc))), vr(acc))
	r := &run{vars: map[string]Value{}}
	got := r.evaluate(compiled(t, node))
	want := []Value{[]Value{}, []Value{[]Value{}}, []Value{[]Value{}, []Value{[]Value{}}}}
	assert.Equal(t, want, got)
	backing := []Value{int64(9), int64(0), int64(0)}
	node = comp("x", acc, ints(1, 2), vr("ys"), litB(true), call("_+_", "add_list", vr(acc), listOf(vr("x"))), vr(acc))
	r = &run{vars: map[string]Value{"ys": backing[:1]}}
	assert.Equal(t, []Value{int64(9), int64(1), int64(2)}, r.evaluate(compiled(t, node)))
	assert.Equal(t, []Value{int64(9), int64(0), int64(0)}, backing, "the shared list's spare room is untouched")
}
