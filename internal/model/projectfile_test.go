package model

import (
	"strings"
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
	for _, c := range ch.Files {
		assert.NotEqual(t, ProjectFile, c.Path)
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

// gen.<target>.enabled is the one gen: value the model writes: set where
// the model says, comments kept; nil leaves the file alone.
func TestRenderProjectFile_GenEnabled(t *testing.T) {
	on, off := true, false
	const cur = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\ngen:\n  openapi:\n    enabled: true # for now\n    output: gen/api.yaml\n"
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
		Gen: []*GenTarget{{Name: "openapi", Enabled: &on, Output: "gen/api.yaml"}, {Name: "jsonschema"}}}
	got, err := renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	assert.Equal(t, cur, string(got), "unchanged: byte for byte")

	p.Gen[0].Enabled, p.Gen[1].Enabled = &off, &off
	got, err = renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(cur, "true # for now", "false # for now", 1)+"  jsonschema:\n    enabled: false\n", string(got))
}

// readGen reads a rendered file's gen: back as Load does.
func readGen(t *testing.T, data []byte) map[string]*GenTarget {
	t.Helper()
	doc, err := parseProjectFile(data)
	require.NoError(t, err)
	return fileGen(doc.Content[0])
}

// gen set|unset: a target's output and settings are written where they
// differ, every other key and comment kept; what empties goes.
func TestRenderProjectFile_GenSettings(t *testing.T) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	const cur = head + "gen:\n  openapi:\n    enabled: true # for now\n    settings:\n      # the API's own\n      api_version: 2.0.0 # bump on release\n      path_style: snake\n"
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1"}
	on := true
	p.Gen = []*GenTarget{{Name: "openapi", Enabled: &on, Settings: map[string]string{"api_version": "2.0.0", "path_style": "snake"}}}

	got, err := renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	assert.Equal(t, cur, string(got), "unchanged: byte for byte")

	// A changed value keeps its comments; a new key goes at the end.
	p.Gen[0].Settings = map[string]string{"api_version": "2.1.0", "path_style": "snake", "strict_responses": "true"}
	p.Gen[0].Output = "gen/api.yaml"
	got, err = renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	want := head + "gen:\n  openapi:\n    enabled: true # for now\n    settings:\n      # the API's own\n      api_version: 2.1.0 # bump on release\n      path_style: snake\n      strict_responses: true\n    output: gen/api.yaml\n"
	assert.Equal(t, want, string(got))

	// Removing every setting and the output removes settings:, and the
	// entry and gen: when nothing is left in them.
	p.Gen[0].Settings, p.Gen[0].Output = nil, ""
	got, err = renderProjectFile([]byte(want), p)
	require.NoError(t, err)
	assert.Equal(t, head+"gen:\n  openapi:\n    enabled: true # for now\n", string(got))
	p.Gen[0].Enabled = nil
	only := head + "gen:\n  openapi:\n    settings:\n      version: 3.1.1\n"
	got, err = renderProjectFile([]byte(only), p)
	require.NoError(t, err)
	assert.Equal(t, head, string(got), "set then unset gives the file back")

	// A target with no entry gets one.
	p.Gen = append(p.Gen, &GenTarget{Name: "jsonschema", Settings: map[string]string{"ids": "ulid"}})
	got, err = renderProjectFile([]byte(head), p)
	require.NoError(t, err)
	assert.Equal(t, head+"gen:\n  jsonschema:\n    settings:\n      ids: ulid\n", string(got))
}

// Values YAML would read as something else are quoted, so each reads
// back as the string set.
func TestRenderProjectFile_GenSettingsAwkwardStrings(t *testing.T) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	for _, v := range []string{"null", "~", "1.0", "true", "false", "0x10", "yes", "a: b", "# x", "-", "'q'", `"dq"`, " lead", "trail ", "01", "1e3", ".inf", "[x]", "{x}", "&a", "*a", "!t", "%x", "@x", "`x", "ünïcode"} {
		p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
			Gen: []*GenTarget{{Name: "openapi", Settings: map[string]string{"api_version": v}}}}
		got, err := renderProjectFile([]byte(head), p)
		require.NoError(t, err, v)
		back := readGen(t, got)
		require.Contains(t, back, "openapi", v)
		assert.Equal(t, v, back["openapi"].Settings["api_version"], "%q reads back as written: %s", v, got)
	}
}

// A setting that is null in the file reads as empty; another change in
// the same mapping leaves it as written.
func TestRenderProjectFile_GenSettingsNullKept(t *testing.T) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	cur := head + "gen:\n  openapi:\n    settings:\n      server: null\n      version: 3.1.0\n"
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
		Gen: []*GenTarget{{Name: "openapi", Settings: map[string]string{"server": "", "version": "3.1.1"}}}}
	got, err := renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(cur, "3.1.0", "3.1.1", 1), string(got))
}

// Any change re-encodes the file: comments, key order and other keys
// stay, but indentation is normalised to two spaces and blank lines go
// (as for every model write of domainforge.yaml).
func TestRenderProjectFile_GenSettingsReencodes(t *testing.T) {
	cur := "project:\n    name: Shop\n    namespace: com.example.shop\n\nmeta:\n    uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n\noffline: true # tool config\ngen:\n    openapi:\n        settings:\n            version: 3.1.0\n"
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
		Gen: []*GenTarget{{Name: "openapi", Settings: map[string]string{"version": "3.1.1"}}}}
	got, err := renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	assert.Equal(t, "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\noffline: true # tool config\ngen:\n  openapi:\n    settings:\n      version: 3.1.1\n", string(got))
}
