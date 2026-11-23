package tlacheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLex_Tokens(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want string
	}{
		{`x' = x + 1`, `x ' = x + 1`},
		{`[][Next]_vars`, `[] [ Next ] _ vars`},
		{`WF_vars(Next)`, `WF_ vars ( Next )`},
		{`<<>>`, `<< >>`},
		{`<<A>>_v`, `<< A >> _ v`},
		{`RECURSIVE F(_)`, `RECURSIVE F ( _ )`},
		{`a \in 1..n`, `a \in 1 .. n`},
		{`(* a (* nested *) comment *) x \* to the end`, `x`},
		{`x # y /= z`, `x # y /= z`},
		{`"a\"b\\c"`, `"a\"b\\c"`},
		{`_x_1 x_`, `_x_1 x_`},
	} {
		toks, err := lex("M", tc.src, DefaultLimits())
		require.NoError(t, err, tc.src)
		var parts []string
		for _, tk := range toks {
			switch tk.kind {
			case tkEOF:
			case tkStr:
				parts = append(parts, `"`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(tk.text)+`"`)
			default:
				parts = append(parts, tk.text)
			}
		}
		assert.Equal(t, tc.want, strings.Join(parts, " "), tc.src)
	}
}

func TestLex_Refuses(t *testing.T) {
	for _, tc := range []struct{ src, code, msg string }{
		{`x = 1.5`, CodeUnsupported, "real numbers"},
		{`x = \b101`, CodeUnsupported, "base 2"},
		{`x = "open`, CodeParse, "never closed"},
		{`(* open`, CodeParse, "never closed"},
		{`x = 2147483648`, CodeOverflow, "past TLC's integers"},
		{`x \foo y`, CodeParse, `unknown operator \foo`},
		{`x = "\q"`, CodeParse, "escape"},
		{"x = é", CodeParse, "unexpected character"},
	} {
		_, err := lex("M", tc.src, DefaultLimits())
		requireCode(t, err, tc.code, tc.src)
		assert.Contains(t, err.Error(), tc.msg, tc.src)
	}
}

func TestLex_Caps(t *testing.T) {
	lim := DefaultLimits()
	lim.MaxSourceBytes = 100
	_, err := lex("M", strings.Repeat("x ", 51), lim)
	requireCode(t, err, CodeTooLarge)

	lim = DefaultLimits()
	lim.MaxTokens = 10
	_, err = lex("M", strings.Repeat("x ", 11), lim)
	requireCode(t, err, CodeTooLarge)

	_, err = lex("M", strings.Repeat("(* ", 300)+strings.Repeat("*) ", 300), DefaultLimits())
	requireCode(t, err, CodeTooLarge, "comments nested past the cap")

	lim = DefaultLimits()
	lim.MaxStringBytes = 8
	_, err = lex("M", `"0123456789"`, lim)
	requireCode(t, err, CodeTooLarge)
}

func TestParse_Precedence(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`~a /\ b`, `(/\ (~ a) b)`},
		{`~a = b`, `(~ (= a b))`},
		{`-a * b`, `(-. (* a b))`},
		{`-a + b`, `(+ (-. a) b)`},
		{`a - b - c`, `(- (- a b) c)`},
		{`a + b * c`, `(+ a (* b c))`},
		{`a /\ b /\ c`, `(/\ a b c)`},
		{`(a /\ b) /\ c`, `(/\ (/\ a b) c)`},
		{`a => b \/ c`, `(=> a (\/ b c))`},
		{`x \in 0..n + 1`, `(\in x (.. 0 (+ n 1)))`},
		{`x' = x + 1`, `(= (' x) (+ x 1))`},
		{`f[x].y`, `(. (apply f x) y)`},
		{`f[x, y]`, `(apply f x y)`},
		{`DOMAIN s \cup T`, `(\cup (DOMAIN s) T)`},
		{`IF a THEN b ELSE c + 1`, `(IF a b (+ c 1))`},
		{`\E x \in S, y, z \in T : P /\ Q`, `(\E [x S; y,z T] (/\ P Q))`},
		{`[a |-> 1, b |-> "x"]`, `(record a=1 b="x")`},
		{`[a : S, type : T]`, `(recordset a:S type:T)`},
		{`[x \in S |-> x]`, `(fn [x S] x)`},
		{`[S -> T]`, `(-> S T)`},
		{`[f EXCEPT ![1] = @ + 1, !.a.b = 2]`, `(except f ![1]=(+ @ 1) !.a.b=2)`},
		{`{x \in S : x > 1}`, `(filter x S (> x 1))`},
		{`{x + 1 : x \in S}`, `(map (+ x 1) [x S])`},
		{`{}`, `(set)`},
		{`<< >>`, `(tuple)`},
		{`CASE a -> 1 [] b -> 2 [] OTHER -> 3`, `(CASE a -> 1 [] b -> 2 [] OTHER -> 3)`},
		{`LET y == 1 z == y IN y + z`, `(LET y == 1; z == y IN (+ y z))`},
		{`SelectSeq(s, LAMBDA v : v > 0)`, `(SelectSeq s (LAMBDA v (> v 0)))`},
		{`Init /\ [][Next]_vars /\ WF_vars(Next)`, `(/\ Init ([] ([]_ Next vars)) (WF_ vars Next))`},
		{`ENABLED (Next /\ x' /= x)`, `(ENABLED (/\ Next (/= (' x) x)))`},
		{`UNCHANGED <<a, b>>`, `(UNCHANGED (tuple a b))`},
		{`a \div b % c`, `(% (\div a b) c)`},
	} {
		got, err := parseDef(t, "E == "+tc.src, "E")
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sexpr(got), tc.src)
	}
}

