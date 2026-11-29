package cli

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// TestText_NoYAMLFallback: every operation's output has a text form of its
// own (docs/contract.md, Text output): rendered populated (every list with
// an item, every flag set, every pointer given) and empty, in both
// verbosities, it never reaches the YAML fallback. model.Document
// (export) is YAML by design.
func TestText_NoYAMLFallback(t *testing.T) {
	t.Parallel()
	errFallback := errors.New("the YAML fallback")
	fallback := func(io.Writer, any) error { return errFallback }
	seen := map[reflect.Type]bool{}
	for _, op := range core.Operations() {
		out := op.Describe().Out
		if seen[out] || out == reflect.TypeFor[model.Document]() {
			continue
		}
		seen[out] = true
		for i, v := range []reflect.Value{populated(out, 0), reflect.Zero(out)} {
			for _, verbose := range []bool{false, true} {
				var b bytes.Buffer
				err := renderTextOr(&b, v.Interface(), verbose, fallback)
				require.NotErrorIs(t, err, errFallback, "%s (%s) has no text form", op.Describe().Name, out)
				assert.NoError(t, err, out.String())
				if i == 0 {
					assert.NotEmpty(t, b.String(), "%s prints nothing", out)
				}
			}
		}
	}
	assert.Greater(t, len(seen), 40, "the operations' output types")
}

// TestText_FallbackIsCaught: the test above sees a type with no text form.
func TestText_FallbackIsCaught(t *testing.T) {
	t.Parallel()
	called := false
	err := renderTextOr(io.Discard, struct{ X int }{1}, false, func(io.Writer, any) error { called = true; return nil })
	require.NoError(t, err)
	assert.True(t, called)
}

// populated is a value of t with every part set: strings "x", numbers 1,
// flags true, one item per list, pointers and maps given (depth-capped).
func populated(t reflect.Type, depth int) reflect.Value {
	v := reflect.New(t).Elem()
	if depth > 6 {
		return v
	}
	switch t.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(populated(t.Elem(), depth+1).Addr())
	case reflect.Slice:
		s := reflect.MakeSlice(t, 1, 1)
		s.Index(0).Set(populated(t.Elem(), depth+1))
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(t)
		if t.Key().Kind() == reflect.String {
			m.SetMapIndex(reflect.ValueOf("x").Convert(t.Key()), populated(t.Elem(), depth+1))
		}
		v.Set(m)
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() {
				v.Field(i).Set(populated(f.Type, depth+1))
			}
		}
	case reflect.Interface:
		if t.NumMethod() == 0 {
			v.Set(reflect.ValueOf("x"))
		}
	}
	return v
}
