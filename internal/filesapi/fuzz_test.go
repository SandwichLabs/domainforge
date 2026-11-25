//go:build !js

package filesapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// Any body for any write call, with a live lease or not: an envelope,
// never a panic, never a server path, never a write outside the project,
// and the project's own files untouched (no body names a real target with
// its hash and a temp this lease wrote, so nothing may change them).
func FuzzWriteCalls(f *testing.F) {
	dir := f.TempDir()
	outside := f.TempDir()
	writeF(f, dir, "domainforge.yaml", "project:\n  name: Fuzz\n")
	writeF(f, dir, "contexts/a/context.yaml", "name: A\n")
	if err := os.Symlink(outside, filepath.Join(dir, "contexts/link")); err != nil {
		f.Fatal(err)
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
	post := func(call, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/files/"+id+"/"+call, strings.NewReader(body))
		req.Header.Set(filesapi.TokenHeader, "tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []string{"begin", "write", "rename", "remove", "end"} {
		f.Add(c, `{"path":"contexts/link/.x.0123456789abcdef.tmp","data":"AAAA","lease":"L"}`)
		f.Add(c, `{"from":"contexts/a/.context.yaml.0123456789abcdef.tmp","to":"contexts/a/context.yaml","if_match":"00","to_if_absent":true,"lease":"L"}`)
		f.Add(c, `{"path":"contexts/a","dir":true,"lease":"L"}`)
		f.Add(c, `{"stamp":"`+strings.Repeat("a", 200)+`"}`)
		f.Add(c, `{"path":"../../etc/.passwd.0123456789abcdef.tmp","data":"!!","lease":"L"}`)
	}
	calls := []string{"begin", "write", "rename", "remove", "end"}
	f.Fuzz(func(t *testing.T, call, body string) {
		if !slices.Contains(calls, call) {
			call = calls[len(call)%len(calls)]
		}
		// A live lease, so the fuzzed body reaches past the lease check:
		// "L" in the body is replaced with it.
		var st struct {
			Data filesapi.StampOut `json:"data"`
		}
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/files/"+id+"/stamp", nil)
		r.Header.Set(filesapi.TokenHeader, "tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		b, _ := json.Marshal(filesapi.BeginIn{Stamp: st.Data.Stamp})
		var bo struct {
			Data filesapi.BeginOut `json:"data"`
		}
		_ = json.Unmarshal(post("begin", string(b)).Body.Bytes(), &bo)
		defer post("end", `{"lease":"`+bo.Data.Lease+`"}`)
		body = strings.ReplaceAll(body, `"L"`, `"`+bo.Data.Lease+`"`)

		rec = post(call, body)
		out := rec.Body.String()
		if strings.Contains(out, dir) || strings.Contains(out, outside) {
			t.Fatalf("%s leaked a path: %s", call, out)
		}
		var env struct {
			OK *bool `json:"ok"`
		}
		if json.Unmarshal([]byte(out), &env) != nil || env.OK == nil || rec.Header().Get(filesapi.ExitHeader) == "" {
			t.Fatalf("%s: not an envelope (%d): %q", call, rec.Code, out)
		}
		if rec.Code >= 500 && rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d: %s", call, rec.Code, out)
		}
		if es, _ := os.ReadDir(outside); len(es) != 0 {
			t.Fatalf("%s wrote outside the project: %s", call, body)
		}
		for rel, want := range map[string]string{"domainforge.yaml": "project:\n  name: Fuzz\n", "contexts/a/context.yaml": "name: A\n"} {
			if got, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(got) != want {
				t.Fatalf("%s changed %s: %s", call, rel, body)
			}
		}
	})
}
