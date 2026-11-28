package evalrt

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
)

// stepVectors are expressions (lowered nodes) whose step counts the
// TypeScript runtime must give too: TestSteps_ExactCounts's, and more of
// equality, in and lookups over nested values. testdata/steps.golden
// holds each with the Go runtime's count and result; the TS corpus
// (internal/gen's TestEvalTS_RuntimeAgreesWithGo) replays the file.
func stepVectors() [][2]string {
	lit := func(n int) string { return fmt.Sprintf(`{"k":"lit","t":"int","v":"%d"}`, n) }
	str := func(s string) string { return `{"k":"lit","t":"string","v":` + fmt.Sprintf("%q", s) + `}` }
	null := `{"k":"lit","t":"null"}`
	list := func(xs ...string) string { return `{"k":"list","args":[` + strings.Join(xs, ",") + `]}` }
	mp := func(kv ...string) string {
		var ks, vs []string
		for i := 0; i < len(kv); i += 2 {
			ks, vs = append(ks, kv[i]), append(vs, kv[i+1])
		}
		return `{"k":"map","keys":[` + strings.Join(ks, ",") + `],"args":[` + strings.Join(vs, ",") + `]}`
	}
	nested := list(ints(1, 2), ints(3, 4), ints(5, 6))
	nested2 := list(ints(1, 2), ints(3, 9), ints(5, 6))
	m1 := mp(str("a"), ints(1, 2), str("b"), lit(3))
	m2 := mp(str("b"), lit(3), str("a"), ints(1, 2))
	m3 := mp(str("a"), ints(1, 2), str("c"), lit(3))
	return append([][2]string{
		{"equal lists", call("_==_", "", ints(1, 2), ints(1, 2))},
		{"unequal last", call("_==_", "", ints(1, 2), ints(1, 3))},
		{"unequal first stops", call("_==_", "", ints(1, 2), ints(3, 2))},
		{"sizes differ", call("_==_", "", ints(1, 2), ints(1))},
		{"!= the same walk", call("_!=_", "", ints(1, 2), ints(3, 2))},
		{"dec.eq walks every pair", call("@dec.eq", "@dec.eq", ints(1, 2), ints(3, 2))},
		{"in counts to the match", call("@in", "in_list", lit(2), ints(1, 2, 3))},
		{"in counts every element", call("@in", "in_list", lit(9), ints(1, 2, 3))},
		{"dec.in", call("@dec.in", "@dec.in", lit(9), ints(1, 2, 3))},
		{"index a map", call("_[_]", "", mp(str("a"), lit(1)), str("a"))},
		{"nested equal", call("_==_", "", nested, nested)},
		{"nested unequal", call("_==_", "", nested, nested2)},
		{"nested dec.eq", call("@dec.eq", "@dec.eq", nested, nested2)},
		{"nested dec.ne", call("@dec.ne", "@dec.ne", nested2, nested)},
		{"maps equal in another order", call("_==_", "", m1, m2)},
		{"maps with a missing key", call("_==_", "", m1, m3)},
		{"dec.eq maps with a missing key", call("@dec.eq", "@dec.eq", m1, m3)},
		{"in a map", call("@in", "in_map", str("b"), m1)},
		{"dec.in a map", call("@dec.in", "@dec.in", str("z"), m1)},
		{"in a list of lists", call("@in", "in_list", ints(5, 6), nested)},
		{"null beside a list", call("_==_", "", null, ints(1, 2))},
		{"a list beside null", call("_==_", "", ints(1, 2), null)},
		{"lists with nulls", call("_==_", "", list(null, lit(1)), list(null, lit(1)))},
		{"dec.eq of null", call("@dec.eq", "@dec.eq", list(null), list(null))},
		{"size of a map", call("size", "size_map", m1)},
		{"equality in && settles", call("_&&_", "", call("_==_", "", ints(1), ints(2)), call("_==_", "", nested, nested))},
	}, append(extVectors(), decTimeVectors()...)...)
}

func showValue(v Value) string {
	switch x := v.(type) {
	case *Error:
		return "error:" + x.Kind
	case bool:
		return fmt.Sprint(x)
	case int64:
		return fmt.Sprintf("int:%d", x)
	case string:
		return fmt.Sprintf("string:%d", len(x))
	case []Value:
		return fmt.Sprintf("list:%d", len(x))
	case float64:
		return "double:" + strconv.FormatFloat(x, 'g', -1, 64)
	case Decimal:
		return "decimal:" + x.String()
	case time.Time:
		return "timestamp:" + x.Format(time.RFC3339Nano)
	case time.Duration:
		return fmt.Sprintf("duration:%d", int64(x))
	}
	return typeName(v)
}

func TestSteps_VectorsGolden(t *testing.T) {
	var b strings.Builder
	for _, v := range stepVectors() {
		r := &run{vars: map[string]Value{}}
		got := r.evaluate(compiled(t, v[1]))
		line, err := json.Marshal(map[string]any{"name": v[0], "node": json.RawMessage(v[1]), "steps": r.steps, "value": showValue(got)})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	goldentest.File(t, filepath.Join("testdata", "steps.golden"), b.String(), "go test ./internal/gen/evalrt -update")
}
