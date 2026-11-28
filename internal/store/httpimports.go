package store

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// HTTPImports is a disk project's core.ImportOpener in the page (slice C;
// docs/playground.md, Disk projects): a client of serve's
// GET /{id}/import, which resolves the import's path (as the project's
// entry writes it) relative to the served directory, under the serving
// user's import_roots, with the native opener's checks (store.Imports).
// The reply is the import's model files' tree (no link followed, dot
// entries never read); it is served read-only through a Browser over it,
// so a link or a skipped entry fails to open as in the project's own
// tree. Plain Go: it builds for js. One is made per command; it keeps the
// stamp of each import it read, for the page's change check (Stamps).
// Only a /disk/<id> project gets one: OPFS projects keep a nil opener, so
// import.unavailable.
type HTTPImports struct {
	Base  string
	Token string
	HTTP  *http.Client // nil: a client of its own
	Ctx   context.Context

	mu     sync.Mutex
	stamps map[string]string // by path: the tree's stamp, or "!" and the refusal's code
}

var _ core.ImportOpener = (*HTTPImports)(nil)

// importReadOnly is what a write to an imported tree gets (none is ever
// attempted: core never writes an import).
func importReadOnly() error {
	return contract.Fail(contract.ExitUsage, model.CodeImportReadOnly, "an imported project is read-only", "")
}

// Open implements core.ImportOpener.
func (h *HTTPImports) Open(projectDir, path string) (*core.ImportDir, error) {
	dir, err := h.open(projectDir, path)
	if err != nil {
		code := "files.unavailable"
		if ps := contract.ProblemsOf(err); len(ps) > 0 {
			code = ps[0].Code
		}
		h.note(path, "!"+code)
	}
	return dir, err
}

func (h *HTTPImports) note(path, stamp string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stamps == nil {
		h.stamps = map[string]string{}
	}
	if _, ok := h.stamps[path]; !ok {
		h.stamps[path] = stamp // the first read's: what the command saw
	}
}

func (h *HTTPImports) open(projectDir, path string) (*core.ImportDir, error) {
	id, ok := DiskID(projectDir)
	if !ok {
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeImportUnavailable,
			"imports cannot be read here; its references are not checked", "use the domainforge CLI")
	}
	parent := h.Ctx
	if parent == nil {
		parent = context.Background()
	}
	timeout := filesapi.WalkTimeout + filesapi.ClientSlack
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	u := h.Base + strings.Replace(filesapi.PathImport, "{id}", id, 1) + "?" + filesapi.ImportQuery + "=" + url.QueryEscape(path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, unavailable("bad API address")
	}
	req.Header.Set(filesapi.TokenHeader, h.Token)
	client := h.HTTP
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, failedIn(parent, ctx, timeout, "the request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, filesapi.MaxResponse+1))
	switch {
	case err != nil:
		return nil, failedIn(parent, ctx, timeout, "reading the response failed")
	case len(raw) > filesapi.MaxResponse:
		return nil, unavailable("the response is over " + strconv.Itoa(filesapi.MaxResponse>>20) + " MiB")
	}
	var out filesapi.TreeOut
	if err := decodeAs(resp, raw, &out, false); err != nil {
		return nil, err
	}
	t, err := treeOf(out)
	if err != nil {
		return nil, err
	}
	b, err := OpenBrowser(&importTree{t: t, label: "import path " + path}, "/", importReadOnly())
	if err != nil {
		// The engine's own caps, or two spellings of one name: the import
		// does not load here. serve answered it, so its stamp is the
		// tree's (what the page's stamp check gets), not the refusal's.
		h.note(path, out.Stamp)
		code, msg := model.CodeImportUnreadable, err.Error()
		if ps := contract.ProblemsOf(err); len(ps) > 0 {
			msg = ps[0].Message
			if ps[0].Code == model.CodeProjectTooLarge {
				code = model.CodeImportTooLarge
			}
		}
		return nil, contract.Fail(contract.ExitUsage, code, msg, "")
	}
	h.note(path, out.Stamp)
	return &core.ImportDir{FS: b}, nil
}

// Stamps is what the page compares, with the project's own stamp, to see
// an outside edit (docs/playground.md, Changes on disk): one line per
// import this command read, in path order (by code point: Go's string
// order, which web/disk.js's byCodePoint matches), at most
// model.MaxImports of them (the first; disk.js's MAX_IMPORTS, pinned by
// web/limits_test.go), "\n" path "\t" its tree's stamp (or "!" and the
// code that refused it); "" when it read none. web/disk.js's stamp
// builds the same string.
func (h *HTTPImports) Stamps() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	paths := make([]string, 0, len(h.stamps))
	for p := range h.stamps {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	paths = paths[:min(len(paths), model.MaxImports)]
	var b strings.Builder
	for _, p := range paths {
		b.WriteString("\n" + p + "\t" + h.stamps[p])
	}
	return b.String()
}

// importTree is an import's tree as a read-only Backend: a Browser over
// it serves the import's files.
type importTree struct {
	t     Tree
	label string
}

var (
	_ TreeLoader = (*importTree)(nil)
	_ Namer      = (*importTree)(nil)
)

func (it *importTree) LoadTree(string) (Tree, error) { return it.t, nil }
func (it *importTree) Load(string) (map[string][]byte, []string, error) {
	return it.t.Files, it.t.Dirs, nil
}
func (it *importTree) Write(string, string, []byte) error  { return importReadOnly() }
func (it *importTree) Rename(string, string, string) error { return importReadOnly() }
func (it *importTree) Remove(string, string) error         { return importReadOnly() }
func (it *importTree) ProjectName(string) string           { return it.label }
