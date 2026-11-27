//go:build browser

package playground

// The Rules workspace's cases: the busy matrix, stale targets (a rule
// removed in another tab; an unnamed case renumbered behind the page), case
// names, the read-only tab, reads latest-wins and the keys that wait for
// them, Output and the round trips to Domain and Generate, the palette's
// CLI forms, hostile text, a phone and accessibility.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// entries is the number of Log entries (writes and reads).
func (b tab) entries() int { return eval[int](b, `document.querySelectorAll("#output .entry").length`) }

func rulesCauses() []cause {
	status := func(one tab, msg string) {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: Object.assign({type: "status"}, `+msg+`)}); return true })()`)
		poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	}
	cmd := func(line string) func(tab) {
		return func(one tab) {
			one.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
			poll[bool](one, `!!dfPage.running`, wait)
			one.rawClick(`#ws-tab-rules`)
			one.do(chromedp.Focus(chromedp.ID("l-rrules")))
		}
	}
	// linked: a Rules write (rule link through its form), so u has one to
	// undo.
	linked := func(one tab) {
		one.rkeys("L")
		one.dialog("Link R-001 to a requirement")
		title := eval[string](one, `dfPage.session.doc().requirements.find(q => q.id === "REQ-002").title`)
		one.pickIn("req", "REQ-002", "REQ-002  "+title)
		one.submitted()
		one.rsettled()
		one.do(chromedp.Focus(chromedp.ID("l-rrules")))
		one.rsettled()
	}
	return []cause{
		{name: "undo", writes: 1, prep: linked, start: func(one tab) {
			one.press("u")
			poll[bool](one, `dfPage.domain.state.writing`, wait)
		}},
		{name: "ping", start: func(one tab) { status(one, `{files: "changed"}`) }},
		{name: "lock", start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }},
		{name: "cmdwrite", start: cmd("term add Zed")},
		{name: "cmdread", start: cmd("validate")},
	}
}

func rulesTriggers() []trigger {
	return []trigger{
		{name: "new", counted: true, input: func(one tab) { one.press("n") }},
		{name: "edit", counted: true, input: func(one tab) { one.press("e") }},
		{name: "case", counted: true, input: func(one tab) { one.press("c") }},
		{name: "remove", counted: true, input: func(one tab) { one.press("d") }},
		{name: "test", counted: true, input: func(one tab) { one.press("t", "T") }},
		{name: "why", counted: true, input: func(one tab) { one.press("x") }},
		{name: "scaffold", counted: true, input: func(one tab) { one.press("S", "a") }},
		{name: "link", counted: true, input: func(one tab) { one.press("L") }},
		{name: "sources", counted: true, input: func(one tab) { one.press("w") }},
		{name: "open", counted: true, input: func(one tab) { one.press("o") }},
		{name: "fix", counted: true, input: func(one tab) { one.press(".") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", "k", "k", "3", "]") }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#l-rrules [data-ref="R-002"]`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("rb-new").disabled`), "write buttons are disabled")
			one.rawClick(`#rb-new`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Test all"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "l") }},
	}
}

// Every way input reaches Rules while it is busy for each reason is
// ignored, counted, and has no effect afterwards: no write, no read, no
// form, the cursor where it was.
func TestBrowser_RulesBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for _, c := range rulesCauses() {
		one := s.tab(t, nil)
		one.checkout("rw-busy-" + c.name)
		one.rules()
		one.toSet("Ordering.Order")
		for _, tr := range rulesTriggers() {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.toRule("R-001")
				if c.prep != nil {
					c.prep(one)
				}
				require.Equal(t, "R-001", one.rw().Rule)
				require.Equal(t, "rules", one.rw().Focus)
				before, logged, tabWas := one.actions(), one.entries(), one.rw().Tab
				one.hold()
				c.start(one)
				tr.input(one)
				st := one.rw()
				if tr.counted {
					assert.Greater(t, st.Ignored, 0)
					assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
				}
				assert.False(t, one.dialogOpen(), "nothing opened")
				one.release()
				one.rsettled()
				assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
				if c.name != "cmdwrite" && c.name != "cmdread" {
					assert.Equal(t, logged+c.writes, one.entries(), "no read either")
				}
				st = one.rw()
				assert.Equal(t, "R-001", st.Rule, "the cursor did not move")
				assert.Equal(t, "rules", st.Focus)
				assert.Equal(t, tabWas, st.Tab, "the tab did not change")
				assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))
				assert.Nil(t, st.Scaf, "no proposal")
				assert.Nil(t, st.Why, "no trace")
				assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
				one.rkeys("j")
				assert.Equal(t, "R-002", one.rw().Rule, "idle again: keys work")
			})
		}
	}
}

