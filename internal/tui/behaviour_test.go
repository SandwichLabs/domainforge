//go:build !js

package tui

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These drive key sequences against a temporary copy of examples/checkout
// through the real core operations, and check the files on disk.

func TestAddAFieldThroughTheTable(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("n")
	assert.Equal(t, modeInsert, h.m.mode())
	h.typ("notes")
	h.press("tab")
	h.typ("tex")
	require.Contains(t, h.m.form.field().sugg, "text", "the Type cell suggests primitives")
	h.press("down") // pick the first suggestion
	assert.Equal(t, "text", h.m.form.field().in.String())
	h.press("tab", "space", "enter")

	assert.Nil(t, h.m.form, "the row closes after the write")
	assert.Equal(t, modeNormal, h.m.mode())
	src := h.read("contexts/ordering/objects/order.yaml")
	assert.Contains(t, src, "  - name: notes\n    type: text\n    required: true\n")
	assert.Equal(t, "domainforge object field add Ordering.Order notes text --required", h.lastLog())
	assert.Contains(t, h.m.toast, "Added field notes")
	assert.Equal(t, "notes", h.m.selField().Name, "the cursor is on the new row")
	assert.Contains(t, h.frame(), "$ domainforge object field add Ordering.Order notes text --required")
}

func TestAFailedAddKeepsTheRowOpen(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("n")
	h.typ("total") // exists
	h.press("tab")
	h.typ("text")
	h.press("enter")
	require.NotNil(t, h.m.form, "a refused write leaves the form open to correct")
	assert.Contains(t, h.m.form.err, "total")
	assert.True(t, h.m.log[len(h.m.log)-1].failed)
	h.press("esc")
	assert.Nil(t, h.m.form)
}

func TestEditATypeCell(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("j", "j", "j", "j", "j") // placedAt
	require.Equal(t, "placedAt", h.m.selField().Name)
	h.press("tab", "e") // the Type cell
	h.press("ctrl+u")
	h.typ("date")
	h.press("enter")
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "  - name: placedAt\n    type: date\n")
	assert.Equal(t, "domainforge object field edit Ordering.Order.placedAt --type date", h.lastLog())
}

func TestToggleRequiredAndCustom(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("j", "j", "j", "j", "j") // placedAt
	h.press("tab", "tab", "space")
	assert.Equal(t, "domainforge object field edit Ordering.Order.placedAt --required", h.lastLog())
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "  - name: placedAt\n    type: datetime\n    required: true\n")
	h.press("k", "k", ".") // total is custom: unmark it
	assert.Equal(t, "domainforge object field edit Ordering.Order.total --custom=false", h.lastLog())
}

func TestRenameAnObjectAndReferencesFollow(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("r")
	require.NotNil(t, h.m.form)
	h.press("ctrl+u")
	h.typ("Buyer")
	h.press("enter")

	assert.True(t, h.exists("contexts/ordering/objects/buyer.yaml"))
	assert.False(t, h.exists("contexts/ordering/objects/customer.yaml"))
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "type: ref Buyer", "references follow the rename")
	assert.Equal(t, "domainforge object rename Ordering.Customer Buyer", h.lastLog())
	_, o := h.m.selObject()
	require.NotNil(t, o)
	assert.Equal(t, "Buyer", o.Name, "the selection follows the renamed object")
}

func TestDeleteAsksFirstAndDefaultsToCancel(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Money")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, modeConfirm, h.m.mode())
	assert.Contains(t, strings.Join(h.m.confirm.lines, "\n"), "Ordering.Order.total", "it names what the removal changes")
	assert.Empty(t, h.m.log, "the dry run is not logged")
	h.press("enter") // Cancel has focus
	assert.Nil(t, h.m.confirm)
	assert.True(t, h.exists("contexts/ordering/objects/money.yaml"), "cancel removes nothing")

	h.press("d", "tab", "enter")
	assert.False(t, h.exists("contexts/ordering/objects/money.yaml"))
	assert.Equal(t, "domainforge object rm Ordering.Money --yes", h.lastLog())
	assert.Positive(t, h.m.snap.errors, "the header counts the broken references")
}

