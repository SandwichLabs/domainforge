package gen

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The flow differential (the review of G1): what machine simulate says a
// delivery does, machine by machine, must be a state TLC can reach in the
// flow's module. Pair has two machines on one event E, each guarded by
// what the tla target cannot translate (startsWith): life by one guard,
// side by thirteen, past the cap on unknowns, so each machine's guards
// collapse to one unknown and one error boolean of its own (one shared
// pair moved both or neither). Simulated on a Pair named zed, E fires
// life and leaves side where it is; so a failure path or an interruption that delivers E as
// compensation can leave Pair with life moved and side not. Other has one
// guard on the event's payload: two instances of it see one interruption's
// event, one payload, so they never disagree. The module is written to
// testdata/tla/differential (go test -update) with FlowSplit.tla and .cfg
// over it, which task tla:check runs.
func flowDiffDoc() string {
	var side, guards strings.Builder
	for i := range 13 {
		fmt.Fprintf(&side, ", {name: B%d, terminal: true}", i)
		fmt.Fprintf(&guards, "              - {from: A, to: B%d, event: E, guard: \"name.startsWith('%c')\"}\n", i, 'a'+i)
	}
	return `
project: {name: Split, namespace: com.example.split}
contexts:
  - name: S
    objects:
      - name: Pair
        kind: aggregate
        fields:
          - {name: name, type: string, required: true}
          - {name: life, type: string, required: true}
          - {name: side, type: string, required: true}
        machines:
          - name: life
            field: life
            states: [{name: A, initial: true}, {name: B, terminal: true}]
            transitions: [{from: A, to: B, event: E, guard: "name.startsWith('z')"}]
          - name: side
            field: side
            states: [{name: A, initial: true}` + side.String() + `]
            transitions:
` + guards.String() + `      - name: Other
        kind: aggregate
        fields: [{name: status, type: string, required: true}]
        machines:
          - name: lifecycle
            field: status
            states: [{name: X, initial: true}, {name: Y, terminal: true}]
            transitions: [{from: X, to: Y, event: E, guard: event.k > 0}]
      - name: E
        kind: event
        fields: [{name: k, type: integer, required: true}]
    flows:
      - name: Split
        instances:
          - {name: p, aggregate: Pair}
          - {name: o1, aggregate: Other}
          - {name: o2, aggregate: Other}
        steps:
          - {command: go, instance: p, event: E, failures: [{when: refused, event: E}]}
        interruptions:
          - {when: cut, event: E}
`
}

// flowSplitWitnesses are the states the review found unreachable before:
// life moved and side not, after a failure's or an interruption's
// compensation; and the one that must stay unreachable: o1 and o2 told
// apart by one interruption.
const flowSplitWitnesses = `---- MODULE FlowSplit ----
EXTENDS S_Split
\* Violated: a failure's compensation moves life and leaves side (each machine's own unknown).
Witness_FailedLifeOnly == ~((pc = "failed") /\ (p_life = "B") /\ (p_side = "A"))
\* Violated: an interruption's compensation does the same.
Witness_InterruptedLifeOnly == ~((pc = "interrupted") /\ (p_life = "B") /\ (p_side = "A"))
\* Holds: one interruption delivers one event, one payload, to o1 and o2.
OnePayload == (pc = "interrupted") => (o1_lifecycle = o2_lifecycle)
====
`

