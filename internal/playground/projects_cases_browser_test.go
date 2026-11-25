//go:build browser

package playground

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pjCauses are what make the Projects workspace busy: a project verb in
// flight (o), the undo of a Settings edit, another tab's write, the lock
// arriving, and a command-bar run (writing or not).
func pjCauses() []cause {
	status := func(one tab, msg string) {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: Object.assign({type: "status"}, `+msg+`)}); return true })()`)
		poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	}
	cmd := func(line string) func(tab) {
		return func(one tab) {
			one.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
			poll[bool](one, `!!dfPage.running`, wait)
			one.rawClick(`#ws-tab-projects`)
			one.do(chromedp.Focus(chromedp.ID("l-projects")))
		}
	}
	none := func(tab) {}
	n := 0
	edit := func(one tab) { // a Settings edit, so u has something to undo
		n++
		one.pTab("Settings")
		one.press("e")
		one.dialog("Settings of")
		one.fill(map[string]string{"name": fmt.Sprintf("Renamed %d", n)})
		one.closed()
		one.pjSettled()
		one.pkeys("1")
	}
	return []cause{
		{name: "open", prep: func(one tab) { one.pick(other(one)) }, start: func(one tab) {
			one.press("o")
			poll[bool](one, `dfPage.switching > 0`, wait)
		}},
		{name: "undo", writes: 1, prep: edit, start: func(one tab) {
			one.press("u")
			poll[bool](one, `dfPage.domain.state.writing`, wait)
		}},
		{name: "ping", prep: none, start: func(one tab) { status(one, `{files: "changed"}`) }},
		{name: "lock", prep: none, start: func(one tab) { status(one, `{project: dfPage.project, writable: true, changed: true}`) }},
		{name: "cmdwrite", prep: none, start: cmd("term add Zed")},
		{name: "cmdread", prep: none, start: cmd("validate")},
	}
}

// other is the listed project that is not open.
func other(one tab) string {
	for _, p := range one.pj().Projects {
		if p != eval[string](one, `dfPage.project`) {
			return p
		}
	}
	one.t.Fatal("no other project")
	return ""
}

func pjTriggers() []trigger {
	return []trigger{
		{name: "new", counted: true, input: func(one tab) { one.press("n") }},
		{name: "open", counted: true, input: func(one tab) { one.press("o") }},
		{name: "duplicate", counted: true, input: func(one tab) { one.press("D") }},
		{name: "rename", counted: true, input: func(one tab) { one.press("r") }},
		{name: "delete", counted: true, input: func(one tab) { one.press("d") }},
		{name: "export", counted: true, input: func(one tab) { one.press("x") }},
		{name: "edit", counted: true, input: func(one tab) { one.press("e") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("j", "2") }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#l-examples li.row`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("pb-duplicate").disabled`), "the verbs' buttons are disabled")
			one.rawClick(`#pb-duplicate`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Delete"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "d") }},
		{name: "tabarrow", counted: true, input: func(one tab) {
			one.do(chromedp.Focus(chromedp.ID("p-tab-0")))
			one.press(kb.ArrowRight)
		}},
	}
}

// Every way input reaches Projects, while it is busy for each reason, is
// ignored and counted: no verb, no form, no move, no switch; once idle it
// works.
func TestBrowser_ProjectsBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for _, c := range pjCauses() {
		one := s.tab(t, nil)
		one.create("b-" + c.name)
		one.create("a-" + c.name)
		one.projectsWS()
		for _, tr := range pjTriggers() {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				one := tab{t: t, ctx: one.ctx}
				one.pick(eval[string](one, `dfPage.project`))
				one.pkeys("1")
				c.prep(one)
				sel := one.pj().Sel
				ptab := one.pj().Tab
				open := eval[string](one, `dfPage.project`)
				list := one.opfsList()
				before := one.actions()
				one.hold()
				c.start(one)
				tr.input(one)
				st := one.pj()
				if tr.counted {
					assert.Greater(t, st.Ignored, 0)
					assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
				}
				assert.False(t, one.dialogOpen(), "nothing opened")
				one.release()
				one.pjSettled()
				st = one.pj()
				assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
				assert.Equal(t, sel, st.Sel, "the selection did not move")
				assert.Equal(t, ptab, st.Tab, "the tab did not change")
				assert.Equal(t, "projects", st.Focus)
				assert.Equal(t, "projects", eval[string](one, `dfPage.workspace`))
				assert.Equal(t, list, one.opfsList(), "no project made, renamed or removed")
				if c.name != "open" {
					assert.Equal(t, open, eval[string](one, `dfPage.project`))
				}
				assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
				assert.False(t, one.dialogOpen())
				// Idle again: input works.
				one.pkeys("2")
				assert.Equal(t, "examples", one.pj().Focus)
				one.pkeys("1")
			})
		}
	}
}

