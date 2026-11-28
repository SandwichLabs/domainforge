package gen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalNamedLocks is a valid model whose step M names 65 held instances
// (64 targets and a 65th held): the runtime once capped a step's named
// locks at 64, so generation wrote no bundle (gen.eval_unloadable).
func evalNamedLocks() string {
	var sb strings.Builder
	sb.WriteString("contexts:\n  - name: N\n    objects:\n      - {name: Go, kind: event}\n")
	sb.WriteString("      - name: Lamp\n        kind: aggregate\n        fields: [{name: id, type: uuid, identity: true}, {name: status, type: string}]\n")
	sb.WriteString("        machines: [{name: m, field: status, states: [{name: A, initial: true}, {name: B}], transitions: [{from: A, to: B, event: Go}, {from: B, to: B, event: Go}]}]\n")
	sb.WriteString("    flows:\n      - name: F\n        instances:\n")
	var xs []string
	for i := range 65 {
		fmt.Fprintf(&sb, "          - {name: x%d, aggregate: Lamp, shared: true}\n", i)
		xs = append(xs, fmt.Sprintf("x%d", i))
	}
	first := strings.Join(xs[:64], ", ")
	sb.WriteString("        steps:\n")
	fmt.Fprintf(&sb, "          - {command: H, instances: [%s], event: Go, holds: [%s]}\n", first, first)
	fmt.Fprintf(&sb, "          - {command: M, instances: [%s], event: Go, holds: [x64]}\n", first)
	return sb.String()
}

// A valid model's step may name 3 × 64 held instances (its targets, holds
// and releases, each capped at 64 by validate): the bundle is written,
// loads, and the flow runs.
func TestEval_FlowNamedLocksPast64Load(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalNamedLocks())
	for _, pr := range model.Validate(context.Background(), p, model.Options{Expressions: expr.New()}) {
		require.NotEqual(t, "error", string(pr.Severity), "%s %s", pr.Code, pr.Message)
	}
	ev, out := evalBundle(t, p)
	for _, f := range out.Findings {
		assert.NotEqual(t, CodeEvalUnloadable, f.Code, f.Message)
		assert.NotEqual(t, CodeEvalUnsupported, f.Code, f.Message)
	}
	run, err := ev.RunFlow(evalrt.FlowInput{Flow: "N.F"})
	require.NoError(t, err)
	assert.Equal(t, evalrt.FlowDone, run.Status)
	require.Len(t, run.Steps, 2)
	assert.Len(t, run.Steps[1].Holding, 65)
	run, err = ev.RunFlow(evalrt.FlowInput{Flow: "N.F", Held: []string{"x64"}})
	require.NoError(t, err)
	assert.Equal(t, []any{evalrt.FlowStuck, 2, evalrt.ReasonLocked, "x64"}, []any{run.Status, run.At, run.Steps[1].Reason, run.Steps[1].Locked})
}

