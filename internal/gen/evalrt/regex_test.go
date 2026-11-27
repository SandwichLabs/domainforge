package evalrt

import (
	"encoding/json"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRegex compiles a pattern as the generator does (Parse with Perl,
// Simplify, Compile), for patterns with no case folding (the generator's
// own test, gen's TestEval_RegexVMIsRegexp, holds folding to regexp).
func testRegex(text string) *Regex {
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		panic(err)
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil {
		panic(err)
	}
	x := &Regex{Text: text, Start: prog.Start}
	for _, in := range prog.Inst {
		ins := []int{int(in.Op), int(in.Out), 0}
		switch in.Op {
		case syntax.InstAlt, syntax.InstAltMatch, syntax.InstEmptyWidth:
			ins[2] = int(in.Arg)
		case syntax.InstRune1:
			ins = append(ins, int(in.Rune[0]))
		case syntax.InstRune:
			if len(in.Rune) == 1 { // one rune, not folded: the range of it
				ins = append(ins, int(in.Rune[0]), int(in.Rune[0]))
				break
			}
			for _, r := range in.Rune {
				ins = append(ins, int(r))
			}
		case syntax.InstMatch, syntax.InstFail:
			ins[1] = 0
		}
		x.Prog = append(x.Prog, ins)
	}
	if err := CheckRegexProg(x); err != nil {
		panic(err)
	}
	return x
}

// matchNode is s.matches(p) as the generator lowers it, the program in
// its re.
func matchNode(s, p string) string {
	re, err := json.Marshal(testRegex(p))
	if err != nil {
		panic(err)
	}
	return `{"k":"call","fn":"matches","ov":["matches_string"],"member":true,"args":[` + litS(s) + `,` + litS(p) + `],"re":` + string(re) + `}`
}

// regexVectors are matches' charges (the threads the VM adds) on patterns
// whose live threads differ: counted repetitions with no match, an
// alternation, anchors, word boundaries, an empty class, the empty
// pattern.
func regexVectors() [][2]string {
	return [][2]string{
		{"matches counted runs, no match", matchNode("abcdefghijklmnopqrstuvwxy", `[a-z]{0,20}[a-z]{0,10}z`)},
		{"matches counted runs, a match", matchNode("abcdefghijz", `[a-z]{0,20}[a-z]{0,10}z`)},
		{"matches an alternation, no match", matchNode("abababab", `(a|b)*c`)},
		{"matches anchored digits", matchNode("12345x", `^\d+$`)},
		{"matches a word", matchNode("a foo b", `\bfoo\b`)},
		{"matches an empty class", matchNode("aab", `[^\x00-\x{10FFFF}]|b`)},
		{"matches only an empty class", matchNode("aab", `a[^\s\S]`)},
		{"matches the empty pattern", matchNode("", ``)},
		{"matches lines", matchNode("0\n1\n", `(?m)^1$`)},
		{"matches Unicode", matchNode("héllo wörld 😀", `ö.*😀$`)},
	}
}

// The VM counts each thread it adds, at most once an instruction a
// position, and stops past its limit at the end of a position: the count
// is the same whatever the limit until then, and a stopped run is no
// match.
func TestRegex_VisitsAndLimit(t *testing.T) {
	x := testRegex(`[a-z]{0,20}[a-z]{0,10}z`)
	s := strings.Repeat("abcdefghij", 10)
	matched, all := pikeMatch(x.Prog, x.Start, s, int(^uint(0)>>1))
	require.False(t, matched)
	assert.LessOrEqual(t, all, 2*(len(s)+1)*len(x.Prog), "at most an instruction a position, in each queue")
	assert.Greater(t, all, (len(s)+1)*len(x.Prog)/8, "counted repetitions keep many threads live")
	matched, part := pikeMatch(x.Prog, x.Start, s, all/2)
	assert.False(t, matched)
	assert.Greater(t, part, all/2)
	assert.Less(t, part, all)
	again, same := pikeMatch(x.Prog, x.Start, s, all)
	assert.False(t, again)
	assert.Equal(t, all, same, "a limit it reaches exactly does not stop it")
}

// An empty class (valid RE2, an InstRune with no ranges) loads and never
// matches, as regexp.
func TestRegex_EmptyClassLoads(t *testing.T) {
	for _, p := range []string{`[^\x00-\x{10FFFF}]`, `a[^\s\S]|b`, `[^\D\d]`, `x[^\x00-\x{10FFFF}]*y`} {
		x := testRegex(p)
		require.NoError(t, CheckRegexProg(x), p)
		re := regexp.MustCompile(p)
		for _, s := range []string{"", "a", "b", "ab", "xy", "x\U0010FFFFy"} {
			got, _ := pikeMatch(x.Prog, x.Start, s, StepBudget)
			assert.Equal(t, re.MatchString(s), got, "%q.matches(%q)", s, p)
		}
	}
}