func TestParse_Bullets(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"E ==\n  /\\ a\n  /\\ \\/ b\n     \\/ c\n  /\\ d\nF == 1", `(/\ a (\/ b c) d)`},
		{"E == /\\ x = 1\n     /\\ y = 2\nF == 3", `(/\ (= x 1) (= y 2))`},
		// A token right of the bullet continues its item.
		{"E == /\\ a\n        \\/ b\n     /\\ c", `(/\ (\/ a b) c)`},
		// A bullet list inside parentheses and an IF.
		{"E == /\\ (IF a\n        THEN b\n        ELSE c)\n     /\\ d", `(/\ (IF a b c) d)`},
		// A one-item list.
		{"E == /\\ a\nF == 1", `(/\ a)`},
		// Lists end at the next definition at column 1 with no bullet.
		{"E == a /\\\n  b\nF == 1", `(/\ a b)`},
	} {
		got, err := parseDef(t, tc.src, "E")
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sexpr(got), tc.src)
	}
	// A token left of the bullet cannot continue its item.
	_, err := parseDef(t, "E == /\\ a =\n  b", "E")
	requireCode(t, err, CodeParse)
}

func TestParse_Errors(t *testing.T) {
	for _, tc := range []struct{ src, msg string }{
		{`E == a /\ b \/ c`, "mixed without parentheses"},
		{`E == a = b = c`, "chained without parentheses"},
		{`E == [a |-> 1, a |-> 2]`, "twice"},
		{`E == (a`, `expected ")"`},
		{`E == [a]`, "[A]_v needs its subscript"},
	} {
		_, err := parseDef(t, tc.src, "E")
		requireCode(t, err, CodeParse, tc.src)
		assert.Contains(t, err.Error(), tc.msg, tc.src)
	}
}

// Constructs outside the subset are refused by name, never checked
// approximately.
func TestLoad_RefusesOutsideTheSubset(t *testing.T) {
	for _, tc := range []struct{ body, msg string }{
		{`E == CHOOSE x \in {1} : TRUE`, "CHOOSE"},
		{`E == SUBSET {1}`, "SUBSET"},
		{`I == INSTANCE Naturals`, "INSTANCE"},
		{`LOCAL E == 1`, "LOCAL"},
		{`THEOREM TRUE`, "THEOREM"},
		{`VARIABLE x` + "\n" + `E == \AA x : TRUE`, `\AA`},
		{`E == \E x : TRUE`, "unbounded"},
		{`E == {<<x, y>> \in {} : TRUE}`, "tuples"},
		{`E == [<<x, y>> \in {} |-> 1]`, "tuples"},
		{`a ++ b == 1`, "user-defined"},
		{`F(G(_)) == 1`, "operators as parameters"},
		{`E == {1} \X {2}`, `\X`},
		{`VARIABLE x` + "\n" + `E == SF_x(TRUE)`, "SF_"},
		{`VARIABLE x` + "\n" + `E == x ~> x`, "~>"},
		{`E == 1.5`, "real numbers"},
		{`E == Print(1, TRUE)`, "TLC module's Print"},
		{`CONSTANT C(_)`, "constant operators"},
		{`VARIABLE x` + "\n" + `E == (x + 1)'`, "priming an expression"},
		{"F(G) == G\nE == F(LAMBDA x : x)", "LAMBDA"},
		{"RECURSIVE F\nF == F", "RECURSIVE definitions with no arguments"},
		{`E == 1 ++ 2`, "++"},
	} {
		src := mod(tc.body)
		if strings.Contains(tc.body, "Print") {
			src = "---- MODULE M ----\nEXTENDS TLC\n" + tc.body + "\n====\n"
		}
		_, err := loadSrc(src, Limits{})
		requireCode(t, err, CodeUnsupported, tc.body)
		assert.Contains(t, err.Error(), tc.msg, tc.body)
	}
}