func TestDeleteAFieldFromTheTable(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press(">", "d")
	require.NotNil(t, h.m.confirm)
	h.press("y") // no shortcut: y does nothing in the dialog
	require.NotNil(t, h.m.confirm)
	h.press("tab", "enter")
	assert.NotContains(t, h.read("contexts/ordering/objects/order.yaml"), "placedAt")
	assert.Equal(t, "domainforge object field rm Ordering.Order.placedAt --yes", h.lastLog())
}

func TestNewContextObjectTermAndRequirement(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("1", "n")
	h.typ("Shipping")
	h.press("tab")
	h.typ("Getting parcels to customers.")
	h.press("enter")
	assert.True(t, h.exists("contexts/shipping/context.yaml"))
	assert.Equal(t, "Shipping", h.m.selContext().Name)

	h.press("2", "n")
	h.typ("Parcel")
	h.press("enter", "enter", "enter", "enter") // kind aggregate, no aggregate, no description
	assert.True(t, h.exists("contexts/shipping/objects/parcel.yaml"))
	assert.Equal(t, "domainforge object add Shipping.Parcel --kind aggregate", h.lastLog())

	h.press("3", "n")
	h.typ("Parcel")
	h.press("tab")
	h.typ("A box on its way.")
	h.press("enter")
	assert.Contains(t, h.read("glossary.yaml"), "Parcel")

	h.press("4", "n")
	h.typ("Track a parcel")
	h.press("enter", "right", "enter", "enter", "enter") // status accepted, no body, no external ID
	assert.Contains(t, h.read("requirements.yaml"), "Track a parcel")
	assert.Equal(t, "domainforge req add --title 'Track a parcel' --status accepted", h.lastLog())
	assert.Equal(t, "REQ-003", h.m.selReq().ID)
}

func TestMoveAndLink(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("L")
	require.NotNil(t, h.m.form)
	h.typ("002")
	h.press("enter")
	assert.Equal(t, "domainforge req link REQ-002 Ordering.Customer", h.lastLog())
	assert.Contains(t, h.read("contexts/ordering/objects/customer.yaml"), "REQ-002")

	h.press("m", "enter")
	assert.Equal(t, "domainforge object mv Ordering.Customer Payments", h.lastLog())
	assert.True(t, h.exists("contexts/payments/objects/customer.yaml"))
	assert.Equal(t, "Payments", h.m.selContext().Name, "the selection follows the moved object")
}

func TestEditorEditsLongText(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.text = "Someone who buys.\n"
	h.press("E")
	assert.Contains(t, h.read("contexts/ordering/objects/customer.yaml"), "description: Someone who buys.")
	assert.Equal(t, "domainforge object edit Ordering.Customer --description 'Someone who buys.'", h.lastLog())

	h.press("1")
	h.text = "Orders, end to end."
	h.press("E")
	assert.Equal(t, "domainforge context edit Ordering --description 'Orders, end to end.'", h.lastLog())
}

func TestSourceTabOpensTheFile(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("[", "[") // Fields -> Overview -> Source
	require.Equal(t, "Source", h.m.curTabName())
	assert.Contains(t, h.frame(), "kind: aggregate")
	h.press("E")
	assert.Equal(t, []string{"contexts/ordering/objects/order.yaml:0"}, h.edited)
}

func TestTypingIntoAFormNeverFiresGlobalKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("1", "n")
	h.typ("q?g1!@{+")
	assert.False(t, h.quit)
	assert.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, overlayNone, h.m.overlay)
	assert.Equal(t, "q?g1!@{+", h.m.form.field().in.String())
}

func TestCycleWorkspaces(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	assert.Equal(t, wsDomain, h.m.ws)
	h.press("}")
	assert.Equal(t, wsSchema, h.m.ws)
	assert.Contains(t, h.frame(), "[1] Search")
	h.press("}", "}")
	assert.Equal(t, wsRules, h.m.ws)
	assert.Contains(t, h.frame(), "[1] Rule sets")
	h.press("}", "}", "}")
	assert.Equal(t, wsDomain, h.m.ws)
	h.press("{")
	assert.Equal(t, wsProjects, h.m.ws)

	h.press("g")
	assert.False(t, h.m.showWhich, "the popup waits")
	h.send(whichMsg{seq: h.m.gSeq})
	assert.Contains(t, h.frame(), "Generate (output)")
	h.press("o")
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.False(t, h.m.showWhich)
	h.press("g", "d")
	assert.Equal(t, wsDomain, h.m.ws)
}

