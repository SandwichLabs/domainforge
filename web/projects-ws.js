// The Projects workspace (g p): the TUI's Projects workspace
// (internal/tui/projects*.go) over this browser's OPFS projects, on the
// shared session and the workspace frame. docs/playground.md (Projects)
// has the rules; in short:
//
//   - [1] is the worker's list, [2] the examples (init's templates); the
//     main pane shows the selected project: Overview, Settings, Files,
//     Imports (import list of the open project, read-only: imports.js).
//   - Overview of the open project is the snapshot's counts and project
//     show's generation; of another, only a walk of its directory (info),
//     never its lock and never a load as a session.
//   - Every verb is one flow of projects.js (shared with the header's
//     picker); its project is captured by name when the key is pressed and
//     the worker checks it again. Only Settings' project edit is a write
//     through the session's gate.
//   - Reads (info, files, project show) are latest-wins by the name they
//     were asked for and never hold input.
import { h, fill, oneLine, cell, $, windowed, pageFrom } from "./dom.js";
import { openForm, problemText } from "./forms.js";
import { cmd, cliOf, plural, done as doneText, envOf, cancelled } from "./session.js";
import { createFrame, act, undoActions, navActions, refused } from "./workspace.js";
import { projectsSimple } from "./projects-simple.js";
import { simple } from "./layout.js";
import { importsBody } from "./imports.js";
import { isDiskKey, NO_TOKEN, DISK_CLI } from "./projects.js";

const TABS = ["Overview", "Settings", "Files", "Imports"];
const SETTINGS = [
  ["name", "Name", "--name"],
  ["namespace", "Namespace", "--namespace"],
  ["schemaorg_version", "schema.org version", "--schemaorg-version"],
];

// size is a byte count as people read it.
function size(n) {
  if (n < 1024) return plural(n, "byte");
  if (n < 1 << 20) return (n / 1024).toFixed(1) + " KiB";
  return (n / (1 << 20)).toFixed(1) + " MiB";
}

