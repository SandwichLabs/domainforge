package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// writeObject adds an object file to the Ordering context of dir.
func writeObject(t *testing.T, dir, file, yaml string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "contexts", "ordering", "objects", file), []byte(yaml), 0o644))
}

// The valid sample satisfies the field types and constraints (the
// quantity's 1..99), the invalid one breaks one constraint the rule reads,
// and each carries the rule's outcome. Two runs give the same bytes.
func TestRuleScaffold_ValidAndInvalid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := dirDeps(t, copyTree(t))
	res, err := RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-001"})
	require.NoError(t, err)
	out := res.Data
	assert.Equal(t, model.ResultPass, out.Valid.Result)
	lines, ok := out.Valid.Payload["lines"].([]any)
	require.True(t, ok)
	line, ok := lines[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(1), line["quantity"])
	require.NotNil(t, out.Invalid)
	assert.Equal(t, "lines[0].quantity is below its min 1", out.Invalid.Violates)
	assert.Equal(t, model.ResultFail, out.Invalid.Result)
	assert.Equal(t, "invalid: lines[0].quantity is below its min 1", out.Invalid.Name)
	assert.Empty(t, out.Notes)
	require.NoError(t, model.CheckPayload(out.Valid.Payload, "the sample"))

	// The quantity's constraints, as rule test checks them, hold on the
	// valid sample's line.
	for _, q := range []any{line["quantity"]} {
		_, err := RuleTest().Run(ctx, d, RuleTestIn{Rule: "Ordering.OrderLine.quantity", Payload: `{"quantity": ` + toJSON(t, q) + `}`, Expect: "pass"})
		require.NoError(t, err)
	}

	again, err := RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-001"})
	require.NoError(t, err)
	assert.Equal(t, toJSON(t, out), toJSON(t, again.Data), "deterministic")
}

// A cycle (an object embedding itself), a list that wants more items than
// a sample holds, a pattern no candidate matches and one that a candidate
// does: the run ends at once with notes, within the payload limits.
func TestRuleScaffold_HostileShapes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	writeObject(t, dir, "node.yaml", `name: Node
kind: value_object
fields:
  - name: next
    type: Node
    required: true
  - name: items
    type: list Node
    min_length: 100000
  - name: code
    type: string
    required: true
    pattern: ^[A-Z]{3}$
  - name: odd
    type: string
    pattern: ^(?:zz){40}q$
  - name: tags
    type: list string
    min_length: 1000000
rules:
  - id: R-090
    expression: size(code) == 3
`)
	res, err := RuleScaffold().Run(ctx, dirDeps(t, dir), RuleScaffoldIn{Rule: "R-090"})
	require.NoError(t, err)
	out := res.Data
	p := out.Valid.Payload
	assert.NotContains(t, p, "next", "a cycle is left out")
	assert.Equal(t, "ABC", p["code"], "a candidate matches the pattern")
	assert.Len(t, p["tags"], scaffoldListMax)
	assert.Equal(t, model.ResultPass, out.Valid.Result)
	require.NoError(t, model.CheckPayload(p, "the sample"))
	assert.Contains(t, out.Notes, `odd: no simple value matches its pattern "^(?:zz){40}q$": edit the sample`)
	assert.Contains(t, out.Notes, "next (Node) nests too deeply to sample: fill it in by hand")
	require.NotNil(t, out.Invalid)
	assert.Equal(t, "code does not match its pattern", out.Invalid.Violates)
	assert.Equal(t, model.ResultFail, out.Invalid.Result)
}

// Nothing required or constrained: no invalid sample, and a note says why;
// a rule in prose only and one that does not type-check are refused.
func TestRuleScaffold_NothingToBreakAndRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	writeObject(t, dir, "note.yaml", `name: Note
kind: value_object
fields:
  - name: text
    type: string
rules:
  - id: R-091
    expression: has(self.text)
  - id: R-092
    message: Notes are polite.
  - id: R-093
    expression: text > 1
`)
	d := dirDeps(t, dir)
	res, err := RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-091"})
	require.NoError(t, err)
	assert.Nil(t, res.Data.Invalid)
	assert.Equal(t, []string{"nothing in Note is required or constrained, so there is no invalid sample"}, res.Data.Notes)

	_, err = RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-092"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-093"})
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	assert.Equal(t, model.CodeRuleTypeError, contract.ProblemsOf(err)[0].Code)
}

