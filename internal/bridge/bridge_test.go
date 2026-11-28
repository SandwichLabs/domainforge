package bridge

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// goValue is a Value over Go values, standing in for js.Value: string,
// []any (an array), map[string]any (an object), float64 or int, bool, nil
// (undefined), null, []byte (a Uint8Array), bigBytes (a Uint8Array too
// large to copy). copied counts String and Bytes calls, so a test can see
// a cap refuse before anything is copied.
type goValue struct {
	v      any
	copied *atomic.Int64
}

type jsNull struct{}

// bigBytes is a Uint8Array of n bytes that must never be copied.
type bigBytes int

func val(v any) goValue { return goValue{v: v, copied: &atomic.Int64{}} }

func (g goValue) wrap(v any) Value { return goValue{v: v, copied: g.copied} }

func (g goValue) Type() Type {
	switch g.v.(type) {
	case nil:
		return TypeUndefined
	case jsNull:
		return TypeNull
	case bool:
		return TypeBool
	case float64, int:
		return TypeNumber
	case string:
		return TypeString
	case []any, map[string]any, []byte, bigBytes:
		return TypeObject
	}
	return TypeOther
}

func (g goValue) IsArray() bool { _, ok := g.v.([]any); return ok }

func (g goValue) Len() int {
	switch v := g.v.(type) {
	case string:
		return len(utf16.Encode([]rune(v)))
	case []any:
		return len(v)
	}
	return 0
}

func (g goValue) String() string {
	g.copied.Add(1)
	s, _ := g.v.(string)
	return s
}

func (g goValue) Prefix(n int) string {
	s, _ := g.v.(string)
	u := utf16.Encode([]rune(s))
	return string(utf16.Decode(u[:min(n, len(u))]))
}

func (g goValue) Index(i int) Value {
	a, _ := g.v.([]any)
	return g.wrap(a[i])
}

func (g goValue) Get(key string) Value {
	if m, ok := g.v.(map[string]any); ok {
		return g.wrap(m[key])
	}
	return g.wrap(nil)
}

func (g goValue) Keys() Value {
	m, _ := g.v.(map[string]any)
	keys := []any{}
	for k := range m {
		keys = append(keys, k)
	}
	return g.wrap(keys)
}