func TestFilterAList(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("2", "/")
	assert.Equal(t, modeFilter, h.m.mode())
	h.typ("pay")
	assert.Equal(t, []string{"PaymentReceived"}, h.m.names(pObjects))
	assert.Contains(t, h.frame(), "[2] Objects · Ordering /pay_")
	h.press("enter")
	assert.Equal(t, modeNormal, h.m.mode())
	assert.Equal(t, "pay", h.m.lists[pObjects].filter, "enter keeps the filter")
	h.press("esc")
	assert.Empty(t, h.m.lists[pObjects].filter, "esc clears it")
	assert.Len(t, h.m.names(pObjects), 10)
}

func TestResizeToSinglePaneAndBack(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.send(tea.WindowSizeMsg{Width: 70, Height: 20})
	f := h.frame()
	assert.Contains(t, f, "[2] Objects")
	assert.NotContains(t, f, "[1] Contexts", "single-pane mode shows the focused panel only")
	h.press("enter")
	f = h.frame()
	assert.Contains(t, f, "Field")
	assert.NotContains(t, f, "[2] Objects")
	h.press("esc")
	assert.Contains(t, h.frame(), "[2] Objects")
	h.send(tea.WindowSizeMsg{Width: 120, Height: 36})
	f = h.frame()
	assert.Contains(t, f, "[1] Contexts")
	assert.Contains(t, f, "Command log", "the log shows at full size")

	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	assert.NotContains(t, h.frame(), "Command log", "80-119 columns hide the log by default")
	h.press("@")
	assert.Contains(t, h.frame(), "Command log")
}

func TestScreenModes(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("+")
	assert.Equal(t, screenHalf, h.m.screen)
	h.frame()
	h.press("+")
	f := h.frame()
	assert.NotContains(t, f, "[1] Contexts", "full screen shows the focused pane alone")
	h.press("+")
	assert.Equal(t, screenNormal, h.m.screen)
}

func TestEmptyProjectCreatesOne(t *testing.T) {
	h := newHarness(t, "", 120, 36)
	assert.Equal(t, wsProjects, h.m.ws, "outside a project the TUI opens on Projects")
	assert.Contains(t, h.frame(), "No project selected — n creates one")
	h.press("n")
	h.typ("Shop")
	h.press("enter", "enter", "enter", "enter")
	assert.True(t, h.exists("domainforge.yaml"))
	assert.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, stateReady, h.m.snap.state)
	assert.Contains(t, h.frame(), "No contexts yet — press n to add one.")
	assert.Equal(t, "domainforge init Shop", h.log0())
}

func (h *harness) log0() string { return h.m.log[0].line }

func TestAParseErrorIsShownNotACrash(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	require.NoError(t, os.WriteFile(filepath.Join(h.dir, "contexts/ordering/objects/money.yaml"), []byte("name: Money\nkind: [\n"), 0o644))
	h.send(pollTickMsg{})
	assert.Equal(t, stateError, h.m.snap.state)
	f := h.frame()
	assert.Contains(t, f, "✖ The project does not load:")
	assert.Contains(t, f, "contexts/ordering/objects/money.yaml:2")
	h.press("E")
	assert.Equal(t, []string{"contexts/ordering/objects/money.yaml:2"}, h.edited)
}

func TestChangesOnDiskReloadOrWarn(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	glossary := filepath.Join(h.dir, "glossary.yaml")
	b, err := os.ReadFile(glossary)
	require.NoError(t, err)
	addTerm := func(name string) []byte {
		return []byte(strings.Replace(string(b), "terms:\n", "terms:\n  - name: "+name+"\n", 1))
	}
	require.NoError(t, os.WriteFile(glossary, addTerm("Basket"), 0o644))
	h.send(pollTickMsg{})
	assert.Contains(t, h.m.names(pTerms), "Basket", "no edit in progress: reload silently")
	assert.False(t, h.m.banner)

	h.press("3", "n")
	require.NoError(t, os.WriteFile(glossary, addTerm("Cart"), 0o644))
	h.send(pollTickMsg{})
	assert.True(t, h.m.banner, "an edit in progress gets a banner instead")
	assert.NotContains(t, h.m.names(pTerms), "Cart")
	assert.Contains(t, h.frame(), "Changed on disk · ctrl+l reloads (drops the form)")
	h.press("esc", "R")
	assert.Contains(t, h.m.names(pTerms), "Cart")
	assert.False(t, h.m.banner)
}

