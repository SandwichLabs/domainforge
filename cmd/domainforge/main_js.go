//go:build js && wasm

// The browser build: the same Cobra tree, driven from the playground's Web
// Worker (web/worker.js).
//
//	const {exit, stdout, stderr, inproc, wrote} = await domainforge.run(argv, opts)
//	const {argv, error} = domainforge.split("schema search 'customer order'")
//	const line = domainforge.line(argv) // "domainforge schema search 'customer order'"
//	domainforge.cancel(id)              // cancels the command run with opts.id, if in flight
//
// run returns a Promise: it runs cli.Run in its own goroutine, because
// anything that awaits a promise (fetch for the schema API, OPFS) would
// deadlock inside the js.FuncOf callback. Commands run one at a time. opts:
//
//	project   the open project's directory, /projects/<name> ("" for none)
//	writable  whether this tab holds the project's lock
//	api       the schema API's base URL; "" leaves schema search unavailable
//	files     {path: content} for file flags (apply -f PATH)
//	stdin     what a file flag of "-" reads
//	inproc    return the operation's data with its in-process fields
//	stamp     return stamp: the fingerprint of the project's files as the
//	          command loaded them (bundle.Fingerprint)
//	guard     a stamp the files must still have: otherwise the command is
//	          refused, gen.changed_since_dry_run (exit 5), before it runs
//
// exportZip(opts) and checkZip(bytes), importZip(bytes, opts) are the
// header's Export .zip and Import (internal/bundle): Promises too, run one
// at a time with the commands.
//
// wrote is whether the command changed the project's files (the page
// validates again only then). A panic is the internal-error result (exit
// 70; the envelope with --json), never a stack.
//
// CLAUDE.md (Browser playground) and docs/contract.md have the protocol.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"syscall/js"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/exprlex"
	"github.com/SandwichLabs/domainforge/internal/schemaapi"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Bridge caps: at most this many file entries, each path this long.
const (
	maxFiles    = 16
	maxPathLen  = 4 << 10
	maxArgs     = 4096
	maxArgBytes = cliform.MaxLine
	maxGuard    = 128 // a stamp is 64 hex digits
)

// bridge is the instance's state: one command at a time, and how to
// cancel it.
type bridge struct {
	one    sync.Mutex // one command at a time, whatever the page sends
	mu     sync.Mutex
	cancel context.CancelFunc // the command in flight's; nil when idle
	id     int                // the command in flight's opts.id
}

func main() {
	b := &bridge{}
	api := js.Global().Get("Object").New()
	api.Set("run", js.FuncOf(func(_ js.Value, argv []js.Value) any { return b.run(argv) }))
	api.Set("cancel", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeNumber {
			return false
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.cancel == nil || b.id != args[0].Int() {
			return false // finished, or another command's: nothing to do
		}
		b.cancel()
		return true
	}))
	api.Set("exportZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return b.async(func() map[string]any { return exportZip(args) })
	}))
	api.Set("checkZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return b.async(func() map[string]any { return importZip(args, false) })
	}))
	api.Set("importZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return b.async(func() map[string]any { return importZip(args, true) })
	}))
	api.Set("split", js.FuncOf(split))
	api.Set("line", js.FuncOf(line))
	api.Set("exprLex", js.FuncOf(exprLex))
	api.Set("maxCheckExpr", core.MaxCheckExpr)
	api.Set("maxDocumentBytes", core.MaxDocumentBytes)
	api.Set("maxFiles", maxFiles)
	api.Set("maxArchive", bundle.MaxArchive)
	// The templates init --template takes, for the picker's New from example.
	if t, err := json.Marshal(core.ProjectTemplates()); err == nil {
		api.Set("templates", string(t))
	}
	js.Global().Set("domainforge", api)
	select {} // keep the Go runtime alive for later calls
}

// request is what run copies out of its arguments before it returns.
type request struct {
	args     []string
	project  string
	writable bool
	api      string
	files    map[string]string
	stdin    string
	inproc   bool
	stamp    bool   // reply with the files' fingerprint
	guard    string // the fingerprint the files must still have ("": none)
	id       int    // the worker's request id, for cancel
}

// strLen is a JS string's length in UTF-16 units, read without copying the
// string (syscall/js reads properties of objects only, so it boxes it).
func strLen(v js.Value) int { return js.Global().Get("Object").New(v).Get("length").Int() }

