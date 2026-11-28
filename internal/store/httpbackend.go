package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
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
	stamp  string
	tree   Tree
	hashes map[string]string // each file's SHA-256, by path
}

// drop forgets the kept tree k: a write of its own makes the next Load a
// full one (DiskProjects.tla's FixCache).
func (s *DiskSession) drop(k string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.kept, k)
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

func (s *DiskSession) setName(id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.names == nil {
		s.kept, s.names = map[string]keptTree{}, map[string]string{}
	}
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
// that command's context, and every open of the project in that command
// shares it; Session, shared across commands, keeps the last tree for
// If-None-Match.
//
// Writes (docs/playground.md, Writes and conflicts): it keeps the hashes
// of its last Load (updated by its own writes) and sends them as each
// call's preconditions; its first write begins a lease with the stamp of
// that Load (dropping the kept tree first), and Close ends it. Write is
// an exclusive create only (the engine writes temp files and renames them
// over their targets). A conflict reaches WriteFailed marked to pass
// through (model.PassThrough): model.conflict, exit 5.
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

	mu     sync.Mutex
	states map[string]*diskState // by project id
}

// diskState is what one command knows of one disk project.
type diskState struct {
	loaded bool              // a Load gave the stamp and hashes below
	stamp  string            // the stamp of its first Load
	hashes map[string]string // each file's SHA-256 by path: its last Load's, with its own writes
	lease  string            // the write lease it holds ("" none)
}

func (h *HTTPBackend) state(id string) *diskState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.states == nil {
		h.states = map[string]*diskState{}
	}
	st, ok := h.states[id]
	if !ok {
		st = &diskState{hashes: map[string]string{}}
		h.states[id] = st
	}
	return st
}

// based takes a Load's stamp and hashes as the command's preconditions.
// A command's first Load sets them; a later one (a second open of the
// project in one command) never replaces them: it must hold the files the
// command knows, as it knows them (its first Load with its own writes,
// temp files aside), else it is model.conflict. Re-basing on it would let
// the first open's writes land over an outside edit made in between.
func (st *diskState) based(stamp string, hashes map[string]string) error {
	if !st.loaded {
		st.loaded, st.stamp, st.hashes = true, stamp, maps.Clone(hashes)
		return nil
	}
	known := 0
	for p, sum := range st.hashes {
		if filesapi.IsTemp(p) {
			continue
		}
		known++
		if hashes[p] != sum {
			return loadConflict(p)
		}
	}
	if len(hashes) != known {
		for p := range hashes {
			if _, ok := st.hashes[p]; !ok {
				return loadConflict(p)
			}
		}
	}
	return nil
}

func loadConflict(p string) error {
	return &contract.Error{Exit: contract.ExitConflict, Problems: []contract.Problem{{
		Code: model.CodeConflict, Severity: contract.SeverityError, Location: p,
		Message: p + " changed on disk since this command read it; run it again",
	}}}
}

var _ SpellingRenamer = (*HTTPBackend)(nil)

