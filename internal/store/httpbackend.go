package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// DiskPrefix is where a disk project lives in the engine: /disk/<id>
// (OPFS projects are /projects/<name>; docs/playground.md, Disk projects).
const DiskPrefix = "/disk/"

// IsDiskDir reports whether dir is under /disk/ (a disk project's
// directory, or a bad one: either way never OPFS).
func IsDiskDir(dir string) bool {
	c := path.Clean(dir)
	return c == "/disk" || strings.HasPrefix(c, DiskPrefix)
}

// DiskID is the id of the disk project at dir, /disk/<id>.
func DiskID(dir string) (string, bool) {
	id, ok := strings.CutPrefix(path.Clean(dir), DiskPrefix)
	return id, ok && filesapi.ValidID(id)
}

// DiskReadOnly is every write on a disk project in this build (A1): the
// refusal up front and the Files write methods' safety net.
func DiskReadOnly() *contract.Error {
	return contract.Fail(contract.ExitConflict, CodeLocked, "disk projects are read-only in this build",
		"use the CLI or the TUI to change it")
}

// Namer is a Backend that knows a project's name, so a message about the
// project names it rather than the engine's directory (/disk/<id>).
type Namer interface {
	ProjectName(dir string) string
}

// DiskSession is what outlives one command for the worker's session: each
// project's last full tree with its stamp (the conditional tree) and its
// name. Safe for concurrent use.
type DiskSession struct {
	mu    sync.Mutex
	kept  map[string]keptTree // by base and id
	names map[string]string   // by id
}

type keptTree struct {
	stamp string
	tree  Tree
}

func (s *DiskSession) get(k string) (keptTree, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.kept[k]
	return t, ok
}

func (s *DiskSession) put(k, id, name string, t keptTree) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kept == nil {
		s.kept, s.names = map[string]keptTree{}, map[string]string{}
	}
	s.kept[k] = t
	s.names[id] = name
}

func (s *DiskSession) name(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names[id]
}

// HTTPBackend is a disk project's Backend: a client of domainforge
// serve's files API at Base (…/api/files), sending Token on every call.
// Plain Go, so it builds for js (net/http over fetch; it must run off a
// js.FuncOf callback, as every Backend). One is made per command with
// that command's context; Session, shared across them, keeps the last
// tree for If-None-Match. In A1 its writes refuse (DiskReadOnly).
type HTTPBackend struct {
	Base    string
	Token   string
	HTTP    *http.Client // nil: a client of its own, never http.DefaultClient
	Ctx     context.Context
	Session *DiskSession // nil: no kept tree
	// Timeout bounds one tree call, response included (0: the walk's
	// deadline plus the client's slack); past it the Load is
	// files.unavailable.
	Timeout time.Duration
}

func (h *HTTPBackend) timeout() time.Duration {
	if h.Timeout > 0 {
		return h.Timeout
	}
	return filesapi.WalkTimeout + filesapi.ClientSlack
}

var (
	_ TreeLoader = (*HTTPBackend)(nil)
	_ Namer      = (*HTTPBackend)(nil)
)

// ProjectName implements Namer: the name the last tree carried, else
// "this disk project".
func (h *HTTPBackend) ProjectName(dir string) string {
	if id, ok := DiskID(dir); ok && h.Session != nil {
		if n := h.Session.name(id); n != "" {
			return n
		}
	}
	return "(a disk project)"
}

// Load implements Backend.
func (h *HTTPBackend) Load(dir string) (map[string][]byte, []string, error) {
	t, err := h.LoadTree(dir)
	return t.Files, t.Dirs, err
}

// Write implements Backend: refused in A1.
func (h *HTTPBackend) Write(string, string, []byte) error { return DiskReadOnly() }

// Rename implements Backend: refused in A1.
func (h *HTTPBackend) Rename(string, string, string) error { return DiskReadOnly() }

// Remove implements Backend: refused in A1.
func (h *HTTPBackend) Remove(string, string) error { return DiskReadOnly() }

// unavailable is a transport failure: serve is not reachable (exit 4),
// never a bug.
func unavailable(why string) error {
	return contract.Fail(contract.ExitUnavailable, filesapi.CodeUnavailable,
		"the files API is not available: "+why,
		"check that domainforge serve --project is still running, then run the command again")
}

