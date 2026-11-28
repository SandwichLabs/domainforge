//go:build browser

package playground

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// importsState is dfPage.projectsWS.state's imports.
type importsState struct {
	Gen   int    `json:"gen"`
	Error string `json:"error"`
	List  []struct {
		Name    string   `json:"name"`
		Path    string   `json:"path"`
		Status  string   `json:"status"`
		State   string   `json:"state"`
		Message string   `json:"message"`
		Uses    []string `json:"uses"`
	} `json:"list"`
}

func (b tab) importsShown() *importsState {
	b.t.Helper()
	var s *importsState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.projectsWS.state.imports)`)), &s))
	return s
}

// fedProject plants a project that imports two others, one under the
// project's parent and one outside it, and names the first in a field's
// type, a ref and a requirement link (written natively: the playground
// refuses a new qualified name, since it cannot load the import).
func (b tab) fedProject(name string) {
	b.t.Helper()
	b.create(name)
	b.plant(name, "domainforge.yaml", []byte("project: {name: "+name+", namespace: dev.fed}\n"+
		"imports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.rlto\n  - name: Far\n    path: ../../far\n    namespace: gov.far\n"))
	b.plant(name, "contexts/units/context.yaml", []byte("name: Units\n"))
	b.plant(name, "contexts/units/objects/unit.yaml", []byte("name: Unit\nkind: aggregate\nrequirements: [RLTO:REQ-001]\n"+
		"fields:\n  - {name: id, type: uuid, identity: true}\n  - {name: rent, type: 'RLTO:Leasing.Money'}\n  - {name: lease, type: 'ref RLTO:Leasing.RentalAgreement'}\n"+
		"rules:\n  - {id: R-001, expression: 'size(id) > 0', requirements: ['RLTO:REQ-001']}\n"))
	b.ping()
}

// Flows: a flow's requirements over its Swimlane, an imported one marked
// and a missing local one said so (Advanced and Simplified); an
// instance's with: values read-only on its line (field=value, keys
// sorted, text only, a number the page cannot hold exactly as written)
// and named in Run flow's payload form.
func TestBrowser_ImportsMarkedInFlows(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.fedProject("fed")
	b.plant("fed", "contexts/units/flows/lease.yaml", []byte("name: Lease\nrequirements: ['RLTO:REQ-001', REQ-404]\n"+
		"instances:\n  - name: unit\n    aggregate: Unit\n    with: {rent: 9007199254740993, id: \"<b>x</b>\\u202e\", \"a=1, b\": 2}\n"+
		"steps:\n  - command: Sign\n    instance: unit\n    event: Signed\n"))
	b.ping()
	b.flows()
	b.fkeys("3")
	b.fTo2Flow("Units.Lease")
	b.fkeys(kb.Enter)
	require.Equal(t, "Swimlane", b.fw().Tab)
	reqs := eval[string](b, `document.getElementById("fw-reqs").textContent`)
	assert.Contains(t, reqs, "RLTO:REQ-001 ⇲ RLTO")
	assert.Contains(t, reqs, "REQ-404 (missing)")
	assert.Equal(t, 1, eval[int](b, `document.querySelectorAll("#fw-reqs .chip.import").length`))
	assert.Equal(t, "imported from RLTO, read-only", eval[string](b, `document.querySelector("#fw-reqs .chip.import").title`))
	inst := eval[string](b, `document.querySelector("#fw-instances li[data-instance=unit]").textContent`)
	assert.Contains(t, inst, `with "a=1, b"=2, id="<b>x</b>\u202e", rent=9007199254740993`, "keys sorted, a key that is no field name quoted, the format character escaped, the number as written")
	assert.NotContains(t, inst, "\u202e")
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#fw-instances b").length`), "text, never markup")
	assert.Contains(t, eval[string](b, `document.querySelector("#fw-instances li[data-instance=unit]").getAttribute("aria-label")`), "starts with \"a=1, b\"=2, id=")
	// Run flow's payload form names them.
	b.fkeys("p")
	b.dialog("Run")
	assert.Contains(t, eval[string](b, `document.querySelector("dialog[open]").textContent`), `Starts with "a=1, b"=2, id="<b>x</b>\u202e", rent=9007199254740993 (with:, set with the CLI)`)
	b.do(chromedp.KeyEvent(kb.Escape))
	b.closed()
	// Simplified: the summary marks the imported requirement the same way.
	b.size(390, 844, "simple")
	poll[bool](b, `!!document.querySelector("#fs-sum .chip.import")`, wait)
	assert.Contains(t, eval[string](b, `document.getElementById("fs-sum").textContent`), "REQ-404 (missing)")
	b.size(1360, 1000, "advanced")
}

// dTab shows a Domain main-pane tab by its label.
func (b tab) dTab(label string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`(() => { const t = [...document.querySelectorAll("#ws-domain [role=tab]")].find((x) => x.textContent.trim() === %q); if (!t) return false; t.click(); return true })()`, label)), label)
	b.idle()
}

