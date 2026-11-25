//go:build !js

package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func writeProject(t *testing.T, dir, ns string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "contexts", "a"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "domainforge.yaml"), []byte("project: {name: X, namespace: "+ns+"}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "contexts", "a", "context.yaml"), []byte("name: A\n"), 0o644))
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	probs := contract.ProblemsOf(err)
	require.NotEmpty(t, probs, "%v", err)
	return probs[0].Code
}

func messageOf(err error) string {
	probs := contract.ProblemsOf(err)
	if len(probs) == 0 {
		return ""
	}
	return probs[0].Message
}

// The trust model (docs/project-format.md, Federation: imports, Who
// allows the read): only a directory under import_roots, never through a
// link, never a stat of anything outside.
func TestImports_TrustModel(t *testing.T) {
	base := t.TempDir()
	base, _ = filepath.EvalSymlinks(base)
	roots := filepath.Join(base, "roots")
	proj := filepath.Join(roots, "condo")
	writeProject(t, proj, "gov.condo")
	writeProject(t, filepath.Join(roots, "rlto"), "gov.rlto")
	writeProject(t, filepath.Join(base, "outside"), "gov.outside")
	im := NewImports([]string{roots})

	t.Run("a sibling under the root opens", func(t *testing.T) {
		d, err := im.Open(proj, "../rlto")
		require.NoError(t, err)
		defer func() { _ = d.Close() }()
		p, err := model.Load(d.FS)
		require.NoError(t, err)
		assert.Equal(t, "gov.rlto", p.Namespace)
	})

	t.Run("outside every root: one answer, whether or not it exists", func(t *testing.T) {
		_, err1 := im.Open(proj, "../../outside")
		_, err2 := im.Open(proj, "../../nothing-here")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err1))
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err2))
		assert.Equal(t, contract.ExitCode(err1), contract.ExitCode(err2))
		assert.Equal(t, messageOf(err1)[len("import path ../../outside"):], messageOf(err2)[len("import path ../../nothing-here"):])
	})

	t.Run("no roots allow nothing", func(t *testing.T) {
		_, err := NewImports(nil).Open(proj, "../rlto")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err))
	})

	t.Run("a root's prefix is not the root", func(t *testing.T) {
		writeProject(t, filepath.Join(base, "roots-evil"), "gov.evil")
		_, err := im.Open(proj, "../../roots-evil")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err))
	})

	t.Run("a link at the target or a parent refuses", func(t *testing.T) {
		require.NoError(t, os.Symlink(filepath.Join(base, "outside"), filepath.Join(roots, "linked")))
		_, err := im.Open(proj, "../linked")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err))
		require.NoError(t, os.Symlink(filepath.Join(roots, "rlto"), filepath.Join(roots, "inside-link")))
		_, err = im.Open(proj, "../inside-link")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err), "even a link that stays under the root")
		require.NoError(t, os.MkdirAll(filepath.Join(roots, "deep"), 0o755))
		require.NoError(t, os.Symlink(filepath.Join(roots, "rlto"), filepath.Join(roots, "deep", "sub")))
		_, err = im.Open(proj, "../deep/sub")
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err))
	})

	t.Run("a link inside the import is not read", func(t *testing.T) {
		writeProject(t, filepath.Join(roots, "sneaky"), "gov.sneaky")
		require.NoError(t, os.Symlink(filepath.Join(base, "outside", "contexts", "a", "context.yaml"),
			filepath.Join(roots, "sneaky", "glossary.yaml")))
		d, err := im.Open(proj, "../sneaky")
		require.NoError(t, err)
		defer func() { _ = d.Close() }()
		_, err = model.Load(d.FS)
		assert.Error(t, err)
		_, err = fs.ReadFile(d.FS, "glossary.yaml")
		assert.Error(t, err)
	})

	t.Run("the project's own link is resolved first", func(t *testing.T) {
		alias := filepath.Join(base, "alias")
		require.NoError(t, os.Symlink(proj, alias))
		d, err := im.Open(alias, "../rlto")
		require.NoError(t, err, "../ from the link is the real directory's parent")
		_ = d.Close()
	})

	t.Run("missing under a root is not_found", func(t *testing.T) {
		_, err := im.Open(proj, "../missing")
		assert.Equal(t, model.CodeImportNotFound, codeOf(t, err))
		require.NoError(t, os.WriteFile(filepath.Join(roots, "file"), []byte("x"), 0o644))
		_, err = im.Open(proj, "../file")
		assert.Equal(t, model.CodeImportNotFound, codeOf(t, err))
	})

	t.Run("bad paths never reach the disk", func(t *testing.T) {
		for _, p := range []string{"/etc", "..\\x", "../a:b", "../con", "../x.", "a/../../x", ""} {
			_, err := im.Open(proj, p)
			assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err), p)
		}
	})

	t.Run("a directory it cannot look into fails closed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads everything")
		}
		locked := filepath.Join(roots, "locked")
		writeProject(t, filepath.Join(locked, "p"), "gov.locked")
		require.NoError(t, os.Chmod(locked, 0o000))
		defer func() { _ = os.Chmod(locked, 0o755) }()
		_, err := im.Open(proj, "../locked/p")
		require.Error(t, err)
		assert.Equal(t, model.CodeImportNotAllowed, codeOf(t, err))
	})
}
