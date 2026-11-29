//go:build browser

package playground

// The Domain workspace's exit test (task web:smoke): the checkout
// example edited through the workspace by keys and clicks, in a real
// headless Chrome. Every wait is a bounded poll.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

func TestBrowser_DomainJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("checkout")
	before := one.files()

	// The panels: contexts, the selected context's objects (with kind
	// codes and the mapping glyph), the language and the requirements.
	assert.Equal(t, []string{"Ordering", "Payments"}, one.rows("contexts"))
	assert.Contains(t, one.rows("objects"), "Order")
	assert.Equal(t, []string{"Order", "Customer", "Payment"}, one.rows("terms"))
	assert.Equal(t, []string{"REQ-001", "REQ-002"}, one.rows("reqs"))
	assert.Contains(t, eval[string](one, `document.getElementById("l-terms").textContent`), "used ")

	// Keys: 1-4 focus a panel, j/k move, enter drills in, [ ] switch tabs.
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("j")
	assert.Equal(t, "Payments", one.state().Ref)
	assert.Equal(t, []string{"PaymentDeclined", "Payment"}, one.rows("objects"), "the objects are the context's")
	one.keys("k", "2")
	assert.Equal(t, "Ordering.Customer", one.state().Ref)
	// A click selects; the main pane shows the object with its tabs.
	one.click(`#l-objects [data-name="Order"]`)
	st := one.state()
	assert.Equal(t, "Ordering.Order", st.Ref)
	assert.Equal(t, "Fields", st.Tab)
	assert.Equal(t, "Order", eval[string](one, `document.getElementById("d-title").textContent`))
	assert.Contains(t, eval[string](one, `document.getElementById("d-chips").textContent`), "schema:Order")
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "placedAt")
	one.keys("]")
	assert.Equal(t, "Relations", one.state().Tab)
	poll[bool](one, `document.getElementById("d-body").textContent.includes("Referenced by")`, wait)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "Payments.Payment.orderId")
	one.keys("]")
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "OrderPlaced")
	one.keys("]")
	poll[bool](one, `document.getElementById("d-body").textContent.includes("gen/openapi.yaml")`, wait)
	one.keys("]")
	poll[bool](one, `document.getElementById("d-body").textContent.includes("contexts/ordering/objects/order.yaml")`, wait)
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body pre.source").textContent`), "name: Order")
	one.keys("[", "[", "[", "[")
	assert.Equal(t, "Fields", one.state().Tab)
	assert.Equal(t, 0, one.state().Undo, "nothing written yet")

	// Add a context, an object and a field; edit the field's type.
	one.keys("1", "n")
	one.dialog("New context")
	one.fill(map[string]string{"name": "Shipping", "desc": "Getting parcels to customers."})
	one.closed()
	assert.Equal(t, "Shipping", one.state().Ref)
	assert.Equal(t, "domainforge context add Shipping --description 'Getting parcels to customers.'", one.lastLine())
	one.keys("2", "n")
	one.dialog("New object in Shipping")
	one.fill(map[string]string{"name": "Parcel", "kind": "aggregate", "desc": "A box on its way."})
	one.closed()
	assert.Equal(t, "Shipping.Parcel", one.state().Ref)
	one.keys(kb.Enter)
	st = one.state()
	require.Equal(t, "main", st.Focus)
	require.Equal(t, "Fields", st.Tab)
	one.keys("n")
	one.dialog("New field of Shipping.Parcel")
	one.fill(map[string]string{"name": "weight", "type": "decimal", "req": "true"})
	one.closed()
	assert.Equal(t, "weight", one.state().Field)
	assert.Equal(t, "domainforge object field add Shipping.Parcel weight decimal --required", one.lastLine())
	one.keys("e")
	one.dialog("Edit Shipping.Parcel.weight")
	one.fill(map[string]string{"type": "integer", "card": "0..1", "min": "1"})
	one.closed()
	assert.Equal(t, "domainforge object field edit Shipping.Parcel.weight --type integer --required=false --min 1", one.lastLine())
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body tr[data-field=weight]").textContent`), "integer")
	// A refused edit keeps the form open with the problem inline.
	one.keys("e")
	one.dialog("Edit Shipping.Parcel.weight")
	one.fill(map[string]string{"type": "NoSuchThing Really"})
	assert.True(t, eval[bool](one, `!!document.querySelector("dialog[open]")`), "the form stays open")
	assert.NotEmpty(t, eval[string](one, `document.querySelector("dialog[open] [role=alert]").textContent`))
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// Another field: move it up (K), rename it (r), delete it (d).
	one.keys("n")
	one.dialog("New field of Shipping.Parcel")
	one.fill(map[string]string{"name": "height", "type": "integer"})
	one.closed()
	one.keys("K")
	assert.Equal(t, "domainforge object field reorder Shipping.Parcel.height --before weight", one.lastLine())
	assert.Equal(t, []string{"height", "weight"}, eval[[]string](one, `[...document.querySelectorAll("#d-body tr[data-field]")].map(e => e.dataset.field)`))
	assert.Equal(t, "height", one.state().Field, "the cursor stays on the field it moved")
	one.keys("r")
	one.dialog("Rename field Shipping.Parcel.height")
	one.fill(map[string]string{"name": "depth"})
	one.closed()
	assert.Equal(t, "depth", one.state().Field)
	one.keys("d")
	one.dialog("Delete field Shipping.Parcel.depth?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, "domainforge object field rm Shipping.Parcel.depth --yes", one.lastLine())
	assert.Equal(t, "weight", one.state().Field)

	// Rename an object: references follow.
	one.keys("2")
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="Customer"]`)
	one.keys("r")
	one.dialog("Rename object Ordering.Customer")
	one.fill(map[string]string{"name": "Buyer"})
	one.closed()
	assert.Equal(t, "Ordering.Buyer", one.state().Ref, "the selection follows the element")
	assert.Equal(t, "domainforge object rename Ordering.Customer Buyer", one.lastLine())
	order := eval[string](one, `dfPage.send("run", {argv: ["object", "show", "Ordering.Order", "--json"]}).then(r => r.stdout)`)
	assert.Contains(t, order, `"type": "ref Buyer"`)

	// Delete asks first: the dry run's also_refs by relation, Cancel
	// focused; Escape keeps it; the action deletes.
	one.click(`#l-objects [data-name="Money"]`)
	files := one.files()
	one.keys("d")
	one.dialog("Delete object Ordering.Money?")
	text := eval[string](one, `document.querySelector("dialog[open]").textContent`)
	assert.Contains(t, text, "field Ordering.Order.total (broken)")
	assert.Contains(t, text, "problem")
	assert.Equal(t, "cancel", eval[string](one, `document.activeElement.dataset.action || ""`), "Cancel is the default")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.idle()
	assert.Equal(t, files, one.files(), "cancelled: nothing written")
	assert.Equal(t, "Ordering.Money", one.state().Ref)
	one.click(`#l-contexts [data-name="Shipping"]`)
	one.keys("2", "d")
	one.dialog("Delete object Shipping.Parcel?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "Nothing else refers to it.")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Equal(t, "domainforge object rm Shipping.Parcel --yes", one.lastLine())
	assert.Empty(t, one.rows("objects"))

	// A term and a requirement.
	one.keys("3", "n")
	one.dialog("New term")
	one.fill(map[string]string{"name": "Parcel", "def": "A box we ship."})
	one.closed()
	assert.Equal(t, "Parcel", one.state().Ref)
	one.keys("4", "n")
	one.dialog("New requirement")
	one.fill(map[string]string{"title": "Ship a parcel", "status": "accepted"})
	one.closed()
	assert.Equal(t, "REQ-003", one.state().Ref)
	assert.Equal(t, "domainforge req add --title 'Ship a parcel' --status accepted", one.lastLine())
	assert.Contains(t, eval[string](one, `document.querySelector("#l-reqs [data-name='REQ-003']").textContent`), "~")

	// Edit, rename and remove a term; edit, link and remove a requirement.
	one.keys("3", "e")
	one.dialog("Edit term Parcel")
	one.fill(map[string]string{"syn": "Box, Package", "forb": "Crate"})
	one.closed()
	assert.Equal(t, "domainforge term edit Parcel --synonym Box --synonym Package --forbidden Crate", one.lastLine())
	one.keys("r")
	one.dialog("Rename term Parcel")
	one.fill(map[string]string{"name": "Consignment"})
	one.closed()
	assert.Equal(t, "Consignment", one.state().Ref)
	one.keys("d")
	one.dialog("Delete term Consignment?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, "domainforge term rm Consignment --yes", one.lastLine())
	one.keys("4", "e")
	one.dialog("Edit REQ-003")
	one.fill(map[string]string{"status": "done"})
	one.closed()
	assert.Equal(t, "domainforge req edit REQ-003 --status done", one.lastLine())
	assert.Contains(t, eval[string](one, `document.querySelector("#l-reqs [data-name='REQ-003']").textContent`), "✓")
	one.keys("L")
	one.dialog("Link REQ-003 to an object")
	one.fill(map[string]string{"obj": "Ordering.Order"})
	one.closed()
	assert.Equal(t, "domainforge req link REQ-003 Ordering.Order", one.lastLine())
	one.keys("d")
	one.dialog("Delete requirement REQ-003?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, "domainforge req rm REQ-003 --yes", one.lastLine())

	// An object named like a forbidden synonym flags its term; move it.
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.keys("2", "n")
	one.dialog("New object in Ordering")
	one.fill(map[string]string{"name": "Basket", "kind": "value_object"})
	one.closed()
	assert.Contains(t, eval[string](one, `document.querySelector("#l-terms [data-name='Order']").textContent`), "forbidden synonym")
	one.keys("m")
	one.dialog("Move object Ordering.Basket")
	one.fill(map[string]string{"to": "Payments"})
	one.closed()
	assert.Equal(t, "domainforge object mv Ordering.Basket Payments", one.lastLine())
	assert.Equal(t, "Payments.Basket", one.state().Ref)

	// Edit, rename and remove a context.
	one.click(`#l-contexts [data-name="Shipping"]`)
	one.keys("e")
	one.dialog("Edit context Shipping")
	one.fill(map[string]string{"desc": "Parcels."})
	one.closed()
	assert.Equal(t, "domainforge context edit Shipping --description Parcels.", one.lastLine())
	one.keys("r")
	one.dialog("Rename context Shipping")
	one.fill(map[string]string{"name": "Delivery"})
	one.closed()
	assert.Equal(t, "Delivery", one.state().Ref)
	one.keys("d")
	one.dialog("Delete context Delivery?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, "domainforge context rm Delivery --yes", one.lastLine())
	assert.Equal(t, []string{"Ordering", "Payments"}, one.rows("contexts"))

	// Filter: / types into the focused list's filter; esc clears it.
	one.keys("1", "/")
	one.do(chromedp.SendKeys(chromedp.ID("f-contexts"), "pay"))
	poll[bool](one, `document.querySelectorAll("#l-contexts [role=option]").length === 1`, wait)
	assert.Equal(t, []string{"Payments"}, one.rows("contexts"))
	assert.Equal(t, "Payments", one.state().Ref)
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `document.querySelectorAll("#l-contexts [role=option]").length === 2`, wait)

	// The palette: commands with their keys and CLI forms, and elements.
	one.keys(":")
	one.dialog("Command palette")
	assert.Contains(t, eval[string](one, `document.getElementById("palette-list").textContent`), "domainforge context rename Payments NEW")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Ordering.Order"))
	poll[bool](one, `document.querySelector("#palette-list [aria-selected=true]").textContent.includes("Ordering.Order")`, wait)
	one.do(chromedp.KeyEvent(kb.Enter))
	one.closed()
	one.idle()
	assert.Equal(t, "Ordering.Order", one.state().Ref)

	// s opens Schema for the object (W3), esc comes back; ? and ! open the
	// keys and the problems; g l and g d switch.
	one.keys("s")
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Ordering.Order", eval[string](one, `dfPage.schema.state.forRef`))
	assert.Equal(t, "type: order", eval[string](one, `dfPage.schema.state.query`))
	poll[bool](one, `dfPage.schema.state.settled`, wait)
	one.keys(kb.Escape)
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys("?")
	one.dialog("Keys: Domain")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.keys("!")
	one.dialog("Problems")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.keys("g", "l")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	one.keys("g", "d")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))

	// What the workspace did, line by line: the native CLI doing the same
	// steps makes the same model.
	lines := eval[[]string](one, `[...document.querySelectorAll("#output .entry.action:not(.failed) .cmdline")].map(e => e.textContent.slice(2))`)
	require.Len(t, lines, 23, "%q", lines)
	after := one.files()
	nativeDir := filepath.Join(s.tmp, "native", "checkout")
	require.NoError(t, os.MkdirAll(nativeDir, 0o755))
	_, code := native(t, s.bin, s.env, nativeDir, "init", "checkout")
	require.Equal(t, 0, code)
	modelPath, err := filepath.Abs(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	_, code = native(t, s.bin, s.env, nativeDir, "apply", "-f", modelPath)
	require.Equal(t, 0, code)
	for _, l := range lines {
		args, err := cliform.Split(l)
		require.NoError(t, err)
		out, code := native(t, s.bin, s.env, nativeDir, args...)
		require.Equal(t, 0, code, "%s: %s", l, out)
	}
	want, _ := native(t, s.bin, s.env, nativeDir, "export", "--json")
	got := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, got))

	// Undo every write, back to the original bytes; redo them all.
	n := one.state().Undo
	require.Equal(t, 23, n)
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	for i := 0; i < n; i++ {
		one.keys("u")
	}
	st = one.state()
	assert.Equal(t, 0, st.Undo)
	assert.Equal(t, n, st.Redo)
	assert.Contains(t, one.lastLine(), "(undo: restore ")
	assert.Equal(t, before, one.files(), "back to the original bytes")
	for i := 0; i < n; i++ {
		one.keys("U")
	}
	assert.Equal(t, after, one.files(), "redo puts every write back")
	one.keys("U")
	assert.Equal(t, "Nothing to redo", one.state().Toast)

	// The files pass the native validate.
	proj := filepath.Join(s.tmp, "exported")
	for name, content := range after {
		p := filepath.Join(proj, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	out, code := native(t, s.bin, s.env, s.tmp, "validate", "--project", proj)
	assert.Equal(t, 0, code, out)
}
