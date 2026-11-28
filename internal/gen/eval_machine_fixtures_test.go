package gen

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// evalLoad loads a project from files, as DomainForge reads one (meta
// included).
func evalLoad(t *testing.T, files map[string]string) *model.Project {
	t.Helper()
	p, err := model.Load(modeltest.NewMemFS(files))
	require.NoError(t, err)
	return p
}

// evalMachineImportProject is a project whose machine's object embeds an
// imported value object and whose events share Context.Name with the
// import's (core's TestMachineSimulate_ImportedEventConvertsNothing): the
// local Ops.Tick's amount is a string, the imported gov:Ops.Tick's an
// integer. A name gov:Ops.Tick resolves to the imported event, so its
// payload converts nothing, and no transition is on it (none may name an
// import's event: import.not_importable): the machine rejects it.
func evalMachineImportProject(t *testing.T) *model.Project {
	t.Helper()
	p := evalLoad(t, map[string]string{
		"domainforge.yaml":               "project: {name: Condo, namespace: gov.condo}\nimports:\n  - {name: gov, path: ../gov, namespace: gov.gov}\n",
		"contexts/ops/context.yaml":      "name: Ops\n",
		"contexts/ops/objects/tick.yaml": "name: Tick\nkind: event\nfields:\n  - {name: amount, type: string}\n",
		"contexts/ops/objects/box.yaml": `name: Box
kind: aggregate
fields:
  - {name: id, type: uuid, identity: true}
  - {name: status, type: string}
  - {name: n, type: integer, required: true}
  - {name: m, type: "gov:Ops.Money"}
rules:
  - id: R-001
    expression: n < 2
    tests:
      - {expect: pass, payload: {n: 0, m: {amount: 1}}}
      - {expect: fail, payload: {n: 5}}
  - id: R-002
    expression: m.amount < 3
    tests:
      - {expect: pass, payload: {m: {amount: 1}}}
      - {expect: fail, payload: {m: {amount: 7}}}
  - id: R-003
    expression: "status != 'B' || n > 1"
    tests:
      - {expect: pass, payload: {status: A, n: 0}}
      - {expect: fail, payload: {status: B, n: 0}}
machines:
  - name: lifecycle
    field: status
    states:
      - {name: A, initial: true}
      - {name: B}
    transitions:
      - {from: A, to: B, event: Tick, guard: "event.amount != 'no'", effects: {n: n + 1}}
      - {from: B, to: A, event: Tick, guard: "size(event.amount) > 1", effects: {m: "{'amount': m.amount + 2}"}}
      - {from: B, to: B, event: Ops.Tick, effects: {n: n - 1}}
`,
	})
	require.Len(t, p.Imports, 1)
	imp := p.Imports[0]
	imp.SetProject(evalLoad(t, map[string]string{
		"domainforge.yaml":                "project: {name: Gov, namespace: gov.gov}\n",
		"contexts/ops/context.yaml":       "name: Ops\n",
		"contexts/ops/objects/tick.yaml":  "name: Tick\nkind: event\nfields:\n  - {name: amount, type: integer}\n",
		"contexts/ops/objects/money.yaml": "name: Money\nkind: value_object\nfields:\n  - {name: amount, type: integer, required: true}\n",
	}))
	imp.Fingerprint = model.ImportFingerprint(imp.Project)
	imp.Tried = true
	return p
}

