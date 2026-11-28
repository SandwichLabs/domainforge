package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The command line tla-check.sh calls (docs/tla-checking.md, Running TLC):
// one line of JSON on stdout, exit 0 holds, 1 violated, 2 error.
func TestRun_Contract(t *testing.T) {
	dir := filepath.Join("..", "..", "scripts", "testdata", "tla")
	tla := filepath.Join(dir, "Vac.tla")
	for _, tc := range []struct {
		name string
		args []string
		exit int
		want map[string]any
	}{
		{"holds", []string{"-config", filepath.Join(dir, "Vac.holds.cfg"), "-workers", "auto", tla}, 0,
			map[string]any{"result": "holds", "check": "Holds", "distinct_states": 1.0, "depth": nil, "collision_probability": 0.0}},
		{"violated by an initial state", []string{"-config", filepath.Join(dir, "Vac.other.cfg"), "-workers", "1", tla}, 1,
			map[string]any{"result": "violated", "check": "Breaks", "distinct_states": nil, "depth": 1.0}},
		{"INVARIANTS, read as TLC reads it", []string{"-config", filepath.Join(dir, "Vac.cfg"), tla}, 1,
			map[string]any{"result": "violated", "check": "Breaks"}},
		{"no such module", []string{"-config", filepath.Join(dir, "Vac.holds.cfg"), filepath.Join(dir, "Nope.tla")}, 2,
			map[string]any{"result": "error", "problem": "tla.extends_not_found"}},
		{"bad workers", []string{"-workers", "0", tla}, 2,
			map[string]any{"result": "error", "problem": "usage"}},
	} {
		var out, errOut bytes.Buffer
		code := run(tc.args, &out, &errOut)
		assert.Equal(t, tc.exit, code, tc.name)
		lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
		require.Len(t, lines, 1, "%s: one line on stdout: %s", tc.name, out.String())
		var got map[string]any
		require.NoError(t, json.Unmarshal(lines[0], &got), tc.name)
		for k, v := range tc.want {
			assert.Equal(t, v, got[k], "%s: %s in %s", tc.name, k, lines[0])
		}
	}
}

func TestRun_TraceAndCaps(t *testing.T) {
	dir := t.TempDir()
	src := `---- MODULE Count ----
EXTENDS Naturals
VARIABLE x
Init == x = 0
Next == x < 5 /\ x' = x + 1
Spec == Init /\ [][Next]_x /\ WF_x(Next)
Small == x < 3
Done == <>(x = 9)
====
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Count.tla"), []byte(src), 0o600))
	cfg := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("SPECIFICATION Spec\nCHECK_DEADLOCK FALSE\n"+body), 0o600))
		return p
	}
	var out, errOut bytes.Buffer
	code := run([]string{"-config", cfg("inv.cfg", "INVARIANT Small\n"), "-trace", filepath.Join(dir, "Count.tla")}, &out, &errOut)
	assert.Equal(t, 1, code)
	var got struct {
		Result string `json:"result"`
		Depth  int    `json:"depth"`
		Trace  []struct {
			Action string `json:"action"`
		} `json:"trace"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	assert.Equal(t, 4, got.Depth)
	require.Len(t, got.Trace, 4)
	assert.Equal(t, "Next", got.Trace[1].Action)
	assert.Contains(t, errOut.String(), "State 4:")

	out.Reset()
	code = run([]string{"-config", cfg("live.cfg", "PROPERTY Done\n"), filepath.Join(dir, "Count.tla")}, &out, &errOut)
	assert.Equal(t, 1, code)
	var live map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &live))
	assert.Greater(t, live["memory_bytes"], 0.0, "the store's memory is reported")
	delete(live, "memory_bytes")
	assert.Equal(t, map[string]any{"result": "violated", "check": "Done", "distinct_states": 6.0, "depth": nil,
		"generated": 5.0, "workers": 1.0, "collision_probability": 0.0}, live)

	out.Reset()
	code = run([]string{"-config", cfg("all.cfg", ""), "-max-states", "2", filepath.Join(dir, "Count.tla")}, &out, &errOut)
	assert.Equal(t, 2, code)
	assert.Contains(t, out.String(), `"problem":"tla.too_large"`)
}

// Caps past the checker's widths are clamped, not overflowed: a state cap
// past int32's ids runs as the most there can be.
func TestRun_CapsClamped(t *testing.T) {
	dir := filepath.Join("..", "..", "scripts", "testdata", "tla")
	var out, errOut bytes.Buffer
	code := run([]string{"-config", filepath.Join(dir, "Vac.holds.cfg"), "-max-states", "99999999999", "-max-memory", "8000000G", filepath.Join(dir, "Vac.tla")}, &out, &errOut)
	assert.Equal(t, 0, code, out.String())
	assert.Contains(t, out.String(), `"result":"holds"`)
}
