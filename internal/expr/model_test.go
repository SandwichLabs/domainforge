package expr

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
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
		}, model.CodeRuleTypeError, "rule R-001 does not type-check (line 1, column 6): undefined field 'amout'"},
		{"a rule that is not a bool", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[1].Expression = "size(lines)"
		}, model.CodeRuleTypeError, "not a bool"},
		{"a guard that does not type-check", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Machines[0].Transitions[1].Guard = "event.total == total"
		}, model.CodeRuleTypeError, "the guard of Order#lifecycle/Placed:PaymentReceived:Paid does not type-check (line 1, column 6): undefined field 'total'"},
		{"a case the rule fails", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			o.Rules[0].Tests[0].Expect = model.ExpectFail
		}, model.CodeRuleTestFailed, "rule R-001: test 1 (lines add up) expects fail but the rule holds"},
		{"a case that cannot be evaluated", func(p *model.Project) {
			_, o := object(p, "Ordering", "Order")
			delete(o.Rules[0].Tests[0].Payload, "total")
		}, model.CodeRuleTestFailed, "it could not be evaluated: evaluating it failed: the payload does not set a value it reads (CEL: no such attribute(s): total)"},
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
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	got := map[string][2]string{}
	for _, r := range model.Rules(p, sc) {
		got[r.ID] = [2]string{r.Kind, r.Enforcement}
	}
	assert.Equal(t, map[string][2]string{
		"Ordering.OrderLine.quantity": {model.RuleKindField, model.EnforceNative},
		"R-001":                       {model.RuleKindInvariant, model.EnforceExtension},
		"R-002":                       {model.RuleKindInvariant, model.EnforceExtension},
		"Ordering.Order#lifecycle/Draft:OrderPlaced:Placed":                    {model.RuleKindGuard, model.EnforceExtension},
		"Ordering.Order#lifecycle/Placed:PaymentReceived:Paid":                 {model.RuleKindGuard, model.EnforceExtension},
		"Payments.Payment#lifecycle/Pending:Ordering.PaymentReceived:Captured": {model.RuleKindGuard, model.EnforceExtension},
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

	sc, err := model.NewScope(New(), p, model.Resolve(p))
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
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	eur := func(n int64) map[string]any { return map[string]any{"amount": n, "currency": "EUR"} }
	paid := func(n int64) model.SimEvent {
		return model.SimEvent{Name: "PaymentReceived", Payload: map[string]any{"amount": eur(n)}}
	}
	run := func(in model.SimInput) model.SimOutput {
		t.Helper()
		if in.Object == nil {
			in.Object = map[string]any{"total": eur(25), "lines": []any{map[string]any{"quantity": int64(1), "price": eur(25)}}}
		}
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

	// The same event twice carries its own payload each time (issue #47):
	// a short payment is blocked, then the full one is taken.
	out = run(model.SimInput{Events: []model.SimEvent{{Name: "OrderPlaced"}, paid(20), paid(25)}})
	require.Len(t, out.Steps, 3)
	assert.Equal(t, model.SimBlocked, out.Steps[1].Outcome)
	assert.Equal(t, model.SimFired, out.Steps[2].Outcome)
	assert.Equal(t, "Paid", out.Final)
	// And the other way round: the full one fires, the second is rejected in Paid.
	out = run(model.SimInput{Events: []model.SimEvent{{Name: "OrderPlaced"}, paid(25), paid(20)}})
	assert.Equal(t, model.SimFired, out.Steps[1].Outcome)
	assert.Equal(t, model.SimRejected, out.Steps[2].Outcome)
	assert.Equal(t, "Paid", out.Final)
	// An interruption repeating an event's name binds its own payload too.
	out = run(model.SimInput{From: "Placed", Events: []model.SimEvent{paid(20)},
		Interrupt: &model.SimInterrupt{When: "late", Event: paid(25)}})
	assert.Equal(t, model.SimBlocked, out.Steps[0].Outcome)
	require.NotNil(t, out.Interruption)
	require.NotNil(t, out.Interruption.Step)
	assert.Equal(t, model.SimFired, out.Interruption.Step.Outcome)
	assert.Equal(t, "Paid", out.Final)

	// An order with no lines is not placed: PlaceOrder's failure path.
	out = run(model.SimInput{Object: map[string]any{"total": eur(0), "lines": []any{}}, Events: []model.SimEvent{{Name: "OrderPlaced"}}})
	assert.Equal(t, model.SimBlocked, out.Steps[0].Outcome)
	assert.Equal(t, model.ResultFail, out.Steps[0].Candidates[0].Result)
	assert.Equal(t, "Draft", out.Final)

	// An event with no transition from the state is rejected.
	out = run(model.SimInput{Events: []model.SimEvent{{Name: "OrderShipped"}}})
	assert.Equal(t, model.SimRejected, out.Steps[0].Outcome)
	assert.Equal(t, "no transition leaves Draft on OrderShipped", out.Steps[0].Note)

	// A guard that cannot be evaluated (no payload) is an error, not a pass.
	out = run(model.SimInput{From: "Placed", Events: []model.SimEvent{{Name: "PaymentReceived"}, {Name: "OrderCancelled"}}})
	assert.Equal(t, model.ResultError, out.Steps[0].Candidates[0].Result)
	assert.Contains(t, out.Steps[0].Candidates[0].Error, "no such")
	assert.Equal(t, model.SimBlocked, out.Steps[0].Outcome)
	assert.Contains(t, out.Steps[0].Note, "could not be evaluated, so no later transition was tried")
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
		"integer": {Kind: model.ExprInt}, "number": dbl, "decimal": {Kind: model.ExprDecimal}, "boolean": {Kind: model.ExprBool},
		"date": {Kind: model.ExprTimestamp, Date: true}, "datetime": {Kind: model.ExprTimestamp}, "duration": {Kind: model.ExprDuration},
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
	// GenerateOutputs' and ApplyDocument's failures are prose no guard can
	// take (REQ-039).
	assert.Equal(t, []string{model.CodeFlowFailureUnreach, model.CodeFlowFailureUnreach, model.CodeSchemaUnchecked}, codes(validate(p)))
}

// The review's scenarios: a rule that multiplies a stored 50 KB value with
// replace, or joins a range, is refused at once with a problem instead of
// allocating gigabytes during validate.
func TestValidate_HostileRulesAreBounded(t *testing.T) {
	for _, src := range []string{
		"size(name.replace('a', name).replace('a', name)) > 0",
		`lists.range(10000).map(x, name).join("") != ""`,
	} {
		p := example(t)
		_, customer := object(p, "Ordering", "Customer")
		customer.Rules = append(customer.Rules, &model.Rule{ID: "R-009", Expression: src,
			Tests: []*model.RuleTest{{Expect: model.ExpectPass, Payload: map[string]any{"name": strings.Repeat("a", 50_000)}}}})
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		probs := validate(p)
		runtime.ReadMemStats(&after)
		assert.Contains(t, codes(probs), model.CodeRuleTypeError, src)
		assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), src)
	}
}