// Taken names get a number.
func TestRuleScaffold_NamesAreUnused(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{"valid sample": true, "valid sample 2": true}
	assert.Equal(t, "valid sample 3", unusedName("valid sample", taken))
	assert.Equal(t, "x", unusedName("x", taken))
}

// rule report runs each rule's cases as data; a budget that has run out
// reports the cases not run as unchecked, never as failed.
func TestRuleReport_BudgetIsNoVerdict(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, copyTree(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := RuleTest().Run(ctx, d, RuleTestIn{Report: true})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Data.Failed)
	assert.Equal(t, 4, res.Data.NotRun)
	require.Len(t, res.Problems, 1)
	assert.Equal(t, model.CodeRuleNotRun, res.Problems[0].Code)
	assert.Contains(t, res.Problems[0].Message, "the run was cancelled")

	res, err = RuleTest().Run(context.Background(), d, RuleTestIn{Object: "Ordering.Order", Report: true})
	require.NoError(t, err)
	assert.Equal(t, 4, res.Data.Passed)
	assert.Len(t, res.Data.Rules, 2)
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// An object whose sample would hold more values than a payload may is
// refused at once, not built.
func TestRuleScaffold_TooManyValues(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	var b strings.Builder
	b.WriteString("name: Wide\nkind: value_object\nfields:\n")
	for i := range model.MaxPayloadItems + 10 {
		fmt.Fprintf(&b, "  - name: f%d\n    type: string\n", i)
	}
	b.WriteString("rules:\n  - id: R-094\n    expression: size(f0) > 0\n")
	writeObject(t, dir, "wide.yaml", b.String())
	_, err := RuleScaffold().Run(context.Background(), dirDeps(t, dir), RuleScaffoldIn{Rule: "R-094"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
}

// Every type and format that can hold a value gets a valid sample that
// object check accepts and a violation it refuses, whatever the pair (a
// uuid with format uri-reference gets a UUID, not a URI), and an identity
// field's sample is valid in its format too.
func TestRuleScaffold_FormatSamplesPassAndFail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	type pair struct{ typ, format string }
	var pairs []pair
	for _, d := range model.FormatDefs() {
		pairs = append(pairs, pair{"string", d.Name}, pair{"text", d.Name})
	}
	pairs = append(pairs, pair{"uuid", ""}, pair{"uri", ""}, pair{"email", ""},
		pair{"uuid", "uuid"}, pair{"uri", "uri"}, pair{"email", "email"},
		pair{"uuid", "hostname"}, pair{"uuid", "uri-reference"}, pair{"uri", "uri-reference"})
	dir := copyTree(t)
	for i, pr := range pairs {
		for _, identity := range []bool{false, true} {
			name := fmt.Sprintf("Fmt%d%v", i, identity)
			yaml := "name: " + name + "\nkind: aggregate\nfields:\n  - name: v\n    type: " + pr.typ + "\n"
			if pr.format != "" {
				yaml += "    format: " + pr.format + "\n"
			}
			if identity {
				yaml += "    identity: true\n"
			}
			yaml += "rules:\n  - id: R-9" + fmt.Sprintf("%02d", 2*i+btoi(identity)) + "\n    expression: 'true'\n"
			writeObject(t, dir, strings.ToLower(name)+".yaml", yaml)
		}
	}
	d := dirDeps(t, dir)
	for i, pr := range pairs {
		for _, identity := range []bool{false, true} {
			label := fmt.Sprintf("%s/%s identity=%v", pr.typ, pr.format, identity)
			name := fmt.Sprintf("Fmt%d%v", i, identity)
			res, err := RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-9" + fmt.Sprintf("%02d", 2*i+btoi(identity))})
			require.NoError(t, err, label)
			check := func(payload map[string]any) []model.InstanceIssue {
				r, err := ObjectCheck().Run(ctx, d, ObjectCheckIn{Object: "Ordering." + name, Payload: toJSON(t, payload), Report: true})
				require.NoError(t, err, label)
				return r.Data.Fields
			}
			assert.Empty(t, check(res.Data.Valid.Payload), "%s: valid %v", label, res.Data.Valid.Payload)
			if res.Data.Invalid != nil {
				assert.NotEmpty(t, check(res.Data.Invalid.Payload), "%s: invalid %v", label, res.Data.Invalid.Payload)
			} else {
				assert.True(t, pr.format == "" && pr.typ == "string" || pr.format == "iri", label)
			}
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