// caseDoc has a rule whose second case has no name while the first is
// named "2" (written by hand: the commands refuse such names), so the
// unnamed case's number names its sibling.
const caseDoc = `project:
  name: Cases
  namespace: com.example.cases
  schemaorg_version: "30.1"
contexts:
  - name: Shop
    objects:
      - name: Order
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: total, type: integer}
        rules:
          - id: R-001
            expression: "total > 0"
            tests:
              - {name: "2", expect: pass, payload: {total: 2}}
              - {expect: pass, payload: {total: 5}}
          - id: R-002
            expression: "total > 1"
            tests:
              - {name: twin, expect: pass, payload: {total: 2}}
              - {name: twin, expect: fail, payload: {total: 0}}
`

// Actions capture their target when invoked: a rule removed in another
// tab is refused at submit and confirm; an unnamed case renumbered behind
// the page is refused (page.changed_since_shown) and nothing is written;
// an unnamed case named by a sibling's number refuses e and d, and so do
// two cases sharing a name; a name that is a number is refused.
func TestBrowser_RulesStaleTargets(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-stale")
	one.rules()
	one.toSet("Ordering.Order")

	// The editor open, the rule removed behind it.
	one.toRule("R-002")
	one.rkeys("e")
	one.dialog("Edit rule R-002")
	one.behind("rm", "R-002", "--kind", "rule", "--yes")
	one.ping()
	n := one.actions()
	one.typeIn("message", "changed", true)
	one.submit()
	assert.Contains(t, one.formError(), "is gone")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.escForm()

	// The delete confirm open, the rule removed behind it.
	one.behind("rule", "add", "Ordering.Order", "--id", "R-009", "--expression", "size(lines) > 0")
	one.ping()
	one.toRule("R-009")
	one.rkeys("d")
	one.dialog("Delete rule R-009?")
	one.behind("rm", "R-009", "--kind", "rule", "--yes")
	one.ping()
	files := one.files()
	n = one.actions()
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Contains(t, one.rw().Toast, "is gone")
	assert.Equal(t, n, one.actions(), "nothing sent")
	assert.Equal(t, files, one.files())

	// Two unnamed cases; the first case removed behind the page (no
	// reload): d on the second unnamed one (number 4 when shown) is
	// refused, nothing written; after the reload d removes it.
	one.behind("rule", "case", "add", "R-001", "--payload", `{"total": {"amount": 1, "currency": "EUR"}, "lines": []}`, "--expect", "fail")
	one.behind("rule", "case", "add", "R-001", "--payload", `{"total": {"amount": 0, "currency": "EUR"}, "lines": []}`, "--expect", "pass")
	one.ping()
	one.toRule("R-001")
	require.Equal(t, []string{"lines add up", "total too low", "#3", "#4"}, one.cases("R-001"))
	one.rTab("Tests")
	one.toCase(3)
	one.behind("rule", "case", "rm", "R-001", "lines add up", "--yes")
	files, n = one.files(), one.actions()
	one.rkeys("d")
	assert.False(t, one.dialogOpen(), "the dry run was refused: no confirm")
	assert.Contains(t, one.rw().Toast, "changed since it was shown")
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Equal(t, n, one.actions())
	require.Equal(t, []string{"total too low", "#2", "#3"}, one.cases("R-001"), "the page reloaded")
	// The edit of an unnamed case is guarded the same way.
	one.toCase(2)
	one.rkeys(kb.Enter)
	one.dialog("Edit case 3 of R-001")
	one.behind("rule", "case", "rm", "R-001", "total too low", "--yes")
	one.setField("expect", "fail")
	one.submit()
	assert.Contains(t, one.formError(), "changed since this was shown")
	one.escForm()
	one.rsettled()
	require.Equal(t, []string{"#1", "#2"}, one.cases("R-001"), "the refusal reloaded the list")
	one.toCase(1)
	one.rkeys("d")
	one.dialog("Delete case 2 of R-001")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "rm", "R-001", "2", "--yes"}), one.lastLine())
	assert.Equal(t, []string{"#1"}, one.cases("R-001"))
	// A name that is a number is refused, adding or editing.
	one.toCase(0)
	one.rkeys("e")
	one.dialog("Edit case 1 of R-001")
	one.typeIn("name", " 12 ", true)
	one.submit()
	assert.Contains(t, one.formError(), "may not be a number")
	one.escForm()

	// An unnamed case whose number is a sibling's name: e and d refuse.
	two := s.tab(t, nil)
	two.applied("rw-names", caseDoc)
	two.rules()
	two.toSet("Shop.Order")
	two.rTab("Tests")
	two.toCase(1)
	n = two.actions()
	for _, k := range []string{"e", "d"} {
		two.rkeys(k)
		assert.False(t, two.dialogOpen(), k)
		assert.Contains(t, two.rw().Toast, `case 1 is named "2"`, k)
	}
	// Two cases with one name: the name names the first, so both refuse.
	two.toRule("R-002")
	two.rTab("Tests")
	two.toCase(1)
	for _, k := range []string{"e", "d"} {
		two.rkeys(k)
		assert.False(t, two.dialogOpen(), k)
		assert.Contains(t, two.rw().Toast, `2 cases are named "twin"`, k)
	}
	assert.Equal(t, n, two.actions())
}