func TestOwnWritesDoNotLookLikeOutsideChanges(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("n")
	h.typ("notes")
	h.press("tab")
	h.typ("text")
	h.press("enter")
	stamp := h.m.snap.stamp
	h.press("n") // a form is open again
	h.send(pollTickMsg{})
	assert.False(t, h.m.banner)
	assert.Equal(t, stamp, h.m.snap.stamp)
}

func TestCopyReferenceAndLaterKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("j", "y")
	assert.Equal(t, "Copied Ordering.Order.customer", h.m.toast)
	h.send(toastMsg{seq: h.m.toastSeq})
	assert.Empty(t, h.m.toast, "toasts go after three seconds")
	h.press("u")
	assert.Equal(t, "Nothing to undo", h.m.toast)
	h.press("q")
	assert.True(t, h.quit)
}

func TestMouseFocusesAPanel(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.frame()
	r := h.m.rects[pTerms]
	h.send(tea.MouseClickMsg{X: r.x + 3, Y: r.y + 2, Button: tea.MouseLeft})
	assert.Equal(t, pTerms, h.m.focus)
	assert.Equal(t, 1, h.m.lists[pTerms].cursor)
	h.send(tea.MouseWheelMsg{X: r.x + 3, Y: r.y + 2, Button: tea.MouseWheelDown})
	assert.Equal(t, 2, h.m.lists[pTerms].cursor)
}

func TestNoColorAndGlyphSettings(t *testing.T) {
	env := map[string]string{"NO_COLOR": "1", "LANG": "C"}
	m := New(Options{Theme: ThemeDark, Glyphs: GlyphsAuto, Getenv: func(k string) string { return env[k] }})
	assert.True(t, m.st.r.mono, "NO_COLOR is mono")
	assert.True(t, m.g.ascii, "a C locale gets ASCII glyphs")

	assert.False(t, UseASCII(GlyphsAuto, func(k string) string { return map[string]string{"LANG": "en_US.UTF-8"}[k] }))
	assert.True(t, UseASCII(GlyphsAuto, func(k string) string { return map[string]string{"LANG": "en_US.UTF-8", "TERM": "linux"}[k] }))
	assert.False(t, UseASCII(GlyphsUnicode, func(string) string { return "" }))
	assert.True(t, UseASCII(GlyphsASCII, func(string) string { return "" }))

	m = New(Options{Theme: ThemeAuto, Getenv: func(string) string { return "" }})
	assert.Equal(t, ThemeDark, m.st.r.name, "auto is dark until the terminal answers")
	m.Update(tea.BackgroundColorMsg{Color: lightBG{}})
	assert.Equal(t, ThemeLight, m.st.r.name)
}

type lightBG struct{}

func (lightBG) RGBA() (r, g, b, a uint32) { return 0xffff, 0xffff, 0xffff, 0xffff }

// Guardrail warnings from validate show on the object, in the header
// counts and as the Language panel's forbidden-synonym marker.
func TestGuardrailsShowOnTheObject(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("2", "n")
	h.typ("Basket") // the glossary forbids it for Order
	h.press("enter", "right", "enter", "tab", "enter")
	_, o := h.m.selObject()
	require.NotNil(t, o)
	require.Equal(t, "Basket", o.Name)
	assert.Positive(t, h.m.snap.warnings, "the header counts the warning")
	h.send(toastMsg{seq: h.m.toastSeq})
	f := h.frame()
	assert.Contains(t, f, "⚠ forbidden synonym", "the Language panel marks the term")
	assert.Contains(t, f, "press r to rename it", "the object's strip offers the fix")
}

