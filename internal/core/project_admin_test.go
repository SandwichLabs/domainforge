package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// memProjects is an in-memory registry (the native one is
// internal/projects, tested there).
type memProjects struct{ entries []ProjectEntry }

func (m *memProjects) List(context.Context) (ProjectEntries, error) {
	return ProjectEntries{Entries: slices.Clone(m.entries)}, nil
}
func (m *memProjects) Find(dir string) (ProjectEntry, bool, error) {
	for _, e := range m.entries {
		if e.Path == dir {
			return e, true, nil
		}
	}
	return ProjectEntry{}, false, nil
}
func (m *memProjects) Touch(_ context.Context, dir, name string) (ProjectEntry, error) {
	m.entries = slices.DeleteFunc(m.entries, func(e ProjectEntry) bool { return e.Path == dir })
	e := ProjectEntry{Path: dir, Name: name, LastOpened: "2026-01-01T00:00:00Z"}
	m.entries = append([]ProjectEntry{e}, m.entries...)
	return e, nil
}
func (m *memProjects) Update(_ context.Context, dir string, change func(*ProjectEntry)) (ProjectEntry, bool, error) {
	for i := range m.entries {
		if m.entries[i].Path == dir {
			change(&m.entries[i])
			return m.entries[i], true, nil
		}
	}
	return ProjectEntry{}, false, nil
}
func (m *memProjects) Forget(_ context.Context, dir string) (bool, error) {
	n := len(m.entries)
	m.entries = slices.DeleteFunc(m.entries, func(e ProjectEntry) bool { return e.Path == dir })
	return len(m.entries) < n, nil
}

// regDeps are Deps on dir, able to open other directories, with reg as
// the list of projects.
func regDeps(t *testing.T, dir string, reg Projects) Deps {
	t.Helper()
	open := func(d string, create bool) (Files, error) {
		if create {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return nil, err
			}
		}
		if _, err := os.Stat(d); err != nil {
			return nil, err
		}
		return modeltest.OpenRoot(t, d), nil
	}
	return Deps{
		Files: func() (Files, error) { return open(dir, false) }, ProjectDir: dir, OpenFiles: open, Projects: reg,
		IDs: model.NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{3})),
	}
}

func TestTemplates_CommerceIsTheCheckoutExample(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile(filepath.Join("..", "..", "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	got, err := TemplateSource("commerce")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), "internal/core/templates/commerce.yaml must be a copy of examples/checkout/model.yaml")
}

// Every template inits to a project that validates with no errors and
// generates; a dry run lists exactly the files the real run writes.
func TestTemplates_ValidateAndGenerate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tpl := range Templates() {
		t.Run(tpl, func(t *testing.T) {
			dir := t.TempDir()
			reg := &memProjects{}
			d := regDeps(t, dir, reg)
			dry, err := Init().Run(ctx, d, InitIn{Name: "Shop", Template: tpl, DryRun: true})
			require.NoError(t, err)
			entries, _ := os.ReadDir(dir)
			assert.Empty(t, entries, "the dry run wrote")
			assert.Empty(t, reg.entries, "a dry run does not register")
			res, err := Init().Run(ctx, d, InitIn{Name: "Shop", Template: tpl})
			require.NoError(t, err)
			assert.Equal(t, paths(dry.Data.Files), paths(res.Data.Files))
			require.Len(t, reg.entries, 1, "init registers the project")
			assert.Equal(t, "Shop", reg.entries[0].Name)

			v, err := Validate().Run(ctx, d, ValidateIn{})
			require.NoError(t, err, "%s does not validate", tpl)
			assert.Zero(t, v.Data.Errors)
			g, err := GenAll().Run(ctx, d, GenAllIn{Yes: true})
			require.NoError(t, err, "%s does not generate", tpl)
			assert.NotEmpty(t, g.Data.Files)
			if tpl != "blank" {
				show, err := ProjectShow().Run(ctx, d, ProjectShowIn{})
				require.NoError(t, err)
				assert.NotZero(t, show.Data.Counts.Objects)
				assert.Equal(t, "Shop", show.Data.Name, "the template keeps the project's own name")
			}
		})
	}
	_, err := Init().Run(ctx, regDeps(t, t.TempDir(), nil), InitIn{Name: "Shop", Template: "nope"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Contains(t, firstMessage(err), "blank, crud, commerce, booking, event-sourced")
}

func paths(fs []FileChange) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Op+" "+f.Path)
	}
	slices.Sort(out)
	return out
}

