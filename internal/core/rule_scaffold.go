package core

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// rule scaffold proposes test cases for a rule: a sample payload built
// from the object's field types and constraints that satisfies them
// (where that is cheap: a pattern is matched by trying a few candidates),
// and an invalid variant of it with one constraint or required field
// violated, each with what the rule makes of it now. It writes nothing;
// rule case add takes the samples the user accepts. Samples are
// deterministic: fixed dates and identities, no randomness.

// Scaffold bounds: how deeply embedded objects are filled in, how many
// elements a list gets at most, how many values one sample holds, and how
// many invalid variants are tried before one is chosen.
const (
	scaffoldDepth      = 6
	scaffoldListMax    = 16
	scaffoldValues     = model.MaxPayloadItems
	scaffoldCandidates = 64
	scaffoldMaxString  = 4 << 10
	// scaffoldSafeInt bounds integer samples: past ±2^53 a JSON number is
	// no longer exact everywhere (and past int64, converting is undefined).
	scaffoldSafeInt = 1 << 53
)

// RuleScaffoldIn names the rule.
type RuleScaffoldIn struct {
	Rule string `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
}

// ScaffoldSample is a proposed test case.
type ScaffoldSample struct {
	Name     string         `json:"name" jsonschema:"a name for the case, not taken by the rule's cases"`
	Payload  map[string]any `json:"payload" jsonschema:"the sample: the object's fields by name"`
	Violates string         `json:"violates" jsonschema:"for the invalid sample, the one constraint or required field it breaks (lines[0].quantity is below its min 1); empty for the valid one"`
	Result   string         `json:"result" jsonschema:"what the rule makes of it now: pass, fail or error (an error is no expectation a case can have)"`
	Error    string         `json:"error,omitempty" jsonschema:"why it could not be evaluated, for an error"`
}

// RuleScaffoldOut is the proposal.
type RuleScaffoldOut struct {
	Rule       string          `json:"rule" jsonschema:"the rule: R-001"`
	Object     string          `json:"object" jsonschema:"its object: Context.Object"`
	Expression string          `json:"expression" jsonschema:"the rule's expression"`
	Valid      ScaffoldSample  `json:"valid" jsonschema:"a sample that satisfies the field types and constraints"`
	Invalid    *ScaffoldSample `json:"invalid,omitempty" jsonschema:"the valid sample with one constraint or required field violated; absent when nothing is required or constrained"`
	Notes      []string        `json:"notes" jsonschema:"what the valid sample could not satisfy (a pattern no candidate matched), for a person to fix by hand"`
}

// RuleScaffold proposes a valid and an invalid sample for a rule's tests.
func RuleScaffold() Op[RuleScaffoldIn, RuleScaffoldOut] {
	return Op[RuleScaffoldIn, RuleScaffoldOut]{
		Meta: Meta{Name: "rule.scaffold", Path: []string{"rule", "scaffold"}, ReadOnly: true,
			Summary: "Propose test cases for a rule: a sample payload valid for the object's types and constraints, an invalid variant, and what the rule makes of each"},
		Run: func(ctx context.Context, d Deps, in RuleScaffoldIn) (Result[RuleScaffoldOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[RuleScaffoldOut]{}, err
			}
			el, err := findRule(p, in.Rule)
			if err != nil {
				return Result[RuleScaffoldOut]{}, err
			}
			rl := el.rule
			if rl.Expression == "" {
				return Result[RuleScaffoldOut]{}, usage(model.CodeBadValue, el.label()+" is a rule in prose only: there is no expression to sample", "domainforge rule edit "+rl.ID+" --expression '…'")
			}
			sc, err := newScope(d, p)
			if err != nil {
				return Result[RuleScaffoldOut]{}, err
			}
			r := model.Resolve(p)
			check, issues := sc.Compile(model.RuleVars(r, el.ctx, el.obj), rl.Expression)
			if len(issues) > 0 {
				var probs []contract.Problem
				for _, is := range issues {
					probs = append(probs, contract.Problem{Code: model.CodeRuleTypeError, Severity: contract.SeverityError, URI: el.uri(p),
						Message: fmt.Sprintf("%s: %s (line %d, column %d)", rl.ID, is.Message, is.Line, is.Column)})
				}
				return Result[RuleScaffoldOut]{}, contract.Problems(contract.ExitInvalid, probs)
			}
			s := &scaffolder{r: r}
			valid := s.object(el.obj, 0, []*model.Object{el.obj})
			if s.values > scaffoldValues {
				return Result[RuleScaffoldOut]{}, usage(model.CodeTooLarge, fmt.Sprintf("a sample of %s would hold over %d values: too large to propose", objRef(el.ctx, el.obj), scaffoldValues), "")
			}
			if err := model.CheckPayload(valid, "the sample"); err != nil {
				return Result[RuleScaffoldOut]{}, usage(model.CodeTooLarge, err.Error(), "")
			}
			taken := map[string]bool{}
			for _, t := range rl.Tests {
				taken[t.Name] = true
			}
			out := RuleScaffoldOut{Rule: rl.ID, Object: objRef(el.ctx, el.obj), Expression: rl.Expression}
			out.Valid = sample(ctx, check, unusedName("valid sample", taken), valid, "")
			taken[out.Valid.Name] = true
			out.Invalid = s.invalid(ctx, check, el.obj, valid, taken)
			out.Notes = append([]string{}, s.notes...)
			next := []string{"domainforge rule case add " + rl.ID + " --payload '{…}' --expect " + out.Valid.Result}
			if out.Valid.Result == model.ResultError {
				// No expectation fits a sample the rule cannot evaluate: try
				// one by hand first.
				next = []string{"domainforge rule test " + rl.ID + " --payload '{…}'"}
			}
			return Result[RuleScaffoldOut]{Data: out, Next: next}, nil
		},
	}
}

// sample evaluates the rule on a payload.
func sample(ctx context.Context, check *model.Check, name string, payload map[string]any, violates string) ScaffoldSample {
	res := model.Evaluate(ctx, check, model.ObjectVars(payload))
	return ScaffoldSample{Name: name, Payload: payload, Violates: violates, Result: res.Result, Error: res.Error}
}

// unusedName is name, or name 2, 3… when a case already has it.
func unusedName(name string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		if n := name + " " + strconv.Itoa(i); !taken[n] {
			return n
		}
	}
}

// scaffolder builds sample values.
type scaffolder struct {
	r      *model.Resolution
	notes  []string
	values int
}

func (s *scaffolder) note(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if !slices.Contains(s.notes, msg) && len(s.notes) < 16 {
		s.notes = append(s.notes, msg)
	}
}

// object is a sample of o: every field it can fill in.
func (s *scaffolder) object(o *model.Object, depth int, stack []*model.Object) map[string]any {
	out := map[string]any{}
	for _, f := range o.Fields {
		if s.values > scaffoldValues {
			break
		}
		if v, ok := s.field(o, f, depth, stack); ok {
			out[f.Name] = v
		}
	}
	return out
}

// field is a sample value of f, or false when it cannot have one (a type
// that does not resolve, or an embedded object that nests too deeply).
func (s *scaffolder) field(o *model.Object, f *model.Field, depth int, stack []*model.Object) (any, bool) {
	t, err := model.ParseType(f.Type)
	if err != nil {
		return nil, false
	}
	s.values++
	if !t.List {
		return s.one(o, f, t, depth, stack, true)
	}
	n := 1
	if f.MinLength != nil {
		n = max(n, *f.MinLength)
	}
	if f.MinLength != nil && f.MaxLength != nil && *f.MinLength > *f.MaxLength {
		s.note("%s: its min_length %d is greater than its max_length %d, so no list satisfies both", f.Name, *f.MinLength, *f.MaxLength)
	}
	if f.MaxLength != nil {
		n = min(n, *f.MaxLength)
	}
	if n > scaffoldListMax {
		s.note("%s needs at least %d items: the sample has %d", f.Name, n, scaffoldListMax)
		n = scaffoldListMax
	}
	list := make([]any, 0, max(n, 0))
	for range max(n, 0) {
		v, ok := s.one(o, f, t, depth, stack, false)
		if !ok {
			break
		}
		s.values++
		list = append(list, v)
	}
	return list, true
}

// one is one value of t (an element, for a list); constrained says the
// field's bounds, lengths and pattern apply to it (not to a list's
// elements: there they bound the list).
func (s *scaffolder) one(o *model.Object, f *model.Field, t model.FieldType, depth int, stack []*model.Object, constrained bool) (any, bool) {
	switch {
	case t.Ref:
		// A ref to an identity with a checked format holds a value valid in it.
		if ffs := model.FieldFormats(s.r, o, f); len(ffs) > 0 {
			return textSample(ffs[0].Name, ffs[0].Name), true
		}
		return strings.ToLower(t.Name) + "-1", true
	case t.Primitive != "":
		return s.primitive(f, t.Primitive, constrained), true
	}
	target := s.r.Object(o, t.Target())
	if target == nil {
		return nil, false
	}
	if depth+1 >= scaffoldDepth || slices.Contains(stack, target) {
		if f.Required {
			s.note("%s (%s) nests too deeply to sample: fill it in by hand", f.Name, target.Name)
		}
		return nil, false
	}
	return s.object(target, depth+1, append(stack, target)), true
}

// bounds are f's min and max as a sample can use them: a bound that is
// not a finite number is left out, with a note, as is noted a min above
// the max.
func (s *scaffolder) bounds(f *model.Field) (lo, hi *float64) {
	lo, hi = finiteBound(f.Min), finiteBound(f.Max)
	if f.Min != nil && lo == nil {
		s.note("%s: its min is not a finite number, so the sample ignores it", f.Name)
	}
	if f.Max != nil && hi == nil {
		s.note("%s: its max is not a finite number, so the sample ignores it", f.Name)
	}
	if lo != nil && hi != nil && *lo > *hi {
		s.note("%s: its min %s is greater than its max %s, so no value satisfies both", f.Name, num(*lo), num(*hi))
	}
	return lo, hi
}

// finiteBound is a bound, or nil when it is absent or not finite.
func finiteBound(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return p
}

// inBounds reports whether v lies within the bounds there are.
func inBounds(v float64, lo, hi *float64) bool {
	return (lo == nil || v >= *lo) && (hi == nil || v <= *hi)
}

// enumNumbers are the values of f's enum that read as numbers of prim
// (whole numbers for an integer), in order.
func enumNumbers(f *model.Field, prim string) []float64 {
	var out []float64
	for _, e := range f.Enum {
		if !model.EnumValueFits(prim, e) {
			continue
		}
		if v, err := strconv.ParseFloat(e, 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

// fromEnum is the first enum value within the bounds, else the first
// there is; false when the enum has no number (validate warns of that).
func fromEnum(vals []float64, lo, hi *float64) (float64, bool) {
	for _, v := range vals {
		if inBounds(v, lo, hi) {
			return v, true
		}
	}
	if len(vals) > 0 {
		return vals[0], true
	}
	return 0, false
}

// primitive is a value of a primitive type satisfying f's enum and
// constraints where it can.
func (s *scaffolder) primitive(f *model.Field, prim string, constrained bool) any {
	switch prim {
	case "integer":
		if !constrained {
			return int64(1)
		}
		return s.integer(f)
	case "number", "decimal":
		if !constrained {
			return 1.0
		}
		return s.number(f, prim)
	case "boolean":
		return true
	case "date":
		return "2026-01-01"
	case "datetime":
		return "2026-01-01T00:00:00Z"
	case "duration":
		return "1h"
	}
	if len(f.Enum) > 0 {
		return f.Enum[0]
	}
	base := textSample(prim, f.Format)
	if f.Identity && prim == "string" && len(model.OwnFormats(f)) == 0 {
		base = "id-1"
	}
	if !constrained {
		return base
	}
	return s.text(f, base)
}

// integer is a whole number within f's bounds and enum where it can be,
// and always within ±2^53.
func (s *scaffolder) integer(f *model.Field) int64 {
	lo, hi := s.bounds(f)
	v := 1.0
	if lo != nil {
		v = math.Max(v, math.Ceil(*lo))
	}
	if hi != nil && v > *hi {
		v = math.Floor(*hi)
		if lo == nil {
			v = math.Min(v, 0)
		}
	}
	if lo != nil && hi != nil && *lo <= *hi && v < *lo {
		s.note("%s has no whole number between its min and max", f.Name)
	}
	if len(f.Enum) > 0 {
		if e, ok := fromEnum(enumNumbers(f, "integer"), lo, hi); ok {
			v = e
		} else {
			s.note("%s: no value of its enum is a whole number, so the sample is not one of them", f.Name)
		}
	}
	if v > scaffoldSafeInt || v < -scaffoldSafeInt {
		v = math.Max(math.Min(v, scaffoldSafeInt), -scaffoldSafeInt)
		s.note("%s: its bounds lie beyond the safe integer range (±2^53), so the sample uses %s and may not satisfy them", f.Name, num(v))
	}
	return int64(v)
}

// number is a number within f's bounds and enum where it can be.
func (s *scaffolder) number(f *model.Field, prim string) float64 {
	lo, hi := s.bounds(f)
	v := 1.0
	if lo != nil {
		v = math.Max(v, *lo)
	}
	if hi != nil && v > *hi {
		v = *hi
	}
	if len(f.Enum) > 0 {
		if e, ok := fromEnum(enumNumbers(f, prim), lo, hi); ok {
			v = e
		} else {
			s.note("%s: no value of its enum is a number, so the sample is not one of them", f.Name)
		}
	}
	return v
}

// textSample is a value of a text-like type or format.
func textSample(prim, format string) string {
	switch {
	// the type's own format first: it is the narrower of a pair
	case prim == "email":
		return "user@example.com"
	case prim == "uuid":
		return "00000000-0000-4000-8000-000000000001"
	case prim == "uri":
		return "https://example.com/"
	case format == "email" || format == "idn-email":
		return "user@example.com"
	case strings.HasPrefix(format, "uri") || strings.HasPrefix(format, "iri"):
		return "https://example.com/"
	case format == "uuid":
		return "00000000-0000-4000-8000-000000000001"
	case format == "date":
		return "2026-01-01"
	case format == "date-time":
		return "2026-01-01T00:00:00Z"
	case format == "time":
		return "12:00:00Z"
	case format == "duration":
		return "PT1H"
	case format == "hostname" || format == "idn-hostname":
		return "example.com"
	case format == "ipv4":
		return "192.0.2.1"
	case format == "ipv6":
		return "2001:db8::1"
	}
	return "sample"
}

// text fits base to f's lengths and pattern, trying a few candidates for
// the pattern; it notes what it cannot satisfy.
func (s *scaffolder) text(f *model.Field, base string) string {
	if f.MinLength != nil && *f.MinLength > scaffoldMaxString {
		s.note("%s needs at least %d characters: the sample has %d", f.Name, *f.MinLength, scaffoldMaxString)
	}
	if f.MinLength != nil && f.MaxLength != nil && *f.MinLength > *f.MaxLength {
		s.note("%s: its min_length %d is greater than its max_length %d, so no text satisfies both", f.Name, *f.MinLength, *f.MaxLength)
	}
	fits := func(v string) string {
		n := len([]rune(v))
		if f.MinLength != nil && n < *f.MinLength {
			v += strings.Repeat("x", max(min(*f.MinLength, scaffoldMaxString)-n, 0))
		}
		if r := []rune(v); f.MaxLength != nil && len(r) > *f.MaxLength {
			v = string(r[:max(*f.MaxLength, 0)])
		}
		return v
	}
	v := fits(base)
	if f.Pattern == "" {
		return v
	}
	re, err := regexp.Compile(f.Pattern)
	if err != nil {
		s.note("%s: its pattern does not compile here, so the sample may not match it", f.Name)
		return v
	}
	for _, c := range []string{base, "A-1", "a", "A", "1", "abc", "ABC", "a1", "A1", "abc123", "ABC-123", "x@example.com", "2026-01-01", "EUR", "en"} {
		if c = fits(c); re.MatchString(c) {
			return c
		}
	}
	s.note("%s: no simple value matches its pattern %s: edit the sample", f.Name, strconv.Quote(f.Pattern))
	return v
}

// violation is one way to make the valid sample invalid.
type violation struct {
	path  string
	what  string
	apply func(p map[string]any) map[string]any
}

// invalid picks a violation of the valid sample: constraints of the
// fields the rule reads first, then the others, then required fields;
// the first that makes the rule fail, else the first it can evaluate,
// else the first.
func (s *scaffolder) invalid(ctx context.Context, check *model.Check, o *model.Object, valid map[string]any, taken map[string]bool) *ScaffoldSample {
	reads := check.Fields()
	var cons, req []violation
	s.violations(o, nil, valid, 0, &cons, &req, nil)
	read := func(vs []violation) (in, out []violation) {
		for _, v := range vs {
			root, _, _ := strings.Cut(strings.SplitN(v.path, "[", 2)[0], ".")
			if slices.Contains(reads, root) {
				in = append(in, v)
			} else {
				out = append(out, v)
			}
		}
		return in, out
	}
	ci, co := read(cons)
	ri, ro := read(req)
	all := slices.Concat(ci, co, ri, ro)
	if len(all) == 0 {
		s.note("nothing in %s is required or constrained, so there is no invalid sample", o.Name)
		return nil
	}
	var pick, evaluable, tried *ScaffoldSample
	for i, v := range all {
		if i == scaffoldCandidates {
			break
		}
		smp := sample(ctx, check, "", v.apply(clonePayload(valid)), v.what)
		if smp.Result == model.ResultFail {
			pick = &smp
			break
		}
		if smp.Result == model.ResultPass && evaluable == nil {
			evaluable = &smp
		}
		if tried == nil {
			tried = &smp
		}
	}
	switch {
	case pick != nil:
	case evaluable != nil:
		pick = evaluable
	default:
		pick = tried
	}
	pick.Name = unusedName("invalid: "+pick.Violates, taken)
	return pick
}

// violations lists the ways to violate o's fields in v (its sample), at
// path: constraint violations into cons, missing required fields into
// req, embedded objects (and a list's first element) recursively.
func (s *scaffolder) violations(o *model.Object, path []any, v map[string]any, depth int, cons, req *[]violation, stack []*model.Object) {
	if depth >= scaffoldDepth {
		return
	}
	for _, f := range o.Fields {
		val, ok := v[f.Name]
		if !ok {
			continue
		}
		at := append(slices.Clone(path), f.Name)
		name := pathString(at)
		if f.Required {
			*req = append(*req, violation{name, name + " is missing (required)", func(p map[string]any) map[string]any {
				return setAt(p, at, nil, true)
			}})
		}
		set := func(x any) func(p map[string]any) map[string]any {
			return func(p map[string]any) map[string]any { return setAt(p, at, x, false) }
		}
		t, _ := model.ParseType(f.Type)
		switch x := val.(type) {
		case []any:
			*cons = append(*cons, listViolations(f, name, x, set)...)
			if len(x) > 0 {
				if m, ok := x[0].(map[string]any); ok && !t.Ref && t.Primitive == "" {
					if target := s.r.Object(o, t.Target()); target != nil && !slices.Contains(stack, target) {
						s.violations(target, append(at, 0), m, depth+1, cons, req, append(stack, target))
					}
				}
			}
		case map[string]any:
			if target := s.r.Object(o, t.Target()); target != nil && !slices.Contains(stack, target) {
				s.violations(target, at, x, depth+1, cons, req, append(stack, target))
			}
		default:
			*cons = append(*cons, primitiveViolations(f, name, t.Primitive, set)...)
		}
	}
}

// listViolations are the ways to break a list field's lengths.
func listViolations(f *model.Field, name string, x []any, set func(any) func(map[string]any) map[string]any) []violation {
	var out []violation
	if f.MinLength != nil && *f.MinLength > 0 {
		out = append(out, violation{name, fmt.Sprintf("%s has fewer than %d items", name, *f.MinLength), set(slices.Clone(x[:min(*f.MinLength-1, len(x))]))})
	}
	if f.MaxLength != nil && *f.MaxLength < scaffoldListMax && len(x) > 0 {
		more := slices.Clone(x)
		for len(more) <= *f.MaxLength {
			more = append(more, cloneValue(x[0]))
		}
		out = append(out, violation{name, fmt.Sprintf("%s has more than %d items", name, *f.MaxLength), set(more)})
	}
	return out
}

// primitiveViolations are the ways to break a primitive field's enum and
// constraints (formats only of text types, whose values stay strings).
func primitiveViolations(f *model.Field, name, prim string, set func(any) func(map[string]any) map[string]any) []violation {
	var out []violation
	add := func(what string, x any) { out = append(out, violation{name, name + " " + what, set(x)}) }
	switch prim {
	case "integer", "number", "decimal":
		for _, v := range numericViolations(f, prim) {
			add(v.what, v.x)
		}
		return out
	case "boolean", "date", "datetime", "duration":
		return out
	}
	if len(f.Enum) > 0 {
		add("is not one of its values", "not-"+f.Enum[0])
	}
	if f.MinLength != nil && *f.MinLength > 0 {
		add(fmt.Sprintf("is shorter than %d", *f.MinLength), strings.Repeat("x", min(*f.MinLength-1, scaffoldMaxString)))
	}
	if f.MaxLength != nil && *f.MaxLength < scaffoldMaxString {
		add(fmt.Sprintf("is longer than %d", *f.MaxLength), strings.Repeat("x", max(*f.MaxLength+1, 0)))
	}
	if f.Pattern != "" {
		if re, err := regexp.Compile(f.Pattern); err == nil {
			for _, c := range []string{"", "!", " ", "~~", "0"} {
				if !re.MatchString(c) {
					add("does not match its pattern", c)
					break
				}
			}
		}
	}
	switch {
	case prim == "email" || f.Format == "email" || f.Format == "idn-email":
		add("is not an email address", "not-an-email")
	case prim == "uuid" || f.Format == "uuid":
		add("is not a UUID", "not-a-uuid")
	case prim == "uri" || f.Format == "uri":
		add("is not a URI", "not a uri")
	case f.Format == "date":
		add("is not a date", "2024-02-30")
	case f.Format == "date-time":
		add("is not a date-time", "2024-01-15T10:30:00")
	case f.Format == "time":
		add("is not a time", "10:30:00")
	case f.Format == "ipv4":
		add("is not an IPv4 address", "01.2.3.4")
	case f.Format == "ipv6":
		add("is not an IPv6 address", "1:2:3")
	case f.Format == "hostname":
		add("is not a hostname", "a_b")
	case f.Format == "uri-reference":
		add("is not a URI reference", "a b")
	}
	return out
}

// numViolation is a value breaking a numeric field's bound or enum.
type numViolation struct {
	what string
	x    any
}

// numericViolations are the ways to break a numeric field's bounds and
// enum: an integer stays within ±2^53 (and still breaks its bound once
// rounded there), a number is strictly past its bound however large.
func numericViolations(f *model.Field, prim string) []numViolation {
	var out []numViolation
	lo, hi := finiteBound(f.Min), finiteBound(f.Max)
	if prim == "integer" {
		if lo != nil {
			// The whole number below the min, within the safe range: past
			// it, the safe range's top (still below the min). Near 2^53 a
			// float cannot hold every whole number, so the candidate must
			// still be below the min once rounded.
			if b := math.Min(math.Ceil(*lo)-1, scaffoldSafeInt); b >= -scaffoldSafeInt && b < *lo {
				out = append(out, numViolation{"is below its min " + num(*lo), int64(b)})
			}
		}
		if hi != nil {
			if b := math.Max(math.Floor(*hi)+1, -scaffoldSafeInt); b <= scaffoldSafeInt && b > *hi {
				out = append(out, numViolation{"is above its max " + num(*hi), int64(b)})
			}
		}
		if v, ok := notInEnum(enumNumbers(f, prim), lo, hi); ok {
			out = append(out, numViolation{"is not one of its values", int64(v)})
		}
		return out
	}
	if lo != nil {
		if b := below(*lo); !math.IsInf(b, 0) {
			out = append(out, numViolation{"is below its min " + num(*lo), b})
		}
	}
	if hi != nil {
		if b := above(*hi); !math.IsInf(b, 0) {
			out = append(out, numViolation{"is above its max " + num(*hi), b})
		}
	}
	if v, ok := notInEnum(enumNumbers(f, prim), lo, hi); ok {
		out = append(out, numViolation{"is not one of its values", v})
	}
	return out
}

func num(v float64) string {
	if math.Abs(v) >= 1e21 {
		return strconv.FormatFloat(v, 'g', -1, 64) // 1e+30, not 31 digits
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// below is a number less than v: v-1, or the next float down where v-1
// rounds back to v (1e30).
func below(v float64) float64 {
	if b := v - 1; b < v {
		return b
	}
	return math.Nextafter(v, math.Inf(-1))
}

// above is a number greater than v.
func above(v float64) float64 {
	if b := v + 1; b > v {
		return b
	}
	return math.Nextafter(v, math.Inf(1))
}

// notInEnum is a whole number within the bounds that is not one of an
// enum's values; false without an enum of numbers, or when none is found
// close by.
func notInEnum(vals []float64, lo, hi *float64) (float64, bool) {
	if len(vals) == 0 {
		return 0, false
	}
	for i := range len(vals) + 2 {
		for _, c := range []float64{float64(i), -float64(i)} {
			if !slices.Contains(vals, c) && inBounds(c, lo, hi) {
				return c, true
			}
		}
	}
	return 0, false
}

// pathString writes a path: lines[0].quantity.
func pathString(path []any) string {
	var b strings.Builder
	for _, p := range path {
		switch x := p.(type) {
		case int:
			fmt.Fprintf(&b, "[%d]", x)
		case string:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(x)
		}
	}
	return b.String()
}

// setAt sets (or, with del, removes) the value at path in p, which it
// returns.
func setAt(p map[string]any, path []any, v any, del bool) map[string]any {
	var cur any = p
	for i, k := range path {
		last := i == len(path)-1
		switch c := cur.(type) {
		case map[string]any:
			key, ok := k.(string)
			if !ok {
				return p
			}
			if last {
				if del {
					delete(c, key)
				} else {
					c[key] = v
				}
				return p
			}
			cur = c[key]
		case []any:
			idx, ok := k.(int)
			if !ok || idx >= len(c) {
				return p
			}
			if last {
				c[idx] = v
				return p
			}
			cur = c[idx]
		default:
			return p
		}
	}
	return p
}

// clonePayload copies a payload deeply.
func clonePayload(p map[string]any) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return clonePayload(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cloneValue(e)
		}
		return out
	}
	return v
}
