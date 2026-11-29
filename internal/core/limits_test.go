package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Overlong names and patterns, and patterns or formats that are not UTF-8,
// are structural problems a write refuses (exit 1) without touching a
// file: they once exited 70 (the YAML encoder refused invalid UTF-8) or
// allocated hundreds of MiB on their way to a late failure.
func TestEdit_RefusesOverlongAndInvalidText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	long := "A" + strings.Repeat("b", model.MaxNameLen)
	ptr := func(s string) *string { return &s }
	cases := []struct {
		name string
		run  func(d Deps) error
		code string
	}{
		{"object add", func(d Deps) error {
			_, err := ObjectAdd().Run(ctx, d, ObjectAddIn{Object: "Ordering." + long, Kind: model.KindValueObject})
			return err
		}, model.CodeInvalidName},
		{"object rename", func(d Deps) error {
			_, err := ObjectRename().Run(ctx, d, ObjectRenameIn{Object: "Ordering.Money", NewName: long})
			return err
		}, model.CodeInvalidName},
		{"field add", func(d Deps) error {
			_, err := ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: long, Type: "string"})
			return err
		}, model.CodeInvalidName},
		{"pattern not UTF-8", func(d Deps) error {
			_, err := ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: "note", Type: "text", Pattern: "\xff"})
			return err
		}, model.CodeInvalid},
		{"format not UTF-8", func(d Deps) error {
			_, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Customer.email", Format: ptr("\xff")})
			return err
		}, model.CodeInvalid},
		{"field add duplicate enum value", func(d Deps) error {
			_, err := ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: "mood", Type: "decimal", Enum: []string{"1.0", "1.00"}})
			return err
		}, model.CodeInvalid},
		{"field edit duplicate enum value", func(d Deps) error {
			_, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Order.status", Enum: &[]string{"a", "b", "a"}})
			return err
		}, model.CodeInvalid},
		{"apply null enum value", func(d Deps) error {
			_, err := Apply().Run(ctx, d, ApplyIn{Document: `{"contexts":[{"name":"Ordering","objects":[{"name":"Order","fields":[{"name":"status","enum":["a",null]}]}]}]}`})
			return err
		}, model.CodeBadValue},
		{"apply empty enum value", func(d Deps) error {
			_, err := Apply().Run(ctx, d, ApplyIn{Document: `{"contexts":[{"name":"Ordering","objects":[{"name":"Order","fields":[{"name":"status","enum":["a",""]}]}]}]}`})
			return err
		}, model.CodeInvalid},
		{"pattern over 4 KiB", func(d Deps) error {
			_, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Customer.email", Pattern: ptr(strings.Repeat("a", model.MaxPatternLen+1))})
			return err
		}, model.CodeInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := copyTree(t)
			before := dirTree(t, dir)
			err := c.run(storeDeps(t, dir))
			require.Error(t, err)
			assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), "%v", err)
			probs := contract.ProblemsOf(err)
			require.NotEmpty(t, probs)
			assert.True(t, contains(probs, c.code), "%v", probs)
			assert.Equal(t, before, dirTree(t, dir), "nothing is written")
		})
	}
}

// apply refuses the same inside a document, before planning; a 1 MiB name
// is reported in a few KiB, not in copies of itself.
func TestApply_RefusesOverlongNamesAndPatterns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	doc := func(name, pattern string) string {
		return "contexts:\n  - name: Ordering\n    objects:\n      - name: " + name +
			"\n        kind: value_object\n        fields:\n          - name: code\n            type: string\n            pattern: '" + pattern + "'\n"
	}
	cases := []struct {
		name, doc, code string
	}{
		{"name over the limit", doc("A"+strings.Repeat("b", model.MaxNameLen), "^a$"), model.CodeInvalidName},
		{"1 MiB name", doc("A"+strings.Repeat("b", 1<<20), "^a$"), model.CodeInvalidName},
		{"pattern over 4 KiB", doc("Coupon", strings.Repeat("a", model.MaxPatternLen+1)), model.CodeInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := copyTree(t)
			before := dirTree(t, dir)
			_, err := Apply().Run(ctx, storeDeps(t, dir), ApplyIn{Document: c.doc})
			require.Error(t, err)
			assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), "%v", err)
			probs := contract.ProblemsOf(err)
			assert.True(t, contains(probs, c.code), "%v", probs)
			size := 0
			for _, p := range probs {
				size += len(p.Message) + len(p.Location) + len(p.Hint)
			}
			assert.Less(t, size, 64<<10, "the problems do not repeat the name")
			assert.Equal(t, before, dirTree(t, dir), "nothing is written")
		})
	}
	// At the limits, the document applies.
	_, err := Apply().Run(ctx, storeDeps(t, copyTree(t)),
		ApplyIn{Document: doc("A"+strings.Repeat("b", model.MaxNameLen-1), strings.Repeat("a", model.MaxPatternLen))})
	require.NoError(t, err)
}

func contains(ps []contract.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

func dirTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		out[p] = string(data)
		return err
	}))
	return out
}

// agent init lists its files in path order, dry run or not, so the dry run
// shows what the real run does in the same order.
func TestAgentInit_FilesInPathOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, t.TempDir())
	dry, err := AgentInit().Run(ctx, d, AgentInitIn{Skill: true, DryRun: true})
	require.NoError(t, err)
	real, err := AgentInit().Run(ctx, d, AgentInitIn{Skill: true})
	require.NoError(t, err)
	paths := func(fs []FileChange) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Path)
		}
		return out
	}
	want := []string{SkillFile, AgentsFile}
	assert.Equal(t, want, paths(dry.Data.Files))
	assert.Equal(t, want, paths(real.Data.Files))
}

// rule case add takes no payload as {} (optional in the MCP schema too).
func TestRuleCaseAdd_PayloadDefaultsToEmpty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, copyTree(t))
	_, err := RuleCaseAdd().Run(ctx, d, RuleCaseAddIn{Rule: "R-001", Expect: model.ExpectFail, Name: "empty"})
	require.NoError(t, err)
	p, _, err := loadProject(d)
	require.NoError(t, err)
	var got *model.RuleTest
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				for _, tc := range r.Tests {
					if tc.Name == "empty" {
						got = tc
					}
				}
			}
		}
	}
	require.NotNil(t, got)
	assert.Empty(t, got.Payload)
	res, err := AgentDescribe().Run(ctx, Deps{}, AgentDescribeIn{Op: "rule.case.add"})
	require.NoError(t, err)
	require.Len(t, res.Data.Operations, 1)
	schema, err := json.Marshal(res.Data.Operations[0].InputSchema)
	require.NoError(t, err)
	var in struct {
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal(schema, &in))
	// expect is needed unless case gives whole cases: core checks it.
	assert.Equal(t, []string{"rule"}, in.Required)
}

// A project that already holds an empty enum value loads (validate says
// what is wrong), and the edit that removes it goes through.
func TestEdit_RepairsEmptyEnumValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	file := filepath.Join(dir, "contexts/ordering/objects/order.yaml")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(data), "enum: [")
	broken := strings.Replace(string(data), "enum: [", `enum: ["", `, 1)
	require.NoError(t, os.WriteFile(file, []byte(broken), 0o600))
	d := storeDeps(t, dir)
	_, err = ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: "note2", Type: "text"})
	require.Error(t, err, "an unrelated write does not hide the empty value")
	_, err = ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Order.status", Enum: &[]string{"draft", "placed"}})
	require.NoError(t, err)
}
