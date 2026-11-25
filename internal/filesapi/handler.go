//go:build !js

package filesapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Project is one directory serve --project names, opened once at startup
// (OpenProjects) and kept open for the run. Dir never reaches the wire.
type Project struct {
	ID   string
	Dir  string // the real path, for the server's log and the missing check only
	Base string // the directory's base name: the name when domainforge.yaml has none
	Fold bool   // the root's filesystem folds case (probed at startup)
	root *os.Root
	info os.FileInfo // the directory's, at startup: OpenProjects compares by it
	mu   sync.Mutex  // one call at a time per project
	// lease is the project's write lease, nil when none is live (under mu).
	lease *lease
	// liveID is lease's id, for the slot guard to read without mu.
	liveID atomic.Pointer[string]
	// leaseWaiting counts the reads waiting for a lease (the tests' view).
	leaseWaiting atomic.Int32
	// leaseTTL and leaseWait, when set (tests only, before serving),
	// stand in for LeaseTTL and LeaseWait.
	leaseTTL, leaseWait time.Duration
	// afterLstat, when set (tests only, before serving), runs in each walk
	// between an entry's Lstat and its open.
	afterLstat func(rel string)
	// imp is the last import call's reading of domainforge.yaml, reused
	// while the file's metadata is unchanged (importConfig; under impMu).
	impMu sync.Mutex
	imp   *importConfig
	// afterRename, when set (tests only, before serving), runs after each
	// rename: a test's stand-in for a disk that leaves another spelling.
	afterRename func(root *os.Root, to string)
}

// Close releases the directory handle.
func (p *Project) Close() error { return p.root.Close() }

// Handler serves projects to a request carrying token (the launch's, as
// sent: base64url), relative to where it is mounted (http.StripPrefix).
// The guards run in the doc's order: the loopback Host, same origin, the
// token, then a slot with the call's deadline (docs/playground.md, Guards).
// Two projects with one id are refused (serve.bad_project), never one
// served in the other's place.
func Handler(projects []*Project, token string, log *slog.Logger) (http.Handler, error) {
	_, hh, err := newHandler(projects, token, log)
	return hh, err
}

func newHandler(projects []*Project, token string, log *slog.Logger) (*handler, http.Handler, error) {
	h := &handler{byID: map[string]*Project{}, projects: projects, log: log, encode: make(chan struct{}, 1)}
	for _, p := range projects {
		if _, dup := h.byID[p.ID]; dup {
			return nil, nil, contract.Fail(contract.ExitUsage, CodeBadProject,
				"two --project directories have one id ("+p.ID+")", "name each project directory once")
		}
		h.byID[p.ID] = p
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PathList+"{$}", h.list)
	mux.HandleFunc("GET "+PathTree, h.tree)
	mux.HandleFunc("GET "+PathStamp, h.stamp)
	mux.HandleFunc("GET "+PathSizes, h.sizes)
	mux.HandleFunc("POST "+PathBegin, h.begin)
	mux.HandleFunc("POST "+PathWrite, h.write)
	mux.HandleFunc("POST "+PathRename, h.rename)
	mux.HandleFunc("POST "+PathRemove, h.remove)
	mux.HandleFunc("POST "+PathEnd, h.end)
	mux.HandleFunc("GET "+PathImport, h.importTree)
	mux.HandleFunc("GET "+PathImportStamp, h.importStamp)
	// Everything else answers an envelope, never the mux's plain-text 404
	// or 405.
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		h.fail(w, apiguard.BadRequest("the files API has no such call"))
	})
	rf := apiguard.Refusals{
		Fail:      h.fail,
		Forbidden: func(what string) error { return apiguard.Forbidden("the files API", what) },
		Busy:      func() error { return apiguard.Busy("the files API") },
	}
	limited := h.limit(rf, apiguard.NewSlots(MaxConcurrent), WalkTimeout, mux)
	return h, hostCheck(rf, apiguard.SameOrigin(rf, tokenCheck(h, token, limited))), nil
}