func checkoutDeps(t *testing.T, reg Projects) (string, Deps) {
	t.Helper()
	dir := copyTree(t)
	return dir, regDeps(t, dir, reg)
}

// checkoutDepsG2 is checkoutDeps with PlaceOrder as it was before G3
// (modeltest.PlaceOrderG2: CapturePayment on Payments.Payment, MarkPaid
// on Order), the shape the tests of one-instance steps use.
func checkoutDepsG2(t *testing.T) (string, Deps) {
	t.Helper()
	dir := copyTree(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(modeltest.PlaceOrderFile)), []byte(modeltest.PlaceOrderG2), 0o644))
	return dir, regDeps(t, dir, nil)
}

func TestProjectShow_CountsAndGeneration(t *testing.T) {
	t.Parallel()
	dir, d := checkoutDeps(t, &memProjects{entries: nil})
	res, err := ProjectShow().Run(context.Background(), d, ProjectShowIn{Dir: dir})
	require.NoError(t, err)
	out := res.Data
	assert.Equal(t, "Checkout", out.Name)
	assert.Equal(t, ProjectCounts{Contexts: 2, Objects: 12, Machines: 2, Flows: 1, Rules: 2, Terms: 3, Requirements: 2}, out.Counts)
	require.NotNil(t, out.Generation)
	assert.Positive(t, out.Generation.Files)
	assert.False(t, out.Registered)
	assert.Len(t, out.Generators, 5) // tla, docs and eval too, off

	_, err = ProjectShow().Run(context.Background(), d, ProjectShowIn{Dir: filepath.Join(dir, "missing")})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

func TestProjectRegistryOps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reg := &memProjects{}
	dir, d := checkoutDeps(t, reg)
	_, err := ProjectArchive().Run(ctx, d, ProjectRegIn{Dir: dir})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err), "an unregistered project cannot be archived")

	open, err := ProjectOpen().Run(ctx, d, ProjectRegIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "Checkout", open.Data.Name)
	assert.Empty(t, reg.entries, "a dry run changes nothing")
	_, err = ProjectOpen().Run(ctx, d, ProjectRegIn{Dir: dir})
	require.NoError(t, err)
	dry, err := ProjectArchive().Run(ctx, d, ProjectRegIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	assert.True(t, dry.Data.Archived)
	assert.False(t, reg.entries[0].Archived, "a dry run changes nothing")
	a, err := ProjectArchive().Run(ctx, d, ProjectRegIn{Dir: dir})
	require.NoError(t, err)
	assert.True(t, a.Data.Archived)
	l, err := ProjectList().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	require.Len(t, l.Data.Projects, 1)
	assert.True(t, l.Data.Projects[0].Archived)
	assert.True(t, l.Data.Projects[0].Exists)
	u, err := ProjectUnarchive().Run(ctx, d, ProjectRegIn{Dir: dir})
	require.NoError(t, err)
	assert.False(t, u.Data.Archived)

	f, err := ProjectForget().Run(ctx, d, ProjectRegIn{Dir: dir})
	require.NoError(t, err)
	assert.True(t, f.Data.Changed)
	f, err = ProjectForget().Run(ctx, d, ProjectRegIn{Dir: dir})
	require.NoError(t, err)
	assert.False(t, f.Data.Changed, "forgetting twice is not an error")
	_, err = os.Stat(filepath.Join(dir, model.ProjectFile))
	assert.NoError(t, err, "forget leaves the files")

	// No registry (the browser): unavailable.
	_, err = ProjectList().Run(ctx, Deps{}, EmptyIn{})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

// A namespace change rewrites every meta URI's authority and keeps every
// identity; changing it back restores the files byte for byte.
func TestProjectEdit_NamespaceRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reg := &memProjects{}
	dir, d := checkoutDeps(t, reg)
	_, err := reg.Touch(context.Background(), dir, "Checkout")
	require.NoError(t, err)
	before := relTree(t, dir)
	idsBefore := identities(t, d)

	ns := "org.acme.shop"
	dry, err := ProjectEdit().Run(ctx, d, ProjectEditIn{Namespace: &ns, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, before, relTree(t, dir), "the dry run wrote")
	res, err := ProjectEdit().Run(ctx, d, ProjectEditIn{Namespace: &ns})
	require.NoError(t, err)
	assert.Equal(t, paths(dry.Data.Files), paths(res.Data.Files))
	assert.Equal(t, ActionUpdated, res.Data.Action)
	for path, data := range relTree(t, dir) {
		if strings.HasSuffix(path, ".yaml") && !strings.HasPrefix(path, "gen/") {
			assert.NotContains(t, data, "df://com.example.checkout", path)
		}
	}
	assert.Equal(t, idsBefore, identities(t, d), "the identities stay")

	again, err := ProjectEdit().Run(ctx, d, ProjectEditIn{Namespace: &ns})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, again.Data.Action)
	assert.Empty(t, again.Data.Files)

	old := "com.example.checkout"
	_, err = ProjectEdit().Run(ctx, d, ProjectEditIn{Namespace: &old})
	require.NoError(t, err)
	assert.Equal(t, before, relTree(t, dir), "changing it back restores the files")

	name := "Shop"
	_, err = ProjectEdit().Run(ctx, d, ProjectEditIn{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, "Shop", reg.entries[0].Name, "the list caches the new name")

	bad := "not a namespace"
	_, err = ProjectEdit().Run(ctx, d, ProjectEditIn{Namespace: &bad})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = ProjectEdit().Run(ctx, d, ProjectEditIn{})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	empty := " "
	_, err = ProjectEdit().Run(ctx, d, ProjectEditIn{Name: &empty})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// identities maps each element's label to its identity (fragment).
func identities(t *testing.T, d Deps) map[string]string {
	t.Helper()
	files, err := d.Files()
	require.NoError(t, err)
	p, err := model.Load(files)
	require.NoError(t, err)
	out := map[string]string{}
	for id, label := range model.Identities(p) {
		out[label] = id
	}
	return out
}

// A duplicate gets the source's model with new identities, validates, and
// never copies the generated files.
// The copy keeps the source's generator settings and, unless one is
// given, its namespace; the settings are in the dry run too.
func TestProjectDuplicate_GenSettingsAndNamespace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, d := checkoutDeps(t, nil)
	pf := filepath.Join(src, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	genSection := "gen:\n  openapi:\n    enabled: false\n  jsonschema:\n    output: out/schemas\n"
	require.NoError(t, os.WriteFile(pf, append(data, []byte(genSection)...), 0o644))
	dest := filepath.Join(t.TempDir(), "copy")
	dry, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest, Namespace: "org.acme.shop", DryRun: true})
	require.NoError(t, err)
	res, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest, Namespace: "org.acme.shop"})
	require.NoError(t, err)
	assert.Equal(t, "org.acme.shop", res.Data.Namespace)
	got, err := os.ReadFile(filepath.Join(dest, model.ProjectFile))
	require.NoError(t, err)
	assert.Contains(t, string(got), genSection)
	assert.Contains(t, string(got), "namespace: org.acme.shop")
	var dryPF string
	for _, f := range dry.Data.Files {
		if f.Path == model.ProjectFile {
			dryPF = f.Diff
		}
	}
	assert.Contains(t, dryPF, "+    output: out/schemas", "the dry run shows the settings")

	dd := regDeps(t, dest, nil)
	show, err := ProjectShow().Run(ctx, dd, ProjectShowIn{})
	require.NoError(t, err)
	assert.Equal(t, []ProjectGenerator{{Name: "openapi", Enabled: false}, {Name: "jsonschema", Enabled: true}, {Name: "tla", Enabled: false}, {Name: "docs", Enabled: false}, {Name: "eval", Enabled: false}}, show.Data.Generators)

	_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: filepath.Join(t.TempDir(), "x"), Namespace: "not a namespace"})
	assert.Equal(t, "project.bad_namespace", codeOf(err))
}

