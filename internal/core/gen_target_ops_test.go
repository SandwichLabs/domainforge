package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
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
	t.Parallel()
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
	assert.Equal(t, string(orig), string(got), "enabled: true is the default, so the entry goes (docs/generation.md, Output and settings)")

	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "asyncapi"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// An existing gen: entry keeps its other keys and comments.
func TestGenDisable_KeepsTheEntry(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	_, err := ProjectRestore().Run(context.Background(), storeDeps(t, copyTree(t)), RestoreIn{Document: strings.Repeat(" ", MaxDocumentBytes+1), Yes: true})
	assert.Equal(t, CodeBadRestore, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "16 MiB")
}

func TestGenTargets_ListsTheGeneratedFiles(t *testing.T) {
	t.Parallel()
	res, err := GenTargets().Run(context.Background(), storeDeps(t, copyTree(t)), EmptyIn{})
	require.NoError(t, err)
	assert.Contains(t, res.Data.Generated, "gen/openapi.yaml")
	assert.Contains(t, res.Data.Generated, "gen/schemas/Order.json")
	assert.Contains(t, res.Data.Generated, "gen/.manifest")
}

// tla is off unless enabled: disabling it with no entry changes nothing,
// enabling writes enabled: true, gen all runs it only then (and gen tla
// either way), and its output overlaps another's only while it would
// write.
func TestGenTLA_OffUnlessEnabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, err := os.ReadFile(path)
	require.NoError(t, err)

	res, err := GenDisable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res.Data.Action, "disabled by default")

	all, err := GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(all.Data.Files, func(f GenFile) bool { return f.Target == "tla" }))
	assert.False(t, slices.ContainsFunc(all.Problems, func(p contract.Problem) bool { return p.Code == CodeGenDisabled }),
		"off by default with no entry is not news")

	one, err := GenTla().Run(ctx, d, GenTargetIn{DryRun: true})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(one.Data.Files, func(f GenFile) bool { return f.Path == "gen/tla/Ordering_Order_lifecycle.tla" }))

	// jsonschema into gen/ is fine while tla is off…
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "api/openapi.yaml"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen"})
	require.NoError(t, err)
	_, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	// …but not for a run of tla, nor once it is on.
	_, err = GenTla().Run(ctx, d, GenTargetIn{DryRun: true})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "overlap")
	_, err = GenDiff().Run(ctx, d, GenerateIn{Targets: []string{"tla"}})
	require.Error(t, err, "gen diff --target tla names it too")
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "overlap")
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.Error(t, err, "gen enable refuses a change after which gen: does not resolve")
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "jsonschema", Key: "output"})
	require.NoError(t, err)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "output"})
	require.NoError(t, err)

	res, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  tla:\n    enabled: true\n", string(got))
	all, err = GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(all.Data.Files, func(f GenFile) bool { return f.Target == "tla" }))

	// Its settings: refused one by one and together.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "int_max", Value: "foo"})
	assert.Equal(t, gen.CodeBadConfig, contract.ProblemsOf(err)[0].Code)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "int_min", Value: "5"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "above int_max")
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "decimal_scale", Value: "2"})
	require.NoError(t, err)

	// Written, traced and located like any target's output.
	_, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(dir, "gen", "tla", "Ordering_Order_lifecycle.tla"))
	require.NoError(t, err)
	line := slices.Index(strings.Split(string(data), "\n"), "Placed_PaymentReceived_Paid ==") + 1
	require.Positive(t, line)
	tr, err := GenTrace().Run(ctx, d, TraceIn{Location: fmt.Sprintf("gen/tla/Ordering_Order_lifecycle.tla:%d", line)})
	require.NoError(t, err)
	assert.False(t, tr.Data.Stale)
	assert.Equal(t, "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", tr.Data.Sources[0].Label)
	loc, err := GenLocate().Run(ctx, d, GenLocateIn{Element: "Ordering.PlaceOrder/CapturePayment"})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(loc.Data.Locations, func(l GenLocation) bool {
		return l.File == "gen/tla/Ordering_PlaceOrder.tla" && l.Direct && l.Kind == "step"
	}))
	again, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
	tg, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	for _, ti := range tg.Data.Targets {
		if ti.Name == gen.TargetDocs || ti.Name == gen.TargetEval {
			assert.Equal(t, StateNever, ti.State, "docs and eval are off and never ran")
			continue
		}
		assert.Equal(t, StateUpToDate, ti.State, ti.Name)
	}

	// A renamed machine's old module and configurations are removed, and
	// so are the witnesses once they are off.
	_, err = Rename().Run(ctx, d, RenameIn{Ref: "Ordering.Order#lifecycle", NewName: "life"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "witnesses", Value: "false"})
	require.NoError(t, err)
	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	st := map[string]string{}
	for _, f := range run.Data.Files {
		st[f.Path] = f.Status
	}
	for _, p := range []string{"gen/tla/Ordering_Order_lifecycle.tla", "gen/tla/Ordering_Order_lifecycle.cfg",
		"gen/tla/Ordering_Order_lifecycle.witness.cfg", "gen/tla/Ordering_PlaceOrder.witness.cfg"} {
		assert.Equal(t, gen.StatusRemoved, st[p], p)
		assert.NoFileExists(t, filepath.Join(dir, filepath.FromSlash(p)))
	}
	assert.Equal(t, gen.StatusNew, st["gen/tla/Ordering_Order_life.tla"])
	man := gen.ReadManifest(os.DirFS(dir))
	require.NotNil(t, man, "the manifest still reads with .tla and .cfg entries")
	assert.False(t, slices.ContainsFunc(man.Files, func(e gen.ManifestEntry) bool { return strings.Contains(e.Path, "witness") }))
}