func (g goValue) Int() int {
	switch v := g.v.(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}

func (g goValue) Truthy() bool {
	switch v := g.v.(type) {
	case nil, jsNull:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case int:
		return v != 0
	}
	return true
}

func (g goValue) ByteLength() (int, bool) {
	switch v := g.v.(type) {
	case []byte:
		return len(v), true
	case bigBytes:
		return int(v), true
	}
	return 0, false
}

func (g goValue) Bytes() []byte {
	g.copied.Add(1)
	b, _ := g.v.([]byte)
	return b
}

func args(vs ...any) []Value {
	out := make([]Value, len(vs))
	for i, v := range vs {
		out[i] = val(v)
	}
	return out
}

func argv(words ...string) []any {
	out := make([]any, len(words))
	for i, w := range words {
		out[i] = w
	}
	return out
}

func TestParse(t *testing.T) {
	r, err := Parse(args(argv("validate", "--json"), map[string]any{
		"project": "/projects/x", "writable": true, "api": "/api/schema", "stdin": "in",
		"inproc": true, "stamp": 1, "guard": "abc", "guardShown": true, "id": 7.0, "files": map[string]any{"doc.yaml": "x: 1", "n": 3.0},
	}))
	require.NoError(t, err)
	assert.Equal(t, Request{Args: []string{"validate", "--json"}, Project: "/projects/x", Writable: true, API: "/api/schema",
		Files: map[string]string{"doc.yaml": "x: 1", "n": ""}, Stdin: "in", InProc: true, Stamp: true, Guard: "abc", GuardShown: true, ID: 7}, r)

	r, err = Parse(args(argv("version")))
	require.NoError(t, err)
	assert.Equal(t, Request{Args: []string{"version"}}, r)
	r, err = Parse(args(argv("version"), map[string]any{"guard": jsNull{}}))
	require.NoError(t, err, "null is no guard")
	assert.Empty(t, r.Guard)

	for name, tc := range map[string][]Value{
		"no args":         args(),
		"not an array":    args("version"),
		"not a string":    args([]any{"a", 2.0}),
		"too many args":   args(make([]any, MaxArgs+1)),
		"args too long":   args(argv(strings.Repeat("x", MaxArgBytes/2+1), strings.Repeat("y", MaxArgBytes/2))),
		"guard a number":  args(argv("gen", "all"), map[string]any{"guard": 5.0}),
		"guard empty":     args(argv("gen", "all"), map[string]any{"guard": ""}),
		"guard too long":  args(argv("gen", "all"), map[string]any{"guard": strings.Repeat("a", MaxGuard+1)}),
		"guard an object": args(argv("gen", "all"), map[string]any{"guard": map[string]any{}}),
		"too many files":  args(argv("apply"), map[string]any{"files": manyFiles(MaxFiles + 1)}),
		"file path long":  args(argv("apply"), map[string]any{"files": map[string]any{strings.Repeat("p", MaxPathLen+1): "x"}}),
		"file path bytes": args(argv("apply"), map[string]any{"files": map[string]any{strings.Repeat("é", MaxPathLen/2+1): "x"}}),
	} {
		_, err := Parse(tc)
		assert.Error(t, err, name)
	}
	_, err = Parse(args(argv("apply"), map[string]any{"files": manyFiles(MaxFiles)}))
	assert.NoError(t, err, "at the cap")
}

func manyFiles(n int) map[string]any {
	m := map[string]any{}
	for i := range n {
		m[strings.Repeat("f", i+1)] = "x"
	}
	return m
}

// An oversized string is cut before it is copied: Text takes a prefix
// (core refuses it, apply.too_large), Str gives "".
func TestParse_CapsBeforeCopying(t *testing.T) {
	big := strings.Repeat("x", core.MaxDocumentBytes+10)
	opts := val(map[string]any{"stdin": big, "project": strings.Repeat("p", MaxPathLen+1)})
	r, err := Parse([]Value{val(argv("apply", "-f", "-")), opts})
	require.NoError(t, err)
	assert.Len(t, r.Stdin, core.MaxDocumentBytes+1)
	assert.Empty(t, r.Project, "an over-long project is none")
	assert.Zero(t, opts.copied.Load(), "neither string was copied whole")
}

func project(t *testing.T) (*Bridge, *storetest.MemBackend) {
	t.Helper()
	mem := storetest.NewMemBackend()
	mem.Mkdir("/projects/x")
	b := &Bridge{Backend: func() store.Backend { return mem }}
	res := b.Run(Request{Args: []string{"init", "x"}, Project: "/projects/x", Writable: true})
	require.Equal(t, 0, res["exit"], res["stderr"])
	assert.Equal(t, true, res["wrote"])
	return b, mem
}

func envelope(t *testing.T, res Reply) contract.Envelope[json.RawMessage] {
	t.Helper()
	var env contract.Envelope[json.RawMessage]
	out, _ := res["stdout"].(string)
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	return env
}

func TestRun_Project(t *testing.T) {
	b, _ := project(t)
	at := Request{Project: "/projects/x", Writable: true}

	res := b.Run(with(at, "validate", "--json"))
	assert.Equal(t, 0, res["exit"])
	assert.Equal(t, false, res["wrote"])
	assert.NotContains(t, res, "stamp")
	assert.NotContains(t, res, "inproc")

	// A file flag reads Files; stdin is "-"; in-process data on request.
	doc := "contexts:\n  - name: Ordering\n"
	r := with(at, "apply", "-f", "doc.yaml", "--json")
	r.Files, r.InProc = map[string]string{"doc.yaml": doc}, true
	res = b.Run(r)
	require.Equal(t, 0, res["exit"], res["stdout"])
	assert.Equal(t, true, res["wrote"])
	assert.Contains(t, res["inproc"], `"new"`, "in-process fields")
	r = with(at, "apply", "-f", "-", "--dry-run")
	r.Stdin = "contexts:\n  - name: Billing\n"
	assert.Equal(t, 0, b.Run(r)["exit"])
	res = b.Run(with(at, "apply", "-f", "missing.yaml", "--json"))
	assert.Equal(t, contract.ExitNotFound, res["exit"])

	// The stamp, and a guard that holds or not.
	r = with(at, "validate")
	r.Stamp = true
	res = b.Run(r)
	stamp, _ := res["stamp"].(string)
	require.Len(t, stamp, 64)
	r = with(at, "context", "add", "Shipping")
	r.Guard = stamp
	assert.Equal(t, 0, b.Run(r)["exit"])
	r.Args = []string{"context", "add", "Returns", "--json"}
	res = b.Run(r)
	assert.Equal(t, contract.ExitConflict, res["exit"], "the files changed since the stamp")
	assert.Equal(t, core.CodeGenChangedSince, envelope(t, res).Problems[0].Code)
	assert.Equal(t, false, res["wrote"])
	// A guard of what the page showed says so.
	r.GuardShown = true
	r.Args = []string{"context", "add", "Returns", "--dry-run", "--json"}
	res = b.Run(r)
	assert.Equal(t, contract.ExitConflict, res["exit"])
	assert.Equal(t, CodeChangedSinceShown, envelope(t, res).Problems[0].Code)
	assert.Equal(t, false, res["wrote"])

	// Only the open project.
	res = b.Run(Request{Args: []string{"validate", "--project", "/projects/y", "--json"}, Project: "/projects/x", Writable: true})
	assert.NotEqual(t, 0, res["exit"])
	res = b.Run(Request{Args: []string{"validate", "--json"}})
	assert.NotEqual(t, 0, res["exit"], "no project is open")
}

// A tab without the project's lock reads, and every write (dry runs
// included) is project.read_only.
func TestRun_ReadOnlyTab(t *testing.T) {
	b, _ := project(t)
	ro := Request{Project: "/projects/x"}
	assert.Equal(t, 0, b.Run(with(ro, "validate"))["exit"])
	for _, w := range [][]string{{"context", "add", "Billing", "--json"}, {"context", "add", "Billing", "--dry-run", "--json"}} {
		res := b.Run(with(ro, w...))
		assert.Equal(t, contract.ExitConflict, res["exit"], w)
		assert.Equal(t, store.CodeLocked, envelope(t, res).Problems[0].Code, w)
		assert.Equal(t, false, res["wrote"])
	}
}

func with(r Request, words ...string) Request {
	r.Args = words
	return r
}

func TestCancel(t *testing.T) {
	b := &Bridge{}
	assert.False(t, b.Cancel(1), "nothing in flight")
}

func TestBadRequest_Shape(t *testing.T) {
	res := BadRequest(assert.AnError)
	assert.Equal(t, Reply{"exit": contract.ExitUsage, "stdout": "", "stderr": "error: " + assert.AnError.Error() + "\n", "wrote": false}, res)
}

func TestZip_ExportImport(t *testing.T) {
	b, mem := project(t)
	res := b.Exclusive(func() Reply { return b.ExportZip(args(map[string]any{"project": "/projects/x"})) })
	require.Equal(t, true, res["ok"], res)
	data, _ := res["data"].([]byte)
	assert.Contains(t, res["files"], "domainforge.yaml")

	chk := b.ImportZip(args(data), false)
	require.Equal(t, true, chk["ok"], chk)
	mem.Mkdir("/projects/y")
	imp := b.ImportZip(args(data, map[string]any{"project": "/projects/y"}), true)
	require.Equal(t, true, imp["ok"], imp)
	assert.Equal(t, chk["files"], imp["files"])
	assert.Positive(t, imp["files"])
	assert.Equal(t, []any{}, imp["skipped"])
	res = b.Run(Request{Args: []string{"validate"}, Project: "/projects/y", Writable: true})
	assert.Equal(t, 0, res["exit"], res["stderr"])
}

// Every failure is {ok: false, code, error}, code "" when it has none.
func TestZip_Failures(t *testing.T) {
	b, _ := project(t)
	for name, res := range map[string]Reply{
		"export no args":    b.ExportZip(args()),
		"export no project": b.ExportZip(args(map[string]any{})),
		"export not found":  b.ExportZip(args(map[string]any{"project": "/projects/none"})),
		"import no bytes":   b.ImportZip(args("x"), false),
		"import not zip":    b.ImportZip(args([]byte("not a zip")), false),
		"import no project": b.ImportZip(args(exported(t, b)), true),
		"panic":             b.Exclusive(func() Reply { panic("boom") }),
	} {
		assert.Equal(t, false, res["ok"], name)
		assert.Contains(t, res, "code", name)
		assert.IsType(t, "", res["code"], name)
		assert.NotEmpty(t, res["error"], name)
	}
	assert.Equal(t, bundle.CodeNotZip, b.ImportZip(args([]byte("not a zip")), false)["code"])
	assert.Equal(t, "internal", b.Exclusive(func() Reply { panic("boom") })["code"])

	// Over the cap: refused before the bytes are copied.
	big := val(bigBytes(bundle.MaxArchive + 1))
	res := b.ImportZip([]Value{big}, false)
	assert.Equal(t, bundle.CodeTooLarge, res["code"])
	assert.Zero(t, big.copied.Load())
}

func exported(t *testing.T, b *Bridge) []byte {
	t.Helper()
	res := b.ExportZip(args(map[string]any{"project": "/projects/x"}))
	require.Equal(t, true, res["ok"], res)
	data, _ := res["data"].([]byte)
	return data
}

func TestSplitLineExprLex(t *testing.T) {
	assert.Equal(t, Reply{"argv": []any{"schema", "search", "customer order"}}, Split(args("schema search 'customer order'")))
	assert.Contains(t, Split(args("a 'b")), "error")
	assert.Contains(t, Split(args(3.0)), "error")
	assert.Contains(t, Split(args(strings.Repeat("x", MaxArgBytes+1))), "error")
	assert.Equal(t, "domainforge schema search 'customer order'", Line(args(argv("schema", "search", "customer order"))))
	assert.Empty(t, Line(args([]any{"a", 1.0})))
	assert.Empty(t, Line(args("a")))

	l := ExprLex(args("self.total > 0", 4.0))
	assert.Equal(t, "11113111110305", l["roles"])
	// The exact rules reach the page: a raw string's backslash escapes
	// nothing, so the cursor after it is outside the string.
	l = ExprLex(args(`r"\" + x`, 8.0))
	assert.Equal(t, "44440301", l["roles"])
	assert.Equal(t, false, l["in_string"])
	// Inside a // comment completion is off too (in_string), and on again
	// on the next line.
	assert.Equal(t, true, ExprLex(args("x // it's self.a", 16.0))["in_string"])
	assert.Equal(t, false, ExprLex(args("x // c\nself.a", 13.0))["in_string"])
	assert.Equal(t, Reply{"error": "too_large"}, ExprLex(args(strings.Repeat("x", core.MaxCheckExpr+1))))
	assert.Contains(t, ExprLex(args()), "error")
}

func TestConstants(t *testing.T) {
	c := Constants()
	raw, ok := c["limits"].(string)
	require.True(t, ok, "limits is JSON text")
	var l map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &l))
	assert.EqualValues(t, MaxFiles, l["files"])
	assert.EqualValues(t, bundle.MaxArchive, l["archive"])
	assert.Len(t, l, len(Limits()))
	assert.Contains(t, c["templates"], "commerce")
}

