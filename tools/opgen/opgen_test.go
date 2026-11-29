package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// TestGeneratedFilesAreCurrent fails when someone edits the operation table
// without running `task gen`.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	ops, err := describe(core.Operations())
	require.NoError(t, err)
	for _, o := range outputs() {
		want, err := o.render(ops)
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join("..", "..", o.path))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s is stale: run `task gen`", o.path)
		// The repository's blob cap is 512 KiB (scripts/check-blobs.sh warns
		// at 80 %); fail with the remedy before it does. The catalog is the
		// one near it (65 % in pass 3, about 18 KB more a pass): drop the
		// input_schema descriptions the flags already carry.
		assert.Less(t, len(want), 448<<10, "%s nears the 512 KiB blob cap: shrink it (the catalog: the input_schema descriptions the flags carry)", o.path)
	}
}

func TestGoName(t *testing.T) {
	assert.Equal(t, "SchemaSearch", goName("schema.search"))
	assert.Equal(t, "ObjectFieldAdd", goName("object.field-add"))
	assert.Equal(t, "Version", goName("version"))
}

type unboundIn struct {
	Query string `json:"query" jsonschema:"x"`
}

type badArgIn struct {
	N int `json:"n" arg:"n" jsonschema:"x"`
}

type badFileIn struct {
	N int `json:"n" file:"file" jsonschema:"x"`
}

type yesIn struct {
	Yes bool `json:"yes,omitempty" flag:"yes" jsonschema:"x"`
}

type fileAndFlagIn struct {
	Doc string `json:"doc" file:"file" flag:"doc" jsonschema:"x"`
}

type fileIn struct {
	Doc    string `json:"doc" file:"file" jsonschema:"the document"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"y"`
}

type deprecatedIn struct {
	Check  bool `json:"check,omitempty" flag:"check" jsonschema:"the gate"`
	Strict bool `json:"strict,omitempty" flag:"strict" deprecated:"check" jsonschema:"the old name of check"`
}

type deprecatedNoneIn struct {
	Strict bool `json:"strict,omitempty" flag:"strict" deprecated:"check" jsonschema:"x"`
}

type deprecatedArgIn struct {
	Ref string `json:"ref" arg:"ref" deprecated:"x" jsonschema:"x"`
}

const testPkg = "github.com/SandwichLabs/domainforge/tools/opgen"

