package model

// A datetime payload's text and the timestamps DomainForge holds
// (project-behaviour.md, Payload values and Timestamps and durations):
// three fixed shapes, Go's time.Parse, a location that is never the
// host's zone, and years 1 to 9999.

import (
	"errors"
	"fmt"
	"time"
)

// Timestamps are held to 0001-01-01T00:00:00Z … 9999-12-31T23:59:59.999999999Z
// by their whole seconds, as cel-go holds them.
const (
	MinUnixTime int64 = -62135596800
	MaxUnixTime int64 = 253402300799
)

// errOutsideYears is an instant outside years 1 to 9999.
var errOutsideYears = errors.New("the instant is outside years 1 to 9999")

// ParseTime reads a datetime payload's text: cel-go's strict RFC 3339
// shape, that shape without its zone (UTC), or a date (UTC midnight),
// then Go's time.Parse, then FixTime.
func ParseTime(s string) (time.Time, error) {
	var layout string
	switch {
	case strictRFC3339(s, true):
		layout = time.RFC3339Nano
	case strictRFC3339(s, false):
		layout = "2006-01-02T15:04:05"
	case len(s) == 10 && strictDate(s):
		layout = time.DateOnly
	default:
		return time.Time{}, errors.New("not a date or an RFC 3339 date-time")
	}
	ts, err := time.Parse(layout, s)
	if err != nil {
		return time.Time{}, err
	}
	return FixTime(ts)
}

// FixTime gives t a location that is never the host's zone (UTC for
// offset 0, else a fixed zone of its offset) and refuses an instant
// outside years 1 to 9999.
func FixTime(t time.Time) (time.Time, error) {
	if u := t.Unix(); u < MinUnixTime || u > MaxUnixTime {
		return time.Time{}, fmt.Errorf("%s: %w", t.UTC().Format(time.RFC3339Nano), errOutsideYears)
	}
	return FixZone(t), nil
}

// FixZone is t in UTC for offset 0, else in a fixed zone of its offset.
func FixZone(t time.Time) time.Time {
	_, off := t.Zone()
	if off == 0 {
		return t.UTC()
	}
	return t.In(time.FixedZone("", off))
}

// StrictTimestamp reports s in cel-go's strict RFC 3339 shape (its
// isStrictRFC3339): what timestamp('…') accepts before Go's time.Parse.
// Go's parse alone also takes a one-digit hour, a ",0" fraction and a
// "+24:00" offset, on which CEL errs.
func StrictTimestamp(s string) bool { return strictRFC3339(s, true) }

// strictDate reports YYYY-MM-DD with each field its full width.
func strictDate(s string) bool {
	return len(s) >= 10 && digitsIn(s[0:4], 0, 9999) && s[4] == '-' && digitsIn(s[5:7], 1, 12) && s[7] == '-' && digitsIn(s[8:10], 1, 31)
}

// strictRFC3339 is cel-go's isStrictRFC3339 (common/types/timestamp.go)
// when zoned; unzoned, the same shape with nothing after the fraction.
func strictRFC3339(s string, zoned bool) bool {
	if len(s) < 19 || !strictDate(s) || !(s[10] == 'T' || s[10] == 't') ||
		!digitsIn(s[11:13], 0, 23) || s[13] != ':' || !digitsIn(s[14:16], 0, 59) || s[16] != ':' || !digitsIn(s[17:19], 0, 60) {
		return false
	}
	rest := s[19:]
	if rest != "" && rest[0] == '.' {
		rest = rest[1:]
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if n == 0 {
			return false
		}
		rest = rest[n:]
	}
	if !zoned {
		return rest == ""
	}
	if len(rest) == 1 {
		return rest[0] == 'Z' || rest[0] == 'z'
	}
	return len(rest) == 6 && (rest[0] == '+' || rest[0] == '-') && digitsIn(rest[1:3], 0, 23) && rest[3] == ':' && digitsIn(rest[4:6], 0, 59)
}

// digitsIn reports s all ASCII digits with a value in lo … hi.
func digitsIn(s string, lo, hi int) bool {
	if s == "" {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n >= lo && n <= hi
}