// Cancel cancels the command in flight with that id, and only it: a
// schema search waiting on the API ends run.cancelled (exit 4), not 70.
func TestCancel_InFlight(t *testing.T) {
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done() // until the client gives up
	}))
	defer srv.Close()
	b := &Bridge{Backend: func() store.Backend { return storetest.NewMemBackend() }}
	done := make(chan Reply, 1)
	go func() {
		done <- b.Run(Request{Args: []string{"schema", "search", "order", "--json"}, API: srv.URL, ID: 7})
	}()
	<-arrived
	assert.False(t, b.Cancel(8), "another command's id")
	assert.True(t, b.Cancel(7))
	res := <-done
	assert.Equal(t, contract.ExitUnavailable, res["exit"], res["stdout"])
	assert.Equal(t, "run.cancelled", envelope(t, res).Problems[0].Code)
	assert.Equal(t, false, res["wrote"])
	assert.False(t, b.Cancel(7), "finished")
}

// A panic while a command runs is exit 70 with wrote false, never a
// wedged queue: the next command runs.
func TestRun_PanicIsExit70(t *testing.T) {
	calls := 0
	b := &Bridge{Backend: func() store.Backend {
		calls++
		if calls == 1 {
			panic("storage is gone")
		}
		mem := storetest.NewMemBackend()
		mem.Mkdir("/projects/x")
		return mem
	}}
	res := b.Run(Request{Args: []string{"validate"}, Project: "/projects/x", Writable: true})
	assert.Equal(t, contract.ExitInternal, res["exit"])
	assert.Equal(t, false, res["wrote"])
	assert.Contains(t, res["stderr"], "storage is gone")
	assert.Equal(t, contract.ExitInternal, Internal("x")["exit"])
	assert.Equal(t, false, Internal("x")["wrote"])
	res = b.Run(Request{Args: []string{"init", "x"}, Project: "/projects/x", Writable: true})
	assert.Equal(t, 0, res["exit"], res["stderr"])
}