// A stored case over the payload limit fails, saying why.
func TestValidate_OversizedCase(t *testing.T) {
	p := example(t)
	_, order := object(p, "Ordering", "Order")
	order.Rules[0].Tests[0].Payload["note"] = strings.Repeat("a", model.MaxPayloadBytes)
	probs := validate(p)
	i := slices.IndexFunc(probs, func(pr contract.Problem) bool { return pr.Code == model.CodeRuleTestFailed })
	require.GreaterOrEqual(t, i, 0, "%+v", probs)
	assert.Contains(t, probs[i].Message, "the payload is too large")
	assert.Contains(t, codes(probs), model.CodeUnknownPayloadKey, "note is not a field of Order")
}

// Simulations are bounded: more than MaxSimEvents events is refused, and
// the most events on a large object allocate little, because the object is
// converted once and only its status field changes per step (converting
// its 900 lines at every step would allocate hundreds of MiB).
func TestSimulate_Limits(t *testing.T) {
	p := example(t)
	c, order := object(p, "Ordering", "Order")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	events := make([]model.SimEvent, model.MaxSimEvents+1)
	for i := range events {
		events[i] = model.SimEvent{Name: "OrderPlaced"}
	}
	_, err = model.Simulate(context.Background(), p, sc, c, order, order.Machines[0], model.SimInput{Events: events})
	var limit *model.LimitError
	require.ErrorAs(t, err, &limit)

	lines := make([]any, 900)
	for i := range lines {
		lines[i] = map[string]any{"quantity": int64(1), "price": map[string]any{"amount": int64(1), "currency": "EUR"}}
	}
	obj := map[string]any{"lines": lines, "total": map[string]any{"amount": int64(900), "currency": "EUR"}}
	events = events[:model.MaxSimEvents]
	for i := range events {
		events[i] = model.SimEvent{Name: "PaymentReceived", Payload: map[string]any{"amount": map[string]any{"amount": int64(900), "currency": "EUR"}}}
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	out, err := model.Simulate(context.Background(), p, sc, c, order, order.Machines[0], model.SimInput{From: "Placed", Object: obj, Events: events})
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	assert.Len(t, out.Steps, model.MaxSimEvents)
	assert.Equal(t, model.SimFired, out.Steps[0].Outcome)
	assert.Equal(t, model.SimRejected, out.Steps[1].Outcome)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), "allocated") // ~9 MiB
}
