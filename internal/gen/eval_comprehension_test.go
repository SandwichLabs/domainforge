package gen

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalRegexPatterns are the patterns the VM is held to regexp on: classes
// (Unicode too), case folding (the Kelvin sign, ǅ), anchors with and
// without (?m), word boundaries, empty matches, repetition, alternation,
// empty classes (valid RE2 that matches nothing), patterns that are not
// RE2 and patterns past the caps, and random ones built from the same
// atoms.
func evalRegexPatterns(r *rand.Rand) []string {
	out := []string{"", "a", "^", "$", "^$", "a*", "a+b", "(a|b)*c", "^h", "l+", "(?i)HÉ", "(?i)k", "(?i)ǆ", "(?i)[a-z]+",
		`\d+`, `\D`, `\w+`, `\W`, `\s`, `\S+`, `\bx\b`, `\Bx`, `\pL+`, `\p{Greek}`, `\PL`, `[[:alpha:]]+`, `[^a-z]`,
		`(?m)^1$`, `(?m)$`, `(?s).`, `.`, `^.{2,3}$`, `a{2,}`, `a{0}`, `(?U)a+`, `x*?y`, `[\x{100}-\x{10FFFF}]`, `\A`, `\z`,
		`(?i)Σ`, `(?i)ß`, "[😀-😂]", `(a|ab)(c|bcd)(d*)`, "(", `a{1001}`, `\C`, `[z-a]`, `(?P<n>a)\k<n>`, `\Q.*\E`, `[^\n]`, `\x00`,
		`[^\x00-\x{10FFFF}]`, `a[^\s\S]|b`, `[^\D\d]`, `x[^\x00-\x{10FFFF}]*y`, `(?i)[^\x00-\x{10FFFF}]`, `(|a)+`, `(a*)*`,
		`(a|)*b`, `[[:^alpha:]]`, `\p{^Greek}`, `\pN+`, `a{,3}`, `a**`, `x{2}{3}`, `\Z`, `(?i)[^k]`, `[\d\D]`, `\x{FFFD}`, `^$|a`,
		`(?s:.)+`, `(?U)(a+?)b`, `[a-c]{0,40}[b-d]{0,30}d`,
		`[ab]{1000}[cd]{1000}[ef]{1000}[gh]{1000}[ij]{200}`, strings.Repeat(`\pL`, 200)}
	atoms := []string{"a", "b", "é", "K", "k", "K", ".", `\d`, `\w`, `\s`, `\b`, `\B`, "^", "$", "[a-c]", "[^b]", `\pL`, "(?i)", "(?m)", "(?s)", "\n", " "}
	for range 200 {
		var b strings.Builder
		for range 1 + r.IntN(5) {
			b.WriteString(atoms[r.IntN(len(atoms))])
			switch r.IntN(6) {
			case 0:
				b.WriteString("*")
			case 1:
				b.WriteString("+")
			case 2:
				b.WriteString("?")
			case 3:
				b.WriteString("|")
			}
		}
		p := b.String()
		if r.IntN(4) == 0 {
			p = "(" + p + ")" + []string{"*", "{1,3}", "", "?"}[r.IntN(4)]
		}
		out = append(out, p)
	}
	return out
}

// evalRegexInputs are the texts: empty, ASCII, Unicode (the Kelvin sign,
// ǅ, Greek, an emoji), newlines, spaces, and random ones from the
// patterns' alphabet; with invalid UTF-8 too when bytes is set (Go only).
func evalRegexInputs(r *rand.Rand, bytes bool) []string {
	out := []string{"", "a", "b", "ab", "abc", "hello", "héllo", "HÉLLO", "K", "k", "K", "ǅ", "ǆ", "Ǆ", "Σσς", "ß", "ẞ",
		"1", "123", "a1b2", "x", " x ", "x_y", "\n", "1\n", "\n1\n", "a\nb", "😀", "😁a", "αβγ", "aaaaaaaaaaaaaaaaaaaaaaaaaaaa", "\x00"}
	alphabet := []string{"a", "b", "c", "é", "K", "k", "K", "1", " ", "\n", "_", "Σ", "😀", "-", "x"}
	for range 60 {
		var b strings.Builder
		for range r.IntN(9) {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		}
		out = append(out, b.String())
	}
	if bytes {
		out = append(out, "\xff", "a\xffb", "\xe2\x84", "K\x80", "\xed\xa0\x80")
	}
	return out
}

