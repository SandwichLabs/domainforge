package gen

// The eval target's lowering of comprehensions and of matches' literal
// patterns (docs/project-behaviour.md, Comprehensions and Regular
// expressions).

import (
	"fmt"
	"regexp/syntax"
	"slices"
	"unicode"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
)

// comprehension lowers a comprehension as cel-go expanded it. One that
// builds a list (map, filter) over a range that is not a list by type (a
// mapping, or a dyn that can hold one) is refused: its order would be Go's
// random map order (Ranges that are mappings).
func (l *evalLowering) comprehension(e ast.Expr, depth int) *evalrt.Node {
	c := e.AsComprehension()
	if c.HasIterVar2() {
		return l.refuse("a two-variable comprehension")
	}
	if at := l.a.GetType(c.AccuInit().ID()); at != nil && at.Kind() == types.ListKind {
		if rt := l.a.GetType(c.IterRange().ID()); rt == nil || rt.Kind() != types.ListKind {
			return l.refuse("map or filter over a range that is not a list (its order is not defined)")
		}
	}
	return &evalrt.Node{K: "comp", Iter: c.IterVar(), Accu: c.AccuVar(),
		Range:  l.lower(c.IterRange(), depth+1),
		Init:   l.lower(c.AccuInit(), depth+1),
		Cond:   l.lower(c.LoopCondition(), depth+1),
		Step:   l.lower(c.LoopStep(), depth+1),
		Result: l.lower(c.Result(), depth+1)}
}

// evalRegex compiles a matches call's literal pattern (its second
// argument) as regexp.Compile does, into the program the TypeScript
// runtime's Pike VM runs, case folding written out as rune ranges; a
// pattern that is not RE2 keeps its error (the call errs at run time, as
// DomainForge's does). It says why when the pattern is not a literal or
// its program is past the caps.
func evalRegex(args []ast.Expr) (*evalrt.Regex, string) {
	if len(args) != 2 || args[1].Kind() != ast.LiteralKind {
		return nil, "matches with a pattern that is not a literal"
	}
	lit, ok := args[1].AsLiteral().(types.String)
	if !ok {
		return nil, "matches with a pattern that is not a literal"
	}
	return evalRegexText(string(lit))
}

// evalRegexText is evalRegex of a pattern's text.
func evalRegexText(text string) (*evalrt.Regex, string) {
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return &evalrt.Regex{Text: text, Err: err.Error()}, ""
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil {
		return &evalrt.Regex{Text: text, Err: err.Error()}, ""
	}
	if len(prog.Inst) > evalrt.MaxRegexInsts {
		return nil, fmt.Sprintf("a regular expression of more than %d instructions", evalrt.MaxRegexInsts)
	}
	out := &evalrt.Regex{Text: text, Start: prog.Start}
	for _, in := range prog.Inst {
		ins := []int{int(in.Op), int(in.Out), 0}
		switch in.Op {
		case syntax.InstAlt, syntax.InstAltMatch:
			ins[2] = int(in.Arg)
		case syntax.InstEmptyWidth:
			ins[2] = int(in.Arg)
		case syntax.InstRune1:
			ins = append(ins, int(in.Rune[0]))
		case syntax.InstRune:
			ins = append(ins, evalRuneRanges(in)...)
		case syntax.InstMatch, syntax.InstFail:
			ins[1] = 0
		}
		out.Prog = append(out.Prog, ins)
	}
	if err := evalrt.CheckRegexProg(out); err != nil {
		return nil, fmt.Sprintf("a regular expression past the evaluator's caps (%d instructions, %d rune ranges): %v",
			evalrt.MaxRegexInsts, evalrt.MaxRegexRanges, err)
	}
	return out, ""
}

// evalRuneRanges are an InstRune's runes as sorted inclusive ranges, as
// syntax.Inst.MatchRunePos reads them: one rune with FoldCase is its
// unicode.SimpleFold orbit, one without it itself.
func evalRuneRanges(in syntax.Inst) []int {
	if len(in.Rune) == 1 {
		r0 := in.Rune[0]
		orbit := []rune{r0}
		if syntax.Flags(in.Arg)&syntax.FoldCase != 0 {
			for r1 := unicode.SimpleFold(r0); r1 != r0; r1 = unicode.SimpleFold(r1) {
				orbit = append(orbit, r1)
			}
		}
		slices.Sort(orbit)
		var out []int
		for _, r := range orbit {
			if n := len(out); n > 0 && out[n-1]+1 == int(r) {
				out[n-1] = int(r)
				continue
			}
			out = append(out, int(r), int(r))
		}
		return out
	}
	out := make([]int, len(in.Rune))
	for i, r := range in.Rune {
		out[i] = int(r)
	}
	return out
}
