package cli

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// marked is a value of an output type with a distinct mark in each string
// and number (the field it is in noted), so a text form can be checked
// for what it prints.
type marked struct {
	n     int
	marks map[string]string // mark → Type.Field
}

func (m *marked) next(field string, num bool) string {
	m.n++
	mark := fmt.Sprintf("q%03dz", m.n)
	if num {
		mark = strconv.Itoa(70000 + m.n)
	}
	m.marks[mark] = field
	return mark
}

func (m *marked) value(t reflect.Type, field string, depth int) reflect.Value {
	v := reflect.New(t).Elem()
	if depth > 10 {
		return v
	}
	switch t.Kind() {
	case reflect.String:
		v.SetString(m.next(field, false))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, _ := strconv.Atoi(m.next(field, true))
		v.SetInt(int64(n))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, _ := strconv.Atoi(m.next(field, true))
		v.SetUint(uint64(n))
	case reflect.Float32, reflect.Float64:
		n, _ := strconv.Atoi(m.next(field, true))
		v.SetFloat(float64(n))
	case reflect.Pointer:
		v.Set(m.value(t.Elem(), field, depth+1).Addr())
	case reflect.Slice:
		s := reflect.MakeSlice(t, 1, 1)
		s.Index(0).Set(m.value(t.Elem(), field+"[]", depth+1))
		v.Set(s)
	case reflect.Map:
		mp := reflect.MakeMap(t)
		if t.Key().Kind() == reflect.String {
			mp.SetMapIndex(reflect.ValueOf("x").Convert(t.Key()), m.value(t.Elem(), field, depth+1))
		}
		v.Set(mp)
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() {
				v.Field(i).Set(m.value(f.Type, field+"."+f.Name, depth+1))
			}
		}
	case reflect.Interface:
		if t.NumMethod() == 0 {
			v.Set(reflect.ValueOf(m.next(field, false)))
		}
	}
	return v
}

// shownElsewhere are the fields of the show, check and list outputs'
// text forms (renderShow's) that the text leaves out on purpose, with
// why. TestText_EveryFieldShown fails on a field left out that is not
// here, and on an entry here that the text does print.
var shownElsewhere = map[string]string{
	"ContextShowOut.Relations[].From":            "the context shown, in the headline",
	"ContextShowOut.RelatedBy[].To":              "the context shown, in the headline",
	"ContextShowOut.Objects[].Context":           "the context shown, in the headline",
	"MachineShowOut.Object":                      "the machine's name in the headline names it",
	"MachineShowOut.Transitions[].Transition":    "its name is the FROM, EVENT and TO columns",
	"MachineAnalyzeOut.DeadEnds[]":               "the States table's DEAD END column",
	"MachineAnalyzeOut.Unreachable[]":            "the States table's REACHABLE column",
	"MachineAnalyzeOut.States[].Description":     "machine show prints it; analyze is the findings",
	"RuleShowOut.RuleInfo.Tests":                 "the count of the Cases table's rows",
	"GenLocateOut.Element.Kind":                  "the label in the headline starts with it",
	"GenLocateOut.Element.Relation":              "set in an edit's also_refs only",
	"SourceListOut.Sources[].Element.Kind":       "the ELEMENT label starts with it",
	"SourceListOut.Sources[].Element.Paths[]":    "the element's files: object show and the others print them",
	"SourceListOut.Sources[].Element.Relation":   "set in an edit's also_refs only",
	"ImportListOut.Imports[].Status":             "the STATE column, which the front ends' status reads",
	"ImportListOut.Imports[].Terms[].Name":       "the TERM column, qualified, ends with it",
	"ImportListOut.Imports[].Uses[].By.Kind":     "the BY label starts with it",
	"ImportListOut.Imports[].Uses[].By.Paths[]":  "the element's files: object show and the others print them",
	"ImportListOut.Imports[].Uses[].By.Relation": "set in an edit's also_refs only",
}

// Every string and number of a show, check or list output's data is in
// its text with --verbose (docs/contract.md, Text output), but for the
// fields shownElsewhere names: a text form drops no data silently.
func TestText_EveryFieldShown(t *testing.T) {
	t.Parallel()
	seen := map[reflect.Type]bool{}
	used := map[string]bool{}
	checked := 0
	for _, op := range core.Operations() {
		out := op.Describe().Out
		if seen[out] {
			continue
		}
		seen[out] = true
		if done, _ := renderShow(io.Discard, reflect.Zero(out).Interface(), false); !done {
			continue
		}
		checked++
		m := &marked{marks: map[string]string{}}
		v := m.value(out, out.Name(), 0)
		var b bytes.Buffer
		_, err := renderShow(&b, v.Interface(), true)
		require.NoError(t, err)
		var missing []string
		for mark, field := range m.marks {
			if strings.Contains(b.String(), mark) {
				continue
			}
			if _, ok := shownElsewhere[field]; ok {
				used[field] = true
				continue
			}
			missing = append(missing, field)
		}
		sort.Strings(missing)
		assert.Empty(t, missing, "%s's text leaves out these fields:\n%s", out, b.String())
	}
	for field := range shownElsewhere {
		assert.True(t, used[field], "%s is in the text now: take it out of shownElsewhere", field)
	}
	assert.Equal(t, 17, checked, "renderShow's outputs")
}
