//go:build browser

package playground

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
)

// The output workspace is Log (g l); ; focuses the command bar from every
// workspace without typing itself; : is the palette everywhere, Log's
// included; each palette's "Focus the command bar" shows the key.
func TestBrowser_LogTabAndBarKey(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("log-bar")
	assert.Equal(t, "Log g l", eval[string](one, `document.getElementById("ws-tab-command").textContent`))

	bar := func(where string) {
		t.Helper()
		eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
		one.keys(";")
		assert.Equal(t, "cmd", eval[string](one, `document.activeElement.id`), where)
		assert.Equal(t, "", eval[string](one, `document.getElementById("cmd").value`), where+": the key does not type")
		eval[bool](one, `(() => { document.activeElement.blur(); return true })()`)
	}
	bar("domain")
	// The old key says where the workspace went.
	one.keys("g", "c")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Contains(t, one.state().Toast, "g l")
	one.schemaWS()
	bar("schema")
	one.generateWS()
	bar("generate")
	one.keys("g", "l")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	bar("log")

	// : on Log is its palette (it used to focus the bar).
	one.keys(":")
	one.dialog("Command palette")
	assert.Contains(t, eval[string](one, `document.getElementById("palette-list").textContent`), "Focus the command bar;")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	assert.NotEqual(t, "cmd", eval[string](one, `document.activeElement.id`))

	for _, ws := range []func(){one.domain, one.schemaWS, one.generateWS} {
		poll[bool](one, `!document.querySelector("dialog.form")`, wait)
		ws()
		eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
		one.keys(":")
		one.dialog("Command palette")
		list := eval[string](one, `document.querySelector("dialog[open] #palette-list").textContent`)
		assert.Contains(t, list, "Focus the command bar;")
		assert.Contains(t, list, "Log workspace (command output)g l")
		one.do(chromedp.KeyEvent(kb.Escape))
		one.closed()
	}
}

// A reload that restores Generate focuses Generate, not the command bar.
func TestBrowser_StartupFocusGenerate(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("startup")
	one.generateWS()
	one.do(chromedp.Reload())
	one.ready()
	poll[bool](one, `dfPage.project === "startup" && dfPage.workspace === "generate" && dfPage.busy === 0 && !dfPage.switching`, wait)
	poll[bool](one, `!!document.activeElement && document.activeElement.closest("#ws-generate") !== null`, wait)
	assert.NotEqual(t, "cmd", eval[string](one, `document.activeElement.id`))
}
