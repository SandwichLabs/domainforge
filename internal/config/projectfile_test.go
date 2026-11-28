package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProjectFault(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		"project: {name: P}\n":                       "",
		"project: {name: P}\noutput: json\n":         "",
		"project: {name: P}\noutput: xml\n":          "output",
		"project: {name: P}\ntui:\n  theme: neon\n":  "tui.theme",
		"project: {name: P}\ndb:\n  url: http://x\n": "db.url",
		"project: {name: P}\noffline: maybe\n":       "offline",
		"project: {name: P}\noutput: null\n":         "",
		"project: {name: P}\nembed:\n  model: big\n": "",
		"project: {name: P}\nimport_roots: /srv/x\n": "import_roots",
	} {
		got, err := ProjectFault([]byte(body))
		require.NoError(t, err, body)
		assert.Equal(t, want, got, body)
	}
}

// Load reads the project file through ReadProject: an error there (a FIFO,
// a link leaving the project, a file over the cap) is config.invalid
// naming the file, and a missing file is no layer.
func TestLoad_ReadsTheProjectFileThroughReadProject(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	src := Sources{ProjectDir: dir, ReadProject: func() ([]byte, bool, error) {
		return nil, true, errors.New("domainforge.yaml is not a regular file")
	}}
	_, err := Load(viper.New(), src)
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(dir, ProjectFile))
	assert.Contains(t, err.Error(), "not a regular file")

	src.ReadProject = func() ([]byte, bool, error) { return nil, false, nil }
	_, err = Load(viper.New(), src)
	require.NoError(t, err)

	src.ReadProject = func() ([]byte, bool, error) { return []byte("embed:\n  model: from-project\n"), true, nil }
	cfg, err := Load(viper.New(), src)
	require.NoError(t, err)
	assert.Equal(t, "from-project", cfg.Embed.Model)

	// Explain and FindPaths read through it too.
	settings, _ := Explain(src, nil)
	for _, s := range settings {
		if s.Key == "embed.model" {
			assert.Equal(t, SourceProject, s.Source)
		}
	}
	assert.True(t, FindPaths(src).ProjectExists)
}

func TestReadProjectFS_CapAndLinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "x.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("output: json\n"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, ProjectFile)))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	_, exists, err := ReadProjectFS(root.FS())
	assert.True(t, exists)
	assert.Error(t, err, "a link leaving the project does not read")

	big := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(big, ProjectFile), []byte(strings.Repeat("#", MaxProjectFile+1)), 0o644))
	_, _, err = ReadProjectFS(os.DirFS(big))
	assert.ErrorContains(t, err, "over")
}
