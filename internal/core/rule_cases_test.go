package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// ruleTests are rule id's cases as stored.
func ruleTests(t *testing.T, d Deps, id string) []*model.RuleTest {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	_, _, r := model.RuleWithID(p, id)
	require.NotNil(t, r, id)
	return r.Tests
}

// A case may not be named by a number (it would read as a position):
// add and edit refuse one; validate warns of one written by hand, which
// still loads and is still found by its name first.
func TestRuleCase_NumberNamesAreRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	for _, name := range []string{"3", " 12 ", "007"} {
		_, err := RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Expect: "pass", Name: name})
		require.Error(t, err, name)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
		assert.Equal(t, model.CodeInvalidName, contract.ProblemsOf(err)[0].Code)
	}
	_, err := RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "1", Name: strPtr("2")})
	assert.Equal(t, model.CodeInvalidName, contract.ProblemsOf(err)[0].Code)
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Case: []string{`{"name": "4", "expect": "pass"}`}})
	assert.Equal(t, model.CodeInvalidName, contract.ProblemsOf(err)[0].Code)
	// A name with a sign or a letter is a name.
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Expect: "pass", Name: "+1", Payload: `{"lines": []}`})
	require.NoError(t, err)
	_, err = RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "+1", Expect: strPtr("fail")})
	require.NoError(t, err)
	assert.Equal(t, "fail", ruleTests(t, d, "R-002")[2].Expect, "+1 is the name, not the first case")

	// A number written by hand: a warning with the rename, and the name
	// wins over the position.
	path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "name: mixed currencies", "name: '1'", 1)), 0o644))
	res, err := Validate().Run(ctx, d, ValidateIn{})
	probs := res.Problems
	if err != nil {
		probs = contract.ProblemsOf(err) // +1 now fails: an error
	}
	var warn *contract.Problem
	for i, p := range probs {
		if p.Code == model.CodeInvalidName {
			warn = &probs[i]
		}
	}
	require.NotNil(t, warn)
	assert.Equal(t, contract.SeverityWarning, warn.Severity)
	assert.Contains(t, warn.Message, `case 2 of R-002 is named "1"`)
	assert.Contains(t, warn.Hint, "domainforge rule case edit R-002 1 --name 'case 1'")
	_, err = RuleCaseEdit().Run(ctx, d, RuleCaseEditIn{Rule: "R-002", Case: "1", Name: strPtr("case 1")})
	require.NoError(t, err)
	tests := ruleTests(t, d, "R-002")
	assert.Equal(t, "one currency", tests[0].Name, "case 1 by position is untouched")
	assert.Equal(t, "case 1", tests[1].Name)
}

