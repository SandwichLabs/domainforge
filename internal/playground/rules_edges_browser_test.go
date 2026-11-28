//go:build browser

package playground

// The Rules review's cases: case names with white space around them (core
// names exactly first), a sibling's name refused on rename, a rule
// finding whose fragment a copy shares, numbers the page cannot hold
// exactly, a multi-line expression, and the filter while busy.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const spaceDoc = `project:
  name: Spaces
  namespace: com.example.spaces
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
              - {name: "foo ", expect: pass, payload: {total: 1}}
              - {name: foo, expect: pass, payload: {total: 2}}
              - {expect: pass, payload: {total: 3}}
              - {name: " 3 ", expect: pass, payload: {total: 4}}
              - {name: big, expect: pass, payload: {total: 9007199254740993}}
`

// A case named "foo " is removed by its exact name, never its sibling
// "foo"; validate warns about the space; an unnamed case whose number a
// sibling's name spells once trimmed (" 3 ") refuses e and d; renaming a
// case to a sibling's name is refused inline; a payload with a number the
// page cannot hold exactly shows it as written and refuses the editor.
func TestBrowser_RulesCaseNamesAndNumbers(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("rw-space", spaceDoc)
	one.rules()
	one.toSet("Shop.Order")
	one.toRule("R-001")
	assert.True(t, eval[bool](one, `dfPage.session.S.snap.problems.some(p => p.code === "rule.case_space")`), "validate warns")
	one.rTab("Tests")

	// The big number, as written; e refuses, pointing at the command bar.
	assert.Contains(t, one.rBody(), "9007199254740993", "shown as written, not rounded")
	assert.NotContains(t, one.rBody(), "9007199254740992")
	one.toCase(4)
	n := one.actions()
	one.rkeys(kb.Enter)
	assert.False(t, one.dialogOpen(), "no editor for a payload the page cannot hold")
	assert.Contains(t, one.rw().Toast, "cannot hold exactly")
	assert.Contains(t, one.rw().Toast, "domainforge rule case edit R-001 big --payload")

	// " 3 " is what core would take for 3: the unnamed case refuses.
	one.toCase(2)
	for _, k := range []string{"e", "d"} {
		one.rkeys(k)
		assert.False(t, one.dialogOpen(), k)
		assert.Contains(t, one.rw().Toast, `case 3 has no name, and case 4 is named " 3 "`, k)
	}
	assert.Equal(t, n, one.actions())

	// Rename "foo" to "foo " 's trimmed name: refused inline.
	one.toCase(1)
	one.rkeys(kb.Enter)
	one.dialog("Edit case foo of R-001")
	one.typeIn("name", "big", true)
	one.submit()
	assert.Contains(t, one.formError(), `case 5 of R-001 is named "big" already`)
	one.escForm()
	one.toCase(2)
	one.rkeys("c")
	one.dialog("New test case of R-001")
	one.typeIn("name", "foo", false)
	one.submit()
	assert.Contains(t, one.formError(), `is named "foo " already`, "a name a case has with space around it")
	one.escForm()
	assert.Equal(t, n, one.actions())

	// d on "foo " removes that one.
	one.toCase(0)
	one.rkeys("d")
	one.dialog("Delete case foo ")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.rsettled()
	assert.Equal(t, expectLine([]string{"rule", "case", "rm", "R-001", "foo ", "--yes"}), one.lastLine())
	assert.Equal(t, []string{"foo", "#2", " 3 ", "big"}, one.cases("R-001"), "the sibling stays")
	// The big number survived the write untouched (the page never sent it).
	assert.Contains(t, one.files()["contexts/shop/objects/order.yaml"], "9007199254740993")
}

// A rule finding whose fragment a copied file shares opens the rule its
// location names, never the copy: from the problems list's enter and .,
// and in [3].
func TestBrowser_RulesSharedFragmentFinding(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-shared")
	path := "contexts/ordering/objects/order.yaml"
	order := one.files()[path]
	// The copy (aa- sorts first) keeps R-001's fragment under R-009, and
	// R-002's under R-008; the original's R-001 is broken by hand.
	cp := strings.NewReplacer("name: Order\n", "name: OrderCopy\n", "  - id: R-001\n", "  - id: R-009\n", "  - id: R-002\n", "  - id: R-008\n",
		"    R-001: df://", "    R-009: df://", "    R-002: df://", "    R-008: df://").Replace(order)
	require.NotEqual(t, order, cp)
	one.plant("rw-shared", "contexts/ordering/objects/aa-copy.yaml", []byte(cp))
	broken := strings.Replace(order, "expression: total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()", "expression: nope > 1", 1)
	require.NotEqual(t, order, broken)
	one.plant("rw-shared", path, []byte(broken))
	one.ping()

	// enter on the finding: R-001, not the copy's R-009.
	one.problems()
	one.fixRow("rule.type_error", "R-001")
	one.do(chromedp.KeyEvent(kb.Enter))
	one.rsettled()
	require.Equal(t, "rules", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "R-001", one.rw().Rule)
	assert.True(t, strings.HasPrefix(one.rw().Set, "Ordering"), one.rw().Set)
	// [2] marks R-001, never R-009.
	one.toSet("Ordering.OrderCopy")
	assert.NotContains(t, eval[string](one, `document.querySelector("#l-rrules [data-ref='R-009']").textContent`), "✖")
	one.toSet("Ordering.Order")
	assert.Contains(t, eval[string](one, `document.querySelector("#l-rrules [data-ref='R-001']").textContent`), "✖")
	one.keys(kb.Escape, kb.Escape)

	// . on it: R-001's editor.
	one.domain()
	one.problems()
	one.fix("rule.type_error", "R-001")
	one.dialog("Edit rule R-001 of Ordering.Order")
	assert.Equal(t, "nope > 1", eval[string](one, `document.querySelector("dialog[open] input[name=expression]").value`))
	one.escForm()

	// [3]: moving onto it selects R-001.
	one.rules()
	one.toSet("Ordering.OrderCopy")
	one.rkeys("3")
	st := one.rw()
	for i, p := range st.Probs {
		if strings.HasPrefix(p, "rule.type_error") {
			for st.Prob != i {
				one.rkeys("j")
				st = one.rw()
			}
		}
	}
	assert.Equal(t, "R-001", one.rw().Rule)
}

// The filter while busy: typing and esc are ignored and counted; the
// filter is as it was afterwards.
func TestBrowser_RulesFilterBusy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("rw-filter-busy")
	one.rules()
	one.toSet("Ordering.Order")
	one.rkeys("2", "/")
	one.do(chromedp.KeyEvent("R-00"))
	one.rsettled()
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press("2", kb.Escape)
	st := one.rw()
	assert.Equal(t, "R-00", st.Filter["rules"], "typing and esc while busy change nothing")
	assert.Equal(t, "R-00", eval[string](one, `document.getElementById("f-rrules").value`))
	assert.GreaterOrEqual(t, st.Ignored, 2)
	assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
	one.release()
	one.rsettled()
	assert.Equal(t, "R-00", one.rw().Filter["rules"])
	assert.Len(t, one.rw().Rules, 2)
}

// A form's payload that the payload flag would read as a reference (@FILE,
// or - for stdin) is refused inline in core's wording, nothing sent: never
// the run's "does not exist" or "stdin is empty".
func TestBrowser_RulesCasePayloadRef(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("rw-ref", spaceDoc)
	one.rules()
	one.toSet("Shop.Order")
	one.toRule("R-001")
	one.rTab("Tests")
	n := one.actions()
	for _, tc := range []struct{ payload, want string }{
		{"@order.json", "payload starts with @: a payload flag reads @FILE; give the payload's JSON or YAML itself"},
		{"  @-", "payload starts with @: a payload flag reads @FILE"},
		{"-", "payload is -: a payload flag reads - as stdin"},
	} {
		one.rkeys("c")
		one.dialog("New test case of R-001")
		one.typeIn("payload", tc.payload, true)
		one.submit()
		assert.Contains(t, one.formError(), tc.want, tc.payload)
		one.escForm()
	}
	assert.Equal(t, n, one.actions(), "nothing sent")
}
