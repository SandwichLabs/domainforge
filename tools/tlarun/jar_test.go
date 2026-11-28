package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/ghrelease"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testToken = "tok-secret-123"

// fakeMirror is the GitHub API and a storage host, both TLS: the release
// lists the asset, the asset redirects to storage, which serves jar.
type fakeMirror struct {
	api, storage *httptest.Server
	mu           sync.Mutex
	calls        []string
	jar          []byte
	releaseCode  int // 0: 200
	releaseHdr   map[string]string
	assetCode    int // 0: the redirect to storage
	storageCode  int // 0: 200
	fail5xx      int // the asset answers 503 this many times first
	noAsset      bool
}

func newFakeMirror(t *testing.T, jar []byte) *fakeMirror {
	t.Helper()
	f := &fakeMirror{jar: jar}
	f.storage = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record("storage", r)
		if f.storageCode != 0 {
			w.WriteHeader(f.storageCode)
			return
		}
		_, _ = w.Write(f.jar)
	}))
	f.api = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record("api", r)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/repos/SandwichLabs/domainforge/releases/tags/tools-v1":
			if f.releaseCode != 0 {
				for k, v := range f.releaseHdr {
					w.Header().Set(k, v)
				}
				w.WriteHeader(f.releaseCode)
				return
			}
			name := "tla2tools.jar"
			if f.noAsset {
				name = "other.jar"
			}
			fmt.Fprintf(w, `{"id": 1, "assets": [{"id": 7, "name": "notes.txt"}, {"id": 42, "name": %q}]}`, name)
		case r.URL.Path == "/repos/SandwichLabs/domainforge/releases/assets/42":
			if f.assetCode != 0 {
				w.WriteHeader(f.assetCode)
				return
			}
			if f.fail5xx > 0 {
				f.fail5xx--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			http.Redirect(w, r, f.storage.URL+"/blob/tla2tools.jar", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.api.Close)
	t.Cleanup(f.storage.Close)
	return f
}

func (f *fakeMirror) record(host string, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, host+" "+r.URL.Path+" auth="+r.Header.Get("Authorization")+" accept="+r.Header.Get("Accept"))
}

func (f *fakeMirror) source(token string) jarSource {
	s := jarSource{api: f.api.URL, token: func(context.Context) string { return token }}
	c := f.api.Client() // trusts httptest's certificate, which storage shares
	c.CheckRedirect = s.checkRedirect
	s.client = c
	return s
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// A source that fails the test when used: nothing may be downloaded.
func noSource(t *testing.T) jarSource {
	return jarSource{api: "https://unused.invalid", client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("the network was used")
		return nil, fmt.Errorf("no network in this test")
	})}, token: func(context.Context) string { return "" }}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJarCache(t *testing.T) {
	got, err := jarCache(func(k string) string { return map[string]string{"XDG_CACHE_HOME": "/c"}[k] }, "abc")
	require.NoError(t, err)
	assert.Equal(t, filepath.FromSlash("/c/domainforge-tla/abc/tla2tools.jar"), got, "keyed by the SHA, shared by every checkout")
}

func TestResolveJar_Local(t *testing.T) {
	jar := []byte("the pinned jar")
	want := sha(jar)
	ctx := t.Context()

	t.Run("the cache", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), want, "tla2tools.jar")
		require.NoError(t, os.MkdirAll(filepath.Dir(cache), 0o755))
		require.NoError(t, os.WriteFile(cache, jar, 0o644))
		got, err := resolveJar(ctx, want, "", cache, t.TempDir(), noSource(t), &bytes.Buffer{})
		require.NoError(t, err)
		assert.Equal(t, cache, got)
	})
	t.Run("data/tla seeds the cache", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "data", "tla"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "data", "tla", "tla2tools.jar"), jar, 0o644))
		cache := filepath.Join(t.TempDir(), want, "tla2tools.jar")
		got, err := resolveJar(ctx, want, "", cache, root, noSource(t), &bytes.Buffer{})
		require.NoError(t, err)
		assert.Equal(t, cache, got)
		data, err := os.ReadFile(cache)
		require.NoError(t, err)
		assert.Equal(t, jar, data)
	})
	t.Run("TLA2TOOLS_JAR with the pin", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "mine.jar")
		require.NoError(t, os.WriteFile(p, jar, 0o644))
		got, err := resolveJar(ctx, want, p, filepath.Join(t.TempDir(), "c.jar"), t.TempDir(), noSource(t), &bytes.Buffer{})
		require.NoError(t, err)
		assert.Equal(t, p, got)
	})
	t.Run("TLA2TOOLS_JAR without the pin is refused, never replaced", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "mine.jar")
		require.NoError(t, os.WriteFile(p, []byte("another build"), 0o644))
		_, err := resolveJar(ctx, want, p, filepath.Join(t.TempDir(), "c.jar"), t.TempDir(), noSource(t), &bytes.Buffer{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "TLA2TOOLS_JAR="+p+" has SHA-256 "+sha([]byte("another build"))+", not the pinned "+want)
		assert.Contains(t, err.Error(), jarHint)
		data, _ := os.ReadFile(p)
		assert.Equal(t, "another build", string(data))
	})
	t.Run("a data/tla copy without the pin is not used", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "data", "tla"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "data", "tla", "tla2tools.jar"), []byte("upstream's newer build"), 0o644))
		f := newFakeMirror(t, jar)
		cache := filepath.Join(t.TempDir(), want, "tla2tools.jar")
		got, err := resolveJar(ctx, want, "", cache, root, f.source(testToken), &bytes.Buffer{})
		require.NoError(t, err)
		assert.Equal(t, cache, got)
		data, _ := os.ReadFile(cache)
		assert.Equal(t, jar, data, "downloaded from the mirror")
	})
}

