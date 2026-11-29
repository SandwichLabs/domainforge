package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Scope is the model's side of expression checking: an engine's scope
// (Expressions.NewScope) plus what the model knows about the types, so
// payloads are bounded and converted to the declared types here, the same
// for any engine, and the engine only ever sees well-typed values.
type Scope struct {
	engine  ExprScope
	objects map[string][]ExprField
	// compiled memoises Compile: an expression compiles once per scope,
	// whichever rule, constraint, guard or caller asks for it.
	compiled compileCache
}

// The compile cache's bounds: its entries, and an estimate of their bytes
// (each entry's key and source, plus compileEntryBytes for its program).
// Past either the cache is emptied and refills, so a scope held across
// many expressions never grows without end.
const (
	maxCompileEntries = 4096
	maxCompileBytes   = 32 << 20
	compileEntryBytes = 4 << 10
)

// compileCache maps (typesKey, source) to what the engine made of it, in
// two levels, so one object's typesKey is stored and charged once for all
// its expressions. It is safe for concurrent use. A *Check is read-only
// once made (its program, its types, its scope), so callers share one.
type compileCache struct {
	mu      sync.Mutex
	byTypes map[string]map[string]compileEntry
	entries int
	bytes   int
}

// compileEntry is one Compile's outcome: a Check, or its issues.
type compileEntry struct {
	check  *Check
	issues []ExprIssue
}

func (cc *compileCache) get(types, src string) (compileEntry, bool) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	e, ok := cc.byTypes[types][src]
	return e, ok
}

func (cc *compileCache) put(types, src string, e compileEntry) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cost := len(src) + compileEntryBytes
	inner, known := cc.byTypes[types]
	if !known {
		cost += len(types)
	}
	if cc.entries+1 > maxCompileEntries || cc.bytes+cost > maxCompileBytes {
		if known {
			cost += len(types)
		}
		cc.byTypes, cc.entries, cc.bytes, inner, known = nil, 0, 0, nil, false
		if cost > maxCompileBytes {
			return // an entry over the bound alone is never kept
		}
	}
	if _, dup := inner[src]; dup {
		return // a concurrent Compile of the same text stored it first
	}
	if cc.byTypes == nil {
		cc.byTypes = map[string]map[string]compileEntry{}
	}
	if !known {
		inner = map[string]compileEntry{}
		cc.byTypes[types] = inner
	}
	inner[src] = e
	cc.entries++
	cc.bytes += cost
}

// len is the cache's entries and charged bytes (tests).
func (cc *compileCache) len() (int, int) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.entries, cc.bytes
}

// canCompile reports whether the scope has an engine to compile
// expressions with (a scope built only to convert values has none).
func (s *Scope) canCompile() bool { return s != nil && s.engine != nil }

// NewScope builds a scope over p's object types with the given engine.
func NewScope(exprs Expressions, p *Project, r *Resolution) (*Scope, error) {
	return NewScopeFor(exprs, ExprObjects(p, r))
}

// NewScopeFor builds a scope over the given object types (ExprObjects).
func NewScopeFor(exprs Expressions, objects map[string][]ExprField) (*Scope, error) {
	sc, err := exprs.NewScope(objects)
	if err != nil {
		return nil, fmt.Errorf("build the expression scope: %w", err)
	}
	return &Scope{engine: sc, objects: objects}, nil
}

// typesKey describes the types an expression over vars sees: each
// variable's type and, for every object type it can reach, its fields.
// Two expressions with one source and one typesKey compile alike and
// convert their values alike: Compile's memo and the case memo key on it,
// so a decimal's scale and a date's mark are part of it (Bind and Coerce
// read both).
func (s *Scope) typesKey(vars []ExprVar) string {
	var b strings.Builder
	seen := map[string]bool{}
	var queue []string
	var walk func(t ExprType)
	walk = func(t ExprType) {
		b.WriteString(t.Kind)
		if t.Scale != nil {
			fmt.Fprintf(&b, "/%d", *t.Scale)
		}
		if t.Date {
			b.WriteString("/date")
		}
		switch {
		case t.Elem != nil:
			b.WriteByte('(')
			walk(*t.Elem)
			b.WriteByte(')')
		case t.Kind == ExprObject:
			b.WriteString("(" + t.Object + ")")
			if !seen[t.Object] {
				seen[t.Object] = true
				queue = append(queue, t.Object)
			}
		}
	}
	for _, v := range vars {
		b.WriteString(v.Name + ":")
		walk(v.Type)
		b.WriteByte(';')
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		fs, ok := s.objects[name]
		fmt.Fprintf(&b, "|%s %v{", name, ok)
		for _, f := range fs {
			b.WriteString(f.Name + ":")
			walk(f.Type)
			b.WriteByte(';')
		}
		b.WriteByte('}')
	}
	return b.String()
}