// evalStaleRefsProject is a project whose event was renamed by hand
// (Paid to Settled in its own file): the machine's transition still
// writes Paid, and its meta.refs entry still names the event's identity,
// so Paid resolves to Settled (meta.stale_name, a warning).
func evalStaleRefsProject(t *testing.T) *model.Project {
	t.Helper()
	const settled = "df://com.example.stale/sx/Paid#01JDZK4N8P5Q6R7S8T9V0W1X2Y"
	return evalLoad(t, map[string]string{
		"domainforge.yaml":         "project: {name: Stale, namespace: com.example.stale}\n",
		"contexts/sx/context.yaml": "name: Sx\n",
		"contexts/sx/objects/paid.yaml": "name: Settled\nkind: event\nfields:\n  - {name: amount, type: integer, required: true}\n" +
			"meta:\n  uri: " + settled + "\n",
		"contexts/sx/objects/thing.yaml": `name: Thing
kind: aggregate
fields:
  - {name: id, type: uuid, identity: true}
  - {name: status, type: string}
  - {name: total, type: integer, required: true}
rules:
  - id: R-001
    expression: total < 10
    tests:
      - {expect: pass, payload: {total: 1}}
      - {expect: fail, payload: {total: 20}}
  - id: R-002
    expression: "status != 'Closed' || total > 0"
    tests:
      - {expect: pass, payload: {status: Open, total: 0}}
      - {expect: fail, payload: {status: Closed, total: 0}}
machines:
  - name: lifecycle
    field: status
    states:
      - {name: Open, initial: true}
      - {name: Closed, terminal: true}
    transitions:
      - {from: Open, to: Open, event: Paid, guard: "!has(event.amount) || event.amount > 0", effects: {total: total + 5}}
      - {from: Open, to: Closed, event: Paid, guard: event.amount == 0}
meta:
  uri: df://com.example.stale/sx/Thing#01JDZK4N8P5Q6R7S8T9V0W1X2Z
  refs:
    Paid: ` + settled + `
`,
	})
}

// evalImportedNames are the Import:Context.Name of every object of p's
// loaded imports: names a random event takes too.
func evalImportedNames(p *model.Project) []string {
	var out []string
	for _, i := range p.Imports {
		if !i.Loaded() {
			continue
		}
		for _, c := range i.Project.Contexts {
			for _, o := range c.Objects {
				out = append(out, i.Name+":"+c.Name+"."+o.Name)
			}
		}
	}
	return out
}

// The two fixtures are valid models (warnings only), and resolve as they
// say: Paid to the renamed Settled, gov:Ops.Tick to the imported event.
func TestEval_MachineFixturesResolve(t *testing.T) {
	t.Parallel()
	for _, p := range []*model.Project{evalMachineImportProject(t), evalStaleRefsProject(t)} {
		for _, pr := range model.Validate(context.Background(), p, model.Options{Expressions: expr.New()}) {
			assert.NotEqual(t, "error", string(pr.Severity), "%s %s", pr.Code, pr.Message)
		}
	}
	stale := evalStaleRefsProject(t)
	r := model.Resolve(stale)
	thing := model.ObjectNamed(stale.Contexts[0], "Thing")
	require.NotNil(t, r.Object(thing, "Paid"))
	assert.Equal(t, "Settled", r.Object(thing, "Paid").Name)
	ev, _ := evalBundle(t, stale)
	st, err := ev.Step("Sx.Thing", map[string]any{"total": int64(1)}, "Sx.Settled", map[string]any{"amount": int64(2)}, evalrt.StepOptions{})
	require.NoError(t, err)
	assert.Equal(t, []any{"fired", int64(6)}, []any{st.Outcome, st.State["total"]}, "Sx.Settled is the event Paid names")
	_, err = ev.Step("Sx.Thing", map[string]any{"total": int64(1)}, "Paid", map[string]any{"amount": "x"}, evalrt.StepOptions{})
	require.Error(t, err, "Paid's payload converts as Settled's")

	imp := evalMachineImportProject(t)
	ev, _ = evalBundle(t, imp)
	box := model.ObjectNamed(imp.Contexts[0], "Box")
	require.NotNil(t, model.Resolve(imp).Object(box, "gov:Ops.Tick"))
	// gov:Ops.Tick converts nothing (the local Ops.Tick would refuse an
	// integer amount), and is rejected, not unknown.
	st, err = ev.Step("Ops.Box", map[string]any{"n": int64(1), "m": map[string]any{"amount": int64(1)}}, "gov:Ops.Tick", map[string]any{"amount": int64(5)},
		evalrt.StepOptions{States: map[string]string{"lifecycle": "B"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"rejected", "no_transition"}, []string{st.Outcome, st.Machines[0].Reason})
	_, err = ev.Step("Ops.Box", map[string]any{"n": int64(1)}, "Tick", map[string]any{"amount": int64(5)}, evalrt.StepOptions{})
	require.Error(t, err)
}
