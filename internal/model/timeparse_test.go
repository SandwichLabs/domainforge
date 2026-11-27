package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A datetime payload's text (project-behaviour.md, Payload values):
// the three strict shapes, Go's time.Parse, a fixed zone, years 1 to 9999.
func TestParseTime_StrictShapesAndRange(t *testing.T) {
	ok := map[string]string{
		"2024-01-01T00:00:00Z":            "2024-01-01T00:00:00Z",
		"2024-01-01T00:00:00.5+05:30":     "2024-01-01T00:00:00.5+05:30",
		"2024-01-01T00:00:00.1234567891Z": "2024-01-01T00:00:00.123456789Z",
		"2024-01-01T00:00:00-00:00":       "2024-01-01T00:00:00Z",
		"2024-01-01T00:00:00+23:59":       "2024-01-01T00:00:00+23:59",
		"2024-01-01T10:11:12":             "2024-01-01T10:11:12Z",
		"2024-01-01T10:11:12.25":          "2024-01-01T10:11:12.25Z",
		"2024-02-29":                      "2024-02-29T00:00:00Z",
		"0001-01-01T00:00:00Z":            "0001-01-01T00:00:00Z",
		"9999-12-31T23:59:59.999999999Z":  "9999-12-31T23:59:59.999999999Z",
	}
	for in, want := range ok {
		got, err := ParseTime(in)
		if assert.NoError(t, err, in) {
			assert.Equal(t, want, got.Format(time.RFC3339Nano), in)
			assert.NotEqual(t, time.Local, got.Location(), in)
		}
	}
	for _, in := range []string{
		"2024-01-01T00:00:00,5Z", "2024-01-01T1:00:00Z", "2024-1-01", "2024-01-01T00:00:00+24:00", "2024-01-01T00:00:00+0530",
		"2024-01-01t00:00:00Z", "2024-01-01T00:00:00z", "2024-01-01T00:00:60Z", "2024-01-01T24:00:00Z", "2024-02-30",
		"2024-01-01T00:00Z", " 2024-01-01", "2024-01-01T00:00:00.Z", "0000-01-01", "0001-01-01T00:00:00+00:01",
		"9999-12-31T23:59:59-00:01", "", "2024-01-01T00:00:00Zx",
	} {
		_, err := ParseTime(in)
		assert.Error(t, err, in)
	}
	// An enum value of a date or datetime field reads as a payload does.
	for v, fits := range map[string]bool{
		"2024-01-01T10:00:00+05:30": true, "2024-02-29": true, "0000-01-01": false, "2024-1-01": false,
		"2024-01-01T00:00:00,5Z": false, "9999-12-31T23:59:59-00:01": false, "soon": false,
	} {
		assert.Equal(t, fits, EnumValueFits("datetime", v), v)
	}
	// A date field's enum value is a UTC midnight, as its payloads are.
	for v, fits := range map[string]bool{
		"2024-02-29": true, "2024-01-01T00:00:00Z": true, "2024-01-01T05:30:00+05:30": true, "2024-01-01T00:00:00": true,
		"2024-01-01T10:00:00+05:30": false, "2024-01-01T00:00:00+05:30": false, "2024-01-01T00:00:00.5Z": false,
		"0000-01-01": false, "2024-1-01": false, "soon": false,
	} {
		assert.Equal(t, fits, EnumValueFits("date", v), v)
	}
	_, err := FixTime(time.Date(0, 6, 1, 0, 0, 0, 0, time.UTC))
	assert.ErrorIs(t, err, errOutsideYears)
	loc := time.FixedZone("x", 3600)
	got, err := FixTime(time.Date(2024, 1, 1, 0, 0, 0, 0, loc))
	assert.NoError(t, err)
	assert.Equal(t, "2024-01-01T00:00:00+01:00", got.Format(time.RFC3339Nano))
}
