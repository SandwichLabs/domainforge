package expr

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The checkout example, with its lifecycle, rules and flow, checked with
// CEL.
func example(t *testing.T) *model.Project {
	t.Helper()
	p, err := model.Load(os.DirFS("../../examples/checkout"))
	require.NoError(t, err)
	return p
}

func validate(p *model.Project) []contract.Problem {
	return model.Validate(context.Background(), p, model.Options{Expressions: New()})
}

func codes(ps []contract.Problem) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Code)
	}
	return out
}

func object(p *model.Project, ctx, name string) (*model.Context, *model.Object) {
	c := model.ContextNamed(p, ctx)
	return c, model.ObjectNamed(c, name)
}

// No false positives: the example's guards type-check and its rules' cases
// pass; the only finding is the schema database it was not checked with.
func TestExample_ValidatesCleanWithCEL(t *testing.T) {
	assert.Equal(t, []string{model.CodeSchemaUnchecked}, codes(validate(example(t))))
}

func TestValidate_ExpressionProblems(t *testing.T) {
	cases := []struct {
		name     string
		mut      func(p *model.Project)
		code     string
		contains string
	}{
		{"a rule that does not type-check", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[0].Expression = "total.amout > 0.0"
		}, model.CodeRuleTypeError, "rule R-001: undefined field 'amout' (line 1, column 6)"},
		{"a rule that is not a bool", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[1].Expression = "size(lines)"
		}, model.CodeRuleTypeError, "not a bool"},
		{"a guard that does not type-check", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Machines[0].Transitions[1].Guard = "event.total == total"
		}, model.CodeRuleTypeError, "the guard of Order#lifecycle/Placed:PaymentReceived:Paid: undefined field 'total'"},
		{"a case the rule fails", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[0].Tests[0].Expect = model.ExpectFail
		}, model.CodeRuleTestFailed, "rule R-001: test 1 (lines add up) expects fail but the rule holds"},
		{"a case that cannot be evaluated", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			delete(o.Rules[0].Tests[0].Payload, "total")
		}, model.CodeRuleTestFailed, "it could not be evaluated: no such attribute"},
		{"a payload of the wrong shape", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[0].Tests[0].Payload["lines"] = "two"
		}, model.CodeRuleTestFailed, `lines: the payload gives the string "two", where a list is declared`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := example(t)
			tc.mut(p)
			probs := validate(p)
			i := slices.IndexFunc(probs, func(pr contract.Problem) bool { return pr.Code == tc.code })
			require.GreaterOrEqual(t, i, 0, "%+v", probs)
			assert.Contains(t, probs[i].Message, tc.contains)
			assert.Equal(t, contract.SeverityError, probs[i].Severity)
			assert.NotEmpty(t, probs[i].URI)
			assert.NotEmpty(t, probs[i].Hint)
			assert.False(t, model.BlocksWrite(probs), "an expression problem is semantic: the write goes ahead")
		})
	}
}

func TestRules_KindsAndEnforcement(t *testing.T) {
	p := example(t)
	_, money := object(p, "Ordering", "Money")
	money.Rules = append(money.Rules,
		&model.Rule{ID: "R-010", Expression: "amount >= 0.0 || currency == 'XXX'"},
		&model.Rule{ID: "R-011", Expression: "amount >= 0.0"},
		&model.Rule{ID: "R-012", Message: "Amounts are rounded to the currency's minor unit."},
		&model.Rule{ID: "R-013", Expression: "amount >"},
	)
	sc, err := New().NewScope(model.ExprObjects(p, model.Resolve(p)))
	require.NoError(t, err)
	got := map[string][2]string{}
	for _, r := range model.Rules(p, sc) {
		got[r.ID] = [2]string{r.Kind, r.Enforcement}
	}
	assert.Equal(t, map[string][2]string{
		"Ordering.OrderLine.quantity": {model.RuleKindField, model.EnforceNative},
		"R-001":                       {model.RuleKindInvariant, model.EnforceExtension},
		"R-002":                       {model.RuleKindInvariant, model.EnforceExtension},
		"Ordering.Order#lifecycle/Placed:PaymentReceived:Paid": {model.RuleKindGuard, model.EnforceExtension},
		"R-010": {model.RuleKindCrossField, model.EnforceExtension},
		"R-011": {model.RuleKindField, model.EnforceExtension},
		"R-012": {model.RuleKindCrossField, model.EnforceDocs},
		"R-013": {model.RuleKindCrossField, model.EnforceExtension}, // does not compile: kind from its object
	}, got)
}

func TestFieldCheck(t *testing.T) {
	p := example(t)
	c, line := object(p, "Ordering", "OrderLine")
	q := model.FieldNamed(line, "quantity")
	assert.Equal(t, "quantity >= 1 && quantity <= 99", model.ConstraintExpression(q))
	sku := model.FieldNamed(line, "sku")
	sku.Pattern, sku.MinLength = "^[A-Z]{3}-[0-9]+$", new(3)
	assert.Equal(t, `size(sku) >= 3 && sku.matches("^[A-Z]{3}-[0-9]+$")`, model.ConstraintExpression(sku))

	sc, err := New().NewScope(model.ExprObjects(p, model.Resolve(p)))
	require.NoError(t, err)
	e, issues := model.FieldCheck(p, sc, c, line, q)
	require.Empty(t, issues)
	for payload, want := range map[string]string{
		`{"quantity": 0}`:   model.ResultFail,
		`{"quantity": 1}`:   model.ResultPass,
		`{"quantity": 100}`: model.ResultFail,
		`{"sku": "x"}`:      model.ResultPass, // absent: required is another matter
	} {
		v, err := model.ParsePayload(payload, "payload")
		require.NoError(t, err)
		m, ok := v.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, want, model.Evaluate(context.Background(), e, model.ObjectVars(m)).Result, payload)
	}
	e, issues = model.FieldCheck(p, sc, c, line, sku)
	require.Empty(t, issues)
	assert.Equal(t, model.ResultFail, model.Evaluate(context.Background(), e, map[string]any{"sku": "abc-1", "self": map[string]any{"sku": "abc-1"}}).Result)
	assert.Equal(t, model.ResultPass, model.Evaluate(context.Background(), e, map[string]any{"sku": "ABC-1", "self": map[string]any{"sku": "ABC-1"}}).Result)
}