// evalRegexSize is a pattern's program size as Go's regexp/syntax
// compiles it: its instructions, and its rune ranges in all.
func evalRegexSize(t *testing.T, p string) (insts, ranges int) {
	t.Helper()
	re, err := syntax.Parse(p, syntax.Perl)
	require.NoError(t, err, p)
	prog, err := syntax.Compile(re.Simplify())
	require.NoError(t, err, p)
	for _, in := range prog.Inst {
		if in.Op == syntax.InstRune {
			ranges += len(evalRuneRanges(in)) / 2
		}
	}
	return len(prog.Inst), ranges
}

// evalRegexRules adds a rule s.matches(p) to o for each pattern that
// lowers (a program within the caps, or the error of a pattern that is
// not RE2), its ID by index: the IDs with the regexp each is held to (nil
// for a pattern that is not RE2), and the count of patterns past the
// caps, each checked to be past one by its program's own size.
func evalRegexRules(t *testing.T, o *model.Object, pats []string) (ids []string, res []*regexp.Regexp, refused int) {
	t.Helper()
	for i, p := range pats {
		x, why := evalRegexText(p)
		re, err := regexp.Compile(p)
		if why != "" {
			require.NoError(t, err, "%q is refused (%s) but is not RE2", p, why)
			insts, ranges := evalRegexSize(t, p)
			require.True(t, insts > evalrt.MaxRegexInsts || ranges > evalrt.MaxRegexRanges,
				"%q is refused (%s) with %d instructions and %d ranges", p, why, insts, ranges)
			refused++
			continue
		}
		require.Equal(t, err != nil, x.Err != "", "pattern %q: %v", p, err)
		if err == nil {
			require.NoError(t, evalrt.CheckRegexProg(x), p)
		}
		require.NotContains(t, p, "'", "the rule quotes it raw")
		id := fmt.Sprintf("RE-%d", i)
		o.Rules = append(o.Rules, &model.Rule{ID: id, Expression: "s.matches(r'''" + p + "''')"})
		ids, res = append(ids, id), append(res, re)
	}
	return ids, res, refused
}

// The VM over the program generation compiles gives regexp.MatchString's
// answer, on every pattern and text (invalid UTF-8 too), through the
// evaluator; a pattern that is not RE2 is written with its error exactly
// when regexp refuses it (the rule errs bad_value), and each pattern
// refused is past a cap.
func TestEval_RegexVMIsRegexp(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(7, 2026))
	inputs := evalRegexInputs(r, true)
	p := projectFrom(t, evalFuzzObject)
	ids, res, refused := evalRegexRules(t, p.Contexts[0].Objects[1], evalRegexPatterns(r))
	assert.Equal(t, 2, refused, "the two patterns past the caps, no other")
	ev, _ := evalBundle(t, p)
	compared, notRE2 := 0, 0
	for i, id := range ids {
		for _, s := range inputs {
			got, err := ev.TestRule(id, map[string]any{"s": s})
			require.NoError(t, err)
			if res[i] == nil {
				require.NotNil(t, got.Error, "%s %q", id, s)
				require.Equal(t, evalrt.KindBadValue, got.Error.Kind)
				continue
			}
			require.Nil(t, got.Error, "%s %q: %v", id, s, got.Error)
			want := map[bool]string{true: evalrt.ResultPass, false: evalrt.ResultFail}[res[i].MatchString(s)]
			require.Equal(t, want, got.Result, "%q.matches(%q)", s, ruleNamed(p.Contexts[0].Objects[1], id).Expression)
			compared++
		}
		if res[i] == nil {
			notRE2++
		}
	}
	t.Logf("%d compared, %d patterns not RE2, %d past the caps", compared, notRE2, refused)
	assert.Positive(t, compared)
	assert.Equal(t, 26, notRE2, "the eight fixed ones ((, a{1001}, \\C, [z-a], \\k, a**, {2}{3}, \\Z) and the seed's random ones that repeat a repetition")
}

