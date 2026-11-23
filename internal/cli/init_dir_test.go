//go:build !js

package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

func initOpts() Options {
	return Options{
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		MakeDir:   func(dir string) error { return os.MkdirAll(dir, 0o755) },
		IDs:       seededIDs(3),
	}
}

// init --project DIR makes DIR (and its missing parents) when it does not
// exist, except on a dry run; the files are the dry run's, and the
// project validates.
func TestInit_MakesTheProjectDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "new")
	r := runWith(t, initOpts(), "init", "Shop", "--template", "crud", "--dry-run", "--project", dir, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	dry := envelope(t, r).Data
	_, err := os.Stat(filepath.Dir(dir))
	assert.ErrorIs(t, err, fs.ErrNotExist, "a dry run makes nothing")

	r = runWith(t, initOpts(), "init", "Shop", "--template", "crud", "--project", dir, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout+r.stderr)
	var dryOut, realOut core.InitOut
	require.NoError(t, json.Unmarshal(dry, &dryOut))
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &realOut))
	for i := range dryOut.Files {
		dryOut.Files[i].Diff = "" // only a dry run shows it
	}
	assert.Equal(t, dryOut.Files, realOut.Files)
	assert.Equal(t, dryOut.URI, realOut.URI)
	_, err = os.Stat(filepath.Join(dir, model.ProjectFile))
	require.NoError(t, err)
	r = runWith(t, initOpts(), "validate", "--project", dir, "--json")
	assert.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = runWith(t, initOpts(), "init", "Shop", "--project", dir, "--json")
	assert.Equal(t, contract.ExitConflict, r.code, "a second init: %s", r.stdout)
}

// init never makes a directory inside a symbolic link, and makes nothing
// when it refuses; a link to a directory that exists, named as DIR
// itself, is opened as before. A DIR that is a file is refused.
func TestInit_RefusesToMakeThroughALink(t *testing.T) {
	base := t.TempDir()
	elsewhere := filepath.Join(base, "elsewhere")
	require.NoError(t, os.Mkdir(elsewhere, 0o755))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(elsewhere, link))

	under := filepath.Join(link, "a", "new")
	for _, args := range [][]string{
		{"init", "Shop", "--dry-run", "--project", under}, // the dry run refuses as the write does
		{"init", "Shop", "--project", under},
		{"project", "duplicate", copyExample(t), under, "--dry-run"},
		{"project", "duplicate", copyExample(t), under},
	} {
		if args[0] == "project" {
			args = append(args, "--project", args[2])
		}
		r := runWith(t, initOpts(), append(args, "--json")...)
		assert.Equal(t, contract.ExitConflict, r.code, "%v: %s", args, r.stdout)
		assert.Equal(t, []string{core.CodeProjectLinkedDir}, problemCodes(envelope(t, r).Problems), "%v", args)
		entries, err := os.ReadDir(elsewhere)
		require.NoError(t, err)
		assert.Empty(t, entries, "%v made nothing through the link", args)
	}

	// Only the nearest existing name is checked: under a real directory
	// reached through the link, init makes the rest (a decision: links
	// further up, such as /home, are the system's).
	require.NoError(t, os.Mkdir(filepath.Join(elsewhere, "real"), 0o755))
	r := runWith(t, initOpts(), "init", "Shop", "--project", filepath.Join(link, "real", "new"), "--json")
	assert.Equal(t, contract.ExitOK, r.code, r.stdout)

	// A dangling link at DIR itself is not made through either.
	dangling := filepath.Join(base, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(base, "gone"), dangling))
	r = runWith(t, initOpts(), "init", "Shop", "--project", dangling, "--json")
	assert.NotEqual(t, contract.ExitOK, r.code, r.stdout)
	_, err := os.Lstat(filepath.Join(base, "gone"))
	assert.ErrorIs(t, err, fs.ErrNotExist)

	other := filepath.Join(base, "other")
	require.NoError(t, os.Mkdir(other, 0o755))
	named := filepath.Join(base, "named")
	require.NoError(t, os.Symlink(other, named))
	r = runWith(t, initOpts(), "init", "Shop", "--project", named, "--json")
	assert.Equal(t, contract.ExitOK, r.code, "an existing directory, named by a link: %s", r.stdout)

	file := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	for _, dir := range []string{file, filepath.Join(file, "sub")} {
		r = runWith(t, initOpts(), "init", "Shop", "--project", dir, "--json")
		assert.NotEqual(t, contract.ExitOK, r.code, r.stdout) // the config read refuses first
	}
	info, err := os.Lstat(file)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "the file is left as it was")
}

// A write that fails after init made the directory removes what it made.
func TestInit_FailedWriteRemovesMadeDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	base := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(base, "kept"), 0o755))
	dir := filepath.Join(base, "kept", "a", "b")
	opts := initOpts()
	opts.MakeDir = func(dir string) error {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.Chmod(dir, 0o555)
	}
	r := runWith(t, opts, "init", "Shop", "--project", dir, "--json")
	require.NotEqual(t, contract.ExitOK, r.code, r.stdout)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	_, err := os.Stat(filepath.Join(base, "kept", "a"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "the directories it made are gone")
	_, err = os.Stat(filepath.Join(base, "kept"))
	assert.NoError(t, err)
}
