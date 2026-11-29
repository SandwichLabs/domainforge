package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Effects (docs/project-behaviour.md, Effects): a transition sets fields of
// its object as it fires, each a CEL expression over the guard's
// variables, all evaluated on the object before the transition. And a
// flow instance's with: values, the fields it starts with.

// Problem codes for effects and with: values.
const (
	CodeEffectUnknownField = "machine.effect_unknown_field"
	CodeEffectStatus       = "machine.effect_status"
	CodeEffectIdentity     = "machine.effect_identity"
	CodeEffectType         = "machine.effect_type"
	CodeEffectConflict     = "machine.effect_conflict"
	CodeWithUnknownField   = "flow.with_unknown_field"
	CodeWithValue          = "flow.with_value"
	CodeWithStatus         = "flow.with_status"
)

// effectsMap reads a transition's effects in a project file: a null
// value is a key left out (absent), as null is elsewhere in the files.
func (d decoder) effectsMap(n *yaml.Node) map[string]string {
	vals := d.mapping(n, "effects")
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]string, len(vals))
	for k, v := range vals {
		if isNull(deref(v)) {
			continue
		}
		out[k] = d.str(v, "effects."+k)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EffectProblemField is a problem's Field for the effect on field f: the
// cell a front end marks.
func EffectProblemField(f string) string { return "effects/" + f }

// statusFields are the status fields of o's machines.
func statusFields(o *Object) map[string]bool {
	out := map[string]bool{}
	for _, m := range o.Machines {
		if m.Field != "" {
			out[m.Field] = true
		}
	}
	return out
}

// EffectTarget says why field name of o cannot be an effect's target, as
// a problem code and message ("" when it can): it is no field of o, the
// status field of one of its machines, or an identity.
func EffectTarget(o *Object, name string) (string, string) {
	f := FieldNamed(o, name)
	switch {
	case f == nil:
		return CodeEffectUnknownField, fmt.Sprintf("%s has no field %s", o.Name, name)
	case statusFields(o)[name]:
		return CodeEffectStatus, fmt.Sprintf("%s.%s is the status field of a machine: a transition sets its own, and no effect may set one", o.Name, name)
	case f.Identity:
		return CodeEffectIdentity, fmt.Sprintf("%s.%s is an identity field; an effect cannot change an identity", o.Name, name)
	}
	return "", ""
}

// checkEffects checks a transition's effect targets (the types are
// checkExpressions').
func (v *validator) checkEffects(c *Context, o *Object, m *Machine, t *Transition, tloc string) {
	if len(t.Effects) > MaxEffects {
		return // structural (the blocker's): one problem for the transition
	}
	for _, name := range t.EffectFields() {
		if !IsIdentifier(name) {
			continue // structural: model.invalid, from the blocker
		}
		if code, msg := EffectTarget(o, name); code != "" {
			v.add(code, contract.SeverityError, tloc, "domainforge machine transition edit "+textsafe.ShellQuote(c.Name+"."+MachineRef(o, m)+"/"+t.Key())+" --effect "+textsafe.ShellQuote(name+"="),
				"%s: the effect on %s: %s", t.Key(), name, msg)
			v.probs[len(v.probs)-1].Field = EffectProblemField(name)
		}
		if strings.TrimSpace(t.Effects[name]) == "" {
			v.add(CodeEffectType, contract.SeverityError, tloc, "", "%s: the effect on %s has no expression", t.Key(), name)
			v.probs[len(v.probs)-1].Field = EffectProblemField(name)
		}
	}
}

// checkEffectConflicts reports every pair of machines of o that set one
// field on transitions of one event: they would move together and both
// set it. Each pair is reported once, at the later machine's transition.
func (v *validator) checkEffectConflicts(c *Context, o *Object) {
	if len(o.Machines) < 2 {
		return
	}
	type writer struct {
		m *Machine
		t *Transition
	}
	type at struct {
		ev    *Object
		field string
	}
	var keys []at
	writers := map[at][]writer{}
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			ev := v.r.Object(o, t.Event)
			if ev == nil || t.Event == "" {
				continue
			}
			for _, f := range t.EffectFields() {
				k := at{ev, f}
				if writers[k] == nil {
					keys = append(keys, k)
				}
				writers[k] = append(writers[k], writer{m, t})
			}
		}
	}
	for _, k := range keys {
		ws := writers[k]
		for j, b := range ws {
			for _, a := range ws[:j] {
				if a.m == b.m {
					continue
				}
				v.add(CodeEffectConflict, contract.SeverityError, transitionLoc(c, o, b.m, b.t), "",
					"%s/%s and %s/%s both set %s.%s on %s: the machines take the event together, so only one of them may set the field",
					MachineRef(o, a.m), a.t.Key(), MachineRef(o, b.m), b.t.Key(), o.Name, k.field, b.t.Event)
				v.probs[len(v.probs)-1].Field = EffectProblemField(k.field)
			}
		}
	}
}

