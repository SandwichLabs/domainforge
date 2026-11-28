//go:build browser

package playground

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dom.js's oneLine and clean escape as internal/textsafe does: the same
// vectors (internal/textsafe/testdata/vectors.json, which textsafe's
// TestVectors runs natively) run in the page, past-the-BMP format
// characters included (1, as textsafe prints them).
func TestBrowser_EscapeVectors(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(repoRoot(), "internal", "textsafe", "testdata", "vectors.json"))
	require.NoError(t, err)
	require.True(t, json.Valid(raw))
	s := newSession(t)
	one := s.tab(t, nil)
	bad := eval[string](one, `(async () => {
		const v = `+string(raw)+`;
		const d = await import(new URL("dom.js", location.href).href);
		const bad = [];
		for (const c of v.cases) {
			const o = d.oneLine(c.in);
			if (o !== c.oneLine) bad.push(c.name + ": oneLine " + JSON.stringify(o) + ", want " + JSON.stringify(c.oneLine));
			if ("clean" in c && d.clean(c.in) !== c.clean) bad.push(c.name + ": clean " + JSON.stringify(d.clean(c.in)) + ", want " + JSON.stringify(c.clean));
		}
		return bad.length + " of " + v.cases.length + (bad.length ? ": " + bad.join("; ") : "");
	})()`)
	assert.Regexp(t, `^0 of [1-9]`, bad)

	// The limits the engine's ready status carried are Go's, every key and
	// no other: limits.js's defaults, which web's TestLimits_DefaultsAreGos
	// pins to bridge.Limits (the worker reads them off the domainforge
	// object). The page's limits are then those.
	src, err := os.ReadFile(filepath.Join(repoRoot(), "web", "limits.js"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?s)/\* limits \*/(.*?)/\* end limits \*/`).FindSubmatch(src)
	require.NotNil(t, m)
	var want, sent, got map[string]any
	require.NoError(t, json.Unmarshal(m[1], &want))
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify(dfPage.engineLimits)`)), &sent))
	assert.Equal(t, want, sent, "the engine sent Go's limits")
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify(dfPage.limits)`)), &got))
	assert.Equal(t, want, got)

	// A status's limits reach every module through the one object (read at
	// use time): a key it sends replaces the value, one it leaves out stays.
	assert.Equal(t, "7 3 16", eval[string](one, `(async () => {
		dfPage.bridge.worker.onmessage({data: {type: "status", engine: "ready", load_ms: 0, limits: {payload: 7, sources: 3}}});
		const l = (await import(new URL("limits.js", location.href).href)).limits;
		return l === dfPage.limits ? l.payload + " " + l.sources + " " + l.files : "two objects";
	})()`))
}

// The session's lazyRead under hold and release, through both its callers:
// Domain's Trace and Source (one slot: the second read replaces the first)
// and Flows' Analysis and Source (a slot each). Replies held while the
// tabs change land on what is shown, page.busy counts them off, and a
// read installed for this snapshot is not asked again.
func TestBrowser_LazyReadsHeld(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("lazy")
	one.click(`#l-objects [data-name="Order"]`)
	one.hold()
	one.rawClick(`#t-4`)
	poll[bool](one, `dfPage.domain.state.tab === "Trace" && dfPage.busy > 0`, wait)
	one.rawClick(`#t-5`)
	poll[bool](one, `dfPage.domain.state.tab === "Source"`, wait)
	assert.NotContains(t, eval[string](one, `document.getElementById("d-body").textContent`), "name: Order", "the read is held")
	one.release()
	one.idle()
	poll[bool](one, `dfPage.busy === 0 && document.getElementById("d-body").textContent.includes("name: Order")`, wait)
	one.click(`#t-4`)
	poll[bool](one, `document.getElementById("d-body").textContent.includes("gen/openapi.yaml")`, wait)
	assert.Equal(t, 0, eval[int](one, `dfPage.busy`))

	one.flows()
	one.fkeys("]", "]", "]")
	require.Equal(t, "Simulate", one.fw().Tab)
	reads := one.fw().Reads
	one.hold()
	one.press("]")
	poll[bool](one, `dfPage.flows.state.tab === "Analysis" && dfPage.busy > 0`, wait)
	one.press("]")
	poll[bool](one, `dfPage.flows.state.tab === "Source"`, wait)
	one.release()
	one.fsettled()
	assert.Equal(t, reads+2, one.fw().Reads, "one read per slot")
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "machines:")
	one.fkeys("[")
	assert.Contains(t, eval[string](one, `document.getElementById("f-body").textContent`), "unreachable")
	assert.Equal(t, reads+2, one.fw().Reads, "the held Analysis read installed: not asked again")
}

