package gen

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

const timeDoc = `
project: {name: Time, namespace: com.example.time}
contexts:
  - name: T
    objects:
      - name: Claim
        kind: aggregate
        fields:
          - {name: at, type: datetime, required: true}
          - {name: on, type: date, required: true}
          - {name: ttl, type: duration, required: true}
          - {name: n, type: integer, required: true}
`

// The time ticks differential (generation.md, Time ticks): each row
// evaluated by CEL on timestamps and durations on the tick grid, as
// ASSUME R(v) = CEL's result (an unknown only over-approximates: \E u),
// under each unit, checked by the Go checker. Leap days, the turn of a
// year and of a century, dates before 2000 (the epoch) and before 1970.
func TestTLA_TimeTicksDifferential(t *testing.T) {
	rows := []string{
		"at < timestamp('2024-03-01T00:00:00Z')", "at + duration('24h') > timestamp('2024-02-29T12:00:00Z')",
		"at - on > duration('1h')", "on + ttl <= at", "ttl > duration('2h')", "ttl + ttl == duration('4h')",
		"at.getFullYear() == 2024", "at.getMonth() == 1", "at.getDate() == 29", "at.getDayOfMonth() == 28",
		"at.getDayOfWeek() == 4", "at.getHours() == 12", "at.getMinutes() == 0", "at.getSeconds() == 0",
		"on.getFullYear() < 2000", "on.getMonth() == 11 && on.getDate() == 31", "on.getDayOfWeek() == 0",
		"ttl.getHours() == 2", "ttl.getMinutes() > 90", "ttl.getSeconds() == 3600",
		"at == on", "on < timestamp('1999-12-31T00:00:00Z')", "at > timestamp('1960-07-04T00:00:00Z')",
		"at == timestamp('2024-02-29T12:30:00Z')", // finer than an hour: an unknown with hours
		"at.getFullYear() == 1900 || n > 0",
	}
	hours := func(s string) time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return ts
	}
	ats := []string{"2024-02-29T12:00:00Z", "2024-02-28T23:00:00Z", "2024-03-01T00:00:00Z", "1999-12-31T23:00:00Z",
		"2000-01-01T00:00:00Z", "1900-03-01T05:00:00Z", "2100-03-01T00:00:00Z", "1969-12-31T00:00:00Z"}
	ons := []string{"2024-02-29T00:00:00Z", "1999-12-31T00:00:00Z", "2000-01-02T00:00:00Z", "1900-02-28T00:00:00Z", "2024-03-03T00:00:00Z"}
	ttls := []time.Duration{0, time.Hour, 2 * time.Hour, 3 * time.Hour, -time.Hour, 48 * time.Hour}
	for _, unit := range []string{"hour", "second", "day"} {
		t.Run(unit, func(t *testing.T) {
			p := projectFrom(t, timeDoc)
			g := newGenerator(p)
			g.tla()
			b := tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1, ticks: tlaTickUnits[unit]}
			m := g.newTLAModule(b)
			c := p.Contexts[0]
			o := c.Objects[0]
			sc, err := model.NewScope(expr.New(), p, g.r)
			require.NoError(t, err)
			src := g.src.object(c, o)
			tick := time.Duration(b.ticks) * time.Second
			var inputs []map[string]any
			k := 0
			for i, a := range ats {
				at, on := hours(a), hours(ons[i%len(ons)])
				if unit == "day" {
					at = at.Truncate(24 * time.Hour)
				}
				ttl := ttls[i%len(ttls)]
				if unit == "day" {
					ttl = ttl.Truncate(24 * time.Hour)
				}
				if !tlcRange(int64(at.Sub(tlaEpoch)/tick)) || !tlcRange(int64(on.Sub(tlaEpoch)/tick)) {
					continue // past TLC's integers at this unit: a literal there refuses the module
				}
				in := map[string]any{"at": at, "on": on, "ttl": ttl, "n": int64(i % 2)}
				inputs = append(inputs, in)
				k++
				m.line(src, fmt.Sprintf("In_%d == [at |-> %s, on |-> %s, ttl |-> %s, n |-> %d]", k,
					intLit(int64(at.Sub(tlaEpoch)/tick)), intLit(int64(on.Sub(tlaEpoch)/tick)), intLit(int64(ttl/tick)), i%2))
			}
			exact := 0
			for i, row := range rows {
				vars := model.RuleVars(g.r, c, o)
				res := m.translate(vars, row, tlaEnv{self: o, selfVar: "o", selfText: "o"})
				if len(res.unknowns) == 0 {
					exact++
				}
				ck, iss := sc.Compile(vars, row)
				require.Empty(t, iss, row)
				op := "R" + strconv.Itoa(i+1)
				m.line(src, "")
				m.line(src, "\\* "+tlaComment(row))
				m.line(src, op+"("+strings.Join(append([]string{"o"}, res.unknowns...), ", ")+") == "+res.text)
				for j, in := range inputs {
					got, err := ck.Eval(context.Background(), model.ObjectVars(in))
					want := "TRUE"
					if err != nil || !got {
						want = "FALSE"
					}
					call := op + "(" + strings.Join(append([]string{fmt.Sprintf("In_%d", j+1)}, res.unknowns...), ", ") + ")"
					m.line(src, "ASSUME "+quant(unknownBinds(res.unknowns), "("+call+" = "+want+")"))
				}
			}
			switch unit {
			case "second":
				assert.Equal(t, len(rows), exact, "every row translates")
			case "hour":
				assert.Equal(t, len(rows)-1, exact, "every row but the literal finer than an hour translates")
			default:
				assert.Positive(t, exact) // hours and seconds are finer than a day: unknowns
			}
			m.line(src, "")
			m.line(src, "VARIABLE x_v")
			m.line(src, "vars == x_v")
			m.line(src, "Init == x_v = 0")
			m.line(src, "Next == UNCHANGED x_v")
			m.line(src, "Spec == Init /\\ [][Next]_vars")
			mod := m.render("TimeDiff", src)
			cfg := g.tlaCfg(b, src, nil, m.notes(), false, false)
			files := map[string][]byte{"TimeDiff.tla": mod.data, "TimeDiff.cfg": cfg.data}
			sp, err := tlacheck.Load("TimeDiff", reader(files), tlacheck.Limits{})
			require.NoError(t, err, string(mod.data))
			pc, err := tlacheck.ParseConfig("TimeDiff.cfg", cfg.data, tlacheck.Limits{})
			require.NoError(t, err)
			_, err = tlacheck.Check(sp, pc, tlacheck.Options{})
			require.NoError(t, err, "every ASSUME holds: the translation agrees with CEL\n%s", mod.data)
		})
	}
}

// With time_ticks off, timestamps and durations stay unknowns, as before.
func TestTLA_TimeTicksOff(t *testing.T) {
	p := projectFrom(t, timeDoc)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1})
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	res := m.translate(model.RuleVars(g.r, c, o), "at < timestamp('2024-03-01T00:00:00Z')", tlaEnv{self: o, selfVar: "o", selfText: "o"})
	assert.Equal(t, []string{whyTime}, res.reasons)
}
