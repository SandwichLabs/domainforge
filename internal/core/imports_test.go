package core

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// fakeOpener serves imports from memory, by path.
type fakeOpener map[string]fs.FS

func (f fakeOpener) Open(_, path string) (*ImportDir, error) {
	fsys, ok := f[path]
	if !ok {
		return nil, contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed, "import path "+path+" is outside the directories import_roots allows", "")
	}
	return &ImportDir{FS: fsys}, nil
}

func importingProject(entries string) Files {
	return modeltest.NewMemFS(map[string]string{
		"domainforge.yaml": "project: {name: Condo, namespace: gov.condo}\nimports:\n" + entries,
	})
}

func entry(name, path, ns string) string {
	return "  - {name: " + name + ", path: " + path + ", namespace: " + ns + "}\n"
}

func projectFS(ns string, extra map[string]string) fstest.MapFS {
	m := fstest.MapFS{"domainforge.yaml": {Data: []byte("project: {name: X, namespace: " + ns + "}\n")}}
	for k, v := range extra {
		m[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return m
}

// listed is import list's states, but loaded.
func listed(t *testing.T, files Files, op ImportOpener) []string {
	t.Helper()
	d := Deps{Files: func() (Files, error) { return files, nil }, Imports: op}
	res, err := ImportList().Run(context.Background(), d, EmptyIn{})
	require.NoError(t, err)
	var out []string
	for _, v := range res.Data.Imports {
		if v.State != "loaded" {
			out = append(out, v.State)
		}
	}
	return out
}

func importCodes(probs []contract.Problem) []string {
	var out []string
	for _, p := range probs {
		if strings.HasPrefix(p.Code, "import.") {
			out = append(out, p.Code)
		}
	}
	return out
}

func TestLoadImports_Checks(t *testing.T) {
	t.Parallel()
	big := projectFS("gov.big", nil)
	for i := range MaxImportFiles + 1 {
		big[fmt.Sprintf("contexts/c%05d/context.yaml", i)] = &fstest.MapFile{Data: []byte(fmt.Sprintf("name: C%05d\n", i))}
	}
	bomb := projectFS("gov.bomb", map[string]string{
		"glossary.yaml": "a: &a [x, x, x, x]\nb: &b [*a, *a, *a, *a]\nterms: [*b, *b]\n",
	})
	dup := projectFS("gov.dup", map[string]string{
		"contexts/a/context.yaml": "name: A\n", "contexts/b/context.yaml": "name: A\n",
	})
	op := fakeOpener{
		"../ok": projectFS("gov.ok", nil), "../wrong": projectFS("gov.other", nil), "../self": projectFS("gov.condo", nil),
		"../big": big, "../bomb": bomb, "../dup": dup, "../empty": fstest.MapFS{"x": {Data: []byte("x")}},
		"../again": projectFS("gov.ok", nil),
	}
	for _, tc := range []struct{ entry, want string }{
		{entry("Ok", "../ok", "gov.ok"), ""},
		{entry("Out", "../out", "gov.out"), model.CodeImportNotAllowed},
		{entry("Wrong", "../wrong", "gov.wrong"), model.CodeImportNamespace},
		{entry("Self", "../self", "gov.condo"), model.CodeImportSelf},
		{entry("Big", "../big", "gov.big"), model.CodeImportTooLarge},
		{entry("Bomb", "../bomb", "gov.bomb"), model.CodeImportUnreadable},
		{entry("Dup", "../dup", "gov.dup"), model.CodeImportUnreadable},
		{entry("Empty", "../empty", "gov.empty"), model.CodeImportNotFound},
		{entry("Ok", "../ok", "gov.ok") + entry("Again", "../again", "gov.ok"), model.CodeImportDuplicate},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			got := listed(t, importingProject(tc.entry), op)
			if tc.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, []string{tc.want}, got)
		})
	}
}

