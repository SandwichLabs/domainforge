//go:build browser

package playground

// The Domain workspace's review cases (W2 fix round): text that must not
// say "null", identities shared by a copied file, the busy lockout, key
// repeat and IME composition, clicks from a focused filter, unchanged
// fields, prototype-named kinds, a byte order mark through undo, focus on
// the views and the Fields grid, and the problem jump's name matching.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// opfsPath is the JS for the directory handle of a project path's parent
// and the file's name: d and name in scope.
func opfsPath(project, path string) string {
	parts, _ := json.Marshal(strings.Split(path, "/"))
	return fmt.Sprintf(`let d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle(%q);
		const parts = %s;
		for (const p of parts.slice(0, -1)) d = await d.getDirectoryHandle(p, {create: true});
		const name = parts[parts.length - 1];`, project, parts)
}

// plant writes a file into the project's OPFS directory behind the
// worker's back (a hand edit, a copied file).
func (b tab) plant(project, path string, content []byte) {
	b.t.Helper()
	nums := make([]int, len(content))
	for i, c := range content {
		nums[i] = int(c)
	}
	raw, _ := json.Marshal(nums)
	require.True(b.t, opfs[bool](b, opfsPath(project, path)+`
		const w = await (await d.getFileHandle(name, {create: true})).createWritable();
		await w.write(new Uint8Array(`+string(raw)+`));
		await w.close();
		return true;`))
}

// raw reads a project file's bytes from OPFS (as hex): the files request
// is text.
func (b tab) raw(project, path string) string {
	b.t.Helper()
	return opfs[string](b, opfsPath(project, path)+`
		const buf = new Uint8Array(await (await (await d.getFileHandle(name)).getFile()).arrayBuffer());
		return [...buf].map((x) => x.toString(16).padStart(2, "0")).join("");`)
}

// ping makes the page reload as after another tab's write, and waits for
// the new snapshot.
func (b tab) ping() {
	b.t.Helper()
	gen := b.state().Gen
	eval[bool](b, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.domain.state.gen > %d && dfPage.busy === 0`, gen), wait)
	b.idle()
}

// behind runs a command through the worker, not the workspace (no reload).
func (b tab) behind(argv ...string) {
	b.t.Helper()
	raw, _ := json.Marshal(argv)
	require.True(b.t, eval[bool](b, `dfPage.send("run", {argv: `+string(raw)+`}).then(r => r.exit === 0)`), argv)
}

// synth dispatches a synthetic keydown on the focused element with extra
// init (repeat, isComposing) and, when keyCode is set, that keyCode.
func (b tab) synth(key, init string, keyCode int) {
	b.t.Helper()
	eval[bool](b, fmt.Sprintf(`(() => {
		const ev = new KeyboardEvent("keydown", Object.assign({key: %q, bubbles: true, cancelable: true}, %s));
		if (%d) Object.defineProperty(ev, "keyCode", {get: () => %d});
		(document.activeElement || document.body).dispatchEvent(ev);
		return true;
	})()`, key, init, keyCode, keyCode))
	b.idle()
}

func (b tab) dialogOpen() bool { return eval[bool](b, `!!document.querySelector("dialog[open]")`) }

// Nothing in the workspace says "null" or "undefined": every view of every
// element of the checkout example, the object rows and the Overview first
// (an object without an aggregate used to render "null").
func TestBrowser_DomainNoNullText(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("nulls")
	bad := eval[[]string](one, `(() => {
		const bad = [];
		const check = (where) => {
			const text = document.getElementById("ws-domain").textContent;
			if (/null|undefined/.test(text)) bad.push(where + ": " + text.match(/.{0,40}(null|undefined).{0,20}/)[0]);
		};
		const rows = (p) => [...document.querySelectorAll("#l-" + p + " [role=option]")];
		const tabs = () => [...document.querySelectorAll("#d-tabs [role=tab]")];
		const views = (where) => {
			for (let i = 0; i < tabs().length; i++) {
				const name = tabs()[i].textContent;
				if (name === "Source" || name === "Trace") continue; // generated text, read lazily
				tabs()[i].click();
				check(where + " " + name);
			}
		};
		for (let c = 0; c < rows("contexts").length; c++) {
			rows("contexts")[c].click();
			views("context " + rows("contexts")[c].dataset.name);
			for (let o = 0; o < rows("objects").length; o++) {
				const row = rows("objects")[o];
				if (/null|undefined/.test(row.textContent + row.getAttribute("aria-label"))) bad.push("row " + row.dataset.name);
				row.click();
				views("object " + row.dataset.name);
			}
		}
		for (const p of ["terms", "reqs"]) {
			for (let i = 0; i < rows(p).length; i++) {
				rows(p)[i].click();
				views(p + " " + rows(p)[i].dataset.name);
			}
		}
		return bad;
	})()`)
	assert.Empty(t, bad)
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="Order"]`)
	one.click(`#t-0`)
	body := eval[string](one, `document.getElementById("d-body").textContent`)
	assert.Contains(t, body, "Aggregate root")
	assert.NotContains(t, body, "null")
}

