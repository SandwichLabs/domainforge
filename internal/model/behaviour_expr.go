package model

// Rule and guard expressions in validation: type checks, test-case runs under a budget, and RunTest/Evaluate.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// checkExpressions type-checks every rule and guard and runs every rule's
// tests, or warns once that they could not be checked.
func (v *validator) checkExpressions(ctx context.Context, opts Options) {
	exprs := opts.Expressions
	if !hasExpressions(v.p) {
		return
	}
	if exprs == nil {
		v.add(CodeRuleUnchecked, contract.SeverityWarning, "", "", "rule and guard expressions were not checked: no expression checker was given")
		return
	}
	sc, err := v.exprScope()
	if err != nil {
		v.add(CodeRuleUnchecked, contract.SeverityWarning, "", "", "rule and guard expressions were not checked: %v", err)
		return
	}
	// One budget over every rule's cases, on top of each evaluation's
	// own limit. Cases it does not reach are not run (and not failed).
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budgetOf(opts))
	defer cancel()
	// Without a memo to share, one for this validation still runs each
	// distinct case once.
	rc := &caseRun{memo: opts.Cases}
	if rc.memo == nil {
		rc.memo = NewCaseMemo()
	}
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				v.checkRule(ctx, sc, rc, c, o, r)
			}
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					v.checkEffectTypes(sc, c, o, m, t)
					if t.Guard == "" {
						continue
					}
					v.checkGuard(sc, c, o, m, t)
				}
			}
		}
	}
	if opts.NotRun != nil {
		*opts.NotRun = rc.unrun
	}
	if rc.unrun > 0 {
		why := BudgetRanOut
		if parent.Err() != nil {
			why = "the validation was cancelled" // by its caller, not the budget
		}
		v.add(CodeRuleNotRun, contract.SeverityWarning, "", "domainforge rule test <rule-id>",
			"%d rule %s not run: %s", rc.unrun, textsafe.Plural(rc.unrun, "case", "cases"), why)
	}
}

// ValidateTimeout bounds evaluating every rule's cases in one validation
// (and, separately, the with: values' constraints).
const ValidateTimeout = 30 * time.Second

// budgetOf is a validation's budget: Options.RuleBudget, or
// ValidateTimeout.
func budgetOf(opts Options) time.Duration {
	if opts.RuleBudget > 0 {
		return opts.RuleBudget
	}
	return ValidateTimeout
}

// BudgetRanOut ends the rule.not_run warning that counts the rule cases
// a validation did not run.
const BudgetRanOut = "the validation time budget ran out"

// CaseMemo remembers rule case outcomes across validations (Options.Cases):
// keyed by the case's payload (type-tagged: 2 is not 2.0), its rule's
// expression and the types the expression sees, so a case that did not
// change gives the same outcome without being run again. Only outcomes of
// cases that ran are kept: a case one validation's budget did not reach
// runs in the next, within that one's budget. It is not safe for
// concurrent use.
type CaseMemo struct {
	outcomes map[[sha256.Size]byte]caseOutcome
	// values are with: value outcomes (valueCheck.problem's message),
	// keyed by the value and what its field's check depends on; only
	// values checked to the end are kept.
	values map[[sha256.Size]byte]string
}

// NewCaseMemo returns an empty memo.
func NewCaseMemo() *CaseMemo {
	return &CaseMemo{outcomes: map[[sha256.Size]byte]caseOutcome{}, values: map[[sha256.Size]byte]string{}}
}

type caseOutcome struct {
	res, error string
}

// caseRun runs one validation's rule cases, each distinct one once.
type caseRun struct {
	memo  *CaseMemo
	unrun int
}

// run runs case t of a rule (expression src, its variables' types
// types), or returns ran false when the validation's budget (ctx) ran out
// before or while it ran. A case that exceeds its own limit still fails.
func (rc *caseRun) run(ctx context.Context, e *Check, t *RuleTest, types, src string) (TestResult, bool) {
	h := sha256.New()
	h.Write([]byte(types + "\x00" + src + "\x00"))
	memo := writeTagged(h, t.Payload)
	var key [sha256.Size]byte
	h.Sum(key[:0])
	if o, ok := rc.memo.outcomes[key]; ok && memo {
		return TestResult{Name: t.Name, Expect: t.Expect, Result: o.res, Error: o.error, OK: o.res == t.Expect}, true
	}
	if ctx.Err() != nil {
		return TestResult{}, false
	}
	res := RunTest(ctx, e, t)
	if res.Result == ResultError && ctx.Err() != nil {
		return TestResult{}, false // cut short by the budget, not by its own limit
	}
	if memo {
		rc.memo.outcomes[key] = caseOutcome{res: res.Result, error: res.Error}
	}
	return res, true
}

