package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

func storeDeps(t *testing.T, dir string) Deps {
	t.Helper()
	f := modeltest.OpenRoot(t, dir)
	return Deps{Files: func() (Files, error) { return f, nil }}
}

// gen disable and enable write gen.<target>.enabled and nothing else of
// domainforge.yaml; enabling a target with no entry changes nothing.
func TestGenEnableDisable(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, err := os.ReadFile(path)
	require.NoError(t, err)

	res, err := GenEnable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res.Data.Action, "enabled by default")
	assert.Empty(t, res.Data.Files)

	res, err = GenDisable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    enabled: false\n", string(got))
	targets, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	assert.False(t, targets.Data.Targets[0].Enabled)

	res, err = GenDisable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res.Data.Action)

	res, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	got, _ = os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    enabled: true\n", string(got))

	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "asyncapi"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// An existing gen: entry keeps its other keys and comments.
func TestGenDisable_KeepsTheEntry(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	entry := "gen:\n  jsonschema:\n    enabled: true # on for now\n    output: gen/schemas\n"
	require.NoError(t, os.WriteFile(path, append(orig, entry...), 0o644))
	_, err := GenDisable().Run(ctx, storeDeps(t, dir), GenToggleIn{Target: "jsonschema"})
	require.NoError(t, err)
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+strings.Replace(entry, "true", "false", 1), string(got))
}

// gen locate lists the lines an object (and its fields) generate, in path
// order.
func TestGenLocate(t *testing.T) {
	res, err := GenLocate().Run(context.Background(), storeDeps(t, copyTree(t)), GenLocateIn{Element: "Ordering.Money"})
	require.NoError(t, err)
	assert.Equal(t, "object Ordering.Money", res.Data.Element.Label)
	require.NotEmpty(t, res.Data.Locations)
	first := res.Data.Locations[0]
	assert.Equal(t, "gen/openapi.yaml", first.File)
	assert.True(t, first.Direct)
	assert.Equal(t, "/components/schemas/Money", first.Pointer)
	files := map[string]bool{}
	fields := false
	for _, l := range res.Data.Locations {
		files[l.File] = true
		fields = fields || (l.Kind == "field" && !l.Direct)
		assert.LessOrEqual(t, l.From, l.To)
	}
	assert.True(t, files["gen/schemas/Money.json"])
	assert.True(t, fields, "its fields' lines are listed too")

	none, err := GenLocate().Run(context.Background(), storeDeps(t, copyTree(t)), GenLocateIn{Element: "REQ-001"})
	require.NoError(t, err)
	assert.Empty(t, none.Data.Locations)
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func restoreDoc(t *testing.T, files ...RestoreDocFile) string {
	t.Helper()
	b, err := json.Marshal(RestoreDoc{Files: files})
	require.NoError(t, err)
	return string(b)
}

// project restore puts recorded bytes back when each file still holds
// what the record says; anything else is a conflict and writes nothing.
func TestProjectRestore(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	gl := filepath.Join(dir, model.GlossaryFile)
	orig, _ := os.ReadFile(gl)

	res, err := TermAdd().Run(ctx, d, TermAddIn{Name: "Basket", Definition: "A cart"})
	require.NoError(t, err)
	require.Len(t, res.Data.Files, 1)
	fc := res.Data.Files[0]
	assert.Equal(t, orig, fc.Old, "a write reports the bytes it replaced")
	now, _ := os.ReadFile(gl)
	assert.Equal(t, now, fc.New)

	old := string(fc.Old)
	doc := restoreDoc(t, RestoreDocFile{Path: model.GlossaryFile, SHA256: sum(fc.New), Content: &old})
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: doc})
	assert.Equal(t, CodeConfirmRequired, contract.ProblemsOf(err)[0].Code)

	out, err := ProjectRestore().Run(ctx, d, RestoreIn{Document: doc, Yes: true})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, out.Data.Action)
	got, _ := os.ReadFile(gl)
	assert.Equal(t, orig, got, "byte for byte")

	// Again: the file no longer holds the recorded bytes.
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: doc, Yes: true})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "glossary.yaml changed")

	// Not model files, creations over files and parse errors are refused.
	x := "x: 1\n"
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: restoreDoc(t, RestoreDocFile{Path: "gen/openapi.yaml", Content: &x}), Yes: true})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: restoreDoc(t, RestoreDocFile{Path: model.GlossaryFile, Content: &x}), Yes: true})
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "glossary.yaml exists")
	bad := "terms: [\n"
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: restoreDoc(t, RestoreDocFile{Path: model.GlossaryFile, SHA256: sum(orig), Content: &bad}), Yes: true})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	got, _ = os.ReadFile(gl)
	assert.Equal(t, orig, got)
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: "{", Yes: true})
	assert.Equal(t, CodeBadRestore, contract.ProblemsOf(err)[0].Code)
}

// A rename moves an object's file; restoring both paths puts it back.
func TestProjectRestore_UndoesAMove(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	res, err := ObjectRename().Run(ctx, d, ObjectRenameIn{Object: "Ordering.Money", NewName: "Amount"})
	require.NoError(t, err)
	var files []RestoreDocFile
	for _, f := range res.Data.Files {
		switch f.Op {
		case model.OpMove:
			old := string(f.Old)
			files = append(files, RestoreDocFile{Path: f.Path, SHA256: sum(f.New)}, RestoreDocFile{Path: f.From, Content: &old})
		default:
			old := string(f.Old)
			files = append(files, RestoreDocFile{Path: f.Path, SHA256: sum(f.New), Content: &old})
		}
	}
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: restoreDoc(t, files...), Yes: true})
	require.NoError(t, err)
	want := copyTree(t)
	for _, rel := range []string{"contexts/ordering/objects/money.yaml", "contexts/ordering/objects/order.yaml"} {
		a, _ := os.ReadFile(filepath.Join(want, rel))
		b, err := os.ReadFile(filepath.Join(dir, rel))
		require.NoError(t, err)
		assert.Equal(t, string(a), string(b), rel)
	}
	assert.NoFileExists(t, filepath.Join(dir, "contexts/ordering/objects/amount.yaml"))
}

func TestProjectRestore_CapsTheDocument(t *testing.T) {
	_, err := ProjectRestore().Run(context.Background(), storeDeps(t, copyTree(t)), RestoreIn{Document: strings.Repeat(" ", MaxDocumentBytes+1), Yes: true})
	assert.Equal(t, CodeBadRestore, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "16 MiB")
}

func TestGenTargets_ListsTheGeneratedFiles(t *testing.T) {
	res, err := GenTargets().Run(context.Background(), storeDeps(t, copyTree(t)), EmptyIn{})
	require.NoError(t, err)
	assert.Contains(t, res.Data.Generated, "gen/openapi.yaml")
	assert.Contains(t, res.Data.Generated, "gen/schemas/Order.json")
	assert.Contains(t, res.Data.Generated, "gen/.manifest")
}