// A copied object file shares its original's URI fragment until a write
// gives the copy its own: the selection, an action's target and the cursor
// restore tell them apart by name; when even the name does not, the action
// is refused, naming meta.duplicate_id.
func TestBrowser_DomainDuplicateIdentity(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("dup")
	order := one.files()["contexts/ordering/objects/order.yaml"]
	require.Contains(t, order, "name: Order\n")
	// aa- sorts first, so a first match by fragment would find the copy.
	one.plant("dup", "contexts/ordering/objects/aa-copy.yaml", []byte(strings.Replace(order, "name: Order\n", "name: OrderCopy\n", 1)))
	one.ping()
	require.Contains(t, one.rows("objects"), "OrderCopy")

	one.click(`#l-objects [data-name="Order"]`)
	assert.Equal(t, "Ordering.Order", one.state().Ref)
	one.ping()
	assert.Equal(t, "Ordering.Order", one.state().Ref, "the cursor stays on the original")
	one.click(`#l-objects [data-name="OrderCopy"]`)
	assert.Equal(t, "Ordering.OrderCopy", one.state().Ref)
	one.ping()
	assert.Equal(t, "Ordering.OrderCopy", one.state().Ref, "the cursor stays on the copy")

	// An edit of the copy acts on the copy; the write gives it its own
	// identity and the selection follows it by name.
	one.keys("e")
	one.dialog("Edit Ordering.OrderCopy")
	one.fill(map[string]string{"desc": "The copy."})
	one.closed()
	assert.Equal(t, "domainforge object edit Ordering.OrderCopy --description 'The copy.'", one.lastLine())
	assert.Equal(t, "Ordering.OrderCopy", one.state().Ref)
	assert.Equal(t, order, one.files()["contexts/ordering/objects/order.yaml"], "the original is untouched")

	// Another copy, renamed by hand while its form is open: the fragment
	// is shared and no element has the name chosen, so it is refused.
	order = one.files()["contexts/ordering/objects/order.yaml"]
	twin := strings.Replace(order, "name: Order\n", "name: OrderTwin\n", 1)
	one.plant("dup", "contexts/ordering/objects/ab-twin.yaml", []byte(twin))
	one.ping()
	one.click(`#l-objects [data-name="OrderTwin"]`)
	one.keys("e")
	one.dialog("Edit Ordering.OrderTwin")
	one.plant("dup", "contexts/ordering/objects/ab-twin.yaml", []byte(strings.Replace(twin, "name: OrderTwin\n", "name: OrderTwin2\n", 1)))
	one.ping()
	files := one.files()
	one.fill(map[string]string{"desc": "Which one?"})
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] [role=alert]").textContent`), "meta.duplicate_id")
	assert.Contains(t, one.state().Toast, "meta.duplicate_id")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	assert.Equal(t, files, one.files(), "nothing written")
}

