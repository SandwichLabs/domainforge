package core

import (
	"context"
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
func (m *memProjects) Touch(dir, name string) (ProjectEntry, error) {
	m.entries = slices.DeleteFunc(m.entries, func(e ProjectEntry) bool { return e.Path == dir })
	e := ProjectEntry{Path: dir, Name: name, LastOpened: "2026-01-01T00:00:00Z"}
	m.entries = append([]ProjectEntry{e}, m.entries...)
	return e, nil
}
func (m *memProjects) Update(dir string, change func(*ProjectEntry)) (ProjectEntry, bool, error) {
	for i := range m.entries {
		if m.entries[i].Path == dir {
			change(&m.entries[i])
			return m.entries[i], true, nil
		}
	}
	return ProjectEntry{}, false, nil
}
func (m *memProjects) Forget(dir string) (bool, error) {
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
		return openRoot(t, d), nil
	}
	return Deps{
		Files: func() (Files, error) { return open(dir, false) }, ProjectDir: dir, OpenFiles: open, Projects: reg,
		IDs: model.NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{3})),
	}
}

func TestTemplates_CommerceIsTheCheckoutExample(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	got, err := TemplateSource("commerce")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), "internal/core/templates/commerce.yaml must be a copy of examples/checkout/model.yaml")
}

// Every template inits to a project that validates with no errors and
// generates; a dry run lists exactly the files the real run writes.
func TestTemplates_ValidateAndGenerate(t *testing.T) {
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

			v, err := Validate().Run(ctx, d, EmptyIn{})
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

func TestProjectShow_CountsAndGeneration(t *testing.T) {
	dir, d := checkoutDeps(t, &memProjects{entries: nil})
	res, err := ProjectShow().Run(context.Background(), d, ProjectShowIn{Dir: dir})
	require.NoError(t, err)
	out := res.Data
	assert.Equal(t, "Checkout", out.Name)
	assert.Equal(t, ProjectCounts{Contexts: 2, Objects: 11, Machines: 1, Flows: 1, Rules: 2, Terms: 3, Requirements: 2}, out.Counts)
	require.NotNil(t, out.Generation)
	assert.Positive(t, out.Generation.Files)
	assert.False(t, out.Registered)
	assert.Len(t, out.Generators, 2)

	_, err = ProjectShow().Run(context.Background(), d, ProjectShowIn{Dir: filepath.Join(dir, "missing")})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

func TestProjectRegistryOps(t *testing.T) {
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
	ctx := context.Background()
	reg := &memProjects{}
	dir, d := checkoutDeps(t, reg)
	_, err := reg.Touch(dir, "Checkout")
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
func TestProjectDuplicate_NewIdentities(t *testing.T) {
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
	assert.Equal(t, "com.example.checkout-copy", res.Data.Namespace)
	_, err = os.Stat(filepath.Join(dest, "gen"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "generated files are not copied")
	require.Len(t, reg.entries, 1)
	assert.Equal(t, dest, reg.entries[0].Path)

	dd := regDeps(t, dest, reg)
	v, err := Validate().Run(ctx, dd, EmptyIn{})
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
	a, err := Export().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	b, err := Export().Run(ctx, dd, EmptyIn{})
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
	ctx := context.Background()
	t.Run("removes exactly the owned files", func(t *testing.T) {
		reg := &memProjects{}
		dir, d := checkoutDeps(t, reg)
		_, _ = reg.Touch(dir, "Checkout")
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
		files := openRoot(t, dir)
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