func TestLoad_ResolveErrors(t *testing.T) {
	for _, tc := range []struct{ body, msg string }{
		{`E == y`, "unknown name y"},
		{"F(a, b) == a\nE == F(1)", "takes 2 arguments"},
		{`E == E`, "used before it is defined"},
		{"E == F\nF == 1", "used before it is defined"},
		{"E == LET a == b b == 1 IN a", "used before it is defined"},
		{`E == 1` + "\nE == 2", "defined twice"},
		{`Len == 1`, "defined twice"},
		{`RECURSIVE F(_)`, "never defined"},
		{`E == [<<1>> EXCEPT ![1] = 2] + @`, "@ outside"},
	} {
		_, err := loadSrc(mod(tc.body), Limits{})
		requireCode(t, err, CodeParse, tc.body)
		assert.Contains(t, err.Error(), tc.msg, tc.body)
	}
	_, err := loadSrc("---- MODULE M ----\nE == 1 + 2\n====\n", Limits{})
	requireCode(t, err, CodeParse)
	assert.Contains(t, err.Error(), "needs EXTENDS Naturals")
}

func TestLoad_Extends(t *testing.T) {
	mods := map[string]string{
		"M": "---- MODULE M ----\nEXTENDS A\nE == F + 1\n====\n",
		"A": "---- MODULE A ----\nEXTENDS Integers\nF == 41\n====\n",
	}
	sp, err := Load("M", readerOf(mods), Limits{})
	require.NoError(t, err)
	assert.Equal(t, []string{"A", "M"}, sp.Modules)

	mods["A"] = "---- MODULE A ----\nEXTENDS M\n====\n"
	_, err = Load("M", readerOf(mods), Limits{})
	requireCode(t, err, CodeParse)
	assert.Contains(t, err.Error(), "extends itself")

	delete(mods, "A")
	_, err = Load("M", readerOf(mods), Limits{})
	requireCode(t, err, CodeModuleNotFound)

	_, err = Load("M", readerOf(map[string]string{"M": "---- MODULE M ----\nEXTENDS Reals\n====\n"}), Limits{})
	requireCode(t, err, CodeUnsupported)

	_, err = Load("M", readerOf(map[string]string{"M": "---- MODULE N ----\n====\n"}), Limits{})
	requireCode(t, err, CodeParse)
	assert.Contains(t, err.Error(), "holds module N")

	// A chain longer than the cap on modules.
	chain := map[string]string{}
	for i := range 10 {
		name, next := "M", "X1"
		if i > 0 {
			name, next = "X"+string(rune('0'+i)), "X"+string(rune('0'+i+1))
		}
		chain[name] = "---- MODULE " + name + " ----\nEXTENDS " + next + "\n====\n"
	}
	_, err = Load("M", readerOf(chain), Limits{MaxModules: 5})
	requireCode(t, err, CodeTooLarge)
}

// Bombs fail fast with a problem code, never by exhausting the stack.
func TestParse_DeepNesting(t *testing.T) {
	for _, src := range []string{
		"E == " + strings.Repeat("(", 100000) + "1" + strings.Repeat(")", 100000),
		"E == " + strings.Repeat("~", 100000) + "TRUE",
		"E == " + strings.Repeat("[", 100000),
		"E == " + strings.Repeat("{", 100000),
		"E == " + strings.Repeat("<<", 100000),
		"E == " + strings.Repeat("IF TRUE THEN ", 100000) + "1",
		"E == " + strings.Repeat("LET a == ", 100000) + "1",
	} {
		_, err := loadSrc(mod(src), Limits{})
		requireCode(t, err, CodeTooLarge, src[:20])
	}
}

// The hand-written specifications (docs/specs, scope H) are parsed and
// resolved too: checking them is phase 2's, but they are the corpus of
// bulleted lists, CASE, EXCEPT and LET the parser is held to.
func TestLoad_HandWrittenSpecs(t *testing.T) {
	dir := filepath.Join("..", "..", "docs", "specs")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	n := 0
	read := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name+".tla")) }
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".tla"); ok {
			n++
			sp, err := Load(name, read, Limits{})
			require.NoError(t, err, name)
			assert.NotEmpty(t, sp.Variables(), name)
		}
	}
	assert.Equal(t, 3, n)
}