// text copies at most core.MaxDocumentBytes+1 UTF-16 units of a JS string,
// so oversized content is refused by core (apply.too_large) as on the
// command line, without the whole string ever being copied into Go.
func text(v js.Value) string {
	if v.Type() != js.TypeString {
		return ""
	}
	if strLen(v) > core.MaxDocumentBytes+1 {
		v = js.Global().Get("Object").New(v).Call("slice", 0, core.MaxDocumentBytes+1)
	}
	return v.String()
}

func str(v js.Value) string {
	if v.Type() != js.TypeString || strLen(v) > maxPathLen {
		return ""
	}
	return v.String()
}

func parse(argv []js.Value) (r request, err error) {
	defer func() {
		// A panic here would kill the instance (it runs in the callback).
		if p := recover(); p != nil {
			err = fmt.Errorf("bad request: %v", p)
		}
	}()
	if len(argv) == 0 || !js.Global().Get("Array").Call("isArray", argv[0]).Bool() {
		return r, fmt.Errorf("run needs an array of arguments")
	}
	n := argv[0].Length()
	if n > maxArgs {
		return r, fmt.Errorf("over %d arguments", maxArgs)
	}
	size := 0
	for i := range n {
		a := argv[0].Index(i)
		if a.Type() != js.TypeString {
			return r, fmt.Errorf("argument %d is not a string", i)
		}
		if size += strLen(a); size > maxArgBytes {
			return r, fmt.Errorf("the arguments are over %d bytes", maxArgBytes)
		}
		r.args = append(r.args, a.String())
	}
	if len(argv) < 2 || argv[1].Type() != js.TypeObject {
		return r, nil
	}
	o := argv[1]
	r.project, r.api, r.stdin = str(o.Get("project")), str(o.Get("api")), text(o.Get("stdin"))
	r.writable, r.inproc, r.stamp = o.Get("writable").Truthy(), o.Get("inproc").Truthy(), o.Get("stamp").Truthy()
	// A guard is refused when it is not a stamp, never dropped: dropping
	// it would let the write through unchecked.
	if g := o.Get("guard"); !g.IsUndefined() && !g.IsNull() {
		if g.Type() != js.TypeString || strLen(g) == 0 || strLen(g) > maxGuard {
			return r, fmt.Errorf("guard is not a stamp (a string of 1 to %d characters)", maxGuard)
		}
		r.guard = g.String()
	}
	if id := o.Get("id"); id.Type() == js.TypeNumber {
		r.id = id.Int()
	}
	if f := o.Get("files"); f.Type() == js.TypeObject {
		keys := js.Global().Get("Object").Call("keys", f)
		if keys.Length() > maxFiles {
			return r, fmt.Errorf("over %d files", maxFiles)
		}
		r.files = map[string]string{}
		for i := range keys.Length() {
			k := keys.Index(i).String()
			if len(k) > maxPathLen {
				return r, fmt.Errorf("a file path is over %d bytes", maxPathLen)
			}
			r.files[k] = text(f.Get(k))
		}
	}
	return r, nil
}

func (b *bridge) run(argv []js.Value) any {
	req, perr := parse(argv)
	var executor js.Func
	executor = js.FuncOf(func(_ js.Value, pa []js.Value) any {
		resolve := pa[0]
		go func() {
			defer executor.Release() // one per command: never leak it
			if perr != nil {
				resolve.Invoke(map[string]any{"exit": contract.ExitUsage, "stdout": "", "stderr": "error: " + perr.Error() + "\n"})
				return
			}
			resolve.Invoke(b.execute(req))
		}()
		return nil
	})
	return js.Global().Get("Promise").New(executor)
}

// execute runs one command; a panic is exit 70, never a wedged queue.
func (b *bridge) execute(req request) (res map[string]any) {
	b.one.Lock()
	defer b.one.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	b.mu.Lock()
	b.cancel, b.id = cancel, req.id
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.cancel = nil
		b.mu.Unlock()
		cancel()
	}()
	var stdout, stderr bytes.Buffer
	var inproc string
	var files []*store.Browser // every Files the command opened
	var stamp string
	defer func() {
		// cli.Run recovers (Options.Recover); this is the last resort, for
		// a panic outside the command tree.
		if p := recover(); p != nil {
			res = map[string]any{"exit": contract.ExitInternal, "stdout": "", "stderr": fmt.Sprintf("error: internal: %v\n", p)}
		}
	}()
	code := cli.Run(ctx, req.args, &stdout, &stderr, options(req, &inproc, &files, &stamp))
	wrote := false
	for _, f := range files {
		wrote = wrote || f.Wrote()
	}
	res = map[string]any{"exit": code, "stdout": stdout.String(), "stderr": stderr.String(), "wrote": wrote}
	if inproc != "" {
		res["inproc"] = inproc
	}
	if req.stamp {
		res["stamp"] = stamp
	}
	return res
}

