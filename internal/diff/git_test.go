//go:build !js

package diff

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// git apply accepts the diffs of a create, an update and a delete.
func TestUnified_GitApplies(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	write := func(name, data string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644))
	}
	write("update.yaml", "name: Order\nkind: aggregate\nfields: []\n")
	write("delete.yaml", "gone\nsoon")
	patch := Unified("a/update.yaml", "b/update.yaml", []byte("name: Order\nkind: aggregate\nfields: []\n"), []byte("name: Order\nkind: entity\nfields: []\naggregate: Cart"))
	patch += Unified("/dev/null", "b/create.yaml", nil, []byte("new\nfile\n"))
	patch += Unified("a/delete.yaml", "/dev/null", []byte("gone\nsoon"), nil)
	write("p.diff", patch)
	cmd := exec.Command("git", "apply", "--unsafe-paths", "p.diff")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", out, patch)
	got, err := os.ReadFile(filepath.Join(dir, "update.yaml"))
	require.NoError(t, err)
	require.Equal(t, "name: Order\nkind: entity\nfields: []\naggregate: Cart", string(got))
	got, err = os.ReadFile(filepath.Join(dir, "create.yaml"))
	require.NoError(t, err)
	require.Equal(t, "new\nfile\n", string(got))
	_, err = os.Stat(filepath.Join(dir, "delete.yaml"))
	require.True(t, os.IsNotExist(err))
}