// While a write is in flight the workspace's keys are held, in order, and
// replayed when it is idle: a held write runs after it, on the element the
// keys before it reached. A held write verb whose element went with the
// write is dropped with the keys after it, and says so. Past 64 held keys
// the queue is dropped; keys the workspace has no use for (Tab) are never
// held or prevented.
func TestBrowser_DomainBusyQueue(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("queue")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j") // customer

	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.press("j", " ")
	assert.Equal(t, 2, one.state().Queued)
	one.release()
	one.idle()
	st := one.state()
	assert.Equal(t, 2, st.Undo, "both writes ran")
	assert.Equal(t, "lines", st.Field)
	assert.Equal(t, "domainforge object field edit Ordering.Order.lines --required=false", one.lastLine())
	assert.False(t, one.dialogOpen())

	// A held edit of a field the held undo removes: dropped, with the j
	// after it.
	one.keys("n")
	one.dialog("New field of Ordering.Order")
	one.fill(map[string]string{"name": "scratch", "type": "string"})
	one.closed()
	require.Equal(t, "scratch", one.state().Field)
	row := eval[int](one, `[...document.querySelectorAll("#d-body tr[data-field]")].findIndex(e => e.dataset.field === "scratch")`)
	one.hold()
	one.press("u") // removes scratch: the cursor goes to the row before
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.press("e", "k")
	require.Equal(t, 2, one.state().Queued)
	one.release()
	one.idle()
	st = one.state()
	assert.False(t, one.dialogOpen(), "the edit was dropped")
	assert.Contains(t, st.Toast, "field Ordering.Order.scratch is gone")
	assert.Contains(t, st.Toast, "2 held keys dropped")
	assert.Equal(t, row-1, eval[int](one, `[...document.querySelectorAll("#d-body tr[data-field]")].findIndex(e => e.getAttribute("aria-selected") === "true")`), "the k was dropped too")

	// Past the cap the queue goes; Tab is not held and moves the focus.
	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	eval[bool](one, `(() => { for (let i = 0; i < 65; i++) document.activeElement.dispatchEvent(new KeyboardEvent("keydown", {key: "j", bubbles: true, cancelable: true})); return true })()`)
	st = one.state()
	assert.Equal(t, 0, st.Queued)
	assert.Contains(t, st.Toast, "65 keys dropped")
	require.Equal(t, "d-grid", eval[string](one, `document.activeElement.id`))
	one.press(kb.Tab)
	assert.NotEqual(t, "d-grid", eval[string](one, `document.activeElement.id`), "Tab moved the focus")
	assert.Equal(t, 0, one.state().Queued)
	one.release()
	one.idle()
}

// Focus changes the workspace makes never change what it says has focus:
// leaving the Fields grid for a list shows the list's actions, and a jump
// from the palette lands on the list it names.
func TestBrowser_DomainFocusIntent(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("intent")
	one.click(`#l-objects [data-name="Order"]`)
	listActions := func() {
		t.Helper()
		st := one.state()
		assert.Equal(t, "objects", st.Focus)
		assert.Equal(t, "Ordering.Order", st.Ref)
		assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
		assert.Equal(t, "+ New n", eval[string](one, `document.querySelector("#d-toolbar [data-action=new]").textContent`))
		assert.False(t, eval[bool](one, `!!document.querySelector("#d-toolbar [data-action=required]")`), "no field actions")
	}
	for _, k := range []string{"h", kb.Escape, "2"} {
		one.keys(kb.Enter)
		require.Equal(t, "d-grid", eval[string](one, `document.activeElement.id`))
		one.keys(k)
		listActions()
	}
	one.keys("n")
	one.dialog("New object in Ordering")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	one.keys(kb.Enter, ":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Payments.Payment"))
	poll[bool](one, `document.querySelector("#palette-list [aria-selected=true]").textContent.includes("Payments.Payment")`, wait)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.closed()
	one.idle()
	st := one.state()
	assert.Equal(t, "Payments.Payment", st.Ref)
	assert.Equal(t, "objects", st.Focus)
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
}

