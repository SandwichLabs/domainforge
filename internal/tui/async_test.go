//go:build !js

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These hold the commands an action returns (the operation "in flight"),
// press more keys, then deliver the results: the interleavings a real
// terminal produces and the synchronous harness otherwise hides.

// onPlacedAt focuses Ordering.Order's Fields table on placedAt.
func onPlacedAt(h *harness) {
	orderFields(h)
	h.press(">")
	require.Equal(h.t, "placedAt", h.m.selField().Name)
}

// The blocker: a write in flight, then n and typing. The form must not
// open (busy rule), the typing must not turn into a delete, and the
// result must not close anything.
func TestBusy_KeysWaitForAWriteInFlight(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h)
	h.hold()
	h.press(".") // mark placedAt custom
	require.Equal(t, 1, h.m.busy)
	h.press("n")
	assert.Nil(t, h.m.form, "no form opens while a write is in flight")
	assert.Contains(t, h.m.toast, "Busy")
	h.typ("sol")
	h.press("d", "y")
	assert.Nil(t, h.m.confirm, "no delete starts either")
	h.release()

	assert.Zero(t, h.m.busy)
	assert.Nil(t, h.m.form)
	assert.Nil(t, h.m.confirm)
	assert.Equal(t, modeNormal, h.m.mode())
	src := h.read("contexts/ordering/objects/order.yaml")
	assert.Contains(t, src, "  - name: placedAt\n    type: datetime\n    custom: true\n", "the toggle landed once")
	assert.Contains(t, src, "name: total", "no field was deleted")
	require.Len(t, h.m.log, 1, "one command ran")
	assert.Equal(t, "domainforge object field edit Ordering.Order.placedAt --custom", h.lastLog())
}

// A result closes or annotates only the form it was started from.
func TestBusy_AResultLeavesALaterFormAlone(t *testing.T) {
	for _, tc := range []struct {
		name, newName string
		failed        bool
	}{
		{"success", "Buyer", false},
		{"failure", "Order", true}, // taken
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "checkout", 120, 36)
			h.selectObject("Ordering", "Customer")
			h.press("r", "ctrl+u")
			h.typ(tc.newName)
			h.hold()
			h.press("enter")
			first := h.m.form
			require.NotNil(t, first)
			assert.True(t, first.busy)
			// The busy rule keeps this from happening by keys; force it to
			// check the ids hold anyway.
			h.m.form = &form{create: true, title: "later", fields: []*formField{textField("Name", "kept")}}
			h.m.adopt()
			later := h.m.form
			h.release()

			require.Same(t, later, h.m.form, "the later form stays open")
			assert.Empty(t, later.err, "and gets no error")
			assert.Equal(t, "kept", later.field().in.String())
			assert.Equal(t, tc.failed, h.m.log[len(h.m.log)-1].failed)
			if tc.failed {
				assert.True(t, h.m.opFailed, "the failure is shown as a problem instead")
			} else {
				assert.True(t, h.exists("contexts/ordering/objects/buyer.yaml"))
			}
		})
	}
}

// The delete dialog arrives after its dry run; it names the element
// selected when d was pressed, whatever the cursor did meanwhile, and only
// tab + enter confirms it.
func TestBusy_ALateDeleteDialogKeepsItsElement(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Money")
	h.hold()
	h.press("d")
	assert.Nil(t, h.m.confirm)
	h.press("j") // navigation stays live
	h.press("y") // copy ref of the next object; not a confirm
	h.release()
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete object Ordering.Money?", h.m.confirm.title)
	h.press("enter") // Cancel is the default
	assert.True(t, h.exists("contexts/ordering/objects/money.yaml"))
	h.press("k", "d", "tab", "enter")
	assert.False(t, h.exists("contexts/ordering/objects/money.yaml"))
	assert.True(t, h.exists("contexts/ordering/objects/order-cancelled.yaml"))
}

// Quitting with a write in flight waits for it: ctrl+c, q, a signal; and
// ctrl+c in a form whose submit is in flight.
func TestBusy_QuitWaitsForWrites(t *testing.T) {
	h0 := newHarness(t, "checkout", 120, 36)
	h0.selectObject("Ordering", "Customer")
	h0.press("r", "ctrl+u")
	h0.typ("Buyer")
	h0.hold()
	h0.press("enter", "esc", "ctrl+c")
	assert.True(t, h0.m.quitting)
	h0.release()
	assert.True(t, h0.quit)
	assert.True(t, h0.exists("contexts/ordering/objects/buyer.yaml"), "the rename is on disk")

	for _, quit := range []func(h *harness){
		func(h *harness) { h.press("ctrl+c") },
		func(h *harness) { h.press("q") },
		func(h *harness) { h.send(quitMsg{}) },
	} {
		h := newHarness(t, "checkout", 120, 36)
		onPlacedAt(h)
		h.hold()
		h.press(".")
		quit(h)
		assert.False(t, h.quit, "not before the write lands")
		assert.True(t, h.m.quitting)
		assert.Contains(t, h.frame(), "finishing write")
		h.release()
		assert.True(t, h.quit)
		assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "    type: datetime\n    custom: true\n", "the write is on disk")
	}
	// A second request does not wait.
	h := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h)
	h.hold()
	h.press(".", "ctrl+c", "ctrl+c")
	h.release()
	assert.True(t, h.quit)
}

// A dry run that saw an outside change does not adopt its stamp: the
// change is reloaded (or bannered) like any other.
func TestBusy_ADryRunDoesNotSwallowOutsideChanges(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Money")
	before := h.m.snap.stamp
	h.hold()
	h.press("d")
	addTerm(t, h, "Basket")
	h.release()
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, before, h.m.snap.stamp, "the dry run's stamp is not the baseline")
	assert.True(t, h.m.banner, "a dialog is open: banner")
	h.press("esc")
	h.send(pollTickMsg{})
	assert.Contains(t, h.m.names(pTerms), "Basket")
}