// A flow a model with errors (written by hand) has past one of the
// loader's limits is refused alone: the bundle is written and loads, that
// flow is unsupported with its reason, and the model's other flow runs.
func TestEval_FlowPastALoadLimitIsRefusedAlone(t *testing.T) {
	t.Parallel()
	head := `contexts:
  - name: Fl
    objects:
      - {name: Go, kind: event}
      - name: Worker
        kind: aggregate
        fields: [{name: id, type: uuid, identity: true}, {name: status, type: string}]
        machines: [{name: m, field: status, states: [{name: A, initial: true}, {name: B}], transitions: [{from: A, to: B, event: Go}]}]
    flows:
      - name: Good
        steps: [{command: Go, aggregate: Worker, event: Go}]
      - name: Bad
`
	long := strings.Repeat("n", 2000)
	cases := map[string]struct{ flow, reason string }{
		"declared as its aggregate": {"        instances: [{name: Fl.Worker, aggregate: Worker}]\n        steps: [{command: Go, instance: Fl.Worker, event: Go}]\n", "named as its aggregate"},
		"declared as an implicit":   {"        instances: [{name: Fl.Worker, aggregate: Worker}]\n        steps: [{command: Go, aggregate: Worker, event: Go}]\n", "named as its aggregate"},
		"an empty instance name":    {"        instances: [{name: \"\", aggregate: Worker}]\n        steps: [{command: Go, aggregate: Worker, event: Go}]\n", "empty, too long"},
		"a long instance name":      {"        instances: [{name: " + long + ", aggregate: Worker}]\n        steps: [{command: Go, instance: " + long + ", event: Go}]\n", "empty, too long"},
		"two instances of one name": {"        instances: [{name: w, aggregate: Worker}, {name: w, aggregate: Worker}]\n        steps: [{command: Go, instance: w, event: Go}]\n", "two instances"},
		"a long command":            {"        steps: [{command: " + long + ", aggregate: Worker, event: Go}]\n", "a step's command"},
		"an empty command":          {"        steps: [{command: EMPTY, aggregate: Worker, event: Go}]\n", "a step's command"},
		"a long event":              {"        steps: [{command: Go, aggregate: Worker, event: " + long + "}]\n", "event is too long"},
		"a long when":               {"        steps: [{command: Go, aggregate: Worker, event: Go, failures: [{when: " + strings.Repeat("w", 70<<10) + "}]}]\n", "a failure path of Go"},
		"a long interruption":       {"        steps: [{command: Go, aggregate: Worker, event: Go}]\n        interruptions: [{when: " + strings.Repeat("w", 70<<10) + "}]\n", "an interruption"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := projectFrom(t, head+tc.flow)
			for _, s := range p.Contexts[0].Flows[1].Steps {
				if s.Command == "EMPTY" {
					s.Command = "" // the loader refuses it in YAML
				}
			}
			ev, out := evalBundle(t, p) // the bundle is written, and loads
			var refused []string
			for _, f := range out.Findings {
				assert.NotEqual(t, CodeEvalUnloadable, f.Code, f.Message)
				if f.Code == CodeEvalUnsupported {
					refused = append(refused, f.Message)
				}
			}
			require.Len(t, refused, 1)
			assert.Contains(t, refused[0], "the flow Fl.Bad")
			assert.Contains(t, refused[0], tc.reason)
			assert.Less(t, len(refused[0]), 1024, "names in a reason are clipped")
			_, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Bad"})
			var xe *evalrt.Error
			require.True(t, errors.As(err, &xe), "%v", err)
			assert.Equal(t, evalrt.KindUnsupported, xe.Kind)
			run, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Good"})
			require.NoError(t, err)
			assert.Equal(t, evalrt.FlowDone, run.Status)
		})
	}
}

// A flow whose own name the loader refuses is left out (a finding), and
// the bundle still loads.
func TestEval_FlowWithABadNameIsLeftOut(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `contexts:
  - name: Fl
    objects:
      - {name: Go, kind: event}
    flows:
      - name: Good
      - name: Twice
      - name: Other
`)
	p.Contexts[0].Flows[0].Name = strings.Repeat("f", 2000)
	p.Contexts[0].Flows[2].Name = "Twice" // the loader refuses it in YAML
	ev, out := evalBundle(t, p)
	n := 0
	for _, f := range out.Findings {
		assert.NotEqual(t, CodeEvalUnloadable, f.Code, f.Message)
		if f.Code == CodeEvalUnsupported {
			n++
		}
	}
	assert.Equal(t, 2, n, "the long name and the second Twice")
	assert.Equal(t, []string{"Fl.Twice"}, ev.Flows())
}

// The run counts declared instances against 1000, as model.RunFlow does:
// 1000 declared and an implicit one run.
func TestEval_FlowCountsDeclaredInstances(t *testing.T) {
	t.Parallel()
	var sb strings.Builder
	sb.WriteString("contexts:\n  - name: B\n    objects:\n      - {name: Go, kind: event}\n")
	sb.WriteString("      - name: Lamp\n        kind: aggregate\n        fields: [{name: id, type: uuid, identity: true}, {name: status, type: string}]\n")
	sb.WriteString("        machines: [{name: m, field: status, states: [{name: A, initial: true}, {name: B}], transitions: [{from: A, to: B, event: Go}]}]\n")
	sb.WriteString("    flows:\n      - name: F\n        instances:\n")
	for i := range model.MaxSimEvents {
		fmt.Fprintf(&sb, "          - {name: i%d, aggregate: Lamp}\n", i)
	}
	sb.WriteString("        steps: [{command: One, aggregate: Lamp, event: Go}]\n")
	p := projectFrom(t, sb.String())
	ev, _ := evalBundle(t, p)
	run, err := ev.RunFlow(evalrt.FlowInput{Flow: "B.F"})
	require.NoError(t, err)
	assert.Len(t, run.Instances, model.MaxSimEvents+1)
	c, f := evalFlowOf(t, p, "B.F")
	or := newEvalOracle(t, p)
	want, err := model.RunFlow(context.Background(), p, or.sc, c, f, model.FlowRunInput{})
	require.NoError(t, err)
	assert.Equal(t, want.End, run.Status)
}
