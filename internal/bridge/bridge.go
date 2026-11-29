// Package bridge is the playground's Go side of the worker protocol
// (docs/contract.md, Playground worker protocol; docs/playground.md): the
// domainforge object web/worker.js calls. It is plain Go and tested
// natively over storetest.MemBackend: reading a request (every cap checked
// before a string is copied), building the CLI's options for the open
// project (its Files, the read-only refusal, the stamp and its guard, file
// flags, in-process results), running one command at a time with
// cancellation, and the zip export and import. The js.Value glue (a Value
// over js.Value, the Promises, the domainforge object) is in js_js.go;
// cmd/domainforge/main_js.go only wires it.
//
// Every call answers one reply shape (Reply): run and its usage errors
// {exit, stdout, stderr, wrote, inproc?, stamp?}; the zip calls {ok: true,
// ...} or {ok: false, code, error}, code "" when the failure is not a
// coded problem.
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/exprlex"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/schemaapi"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Caps on a request: at most MaxFiles file entries, each path at most
// MaxPathLen long (also the project directory and the API's URL), at most
// MaxArgs arguments of MaxArgBytes in all, a guard of at most MaxGuard
// characters (a stamp is 64 hex digits).
const (
	MaxFiles    = 16
	MaxPathLen  = 4 << 10
	MaxArgs     = 4096
	MaxArgBytes = cliform.MaxLine
	MaxGuard    = 128
	MaxOthers   = 2
)

// BrowserCheckCaps are the most gen check may take in a tab (core.Deps.
// CheckCaps): one worker (wasm runs one thread), 128 MiB of stored states
// as counted (resident memory on one worker measured natively at about
// 2.1 times that: 33 MB counted, 69 MB resident on checkout's flow at
// decimal_scale 2), a million states, a minute for the whole run, a
// million elements in one set or function (each a value tree the store
// does not count) and an evaluation nested 20,000 deep. A check over them stops with tla.too_large or
// tla.timeout, never by exhausting the tab. It yields to the worker's
// event loop every so often (a millisecond's sleep parks the Go side), so
// a cancel, a lock callback or a broadcast is handled during a long check
// rather than after it.
var BrowserCheckCaps = core.CheckCaps{MaxStates: 1_000_000, MaxMemoryMB: 128, TimeoutSecs: 60, Workers: 1,
	MaxSetSize: 1_000_000, MaxEvalDepth: 20_000,
	Yield: func() { time.Sleep(time.Millisecond) }}

// otherDir is a project directory a request may open besides the open
// project (Request.Others): /projects/<name>, a playground project name.
var otherDir = regexp.MustCompile(`^/projects/[a-z0-9][a-z0-9._-]{0,63}$`)

// Reply is what a call resolves with, as the worker reads it: values
// js.ValueOf takes, and []byte for a Uint8Array.
type Reply = map[string]any

// Request is what run copies out of its arguments before it returns.
type Request struct {
	Args     []string
	Project  string // the open project's directory, /projects/<name> or /disk/<id> ("" for none)
	Writable bool   // this tab holds the project's lock
	API      string // the schema API's base URL ("" leaves search unavailable)
	// FilesAPI is the files API's base URL (…/api/files) and Token the
	// launch's token it wants: a /disk/<id> project is read through them
	// (docs/playground.md, Disk projects). The page posts the token to the
	// worker beside api (slice B).
	FilesAPI string
	Token    string
	Files    map[string]string
	Stdin    string
	InProc   bool
	Stamp    bool   // reply with the files' fingerprint
	Guard    string // the fingerprint the files must still have ("": none)
	// GuardShown: the guard is the stamp of what the page showed (a case
	// named by its number), not of a dry run: its refusal says so
	// (CodeChangedSinceShown).
	GuardShown bool
	ID         int // the worker's request id, for cancel
	// Others are project directories the command may open besides the
	// open project, each writable or read-only (the worker's duplicate:
	// the source read-only, the copy writable). Only the worker's own
	// handlers set it; at most MaxOthers, each /projects/<name>.
	Others map[string]bool
}

// Type is a JS value's type, as the glue reports it.
type Type uint8