// After a form writes, the focus is on the element's row (its list or the
// grid), not the button that opened it; after a delete, on the row that
// took its place. A held Enter on a button opens nothing again; the Fields
// cursor is per object; a press that never comes up does not hold back the
// filter's render.
func TestBrowser_DomainFocusAfterWrite(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("after")
	one.click(`#l-objects [data-name="Order"]`)
	one.click(`#tb-edit`)
	one.dialog("Edit Ordering.Order")
	one.fill(map[string]string{"desc": "Toolbar edit."})
	one.closed()
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
	one.keys(kb.Enter, "j", "e")
	one.dialog("Edit Ordering.Order.customer")
	one.fill(map[string]string{"desc": "Grid edit."})
	one.closed()
	assert.Equal(t, "d-grid", eval[string](one, `document.activeElement.id`))

	one.keys(kb.Escape)
	one.click(`#l-objects [data-name="Money"]`)
	one.click(`#tb-delete`)
	one.dialog("Delete object Ordering.Money?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
	assert.Equal(t, "Ordering.OrderCancelled", one.state().Ref, "the next row")

	// Enter held on a toolbar button: one press, no repeats.
	one.do(chromedp.Focus(chromedp.ID("tb-edit")))
	repeat := func(p *input.DispatchKeyEventParams) { r := true; p.AutoRepeat = &r }
	one.do(chromedp.KeyEvent(kb.Enter, repeat))
	one.idle()
	assert.False(t, one.dialogOpen(), "a repeated Enter opens nothing")

	// The Fields cursor is per object.
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "<", "j", "j")
	require.Equal(t, "lines", one.state().Field)
	one.keys(kb.Escape)
	one.click(`#l-objects [data-name="Customer"]`)
	one.keys(kb.Enter)
	assert.Equal(t, "id", one.state().Field, "another object starts at its first field")
	one.keys(kb.Escape)
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter)
	assert.Equal(t, "lines", one.state().Field, "back on Order, back on lines")

	// A press cancelled by the window losing focus: the filter's blur
	// renders at once (an empty filter hides).
	one.keys(kb.Escape, "/")
	require.Equal(t, "f-objects", eval[string](one, `document.activeElement.id`))
	eval[bool](one, `(() => { document.dispatchEvent(new PointerEvent("pointerdown", {bubbles: true})); window.dispatchEvent(new Event("blur")); document.getElementById("l-terms").focus(); return true })()`)
	poll[bool](one, `document.getElementById("f-objects").hidden`, wait)
}

// A held key's auto-repeat never repeats a write or an undo; an IME's
// composing keys are not the workspace's (the global keys, the palette,
// the filter).
func TestBrowser_DomainRepeatAndIME(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("repeat")
	one.do(chromedp.Focus(chromedp.ID("l-terms")))
	one.synth("n", `{repeat: true}`, 0)
	assert.False(t, one.dialogOpen(), "a repeated n opens nothing")
	one.synth("n", `{isComposing: true}`, 0)
	assert.False(t, one.dialogOpen(), "a composing n opens nothing")
	one.synth("n", `{}`, 229)
	assert.False(t, one.dialogOpen(), "keyCode 229 opens nothing")

	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j") // customer
	one.synth(" ", `{repeat: true}`, 0)
	assert.Equal(t, 0, one.state().Undo, "a repeated space writes nothing")
	one.keys(" ")
	require.Equal(t, 1, one.state().Undo)
	one.synth("u", `{repeat: true}`, 0)
	assert.Equal(t, 1, one.state().Undo, "a repeated u undoes nothing")
	assert.Equal(t, 0, one.state().Redo)

	// The palette: a composing Enter does not choose.
	one.keys(kb.Escape, ":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Payments"))
	poll[bool](one, `document.querySelector("#palette-list [aria-selected=true]").textContent.includes("Payments")`, wait)
	one.synth("Enter", `{isComposing: true}`, 0)
	assert.True(t, one.dialogOpen(), "a composing Enter does not choose")
	one.synth("Enter", `{}`, 229)
	assert.True(t, one.dialogOpen(), "nor does keyCode 229")
	one.do(chromedp.KeyEvent(kb.Enter))
	one.closed()
	one.idle()
	assert.Equal(t, "Payments", one.state().Ref)

	// The filter: a composing Escape does not clear it.
	one.keys("1", "/")
	one.do(chromedp.SendKeys(chromedp.ID("f-contexts"), "pay"))
	poll[bool](one, `document.querySelectorAll("#l-contexts [role=option]").length === 1`, wait)
	one.synth("Escape", `{isComposing: true}`, 0)
	assert.Equal(t, "pay", one.state().Filter["contexts"])
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `dfPage.domain.state.filter.contexts === ""`, wait)
}

// A click on a row or a toolbar button while a filter has focus lands:
// the filter's blur does not rebuild the rows under the pointer.
func TestBrowser_DomainClickFromFilter(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("filterclick")
	// An empty filter (it hides on blur).
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("/")
	require.Equal(t, "f-contexts", eval[string](one, `document.activeElement.id`))
	one.click(`#l-terms [data-name="Customer"]`)
	assert.Equal(t, "Customer", one.state().Ref, "the click on the row landed")
	one.click(`#l-reqs [data-name="REQ-002"]`)
	assert.Equal(t, "REQ-002", one.state().Ref)
	// A filter with text, then a toolbar button.
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys("/")
	one.do(chromedp.SendKeys(chromedp.ID("f-objects"), "Ord"))
	poll[bool](one, `dfPage.domain.state.filter.objects === "Ord"`, wait)
	require.Equal(t, "f-objects", eval[string](one, `document.activeElement.id`))
	one.click(`#d-toolbar [data-action=new]`)
	one.dialog("New object in Ordering")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// And a row of the filtered list itself.
	one.do(chromedp.Focus(chromedp.ID("f-objects")))
	one.click(`#l-objects [data-name="OrderLine"]`)
	assert.Equal(t, "Ordering.OrderLine", one.state().Ref)
}

