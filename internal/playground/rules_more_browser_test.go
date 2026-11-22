//go:build browser

package playground

// More of the Rules workspace: [2] agrees with rule list, a rule saved with
// a type error and fixed through the editor, a named case edited, a write
// whose cursor lands on what it made through an active filter, the caps on
// a case (payload size, all-digit names in core too), and the main pane's
// keys while busy.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [2]'s rows, every context's set in turn, are rule list's rules in its
// order with its enforcement and severity (the TUI's
// TestRules_RowsAgreeWithRuleList).
func TestBrowser_RulesAgreeWithRuleList(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-list")
	one.rules()
	var list struct {
		Data struct {
			Rules []struct {
				ID          string `json:"id"`
				Enforcement string `json:"enforcement"`
				Severity    string `json:"severity"`
			} `json:"rules"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `dfPage.send("run", {argv: ["rule", "list", "--json"]}).then(r => r.stdout)`)), &list))
	var want, got []string
	for _, r := range list.Data.Rules {
		want = append(want, r.ID+" "+r.Enforcement+" "+r.Severity)
	}
	require.NotEmpty(t, want)
	for _, set := range one.rw().Sets {
		if strings.Contains(set, ".") {
			continue // an object's set repeats its context's entries
		}
		one.toSet(set)
		got = append(got, eval[[]string](one, `[...document.querySelectorAll("#l-rrules .row[data-ref]")].map(e => e.dataset.ref + " " + e.dataset.enf + " " + e.dataset.sev)`)...)
	}
	assert.Equal(t, want, got)
}

func TestBrowser_RulesTypeErrorFixAndCaseEdit(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-fix")
	one.rules()
	one.toSet("Ordering.Order")

	// A filter on [2] that the new rule does not match: the cursor still
	// lands on the rule the write made (the filter is cleared).
	one.rkeys("2", "/")
	one.do(chromedp.KeyEvent("R-002"))
	one.rsettled()
	one.do(chromedp.KeyEvent(kb.Enter))
	one.rsettled()
	require.Equal(t, []string{"R-002"}, one.rw().Rules)
	one.rkeys("n")
	one.dialog("New rule")
	one.setField("object", "Ordering.Order")
	one.typeIn("expression", "nope > 1", false)
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "✖")
	one.submitted() // a type error is a semantic error: the write goes ahead
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "add", "Ordering.Order", "--expression", "nope > 1"}), one.lastLine())
	st := one.rw()
	assert.Equal(t, "R-003", st.Rule, "on the new rule, through the filter")
	assert.Empty(t, st.Filter["rules"])
	assert.Contains(t, eval[string](one, `document.querySelector("#l-rrules [data-ref='R-003']").textContent`), "✖")

	// [3] lists the type error; moving onto it selects its rule.
	one.rkeys("1")
	one.toSet("Ordering.OrderLine")
	one.rkeys("3")
	st = one.rw()
	require.NotEmpty(t, st.Probs)
	assert.True(t, strings.HasPrefix(st.Probs[st.Prob], "rule.type_error"), "%q", st.Probs)
	assert.Equal(t, "R-003", st.Rule, "[3] selects its problem's rule")

	// e fixes it: the editor checks the saved expression at once.
	one.rkeys("2", "e")
	one.dialog("Edit rule R-003 of Ordering.Order")
	one.exprSettled()
	assert.Contains(t, one.exprs()[0].Result, "✖", "checked at once")
	one.typeIn("expression", "size(lines) > 0", true)
	one.exprSettled()
	assert.Equal(t, "✓ type-checks", one.exprs()[0].Result)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "edit", "R-003", "--expression", "size(lines) > 0"}), one.lastLine())
	for _, p := range one.rw().Probs {
		assert.False(t, strings.HasPrefix(p, "rule.type_error"), "fixed: %q", p)
	}

	// A filter that still shows the rule a write lands on stays.
	one.rkeys("2", "/")
	one.do(chromedp.KeyEvent("R-00"))
	one.rsettled()
	one.do(chromedp.KeyEvent(kb.Enter))
	one.rsettled()
	one.toRule("R-003")
	one.rkeys("e")
	one.dialog("Edit rule R-003 of Ordering.Order")
	one.typeIn("message", "Some lines", true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, "R-003", one.rw().Rule)
	assert.Equal(t, "R-00", one.rw().Filter["rules"], "kept: it hides nothing the write made")
	one.rkeys("2", "/")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.rsettled()

	// A sample the rule does not catch is offered unticked, saying why
	// (R-002 reads lines and total, so the invalid sample passes); only
	// the ticked one is written.
	one.toRule("R-002")
	one.rkeys("S")
	st = one.rw()
	require.NotNil(t, st.Scaf)
	require.True(t, st.Scaf.OK)
	require.Equal(t, "pass", st.Scaf.Invalid, "%+v", st.Scaf)
	one.rkeys("a")
	one.dialog("Scaffolded cases of R-002")
	assert.True(t, eval[bool](one, `document.querySelector("dialog[open] [name=add0]").checked`))
	assert.False(t, eval[bool](one, `document.querySelector("dialog[open] [name=add1]").checked`), "not ticked")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "(the rule does not catch this)")
	was := len(one.cases("R-002"))
	one.submitted()
	one.rsettled()
	assert.True(t, strings.HasPrefix(one.lastLine(), "domainforge rule case add R-002 --case "), one.lastLine())
	assert.Equal(t, 1, strings.Count(one.lastLine(), "--case"), "only the ticked one")
	assert.Len(t, one.cases("R-002"), was+1)

	// enter on a named case edits it, sending only what changed.
	one.toRule("R-001")
	one.rTab("Tests")
	one.toCase(1)
	one.rkeys(kb.Enter)
	one.dialog("Edit case total too low of R-001")
	one.typeIn("name", "too low", true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "edit", "R-001", "total too low", "--name", "too low"}), one.lastLine())
	assert.Equal(t, []string{"lines add up", "too low"}, one.cases("R-001"))
	assert.Equal(t, "too low", one.rw().CaseKey, "the cursor stays on the case")

	// A payload over 64 KiB is refused in the form; nothing is sent.
	n := one.actions()
	one.rkeys("c")
	one.dialog("New test case of R-001")
	one.setField("payload", `{"note": "`+strings.Repeat("x", 70<<10)+`"}`)
	one.submit()
	assert.Contains(t, one.formError(), "at most 65536")
	one.escForm()
	assert.Equal(t, n, one.actions())

	// Core refuses an all-digit name too (the form is not the only guard).
	files := one.files()
	res := eval[map[string]any](one, `dfPage.send("run", {argv: ["--json", "rule", "case", "add", "R-001", "--payload", "{}", "--expect", "pass", "--name", " 7 "]})`)
	assert.NotEqual(t, float64(0), res["exit"])
	assert.Contains(t, res["stdout"], "a number names a case by its position")
	assert.Equal(t, files, one.files(), "nothing written")

	// Every write replays natively to the same export.
	lines := one.writeLines()
	require.Len(t, lines, 5, "%q", lines)
	want := replayNative(t, s, "rw-fix", lines)
	got := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, got))
}

// The main pane's verbs while busy (a reload held): enter and d on a case,
// d on a link, enter on an Output line are ignored and counted; nothing
// opens, nothing is written, the cursors stay.
func TestBrowser_RulesBusyMainPane(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-busy-main")
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	for _, c := range []struct {
		tab  string
		keys []string
	}{
		{"Tests", []string{kb.Enter, "e", "d", "c", "j"}},
		{"Links", []string{"d", kb.Enter, "j"}},
		{"Output", []string{kb.Enter, "j"}},
	} {
		t.Run(c.tab, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			one.rTab(c.tab)
			if c.tab == "Output" {
				require.Greater(t, one.rw().Out, 0)
			}
			before, logged, was := one.actions(), one.entries(), one.rw()
			one.hold()
			eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
			poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
			one.press(c.keys...)
			st := one.rw()
			assert.Greater(t, st.Ignored, 0)
			assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
			assert.False(t, one.dialogOpen(), "nothing opened")
			one.release()
			one.rsettled()
			st = one.rw()
			assert.Equal(t, before, one.actions(), "no write")
			assert.Equal(t, logged, one.entries(), "no read")
			assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))
			assert.Equal(t, c.tab, st.Tab)
			assert.Equal(t, "main", st.Focus)
			assert.Equal(t, was.CaseCur, st.CaseCur)
			assert.Equal(t, was.LinkCur, st.LinkCur)
			assert.Equal(t, was.OutRow, st.OutRow)
		})
	}
}
