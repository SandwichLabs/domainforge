//go:build browser

package playground

// The shared problems list (problems.js): ! opens the same list from every
// workspace, with the current dry run's gen.* findings in it as the TUI's
// problemItems has them; a row's jump and quick fix land in Domain (esc
// goes back where the list was opened), a gen.* row opens Generate's Lint.
// And the workspace registry's start-up focus for each workspace.

import (
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hasRow reports whether the open problems list has a row with code whose
// text contains sub.
func (b tab) hasRow(code, sub string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`[...document.querySelectorAll("dialog[open] li[data-code='%s'] button")].some((x) => x.textContent.includes(%q))`, code, sub))
}

// bang presses ! outside any field and waits for the problems list.
func (b tab) bang() {
	b.t.Helper()
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	b.keys("!")
	b.dialog("Problems")
}

func TestBrowser_ProblemsFromEveryWorkspace(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("pr-shared", fixDoc)
	one.generateWS()
	require.Contains(t, one.gen().Lint, "gen.blocked", "the model's errors block the run")

	// From Schema: validate's problems and the run's gen findings.
	one.schemaWS()
	one.bang()
	assert.True(t, one.hasRow("gen.blocked", ""), "the run's gen.* finding")
	assert.True(t, one.hasRow("model.schema_unknown", "schema:notATerm"), "validate's problem")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] .fields > p.muted").textContent`), "the dry run")
	// A row's jump lands in Domain, on the element; esc goes back to Schema.
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.keys(kb.Enter)
	one.closed()
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	assert.Equal(t, "Shop.Order.total", one.state().Ref)
	for i := 0; i < 3 && eval[string](one, `dfPage.workspace`) != "schema"; i++ {
		one.keys(kb.Escape)
	}
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`), "esc goes back to Schema")

	// From Schema, enter on a gen.* row opens Generate's Lint at it.
	one.bang()
	one.fixRow("gen.blocked", "")
	one.keys(kb.Enter)
	one.closed()
	poll[bool](one, `dfPage.workspace === "generate"`, wait)
	one.genSettled()
	st := one.gen()
	assert.Equal(t, "Lint", st.Tab)
	assert.Equal(t, "main", st.Focus)

	// From Generate: the same list, and a quick fix still works there: one
	// write in Domain, the line the CLI prints, the native CLI's bytes.
	before := one.files()
	n := one.actions()
	one.gkeys("!")
	one.dialog("Problems")
	assert.True(t, one.hasRow("gen.blocked", ""))
	one.fix("model.schema_unknown", "schema:notATerm")
	assert.False(t, one.dialogOpen(), "the list closes")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	argv := []string{"object", "field", "edit", "Shop.Order.total", "--custom"}
	assert.Equal(t, n+1, one.actions(), "one write")
	assert.Equal(t, expectLine(argv), one.lastLine())
	assert.Contains(t, one.state().Toast, "Shop.Order.total is custom")
	assert.Equal(t, s.replay(t, before, argv...), one.files(), "the native CLI writes the same bytes")
	// The run shown is not the current snapshot's now: no gen findings
	// (! never starts a dry run).
	one.bang()
	assert.False(t, one.hasRow("gen.blocked", ""), "a stale run's findings are left out")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	for i := 0; i < 3 && eval[string](one, `dfPage.workspace`) != "generate"; i++ {
		one.keys(kb.Escape)
	}
	assert.Equal(t, "generate", eval[string](one, `dfPage.workspace`), "esc goes back to Generate")

	// Generate shown again runs it, and its findings are back.
	one.genSettled()
	one.gkeys("!")
	one.dialog("Problems")
	assert.True(t, one.hasRow("gen.blocked", ""))
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// From the Log too.
	one.keys("g", "l")
	require.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	one.bang()
	assert.True(t, one.hasRow("ddd.entity_without_aggregate", ""), "validate's problems")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// The palettes list it in every workspace.
	for _, ws := range []func(){one.schemaWS, one.generateWS} {
		ws()
		eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
		one.keys(":")
		one.dialog("Command palette")
		assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] #palette-list").textContent`), "Problems")
		one.do(chromedp.KeyEvent(kb.Escape))
		one.closed()
	}
}

