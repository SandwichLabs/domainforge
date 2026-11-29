package model

// CheckInstance: whether a state is a valid instance of an object
// (docs/project-behaviour.md, Checking an instance), and the object's
// rules on it as the simulator's baseline evaluates them.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

// The kinds of an instance issue.
const (
	IssueRequired   = "required"
	IssueNull       = "null"
	IssueType       = "type"
	IssueScale      = "scale"
	IssueEnum       = "enum"
	IssueConstraint = "constraint" // a constraint whose CEL does not type-check
	// IssueConstraintError is a constraint whose evaluation erred on the
	// value (too costly): neither held nor broken.
	IssueConstraintError = "constraint_error"
	// IssueFormat is a value not valid in its format (uuid, uri, email).
	IssueFormat = "format"
	// min, max, min_length, max_length and pattern are the Constraint* kinds.
)

// MaxInstanceIssues is the most issues CheckInstance lists.
const MaxInstanceIssues = 1000

// MaxIssueMessage bounds one issue's message, and maxIssueQuote the model
// text (a compile error, an evaluation error) a message quotes: with up to
// MaxInstanceIssues issues, model text must not be repeated whole.
const (
	MaxIssueMessage = 1024
	maxIssueQuote   = 256
)

// InstanceIssue is one way a state is not a valid instance.
type InstanceIssue struct {
	Path    string `json:"path" jsonschema:"where: a field (quantity), a field of an embedded object (total.amount), a list element (lines[0].price)"`
	Kind    string `json:"kind" jsonschema:"required, null, type, scale, enum, min, max, min_length, max_length, pattern, format (not a valid uuid, uri or email), constraint (a constraint that does not type-check) or constraint_error (its evaluation erred on the value: neither held nor broken)"`
	Message string `json:"message" jsonschema:"what is wrong, for people"`
}

// InstanceFields is CheckInstance's result.
type InstanceFields struct {
	Issues []InstanceIssue
	// Truncated says issues past MaxInstanceIssues were left out.
	Truncated bool
	// Unconverted are the top-level fields holding a value that does not
	// convert (a type or scale issue anywhere inside), sorted.
	Unconverted []string
}

// CheckInstance checks payload against o's fields: presence of required
// and identity fields, null, conversion to the declared types, enum and
// the constraints (as rule test's CEL), at every level. The payload must be
// within the payload limits (a *LimitError otherwise).
func CheckInstance(ctx context.Context, p *Project, sc *Scope, o *Object, payload map[string]any) (InstanceFields, error) {
	if err := CheckPayload(PayloadOrEmpty(payload), "the payload"); err != nil {
		return InstanceFields{}, &LimitError{err.Error()}
	}
	ic := &instanceChecker{ctx: ctx, r: Resolve(p), sc: sc, bad: map[string]bool{}}
	ic.object(o, PayloadOrEmpty(payload), "", "")
	out := InstanceFields{Issues: ic.issues, Truncated: ic.truncated, Unconverted: []string{}}
	if out.Issues == nil {
		out.Issues = []InstanceIssue{}
	}
	for k := range ic.bad {
		out.Unconverted = append(out.Unconverted, k)
	}
	slices.Sort(out.Unconverted)
	return out, nil
}

type compiledPart struct {
	kind  string
	check *Check
	why   string // why it does not compile
}

type instanceChecker struct {
	ctx       context.Context
	r         *Resolution
	sc        *Scope
	vars      map[*Object]objectVars // InstanceVars and their key, by object, built once a check
	issues    []InstanceIssue
	truncated bool
	// bad are the top-level fields with a value that does not convert;
	// unconverted counts such values (listed or not).
	bad         map[string]bool
	unconverted int
	// drop, when set, says a field's constraint and constraint_error
	// issues are left out (another problem has them: valueCheck's).
	drop func(o *Object, f *Field) bool
	// budget: a done ctx stops the constraints (cut) instead of an
	// evaluation's error becoming a constraint_error (valueCheck's).
	budget bool
	cut    bool
}

