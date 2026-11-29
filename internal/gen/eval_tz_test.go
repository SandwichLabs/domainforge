package gen

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The Go runtime never uses the host's zone either (project-behaviour.md,
// Timestamps and durations): TestRule and Simulate over timestamp payloads
// and literals, moved across Chicago's 2024-03-10 transition, print the
// same results under TZ=America/Chicago as under UTC. time.Local is
// global, so each zone runs in a child process of this test binary, and
// the child first proves time.Local is the zone asked for.
func TestEval_HostZoneIsNeverUsed(t *testing.T) {
	t.Parallel()
	if tz := os.Getenv("DF_EVAL_TZ_CHILD"); tz != "" {
		want := map[string]int{"UTC": 0, "America/Chicago": -6 * 3600}
		off, ok := want[tz]
		require.True(t, ok, "unknown child zone %s", tz)
		_, got := time.Date(2024, 3, 9, 12, 0, 0, 0, time.Local).Zone()
		require.Equal(t, off, got, "time.Local is not %s (TZ unread, or no tzdata)", tz)
		evalHostZoneChild(t)
		return
	}
	if _, err := time.LoadLocation("America/Chicago"); err != nil {
		t.Skipf("no tzdata for America/Chicago on this host (%v): the host-zone test cannot run", err)
	}
	run := func(tz string) string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestEval_HostZoneIsNeverUsed$", "-test.v")
		cmd.Env = append(os.Environ(), "DF_EVAL_TZ_CHILD="+tz, "TZ="+tz)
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
	assert.Contains(t, utc, "2024-03-09T12:00:00-06:00 R-900 pass", "a payload's datetime plus 24h keeps its offset")
	assert.Contains(t, utc, "2024-03-09T12:00:00-06:00 R-901 pass", "a literal plus 24h keeps its offset")
	assert.Contains(t, utc, `2024-03-09T12:00:00-06:00 simulate [Stamp] {"at":"2024-03-10T18:00:00Z"`, "Stamp moves 24h")
	assert.Equal(t, 3, strings.Count(utc, `[Zone Check] {"at":"2024-03-10T18:00:00Z","bal":"1.25","day":"2024-03-09T00:00:00Z","dur":"24h0m0s","rate":2.5,"status":"Done"} final Done`),
		"Zone's literal keeps -06:00, so Check fires")
	assert.NotContains(t, utc, " error", "every rule and step evaluates")
}

func evalHostZoneChild(t *testing.T) {
	p := evalMachinesFixture(t)
	var o *model.Object
	var cname string
	for _, cc := range p.Contexts {
		for _, oo := range cc.Objects {
			if oo.Name == "Clock" {
				o, cname = oo, cc.Name
			}
		}
	}
	require.NotNil(t, o)
	o.Rules = append(o.Rules,
		&model.Rule{ID: "R-900", Expression: "string(at + duration('24h')) == '2024-03-10T12:00:00-06:00'"},
		&model.Rule{ID: "R-901", Expression: "string(timestamp('2024-03-09T12:00:00-06:00') + duration('24h')) == '2024-03-10T12:00:00-06:00'"},
		&model.Rule{ID: "R-902", Expression: "(at + duration('4400h')).getHours() == 20 && at.getDayOfWeek() == 6"},
		&model.Rule{ID: "R-903", Expression: "string(timestamp(1700000000) + duration('1h')) == '2023-11-14T23:13:20Z'"},
		&model.Rule{ID: "R-904", Expression: "day + duration('24h') == timestamp('2024-03-01T00:00:00Z')"},
	)
	ev, _ := evalBundle(t, p)
	for _, at := range []string{"2024-03-09T12:00:00-06:00", "2024-07-01T12:00:00-05:00", "2024-03-09T12:00:00"} {
		for _, id := range []string{"R-031", "R-900", "R-901", "R-902", "R-903", "R-904"} {
			res, err := ev.TestRule(id, evalWire(t, map[string]any{"at": at, "day": "2024-02-29"}))
			require.NoError(t, err)
			msg := ""
			if res.Error != nil {
				msg = res.Error.Message
			}
			fmt.Printf("RESULT %s %s %s %s\n", at, id, res.Result, msg)
		}
		for _, events := range [][]string{{"Stamp"}, {"Zone", "Check"}, {"Stamp", "Shift", "Zone", "Stamp", "Check"}} {
			st := map[string]any{"bal": decimaltest.MustParse("1.25"), "rate": decimaltest.MustParse("2.5"), "at": at, "day": "2024-03-09", "dur": "24h"}
			in := evalrt.SimInput{Object: cname + ".Clock", Machine: "clock", State: evalWire(t, st)}
			for _, e := range events {
				in.Events = append(in.Events, evalrt.SimEvent{Name: e})
			}
			got, err := ev.Simulate(in)
			require.NoError(t, err)
			data, err := json.Marshal(got.State)
			require.NoError(t, err)
			fmt.Printf("RESULT %s simulate %v %s final %s\n", at, events, data, got.Final)
		}
	}
}