// stampFiles takes the stamp of the command's first load of the project
// and checks the guard against it (the worker runs one request at a time,
// so nothing of this tab's writes in between).
func stampFiles(f *store.Browser, req request, stamp *string) error {
	if !req.stamp && req.guard == "" {
		return nil
	}
	var err error
	if *stamp, err = bundle.Fingerprint(f); err != nil {
		return fmt.Errorf("fingerprint the project: %w", err)
	}
	if req.guard != "" && *stamp != req.guard {
		return contract.Fail(contract.ExitConflict, CodeChangedSince,
			"the model or the generated files changed since the dry run shown; nothing was written: review the new dry run, then write", "")
	}
	return nil
}

// CodeChangedSince refuses a guarded command whose files are no longer
// the ones the page showed (Generate's w after its dry run): the TUI's
// gen.changed_since_dry_run.
const CodeChangedSince = "gen.changed_since_dry_run"

func options(req request, inproc *string, opened *[]*store.Browser, stamp *string) cli.Options {
	opts := cli.Options{
		Build:         buildinfo.Get(),
		NoConfigFiles: true,
		Recover:       true,
		WorkDir:       req.project,
		Stdin:         strings.NewReader(req.stdin),
		Seams: cli.SchemaOnly(func(cli.Env) core.SchemaDB {
			if req.api != "" {
				return &schemaapi.Client{Base: req.api}
			}
			return schemadb.Unavailable{
				Message: "the schema API is not connected",
				Hint:    "open the playground through domainforge serve",
			}
		}),
		ReadFile: func(p string) (io.ReadCloser, error) {
			if s, ok := req.files[p]; ok {
				return io.NopCloser(strings.NewReader(s)), nil
			}
			return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
		},
	}
	name := path.Base(req.project)
	var locked error
	if !req.writable {
		locked = store.Locked(name)
	}
	opts.OpenFiles = func(dir string) (core.Files, error) {
		if req.project == "" {
			return nil, fmt.Errorf("no project is open (pick or create one)")
		}
		if path.Clean(dir) != req.project {
			return nil, fmt.Errorf("only the open project (%s) is available in the playground", req.project)
		}
		f, err := store.OpenBrowser(store.NewOPFS(js.Global().Get("dfOPFS")), req.project, locked)
		if err != nil {
			return f, err
		}
		*opened = append(*opened, f)
		if len(*opened) == 1 {
			if err := stampFiles(f, req, stamp); err != nil {
				return nil, err
			}
		}
		return f, nil
	}
	if req.project != "" && !req.writable {
		opts.Refuse = func(_ string, readOnly bool) error {
			if readOnly {
				return nil
			}
			return locked
		}
	}
	if req.inproc {
		opts.Results = func(_ string, data any) {
			if b, err := core.InProcessJSON(data); err == nil {
				*inproc = string(b)
			}
		}
	}
	return opts
}

// split is cliform.Split for the command bar: {argv} or {error}.
func split(_ js.Value, argv []js.Value) any {
	if len(argv) == 0 || argv[0].Type() != js.TypeString {
		return map[string]any{"error": "split needs a string"}
	}
	if strLen(argv[0]) > cliform.MaxLine {
		return map[string]any{"error": cliform.ErrTooLong.Error()}
	}
	words, err := cliform.Split(argv[0].String())
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	out := make([]any, len(words))
	for i, w := range words {
		out[i] = w
	}
	return map[string]any{"argv": out}
}

// line is cliform.Line for the page: the command as the CLI would print
// it, from the argv split gave.
func line(_ js.Value, argv []js.Value) any {
	if len(argv) == 0 || !js.Global().Get("Array").Call("isArray", argv[0]).Bool() {
		return ""
	}
	n := argv[0].Length()
	if n > maxArgs {
		return ""
	}
	args := make([]string, 0, n)
	for i := range n {
		a := argv[0].Index(i)
		if a.Type() != js.TypeString || strLen(a) > maxArgBytes {
			return ""
		}
		args = append(args, a.String())
	}
	return cliform.Line(args)
}