// --case adds several cases in one write, all or none.
func TestRuleCaseAdd_Several(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, copyTree(t))
	before := len(ruleTests(t, d, "R-002"))
	res, err := RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Case: []string{
		`{"name": "a", "expect": "pass", "payload": {"lines": []}}`,
		`{"name": "b", "expect": "fail", "payload": {"lines": [{"price": {"currency": "USD"}}], "total": {"currency": "EUR"}}}`,
	}})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	tests := ruleTests(t, d, "R-002")
	require.Len(t, tests, before+2)
	assert.Equal(t, "b", tests[before+1].Name)
	assert.Equal(t, "fail", tests[before+1].Expect)

	// One bad case refuses them all: nothing is written.
	for _, bad := range [][]string{
		{`{"name": "c", "expect": "pass"}`, `{"name": "a", "expect": "pass"}`}, // a exists
		{`{"name": "c", "expect": "pass"}`, `{"name": "d", "expect": "maybe"}`},
		{`{"name": "c", "expect": "pass"}`, `[1]`},
		{`{"name": "c", "expect": "pass", "extra": 1}`},
		{`{"name": "c", "expect": "pass", "payload": [1]}`},
	} {
		_, err := RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Case: bad})
		require.Error(t, err, bad)
		assert.Len(t, ruleTests(t, d, "R-002"), before+2, "nothing was written: %v", bad)
	}
	// Not with payload, expect or name; capped in count and size.
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Expect: "pass", Case: []string{`{"expect": "pass"}`}})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	many := make([]string, maxCasesAdded+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"name": "n%d", "expect": "pass"}`, i)
	}
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Case: many})
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002", Case: []string{`{"expect": "pass", "payload": {"x": "` + strings.Repeat("y", 4*model.MaxPayloadBytes) + `"}}`}})
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
	// Without case, expect is still needed.
	_, err = RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-002"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// rule unlink removes a link to a requirement that no longer exists, as
// written, without resolving it.
func TestRuleUnlink_DanglingLink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, copyTree(t))
	_, err := RuleEdit().Run(ctx, d, RuleEditIn{Rule: "R-002", Requirement: &[]string{"REQ-001", "REQ-077"}})
	require.NoError(t, err)
	res, err := RuleUnlink().Run(ctx, d, RuleLinkIn{Rule: "R-002", ID: "req-077"})
	require.NoError(t, err)
	require.Len(t, res.Data.AlsoRefs, 1)
	assert.Equal(t, "requirement REQ-077", res.Data.AlsoRefs[0].Label)
	assert.Equal(t, RelUnlinked, res.Data.AlsoRefs[0].Relation)
	p, _, err := loadProject(d)
	require.NoError(t, err)
	_, _, r := model.RuleWithID(p, "R-002")
	assert.Equal(t, []string{"REQ-001"}, r.Requirements)
	// Not linked and not a requirement: not found.
	_, err = RuleUnlink().Run(ctx, d, RuleLinkIn{Rule: "R-002", ID: "REQ-077"})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

// rule test takes a rule or one of object and context, and no report
// with a payload.
func TestRuleTest_OneFilter(t *testing.T) {
	t.Parallel()
	d := dirDeps(t, copyTree(t))
	for _, in := range []RuleTestIn{
		{Rule: "R-001", Object: "Ordering.Order"},
		{Rule: "R-001", Context: "Ordering", Report: true},
		{Object: "Ordering.Order", Context: "Ordering"},
		{Rule: "R-001", Payload: "{}", Report: true},
	} {
		_, err := RuleTest().Run(context.Background(), d, in)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", in)
	}
}

// Bounds bomb: integer and number fields with every pairing of extreme
// bounds (huge, not finite, crossed). The sample always marshals, its
// integers stay within ±2^53, values satisfy bounds that can be
// satisfied, and each violation really is outside its bound.
func TestRuleScaffold_BoundsBomb(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	bounds := []string{"", "0", "1", "-1", "0.5", "1e30", "-1e30", "1e308", "-1e308", "9007199254740992", "9007199254740993"}
	var b strings.Builder
	b.WriteString("name: Bomb\nkind: value_object\nfields:\n")
	b.WriteString("  - name: pick\n    type: integer\n    required: true\n    enum: [7, 9]\n")
	b.WriteString("  - name: words\n    type: integer\n    enum: [low, high]\n")
	b.WriteString("  - name: long\n    type: string\n    min_length: 5000\n")
	b.WriteString("  - name: crossed\n    type: string\n    min_length: 5\n    max_length: 2\n")
	type fieldAt struct {
		name, prim string
		lo, hi     string
	}
	var fields []fieldAt
	for _, prim := range []string{"integer", "number"} {
		for i, lo := range bounds {
			for j, hi := range bounds {
				name := fmt.Sprintf("%s_%d_%d", prim[:1], i, j)
				fields = append(fields, fieldAt{name, prim, lo, hi})
				fmt.Fprintf(&b, "  - name: %s\n    type: %s\n", name, prim)
				if lo != "" {
					fmt.Fprintf(&b, "    min: %s\n", lo)
				}
				if hi != "" {
					fmt.Fprintf(&b, "    max: %s\n", hi)
				}
			}
		}
	}
	b.WriteString("rules:\n  - id: R-095\n    expression: pick == 7\n")
	writeObject(t, dir, "bomb.yaml", b.String())
	d := dirDeps(t, dir)
	res, err := RuleScaffold().Run(ctx, d, RuleScaffoldIn{Rule: "R-095"})
	require.NoError(t, err)
	out := res.Data
	_, err = json.Marshal(out)
	require.NoError(t, err, "every value is finite")
	require.NoError(t, model.CheckPayload(out.Valid.Payload, "the sample"))
	parse := func(s string) (float64, bool) {
		switch s {
		case "":
			return 0, false
		}
		var v float64
		_, err := fmt.Sscan(s, &v)
		require.NoError(t, err)
		return v, true
	}
	for _, f := range fields {
		v := out.Valid.Payload[f.name]
		lo, hasLo := parse(f.lo)
		hi, hasHi := parse(f.hi)
		var x float64
		if f.prim == "integer" {
			n, ok := v.(int64)
			require.True(t, ok, "%s is %T", f.name, v)
			assert.LessOrEqual(t, math.Abs(float64(n)), float64(scaffoldSafeInt), f.name)
			x = float64(n)
		} else {
			n, ok := v.(float64)
			require.True(t, ok, "%s is %T", f.name, v)
			x = n
		}
		satisfiable := !(hasLo && hasHi && lo > hi)
		if f.prim == "integer" {
			satisfiable = satisfiable && (!hasLo || math.Ceil(lo) <= scaffoldSafeInt) && (!hasHi || math.Floor(hi) >= -scaffoldSafeInt) &&
				(!hasLo || !hasHi || math.Ceil(lo) <= math.Floor(hi))
		}
		if satisfiable {
			assert.True(t, (!hasLo || x >= lo) && (!hasHi || x <= hi), "%s = %v within [%s, %s]", f.name, x, f.lo, f.hi)
		}
	}
	assert.Equal(t, int64(7), out.Valid.Payload["pick"], "an integer enum is honoured")
	assert.Len(t, out.Valid.Payload["long"], scaffoldMaxString)
	notes := strings.Join(out.Notes, "\n")
	assert.Contains(t, notes, "long needs at least 5000 characters: the sample has 4096")
	assert.Contains(t, notes, "crossed: its min_length 5 is greater than its max_length 2")
	assert.Contains(t, notes, "safe integer range")
	require.NotNil(t, out.Invalid)
	assert.Equal(t, "pick is not one of its values", out.Invalid.Violates, "the field the rule reads first")
	assert.Equal(t, model.ResultFail, out.Invalid.Result, "0 is not 7")
	assert.Equal(t, int64(0), out.Invalid.Payload["pick"])
	assert.Contains(t, notes, "words: no value of its enum is a whole number")

	// Each violation is outside its bound, however large the bound.
	for _, f := range fields {
		lo, hasLo := parse(f.lo)
		hi, hasHi := parse(f.hi)
		fl := &model.Field{Name: f.name, Type: f.prim}
		if hasLo {
			fl.Min = &lo
		}
		if hasHi {
			fl.Max = &hi
		}
		for _, v := range primitiveViolations(fl, f.name, f.prim, func(x any) func(map[string]any) map[string]any {
			return func(map[string]any) map[string]any { return map[string]any{"v": x} }
		}) {
			got := v.apply(nil)["v"]
			var x float64
			switch n := got.(type) {
			case int64:
				x = float64(n)
				assert.LessOrEqual(t, math.Abs(x), float64(scaffoldSafeInt), v.what)
			case float64:
				x = n
				assert.False(t, math.IsInf(x, 0) || math.IsNaN(x), v.what)
			}
			switch {
			case strings.Contains(v.what, "below its min"):
				assert.Less(t, x, lo, v.what)
			case strings.Contains(v.what, "above its max"):
				assert.Greater(t, x, hi, v.what)
			}
		}
	}
}

// validate warns of enum values that are not values of the field's type.
func TestValidate_EnumValuesOfTheType(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	writeObject(t, dir, "levels.yaml", `name: Levels
kind: value_object
fields:
  - name: level
    type: integer
    enum: ["1", "2", high]
  - name: ratio
    type: number
    enum: ["0.5", "1e3"]
  - name: on
    type: boolean
    enum: ["true", "yes"]
  - name: word
    type: string
    enum: [a, "1"]
  - name: day
    type: date
    enum: ["2024-02-29", "2024-01-01T05:30:00+05:30", "2024-03-01T10:00:00Z"]
  - name: at
    type: datetime
    enum: ["2024-03-01T10:00:00Z", "2024-1-01"]