// checkEffectTypes type-checks a transition's effects against the fields
// they set.
func (v *validator) checkEffectTypes(sc *Scope, c *Context, o *Object, m *Machine, t *Transition) {
	if len(t.Effects) == 0 || len(t.Effects) > MaxEffects {
		return
	}
	loc := transitionLoc(c, o, m, t)
	ref := c.Name + "." + MachineRef(o, m) + "/" + t.Key()
	for _, name := range t.EffectFields() {
		f := FieldNamed(o, name)
		src := t.Effects[name]
		if f == nil || strings.TrimSpace(src) == "" {
			continue // checkEffects reported it
		}
		_, issues := CompileEffect(sc, v.r, c, o, t, f, src)
		evHint := v.eventFieldHint(o, t)
		for _, is := range issues {
			at := ""
			if is.Line > 0 {
				at = fmt.Sprintf(" (line %d, column %d)", is.Line, is.Column)
			}
			hint := evHint(is)
			if hint == "" {
				hint = "domainforge machine transition edit " + textsafe.ShellQuote(ref) + " --effect " + textsafe.ShellQuote(name+"=…")
			}
			v.add(CodeEffectType, contract.SeverityError, loc, hint,
				"%s: the effect on %s does not type-check%s: %s", t.Key(), name, at, is.Message)
			v.probs[len(v.probs)-1].Field = EffectProblemField(name)
		}
	}
}

// Effect is a compiled effect: the value of one field.
type Effect struct {
	Field string
	e     ValueExpression
	want  ExprType
	sc    *Scope
	types map[string]ExprType
}

// Bind bounds and converts the effect's variables, as Check.Bind does.
func (e *Effect) Bind(vars map[string]any) (map[string]any, error) {
	return (&Check{types: e.types, sc: e.sc}).Bind(vars)
}

// CompileEffect type-checks the effect src on field f of o, in the
// guard's scope of t: its type must be assignable to f's, and a string
// literal must be one of f's enum values when it has them.
func CompileEffect(sc *Scope, r *Resolution, c *Context, o *Object, t *Transition, f *Field, src string) (*Effect, []ExprIssue) {
	if len(src) > MaxExprBytes {
		return nil, []ExprIssue{{Message: fmt.Sprintf("an expression is at most %d bytes; this one has %d", MaxExprBytes, len(src))}}
	}
	vc, ok := sc.engine.(ValueCompiler)
	if !ok {
		return nil, []ExprIssue{{Message: "this expression checker cannot check effects"}}
	}
	want := FieldExpr(r, o, f)
	vars := GuardVars(r, c, o, t)
	e, issues := vc.CompileValue(vars, src, want)
	if len(issues) > 0 {
		return nil, issues
	}
	if k, ok := e.Constant(); ok && len(f.Enum) > 0 {
		if s, isStr := k.(string); isStr && !slices.Contains(f.Enum, s) {
			return nil, []ExprIssue{{Line: 1, Column: 1, Message: fmt.Sprintf("%q is not one of %s.%s's values (%s)", s, o.Name, f.Name, strings.Join(f.Enum, ", "))}}
		}
	}
	if len(e.Fields()) == 0 {
		// A value that reads nothing (a number, list or map literal): it
		// must be a valid value of the field, as a with: value must. CEL's
		// cost limit bounds the evaluations.
		if k, err := e.EvalValue(context.Background(), map[string]any{}); err == nil && k != nil {
			vc := newValueCheck(context.Background(), r, sc)
			if msg, _ := vc.problem(o, f, k); msg != "" {
				return nil, []ExprIssue{{Line: 1, Column: 1, Message: fmt.Sprintf("%s.%s cannot hold it: %s", o.Name, f.Name, msg)}}
			}
		}
	}
	types := make(map[string]ExprType, len(vars))
	for _, v := range vars {
		types[v.Name] = v.Type
	}
	return &Effect{Field: f.Name, e: e, want: want, sc: sc, types: types}, nil
}