// With tla off, gen targets and gen trace do no tla work: gen targets
// leaves the off target out of its generation, and gen trace generates
// only the target that writes the file.
func TestGenTLA_OffCostsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	var runs [][]string
	d.generated = func(names []string) { runs = append(runs, names) }
	tg, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, []string{"openapi", "jsonschema"}, runs[0])
	for _, ti := range tg.Data.Targets {
		if ti.Name == "tla" {
			assert.Equal(t, StateNever, ti.State)
			assert.Zero(t, ti.Files)
		}
	}
	runs = nil
	_, err = GenTrace().Run(ctx, d, TraceIn{Location: "gen/openapi.yaml:1"})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"openapi"}}, runs)
	runs = nil
	_, err = GenTrace().Run(ctx, d, TraceIn{Location: "gen/schemas/Order.json"})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"jsonschema"}}, runs)
	runs = nil
	_, err = GenLocate().Run(ctx, d, GenLocateIn{Element: "Ordering.Order"})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"openapi", "jsonschema"}}, runs)

	// project delete regenerates to tell its files outside gen/ apart:
	// not tla either.
	rd := regDeps(t, dir, nil)
	rd.generated = d.generated
	_, err = GenSet().Run(ctx, storeDeps(t, dir), GenSetIn{Target: "openapi", Key: "output", Value: "api/openapi.yaml"})
	require.NoError(t, err)
	_, err = GenAll().Run(ctx, storeDeps(t, dir), GenAllIn{})
	require.NoError(t, err)
	runs = nil
	_, err = ProjectDelete().Run(ctx, rd, ProjectDeleteIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"openapi", "jsonschema"}}, runs)

	// Disabled with files on disk, gen targets says so: generated, its
	// files counted, stale against the model.
	_, err = GenEnable().Run(ctx, storeDeps(t, dir), GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	_, err = GenAll().Run(ctx, storeDeps(t, dir), GenAllIn{})
	require.NoError(t, err)
	_, err = GenDisable().Run(ctx, storeDeps(t, dir), GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	_, err = Rename().Run(ctx, storeDeps(t, dir), RenameIn{Ref: "Ordering.Order#lifecycle", NewName: "life"})
	require.NoError(t, err)
	tg, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	for _, ti := range tg.Data.Targets {
		if ti.Name == "tla" {
			assert.False(t, ti.Enabled)
			assert.Equal(t, StateStale, ti.State, "its files on disk are not what the model generates")
			assert.Positive(t, ti.Files)
			assert.Positive(t, ti.Changes)
		}
	}
}

// docs is off unless enabled, like tla: gen all and gen diff --check
// ignore it, gen locate sees none of it; once enabled, gen diff --check
// fails until gen all writes it, a second run changes nothing, its lines
// trace and locate, and disabling it writes enabled: false and nothing
// else.
func TestGenDocs_EnableRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, err := os.ReadFile(path)
	require.NoError(t, err)

	chk, err := GenDiff().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err, "the committed example is current with docs off")
	assert.True(t, chk.Data.UpToDate)
	loc, err := GenLocate().Run(ctx, d, GenLocateIn{Element: "Ordering.Order"})
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(loc.Data.Locations, func(l GenLocation) bool { return l.Target == gen.TargetDocs }))
	one, err := GenDocs().Run(ctx, d, GenTargetIn{DryRun: true})
	require.NoError(t, err, "gen docs runs while disabled")
	assert.True(t, slices.ContainsFunc(one.Data.Files, func(f GenFile) bool { return f.Path == "gen/docs/ordering.md" }))

	res, err := GenEnable().Run(ctx, d, GenToggleIn{Target: gen.TargetDocs})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	_, err = GenDiff().Run(ctx, d, GenerateIn{Check: true})
	require.Error(t, err, "stale until generated")
	assert.Equal(t, CodeGenOutOfDate, contract.ProblemsOf(err)[0].Code)

	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 5, run.Data.Totals.New)
	again, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
	chk, err = GenDiff().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err)
	assert.True(t, chk.Data.UpToDate)

	data, err := os.ReadFile(filepath.Join(dir, "gen", "docs", "ordering.md"))
	require.NoError(t, err)
	line := slices.IndexFunc(strings.Split(string(data), "\n"), func(l string) bool { return strings.HasPrefix(l, "| <code>lines</code> |") }) + 1
	require.Positive(t, line)
	tr, err := GenTrace().Run(ctx, d, TraceIn{Location: fmt.Sprintf("gen/docs/ordering.md:%d", line)})
	require.NoError(t, err)
	assert.Equal(t, "field Ordering.Order.lines", tr.Data.Sources[0].Label)
	_, err = GenTrace().Run(ctx, d, TraceIn{Location: "gen/docs/ordering.md#/x"})
	require.Error(t, err, "a page has no JSON pointer")
	assert.Equal(t, "gen.bad_location", contract.ProblemsOf(err)[0].Code)
	loc, err = GenLocate().Run(ctx, d, GenLocateIn{Element: "Ordering.Order"})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(loc.Data.Locations, func(l GenLocation) bool { return l.File == "gen/docs/ordering.md" && l.Direct }))

	// A hand edit of a page is not overwritten without yes.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "docs", "README.md"), []byte("edited\n"), 0o644))
	_, err = GenDocs().Run(ctx, d, GenTargetIn{})
	require.Error(t, err)
	assert.Equal(t, CodeConfirmRequired, contract.ProblemsOf(err)[0].Code)
	_, err = GenDocs().Run(ctx, d, GenTargetIn{Yes: true})
	require.NoError(t, err)

	res, err = GenDisable().Run(ctx, d, GenToggleIn{Target: gen.TargetDocs})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(orig), string(got), "disabled is the default: the entry it left goes, nothing else changed")
	chk, err = GenDiff().Run(ctx, d, GenerateIn{Check: true})
	require.NoError(t, err, "a disabled target's pages are not stale")
	assert.True(t, chk.Data.UpToDate)
}
