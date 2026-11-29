package gen

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

func evalFiles(out *Output) map[string][]byte {
	m := map[string][]byte{}
	for _, f := range out.Files {
		if f.Target == TargetEval {
			m[f.Path] = f.Data
		}
	}
	return m
}

// The checkout example's bundle, bundle.go and test are goldens (the
// example keeps the target off); the runtime's files are its own source
// with the package clause replaced. Every line is traced.
func TestEval_CheckoutGolden(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	p := loadExample(t)
	evalOn(p, nil)
	out := generate(t, p, nil)
	files := evalFiles(out)
	for _, name := range []string{"bundle.json", "go/bundle.go", "go/eval_test.go", "ts/index.ts", "ts/eval.test.ts"} {
		data, ok := files["gen/eval/"+name]
		require.True(t, ok, name)
		goldentest.File(t, filepath.Join("testdata", "eval", "checkout", strings.ReplaceAll(name, "/", "_")+".golden"), string(data), "go test ./internal/gen -update")
	}
	n := 0
	for _, rf := range evalRuntimeFiles() {
		data := files["gen/eval/go/"+rf.name]
		require.NotNil(t, data, rf.name)
		head, body, ok := strings.Cut(string(data), "\n\n")
		require.True(t, ok)
		assert.Contains(t, head, "DO NOT EDIT.")
		assert.Equal(t, evalRename(rf.src, "domaineval"), body, rf.name)
		assert.Contains(t, "\n"+body, "\npackage domaineval\n")
		assert.NotContains(t, body, "package evalrt")
		n++
	}
	assert.Equal(t, 15, n, "eval, document, expr, comp, ext, regex, sort, machine, flow, value, payload, object, decimal, decops, time")
	assert.Equal(t, files["gen/eval/bundle.json"], files["gen/eval/go/bundle.json"], "one document for every language")
	m := 0
	for _, rf := range evalTSRuntimeFiles() {
		data := files["gen/eval/ts/runtime/"+rf.name]
		if slices.Contains([]string{"strconv.ts", "strings.ts", "math.ts", "lists.ts"}, rf.name) {
			assert.Nil(t, data, "checkout converts no string to a double and calls no extension: no such part (%s)", rf.name)
			continue
		}
		require.NotNil(t, data, rf.name)
		head, body, ok := strings.Cut(string(data), "\n\n")
		require.True(t, ok)
		assert.Contains(t, head, "DO NOT EDIT.")
		assert.Equal(t, rf.src, body, rf.name)
		m++
	}
	assert.Equal(t, 16, m, "regex (the formats use matches), brand, decimal, document, expr, json, object, parts, payload, standard, text, value; the parts time, decimal (decfield), machine and flow")
	assert.Equal(t, string(files["gen/eval/bundle.json"]), evalTSBundleText(t, files["gen/eval/ts/bundle.ts"]), "bundle.ts exports bundle.json's text")
	assert.Len(t, files, 3+n+1+3+m, "bundle.json, go/bundle.json, the Go runtime, bundle.go, eval_test.go, bundle.ts, index.ts, the TS runtime, eval.test.ts")
	for _, f := range out.Files {
		if f.Target != TargetEval {
			continue
		}
		for i := range f.Lines() {
			_, src, ok := f.Line(i + 1)
			require.True(t, ok)
			require.NotNil(t, src, "%s:%d", f.Path, i+1)
		}
	}
}

// Generating twice gives the same bytes.
func TestEval_Deterministic(t *testing.T) {
	t.Parallel()
	for _, fx := range evalFixtures(t) {
		evalOn(fx.p, nil)
		a, b := evalFiles(generate(t, fx.p, nil)), evalFiles(generate(t, fx.p, nil))
		require.NotEmpty(t, a)
		assert.Equal(t, a, b, fx.name)
	}
}

