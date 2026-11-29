//go:build !js

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// A not-found reference's "did you mean" names only an element of the kind
// asked for, so following it resolves (docs/project-format.md, Hints: A
// reference that names nothing): a flow is never offered for an object, an
// object never for a flow, and a machine, state or transition without its
// # gets the machine form or nothing.
func TestNotFound_SuggestsOnlyTheKindAsked(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		msg, hint string
		follow    []string // the command with the suggestion, which must resolve
	}{
		{[]string{"flow", "rm", "Ordering.Ordr", "--dry-run"}, "flow Ordering.Ordr is not in this project", "domainforge context show Ordering", nil},
		{[]string{"flow", "show", "Ordering.PlaceOrdr"}, "flow Ordering.PlaceOrdr is not in this project (did you mean Ordering.PlaceOrder?)",
			"domainforge context show Ordering", []string{"flow", "show", "Ordering.PlaceOrder"}},
		{[]string{"flow", "show", "PlaceOrdr"}, "flow PlaceOrdr is not in this project (did you mean PlaceOrder?)",
			"domainforge flow list", []string{"flow", "show", "PlaceOrder"}},
		{[]string{"object", "show", "Ordering.PlaceOrdr"}, "object Ordering.PlaceOrdr is not in this project", "domainforge context show Ordering", nil},
		{[]string{"object", "show", "Ordering.Ordr"}, "object Ordering.Ordr is not in this project (did you mean Ordering.Order?)",
			"domainforge context show Ordering", []string{"object", "show", "Ordering.Order"}},
		{[]string{"machine", "state", "rm", "Ordr", "--dry-run"}, "state Ordr is not in this project", "domainforge machine list", nil},
		{[]string{"machine", "state", "rm", "Ordering.Order", "--dry-run"}, "state Ordering.Order is not in this project",
			"domainforge machine list --object Ordering.Order", nil},
		{[]string{"machine", "rm", "Ordering.Ordr", "--dry-run"}, "machine Ordering.Ordr is not in this project", "domainforge machine list", nil},
		{[]string{"machine", "rm", "Ordering.Order", "--dry-run"}, "machine Ordering.Order is not in this project (did you mean Ordering.Order#lifecycle?)",
			"domainforge machine list --object Ordering.Order", []string{"machine", "rm", "Ordering.Order#lifecycle", "--dry-run"}},
		{[]string{"object", "field", "rm", "Ordering.PlaceOrdr.total", "--dry-run"}, "field Ordering.PlaceOrdr.total is not in this project",
			"domainforge context show Ordering", nil},
		// No kind asked: an object or a flow of that name would resolve.
		{[]string{"rm", "Ordering.PlaceOrdr", "--dry-run"}, "Ordering.PlaceOrdr is not in this project (did you mean Ordering.PlaceOrder?)",
			"domainforge context show Ordering", []string{"rm", "Ordering.PlaceOrder", "--dry-run"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			p := newProject(t, copyExample(t))
			r := p.run(append(tc.args, "--json")...)
			require.Equal(t, contract.ExitNotFound, r.code, r.stdout)
			env := envelope(t, r)
			require.Len(t, env.Problems, 1)
			assert.Equal(t, tc.msg, env.Problems[0].Message)
			assert.Equal(t, tc.hint, env.Problems[0].Hint)
			if tc.follow != nil {
				f := p.run(append(tc.follow, "--json")...)
				assert.Equal(t, contract.ExitOK, f.code, f.stdout)
			}
		})
	}
}

// model_rm with kind flow suggests no object either.
func TestNotFound_MCPSuggestsOnlyTheKindAsked(t *testing.T) {
	dir := copyExample(t)
	d := core.Deps{Build: testBuild, Log: discard(), Files: func() (core.Files, error) { return store.Open(dir) }}
	for _, tc := range []struct {
		args map[string]any
		msg  string
	}{
		{map[string]any{"ref": "Ordering.Ordr", "kind": "flow", "dry_run": true}, "flow Ordering.Ordr is not in this project"},
		{map[string]any{"ref": "Ordering.PlaceOrdr", "kind": "object", "dry_run": true}, "object Ordering.PlaceOrdr is not in this project"},
		{map[string]any{"ref": "Ordering.PlaceOrdr", "kind": "flow", "dry_run": true}, "flow Ordering.PlaceOrdr is not in this project (did you mean Ordering.PlaceOrder?)"},
		{map[string]any{"ref": "Ordr", "kind": "state", "dry_run": true}, "state Ordr is not in this project"},
	} {
		res := callTool(t, d, "model_rm", tc.args)
		require.True(t, res.IsError, tc.args)
		b, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		env := envelope(t, result{stdout: string(b)})
		require.Len(t, env.Problems, 1)
		assert.Equal(t, "model.not_found", env.Problems[0].Code)
		assert.Equal(t, tc.msg, env.Problems[0].Message)
	}
}