// Two toggles in a row: the second waits, so it cannot fire from the
// stale snapshot.
func TestBusy_ToggleDoesNotDoubleFire(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h)
	h.hold()
	h.press(".", ".")
	h.release()
	require.Len(t, h.m.log, 1)
	h.press(".")
	require.Len(t, h.m.log, 2)
	assert.Equal(t, "domainforge object field edit Ordering.Order.placedAt --custom=false", h.lastLog())
}

// The Fields cursor follows its field's identity when another field is
// inserted before it on disk.
func TestSelection_FollowsIdentityAcrossReloads(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h)
	path := filepath.Join(h.dir, "contexts/ordering/objects/order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	src := strings.Replace(string(b), "fields:\n", "fields:\n  - name: aaa\n    type: string\n", 1)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
	h.send(pollTickMsg{})
	require.Equal(t, "aaa", h.m.fieldSels()[0].name, "the new field is first")
	assert.Equal(t, "placedAt", h.m.selField().Name)

	// And an object renamed by hand keeps the list cursor by identity.
	h.press("esc")
	h.selectObject("Ordering", "Money")
	h.m.lists[pObjects].sel.name = "" // only the identity is left
	h.send(pollTickMsg{})
	_, o := h.m.selObject()
	assert.Equal(t, "Money", o.Name)
}

// Submitting an edit form whose file changed on disk asks first; ctrl+l
// drops the form for the disk's version.
func TestChangedOnDisk_SubmitAsksBeforeOverwriting(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("e", "tab", "tab", "ctrl+u")
	h.typ("From the form.")
	path := filepath.Join(h.dir, "contexts/ordering/objects/customer.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "kind: aggregate\n", "kind: aggregate\ndescription: From disk.\n", 1)), 0o644))
	h.send(pollTickMsg{})
	require.True(t, h.m.banner)

	h.press("enter")
	require.NotNil(t, h.m.confirm, "it asks")
	assert.Equal(t, "It changed on disk", h.m.confirm.title)
	h.press("enter") // Cancel
	require.NotNil(t, h.m.form, "the form stays")
	assert.Contains(t, h.read("contexts/ordering/objects/customer.yaml"), "From disk.")

	h.press("enter", "tab", "enter") // Overwrite
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.read("contexts/ordering/objects/customer.yaml"), "From the form.")

	h.press("e", "tab", "tab")
	require.NoError(t, os.WriteFile(path, b, 0o644))
	h.send(pollTickMsg{})
	h.press("ctrl+l")
	assert.Nil(t, h.m.form, "ctrl+l drops the form")
	assert.False(t, h.m.banner)
}

func addTerm(t *testing.T, h *harness, name string) {
	t.Helper()
	path := filepath.Join(h.dir, "glossary.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "terms:\n", "terms:\n  - name: "+name+"\n", 1)), 0o644))
}

// The problems overlay: enter goes to the element, . applies a fix.
func TestProblems_JumpAndQuickFix(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("2", "n")
	h.typ("Basket")
	h.press("enter", "right", "enter", "tab", "enter") // an entity with no aggregate
	h.press("!")
	ps := h.m.problemList()
	i := -1
	for j, p := range ps {
		if p.Code == "ddd.entity_without_aggregate" {
			i = j
		}
	}
	require.GreaterOrEqual(t, i, 0)
	for range i {
		h.press("j")
	}
	h.press("enter")
	assert.Equal(t, overlayNone, h.m.overlay)
	assert.Equal(t, focusMain, h.m.focus)
	_, o := h.m.selObject()
	assert.Equal(t, "Basket", o.Name)

	h.press("!")
	for range i {
		h.press("j")
	}
	h.press(".") // Ordering has two aggregates: the edit form opens
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit Ordering.Basket", h.m.form.title)
}

// Clicking the header's counts opens the problems.
func TestHeaderCountsOpenProblems(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.send(tea.MouseClickMsg{X: 115, Y: 0, Button: tea.MouseLeft})
	assert.Equal(t, overlayProblems, h.m.overlay)
}

// Text with newlines and control bytes never breaks the frame.
func TestControlCharactersAreSanitised(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.text = "line one\nline two \x1b[31mred\x07"
	h.press("E")
	f := h.frame()
	assert.NotContains(t, h.m.Render(), "\x07")
	assert.Contains(t, f, `line one\nline two`)
	assert.Contains(t, oneLine("a\nb\tc\x1b[0m\x9b"), `a\nb c[0m`)
	assert.Equal(t, "a\nb", clean("a\r\nb\x00"))
}

// An empty save from $EDITOR asks before clearing; the temporary text is
// cleaned up when the editor fails.
func TestEditor_EmptySaveAsks(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.text = ""
	h.press("E")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Clear it?", h.m.confirm.title)
	h.press("enter") // Cancel
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "description: A customer's purchase")
}

func TestEditorCommandLine(t *testing.T) {
	env := func(ed string) func(string) string {
		return func(k string) string {
			if k == "EDITOR" {
				return ed
			}
			return ""
		}
	}
	assert.Equal(t, []string{"vim", "+3", "/p"}, editorCmd(env("vim"), "/p", 3).Args)
	assert.Equal(t, []string{"code", "--wait", "-g", "/p:3"}, editorCmd(env("code --wait"), "/p", 3).Args)
	assert.Equal(t, []string{"ed", "/p"}, editorCmd(env("ed"), "/p", 3).Args, "unknown editors get no line")
	assert.Equal(t, []string{"vi", "/p"}, editorCmd(env(""), "/p", 0).Args)
}
