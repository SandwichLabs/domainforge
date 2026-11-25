package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A project directory's name is what testdata/project-dirs.json says,
// through otherDir (web's TestJSNameRules holds opfs.js's and
// projects.js's NAME to the same file).
func TestProjectDirVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "project-dirs.json"))
	require.NoError(t, err)
	var v struct {
		ProjectDir []struct {
			In string `json:"in"`
			OK bool   `json:"ok"`
		} `json:"projectDir"`
	}
	require.NoError(t, json.Unmarshal(raw, &v))
	require.NotEmpty(t, v.ProjectDir)
	for _, c := range v.ProjectDir {
		assert.Equal(t, c.OK, otherDir.MatchString("/projects/"+c.In), "%q", c.In)
	}
}
