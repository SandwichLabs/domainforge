package expr

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// withProblems are validate's problems about the with: key of checkout's
// PlaceOrder instance order (instances/0).
func withProblems(probs []contract.Problem, key string) []contract.Problem {
	var out []contract.Problem
	for _, pr := range probs {
		if pr.Field == "instances/0/with/"+key {
			out = append(out, pr)
		}
	}
	return out
}

// A flow instance's with: value is checked by CheckInstance's per-field
// check (docs/project-behaviour.md, Instances and interruptions; the L3 case table, rows D0
// to D22 and the controls): every row's verdict, and the problem's
// message is CheckInstance's first issue on the key, less the issues of a
// constraint validate reports as rule.bad_constraint, with the count of
// the others.
func TestWith_AgreesWithCheckInstance(t *testing.T) {
	f64 := func(v float64) *float64 { return &v }
	i := func(v int) *int { return &v }
	line := func(extra string) string {
		return `{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "price": {"amount": 1, "currency": "EUR"}` + extra + `}`
	}
	cases := []struct {
		row   string
		field *model.Field // added to Order; nil for one of its own
		key   string
		value string // JSON
		// kind and path are the first issue's; "" is a value with: accepts.
		kind, path string
		// bad: the field's constraint is rule.bad_constraint, so its
		// constraint and constraint_error issues are left out.
		bad bool
	}{
		{"F1 a ref to a uuid identity holds a uuid", nil, "customer", `"c-1"`, "format", "customer", false},
		{"F2 a list of uuids is checked per element", &model.Field{Name: "ids", Type: "list uuid"}, "ids", `["00000000-0000-4000-8000-000000000001", "x"]`, "format", "ids[1]", false},
		{"F3 a text field with format email", &model.Field{Name: "mail", Type: "string", Format: "email"}, "mail", `"nobody"`, "format", "mail", false},
		{"D0 the other top-level fields are not required", nil, "customer", `"00000000-0000-4000-8000-0000000000c1"`, "", "", false},
		{"D1 integer max 2^53, 2^53+1", &model.Field{Name: "big", Type: "integer", Max: f64(9007199254740992)}, "big", `9007199254740993`, "max", "big", false},
		{"D2 integer min -2^53, -2^53-1", &model.Field{Name: "big", Type: "integer", Min: f64(-9007199254740992)}, "big", `-9007199254740993`, "min", "big", false},
		{"D3 decimal max 0.1", &model.Field{Name: "d", Type: "decimal", Max: f64(0.1)}, "d", `"0.10000000000000001"`, "max", "d", false},
		{"D4 decimal min 0.3", &model.Field{Name: "d", Type: "decimal", Min: f64(0.3)}, "d", `"0.29999999999999999"`, "min", "d", false},
		{"D5 decimal max 1e20", &model.Field{Name: "d", Type: "decimal", Max: f64(1e20)}, "d", `"100000000000000000001"`, "max", "d", false},
		{"D6 decimal enum [1.50], 1.5", &model.Field{Name: "a", Type: "decimal", Enum: []string{"1.50"}}, "a", `1.5`, "", "", false},
		{"D7 integer enum [+1], 1", &model.Field{Name: "n", Type: "integer", Enum: []string{"+1"}}, "n", `1`, "", "", false},
		{"D8 boolean enum [True], true", &model.Field{Name: "b", Type: "boolean", Enum: []string{"True"}}, "b", `true`, "", "", false},
		{"D9 datetime enum", &model.Field{Name: "w", Type: "datetime", Enum: []string{"2024-01-01T00:00:00Z"}}, "w", `"2025-01-01T00:00:00Z"`, "enum", "w", false},
		{"D10 date enum", &model.Field{Name: "w", Type: "date", Enum: []string{"2024-02-29"}}, "w", `"2024-03-01"`, "enum", "w", false},
		{"D11 duration enum", &model.Field{Name: "ttl", Type: "duration", Enum: []string{"1h"}}, "ttl", `"2h"`, "enum", "ttl", false},
		{"D12 pattern", &model.Field{Name: "s", Type: "string", Pattern: "^[A-Z]+$"}, "s", `"abc"`, "pattern", "s", false},
		{"D13 list enum per element", &model.Field{Name: "tags", Type: "list string", Enum: []string{"a", "b"}}, "tags", `["a","c"]`, "enum", "tags[1]", false},
		{"D14 null in a list", &model.Field{Name: "tags", Type: "list string"}, "tags", `["a",null]`, "null", "tags[1]", false},
		{"D15 embedded Money without its currency", nil, "total", `{"amount": 5}`, "required", "total.currency", false},
		{"D16 embedded Money with a null currency", nil, "total", `{"amount": 5, "currency": null}`, "null", "total.currency", false},
		{"D17 a line's quantity below its min", nil, "lines", `[` + line(`, "quantity": 0`) + `]`, "min", "lines[0].quantity", false},
		{"D18 a line without its id and sku", nil, "lines", `[{"quantity": 1, "price": {"amount": 1, "currency": "EUR"}}]`, "required", "lines[0].id", false},
		{"D18 two lines without their sku (and more)", nil, "lines", `[{"id": "00000000-0000-4000-8000-0000000000a1", "quantity": 1, "price": {"amount": 1, "currency": "EUR"}}, {"id": "b", "quantity": 1, "price": {"amount": 1, "currency": "EUR"}}]`, "required", "lines[0].sku", false},
		{"D19 list integer min (bad_constraint)", &model.Field{Name: "ns", Type: "list integer", Min: f64(0)}, "ns", `[-1]`, "", "", true},
		{"D20 string min (bad_constraint)", &model.Field{Name: "s", Type: "string", Min: f64(1)}, "s", `"x"`, "", "", true},
		{"D21 a pattern that is not RE2 (bad_constraint)", &model.Field{Name: "s", Type: "string", Pattern: "a(?=b)"}, "s", `"ab"`, "", "", true},
		{"control decimal max 2, 3", &model.Field{Name: "d", Type: "decimal", Max: f64(2)}, "d", `3`, "max", "d", false},
		{"control integer max 3, 4", &model.Field{Name: "tries", Type: "integer", Max: f64(3)}, "tries", `4`, "max", "tries", false},
		{"control integer max 2.5 (bad_constraint), 3", &model.Field{Name: "n", Type: "integer", Max: f64(2.5)}, "n", `3`, "max", "n", true},
		{"control number enum [1.0], 1", &model.Field{Name: "r", Type: "number", Enum: []string{"1.0"}}, "r", `1`, "", "", false},
		{"control decimal enum [1.5], 1.50", &model.Field{Name: "a", Type: "decimal", Enum: []string{"1.5"}}, "a", `"1.50"`, "", "", false},
		{"control datetime enum, the same instant", &model.Field{Name: "w", Type: "datetime", Enum: []string{"2024-01-01T00:00:00Z"}}, "w", `"2024-01-01T01:00:00+01:00"`, "", "", false},
		{"control a date off midnight", &model.Field{Name: "w", Type: "date"}, "w", `"2024-03-01T10:00:00Z"`, "type", "w", false},
		{"control string max_length in code points", &model.Field{Name: "s", Type: "string", MaxLength: i(3)}, "s", `"héllo"`, "max_length", "s", false},
		{"control list max_length", &model.Field{Name: "tags", Type: "list string", MaxLength: i(1)}, "tags", `["a","b"]`, "max_length", "tags", false},
		{"control a list element of the wrong type", &model.Field{Name: "ns", Type: "list integer", MaxLength: i(1)}, "ns", `[1,"x"]`, "type", "ns[1]", false},
		{"control decimal scale", &model.Field{Name: "a", Type: "decimal", Scale: i(2)}, "a", `"1.005"`, "scale", "a", false},
		{"control Money amount scale", nil, "total", `{"amount": 5.001, "currency": "EUR"}`, "scale", "total.amount", false},
		{"control a line's quantity 1.5", nil, "lines", `[` + line(`, "quantity": 1.5`) + `]`, "type", "lines[0].quantity", false},
		{"control a whole line", nil, "lines", `[` + line(`, "quantity": 1`) + `]`, "", "", false},
		{"control top-level null", nil, "customer", `null`, "null", "customer", false},
	}
	for _, c := range cases {
		t.Run(c.row, func(t *testing.T) {
			p := example(t)
			_, o := object(p, "Ordering", "Order")
			if c.field != nil {
				o.Fields = append(o.Fields, c.field)
			}
			v, err := model.ParsePayload(`{"`+c.key+`": `+c.value+`}`, "row")
			require.NoError(t, err)
			payload, ok := v.(map[string]any)
			require.True(t, ok)
			fl := p.Contexts[0].Flows[0]
			in := fl.Instances[0]
			in.With = map[string]any{c.key: payload[c.key]}
			probs := validate(p)
			got := withProblems(probs, c.key)

			// What CheckInstance says of the key.
			sc, err := model.NewScope(New(), p, model.Resolve(p))
			require.NoError(t, err)
			fs, err := model.CheckInstance(context.Background(), p, sc, o, payload)
			require.NoError(t, err)
			var issues []model.InstanceIssue
			for _, is := range fs.Issues {
				if is.Path != c.key && !strings.HasPrefix(is.Path, c.key+".") && !strings.HasPrefix(is.Path, c.key+"[") {
					continue
				}
				if c.bad && (is.Kind == model.IssueConstraint || is.Kind == model.IssueConstraintError) {
					continue
				}
				issues = append(issues, is)
			}
			if c.bad {
				assert.Contains(t, contracttest.CodesOf(probs), model.CodeBadConstraint)
			}
			if c.kind == "" {
				assert.Empty(t, issues, "CheckInstance agrees")
				assert.Empty(t, got, "accepted")
				return
			}
			require.NotEmpty(t, issues)
			assert.Equal(t, c.kind, issues[0].Kind)
			assert.Equal(t, c.path, issues[0].Path)
			want := issues[0].Message
			if len(issues) > 1 {
				want += fmt.Sprintf(" (and %d more)", len(issues)-1)
			}
			require.Len(t, got, 1, "one problem per key")
			assert.Equal(t, model.CodeWithValue, got[0].Code)
			assert.Equal(t, contract.SeverityError, got[0].Severity)
			assert.Equal(t, fmt.Sprintf("flow %s: the instance %s starts with %s: %s", fl.Name, in.Name, c.key, want), got[0].Message)
		})
	}

	// D22: a status field is never a with: key, though CheckInstance
	// checks one as a plain field.
	p := example(t)
	p.Contexts[0].Flows[0].Instances[0].With = map[string]any{"status": "placed"}
	got := withProblems(validate(p), "status")
	require.Len(t, got, 1)
	assert.Equal(t, model.CodeWithStatus, got[0].Code)
}

