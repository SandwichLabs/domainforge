//go:build browser

package playground

import (
	"encoding/json"
	"fmt"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

// lcState is the Lifecycle part of dfPage.domain.state.
type lcState struct {
	Lc     string   `json:"lc"`
	LcRow  int      `json:"lcRow"`
	LcRows []string `json:"lcRows"`
	Recent []string `json:"recent"`
}

func (b tab) lc() lcState {
	b.t.Helper()
	var s lcState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.domain.state)`)), &s))
	return s
}

// exprState is one open expression field's check (expr.js).
type exprState struct {
	Text        string   `json:"text"`
	Seq         int      `json:"seq"`
	RanSeq      int      `json:"ranSeq"`
	Valid       bool     `json:"valid"`
	Runs        int      `json:"runs"`
	Result      string   `json:"result"`
	Completions []string `json:"completions"`
	Roles       string   `json:"roles"`
}

func (b tab) exprs() []exprState {
	b.t.Helper()
	var s []exprState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.domain.exprStates)`)), &s))
	return s
}

// exprSettled waits until every open expression field shows its check for
// what it holds, and the page is idle.
func (b tab) exprSettled() {
	b.t.Helper()
	poll[bool](b, `dfPage.domain.exprSettled && dfPage.busy === 0`, wait)
}

// typeIn types text into the open dialog's field name with real keys,
// replacing what it held when clear.
func (b tab) typeIn(name, text string, clear bool) {
	b.t.Helper()
	sel := fmt.Sprintf(`dialog[open] [name=%q]`, name)
	b.do(chromedp.Focus(chromedp.CSS(sel)))
	if clear {
		eval[bool](b, fmt.Sprintf(`(() => { const el = document.querySelector(%q); el.select(); return true })()`, sel))
		b.do(chromedp.KeyEvent(kb.Backspace))
	}
	if text != "" {
		b.do(chromedp.KeyEvent(text))
	}
}

// setField sets a select or checkbox of the open dialog without submitting.
func (b tab) setField(name, value string) {
	b.t.Helper()
	got := eval[string](b, fmt.Sprintf(`(() => {
		const el = document.querySelector("dialog[open] [name=%s]");
		if (!el) return "no field";
		if (el.type === "checkbox") el.checked = %q === "true"; else el.value = %q;
		el.dispatchEvent(new Event("change", {bubbles: true}));
		return "";
	})()`, name, value, value))
	require.Empty(b.t, got)
}

// submit presses the open dialog's submit button and waits for idle.
func (b tab) submit() {
	b.t.Helper()
	b.click(`dialog[open] button[type=submit]`)
}

// escForm presses Escape until the open dialog closes: the first may
// close an open picker or completion list (at most three).
func (b tab) escForm() {
	b.t.Helper()
	for range 3 {
		b.do(chromedp.KeyEvent(kb.Escape))
		b.idle()
		if !b.dialogOpen() {
			return
		}
	}
	b.closed()
}

// submitted submits the open dialog and waits for it to close (saying why
// when it stays open).
func (b tab) submitted() {
	b.t.Helper()
	b.submit()
	if b.dialogOpen() {
		b.t.Logf("the form stays open: %q (toast %q)", b.formError(), b.state().Toast)
	}
	b.closed()
}

func (b tab) formError() string {
	return eval[string](b, `(document.querySelector("dialog[open] [role=alert]") || {}).textContent || ""`)
}

func (b tab) bodyText() string {
	return eval[string](b, `document.getElementById("d-body").textContent`)
}

// lifecycleOf selects ctx.obj and focuses its Lifecycle tab.
func (b tab) lifecycleOf(ctx, obj string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#l-contexts [data-name=%q]`, ctx))
	b.click(fmt.Sprintf(`#l-objects [data-name=%q]`, obj))
	for range 6 {
		if b.state().Tab == "Lifecycle" {
			break
		}
		b.keys("]")
	}
	require.Equal(b.t, "Lifecycle", b.state().Tab)
	b.keys(kb.Enter)
	require.Equal(b.t, "main", b.state().Focus)
	require.Equal(b.t, "d-lc", eval[string](b, `document.activeElement.id`))
}

// lcTo moves the Lifecycle cursor to the row with key, by j/k.
func (b tab) lcTo(key string) {
	b.t.Helper()
	st := b.lc()
	want := -1
	for i, k := range st.LcRows {
		if k == key {
			want = i
		}
	}
	require.GreaterOrEqual(b.t, want, 0, "no row %s in %q", key, st.LcRows)
	for st.LcRow != want {
		if st.LcRow < want {
			b.keys("j")
		} else {
			b.keys("k")
		}
		st = b.lc()
	}
	require.Equal(b.t, key, st.Lc)
}

// expectLine is the line the CLI prints for argv (cliform.Line), so a test
// need not spell its quoting.
func expectLine(argv []string) string {
	return cliform.Line(argv)
}
