package expr

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A payload nested past the limits is refused before anything is checked.
func TestCheckInstance_DeepPayload(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	text := `{"lines": ` + strings.Repeat("[", 40) + strings.Repeat("]", 40) + `}`
	_, err := model.ParsePayload(text, "payload")
	require.Error(t, err, "the reader refuses it first")
	var v any = map[string]any{}
	for range 40 {
		v = map[string]any{"price": v}
	}
	_, err = model.CheckInstance(context.Background(), p, sc, c, o, map[string]any{"lines": []any{v}})
	var limit *model.LimitError
	require.ErrorAs(t, err, &limit)
}

// Any payload that reads is checked without a panic, within the issue
// cap, the same twice.
func FuzzCheckInstance(f *testing.F) {
	for _, s := range []string{validOrder, `{}`, `{"lines": [null, 1, "x", {"price": {"amount": "1e400"}}]}`,
		`{"tags": [1, 2], "ratio": "x", "amt": 1.234, "when": "2024-02-30", "code": "ÄÄ", "level": 1e30}`} {
		f.Add(s)
	}
	p, sc, c, o := instanceProject(f)
	f.Fuzz(func(t *testing.T, text string) {
		v, err := model.ParsePayload(text, "payload")
		m, ok := v.(map[string]any)
		if err != nil || !ok {
			return
		}
		ctx := context.Background()
		a, err := model.CheckInstance(ctx, p, sc, c, o, m)
		if err != nil {
			return
		}
		assert.LessOrEqual(t, len(a.Issues), model.MaxInstanceIssues)
		b, err := model.CheckInstance(ctx, p, sc, c, o, m)
		require.NoError(t, err)
		assert.Equal(t, a, b)
		_, err = model.InstanceRules(ctx, p, sc, c, o, m, a.Unconverted)
		assert.NoError(t, err)
	})
}
