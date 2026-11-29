package gen

import (
	"encoding/json"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

const exampleDir = "../../examples/checkout"

func loadExample(t *testing.T) *model.Project {
	t.Helper()
	p, err := model.Load(os.DirFS(exampleDir))
	require.NoError(t, err)
	return p
}

func generate(t *testing.T, p *model.Project, ov map[string]Override) *Output {
	t.Helper()
	cfgs, err := Resolve(p, ov)
	require.NoError(t, err)
	out, err := Generate(p, cfgs)
	require.NoError(t, err)
	requireGofmtClean(t, out)
	return out
}

// gofmtChecked remembers the emitted Go already checked (the runtime's
// files repeat in every run).
var gofmtChecked sync.Map

// requireGofmtClean asserts every .go file the eval target emitted is what
// go/format writes, so each test that generates (the random ones too)
// checks it.
func requireGofmtClean(t *testing.T, out *Output) {
	t.Helper()
	for _, f := range out.Files {
		if f.Target != TargetEval || !strings.HasSuffix(f.Path, ".go") {
			continue
		}
		if _, done := gofmtChecked.Load(string(f.Data)); done {
			continue
		}
		got, err := format.Source(f.Data)
		require.NoError(t, err, f.Path)
		require.Equal(t, string(f.Data), string(got), "%s is not gofmt-clean", f.Path)
		gofmtChecked.Store(string(f.Data), true)
	}
}

// The checkout example's generated files are committed in
// examples/checkout/gen: generating again changes nothing, byte for byte
// (go test ./internal/gen -update rewrites them).
func TestExample_GeneratedFilesAreCurrent(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	p := loadExample(t)
	out := generate(t, p, nil)
	fsys := modeltest.NewDirFS(exampleDir)
	// The targets gen all runs: tla is off in the example (its TLA+ is
	// testdata/tla/checkout, TestTLA_CheckoutGolden).
	var ran []string
	for _, c := range out.Configs {
		if c.Enabled {
			ran = append(ran, c.Target.Name)
		}
	}
	require.Equal(t, []string{TargetOpenAPI, TargetJSONSchema}, ran)
	pl, err := PlanRun(fsys, p, out, ran)
	require.NoError(t, err)
	if goldentest.Update() {
		require.NoError(t, Apply(fsys, pl))
		pl, err = PlanRun(fsys, p, out, ran)
		require.NoError(t, err)
	}
	assert.Empty(t, pl.Problems)
	for _, f := range pl.Files {
		assert.Equal(t, StatusUnchanged, f.Status, "%s is %s: run go test ./internal/gen -update", f.Path, f.Status)
	}
	// Twice is the same.
	again := generate(t, p, nil)
	require.Len(t, again.Files, len(out.Files))
	for i := range out.Files {
		assert.Equal(t, string(out.Files[i].Data), string(again.Files[i].Data))
	}
}

// The manifest decides what is the generators' own: a file it does not
// list is someone else's, an unreadable manifest lists nothing, and a
// listed file that is gone just leaves the manifest.
func TestPlan_Ownership(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	out := generate(t, p, nil)
	dir := t.TempDir()
	fsys := modeltest.NewDirFS(dir)
	pl, err := PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	assert.False(t, pl.NeedsConfirmation())
	require.NoError(t, Apply(fsys, pl))

	// Someone else's file at a generated path.
	require.NoError(t, os.Remove(filepath.Join(dir, "gen", "schemas", "Money.json")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "schemas", "Money.json"), []byte("{}\n"), 0o644))
	m := ReadManifest(fsys)
	require.NotNil(t, m)
	var kept []ManifestEntry
	for _, e := range m.Files {
		if e.Path != "gen/schemas/Money.json" {
			kept = append(kept, e)
		}
	}
	m.Files = kept
	data, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile(ManifestFile, data))
	pl, err = PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	assert.True(t, pl.NeedsConfirmation())
	require.Len(t, pl.Problems, 1)
	assert.Equal(t, CodeNotGenerated, pl.Problems[0].Code)

	// Only the openapi target runs: the schema files are not looked at.
	pl, err = PlanRun(fsys, p, out, []string{TargetOpenAPI})
	require.NoError(t, err)
	assert.False(t, pl.NeedsConfirmation())

	// A manifest that does not read.
	require.NoError(t, fsys.WriteFile(ManifestFile, []byte("not json")))
	pl, err = PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	assert.Equal(t, CodeBadManifest, pl.Problems[0].Code)
	assert.True(t, pl.NeedsConfirmation())
	assert.Nil(t, ReadManifest(fsys))

	// A listed file of a running target that is gone, and not generated
	// any more, just leaves the manifest.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gen")))
	pl, err = PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	q := model.Clone(p)
	q.Contexts[0].Objects = q.Contexts[0].Objects[1:] // Customer goes
	require.NoError(t, os.Remove(filepath.Join(dir, "gen", "schemas", "Customer.json")))
	pl, err = PlanRun(fsys, q, generate(t, q, nil), TargetNames())
	require.NoError(t, err)
	for _, f := range pl.Files {
		assert.NotEqual(t, "gen/schemas/Customer.json", f.Path)
	}
	assert.NotContains(t, string(pl.Files[len(pl.Files)-1].New), "Customer.json")
}

