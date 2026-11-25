// The Projects workspace in the Simplified layout (docs/playground.md,
// Simplified layout: Projects; the canvas's MobileProjects board): the
// projects as cards over the same verbs (projects.js), never a second
// flow. Each card's buttons select its project by name, then run the
// verb the keys run (projects-ws.js's verb: switching() gates it, the
// worker checks the name again). Another project's card shows only what
// this browser knows without its lock or a load: when this viewer last
// opened it and, once read, its directory's walk (info). The browser has
// no archive: the board's Archived chip is Read-only (another tab holds
// the open project) or Incomplete here.
import { h, $, fill, oneLine } from "./dom.js";
import { panel } from "./forms.js";
import { plural } from "./session.js";
import { needs } from "./layout.js";

export function projectsSimple(o) {
  needs("projects-simple", o, ["W", "P", "page", "flows", "ctx", "render", "verb", "focusPanel", "names", "isOpen", "isIncomplete"]);
  const { W, P, page, flows, ctx, render, verb, focusPanel, names, isOpen, isIncomplete } = o;

  // chipOf is a card's state.
  function chipOf(name) {
    if (isIncomplete(name)) return ["Incomplete", "lock"];
    if (isOpen(name)) return page.writable ? ["Open now", "open"] : ["Read-only", "lock"];
    const inf = W.info.get(name);
    if (inf && inf.data && inf.data.held) return ["Open in another tab", "lock"];
    return ["", ""];
  }

  function metaOf(name) {
    if (isIncomplete(name)) return "no domainforge.yaml, or an import that did not finish: it cannot open";
    if (isOpen(name)) {
      const s = P.S.snap;
      if (!s || s.failed) return s && s.failed ? "does not load" : "loading…";
      let objects = 0;
      for (const c of s.doc.contexts) objects += (c.objects || []).length;
      return plural(s.doc.contexts.length, "context") + " · " + plural(objects, "object") + " · " + plural(s.doc.requirements.length, "requirement");
    }
    const at = flows.lastOpened(name);
    const d = at ? new Date(at) : null;
    const inf = W.info.get(name);
    const walk = inf && inf.data ? plural(inf.data.files, "file") + " · " : "";
    return walk + (d && !Number.isNaN(d.getTime()) ? "opened " + d.toLocaleDateString() : "never opened in this browser");
  }

  function problemsOf(name) {
    if (!isOpen(name) || !P.S.snap || P.S.snap.failed) return null;
    const ps = P.S.snap.problems;
    const e = ps.filter((p) => p.severity === "error").length;
    const w = ps.filter((p) => p.severity === "warning").length;
    if (!e && !w) return h("span", { class: "good" }, "✓ valid");
    return h("span", { class: e ? "err-t" : "" }, "✖ " + e + "  ⚠ " + w);
  }

  // select puts the card's project under the verbs (the keys' selection).
  function select(name) {
    W.sel = name;
    W.focus = "projects";
    W.last = "projects";
  }

  function more(name) {
    select(name);
    render();
    panel(name, (dlg, close) => {
      const body = h("div", { class: "fields more-sheet" });
      const row = (id, label, run, off = false) => {
        const b = h("button", { type: "button", class: "btn plain more-row", id: "pc-" + id }, label);
        if (off) b.disabled = true;
        b.addEventListener("click", () => {
          close();
          select(name); // again: a list landing meanwhile may have moved it
          run();
        });
        return b;
      };
      const bad = isIncomplete(name);
      body.append(h("div", { class: "more-group", role: "group", "aria-label": "Project" },
        row("details", "Details and settings", () => focusPanel("main"), bad),
        row("duplicate", "Duplicate", () => verb(flows.duplicateProject), bad),
        row("rename", "Rename", () => verb(flows.renameProject), bad),
        row("export", "Export .zip", () => verb(flows.exportProject), bad),
        row("delete", "Delete", () => verb(flows.deleteProject, true))));
      dlg.append(body);
    }, "sheet");
    $("pc-details").disabled ? $("pc-delete").focus() : $("pc-details").focus();
  }

  function card(name, i) {
    const [chip, cls] = chipOf(name);
    const open = isOpen(name);
    const bad = isIncomplete(name);
    const act = h("button", { type: "button", class: "btn dark", id: "pc-act-" + i, "data-project": name }, bad ? "Delete" : open ? "Resume" : "Open");
    act.onclick = () => {
      select(name);
      if (bad) return verb(flows.deleteProject, true);
      if (open) return ctx.switchTo("domain");
      return verb(flows.openProject);
    };
    const dots = h("button", { type: "button", class: "btn", id: "pc-more-" + i, "aria-label": "More actions for " + oneLine(name) }, "···");
    dots.onclick = () => more(name);
    return h("li", {}, h("article", { class: "pcard" + (open ? " open" : ""), "data-project": name },
      h("div", { class: "pcard-head" }, h("h2", {}, oneLine(name, 200)), chip ? h("span", { class: "chip " + cls }, chip) : null),
      h("div", { class: "mono small muted pcard-meta" }, metaOf(name)),
      h("div", { class: "pcard-foot" }, h("span", { class: "grow mono strong" }, problemsOf(name)), dots, act)));
  }

  function exampleRow(t) {
    const b = h("button", { type: "button", class: "btn plain more-row example-row", "data-template": t.name },
      h("span", { class: "grow" }, h("strong", {}, oneLine(t.title || t.name)), h("br"), h("span", { class: "mono small muted" }, oneLine(t.summary || "", 160))),
      h("span", { "aria-hidden": "true" }, "›"));
    b.onclick = () => flows.newProject(t.name);
    return h("li", {}, b);
  }

  // draw renders the cards (Simplified only: the CSS hides them in
  // Advanced, and render() asks only then).
  function draw() {
    const ns = names();
    fill($("pc-list"), ...ns.map(card));
    if (!ns.length) $("pc-list").append(h("li", { class: "muted" }, "No projects in this browser yet: start from an example, or a blank one."));
    fill($("pc-examples"), ...page.templates.map(exampleRow));
    const wsEl = $("ws-projects");
    wsEl.dataset.detail = W.focus === "main" ? "1" : "0";
    $("pc-back").hidden = W.focus !== "main";
  }

  $("pc-new").addEventListener("click", () => flows.newProject(null));
  $("pc-import").addEventListener("click", () => $("import-button").click());
  $("pc-back").addEventListener("click", () => focusPanel("projects"));

  return { draw };
}