func TestResolveJar_Download(t *testing.T) {
	jar := []byte("the pinned jar")
	want := sha(jar)
	f := newFakeMirror(t, jar)
	cache := filepath.Join(t.TempDir(), "deep", want, "tla2tools.jar")
	var out bytes.Buffer
	got, err := resolveJar(t.Context(), want, "", cache, t.TempDir(), f.source(testToken), &out)
	require.NoError(t, err)
	assert.Equal(t, cache, got)
	data, err := os.ReadFile(cache)
	require.NoError(t, err)
	assert.Equal(t, jar, data)
	assert.True(t, strings.HasPrefix(out.String(), "downloading tla2tools.jar from the release tools-v1 of github.com/SandwichLabs/domainforge"), "no tla:check: prefix: gate.sh's note is the first such line")
	assert.Equal(t, []string{
		"api /repos/SandwichLabs/domainforge/releases/tags/tools-v1 auth=Bearer " + testToken + " accept=application/vnd.github+json",
		"api /repos/SandwichLabs/domainforge/releases/assets/42 auth=Bearer " + testToken + " accept=application/octet-stream",
		"storage /blob/tla2tools.jar auth= accept=application/octet-stream",
	}, f.calls, "the asset by its id; the token never reaches the storage host")
	entries, _ := os.ReadDir(filepath.Dir(cache))
	assert.Len(t, entries, 1, "no temporary file is left")

	t.Run("a missing TLA2TOOLS_JAR is downloaded to it", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "x", "mine.jar")
		got, err := resolveJar(t.Context(), want, p, cache+".unused", t.TempDir(), f.source(testToken), &bytes.Buffer{})
		require.NoError(t, err)
		assert.Equal(t, p, got)
	})
}

func TestResolveJar_DownloadFailures(t *testing.T) {
	jar := []byte("the pinned jar")
	want := sha(jar)
	for _, tc := range []struct {
		name    string
		token   string
		setup   func(*fakeMirror)
		wantErr []string
		ok      bool
	}{
		{name: "no token, 404", setup: func(f *fakeMirror) { f.releaseCode = 404 },
			wantErr: []string{"HTTP 404", "set GH_TOKEN, or sign in with gh auth login (the repository is private)"}},
		{name: "a token, 404", token: testToken, setup: func(f *fakeMirror) { f.releaseCode = 404 },
			wantErr: []string{"HTTP 404", "the token cannot read SandwichLabs/domainforge, or there is no release tools-v1 (task tools:mirror FIRST=1 creates it)"}},
		{name: "no token, rate limited", setup: func(f *fakeMirror) {
			f.releaseCode = 403
			f.releaseHdr = map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "32503679999"}
		}, wantErr: []string{"HTTP 403: the GitHub API rate limit is reached; it resets at 2999-12-31T23:59:59Z", "a token has a higher limit"}},
		{name: "a token, 429 with Retry-After", token: testToken, setup: func(f *fakeMirror) {
			f.releaseCode = 429
			f.releaseHdr = map[string]string{"Retry-After": "30"}
		}, wantErr: []string{"HTTP 429: the GitHub API rate limit is reached; retry after 30 s"}},
		{name: "the storage host's 403 is its status", setup: func(f *fakeMirror) { f.storageCode = 403 },
			wantErr: []string{"get tla2tools.jar of SandwichLabs/domainforge: HTTP 403"}},
		{name: "a token, 401", token: testToken, setup: func(f *fakeMirror) { f.releaseCode = 401 },
			wantErr: []string{"HTTP 401: the token is invalid or expired"}},
		{name: "no asset", token: testToken, setup: func(f *fakeMirror) { f.noAsset = true },
			wantErr: []string{"has no asset tla2tools.jar (task tools:mirror uploads it)"}},
		{name: "another jar", token: testToken, setup: func(f *fakeMirror) { f.jar = []byte("replaced in place") },
			wantErr: []string{"the downloaded jar has SHA-256 " + sha([]byte("replaced in place")) + ", not the pinned " + want}},
		{name: "two 503s, then the jar", token: testToken, setup: func(f *fakeMirror) { f.fail5xx = 2 }, ok: true},
		{name: "three 503s", token: testToken, setup: func(f *fakeMirror) { f.fail5xx = 3 }, wantErr: []string{"HTTP 503"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeMirror(t, jar)
			tc.setup(f)
			cache := filepath.Join(t.TempDir(), want, "tla2tools.jar")
			_, err := resolveJar(t.Context(), want, "", cache, t.TempDir(), f.source(tc.token), &bytes.Buffer{})
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, w := range tc.wantErr {
				assert.Contains(t, err.Error(), w)
			}
			assert.Contains(t, err.Error(), "cannot download tla2tools.jar: ")
			assert.Contains(t, err.Error(), jarHint)
			assert.NotContains(t, err.Error(), testToken)
			_, statErr := os.Stat(cache)
			assert.ErrorIs(t, statErr, os.ErrNotExist, "nothing is left at the cache path")
		})
	}

	t.Run("a network error keeps its cause", func(t *testing.T) {
		f := newFakeMirror(t, jar)
		s := f.source(testToken)
		f.api.Close()
		_, err := resolveJar(t.Context(), want, "", filepath.Join(t.TempDir(), "j.jar"), t.TempDir(), s, &bytes.Buffer{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get the release tools-v1: ")
		assert.True(t, strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "connect"), err.Error())
	})
}

