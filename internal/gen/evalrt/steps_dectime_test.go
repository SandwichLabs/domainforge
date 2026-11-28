package evalrt

import (
	"fmt"
	"strings"
)

// decTimeVectors are the step vectors of the decimal and time charges (docs/project-behaviour.md,
// Limits and errors): the scan of a conversion from a string (bytes ÷ 16),
// decimal and time operations (their node), string() of a decimal, a
// timestamp and a duration (the bytes returned), the decimal sum (one per
// element) and the sorts of timestamps and durations (one per comparison).
func decTimeVectors() [][2]string {
	str := func(s string) string { return `{"k":"lit","t":"string","v":` + fmt.Sprintf("%q", s) + `}` }
	dec := func(s string) string { return `{"k":"lit","t":"decimal","v":"` + s + `"}` }
	lit := func(n int) string { return fmt.Sprintf(`{"k":"lit","t":"int","v":"%d"}`, n) }
	list := func(xs ...string) string { return `{"k":"list","args":[` + strings.Join(xs, ",") + `]}` }
	ts := func(s string) string { return call("timestamp", "string_to_timestamp", str(s)) }
	du := func(s string) string { return call("duration", "string_to_duration", str(s)) }
	digits := strings.Repeat("1", 40)
	return [][2]string{
		{"int of 40 digits scans", call("int", "string_to_int64", str(digits))},
		{"uint of 40 digits scans", call("uint", "string_to_uint64", str(digits))},
		{"double of 40 digits scans", call("double", "string_to_double", str(digits))},
		{"bool of a long string, its node only", call("bool", "string_to_bool", str(digits))},
		{"decimal of 40 digits scans", call("decimal", "string_to_decimal", str(digits))},
		{"decimal of 300 bytes is refused, charged", call("decimal", "string_to_decimal", str(strings.Repeat("9", 300)))},
		{"timestamp scans", ts("2024-01-01T00:00:00.123456789012345678901234567890Z")},
		{"duration scans", du(strings.Repeat("1h", 20))},
		{"decimal add", call("_+_", "@dec.add", dec("1.5"), lit(2))},
		{"decimal overflow", call("_*_", "@dec.mul", dec("99999999999999999999999999999999999999"), lit(10))},
		{"decimal ordering", call("_<_", "@dec.lt", lit(1), dec("1.5"))},
		{"decimals.round", call("decimals.round", "decimals_round_decimal_mode", dec("2.345"), lit(2), str("half_even"))},
		{"decimals.divide by zero", call("decimals.divide", "decimals_divide_int_int", lit(1), lit(0), lit(2))},
		{"string of a decimal", call("string", "decimal_to_string", dec("-1234.5678"))},
		{"decimal sum", call("sum", "list_decimal_sum", list(dec("1.5"), lit(2), dec("0.25")))},
		{"string of a timestamp", call("string", "timestamp_to_string", ts("2024-01-01T00:00:00.5+05:30"))},
		{"string of a duration", call("string", "duration_to_string", du("1ns"))},
		{"timestamp plus duration", call("_+_", "add_timestamp_duration", ts("9999-12-31T23:59:59Z"), du("1s"))},
		{"a getter", call("getHours", "timestamp_to_hours", ts("2024-01-01T10:00:00Z"))},
		{"sort of timestamps", call("sort", "list_google.protobuf.Timestamp_sort", list(ts("2024-01-03T00:00:00Z"), ts("2024-01-01T00:00:00Z"), ts("2024-01-02T00:00:00Z")))},
		{"sort of durations", call("sort", "list_google.protobuf.Duration_sort", list(du("3s"), du("1s"), du("2s")))},
	}
}
