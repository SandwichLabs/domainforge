package model

import (
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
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
	fsys := modeltest.NewMemFS(map[string]string{ProjectFile: before})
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
	assert.Equal(t, want, string(fsys.Files[ProjectFile]))

	// Unchanged project and meta: the file is not touched, odd spacing and
	// all.
	const spaced = "project:\n    name: Shop\n    namespace: com.example.shop\n\n\nmeta:\n    uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n\noffline: true\n"
	fsys = modeltest.NewMemFS(map[string]string{ProjectFile: spaced})
	p, err = Load(fsys)
	require.NoError(t, err)
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	for _, c := range ch.Files {
		assert.NotEqual(t, ProjectFile, c.Path)
	}
	assert.Equal(t, spaced, string(fsys.Files[ProjectFile]))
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
	p.Gen[0].Output, p.Gen[0].BoolKeys = "gen/api.yaml", []string{"strict_responses"}
	got, err = renderProjectFile([]byte(cur), p)
	require.NoError(t, err)
	want := head + "gen:\n  openapi:\n    enabled: true # for now\n    settings:\n      # the API's own\n      api_version: 2.1.0 # bump on release\n      path_style: snake\n      strict_responses: true\n    output: gen/api.yaml\n"
	assert.Equal(t, want, string(got))

	// Removing every setting and the output removes settings:, and the
	// entry and gen: when nothing is left in them; the removed keys'
	// comments stay, on a neighbour.
	p.Gen[0].Settings, p.Gen[0].Output = nil, ""
	got, err = renderProjectFile([]byte(want), p)
	require.NoError(t, err)
	assert.Equal(t, head+"gen:\n  openapi:\n    enabled: true # for now\n    # the API's own\n    # bump on release\n", string(got))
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

// Only a yes/no setting (BoolKeys) is written as a YAML boolean; free
// text "true" stays a string, and a second render changes nothing.
func TestRenderProjectFile_GenBoolsOnlyForYesNo(t *testing.T) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
		Gen: []*GenTarget{{Name: "openapi", Settings: map[string]string{"api_version": "true", "strict_responses": "false"},
			BoolKeys: []string{"strict_responses"}}}}
	got, err := renderProjectFile([]byte(head), p)
	require.NoError(t, err)
	assert.Equal(t, head+"gen:\n  openapi:\n    settings:\n      api_version: \"true\"\n      strict_responses: false\n", string(got))
	again, err := renderProjectFile(got, p)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(again), "a second render is a no-op")
}

// commentLines are the comment lines of a YAML text, trimmed.
func commentLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if i := strings.Index(l, "#"); i >= 0 && !strings.Contains(l[:i], "df:") {
			out = append(out, strings.TrimSpace(l[i:]))
		}
	}
	return out
}

// Removing keys (unset) keeps the comments of the file: a comment at the
// end of the file, one above gen:, and the removed keys' own comments go
// to a neighbouring key, never lost.
func TestRenderProjectFile_GenRemovalKeepsComments(t *testing.T) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	cases := []string{
		head + "gen:\n  openapi:\n    settings:\n      pagination: offset\n# trailing EOF comment\n",
		head + "gen:\n  openapi:\n    settings:\n      pagination: offset\n\n# trailing EOF comment\n",
		head + "# above gen\ngen:\n  openapi:\n    settings:\n      pagination: offset\n# trailing EOF comment\n",
		head + "gen:\n  openapi:\n    settings:\n      pagination: offset # line\n      # foot in settings\n    # foot in openapi\n  # foot in gen\n\n# trailing EOF comment\n",
		head + "gen:\n  openapi:\n    output: gen/api.yaml # where\n    settings:\n      pagination: offset\n  # before jsonschema\n  jsonschema:\n    enabled: false\noffline: true # tool config\n# the end\n",
		head + "gen:\n  # head of openapi\n  openapi:\n    # head of settings\n    settings:\n      # head of pagination\n      pagination: offset\n",
	}
	for _, cur := range cases {
		p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
			Gen: []*GenTarget{{Name: "openapi"}}}
		if strings.Contains(cur, "jsonschema") {
			off := false
			p.Gen = append(p.Gen, &GenTarget{Name: "jsonschema", Enabled: &off})
		}
		got, err := renderProjectFile([]byte(cur), p)
		require.NoError(t, err, cur)
		assert.NotContains(t, string(got), "pagination:", cur)
		assert.ElementsMatch(t, commentLines(cur), commentLines(string(got)), "every comment survives:\n%s\n=>\n%s", cur, got)
		back := readGen(t, got)
		if o := back["openapi"]; o != nil {
			assert.Empty(t, o.Settings)
			assert.Empty(t, o.Output)
		}
		again, err := renderProjectFile(got, p)
		require.NoError(t, err)
		assert.Equal(t, string(got), string(again), "a second render is a no-op")
		// Another change re-encodes the file: the comments survive that too.
		p.Gen[0].Settings = map[string]string{"version": "3.1.1"}
		other, err := renderProjectFile(got, p)
		require.NoError(t, err)
		assert.ElementsMatch(t, commentLines(cur), commentLines(string(other)), "after another change:\n%s", other)
	}
}

