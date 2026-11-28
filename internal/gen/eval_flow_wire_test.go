package gen

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
)

// An int past 2^53 in a returned state is a JSONNumber (JSON writes its
// digits' text, as TypeScript's JsonNumber does), and that state goes
// back into step, simulate and runFlow.
func TestEval_BigIntStateRoundTrips(t *testing.T) {
	t.Parallel()
	ev, _ := evalBundle(t, evalFlowsFixture(t))
	const big = int64(1) << 60
	st, err := ev.Step("Fl.Lamp", map[string]any{"power": big, "status": "On"}, "Stop", nil, evalrt.StepOptions{})
	require.NoError(t, err)
	require.True(t, st.Taken)
	assert.Equal(t, evalrt.JSONNumber("1152921504606846977"), st.State["power"])
	data, err := json.Marshal(st.State)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"power":"1152921504606846977"`, "the digits' text, as JSON.stringify writes a JsonNumber")

	again, err := ev.Step("Fl.Lamp", st.State, "Go", nil, evalrt.StepOptions{States: st.States})
	require.NoError(t, err, "a returned state goes back to step")
	assert.Equal(t, evalrt.JSONNumber("1152921504606846977"), again.State["power"])

	sim, err := ev.Simulate(evalrt.SimInput{Object: "Fl.Lamp", State: again.State, States: again.States, Events: []evalrt.SimEvent{{Name: "Stop"}}})
	require.NoError(t, err, "and to simulate")
	assert.Equal(t, evalrt.JSONNumber("1152921504606846978"), sim.State["power"])

	run, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Objects: map[string]any{"l": map[string]any{"power": big}}})
	require.NoError(t, err)
	objects := map[string]any{}
	for _, f := range run.Final {
		objects[f.Instance] = f.State
	}
	assert.Equal(t, evalrt.JSONNumber("1152921504606846976"), run.Final[1].State["power"])
	back, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Objects: objects})
	require.NoError(t, err, "and to runFlow")
	assert.Equal(t, run.Final[1].State["power"], back.Final[1].State["power"])

	// Its text is read as a json.Number's: one that is no number, or past
	// a decimal's 38 digits, is bad_value, and a long one fails fast.
	for _, bad := range []evalrt.JSONNumber{"x", "1e999999", evalrt.JSONNumber(bytes.Repeat([]byte("9"), 1<<20))} {
		_, err := ev.Step("Fl.Lamp", map[string]any{"power": bad}, "Go", nil, evalrt.StepOptions{})
		var xe *evalrt.Error
		require.True(t, errors.As(err, &xe), "%v", err)
		assert.Equal(t, evalrt.KindBadValue, xe.Kind)
	}
}

// runFlow's input decoded from JSON, as the contract names its keys
// (failurePayloads), with or without UseNumber: a whole number picks a
// failure path or an interruption, and a null interruption payload is a
// payload given (bad_value for an interruption with no event), as in
// TypeScript.
func TestEval_RunFlowInputFromJSON(t *testing.T) {
	t.Parallel()
	ev, _ := evalBundle(t, evalFlowsFixture(t))
	decode := func(t *testing.T, text string, useNumber bool) evalrt.FlowInput {
		t.Helper()
		var in evalrt.FlowInput
		dec := json.NewDecoder(bytes.NewReader([]byte(text)))
		if useNumber {
			dec.UseNumber()
		}
		require.NoError(t, dec.Decode(&in))
		return in
	}
	kind := func(err error) string {
		var xe *evalrt.Error
		if errors.As(err, &xe) {
			return xe.Kind
		}
		if err != nil {
			return "error"
		}
		return ""
	}
	for _, tc := range []struct{ text, want string }{
		{`{"flow":"Fl.Main","interrupt":{"when":"nothing happens","at":"Begin","payload":null}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","interrupt":{"when":"nothing happens","at":"Begin"}}`, ""},
		{`{"flow":"Fl.Main","interrupt":{"when":1,"at":"Both","payload":null}}`, ""},
		{`{"flow":"Fl.Main","interrupt":{"when":1.5,"at":"Both"}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","interrupt":{"when":9007199254740993,"at":"Both"}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","failures":{"Both":2}}`, ""},
		{`{"flow":"Fl.Main","failures":{"Both":1.5}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","failures":{"Both":3}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","failurePayloads":{"Release":null}}`, evalrt.KindBadValue},
		{`{"flow":"Fl.Main","failurePayloads":{"Both":null}}`, ""},
	} {
		for _, useNumber := range []bool{false, true} {
			_, err := ev.RunFlow(decode(t, tc.text, useNumber))
			assert.Equal(t, tc.want, kind(err), "%s (UseNumber %v): %v", tc.text, useNumber, err)
		}
	}
	// A number picks the same failure path whatever its Go type.
	want, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Failures: map[string]any{"Both": int64(2)}})
	require.NoError(t, err)
	for _, n := range []any{2, int8(2), uint(2), uint16(2), uint64(2), float32(2), 2.0, json.Number("2"), evalrt.JSONNumber("2")} {
		got, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Failures: map[string]any{"Both": n}})
		require.NoError(t, err, "%T", n)
		assert.Equal(t, want, got, "%T", n)
	}
	for _, n := range []any{uint64(math.MaxUint64), math.Inf(1), math.NaN(), 1e300, -0.5} {
		_, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Failures: map[string]any{"Both": n}})
		assert.Equal(t, evalrt.KindBadValue, kind(err), "%T %v", n, n)
	}
	// An interrupt written and read back keeps a null payload null, and
	// its numbers.
	for _, it := range []evalrt.FlowInterrupt{
		{When: json.Number("1"), At: "Both", Payload: evalrt.Null{}},
		{When: "the tab closes", At: "Begin"},
		{When: json.Number("2"), At: "Both", Payload: map[string]any{"n": json.Number("1152921504606846976")}},
	} {
		data, err := json.Marshal(it)
		require.NoError(t, err)
		var back evalrt.FlowInterrupt
		require.NoError(t, json.Unmarshal(data, &back))
		assert.Equal(t, it, back, "%s", data)
	}
}