// The reads moved onto lazyRead (project show, gen trace, gen locate),
// each held across another tab's write: the reply asked for the snapshot
// before installs nothing, the snapshot after reads once, and its result
// is the one shown.
func TestBrowser_LazyReadsHeldAcrossAWrite(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("lazy-held")
	// ping is another tab's write: the page reloads (held with the rest).
	ping := func() {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	}

	// Generate's Trace (gen trace).
	one.selectOutput("gen/openapi.yaml")
	one.gkeys("l", "j", "j", "j", "j", "j")
	gen := one.state().Gen
	one.hold()
	one.press("t")
	poll[bool](one, `dfPage.busy > 0`, wait)
	ping()
	one.release()
	one.genSettled()
	poll[bool](one, `dfPage.generate.state.trace.length > 0 && dfPage.busy === 0`, wait)
	assert.Greater(t, one.state().Gen, gen, "the snapshot moved")
	assert.Equal(t, "gen/openapi.yaml:6", one.gen().TraceAt)

	// Rules' Output (gen locate): asked once for the snapshot after.
	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	one.rTab("Expression")
	reads := one.rw().Reads
	gen = one.state().Gen
	one.hold()
	one.rawClick("#r-tab-2")
	poll[bool](one, `dfPage.rules.state.tab === "Output" && dfPage.busy > 0`, wait)
	ping()
	one.release()
	one.rsettled()
	assert.Greater(t, one.state().Gen, gen)
	assert.Positive(t, one.rw().Out, "the current snapshot's locations")
	assert.Equal(t, reads+2, one.rw().Reads, "the held read, then one for the snapshot after")
	one.rkeys("[", "]")
	assert.Equal(t, reads+2, one.rw().Reads, "not asked again")

	// Projects' Overview (project show).
	one.rTab("Expression")
	gen = one.state().Gen
	one.hold()
	one.do(chromedp.KeyEvent("g"), chromedp.KeyEvent("p"))
	poll[bool](one, `dfPage.workspace === "projects" && dfPage.busy > 0`, wait)
	ping()
	one.release()
	one.pjSettled()
	assert.Greater(t, one.state().Gen, gen)
	assert.Equal(t, one.state().Gen, eval[int](one, `dfPage.projectsWS.state.show ? dfPage.projectsWS.state.show.gen : -1`), "the snapshot after's project show")
}

// importOf (imports.js) names the import a written name points into as
// the TUI's importedName does from model.ParseType: the part before the
// first colon, an identifier naming one of the project's imports, after
// list and ref; syntactic, nothing loaded.
func TestBrowser_ImportOfVectors(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	bad := eval[string](one, `(async () => {
		const m = await import(new URL("imports.js", location.href).href);
		const doc = { imports: [{ name: "RLTO" }, { name: "Far_2" }] };
		const cases = [
			["RLTO:Leasing.Money", "RLTO"], ["ref RLTO:Leasing.RentalAgreement", "RLTO"], ["list RLTO:Leasing.Money", "RLTO"],
			["list ref RLTO:Leasing.Unit", "RLTO"], ["  RLTO:REQ-012 ", "RLTO"], ["Far_2:REQ-1", "Far_2"],
			["REQ-001", ""], ["Leasing.Money", ""], ["string", ""], ["Other:REQ-1", ""], ["rlto:REQ-1", ""],
			[":REQ-1", ""], ["1RLTO:REQ-1", ""], ["RL TO:REQ-1", ""], ["RLTO-x:REQ-1", ""], ["", ""],
		];
		const bad = [];
		for (const [inp, want] of cases) if (m.importOf(doc, inp) !== want) bad.push(JSON.stringify(inp) + ": " + JSON.stringify(m.importOf(doc, inp)));
		if (m.importOf({}, "RLTO:REQ-1") !== "") bad.push("a project without imports");
		return bad.length + " of " + cases.length + (bad.length ? ": " + bad.join("; ") : "");
	})()`)
	assert.Equal(t, "0 of 16", bad)
}

// The page's name checks answer the shared name vectors as Go does
// (internal/model/testdata/names.json, internal/bridge/testdata/
// project-dirs.json; model's TestNameVectors, bridge's
// TestProjectDirVectors and web's TestJSNameRules read them too):
// domain-forms.js's isShardName, lifecycle.js's isFieldName,
// rules-edit.js's caseNameIsNumber and projects.js's isProjectName.
func TestBrowser_NameVectors(t *testing.T) {
	t.Parallel()
	names, err := os.ReadFile(filepath.Join(repoRoot(), "internal", "model", "testdata", "names.json"))
	require.NoError(t, err)
	dirs, err := os.ReadFile(filepath.Join(repoRoot(), "internal", "bridge", "testdata", "project-dirs.json"))
	require.NoError(t, err)
	require.True(t, json.Valid(names) && json.Valid(dirs))
	s := newSession(t)
	one := s.tab(t, nil)
	bad := eval[string](one, `(async () => {
		const n = `+string(names)+`, d = `+string(dirs)+`;
		const at = (m) => import(new URL(m, location.href).href);
		const forms = await at("domain-forms.js"), life = await at("lifecycle.js"), rules = await at("rules-edit.js"), projects = await at("projects.js");
		const sets = [["shard", n.shard, forms.isShardName], ["identifier", n.identifier, life.isFieldName],
			["caseNumber", n.caseNumber, rules.caseNameIsNumber], ["projectDir", d.projectDir, projects.isProjectName]];
		const bad = [];
		let count = 0;
		for (const [rule, cases, f] of sets) {
			for (const c of cases) {
				count++;
				if (f(c.in) !== c.ok) bad.push(rule + " " + JSON.stringify(c.in) + ": " + !c.ok);
			}
		}
		return bad.length + " of " + count + (bad.length ? ": " + bad.join("; ") : "");
	})()`)
	assert.Regexp(t, `^0 of [1-9]`, bad)
}
