//go:build !js

package filesapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// recOpener records what the handler asks it to open and opens dir/path
// under a root of the test's (the native checks are store.Imports' own,
// tested there and in the bridge's parity).
type recOpener struct {
	mu    sync.Mutex
	asked []string
	root  string
}

func (o *recOpener) OpenRoot(projectDir, path string) (*os.Root, error) {
	o.mu.Lock()
	o.asked = append(o.asked, path)
	o.mu.Unlock()
	if o.root == "" {
		return nil, contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed, "import path "+path+" is outside the directories import_roots allows", "")
	}
	return os.OpenRoot(filepath.Join(o.root, filepath.FromSlash(strings.ReplaceAll(path, "../", ""))))
}

// The import's tree is only what model.Load reads (ImportScope), walked
// under the tree's rules; the scope's names are model's.
func TestImport_ScopeAndRules(t *testing.T) {
	assert.Equal(t, map[string]bool{
		model.ProjectFile: true, model.GlossaryFile: true, model.GlossaryDir: true,
		model.RequirementsFile: true, model.RequirementsDir: true, model.ContextsDir: true,
	}, filesapi.ImportScope)

	proj, lib := t.TempDir(), t.TempDir()
	write(t, proj, "domainforge.yaml", "project:\n  name: P\n")
	for rel, data := range map[string]string{
		"domainforge.yaml": "project:\n  name: Lib\n", "glossary.yaml": "terms: []\n", "contexts/a/context.yaml": "name: A\n",
		"contexts/.env": sentinel, "notes.txt": sentinel, "gen/openapi.yaml": sentinel, ".git/config": sentinel,
		"contexts/node_modules/x.js": sentinel,
	} {
		write(t, filepath.Join(lib, "lib"), rel, data)
	}
	ps, err := filesapi.OpenProjects([]string{proj}, filesapi.Roots{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ps[0].Close() })
	fh, err := filesapi.HandlerWithImports(ps, "tok", nil, &recOpener{root: lib})
	require.NoError(t, err)
	srv := httptest.NewServer(http.StripPrefix("/api/files", fh))
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/files/"+ps[0].ID+"/import?path="+url.QueryEscape("../lib"), nil)
	req.Header.Set(filesapi.TokenHeader, "tok")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, 200, resp.StatusCode)
	var env contract.Envelope[filesapi.TreeOut]
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	var files []string
	for _, f := range env.Data.Files {
		files = append(files, f.Path)
	}
	assert.ElementsMatch(t, []string{"domainforge.yaml", "glossary.yaml", "contexts/a/context.yaml"}, files)
	var skipped []string
	for _, s := range env.Data.Skipped {
		skipped = append(skipped, s.Path)
	}
	assert.ElementsMatch(t, []string{"contexts/.env", "contexts/node_modules"}, skipped)
	assert.NotEmpty(t, env.Data.Stamp)
}

// Any ?path= gets an envelope, never a server path, and the opener is
// asked only for a path of an entry's shape: a request can never name
// what no imports: entry could.
func FuzzImportPath(f *testing.F) {
	dir := f.TempDir()
	writeF(f, dir, "domainforge.yaml", "project:\n  name: Fuzz\n")
	ps, err := filesapi.OpenProjects([]string{dir}, filesapi.Roots{})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = ps[0].Close() })
	op := &recOpener{}
	fh, err := filesapi.HandlerWithImports(ps, "tok", nil, op)
	if err != nil {
		f.Fatal(err)
	}
	h := http.StripPrefix("/api/files", fh)
	for _, s := range []string{"../lib", "..", "/etc", "../../x", `..\x`, "a/../../b", "../con", "", "../a:b", strings.Repeat("../", 400)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		op.mu.Lock()
		op.asked = op.asked[:0]
		op.mu.Unlock()
		for _, route := range []string{"/import", "/import/stamp"} {
			req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/api/files/"+ps[0].ID+route+"?path="+url.QueryEscape(p), nil)
			if err != nil {
				return
			}
			req.Header.Set(filesapi.TokenHeader, "tok")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var env contract.Envelope[json.RawMessage]
			if json.Unmarshal(rec.Body.Bytes(), &env) != nil {
				t.Fatalf("%q: not an envelope: %s", p, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), dir) {
				t.Fatalf("%q leaked the server's path", p)
			}
		}
		op.mu.Lock()
		defer op.mu.Unlock()
		for _, a := range op.asked {
			if model.ImportPathFault(a) != "" {
				t.Fatalf("the opener was asked for %q, which no entry may hold", a)
			}
		}
	})
}