// Others: the worker's duplicate opens the source read-only and the copy
// writable; anything not listed stays out of reach, and the caps refuse
// before anything runs.
func TestRun_Others(t *testing.T) {
	r, err := Parse(args(argv("version"), map[string]any{"others": map[string]any{"/projects/a": false, "/projects/b": true}}))
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"/projects/a": false, "/projects/b": true}, r.Others)
	for name, o := range map[string]map[string]any{
		"too many":   {"/projects/a": true, "/projects/b": true, "/projects/c": true},
		"not a dir":  {"/etc": true},
		"traversal":  {"/projects/../x": true},
		"bad name":   {"/projects/Up": true},
		"nested":     {"/projects/a/b": true},
		"empty name": {"/projects/": true},
	} {
		_, err := Parse(args(argv("version"), map[string]any{"others": o}))
		assert.Error(t, err, name)
	}

	b, mem := project(t)
	require.Equal(t, 0, b.Run(Request{Args: []string{"context", "add", "Ordering"}, Project: "/projects/x", Writable: true})["exit"])
	before := snapshotMem(t, mem, "/projects/x")
	mem.Mkdir("/projects/y")
	res := b.Run(Request{Args: []string{"project", "duplicate", "/projects/x", "/projects/y", "--json"},
		Others: map[string]bool{"/projects/x": false, "/projects/y": true}})
	require.Equal(t, 0, res["exit"], res["stdout"], res["stderr"])
	assert.Equal(t, true, res["wrote"])
	assert.Equal(t, before, snapshotMem(t, mem, "/projects/x"), "the source is untouched")
	res = b.Run(Request{Args: []string{"validate", "--json"}, Project: "/projects/y", Writable: true})
	assert.Equal(t, 0, res["exit"], res["stdout"])

	// A read-only other refuses writes; an unlisted directory does not open.
	mem.Mkdir("/projects/z")
	res = b.Run(Request{Args: []string{"project", "duplicate", "/projects/x", "/projects/z", "--json"},
		Others: map[string]bool{"/projects/x": false, "/projects/z": false}})
	assert.NotEqual(t, 0, res["exit"], "the copy is read-only")
	assert.Equal(t, false, res["wrote"])
	res = b.Run(Request{Args: []string{"project", "duplicate", "/projects/x", "/projects/z", "--json"},
		Others: map[string]bool{"/projects/z": true}})
	assert.NotEqual(t, 0, res["exit"], "the source is not listed")
	res = b.Run(Request{Args: []string{"validate", "--project", "/projects/x", "--json"}, Project: "/projects/y", Writable: true})
	assert.NotEqual(t, 0, res["exit"], "without Others only the open project opens")
}

