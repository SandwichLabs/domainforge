package gen

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	assert.Equal(t, 8, n, "eval, document, expr, machine, value, payload, object, decimal")
	assert.Equal(t, files["gen/eval/bundle.json"], files["gen/eval/go/bundle.json"], "one document for every language")
	m := 0
	for _, rf := range evalTSRuntimeFiles() {
		data := files["gen/eval/ts/runtime/"+rf.name]
		require.NotNil(t, data, rf.name)
		head, body, ok := strings.Cut(string(data), "\n\n")
		require.True(t, ok)
		assert.Contains(t, head, "DO NOT EDIT.")
		assert.Equal(t, rf.src, body, rf.name)
		m++
	}
	assert.Equal(t, 10, m, "decimal, document, expr, json, machine, object, payload, text, time, value")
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
	for _, fx := range evalFixtures(t) {
		evalOn(fx.p, nil)
		a, b := evalFiles(generate(t, fx.p, nil)), evalFiles(generate(t, fx.p, nil))
		require.NotEmpty(t, a)
		assert.Equal(t, a, b, fx.name)
	}
}

// What the fixture refuses is exactly its refusals: the rules R-150 to
// R-155 and the pattern constraint, each one warning.
func TestEval_FixtureUnsupportedIsExact(t *testing.T) {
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
		"the pattern constraint of Ev.Thing.code is not supported by the evaluator (matches (regular expressions) is not supported yet): it evaluates as unsupported",
		"rule R-150 is not supported by the evaluator (comprehensions (all, exists, exists_one, map, filter) are not supported yet): it evaluates as unsupported",
		"rule R-151 is not supported by the evaluator (decimal values are not supported yet): it evaluates as unsupported",
		"rule R-152 is not supported by the evaluator (timestamp and duration functions are not supported yet): it evaluates as unsupported",
		"rule R-153 is not supported by the evaluator (timestamp and duration functions are not supported yet): it evaluates as unsupported",
		"rule R-154 is not supported by the evaluator (matches (regular expressions) is not supported yet): it evaluates as unsupported",
		"rule R-155 is not supported by the evaluator (decimal values are not supported yet): it evaluates as unsupported",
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
	// The machine examples replay, the shared-field object's skipped.
	log = evalGoTest(t, gobin, evalMachinesFixture(t), "machineeval")
	assert.Contains(t, log, "--- PASS: TestMachineExamples")
	assert.GreaterOrEqual(t, strings.Count(log, "--- PASS: TestMachineExamples/"), 10, log)
	assert.Equal(t, 2, strings.Count(log, "--- SKIP: TestMachineExamples/"), "the Shared object's two: %s", log)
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
	assert.Len(t, files, 1+3+len(evalTSRuntimeFiles()))
	// tests false: no eval.test.ts.
	evalOn(p, map[string]string{"languages": "ts", "tests": "false"})
	files = evalFiles(generate(t, p, nil))
	assert.NotContains(t, files, "gen/eval/ts/eval.test.ts")
	assert.Contains(t, files, "gen/eval/ts/index.ts")
}

// Settings are checked: languages, go_package, the booleans, and an
// output too long for its subdirectories.
func TestEval_Settings(t *testing.T) {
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
