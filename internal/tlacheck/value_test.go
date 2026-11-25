package tlacheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Values with TLC's semantics, through the evaluator.
func TestEval_Values(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		// Records and sequences are functions: one value, one form.
		{`[i \in 1..2 |-> i * 10] = <<10, 20>>`, `TRUE`},
		{`[x \in {} |-> 1] = << >>`, `TRUE`},
		{`[a |-> 1] = [x \in {"a"} |-> 1]`, `TRUE`},
		{`[i \in {2, 1} |-> i]`, `<<1, 2>>`},
		{`[i \in {0, 1} |-> i]`, `(0 :> 0 @@ 1 :> 1)`},
		{`DOMAIN [b |-> 1, a |-> 2]`, `{"a", "b"}`},
		{`DOMAIN <<"x", "y">>`, `{1, 2}`},
		{`[b |-> 1, a |-> 2]`, `[a |-> 2, b |-> 1]`},
		// Canonical sets.
		{`{3, 1, 2, 1}`, `{1, 2, 3}`},
		{`{"b", "a"} = {"a", "b"}`, `TRUE`},
		{`{1, 2} \cup {3} = 1..3`, `TRUE`},
		{`{1, 2, 3} \ {2}`, `{1, 3}`},
		{`{1, 2, 3} \cap {2, 5}`, `{2}`},
		{`{{2}, {1}} = {{1}, {2}}`, `TRUE`},
		{`UNION {{1}, {2, 3}}`, `{1, 2, 3}`},
		{`{x + 1 : x \in {1, 2, 3}}`, `{2, 3, 4}`},
		{`{x \in 1..5 : x % 2 = 0}`, `{2, 4}`},
		{`Cardinality([1..3 -> 1..3])`, `27`},
		{`Cardinality([a : 1..2, b : {"x", "y", "z"}])`, `6`},
		{`{1, 2} \subseteq 1..3`, `TRUE`},
		// Lazy sets answer membership without enumerating.
		{`<<1, 2>> \in Seq(Int)`, `TRUE`},
		{`<<1, -1>> \in Seq(Nat)`, `FALSE`},
		{`[k |-> -5] \in [k : Int]`, `TRUE`},
		{`[a |-> 1] \in [b : Int]`, `FALSE`},
		{`<<1, 2>> \in [1..2 -> 1..3]`, `TRUE`},
		{`<<1, 4>> \in [1..2 -> 1..3]`, `FALSE`},
		{`3 \in {x \in Nat : x > 2}`, `TRUE`},
		{`<<1>> \in UNION {[1..n -> {1}] : n \in 0..2}`, `TRUE`},
		{`<<1, 1, 1>> \in UNION {[1..n -> {1}] : n \in 0..2}`, `FALSE`},
		{`"s" \in STRING`, `TRUE`},
		// Integers: \div floors, % is in 0..b-1.
		{`(-7) \div 2`, `-4`},
		{`-7 \div 2`, `-3`}, // -(7 \div 2): prefix - is looser than \div
		{`7 \div -2`, `-4`},
		{`-7 % 2`, `1`},
		{`2 ^ 10`, `1024`},
		{`-2147483647 - 1`, `-2147483648`},
		// Sequences.
		{`Len(SelectSeq(<<1, 2, 3>>, LAMBDA v : v > 1))`, `2`},
		{`SubSeq(<<1, 2, 3>>, 2, 3)`, `<<2, 3>>`},
		{`SubSeq(<<1, 2, 3>>, 3, 2)`, `<<>>`},
		{`Append(<<1>>, 2) \o <<3>>`, `<<1, 2, 3>>`},
		{`Tail(<<1, 2>>)`, `<<2>>`},
		// EXCEPT, with @, and outside the domain (unchanged).
		{`[[a |-> 1, b |-> [c |-> 2]] EXCEPT !.a = @ + 1, !.b.c = 5]`, `[a |-> 2, b |-> [c |-> 5]]`},
		{`[<<1, 2>> EXCEPT ![2] = @ * 10]`, `<<1, 20>>`},
		{`[<<1, 2>> EXCEPT ![5] = 0]`, `<<1, 2>>`},
		// CASE, LET, quantifiers, RECURSIVE.
		{`CASE 1 > 2 -> "a" [] 2 > 1 -> "b" [] OTHER -> "c"`, `"b"`},
		{`LET a == 2 b == a * a IN b + 1`, `5`},
		{`\A x \in 1..3 : \E y \in 1..3 : y > x \/ x = 3`, `TRUE`},
		{`Sum(<<1, 2, 3>>)`, `6`},
		// Model values equal only themselves.
		{`"a" = "a" /\ TRUE`, `TRUE`},
	} {
		defs := "RECURSIVE Sum(_)\nSum(s) == IF s = << >> THEN 0 ELSE Head(s) + Sum(Tail(s))"
		v, err := evalConst(defs, tc.expr, Limits{})
		require.NoError(t, err, tc.expr)
		assert.Equal(t, tc.want, Format(v), tc.expr)
	}
}

