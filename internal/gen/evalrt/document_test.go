package evalrt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// golden is the checkout example's bundle (internal/gen's golden).
func golden(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "eval", "checkout", "bundle.json.golden"))
	require.NoError(t, err)
	return data
}

const head = `{"format":1,"generator":"domainforge","model":"m","fingerprint":"f","objects":[`

func doc(objects string) []byte { return []byte(head + objects + "]}") }

func obj(rules string) string {
	return `{"name":"C.O","kind":"aggregate","fields":[{"name":"s","type":{"kind":"string"}},{"name":"q","type":{"kind":"int"}}],"rules":[` + rules + `]}`
}

func ruleWith(node string) string {
	return `{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x","node":` + node + `}}`
}

func TestLoad_ReadsTheGolden(t *testing.T) {
	ev, err := Load(golden(t))
	require.NoError(t, err)
	assert.NotEmpty(t, ev.Objects())
	assert.NotEmpty(t, ev.Cases())
}

// A malformed document is refused whole, whatever is wrong with it.
func TestLoad_RefusesMalformed(t *testing.T) {
	deep := `{"k":"var","name":"q"}`
	for range MaxDepth + 2 {
		deep = `{"k":"call","fn":"-_","ov":["negate_int64"],"args":[` + deep + `]}`
	}
	wide := `{"k":"list","args":[` + strings.TrimSuffix(strings.Repeat(`{"k":"lit","t":"int","v":"1"},`, MaxNodes+1), ",") + `]}`
	cases := map[string][]byte{
		"format 2":              []byte(strings.Replace(head, `"format":1`, `"format":2`, 1) + "]}"),
		"another generator":     []byte(strings.Replace(head, `"generator":"domainforge"`, `"generator":"x"`, 1) + "]}"),
		"unknown key":           []byte(strings.Replace(head, `"model"`, `"zz":1,"model"`, 1) + "]}"),
		"trailing text":         append(doc(""), []byte(" {}")...),
		"a trailing brace":      append(doc(""), '}'),
		"a trailing bracket":    append(doc(""), []byte(" ]]]}}")...),
		"a trailing word":       append(doc(""), 'x'),
		"an object twice":       doc(obj("") + "," + obj("")),
		"a field twice":         doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"int"}},{"name":"a","type":{"kind":"int"}}],"rules":[]}`),
		"a type kind":           doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"bytes"}}],"rules":[]}`),
		"a list without elem":   doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"list"}}],"rules":[]}`),
		"an unknown object":     doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"object","object":"C.P"}}],"rules":[]}`),
		"a bad scale":           doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"int","scale":2}}],"rules":[]}`),
		"a severity":            doc(obj(`{"id":"R-1","severity":"fatal","message":"","requirements":[]}`)),
		"an expectation":        doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"maybe","payload":{"map":{}}}]}`)),
		"a bare number":         doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":{"map":{"q":5}}}]}`)),
		"a payload list":        doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":[]}]}`)),
		"node and why":          doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x","node":{"k":"var","name":"q"},"unsupported":"no"}}`)),
		"nothing":               doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x"}}`)),
		"a node kind":           doc(obj(ruleWith(`{"k":"comp"}`))),
		"an int literal":        doc(obj(ruleWith(`{"k":"lit","t":"int","v":"1.5"}`))),
		"a bad decimal literal": doc(obj(ruleWith(`{"k":"lit","t":"decimal","v":"1.5x"}`))),
		"a timestamp literal":   doc(obj(ruleWith(`{"k":"lit","t":"timestamp","v":"2024-01-01T00:00:00Z"}`))),
		"a zone on a matches":   doc(obj(ruleWith(`{"k":"call","fn":"matches","ov":["matches_string"],"zone":{"off":0},"args":[{"k":"lit","t":"string","v":"a"},{"k":"lit","t":"string","v":"a"}]}`))),
		"a zone on ==":          doc(obj(ruleWith(`{"k":"call","fn":"_==_","ov":["timestamp_to_hours_with_tz"],"zone":{"off":0},"args":[{"k":"lit","t":"string","v":"a"},{"k":"lit","t":"string","v":"a"}]}`))),
		"a zone too far":        doc(obj(ruleWith(`{"k":"call","fn":"getHours","ov":["timestamp_to_hours_with_tz"],"zone":{"off":90000},"args":[{"k":"lit","t":"string","v":"a"},{"k":"lit","t":"string","v":"a"}]}`))),
		"a double literal":      doc(obj(ruleWith(`{"k":"lit","t":"double","v":"Infinity"}`))),
		"a call's arguments":    doc(obj(ruleWith(`{"k":"call","fn":"_&&_","args":[{"k":"lit","t":"bool","v":true}]}`))),
		"no overload":           doc(obj(ruleWith(`{"k":"call","fn":"f","args":[]}`))),
		"a map's entries":       doc(obj(ruleWith(`{"k":"map","keys":[{"k":"lit","t":"int","v":"1"}],"args":[]}`))),
		"a select's operand":    doc(obj(ruleWith(`{"k":"sel","name":"f"}`))),
		"too deep":              doc(obj(ruleWith(deep))),
		"too many nodes":        doc(obj(ruleWith(wide))),
		"too large":             []byte(head + strings.Repeat(" ", MaxDocument) + "]}"),
	}
	for name, data := range cases {
		_, err := Load(data)
		assert.Error(t, err, name)
	}
}