// Check is a compiled expression with the types of its variables.
type Check struct {
	e     Expression
	types map[string]ExprType
	sc    *Scope
}

// Compile type-checks src as a boolean expression over vars. It is
// memoised in the scope by (typesKey(vars), src): the same text over the
// same types gives the same *Check, or the same issues, however often and
// from whichever goroutine it is asked. What the engine builds depends on
// those two alone (the scope's object types are fixed), so the memo never
// changes a result or an evaluation's cost (compile_cache_test.go).
func (s *Scope) Compile(vars []ExprVar, src string) (*Check, []ExprIssue) {
	return s.compileKeyed(s.typesKey(vars), vars, src)
}

// compileKeyed is Compile with typesKey(vars) already known (key): a caller
// compiling many expressions over one set of variables builds it once.
func (s *Scope) compileKeyed(key string, vars []ExprVar, src string) (*Check, []ExprIssue) {
	if e, ok := s.compiled.get(key, src); ok {
		return e.check, slices.Clone(e.issues)
	}
	e, issues := s.engine.Compile(vars, src)
	var c *Check
	if len(issues) == 0 {
		types := make(map[string]ExprType, len(vars))
		for _, v := range vars {
			types[v.Name] = v.Type
		}
		c = &Check{e: e, types: types, sc: s}
	}
	s.compiled.put(key, src, compileEntry{check: c, issues: slices.Clone(issues)})
	return c, issues
}

// DoubleEqualityField is the object field a DoubleEquality comparison
// reads by name (validate's hint names it), "" when none or the engine
// does not say.
func (c *Check) DoubleEqualityField() string {
	d, ok := c.e.(interface{ DoubleEqualityField() string })
	if !ok {
		return ""
	}
	return d.DoubleEqualityField()
}

// DoubleEquality reports whether the expression compares doubles with ==
// or != (an engine that does not say is taken to not).
func (c *Check) DoubleEquality() bool {
	d, ok := c.e.(interface{ DoubleEquality() bool })
	return ok && d.DoubleEquality()
}

// Fields and Deep describe what the expression reads (Expression).
func (c *Check) Fields() []string { return c.e.Fields() }
func (c *Check) Deep() bool       { return c.e.Deep() }

// Eval bounds the payload values, converts them to the declared types and
// evaluates the expression.
func (c *Check) Eval(ctx context.Context, vars map[string]any) (bool, error) {
	bound, err := c.Bind(vars)
	if err != nil {
		return false, err
	}
	return c.EvalBound(ctx, bound)
}