func snapshotMem(t *testing.T, mem *storetest.MemBackend, dir string) map[string]string {
	t.Helper()
	f, err := store.OpenBrowser(mem, dir, nil)
	require.NoError(t, err)
	out := map[string]string{}
	require.NoError(t, fs.WalkDir(f, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(f, p)
		out[p] = string(b)
		return err
	}))
	return out
}

// gen check in a tab runs under the browser's caps (BrowserCheckCaps):
// options over them are clamped, with an info, and a check over its state
// cap stops with tla.too_large (a reply, never a dead worker). A read: a
// read-only tab checks too.
func TestRun_GenCheckUnderBrowserCaps(t *testing.T) {
	b, _ := project(t)
	at := Request{Project: "/projects/x", Writable: true}
	doc := `contexts:
  - name: Shop
    objects:
      - name: Cart
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string, enum: [open, paid]}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Open, initial: true}
              - {name: Paid, terminal: true}
            transitions:
              - {from: Open, to: Paid, event: CartPaid}
      - {name: CartPaid, kind: event}
`
	r := with(at, "apply", "-f", "-")
	r.Stdin = doc
	require.Equal(t, 0, b.Run(r)["exit"], "apply")
	require.Equal(t, 0, b.Run(with(at, "gen", "enable", "tla"))["exit"])

	res := b.Run(with(Request{Project: "/projects/x"}, "gen", "check", "--report", "--workers", "8", "--max-memory-mb", "4096", "--json"))
	require.Equal(t, 0, res["exit"], res["stdout"])
	env := envelope(t, res)
	var out core.GenCheckOut
	require.NotNil(t, env.Data)
	require.NoError(t, json.Unmarshal(*env.Data, &out))
	assert.Equal(t, core.GenCheckLimits{MaxStates: 1_000_000, MaxMemoryMB: 128, Timeout: 60, Workers: 1}, out.Limits)
	assert.True(t, out.Passed, string(*env.Data))
	assert.NotEmpty(t, out.Modules)
	clamped := 0
	for _, p := range env.Problems {
		if p.Code == core.CodeTLAClamped {
			clamped++
		}
	}
	assert.Equal(t, 2, clamped)

	res = b.Run(with(at, "gen", "check", "--report", "--max-states", "1", "--json"))
	require.Equal(t, 0, res["exit"], res["stdout"])
	require.NoError(t, json.Unmarshal(*envelope(t, res).Data, &out))
	assert.False(t, out.Passed)
	assert.Equal(t, "tla.too_large", out.Modules[0].Checks[0].Problem)

	res = b.Run(with(at, "gen", "check", "--max-states", "1", "--json"))
	assert.Equal(t, contract.ExitInvalid, res["exit"], "the gate fails")
}