// A copy inside its source, or a source inside the copy's directory, is
// refused before anything is made.
func TestProjectDuplicate_RefusesNesting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, d := checkoutDeps(t, nil)
	d.RealPath = func(dir string) string { a, _ := filepath.Abs(dir); return filepath.Clean(a) }
	for _, dest := range []string{src, filepath.Join(src, "copy"), filepath.Join(src, "a", "b"), filepath.Dir(src)} {
		before := relTree(t, src)
		_, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest})
		assert.Equal(t, "project.nested", codeOf(err), dest)
		assert.Equal(t, before, relTree(t, src), "nothing made")
	}
	// A sibling whose name starts like the source is not inside it.
	_, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: src + "c", DryRun: true})
	require.NoError(t, err)
}

// A duplicate that fails makes no directory: it is checked first, and a
// write that fails after removes the directories it made.
func TestProjectDuplicate_FailureLeavesNoDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src, d := checkoutDeps(t, nil)
	base := t.TempDir()
	dest := filepath.Join(base, "a", "b")
	_, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest, Name: "bad\nname"})
	require.Error(t, err)
	_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest, Namespace: "nope"})
	require.Error(t, err)
	entries, _ := os.ReadDir(base)
	assert.Empty(t, entries, "a refused copy makes no directory")
}

