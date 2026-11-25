//go:build !js

package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Property 4: CLI and MCP agree. For every operation that is an MCP tool,
// inputs are generated from its fixtures and its input schema (the
// fixture, its required properties alone, then each property set to edge
// values of its type) and run through the CLI (--json) and the tool, each
// against its own copy with the same identity source; the envelopes must be
// the same JSON. Inputs stay schema-valid: the SDK rejects others before
// our handler runs, with no envelope (parity_test.go says so too).

// edgeValues are the values a property of a type is tried with. Strings
// stay valid UTF-8 (JSON cannot carry anything else) and free of commas
// where the CLI flag splits on them.
func edgeValues(typ string, comma bool) []any {
	switch typ {
	case "string":
		out := []any{"", " ", "Ünïcødé ✓", "a\x00b", "line\nbreak\ttab", "\x1b[31mred", strings.Repeat("long", 2500),
			"Ordering.Order", "-dash", "'quoted' \"twice\"", "${HOME} $(id) `id`", "../../../etc/passwd"}
		if !comma {
			out = append(out, "a,b")
		}
		return out
	case "integer", "number":
		return []any{0, -1, 1, 1 << 40}
	case "boolean":
		return []any{true, false}
	case "array":
		return []any{[]any{}, []any{""}, []any{"x", "Ünïcødé"}}
	}
	return nil
}

type parityCase struct {
	name string
	fx   fixture
	in   map[string]any
}

// parityCases generates an operation's cases.
func parityCases(t *testing.T, op core.CatalogOp) []parityCase {
	var out []parityCase
	props := properties(op)
	comma := map[string]bool{}
	for _, f := range op.Flags {
		comma[f.Property] = f.Comma
	}
	for i, fx := range allFixtures()[op.Name] {
		if fx.inFn != nil {
			// A document built from the copy: as is only.
			out = append(out, parityCase{name: fx.name(op.Name), fx: fx})
			continue
		}
		out = append(out, parityCase{name: fx.name(op.Name), fx: fx, in: fx.in})
		minimal := map[string]any{}
		for _, r := range required(op) {
			if v, ok := fx.in[r]; ok {
				minimal[r] = v
			}
		}
		out = append(out, parityCase{name: fx.name(op.Name) + "/required only", fx: fx, in: minimal})
		if i > 0 && !fullProperties {
			continue // edge values on the first fixture only
		}
		for _, p := range slices.Sorted(maps.Keys(props)) {
			vals := edgeValues(props[p], comma[p])
			for j, v := range vals {
				if !fullProperties && j%3 != len(p)%3 {
					continue // a third of the values per property, by name
				}
				in := maps.Clone(fx.in)
				if in == nil {
					in = map[string]any{}
				}
				in[p] = v
				out = append(out, parityCase{name: fmt.Sprintf("%s/%s=%.20q", fx.name(op.Name), p, fmt.Sprint(v)), fx: fx, in: in})
			}
		}
	}
	return out
}

func TestProperty_ParityEveryTool(t *testing.T) {
	cleanEnv(t)
	tools := 0
	for _, op := range catalog().Operations {
		if op.Tool == nil {
			continue
		}
		if _, exempt := exemptOps[op.Name]; exempt {
			continue
		}
		tools++
		for _, pc := range parityCases(t, op) {
			t.Run(pc.name, func(t *testing.T) {
				t.Parallel()
				cs, in := prepared(t, pc.fx)
				ms, _ := prepared(t, pc.fx)
				if pc.in != nil {
					in = maps.Clone(pc.in)
				}
				cli := runFixture(t, cs, op.Name, pc.fx, in, seededIDs(9))
				checkEnvelope(t, "CLI "+op.Name, cli)

				var schema core.SchemaDB
				if pc.fx.schema != nil {
					schema = pc.fx.schema()
				}
				res := callTool(t, core.Deps{
					Build: testBuild, Schema: schema, Log: discard(), IDs: seededIDs(9),
					Files: func() (core.Files, error) { return store.Open(ms.dir) },
				}, *op.Tool, in)
				if res.StructuredContent == nil {
					// Refused by the SDK before the handler: only when the
					// input breaks the schema, which these never do.
					t.Fatalf("the tool returned no envelope: %+v", res.Content)
				}
				got, err := json.Marshal(res.StructuredContent)
				require.NoError(t, err)
				checkEnvelope(t, "MCP "+*op.Tool, result{code: exitOf(cli.code, got), stdout: string(got)})
				assert.JSONEq(t, cli.stdout, string(got), "CLI and MCP disagree")
				var env struct{ OK bool }
				require.NoError(t, json.Unmarshal(got, &env))
				assert.Equal(t, !env.OK, res.IsError, "IsError must be set exactly when ok is false")
			})
		}
	}
	assert.Positive(t, tools)
}

// exitOf stands in for an MCP result's exit code (MCP has none): the CLI's
// when the envelopes agree, so the exit checks apply once.
func exitOf(cli int, mcp []byte) int {
	var env struct{ OK bool }
	_ = json.Unmarshal(mcp, &env)
	if env.OK {
		return 0
	}
	if cli == 0 {
		return 2
	}
	return cli
}