// The types a Value has.
const (
	TypeUndefined Type = iota
	TypeNull
	TypeBool
	TypeNumber
	TypeString
	TypeObject // arrays and Uint8Arrays included
	TypeOther
)

// Value is a JS value as the bridge reads it. Lengths are read before
// anything is copied, so a cap refuses an oversized string without its
// ever reaching Go.
type Value interface {
	Type() Type
	IsArray() bool
	// Len is a string's length in UTF-16 units, an array's length.
	Len() int
	// String copies a string; Prefix its first n UTF-16 units.
	String() string
	Prefix(n int) string
	Index(i int) Value
	Get(key string) Value
	// Keys is Object.keys of an object, an array of strings.
	Keys() Value
	Int() int
	Truthy() bool
	// ByteLength is a Uint8Array's length (false for any other value);
	// Bytes copies it.
	ByteLength() (int, bool)
	Bytes() []byte
}

// Text copies at most core.MaxDocumentBytes+1 UTF-16 units of a string
// (each is at least one UTF-8 byte), so oversized content is refused by
// core (apply.too_large) as on the command line, without the whole string
// ever being copied into Go; "" for anything but a string.
func Text(v Value) string {
	if v.Type() != TypeString {
		return ""
	}
	if v.Len() > core.MaxDocumentBytes+1 {
		return v.Prefix(core.MaxDocumentBytes + 1)
	}
	return v.String()
}

// Str is a short string (a path, a URL): "" for anything but a string of
// at most MaxPathLen UTF-16 units.
func Str(v Value) string {
	if v.Type() != TypeString || v.Len() > MaxPathLen {
		return ""
	}
	return v.String()
}

// Parse reads run(argv, opts). It never panics (a panic in the glue's
// callback would kill the instance): one is the bad request's error.
func Parse(argv []Value) (r Request, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("bad request: %v", p)
		}
	}()
	if len(argv) == 0 || !argv[0].IsArray() {
		return r, errors.New("run needs an array of arguments")
	}
	n := argv[0].Len()
	if n > MaxArgs {
		return r, fmt.Errorf("over %d arguments", MaxArgs)
	}
	size := 0
	for i := range n {
		a := argv[0].Index(i)
		if a.Type() != TypeString {
			return r, fmt.Errorf("argument %d is not a string", i)
		}
		if size += a.Len(); size > MaxArgBytes {
			return r, fmt.Errorf("the arguments are over %d bytes", MaxArgBytes)
		}
		r.Args = append(r.Args, a.String())
	}
	if len(argv) < 2 || argv[1].Type() != TypeObject {
		return r, nil
	}
	o := argv[1]
	r.Project, r.API, r.Stdin = Str(o.Get("project")), Str(o.Get("api")), Text(o.Get("stdin"))
	r.FilesAPI, r.Token = Str(o.Get("filesApi")), Str(o.Get("token"))
	r.Writable, r.InProc, r.Stamp = o.Get("writable").Truthy(), o.Get("inproc").Truthy(), o.Get("stamp").Truthy()
	// A guard is refused when it is not a stamp, never dropped: dropping
	// it would let the write through unchecked.
	if g := o.Get("guard"); g.Type() != TypeUndefined && g.Type() != TypeNull {
		if g.Type() != TypeString || g.Len() == 0 || g.Len() > MaxGuard {
			return r, fmt.Errorf("guard is not a stamp (a string of 1 to %d characters)", MaxGuard)
		}
		r.Guard = g.String()
	}
	r.GuardShown = o.Get("guardShown").Truthy()
	if id := o.Get("id"); id.Type() == TypeNumber {
		r.ID = id.Int()
	}
	if r.Others, err = parseOthers(o.Get("others")); err != nil {
		return r, err
	}
	if r.Files, err = parseFiles(o.Get("files")); err != nil {
		return r, err
	}
	return r, nil
}

