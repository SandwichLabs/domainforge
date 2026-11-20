//go:build browser

package playground

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// domain switches to the Domain workspace and waits for its snapshot.
func (b tab) domain() {
	b.t.Helper()
	b.do(chromedp.Click(chromedp.ID("ws-tab-domain")))
	poll[bool](b, `dfPage.workspace === "domain" && dfPage.domain.state.gen > 0`, wait)
	b.idle()
}

// fill sets the open form's fields by name (checkboxes take "true" or
// "false") and submits it; it returns once the page is idle again.
func (b tab) fill(values map[string]string) {
	b.t.Helper()
	raw, err := json.Marshal(values)
	require.NoError(b.t, err)
	got := eval[string](b, `(() => {
		const d = document.querySelector("dialog[open]");
		if (!d) return "no dialog";
		const v = `+string(raw)+`;
		for (const [k, x] of Object.entries(v)) {
			const el = d.querySelector("[name='" + k + "']");
			if (!el) return "no field " + k;
			if (el.type === "checkbox") el.checked = x === "true"; else el.value = x;
		}
		d.querySelector("button[type=submit]").click();
		return "";
	})()`)
	require.Empty(b.t, got)
	b.idle()
}

// rows is a list's row names, in order.
func (b tab) rows(list string) []string {
	return eval[[]string](b, fmt.Sprintf(`[...document.querySelectorAll("#l-%s [role=option]")].map(e => e.dataset.name)`, list))
}

// exportJSON is an export envelope less every meta (identities differ
// between two runs that make the same model).
func exportJSON(t *testing.T, s string) string {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(s), &v))
	var strip func(any) any
	strip = func(x any) any {
		switch x := x.(type) {
		case map[string]any:
			delete(x, "meta")
			for k, c := range x {
				x[k] = strip(c)
			}
		case []any:
			for i, c := range x {
				x[i] = strip(c)
			}
		}
		return x
	}
	b, err := json.MarshalIndent(strip(v), "", "  ")
	require.NoError(t, err)
	return string(b)
}

// checkout makes the checkout example in a new project through the
// command bar, as W1's journey does, and opens the Domain workspace.
func (b tab) checkout(name string) {
	b.t.Helper()
	b.create(name)
	model, err := os.ReadFile(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(b.t, err)
	b.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), string(model)))
	ok(b.t, b.run("apply -f - --json"))
	b.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	b.domain()
}

// paletteLines are the CLI forms the open palette shows, whole.
func (b tab) paletteLines() []string {
	b.t.Helper()
	lines := eval[[]string](b, `[...document.querySelectorAll("dialog[open] #palette-list .cli")].map(e => e.title || e.textContent)`)
	require.NotEmpty(b.t, lines)
	return lines
}

// parseLine reads a palette's CLI form back as the command bar would; a
// line that is not a command (a note) is nil. No line shows an empty word.
func parseLine(t *testing.T, l string) []string {
	t.Helper()
	if !strings.HasPrefix(l, "domainforge ") {
		return nil
	}
	cmdPart, _, _ := strings.Cut(l, "; ") // "…; schema map … each"
	argv, err := cliform.Split(strings.TrimPrefix(cmdPart, "domainforge "))
	require.NoError(t, err, l)
	assert.NotContains(t, argv, "", "an empty word in %q", l)
	return argv
}
