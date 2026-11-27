package gen

import (
	"strconv"
	"time"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Time ticks (generation.md, Exact decimals and time ticks in TLA+): with
// time_ticks set, every timestamp is an integer of ticks of the unit since
// tlaEpoch (UTC), a duration an integer of ticks; comparisons, t ± d,
// t - t, d ± d and the UTC getters translate exactly. CEL is unchanged:
// values finer than a tick are not explored (the grid is a bound), and a
// literal finer than a tick is an unknown (gen.tla_coarse_ticks).

// tlaEpoch is tick 0: 2000-01-01T00:00:00Z, so a second's ticks reach
// about 68 years either side within TLC's integers (1932 to 2068).
var tlaEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// tlaEpochDays is tlaEpoch's days since 1970-01-01.
const tlaEpochDays = 10957

// The time_ticks setting's units, in seconds.
var tlaTickUnits = map[string]int64{"day": 86400, "hour": 3600, "minute": 60, "second": 1}

// CodeTLACoarseTicks is a time literal that is not a whole number of
// ticks: an unknown boolean (warning), naming the unit to choose.
const CodeTLACoarseTicks = "gen.tla_coarse_ticks"

const whyTicks = "a timestamp or duration literal that is not a whole number of ticks (choose a finer time_ticks)"

// ticksOn reports whether the module models timestamps and durations.
func (m *tlaModule) ticksOn() bool { return m.b.ticks > 0 }

// ticksPerDay is how many ticks a day has.
func (m *tlaModule) ticksPerDay() int64 { return 86400 / m.b.ticks }

func isTime(ty *types.Type) bool {
	return ty != nil && (ty.Kind() == types.TimestampKind || ty.Kind() == types.DurationKind)
}

// timeLiteral translates timestamp("…") and duration("…") of a string
// literal: its ticks, recorded with its neighbours (a day either side for
// a midnight, so a date field meets it on both sides).
func (t *tlaTr) timeLiteral(fn string, args []ast.Expr) (string, string, bool) {
	if len(args) != 1 || args[0].Kind() != ast.LiteralKind {
		return "", "", false
	}
	s, ok := args[0].AsLiteral().(types.String)
	if !ok {
		return "", "", false
	}
	if !t.m.ticksOn() {
		return "", whyTime, true
	}
	tick := time.Duration(t.m.b.ticks) * time.Second
	var d time.Duration
	day := false
	switch fn {
	case "timestamp":
		// CEL's strict shape first: Go's parse alone takes literals
		// ('T1:00:00Z', ',0', '+24:00') on which CEL errs every time.
		if !model.StrictTimestamp(string(s)) {
			return "", whyDyn, true // CEL errs: the spine's unknown
		}
		ts, err := time.Parse(time.RFC3339Nano, string(s))
		if err != nil {
			return "", whyDyn, true // CEL errs: the spine's unknown
		}
		ts = ts.UTC()
		if ts.Year() > 9999 || ts.Year() < 1 {
			return "", whyDyn, true
		}
		// Seconds since the epoch, without time.Duration (which saturates
		// past 292 years: 1700 and 2500 are whole days too).
		n, whole := sinceEpoch(ts, t.m.b.ticks)
		if !whole {
			return "", whyTicks, true
		}
		day = ts.Hour() == 0 && ts.Minute() == 0 && ts.Second() == 0 && ts.Nanosecond() == 0
		return t.timeTicks(n, day, string(s))
	case "duration":
		x, err := time.ParseDuration(string(s))
		if err != nil {
			return "", whyDyn, true // CEL errs
		}
		d = x
	default:
		return "", "", false
	}
	if d%tick != 0 {
		return "", whyTicks, true
	}
	return t.timeTicks(int64(d/tick), day, string(s))
}

// sinceEpoch is ts in ticks of tick seconds since tlaEpoch, and whether it
// is a whole number of them.
func sinceEpoch(ts time.Time, tick int64) (int64, bool) {
	sec := ts.Unix() - tlaEpoch.Unix()
	if ts.Nanosecond() != 0 || sec%tick != 0 {
		return 0, false
	}
	return sec / tick, true
}

// timeTicks writes a time literal's n ticks, recorded with its neighbours.
func (t *tlaTr) timeTicks(n int64, day bool, s string) (string, string, bool) {
	if !t.m.inRange(n, "the time literal "+strconv.Quote(s)) {
		return "", "", true
	}
	t.nums = append(t.nums, n)
	t.numeral(n)
	if day && t.m.ticksPerDay() > 1 {
		for _, x := range []int64{n - t.m.ticksPerDay(), n + t.m.ticksPerDay()} {
			t.nums = append(t.nums, x)
			t.numeral(x)
		}
	}
	return intLit(n), "", true
}

// timeArith is +, - of timestamps and durations: integers of ticks.
func (t *tlaTr) timeArith(op string, args []ast.Expr) (string, string) {
	if !t.m.ticksOn() {
		return "", whyTime
	}
	t.arithmetic()
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	y, why := t.value(args[1])
	if why != "" {
		return "", why
	}
	return "(" + x + " " + op + " " + y + ")", ""
}

// timeGetter translates a getter of a timestamp (UTC: no zone argument) or
// of a duration (CEL's: the whole units, truncated).
func (t *tlaTr) timeGetter(fn string, args []ast.Expr) (string, string, bool) {
	if len(args) != 1 || !isTime(t.typeOf(args[0])) {
		return "", "", false
	}
	if !t.m.ticksOn() {
		return "", whyTime, true
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why, true
	}
	t.arithmetic()
	sec := strconv.FormatInt(t.m.b.ticks, 10)
	if t.typeOf(args[0]).Kind() == types.DurationKind {
		div := map[string]string{"getHours": "3600", "getMinutes": "60", "getSeconds": "1"}[fn]
		if div == "" {
			return "", whyTime, true
		}
		if t.m.b.ticks > 1 {
			t.m.checkMagnitudeTimes(t, args[0], t.m.b.ticks, "a duration in seconds ("+fn+")")
		}
		return "TDiv(" + paren(x) + " * " + sec + ", " + div + ")", "", true
	}
	t.m.usesCivil = true
	day := "(" + strconv.Itoa(tlaEpochDays) + " + (" + paren(x) + " \\div " + strconv.FormatInt(t.m.ticksPerDay(), 10) + "))"
	secOfDay := "((" + paren(x) + " % " + strconv.FormatInt(t.m.ticksPerDay(), 10) + ") * " + sec + ")"
	switch fn {
	case "getFullYear":
		return "CivilYear(" + day + ")", "", true
	case "getMonth":
		return "(CivilMonth(" + day + ") - 1)", "", true // 0 based
	case "getDate":
		return "CivilDay(" + day + ")", "", true // 1 based
	case "getDayOfMonth":
		return "(CivilDay(" + day + ") - 1)", "", true // 0 based
	case "getDayOfWeek":
		return "((" + day + " + 4) % 7)", "", true // 0 is Sunday
	case "getHours":
		return "(" + secOfDay + " \\div 3600)", "", true
	case "getMinutes":
		return "((" + secOfDay + " \\div 60) % 60)", "", true
	case "getSeconds":
		return "(" + secOfDay + " % 60)", "", true
	}
	return "", whyTime, true
}

// tlaCivilPrelude is days since 1970-01-01 to the civil date (H. Hinnant's
// civil_from_days, integer arithmetic only; \div and % are floored for a
// positive divisor, as the algorithm wants).
var tlaCivilPrelude = []string{
	"CivilDoe(z) == (z + 719468) - ((z + 719468) \\div 146097) * 146097",
	"CivilYoe(z) == (CivilDoe(z) - CivilDoe(z) \\div 1460 + CivilDoe(z) \\div 36524 - CivilDoe(z) \\div 146096) \\div 365",
	"CivilDoy(z) == CivilDoe(z) - (365 * CivilYoe(z) + CivilYoe(z) \\div 4 - CivilYoe(z) \\div 100)",
	"CivilMp(z) == (5 * CivilDoy(z) + 2) \\div 153",
	"CivilDay(z) == CivilDoy(z) - (153 * CivilMp(z) + 2) \\div 5 + 1",
	"CivilMonth(z) == IF CivilMp(z) < 10 THEN CivilMp(z) + 3 ELSE CivilMp(z) - 9",
	"CivilYear(z) == CivilYoe(z) + ((z + 719468) \\div 146097) * 400 + (IF CivilMonth(z) <= 2 THEN 1 ELSE 0)",
}

// timeValue writes a with: value of a timestamp or duration field (a
// time.Time, a time.Duration, or its payload text) as ticks.
func (m *tlaModule) timeValue(v any) (string, bool) {
	if !m.ticksOn() {
		return "", false
	}
	var d time.Duration
	var ts time.Time
	isTS := false
	switch x := v.(type) {
	case time.Time:
		ts, isTS = x, true
	case time.Duration:
		d = x
	case string:
		// A payload's text as Bind reads it (model.ParseTime: strict,
		// zoned or zoneless, or a date), else a duration.
		if p, err := model.ParseTime(x); err == nil {
			ts, isTS = p, true
		} else if dd, err := time.ParseDuration(x); err == nil {
			d = dd
		} else {
			return "", false
		}
	default:
		return "", false
	}
	var n int64
	if isTS {
		var whole bool
		if n, whole = sinceEpoch(ts.UTC(), m.b.ticks); !whole {
			return "", false
		}
	} else {
		tick := time.Duration(m.b.ticks) * time.Second
		if d%tick != 0 {
			return "", false
		}
		n = int64(d / tick)
	}
	if !tlcRange(n) {
		return "", false
	}
	m.number(n)
	return intLit(n), true
}