export function createProjectsWS(ctx, P, flows) {
  const { bridge, page } = ctx;
  const wsEl = $("ws-projects");
  const W = {
    focus: "projects", // projects, examples or main
    last: "projects", // the panel last focused: what the main pane shows
    sel: "", // the selected project, by name
    cur: 0,
    win: 0,
    tsel: "", // the selected example, by template name
    tcur: 0,
    dsel: "", // the selected disk project ([3]), by key: disk:<id>
    dcur: 0,
    dwin: 0,
    tab: 0,
    setRow: 0,
    fileRow: 0,
    fileWin: 0,
    info: new Map(), // name -> {key, data | error}: another project's walk
    infoRead: null, // {name, key}
    files: new Map(), // name -> {key, data | error}
    filesRead: null, // {name, key}
    show: null, // {gen, data | error}: project show of the open project
    showRead: null, // {id, gen}
    imports: null, // {gen, data | error}: import list of the open project
    importsRead: null, // {id, gen, project}
    reads: 0, // reads started (the exit test)
    toast: "",
  };

  const visible = () => page.workspace === "projects";
  const holding = () => P.S.writing || P.S.hold > 0 || P.S.chain > 0 || P.loading || page.switching > 0;
  // names are [1]'s rows: the finished projects, then the incomplete
  // directories (only delete applies to those).
  const names = () => [...page.projects, ...page.incomplete];
  // [3]'s rows: the disk projects serve lists, by key (disk:<id>), in its
  // order; an incomplete or missing one only shows (no verb applies).
  const diskKeys = () => page.disk.map((p) => p.key);
  const diskOf = (key) => page.disk.find((p) => p.key === key) || null;
  const isDisk = (key) => isDiskKey(key);
  const isIncomplete = (name) => (isDisk(name) ? !!diskOf(name) && diskOf(name).status !== "ok" : page.incomplete.includes(name));
  const isOpen = (name) => !!name && name === page.project;
  const showsExample = () => W.last === "examples";
  const template = () => page.templates.find((t) => t.name === W.tsel) || null;
  // label is what a row, a title and a message call a project.
  const label = (name) => page.nameOf(name);
  // selected is the project the verbs act on ("" when none is listed):
  // [3]'s when it was the panel last focused, else [1]'s.
  const selected = () => (W.last === "disk" ? (diskKeys().includes(W.dsel) ? W.dsel : "") : names().includes(W.sel) ? W.sel : "");

  const F = createFrame(P, {
    el: wsEl,
    state: W,
    say: ctx.say,
    ids: { toast: "p-toast", busy: "p-busy", toolbar: "p-toolbar", button: "pb-", tab: "p-tab-", body: "p-body" },
    visible,
    actions,
    action,
    handled: handledClick,
    help: { title: "Projects", rows: () => HELP },
    focusButton: (b) => b.focus(),
    focusFallback: () => focusPanel(W.focus, true),
    decorate() {
      $("s-projects").classList.toggle("on", W.focus === "projects");
      $("s-examples").classList.toggle("on", W.focus === "examples");
      $("s-disk").classList.toggle("on", W.focus === "disk");
      $("p-main").classList.toggle("on", W.focus === "main");
    },
  });
  const toast = (t) => F.toast(t);

  // ---- selection ------------------------------------------------------------

  // anchor keeps the selection on its project by name across lists; a list
  // that lost it keeps the cursor's index (the row that took its place).
  function anchor() {
    const ns = names();
    const i = ns.indexOf(W.sel);
    if (i >= 0) W.cur = i;
    else {
      W.cur = Math.min(Math.max(W.cur, 0), Math.max(ns.length - 1, 0));
      W.sel = ns[W.cur] || "";
    }
    const ds = diskKeys();
    const k = ds.indexOf(W.dsel);
    if (k >= 0) W.dcur = k;
    else {
      W.dcur = Math.min(Math.max(W.dcur, 0), Math.max(ds.length - 1, 0));
      W.dsel = ds[W.dcur] || "";
    }
    const ts = page.templates;
    const j = ts.findIndex((t) => t.name === W.tsel);
    if (j >= 0) W.tcur = j;
    else {
      W.tcur = Math.min(Math.max(W.tcur, 0), Math.max(ts.length - 1, 0));
      W.tsel = ts[W.tcur] ? ts[W.tcur].name : "";
    }
  }

  flows.onList((o = {}) => {
    if (o.select && names().includes(o.select)) {
      W.sel = o.select;
      if (W.last === "disk") W.last = W.focus = "projects"; // a copy into this browser selects the copy
    } else if (!W.sel && page.project && !isDisk(page.project)) W.sel = page.project;
    if (!W.dsel && isDisk(page.project)) W.dsel = page.project;
    render();
  });

  // ---- reads ----------------------------------------------------------------

  // wants starts the reads the pane on screen lacks: project show for the
  // open project (once per snapshot), info for another (once per list),
  // the Files tab's listing. Never while a write or a reload is about to
  // queue (they would delay it in the worker's queue).
  function wants() {
    if (!visible() || showsExample()) return;
    const name = selected();
    if (!name || holding() || isIncomplete(name)) return;
    if (isOpen(name)) {
      if ((!W.show || W.show.gen !== P.S.gen) && (!W.showRead || W.showRead.gen !== P.S.gen) && P.S.snap) readShow();
    } else {
      const key = "l" + page.listGen;
      const have = W.info.get(name);
      if ((!have || have.key !== key) && !(W.infoRead && W.infoRead.name === name && W.infoRead.key === key)) readInfo(name, key);
    }
    if (TABS[W.tab] === "Imports" && isOpen(name) && P.S.snap) {
      if ((!W.imports || W.imports.gen !== P.S.gen) && (!W.importsRead || W.importsRead.gen !== P.S.gen)) readImports();
    }
    if (TABS[W.tab] === "Files") {
      const key = isOpen(name) ? "g" + P.S.gen : "l" + page.listGen;
      const have = W.files.get(name);
      if ((!have || have.key !== key) && !(W.filesRead && W.filesRead.name === name && W.filesRead.key === key)) readFiles(name, key);
    }
  }

  function readShow() {
    if (W.showRead) bridge.send("cancel", { target: W.showRead.id });
    const gen = P.S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", "project", "show"], files: {} });
    W.showRead = { id, gen };
    W.reads++;
    page.busy++;
    done.then((res) => {
      if (!W.showRead || W.showRead.id !== id) return; // a newer read replaced it
      W.showRead = null;
      const env = envOf(res);
      if (cancelled(env)) return;
      W.show = { gen, data: env && env.ok ? env.data : null, error: env && !env.ok ? env.problems : env ? null : [{ severity: "error", message: res.error || res.stderr || "project show failed" }] };
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // readImports runs import list on the open project, a read: latest wins
  // (a newer one, a write, another project cancels it), and a reply
  // installs only for the project and snapshot it was asked for.
  function readImports() {
    if (W.importsRead) bridge.send("cancel", { target: W.importsRead.id });
    const gen = P.S.gen;
    const project = page.project;
    const { id, done } = bridge.start("run", { argv: ["--json", "import", "list"], files: {} });
    W.importsRead = { id, gen, project };
    W.reads++;
    page.busy++;
    done.then((res) => {
      if (!W.importsRead || W.importsRead.id !== id) return; // a newer read replaced it
      W.importsRead = null;
      if (page.project !== project) return; // another project opened meanwhile
      const env = envOf(res);
      if (cancelled(env)) return;
      W.imports = { gen, data: env && env.ok ? env.data : null, error: env && !env.ok ? problemText(env.problems) : env ? "" : res.error || res.stderr || "import list failed" };
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // showImports is the More sheet's Imports: the open project's Imports tab.
  function showImports() {
    if (!page.project) return toast("No project is open: open one to see its imports");
    if (isDisk(page.project)) W.dsel = page.project;
    else W.sel = page.project;
    W.last = isDisk(page.project) ? "disk" : "projects";
    W.tab = TABS.indexOf("Imports");
    ctx.switchTo("projects");
    focusPanel("main");
    return null;
  }

  // read asks the worker for a non-run read of name (info or files); the
  // reply installs only while it is the latest asked for name and key.
  function read(kind, name, key) {
    const slot = kind === "info" ? "infoRead" : "filesRead";
    const cache = kind === "info" ? W.info : W.files;
    W[slot] = { name, key };
    W.reads++;
    page.busy++;
    const req = kind === "info" ? bridge.send("info", { project: name }) : bridge.send("files", { project: name, sizes: true });
    req.then((res) => {
      const r = W[slot];
      if (!r || r.name !== name || r.key !== key) return;
      W[slot] = null;
      cache.set(name, { key, data: res.ok ? res : null, error: res.ok ? "" : res.error || "it failed" });
    }).finally(() => {
      page.busy--;
      render();
    });
  }
  const readInfo = (name, key) => read("info", name, key);
  const readFiles = (name, key) => read("files", name, key);

  // writing: a write or a reload is about to queue; the run in flight is
  // cancelled and asked again after.
  function writing() {
    if (W.showRead) {
      bridge.send("cancel", { target: W.showRead.id });
      W.showRead = null;
    }
    if (W.importsRead) {
      bridge.send("cancel", { target: W.importsRead.id });
      W.importsRead = null;
    }
  }

  // ---- render ---------------------------------------------------------------

  function render() {
    anchor();
    wants();
    if (!visible()) return;
    if (simple()) PS.draw();
    renderProjects();
    renderExamples();
    renderDisk();
    renderMain();
    F.chrome();
  }

  // renderDisk is [3], On this machine: the projects domainforge serve
  // --project serves, by name, with their state; without the token it says
  // how to get one (and nothing was sent).
  function renderDisk() {
    const ul = $("l-disk");
    const ds = diskKeys();
    $("n-disk").textContent = ds.length ? String(ds.length) : "";
    const { start, rows } = windowed({
      n: ds.length, cur: W.dcur, win: W.dwin, up: $("u-disk"), down: $("m-disk"), draw: diskRow,
      onPage: (d) => { W.dcur = pageFrom(d, W.dwin, diskKeys().length); W.dwin = W.dcur; W.dsel = diskKeys()[W.dcur] || ""; render(); },
    });
    W.dwin = start;
    if (!ds.length) rows.push(h("li", { class: "empty", role: "presentation", id: "disk-empty" }, diskEmpty()));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", ds.length && W.last === "disk" ? "pd-" + W.dcur : "");
  }

  function diskEmpty() {
    if (!page.diskToken) return NO_TOKEN;
    if (page.diskError) return "The files API could not be read: " + oneLine(page.diskError, 300);
    return "domainforge serve serves no project directory: start it with --project DIR to model one here.";
  }

  // diskState is a disk project's state as a row and a card say it.
  function diskState(p) {
    if (p.status !== "ok") return p.status;
    if (isOpen(p.key)) return page.writable ? "open" : "open, read-only";
    if (p.held) return "open in another tab";
    return "";
  }

  function diskRow(i) {
    const p = page.disk[i];
    const on = p.key === W.dsel && W.last === "disk";
    const st = diskState(p);
    const li = h("li", { role: "option", id: "pd-" + i, "data-disk": p.key, "aria-selected": on ? "true" : "false", class: "row" + (on ? " on" : "") + (p.status !== "ok" ? " incomplete" : "") },
      h("span", { class: "glyph mono", "aria-hidden": "true" }, isOpen(p.key) ? "●" : p.status !== "ok" ? "!" : "·"),
      cell(p.name || "a project on disk", "grow strong"),
      h("span", { class: "dim mono" }, plural(p.files, "file") + " · " + size(p.bytes)),
      st ? h("span", { class: "dim" }, st) : null);
    li.setAttribute("aria-label", oneLine(p.name || "a project on disk") + ", on disk" + (st ? ", " + st : ""));
    li.onclick = () => clickDisk(p.key);
    return li;
  }

  function renderProjects() {
    const ul = $("l-projects");
    const ns = names();
    $("n-projects").textContent = ns.length ? String(ns.length) : "";
    const { start, rows } = windowed({
      n: ns.length, cur: W.cur, win: W.win, up: $("u-projects"), down: $("m-projects"), draw: projectRow,
      onPage: (d) => { W.cur = pageFrom(d, W.win, names().length); W.win = W.cur; W.sel = names()[W.cur] || ""; render(); },
    });
    W.win = start;
    if (!ns.length) rows.push(h("li", { class: "empty", role: "presentation" }, page.error ? "The engine failed: reload the page." : "No projects in this browser yet: n creates one, or pick an example in [2]."));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", ns.length && !showsExample() ? "pp-" + W.cur : "");
  }

  function projectRow(i) {
    const name = names()[i];
    const on = name === W.sel;
    const open = isOpen(name);
    const bad = isIncomplete(name);
    const li = h("li", { role: "option", id: "pp-" + i, "data-project": name, "aria-selected": on ? "true" : "false", class: "row" + (on && !showsExample() ? " on" : "") + (bad ? " incomplete" : "") },
      h("span", { class: "glyph mono", "aria-hidden": "true" }, open ? "●" : bad ? "!" : "·"),
      cell(name, "grow strong"),
      open ? h("span", { class: "dim" }, page.writable ? "open" : "open, read-only") : bad ? h("span", { class: "dim" }, "incomplete") : null);
    li.setAttribute("aria-label", oneLine(name) + (open ? (page.writable ? ", open" : ", open read-only") : bad ? ", incomplete" : ""));
    li.onclick = () => clickProject(name);
    return li;
  }

  function renderExamples() {
    const ul = $("l-examples");
    const ts = page.templates;
    const rows = ts.map((t, i) => {
      const on = t.name === W.tsel && showsExample();
      const li = h("li", { role: "option", id: "pe-" + i, "data-template": t.name, "aria-selected": on ? "true" : "false", class: "row" + (on ? " on" : "") },
        cell(t.title || t.name, "strong"), h("span", { class: "dim grow" }, oneLine(t.summary || "", 120)));
      li.setAttribute("aria-label", oneLine(t.title || t.name) + ": " + oneLine(t.summary || ""));
      li.onclick = () => clickExample(t.name);
      return li;
    });
    if (!ts.length) rows.push(h("li", { class: "empty", role: "presentation" }, "Loading the examples…"));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", ts.length && showsExample() ? "pe-" + W.tcur : "");
  }

  const tabButton = (i) => F.tabButton(i);

  function renderMain() {
    const t = showsExample() ? template() : null;
    const name = selected();
    $("p-title").textContent = t ? oneLine(t.title || t.name) : name ? oneLine(label(name)) : "Projects";
    const chips = [];
    if (t) chips.push(h("span", { class: "chip kind" }, "example"));
    else if (name && isDisk(name) && isIncomplete(name)) chips.push(h("span", { class: "chip kind" }, "on disk"), h("span", { class: "chip lock" }, diskOf(name).status));
    else if (name && isDisk(name) && !isOpen(name)) chips.push(h("span", { class: "chip kind" }, "on disk"), diskOf(name).held ? h("span", { class: "chip lock" }, "open in another tab") : null);
    else if (name && isIncomplete(name)) chips.push(h("span", { class: "chip lock" }, "incomplete"));
    else if (name && isOpen(name)) chips.push(h("span", { class: "chip kind" }, "open"), page.writable ? null : h("span", { class: "chip lock" }, "read-only"));
    else if (name) {
      const inf = W.info.get(name);
      if (inf && inf.data && inf.data.held) chips.push(h("span", { class: "chip lock" }, "open in another tab"));
    }
    fill($("p-chips"), ...chips);
    const tabs = $("p-tabs");
    const shown = t || !name || isIncomplete(name) ? ["Overview"] : TABS;
    if (W.tab >= shown.length) W.tab = 0;
    const a0 = document.activeElement;
    const tabFocus = a0 && tabs.contains(a0) ? a0.id : "";
    fill(tabs, ...shown.map((label, i) => {
      const b = tabButton(i);
      b.textContent = label;
      b.classList.toggle("on", i === W.tab);
      b.setAttribute("aria-selected", i === W.tab ? "true" : "false");
      b.tabIndex = i === W.tab ? 0 : -1;
      b.onclick = () => { W.tab = i; render(); };
      return b;
    }));
    if (tabFocus) $(tabFocus)?.focus({ preventScroll: true });
    const body = $("p-body");
    const keep = document.activeElement && body.contains(document.activeElement) ? document.activeElement.id : "";
    fill(body, ...(t ? exampleBody(t) : !name ? emptyBody() : TABS[W.tab] === "Settings" ? settingsBody(name) : TABS[W.tab] === "Files" ? filesBody(name) : TABS[W.tab] === "Imports" ? importsTab(name) : overviewBody(name)));
    if (keep && $(keep)) $(keep).focus({ preventScroll: true });
  }

  function emptyBody() {
    return [h("p", { class: "muted" }, page.projects.length ? "Pick a project in [1]." : "No projects in this browser yet. n creates a blank one; an example in [2] (enter) creates one from it. Import (in the header) brings in a zip or an apply document.")];
  }

  function exampleBody(t) {
    const contains = Array.isArray(t.contains) ? t.contains : [];
    return [
      h("p", {}, oneLine(t.summary || "", 1000)),
      contains.length ? h("ul", { class: "also" }, contains.slice(0, 50).map((c) => h("li", {}, oneLine(String(c), 300)))) : null,
      h("p", { class: "muted" }, "n or enter creates a project from it: ", h("code", {}, cliOf(cmd(["init"], ["NAME"], [["--template", t.name]])))),
    ];
  }

  function rowsDl(rows) {
    return h("dl", { class: "pkv" }, rows.filter(Boolean).map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));
  }

  function lastOpened(name) {
    const at = flows.lastOpened(name);
    if (!at) return "never in this browser";
    const d = new Date(at);
    return Number.isNaN(d.getTime()) ? "unknown" : d.toLocaleString();
  }

  // where is a project's Directory row: never a path on disk.
  const where = (name) => (isDisk(name) ? "on disk, served by domainforge serve --project" : "/projects/" + name);

  function overviewBody(name) {
    if (isDisk(name) && isIncomplete(name)) {
      const p = diskOf(name);
      return [
        rowsDl([["Project name", oneLine(p.name)], ["Directory", where(name)], ["State", p.status]]),
        h("p", {}, p.status === "incomplete" ? "Its directory has no domainforge.yaml: it cannot open here (domainforge init in it, with the CLI, makes it a project)." : "Its directory is gone, or is no longer the one serve opened at its start: it cannot open. Restart domainforge serve to serve it again."),
      ];
    }
    if (isIncomplete(name)) {
      return [
        h("p", {}, "/projects/" + name + " is no finished project: it has no domainforge.yaml, or an import, duplicate or rename into it did not finish (its tab closed)."),
        h("p", { class: "muted" }, "It cannot open. d deletes it (type its name), which frees the name."),
      ];
    }
    if (isOpen(name)) {
      const snap = P.S.snap;
      if (!snap) return [h("p", { class: "muted" }, "Loading the project…")];
      if (snap.failed) return [h("p", { class: "error-text" }, "The project does not load: " + problemText(snap.failed))];
      const d = snap.doc;
      let objects = 0;
      for (const c of d.contexts) objects += (c.objects || []).length;
      const errs = snap.problems.filter((p) => p.severity === "error").length;
      const warns = snap.problems.filter((p) => p.severity === "warning").length;
      const s = W.show && W.show.gen === P.S.gen ? W.show : null;
      let gen = "…";
      let gens = "…";
      if (s && s.data) {
        gen = s.data.generation ? plural(s.data.generation.files, "generated file") + " in gen/.manifest" : "never generated (Generate, g o, writes them)";
        gens = (s.data.generators || []).map((g) => g.name + (g.enabled ? " on" : " off")).join(", ") || "none";
      } else if (s && s.error) gen = gens = problemText(s.error);
      const pr = (d.project || {});
      return [rowsDl([
        ["Project name", oneLine(pr.name || "")],
        ["Directory", where(name)],
        ["State", page.writable ? "open in this tab" : "open read-only: another tab holds it"],
        ["Contexts", String(d.contexts.length)],
        ["Objects", String(objects)],
        ["Terms", String(d.glossary.length)],
        ["Requirements", String(d.requirements.length)],
        ["Problems", plural(errs, "error") + ", " + plural(warns, "warning") + (errs + warns ? " (! lists them)" : "")],
        ["Generate", gen],
        ["Generators", gens],
        ["Last opened", lastOpened(name)],
      ])];
    }
    const inf = W.info.get(name);
    if (!inf) return [h("p", { class: "muted" }, "Reading its directory…")];
    if (inf.error) return [h("p", { class: "error-text" }, oneLine(inf.error, 1000))];
    const x = inf.data;
    if (isDisk(name)) {
      return [
        rowsDl([
          ["Project name", oneLine(x.name || "")],
          ["Directory", where(name)],
          ["State", x.status],
          ["Files", String(x.files)],
          ["Size", size(x.bytes)],
          ["Lock", x.held ? "open in another tab of this browser (this tab would open it read-only)" : "no tab of this browser has it open"],
          ["Last opened", lastOpened(name)],
        ]),
        h("p", { class: "muted" }, "Only what serve's list says: its model is read when it opens (o). x exports it as a .zip, c copies it into this browser; rename, delete and duplicate are CLI only."),
      ];
    }
    return [
      rowsDl([
        ["Directory", "/projects/" + name],
        ["Files", String(x.files)],
        ["Size", size(x.bytes)],
        ["domainforge.yaml", x.yaml ? "yes" : "no"],
        ["Lock", x.held ? "open in another tab (its writes are that tab's)" : "no tab has it open"],
        ["Last opened", lastOpened(name)],
      ]),
      h("p", { class: "muted" }, "Only what its directory says: its model is read when it opens (o). Nothing here takes its lock."),
    ];
  }

  // settings are the open project's settings from the snapshot.
  const settings = () => (P.S.snap && P.S.snap.doc.project) || {};

  function settingsBody(name) {
    if (!isOpen(name)) return [h("p", { class: "muted" }, "Settings change the open project (project edit): open " + oneLine(label(name)) + " first (o).")];
    const s = settings();
    W.setRow = Math.min(Math.max(W.setRow, 0), SETTINGS.length - 1);
    const tbody = h("tbody", {}, SETTINGS.map(([key, label], i) => {
      const tr = h("tr", { id: "ps-" + i, role: "row", class: "row" + (i === W.setRow ? " on" : ""), "aria-selected": i === W.setRow ? "true" : "false", "data-key": key },
        h("td", { class: "strong", role: "gridcell" }, label), h("td", { class: "mono", role: "gridcell" }, oneLine(String(s[key] ?? ""))));
      tr.onclick = () => { W.setRow = i; W.focus = "main"; render(); };
      tr.ondblclick = () => editSettings();
      return tr;
    }));
    const btn = h("button", { type: "button", class: "btn small", id: "p-edit", "data-action": "edit" }, "Edit settings", " ", h("span", { class: "key" }, "e"));
    const why = P.blocked();
    if (why) {
      btn.disabled = true;
      btn.title = why;
    }
    btn.onclick = () => editSettings();
    return [
      h("table", { class: "settings", id: "p-settings", role: "grid", tabindex: "0", "aria-readonly": "true", "aria-label": "Project settings: e edits", "aria-activedescendant": "ps-" + W.setRow }, tbody),
      h("p", {}, btn),
      h("p", { class: "muted small" }, "One project edit with what changed; a namespace change rewrites every meta URI (identities stay). Undo (u) puts it back."),
    ];
  }

  function importsTab(name) {
    if (!isOpen(name)) return [h("p", { class: "muted" }, "Imports are the open project's (import list): open " + oneLine(label(name)) + " first (o).")];
    const have = W.imports;
    return importsBody(have, !!have && have.gen !== P.S.gen);
  }

  function filesBody(name) {
    const have = W.files.get(name);
    if (!have) return [h("p", { class: "muted" }, "Listing its files…")];
    if (have.error) return [h("p", { class: "error-text" }, oneLine(have.error, 1000))];
    const fs = have.data.files || [];
    const total = fs.reduce((a, f) => a + f.size, 0);
    W.fileRow = Math.min(Math.max(W.fileRow, 0), Math.max(fs.length - 1, 0));
    const up = h("button", { type: "button", class: "btn plain more", id: "u-pfiles" });
    const down = h("button", { type: "button", class: "btn plain more", id: "m-pfiles" });
    const { start, rows } = windowed({
      n: fs.length, cur: W.fileRow, win: W.fileWin, up, down,
      draw: (i) => h("li", { role: "option", id: "pf-" + i, class: "row" + (i === W.fileRow ? " on" : ""), "aria-selected": i === W.fileRow ? "true" : "false", "data-path": fs[i].path },
        cell(fs[i].path, "grow"), h("span", { class: "dim mono" }, size(fs[i].size))),
      onPage: (d) => { W.fileRow = pageFrom(d, W.fileWin, fs.length); W.fileWin = W.fileRow; render(); },
    });
    W.fileWin = start;
    const ul = h("ul", { class: "rows", role: "listbox", id: "p-files", tabindex: "0", "aria-label": "Files of " + oneLine(label(name)), "aria-activedescendant": fs.length ? "pf-" + W.fileRow : "" }, ...rows);
    return [h("p", { class: "muted small" }, plural(fs.length, "file") + ", " + size(total) + " (temp files of a write in flight left out)"), up, ul, down];
  }

  // ---- verbs ----------------------------------------------------------------

  // need says why a verb that acts on the selected project cannot ("" when
  // it can), and gives the name captured now.
  function need() {
    const why = flows.switching();
    if (why) return { why };
    const name = selected();
    if (!name) return { why: "No project selected: pick one in [1]" };
    return { why: "", name };
  }

  // verb runs f on the selected project; on an incomplete directory only
  // delete (any: true) applies.
  function verb(f, any = false) {
    const { why, name } = need();
    if (why) return toast(why);
    // A disk project's refusals are the flows' (CLI only; not ok on disk).
    if (!any && isIncomplete(name) && !isDisk(name)) return toast(name + " is incomplete: it cannot open, duplicate, rename or export; d deletes it");
    return f(name);
  }

  function openSel() {
    if (showsExample()) return newFrom();
    return verb((name) => (isOpen(name) ? toast(label(name) + " is open already") : flows.openProject(name)));
  }

  function newFrom() {
    const t = showsExample() ? template() : null;
    return flows.newProject(t ? t.name : null);
  }

  // editSettings is e: one project edit with only the changed flags,
  // through the session's write gate. It refuses at submit when the
  // settings changed since the form opened (another tab, the bar).
  function editSettings() {
    const name = selected();
    if (!isOpen(name)) return toast("Open " + (name || "a project") + " first (o): Settings change the open project");
    if (refused(P, toast)) return null;
    const was = { ...settings() };
    const project = page.project;
    openForm({
      title: "Settings of " + name,
      submitLabel: "Save",
      fields: SETTINGS.map(([key, label]) => ({ name: key, label, value: String(was[key] ?? ""), focus: key === SETTINGS[W.setRow][0] })),
      onSubmit: async (v, form) => {
        if (page.project !== project) return { error: "Another project is open now: nothing was changed" };
        const now = settings();
        const moved = SETTINGS.find(([k]) => String(now[k] ?? "") !== String(was[k] ?? ""));
        if (moved) return { error: "The " + moved[1] + " changed since this form opened (it is " + oneLine(String(now[moved[0]] ?? "")) + " now): close and edit again" };
        const flags = [];
        for (const [k, , flag] of SETTINGS) if (v[k] !== form.initial[k]) flags.push([flag, v[k]]);
        if (!flags.length) return true; // nothing changed: nothing sent
        const r = await P.write(cmd(["project", "edit"], [], flags));
        if (r.refused) return { error: r.refused };
        if (!r.ok) return { problems: r.problems };
        toast(doneText("updated the project's settings", r.problems));
        return true;
      },
      onDone: () => focusPanel("main"),
    });
    return null;
  }

  // ---- keys -----------------------------------------------------------------

  function action(k) {
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "1": return { run: () => focusPanel("projects") };
      case "2": return { run: () => focusPanel("examples") };
      case "3": return { run: () => focusPanel("disk") };
      case "4": return { run: () => focusPanel("main") };
      case "c": return { run: () => verb(flows.copyProject) };
      case "[": return { run: () => switchTab(-1) };
      case "]": return { run: () => switchTab(1) };
      case "Enter": case "l": return { run: enterKey };
      case "Escape": case "h": return W.focus === "main" ? { run: () => focusPanel(W.last) } : null;
      case "n": return { run: newFrom };
      case "o": return { run: openSel };
      case "D": return { run: () => verb(flows.duplicateProject) };
      case "r": return { run: () => verb(flows.renameProject) };
      case "d": return { run: () => verb(flows.deleteProject, true) };
      case "x": return { run: () => verb(flows.exportProject) };
      case "e": return { run: editSettings };
      case "u": return { write: true, run: () => P.undoRedo(false) };
      case "U": return { write: true, run: () => P.undoRedo(true) };
      case "!": return { run: () => ctx.openProblems() };
      case ":": return { run: () => F.openPalette() };
      case "?": return { run: () => F.openHelp() };
    }
    return null;
  }

  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

  function enterKey() {
    if (W.focus === "examples") return newFrom();
    if (W.focus === "projects" || W.focus === "disk") return openSel();
    if (TABS[W.tab] === "Settings") return editSettings();
    return null;
  }

  function move(d) {
    const clamp = (v, n) => Math.min(Math.max(v, 0), Math.max(n - 1, 0));
    if (W.focus === "projects") {
      W.cur = clamp(W.cur + d, names().length);
      W.sel = names()[W.cur] || "";
    } else if (W.focus === "disk") {
      W.dcur = clamp(W.dcur + d, diskKeys().length);
      W.dsel = diskKeys()[W.dcur] || "";
    } else if (W.focus === "examples") {
      W.tcur = clamp(W.tcur + d, page.templates.length);
      W.tsel = page.templates[W.tcur] ? page.templates[W.tcur].name : "";
    } else if (TABS[W.tab] === "Settings") {
      W.setRow = clamp(W.setRow + d, SETTINGS.length);
    } else if (TABS[W.tab] === "Files") {
      const have = W.files.get(selected());
      W.fileRow = clamp(W.fileRow + d, have && have.data ? have.data.files.length : 0);
    }
    render();
  }

  function switchTab(d) {
    const n = showsExample() || !selected() ? 1 : TABS.length;
    W.tab = (W.tab + d + n) % n;
    render();
  }

  function focusPanel(p, quiet = false) {
    W.focus = p;
    if (p !== "main") {
      W.last = p;
      W.tab = Math.min(W.tab, p === "examples" ? 0 : TABS.length - 1);
    }
    if (!quiet) render();
    if (p === "projects") $("l-projects").focus();
    else if (p === "examples") $("l-examples").focus();
    else if (p === "disk") $("l-disk").focus();
    else ($("p-files") || $("p-settings") || $("p-body")).focus();
  }

  function clickDisk(key) {
    W.dsel = key;
    W.focus = "disk";
    W.last = "disk";
    render();
    $("l-disk").focus();
  }

  function clickProject(name) {
    W.sel = name;
    W.focus = "projects";
    W.last = "projects";
    render();
    $("l-projects").focus();
  }

  function clickExample(name) {
    W.tsel = name;
    W.focus = "examples";
    W.last = "examples";
    W.tab = 0;
    render();
    $("l-examples").focus();
  }

  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#l-projects li.row, #l-examples li.row, #l-disk li.row, #p-tabs [role=tab], #p-settings tr, #p-files li.row")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // ---- help, palette, actions -----------------------------------------------

  const HELP = [
    ["1 2 3 4", "focus Projects in this browser, Examples, On this machine (serve --project), the main pane"], ["j k ↑ ↓", "move"], ["< >", "first, last"], ["enter l", "open the project; on an example, create from it; Settings: edit"],
    ["esc h", "back to the panel"], ["[ ]", "previous, next tab: Overview, Settings, Files, Imports (read-only: import add|rm|pin are CLI only)"],
    ["n", "new project (blank; from the example in [2])"], ["o", "open the project"], ["D", "duplicate (project duplicate: new identities)"], ["r", "rename its directory"],
    ["d", "delete (type its name)"], ["x", "export .zip"], ["c", "copy a project on disk into this browser (rename, delete and duplicate of one are CLI only)"], ["e", "Settings: edit the open project's name, namespace, schema.org version"], ["u U", "undo, redo (Settings)"],
    ["!", "problems"], [":", "command palette"], [";", "focus the command bar"], ["g p  g d  g s  g f  g o  g l", "Projects, Domain, Schema, Flows, Generate, Log"], ["?", "this help"],
  ];

  function actions() {
    const name = selected();
    const t = showsExample() ? template() : null;
    const busy = () => flows.switching();
    const onSel = () => busy() || (name ? "" : "No project selected");
    const cliOnly = () => (isDisk(name) ? DISK_CLI(label(name)) : "");
    return [
      act({ id: "new", key: "n", toolbar: true, title: () => (t ? "New from " + (t.title || t.name) : "New project"), cli: () => cliOf(cmd(["init"], ["NAME"], t ? [["--template", t.name]] : [])), enabled: busy, run: newFrom }),
      act({ id: "open", key: "o", toolbar: () => !t, title: () => "Open", cli: () => "", enabled: () => onSel() || (isOpen(name) ? name + " is open already" : ""), run: openSel }),
      act({ id: "duplicate", key: "D", toolbar: () => !t && !isDisk(name), title: () => "Duplicate", cli: () => (name && !isDisk(name) ? flows.duplicateLine(name, name + "-copy", "") : ""), enabled: () => onSel() || cliOnly(), run: () => verb(flows.duplicateProject) }),
      act({ id: "rename", key: "r", toolbar: () => !t && !isDisk(name), title: () => "Rename", cli: () => "", enabled: () => onSel() || cliOnly() || (isOpen(name) && !page.writable ? "Read-only: another tab holds it" : ""), run: () => verb(flows.renameProject) }),
      act({ id: "delete", key: "d", toolbar: () => !t && !isDisk(name), title: () => "Delete", cli: () => "", enabled: () => onSel() || cliOnly(), run: () => verb(flows.deleteProject, true) }),
      act({ id: "export", key: "x", toolbar: () => !t, title: () => "Export .zip", cli: () => "", enabled: () => onSel() || flows.diskRefusal(name), run: () => verb(flows.exportProject) }),
      act({ id: "copy", key: "c", toolbar: () => !t && isDisk(name), title: () => "Copy into this browser", cli: () => "", enabled: () => onSel() || (isDisk(name) ? flows.diskRefusal(name) : "Copy into this browser is for a project on disk"), run: () => verb(flows.copyProject) }),
      act({ id: "edit", key: "e", write: true, toolbar: () => !t && TABS[W.tab] === "Settings", title: () => "Edit settings", cli: () => cliOf(cmd(["project", "edit"], [], [["--name", "NAME"]])), enabled: () => (isOpen(name) ? "" : "Settings change the open project: open it first"), run: editSettings }),
      ...undoActions(P),
      ...TABS.map((label, i) => act({ id: "tab-" + i, key: "", title: () => "Show " + label, run: () => { W.tab = i; focusPanel("main"); } })),
      ...navActions(ctx, { help: () => F.openHelp(), projects: false }),
    ];
  }

  // ---- wiring ---------------------------------------------------------------

  // A focus change while a pointer is down only restyles: rebuilding the
  // rows between the press and its click would lose the click (the
  // click's own handler renders). The render it skipped runs when the
  // pointer is up.
  let pointerDown = false;
  let deferred = false;
  wsEl.addEventListener("pointerdown", () => { pointerDown = true; }, true);
  const up = () => {
    pointerDown = false;
    if (!deferred) return;
    deferred = false;
    setTimeout(render, 0); // after the click
  };
  for (const ev of ["pointerup", "pointercancel"]) window.addEventListener(ev, up, true);
  window.addEventListener("blur", up);
  const focusList = (p) => {
    if (W.focus === p && W.last === p) return;
    W.focus = p;
    W.last = p;
    if (p === "examples") W.tab = 0;
    if (pointerDown) {
      deferred = true;
      F.chrome();
    } else render();
  };
  $("l-projects").addEventListener("focus", () => focusList("projects"));
  $("l-examples").addEventListener("focus", () => focusList("examples"));
  $("l-disk").addEventListener("focus", () => focusList("disk"));
  $("p-body").addEventListener("focusin", () => { if (W.focus !== "main") { W.focus = "main"; F.chrome(); } });
  $("p-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    ev.preventDefault();
    ev.stopPropagation();
    // The busy rule: ignored and counted, never queued.
    if (P.busy()) return P.ignoreOne();
    switchTab(ev.key === "ArrowRight" ? 1 : -1);
    $("p-tab-" + W.tab)?.focus();
    ev.preventDefault();
    ev.stopPropagation();
  });

  // reset: another project opened (or none). The list and the selection
  // are the browser's, not the project's: they stay; the open project's
  // reads go.
  function reset() {
    if (W.showRead) bridge.send("cancel", { target: W.showRead.id });
    if (W.importsRead) bridge.send("cancel", { target: W.importsRead.id });
    W.show = null;
    W.showRead = null;
    W.imports = null;
    W.importsRead = null;
    W.files.clear();
    W.filesRead = null;
    W.info.clear();
    W.infoRead = null;
    F.idle(); // the session's ignored count went with it
  }

  // Simplified's cards (projects-simple.js): the same verbs.
  const PS = projectsSimple({ W, P, page, flows, ctx, render, verb, focusPanel, names, isOpen, isIncomplete, diskKeys, diskOf, clickDisk });

  const view = P.view({
    render,
    chrome: () => F.chrome(),
    reset,
    toast,
    writing,
    idle: () => F.idle(),
  });

  return {
    view,
    key,
    ignore,
    render,
    toast,
    shown() { render(); },
    showImports,
    focus() { focusPanel(W.focus === "main" ? "main" : W.last, true); },
    get state() {
      const inf = W.info.get(selected());
      const fl = W.files.get(selected());
      return {
        focus: W.focus, last: W.last, sel: selected(), example: showsExample() ? W.tsel : "", tab: TABS[W.tab],
        projects: [...names()], disk: diskKeys(), dsel: W.dsel, toast: W.toast, reads: W.reads, ignored: P.ignored,
        info: inf && inf.data ? { files: inf.data.files, bytes: inf.data.bytes, yaml: inf.data.yaml, held: inf.data.held } : null,
        files: fl && fl.data ? fl.data.files.map((f) => f.path) : null,
        show: W.show && W.show.data ? { gen: W.show.gen, generation: W.show.data.generation || null } : null,
        imports: W.imports ? { gen: W.imports.gen, error: W.imports.error || "", list: ((W.imports.data && W.imports.data.imports) || []).map((v) => ({ name: v.name, path: v.path, status: v.status, state: v.state, message: v.message, uses: (v.uses || []).map((u) => u.as + " " + u.name + " by " + ((u.by && u.by.label) || "")) })) } : null,
        importsReading: W.importsRead ? W.importsRead.id : 0,
        settled: !W.showRead && !W.importsRead && !W.infoRead && !W.filesRead && !flows.listing && page.switching === 0,
      };
    },
  };
}