// MaxExprBytes is the longest effect expression, in bytes (as the
// commands count a guard: internal/expr's limit in code points is never
// reached first).
const MaxExprBytes = 4096

// Fields lists what the effect reads.
func (e *Effect) Fields() []string { return e.e.Fields() }

// Eval evaluates the effect on bound variables (Check.Bind's) and
// converts the value to the field's type.
func (e *Effect) Eval(ctx context.Context, vars map[string]any) (any, error) {
	v, err := e.e.EvalValue(ctx, vars)
	if err != nil {
		return nil, fmt.Errorf("evaluating it failed: %w", err)
	}
	cv, err := e.sc.Coerce(e.want, v, e.Field)
	if err != nil {
		return nil, fmt.Errorf("its value does not fit the field: %w", err)
	}
	if cv == nil {
		return nil, fmt.Errorf("it gave null; an effect sets a value")
	}
	if nonFinite(cv, 0) {
		// A payload cannot carry one (ParsePayload: "not a finite
		// number"), so neither can an object, and a simulation's output
		// stays JSON.
		return nil, fmt.Errorf("its value is or holds a NaN or an infinity, which no field can hold")
	}
	return cv, nil
}

// nonFinite reports whether v is or holds a NaN or an infinite double.
func nonFinite(v any, depth int) bool {
	if depth > 2*MaxPayloadDepth+8 {
		return false // deeper than any value Coerce gives
	}
	switch x := v.(type) {
	case float64:
		return math.IsNaN(x) || math.IsInf(x, 0)
	case []any:
		for _, e := range x {
			if nonFinite(e, depth+1) {
				return true
			}
		}
	case map[string]any:
		for _, e := range x {
			if nonFinite(e, depth+1) {
				return true
			}
		}
	}
	return false
}