// A literal effect is checked as a with: value is: the same rows for a
// bound past a double, a pattern, a per-element enum and a map literal
// leaving out a required field; the values CEL gives (decimals,
// timestamps, durations, maps and lists of maps) convert as payloads do.
func TestWith_LiteralEffects(t *testing.T) {
	f64 := func(v float64) *float64 { return &v }
	cases := []struct {
		name  string
		field *model.Field // added to Order; nil for one of its own
		key   string
		lit   string
		want  string // the message's end; "" fits
	}{
		{"D1 integer max 2^53", &model.Field{Name: "big", Type: "integer", Max: f64(9007199254740992)}, "big", "9007199254740993", "Order.big cannot hold it: big: it is above its max 9.007199254740992e+15"},
		{"D12 pattern", &model.Field{Name: "s", Type: "string", Pattern: "^[A-Z]+$"}, "s", "'abc'", `Order.s cannot hold it: s: it does not match its pattern "^[A-Z]+$"`},
		{"D13 list enum per element", &model.Field{Name: "tags", Type: "list string", Enum: []string{"a", "b"}}, "tags", "['a', 'c']", `Order.tags cannot hold it: tags[1] is the string "c", which is not one of its values ("a", "b")`},
		{"a map literal without the currency", nil, "total", "{'amount': 1}", "Order.total cannot hold it: total.currency is required and absent"},
		{"a whole map literal", nil, "total", "{'amount': 1, 'currency': 'EUR'}", ""},
		{"a list of maps, one line without its sku", nil, "lines", "[{'id': '00000000-0000-4000-8000-0000000000a1', 'quantity': 1, 'price': {'amount': 1, 'currency': 'EUR'}}]", "Order.lines cannot hold it: lines[0].sku is required and absent"},
		{"a list of whole lines", nil, "lines", "[{'id': '00000000-0000-4000-8000-0000000000a1', 'sku': 'S', 'quantity': 1, 'price': {'amount': 1, 'currency': 'EUR'}}]", ""},
		{"decimal()", &model.Field{Name: "d", Type: "decimal", Max: f64(2)}, "d", "decimal('1.5')", ""},
		{"decimal() past the max", &model.Field{Name: "d", Type: "decimal", Max: f64(2)}, "d", "decimal('2.5')", "Order.d cannot hold it: d: it is above its max 2"},
		{"timestamp() in the enum", &model.Field{Name: "w", Type: "datetime", Enum: []string{"2024-01-01T00:00:00Z"}}, "w", "timestamp('2024-01-01T00:00:00Z')", ""},
		{"timestamp() outside the enum", &model.Field{Name: "w", Type: "datetime", Enum: []string{"2024-01-01T00:00:00Z"}}, "w", "timestamp('2025-01-01T00:00:00Z')", "Order.w cannot hold it: w is the datetime 2025-01-01T00:00:00Z, which is not one of its values"},
		{"duration() in the enum", &model.Field{Name: "ttl", Type: "duration", Enum: []string{"1h"}}, "ttl", "duration('1h')", ""},
		{"duration() outside the enum", &model.Field{Name: "ttl", Type: "duration", Enum: []string{"1h"}}, "ttl", "duration('2h')", "Order.ttl cannot hold it: ttl is the duration 2h0m0s, which is not one of its values"},
		{"a bad constraint is rule.bad_constraint's", &model.Field{Name: "s", Type: "string", Pattern: "a(?=b)"}, "s", "'ab'", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := example(t)
			_, o := object(p, "Ordering", "Order")
			if c.field != nil {
				o.Fields = append(o.Fields, c.field)
			}
			tr := o.Machines[0].Transitions[0]
			tr.Effects = map[string]string{c.key: c.lit}
			var got []string
			for _, pr := range validate(p) {
				if pr.Field == model.EffectProblemField(c.key) {
					got = append(got, pr.Code+": "+pr.Message)
				}
			}
			if c.want == "" {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.Contains(t, got[0], model.CodeEffectType+": ")
			assert.Contains(t, got[0], c.want)
		})
	}
}