// The caps refuse a pattern past 4096 instructions or 16384 rune ranges
// by name, and load refuses a program past them.
func TestEval_RegexCaps(t *testing.T) {
	t.Parallel()
	_, why := evalRegexText(`[ab]{1000}[cd]{1000}[ef]{1000}[gh]{1000}[ij]{200}`)
	assert.Contains(t, why, "more than 4096 instructions")
	_, why = evalRegexText(strings.Repeat(`\pL`, 200))
	assert.Contains(t, why, "rune ranges")
	x, why := evalRegexText(`\pL`)
	require.Empty(t, why)
	require.NoError(t, evalrt.CheckRegexProg(x))
	bad := *x
	bad.Start = len(x.Prog)
	assert.Error(t, evalrt.CheckRegexProg(&bad))
}

// regexes: the VM's programs and texts, for the TypeScript VM (valid
// text only: a JavaScript string holds no invalid UTF-8), each held to
// regexp; and the patterns as rules of a bundle the TypeScript runtime
// loads (empty classes and the other corners through its load), over a
// few texts.
func (c *tsCorpus) regexes(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 2026))
	inputs := evalRegexInputs(r, false)
	pats := evalRegexPatterns(r)
	for _, p := range pats {
		x, why := evalRegexText(p)
		if why != "" || x.Err != "" {
			continue
		}
		re := regexp.MustCompile(p)
		for _, s := range inputs {
			if !utf8.ValidString(s) {
				continue
			}
			c.line(map[string]any{"call": "regex", "prog": map[string]any{"start": x.Start, "prog": x.Prog}, "in": s, "want": re.MatchString(s)})
		}
	}
	pr := projectFrom(t, evalFuzzObject)
	ids, _, _ := evalRegexRules(t, pr.Contexts[0].Objects[1], pats[:len(pats)-len(pats)/2])
	c.bundle("regex", pr)
	for _, id := range ids {
		for _, s := range []string{"", "ab", "xy", "héllo K\n1", "😀b"} {
			c.testRule("regex", id, map[string]any{"s": s})
		}
	}
}

// sorts: sort.Slice's order and comparisons on doubles (NaN, ±0 and ties
// among them), which the TypeScript copy must make too.
func (c *tsCorpus) sorts() {
	r := rand.New(rand.NewPCG(9, 2026))
	for _, n := range []int{0, 2, 12, 13, 50, 64, 200, 300} {
		for shape := range 5 {
			keys := make([]float64, n)
			for i := range keys {
				switch shape {
				case 0:
					keys[i] = float64(i % 5)
				case 1:
					keys[i] = float64(n - i)
				case 2:
					keys[i] = 1
				case 3:
					keys[i] = []float64{math.NaN(), 0, 1, 2}[r.IntN(4)]
				default:
					keys[i] = float64(r.IntN(4))
				}
			}
			idx := make([]int, n)
			for i := range idx {
				idx[i] = i
			}
			calls := [][2]int{}
			sort.Slice(idx, func(i, j int) bool {
				calls = append(calls, [2]int{idx[i], idx[j]})
				a, b := keys[idx[i]], keys[idx[j]]
				return !math.IsNaN(a) && !math.IsNaN(b) && a < b
			})
			typed := make([]any, n)
			for i, k := range keys {
				if math.IsNaN(k) {
					typed[i] = map[string]any{"num": "NaN"}
				} else {
					typed[i] = map[string]any{"num": k}
				}
			}
			c.line(map[string]any{"call": "sort", "keys": typed, "want": map[string]any{"order": idx, "calls": calls}})
		}
	}
	// A comparator that is always true: every partition unbalanced, so the
	// heap sort fallback runs.
	for _, n := range []int{64, 200} {
		idx := make([]int, n)
		typed := make([]any, n)
		for i := range idx {
			idx[i], typed[i] = i, map[string]any{"num": float64(i)}
		}
		calls := [][2]int{}
		sort.Slice(idx, func(i, j int) bool {
			calls = append(calls, [2]int{idx[i], idx[j]})
			return true
		})
		c.line(map[string]any{"call": "sort", "always": true, "keys": typed, "want": map[string]any{"order": idx, "calls": calls}})
	}
}