// parseOthers reads opts.others: at most MaxOthers /projects/<name>
// directories, each writable (true) or read-only; nil when absent.
func parseOthers(ot Value) (map[string]bool, error) {
	if ot.Type() != TypeObject {
		return nil, nil
	}
	keys := ot.Keys()
	if keys.Len() > MaxOthers {
		return nil, fmt.Errorf("over %d other project directories", MaxOthers)
	}
	out := map[string]bool{}
	for i := range keys.Len() {
		k := Str(keys.Index(i))
		if !otherDir.MatchString(k) {
			return nil, errors.New("another project directory is /projects/<name>")
		}
		out[k] = ot.Get(k).Truthy()
	}
	return out, nil
}

// parseFiles reads opts.files: at most MaxFiles paths of at most
// MaxPathLen bytes; nil when absent.
func parseFiles(f Value) (map[string]string, error) {
	if f.Type() != TypeObject {
		return nil, nil
	}
	keys := f.Keys()
	if keys.Len() > MaxFiles {
		return nil, fmt.Errorf("over %d files", MaxFiles)
	}
	out := map[string]string{}
	for i := range keys.Len() {
		kv := keys.Index(i)
		// A UTF-16 unit is at least one byte: over the cap in units is
		// over it in bytes, and is never copied.
		if kv.Len() > MaxPathLen {
			return nil, fmt.Errorf("a file path is over %d bytes", MaxPathLen)
		}
		k := kv.String()
		if len(k) > MaxPathLen {
			return nil, fmt.Errorf("a file path is over %d bytes", MaxPathLen)
		}
		out[k] = Text(f.Get(k))
	}
	return out, nil
}

// BadRequest is run's reply to a request Parse refused: a usage error.
func BadRequest(err error) Reply {
	return Reply{"exit": contract.ExitUsage, "stdout": "", "stderr": "error: " + err.Error() + "\n", "wrote": false}
}

// Bridge is the instance's state: one command at a time, and how to
// cancel it. Backend opens the browser's storage (OPFS in the page) for
// /projects/; a /disk/<id> project is a store.HTTPBackend over the
// request's files API, whose kept trees live in disk for the session.
type Bridge struct {
	Backend func() store.Backend
	// HTTP is the files API's client (nil: one of its own per call).
	HTTP *http.Client

	disk store.DiskSession

	one    sync.Mutex // one command at a time, whatever the page sends
	mu     sync.Mutex
	cancel context.CancelFunc // the command in flight's; nil when idle
	id     int                // the command in flight's Request.ID
	cat    catalog            // the operations, for Complete
}

// Cancel cancels the command run with id, if it is the one in flight.
func (b *Bridge) Cancel(id int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel == nil || b.id != id {
		return false // finished, or another command's: nothing to do
	}
	b.cancel()
	return true
}

// Run runs one command under the command lock; a panic is exit 70, never
// a wedged queue.
func (b *Bridge) Run(req Request) (res Reply) {
	b.one.Lock()
	defer b.one.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.cancel, b.id = cancel, req.ID
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.cancel = nil
		b.mu.Unlock()
		cancel()
	}()
	defer func() {
		// cli.Run recovers (Options.Recover); this is the last resort, for
		// a panic outside the command tree.
		if p := recover(); p != nil {
			res = Internal(p)
		}
	}()
	var stdout, stderr bytes.Buffer
	st := &runState{ctx: ctx}
	// The command's write leases end when it does: success, failure, a
	// cancel or a panic (Close ends them on a context of its own).
	defer st.close()
	code := cli.Run(ctx, req.Args, &stdout, &stderr, b.options(req, st))
	res = Reply{"exit": code, "stdout": stdout.String(), "stderr": stderr.String(), "wrote": st.wrote()}
	if st.inproc != "" {
		res["inproc"] = st.inproc
	}
	if req.Stamp {
		res["stamp"] = st.stamp
		// A disk project's: the files API's stamp of the tree the command
		// read, which the page compares GET /{id}/stamp with.
		// With the stamps of the imports it read (store.HTTPImports'
		// Stamps), so an outside edit to an import reloads too.
		if hb := st.disks[path.Clean(req.Project)]; hb != nil && store.IsDiskDir(req.Project) {
			ds := hb.LoadedStamp(req.Project)
			if ds != "" && st.imports != nil {
				ds += st.imports.Stamps()
			}
			res["diskStamp"] = ds
		}
	}
	return res
}

