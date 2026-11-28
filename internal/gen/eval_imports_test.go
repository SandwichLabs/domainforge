package gen

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// evalImportProject is a project embedding an imported value object (which
// embeds another): its fields convert, and are checked, by the import's
// declarations.
func evalImportProject(t *testing.T) *model.Project {
	t.Helper()
	load := func(files map[string]string) *model.Project {
		p, err := model.Load(modeltest.NewMemFS(files))
		require.NoError(t, err)
		return p
	}
	p := load(map[string]string{
		"domainforge.yaml":            "project: {name: Condo, namespace: gov.chicago.condo}\nimports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.chicago.rlto\n",
		"contexts/units/context.yaml": "name: Units\n",
		"contexts/units/objects/unit.yaml": "name: Unit\nkind: aggregate\nfields:\n  - {name: id, type: uuid, identity: true}\n" +
			"  - {name: rent, type: \"RLTO:Leasing.Money\", required: true}\n  - {name: fees, type: \"list RLTO:Leasing.Money\"}\n" +
			"rules:\n  - {id: R-001, expression: \"rent.amount > 0 && rent.currency.code == 'USD'\"}\n" +
			"  - {id: R-002, expression: \"fees.all(f, f.amount >= 0) || size(fees) == 0\"}\n  - {id: R-003, expression: \"size(fees) < 3\"}\n",
	})
	require.Len(t, p.Imports, 1)
	imp := p.Imports[0]
	imp.SetProject(load(map[string]string{
		"domainforge.yaml":              "project: {name: RLTO, namespace: gov.chicago.rlto}\n",
		"contexts/leasing/context.yaml": "name: Leasing\n",
		"contexts/leasing/objects/money.yaml": "name: Money\nkind: value_object\nfields:\n" +
			"  - {name: amount, type: integer, required: true, min: 0, max: 100000}\n  - {name: currency, type: Currency, required: true}\n",
		"contexts/leasing/objects/currency.yaml": "name: Currency\nkind: value_object\nfields:\n  - {name: code, type: string, required: true, enum: [USD, EUR], min_length: 3}\n",
	}))
	imp.Fingerprint = model.ImportFingerprint(imp.Project)
	imp.Tried = true
	return p
}

// The imported objects are in the bundle, and CheckObject and TestRule
// agree with DomainForge through them.
func TestEval_ImportedObjectsAgree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := evalImportProject(t)
	ev, _ := evalBundle(t, p)
	assert.Equal(t, []string{"Units.Unit", "RLTO:Leasing.Money", "RLTO:Leasing.Currency"}, ev.Objects())
	or := newEvalOracle(t, p)
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	usd := map[string]any{"code": "USD"}
	states := []map[string]any{
		{},
		{"id": "a", "rent": map[string]any{"amount": int64(5), "currency": usd}},
		{"id": "a", "rent": map[string]any{"amount": int64(-5), "currency": map[string]any{"code": "GB"}}},
		{"id": "a", "rent": map[string]any{"amount": "5", "currency": usd}},
		{"id": "a", "rent": map[string]any{"amount": int64(5)}},
		{"id": "a", "rent": map[string]any{"amount": int64(200000), "currency": map[string]any{"code": "EUR", "zz": nil}}},
		{"id": "a", "rent": map[string]any{"amount": int64(5), "currency": usd},
			"fees": []any{map[string]any{"amount": int64(1), "currency": usd}, map[string]any{"amount": int64(-1), "currency": usd}}},
		{"id": "a", "rent": "x", "fees": []any{nil, "y"}},
		{"id": "a", "rent": nil},
	}
	compared, issues := 0, 0
	for _, st := range states {
		mp := evalWireModel(t, st)
		got, gerr := ev.CheckObject("Units.Unit", evalWire(t, st))
		fields, werr := model.CheckInstance(ctx, p, or.sc, o, mp)
		var rules []model.InstanceRule
		if werr == nil {
			rules, werr = model.InstanceRules(ctx, p, or.sc, c, o, mp, fields.Unconverted)
		}
		require.Equal(t, werr != nil, gerr != nil, "%v: %v / %v", st, werr, gerr)
		if werr != nil {
			continue
		}
		var theirs, mine []evalIssue
		for _, is := range fields.Issues {
			theirs = append(theirs, evalIssue{is.Path, is.Kind})
		}
		for _, is := range got.Fields {
			mine = append(mine, evalIssue{is.Path, is.Kind})
		}
		issues += len(theirs)
		require.Equal(t, theirs, mine, "%v", st)
		require.Len(t, got.Rules, len(rules))
		for i, r := range rules {
			if got.Rules[i].Result == evalrt.ResultUnsupported {
				continue
			}
			compared++
			assert.Equal(t, r.Result, got.Rules[i].Result, "%s %v: %s / %v", r.ID, st, r.Error, got.Rules[i].Error)
		}
		for _, rl := range o.Rules {
			res, err := ev.TestRule(rl.ID, evalWire(t, st))
			require.NoError(t, err)
			if res.Result == evalrt.ResultUnsupported {
				continue
			}
			chk, iss := or.sc.Compile(model.RuleVars(or.r, c, o), rl.Expression)
			require.Empty(t, iss)
			want := model.Evaluate(ctx, chk, model.ObjectVars(mp))
			compared++
			assert.Equal(t, want.Result, res.Result, "%s %v: %s / %v", rl.ID, st, want.Error, res.Error)
		}
	}
	assert.Positive(t, issues)
	assert.GreaterOrEqual(t, compared, 2*len(states))
}