// gen/.manifest comes with a cloned repository: an entry naming a model
// file, or a path outside the project, makes the whole manifest unreadable,
// so nothing is removed on its say-so; and a run removes a stale file only
// where its target writes now.
func TestPlan_DistrustsTheManifest(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	out := generate(t, p, nil)
	dir := t.TempDir()
	fsys := modeltest.NewDirFS(dir)
	pl, err := PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	modelFile := "contexts/ordering/objects/order.yaml"
	data := []byte("name: Order\n")
	require.NoError(t, fsys.WriteFile(modelFile, data))
	for _, bad := range []ManifestEntry{
		{Path: modelFile, Target: TargetOpenAPI, SHA256: model.HashOf(data)},
		{Path: "domainforge.yaml", Target: TargetJSONSchema, SHA256: model.HashOf(data)},
		{Path: "../outside.yaml", Target: TargetOpenAPI, SHA256: model.HashOf(data)},
		{Path: ".github/workflows/ci.yml", Target: TargetOpenAPI, SHA256: model.HashOf(data)},
		{Path: "gen/x.json", Target: "asyncapi", SHA256: model.HashOf(data)},
	} {
		m := ReadManifest(fsys)
		if m == nil {
			m = &Manifest{GeneratedBy: "domainforge"}
		}
		m.Files = append(m.Files, bad)
		enc, err := json.Marshal(m)
		require.NoError(t, err)
		require.NoError(t, fsys.WriteFile(ManifestFile, enc))
		pl, err := PlanRun(fsys, p, out, TargetNames())
		require.NoError(t, err, bad.Path)
		assert.Equal(t, CodeBadManifest, pl.Problems[0].Code, bad.Path)
		for _, f := range pl.Files {
			assert.NotEqual(t, StatusRemoved, f.Status, "%s: %s", bad.Path, f.Path)
		}
		// Restore a good manifest for the next case.
		pl, err = PlanRun(modeltest.NewDirFS(t.TempDir()), p, out, TargetNames())
		require.NoError(t, err)
		require.NoError(t, fsys.WriteFile(ManifestFile, pl.Files[len(pl.Files)-1].New))
	}

	// A one-off output elsewhere leaves the configured file, and its entry.
	moved := generate(t, p, map[string]Override{TargetOpenAPI: {Output: "gen/api.yaml"}})
	pl, err = PlanRun(fsys, p, moved, []string{TargetOpenAPI})
	require.NoError(t, err)
	for _, f := range pl.Files {
		assert.NotEqual(t, StatusRemoved, f.Status, f.Path)
	}
	assert.Contains(t, string(pl.Files[len(pl.Files)-1].New), `"gen/openapi.yaml"`)
}