// countingExprs counts the compiles of each expression: a field's
// constraints compile once per validation, however many with: values
// they check.
type countingExprs struct {
	n map[string]int
}

type fullScope interface {
	model.ExprScope
	model.ValueCompiler
}

type countingScope struct {
	fullScope
	n map[string]int
}

func (c countingExprs) NewScope(objects map[string][]model.ExprField) (model.ExprScope, error) {
	sc, err := New().NewScope(objects)
	if err != nil {
		return nil, err
	}
	fs, ok := sc.(fullScope)
	if !ok {
		return nil, fmt.Errorf("the engine compiles no values")
	}
	return countingScope{fs, c.n}, nil
}

func (c countingScope) Compile(vars []model.ExprVar, src string) (model.Expression, []model.ExprIssue) {
	c.n[src]++
	return c.fullScope.Compile(vars, src)
}

// Hostile with: values (review item 2): many instances, each with a list
// of lines near the payload limits whose sku has a pattern. Each value is
// checked in one pass over one compile of the pattern, every instance's
// breach is its own problem, and the work is bounded by the validation's
// budget: one that runs out leaves the constraints unevaluated, counted
// in one rule.unchecked warning, and never reports a value as broken.
func TestWith_HostileValuesAreBounded(t *testing.T) {
	const instances, lines = 40, 600
	build := func() *model.Project {
		p := example(t)
		_, ol := object(p, "Ordering", "OrderLine")
		model.FieldNamed(ol, "sku").Pattern = "^[A-Z]+$"
		fl := p.Contexts[0].Flows[0]
		for n := range instances {
			ls := make([]any, lines)
			for j := range ls {
				sku := "S"
				if j == lines-1 {
					sku = "s" // the last line breaks the pattern
				}
				ls[j] = map[string]any{"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", j), "sku": sku, "quantity": 1, "price": map[string]any{"amount": 1, "currency": "EUR"}}
			}
			fl.Instances = append(fl.Instances, &model.Instance{Name: fmt.Sprintf("bulk%d", n), Aggregate: "Order", With: map[string]any{"lines": ls}})
		}
		return p
	}
	p := build()
	require.NoError(t, model.CheckPayload(p.Contexts[0].Flows[0].Instances[2].With, "a bulk with:"), "within the payload limits")
	count := countingExprs{n: map[string]int{}}
	probs := model.Validate(context.Background(), p, model.Options{Expressions: count, WithBudget: time.Hour})
	var bulk []string
	for _, pr := range probs {
		if pr.Code == model.CodeWithValue {
			bulk = append(bulk, pr.Message)
		}
	}
	require.Len(t, bulk, instances, "one problem per instance")
	assert.Contains(t, bulk[0], fmt.Sprintf(`lines[%d].sku: it does not match its pattern "^[A-Z]+$"`, lines-1))
	assert.Equal(t, 1, count.n[`sku.matches("^[A-Z]+$")`], "the pattern compiles once: %v", count.n)

	// A spent budget (injected): no value is reported broken, and each is
	// an error that says it was not checked (fail closed).
	probs = model.Validate(context.Background(), build(), model.Options{Expressions: New(), WithBudget: -1})
	var unchecked []string
	for _, pr := range probs {
		if pr.Code == model.CodeWithValue {
			assert.Equal(t, contract.SeverityError, pr.Severity)
			unchecked = append(unchecked, pr.Message)
		}
	}
	require.Len(t, unchecked, instances, "one per instance")
	assert.Equal(t, "flow PlaceOrder: the instance bulk0 starts with lines: "+model.WithUnchecked+model.BudgetRanOut, unchecked[0])

	// A memo of values checked to the end: a second validation with a
	// spent budget reuses them, so before and after an edit agree.
	memo := model.NewCaseMemo()
	model.Validate(context.Background(), build(), model.Options{Expressions: New(), Cases: memo, WithBudget: time.Hour})
	again := 0
	for _, pr := range model.Validate(context.Background(), build(), model.Options{Expressions: New(), Cases: memo, WithBudget: -1}) {
		if pr.Code == model.CodeWithValue {
			assert.NotContains(t, pr.Message, model.WithUnchecked)
			again++
		}
	}
	assert.Equal(t, instances, again)
}