// Two tabs: the list follows another tab's create and rename; a project
// another tab holds is not renamed or deleted here; the tab waiting on a
// project renamed elsewhere says so; a verb on a project removed behind
// the list's back is refused with a notice.
func TestBrowser_ProjectsTwoTabs(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("alpha")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "alpha" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.projectsWS()
	// alpha is open read-only in two: rename is refused up front.
	two.pick("alpha")
	two.press("r")
	assert.False(t, two.dialogOpen())
	assert.Contains(t, two.pj().Toast, "Read-only")

	// One creates beta (two gets alpha's lock): two's list shows it
	// (BroadcastChannel).
	one.create("beta")
	poll[bool](two, `dfPage.projectsWS.state.projects.includes("beta") && dfPage.writable`, wait)
	two.pjSettled()

	// beta is open in one: two's Overview says so, and rename and delete
	// are refused; nothing changes.
	two.pick("beta")
	require.NotNil(t, two.pj().Info)
	assert.True(t, two.pj().Info.Held, "another tab holds beta")
	assert.Contains(t, eval[string](two, `document.getElementById("p-chips").textContent`), "open in another tab")
	two.press("r")
	two.dialog("Rename beta")
	two.fill(map[string]string{"to": "gamma"})
	assert.Contains(t, two.formError(), "open in another tab")
	two.escForm()
	two.press("d")
	two.dialog("Delete beta")
	two.fill(map[string]string{"confirm": "beta"})
	assert.Contains(t, two.formError(), "open in another tab")
	two.escForm()
	assert.Equal(t, []string{"alpha", "beta"}, two.opfsList())
	// The refusal's notice goes when the next verb starts.
	assert.Contains(t, eval[string](two, `document.getElementById("notice-text").textContent`), "Can't delete")
	two.press("D") // beta is read without its lock
	two.dialog("Duplicate beta")
	two.fill(map[string]string{"dest": "beta-copy"})
	two.closed()
	two.pjSettled()
	assert.NotContains(t, eval[string](two, `document.getElementById("notice-text").textContent`), "Can't")
	two.pick("beta-copy")
	two.press("d")
	two.dialog("Delete beta-copy")
	two.fill(map[string]string{"confirm": "beta-copy"})
	two.closed()
	two.pjSettled()
	assert.Equal(t, []string{"alpha", "beta"}, two.opfsList())

	// One opens alpha (read-only: two holds it, one waits on its lock);
	// two renames it: one says it was renamed, and lists the new name.
	one.projectsWS()
	one.pick("alpha")
	one.pkeys("o")
	poll[bool](one, `dfPage.project === "alpha" && !dfPage.writable`, wait)
	two.pick("alpha")
	two.press("r")
	two.dialog("Rename alpha")
	two.fill(map[string]string{"to": "omega"})
	two.closed()
	two.pjSettled()
	assert.Equal(t, "omega", eval[string](two, `dfPage.project`))
	assert.True(t, eval[bool](two, `dfPage.writable`))
	poll[bool](one, `dfPage.project === "" && dfPage.busy === 0`, wait)
	assert.Contains(t, eval[string](one, `document.getElementById("notice-text").textContent`), "renamed to omega in another tab")
	poll[bool](one, `JSON.stringify(dfPage.projectsWS.state.projects) === '["beta","omega"]'`, wait)
	assert.False(t, eval[bool](one, `dfPage.writable`), "one did not take the old lock as writable")

	// beta is free now. Removed behind two's list (no broadcast reaches
	// it): o on it is refused with a notice.
	two.pjSettled()
	two.pick("beta")
	require.True(t, opfs[bool](two, `await (await root.getDirectoryHandle("projects")).removeEntry("beta", {recursive: true}); return true;`))
	two.press("o")
	two.pjSettled()
	assert.Contains(t, eval[string](two, `document.getElementById("notice-text").textContent`), "no project beta")
	assert.NotContains(t, two.pj().Projects, "beta", "the list reloaded")
	assert.Equal(t, "omega", eval[string](two, `dfPage.project`))
	// D on a captured name gone by submit time: the form shows the refusal.
	one.create("delta")
	poll[bool](two, `dfPage.projectsWS.state.projects.includes("delta")`, wait)
	two.pjSettled()
	one.projectsWS()
	one.pick("omega")
	one.pkeys("o") // delta is free (one waits on omega)
	two.pick("delta")
	two.press("D")
	two.dialog("Duplicate delta")
	require.True(t, opfs[bool](two, `await (await root.getDirectoryHandle("projects")).removeEntry("delta", {recursive: true}); return true;`))
	two.fill(map[string]string{"dest": "delta-copy"})
	assert.Contains(t, two.formError(), "no project delta")
	two.escForm()
	assert.NotContains(t, two.opfsList(), "delta-copy", "nothing made")

	// A read-only tab duplicates: one has omega read-only (two holds it).
	require.True(t, eval[bool](one, `dfPage.project === "omega" && !dfPage.writable`))
	omega := one.opfsRaw("omega")
	one.projectsWS()
	one.pick("omega")
	one.press("D")
	one.dialog("Duplicate omega")
	one.fill(map[string]string{"dest": "omega-copy"})
	one.closed()
	one.pjSettled()
	assert.Contains(t, one.opfsList(), "omega-copy")
	assert.Equal(t, omega, one.opfsRaw("omega"), "the source is byte-identical")
	poll[bool](two, `dfPage.projectsWS.state.projects.includes("omega-copy")`, wait)
}

