//go:build browser

package playground

import (
	"encoding/json"
	"fmt"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// rulesState is dfPage.rules.state.
type rulesState struct {
	Focus   string            `json:"focus"`
	Last    string            `json:"last"`
	Tab     string            `json:"tab"`
	Set     string            `json:"set"`
	Sets    []string          `json:"sets"`
	Rule    string            `json:"rule"`
	Rules   []string          `json:"rules"`
	Kind    string            `json:"kind"`
	Probs   []string          `json:"probs"`
	Prob    int               `json:"prob"`
	CaseCur int               `json:"caseCur"`
	CaseKey string            `json:"caseKey"`
	LinkCur int               `json:"linkCur"`
	OutRow  int               `json:"outRow"`
	Filter  map[string]string `json:"filter"`
	Toast   string            `json:"toast"`
	Reads   int               `json:"reads"`
	Ignored int               `json:"ignored"`
	Stamp   string            `json:"stamp"`
	Run     *struct {
		Running bool     `json:"running"`
		Passed  int      `json:"passed"`
		Failed  int      `json:"failed"`
		Failure string   `json:"failure"`
		Issues  int      `json:"issues"`
		Results []string `json:"results"`
	} `json:"run"`
	Scaf *struct {
		Busy    bool   `json:"busy"`
		OK      bool   `json:"ok"`
		Valid   string `json:"valid"`
		Invalid string `json:"invalid"`
	} `json:"scaf"`
	Why     *whyState `json:"why"`
	Out     int       `json:"out"`
	Settled bool      `json:"settled"`
}

// whyState is x's trace as Rules shows it (rules.js's whyState): asked
// but not shown when it is not current for the rule on screen.
type whyState struct {
	Asked   bool     `json:"asked"`
	Shown   bool     `json:"shown"`
	Running bool     `json:"running"`
	Case    string   `json:"case"`
	Result  string   `json:"result"`
	Why     []string `json:"why"`
	Omitted string   `json:"omitted"`
	Nodes   int      `json:"nodes"`
	Decided int      `json:"decided"`
	Rows    int      `json:"rows"`
	Sel     string   `json:"sel"`
	Mark    string   `json:"mark"`
	Folded  int      `json:"folded"`
	All     bool     `json:"all"`
}

func (b tab) rw() rulesState {
	b.t.Helper()
	var s rulesState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.rules.state)`)), &s))
	return s
}

// rsettled waits until Rules' reads (tests, a proposal, Output, the
// expression lexer) have landed and the page is idle.
func (b tab) rsettled() {
	b.t.Helper()
	b.idle()
	poll[bool](b, `dfPage.rules.state.settled && dfPage.busy === 0`, wait)
}

// rkeys presses keys one by one, waiting for Rules to settle after each.
func (b tab) rkeys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.rsettled()
	}
}

// rules switches to the Rules workspace by its g prefix and waits.
func (b tab) rules() {
	b.t.Helper()
	b.do(chromedp.KeyEvent("g"), chromedp.KeyEvent("r"))
	poll[bool](b, `dfPage.workspace === "rules"`, wait)
	b.rsettled()
}

// toSet selects the rule set ref in [1] by clicking its row.
func (b tab) toSet(ref string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#l-rsets [data-ref=%q]`, ref))
	b.rsettled()
	require.Equal(b.t, ref, b.rw().Set)
}

// toRule moves [2]'s cursor to the entry ref by j/k (focusing [2]).
func (b tab) toRule(ref string) {
	b.t.Helper()
	b.rkeys("2")
	for range 400 {
		st := b.rw()
		if st.Rule == ref {
			return
		}
		want, at := -1, -1
		for i, r := range st.Rules {
			if r == ref {
				want = i
			}
			if r == st.Rule {
				at = i
			}
		}
		require.GreaterOrEqual(b.t, want, 0, "no rule %q in %q", ref, st.Rules)
		if at < want {
			b.rkeys("j")
		} else {
			b.rkeys("k")
		}
	}
	b.t.Fatalf("never reached %q", ref)
}

// rTab shows the main pane's tab label (focusing the main pane).
func (b tab) rTab(label string) {
	b.t.Helper()
	for range 5 {
		if b.rw().Tab == label {
			break
		}
		b.rkeys("]")
	}
	require.Equal(b.t, label, b.rw().Tab)
	b.rkeys("l")
	require.Equal(b.t, "main", b.rw().Focus)
}

// toCase moves the Tests cursor to row i.
func (b tab) toCase(i int) {
	b.t.Helper()
	for range 200 {
		st := b.rw()
		if st.CaseCur == i {
			return
		}
		if st.CaseCur < i {
			b.rkeys("j")
		} else {
			b.rkeys("k")
		}
	}
	b.t.Fatalf("never reached case %d", i)
}

// rBody is the main pane's text.
func (b tab) rBody() string { return eval[string](b, `document.getElementById("r-body").textContent`) }

// cases is the rule's cases, by name (an unnamed one as #n), from the
// snapshot.
func (b tab) cases(id string) []string {
	return eval[[]string](b, fmt.Sprintf(`(() => {
		for (const c of dfPage.session.doc().contexts) for (const o of c.objects || []) for (const r of o.rules || []) if (r.id === %q) return (r.tests || []).map((t, i) => t.name || "#" + (i + 1));
		return null;
	})()`, id))
}