// exprLex is the expression editor's lexer (internal/exprlex, the TUI's)
// for the page: exprLex(text, cursor) is {roles, in_string, token_start,
// token}, counted in UTF-16 units, or {error} for text over
// core.MaxCheckExpr units (rule check and the guard flags refuse it
// anyway). Pure and quick, so the worker answers it outside its queue.
func exprLex(_ js.Value, argv []js.Value) (res any) {
	// A panic here would kill the instance (a js.FuncOf callback): it is an
	// error result instead.
	defer func() {
		if p := recover(); p != nil {
			res = map[string]any{"error": fmt.Sprintf("internal: %v", p)}
		}
	}()
	if len(argv) == 0 || argv[0].Type() != js.TypeString {
		return map[string]any{"error": "exprLex needs a string"}
	}
	if strLen(argv[0]) > core.MaxCheckExpr {
		return map[string]any{"error": "too_large"}
	}
	cursor := strLen(argv[0])
	if len(argv) > 1 && argv[1].Type() == js.TypeNumber {
		cursor = argv[1].Int()
	}
	l := exprlex.LexUTF16(argv[0].String(), cursor)
	return map[string]any{"roles": l.Roles, "in_string": l.InString, "token_start": l.TokenStart, "token": l.Token}
}

// async runs fn in its own goroutine under the command lock (it may await
// OPFS promises, which would deadlock in the callback) and resolves the
// Promise it returns with fn's result; a panic is an error result.
func (b *bridge) async(fn func() map[string]any) any {
	var executor js.Func
	executor = js.FuncOf(func(_ js.Value, pa []js.Value) any {
		resolve := pa[0]
		go func() {
			defer executor.Release()
			var res map[string]any
			func() {
				b.one.Lock()
				defer b.one.Unlock()
				defer func() {
					if p := recover(); p != nil {
						res = map[string]any{"ok": false, "code": "internal", "error": fmt.Sprintf("internal: %v", p)}
					}
				}()
				res = fn()
			}()
			resolve.Invoke(res)
		}()
		return nil
	})
	return js.Global().Get("Promise").New(executor)
}

// failed is a bundle request's failure: the first problem's code and
// message (a *contract.Error), else the error's text.
func failed(err error) map[string]any {
	var ce *contract.Error
	if errors.As(err, &ce) && len(ce.Problems) > 0 {
		return map[string]any{"ok": false, "code": ce.Problems[0].Code, "error": ce.Problems[0].Message}
	}
	return map[string]any{"ok": false, "code": "", "error": err.Error()}
}

// exportZip zips the open project ({project, specsOnly}): {ok, data
// (Uint8Array), files: [paths]}.
func exportZip(args []js.Value) map[string]any {
	if len(args) == 0 || args[0].Type() != js.TypeObject {
		return map[string]any{"ok": false, "error": "exportZip needs {project}"}
	}
	dir := str(args[0].Get("project"))
	if dir == "" {
		return map[string]any{"ok": false, "error": "no project is open (pick or create one)"}
	}
	f, err := store.OpenBrowser(store.NewOPFS(js.Global().Get("dfOPFS")), dir, nil)
	if err != nil {
		return failed(err)
	}
	e, err := bundle.Export(f, args[0].Get("specsOnly").Truthy())
	if err != nil {
		return failed(err)
	}
	data := js.Global().Get("Uint8Array").New(len(e.Data))
	js.CopyBytesToJS(data, e.Data)
	names := make([]any, len(e.Files))
	for i, n := range e.Files {
		names[i] = n
	}
	return map[string]any{"ok": true, "data": data, "files": names}
}

// importZip checks an archive (a Uint8Array; checkZip) and, with write,
// writes it into the project directory opts.project, which the worker has
// just made (and holds the lock of). Every cap is checked before anything
// is written; a failed write removes what it wrote. {ok, files: n,
// skipped: [{path, why}], wrapper}, or {ok: false, code, error}.
func importZip(args []js.Value, write bool) map[string]any {
	if len(args) == 0 || args[0].Type() != js.TypeObject || !args[0].InstanceOf(js.Global().Get("Uint8Array")) {
		return map[string]any{"ok": false, "error": "importZip needs the archive's bytes"}
	}
	n := args[0].Get("byteLength").Int()
	if n > bundle.MaxArchive {
		return map[string]any{"ok": false, "code": bundle.CodeTooLarge, "error": fmt.Sprintf("the archive is %d bytes, over %d MiB", n, bundle.MaxArchive>>20)}
	}
	data := make([]byte, n)
	js.CopyBytesToGo(data, args[0])
	a, err := bundle.Read(data)
	if err != nil {
		return failed(err)
	}
	if write {
		if len(args) < 2 || args[1].Type() != js.TypeObject {
			return map[string]any{"ok": false, "error": "importZip needs {project}"}
		}
		dir := str(args[1].Get("project"))
		f, err := store.OpenBrowser(store.NewOPFS(js.Global().Get("dfOPFS")), dir, nil)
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
	return map[string]any{"ok": true, "files": len(a.Files), "skipped": skipped, "wrapper": a.Wrapper}
}