func (ic *instanceChecker) add(path, kind, format string, args ...any) {
	if len(ic.issues) >= MaxInstanceIssues {
		ic.truncated = true
		return
	}
	ic.issues = append(ic.issues, InstanceIssue{Path: path, Kind: kind, Message: ClipAt(fmt.Sprintf(format, args...), MaxIssueMessage)})
}

// object checks m's fields as o's; top is the top-level field m is inside
// ("" for the instance itself).
func (ic *instanceChecker) object(o *Object, m map[string]any, prefix, top string) {
	for _, f := range o.Fields {
		path := f.Name
		if prefix != "" {
			path = prefix + "." + f.Name
		}
		t := top
		if t == "" {
			t = f.Name
		}
		x, present := m[f.Name]
		if !present {
			if f.Required || f.Identity {
				what := "required"
				if !f.Required {
					what = "an identity field"
				}
				ic.add(path, IssueRequired, "%s is %s and absent", path, what)
			}
			continue
		}
		ic.field(o, f, x, path, t)
	}
}

// field checks x, the value of field f of o.
func (ic *instanceChecker) field(o *Object, f *Field, x any, path, top string) {
	if x == nil {
		ic.add(path, IssueNull, "%s is null: null is no value; leave the field out", path)
		return
	}
	t := FieldExpr(ic.r, o, f)
	converted := true
	switch t.Kind {
	case ExprList:
		xs, ok := x.([]any)
		if !ok {
			ic.typeIssue(t, x, path, top)
			return
		}
		for i, e := range xs {
			if !ic.value(o, f, *t.Elem, e, fmt.Sprintf("%s[%d]", path, i), top) {
				converted = false
			}
		}
	default:
		converted = ic.value(o, f, t, x, path, top)
	}
	if converted {
		ic.constraints(o, f, x, path)
		if !ic.cut {
			ic.formats(o, f, x, path)
		}
	}
}

// formats checks x, a converted value of field f of o, against the formats
// of f (OwnFormats, or a ref's target's): one issue per format it is not
// valid in, the type's first; on a list, each element, at its own path.
// Natively, not as CEL: the cap and the expression are bounded, so there is
// nothing to cost.
func (ic *instanceChecker) formats(o *Object, f *Field, x any, path string) {
	if !ic.sc.canCompile() {
		return // constraints are not evaluated without an engine
	}
	ffs := FieldFormats(ic.r, o, f)
	if len(ffs) == 0 {
		return
	}
	check := func(v any, at string) {
		s, ok := v.(string)
		if !ok {
			return
		}
		for _, ff := range ffs {
			if !ff.Valid(s) {
				ic.add(at, IssueFormat, "%s: %s", at, ff.Message(ff.Of))
			}
		}
	}
	if xs, ok := x.([]any); ok {
		for i, e := range xs {
			check(e, fmt.Sprintf("%s[%d]", path, i))
		}
		return
	}
	check(x, path)
}

// value checks one value (a field's, or a list element's) of type t,
// reporting null, conversion and enum issues and recursing into an
// embedded object; it reports whether the value converted.
func (ic *instanceChecker) value(o *Object, f *Field, t ExprType, x any, path, top string) bool {
	if x == nil {
		ic.add(path, IssueNull, "%s is null: null is no value; leave the field out", path)
		return true
	}
	switch t.Kind {
	case ExprDyn:
		return true
	case ExprObject:
		m, ok := x.(map[string]any)
		if !ok {
			ic.typeIssue(t, x, path, top)
			return false
		}
		target := ic.embedded(o, f)
		if target == nil {
			return true
		}
		before := ic.unconverted
		ic.object(target, m, path, top)
		return ic.unconverted == before
	case ExprList:
		// A list of lists cannot be written as a field type.
		return true
	}
	cv, ok := ic.scalar(t, x, path, top)
	if ok && len(f.Enum) > 0 && !enumHas(t, f.Enum, cv) {
		ic.add(path, IssueEnum, "%s is %s, which is not one of its values (%s)", path, describeConverted(f, cv), enumList(f.Enum))
	}
	return ok
}

