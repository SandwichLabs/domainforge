package expr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// The host's zone is never used (project-behaviour.md, Timestamps and
// durations): a payload's datetime and timestamp(s) get a fixed zone, so
// string(t) after a move across a local transition is the same under
// TZ=America/Chicago as under UTC. time.Local is global, so each zone
// runs in a child process of this test binary.
func TestTimestamps_HostZoneIsNeverUsed(t *testing.T) {
	if os.Getenv("DF_TZ_CHILD") != "" {
		hostZoneChild(t)
		return
	}
	run := func(tz string) string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTimestamps_HostZoneIsNeverUsed$", "-test.v")
		cmd.Env = append(os.Environ(), "DF_TZ_CHILD=1", "TZ="+tz)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		var lines []string
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(l, "RESULT "); ok {
				lines = append(lines, v)
			}
		}
		return strings.Join(lines, "\n")
	}
	utc, chicago := run("UTC"), run("America/Chicago")
	require.NotEmpty(t, utc)
	assert.Equal(t, utc, chicago)
	assert.Contains(t, utc, "string(t + duration('24h')) = 2024-03-10T12:00:00-06:00")
	assert.Contains(t, utc, "2024-03-10T12:00:00-06:00\n")
}

func hostZoneChild(t *testing.T) {
	objects := map[string][]model.ExprField{}
	sc, err := New().NewScope(objects)
	require.NoError(t, err)
	vc := sc.(model.ValueCompiler) //nolint:errcheck // CEL's scope compiles values
	ms, err := model.NewScopeFor(New(), objects)
	require.NoError(t, err)
	ts := model.ExprType{Kind: model.ExprTimestamp}
	vars := []model.ExprVar{{Name: "t", Type: ts}}
	for _, text := range []string{"2024-03-09T12:00:00-06:00", "2024-07-01T12:00:00-05:00"} {
		v, err := ms.Coerce(ts, text, "t")
		require.NoError(t, err)
		_, isTime := v.(time.Time)
		require.True(t, isTime)
		assert.NotEqual(t, time.Local, v.(time.Time).Location(), "a payload's datetime is never in the host's zone")
		for _, src := range []string{
			"string(t)", "string(t + duration('24h'))", "string(t - duration('4400h'))",
			"string(timestamp('" + text + "') + duration('24h'))", "string(timestamp('" + text + "') + duration('4400h'))",
			"string(timestamp(1700000000) + duration('1h'))",
		} {
			e, iss := vc.CompileValue(vars, src, model.ExprType{Kind: model.ExprDyn})
			require.Empty(t, iss, src)
			got, err := e.EvalValue(context.Background(), map[string]any{"t": v})
			require.NoError(t, err, src)
			fmt.Printf("RESULT %s %s = %v\n", text, src, got)
		}
	}
}