func TestTLA_FlowDifferentialGolden(t *testing.T) {
	p := projectFrom(t, flowDiffDoc())
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	var mod, cfg []byte
	for _, f := range out.Files {
		switch f.Path {
		case "gen/tla/S_Split.tla":
			mod = f.Data
		case "gen/tla/S_Split.cfg":
			cfg = f.Data
		}
	}
	require.NotEmpty(t, mod)
	require.NotEmpty(t, cfg)
	text := string(mod)
	// Each machine's guards collapse to an unknown and an error boolean of
	// its own: four parameters, life's the first two, side's the others.
	sig, body, _ := strings.Cut(text[strings.Index(text, "Take_p_E_life("):], " ==\n")
	us := strings.Split(strings.TrimSuffix(strings.TrimPrefix(sig, "Take_p_E_life("), ")"), ", ")
	require.Len(t, us, 4, sig)
	lifeBody, _, _ := strings.Cut(body, "\n")
	assert.Equal(t, "  ((p_life = \"A\") /\\ "+us[0]+" /\\ (~"+us[1]+"))", lifeBody)
	assert.Contains(t, text, "((p_side = \"A\") /\\ "+us[2]+" /\\ (~"+us[3]+") /\\ (p_side' = \"B0\"))")
	// The interruption binds its event once, outside the instances'.
	_, after, ok := strings.Cut(text, "Interrupt_cut ==")
	require.True(t, ok)
	assert.Equal(t, 1, strings.Count(after[:strings.Index(after, "\n\n")], "\\in D_S_E"), "one payload for the interruption")

	// What simulate says: as an event, E is blocked for both (side cannot
	// take it, and the machines of one object take an event together); as
	// compensation (an interruption's), life fires and side stays.
	c := p.Contexts[0]
	pair := model.ObjectNamed(c, "Pair")
	sc, err := model.NewScope(expr.New(), p, model.Resolve(p))
	require.NoError(t, err)
	e := model.SimEvent{Name: "E", Payload: map[string]any{"k": int64(1)}}
	sim := func(m *model.Machine, in model.SimInput) string {
		in.Object = map[string]any{"name": "zed"}
		res, err := model.Simulate(context.Background(), p, sc, c, pair, m, in)
		require.NoError(t, err)
		return res.Final
	}
	require.Equal(t, "A", sim(pair.Machines[0], model.SimInput{Events: []model.SimEvent{e}}), "life is blocked with side")
	require.Equal(t, "A", sim(pair.Machines[1], model.SimInput{Events: []model.SimEvent{e}}), "side is blocked")
	require.Equal(t, "B", sim(pair.Machines[0], model.SimInput{Interrupt: &model.SimInterrupt{When: "cut", Event: e}}), "as compensation life fires")
	require.Equal(t, "A", sim(pair.Machines[1], model.SimInput{Interrupt: &model.SimInterrupt{When: "cut", Event: e}}), "and side stays")

	// FlowSplit.cfg: the module's bounds, with the witnesses' checks.
	var lines []string
	for _, l := range strings.Split(string(cfg), "\n") {
		if !strings.HasPrefix(l, "INVARIANT ") && !strings.HasPrefix(l, "PROPERTY ") {
			lines = append(lines, l)
		}
	}
	wcfg := strings.Replace(strings.Join(lines, "\n"), "SPECIFICATION Spec\n",
		"SPECIFICATION Spec\nINVARIANT Witness_FailedLifeOnly\nINVARIANT Witness_InterruptedLifeOnly\nINVARIANT OnePayload\n", 1)
	require.Contains(t, wcfg, "INVARIANT OnePayload")
	dir := filepath.Join("testdata", "tla", "differential")
	files := map[string][]byte{"S_Split.tla": mod, "FlowSplit.tla": []byte(flowSplitWitnesses), "FlowSplit.cfg": []byte(wcfg)}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if *update {
			require.NoError(t, os.WriteFile(path, data, 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "run go test ./internal/gen -update")
		assert.Equal(t, string(want), string(data), path)
	}
}

// A flow with interruptions but no steps is done at once: no interrupted
// end, no Reachable_interrupted, no interruption action.
func TestTLA_NoStepsNoInterruptedEnd(t *testing.T) {
	doc := strings.Replace(flowDiffDoc(), "        steps:\n          - {command: go, instance: p, event: E, failures: [{when: refused, event: E}]}\n", "", 1)
	p := projectFrom(t, doc)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	var text, wit string
	for _, f := range out.Files {
		switch f.Path {
		case "gen/tla/S_Split.tla":
			text = string(f.Data)
		case "gen/tla/S_Split.witness.cfg":
			wit = string(f.Data)
		}
	}
	require.NotEmpty(t, text)
	assert.NotContains(t, text, "interrupted")
	assert.NotContains(t, text, "Interrupt_cut")
	assert.NotContains(t, wit, "Reachable_interrupted")
}