// runState is what one command's options collect.
type runState struct {
	ctx     context.Context  // the command's: a disk project's calls are cancelled with it
	opened  []*store.Browser // every Files the command opened
	inproc  string
	stamp   string
	stamped bool // the project's first open took the stamp (and checked the guard)
	// disks are the command's disk backends, one per project, shared by
	// every open of it: one lease, one Load's hashes.
	disks map[string]*store.HTTPBackend
	// imports is a disk project's import opener (nil for OPFS: every
	// import import.unavailable).
	imports *store.HTTPImports
}

// close ends the command's write leases.
func (s *runState) close() {
	for _, hb := range s.disks {
		_ = hb.Close()
	}
}

func (s *runState) wrote() bool {
	for _, f := range s.opened {
		if f.Wrote() {
			return true
		}
	}
	return false
}

// disk is where a request reaches the files API.
type disk struct{ api, token string }

func diskOf(r Request) disk { return disk{api: r.FilesAPI, token: r.Token} }

// open opens dir's files (locked: read-only): a /disk/ directory through
// the files API (st's backend for it, made on its first open; st nil: one
// of its own, for a read outside a command), else the browser's storage.
func (b *Bridge) open(ctx context.Context, st *runState, d disk, dir string, locked error) (*store.Browser, error) {
	if store.IsDiskDir(dir) {
		if d.api == "" {
			return nil, contract.Fail(contract.ExitUnavailable, filesapi.CodeUnavailable,
				"disk projects need domainforge serve --project", "open the URL domainforge serve printed")
		}
		key := path.Clean(dir)
		hb := (*store.HTTPBackend)(nil)
		if st != nil {
			hb = st.disks[key]
		}
		if hb == nil {
			hb = &store.HTTPBackend{Base: d.api, Token: d.token, HTTP: b.HTTP, Ctx: ctx, Session: &b.disk}
			if st != nil {
				if st.disks == nil {
					st.disks = map[string]*store.HTTPBackend{}
				}
				st.disks[key] = hb
			}
		}
		return store.OpenBrowser(hb, dir, locked)
	}
	return store.OpenBrowser(b.Backend(), dir, locked)
}

// name is how a message names the project at dir: a disk project by its
// name (the last tree's), never /disk/<id>.
func (b *Bridge) name(dir string) string {
	if store.IsDiskDir(dir) {
		return (&store.HTTPBackend{Session: &b.disk}).ProjectName(dir)
	}
	return dir
}

// diskOps are the operations that make, copy or remove a project
// directory: never on disk from the page.
var diskOps = map[string]bool{"init": true, "project.delete": true, "project.duplicate": true}

// projectUnavailable refuses one of diskOps on a /disk/ directory.
func projectUnavailable() error {
	return contract.Fail(contract.ExitUnavailable, core.CodeProjectUnavailable,
		"serve never makes, moves or removes a project directory on disk; use the CLI", "")
}

// namesDisk reports whether the command names a /disk/ directory: the
// open project, or any argument that resolves under /disk/ from it (a
// source, a destination, --project's value).
func namesDisk(req Request) bool {
	if store.IsDiskDir(req.Project) {
		return true
	}
	for _, a := range req.Args {
		if v, ok := strings.CutPrefix(a, "--project="); ok {
			a = v
		}
		if !path.IsAbs(a) {
			a = path.Join("/", req.Project, a)
		}
		if store.IsDiskDir(a) {
			return true
		}
	}
	return false
}

