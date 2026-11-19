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
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"syscall/js"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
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
	api.Set("split", js.FuncOf(split))
	api.Set("line", js.FuncOf(line))
	api.Set("maxDocumentBytes", core.MaxDocumentBytes)
	api.Set("maxFiles", maxFiles)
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
	id       int // the worker's request id, for cancel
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
	r.writable, r.inproc = o.Get("writable").Truthy(), o.Get("inproc").Truthy()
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
	defer func() {
		// cli.Run recovers (Options.Recover); this is the last resort, for
		// a panic outside the command tree.
		if p := recover(); p != nil {
			res = map[string]any{"exit": contract.ExitInternal, "stdout": "", "stderr": fmt.Sprintf("error: internal: %v\n", p)}
		}
	}()
	code := cli.Run(ctx, req.args, &stdout, &stderr, options(req, &inproc, &files))
	wrote := false
	for _, f := range files {
		wrote = wrote || f.Wrote()
	}
	res = map[string]any{"exit": code, "stdout": stdout.String(), "stderr": stderr.String(), "wrote": wrote}
	if inproc != "" {
		res["inproc"] = inproc
	}
	return res
}

func options(req request, inproc *string, opened *[]*store.Browser) cli.Options {
	opts := cli.Options{
		Build:         buildinfo.Get(),
		NoConfigFiles: true,
		Recover:       true,
		WorkDir:       req.project,
		Stdin:         strings.NewReader(req.stdin),
		Schema: func(cli.Env) core.SchemaDB {
			if req.api != "" {
				return &schemaapi.Client{Base: req.api}
			}
			return schemadb.Unavailable{
				Message: "the schema API is not connected",
				Hint:    "open the playground through domainforge serve",
			}
		},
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
		if err == nil {
			*opened = append(*opened, f)
		}
		return f, err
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
