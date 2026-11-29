package expr

// The trace's bounded value writer.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// writeValue writes a CEL value as JSON, as model.PayloadValue writes a
// bound value (a decimal and a timestamp as text, a duration as 1h30m,
// map keys sorted), within max bytes: it walks the value and stops at the
// budget, never marshalling a large value whole. A value past it is
// text, cut; one with no payload form is "<its type>", opaque. shown is
// the value for people: a decimal, a timestamp or a duration without
// quotes.
func writeValue(v ref.Val, max int, t *model.ExprType, objects map[string][]model.ExprField) (raw []byte, shown string, cut, opaque bool) {
	vw := &valueWriter{max: max, objects: objects}
	vw.write(v, 0, t)
	if vw.cut {
		b := vw.b
		if len(b) > max {
			b = b[:max]
		}
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1] // never split a UTF-8 sequence
		}
		text := string(b) + fmt.Sprintf("… (truncated: over %d bytes)", max)
		raw = jsonString(text)
		return raw, text, true, vw.opaque
	}
	shown = string(vw.b)
	switch x := v.(type) {
	case decVal:
		shown = x.d.String()
	case types.Timestamp, types.Duration:
		shown = vw.text
	case types.Double:
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			shown = vw.text
		}
	}
	if vw.opaque && len(vw.b) > 0 && vw.b[0] == '"' {
		shown = vw.text
	}
	return vw.b, shown, false, vw.opaque
}

// writeSorted writes a list as writeValue does, its elements sorted by
// their JSON: a list a comprehension built over a map, whose order is the
// map's iteration order, so a trace is the same every run.
func writeSorted(l traits.Lister, max int) (raw []byte, shown string, cut, opaque bool) {
	size, _ := l.Size().(types.Int)
	if size > maxTraceMapKeys {
		text := fmt.Sprintf("a list of %d items… (truncated: over %d bytes)", size, max)
		raw = jsonString(text)
		return raw, text, true, false
	}
	elems := make([]string, 0, size)
	for it := l.Iterator(); it.HasNext() == types.True; {
		r, _, c, o := writeValue(it.Next(), max, nil, nil)
		elems = append(elems, string(r))
		cut, opaque = cut || c, opaque || o
	}
	slices.Sort(elems)
	b := []byte("[" + strings.Join(elems, ",") + "]")
	if len(b) > max {
		b = b[:max]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
		text := string(b) + fmt.Sprintf("… (truncated: over %d bytes)", max)
		raw = jsonString(text)
		return raw, text, true, opaque
	}
	return b, string(b), cut, opaque
}

// jsonString quotes s as JSON, without HTML escapes (the CLI's output
// has none).
func jsonString(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

type valueWriter struct {
	b      []byte
	max    int
	cut    bool
	opaque bool
	text   string // the last scalar written as text, unquoted
	// objects are the object types' fields, for the declared type of a
	// value inside an object (a date is written as its day).
	objects map[string][]model.ExprField
}

func (vw *valueWriter) full() bool {
	if len(vw.b) > vw.max {
		vw.cut = true
	}
	return vw.cut
}

func (vw *valueWriter) str(s string) {
	vw.text = s
	if len(s) > vw.max+1 {
		s = s[:vw.max+1] // the rest is past the budget anyway
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		vw.cut = true
	}
	vw.b = append(vw.b, jsonString(s)...)
	vw.full()
}

func (vw *valueWriter) write(v ref.Val, depth int, t *model.ExprType) {
	if vw.full() {
		return
	}
	if depth > MaxNesting {
		vw.cut = true
		return
	}
	switch x := v.(type) {
	case types.String:
		vw.str(string(x))
	case types.Bool:
		vw.b = strconv.AppendBool(vw.b, bool(x))
	case types.Null:
		vw.b = append(vw.b, "null"...)
	case types.Int:
		vw.b = strconv.AppendInt(vw.b, int64(x), 10)
	case types.Uint:
		vw.b = strconv.AppendUint(vw.b, uint64(x), 10)
	case types.Double:
		f := float64(x)
		switch {
		case math.IsNaN(f):
			vw.str("NaN")
		case math.IsInf(f, 1):
			vw.str("+Inf")
		case math.IsInf(f, -1):
			vw.str("-Inf")
		default:
			n, _ := json.Marshal(f)
			vw.b = append(vw.b, n...)
		}
	case decVal:
		vw.str(x.d.String())
	case types.Timestamp:
		if t != nil && t.Date {
			vw.str(x.UTC().Format(time.DateOnly)) // a date field's value: its day
		} else {
			vw.str(x.UTC().Format(time.RFC3339Nano))
		}
	case types.Duration:
		vw.str(x.Duration.String())
	default:
		l, isList := v.(traits.Lister)
		m, isMap := v.(traits.Mapper)
		switch {
		case isList:
			var elem *model.ExprType
			if t != nil && t.Kind == model.ExprList {
				elem = t.Elem
			}
			vw.list(l, depth, elem)
		case isMap:
			vw.mapping(m, depth, t)
		default:
			vw.opaque = true
			vw.str("<" + v.Type().TypeName() + ">")
		}
	}
	vw.full()
}

func isLister(v ref.Val) bool { _, ok := v.(traits.Lister); return ok }
func isMapper(v ref.Val) bool { _, ok := v.(traits.Mapper); return ok }

func (vw *valueWriter) list(l traits.Lister, depth int, elem *model.ExprType) {
	vw.b = append(vw.b, '[')
	first := true
	for it := l.Iterator(); it.HasNext() == types.True; {
		if vw.full() {
			return
		}
		if !first {
			vw.b = append(vw.b, ',')
		}
		first = false
		vw.write(it.Next(), depth+1, elem)
	}
	vw.b = append(vw.b, ']')
}

func (vw *valueWriter) mapping(m traits.Mapper, depth int, t *model.ExprType) {
	size, _ := m.Size().(types.Int)
	if size > maxTraceMapKeys {
		vw.cut = true
		vw.b = append(vw.b, fmt.Sprintf("a map of %d keys", size)...)
		return
	}
	keys := make([]string, 0, size)
	for it := m.Iterator(); it.HasNext() == types.True; {
		k, ok := it.Next().(types.String)
		if !ok {
			vw.opaque = true
			vw.str("<map>")
			return
		}
		keys = append(keys, string(k))
	}
	slices.Sort(keys)
	vw.b = append(vw.b, '{')
	for i, k := range keys {
		if vw.full() {
			return
		}
		if i > 0 {
			vw.b = append(vw.b, ',')
		}
		vw.str(k)
		vw.b = append(vw.b, ':')
		val, _ := m.Find(types.String(k))
		if val == nil {
			val = types.NullValue
		}
		vw.write(val, depth+1, vw.fieldType(t, k))
	}
	vw.b = append(vw.b, '}')
}

// fieldType is the declared type of field k of a value of type t (an
// object), nil when there is none.
func (vw *valueWriter) fieldType(t *model.ExprType, k string) *model.ExprType {
	return declaredField(vw.objects, t, k)
}

func declaredField(objects map[string][]model.ExprField, t *model.ExprType, k string) *model.ExprType {
	if t == nil || t.Kind != model.ExprObject {
		return nil
	}
	for i, f := range objects[t.Object] {
		if f.Name == k {
			return &objects[t.Object][i].Type
		}
	}
	return nil
}