// options are the CLI's options for req, collecting into st: only the
// open project's files (read-only when this tab does not hold its lock)
// and req.Others (openFiles),
// the stamp and its guard at the first open, file flags from req.Files,
// the schema API, and the in-process result.
func (b *Bridge) options(req Request, st *runState) cli.Options {
	caps := BrowserCheckCaps
	opts := cli.Options{
		Build:         buildinfo.Get(),
		NoConfigFiles: true,
		Recover:       true,
		CheckCaps:     &caps,
		WorkDir:       req.Project,
		Stdin:         strings.NewReader(req.Stdin),
		Seams: cli.SchemaOnly(func(cli.Env) core.SchemaDB {
			if req.API != "" {
				return &schemaapi.Client{Base: req.API}
			}
			return schemadb.Unavailable{
				Message: "the schema API is not connected",
				Hint:    "open the playground through domainforge serve",
			}
		}),
		ReadFile: func(p string) (io.ReadCloser, error) {
			if s, ok := req.Files[p]; ok {
				return io.NopCloser(strings.NewReader(s)), nil
			}
			return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
		},
	}
	var locked error
	switch {
	case !req.Writable && store.IsDiskDir(req.Project):
		// Another tab holds the disk project's Web Lock (the page's, slice B):
		// named as messages name it, never /disk/<id>.
		locked = store.Locked(b.name(req.Project))
	case !req.Writable:
		locked = store.Locked(path.Base(req.Project))
	}
	opts.OpenFiles = func(dir string) (core.Files, error) { return b.openFiles(req, st, locked, dir) }
	if store.IsDiskDir(req.Project) && req.FilesAPI != "" {
		// A disk project's imports, resolved by serve under its user's
		// import_roots (docs/playground.md, Disk projects); an OPFS
		// project has none (import.unavailable).
		st.imports = &store.HTTPImports{Base: req.FilesAPI, Token: req.Token, HTTP: b.HTTP, Ctx: st.ctx}
		opts.Imports = func([]string) core.ImportOpener { return st.imports }
	}
	disky := namesDisk(req)
	if locked != nil || disky {
		opts.Refuse = func(op string, readOnly bool) error {
			switch {
			case diskOps[op] && disky:
				return projectUnavailable()
			case readOnly || req.Project == "":
				return nil
			}
			return locked
		}
	}
	if req.InProc {
		opts.Results = func(_ string, data any) {
			if b, err := core.InProcessJSON(data); err == nil {
				st.inproc = string(b)
			}
		}
	}
	return opts
}