// A second tab is read-only: every Rules write is refused at the gate and
// the toolbar's write buttons are disabled; tests, proposals and Output,
// reads, still run.
func TestBrowser_RulesReadOnly(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-ro")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "rw-ro" && !dfPage.writable`, wait)
	two.rules()
	two.toSet("Ordering.Order")
	two.toRule("R-001")
	files := two.files()
	assert.True(t, eval[bool](two, `[...document.querySelectorAll("#r-toolbar button")].filter(b => ["new", "edit", "case", "delete", "link"].includes(b.dataset.action)).every(b => b.disabled)`))
	for _, k := range []string{"n", "e", "c", "d", "L"} {
		two.rkeys(k)
		assert.False(t, two.dialogOpen(), k)
		assert.Contains(t, two.rw().Toast, "Read-only", k)
	}
	two.rkeys("t")
	require.NotNil(t, two.rw().Run, "tests run read-only")
	assert.Equal(t, 2, two.rw().Run.Passed)
	two.rkeys("S")
	require.NotNil(t, two.rw().Scaf)
	assert.True(t, two.rw().Scaf.OK, "a proposal runs read-only")
	two.rkeys("a")
	assert.False(t, two.dialogOpen())
	assert.Contains(t, two.rw().Toast, "Read-only")
	two.rTab("Output")
	assert.Greater(t, two.rw().Out, 0, "gen locate runs read-only")
	assert.Equal(t, files, two.files())
}

