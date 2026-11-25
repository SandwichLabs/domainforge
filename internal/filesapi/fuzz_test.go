//go:build !js

package filesapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

// Any request path, method and body gets an envelope (or a 304), never
// a panic, never a server path, never a skipped entry's bytes.
func FuzzHandler(f *testing.F) {
	dir := f.TempDir()
	for rel, data := range map[string]string{
		"domainforge.yaml": "project:\n  name: Fuzz\n", ".env": sentinel, "contexts/a/context.yaml": "name: A\n",
	} {
		writeF(f, dir, rel, data)
	}
	ps, err := filesapi.OpenProjects([]string{dir}, filesapi.Roots{})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = ps[0].Close() })
	fh, err := filesapi.Handler(ps, "tok", nil)
	if err != nil {
		f.Fatal(err)
	}
	h := http.StripPrefix("/api/files", fh)
	id := ps[0].ID
	for _, s := range []string{"/", "/" + id + "/tree", "/" + id + "/stamp", "/" + id + "/../tree", "/%2e%2e/tree",
		"/" + id + "/write", "/" + id + "//tree", "/" + strings.Repeat("a", 4096)} {
		f.Add("GET", s, "")
		f.Add("POST", s, `{"path":"../x","data":"AAAA"}`)
	}
	f.Fuzz(func(t *testing.T, method, p, body string) {
		if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \r\n\t#?") || len(method) == 0 ||
			strings.ContainsAny(method, " \r\n\t()<>@,;:\\\"/[]?={}") {
			return
		}
		req, err := http.NewRequest(method, "http://127.0.0.1/api/files"+p, strings.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set(filesapi.TokenHeader, "tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		out := rec.Body.String()
		if strings.Contains(out, dir) || leaks(out) {
			t.Fatalf("%s %s leaked: %s", method, p, out)
		}
		if rec.Code == http.StatusNotModified || rec.Code == http.StatusMovedPermanently || rec.Code == http.StatusTemporaryRedirect {
			return // StripPrefix's mux cleans a path with a redirect, before the API
		}
		var env struct {
			OK *bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil || env.OK == nil {
			t.Fatalf("%s %s: not an envelope (%d): %q", method, p, rec.Code, out)
		}
		if rec.Header().Get(filesapi.ExitHeader) == "" {
			t.Fatalf("%s %s: no exit header", method, p)
		}
	})
}

func writeF(f *testing.F, root, rel, data string) {
	f.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		f.Fatal(err)
	}
}