// "Nothing changed" and the flags an edit sends compare with what the
// controls held when the form opened: a multi-line title (a text input
// drops the newline) and a CRLF description (a textarea makes it LF) are
// not sent when only another field changed.
func TestBrowser_DomainUnchangedFields(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("unchanged")
	one.behind("req", "add", "--title", "Line one\nline two", "--body", "a\r\nb")
	one.behind("object", "edit", "Ordering.Customer", "--description", "x\r\ny")
	one.ping()

	one.do(chromedp.Focus(chromedp.ID("l-reqs")))
	one.keys(">")
	require.Equal(t, "REQ-003", one.state().Ref)
	one.keys("e")
	one.dialog("Edit REQ-003")
	one.fill(map[string]string{"status": "done"})
	one.closed()
	assert.Equal(t, "domainforge req edit REQ-003 --status done", one.lastLine())
	one.keys("e")
	one.dialog("Edit REQ-003")
	one.fill(map[string]string{})
	one.closed()
	assert.Equal(t, "Nothing changed", one.state().Toast)

	one.click(`#l-objects [data-name="Customer"]`)
	one.keys("e")
	one.dialog("Edit Ordering.Customer")
	one.fill(map[string]string{"kind": "entity"})
	one.closed()
	assert.Equal(t, "domainforge object edit Ordering.Customer --kind entity", one.lastLine())
}

// Kinds named like Object.prototype's members are unknown kinds: the rows,
// the chips and the context's Overview render with a generic label and
// nothing throws.
func TestBrowser_DomainPrototypeKinds(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("proto")
	files := one.files()
	money := files["contexts/ordering/objects/money.yaml"]
	line := files["contexts/ordering/objects/order-line.yaml"]
	require.Contains(t, money, "kind: value_object\n")
	require.Contains(t, line, "kind: entity\n")
	eval[bool](one, `(() => { window.__errs = []; addEventListener("error", (e) => __errs.push(String(e.message))); addEventListener("unhandledrejection", (e) => __errs.push(String(e.reason))); return true })()`)
	one.plant("proto", "contexts/ordering/objects/money.yaml", []byte(strings.Replace(money, "kind: value_object\n", "kind: __proto__\n", 1)))
	one.plant("proto", "contexts/ordering/objects/order-line.yaml", []byte(strings.Replace(line, "kind: entity\n", "kind: constructor\n", 1)))
	one.ping()
	assert.Contains(t, one.rows("objects"), "Money")
	assert.Contains(t, one.rows("objects"), "OrderLine")
	assert.Contains(t, eval[string](one, `document.querySelector("#l-objects [data-name=Money]").getAttribute("aria-label")`), "unknown kind")
	one.click(`#l-objects [data-name="Money"]`)
	assert.Contains(t, eval[string](one, `document.getElementById("d-chips").textContent`), "Unknown kind")
	one.click(`#t-0`)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "Unknown kind (__proto__)")
	one.click(`#l-objects [data-name="OrderLine"]`)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "Unknown kind (constructor)")
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#t-0`)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "2 unknown kind")
	text := eval[string](one, `document.getElementById("ws-domain").textContent`)
	assert.NotContains(t, text, "null")
	assert.Empty(t, eval[[]string](one, `window.__errs`))
}

// Undo and redo of an edit to a file with a byte order mark put back the
// exact bytes, the mark included.
func TestBrowser_DomainUndoBOM(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("bom")
	path := "contexts/ordering/objects/order.yaml"
	order := one.files()[path]
	one.plant("bom", path, append([]byte("\uFEFF"), order...))
	one.ping()
	original := one.raw("bom", path)
	require.True(t, strings.HasPrefix(original, "efbbbf"))
	one.click(`#l-objects [data-name="Order"]`)
	one.keys("e")
	one.dialog("Edit Ordering.Order")
	one.fill(map[string]string{"desc": "With a BOM."})
	one.closed()
	require.Equal(t, 1, one.state().Undo)
	edited := one.raw("bom", path)
	require.NotEqual(t, original, edited)
	one.keys("u")
	assert.Equal(t, original, one.raw("bom", path), "undo puts back the exact bytes")
	// A foreign reload hashes the stacked file with its mark: the stack stays.
	one.ping()
	require.Equal(t, 1, one.state().Redo)
	one.keys("U")
	assert.Equal(t, edited, one.raw("bom", path), "redo too")
}