// Reads are latest-wins and never hold input: a newer t replaces the run
// in flight; a held proposal makes a ignored with a notice (no queue), and
// once it lands a opens the form; a write cancels a proposal in flight.
func TestBrowser_RulesReadsLatestWins(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-reads")
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")

	one.hold()
	one.press("t", "t")
	st := one.rw()
	require.NotNil(t, st.Run)
	assert.True(t, st.Run.Running)
	one.press("j")
	assert.Equal(t, "R-002", one.rw().Rule, "a read never holds input")
	one.release()
	one.rsettled()
	one.rkeys("k")
	require.NotNil(t, one.rw().Run)
	assert.False(t, one.rw().Run.Running)
	assert.Equal(t, 2, one.rw().Run.Passed, "the latest run installed")

	// a waits for the proposal: ignored with a notice while it is held.
	one.hold()
	one.press("S")
	poll[bool](one, `!!dfPage.rules.state.scaf && dfPage.rules.state.scaf.busy`, wait)
	one.press("a")
	assert.False(t, one.dialogOpen(), "no queue: nothing opens")
	assert.Contains(t, one.rw().Toast, "The proposal is updating")
	one.release()
	one.rsettled()
	require.True(t, one.rw().Scaf.OK)
	one.rkeys("a")
	one.dialog("Scaffolded cases of R-001")
	// Nothing ticked: nothing is sent.
	one.setField("add0", "false")
	one.setField("add1", "false")
	n := one.actions()
	one.submitted()
	assert.Equal(t, n, one.actions())
	assert.Contains(t, one.rw().Toast, "Nothing ticked")
	assert.Equal(t, []string{"lines add up", "total too low"}, one.cases("R-001"))

	// A proposal for an older snapshot is not shown (nor accepted).
	one.hold()
	one.press("S")
	poll[bool](one, `!!dfPage.rules.state.scaf`, wait)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "term add Zed"), chromedp.Click(chromedp.ID("run")))
	one.release()
	one.rsettled()
	one.rules()
	assert.Nil(t, one.rw().Scaf, "the project changed since it ran")
	one.rkeys("a")
	assert.False(t, one.dialogOpen())
	assert.Contains(t, one.rw().Toast, "S proposes test cases first")
}