// Bind checks payload values against the limits and converts each
// declared variable to its type. Undeclared names are dropped.
func (c *Check) Bind(vars map[string]any) (map[string]any, error) {
	if self, ok := vars[VarSelf]; ok {
		// self is the payload itself: checked as a whole, once.
		if err := CheckPayload(self, "the payload"); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make(map[string]any, len(vars))
	for _, name := range names {
		t, declared := c.types[name]
		if !declared {
			continue
		}
		cv, err := c.sc.Coerce(t, vars[name], name)
		if err != nil {
			return nil, err
		}
		out[name] = cv
	}
	return out, nil
}

// EvalBound evaluates values Bind (or Scope.Coerce) has already converted.
func (c *Check) EvalBound(ctx context.Context, vars map[string]any) (bool, error) {
	ok, err := c.e.Eval(ctx, vars)
	if err != nil {
		return false, fmt.Errorf("evaluating it failed: %w", err)
	}
	return ok, nil
}

// Limits on sample payloads, whatever the engine: a rule case, an ad-hoc
// payload, a simulated object or event. They keep what an expression can
// build from its input small, alongside the engine's own cost limit.
const (
	MaxPayloadBytes = 64 << 10 // the payload's size, counting strings, keys and 8 bytes per other value
	MaxPayloadItems = 1024     // the items of one list, or the keys of one mapping
	MaxPayloadDepth = 32       // how deeply a payload may nest
	// MaxPayloadText is the text a payload may be given as, generous for
	// formatting (the value is checked against the limits above).
	MaxPayloadText = 4 * MaxPayloadBytes
)

// CodeTooLarge is a payload (or a simulation) over the limits.
const CodeTooLarge = "model.too_large"

// CheckPayload reports a payload over the limits: too many bytes, a list
// or mapping with too many items, or nesting deeper than 32.
func CheckPayload(v any, what string) error {
	n, err := payloadSize(v, 0)
	if err != nil {
		return fmt.Errorf("%s is too large: %w", what, err)
	}
	if n > MaxPayloadBytes {
		return fmt.Errorf("%s is too large: about %d bytes, at most %d", what, n, MaxPayloadBytes)
	}
	return nil
}

func payloadSize(v any, depth int) (int, error) {
	if depth > MaxPayloadDepth {
		return 0, fmt.Errorf("it nests more than %d levels deep", MaxPayloadDepth)
	}
	switch x := v.(type) {
	case string:
		return len(x), nil
	case []any:
		if len(x) > MaxPayloadItems {
			return 0, fmt.Errorf("a list has %d items, at most %d", len(x), MaxPayloadItems)
		}
		total := 8
		for _, e := range x {
			n, err := payloadSize(e, depth+1)
			if err != nil {
				return 0, err
			}
			if total += n; total > MaxPayloadBytes {
				return total, nil
			}
		}
		return total, nil
	case map[string]any:
		if len(x) > MaxPayloadItems {
			return 0, fmt.Errorf("a mapping has %d keys, at most %d", len(x), MaxPayloadItems)
		}
		total := 8
		for k, e := range x {
			n, err := payloadSize(e, depth+1)
			if err != nil {
				return 0, err
			}
			if total += len(k) + n; total > MaxPayloadBytes {
				return total, nil
			}
		}
		return total, nil
	}
	return 8, nil
}

// Coerce converts a payload value to the declared type, so 10 is 10.0
// where a double is declared and an RFC 3339 string is a timestamp. A
// value of another shape (a string where a list is declared) is an error
// naming where it is; null is passed on. Values already converted
// (time.Time, time.Duration) are accepted, so coercing twice is harmless.
func (s *Scope) Coerce(t ExprType, v any, path string) (any, error) {
	return s.coerce(t, v, path, 0)
}

func (s *Scope) coerce(t ExprType, v any, path string, depth int) (any, error) {
	if v == nil || depth > MaxPayloadDepth {
		return v, nil
	}
	switch t.Kind {
	case ExprList:
		xs, ok := v.([]any)
		if !ok {
			return nil, mismatch(path, v, "a list")
		}
		if t.Elem == nil {
			return v, nil
		}
		out := make([]any, len(xs))
		for i, x := range xs {
			cx, err := s.coerce(*t.Elem, x, fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = cx
		}
		return out, nil
	case ExprObject:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, mismatch(path, v, "an object (a mapping)")
		}
		out := make(map[string]any, len(m))
		for k, x := range m {
			out[k] = x
		}
		for _, f := range s.objects[t.Object] {
			if x, ok := m[f.Name]; ok {
				cx, err := s.coerce(f.Type, x, path+"."+f.Name, depth+1)
				if err != nil {
					return nil, err
				}
				out[f.Name] = cx
			}
		}
		return out, nil
	}
	if t.Kind == ExprDecimal {
		return coerceDecimal(t, v, path)
	}
	cv, err := coerceScalar(t.Kind, v, path)
	if err == nil && t.Date {
		err = checkDate(cv, path)
	}
	if err != nil {
		return nil, err
	}
	return cv, nil
}

// coerceDecimal converts a payload value to an exact decimal: an integer,
// a number read from its text (a payload's fractional numbers are
// decimal.Decimal already), a double by its shortest text, or a string of
// decimal text (the wire format). A value with more places than the
// field's scale is an error: it is never rounded.
func coerceDecimal(t ExprType, v any, path string) (any, error) {
	var d decimal.Decimal
	switch x := v.(type) {
	case decimal.Decimal:
		d = x
	case int64:
		d = decimal.FromInt(x)
	case int:
		d = decimal.FromInt(int64(x))
	case float64:
		var err error
		if d, err = decimal.FromFloat(x); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	case string:
		var err error
		if d, err = decimal.Parse(x); err != nil {
			return nil, fmt.Errorf("%s: the payload gives %s, where a decimal is declared", path, describeValue(v))
		}
	default:
		return nil, mismatch(path, v, "a decimal")
	}
	if t.Scale != nil && d.Places() > *t.Scale {
		return nil, fmt.Errorf("%s: %s has %d decimal places; the field's scale is %d (round it: decimals.round(x, %d))", path, d, d.Places(), *t.Scale, *t.Scale)
	}
	return d, nil
}

// checkDate refuses a date field's value that is not a UTC midnight
// (2024-02-29): a date is a day, never a time of day; an effect that sets
// one errs.
func checkDate(v any, path string) error {
	if ts, ok := v.(time.Time); ok && !ts.Equal(ts.UTC().Truncate(24*time.Hour)) {
		return fmt.Errorf("%s: %s is not a date (a UTC midnight, such as %s)", path, ts.UTC().Format(time.RFC3339), ts.UTC().Format(time.DateOnly))
	}
	return nil
}

func mismatch(path string, v any, want string) error {
	return fmt.Errorf("%s: the payload gives %s, where %s is declared", path, describeValue(v), want)
}

func describeValue(v any) string {
	switch x := v.(type) {
	case string:
		return "the string " + textsafe.Echo(x, 40)
	case int64, int, float64, decimal.Decimal:
		return fmt.Sprintf("the number %v", x)
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return fmt.Sprintf("%v", v)
}

// coerceScalar converts a plain value to a scalar kind.
func coerceScalar(kind string, v any, path string) (any, error) {
	switch kind {
	case ExprString:
		if _, ok := v.(string); !ok {
			return nil, mismatch(path, v, "a string")
		}
	case ExprBool:
		if _, ok := v.(bool); !ok {
			return nil, mismatch(path, v, "true or false")
		}
	case ExprDouble:
		switch x := v.(type) {
		case int64:
			return float64(x), nil
		case int:
			return float64(x), nil
		case decimal.Decimal:
			return x.Float64(), nil
		case float64:
		default:
			return nil, mismatch(path, v, "a number")
		}
	case ExprInt:
		switch x := v.(type) {
		case decimal.Decimal:
			if !x.IsInt() {
				return nil, fmt.Errorf("%s: %v is not a whole number", path, x)
			}
			n, err := x.Int64()
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			return n, nil
		case float64:
			if x != math.Trunc(x) {
				return nil, fmt.Errorf("%s: %v is not a whole number", path, x)
			}
			// int64(x) is implementation-defined past the range: check first.
			if x < -(1<<63) || x >= 1<<63 {
				return nil, fmt.Errorf("%s: %v is past the integer range", path, x)
			}
			return int64(x), nil
		case int:
			return int64(x), nil
		case int64:
		default:
			return nil, mismatch(path, v, "a whole number")
		}
	case ExprTimestamp:
		return coerceTime(v, path)
	case ExprDuration:
		switch x := v.(type) {
		case time.Duration:
			return x, nil
		case string:
			d, err := time.ParseDuration(x)
			if err != nil {
				return nil, fmt.Errorf("%s: %q is not a duration like 1h30m", path, x)
			}
			return d, nil
		}
		return nil, mismatch(path, v, "a duration")
	}
	return v, nil
}

func coerceTime(v any, path string) (any, error) {
	switch x := v.(type) {
	case time.Time:
		ts, err := FixTime(x)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return ts, nil
	case string:
		ts, err := ParseTime(x)
		if errors.Is(err, errOutsideYears) {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a date or an RFC 3339 date-time", path, x)
		}
		return ts, nil
	}
	return nil, mismatch(path, v, "a date or date-time")
}

// CodeUnknownPayloadKey warns about a payload key the declared type does
// not have: a typo, or a field renamed since the case was written.
const CodeUnknownPayloadKey = "model.unknown_payload_key"

// UnknownKeys lists the keys of v, at any depth, that t's object types do
// not declare (path.key), sorted. allow names extra top-level keys (event,
// for a guard's payload).
func (s *Scope) UnknownKeys(t ExprType, v any, path string, allow ...string) []string {
	var out []string
	s.unknownKeys(t, v, path, allow, &out, 0)
	slices.Sort(out)
	return out
}

func (s *Scope) unknownKeys(t ExprType, v any, path string, allow []string, out *[]string, depth int) {
	if depth > MaxPayloadDepth {
		return
	}
	switch t.Kind {
	case ExprList:
		if xs, ok := v.([]any); ok && t.Elem != nil {
			for i, x := range xs {
				s.unknownKeys(*t.Elem, x, fmt.Sprintf("%s[%d]", path, i), nil, out, depth+1)
			}
		}
	case ExprObject:
		m, ok := v.(map[string]any)
		fields, known := s.objects[t.Object]
		if !ok || !known {
			return
		}
		types := map[string]ExprType{}
		for _, f := range fields {
			types[f.Name] = f.Type
		}
		for k, x := range m {
			ft, declared := types[k]
			switch {
			case declared:
				s.unknownKeys(ft, x, path+"."+k, nil, out, depth+1)
			case !slices.Contains(allow, k):
				*out = append(*out, path+"."+k)
			}
		}
	}
}
