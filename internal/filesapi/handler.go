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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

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
	mu   sync.Mutex  // one call at a time per project (the lease is A2)
	// afterLstat, when set (tests only, before serving), runs in each walk
	// between an entry's Lstat and its open.
	afterLstat func(rel string)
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
	// Everything else (the write calls are A2) answers an envelope, never
	// the mux's plain-text 404 or 405.
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		h.fail(w, apiguard.BadRequest("the files API has no such call"))
	})
	rf := apiguard.Refusals{
		Fail:      h.fail,
		Forbidden: func(what string) error { return apiguard.Forbidden("the files API", what) },
		Busy:      func() error { return apiguard.Busy("the files API") },
	}
	limited := apiguard.Limit(rf, apiguard.NewSlots(MaxConcurrent), WalkTimeout, mux)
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

func (h *handler) tree(w http.ResponseWriter, r *http.Request) {
	if _, err := h.project(r); err != nil {
		h.fail(w, err) // an unknown id never waits behind another tree
		return
	}
	h.waiting.Add(1)
	select {
	case h.encode <- struct{}{}:
		h.waiting.Add(-1)
		defer func() { <-h.encode }()
	case <-r.Context().Done():
		h.waiting.Add(-1)
		h.fail(w, apiguard.Busy("the files API"))
		return
	}
	p, t, err := h.walk(r, walkRead)
	if err != nil {
		h.fail(w, err)
		return
	}
	etag := `"` + t.Stamp + `"`
	w.Header().Set("ETag", etag)
	if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set(ExitHeader, "0")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	t.CaseInsensitive = p.Fold
	writeEnvelope(w, h.log, contract.Success(t, nil, nil), nil)
}

func (h *handler) stamp(w http.ResponseWriter, r *http.Request) {
	_, t, err := h.walk(r, walkHash)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.log, contract.Success(StampOut{Stamp: t.Stamp}, nil, nil), nil)
}

// walk is one walk of the request's project, under its mutex.
func (h *handler) walk(r *http.Request, mode walkMode) (*Project, TreeOut, error) {
	p, err := h.project(r)
	if err != nil {
		return nil, TreeOut{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	name := p.Name()
	if p.missing() {
		return nil, TreeOut{}, gone(name)
	}
	t, err := walk(r.Context(), p.root, name, mode, p.afterLstat)
	if err != nil {
		return nil, TreeOut{}, err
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
	return p, t, nil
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
		case apiguard.CodeTooLarge:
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
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(ExitHeader, strconv.Itoa(exit))
	w.WriteHeader(statusOf(exit, env.Problems))
	_, _ = w.Write(b)
}