// The browser's set-size cap: a machine module whose record domain has
// 6^8 elements (eight enum fields of six values) stops with tla.too_large
// in a tab, before building a million value trees the store would not
// count.
func TestRun_GenCheckSetSizeCapInTheBrowser(t *testing.T) {
	b, _ := project(t)
	at := Request{Project: "/projects/x", Writable: true}
	var fields strings.Builder
	for _, f := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		fields.WriteString("          - {name: " + f + ", type: string, required: true, enum: [v1, v2, v3, v4, v5, v6]}\n")
	}
	doc := `contexts:
  - name: Shop
    objects:
      - name: Cart
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string, enum: [open, paid]}
` + fields.String() + `        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Open, initial: true}
              - {name: Paid, terminal: true}
            transitions:
              - {from: Open, to: Paid, event: CartPaid, guard: "a == 'v1' && b == 'v1' && c == 'v1' && d == 'v1' && e == 'v1' && f == 'v1' && g == 'v1' && h == 'v1'"}
      - {name: CartPaid, kind: event}
`
	r := with(at, "apply", "-f", "-")
	r.Stdin = doc
	require.Equal(t, 0, b.Run(r)["exit"], "apply")
	require.Equal(t, 0, b.Run(with(at, "gen", "enable", "tla"))["exit"])
	res := b.Run(with(at, "gen", "check", "--report", "--json"))
	require.Equal(t, 0, res["exit"], res["stdout"])
	var out core.GenCheckOut
	require.NoError(t, json.Unmarshal(*envelope(t, res).Data, &out))
	require.NotEmpty(t, out.Modules)
	c := out.Modules[0].Checks[0]
	assert.Equal(t, "error", c.Verdict)
	assert.Equal(t, "tla.too_large", c.Problem)
	assert.Contains(t, c.Message, "1000000")
}