// embedded is the object an embedded field f of o holds.
func (ic *instanceChecker) embedded(o *Object, f *Field) *Object {
	ft, err := ParseType(f.Type)
	if err != nil || ft.Primitive != "" || ft.Ref {
		return nil
	}
	return ic.r.Object(o, ft.Target())
}

// scalar converts a scalar value, reporting a type or scale issue.
func (ic *instanceChecker) scalar(t ExprType, x any, path, top string) (any, bool) {
	loose := t
	loose.Scale = nil
	cv, err := ic.sc.Coerce(loose, x, path)
	if err != nil {
		ic.typeIssue(t, x, path, top)
		return nil, false
	}
	if t.Scale != nil {
		if d, isDec := cv.(decimal.Decimal); isDec && d.Places() > *t.Scale {
			_, err := ic.sc.Coerce(t, x, path)
			msg := fmt.Sprintf("%s: %s has more places than its scale %d", path, d, *t.Scale)
			if err != nil {
				msg = err.Error()
			}
			ic.add(path, IssueScale, "%s", msg)
			ic.bad[top] = true
			ic.unconverted++
			return nil, false
		}
	}
	return cv, true
}

func (ic *instanceChecker) typeIssue(t ExprType, x any, path, top string) {
	msg := fmt.Sprintf("%s: the payload gives %s, which is not of its type", path, describeValue(x))
	if _, err := ic.sc.Coerce(t, x, path); err != nil {
		msg = err.Error()
	}
	ic.add(path, IssueType, "%s", msg)
	ic.bad[top] = true
	ic.unconverted++
}

// constraints evaluates f's constraints, one at a time, on {f: x}: the
// CEL rule test runs, less its !has(self.f) guard (x is present).
func (ic *instanceChecker) constraints(o *Object, f *Field, x any, path string) {
	parts := ic.compiled(o, f)
	if len(parts) == 0 {
		return
	}
	vars := map[string]any{f.Name: x}
	dropped := func() bool { return ic.drop != nil && ic.drop(o, f) }
	for _, part := range parts {
		if part.check == nil {
			if !dropped() {
				ic.add(path, IssueConstraint, "%s: its %s constraint cannot be checked: %s", path, part.kind, ClipAt(part.why, maxIssueQuote))
			}
			continue
		}
		if ic.budget && ic.ctx.Err() != nil {
			ic.cut = true
			return
		}
		ok, err := part.check.Eval(ic.ctx, vars)
		switch {
		case err != nil && ic.budget && ic.ctx.Err() != nil:
			ic.cut = true // the budget's, not the value's
			return
		case err != nil && dropped():
		case err != nil:
			ic.add(path, IssueConstraintError, "%s: its %s constraint could not be evaluated, so it is neither held nor broken: %s",
				path, part.kind, ClipAt(err.Error(), maxIssueQuote))
		case !ok:
			ic.add(path, part.kind, "%s: %s", path, constraintBroken(f, part.kind))
		}
	}
}

func constraintBroken(f *Field, kind string) string {
	switch kind {
	case ConstraintMin:
		return "it is below its min " + formatBound(*f.Min)
	case ConstraintMax:
		return "it is above its max " + formatBound(*f.Max)
	case ConstraintMinLength:
		return "it is shorter than its min_length " + strconv.Itoa(*f.MinLength)
	case ConstraintMaxLength:
		return "it is longer than its max_length " + strconv.Itoa(*f.MaxLength)
	}
	return "it does not match its pattern " + strconv.Quote(Clip(f.Pattern))
}

