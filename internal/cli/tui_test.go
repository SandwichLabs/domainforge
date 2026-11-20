//go:build !js

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Without a terminal the TUI refuses with a usage error, and domainforge
// alone prints help; a bad --workspace is caught first.
func TestTUI_NeedsATerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cases := []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"tui"}, 2, "tui.no_terminal"},
		{[]string{"tui", "--workspace", "nope"}, 2, "tui.bad_workspace"},
		{[]string{"tui", "--workspace", "Schema"}, 2, "tui.no_terminal"},
		{nil, 0, "Usage:"},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		args := append([]string{"--project", t.TempDir()}, tc.args...)
		if tc.code != 0 {
			args = append(args, "--json")
		}
		code := Run(context.Background(), args, &stdout, &stderr, Options{Build: testBuild, Interactive: true})
		assert.Equal(t, tc.code, code, "%v", tc.args)
		assert.Contains(t, stdout.String()+stderr.String(), tc.out, "%v", tc.args)
	}
}

// A session on another project resolves that project's configuration:
// its database settings rebuild the schema seam, a user-only key in its
// domainforge.yaml is the session's error (with the config problem), and
// a new directory whose session fails is not left behind.
func TestTUI_SessionResolvesItsProjectsConfig(t *testing.T) {
	isolate(t)
	first, other, bad := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(other, "domainforge.yaml"), "db:\n  dir: "+filepath.Join(other, "db")+"\n")
	writeFile(t, filepath.Join(bad, "domainforge.yaml"), "embed:\n  url: http://example.invalid\n")
	var dbDirs []string
	opts := Options{
		Build:     testBuild,
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		MakeDir:   func(dir string) error { return os.MkdirAll(dir, 0o755) },
		Seams: SchemaOnly(func(env Env) core.SchemaDB {
			dbDirs = append(dbDirs, env.Config.DB.Dir)
			return nil
		}),
	}
	a := newApp(opts, io.Discard, io.Discard)
	root := newRootCmd(a)
	root.SetArgs([]string{"version", "--project", first})
	require.NoError(t, root.ExecuteContext(context.Background()))
	session := a.tuiSession(root, a.deps)
	dbDirs = nil

	s, err := session(first, false)
	require.NoError(t, err)
	s.Close()
	assert.Empty(t, dbDirs, "the same configuration keeps the seams")

	s, err = session(other, false)
	require.NoError(t, err)
	s.Close()
	assert.Equal(t, []string{filepath.Join(other, "db")}, dbDirs, "the project's own db.dir")

	_, err = session(bad, false)
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "a config error, not a crash: %v", err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "embed.url")

	// A new directory: made, and removed again by Discard.
	base := t.TempDir()
	s, err = session(filepath.Join(base, "a", "b"), true)
	require.NoError(t, err)
	s.Close()
	s.Discard()
	entries, _ := os.ReadDir(base)
	assert.Empty(t, entries)
}