func TestProjectDuplicate_NewIdentities(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reg := &memProjects{}
	src, d := checkoutDeps(t, reg)
	dest := filepath.Join(t.TempDir(), "copy")

	dry, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest, DryRun: true})
	require.NoError(t, err)
	_, err = os.Stat(dest)
	assert.ErrorIs(t, err, fs.ErrNotExist, "the dry run made the directory")
	res, err := ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest})
	require.NoError(t, err)
	assert.Equal(t, paths(dry.Data.Files), paths(res.Data.Files))
	assert.Equal(t, "Checkout Copy", res.Data.Name)
	assert.Equal(t, "com.example.checkout", res.Data.Namespace, "the namespace is the source's")
	_, err = os.Stat(filepath.Join(dest, "gen"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "generated files are not copied")
	require.Len(t, reg.entries, 1)
	assert.Equal(t, dest, reg.entries[0].Path)

	dd := regDeps(t, dest, reg)
	v, err := Validate().Run(ctx, dd, ValidateIn{})
	require.NoError(t, err)
	assert.Zero(t, v.Data.Errors)

	srcIDs, copyIDs := identities(t, d), identities(t, dd)
	assert.Len(t, copyIDs, len(srcIDs))
	shared := 0
	for _, id := range copyIDs {
		for _, sid := range srcIDs {
			if id == sid {
				shared++
			}
		}
	}
	assert.Zero(t, shared, "no identity is shared with the source")

	// The same model, less identities and the project's name.
	a, err := Export().Run(ctx, d, ExportIn{})
	require.NoError(t, err)
	b, err := Export().Run(ctx, dd, ExportIn{})
	require.NoError(t, err)
	da, db := a.Data, b.Data
	da.Project, db.Project, da.Meta, db.Meta = nil, nil, nil, nil
	stripIdentities(reflect.ValueOf(&da))
	stripIdentities(reflect.ValueOf(&db))
	assert.Equal(t, da, db)

	_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: src, Dest: dest})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err), "a directory with a project is refused")
}