func formatBound(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// compiled is f's constraints compiled, each over o's fields (once per
// scope: Scope.Compile). Not as ConstraintCheck: its !has(self.f) holds
// for an absent field, which is never evaluated here, and a field named
// self would break it.
func (ic *instanceChecker) compiled(o *Object, f *Field) []compiledPart {
	cps := ConstraintParts(f)
	if len(cps) == 0 {
		return nil
	}
	var parts []compiledPart
	ov, ok := ic.vars[o]
	if !ok && ic.sc.canCompile() {
		ov.vars = InstanceVars(ic.r, o)
		ov.key = ic.sc.typesKey(ov.vars)
		if ic.vars == nil {
			ic.vars = map[*Object]objectVars{}
		}
		ic.vars[o] = ov
	}
	for _, part := range cps {
		cp := compiledPart{kind: part.Kind}
		if !ic.sc.canCompile() {
			cp.why = "constraints cannot be evaluated here"
		} else if e, iss := ic.sc.compileKeyed(ov.key, ov.vars, part.Expr); len(iss) > 0 {
			cp.why = iss[0].Message
		} else {
			cp.check = e
		}
		parts = append(parts, cp)
	}
	return parts
}

// objectVars are an object's InstanceVars with their typesKey.
type objectVars struct {
	vars []ExprVar
	key  string
}

// InstanceVars are the variables a constraint of o's fields sees: the
// fields (a field's constraint reads only its own). The eval target
// compiles the constraints over them too.
func InstanceVars(r *Resolution, o *Object) []ExprVar {
	vars := make([]ExprVar, 0, len(o.Fields))
	for _, f := range o.Fields {
		vars = append(vars, ExprVar{Name: f.Name, Type: FieldExpr(r, o, f)})
	}
	return vars
}

// enumList writes an enum for a message: its first five values, each
// clipped and quoted, and how many more.
func enumList(enum []string) string {
	var out []string
	for i, e := range enum {
		if i == 5 {
			out = append(out, fmt.Sprintf("and %d more", len(enum)-i))
			break
		}
		out = append(out, strconv.Quote(Clip(e)))
	}
	return strings.Join(out, ", ")
}

// describeConverted says a converted value for a message, by f's type:
// the decimal 0.05, the date 2024-03-01, the duration 1h30m0s.
func describeConverted(f *Field, v any) string {
	switch x := v.(type) {
	case string:
		return describeValue(x)
	case int64:
		return "the integer " + strconv.FormatInt(x, 10)
	case float64:
		return "the number " + strconv.FormatFloat(x, 'g', -1, 64)
	case decimal.Decimal:
		return "the decimal " + ClipAt(x.String(), 40)
	case bool:
		return "the boolean " + strconv.FormatBool(x)
	case time.Time:
		if strings.HasSuffix(f.Type, "date") {
			return "the date " + x.UTC().Format(time.DateOnly)
		}
		return "the datetime " + x.UTC().Format(time.RFC3339Nano)
	case time.Duration:
		return "the duration " + x.String()
	}
	return describeValue(v)
}

// enumHas reports whether the converted value v equals one of enum's
// values read as t's type (EnumValueFits's parsers; a value that does not
// read matches nothing).
func enumHas(t ExprType, enum []string, v any) bool {
	for _, e := range enum {
		if enumEqual(t, e, v) {
			return true
		}
	}
	return false
}

// EnumValue is the enum value e read as t's type, by the parsers
// CheckInstance compares with: a string, an int64, a float64, a
// decimal.Decimal, a bool, a time.Time or a time.Duration; false when it
// does not read as t (it then matches nothing). The eval target writes an
// enum's values with it.
func EnumValue(t ExprType, e string) (any, bool) {
	switch t.Kind {
	case ExprString:
		return e, true
	case ExprInt:
		if !EnumValueFits("integer", e) {
			return nil, false
		}
		n, err := strconv.ParseInt(e, 10, 64)
		return n, err == nil
	case ExprDouble:
		if !EnumValueFits("number", e) {
			return nil, false
		}
		f, err := strconv.ParseFloat(e, 64)
		return f, err == nil
	case ExprDecimal:
		if !EnumValueFits("decimal", e) {
			return nil, false
		}
		d, err := decimal.Parse(e)
		return d, err == nil
	case ExprBool:
		b, err := strconv.ParseBool(e)
		return b, err == nil
	case ExprTimestamp:
		ts, err := coerceTime(e, "")
		x, ok := ts.(time.Time)
		return x, err == nil && ok
	case ExprDuration:
		d, err := time.ParseDuration(e)
		return d, err == nil
	}
	return nil, false
}

func enumEqual(t ExprType, e string, v any) bool {
	want, ok := EnumValue(t, e)
	if !ok {
		return false
	}
	switch w := want.(type) {
	case decimal.Decimal:
		x, ok := v.(decimal.Decimal)
		return ok && x.Cmp(w) == 0
	case time.Time:
		x, ok := v.(time.Time)
		return ok && x.Equal(w)
	case string, int64, float64, bool, time.Duration:
		return v == want
	}
	return false
}

// InstanceRule is one of the object's rules on a state, as the
// simulator's baseline evaluates it (evalRule).
type InstanceRule struct {
	ID           string   `json:"id" jsonschema:"the rule's ID: R-001"`
	Severity     string   `json:"severity" jsonschema:"error, warning or info"`
	Message      string   `json:"message" jsonschema:"what the rule says"`
	Requirements []string `json:"requirements" jsonschema:"the requirements it links"`
	Result       string   `json:"result" jsonschema:"pass, fail, error (it could not be evaluated, or does not type-check), unchecked (evaluating it needed a field the state leaves out, or it reads one that does not convert) or prose (it has no expression)"`
	Error        string   `json:"error,omitempty" jsonschema:"with error: why"`
	Missing      []string `json:"missing,omitempty" jsonschema:"with unchecked: the field the state leaves out that evaluating it needed, or the fields it reads that do not convert, sorted"`
	// Limit marks an Error that is the engine's cost or time limit
	// (ErrEvalLimit). Not on the wire.
	Limit bool `json:"-"`
}

// Rule results beyond pass, fail and error.
const (
	ResultUnchecked = "unchecked"
	ResultProse     = "prose"
)

// InstanceRules evaluates o's rules on payload as the simulator's baseline
// does (evalRule), with the top-level fields in drop left out (they do
// not convert: a rule that reads one is unchecked, not evaluated). The
// payload must be within the payload limits.
func InstanceRules(ctx context.Context, p *Project, sc *Scope, c *Context, o *Object, payload map[string]any, drop []string) ([]InstanceRule, error) {
	state := make(map[string]any, len(payload))
	for k, v := range payload {
		if !slices.Contains(drop, k) {
			state[k] = v
		}
	}
	s := newSimulator(ctx, Resolve(p), sc, c, o, nil, &simBudget{})
	s.dropped = drop
	out := []InstanceRule{}
	var obj map[string]any
	if sc != nil {
		var err error
		if obj, err = s.bindObject(state); err != nil {
			return nil, err
		}
	}
	for _, rl := range o.Rules {
		ir := InstanceRule{ID: rl.ID, Severity: rl.Severity, Message: rl.Message, Requirements: slices.Clone(rl.Requirements)}
		if ir.Severity == "" {
			ir.Severity = "error"
		}
		if ir.Requirements == nil {
			ir.Requirements = []string{}
		}
		switch {
		case strings.TrimSpace(rl.Expression) == "":
			ir.Result = ResultProse
		case sc == nil:
			ir.Result, ir.Error = ResultError, "rules cannot be evaluated here"
		default:
			limits := s.limits
			res, why := s.evalRule(rl, obj)
			ir.Result, ir.Error, ir.Limit = res, why, s.limits > limits
			if res == ResultUnchecked {
				ir.Missing = slices.Clone(s.unchecked[rl])
			}
		}
		out = append(out, ir)
	}
	return out, nil
}
