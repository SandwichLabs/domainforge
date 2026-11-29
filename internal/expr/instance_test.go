package expr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// instanceProject is the checkout example with an Order that has a field
// of every kind CheckInstance treats apart, and a prose rule.
func instanceProject(t testing.TB) (*model.Project, *model.Scope, *model.Context, *model.Object) {
	t.Helper()
	p := example(t)
	c, o := object(p, "Ordering", "Order")
	o.Fields = append(o.Fields,
		&model.Field{Name: "tags", Type: "list string", Enum: []string{"a", "b"}, MaxLength: new(2)},
		&model.Field{Name: "ratio", Type: "number", Enum: []string{"1.5", "2"}},
		&model.Field{Name: "amt", Type: "decimal", Enum: []string{"1.50"}, Scale: new(2)},
		&model.Field{Name: "flag", Type: "boolean", Enum: []string{"T"}},
		&model.Field{Name: "code", Type: "string", MinLength: new(2), MaxLength: new(4), Pattern: "^[A-Z]+$"},
		&model.Field{Name: "level", Type: "integer", Min: new(1.0), Max: new(5.0)},
		&model.Field{Name: "bad", Type: "string", Min: new(1.0)}, // rule.bad_constraint: min on text
		&model.Field{Name: "when", Type: "date", Enum: []string{"2024-02-29"}},
	)
	o.Rules = append(o.Rules, &model.Rule{ID: "R-900", Message: "in prose"},
		&model.Rule{ID: "R-901", Severity: "info", Expression: "level > 0", Message: "level"})
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	return p, sc, c, o
}

func payload(t testing.TB, text string) map[string]any {
	t.Helper()
	v, err := model.ParsePayload(text, "payload")
	require.NoError(t, err)
	m, ok := v.(map[string]any)
	require.True(t, ok)
	return m
}

func issueKinds(fs model.InstanceFields) []string {
	out := []string{}
	for _, is := range fs.Issues {
		out = append(out, is.Path+":"+is.Kind)
	}
	return out
}

const validOrder = `{"id": "00000000-0000-4000-8000-000000000001", "customer": "00000000-0000-4000-8000-0000000000c1", "total": {"amount": 10, "currency": "EUR"},
  "lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`

func TestCheckInstance(t *testing.T) {
	p, sc, _, o := instanceProject(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		extra string // keys merged into validOrder's top level
		want  []string
		bad   []string
	}{
		{"valid", ``, []string{}, []string{}},
		{"required and identity, at every level", `"customer": null, "lines": [{"quantity": 1}]`,
			[]string{"customer:null", "lines[0].id:required", "lines[0].sku:required", "lines[0].price:required"}, []string{}},
		{"type, scale and null inside", `"lines": [{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": 1.5, "price": {"amount": 10.005, "currency": null}}]`,
			[]string{"lines[0].quantity:type", "lines[0].price.amount:scale", "lines[0].price.currency:null"}, []string{"lines"}},
		{"not a list", `"tags": "a"`, []string{"tags:type"}, []string{"tags"}},
		{"enum per element, by value", `"tags": ["a", "c", null], "ratio": 1.50, "amt": 1.5, "flag": true, "when": "2024-02-29"`,
			[]string{"tags[1]:enum", "tags[2]:null", "tags:max_length"}, []string{}},
		{"enum misses", `"ratio": 1.4, "amt": "1.25", "flag": false, "when": "2024-03-01"`,
			[]string{"ratio:enum", "amt:enum", "flag:enum", "when:enum"}, []string{}},
		{"enum exact text", `"status": "Placed"`, []string{"status:enum"}, []string{}},
		{"constraints in order", `"code": "a", "level": 9`,
			[]string{"code:min_length", "code:pattern", "level:max"}, []string{}},
		{"constraint that does not type-check", `"bad": "x"`, []string{"bad:constraint"}, []string{}},
		{"date with a time", `"when": "2024-02-29T10:00:00Z"`, []string{"when:type"}, []string{"when"}},
	}
	for _, cs := range cases {
		t.Run(cs.name, func(t *testing.T) {
			m := payload(t, validOrder)
			for k, v := range payload(t, "{"+cs.extra+"}") {
				m[k] = v
			}
			got, err := model.CheckInstance(ctx, p, sc, o, m)
			require.NoError(t, err)
			assert.Equal(t, cs.want, issueKinds(got))
			assert.Equal(t, cs.bad, got.Unconverted)
			again, err := model.CheckInstance(ctx, p, sc, o, m)
			require.NoError(t, err)
			assert.Equal(t, got, again, "deterministic")
		})
	}
}