// writeTagged writes a payload value to w with its type: 2 and 2.0 differ
// (an int and a double evaluate differently), as do "2" and 2. It returns
// false for a value of no payload type, which is then not remembered.
func writeTagged(w io.Writer, v any) bool {
	switch x := v.(type) {
	case nil:
		_, _ = io.WriteString(w, "n;")
	case bool:
		_, _ = fmt.Fprintf(w, "b%t;", x)
	case string:
		_, _ = fmt.Fprintf(w, "s%d:%s;", len(x), x)
	case int:
		_, _ = fmt.Fprintf(w, "i%d;", x)
	case int64:
		_, _ = fmt.Fprintf(w, "i%d;", x)
	case float64:
		_, _ = fmt.Fprintf(w, "f%x;", math.Float64bits(x))
	case decimal.Decimal:
		_, _ = fmt.Fprintf(w, "d%s;", x)
	case []any:
		_, _ = fmt.Fprintf(w, "l%d[", len(x))
		for _, e := range x {
			if !writeTagged(w, e) {
				return false
			}
		}
		_, _ = io.WriteString(w, "]")
	case map[string]any:
		keys := slices.Sorted(maps.Keys(x))
		_, _ = fmt.Fprintf(w, "m%d{", len(x))
		for _, k := range keys {
			_, _ = fmt.Fprintf(w, "%d:%s=", len(k), k)
			if !writeTagged(w, x[k]) {
				return false
			}
		}
		_, _ = io.WriteString(w, "}")
	default:
		return false
	}
	return true
}

// hasExpressions reports whether any rule or guard has an expression.
func hasExpressions(p *Project) bool {
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if slices.ContainsFunc(o.Rules, func(r *Rule) bool { return r.Expression != "" }) {
				return true
			}
			for _, m := range o.Machines {
				if slices.ContainsFunc(m.Transitions, func(t *Transition) bool { return t.Guard != "" || len(t.Effects) > 0 }) {
					return true
				}
			}
		}
	}
	return false
}

// checkRule type-checks a rule and runs its tests.
func (v *validator) checkRule(ctx context.Context, sc *Scope, rc *caseRun, c *Context, o *Object, r *Rule) {
	if r.Expression == "" {
		return
	}
	vars := RuleVars(v.r, c, o)
	e, issues := sc.Compile(vars, r.Expression)
	if v.typeErrors(ruleLoc(c, o, r), "rule "+r.ID, issues, "domainforge rule edit "+r.ID+" --expression '…'") {
		return
	}
	if e.DoubleEquality() {
		v.numberEquality(ruleLoc(c, o, r), "rule "+r.ID, c, o, e.DoubleEqualityField())
	}
	self := ExprType{Kind: ExprObject, Object: c.Name + "." + o.Name}
	types := sc.typesKey(vars)
	for i, t := range r.Tests {
		res, ran := rc.run(ctx, e, t, types, r.Expression)
		if !ran {
			rc.unrun++
		} else if !res.OK {
			v.add(CodeRuleTestFailed, contract.SeverityError, ruleLoc(c, o, r), "domainforge rule test "+r.ID,
				"rule %s: test %s expects %s but %s", r.ID, testLabel(t, i), t.Expect, res.Describe())
		}
		if keys := sc.UnknownKeys(self, PayloadOrEmpty(t.Payload), "payload"); len(keys) > 0 {
			v.add(CodeUnknownPayloadKey, contract.SeverityWarning, ruleLoc(c, o, r), "domainforge object show "+textsafe.ShellQuote(c.Name+"."+o.Name),
				"rule %s: test %s sets %s, which %s does not declare (a typo, or a renamed field?)", r.ID, testLabel(t, i), strings.Join(keys, ", "), o.Name)
		}
	}
}

// checkGuard type-checks a transition's guard.
func (v *validator) checkGuard(sc *Scope, c *Context, o *Object, m *Machine, t *Transition) {
	what := "the guard of " + MachineRef(o, m) + "/" + t.Key()
	ge, issues := sc.Compile(GuardVars(v.r, c, o, t), t.Guard)
	if !v.typeErrorsWith(transitionLoc(c, o, m, t), what, issues,
		"domainforge machine transition edit "+textsafe.ShellQuote(c.Name+"."+MachineRef(o, m)+"/"+t.Key())+" --guard '…'", v.eventFieldHint(o, t)) && ge.DoubleEquality() {
		v.numberEquality(transitionLoc(c, o, m, t), what, c, o, ge.DoubleEqualityField())
	}
}