// Bombs: nested comprehensions over the payload's largest list, a
// quadratic string search, sorts by long string keys and regular
// expressions over long strings are stopped by the step budget
// (too_costly), whatever the work they would be; none runs to the end.
// The sorts by string keys (each comparison charged its scan) and the
// counted repetitions (each thread the VM adds charged) were under the
// budget before their charges were.
func TestEval_ComprehensionAndStringBombsAreCostly(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalFuzzObject)
	o := p.Contexts[0].Objects[1]
	xs := make([]any, 1000)
	for i := range xs {
		xs[i] = int64(i)
	}
	ab := map[string]any{"xs": xs, "s": strings.Repeat("ab", 16000)}
	// 1024 elements and two 27 KB strings that differ in the last byte
	long := strings.Repeat("q", 27<<10)
	xs2 := make([]any, 1024)
	for i := range xs2 {
		xs2[i] = int64(i)
	}
	sorts := map[string]any{"xs": xs2, "s": long + "a", "total": map[string]any{"amount": int64(1), "cur": long + "b"}}
	letters := map[string]any{"s": strings.Repeat("abcdefghijklmnopqrstuvwxy", 304)} // 7600 bytes, no z
	bombs := []struct {
		src     string
		payload map[string]any
	}{
		{"xs.all(a, xs.all(b, xs.all(c, a + b + c >= 0)))", ab},
		{"xs.map(a, xs.map(b, xs.map(c, c))).size() > 0", ab},
		{"xs.exists(a, xs.filter(b, xs.exists(c, a + b + c < 0)).size() > 0)", ab},
		{"xs.sortBy(a, xs.map(b, xs.filter(c, c > b).size()).sum() - a).size() > 0", ab},
		{"s.indexOf(s.substring(1)) >= 0 && s.lastIndexOf(s.substring(2)) >= 0 && s.indexOf(s.substring(3)) >= 0", ab},
		{"s.matches('[a-c]{1000}x')", ab},
		{"xs.map(a, xs.sortBy(b, (a + b) % 1024 < 512 ? s : total.cur)).size() > 0", sorts},
		{"xs.sortBy(b, b % 2 == 0 ? s : total.cur).size() > 0", sorts},
		{"[s, total.cur, s, total.cur, s, total.cur, s, total.cur].sort().size() > 0 && xs.all(a, [s, total.cur].sort().size() > 0)", sorts},
		{"xs.all(a, {s: a}[s] == a)", sorts},
		{"xs.all(a, s in {s: a, total.cur: a})", sorts},
		{"s.matches('[a-z]{0,1000}[a-z]{0,900}z')", letters},
	}
	for i, b := range bombs {
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("B-%d", i), Expression: b.src})
	}
	ev, _ := evalBundle(t, p)
	for i, b := range bombs {
		got, err := ev.TestRule(fmt.Sprintf("B-%d", i), b.payload)
		require.NoError(t, err)
		require.NotNil(t, got.Error, "%s: %s", b.src, got.Result)
		assert.Equal(t, evalrt.KindTooCostly, got.Error.Kind, b.src)
	}
}

// A pattern that is not RE2 and one past the program caps: the
// evaluator's field issues are CheckInstance's, kind for kind, but for the
// refused one (unsupported, never no issue).
func TestEval_PatternsNotRE2OrPastTheCaps(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: Pt
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: bad, type: string, pattern: '('}
          - {name: huge, type: string, pattern: '[ab]{1000}[cd]{1000}[ef]{1000}[gh]{1000}[ij]{200}'}
          - {name: fine, type: string, pattern: '^[A-Z]{2}$'}
