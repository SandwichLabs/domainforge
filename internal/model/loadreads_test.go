package model

import (
	"io/fs"
	"sort"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openFS records every name opened (a file read or a directory listed).
type openFS struct {
	fs.FS
	mu     sync.Mutex
	opened map[string]bool
}

func (o *openFS) Open(name string) (fs.File, error) {
	o.mu.Lock()
	o.opened[name] = true
	o.mu.Unlock()
	return o.FS.Open(name)
}

// LoadReads is what Load opens: in each layout every file Load reads is
// one LoadReads names, and over both layouts every file LoadReads names
// is read; every directory Load lists is one it names (or the root).
func TestLoadReads_IsWhatLoadOpens(t *testing.T) {
	planted := map[string]string{
		"glossary.yaml":                   "terms:\n  - name: A\n",
		"glossary/main.yaml":              "terms:\n  - name: B\n",
		"glossary/Bad.yaml":               "x",
		"glossary/notes.txt":              "x",
		"glossary/sub/x.yaml":             "x",
		"requirements.yaml":               "requirements: []\n",
		"requirements/core.yaml":          "requirements: []\n",
		"requirements/x.yml":              "x",
		"contexts/a/context.yaml":         "name: A\n",
		"contexts/a/objects/o.yaml":       "name: O\nkind: entity\n",
		"contexts/a/objects/x.yml":        "x",
		"contexts/a/objects/readme.md":    "x",
		"contexts/a/objects/sub/x.yaml":   "x",
		"contexts/a/flows/f.yaml":         "name: F\n",
		"contexts/a/flows/notes.txt":      "x",
		"contexts/a/notes.txt":            "x",
		"contexts/a/gen/x.yaml":           "x",
		"contexts/stray.yaml":             "x",
		"contexts/b/objects/README":       "x",
		"contexts/c/context.yaml":         "name: C\n",
		"gen/openapi.yaml":                "x",
		"notes.txt":                       "x",
		"domainforge.local.yaml":          "x",
		"contexts/a/context.yaml.orig":    "x",
		"contexts/a/objects/o.yaml.bak":   "x",
		"requirements/core.yaml/x":        "x",
		"contexts/a/objects/deep/o2.yaml": "x",
	}
	delete(planted, "requirements/core.yaml/x") // a name cannot be a file and a directory
	want := map[string]bool{}
	for f := range planted {
		if LoadReads(f, false, false) {
			want[f] = true
		}
	}
	read := map[string]bool{}
	for _, layout := range []string{"", "layout:\n  glossary: dir\n  requirements: dir\n"} {
		files := map[string][]byte{ProjectFile: []byte("project:\n  name: P\n  namespace: x.p\n" + layout)}
		for f, d := range planted {
			files[f] = []byte(d)
		}
		o := &openFS{FS: MapFS(files), opened: map[string]bool{}}
		_, err := Load(o)
		require.NoError(t, err, layout)
		for name := range o.opened {
			if _, isFile := files[name]; isFile {
				assert.True(t, LoadReads(name, false, false), "Load read %s, which LoadReads leaves out (%q)", name, layout)
				read[name] = true
			} else if name != "." {
				// A directory listed, or a name tried that is not there.
				assert.True(t, LoadReads(name, true, false) || LoadReads(name, false, false), "Load opened %s, which LoadReads leaves out (%q)", name, layout)
			}
		}
	}
	delete(read, ProjectFile)
	keys := func(m map[string]bool) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	assert.Equal(t, keys(want), keys(read), "over both layouts, what LoadReads names is what Load reads")

	// A folding disk opens the fixed names in any case; the names Load
	// picks from a listing are matched as listed.
	assert.True(t, LoadReads("Contexts/a/Context.YAML", false, true))
	assert.False(t, LoadReads("Contexts/a/context.yaml", false, false))
	assert.False(t, LoadReads("contexts/a/objects/o.YAML", false, true))
	assert.False(t, LoadReads("glossary/Main.yaml", false, true))
}

// ProjectFileImports are Load's entries, paths as written; a file that
// does not load declares none.
func TestProjectFileImports(t *testing.T) {
	is, err := ProjectFileImports([]byte("project:\n  name: P\n  namespace: x.p\nimports:\n  - name: A\n    path: \"../a\"\n    namespace: x.a\n  - name: B\n    path: ..\n    namespace: x.b\n"))
	require.NoError(t, err)
	require.Len(t, is, 2)
	assert.Equal(t, "../a", is[0].Path)
	assert.Equal(t, "..", is[1].Path)
	for _, bad := range []string{"project: [\n", "imports: []\n", "project:\n  name: P\n  nme: typo\n"} {
		_, err := ProjectFileImports([]byte(bad))
		assert.Error(t, err, bad)
	}
}