func TestEval_Errors(t *testing.T) {
	for _, tc := range []struct{ expr, code, msg string }{
		{`2147483647 + 1`, CodeOverflow, "32 bits"},
		{`-2147483647 - 2`, CodeOverflow, "32 bits"},
		{`2 ^ 31`, CodeOverflow, "32 bits"},
		{`100000 * 100000`, CodeOverflow, "32 bits"},
		{`1 = "a"`, CodeEval, "one kind only"},
		{`<<1>> = {1}`, CodeEval, "one kind only"},
		{`1 \div 0`, CodeEval, `\div 0`},
		{`1 % 0`, CodeEval, "must be positive"},
		{`Head(<< >>)`, CodeEval, "empty sequence"},
		{`<<1, 2>>[3]`, CodeEval, "not in its domain"},
		{`[a |-> 1].b`, CodeEval, "has no field b"},
		{`Cardinality(Int)`, CodeEval, "infinite set Int"},
		{`Cardinality(Seq({1}))`, CodeEval, "infinite set"},
		{`\E x \in Nat : x = 1`, CodeEval, "infinite set Nat"},
		{`CASE FALSE -> 1`, CodeEval, "no arm"},
		{`IF 1 THEN 2 ELSE 3`, CodeEval, "boolean is expected"},
		{`Loop(1)`, CodeTooLarge, "nested more than"},
		{`Cardinality([1..20 -> 1..20])`, CodeTooLarge, "over the cap"},
		{`Cardinality({x \in 1..100000000 : TRUE})`, CodeTooLarge, "over the cap"},
		{`Cardinality({<<x, y>> : x \in 1..10000, y \in 1..10000})`, CodeTooLarge, "over the cap"},
		// Membership across kinds is an error in TLC, as = is (probed on
		// TLC 1.8.0: each "Attempted to check ...").
		{`"a" \in {1, 2}`, CodeEval, "one kind only"},
		{`"a" \notin {1, 2}`, CodeEval, "one kind only"},
		{`{1} \in {1, 2}`, CodeEval, "one kind only"},
		{`"a" \in 1..3`, CodeEval, "the set's kind only"},
		{`"a" \in Int`, CodeEval, "the set's kind only"},
		{`"a" \in Nat`, CodeEval, "the set's kind only"},
		{`1 \in STRING`, CodeEval, "the set's kind only"},
		{`<<1>> \in [a : {1}]`, CodeEval, "the set's kind only"},
		{`[a |-> 1] \in Seq({1})`, CodeEval, "the set's kind only"},
		{`1 \in [1..2 -> {1}]`, CodeEval, "the set's kind only"},
		{`"a" \in {1} \cup {2}`, CodeEval, "one kind only"},
		{`<<1, "a">> \in Seq(Int)`, CodeEval, "the set's kind only"},
		{`"a" \in {x + 0 : x \in 1..3}`, CodeEval, "one kind only"},
	} {
		defs := "RECURSIVE Loop(_)\nLoop(n) == Loop(n + 1)"
		_, err := evalConst(defs, tc.expr, Limits{MaxSetSize: 1_000_000})
		requireCode(t, err, tc.code, tc.expr)
		assert.Contains(t, err.Error(), tc.msg, tc.expr)
	}
}

// Membership in a lazy set never enumerates it: with a cap of 100
// elements, a function set of a million is still tested.
func TestEval_LazyMembershipNeverEnumerates(t *testing.T) {
	lim := Limits{MaxSetSize: 100}
	v, err := evalConst("", `<<7, 999>> \in [1..2 -> 1..1000] /\ [a |-> <<1>>] \in [a : Seq(Nat)]`, lim)
	require.NoError(t, err)
	assert.Equal(t, Bool(true), v)
	_, err = evalConst("", `Cardinality([1..2 -> 1..1000])`, lim)
	requireCode(t, err, CodeTooLarge, "enumerating it is past the cap")
}

// Equal values have one fingerprint, whatever their form.
func TestFingerprint_CanonicalForms(t *testing.T) {
	fp := func(expr string) uint64 {
		v, err := evalConst("", expr, Limits{})
		require.NoError(t, err, expr)
		return fingerprint([]Value{v})
	}
	assert.Equal(t, fp(`<<1, 2>>`), fp(`[i \in {1, 2} |-> i]`))
	assert.Equal(t, fp(`[a |-> 1, b |-> 2]`), fp(`[x \in {"b", "a"} |-> IF x = "a" THEN 1 ELSE 2]`))
	assert.Equal(t, fp(`{1, 2, 3}`), fp(`1..3`))
	assert.Equal(t, fp(`{1, 2, 3}`), fp(`{3} \cup {1, 2}`))
	assert.Equal(t, fp(`{2, 4}`), fp(`{x \in 1..5 : x % 2 = 0}`))
	assert.NotEqual(t, fp(`<<1, 2>>`), fp(`<<2, 1>>`))
	assert.NotEqual(t, fp(`"1"`), fp(`1`))
	assert.NotEqual(t, fp(`{}`), fp(`<< >>`))
}

// fingerprint is a state's: its variables' values in order (strings
// spelled out, with no run's table).
func fingerprint(vals []Value) uint64 {
	var e encoder
	return hashBytes(e.state(vals))
}