// A constraint on an imported object's field is not validated in the
// importing project (no rule.bad_constraint there), so its issues on a
// with: value are not left out: a constraint that does not compile is
// flow.with_value, as a broken one is.
func TestWith_ImportedFieldsKeepTheirIssues(t *testing.T) {
	load := func(files map[string]string) *model.Project {
		p, err := model.Load(modeltest.NewMemFS(files))
		require.NoError(t, err)
		return p
	}
	rlto := load(map[string]string{
		"domainforge.yaml":              "project: {name: RLTO, namespace: gov.chicago.rlto}\n",
		"contexts/leasing/context.yaml": "name: Leasing\n",
		"contexts/leasing/objects/money.yaml": "name: Money\nkind: value_object\nfields:\n" +
			"  - {name: amount, type: integer, required: true, min: 1}\n  - {name: code, type: string, required: true, min: 1}\n",
	})
	p := load(map[string]string{
		"domainforge.yaml":            "project: {name: Condo, namespace: gov.chicago.condo}\nimports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.chicago.rlto\n",
		"contexts/units/context.yaml": "name: Units\n",
		"contexts/units/objects/unit.yaml": "name: Unit\nkind: aggregate\nfields:\n  - {name: id, type: uuid, identity: true}\n" +
			"  - {name: rent, type: 'RLTO:Leasing.Money'}\n  - {name: note, type: string, min: 1}\n",
		"contexts/units/flows/let.yaml": "name: Let\ninstances:\n  - {name: u, aggregate: Unit, with: {rent: {amount: 0, code: EUR}, note: x}}\nsteps:\n  - {command: Let, instance: u}\n",
	})
	require.Len(t, p.Imports, 1)
	imp := p.Imports[0]
	imp.Project, imp.Fingerprint, imp.Tried = rlto, model.ImportFingerprint(rlto), true

	probs := validate(p)
	var bad, with []string
	for _, pr := range probs {
		switch pr.Code {
		case model.CodeBadConstraint:
			bad = append(bad, pr.Message)
		case model.CodeWithValue:
			with = append(with, pr.Field+": "+pr.Message)
		}
	}
	require.Len(t, bad, 1, "only the local note's min: %v", bad)
	assert.Contains(t, bad[0], "Unit.note")
	require.Len(t, with, 1, "the local note's bad min is left to rule.bad_constraint: %v", with)
	assert.Contains(t, with[0], "instances/0/with/rent: flow Let: the instance u starts with rent: rent.amount: it is below its min 1 (and 1 more)")

	// The imported code's min (on text, which does not compile) alone.
	p.Contexts[0].Flows[0].Instances[0].With["rent"] = map[string]any{"amount": 1, "code": "EUR"}
	with = nil
	for _, pr := range validate(p) {
		if pr.Code == model.CodeWithValue {
			with = append(with, pr.Message)
		}
	}
	require.Len(t, with, 1)
	assert.Contains(t, with[0], "rent.code: its min constraint cannot be checked")
}
