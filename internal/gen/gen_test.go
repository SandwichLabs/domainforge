package gen

import (
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

var update = flag.Bool("update", false, "rewrite examples/checkout/gen")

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
	return out
}

// dirFS is a model.FS on a directory, for the tests.
type dirFS struct {
	fs.FS
	dir string
}

func newDirFS(dir string) dirFS { return dirFS{os.DirFS(dir), dir} }

func (d dirFS) ReadFile(name string) ([]byte, error) { return fs.ReadFile(d.FS, name) }

func (d dirFS) WriteFile(name string, data []byte) error {
	p := filepath.Join(d.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}
func (d dirFS) WriteNew(name string, data []byte) error {
	p := filepath.Join(d.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
func (d dirFS) Rename(o, n string) error {
	return os.Rename(filepath.Join(d.dir, filepath.FromSlash(o)), filepath.Join(d.dir, filepath.FromSlash(n)))
}
func (d dirFS) Remove(name string) error {
	return os.Remove(filepath.Join(d.dir, filepath.FromSlash(name)))
}

// The checkout example's generated files are committed in
// examples/checkout/gen: generating again changes nothing, byte for byte
// (go test ./internal/gen -update rewrites them).
func TestExample_GeneratedFilesAreCurrent(t *testing.T) {
	p := loadExample(t)
	out := generate(t, p, nil)
	fsys := newDirFS(exampleDir)
	pl, err := PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	if *update {
		require.NoError(t, Apply(fsys, pl))
		pl, err = PlanRun(fsys, p, out, TargetNames())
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
	p := loadExample(t)
	out := generate(t, p, nil)
	dir := t.TempDir()
	fsys := newDirFS(dir)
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
	p := loadExample(t)
	out := generate(t, p, nil)
	dir := t.TempDir()
	fsys := newDirFS(dir)
	pl, err := PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	modelFile := "contexts/ordering/objects/order.yaml"
	data := []byte("name: Order\n")
	require.NoError(t, fsys.WriteFile(modelFile, data))
	for _, bad := range []ManifestEntry{
		{Path: modelFile, Target: TargetOpenAPI, SHA256: hashOf(data)},
		{Path: "domainforge.yaml", Target: TargetJSONSchema, SHA256: hashOf(data)},
		{Path: "../outside.yaml", Target: TargetOpenAPI, SHA256: hashOf(data)},
		{Path: ".github/workflows/ci.yml", Target: TargetOpenAPI, SHA256: hashOf(data)},
		{Path: "gen/x.json", Target: "asyncapi", SHA256: hashOf(data)},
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
		pl, err = PlanRun(newDirFS(t.TempDir()), p, out, TargetNames())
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
