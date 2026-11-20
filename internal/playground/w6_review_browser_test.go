//go:build browser

package playground

// W6 review: a fix that changed since its row was drawn is refused, the
// list's refusals are visible in it, trailing newlines in a rule's
// expression, locate's kinds on a project without identities, the
// side-by-side toggle's focus, aria and cursor, long lines, and the
// toggles' CLI forms.

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (b tab) note() string {
	return eval[string](b, `(() => { const n = document.querySelector("dialog[open] #problems-note"); return n && n.offsetParent ? n.textContent : "" })()`)
}

// A row's fix is the one it showed: when another tab's change makes .
// mean something else (the edit form became a write, the write's target
// moved to another context), it is refused, saying so in the list.
func TestBrowser_QuickFixChangedSinceShown(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-changed", fixDoc)

	// A: Item's fix is the edit form (two aggregates); Basket goes, so it
	// would be a write.
	one.problems()
	require.Contains(t, one.rowFix("ddd.entity_without_aggregate", "the entity Item"), "edit form")
	one.behind("object", "rm", "Shop.Basket", "--yes")
	one.ping()
	files, n := one.files(), one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Item")
	assert.Contains(t, one.note(), "The fix changed since it was shown")
	assert.Contains(t, one.note(), "press ! to see it again")
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Equal(t, files, one.files())
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("dialog[open]").length`), "no form instead")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// B: Line's fix is "--aggregate Invoice"; Line moves to Shop, whose
	// only aggregate is Order now.
	one.problems()
	require.Contains(t, one.rowFix("ddd.entity_without_aggregate", "the entity Line"), "to Invoice")
	one.behind("object", "mv", "Billing.Line", "Shop")
	one.ping()
	n = one.actions()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.note(), "The fix changed since it was shown")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// The palette's entries the same.
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys(":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Quick fix: the entity Item"))
	poll[bool](one, `[...document.querySelectorAll("dialog[open] [role=option]")].some((o) => o.textContent.includes("--aggregate Order"))`, wait)
	one.behind("object", "add", "Shop.Basket", "--kind", "aggregate")
	one.ping()
	n = one.actions()
	one.do(chromedp.KeyEvent(kb.Enter))
	one.idle()
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Contains(t, one.state().Toast, "The fix changed since it was shown")
}

// The list's refusals show in the list (its status line), not only in
// the toast behind the modal: gone, busy, read-only, no fix.
func TestBrowser_QuickFixRefusalsVisible(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-visible", fixDoc)
	one.problems()
	one.fix("req.unknown", "REQ-999")
	assert.Contains(t, one.note(), "No quick fix here")
	one.behind("object", "rm", "Billing.Line", "--yes")
	one.ping()
	one.fix("ddd.entity_without_aggregate", "the entity Line")
	assert.Contains(t, one.note(), "gone")
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press(".")
	assert.Contains(t, one.note(), "Busy — input ignored (1)")
	one.release()
	one.idle()
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "qf-visible" && !dfPage.writable`, wait)
	two.domain()
	two.problems()
	two.fix("model.schema_unknown", "schema:notATerm")
	assert.Contains(t, two.note(), "Read-only")
}

// A one-line expression with a trailing newline is prefilled without it;
// a multi-line one leaves the flag to fill and does not say enter runs it.
func TestBrowser_QuickFixExpressionNewlines(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-newlines", fixDoc)
	one.problems()
	one.fix("rule.type_error", "rule R-004")
	assert.Equal(t, "rule edit R-004 --expression 'self.zz == 1'", eval[string](one, `document.getElementById("cmd").value`))
	assert.Contains(t, one.state().Toast, "(enter runs it)")
	one.domain()
	one.problems()
	one.fix("rule.type_error", "rule R-005")
	assert.Equal(t, "rule edit R-005 --expression ", eval[string](one, `document.getElementById("cmd").value`))
	assert.NotContains(t, one.state().Toast, "(enter runs it)")
	assert.Contains(t, one.state().Toast, "fill in the expression")
}

var metaBlock = regexp.MustCompile(`(?m)^meta:.*\n(?:[ \t].*\n?)*`)