`)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	o := p.Contexts[0].Objects[0]
	for _, pl := range []map[string]any{{"bad": "x"}, {"huge": "a"}, {"fine": "AB"}, {"fine": "ab"}, {"bad": "", "huge": "", "fine": ""}} {
		fields, err := model.CheckInstance(context.Background(), p, or.sc, o, evalWireModel(t, pl))
		require.NoError(t, err)
		got, err := ev.CheckObject("Pt.Thing", evalWire(t, pl))
		require.NoError(t, err)
		var theirs, mine []evalIssue
		for _, is := range fields.Issues {
			if is.Path != "huge" {
				theirs = append(theirs, evalIssue{is.Path, is.Kind})
			}
		}
		huge := false
		for _, is := range got.Fields {
			if is.Path == "huge" {
				assert.Equal(t, "unsupported", is.Kind, "%v", pl)
				huge = true
				continue
			}
			mine = append(mine, evalIssue{is.Path, is.Kind})
		}
		assert.Equal(t, theirs, mine, "%v", pl)
		_, hasHuge := pl["huge"]
		assert.Equal(t, hasHuge, huge, "%v", pl)
	}
}

// budgetExt: at the edge of the step budget, the comprehensions, the
// extensions' charges, matches' charge (the threads its VM adds), sorts by
// long strings and long map keys must give too_costly in both runtimes
// alike: for each rule, the list length (or string repeat) where
// Go turns too costly, found by bisection, and its neighbours.
func (c *tsCorpus) budgetExt(t *testing.T) {
	p := projectFrom(t, evalFuzzObject)
	o := p.Contexts[0].Objects[1]
	rules := [][2]string{
		{"C-1", "xs.map(a, xs.filter(b, b < a).size()).size() >= 0"},
		{"C-2", "xs.all(a, xs.exists(b, b == a))"},
		{"C-3", "xs.sortBy(a, -a).distinct().size() >= 0"},
		{"C-4", "[xs, xs].flatten().sort().reverse().slice(0, 1).size() == 1 && xs.hasAll(xs)"},
		{"C-5", "s.split('').size() >= 0 && s.indexOf(s.substring(1)) >= -1 && s.upperAscii().size() >= 0"},
		{"C-6", "s.matches('(a|é)+x') || s.lastIndexOf('\U0001F600') >= -1"},
		{"C-7", "s.matches('[aé😀]{0,300}[a😀]{0,200}x')"},
		{"C-8", "s.split('😀').map(p, p + s).sortBy(x, x).size() >= 0"},
		{"C-9", "s.split('😀').all(p, {p + s: 1}[p + s] == 1 && p + s in {s: 2})"},
	}
	for _, r := range rules {
		o.Rules = append(o.Rules, &model.Rule{ID: r[0], Expression: r[1]})
	}
	ev := c.bundle("budget-e3", p)
	text := "aé\U0001F600" // 1, 2 and 4 bytes
	payload := func(id string, k int) map[string]any {
		if id >= "C-5" {
			return map[string]any{"s": strings.Repeat(text, k)}
		}
		xs := make([]any, k)
		for i := range xs {
			xs[i] = int64((i * 7919) % (k + 1))
		}
		return map[string]any{"xs": xs}
	}
	for _, r := range rules {
		id := r[0]
		costly := func(k int) bool {
			res, err := ev.TestRule(id, payload(id, k))
			require.NoError(t, err)
			require.NotEqual(t, evalrt.ResultUnsupported, res.Result, "%s: %v", id, res.Error)
			return res.Error != nil && res.Error.Kind == evalrt.KindTooCostly
		}
		lo, hi := 1, 1024
		if id >= "C-5" {
			hi = (evalrt.MaxPayloadBytes - 64) / len(text)
		}
		require.False(t, costly(lo), id)
		if !costly(hi) {
			c.testRule("budget-e3", id, payload(id, hi))
			continue
		}
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if costly(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		for _, k := range []int{lo - 1, lo, hi, hi + 1} {
			c.testRule("budget-e3", id, payload(id, k))
		}
	}
}