// project delete removes exactly the project's own files, refuses foreign
// files, links and a wrong name, and forgets the project.
func TestProjectDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("removes exactly the owned files", func(t *testing.T) {
		reg := &memProjects{}
		dir, d := checkoutDeps(t, reg)
		_, _ = reg.Touch(context.Background(), dir, "Checkout")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("keep\n"), 0o644))
		before := relTree(t, dir)
		dry, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
		require.NoError(t, err)
		assert.Equal(t, before, relTree(t, dir))

		_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir})
		assert.Equal(t, CodeConfirmRequired, codeOf(err))
		_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "checkout"})
		assert.Equal(t, CodeConfirmName, codeOf(err))
		assert.Equal(t, before, relTree(t, dir))

		res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.NoError(t, err)
		assert.Equal(t, paths(dry.Data.Files), paths(res.Data.Files))
		assert.Equal(t, dry.Data.Dirs, res.Data.Dirs)
		assert.True(t, res.Data.Forgotten)
		assert.Empty(t, reg.entries)
		assert.Equal(t, map[string]string{"README.md": "keep\n"}, relTree(t, dir), "only README.md is left")
		var removed []string
		for p := range before {
			if p != "README.md" {
				removed = append(removed, "delete "+p)
			}
		}
		slices.Sort(removed)
		assert.Equal(t, removed, paths(res.Data.Files))
		entries, _ := os.ReadDir(dir)
		assert.Len(t, entries, 1, "the empty directories are gone")
	})
	t.Run("keeps other settings in domainforge.yaml", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		pf := filepath.Join(dir, model.ProjectFile)
		data, err := os.ReadFile(pf)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(pf, append(data, []byte("# tool settings\noutput: json\n")...), 0o644))
		_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{model.ProjectFile: "# tool settings\noutput: json\n"}, relTree(t, dir))
	})
	t.Run("refuses foreign files", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "contexts", "ordering", "notes.txt"), []byte("mine\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "extra.json"), []byte("{}\n"), 0o644))
		before := relTree(t, dir)
		_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.Error(t, err)
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
		var locs []string
		for _, p := range contract.ProblemsOf(err) {
			assert.Equal(t, CodeForeignFiles, p.Code)
			locs = append(locs, p.Location)
		}
		assert.Equal(t, []string{"contexts/ordering/notes.txt", "gen/extra.json"}, locs)
		assert.Equal(t, before, relTree(t, dir), "nothing removed")
	})
	t.Run("refuses links", func(t *testing.T) {
		for _, at := range []string{"glossary.yaml", "contexts/ordering/objects/money.yaml", "gen"} {
			t.Run(at, func(t *testing.T) {
				dir, d := checkoutDeps(t, nil)
				outside := filepath.Join(t.TempDir(), "victim")
				abs := filepath.Join(dir, at)
				require.NoError(t, os.Rename(abs, outside))
				require.NoError(t, os.Symlink(outside, abs))
				before, victim := relTree(t, dir), relTree(t, filepath.Dir(outside))
				_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
				require.Error(t, err, "a link among the project's paths refuses the delete")
				// A model file linked out of the project does not even load
				// (os.Root); a link delete would walk is project.linked_files.
				assert.Contains(t, []string{CodeLinkedFiles, model.CodeUnreadable}, codeOf(err))
				assert.Equal(t, before, relTree(t, dir), "nothing removed")
				assert.Equal(t, victim, relTree(t, filepath.Dir(outside)), "the link's target is untouched")
			})
		}
	})
	t.Run("a hostile manifest cannot reach outside gen", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		files := modeltest.OpenRoot(t, dir)
		man := gen.ReadManifest(files)
		require.NotNil(t, man)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "main.go"), []byte("package main\n"), 0o644))
		data, err := os.ReadFile(filepath.Join(dir, "gen", ".manifest"))
		require.NoError(t, err)
		hostile := strings.Replace(string(data), `"files": [`, `"files": [{"path": "src/main.go", "target": "openapi", "sha256": "`+strings.Repeat("0", 64)+`"},`, 1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", ".manifest"), []byte(hostile), 0o644))
		_, _ = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		got, err := os.ReadFile(filepath.Join(dir, "src", "main.go"))
		require.NoError(t, err)
		assert.Equal(t, "package main\n", string(got))
	})
}

func codeOf(err error) string {
	ps := contract.ProblemsOf(err)
	if len(ps) == 0 {
		return ""
	}
	return ps[0].Code
}

// relTree maps each file under dir, by slash path relative to it, to its
// bytes.
func relTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if e.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			out[filepath.ToSlash(rel)] = "-> " + target
			return err
		}
		data, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return out
}

// addOutput writes a generated file at p (outside gen/ too) and lists it
// in the manifest with the hash of listed (its bytes, unless edited).
func addOutput(t *testing.T, dir, p, content, listed string) {
	t.Helper()
	abs := filepath.Join(dir, filepath.FromSlash(p))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o644))
	mf := filepath.Join(dir, "gen", ".manifest")
	data, err := os.ReadFile(mf)
	require.NoError(t, err)
	var man gen.Manifest
	require.NoError(t, json.Unmarshal(data, &man))
	sum := sha256.Sum256([]byte(listed))
	man.Files = append(man.Files, gen.ManifestEntry{Path: p, Target: "openapi", SHA256: hex.EncodeToString(sum[:])})
	data, err = json.MarshalIndent(man, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(mf, data, 0o644))
}