// The registry's start-up focus: a reload restores the workspace and puts
// the focus where its keys act (Domain's first list, Schema's query with
// no query yet, Generate's panel, Rules' first list), the bar on the Log.
func TestBrowser_StartupFocusEachWorkspace(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("startup-each")
	cases := []struct {
		ws, want string
		show     func(tab)
	}{
		{"domain", `document.activeElement.id === "l-contexts"`, tab.domain},
		{"schema", `document.activeElement.id === "q"`, tab.schemaWS},
		{"generate", `!!document.activeElement && document.activeElement.closest("#ws-generate") !== null`, tab.generateWS},
		{"rules", `document.activeElement.id === "l-rsets"`, tab.rules},
		{"command", `document.activeElement.id === "cmd"`, func(b tab) { b.keys("g", "l") }},
	}
	for _, c := range cases {
		t.Run(c.ws, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			c.show(one)
			require.Equal(t, c.ws, eval[string](one, `dfPage.workspace`))
			one.do(chromedp.Reload())
			one.ready()
			poll[bool](one, fmt.Sprintf(`dfPage.project === "startup-each" && dfPage.workspace === %q && dfPage.busy === 0 && !dfPage.switching`, c.ws), wait)
			poll[bool](one, c.want, wait)
		})
	}
}

// The Log is under the busy rule too: while busy (a ping's reload held),
// its keys (! and :) and a g prefix are ignored and counted in its own
// line, a click on the header's counts opens nothing, and a jump from a
// list opened before is ignored with the list kept open. Once idle they
// work. A row that names no element says so in the list, which stays open
// (the Log has no toast of its own to show it).
func TestBrowser_LogBusyAndProblems(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("log-busy", fixDoc)
	one.keys("g", "l")
	require.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	blur := func() {
		eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	}
	busy := func() {
		t.Helper()
		one.hold()
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
		poll[bool](one, `dfPage.session.S.hold > 0`, wait)
	}
	idle := func() {
		t.Helper()
		one.release()
		one.idle()
		poll[bool](one, `document.getElementById("log-toast").textContent === ""`, wait)
	}

	blur()
	busy()
	one.press("!")
	one.press(":")
	one.press("g", "d")
	one.rawClick(`#errors`)
	assert.False(t, one.dialogOpen(), "nothing opened while busy")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	assert.GreaterOrEqual(t, eval[int](one, `dfPage.session.ignored`), 4)
	assert.Contains(t, eval[string](one, `document.getElementById("log-toast").textContent`), "Busy — input ignored")
	idle()
	blur()
	one.bang()

	// A jump while busy: ignored, counted in the list, the list stays.
	busy()
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.press(kb.Enter)
	assert.True(t, one.dialogOpen(), "the list stays")
	assert.Contains(t, eval[string](one, `document.getElementById("problems-note").textContent`), "Busy — input ignored")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	idle()
	one.fixRow("model.schema_unknown", "schema:notATerm")
	one.keys(kb.Enter)
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	assert.Equal(t, "Shop.Order.total", one.state().Ref)

	// A row that names no element: said in the list, which stays open.
	one.keys("g", "l")
	eval[bool](one, `(() => { dfPage.session.S.lastFailed = [{severity: "error", code: "test.nowhere", message: "nowhere at all"}]; return true })()`)
	blur()
	one.bang()
	one.fixRow("test.nowhere", "nowhere at all")
	one.keys(kb.Enter)
	assert.True(t, one.dialogOpen(), "the list stays")
	assert.Contains(t, eval[string](one, `document.getElementById("problems-note").textContent`), "names no element")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}