// import list runs in a tab (the playground's imports view): with no
// Deps.Imports every import is unloaded, and the names the project writes
// into it are listed all the same; only the entry's own path is shown.
func TestRun_ImportListInTheBrowser(t *testing.T) {
	b, mem := project(t)
	require.NoError(t, mem.Write("/projects/x", "domainforge.yaml", []byte("project: {name: x, namespace: dev.x}\n"+
		"imports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.rlto\n  - name: Far\n    path: ../../far\n    namespace: gov.far\n")))
	require.NoError(t, mem.Write("/projects/x", "contexts/units/context.yaml", []byte("name: Units\n")))
	require.NoError(t, mem.Write("/projects/x", "contexts/units/objects/unit.yaml", []byte("name: Unit\nkind: aggregate\nrequirements: [RLTO:REQ-001]\n"+
		"fields:\n  - {name: id, type: uuid, identity: true}\n  - {name: rent, type: 'RLTO:Leasing.Money'}\n")))
	res := b.Run(with(Request{Project: "/projects/x"}, "--json", "import", "list"))
	require.Equal(t, 0, res["exit"], res["stdout"])
	var out core.ImportListOut
	require.NoError(t, json.Unmarshal(*envelope(t, res).Data, &out))
	require.Len(t, out.Imports, 2)
	for _, v := range out.Imports {
		assert.Equal(t, core.ImportUnloaded, v.Status, v.Name)
		assert.Equal(t, "import.unavailable", v.State, v.Name)
	}
	var uses []string
	for _, u := range out.Imports[0].Uses {
		uses = append(uses, u.As+" "+u.Name)
	}
	assert.Equal(t, []string{"embedded RLTO:Leasing.Money", "requirement RLTO:REQ-001"}, uses)
	assert.Equal(t, "../../far", out.Imports[1].Path)
	assert.NotContains(t, res["stdout"], "/projects/far")
}

// A guarded write on a project with entries a disk skips (dot files and
// directories, node_modules, an oversized file): the dry run's stamp is
// taken without reading them, the write it guards goes through, and a
// skipped file that changed size since refuses the next guarded write.
func TestRun_GuardedGenWithSkippedEntries(t *testing.T) {
	b, mem := project(t)
	for _, s := range []store.Skipped{
		{Path: ".env", Kind: store.SkipFile, Size: 40, Why: "dot file"},
		{Path: ".github", Kind: store.SkipDir, Why: "dot directory"},
		{Path: "node_modules", Kind: store.SkipDir, Why: "node_modules"},
		{Path: "gen/big.bin", Kind: store.SkipFile, Size: 17 << 20, Why: "over 16 MiB"},
	} {
		mem.AddSkipped("/projects/x", s)
	}
	at := Request{Project: "/projects/x", Writable: true}

	dry := with(at, "gen", "all", "--dry-run", "--json")
	dry.Stamp = true
	res := b.Run(dry)
	require.Equal(t, 0, res["exit"], res["stdout"])
	stamp, _ := res["stamp"].(string)
	require.Len(t, stamp, 64)

	write := with(at, "gen", "all", "--json")
	write.Guard = stamp
	res = b.Run(write)
	require.Equal(t, 0, res["exit"], res["stdout"])
	assert.Equal(t, true, res["wrote"])

	res = b.Run(dry)
	require.Equal(t, 0, res["exit"], res["stdout"])
	stamp, _ = res["stamp"].(string)
	mem.AddSkipped("/projects/x", store.Skipped{Path: ".env", Kind: store.SkipFile, Size: 41, Why: "dot file"})
	write.Guard = stamp
	res = b.Run(write)
	assert.Equal(t, contract.ExitConflict, res["exit"], "a skipped file changed size since the dry run")
	assert.Equal(t, core.CodeGenChangedSince, envelope(t, res).Problems[0].Code)
}