// outputAt points the openapi target at out (outside gen/) and generates,
// so the manifest lists it with the bytes generating gives.
func outputAt(t *testing.T, dir string, d Deps, out string) {
	t.Helper()
	genSettings(t, dir, d, "  openapi:\n    output: "+out+"\n")
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(out)))
	require.NoError(t, err)
}

// genSettings appends a gen: section (its body given) to domainforge.yaml
// and generates every target.
func genSettings(t *testing.T, dir string, d Deps, body string) {
	t.Helper()
	pf := filepath.Join(dir, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, []byte("gen:\n"+body)...), 0o644))
	_, err = GenAll().Run(context.Background(), d, GenAllIn{Yes: true})
	require.NoError(t, err)
}

// A generated file under gen/ is the project's while it is as generated
// (manifest and hash); one outside gen/ only when generating the project
// now gives exactly it. Anything else listed outside gen/ is left in
// place and reported, never refused.
func TestProjectDelete_GeneratedFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("outside gen", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		outputAt(t, dir, d, "api/v1/openapi.yaml")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("keep\n"), 0o644))
		res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.NoError(t, err)
		assert.Contains(t, paths(res.Data.Files), "delete api/v1/openapi.yaml")
		assert.Contains(t, res.Data.Dirs, "api")
		assert.Contains(t, res.Data.Dirs, "api/v1")
		assert.Empty(t, res.Data.LeftBehind)
		assert.Equal(t, map[string]string{"README.md": "keep\n"}, relTree(t, dir))
	})
	t.Run("a directory with other files stays, and the dry run says so", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		outputAt(t, dir, d, "docs/api/openapi.yaml")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "README.md"), []byte("keep\n"), 0o644))
		dry, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
		require.NoError(t, err)
		assert.Contains(t, dry.Data.Dirs, "docs/api")
		assert.NotContains(t, dry.Data.Dirs, "docs", "docs keeps its README")
		res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout", Expect: dry.Data.Digest})
		require.NoError(t, err)
		assert.Equal(t, dry.Data.Dirs, res.Data.Dirs, "the dry run's directories are the real run's")
		assert.Equal(t, map[string]string{"docs/README.md": "keep\n"}, relTree(t, dir))
	})
	t.Run("a repository's file the manifest vouches for stays", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		const pkg = "{\"name\": \"shop\"}\n"
		addOutput(t, dir, "package.json", pkg, pkg) // listed, with its true hash
		res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.NoError(t, err)
		assert.Equal(t, []string{"package.json"}, res.Data.LeftBehind)
		assert.NotContains(t, paths(res.Data.Files), "delete package.json")
		assert.Equal(t, map[string]string{"package.json": pkg}, relTree(t, dir))
	})
	t.Run("an edited output outside gen stays", func(t *testing.T) {
		for name, rehash := range map[string]bool{"manifest stale": false, "manifest rewritten": true} {
			t.Run(name, func(t *testing.T) {
				dir, d := checkoutDeps(t, nil)
				outputAt(t, dir, d, "api/openapi.yaml")
				f := filepath.Join(dir, "api", "openapi.yaml")
				data, err := os.ReadFile(f)
				require.NoError(t, err)
				edited := string(data) + "# mine\n"
				if rehash {
					require.NoError(t, os.Remove(f))
					addOutput(t, dir, "api/openapi.yaml", edited, edited)
				} else {
					require.NoError(t, os.WriteFile(f, []byte(edited), 0o644))
				}
				res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
				require.NoError(t, err, "outside gen/ it is left, never refused")
				assert.Equal(t, []string{"api/openapi.yaml"}, res.Data.LeftBehind)
				assert.Equal(t, map[string]string{"api/openapi.yaml": edited}, relTree(t, dir))
			})
		}
	})
	t.Run("edited in gen", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		addOutput(t, dir, "gen/extra.json", "edited\n", "as generated\n")
		before := relTree(t, dir)
		_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
		require.Error(t, err)
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
		ps := contract.ProblemsOf(err)
		require.Len(t, ps, 1)
		assert.Equal(t, CodeChangedFiles, ps[0].Code)
		assert.Equal(t, "gen/extra.json", ps[0].Location)
		assert.Contains(t, ps[0].Hint, "gen all")
		_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		assert.Equal(t, CodeChangedFiles, codeOf(err))
		assert.Equal(t, before, relTree(t, dir), "nothing removed")
	})
	t.Run("a listed file through a link stays, its target untouched", func(t *testing.T) {
		dir, d := checkoutDeps(t, nil)
		outside := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(outside, "openapi.yaml"), []byte("x\n"), 0o644))
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "api")))
		addOutput(t, dir, "api/openapi.yaml", "x\n", "x\n")
		res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
		require.NoError(t, err)
		assert.Equal(t, []string{"api/openapi.yaml"}, res.Data.LeftBehind)
		got, err := os.ReadFile(filepath.Join(outside, "openapi.yaml"))
		require.NoError(t, err)
		assert.Equal(t, "x\n", string(got))
	})
}