// checkWith checks an instance's with: values against its aggregate o.
func (v *validator) checkWith(c *Context, f *Flow, in *Instance, o *Object, at string) {
	if len(in.With) == 0 {
		return
	}
	floc := flowLoc(c, f)
	fref := c.Name + "." + f.Name
	if err := CheckPayload(in.With, "the with: of instance "+in.Name); err != nil {
		v.add(CodeWithValue, contract.SeverityError, floc, "", "flow %s: %v", f.Name, err)
		v.probs[len(v.probs)-1].Field = at + "/with"
		return
	}
	vc := v.withCheck()
	keys := make([]string, 0, len(in.With))
	for k := range in.With {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	status := statusFields(o)
	for _, k := range keys {
		fld := FieldNamed(o, k)
		hint := "domainforge flow instance edit " + textsafe.ShellQuote(fref) + " " + textsafe.ShellQuote(in.Name) + " --with " + textsafe.ShellQuote(k+"=")
		switch {
		case fld == nil:
			v.add(CodeWithUnknownField, contract.SeverityError, floc, hint, "flow %s: the instance %s starts with %s, which is not a field of %s", f.Name, in.Name, k, o.Name)
		case status[k]:
			v.add(CodeWithStatus, contract.SeverityError, floc, hint, "flow %s: the instance %s sets %s.%s, the status field of a machine: give its start instead", f.Name, in.Name, o.Name, k)
		default:
			msg, cut := vc.problem(o, fld, in.With[k])
			if cut {
				// Fail closed: a value the budget did not finish is not
				// known to fit (docs/project-behaviour.md, Instances and interruptions).
				why := BudgetRanOut
				if v.ctx.Err() != nil {
					why = "the validation was cancelled"
				}
				msg = WithUnchecked + why
			}
			if msg == "" {
				if unknown := vc.sc.UnknownKeys(FieldExpr(v.r, o, fld), in.With[k], k); len(unknown) > 0 {
					v.add(CodeUnknownPayloadKey, contract.SeverityWarning, floc, "",
						"flow %s: the instance %s starts with %s, which the model does not declare (a typo?)", f.Name, in.Name, strings.Join(unknown, ", "))
					v.probs[len(v.probs)-1].Field = at + "/with/" + k
				}
				continue
			}
			v.add(CodeWithValue, contract.SeverityError, floc, hint, "flow %s: the instance %s starts with %s: %s", f.Name, in.Name, k, msg)
		}
		v.probs[len(v.probs)-1].Field = at + "/with/" + k
	}
}

// withCheck is the validation's check of with: values, built once: over
// the expression engine's scope when there is one (else constraints are
// not evaluated), under the with: budget.
func (v *validator) withCheck() *valueCheck {
	if v.withValues != nil {
		return v.withValues
	}
	sc, err := v.exprScope()
	if sc == nil || err != nil {
		sc = &Scope{objects: ExprObjects(v.p, v.r)}
	}
	// Its own budget, from the first with: value (Options.WithBudget).
	budget := v.opts.WithBudget
	if budget == 0 {
		budget = budgetOf(v.opts)
	}
	var ctx context.Context
	if budget < 0 {
		ctx, v.withCancel = context.WithDeadline(v.ctx, time.Time{}) // spent
	} else {
		ctx, v.withCancel = context.WithTimeout(v.ctx, budget)
	}
	v.withValues = newValueCheck(ctx, v.r, sc)
	v.withValues.budget = true
	v.withValues.memo = v.opts.Cases
	return v.withValues
}

// WithUnchecked starts the flow.with_value message of a with: value whose
// constraints the validation's budget did not finish (fail closed: an
// error, so gen and --check stop); the reason follows.
const WithUnchecked = "its constraints were not checked: "

// valueCheck checks one field's value as CheckInstance's per-field check
// does (docs/project-behaviour.md, Checking an instance): a with: value,
// or a literal effect. Its constraints compile once a scope (Scope.Compile)
// and its variables once for every value it checks; issues are counted
// afresh for each value.
type valueCheck struct {
	ctx  context.Context
	r    *Resolution
	sc   *Scope
	vars map[*Object]objectVars // instanceChecker.vars, shared by its values
	bad  map[*Field]bool
	// budget: a done ctx leaves the constraints unevaluated (cut).
	budget bool
	// memo, when set, keeps the outcomes of values checked to the end.
	memo *CaseMemo
}

func newValueCheck(ctx context.Context, r *Resolution, sc *Scope) *valueCheck {
	return &valueCheck{ctx: ctx, r: r, sc: sc, vars: map[*Object]objectVars{}, bad: map[*Field]bool{}}
}

// problem says why x is not a valid value of field f of o: its first
// issue's message, and how many more, or "". cut says the budget left
// some of its constraints unevaluated.
func (vc *valueCheck) problem(o *Object, f *Field, x any) (msg string, cut bool) {
	var key [sha256.Size]byte
	keyed := false
	if vc.memo != nil {
		h := sha256.New()
		_, _ = io.WriteString(h, "with\x00")
		if vc.sc.canCompile() {
			_, _ = io.WriteString(h, "cel\x00")
		}
		writeFieldSig(h, vc.r, o, f, map[*Object]bool{})
		if writeTagged(h, x) {
			h.Sum(key[:0])
			keyed = true
			if m, ok := vc.memo.values[key]; ok {
				return m, false
			}
		}
	}
	defer func() {
		if keyed && !cut {
			vc.memo.values[key] = msg
		}
	}()
	ic := &instanceChecker{ctx: vc.ctx, r: vc.r, sc: vc.sc, vars: vc.vars, bad: map[string]bool{}, drop: vc.dropped, budget: vc.budget}
	ic.field(o, f, x, f.Name, f.Name)
	if len(ic.issues) == 0 {
		return "", ic.cut
	}
	msg = ic.issues[0].Message
	switch more := len(ic.issues) - 1; {
	case ic.truncated:
		msg += fmt.Sprintf(" (and %d or more)", more+1)
	case more > 0:
		msg += fmt.Sprintf(" (and %d more)", more)
	}
	return msg, ic.cut
}

// writeFieldSig writes what checking a value of field f of o depends
// on: f's type and constraints and, for an embedded object, each of its
// fields', recursively (an object once), and whether it is imported.
func writeFieldSig(w io.Writer, r *Resolution, o *Object, f *Field, seen map[*Object]bool) {
	opt := func(p any) string {
		switch x := p.(type) {
		case *float64:
			if x != nil {
				return strconv.FormatFloat(*x, 'g', -1, 64)
			}
		case *int:
			if x != nil {
				return strconv.Itoa(*x)
			}
		}
		return "-"
	}
	_, _ = fmt.Fprintf(w, "f%d:%s|%d:%s|%t|%t|%s|%s|%s|%s|%s|%d:%s|%q|%t;", len(f.Name), f.Name, len(f.Type), f.Type, f.Required, f.Identity,
		opt(f.Min), opt(f.Max), opt(f.MinLength), opt(f.MaxLength), opt(f.Scale), len(f.Pattern), f.Pattern, f.Enum, r.ImportOf(o) != nil)
	// The formats its values must be valid in, with the object a ref's
	// identity gives them (a ref's target can change them, not the field).
	for _, ff := range FieldFormats(r, o, f) {
		_, _ = fmt.Fprintf(w, "F%d:%s|%d:%s;", len(ff.Name), ff.Name, len(ff.Of), ff.Of)
	}
	ic := &instanceChecker{r: r}
	if t := ic.embedded(o, f); t != nil {
		if seen[t] {
			_, _ = io.WriteString(w, "^;")
			return
		}
		seen[t] = true
		_, _ = fmt.Fprintf(w, "o%d{", len(t.Fields))
		for _, g := range t.Fields {
			writeFieldSig(w, r, t, g, seen)
		}
		_, _ = io.WriteString(w, "}")
	}
}

// dropped reports whether field f of o's constraint and
// constraint_error issues belong to another problem: with no engine none
// is evaluated, and a constraint validate reports (rule.bad_constraint,
// error; a pattern model.invalid refuses) is not the value's fault. An
// imported object's fields are not validated here, so theirs stay.
func (vc *valueCheck) dropped(o *Object, f *Field) bool {
	if !vc.sc.canCompile() {
		return true
	}
	if b, ok := vc.bad[f]; ok {
		return b
	}
	b := false
	if vc.r.ImportOf(o) == nil && f.HasConstraints() {
		if len(f.Pattern) > MaxPatternLen || !utf8.ValidString(f.Pattern) {
			b = true
		} else if t, err := ParseType(f.Type); err == nil {
			s := &validator{p: vc.r.p, r: vc.r}
			s.checkFieldConstraints(&Context{}, o, f, t)
			for _, pr := range s.probs {
				if pr.Code == CodeBadConstraint && pr.Severity == contract.SeverityError {
					b = true
				}
			}
		}
	}
	vc.bad[f] = b
	return b
}

// PayloadValue writes a bound value as a payload writes it: a timestamp
// as RFC 3339, a duration as 1h30m; lists and mappings element by
// element. A value of a declared field goes through shapedValue
// (PayloadValueOf), which writes a date as its day. A simulation's output can then be given back as a payload.
func PayloadValue(v any) any {
	switch x := v.(type) {
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case time.Duration:
		return x.String()
	case decimal.Decimal:
		// A decimal result is written as its exact text: a JSON number
		// loses digits in JavaScript (project-behaviour.md, Exact decimals).
		return x.String()
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = PayloadValue(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = PayloadValue(e)
		}
		return out
	}
	return v
}

// SimChange is one value an effect changed, by path.
type SimChange struct {
	Path   string `json:"path" jsonschema:"what changed: a field (attempts), or a field of an embedded object (total.amount)"`
	Before any    `json:"before" jsonschema:"its value before the transition (null when it was absent)"`
	After  any    `json:"after" jsonschema:"its value after"`
	// Truncated marks a value over MaxSimValue bytes, cut.
	Truncated bool `json:"truncated,omitempty" jsonschema:"a value was over 256 bytes and is shown cut, as text"`
}

// changes lists what differs between two bound values at path, in field
// order for objects (o's fields, then other keys sorted): mappings key by
// key, anything else (a list, a scalar) as one change.
func changes(path string, before, after any, sh *valueShape) []SimChange {
	bm, bok := before.(map[string]any)
	am, aok := after.(map[string]any)
	if bok && aok {
		keys := map[string]bool{}
		for k := range bm {
			keys[k] = true
		}
		for k := range am {
			keys[k] = true
		}
		names := make([]string, 0, len(keys))
		for k := range keys {
			names = append(names, k)
		}
		slices.Sort(names)
		var out []SimChange
		for _, k := range names {
			out = append(out, changes(path+"."+k, bm[k], am[k], sh.field(k))...)
		}
		return out
	}
	if sameValueJSON(PayloadValue(before), PayloadValue(after)) {
		return nil
	}
	return []SimChange{{Path: path, Before: shapedValue(before, sh), After: shapedValue(after, sh)}}
}

func sameValueJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}
