package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// An event name that resolves to an imported object converts nothing
// (no transition resolves to one, project-federation.md): it is not
// converted against a local object of the same Context.Name, whose fields
// differ.
func TestMachineSimulate_ImportedEventConvertsNothing(t *testing.T) {
	t.Parallel()
	files := modeltest.NewMemFS(map[string]string{
		"domainforge.yaml":               "project: {name: Condo, namespace: gov.condo}\nimports:\n" + entry("gov", "../gov", "gov.gov"),
		"contexts/ops/context.yaml":      "name: Ops\n",
		"contexts/ops/objects/tick.yaml": "name: Tick\nkind: event\nfields:\n  - {name: amount, type: string}\n",
		"contexts/ops/objects/box.yaml":  "name: Box\nkind: aggregate\nfields:\n  - {name: status, type: string}\n  - {name: m, type: \"gov:Ops.Money\"}\nmachines:\n  - name: lifecycle\n    field: status\n    states:\n      - {name: A, initial: true}\n    transitions:\n      - {from: A, to: A, event: Tick}\n",
	})
	op := fakeOpener{"../gov": projectFS("gov.gov", map[string]string{
		"contexts/ops/context.yaml":       "name: Ops\n",
		"contexts/ops/objects/tick.yaml":  "name: Tick\nkind: event\nfields:\n  - {name: amount, type: integer}\n",
		"contexts/ops/objects/money.yaml": "name: Money\nkind: value_object\nfields:\n  - {name: amount, type: integer}\n",
	})}
	d := Deps{Files: func() (Files, error) { return files, nil }, Imports: op, Expressions: expr.New()}
	run := func(ev string) (Result[model.SimOutput], error) {
		return MachineSimulate().Run(context.Background(), d, MachineSimulateIn{Machine: "Ops.Box#lifecycle", Event: []string{ev}})
	}
	// The local event's payload still converts, and is refused.
	_, err := run(`Tick={"amount": 5}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "amount")
	// The imported one's converts nothing: the event is rejected, not
	// refused as a bad value of the local Ops.Tick.
	res, err := run(`gov:Ops.Tick={"amount": 5}`)
	require.NoError(t, err)
	require.Len(t, res.Data.Steps, 1)
	assert.Equal(t, model.SimRejected, res.Data.Steps[0].Outcome)
}