func TestCheckRedirect(t *testing.T) {
	s := jarSource{api: "https://api.github.com"}
	req := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, err)
		r.Header.Set("Authorization", "Bearer x")
		return r
	}
	api := req("https://api.github.com/a")
	same := req("https://api.github.com/b")
	require.NoError(t, s.checkRedirect(same, []*http.Request{api}))
	assert.Equal(t, "Bearer x", same.Header.Get("Authorization"), "kept on the API's origin")
	off := req("https://objects.example.com/blob")
	require.NoError(t, s.checkRedirect(off, []*http.Request{api}))
	assert.Empty(t, off.Header.Get("Authorization"), "dropped off it")
	back := req("https://api.github.com/c")
	require.NoError(t, s.checkRedirect(back, []*http.Request{api, off}))
	assert.Empty(t, back.Header.Get("Authorization"), "and never comes back")
	assert.ErrorContains(t, s.checkRedirect(req("http://api.github.com/d"), []*http.Request{api}), "not https")
	assert.ErrorContains(t, s.checkRedirect(req("https://api.github.com/e"), make([]*http.Request, ghrelease.MaxRedirects+1)), "past")
}

func TestDefaultJarSourceToken(t *testing.T) {
	env := map[string]string{"GITHUB_TOKEN": " second\n", "GH_TOKEN": "first"}
	s := defaultJarSource(func(k string) string { return env[k] })
	assert.Equal(t, "first", s.token(t.Context()), "GH_TOKEN wins")
	env["GH_TOKEN"] = "bad\x1btoken"
	assert.Equal(t, "second", s.token(t.Context()), "a token with a control character is none")
	assert.Equal(t, "", ghrelease.CleanToken("a b"))
}

// The token is never printed or put in an error, on the success path or
// any failure of the release or the asset (the db's github:// source has
// the same test, TestGitHubTokenNeverLeaks).
func TestJarTokenNeverLeaks(t *testing.T) {
	jar := []byte("the pinned jar")
	want := sha(jar)
	var outs []string
	run := func(edit func(*fakeMirror)) {
		f := newFakeMirror(t, jar)
		if edit != nil {
			edit(f)
		}
		var out bytes.Buffer
		_, err := resolveJar(t.Context(), want, "", filepath.Join(t.TempDir(), "j.jar"), t.TempDir(), f.source(testToken), &out)
		outs = append(outs, out.String())
		if err != nil {
			outs = append(outs, err.Error())
		}
		for _, c := range f.calls {
			if strings.HasPrefix(c, "storage ") {
				assert.NotContains(t, c, testToken, "the storage host never sees the token")
			}
		}
	}
	run(nil)
	for _, st := range []int{401, 403, 404, 429, 500} {
		run(func(f *fakeMirror) { f.releaseCode = st })
		run(func(f *fakeMirror) { f.assetCode = st })
		run(func(f *fakeMirror) { f.storageCode = st })
	}
	run(func(f *fakeMirror) { f.noAsset = true })
	run(func(f *fakeMirror) { f.jar = []byte("another") })
	require.NotEmpty(t, outs)
	for _, s := range outs {
		assert.NotContains(t, s, testToken)
	}
}

// installJar hashes what it wrote: a fill that writes other bytes than the
// pin (a seed replaced after it was hashed) fails and leaves nothing.
func TestInstallJarChecksWhatItWrote(t *testing.T) {
	want := sha([]byte("the pinned jar"))
	dst := filepath.Join(t.TempDir(), "c", "tla2tools.jar")
	err := installJar(dst, want, "the copy", func(f *os.File) error {
		_, err := f.WriteString("replaced after hashing")
		return err
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the copy has SHA-256 "+sha([]byte("replaced after hashing"))+", not the pinned "+want)
	entries, _ := os.ReadDir(filepath.Dir(dst))
	assert.Empty(t, entries, "nothing at dst, no temporary file")
	require.NoError(t, installJar(dst, want, "the copy", func(f *os.File) error {
		_, err := f.WriteString("the pinned jar")
		return err
	}))
	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "the pinned jar", string(data))
}