// numberEquality suggests a decimal field where an expression compares a
// number (a binary double) with == or !=: the field it names when the
// comparison reads one of the object's by name (docs/project-format.md,
// Hints), else a placeholder.
func (v *validator) numberEquality(loc, what string, c *Context, o *Object, field string) {
	ref := "<Context.Object.field>"
	if field != "" && FieldNamed(o, field) != nil {
		ref = textsafe.ShellQuote(c.Name + "." + o.Name + "." + field)
	}
	v.add(CodeNumberEquality, contract.SeverityInfo, loc, "domainforge object field edit "+ref+" --type decimal",
		"%s compares a number with == or !=: a number is a binary double, which rarely equals what its text says (0.1 + 0.2 is not 0.3); a decimal field compares exactly", what)
}

// eventFieldHint is, for an issue reading event.F where the transition's
// event is an object of this project without F, the command that adds
// the field (docs/project-format.md, Hints); "" otherwise.
func (v *validator) eventFieldHint(o *Object, t *Transition) func(ExprIssue) string {
	return func(is ExprIssue) string {
		if is.EventField == "" {
			return ""
		}
		ev := v.r.Object(o, t.Event)
		if ev == nil || v.r.ImportOf(ev) != nil || FieldNamed(ev, is.EventField) != nil {
			return ""
		}
		ec := v.r.ContextOf(ev)
		if ec == nil {
			return ""
		}
		return "domainforge object field add " + textsafe.ShellQuote(ec.Name+"."+ev.Name) + " " + textsafe.ShellQuote(is.EventField) + " <type>"
	}
}

func (v *validator) typeErrors(loc, what string, issues []ExprIssue, hint string) bool {
	return v.typeErrorsWith(loc, what, issues, hint, nil)
}

// typeErrorsWith is typeErrors with a hint of its own for an issue that
// has one (hintFor's non-empty answer).
func (v *validator) typeErrorsWith(loc, what string, issues []ExprIssue, hint string, hintFor func(ExprIssue) string) bool {
	for _, is := range issues {
		at := ""
		if is.Line > 0 {
			at = fmt.Sprintf(" (line %d, column %d)", is.Line, is.Column)
		}
		h := hint
		if hintFor != nil {
			if own := hintFor(is); own != "" {
				h = own
			}
		}
		v.add(CodeRuleTypeError, contract.SeverityError, loc, h, "%s does not type-check%s: %s", what, at, is.Message)
	}
	return len(issues) > 0
}

// Test results.
const (
	ResultPass  = "pass"
	ResultFail  = "fail"
	ResultError = "error"
)

// TestResult is the outcome of evaluating a rule on one payload.
type TestResult struct {
	Name   string `json:"name,omitempty" jsonschema:"the test's name, if it has one"`
	Expect string `json:"expect,omitempty" jsonschema:"what the test expects: pass or fail (empty for an ad-hoc payload)"`
	Result string `json:"result" jsonschema:"pass (the rule holds), fail (it does not) or error (it could not be evaluated)"`
	OK     bool   `json:"ok" jsonschema:"the result is what the test expects (without an expectation: it could be evaluated)"`
	Error  string `json:"error,omitempty" jsonschema:"why it could not be evaluated"`
	// Limit marks an Error that is the engine's cost or time limit
	// (ErrEvalLimit): the result is not the rule's. Not on the wire.
	Limit bool `json:"-"`
	// Trace is set only when one was asked for (rule test and rule
	// report's trace); the result never comes from it.
	Trace *Trace `json:"trace,omitempty" jsonschema:"with trace: the sub-expressions' values that decided the result (docs/project-behaviour.md, Why a rule failed: traces)"`
}

// Describe says what happened, for a failed test's message.
func (t TestResult) Describe() string {
	switch t.Result {
	case ResultPass:
		return "the rule holds"
	case ResultFail:
		return "the rule does not hold"
	}
	return "it could not be evaluated: " + t.Error
}

// RunTest evaluates e on a test's payload.
func RunTest(ctx context.Context, e *Check, t *RuleTest) TestResult {
	res := Evaluate(ctx, e, ObjectVars(t.Payload))
	res.Name, res.Expect = t.Name, t.Expect
	res.OK = res.Result == t.Expect
	return res
}

// Evaluate evaluates e on vars, as a test result with no expectation.
func Evaluate(ctx context.Context, e *Check, vars map[string]any) TestResult {
	ok, err := e.Eval(ctx, vars)
	switch {
	case err != nil:
		// An evaluation that fails is never what anyone expected.
		return TestResult{Result: ResultError, Error: err.Error(), Limit: errors.Is(err, ErrEvalLimit)}
	case ok:
		return TestResult{Result: ResultPass, OK: true}
	}
	return TestResult{Result: ResultFail, OK: true}
}

// aType is a kind or type with its article: an aggregate, a value_object,
// a list OrderLine.
func aType(s string) string {
	if s != "" && strings.ContainsRune("aeiou", rune(s[0])) {
		return "an " + s
	}
	return "a " + s
}
