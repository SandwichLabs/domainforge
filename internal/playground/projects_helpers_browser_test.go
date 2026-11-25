//go:build browser

package playground

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// pjState is dfPage.projectsWS.state.
type pjState struct {
	Focus    string   `json:"focus"`
	Last     string   `json:"last"`
	Sel      string   `json:"sel"`
	Example  string   `json:"example"`
	Tab      string   `json:"tab"`
	Projects []string `json:"projects"`
	Toast    string   `json:"toast"`
	Reads    int      `json:"reads"`
	Ignored  int      `json:"ignored"`
	Info     *struct {
		Files int  `json:"files"`
		Bytes int  `json:"bytes"`
		YAML  bool `json:"yaml"`
		Held  bool `json:"held"`
	} `json:"info"`
	Files   []string `json:"files"`
	Settled bool     `json:"settled"`
}

func (b tab) pj() pjState {
	b.t.Helper()
	var s pjState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.projectsWS.state)`)), &s))
	return s
}

// pjSettled waits until nothing is in flight and the workspace's reads
// have landed.
func (b tab) pjSettled() {
	b.t.Helper()
	b.idle()
	poll[bool](b, `dfPage.busy === 0 && dfPage.projectsWS.state.settled && !(dfPage.projectsWS.state.ignored > 0)`, wait)
}

// pkeys presses keys one by one, waiting for the workspace to settle after
// each.
func (b tab) pkeys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.pjSettled()
	}
}

// projectsWS switches to the Projects workspace with g p (pressed again
// when the page was busy and ignored it, a bounded few times).
func (b tab) projectsWS() {
	b.t.Helper()
	for try := 0; ; try++ {
		poll[bool](b, `dfPage.busy === 0 && !dfPage.switching`, wait)
		eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
		b.do(chromedp.KeyEvent("g"), chromedp.KeyEvent("p"))
		_, err := chromedp.Run(b.ctx, chromedp.Poll[bool](`dfPage.workspace === "projects"`, chromedp.WithPollingTimeout(2*time.Second), chromedp.WithPollingInterval(50*time.Millisecond)))
		if err == nil {
			break
		}
		if try == 3 {
			b.t.Fatalf("g p did not open Projects: workspace %q", eval[string](b, `dfPage.workspace`))
		}
	}
	b.pjSettled()
}

// pick clicks a project's row in [1] and waits for its reads.
func (b tab) pick(name string) {
	b.t.Helper()
	sel := fmt.Sprintf(`#l-projects li[data-project=%q]`, name)
	poll[bool](b, fmt.Sprintf(`!!document.querySelector(%q)`, sel), wait)
	b.click(sel)
	b.pjSettled()
	require.Equal(b.t, name, b.pj().Sel)
}

// pTab shows a main-pane tab by its label.
func (b tab) pTab(label string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#p-tabs [role=tab]:nth-child(%d)`, map[string]int{"Overview": 1, "Settings": 2, "Files": 3, "Imports": 4}[label]))
	b.pjSettled()
	require.Equal(b.t, label, b.pj().Tab)
}

func (b tab) pBody() string {
	return eval[string](b, `document.getElementById("p-body").textContent`)
}

// opfsList is the names in OPFS projects/.
func (b tab) opfsList() []string {
	b.t.Helper()
	return opfs[[]string](b, `const out = []; for await (const [n] of (await root.getDirectoryHandle("projects")).entries()) out.push(n); return out.sort();`)
}

// opfsRaw is every file of an OPFS project, as hex by path (bytes, not
// text): the source of a duplicate must not change.
func (b tab) opfsRaw(project string) map[string]string {
	b.t.Helper()
	raw := opfs[string](b, fmt.Sprintf(`const out = {};
		async function walk(d, p) {
			for await (const [n, h] of d.entries()) {
				const q = p ? p + "/" + n : n;
				if (h.kind === "directory") await walk(h, q);
				else out[q] = [...new Uint8Array(await (await h.getFile()).arrayBuffer())].map((x) => x.toString(16).padStart(2, "0")).join("");
			}
		}
		await walk(await (await root.getDirectoryHandle("projects")).getDirectoryHandle(%q), "");
		return JSON.stringify(out);`, project))
	var m map[string]string
	require.NoError(b.t, json.Unmarshal([]byte(raw), &m))
	return m
}