// Model and file names are text: the project's name with markup and
// format characters, and a planted file's path, render escaped.
func TestBrowser_ProjectsHostileText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("hostile")
	b.behind("project", "edit", "--name", "<img src=x onerror=window.__pwned=1>\u202eevil")
	b.plant("hostile", "contexts/<i>x\u200b.txt", []byte("x"))
	b.ping()
	b.projectsWS()
	b.pick("hostile")
	body := b.pBody()
	assert.Contains(t, body, `<img src=x onerror=window.__pwned=1>\u202eevil`, "shown escaped, as text")
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#ws-projects img, #ws-projects b:not(.key)").length`), "no markup made")
	b.pTab("Files")
	assert.Contains(t, b.pBody(), `contexts/<i>x\u200b.txt`)
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#p-body i").length`))
	assert.False(t, eval[bool](b, `!!window.__pwned`))
}

// At phone width the workspace stacks without a horizontal scroll, and
// the keys still work.
func TestBrowser_ProjectsPhone(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("phone")
	b.do(chromedp.EmulateViewport(390, 844))
	b.projectsWS()
	// A phone is Simplified: the project cards; ··· › Details shows the
	// main pane (docs/playground.md, Simplified layout: Projects).
	b.click(`#pc-list article[data-project="phone"] button[aria-label^="More actions"]`)
	b.click("#pc-details")
	b.pjSettled()
	require.Equal(t, "phone", b.pj().Sel)
	for _, tab := range []string{"Overview", "Settings", "Files", "Imports"} {
		b.pTab(tab)
		assert.LessOrEqual(t, eval[int](b, `document.documentElement.scrollWidth`), 390, tab)
	}
	b.pkeys("2")
	assert.Equal(t, "examples", b.pj().Focus)
}

// Accessibility basics: every control is labelled and at least 44 px,
// the lists name their active row, the main pane's tabs are tabs.
func TestBrowser_ProjectsA11y(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("a11y")
	b.projectsWS()
	b.pick("a11y")
	bad := eval[[]string](b, `(() => {
		const out = [];
		for (const el of document.querySelectorAll("#ws-projects button")) {
			if (el.hidden || !el.offsetParent) continue;
			const name = (el.getAttribute("aria-label") || el.textContent || "").trim();
			if (!name) out.push("unlabelled " + el.id);
			if (el.getBoundingClientRect().height < 44) out.push("short " + (el.id || name));
		}
		for (const id of ["l-projects", "l-examples"]) {
			const l = document.getElementById(id);
			if (!l.getAttribute("aria-labelledby")) out.push("unlabelled " + id);
			const a = l.getAttribute("aria-activedescendant");
			if (a && !document.getElementById(a)) out.push("dangling " + id);
		}
		if (!document.querySelector("#p-tabs [role=tab][aria-selected=true]")) out.push("no selected tab");
		return out;
	})()`)
	assert.Empty(t, bad)
	assert.Equal(t, "pp-0", eval[string](b, `document.getElementById("l-projects").getAttribute("aria-activedescendant")`))
	// Settings is a grid naming its cursor row, like Fields.
	b.pTab("Settings")
	assert.Equal(t, "grid", eval[string](b, `document.getElementById("p-settings").getAttribute("role")`))
	assert.Equal(t, "ps-0", eval[string](b, `document.getElementById("p-settings").getAttribute("aria-activedescendant")`))
	b.pkeys("3", "j")
	assert.Equal(t, "ps-1", eval[string](b, `document.getElementById("p-settings").getAttribute("aria-activedescendant")`))
	assert.Equal(t, "p-settings", eval[string](b, `document.activeElement.id`))
	b.pkeys("1")
	// The forms are labelled dialogs.
	b.press("D")
	b.dialog("Duplicate a11y")
	assert.Empty(t, eval[[]string](b, `[...document.querySelectorAll("dialog[open] input")].filter((i) => !document.querySelector("label[for='" + i.id + "']")).map((i) => i.name)`))
	b.escForm()
	assert.True(t, strings.HasPrefix(eval[string](b, `document.activeElement.id`), "l-projects"), "the focus came back")
}

// The header's picker is a shortcut to the same flows: its Remove opens
// the typed-name delete, its Open is the workspace's open.
func TestBrowser_ProjectsPicker(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("keep")
	b.create("drop")
	b.click("#project-button")
	b.click(`#project-list li[data-project="keep"] [data-action=open]`)
	b.pjSettled()
	assert.Equal(t, "keep", eval[string](b, `dfPage.project`))
	b.click("#project-button")
	b.click(`#project-list li[data-project="drop"] [data-action=remove]`)
	b.dialog("Delete drop")
	b.fill(map[string]string{"confirm": "drop"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, []string{"keep"}, b.opfsList())
	assert.Equal(t, "keep", eval[string](b, `dfPage.project`))
}