func TestLoadImports_UnavailableWithoutASeam(t *testing.T) {
	t.Parallel()
	files := modeltest.NewMemFS(map[string]string{
		"domainforge.yaml":                 "project: {name: Condo, namespace: gov.condo}\nimports:\n" + entry("Ok", "../ok", "gov.ok"),
		"contexts/units/context.yaml":      "name: Units\n",
		"contexts/units/objects/unit.yaml": "name: Unit\nkind: value_object\nrequirements: ['Ok:REQ-001']\n",
	})
	d := Deps{Files: func() (Files, error) { return files, nil }}
	res, err := Validate().Run(context.Background(), d, ValidateIn{})
	require.NoError(t, err)
	assert.Equal(t, []string{model.CodeImportUnavailable}, importCodes(res.Problems), "one warning, the reference not reported")
}

func TestLoadImports_OnlyWhatTheModelNames(t *testing.T) {
	t.Parallel()
	opened := map[string]int{}
	op := countingOpener{fakeOpener{"../a": projectFS("gov.a", nil), "../b": projectFS("gov.b", nil)}, opened}
	files := modeltest.NewMemFS(map[string]string{
		"domainforge.yaml":                 "project: {name: Condo, namespace: gov.condo}\nimports:\n" + entry("A", "../a", "gov.a") + entry("B", "../b", "gov.b"),
		"contexts/units/context.yaml":      "name: Units\n",
		"contexts/units/objects/unit.yaml": "name: Unit\nkind: value_object\nrequirements: ['A:REQ-001']\n",
	})
	d := Deps{Files: func() (Files, error) { return files, nil }, Imports: op}
	_, err := Export().Run(context.Background(), d, ExportIn{})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"../a": 1}, opened, "an import nothing names is not read")
}

type countingOpener struct {
	fakeOpener
	n map[string]int
}

func (c countingOpener) Open(dir, path string) (*ImportDir, error) {
	c.n[path]++
	return c.fakeOpener.Open(dir, path)
}

// The caps count what all of one operation's imports read, each file once.
func TestLoadImports_CapsAtTheBoundary(t *testing.T) {
	t.Parallel()
	op := fakeOpener{
		"../a": projectFS("gov.a", map[string]string{"contexts/x/context.yaml": "name: X\n", "glossary.yaml": "terms: []\n"}),
		"../b": projectFS("gov.b", map[string]string{"contexts/y/context.yaml": "name: Y\n", "glossary.yaml": "terms: []\n"}),
	}
	load := func(caps *importCaps, entries string) *model.Project {
		files := importingProject(entries)
		p, err := model.Load(files)
		require.NoError(t, err)
		loadImports(Deps{Imports: op, importCaps: caps}, p, files, p.Imports)
		return p
	}
	p := load(nil, entry("A", "../a", "gov.a"))
	require.True(t, p.Imports[0].Loaded())
	n, size := p.Imports[0].ReadFiles, p.Imports[0].ReadBytes
	require.Positive(t, n)
	require.Positive(t, size)

	assert.True(t, load(&importCaps{files: n, bytes: size}, entry("A", "../a", "gov.a")).Imports[0].Loaded(), "at the caps")
	for _, caps := range []*importCaps{{files: n - 1, bytes: size}, {files: n, bytes: size - 1}} {
		q := load(caps, entry("A", "../a", "gov.a"))
		require.NotNil(t, q.Imports[0].Problem)
		assert.Equal(t, model.CodeImportTooLarge, q.Imports[0].Problem.Code, "%+v", caps)
	}
	// Both imports together count: room for one and a half.
	q := load(&importCaps{files: n + n/2, bytes: 4 * size}, entry("A", "../a", "gov.a")+entry("B", "../b", "gov.b"))
	assert.True(t, q.Imports[0].Loaded())
	require.NotNil(t, q.Imports[1].Problem)
	assert.Equal(t, model.CodeImportTooLarge, q.Imports[1].Problem.Code)
	// And across two loads in one operation (the second sees the first).
	files := importingProject(entry("A", "../a", "gov.a") + entry("B", "../b", "gov.b"))
	s, err := model.Load(files)
	require.NoError(t, err)
	d := Deps{Imports: op, importCaps: &importCaps{files: n + n/2, bytes: 4 * size}}
	loadImports(d, s, files, s.Imports[:1])
	loadImports(d, s, files, s.Imports[1:])
	require.NotNil(t, s.Imports[1].Problem)
	assert.Equal(t, model.CodeImportTooLarge, s.Imports[1].Problem.Code)
}