// The delete removes what its dry run listed, or nothing.
func TestProjectDelete_Expect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	dry, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	require.NotEmpty(t, dry.Data.Digest)
	again, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, dry.Data.Digest, again.Data.Digest, "the digest is stable")

	g := filepath.Join(dir, "glossary.yaml")
	data, err := os.ReadFile(g)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(g, append(data, []byte("# edited\n")...), 0o644))
	before := relTree(t, dir)
	_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout", Expect: dry.Data.Digest})
	require.Error(t, err)
	assert.Equal(t, CodeChangedSinceDryRun, codeOf(err))
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	assert.Equal(t, before, relTree(t, dir), "nothing removed")

	now, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
	require.NoError(t, err)
	assert.NotEqual(t, dry.Data.Digest, now.Data.Digest)
	_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout", Expect: now.Data.Digest})
	require.NoError(t, err)
}

// A delete that fails part way says what remains, keeps what a retry
// needs to find the rest, and a retry finishes it.
func TestProjectDelete_RetryAfterPartialFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root removes files from a read-only directory")
	}
	ctx := context.Background()
	reg := &memProjects{}
	dir, d := checkoutDeps(t, reg)
	_, _ = reg.Touch(context.Background(), dir, "Checkout")
	objects := filepath.Join(dir, "contexts", "ordering", "objects")
	require.NoError(t, os.Chmod(objects, 0o555))
	t.Cleanup(func() { _ = os.Chmod(objects, 0o755) })

	_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	ps := contract.ProblemsOf(err)
	require.NotEmpty(t, ps)
	for _, p := range ps {
		assert.Equal(t, CodeNotRemoved, p.Code)
	}
	assert.Contains(t, ps[len(ps)-1].Message, "contexts/ordering/context.yaml")
	left := relTree(t, dir)
	assert.Contains(t, left, model.ProjectFile, "domainforge.yaml goes last")
	assert.Contains(t, left, "contexts/ordering/context.yaml", "kept while its objects remain")
	assert.NotContains(t, left, "contexts/payments/context.yaml", "the other context went")
	assert.NotContains(t, left, "gen/openapi.yaml", "generated files went first")
	assert.Len(t, reg.entries, 1, "not forgotten until it completes")

	require.NoError(t, os.Chmod(objects, 0o755))
	res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.NoError(t, err)
	assert.True(t, res.Data.Forgotten)
	assert.Empty(t, relTree(t, dir))
}

// A project that does not load is never deleted, whatever its shape: a
// context directory with objects but no context.yaml, made by hand, is
// refused and left alone (delete's own order never leaves that shape).
func TestProjectDelete_RefusesAProjectThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	junk := filepath.Join(dir, "contexts", "stray", "objects", "junk.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(junk), 0o755))
	require.NoError(t, os.WriteFile(junk, []byte("name: Junk\n"), 0o644))
	before := relTree(t, dir)
	_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.Error(t, err)
	assert.Equal(t, before, relTree(t, dir), "nothing removed")
}

