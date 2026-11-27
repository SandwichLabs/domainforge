package gen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evalRefusalPhrases maps each reason the eval target's lowering gives
// (its text, or a format's text up to its first verb) to the phrase both
// docs' refusal lists carry for it.
var evalRefusalPhrases = map[string]string{
	"it nests more than %d levels":                                           "nesting past 512 levels",
	"a type that nests too deeply":                                           "nesting past 512 levels",
	"it names a constant":                                                    "a constant",
	"it reads a value whose type does not resolve (dyn)":                     "whose type does not resolve",
	"it names a qualified identifier":                                        "a qualified identifier",
	"optional list elements":                                                 "optional values (list elements and map entries)",
	"optional map entries":                                                   "optional values (list elements and map entries)",
	"a map literal whose keys are not all strings, ints, uints or bools":     "a map literal whose keys are not all strings, ints, uints or bools",
	"an object built in the expression":                                      "building an object",
	"an expression of an unknown kind":                                       "an expression of an unknown kind or of no known type",
	"an expression of no known type":                                         "an expression of an unknown kind or of no known type",
	"a literal of a type the evaluator does not support (bytes)":             "bytes",
	"bytes are not supported":                                                "bytes",
	"the call of %s names no overload":                                       "a call naming no overload",
	"an index with other than two arguments":                                 "an index with other than two arguments",
	"an index of an unknown type":                                            "an index of a dynamic or unknown type",
	"an index of a dynamic type":                                             "an index of a dynamic or unknown type",
	"%s of a dyn value, which could need overloads the evaluator lacks (%s)": "a call on a `dyn` argument that could dispatch to an overload the evaluator lacks",
	"%s (overload %s) is not supported":                                      "any other overload the evaluator lacks",
	"type() is not supported":                                                "`type()` and type values",
	"type values are not supported":                                          "`type()` and type values",
	"values of type %s are not supported":                                    "values of any other type",
	"a timestamp getter whose zone is chosen at run time":                    "whose zone is chosen at run time",
	"a timestamp getter whose zone is not a string literal":                  "zone is not a string literal",
	"a timestamp getter with the zone name %q (its answer depends on the host's tz database or zone)": "a literal without a `:` other than `'UTC'` and `''`",
	"a two-variable comprehension":                                                         "two-variable comprehensions",
	"map or filter over a range that is not a list (its order is not defined)":             "`map` or `filter` over a range that is not a list by type",
	"matches with a pattern that is not a literal":                                         "`matches` with a pattern that is not a literal",
	"a regular expression of more than %d instructions":                                    "4096 instructions",
	"a regular expression past the evaluator's caps (%d instructions, %d rune ranges): %v": "16384 rune ranges",
	"expressions cannot be checked here":                                                   "no expression checker",
	"the object has a field named ":                                                        "a field named `self` or `event`",
}

// evalReasonFuncs are the functions whose returned strings are reasons.
var evalReasonFuncs = []string{"indexRefused", "evalOverloadReason", "evalOverloadFamily", "evalTypeRefusedAt",
	"evalZoneArg", "evalZone", "evalRegex", "evalRegexText"}

// evalReasonText is a reason expression's text: a string literal, a
// Sprintf's format, or a concatenation's first literal ("" for others).
func evalReasonText(t *testing.T, e ast.Expr) string {
	t.Helper()
	for {
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return ""
			}
			s, err := strconv.Unquote(x.Value)
			require.NoError(t, err)
			return s
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Sprintf" || len(x.Args) == 0 {
				return ""
			}
			e = x.Args[0]
		case *ast.BinaryExpr:
			e = x.X
		default:
			return ""
		}
	}
}

// evalReasonExprs are the reasons n gives: refuse's argument, a reason
// function's last result, what is assigned to Unsupported or shadow.
func evalReasonExprs(n ast.Node, reasonFunc bool) []ast.Expr {
	switch x := n.(type) {
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "refuse" && len(x.Args) == 1 {
			return x.Args
		}
	case *ast.ReturnStmt:
		if reasonFunc && len(x.Results) > 0 {
			return x.Results[len(x.Results)-1:]
		}
	case *ast.AssignStmt:
		var r []ast.Expr
		for i, l := range x.Lhs {
			sel, isSel := l.(*ast.SelectorExpr)
			id, isID := l.(*ast.Ident)
			if (isSel && sel.Sel.Name == "Unsupported" || isID && id.Name == "shadow") && i < len(x.Rhs) {
				r = append(r, x.Rhs[i])
			}
		}
		return r
	}
	return nil
}

// evalCodeReasons reads the reasons the lowering gives from its source.
func evalCodeReasons(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	fs := token.NewFileSet()
	for _, name := range []string{"eval_lower.go", "eval_lower_comp.go", "eval_zone.go", "eval.go", "eval_machines.go"} {
		f, err := parser.ParseFile(fs, name, nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			reasonFunc := slices.Contains(evalReasonFuncs, fd.Name.Name)
			ast.Inspect(fd, func(n ast.Node) bool {
				for _, e := range evalReasonExprs(n, reasonFunc) {
					if s := evalReasonText(t, e); s != "" {
						out[s] = true
					}
				}
				return true
			})
		}
	}
	return out
}

// evalRefusalList is a doc's refusal list, its whitespace folded.
func evalRefusalList(t *testing.T, doc, start, end string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", doc))
	require.NoError(t, err)
	s := string(data)
	a := strings.Index(s, start)
	require.GreaterOrEqual(t, a, 0, "%s has its refusal list", doc)
	b := strings.Index(s[a:], end)
	require.Positive(t, b, "%s's refusal list ends", doc)
	return regexp.MustCompile(`\s+`).ReplaceAllString(s[a:a+b], " ")
}

// Both docs' refusal lists (generation.md, eval; project-behaviour.md,
// Refused by name) name every reason the lowering gives, and the table
// above holds no reason the code no longer gives.
func TestEval_RefusalListsMatchTheCode(t *testing.T) {
	t.Parallel()
	code := evalCodeReasons(t)
	require.NotEmpty(t, code)
	for r := range code {
		assert.Contains(t, evalRefusalPhrases, r, "a reason the docs' refusal lists do not name: add it to both, and here")
	}
	for r := range evalRefusalPhrases {
		assert.True(t, code[r], "no longer a reason in the code: %q", r)
	}
	lists := map[string]string{
		"generation.md":        evalRefusalList(t, "generation.md", "The final list of what is refused, by name", "`replace`, `join`"),
		"project-behaviour.md": evalRefusalList(t, "project-behaviour.md", "- **Refused by name**", "### What the evaluator's results add"),
	}
	for doc, list := range lists {
		for r, phrase := range evalRefusalPhrases {
			assert.Contains(t, list, phrase, "%s's refusal list names %q (%s)", doc, phrase, r)
		}
	}
}