// Output lists the generated lines (gen locate) and enter opens one in
// Generate's Preview; o opens the entry in Domain on the tab that edits it
// (Fields for a constraint, Lifecycle for a guard, the object for a rule),
// esc comes back; the palette's CLI forms read back as commands.
func TestBrowser_RulesOutputAndRoundTrips(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-nav")
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	one.rTab("Output")
	require.Greater(t, one.rw().Out, 0)
	assert.Contains(t, one.rBody(), "x-domainforge-rules entry")
	one.rkeys(kb.Enter)
	poll[bool](one, `dfPage.workspace === "generate"`, wait)
	one.genSettled()
	assert.Equal(t, "Preview", one.gen().Tab)
	one.keys(kb.Escape, kb.Escape)
	poll[bool](one, `dfPage.workspace === "rules"`, wait)

	// o on a rule: its object's Overview (Domain has no Rules tab here).
	one.rkeys("2", "o")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Overview", one.state().Tab)
	assert.Equal(t, "Ordering.Order", one.state().Ref)
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys(kb.Escape)
	assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))

	// o on a guard, a field's constraints and a rule.
	one.rkeys("2")
	one.toRule("Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	one.rkeys("o")
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Lifecycle", one.state().Tab)
	assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", one.lc().Lc)
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys(kb.Escape)
	assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`), "esc comes back")
	one.toSet("Ordering.OrderLine")
	one.toRule("Ordering.OrderLine.quantity")
	one.rTab("Expression")
	assert.Contains(t, one.rBody(), "min 1")
	one.rkeys("2", "e")
	assert.False(t, one.dialogOpen())
	assert.Contains(t, one.rw().Toast, "edited in Domain")
	one.rkeys("o")
	assert.Equal(t, "Fields", one.state().Tab)
	assert.Equal(t, "quantity", one.state().Field)
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys(kb.Escape)
	assert.Equal(t, "rules", eval[string](one, `dfPage.workspace`))

	// The palette: every CLI form parses.
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	one.keys(":")
	one.dialog("Command palette")
	for _, l := range one.paletteLines() {
		parseLine(t, l)
	}
	assert.Contains(t, one.paletteLines(), "domainforge rule report --rule R-001")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// / filters [2].
	one.rkeys("2", "/")
	one.do(chromedp.KeyEvent("R-002"))
	one.rsettled()
	assert.Equal(t, []string{"R-002"}, one.rw().Rules)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.rsettled()
	assert.Len(t, one.rw().Rules, 4, "R-001, R-002 and the two guards")
}

// Model text is shown as text: a rule's message and expression with
// markup and format characters reach the DOM escaped, never parsed.
func TestBrowser_RulesHostileText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-hostile")
	one.behind("rule", "add", "Ordering.Order", "--expression", `"<img src=x onerror=window.__pwned=1>`+"\u202e"+`" == "x"`, "--message", "<script>window.__pwned=1</script>")
	one.behind("rule", "case", "add", "R-003", "--payload", `{"__proto__": "<b>bold</b>"}`, "--expect", "fail", "--name", "<i>evil</i>")
	one.ping()
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-003")
	body := one.rBody()
	assert.Contains(t, body, `<img src=x onerror=window.__pwned=1>\u202e`)
	assert.Contains(t, body, "<script>window.__pwned=1</script>")
	assert.NotContains(t, body, "\u202e")
	one.rTab("Tests")
	assert.Contains(t, one.rBody(), "<i>evil</i>")
	assert.False(t, eval[bool](one, `!!document.querySelector("#ws-rules img, #ws-rules script, #ws-rules b, #ws-rules i") || !!window.__pwned`))
	// Removed by its exact name.
	one.toCase(0)
	one.rkeys("d")
	one.dialog("Delete case <i>evil</i> of R-003?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Empty(t, one.cases("R-003"))
	assert.False(t, eval[bool](one, `!!window.__pwned`))
}

// At phone width the workspace stacks without a horizontal page scroll.
// Accessibility basics: the panels are labelled listboxes with an active
// option, the Tests tab a focusable labelled listbox, every button at
// least 44 px, the expression view labelled.
func TestBrowser_RulesPhoneAndA11y(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-phone")
	one.rules()
	for _, id := range []string{"l-rsets", "l-rrules", "l-rprobs"} {
		assert.Equal(t, "listbox", eval[string](one, `document.getElementById("`+id+`").getAttribute("role")`))
		assert.NotEmpty(t, eval[string](one, `document.getElementById("`+id+`").getAttribute("aria-labelledby")`))
	}
	assert.True(t, eval[bool](one, `!!document.getElementById(document.getElementById("l-rrules").getAttribute("aria-activedescendant"))`))
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	assert.NotEmpty(t, eval[string](one, `document.querySelector("#r-body .expr-view").getAttribute("aria-label")`))
	assert.NotEmpty(t, eval[string](one, `document.querySelector("#l-rrules [aria-selected=true]").getAttribute("aria-label")`))
	one.rTab("Tests")
	assert.Equal(t, "rw-tests", eval[string](one, `document.activeElement.id`), "the Tests list has the focus")
	assert.NotEmpty(t, eval[string](one, `document.getElementById("rw-tests").getAttribute("aria-label")`))
	one.rkeys("j")
	assert.Equal(t, "rc-1", eval[string](one, `document.getElementById("rw-tests").getAttribute("aria-activedescendant")`))
	small := eval[[]string](one, `[...document.querySelectorAll("#ws-rules button")].filter(b => b.offsetParent && (b.getBoundingClientRect().height < 44 || b.getBoundingClientRect().width < 44)).map(b => b.id || b.textContent)`)
	assert.Empty(t, small)
	one.do(chromedp.EmulateViewport(390, 844))
	one.rkeys("t")
	assert.True(t, eval[bool](one, `document.documentElement.scrollWidth <= window.innerWidth`), "no horizontal page scroll")
	assert.True(t, strings.Contains(one.rBody(), "pass"))
}

// [3] lists the rule problems; moving its cursor selects each problem's
// rule in [1] and [2] (a guard's too), enter opens the rule's Tests for a
// failing case, . on a type error opens its editor, and a write leaves
// [2] where it put it (never following [3] on a reload).
func TestBrowser_RulesProblemsPanel(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("rw-probs", fixDoc)
	one.rules()
	one.rkeys("3")
	st := one.rw()
	require.NotEmpty(t, st.Probs)
	seen := map[string]bool{}
	for i, p := range st.Probs {
		for one.rw().Prob < i {
			one.rkeys("j")
		}
		got := one.rw().Rule
		switch {
		case strings.Contains(p, "the guard of"):
			assert.Equal(t, "Shop.Order#lifecycle/Placed:OrderPlaced:Done", got, p)
			seen["guard"] = true
		case strings.Contains(p, "rule R-001"):
			assert.Equal(t, "R-001", got, p)
			seen["R-001"] = true
		case strings.HasPrefix(p, "rule.test_failed"):
			assert.Equal(t, "R-002", got, p)
			seen["R-002"] = true
		}
	}
	assert.Len(t, seen, 3, "%q", st.Probs)
	// enter on the failing case: R-002's Tests.
	for one.rw().Prob > 0 {
		one.rkeys("k")
	}
	for !strings.HasPrefix(one.rw().Probs[one.rw().Prob], "rule.test_failed") {
		one.rkeys("j")
	}
	one.rkeys(kb.Enter)
	st = one.rw()
	assert.Equal(t, "R-002", st.Rule)
	assert.Equal(t, "Tests", st.Tab)
	assert.Equal(t, "main", st.Focus)
	// . on R-001's type error: its editor.
	one.rkeys("3")
	for !strings.Contains(one.rw().Probs[one.rw().Prob], "rule R-001") {
		one.rkeys("k")
	}
	one.rkeys(".")
	one.dialog("Edit rule R-001 of Shop.Order")
	one.escForm()
	// A write from [2] on R-002: [2] stays there after the reload.
	one.toRule("R-002")
	one.rkeys("c")
	one.dialog("New test case of R-002")
	one.typeIn("payload", `{"total": 3}`, true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, "R-002", one.rw().Rule, "the write's rule, not [3]'s")
}

// A guard edits through the shared lifecycle guard editor from Rules:
// the line is machine transition edit's, [2] stays on the guard, and an
// empty guard clears it (its row goes; the cursor lands on a row).
func TestBrowser_RulesGuardEdit(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-guard")
	one.rules()
	one.toSet("Ordering.Order")
	ref := "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"
	one.toRule(ref)
	assert.Contains(t, one.rBody(), "Guard of "+ref)
	one.rkeys("e")
	one.dialog("Guard of " + ref)
	one.exprSettled()
	assert.Equal(t, "✓ type-checks", one.exprs()[0].Result)
	one.typeIn("guard", "event.amount == total && true", true)
	one.exprSettled()
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", ref, "--guard", "event.amount == total && true"}), one.lastLine())
	assert.Equal(t, ref, one.rw().Rule, "[2] stays on the guard")
	one.rkeys("e")
	one.dialog("Guard of " + ref)
	one.typeIn("guard", "", true)
	one.submitted()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"machine", "transition", "edit", ref, "--guard", ""}), one.lastLine())
	st := one.rw()
	assert.NotContains(t, st.Rules, ref, "a cleared guard is no rule")
	assert.Contains(t, st.Rules, st.Rule, "the cursor is on a row")
}

// manyRulesDoc is an object with n rules, the first with n cases.
func manyRulesDoc(n int) string {
	var rules, cases []string
	for i := range n {
		cases = append(cases, `{"expect": "pass", "payload": {"total": `+fmt.Sprint(i+1)+`}}`)
	}
	for i := range n {
		tests := ""
		if i == 0 {
			tests = `, "tests": [` + strings.Join(cases, ",") + `]`
		}
		rules = append(rules, fmt.Sprintf(`{"id": "R-%03d", "expression": "total > 0"%s}`, i+1, tests))
	}
	return `{"contexts": [{"name": "Big", "objects": [{"name": "Thing", "kind": "aggregate", "fields": [{"name": "id", "type": "uuid", "identity": true}, {"name": "total", "type": "integer"}], "rules": [` + strings.Join(rules, ",") + `]}]}]}`
}

// Long lists stay bounded: [2] and the Tests tab draw a window of 100
// rows that follows the cursor.
func TestBrowser_RulesWindowing(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("rw-big")
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), manyRulesDoc(300)))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.rules()
	one.toSet("Big.Thing")
	require.Len(t, one.rw().Rules, 300)
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#l-rrules [role=option]").length`), 100)
	one.rkeys("2", ">")
	assert.Equal(t, "R-300", one.rw().Rule)
	assert.True(t, eval[bool](one, `!!document.querySelector("#l-rrules [data-ref='R-300']")`), "the window follows the cursor")
	one.rkeys("<")
	assert.Equal(t, "R-001", one.rw().Rule)
	one.rTab("Tests")
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#rw-tests [role=option]").length`), 100)
	one.rkeys(">")
	assert.Equal(t, 300, one.rw().CaseCur, "the add row")
	assert.True(t, eval[bool](one, `!!document.getElementById("rc-300")`))
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#rw-tests [role=option]").length`), 100)
}
