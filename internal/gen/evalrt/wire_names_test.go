package evalrt

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tsComments are TypeScript's comments (none in the types read here
// holds a string with a comment's opener).
var tsComments = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)

// tsBlock is the {…} that starts at src[i]: its text inside, and the
// index after it.
func tsBlock(t *testing.T, src string, i int) (string, int) {
	t.Helper()
	require.Equal(t, byte('{'), src[i])
	depth := 0
	for j := i; j < len(src); j++ {
		switch src[j] {
		case '{', '(', '[', '<':
			depth++
		case '}', ')', ']', '>':
			depth--
		}
		if depth == 0 {
			return src[i+1 : j], j + 1
		}
	}
	t.Fatalf("no end to the block at %d", i)
	return "", 0
}

// tsMembers are a TypeScript object type's member types by key: those of
// its {…} parts and of the named types it intersects.
func tsMembers(t *testing.T, src, expr string) map[string]string {
	t.Helper()
	out := map[string]string{}
	i := 0
	for {
		for i < len(expr) && strings.ContainsRune(" \n\t&", rune(expr[i])) {
			i++
		}
		if i >= len(expr) || expr[i] == '|' || expr[i] == ';' {
			return out
		}
		if expr[i] == '{' {
			body, next := tsBlock(t, expr, i)
			for k, v := range tsBody(t, body) {
				out[k] = v
			}
			i = next
			continue
		}
		j := i
		for j < len(expr) && (expr[j] == '_' || ('a' <= expr[j] && expr[j] <= 'z') || ('A' <= expr[j] && expr[j] <= 'Z')) {
			j++
		}
		require.Greater(t, j, i, "a type expression %q", expr[i:])
		for k, v := range tsMembers(t, src, tsType(t, src, expr[i:j])) {
			out[k] = v
		}
		i = j
	}
}

// tsBody are the members of an object type's body, by key.
func tsBody(t *testing.T, body string) map[string]string {
	t.Helper()
	out := map[string]string{}
	depth, start := 0, 0
	for j := 0; j <= len(body); j++ {
		if j < len(body) {
			switch body[j] {
			case '{', '(', '[', '<':
				depth++
			case '}', ')', ']', '>':
				depth--
			}
		}
		if j < len(body) && (body[j] != ';' || depth != 0) {
			continue
		}
		m := strings.TrimSpace(body[start:j])
		start = j + 1
		if m == "" {
			continue
		}
		k, ty, ok := strings.Cut(m, ":")
		require.True(t, ok, "member %q", m)
		out[strings.TrimSuffix(strings.TrimSpace(k), "?")] = strings.TrimSpace(ty)
	}
	return out
}

// tsType is the text after "export type name = " in src.
func tsType(t *testing.T, src, name string) string {
	t.Helper()
	head := "export type " + name + " = "
	i := strings.Index(src, head)
	require.GreaterOrEqual(t, i, 0, "no type %s", name)
	return src[i+len(head):]
}

func tsKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// goKeys are the JSON keys encoding/json uses for a struct's fields.
func goKeys(ty reflect.Type) []string {
	var out []string
	for i := range ty.NumField() {
		f := ty.Field(i)
		if f.Anonymous {
			out = append(out, goKeys(f.Type)...)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Every input and output struct of the Go runtime uses the JSON keys of
// its TypeScript twin, which are the contract's (docs/project-behaviour.md,
// the evaluator's sections): a Go caller decoding the same JSON a
// TypeScript caller passes gets the same input.
func TestWireNames_GoMatchesTS(t *testing.T) {
	src := map[string]string{}
	for _, f := range []string{"flow", "machine", "document", "object"} {
		data, err := os.ReadFile("ts/" + f + ".ts")
		require.NoError(t, err)
		src[f] = tsComments.ReplaceAllString(string(data), "")
	}
	members := func(file, name string) map[string]string {
		return tsMembers(t, src[file], tsType(t, src[file], name))
	}
	inline := func(file, name, key string) map[string]string {
		ty := members(file, name)[key]
		i := strings.Index(ty, "{")
		require.GreaterOrEqual(t, i, 0, "%s.%s is no inline object", name, key)
		return tsMembers(t, src[file], ty[i:])
	}
	for _, tc := range []struct {
		goType any
		ts     map[string]string
	}{
		{FlowInput{}, members("flow", "FlowInput")},
		{FlowInterrupt{}, inline("flow", "FlowInput", "interrupt")},
		{FlowState{}, members("flow", "FlowState")},
		{FlowStart{}, members("flow", "FlowStart")},
		{FlowPart{}, members("flow", "FlowPart")},
		{FlowDelivery{}, members("flow", "FlowDelivery")},
		{FlowFailure{}, members("flow", "FlowFailure")},
		{FlowStep{}, members("flow", "FlowStepResult")},
		{FlowFinal{}, members("flow", "FlowFinal")},
		{FlowRun{}, members("flow", "FlowRun")},
		{FlowExample{}, members("document", "FlowExample")},
		{MachineExample{}, members("document", "MachineExample")},
		{Candidate{}, members("machine", "Candidate")},
		{MachineStep{}, members("machine", "MachineStep")},
		{Change{}, members("machine", "Change")},
		{Clipped{}, inline("machine", "Change", "clipped")},
		{RuleChange{}, members("machine", "RuleChange")},
		{Unchecked{}, members("machine", "Unchecked")},
		{StepResult{}, members("machine", "StepResult")},
		{StepOutput{}, members("machine", "StepOutput")},
		{SimEvent{}, members("machine", "SimEvent")},
		{SimInput{}, members("machine", "SimInput")},
		{SimResult{}, members("machine", "SimResult")},
		{StepOptions{}, members("machine", "StepOptions")},
		{Error{}, members("object", "ErrorInfo")},
		{Case{}, members("object", "Case")},
		{FieldIssue{}, members("object", "FieldIssue")},
		{RuleResult{}, members("object", "RuleResult")},
		{ObjectCheck{}, members("object", "ObjectCheck")},
	} {
		ty := reflect.TypeOf(tc.goType)
		require.NotEmpty(t, tc.ts, ty.Name())
		assert.Equal(t, tsKeys(tc.ts), goKeys(ty), ty.Name())
	}
}