// An overload the table lacks loads, and evaluates as unsupported.
func TestLoad_UnknownOverloadIsUnsupported(t *testing.T) {
	ev, err := Load(doc(obj(ruleWith(`{"k":"call","fn":"f","ov":["no_such"],"args":[]}`))))
	require.NoError(t, err)
	res, err := ev.TestRule("R-1", nil)
	require.NoError(t, err)
	assert.Equal(t, ResultUnsupported, res.Result)
}

// A concatenation that doubles stops at the step budget, before it is
// built (too_costly), and a bool on && is not absorbed past it.
func TestEval_BudgetStopsGrowth(t *testing.T) {
	n := `{"k":"var","name":"s"}`
	for range 10 {
		n = `{"k":"call","fn":"_+_","ov":["add_string"],"args":[` + n + `,` + n + `]}`
	}
	n = `{"k":"call","fn":"_==_","args":[` + n + `,{"k":"lit","t":"string","v":"x"}]}`
	n = `{"k":"call","fn":"_||_","args":[` + n + `,{"k":"lit","t":"bool","v":true}]}`
	ev, err := Load(doc(obj(ruleWith(n))))
	require.NoError(t, err)
	res, err := ev.TestRule("R-1", map[string]any{"s": strings.Repeat("a", 60000)})
	require.NoError(t, err)
	assert.Equal(t, ResultError, res.Result)
	require.NotNil(t, res.Error)
	assert.Equal(t, KindTooCostly, res.Error.Kind)
	res, err = ev.TestRule("R-1", map[string]any{"s": "a"})
	require.NoError(t, err)
	assert.Equal(t, ResultPass, res.Result)
}

// Hostile payloads fail fast: too deep, too wide, too large, a cycle, a
// type no payload holds.
func TestEval_HostilePayloads(t *testing.T) {
	ev, err := Load(doc(obj(ruleWith(`{"k":"lit","t":"bool","v":true}`))))
	require.NoError(t, err)
	deep := map[string]any{}
	cur := deep
	for range 40 {
		next := map[string]any{}
		cur["x"] = next
		cur = next
	}
	cyc := map[string]any{}
	cyc["c"] = cyc
	wide := make([]any, MaxPayloadItems+1)
	for name, pl := range map[string]map[string]any{
		"deep": deep, "cycle": cyc, "wide": {"w": wide}, "large": {"s": strings.Repeat("x", MaxPayloadBytes+1)},
		"a channel": {"c": make(chan int)},
	} {
		_, err := ev.CheckObject("C.O", pl)
		assert.Error(t, err, name)
		res, err := ev.TestRule("R-1", pl)
		require.NoError(t, err)
		assert.Equal(t, ResultError, res.Result, name)
	}
}