// LoadTree implements TreeLoader: GET tree, or a 304 that reuses the tree
// the session kept for this project (the stamp hashes contents, so it is
// the same tree). Every file's size and SHA-256 are checked against its
// bytes.
func (h *HTTPBackend) LoadTree(dir string) (Tree, error) {
	id, ok := DiskID(dir)
	if !ok {
		return Tree{}, diskNotFound()
	}
	parent := h.Ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, h.timeout())
	defer cancel()
	key := h.Base + "\x00" + id
	var kept keptTree
	var haveKept bool
	if h.Session != nil {
		kept, haveKept = h.Session.get(key)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.Base+"/"+id+"/tree", nil)
	if err != nil {
		return Tree{}, unavailable("bad API address")
	}
	req.Header.Set(filesapi.TokenHeader, h.Token)
	if haveKept {
		req.Header.Set("If-None-Match", `"`+kept.stamp+`"`)
	}
	hc := h.HTTP
	if hc == nil {
		hc = &http.Client{}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Tree{}, h.failed(parent, ctx, "the request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		if !haveKept {
			return Tree{}, unavailable("a 304 for a tree this session does not hold")
		}
		return kept.tree, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, filesapi.MaxResponse+1))
	switch {
	case err != nil:
		return Tree{}, h.failed(parent, ctx, "reading the response failed")
	case len(raw) > filesapi.MaxResponse:
		return Tree{}, unavailable("the response is over " + strconv.Itoa(filesapi.MaxResponse>>20) + " MiB")
	}
	var out filesapi.TreeOut
	if err := decode(resp, raw, &out); err != nil {
		return Tree{}, err
	}
	t, err := treeOf(out)
	if err != nil {
		return Tree{}, err
	}
	if h.Session != nil {
		h.Session.put(key, id, out.Name, keptTree{stamp: out.Stamp, tree: t})
	}
	return t, nil
}

// failed is a transport error: the caller's own cancellation as it is,
// our deadline as serve not answering in time, anything else unavailable.
func (h *HTTPBackend) failed(parent, ctx context.Context, what string) error {
	if parent.Err() != nil {
		return contract.Cancelled(parent.Err())
	}
	if ctx.Err() != nil {
		return unavailable("domainforge serve did not answer within " + h.timeout().String())
	}
	return unavailable(what)
}

func diskNotFound() error {
	return contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound,
		"this disk project is not one domainforge serve serves", "open the URL domainforge serve printed")
}

// decode reads an envelope's data into out; a failure envelope is the
// *contract.Error it was, as the contract's table maps it (contract.md,
// Files API).
func decode(resp *http.Response, raw []byte, out any) error {
	var env struct {
		OK       *bool              `json:"ok"`
		Data     json.RawMessage    `json:"data"`
		Problems []contract.Problem `json:"problems"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.OK == nil {
		return unavailable("the response is not an envelope (HTTP " + strconv.Itoa(resp.StatusCode) + ")")
	}
	if !*env.OK {
		exit, err := strconv.Atoi(resp.Header.Get(filesapi.ExitHeader))
		if err != nil || exit <= 0 || len(env.Problems) == 0 {
			return unavailable("a failure without an exit code or problems")
		}
		if exit == contract.ExitInternal {
			return unavailable("the server failed (HTTP " + strconv.Itoa(resp.StatusCode) + ")")
		}
		if env.Problems[0].Code == filesapi.CodeNotFound {
			// A Load's unknown id is the project not being there.
			p := env.Problems[0]
			return contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound, p.Message, p.Hint)
		}
		return contract.Problems(exit, env.Problems)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return unavailable("the response data does not decode")
	}
	return nil
}

// treeOf checks a tree reply and makes it a Tree: every path a clean
// relative one, named once (as a file, a directory, a link or skipped), each file's size and hash its bytes', a stamp of a
// stamp's size. A reply that is not is serve failing, not the project.
func treeOf(out filesapi.TreeOut) (Tree, error) {
	if out.Stamp == "" || len(out.Stamp) > filesapi.MaxStamp {
		return Tree{}, unavailable("the tree has no stamp")
	}
	seen := map[string]bool{}
	twice := ""
	bad := func(p string) bool {
		if seen[p] && twice == "" {
			twice = p
		}
		seen[p] = true
		return p == "." || !fs.ValidPath(p)
	}
	t := Tree{Files: make(map[string][]byte, len(out.Files)), CaseInsensitive: out.CaseInsensitive}
	for _, f := range out.Files {
		sum := sha256.Sum256(f.Data)
		if bad(f.Path) || int64(len(f.Data)) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
			return Tree{}, unavailable("the tree's file " + strconv.Quote(f.Path) + " does not match its size or hash")
		}
		t.Files[f.Path] = f.Data
		if t.ModTimes == nil {
			t.ModTimes = map[string]time.Time{}
		}
		t.ModTimes[f.Path] = time.Unix(0, f.MTime)
	}
	for _, d := range out.Dirs {
		if bad(d) {
			return Tree{}, unavailable("the tree names a bad directory")
		}
		t.Dirs = append(t.Dirs, d)
	}
	for _, l := range out.Links {
		if bad(l.Path) {
			return Tree{}, unavailable("the tree names a bad link")
		}
		if t.Links == nil {
			t.Links = map[string]string{}
		}
		t.Links[l.Path] = l.Target
	}
	for _, s := range out.Skipped {
		if bad(s.Path) {
			return Tree{}, unavailable("the tree names a bad skipped entry")
		}
		k := SkipOther
		switch s.Kind {
		case filesapi.KindFile:
			k = SkipFile
		case filesapi.KindDir:
			k = SkipDir
		}
		t.Skipped = append(t.Skipped, Skipped{Path: s.Path, Kind: k, Size: s.Size, Why: s.Why})
	}
	if twice != "" {
		return Tree{}, unavailable("the tree names " + strconv.Quote(twice) + " twice")
	}
	return t, nil
}