// Without identities (no meta: in the files), a fix finds its element by
// name, and only among the kinds it acts on: a context named like the
// object never wins (nor makes it ambiguous).
func TestBrowser_QuickFixLocateKinds(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("qf-kinds", fixDoc)
	ok(t, one.run("context add Basket"))
	for path, content := range one.files() {
		if stripped := metaBlock.ReplaceAllString(content, ""); stripped != content {
			one.plant("qf-kinds", path, []byte(stripped))
		}
	}
	one.ping()
	one.domain()
	require.NotContains(t, eval[string](one, `JSON.stringify(dfPage.session.S.snap.problems.filter((p) => p.code === "glossary.forbidden_synonym").map((p) => p.uri || ""))`), "#", "no fragments")
	one.problems()
	assert.Contains(t, one.rowFix("glossary.forbidden_synonym", "the object Basket"), "rename it")
	one.fixRow("glossary.forbidden_synonym", "the object Basket")
	one.do(chromedp.KeyEvent("."))
	one.dialog("Rename object Shop.Basket")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

// The toggle: aria-pressed is what is drawn, a disabled toggle points at
// the note saying why, a click keeps the focus on it; toggling from a
// removal row lands on the removed line; long lines carry their full text
// and the grid scrolls sideways.
func TestBrowser_GenerateSideBySideReview(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("side-review", sideDoc())
	ok(t, one.run("gen all --json"))
	long := strings.Repeat("a long description ", 30)
	for _, line := range []string{
		"object field rm Shop.Order.b --yes",
		"object field edit Shop.Order.g --type string",
		"object field edit Shop.Order.k --description '" + long + "'",
	} {
		ok(t, one.run(line))
	}
	one.generateWS()
	one.selectOutput("gen/schemas/Order.json")
	one.gkeys("3", "]", "s")
	st := one.side()
	require.True(t, st.SideOn)

	// The pair row of g's change (left removed, right added): s goes to
	// the removed line.
	pair := -1
	for i, r := range st.SideRows {
		if r.L != nil && r.R != nil && r.L.Kind == "-" {
			pair = i
			break
		}
	}
	require.GreaterOrEqual(t, pair, 0)
	one.gkeys("<")
	for one.side().Row < pair {
		one.gkeys("j")
	}
	one.gkeys("s")
	g := one.gen()
	assert.Equal(t, "-"+st.SideRows[pair].L.Text, g.Diff[g.Row], "the removed line, not the one added beside it")

	// A click on the toggle keeps the focus on it.
	one.click(`#g-side-toggle`)
	assert.True(t, one.side().SideOn)
	assert.Equal(t, "g-side-toggle", eval[string](one, `document.activeElement.id`))

	// Long lines: the full text as the cell's title; the grid scrolls.
	title := eval[string](one, `(() => { const c = [...document.querySelectorAll("#g-side td.txt")].find((x) => x.textContent.includes("a long description")); return c ? c.title : "" })()`)
	assert.Contains(t, title, strings.TrimSpace(long))
	assert.True(t, eval[bool](one, `(() => { const w = document.getElementById("g-side").parentElement; return w.scrollWidth > w.clientWidth })()`), "scrolls sideways")
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), eval[int](one, `document.documentElement.clientWidth`), "the page does not")

	// Narrow: aria-pressed false (unified is drawn), the toggle described
	// by the note; also when side by side was never chosen.
	one.do(chromedp.EmulateViewport(1000, 900))
	poll[bool](one, `!dfPage.generate.state.sideOn && !!document.getElementById("g-side-note")`, wait)
	assert.Equal(t, "false", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-pressed")`))
	assert.Equal(t, "g-side-note", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-describedby")`))
	one.do(chromedp.EmulateViewport(1360, 1000))
	poll[bool](one, `dfPage.generate.state.sideOn`, wait)
	one.gkeys("s")
	one.do(chromedp.EmulateViewport(1000, 900))
	poll[bool](one, `!!document.getElementById("g-side-note")`, wait)
	assert.Equal(t, "g-side-note", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-describedby")`))
	assert.Contains(t, eval[string](one, `document.getElementById("g-side-note").textContent`), "Side by side needs the workspace 1100 px wide")
}

// The toggles' CLI forms say the flag value they send.
func TestBrowser_FieldToggleCLIForms(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("toggle-cli", fixDoc)
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j", "j", "j")
	require.Equal(t, "basket", one.state().Field)
	title := func(id string) string { return eval[string](one, fmt.Sprintf(`document.getElementById(%q).title`, id)) }
	assert.Equal(t, "domainforge object field edit Shop.Order.basket --custom", title("tb-custom"))
	assert.Equal(t, "domainforge object field edit Shop.Order.basket --required", title("tb-required"))
	one.keys(".", " ")
	assert.Equal(t, "domainforge object field edit Shop.Order.basket --custom=false", title("tb-custom"))
	assert.Equal(t, "domainforge object field edit Shop.Order.basket --required=false", title("tb-required"))
	one.keys(".")
	assert.Equal(t, expectLine([]string{"object", "field", "edit", "Shop.Order.basket", "--custom=false"}), one.lastLine())
}