// An undo whose file changed behind the workspace's back (no reload yet)
// hits model.conflict: nothing is written and both stacks are cleared.
func TestBrowser_DomainUndoConflict(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("conflict")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j", " ") // customer: optional
	require.Equal(t, 1, one.state().Undo)
	one.behind("object", "field", "edit", "Ordering.Order.customer", "--description", "Changed behind.")
	files := one.files()
	one.keys(kb.Escape, "u")
	st := one.state()
	assert.Contains(t, st.Toast, "Can't undo")
	assert.Contains(t, st.Toast, "undo history cleared")
	assert.Equal(t, 0, st.Undo)
	assert.Equal(t, 0, st.Redo)
	assert.Equal(t, files, one.files(), "nothing written")
}

// Focus: an activated view tab keeps it (by click and by Enter, also when
// the view's lazy read lands); the Fields table is a focusable grid whose
// active descendant is the row under the cursor; space on an identity
// field writes nothing.
func TestBrowser_DomainFocusAndGrid(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("focus")
	one.click(`#l-objects [data-name="Order"]`)
	one.click(`#t-2`)
	assert.Equal(t, "Relations", one.state().Tab)
	poll[bool](one, `document.getElementById("d-body").textContent.includes("Referenced by")`, wait)
	assert.Equal(t, "t-2", eval[string](one, `document.activeElement.id`), "the clicked tab keeps the focus")
	one.do(chromedp.Focus(chromedp.ID("t-4")))
	one.keys(kb.Enter)
	assert.Equal(t, "Trace", one.state().Tab)
	poll[bool](one, `document.getElementById("d-body").textContent.includes("gen/openapi.yaml")`, wait)
	assert.Equal(t, "t-4", eval[string](one, `document.activeElement.id`), "Enter on a tab keeps the focus there")

	one.click(`#t-1`)
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys(kb.Enter)
	require.Equal(t, "Fields", one.state().Tab)
	grid := func() map[string]string {
		var m map[string]string
		require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify((() => {
			const g = document.getElementById("d-grid");
			const sel = g.querySelector("tr[aria-selected=true]");
			return {role: g.getAttribute("role"), tabindex: g.getAttribute("tabindex"), active: g.getAttribute("aria-activedescendant"), selected: sel ? sel.id : "", focus: document.activeElement.id};
		})())`)), &m))
		return m
	}
	g := grid()
	assert.Equal(t, "grid", g["role"])
	assert.Equal(t, "0", g["tabindex"])
	assert.Equal(t, "d-grid", g["focus"])
	assert.Equal(t, "fr-0", g["active"])
	assert.Equal(t, g["selected"], g["active"])
	one.keys("j")
	g = grid()
	assert.Equal(t, "fr-1", g["active"])
	assert.Equal(t, g["selected"], g["active"])
	assert.Equal(t, "d-grid", g["focus"], "the grid keeps the focus as j moves")

	// A double click on a row edits it (the read-only tab refuses it).
	one.do(chromedp.DoubleClick(chromedp.CSS(`#d-body tr[data-field=customer]`)))
	one.dialog("Edit Ordering.Order.customer")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.idle()
	assert.Equal(t, "d-grid", eval[string](one, `document.activeElement.id`), "focus is back on the grid")

	// id is the identity field: always required, nothing to toggle.
	one.keys("k")
	require.Equal(t, "id", one.state().Field)
	line := one.lastLine()
	one.keys(" ")
	assert.Contains(t, one.state().Toast, "identity field")
	assert.Equal(t, 0, one.state().Undo)
	assert.Equal(t, line, one.lastLine(), "nothing sent")

	// [ and ] between Fields and another view keep the focus in the pane:
	// the grid in Fields, the panel elsewhere.
	one.keys("[")
	assert.Equal(t, "Overview", one.state().Tab)
	assert.Equal(t, "d-body", eval[string](one, `document.activeElement.id`))
	one.keys("]")
	assert.Equal(t, "Fields", one.state().Tab)
	assert.Equal(t, "d-grid", eval[string](one, `document.activeElement.id`))
	one.keys("j")
	assert.Equal(t, "fr-1", eval[string](one, `document.getElementById("d-grid").getAttribute("aria-activedescendant")`))

	// A form opened from a view tab and cancelled gives the focus back to
	// the tab; one that wrote, or one from a toolbar button, to the
	// element's row; either way the next key acts at once.
	one.keys(kb.Escape)
	one.click(`#t-0`)
	require.Equal(t, "t-0", eval[string](one, `document.activeElement.id`))
	one.keys("e")
	one.dialog("Edit Ordering.Order")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	assert.Equal(t, "t-0", eval[string](one, `document.activeElement.id`))
	one.keys("e")
	one.dialog("Edit Ordering.Order")
	one.fill(map[string]string{"desc": "From a tab."})
	one.closed()
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
	one.keys("]")
	assert.Equal(t, "Fields", one.state().Tab, "the key after the form acted")
	one.click(`#tb-edit`)
	one.dialog("Edit Ordering.Order")
	one.fill(map[string]string{"desc": "From the toolbar."})
	one.closed()
	assert.Equal(t, "l-objects", eval[string](one, `document.activeElement.id`))
	one.keys("[")
	assert.Equal(t, "Overview", one.state().Tab, "the key after the form acted")
}

// Format characters (zero-width, soft hyphen, BOM, Arabic letter mark)
// are shown escaped, as the CLI and the TUI show them; the g prefix lapses
// after 1.5 s.
func TestBrowser_DomainFormatCharsAndG(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("format")
	one.behind("req", "add", "--title", "Zero\u200Bwidth\u200Cnon\u200Djoin\u2060word\uFEFFbom\u061Calm\u00ADsoft")
	one.ping()
	row := eval[string](one, `document.querySelector("#l-reqs [data-name='REQ-003']").textContent`)
	assert.Contains(t, row, `Zero\u200bwidth\u200cnon\u200djoin\u2060word\ufeffbom\u061calm\u00adsoft`, "escaped as the CLI shows them")
	// The filter matches the raw text; the count agrees with the rows.
	one.do(chromedp.Focus(chromedp.ID("l-reqs")))
	one.keys("/")
	one.do(chromedp.SendKeys(chromedp.ID("f-reqs"), "Zero"))
	poll[bool](one, `dfPage.domain.state.filter.reqs === "Zero"`, wait)
	assert.Equal(t, "1 of 3", eval[string](one, `document.getElementById("n-reqs").textContent`))
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("#l-reqs [role=option]").length`))
	one.do(chromedp.KeyEvent(kb.Escape))

	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("g")
	assert.False(t, eval[bool](one, `document.getElementById("g-pending").hidden`))
	poll[bool](one, `document.getElementById("g-pending").hidden`, wait)
	one.keys("c")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`), "g lapsed: c alone does nothing")
}

