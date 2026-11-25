//go:build !js

package store_test

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"testing"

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