// Outputs outside gen/ go first, while the whole model can say which are
// the project's: if one cannot be removed, nothing else is, and a retry
// (with the model whole) finishes.
func TestProjectDelete_OutsideOutputsFirst(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root removes files from a read-only directory")
	}
	ctx := context.Background()
	reg := &memProjects{}
	dir, d := checkoutDeps(t, reg)
	_, _ = reg.Touch(ctx, dir, "Checkout")
	genSettings(t, dir, d, "  openapi:\n    output: api/openapi.yaml\n  jsonschema:\n    output: api/schemas\n")
	schemas := filepath.Join(dir, "api", "schemas")
	require.NoError(t, os.Chmod(schemas, 0o555))
	t.Cleanup(func() { _ = os.Chmod(schemas, 0o755) })
	before := relTree(t, dir)

	_, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	ps := contract.ProblemsOf(err)
	assert.Contains(t, ps[len(ps)-1].Message, "nothing else was removed")
	after := relTree(t, dir)
	for p := range before {
		if strings.HasPrefix(p, "api/") {
			continue
		}
		assert.Contains(t, after, p, "only outputs outside gen/ went")
	}
	assert.Len(t, reg.entries, 1)

	require.NoError(t, os.Chmod(schemas, 0o755))
	res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.NoError(t, err)
	assert.Empty(t, res.Data.LeftBehind)
	assert.Empty(t, relTree(t, dir))
	assert.True(t, res.Data.Forgotten)
}

// Planning a delete generates the project only for a listed file outside
// gen/, and then once.
func TestProjectDelete_GeneratesOnlyWhenNeeded(t *testing.T) {
	t.Parallel()
	dir, d := checkoutDeps(t, nil)
	p, files, err := loadProject(d)
	require.NoError(t, err)
	pl, err := planDelete(files, p)
	require.NoError(t, err)
	assert.Zero(t, pl.regens, "nothing listed outside gen/")

	genSettings(t, dir, d, "  openapi:\n    output: api/openapi.yaml\n  jsonschema:\n    output: api/schemas\n")
	p, files, err = loadProject(d)
	require.NoError(t, err)
	pl, err = planDelete(files, p)
	require.NoError(t, err)
	assert.Equal(t, 1, pl.regens, "once for every file outside gen/")
}

// init --dry-run on a directory that does not exist lists what it would
// write, like duplicate's dry run, and makes nothing; the real run makes
// the directory and writes exactly those files, and a second run is
// project.exists. Without OpenFiles (nowhere to make it) it is not found.
func TestInit_DryRunInAMissingDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "new")
	d := regDeps(t, dir, nil)
	d.Files = func() (Files, error) {
		return nil, contract.Fail(contract.ExitNotFound, "project.not_found", "cannot open "+dir, "")
	}
	res, err := Init().Run(context.Background(), d, InitIn{Name: "Shop", Template: "crud", DryRun: true})
	require.NoError(t, err)
	assert.True(t, res.Data.DryRun)
	assert.Contains(t, paths(res.Data.Files), "create "+model.ProjectFile)
	_, err = os.Stat(dir)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	noOpen := d
	noOpen.OpenFiles = nil
	_, err = Init().Run(context.Background(), noOpen, InitIn{Name: "Shop", Template: "crud"})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err), "nowhere to make it")

	fresh := regDeps(t, dir, nil) // the same seed as the dry run's
	fresh.Files = d.Files
	real, err := Init().Run(context.Background(), fresh, InitIn{Name: "Shop", Template: "crud"})
	require.NoError(t, err)
	assert.Equal(t, paths(res.Data.Files), paths(real.Data.Files), "the dry run's files")
	assert.Equal(t, res.Data.URI, real.Data.URI, "its check minted none of the write's identities")
	_, err = os.Stat(filepath.Join(dir, model.ProjectFile))
	require.NoError(t, err)
	d.Files = func() (Files, error) { return modeltest.OpenRoot(t, dir), nil }
	_, err = Init().Run(context.Background(), d, InitIn{Name: "Shop"})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err), "a second init")
}

// An init into a missing directory that the template check refuses makes
// no directory.
func TestInit_MissingDirectoryRefusedMakesNothing(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "new")
	d := regDeps(t, dir, nil)
	d.Files = func() (Files, error) {
		return nil, contract.Fail(contract.ExitNotFound, "project.not_found", "cannot open "+dir, "")
	}
	_, err := Init().Run(context.Background(), d, InitIn{Name: "Shop", Namespace: "not a namespace"})
	require.Error(t, err)
	_, err = os.Stat(dir)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