// The problems list jumps by fragment first, then a context-qualified
// name; a bare name that two contexts share goes nowhere.
func TestBrowser_DomainLocate(t *testing.T) {
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("locate")
	doc := "contexts:\n" +
		"  - name: A\n    objects:\n      - name: Item\n        kind: value_object\n        fields:\n          - {name: x, type: string}\n      - name: Solo\n        kind: value_object\n" +
		"  - name: B\n    objects:\n      - name: Item\n        kind: value_object\n        fields:\n          - {name: x, type: string}\n"
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), doc))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.domain()
	uri := eval[string](one, `dfPage.send("run", {argv: ["object", "show", "B.Item", "--json"]}).then(r => JSON.parse(r.stdout).data.uri)`)
	require.Contains(t, uri, "#")
	locate := func(p string) string { return eval[string](one, `dfPage.domain.locate(`+p+`)`) }
	assert.Equal(t, "", locate(`{location: "contexts/a/objects/item.yaml:5 (Item.x)"}`), "a bare name two contexts share")
	assert.Equal(t, "", locate(`{location: "x (Item)"}`))
	assert.Equal(t, "A.Item.x", locate(`{location: "x (A.Item.x)"}`))
	assert.Equal(t, "B.Item", locate(`{location: "x (B.Item)"}`))
	assert.Equal(t, "A.Solo", locate(`{location: "x (Solo)"}`), "a bare name only one element has")
	assert.Equal(t, "B.Item", locate(fmt.Sprintf(`{uri: %q, location: "x (A.Item)"}`, uri)), "the fragment first")
}