// What the fixture refuses is exactly its refusals: the rules R-150 to
// R-155, each one warning.
func TestEval_FixtureUnsupportedIsExact(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	out := generate(t, p, nil)
	var got []string
	for _, f := range out.Findings {
		if f.Code == CodeEvalUnsupported {
			assert.Equal(t, contract.SeverityWarning, f.Severity)
			got = append(got, f.Message)
		}
	}
	want := []string{
		"rule R-150 is not supported by the evaluator (map or filter over a range that is not a list (its order is not defined)): it evaluates as unsupported",
		`rule R-151 is not supported by the evaluator (a timestamp getter with the zone name "America/Chicago" (its answer depends on the host's tz database or zone)): it evaluates as unsupported`,
		"rule R-152 is not supported by the evaluator (a timestamp getter whose zone is not a string literal): it evaluates as unsupported",
		`rule R-153 is not supported by the evaluator (a timestamp getter with the zone name "Local" (its answer depends on the host's tz database or zone)): it evaluates as unsupported`,
		"rule R-154 is not supported by the evaluator (matches with a pattern that is not a literal): it evaluates as unsupported",
		`rule R-155 is not supported by the evaluator (a timestamp getter with the zone name "Z" (its answer depends on the host's tz database or zone)): it evaluates as unsupported`,
	}
	assert.Equal(t, want, got)

	// strict: each an error, and nothing written.
	evalOn(p, map[string]string{"strict": "true"})
	out = generate(t, p, nil)
	assert.Empty(t, evalFiles(out))
	errs := 0
	for _, f := range out.Findings {
		if f.Code == CodeEvalUnsupported {
			assert.Equal(t, contract.SeverityError, f.Severity)
			errs++
		}
	}
	assert.Equal(t, len(want), errs)
}