`)
	res, err := Validate().Run(context.Background(), dirDeps(t, dir), ValidateIn{})
	require.NoError(t, err)
	var msgs []string
	for _, p := range res.Problems {
		if p.Code == model.CodeBadConstraint {
			assert.Equal(t, contract.SeverityWarning, p.Severity)
			msgs = append(msgs, p.Message)
		}
	}
	assert.Equal(t, []string{
		`Levels.level is an integer, but its enum has "high", which is not an integer value`,
		`Levels.on is a boolean, but its enum has "yes", which is not a boolean value`,
		`Levels.day is a date, but its enum has "2024-03-01T10:00:00Z", which is not a date value`,
		`Levels.at is a datetime, but its enum has "2024-1-01", which is not a datetime value`,
	}, msgs)
}

func strPtr(s string) *string { return &s }

// A sample the rule cannot evaluate gets no --expect hint: try one first.
func TestRuleScaffold_NextForAnError(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	writeObject(t, dir, "deep.yaml", `name: Deep
kind: value_object
fields:
  - name: a
    type: integer
rules:
  - id: R-096
    expression: a / (a - 1) > 0
`)
	res, err := RuleScaffold().Run(context.Background(), dirDeps(t, dir), RuleScaffoldIn{Rule: "R-096"})
	require.NoError(t, err)
	require.Equal(t, model.ResultError, res.Data.Valid.Result)
	assert.Equal(t, []string{"domainforge rule test R-096 --payload '{…}'"}, res.Next)
}