// A field's constraint issues are exactly rule test's verdict on it.
func TestCheckInstance_ConstraintsAreRuleTest(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	for _, name := range []string{"code", "level"} {
		f := model.FieldNamed(o, name)
		e, iss := model.FieldCheck(p, sc, c, o, f)
		require.Empty(t, iss)
		for _, v := range []string{`"A"`, `"AB"`, `"ABCDE"`, `"ab"`, `"ÄB"`, `0`, `1`, `5`, `6`, `-1`} {
			m := payload(t, fmt.Sprintf(`{%q: %s}`, name, v))
			got, err := model.CheckInstance(ctx, p, sc, o, m)
			require.NoError(t, err)
			typeIssue, constraintIssue := false, false
			for _, is := range got.Issues {
				if is.Path != name {
					continue
				}
				if is.Kind == model.IssueType {
					typeIssue = true
				} else {
					constraintIssue = true
				}
			}
			if typeIssue {
				continue
			}
			res := model.Evaluate(ctx, e, model.ObjectVars(m)).Result
			assert.Equal(t, res == model.ResultFail, constraintIssue, "%s = %s: rule test %s", name, v, res)
		}
	}
}

func TestCheckInstance_Limits(t *testing.T) {
	p, sc, _, o := instanceProject(t)
	ctx := context.Background()
	big := map[string]any{"code": strings.Repeat("x", model.MaxPayloadBytes+1)}
	_, err := model.CheckInstance(ctx, p, sc, o, big)
	var limit *model.LimitError
	require.ErrorAs(t, err, &limit)

	// Issues are capped: a list of 1024 bad elements, each three issues.
	lines := make([]any, model.MaxPayloadItems)
	for i := range lines {
		lines[i] = map[string]any{"quantity": "x"}
	}
	got, err := model.CheckInstance(ctx, p, sc, o, map[string]any{"lines": lines})
	require.NoError(t, err)
	assert.Len(t, got.Issues, model.MaxInstanceIssues)
	assert.True(t, got.Truncated)
	assert.Equal(t, []string{"lines"}, got.Unconverted)
}

func TestInstanceRules(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	results := func(text string, drop []string) map[string]string {
		rs, err := model.InstanceRules(ctx, p, sc, c, o, payload(t, text), drop)
		require.NoError(t, err)
		out := map[string]string{}
		for _, r := range rs {
			out[r.ID] = r.Result + strings.Join(r.Missing, ",")
		}
		return out
	}
	assert.Equal(t, map[string]string{"R-001": "pass", "R-002": "pass", "R-900": "prose", "R-901": "uncheckedlevel"},
		results(validOrder, nil))
	assert.Equal(t, map[string]string{"R-001": "uncheckedlines", "R-002": "uncheckedlines", "R-900": "prose", "R-901": "fail"},
		results(`{"lines": "x", "total": {"amount": 1, "currency": "EUR"}, "level": 0}`, []string{"lines"}))
	// A null stays in, as in a simulation: evaluated, and an error.
	assert.Equal(t, "error", results(`{"level": null}`, nil)["R-901"])
}

// object check's rules are machine simulate's baseline: the same rules
// fail or err, and the same are unchecked with the same missing fields.
func TestInstanceRules_AreTheSimulatorsBaseline(t *testing.T) {
	p := example(t)
	c, o := object(p, "Ordering", "Order")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	ctx := context.Background()
	for _, text := range []string{
		`{"status": "draft"}`,
		`{"status": "draft", "lines": []}`,
		`{"status": "draft", "lines": [], "total": {"amount": 1, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"quantity": 2, "price": {"amount": 5, "currency": "USD"}}], "total": {"amount": 10, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"quantity": null}], "total": {"amount": 10, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"price": {}}], "total": {}}`,
	} {
		m := payload(t, text)
		sim, err := model.Simulate(ctx, p, sc, c, o, o.Machines[0], model.SimInput{Object: m})
		require.NoError(t, err, text)
		rs, err := model.InstanceRules(ctx, p, sc, c, o, m, nil)
		require.NoError(t, err, text)
		var failing []model.SimRuleResult
		var unchecked []model.SimRuleUnchecked
		for _, r := range rs {
			switch r.Result {
			case model.ResultFail, model.ResultError:
				failing = append(failing, model.SimRuleResult{Rule: r.ID, Result: r.Result, Message: r.Message, Error: r.Error})
			case model.ResultUnchecked:
				unchecked = append(unchecked, model.SimRuleUnchecked{Rule: r.ID, Missing: r.Missing})
			}
		}
		assert.Equal(t, sim.StartRules, failing, text)
		assert.Equal(t, sim.Unchecked, unchecked, text)
	}
}