func TestSimulate(t *testing.T) {
	p := example(t)
	c, order := object(p, "Ordering", "Order")
	m := order.Machines[0]
	sc, err := New().NewScope(model.ExprObjects(p, model.Resolve(p)))
	require.NoError(t, err)
	eur := func(n int64) map[string]any { return map[string]any{"amount": n, "currency": "EUR"} }
	paid := func(n int64) model.SimEvent {
		return model.SimEvent{Name: "PaymentReceived", Payload: map[string]any{"amount": eur(n)}}
	}
	run := func(in model.SimInput) model.SimOutput {
		t.Helper()
		in.Object = map[string]any{"total": eur(25)}
		out, err := model.Simulate(context.Background(), p, sc, c, order, m, in)
		require.NoError(t, err)
		return out
	}

	out := run(model.SimInput{Events: []model.SimEvent{{Name: "OrderPlaced"}, paid(25), {Name: "OrderShipped"}, {Name: "OrderDelivered"}}})
	assert.True(t, out.Completed)
	assert.Equal(t, "Draft", out.Start)
	assert.Equal(t, "Delivered", out.Final)
	assert.True(t, out.Terminal)
	assert.Equal(t, "Placed:PaymentReceived:Paid", out.Steps[1].Fired)
	assert.Equal(t, model.ResultPass, out.Steps[1].Candidates[0].Result)
	assert.Equal(t, "Delivered is terminal", out.Steps[3].Note)

	// The guard fails on a short payment; the order stays Placed.
	out = run(model.SimInput{Events: []model.SimEvent{{Name: "OrderPlaced"}, paid(20)}})
	assert.False(t, out.Completed)
	assert.Equal(t, model.SimBlocked, out.Steps[1].Outcome)
	assert.Equal(t, model.ResultFail, out.Steps[1].Candidates[0].Result)
	assert.Equal(t, "Placed", out.Final)

	// An event with no transition from the state is rejected.
	out = run(model.SimInput{Events: []model.SimEvent{{Name: "OrderShipped"}}})
	assert.Equal(t, model.SimRejected, out.Steps[0].Outcome)
	assert.Equal(t, "no transition leaves Draft on OrderShipped", out.Steps[0].Note)

	// A guard that cannot be evaluated (no payload) is an error, not a pass.
	out = run(model.SimInput{From: "Placed", Events: []model.SimEvent{{Name: "PaymentReceived"}, {Name: "OrderCancelled"}}})
	assert.Equal(t, model.ResultError, out.Steps[0].Candidates[0].Result)
	assert.Contains(t, out.Steps[0].Candidates[0].Error, "no such")
	assert.Equal(t, "Placed:OrderCancelled:Cancelled", out.Steps[1].Fired)

	_, err = model.Simulate(context.Background(), p, sc, c, order, m, model.SimInput{From: "Lost"})
	assert.ErrorContains(t, err, "has no state Lost")
}

// Each field type maps to its CEL type.
func TestFieldExprType(t *testing.T) {
	p := example(t)
	r := model.Resolve(p)
	_, order := object(p, "Ordering", "Order")
	_, pay := object(p, "Payments", "Payment")
	str, dbl := model.ExprType{Kind: model.ExprString}, model.ExprType{Kind: model.ExprDouble}
	money := model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}
	cases := map[string]model.ExprType{
		"string": str, "text": str, "uuid": str, "uri": str, "email": str,
		"integer": {Kind: model.ExprInt}, "number": dbl, "decimal": dbl, "boolean": {Kind: model.ExprBool},
		"date": {Kind: model.ExprTimestamp}, "datetime": {Kind: model.ExprTimestamp}, "duration": {Kind: model.ExprDuration},
		"ref Customer":     str,
		"list ref Order":   {Kind: model.ExprList, Elem: &str},
		"Money":            money,
		"list OrderLine":   {Kind: model.ExprList, Elem: &model.ExprType{Kind: model.ExprObject, Object: "Ordering.OrderLine"}},
		"Basket":           {Kind: model.ExprDyn},
		"list<":            {Kind: model.ExprDyn},
		"Payments.Payment": {Kind: model.ExprObject, Object: "Payments.Payment"},
	}
	for typ, want := range cases {
		assert.Equal(t, want, model.FieldExprType(r, order, typ), typ)
	}
	assert.Equal(t, money, model.FieldExprType(r, pay, "Ordering.Money"))
}

// The spec (DomainForge modelled in itself) has a lifecycle and a rule
// too, and validates clean with CEL.
func TestSpec_ValidatesCleanWithCEL(t *testing.T) {
	p, err := model.Load(os.DirFS("../../spec"))
	require.NoError(t, err)
	assert.Equal(t, []string{model.CodeSchemaUnchecked}, codes(validate(p)))
}