// The imports view (Projects' Imports tab, the More sheet's Imports) is
// read-only: import list as a read, every import unloaded here, the uses
// listed, only the entry's path shown; Domain marks imported names.
func TestBrowser_ImportsView(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.fedProject("fed")

	// Domain: the field types into RLTO and the link are marked, never
	// "missing".
	b.domain()
	b.click(`#l-objects [data-name="Unit"]`)
	b.dTab("Fields")
	assert.Equal(t, 2, eval[int](b, `document.querySelectorAll("#d-body .chip.import").length`), "rent and lease")
	assert.Equal(t, "imported from RLTO, read-only", eval[string](b, `document.querySelector("#d-body .chip.import").title`))
	b.dTab("Overview")
	body := eval[string](b, `document.getElementById("d-body").textContent`)
	assert.Contains(t, body, "RLTO:REQ-001 (⇲ imported from RLTO, read-only)")
	assert.NotContains(t, body, "(missing)")

	// Rules: the rule's Satisfies marks the imported link.
	b.rules()
	b.toSet("Units.Unit")
	b.toRule("R-001")
	assert.Equal(t, "imported from RLTO, read-only", eval[string](b, `(document.querySelector("#r-satisfies .chip.import") || {}).title || ""`))

	// Projects › Imports: a read, no write, no verb.
	actions := b.actions()
	b.projectsWS()
	b.pick("fed")
	b.pTab("Imports")
	im := b.importsShown()
	require.NotNil(t, im)
	require.Empty(t, im.Error)
	require.Len(t, im.List, 2)
	assert.Equal(t, "RLTO", im.List[0].Name)
	for _, v := range im.List {
		assert.Equal(t, "unloaded", v.Status, v.Name)
		assert.Equal(t, "import.unavailable", v.State, v.Name)
	}
	assert.Equal(t, []string{"embedded RLTO:Leasing.Money by field Units.Unit.rent", "ref RLTO:Leasing.RentalAgreement by field Units.Unit.lease",
		"requirement RLTO:REQ-001 by object Units.Unit -> RLTO:REQ-001", "requirement RLTO:REQ-001 by rule R-001 -> RLTO:REQ-001"}, im.List[0].Uses)
	assert.Equal(t, "../../far", im.List[1].Path)
	assert.Empty(t, im.List[1].Uses)
	pb := b.pBody()
	assert.Contains(t, pb, "unloaded")
	assert.Contains(t, pb, "../../far")
	assert.Contains(t, pb, "CLI only")
	assert.NotContains(t, pb, "/projects/far", "no resolved path")
	assert.NotContains(t, pb, "/projects/rlto")
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#p-body button").length`), "no verb: import add, rm and pin are the CLI's")
	assert.Equal(t, actions, b.actions(), "nothing written")
	assert.Equal(t, "fed", eval[string](b, `dfPage.project`))

	// Another project's row says to open it.
	b.create("plain")
	b.projectsWS()
	b.pick("fed")
	b.pTab("Imports")
	assert.Contains(t, b.pBody(), "open fed first")
	b.pick("plain")
	b.pTab("Imports")
	assert.Contains(t, b.pBody(), "This project imports nothing")

	// The Simplified More sheet opens the open project's Imports.
	b.do(chromedp.EmulateViewport(390, 844))
	b.click("#ws-tab-more")
	b.click("#more-imports")
	b.pjSettled()
	st := b.pj()
	assert.Equal(t, "projects", eval[string](b, `dfPage.workspace`))
	assert.Equal(t, "Imports", st.Tab)
	assert.Equal(t, "plain", st.Sel)
	assert.LessOrEqual(t, eval[int](b, `document.documentElement.scrollWidth`), 390)
}

// The latest import list wins: a reply that lands after the snapshot
// moved (and a newer read was asked) is dropped, and the one shown is
// the current snapshot's.
func TestBrowser_ImportsLatestWins(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.fedProject("fed")
	b.projectsWS()
	b.pick("fed")
	reads := b.pj().Reads
	b.hold()
	b.rawClick(`#p-tabs [role=tab]:nth-child(4)`)
	poll[bool](b, `dfPage.projectsWS.state.importsReading > 0`, wait)
	first := eval[int](b, `dfPage.projectsWS.state.importsReading`)
	// Another tab's write: the page reloads; its replies come, the read's
	// stays held.
	gen := b.state().Gen
	b.plant("fed", "contexts/units/objects/unit.yaml", []byte("name: Unit\nkind: aggregate\ndescription: changed by hand\n"+
		"fields:\n  - {name: id, type: uuid, identity: true}\n  - {name: rent, type: 'RLTO:Leasing.Money'}\n"))
	eval[bool](b, `(() => { window.__orig({data: {type: "status", files: "changed"}}); return true })()`)
	asked := func() bool {
		r := eval[int](b, `dfPage.projectsWS.state.importsReading`)
		return r != 0 && r != first && b.state().Gen > gen
	}
	for try := 0; try < 200 && !asked(); try++ {
		b.releaseWhere(fmt.Sprintf(`(d) => d.id !== %d`, first))
		eval[bool](b, `new Promise((r) => setTimeout(() => r(true), 25))`)
	}
	second := eval[int](b, `dfPage.projectsWS.state.importsReading`)
	require.NotEqual(t, first, second, "the new snapshot asked again")
	require.Greater(t, b.state().Gen, gen, "the snapshot moved")
	require.Equal(t, 1, b.releaseWhere(fmt.Sprintf(`(d) => d.id === %d`, first)))
	assert.Nil(t, b.importsShown(), "the old snapshot's reply is dropped")
	b.release()
	b.pjSettled()
	im := b.importsShown()
	require.NotNil(t, im)
	assert.Equal(t, b.state().Gen, im.Gen)
	assert.Equal(t, []string{"embedded RLTO:Leasing.Money by field Units.Unit.rent"}, im.List[0].Uses, "the current snapshot's uses")
	assert.GreaterOrEqual(t, b.pj().Reads, reads+2)
}

// H is not bound in Generate any more (no stub bindings).
func TestBrowser_GenerateHasNoHookKey(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("nohook")
	b.do(chromedp.Click(chromedp.ID("ws-tab-generate")))
	poll[bool](b, `dfPage.workspace === "generate"`, wait)
	b.idle()
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	b.press("H")
	b.idle()
	assert.Empty(t, eval[string](b, `dfPage.generate.state.toast || ""`))
	assert.NotContains(t, eval[string](b, `document.body.textContent`), "post-generate")
}