func TestDescribe_RejectsInputsTheCLICannotReach(t *testing.T) {
	cases := []struct {
		name string
		d    core.Describer
		want string
	}{
		{"field without arg or flag tag", core.Op[unboundIn, struct{}]{Meta: meta("a.b")}, "needs an arg, flag or file tag"},
		{"non-string positional", core.Op[badArgIn, struct{}]{Meta: meta("a.c")}, "positional arguments must be strings"},
		{"non-string file field", core.Op[badFileIn, struct{}]{Meta: meta("a.e")}, "file fields must be strings"},
		{"file and flag tags", core.Op[fileAndFlagIn, struct{}]{Meta: meta("a.f")}, "more than one of the arg, flag and file tags"},
		{"a Yes input without Destructive", core.Op[yesIn, struct{}]{Meta: meta("a.l")}, "must be marked Destructive"},
		{"read-only and destructive", core.Op[fileIn, struct{}]{Meta: core.Meta{Name: "a.m", Path: []string{"a.m"}, Summary: "s", ReadOnly: true, Destructive: true}},
			"both read-only and destructive"},
		{"a deprecated flag for a flag that is not there", core.Op[deprecatedNoneIn, struct{}]{Meta: meta("a.n")}, "deprecated for --check, which the operation does not have"},
		{"a deprecated positional", core.Op[deprecatedArgIn, struct{}]{Meta: meta("a.o")}, "only a flag can be deprecated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := describeIn([]core.Describer{tc.d}, testPkg)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestDescribe_RejectsInputsOutsideCore(t *testing.T) {
	_, err := describe([]core.Describer{core.Op[unboundIn, struct{}]{Meta: meta("a.d")}})
	assert.ErrorContains(t, err, "declared in internal/core")
}

func TestDescribe_RejectsDuplicates(t *testing.T) {
	a := core.Op[core.VersionIn, struct{}]{Meta: meta("dup")}
	_, err := describe([]core.Describer{a, a})
	assert.ErrorContains(t, err, "duplicate")
}

func meta(name string) core.Meta {
	return core.Meta{Name: name, Path: []string{name}, Summary: "s"}
}

// A file:"name" field is a CLI flag taking a path; the generated command
// reads the file into the field before running the operation.
func TestDescribe_FileField(t *testing.T) {
	ops, err := describeIn([]core.Describer{core.Op[fileIn, struct{}]{Meta: meta("a.g")}}, testPkg)
	require.NoError(t, err)
	require.Len(t, ops[0].Flags, 2)
	f := ops[0].Flags[0]
	assert.True(t, f.File)
	assert.Equal(t, "file", f.Name)
	assert.Equal(t, "read the document from this file (- for stdin)", f.Usage)

	ops[0].InType = "core.X"
	src, err := renderCLI(ops)
	require.NoError(t, err)
	assert.Contains(t, string(src), `var pathDoc string`)
	assert.Contains(t, string(src), `if err := readFileFlag(cmd, a, "file", pathDoc, &in.Doc); err != nil {`)
	assert.Contains(t, string(src), `cmd.Flags().StringVarP(&pathDoc, "file", "f", "", "read the document from this file (- for stdin)")`)
	assert.Contains(t, string(src), `cmd.Flags().BoolVar(&in.DryRun, "dry-run", false, "y")`)
}

type ptrIn struct {
	Ref   string    `json:"ref" arg:"ref" jsonschema:"r"`
	Desc  *string   `json:"desc,omitempty" flag:"desc" jsonschema:"d"`
	On    *bool     `json:"on,omitempty" flag:"on" jsonschema:"o"`
	Enum  *[]string `json:"enum,omitempty" flag:"enum" split:"," jsonschema:"e"`
	Words []string  `json:"words,omitempty" flag:"word" jsonschema:"w"`
}

type badPtrIn struct {
	N *int `json:"n,omitempty" flag:"n" jsonschema:"x"`
}

type requiredPtrIn struct {
	S *string `json:"s" flag:"s" jsonschema:"x"`
}

type badSplitIn struct {
	S string `json:"s,omitempty" flag:"s" split:"," jsonschema:"x"`
}

// Pointer fields are set only when their flag is given, so an explicit
// empty value is distinguishable from no flag; []string flags repeat
// without splitting unless tagged split:",".
func TestDescribe_PointerAndListFields(t *testing.T) {
	ops, err := describeIn([]core.Describer{core.Op[ptrIn, struct{}]{Meta: meta("a.h")}}, testPkg)
	require.NoError(t, err)
	ops[0].InType = "core.X"
	src, err := renderCLI(ops)
	require.NoError(t, err)
	for _, want := range []string{
		`var flagDesc string`,
		`if cmd.Flags().Changed("desc") {`,
		`in.Desc = &flagDesc`,
		`cmd.Flags().BoolVar(&flagOn, "on", false, "o")`,
		`cmd.Flags().StringSliceVar(&flagEnum, "enum", nil, "e (comma-separated)")`,
		`cmd.Flags().StringArrayVar(&in.Words, "word", nil, "w (repeat the flag)")`,
	} {
		assert.Contains(t, string(src), want)
	}

	_, err = describeIn([]core.Describer{core.Op[badPtrIn, struct{}]{Meta: meta("a.i")}}, testPkg)
	assert.ErrorContains(t, err, "pointer fields must be")
	_, err = describeIn([]core.Describer{core.Op[requiredPtrIn, struct{}]{Meta: meta("a.k")}}, testPkg)
	assert.ErrorContains(t, err, "omitempty")
	_, err = describeIn([]core.Describer{core.Op[badSplitIn, struct{}]{Meta: meta("a.j")}}, testPkg)
	assert.ErrorContains(t, err, "only []string fields can be split")
}

type optArgIn struct {
	Ref string `json:"ref" arg:"ref" jsonschema:"r"`
	Dir string `json:"dir,omitempty" arg:"dir" jsonschema:"d"`
}

type optBeforeReqIn struct {
	Dir string `json:"dir,omitempty" arg:"dir" jsonschema:"d"`
	Ref string `json:"ref" arg:"ref" jsonschema:"r"`
}

// A positional argument with json omitempty is optional: [name] in usage,
// a range of arguments, and bound only when given; it cannot come before
// a required one.
func TestDescribe_OptionalPositionals(t *testing.T) {
	ops, err := describeIn([]core.Describer{core.Op[optArgIn, struct{}]{Meta: meta("a.o")}}, testPkg)
	require.NoError(t, err)
	require.Len(t, ops[0].Args, 2)
	assert.True(t, ops[0].Args[1].Optional)
	src, err := renderCLI(ops)
	require.NoError(t, err)
	for _, want := range []string{`Use:         "a.o <ref> [dir]"`, `cobra.RangeArgs(1, 2)`, "if len(args) > 1 {\n\t\t\t\t\tin.Dir = args[1]"} {
		assert.Contains(t, string(src), want)
	}
	form, err := renderCLIForm(ops)
	require.NoError(t, err)
	assert.Contains(t, string(form), "b.optArg(in.Dir)")

	_, err = describeIn([]core.Describer{core.Op[optBeforeReqIn, struct{}]{Meta: meta("a.p")}}, testPkg)
	assert.ErrorContains(t, err, "cannot follow an optional one")
}

func TestCheckGroups_GroupWithoutSummaryFails(t *testing.T) {
	ops := []op{{Meta: core.Meta{Name: "widget.add", Path: []string{"widget", "add"}}}}
	err := checkGroups(ops, map[string]string{"schema": "Search schema.org"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"widget"`)
	require.NoError(t, checkGroups(ops, map[string]string{"widget": "Add widgets"}))
	require.NoError(t, checkGroups([]op{{Meta: core.Meta{Name: "version", Path: []string{"version"}}}}, nil))
}

// A deprecated:"new" flag is an old name kept as an alias: bound to its own
// field (core treats both alike), hidden from help, and marked in the
// catalog.
func TestDescribe_DeprecatedFlag(t *testing.T) {
	ops, err := describeIn([]core.Describer{core.Op[deprecatedIn, struct{}]{Meta: meta("a.p")}}, testPkg)
	require.NoError(t, err)
	require.Len(t, ops[0].Flags, 2)
	assert.Empty(t, ops[0].Flags[0].Deprecated)
	assert.Equal(t, "check", ops[0].Flags[1].Deprecated)

	ops[0].InType = "core.X"
	src, err := renderCLI(ops)
	require.NoError(t, err)
	assert.Contains(t, string(src), `cmd.Flags().BoolVar(&in.Strict, "strict", false, "the old name of check")`)
	assert.Contains(t, string(src), `_ = cmd.Flags().MarkHidden("strict") // the old name of --check`)
	assert.NotContains(t, string(src), `MarkHidden("check")`)
}
