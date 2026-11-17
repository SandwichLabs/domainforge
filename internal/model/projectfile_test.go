package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// domainforge.yaml is shared with tool config: Save edits project: and
// meta: and keeps every other key and comment.
func TestSave_EditsOnlyProjectAndMetaInDomainforgeYAML(t *testing.T) {
	const before = `# Head comment for the file.
project:
  name: Shop # trailing comment on name
  # a comment above namespace
  namespace: com.example.shop
embed:
  model: embeddinggemma # which model
db:
  auto_pull: false
# Foot comment.
`
	fsys := newMemFS(map[string]string{ProjectFile: before})
	p, err := Load(fsys)
	require.NoError(t, err)
	p.Name = "Shop Floor"
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)

	want := `# Head comment for the file.
project:
  name: Shop Floor # trailing comment on name
  # a comment above namespace
  namespace: com.example.shop
meta: # written by DomainForge; do not edit
  uri: df://com.example.shop#` + p.ID + `
embed:
  model: embeddinggemma # which model
db:
  auto_pull: false
# Foot comment.
`
	assert.Equal(t, want, string(fsys.files[ProjectFile]))

	// Unchanged project and meta: the file is not touched, odd spacing and
	// all.
	const spaced = "project:\n    name: Shop\n    namespace: com.example.shop\n\n\nmeta:\n    uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n\noffline: true\n"
	fsys = newMemFS(map[string]string{ProjectFile: spaced})
	p, err = Load(fsys)
	require.NoError(t, err)
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	for _, w := range ch.Writes {
		assert.NotEqual(t, ProjectFile, w.Path)
	}
	assert.Equal(t, spaced, string(fsys.files[ProjectFile]))
}

func TestRenderProjectFile_CreatesAndUpdates(t *testing.T) {
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1"}
	got, err := renderProjectFile(nil, p)
	require.NoError(t, err)
	assert.Equal(t, "project:\n  name: Shop\n  namespace: com.example.shop\nmeta: # written by DomainForge; do not edit\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n", string(got))

	// Tool config only (init in a directory that already has one): project:
	// goes first, meta: after it.
	got, err = renderProjectFile([]byte("offline: true # stay local\n"), p)
	require.NoError(t, err)
	assert.Equal(t, "project:\n  name: Shop\n  namespace: com.example.shop\nmeta: # written by DomainForge; do not edit\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\noffline: true # stay local\n", string(got))

	// A namespace change rewrites the URI authority; an emptied
	// schemaorg_version is removed.
	p.Namespace, p.SchemaorgVersion = "org.example.shop", ""
	got, err = renderProjectFile([]byte("project:\n  name: Shop\n  namespace: com.example.shop\n  schemaorg_version: \"30.1\"\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"), p)
	require.NoError(t, err)
	assert.Equal(t, "project:\n  name: Shop\n  namespace: org.example.shop\nmeta:\n  uri: df://org.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n", string(got))
}