// A seeded random walk of keys, clicks, pastes and resizes never panics
// and always draws a full frame.
func TestRandomInputNeverCrashes(t *testing.T) {
	keys := []string{"j", "k", "<", ">", "tab", "shift+tab", "1", "2", "3", "4", "enter", "esc", "l", "h",
		"[", "]", "{", "}", "g", "d", "s", "/", "a", "x", "backspace", "space", "+", "@", "!", "?",
		"e", "n", "r", "m", "L", ".", "y", "u", "up", "down", "left", "right", "R",
		":", "ctrl+p", "w", "c", "t", "J", "K", "X", "ctrl+r", "f", "H", "o", "i", "F", "I", "T"}
	sizes := [][2]int{{120, 36}, {80, 24}, {70, 20}, {30, 8}, {200, 60}, {100, 30}, {40, 12}}
	for seed := range uint64(8) {
		project := "checkout"
		if seed%4 == 3 {
			project = "" // the Projects landing and an empty model
		}
		t.Run("seed"+strconv.FormatUint(seed, 10), func(t *testing.T) {
			h := newHarness(t, project, 120, 36)
			r := rand.New(rand.NewPCG(seed, 99))
			for step := range 400 {
				switch n := r.IntN(20); {
				case n == 0:
					s := sizes[r.IntN(len(sizes))]
					h.send(tea.WindowSizeMsg{Width: s[0], Height: s[1]})
				case n == 1:
					h.send(tea.MouseClickMsg{X: r.IntN(h.m.w), Y: r.IntN(h.m.h), Button: tea.MouseLeft})
				case n == 2:
					h.send(tea.MouseWheelMsg{X: r.IntN(h.m.w), Y: r.IntN(h.m.h), Button: tea.MouseWheelDown})
				case n == 3:
					h.send(tea.PasteMsg{Content: "pasted text"})
				default:
					k := keys[r.IntN(len(keys))]
					if k == "q" {
						continue
					}
					h.press(k)
				}
				if h.m.confirm != nil && r.IntN(2) == 0 {
					h.press("esc") // keep the walk from deleting everything
				}
				require.NotPanics(t, func() { h.frame() }, "step %d", step)
			}
		})
	}
}

// Opened on another directory, the log's commands carry --project.
func TestLogCarriesTheProjectFlag(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36, func(o *Options) { o.ProjectFlag = "../shop" })
	orderFields(h)
	h.press(">", ".")
	assert.Equal(t, "domainforge object field edit Ordering.Order.placedAt --custom --project ../shop", h.lastLog())
}

// Picker fields refuse to submit nothing.
func TestPickerNeedsAChoice(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("m")
	h.typ("zzz") // matches no context
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "pick one")
	assert.Empty(t, h.m.log)
}

// Keys typed while $EDITOR has a file open (the Source tab's E) wait for
// the reload of what the editor wrote, not only for the editor: replayed
// before it, they would act on the snapshot from before the edit
// (docs/specs/SessionSwitch.tla's editor, V1 review).
func TestEditorFileHoldsInputUntilItsReload(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("[", "[") // Fields -> Overview -> Source
	require.Equal(t, "Source", h.m.curTabName())
	h.hold()
	h.press("E") // the editor runs once its command does: held
	h.press("j")
	require.Len(t, h.m.keybuf, 1, "held behind the editor")
	// The editor returns; what follows it (the reload) stays held.
	queue, held, later := h.held, []tea.Cmd(nil), []tea.Msg(nil)
	h.held = nil
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case editorMsg:
			_, next := h.m.Update(msg)
			held = append(held, next)
		default:
			later = append(later, msg)
		}
	}
	assert.Len(t, h.m.keybuf, 1, "still held: the reload of the file has not landed")
	assert.True(t, h.m.gated())
	h.held = held
	h.release()
	for _, msg := range later {
		h.send(msg)
	}
	assert.Empty(t, h.m.keybuf, "replayed once the snapshot landed")
	assert.False(t, h.m.gated())
}

// An editor's result from a session since closed only cleans up (its
// temporary file); its callback never runs on the new one.
func TestEditorResultOfAnOldSessionOnlyCleansUp(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	cleaned := false
	h.send(editorMsg{epoch: h.m.epoch + 1, cleanup: func() { cleaned = true }, then: func(*Model) tea.Cmd {
		t.Fatal("the old session's callback ran")
		return nil
	}})
	assert.True(t, cleaned)
	assert.False(t, h.m.editLoad)
}

// GlyphsAuto is tui.glyphs's default: UseASCII reads the environment.
const GlyphsAuto = "auto"