// Coerce checks a double's range before converting it to an int64.
func TestCoerce_IntegerFromDouble(t *testing.T) {
	p := example(t)
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	it := model.ExprType{Kind: model.ExprInt}
	for _, x := range []float64{0, -1, 1 << 53, -(1 << 63), math.Nextafter(1<<63, 0)} {
		v, err := sc.Coerce(it, x, "n")
		require.NoError(t, err, "%v", x)
		assert.Equal(t, int64(x), v)
	}
	for _, x := range []float64{1 << 63, 1 << 64, -(1 << 64), math.Inf(1), math.Inf(-1), math.NaN(), 0.5} {
		_, err := sc.Coerce(it, x, "n")
		assert.Error(t, err, "%v", x)
	}
}

// Messages quote the model's text clipped: a 3000-value enum on 1024
// elements, a long pattern and a constraint that does not compile on a long
// pattern stay small however many issues repeat them.
func TestCheckInstance_MessagesAreBounded(t *testing.T) {
	p, _, _, o := instanceProject(t)
	enum := make([]string, 3000)
	for i := range enum {
		enum[i] = fmt.Sprintf("%04d", i) + strings.Repeat("v", 200)
	}
	o.Fields = append(o.Fields,
		&model.Field{Name: "big", Type: "list string", Enum: enum},
		&model.Field{Name: "pat", Type: "string", Pattern: strings.Repeat("q", 3000)},
		// Past CEL's expression size: does not compile, the error quoting it.
		&model.Field{Name: "lpat", Type: "list string", Pattern: strings.Repeat("q", 5000)},
	)
	sc := rescope(t, p)
	elems := make([]any, model.MaxPayloadItems)
	for i := range elems {
		elems[i] = "nope"
	}
	m := payload(t, validOrder)
	m["big"], m["pat"], m["lpat"] = elems[:990], "x", []any{"x"}
	got, err := model.CheckInstance(context.Background(), p, sc, o, m)
	require.NoError(t, err)
	assert.Len(t, got.Issues, 992)
	assert.Equal(t, []string{"pat:pattern", "lpat:constraint"}, issueKinds(model.InstanceFields{Issues: got.Issues[990:]}))
	assert.Contains(t, got.Issues[0].Message, "and 2995 more")
	for _, is := range got.Issues {
		assert.LessOrEqual(t, len(is.Message), 400, is.Message)
	}
	m["big"] = elems
	got, err = model.CheckInstance(context.Background(), p, sc, o, m)
	require.NoError(t, err)
	require.True(t, got.Truncated)
	out, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Less(t, len(out), 400*model.MaxInstanceIssues, "at most 400 bytes an issue")
}

// A constraint whose evaluation errs on a value that converted (too
// costly) is a constraint_error, not a breach; rule test errs on it too.
func TestCheckInstance_ConstraintError(t *testing.T) {
	p, _, c, o := instanceProject(t)
	f := &model.Field{Name: "costly", Type: "string", Pattern: strings.Repeat("a", 1000)}
	o.Fields = append(o.Fields, f)
	sc := rescope(t, p)
	m := map[string]any{"costly": strings.Repeat("a", 60000)}
	got, err := model.CheckInstance(context.Background(), p, sc, o, m)
	require.NoError(t, err)
	require.Equal(t, []string{"costly:constraint_error"}, withoutRequired(got))
	assert.Contains(t, got.Issues[len(got.Issues)-1].Message, "neither held nor broken")
	e, iss := model.FieldCheck(p, sc, c, o, f)
	require.Empty(t, iss)
	assert.Equal(t, model.ResultError, model.Evaluate(context.Background(), e, model.ObjectVars(m)).Result)
	// A short one is checked.
	got, err = model.CheckInstance(context.Background(), p, sc, o, map[string]any{"costly": "b"})
	require.NoError(t, err)
	assert.Equal(t, []string{"costly:pattern"}, withoutRequired(got))
}