// SpellingRenamer is a Backend whose Rename can leave the target under a
// spelling of its own (a disk that folds case): RenameSpelled says which,
// so the Browser keys the file as the disk does.
type SpellingRenamer interface {
	RenameSpelled(dir, oldname, newname string) (string, error)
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

// LoadedStamp is the files API's stamp of the first tree this command
// loaded of the project at dir ("" when it loaded none): the stamp the
// page compares GET /{id}/stamp with (docs/playground.md, Changes on
// disk). It is the tree the command read, before any write of its own.
func (h *HTTPBackend) LoadedStamp(dir string) string {
	id, ok := DiskID(dir)
	if !ok {
		return ""
	}
	h.mu.Lock()
	st := h.states[id]
	h.mu.Unlock()
	if st == nil || !st.loaded {
		return ""
	}
	return st.stamp
}

// Load implements Backend.
func (h *HTTPBackend) Load(dir string) (map[string][]byte, []string, error) {
	t, err := h.LoadTree(dir)
	return t.Files, t.Dirs, err
}

// Write implements Backend: an exclusive create of name (a temp file),
// its parent directories made. A file its Load saw is never replaced
// here: the files API has no truncating write.
func (h *HTTPBackend) Write(dir, name string, data []byte) error {
	id, st, err := h.writable(dir, filesapi.TempTarget(name))
	if err != nil {
		return err
	}
	if _, ok := st.hashes[name]; ok {
		return errors.New("a disk project's file is replaced by a temp file renamed over it, never written in place")
	}
	var out filesapi.WriteOut
	if err := h.call(id, filesapi.PathWrite, filesapi.WriteIn{Path: name, Data: data, Lease: st.lease}, &out); err != nil {
		return writeErr(err, filesapi.TempTarget(name))
	}
	sum := sha256.Sum256(data)
	if out.SHA256 != hex.EncodeToString(sum[:]) {
		return unavailable("the server wrote other bytes than were sent")
	}
	st.hashes[name] = out.SHA256
	return nil
}

// Rename implements Backend.
func (h *HTTPBackend) Rename(dir, oldname, newname string) error {
	_, err := h.RenameSpelled(dir, oldname, newname)
	return err
}

// RenameSpelled implements SpellingRenamer: the temp file oldname this
// command wrote renamed over newname, with newname's hash from the Load
// (to_if_match) or, for a file it did not see, to_if_absent. It returns
// the target's spelling on disk, and keeps the hash under it.
func (h *HTTPBackend) RenameSpelled(dir, oldname, newname string) (string, error) {
	id, st, err := h.writable(dir, newname)
	if err != nil {
		return "", err
	}
	in := filesapi.RenameIn{From: oldname, To: newname, IfMatch: st.hashes[oldname], Lease: st.lease}
	if sum, ok := st.hashes[newname]; ok {
		in.ToIfMatch = sum
	} else {
		in.ToIfAbsent = true
	}
	var out filesapi.RenameOut
	if err := h.call(id, filesapi.PathRename, in, &out); err != nil {
		return "", writeErr(err, newname)
	}
	spelled := newname
	if out.Path != newname {
		if !fs.ValidPath(out.Path) || !strings.EqualFold(out.Path, newname) {
			return "", unavailable("the server answered a rename with another file's name")
		}
		spelled = out.Path
	}
	sum := st.hashes[oldname]
	delete(st.hashes, oldname)
	delete(st.hashes, newname)
	st.hashes[spelled] = sum
	return spelled, nil
}

// Remove implements Backend: a file with the hash this command knows it
// by (if_match), anything else as an empty directory.
func (h *HTTPBackend) Remove(dir, name string) error {
	id, st, err := h.writable(dir, name)
	if err != nil {
		return err
	}
	in := filesapi.RemoveIn{Path: name, Lease: st.lease}
	if sum, ok := st.hashes[name]; ok {
		in.IfMatch = sum
	} else {
		in.Dir = true
	}
	if err := h.call(id, filesapi.PathRemove, in, &filesapi.Empty{}); err != nil {
		return writeErr(err, filesapi.TempTarget(name))
	}
	delete(st.hashes, name)
	return nil
}

// writable is dir's id and state with a lease held: the first write of a
// command drops the kept tree (before anything is sent, so a cancel never
// leaves one that hides this write) and begins one with its Load's stamp.
// target is the file a refusal names.
func (h *HTTPBackend) writable(dir, target string) (string, *diskState, error) {
	id, ok := DiskID(dir)
	if !ok {
		return "", nil, diskNotFound()
	}
	st := h.state(id)
	if st.lease != "" {
		return id, st, nil
	}
	if st.stamp == "" {
		return "", nil, errors.New("a disk project is written only after it is loaded")
	}
	if h.Session != nil {
		h.Session.drop(h.Base + "\x00" + id)
	}
	var out filesapi.BeginOut
	if err := h.call(id, filesapi.PathBegin, filesapi.BeginIn{Stamp: st.stamp}, &out); err != nil {
		return "", nil, writeErr(err, target)
	}
	if out.Lease == "" {
		return "", nil, unavailable("begin answered no lease")
	}
	st.lease = out.Lease
	return id, st, nil
}

// Close implements io.Closer: it ends the leases this command holds (the
// bridge's Run exit, a panic or a cancel included), on a context of its
// own, so a cancelled command still lets its lease go. A lease the server
// no longer has is no error.
func (h *HTTPBackend) Close() error {
	h.mu.Lock()
	var ids []string
	for id, st := range h.states {
		if st.lease != "" {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	var first error
	for _, id := range ids {
		st := h.state(id)
		err := h.callCtx(context.WithoutCancel(h.parent()), id, filesapi.PathEnd, filesapi.EndIn{Lease: st.lease}, &filesapi.Empty{})
		st.lease = ""
		if first == nil {
			first = err
		}
	}
	return first
}

func (h *HTTPBackend) parent() context.Context {
	if h.Ctx == nil {
		return context.Background()
	}
	return h.Ctx
}

// call posts in to the project id's call and decodes its data into out,
// under the call's deadline plus the client's slack.
func (h *HTTPBackend) call(id, route string, in, out any) error {
	return h.callCtx(h.parent(), id, route, in, out)
}

func (h *HTTPBackend) callCtx(parent context.Context, id, route string, in, out any) error {
	timeout := filesapi.CallTimeout + filesapi.ClientSlack
	if route == filesapi.PathBegin {
		timeout = filesapi.WalkTimeout + filesapi.ClientSlack
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode a files API call: %w", err)
	}
	u := h.Base + strings.Replace(route, "{id}", id, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return unavailable("bad API address")
	}
	req.Header.Set("Content-Type", "application/json")
	if l := h.state(id).lease; l != "" {
		// The lease's own calls take no request slot (filesapi's limit).
		req.Header.Set(filesapi.LeaseHeader, l)
	}
	c := httpCall{client: h.client(), token: h.Token, parent: parent, ctx: ctx, timeout: timeout}
	resp, raw, err := c.do(req, filesapi.MaxBody, "a write call's response is over "+strconv.Itoa(filesapi.MaxBody>>10)+" KiB")
	if err != nil {
		return err
	}
	return decode(resp, raw, out)
}

// httpCall is one request to serve under its deadline: ctx is parent with
// timeout.
type httpCall struct {
	client      *http.Client
	token       string
	parent, ctx context.Context
	timeout     time.Duration
}

// do sends req with the token and reads at most max bytes of the response
// (a 304's body is not read): a failed request or read is failedIn's
// error, a longer response unavailable, saying over.
func (c httpCall) do(req *http.Request, max int, over string) (*http.Response, []byte, error) {
	req.Header.Set(filesapi.TokenHeader, c.token)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, failedIn(c.parent, c.ctx, c.timeout, "the request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		return resp, nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(max)+1))
	switch {
	case err != nil:
		return nil, nil, failedIn(c.parent, c.ctx, c.timeout, "reading the response failed")
	case len(raw) > max:
		return nil, nil, unavailable(over)
	}
	return resp, raw, nil
}

func (h *HTTPBackend) client() *http.Client {
	if h.HTTP != nil {
		return h.HTTP
	}
	return &http.Client{}
}

// writeErr is a write call's failure as the command reports it
// (contract.md, Files API): a conflict is model.conflict (exit 5) naming
// target, each with its own message; a refusal of the whole request (the
// token, a busy or absent server, a cancel) is itself; both marked to pass
// through WriteFailed. Anything else (files.link, files.bad_path,
// files.too_large) stays the wire's error, which WriteFailed reports as
// project.write_failed.
func writeErr(err error, target string) error {
	var ce *contract.Error
	if !errors.As(err, &ce) || len(ce.Problems) == 0 {
		return err
	}
	conflict := func(msg string) error {
		return model.PassThrough(&contract.Error{Exit: contract.ExitConflict, Err: err, Problems: []contract.Problem{{
			Code: model.CodeConflict, Severity: contract.SeverityError, Location: target, Message: msg,
		}}})
	}
	switch ce.Problems[0].Code {
	case filesapi.CodeChanged:
		return conflict(target + " changed on disk since this command read it; run it again")
	case filesapi.CodeBusy:
		return conflict("another command (another tab or browser) is writing this project; run it again")
	case filesapi.CodeLeaseLost:
		return conflict("this command's write lease expired before it finished (a pause over " +
			strconv.Itoa(int(filesapi.LeaseTTL/time.Second)) + " s); files it already wrote stay: run it again")
	case filesapi.CodeUnauthorized, apiguard.CodeBusy, filesapi.CodeUnavailable, contract.CodeCancelled,
		model.CodeProjectNotFound:
		return model.PassThrough(ce)
	}
	return ce
}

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
	st := h.state(id)
	var kept keptTree
	var haveKept bool
	if h.Session != nil && st.lease == "" {
		kept, haveKept = h.Session.get(key)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.Base+"/"+id+"/tree", nil)
	if err != nil {
		return Tree{}, unavailable("bad API address")
	}
	if st.lease != "" {
		// A second open in a command that has written: its own lease does
		// not make it wait.
		req.Header.Set(filesapi.LeaseHeader, st.lease)
	}
	if haveKept {
		req.Header.Set("If-None-Match", `"`+kept.stamp+`"`)
	}
	c := httpCall{client: h.client(), token: h.Token, parent: parent, ctx: ctx, timeout: h.timeout()}
	resp, raw, err := c.do(req, filesapi.MaxResponse, "the response is over "+strconv.Itoa(filesapi.MaxResponse>>20)+" MiB")
	if err != nil {
		return Tree{}, err
	}
	if resp.StatusCode == http.StatusNotModified {
		if !haveKept {
			return Tree{}, unavailable("a 304 for a tree this session does not hold")
		}
		if err := st.based(kept.stamp, kept.hashes); err != nil {
			return Tree{}, err
		}
		return kept.tree, nil
	}
	var out filesapi.TreeOut
	if err := decode(resp, raw, &out); err != nil {
		return Tree{}, err
	}
	t, err := treeOf(out)
	if err != nil {
		return Tree{}, err
	}
	hashes := make(map[string]string, len(out.Files))
	for _, f := range out.Files {
		hashes[f.Path] = f.SHA256 // treeOf checked each against its bytes
	}
	if err := st.based(out.Stamp, hashes); err != nil {
		return Tree{}, err
	}
	if h.Session != nil {
		if st.lease == "" {
			h.Session.put(key, id, out.Name, keptTree{stamp: out.Stamp, tree: t, hashes: maps.Clone(hashes)})
		} else {
			h.Session.setName(id, out.Name) // a tree read under its own lease is never kept
		}
	}
	return t, nil
}

// failedIn is a transport error: the caller's own cancellation as it is,
// our deadline (timeout) as serve not answering in time, anything else
// unavailable.
func failedIn(parent, ctx context.Context, timeout time.Duration, what string) error {
	if parent.Err() != nil {
		return contract.Cancelled(parent.Err())
	}
	if ctx.Err() != nil {
		return unavailable("domainforge serve did not answer within " + timeout.String())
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
	return decodeAs(resp, raw, out, true)
}

// decodeAs is decode; with project false a files.not_found stays itself
// (an import's call: the import is not the project the command opened).
func decodeAs(resp *http.Response, raw []byte, out any, project bool) error {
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
		if project && env.Problems[0].Code == filesapi.CodeNotFound {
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
