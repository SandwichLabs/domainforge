//go:build unix

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/projects"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// before is the project search as main wired it before core.SearchFS
// (the closure, verbatim): options' search must find what it found.
func before(home string) func(start string) core.ProjectSearch {
	open := func(dir string) (core.Files, error) { return store.Open(dir) }
	realPath := func(dir string) string {
		if c, err := projects.Canon(dir); err == nil {
			return c
		}
		return dir
	}
	return func(start string) core.ProjectSearch {
		return core.FindProject(core.FindIn{Start: start, Home: home, Open: open, RealPath: realPath,
			Trusted: store.Trust(start), Read: store.ReadTrusted(start), SameDir: store.SameDir})
	}
}

func funcPtr(f any) uintptr { return reflect.ValueOf(f).Pointer() }

func TestOptions_SearchIsTheOldWiring(t *testing.T) {
	opts := options(buildinfo.Info{})
	home, _ := os.UserHomeDir()
	assert.Equal(t, home, opts.Home)
	assert.Equal(t, funcPtr(store.Trust), funcPtr(opts.Trust))
	assert.Equal(t, funcPtr(store.ReadTrusted), funcPtr(opts.ReadTrusted))
	assert.Equal(t, funcPtr(store.SameDir), funcPtr(opts.SameDir))
	require.NotNil(t, opts.FindProject)

	// The search itself, over trees covering each way it ends: the start,
	// a parent, a work tree's root, a parent's link, FIFO, user-only key,
	// a config-only parent passed over.
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	top := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(top, ".git"), 0o755))
	project := "project:\n  name: P\n  namespace: com.example.p\n  schemaorg_version: \"30.1\"\n"
	write := func(p, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	write(filepath.Join(top, "found", "domainforge.yaml"), project)
	require.NoError(t, os.MkdirAll(filepath.Join(top, "found", "a", "b"), 0o755))
	write(filepath.Join(top, "here", "domainforge.yaml"), project)
	write(filepath.Join(top, "cfg", "domainforge.yaml"), "output: json\n")
	require.NoError(t, os.MkdirAll(filepath.Join(top, "cfg", "sub"), 0o755))
	write(filepath.Join(top, "useronly", "domainforge.yaml"), project+"db:\n  url: https://x\n")
	require.NoError(t, os.MkdirAll(filepath.Join(top, "useronly", "sub"), 0o755))
	write(filepath.Join(root, "elsewhere.yaml"), project)
	require.NoError(t, os.MkdirAll(filepath.Join(top, "link", "sub"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere.yaml"), filepath.Join(top, "link", "domainforge.yaml")))
	require.NoError(t, os.MkdirAll(filepath.Join(top, "fifo", "sub"), 0o755))
	require.NoError(t, syscall.Mkfifo(filepath.Join(top, "fifo", "domainforge.yaml"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(top, "none", "x"), 0o755))

	old := before(home)
	for _, start := range []string{
		filepath.Join(top, "found", "a", "b"), filepath.Join(top, "found"), filepath.Join(top, "here"),
		filepath.Join(top, "cfg", "sub"), filepath.Join(top, "useronly", "sub"), filepath.Join(top, "link", "sub"),
		filepath.Join(top, "fifo", "sub"), filepath.Join(top, "none", "x"), top,
	} {
		want, got := old(start), opts.FindProject(start)
		assert.Equal(t, want, got, start)
		assert.Equal(t, want.Data, got.Data, start)
	}
	// The cases above reach each verdict, so an equal result is not two
	// empty ones.
	assert.True(t, old(filepath.Join(top, "found", "a", "b")).Above)
	assert.Contains(t, old(filepath.Join(top, "link", "sub")).Stop, "is not a regular file")
	assert.Contains(t, old(filepath.Join(top, "useronly", "sub")).Stop, "db.url")
}