// A field named self does not break its siblings' constraints, nor its own.
func TestCheckInstance_FieldNamedSelf(t *testing.T) {
	p, _, _, o := instanceProject(t)
	o.Fields = append(o.Fields, &model.Field{Name: "self", Type: "string", MaxLength: new(3)})
	sc := rescope(t, p)
	for _, cs := range []struct {
		extra string
		want  []string
	}{
		{`{"self": "abc", "level": 2, "code": "AB"}`, []string{}},
		{`{"self": "abcd", "level": 0, "code": "a"}`, []string{"code:min_length", "code:pattern", "level:min", "self:max_length"}},
	} {
		got, err := model.CheckInstance(context.Background(), p, sc, o, payload(t, cs.extra))
		require.NoError(t, err)
		assert.Equal(t, cs.want, withoutRequired(got), cs.extra)
	}
}

// One element that does not convert, however deep, hides the list's own
// length constraints; past the issue cap it still counts.
func TestCheckInstance_UnconvertedElementHidesListConstraints(t *testing.T) {
	p, sc, _, o := instanceProject(t)
	model.FieldNamed(o, "lines").MaxLength = new(1)
	line := `{"id": "00000000-0000-4000-8000-%012d", "sku": "S", "quantity": 1, "price": {"amount": %s, "currency": "EUR"}}`
	two := func(amount string) map[string]any {
		m := payload(t, validOrder)
		m["lines"] = payload(t, `{"l": [`+fmt.Sprintf(line, 0, "10")+`, `+fmt.Sprintf(line, 1, amount)+`]}`)["l"]
		return m
	}
	got, err := model.CheckInstance(context.Background(), p, sc, o, two("10"))
	require.NoError(t, err)
	assert.Equal(t, []string{"lines:max_length"}, issueKinds(got))
	got, err = model.CheckInstance(context.Background(), p, sc, o, two("10.005"))
	require.NoError(t, err)
	assert.Equal(t, []string{"lines[1].price.amount:scale"}, issueKinds(got), "max_length hidden")
	assert.Equal(t, []string{"lines"}, got.Unconverted)

	// The cap is full of required issues (which convert) before the one
	// element with a scale issue: lines is still unconverted.
	lines := make([]any, model.MaxPayloadItems)
	for i := range lines {
		lines[i] = map[string]any{}
	}
	lines[len(lines)-1] = map[string]any{"price": map[string]any{"amount": "10.005", "currency": "EUR"}}
	got, err = model.CheckInstance(context.Background(), p, sc, o, map[string]any{"lines": lines})
	require.NoError(t, err)
	require.True(t, got.Truncated)
	for _, is := range got.Issues {
		require.Equal(t, model.IssueRequired, is.Kind)
	}
	assert.Equal(t, []string{"lines"}, got.Unconverted)
}

// An enum miss names the value by its type.
func TestCheckInstance_EnumMessages(t *testing.T) {
	p, _, _, o := instanceProject(t)
	o.Fields = append(o.Fields, &model.Field{Name: "inf", Type: "number", Enum: []string{"+Inf", "1"}})
	sc := rescope(t, p)
	m := payload(t, `{"ratio": 1.4, "amt": "0.05", "flag": false, "when": "2024-03-01", "level": 3}`)
	// A payload never reads as an infinity; a Go caller's map can hold one,
	// and an enum value that is no finite number matches nothing.
	m["inf"] = math.Inf(1)
	got, err := model.CheckInstance(context.Background(), p, sc, o, m)
	require.NoError(t, err)
	msgs := map[string]string{}
	for _, is := range got.Issues {
		if is.Kind == model.IssueEnum {
			msgs[is.Path] = is.Message
		}
	}
	assert.Equal(t, map[string]string{
		"ratio": `ratio is the number 1.4, which is not one of its values ("1.5", "2")`,
		"amt":   `amt is the decimal 0.05, which is not one of its values ("1.50")`,
		"flag":  `flag is the boolean false, which is not one of its values ("T")`,
		"when":  `when is the date 2024-03-01, which is not one of its values ("2024-02-29")`,
		"inf":   `inf is the number +Inf, which is not one of its values ("+Inf", "1")`,
	}, msgs)
}

// rescope builds p's scope again, after a test added fields.
func rescope(t *testing.T, p *model.Project) *model.Scope {
	t.Helper()
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	return sc
}

// withoutRequired are fs's issues as issueKinds, less the required ones.
func withoutRequired(fs model.InstanceFields) []string {
	out := []string{}
	for _, k := range issueKinds(fs) {
		if !strings.HasSuffix(k, ":required") {
			out = append(out, k)
		}
	}
	return out
}
