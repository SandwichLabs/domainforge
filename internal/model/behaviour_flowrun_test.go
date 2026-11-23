package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Flow runs without an expression engine: guards cannot be evaluated
// (so a guarded step is blocked), unguarded transitions fire.

func placeOrderOf(t *testing.T, p *Project) (*Context, *Flow) {
	t.Helper()
	c := ContextNamed(p, "Ordering")
	f := FlowNamed(c, "PlaceOrder")
	require.NotNil(t, f)
	return c, f
}

// A deadline that passes while a compensation is delivered (a failure
// path's event, an interruption's, machine simulate's interruption) ends
// the run as over the limits, never as a result.
func TestRunFlow_DeadlineInCompensation(t *testing.T) {
	limited := func(t *testing.T, err error) {
		t.Helper()
		var limit *LimitError
		require.True(t, errors.As(err, &limit), "%v", err)
		assert.Contains(t, limit.Msg, "took longer than")
	}
	t.Run("a failure path's event", func(t *testing.T) {
		p, _ := loadExample(t)
		c, f := placeOrderOf(t, p)
		f.Steps[0].Failures[0].Event = "OrderCancelled"
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := runFlow(ctx, p, nil, c, f, FlowRunInput{}, cancel)
		limited(t, err)
	})
	t.Run("an interruption's event", func(t *testing.T) {
		p, _ := loadExample(t)
		c, f := placeOrderOf(t, p)
		f.Interruptions = []*Interruption{{When: "The customer leaves", Event: "OrderCancelled"}}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := runFlow(ctx, p, nil, c, f, FlowRunInput{Interrupt: &FlowRunInterrupt{At: 0}}, cancel)
		limited(t, err)
		// Without the deadline passing, the same run is interrupted.
		out, err := runFlow(context.Background(), p, nil, c, f, FlowRunInput{Interrupt: &FlowRunInterrupt{At: 0}}, nil)
		require.NoError(t, err)
		assert.Equal(t, FlowInterrupted, out.End)
	})
	t.Run("machine simulate's interruption", func(t *testing.T) {
		p, _ := loadExample(t)
		c := ContextNamed(p, "Ordering")
		o := findObject(p, "Ordering", "Order")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := simulate(ctx, p, nil, c, o, o.Machines[0], SimInput{Interrupt: &SimInterrupt{When: "x", Event: SimEvent{Name: "OrderCancelled"}}}, cancel)
		limited(t, err)
	})
}

// The final objects are bounded: past 64 KiB in all, each later one is
// cut like a change's value, marked, and the run says so. An instance
// whose aggregate does not resolve has no object.
func TestRunFlow_FinalIsBounded(t *testing.T) {
	p, _ := loadExampleG2(t)
	c, f := placeOrderOf(t, p)
	f.Instances = append(f.Instances, &Instance{Name: "ghost", Aggregate: "Nope"})
	big := map[string]any{"note": strings.Repeat("a", 40<<10)}
	out, err := RunFlow(context.Background(), p, nil, c, f, FlowRunInput{Objects: map[string]map[string]any{"Ordering.Order": big, "Payments.Payment": big}})
	require.NoError(t, err)
	require.Len(t, out.Final, 3)
	assert.Equal(t, "ghost", out.Final[0].Instance)
	assert.Nil(t, out.Final[0].Object)
	data, err := json.Marshal(out.Final[0])
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"object"`, "absent, not null")
	assert.False(t, out.Final[1].Truncated, "the first fits")
	assert.True(t, out.Final[2].Truncated, "the second passes 64 KiB in all")
	s, ok := out.Final[2].Object.(string)
	require.True(t, ok)
	assert.Less(t, len(s), 400)
	assert.Contains(t, out.Note, "final objects passed 64 KiB")
}
