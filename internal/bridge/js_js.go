//go:build js

// The js.Value glue: a Value over js.Value, the Promises, and the
// domainforge object the worker calls.

package bridge

import (
	"syscall/js"

	"github.com/SandwichLabs/domainforge/internal/store"
)

// Expose sets globalThis.domainforge to b's calls (the worker's protocol,
// docs/contract.md):
//
//	const {exit, stdout, stderr, wrote, inproc, stamp} = await domainforge.run(argv, opts)
//	const {argv, error} = domainforge.split("schema search 'customer order'")
//	const line = domainforge.line(argv) // "domainforge schema search 'customer order'"
//	domainforge.cancel(id)              // cancels the command run with opts.id, if in flight
//	await domainforge.exportZip({project, specsOnly}), checkZip(bytes), importZip(bytes, {project})
//	domainforge.exprLex(text, cursor)
//	domainforge.diagram(machineJSON)    // {layout: JSON} or {error}
//	domainforge.complete(line, cursor)  // completions and the dry run's argv
//
// run and the zip calls return a Promise: each runs in its own goroutine,
// because anything that awaits a promise (fetch for the schema API, OPFS)
// would deadlock inside the js.FuncOf callback; they run one at a time.
// run's arguments are read (Parse) before it returns.
func Expose(b *Bridge) {
	api := js.Global().Get("Object").New()
	api.Set("run", js.FuncOf(func(_ js.Value, argv []js.Value) any {
		req, err := Parse(values(argv))
		return promise(Internal, func() Reply {
			if err != nil {
				return BadRequest(err)
			}
			return b.Run(req)
		})
	}))
	api.Set("cancel", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeNumber {
			return false
		}
		return b.Cancel(args[0].Int())
	}))
	api.Set("exportZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return zipPromise(b, func() Reply { return b.ExportZip(values(args)) })
	}))
	api.Set("checkZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return zipPromise(b, func() Reply { return b.ImportZip(values(args), false) })
	}))
	api.Set("importZip", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return zipPromise(b, func() Reply { return b.ImportZip(values(args), true) })
	}))
	api.Set("split", js.FuncOf(func(_ js.Value, args []js.Value) any { return Split(values(args)) }))
	api.Set("line", js.FuncOf(func(_ js.Value, args []js.Value) any { return Line(values(args)) }))
	api.Set("exprLex", js.FuncOf(func(_ js.Value, args []js.Value) any { return ExprLex(values(args)) }))
	api.Set("complete", js.FuncOf(func(_ js.Value, args []js.Value) any { return b.Complete(values(args)) }))
	api.Set("diagram", js.FuncOf(func(_ js.Value, args []js.Value) any { return Diagram(values(args)) }))
	for k, v := range Constants() {
		api.Set(k, v)
	}
	js.Global().Set("domainforge", api)
}

// OPFS is the page's storage backend (web/opfs.js sets dfOPFS).
func OPFS() store.Backend { return store.NewOPFS(js.Global().Get("dfOPFS")) }

// promise runs fn in its own goroutine and resolves the Promise it
// returns with fn's reply; a panic (fn's, or the conversion's) resolves
// with onPanic's reply, never an unsettled Promise.
func promise(onPanic func(p any) Reply, fn func() Reply) js.Value {
	var executor js.Func
	executor = js.FuncOf(func(_ js.Value, pa []js.Value) any {
		resolve := pa[0]
		go func() {
			defer executor.Release() // one per call: never leak it
			var res Reply
			func() {
				defer func() {
					if p := recover(); p != nil {
						res = onPanic(p)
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

// zipPromise runs a zip call under the command lock and its recover,
// with the bytes it returns copied into a Uint8Array there too, as the
// command does its work: nothing of it runs unlocked or unrecovered.
func zipPromise(b *Bridge, fn func() Reply) js.Value {
	return promise(ZipInternal, func() Reply { return b.Exclusive(func() Reply { return toJS(fn()) }) })
}

// toJS is a reply js.ValueOf takes: bytes copied into a Uint8Array.
func toJS(r Reply) Reply {
	for k, v := range r {
		if b, ok := v.([]byte); ok {
			data := js.Global().Get("Uint8Array").New(len(b))
			js.CopyBytesToJS(data, b)
			r[k] = data
		}
	}
	return r
}

func values(args []js.Value) []Value {
	out := make([]Value, len(args))
	for i, a := range args {
		out[i] = jsValue{a}
	}
	return out
}

// jsValue is a Value over a js.Value. Lengths are read without copying
// the string (syscall/js reads properties of objects only, so it boxes
// it).
type jsValue struct{ v js.Value }

func (j jsValue) Type() Type {
	switch j.v.Type() {
	case js.TypeUndefined:
		return TypeUndefined
	case js.TypeNull:
		return TypeNull
	case js.TypeBoolean:
		return TypeBool
	case js.TypeNumber:
		return TypeNumber
	case js.TypeString:
		return TypeString
	case js.TypeObject:
		return TypeObject
	}
	return TypeOther
}

func (j jsValue) IsArray() bool { return js.Global().Get("Array").Call("isArray", j.v).Bool() }

func (j jsValue) Len() int {
	if j.v.Type() == js.TypeString {
		return js.Global().Get("Object").New(j.v).Get("length").Int()
	}
	return j.v.Length()
}

func (j jsValue) String() string { return j.v.String() }

func (j jsValue) Prefix(n int) string {
	return js.Global().Get("Object").New(j.v).Call("slice", 0, n).String()
}

func (j jsValue) Index(i int) Value    { return jsValue{j.v.Index(i)} }
func (j jsValue) Get(key string) Value { return jsValue{j.v.Get(key)} }
func (j jsValue) Keys() Value          { return jsValue{js.Global().Get("Object").Call("keys", j.v)} }
func (j jsValue) Int() int             { return j.v.Int() }
func (j jsValue) Truthy() bool         { return j.v.Truthy() }
func (j jsValue) ByteLength() (int, bool) {
	if j.v.Type() != js.TypeObject || !j.v.InstanceOf(js.Global().Get("Uint8Array")) {
		return 0, false
	}
	return j.v.Get("byteLength").Int(), true
}

func (j jsValue) Bytes() []byte {
	n, _ := j.ByteLength()
	b := make([]byte, n)
	js.CopyBytesToGo(b, j.v)
	return b
}