// FuzzLoad: any document either loads or is refused, never a panic, and
// whatever loads evaluates on an empty state without one.
func FuzzLoad(f *testing.F) {
	f.Add(golden(f))
	f.Add(doc(obj(ruleWith(`{"k":"call","fn":"_[_]","args":[{"k":"var","name":"q"},{"k":"lit","t":"int","v":"0"}]}`))))
	f.Add(doc(obj(ruleWith(`{"k":"map","keys":[{"k":"var","name":"s"}],"args":[{"k":"lit","t":"null"}]}`))))
	f.Add(doc(obj(ruleWith(mAll(mMap(ints(1, 2), "x", vr("x")), "y", gt(vr("y"), litI(0)))))))
	f.Add(doc(obj(ruleWith(`{"k":"call","fn":"matches","ov":["matches_string"],"member":true,"args":[{"k":"var","name":"s"},` + litS("w.r") +
		`],"re":{"text":"w.r","start":1,"prog":[[5,0,0],[8,2,0,119],[10,3,0],[8,4,0,114],[4,0,0]]}}`))))
	f.Fuzz(func(t *testing.T, data []byte) {
		ev, err := Load(data)
		if err != nil {
			return
		}
		for _, o := range ev.Objects() {
			_, _ = ev.CheckObject(o, map[string]any{"q": int64(1), "s": "x"})
		}
		for _, c := range ev.Cases() {
			_, _ = ev.TestRule(c.Rule, c.Payload)
		}
		for _, x := range ev.MachineExamples() {
			_, _ = ev.Simulate(SimInput{Object: x.Object, Machine: x.Machine, From: x.From, Events: []SimEvent{{Name: x.Event}, {Name: "x"}}})
		}
		for _, x := range ev.FlowExamples() {
			in := FlowInput{Flow: x.Flow}
			if x.Interrupt > 0 {
				in.Interrupt = &FlowInterrupt{When: x.Interrupt, At: x.InterruptAt}
			}
			_, _ = ev.RunFlow(in)
		}
		for _, f := range ev.Flows() {
			_, _ = ev.RunFlow(FlowInput{Flow: f, Objects: map[string]any{"x": nil}})
		}
	})
}

// A document may end with white space only.
func TestLoad_TrailingWhiteSpace(t *testing.T) {
	_, err := Load(append(doc(""), []byte(" \n\t\r\n")...))
	require.NoError(t, err)
}

// Cases returns copies: changing one changes neither the evaluator nor
// the next call's.
func TestCases_AreCopies(t *testing.T) {
	ev, err := Load(golden(t))
	require.NoError(t, err)
	a := ev.Cases()
	require.NotEmpty(t, a)
	want := ev.Cases()
	for i := range a {
		a[i].Expect = "changed"
		for k := range a[i].Payload {
			a[i].Payload[k] = "changed"
		}
		a[i].Payload["zz"] = []any{"added"}
	}
	assert.Equal(t, want, ev.Cases())
}

// A bundle's timestamp literal (an enum value) is read as Bind reads a
// payload's datetime (the strict shapes, years 1 to 9999): what Go's
// time.Parse alone would take, a one-digit hour, a ',0' fraction, a
// '+24:00' offset, is refused, so a hand-edited bundle gets Bind's verdict.
func TestLoad_TimestampLiteralsAreStrict(t *testing.T) {
	enum := func(v string) []byte {
		return doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"timestamp"},"enum":["x"],"enum_values":[{"t":"timestamp","v":"` + v + `"}]}],"rules":[]}`)
	}
	for v, ok := range map[string]bool{
		"2024-01-01T01:00:00Z": true, "2024-01-01T01:00:00.5+05:30": true, "2024-01-01t01:00:00z": false, // the strict shape, which Go's parse then refuses, as Bind does

		"2024-01-01T01:00:00": true, "2024-01-01": true,
		"2024-01-01T1:00:00Z": false, "2024-01-01T01:00:00,0Z": false, "2024-01-01T01:00:00+24:00": false,
		"0000-01-01T00:00:00Z": false, "2024-1-01T01:00:00Z": false, "2024-01-01T01:00Z": false, "": false,
	} {
		_, err := Load(enum(v))
		assert.Equal(t, ok, err == nil, "%s: %v", v, err)
	}
}

// An older bundle carries the generator's build version under "domainforge":
// it loads, the value is ignored, and a non-string is still refused.
func TestLoad_AcceptsAnOlderBundleWithTheVersionKey(t *testing.T) {
	old := strings.Replace(string(golden(t)), `"generator":"domainforge"`, `"generator":"domainforge","domainforge":"v1.2.3"`, 1)
	require.NotEqual(t, string(golden(t)), old)
	ev, err := Load([]byte(old))
	require.NoError(t, err)
	assert.NotEmpty(t, ev.Objects())
	_, err = Load([]byte(strings.Replace(old, `"v1.2.3"`, `5`, 1)))
	assert.Error(t, err)
}