// evalOverloadsIn collects the overload IDs and special functions a
// bundle's expressions call.
func evalOverloadsIn(t *testing.T, data []byte) map[string]bool {
	t.Helper()
	used := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if x["k"] == "call" {
				if ovs, ok := x["ov"].([]any); ok {
					for _, o := range ovs {
						s, _ := o.(string)
						used[s] = true
					}
				} else {
					fn, _ := x["fn"].(string)
					used[fn] = true
				}
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	var doc any
	require.NoError(t, json.Unmarshal(data, &doc))
	walk(doc)
	return used
}

// The fixture calls every overload the runtime's table has and every
// special function, so each is compared with CEL (and nothing else is
// called).
func TestEval_FixtureCoversTheOverloadTable(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	used := evalOverloadsIn(t, evalFiles(generate(t, p, nil))["gen/eval/bundle.json"])
	var missing []string
	for _, id := range append(evalrt.Overloads(), evalrt.Special()...) {
		if !used[id] && id != "@not_strictly_false" { // only in a comprehension's loop condition
			missing = append(missing, id)
		}
		delete(used, id)
	}
	assert.Empty(t, missing, "overloads the fixture does not call")
	assert.Empty(t, used, "calls the table does not have")
}

// The emitted Go package builds and its test passes, in a module of its
// own: standard library only, no network.
func TestEval_EmittedPackageBuildsAndPasses(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds a module")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	log := evalGoTest(t, gobin, evalFixtureProject(t), "fixtureeval")
	assert.Contains(t, log, "--- PASS: TestRuleCases")
	assert.Equal(t, 6, strings.Count(log, "--- SKIP:"), "the cases of R-150 to R-155 (and none else) are unsupported: %s", log)
	assert.Positive(t, strings.Count(log, "--- PASS: TestRuleCases/"))
	assert.NotContains(t, log, "--- FAIL")
	// The machine examples replay, the shared-field object's and the one
	// whose guard the evaluator refuses (Account on Odd) skipped.
	log = evalGoTest(t, gobin, evalMachinesFixture(t), "machineeval")
	assert.Contains(t, log, "--- PASS: TestMachineExamples")
	assert.GreaterOrEqual(t, strings.Count(log, "--- PASS: TestMachineExamples/"), 10, log)
	assert.Equal(t, 3, strings.Count(log, "--- SKIP: TestMachineExamples/"), "the Shared object's two and Odd's: %s", log)
	assert.Contains(t, log, "--- SKIP: TestMachineExamples/16_lifecycle_Odd")
	assert.NotContains(t, log, "--- FAIL")
}

// evalGoTest writes p's Go package into a module of its own and runs its
// tests: their log.
func evalGoTest(t *testing.T, gobin string, p *model.Project, pkg string) string {
	t.Helper()
	evalOn(p, map[string]string{"go_package": pkg})
	dir := t.TempDir()
	for path, data := range evalFiles(generate(t, p, nil)) {
		rel, ok := strings.CutPrefix(path, "gen/eval/go/")
		if !ok {
			continue
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, rel), data, 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/"+pkg+"\n\ngo 1.24\n"), 0o644))
	cmd := exec.Command(gobin, "test", "-count=1", "-v", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	require.NoError(t, cmd.Run(), buf.String())
	return buf.String()
}

// A Dir target with subdirectories: a file it stops writing (tests off)
// is removed, not left stale; a manifest of its entries reads back.
func TestEval_ManifestSubdirectories(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	fsys := modeltest.NewMemFS(map[string]string{})
	out := generate(t, p, nil)
	pl, err := PlanRun(fsys, p, out, []string{TargetEval})
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	m := ReadManifest(fsys)
	require.NotNil(t, m, "the manifest reads back, subdirectory entries included")
	assert.True(t, slices.ContainsFunc(m.Files, func(e ManifestEntry) bool { return e.Path == "gen/eval/go/eval_test.go" }))

	evalOn(p, map[string]string{"tests": "false"})
	out = generate(t, p, nil)
	pl, err = PlanRun(fsys, p, out, []string{TargetEval})
	require.NoError(t, err)
	status := map[string]string{}
	for _, f := range pl.Files {
		status[f.Path] = f.Status
	}
	assert.Equal(t, StatusRemoved, status["gen/eval/go/eval_test.go"])
	assert.Equal(t, StatusUnchanged, status["gen/eval/go/bundle.go"])

	// Only ts: the bundle and the TypeScript module, no Go.
	evalOn(p, map[string]string{"languages": "ts"})
	files := evalFiles(generate(t, p, nil))
	for k := range files {
		assert.True(t, k == "gen/eval/bundle.json" || strings.HasPrefix(k, "gen/eval/ts/"), k)
	}
	core := len(evalTSRuntimeFiles()) - len(evalTSParts)
	partsWritten := 0
	for _, pt := range evalTSParts {
		if _, ok := files["gen/eval/ts/runtime/"+pt.file]; ok {
			partsWritten++
		}
	}
	assert.Len(t, files, 1+3+core+partsWritten, "bundle.json, bundle.ts, index.ts, eval.test.ts, the core and the parts the bundle uses")
	// tests false: no eval.test.ts.
	evalOn(p, map[string]string{"languages": "ts", "tests": "false"})
	files = evalFiles(generate(t, p, nil))
	assert.NotContains(t, files, "gen/eval/ts/eval.test.ts")
	assert.Contains(t, files, "gen/eval/ts/index.ts")
}

// Settings are checked: languages, go_package, the booleans, and an
// output too long for its subdirectories.
func TestEval_Settings(t *testing.T) {
	t.Parallel()
	bad := []map[string]string{
		{"languages": "rust"}, {"languages": "go,go"}, {"languages": ""}, {"go_package": "9x"}, {"go_package": "func"},
		{"go_package": "_"}, {"go_package": "é"}, {"go_package": "main"}, {"tests": "yes"}, {"strict": "1"},
	}
	for _, s := range bad {
		p := evalFixtureProject(t)
		evalOn(p, s)
		_, err := Resolve(p, nil)
		assert.Error(t, err, "%v", s)
	}
	tg := TargetNamed(TargetEval)
	require.NotNil(t, tg)
	assert.NotEmpty(t, tg.Check(OutputKey, strings.Repeat("a", MaxPath-MaxSegment-5)))
	assert.Empty(t, tg.Check(OutputKey, "gen/x"))
	assert.Empty(t, tg.Check("languages", "go, ts"))
	assert.True(t, tg.Off)
}

// A model with a field named self: its rules are refused (the field
// shadows the variable), its constraints still lower.
func TestEval_SelfFieldIsRefused(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: S
    objects:
      - name: O
        kind: aggregate
        fields:
          - {name: self, type: integer, min: 0}
        rules:
          - {id: R-1, expression: "self > 0"}
`)
	ev, out := evalBundle(t, p)
	res, err := ev.TestRule("R-1", map[string]any{"self": 1})
	require.NoError(t, err)
	assert.Equal(t, evalrt.ResultUnsupported, res.Result)
	got, err := ev.CheckObject("S.O", map[string]any{"self": -1})
	require.NoError(t, err)
	assert.Equal(t, []evalrt.FieldIssue{{Path: "self", Kind: "min", Constraint: "min", Message: "self: it breaks its min constraint"}}, got.Fields)
	assert.True(t, slices.ContainsFunc(out.Findings, func(f contract.Problem) bool {
		return f.Code == CodeEvalUnsupported && strings.Contains(f.Message, "named self")
	}))
	_ = model.VarSelf
}

// evalTSBundleText is the text bundle.ts exports: its string literals,
// joined (each a JSON string, as it is written).
func evalTSBundleText(t *testing.T, data []byte) string {
	t.Helper()
	var sb strings.Builder
	n := 0
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, `"`) {
			continue
		}
		var s string
		require.NoError(t, json.Unmarshal([]byte(strings.TrimSuffix(l, ",")), &s), l)
		sb.WriteString(s)
		n++
	}
	require.Positive(t, n)
	return sb.String()
}

// The TypeScript runtime's optional parts are written only when the
// bundle uses them, and no file but index.ts imports one (a part's code
// never reaches a module without it).
func TestEvalTS_PartsByUse(t *testing.T) {
	t.Parallel()
	parts := func(yaml string) []string {
		p := projectFrom(t, yaml)
		evalOn(p, map[string]string{"languages": "ts"})
		var out []string
		for path := range evalFiles(generate(t, p, nil)) {
			if name, ok := strings.CutPrefix(path, "gen/eval/ts/runtime/"); ok && evalTSPartFile(name) {
				out = append(out, evalTSPartName(name))
			}
		}
		slices.Sort(out)
		return out
	}
	object := func(fields, rules string) string {
		return "contexts:\n  - name: C\n    objects:\n      - name: O\n        kind: aggregate\n        fields: [" + fields + "]\n        rules: [" + rules + "]\n"
	}
	for _, tc := range []struct {
		name, yaml string
		want       []string
	}{
		{"rules only", object("{name: q, type: integer}, {name: s, type: string}", `{id: R-1, expression: "q > 0 && s.startsWith('a')"}`), nil},
		{"a number", object("{name: n, type: number}", `{id: R-1, expression: "n > 1.5"}`), nil},
		{"a datetime", object("{name: at, type: datetime}", ""), []string{"time"}},
		{"a date in a list", object("{name: at, type: list date}", ""), []string{"time"}},
		{"a duration enum", object("{name: d, type: duration, enum: [1h]}", ""), []string{"time"}},
		{"a decimal", object("{name: d, type: decimal}", ""), []string{"decimal"}},
		{"string to double", object("{name: s, type: string}", `{id: R-1, expression: "double(s) > 1.0"}`), []string{"float"}},
		{"in a constraint", object("{name: s, type: string, max_length: 3}", ""), nil},
		{"a machine", object("{name: st, type: string}", "") + "        machines: [{name: m, field: st, states: [{name: A, initial: true}]}]\n", []string{"machine"}},
		{"a machine's guard", object("{name: st, type: string}, {name: s, type: string}", "") +
			"        machines: [{name: m, field: st, states: [{name: A, initial: true}], transitions: [{from: A, to: A, event: E, guard: \"double(s) > 1.0\"}]}]\n      - {name: E, kind: event}\n",
			[]string{"float", "machine"}},
		{"a flow", object("{name: st, type: string}", "") + "    flows: [{name: F, steps: [{command: Go}]}]\n", []string{"flow", "machine"}},
		{"every part", object("{name: at, type: datetime}, {name: d, type: decimal}, {name: s, type: string}", `{id: R-1, expression: "double(s) > 1.0"}`),
			[]string{"decimal", "float", "time"}},
	} {
		assert.Equal(t, tc.want, parts(tc.yaml), tc.name)
	}
	imports := regexp.MustCompile(`(?m)^(?:import|export)\s+(type\s+)?[^;]*?from\s+"\./([a-z]+\.ts)"`)
	n := 0
	for _, rf := range evalTSRuntimeFiles() {
		for _, m := range imports.FindAllStringSubmatch(rf.src, -1) {
			n++
			if m[1] == "" && evalTSPartFile(m[2]) && !slices.Contains(evalTSPartNeeds[evalTSPartName(rf.name)], evalTSPartName(m[2])) {
				t.Errorf("%s imports the part %s: a module without it would not load", rf.name, m[2])
			}
		}
	}
	assert.Greater(t, n, 30, "the imports were found")
	// standard.ts (the Standard Schema validators) is index.ts's alone:
	// no other runtime file imports it.
	for _, rf := range evalTSRuntimeFiles() {
		for _, m := range imports.FindAllStringSubmatch(rf.src, -1) {
			assert.NotEqual(t, "standard.ts", m[2], "%s imports standard.ts", rf.name)
		}
	}
	p := projectFrom(t, object("{name: q, type: integer}", ""))
	evalOn(p, map[string]string{"languages": "ts"})
	files := evalFiles(generate(t, p, nil))
	assert.Contains(t, string(files["gen/eval/ts/index.ts"]), `from "./runtime/standard.ts";`)
	assert.NotNil(t, files["gen/eval/ts/runtime/standard.ts"])
	assert.Nil(t, files["gen/eval/ts/schemas.json"], "no JSON Schema unless json_schema: true")
}