type handler struct {
	byID     map[string]*Project
	projects []*Project
	log      *slog.Logger
	// encode is one tree at a time, from its walk to its reply written: a
	// tree holds up to MaxTree bytes and their encoding (MaxResponse), so
	// 16 at once would be gigabytes. Another tree waits for it under its
	// deadline, then is api.busy.
	encode  chan struct{}
	waiting atomic.Int32 // trees waiting for encode (the tests' view)
	// imports opens a served project's imports (nil: none allowed).
	imports ImportOpener
}

// hostCheck refuses a Host that is not a loopback name: files are served
// on loopback only (--allow-remote with --project is refused), so the
// check is always on, whatever the playground's own.
func hostCheck(rf apiguard.Refusals, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !apiguard.LoopbackHost(r.Host) {
			rf.Fail(w, rf.Forbidden("a request for another host name"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// tokenCheck refuses a request without this launch's token before a slot
// is taken, comparing in constant time.
func tokenCheck(h *handler, token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Values(TokenHeader)
		if len(want) == 0 || len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), want) != 1 {
			h.fail(w, Unauthorized())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Unauthorized is files.unauthorized (exit 2, HTTP 401).
func Unauthorized() error {
	return contract.Fail(contract.ExitUsage, CodeUnauthorized,
		"the files API refuses a request without this launch's token",
		"open the URL domainforge serve printed (a page from an earlier launch has an old token)")
}

// project is the request's project, or files.not_found (the id is echoed
// only when it has an id's shape).
func (h *handler) project(r *http.Request) (*Project, error) {
	id := r.PathValue("id")
	if p, ok := h.byID[id]; ok {
		return p, nil
	}
	what := "that id"
	if ValidID(id) {
		what = id
	}
	return nil, contract.Fail(contract.ExitNotFound, CodeNotFound,
		"domainforge serve serves no project with "+what, "open the URL domainforge serve printed")
}

// missing reports whether p's directory no longer opens as the one opened
// at startup (removed, or replaced: the handle would still read the old one).
func (p *Project) missing() bool {
	st, err := p.root.Stat(".")
	if err != nil {
		return true
	}
	now, err := os.Stat(p.Dir)
	return err != nil || !os.SameFile(st, now)
}

// gone is a tree or stamp of a project whose directory no longer opens.
func gone(name string) error {
	return contract.Fail(contract.ExitNotFound, CodeNotFound,
		"project "+name+" is no longer on disk where domainforge serve found it", "restart domainforge serve")
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	out := ListOut{Projects: []ProjectWire{}}
	for _, p := range h.projects {
		pw := func() ProjectWire {
			p.mu.Lock()
			defer p.mu.Unlock()
			name := p.Name()
			pw := ProjectWire{ID: p.ID, Name: name, Status: StatusOK}
			switch {
			case p.missing():
				pw.Status = StatusMissing
				return pw
			case !p.hasProjectFile():
				pw.Status = StatusIncomplete
			}
			// The counts a tree would read; over a cap (or unreadable)
			// they are 0, and opening it says why.
			t, err := walk(r.Context(), p.root, name, walkCount, p.afterLstat)
			if err == nil {
				pw.Files = len(t.Files)
				for _, f := range t.Files {
					pw.Bytes += f.Size
				}
			}
			return pw
		}()
		out.Projects = append(out.Projects, pw)
	}
	writeEnvelope(w, h.log, contract.Success(out, nil, nil), nil)
}

// hasProjectFile: domainforge.yaml is a regular file at the root (a link
// is not followed, so a linked one does not count).
func (p *Project) hasProjectFile() bool {
	info, err := p.root.Lstat(model.ProjectFile)
	return err == nil && info.Mode().IsRegular()
}

// maxName bounds the name read from domainforge.yaml.
const maxName = 200

// Name is the project's name: domainforge.yaml's project.name (the file a
// regular one at the root, read only when under the file cap), else the
// directory's base name.
func (p *Project) Name() string {
	info, err := p.root.Lstat(model.ProjectFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFile {
		return p.Base
	}
	f, err := p.root.OpenFile(model.ProjectFile, os.O_RDONLY|syscallNonblock, 0)
	if err != nil {
		return p.Base
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return p.Base
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFile))
	if err != nil {
		return p.Base
	}
	var doc struct {
		Project struct {
			Name string `yaml:"name"`
		} `yaml:"project"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return p.Base
	}
	name := strings.Join(strings.Fields(doc.Project.Name), " ")
	if name == "" || len(name) > maxName {
		return p.Base
	}
	return name
}

// tree is GET /{id}/tree: it waits while another command holds the
// project's lease (at most LeaseWait, then files.busy), then takes the
// encode slot and the mutex, walks, and builds the reply's bytes. Both are
// let go before the reply is written, under a deadline of its own, so a
// reader that stalls holds only its own request slot.
func (h *handler) tree(w http.ResponseWriter, r *http.Request) {
	p, err := h.project(r)
	if err != nil {
		h.fail(w, err) // an unknown id never waits behind another tree
		return
	}
	ctx, mine := r.Context(), r.Header.Get(LeaseHeader)
	end := time.Now().Add(p.wait())
	for {
		if err := p.lockFree(ctx, mine, end); err != nil {
			h.fail(w, err)
			return
		}
		p.mu.Unlock() // the encode slot comes first: one order, encode then mu
		h.waiting.Add(1)
		select {
		case h.encode <- struct{}{}:
			h.waiting.Add(-1)
		case <-ctx.Done():
			h.waiting.Add(-1)
			h.fail(w, apiguard.Busy("the files API"))
			return
		}
		p.mu.Lock()
		if l := p.live(); l == nil || (mine != "" && sameLease(l.id, mine)) {
			break
		}
		p.mu.Unlock() // a lease began meanwhile: wait for it again
		<-h.encode
	}
	t, err := walkLocked(ctx, p, walkRead)
	p.mu.Unlock()
	if err != nil {
		<-h.encode
		h.fail(w, err)
		return
	}
	etag := `"` + t.Stamp + `"`
	if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
		<-h.encode
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set(ExitHeader, "0")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	t.CaseInsensitive = p.Fold
	exit, status, b := encodeEnvelope(h.log, contract.Success(t, nil, nil), nil)
	t = TreeOut{} // the bytes are in b now
	<-h.encode
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(TreeWriteTimeout))
	w.Header().Set("ETag", etag)
	send(w, exit, status, b)
}

// stamp is GET /{id}/stamp: it waits for another command's lease, as tree
// does.
func (h *handler) stamp(w http.ResponseWriter, r *http.Request) {
	p, err := h.project(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	if err := p.lockFree(r.Context(), r.Header.Get(LeaseHeader), time.Now().Add(p.wait())); err != nil {
		h.fail(w, err)
		return
	}
	t, err := walkLocked(r.Context(), p, walkHash)
	p.mu.Unlock()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.log, contract.Success(StampOut{Stamp: t.Stamp}, nil, nil), nil)
}

// sizes is GET /{id}/sizes: the list's walk (it reads nothing) of one
// project, under its mutex as the list's is (it never waits for a lease:
// a listing, not a state a command wrote).
func (h *handler) sizes(w http.ResponseWriter, r *http.Request) {
	p, err := h.project(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	p.mu.Lock()
	t, err := walkLocked(r.Context(), p, walkCount)
	p.mu.Unlock()
	if err != nil {
		h.fail(w, err)
		return
	}
	out := SizesOut{Files: make([]SizeWire, 0, len(t.Files))}
	for _, f := range t.Files {
		out.Files = append(out.Files, SizeWire{Path: f.Path, Size: f.Size})
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	writeEnvelope(w, h.log, contract.Success(out, nil, nil), nil)
}

// serveCall is one write call: its body read (at most max bytes; over it
// files.too_large), then do under the project's mutex with timeout on its
// context. A call whose deadline passed while it waited for the mutex is
// refused, never done late: its client has given up.
func serveCall[In, Out any](h *handler, w http.ResponseWriter, r *http.Request, max int, timeout time.Duration,
	do func(ctx context.Context, p *Project, in In) (Out, error)) {
	p, err := h.project(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	var in In
	if err := apiguard.ReadJSON(r, max, &in); err != nil {
		if contract.ProblemsOf(err)[0].Code == apiguard.CodeTooLarge {
			err = tooLarge("the request's body is over " + strconv.Itoa(max>>20) + " MiB")
			if max < 1<<20 {
				err = tooLarge("the request's body is over " + strconv.Itoa(max>>10) + " KiB")
			}
		}
		h.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	out, err := func() (Out, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		var zero Out
		if ctx.Err() != nil {
			return zero, apiguard.Busy("the files API")
		}
		if p.missing() {
			return zero, gone(p.Name())
		}
		return do(ctx, p, in)
	}()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.log, contract.Success(out, nil, nil), nil)
}

// begin is POST /{id}/begin {stamp}: files.busy while another lease is
// live, files.changed when a fresh walk's stamp is not the one the command
// loaded (DiskProjects.tla's Begin, in that order), else a new lease.
func (h *handler) begin(w http.ResponseWriter, r *http.Request) {
	serveCall(h, w, r, MaxBody, WalkTimeout, func(ctx context.Context, p *Project, in BeginIn) (BeginOut, error) {
		if in.Stamp == "" || len(in.Stamp) > MaxStamp {
			return BeginOut{}, apiguard.BadRequest("begin carries the stamp of the tree the command loaded")
		}
		if p.live() != nil {
			return BeginOut{}, busy()
		}
		name := p.Name()
		t, err := walk(ctx, p.root, name, walkHash, p.afterLstat)
		if err != nil {
			return BeginOut{}, err
		}
		if t.Stamp != in.Stamp {
			return BeginOut{}, contract.Fail(contract.ExitConflict, CodeChanged,
				"project "+name+" changed on disk since this command read it", "run the command again")
		}
		l, err := p.begin()
		if err != nil {
			return BeginOut{}, err
		}
		if ctx.Err() != nil {
			// The client went (or the call ran out) before it could read
			// the lease: nobody could end it, so it goes now.
			p.release(l)
			return BeginOut{}, apiguard.Busy("the files API")
		}
		return BeginOut{Lease: l.id, TTLms: p.ttl().Milliseconds()}, nil
	})
}

func (h *handler) write(w http.ResponseWriter, r *http.Request) {
	serveCall(h, w, r, MaxWriteBody, CallTimeout, func(_ context.Context, p *Project, in WriteIn) (WriteOut, error) {
		l, err := p.held(in.Lease)
		if err != nil {
			return WriteOut{}, err
		}
		return p.write(l, in)
	})
}

func (h *handler) rename(w http.ResponseWriter, r *http.Request) {
	serveCall(h, w, r, MaxBody, CallTimeout, func(_ context.Context, p *Project, in RenameIn) (RenameOut, error) {
		l, err := p.held(in.Lease)
		if err != nil {
			return RenameOut{}, err
		}
		return p.rename(l, in)
	})
}

func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	serveCall(h, w, r, MaxBody, CallTimeout, func(_ context.Context, p *Project, in RemoveIn) (Empty, error) {
		l, err := p.held(in.Lease)
		if err != nil {
			return Empty{}, err
		}
		return Empty{}, p.remove(l, in)
	})
}

// end is POST /{id}/end {lease}: lets the lease go, removing the temp
// files it wrote and did not rename (a command that failed part way); a
// lease already gone is no error.
func (h *handler) end(w http.ResponseWriter, r *http.Request) {
	serveCall(h, w, r, MaxBody, CallTimeout, func(_ context.Context, p *Project, in EndIn) (Empty, error) {
		if l := p.live(); l != nil && sameLease(l.id, in.Lease) {
			p.expire(l)
		}
		return Empty{}, nil
	})
}

// walkLocked is one walk of p, under its mutex (held by the caller).
func walkLocked(ctx context.Context, p *Project, mode walkMode) (TreeOut, error) {
	name := p.Name()
	if p.missing() {
		return TreeOut{}, gone(name)
	}
	t, err := walk(ctx, p.root, name, mode, p.afterLstat)
	if err != nil {
		return TreeOut{}, err
	}
	if t.Files == nil {
		t.Files = []FileWire{}
	}
	if t.Dirs == nil {
		t.Dirs = []string{}
	}
	if t.Links == nil {
		t.Links = []LinkWire{}
	}
	if t.Skipped == nil {
		t.Skipped = []SkippedWire{}
	}
	return t, nil
}

func (h *handler) fail(w http.ResponseWriter, err error) {
	writeEnvelope(w, h.log, contract.Failure[struct{}](err), err)
}

// statusOf maps an exit code (and the first problem's code) to an HTTP
// status (contract.md, Files API).
func statusOf(exit int, problems []contract.Problem) int {
	code := ""
	if len(problems) > 0 {
		code = problems[0].Code
	}
	switch exit {
	case contract.ExitOK:
		return http.StatusOK
	case contract.ExitUsage:
		switch code {
		case CodeUnauthorized:
			return http.StatusUnauthorized
		case apiguard.CodeForbidden:
			return http.StatusForbidden
		case apiguard.CodeTooLarge, CodeTooLarge:
			return http.StatusRequestEntityTooLarge
		}
		return http.StatusBadRequest
	case contract.ExitNotFound:
		return http.StatusNotFound
	case contract.ExitUnavailable:
		return http.StatusServiceUnavailable
	case contract.ExitInvalid:
		return http.StatusUnprocessableEntity
	case contract.ExitConflict:
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// serverFailed is what an untyped error (a bug, or a call past its
// deadline) becomes on the wire: files.unavailable with a generic
// message, never exit 70 and never an error's text (it may name a path).
func serverFailed() error {
	return contract.Fail(contract.ExitUnavailable, CodeUnavailable,
		"the files API failed on the server; its log has the details", "run the command again")
}

func writeEnvelope[T any](w http.ResponseWriter, log *slog.Logger, env contract.Envelope[T], err error) {
	exit, status, b := encodeEnvelope(log, env, err)
	send(w, exit, status, b)
}

// encodeEnvelope is env's bytes, exit code and HTTP status (an untyped
// err the generic files.unavailable).
func encodeEnvelope[T any](log *slog.Logger, env contract.Envelope[T], err error) (int, int, []byte) {
	exit := contract.ExitCode(err)
	if exit == contract.ExitInternal {
		if log != nil && !errors.Is(err, context.Canceled) {
			log.Error("files API request failed", "error", err)
		}
		err = serverFailed()
		env, exit = contract.Failure[T](err), contract.ExitUnavailable
	}
	b, merr := json.Marshal(env)
	if merr != nil {
		if log != nil {
			log.Error("files API response does not encode", "error", merr)
		}
		exit, b = contract.ExitUnavailable, []byte(`{"ok":false,"data":null,"problems":[{"code":"files.unavailable","severity":"error","message":"the files API failed on the server; its log has the details"}],"next":[]}`)
		return exit, http.StatusServiceUnavailable, b
	}
	return exit, statusOf(exit, env.Problems), b
}

// send writes an encoded envelope.
func send(w http.ResponseWriter, exit, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(ExitHeader, strconv.Itoa(exit))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
