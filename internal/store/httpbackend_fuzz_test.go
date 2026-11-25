//go:build !js

package store_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
)

type replyWith []byte

func (b replyWith) RoundTrip(*http.Request) (*http.Response, error) {
	h := http.Header{}
	h.Set(filesapi.ExitHeader, "0")
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

// A hostile tree reply (any paths, kinds, sizes) is refused or loaded,
// never a panic, and nothing it names escapes the project: every name the
// Browser then holds is a valid path.
func FuzzTreeReply(f *testing.F) {
	seed := func(t filesapi.TreeOut) {
		b, _ := json.Marshal(contract.Success(t, nil, nil))
		f.Add(b)
	}
	seed(filesapi.TreeOut{Stamp: "s", Dirs: []string{"a", "a/b"}, Links: []filesapi.LinkWire{{Path: "a/l", Target: "/etc"}}})
	seed(filesapi.TreeOut{Stamp: "s", Files: []filesapi.FileWire{{Path: "a", Size: 0,
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Data: []byte{}}}, Dirs: []string{"a"}})
	seed(filesapi.TreeOut{Stamp: "s", Skipped: []filesapi.SkippedWire{{Path: "../x", Kind: "dir"}, {Path: "/abs", Kind: "zz"}}})
	seed(filesapi.TreeOut{Stamp: "s", CaseInsensitive: true, Dirs: []string{"A", "a"}})
	f.Add([]byte(`{"ok":true,"data":{"stamp":"s","dirs":["` + "\x00" + `"]}}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		hb := &store.HTTPBackend{Base: "http://127.0.0.1/api/files", Token: "t", HTTP: &http.Client{Transport: replyWith(body)}}
		b, err := store.OpenBrowser(hb, "/disk/0123456789abcdef", nil)
		if err != nil {
			return
		}
		_ = fs.WalkDir(b, ".", func(p string, _ fs.DirEntry, err error) error {
			if !fs.ValidPath(p) {
				t.Fatalf("a loaded name is not a valid path: %q", p)
			}
			return nil
		})
	})
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// A tree reply naming one path twice (two files, a file and a directory,
// a directory and a skipped entry) is serve failing: files.unavailable,
// never one entry silently taking the other's place.
func TestHTTPBackend_RefusesAPathTwice(t *testing.T) {
	file := func(p string) filesapi.FileWire {
		return filesapi.FileWire{Path: p, Size: 1, SHA256: sum([]byte("x")), Data: []byte("x")}
	}
	for name, tr := range map[string]filesapi.TreeOut{
		"two files":            {Files: []filesapi.FileWire{file("a.yaml"), file("a.yaml")}},
		"a file and a dir":     {Files: []filesapi.FileWire{file("a")}, Dirs: []string{"a"}},
		"a dir twice":          {Dirs: []string{"a", "a"}},
		"a link and a skipped": {Links: []filesapi.LinkWire{{Path: "a", Target: "b"}}, Skipped: []filesapi.SkippedWire{{Path: "a", Kind: "file"}}},
	} {
		t.Run(name, func(t *testing.T) {
			tr.Stamp = "s"
			b, err := json.Marshal(contract.Success(tr, nil, nil))
			require.NoError(t, err)
			hb := &store.HTTPBackend{Base: "http://127.0.0.1/api/files", Token: "t", HTTP: &http.Client{Transport: replyWith(b)}}
			_, err = hb.LoadTree("/disk/0123456789abcdef")
			require.Error(t, err)
			assert.Equal(t, filesapi.CodeUnavailable, contract.ProblemsOf(err)[0].Code)
			assert.Contains(t, err.Error(), "twice")
		})
	}
}

// A load the Browser refuses (two spellings on a folding disk) is a typed
// project.unreadable naming the project, never an untyped error the CLI
// would call project.not_found naming /disk/<id>.
func TestOpenBrowser_RefusalsAreTyped(t *testing.T) {
	file := func(p string) filesapi.FileWire {
		return filesapi.FileWire{Path: p, Size: 1, SHA256: sum([]byte("x")), Data: []byte("x")}
	}
	tr := filesapi.TreeOut{Name: "Shop", Stamp: "s", CaseInsensitive: true, Files: []filesapi.FileWire{file("A.yaml"), file("a.yaml")}}
	b, err := json.Marshal(contract.Success(tr, nil, nil))
	require.NoError(t, err)
	sess := &store.DiskSession{}
	hb := &store.HTTPBackend{Base: "http://127.0.0.1/api/files", Token: "t", Session: sess, HTTP: &http.Client{Transport: replyWith(b)}}
	_, err = store.OpenBrowser(hb, "/disk/0123456789abcdef", nil)
	var ce *contract.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, contract.ExitUnavailable, ce.Exit)
	assert.Equal(t, "project.unreadable", ce.Problems[0].Code)
	assert.Contains(t, ce.Problems[0].Message, "Shop")
	assert.NotContains(t, ce.Problems[0].Message, "/disk/")
}