// openFiles is the CLI's OpenFiles for req: one of req.Others (as it
// says, writable or read-only), else only the open project (read-only
// when locked), whose first open takes the stamp and checks the guard.
func (b *Bridge) openFiles(req Request, st *runState, locked error, dir string) (core.Files, error) {
	dir = path.Clean(dir)
	if writable, ok := req.Others[dir]; ok && dir != req.Project && !store.IsDiskDir(dir) {
		var lock error
		if !writable {
			lock = store.Locked(path.Base(dir))
		}
		f, err := b.open(st.ctx, st, diskOf(req), dir, lock)
		if err == nil {
			st.opened = append(st.opened, f)
		}
		return f, err
	}
	if req.Project == "" {
		return nil, errors.New("no project is open (pick or create one)")
	}
	if dir != req.Project {
		if store.IsDiskDir(dir) {
			return nil, projectUnavailable()
		}
		return nil, fmt.Errorf("only the open project (%s) is available in the playground", b.name(req.Project))
	}
	f, err := b.open(st.ctx, st, diskOf(req), req.Project, locked)
	if err != nil {
		return f, err
	}
	st.opened = append(st.opened, f)
	if !st.stamped {
		st.stamped = true
		if err := stampFiles(f, req, &st.stamp); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// CodeChangedSinceShown refuses a guarded run whose guard is the stamp of
// what the page showed (GuardShown) when the files changed since: the
// TUI's tui.changed_since_shown.
const CodeChangedSinceShown = "page.changed_since_shown"

// stampFiles takes the stamp of the command's first load of the project
// and checks the guard against it (the worker runs one request at a time,
// so nothing of this tab's writes in between).
func stampFiles(f *store.Browser, req Request, stamp *string) error {
	if !req.Stamp && req.Guard == "" {
		return nil
	}
	var err error
	if *stamp, err = bundle.Fingerprint(f); err != nil {
		return fmt.Errorf("fingerprint the project: %w", err)
	}
	if req.Guard != "" && *stamp != req.Guard && req.GuardShown {
		return contract.Fail(contract.ExitConflict, CodeChangedSinceShown,
			"the project changed since this was shown; nothing was written: look again, then retry", "")
	}
	if req.Guard != "" && *stamp != req.Guard {
		return contract.Fail(contract.ExitConflict, core.CodeGenChangedSince,
			"the model or the generated files changed since the dry run shown; nothing was written: review the new dry run, then write", "")
	}
	return nil
}

// Exclusive runs fn under the command lock (the zip calls run one at a
// time with the commands); a panic is the internal failure.
func (b *Bridge) Exclusive(fn func() Reply) (res Reply) {
	b.one.Lock()
	defer b.one.Unlock()
	defer func() {
		if p := recover(); p != nil {
			res = ZipInternal(p)
		}
	}()
	return fn()
}

// Internal is run's reply to a panic: exit 70, never a stack.
func Internal(p any) Reply {
	return Reply{"exit": contract.ExitInternal, "stdout": "", "stderr": fmt.Sprintf("error: internal: %v\n", p), "wrote": false}
}

// ZipInternal is a zip call's reply to a panic.
func ZipInternal(p any) Reply { return fail("internal", fmt.Sprintf("internal: %v", p)) }

// fail is a failed zip call's reply.
func fail(code, msg string) Reply { return Reply{"ok": false, "code": code, "error": msg} }

// failed is a zip call's failure: the first problem's code and message (a
// *contract.Error), else the error's text with no code.
func failed(err error) Reply {
	var ce *contract.Error
	if errors.As(err, &ce) && len(ce.Problems) > 0 {
		return fail(ce.Problems[0].Code, ce.Problems[0].Message)
	}
	return fail("", err.Error())
}

// ExportZip zips the open project, exportZip({project, specsOnly}):
// {ok, data (bytes), files: [paths]}.
func (b *Bridge) ExportZip(args []Value) Reply {
	if len(args) == 0 || args[0].Type() != TypeObject {
		return fail("", "exportZip needs {project}")
	}
	dir := Str(args[0].Get("project"))
	if dir == "" {
		return fail("", "no project is open (pick or create one)")
	}
	d := disk{api: Str(args[0].Get("filesApi")), token: Str(args[0].Get("token"))}
	f, err := b.open(context.Background(), nil, d, dir, nil)
	if err != nil {
		return failed(err)
	}
	e, err := bundle.Export(f, args[0].Get("specsOnly").Truthy())
	if err != nil {
		return failed(err)
	}
	names := make([]any, len(e.Files))
	for i, n := range e.Files {
		names[i] = n
	}
	return Reply{"ok": true, "data": e.Data, "files": names}
}

// ImportZip checks an archive (a Uint8Array; checkZip) and, with write,
// writes it into the project directory opts.project, which the worker has
// just made (and holds the lock of): importZip(bytes, {project}). Every
// cap is checked before anything is written (the size before the bytes
// are copied); a failed write removes what it wrote. {ok, files: n,
// skipped: [{path, why}], wrapper}, or {ok: false, code, error}.
func (b *Bridge) ImportZip(args []Value, write bool) Reply {
	if len(args) == 0 {
		return fail("", "importZip needs the archive's bytes")
	}
	n, ok := args[0].ByteLength()
	if !ok {
		return fail("", "importZip needs the archive's bytes")
	}
	if n > bundle.MaxArchive {
		return fail(bundle.CodeTooLarge, fmt.Sprintf("the archive is %d bytes, over %d MiB", n, bundle.MaxArchive>>20))
	}
	a, err := bundle.Read(args[0].Bytes())
	if err != nil {
		return failed(err)
	}
	if write {
		if len(args) < 2 || args[1].Type() != TypeObject {
			return fail("", "importZip needs {project}")
		}
		dir := Str(args[1].Get("project"))
		if store.IsDiskDir(dir) {
			return failed(projectUnavailable())
		}
		f, err := b.open(context.Background(), nil, disk{}, dir, nil)
		if err != nil {
			return failed(err)
		}
		if err := bundle.Write(f, a); err != nil {
			return failed(err)
		}
	}
	skipped := make([]any, len(a.Skipped))
	for i, s := range a.Skipped {
		skipped[i] = map[string]any{"path": s.Path, "why": s.Why}
	}
	return Reply{"ok": true, "files": len(a.Files), "skipped": skipped, "wrapper": a.Wrapper}
}

// Split is cliform.Split for the command bar: {argv} or {error}.
func Split(args []Value) Reply {
	if len(args) == 0 || args[0].Type() != TypeString {
		return Reply{"error": "split needs a string"}
	}
	if args[0].Len() > cliform.MaxLine {
		return Reply{"error": cliform.ErrTooLong.Error()}
	}
	words, err := cliform.Split(args[0].String())
	if err != nil {
		return Reply{"error": err.Error()}
	}
	out := make([]any, len(words))
	for i, w := range words {
		out[i] = w
	}
	return Reply{"argv": out}
}

// Line is cliform.Line for the page: the command as the CLI would print
// it, from the argv Split gave ("" for anything else).
func Line(args []Value) string {
	if len(args) == 0 || !args[0].IsArray() {
		return ""
	}
	n := args[0].Len()
	if n > MaxArgs {
		return ""
	}
	words := make([]string, 0, n)
	for i := range n {
		a := args[0].Index(i)
		if a.Type() != TypeString || a.Len() > MaxArgBytes {
			return ""
		}
		words = append(words, a.String())
	}
	return cliform.Line(words)
}

// ExprLex is the expression editor's lexer (internal/exprlex, the TUI's)
// for the page: exprLex(text, cursor) is {roles, in_string, token_start,
// token}, counted in UTF-16 units, or {error} for text over
// core.MaxCheckExpr units (rule typecheck and the guard flags refuse it
// anyway). Pure and quick, so the worker answers it outside its queue. A
// panic is an error result (it runs in the glue's callback).
func ExprLex(args []Value) (res Reply) {
	defer func() {
		if p := recover(); p != nil {
			res = Reply{"error": fmt.Sprintf("internal: %v", p)}
		}
	}()
	if len(args) == 0 || args[0].Type() != TypeString {
		return Reply{"error": "exprLex needs a string"}
	}
	if args[0].Len() > core.MaxCheckExpr {
		return Reply{"error": "too_large"}
	}
	cursor := args[0].Len()
	if len(args) > 1 && args[1].Type() == TypeNumber {
		cursor = args[1].Int()
	}
	l := exprlex.LexUTF16(args[0].String(), cursor)
	return Reply{"roles": l.Roles, "in_string": l.InString, "token_start": l.TokenStart, "token": l.Token}
}

// Limits are the caps and the name lists the page checks before it sends
// (web/limits.js: the worker passes them on in the ready status as
// limits), so the page holds no copy of its own: files and bytes for an
// attached file, archive for an import, expr for an expression, argBytes
// for a run's arguments in all, payload for one payload, simEvents for a
// simulation, sources for an element's sources, effects for a
// transition's, suggestTargets for a batch suggest, imports for the
// imports a disk project's stamp check asks for (store.HTTPImports'
// Stamps lines; web/disk.js's MAX_IMPORTS), and the rule severities and
// test expectations a form offers.
func Limits() map[string]any {
	return map[string]any{
		"files":          MaxFiles,
		"bytes":          core.MaxDocumentBytes,
		"archive":        bundle.MaxArchive,
		"expr":           core.MaxCheckExpr,
		"argBytes":       MaxArgBytes,
		"payload":        model.MaxPayloadBytes,
		"simEvents":      model.MaxSimEvents,
		"sources":        model.MaxSources,
		"effects":        model.MaxEffects,
		"suggestTargets": core.MaxSuggestTargets,
		"imports":        model.MaxImports,
		"severities":     model.RuleSeverities(),
		"expectations":   model.RuleExpectations(),
	}
}

// Constants are what the page reads off the domainforge object: limits
// (Limits, as JSON) and templates (init --template's, as JSON, for the
// picker's New from example).
func Constants() map[string]any {
	c := map[string]any{}
	if l, err := json.Marshal(Limits()); err == nil {
		c["limits"] = string(l)
	}
	if t, err := json.Marshal(core.ProjectTemplates()); err == nil {
		c["templates"] = string(t)
	}
	return c
}