// A gen: write normalises line endings and drops a byte order mark, as
// any write of domainforge.yaml does; comments stay.
func TestRenderProjectFile_GenCRLFAndBOM(t *testing.T) {
	const head = "project:\r\n  name: Shop\r\n  namespace: com.example.shop # ns\r\nmeta:\r\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\r\n"
	for _, cur := range []string{
		head + "gen:\r\n  openapi:\r\n    settings:\r\n      pagination: offset\r\n# end\r\n",
		"\ufeff" + head + "gen:\r\n  openapi:\r\n    settings:\r\n      pagination: offset\r\n# end\r\n",
		"\ufeff" + strings.ReplaceAll(head, "\r\n", "\n") + "# end\n",
	} {
		p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1",
			Gen: []*GenTarget{{Name: "openapi", Settings: map[string]string{"version": "3.1.1"}}}}
		got, err := renderProjectFile([]byte(cur), p)
		require.NoError(t, err)
		assert.NotContains(t, string(got), "\r")
		assert.False(t, strings.HasPrefix(string(got), "\ufeff"))
		assert.Contains(t, string(got), "# ns")
		assert.Contains(t, string(got), "# end")
		assert.Equal(t, map[string]string{"version": "3.1.1"}, readGen(t, got)["openapi"].Settings)
		fsys := modeltest.NewMemFS(map[string]string{ProjectFile: string(got)})
		_, err = Load(fsys)
		require.NoError(t, err)
	}
}

// renderProjectFile with any gen: change never panics; what it writes
// loads, holds the gen: asked for, keeps the other sections and is stable.
func FuzzRenderProjectFileGen(f *testing.F) {
	const head = "project:\n  name: Shop\n  namespace: com.example.shop\nmeta:\n  uri: df://com.example.shop#01M7N59SS6VRP4VDZM64HVR4P1\n"
	f.Add(head+"gen:\n  openapi:\n    settings:\n      pagination: offset\n# end\n", "pagination", "", "gen/x.yaml", true)
	f.Add(head+"# above\ngen:\n  openapi:\n    output: a.yaml # o\n", "version", "3.1.1", "", false)
	f.Add(head+"offline: true\ngen:\n  jsonschema:\n    enabled: false\n", "ids", "ulid", "", true)
	f.Add("\ufeff"+strings.ReplaceAll(head, "\n", "\r\n"), "api_version", "true", "o.json", false)
	f.Fuzz(func(t *testing.T, cur, key, val, output string, on bool) {
		doc, err := parseProjectFile([]byte(cur))
		if err != nil || len(doc.Content) == 0 {
			return
		}
		if _, err := Load(modeltest.NewMemFS(map[string]string{ProjectFile: cur})); err != nil {
			return
		}
		p := &Project{Name: "Shop", Namespace: "com.example.shop", ID: "01M7N59SS6VRP4VDZM64HVR4P1"}
		tg := &GenTarget{Name: "openapi", Enabled: &on, Output: output}
		if key != "" {
			tg.Settings = map[string]string{key: val}
		}
		p.Gen = []*GenTarget{tg}
		got, err := renderProjectFile([]byte(cur), p)
		if err != nil {
			return // a refusal (an anchor this change would drop) is fine
		}
		q, err := Load(modeltest.NewMemFS(map[string]string{ProjectFile: string(got)}))
		if err != nil {
			t.Fatalf("the result does not load: %v\n%s", err, got)
		}
		back := map[string]*GenTarget{}
		for _, g := range q.Gen {
			back[g.Name] = g
		}
		if !genTargetEqual(tg, back["openapi"]) {
			t.Fatalf("gen.openapi reads back differently:\n%s", got)
		}
		// The other sections are as they were.
		before, after := otherSections(t, []byte(cur)), otherSections(t, got)
		if before != after {
			t.Fatalf("non-gen sections changed:\n%s\n=>\n%s", before, after)
		}
		again, err := renderProjectFile(got, p)
		if err != nil || string(again) != string(got) {
			t.Fatalf("a second render changes it: %v\n%s\n=>\n%s", err, got, again)
		}
	})
}

// otherSections is the file without project:, meta: and gen:, re-encoded.
func otherSections(t *testing.T, data []byte) string {
	t.Helper()
	doc, err := parseProjectFile(data)
	if err != nil || len(doc.Content) == 0 {
		return ""
	}
	root := doc.Content[0]
	var keep []*yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i].Value; k != "project" && k != "meta" && k != "gen" {
			keep = append(keep, root.Content[i], root.Content[i+1])
		}
	}
	if len(keep) == 0 {
		return ""
	}
	out, err := yaml.Marshal(&yaml.Node{Kind: yaml.MappingNode, Content: keep})
	if err != nil {
		return err.Error()
	}
	return string(out)
}
