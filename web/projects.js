// The project flows (docs/playground.md, Projects): open, create (blank or
// from an example), duplicate, rename, delete and export, each one flow
// shared by the Projects workspace (projects-ws.js: its keys, toolbar and
// palette) and the header's picker (the project button's dialog), so there
// is no second implementation. Every flow is a worker request or a core
// op, runs as a switch span (while it is in flight every write and
// workspace key is busy and the command bar refuses, so nothing typed
// meanwhile lands on the project it opens; the worker refuses a request
// for the old one too), names its project as it was captured when the
// verb was invoked, and the worker checks it again when it runs (gone:
// refused with a notice, and the list reloads).
// ctx: bridge, page, store, session, notice, run (the command bar's),
// showStatus, refreshCounts, setLast, log, openExport (app.js).
import { quote, cliOf, cmd } from "./session.js";
import { $, h, oneLine } from "./dom.js";
import { openForm } from "./forms.js";

// A project directory's name, as opfs.js's NAME and the bridge's otherDir
// (internal/bridge/testdata/project-dirs.json pins the three together).
const NAME = /^[a-z0-9][a-z0-9._-]{0,63}$/;
export const isProjectName = (name) => NAME.test(String(name));
// INCOMPLETE: the worker's words for a name an incomplete directory holds.
const INCOMPLETE = (name) => name + " is an incomplete project directory (no domainforge.yaml, or an import, duplicate or rename that did not finish): delete it in Projects (d) first, or choose another name";
const NAME_RULE = "A project name is lower case letters, digits and . _ -, up to 64 characters.";
// Disk projects (serve --project): keyed disk:<id>; no OPFS name has a colon.
export const isDiskKey = (key) => /^disk:[0-9a-f]{16}$/.test(String(key));
// NO_TOKEN: the page has no files token (docs/playground.md, The token).
export const NO_TOKEN = "No disk projects here: to model a project directory on disk, start domainforge serve --project DIR and open the URL it prints (it carries this launch's token after #t=).";
// DISK_CLI: the verbs a disk project does not have in the page.
export const DISK_CLI = (name) => name + " is a project on disk: rename, delete and duplicate are CLI only (domainforge project …). Here it opens, exports .zip (x) and copies into this browser (c).";

export function createProjects(ctx) {
  const { bridge, page, store, session, notice } = ctx;
  const listeners = [];

  // ---- last opened (per viewer) ---------------------------------------------

  // opened is when this viewer last opened each project (localStorage,
  // which may be missing: then this session only). A Map: project names
  // are data.
  const opened = new Map();
  function readOpened() {
    opened.clear();
    try {
      const raw = store.get("projects.opened", []);
      if (Array.isArray(raw)) for (const x of raw.slice(0, 1000)) if (Array.isArray(x) && typeof x[0] === "string" && typeof x[1] === "string") opened.set(x[0], x[1]);
    } catch { /* none kept */ }
  }
  readOpened();
  // changeOpened reads the stored map again first (another tab of this
  // viewer may have changed it), applies f, and stores it.
  function changeOpened(f) {
    readOpened();
    if (f(opened) !== false) store.set("projects.opened", [...opened]);
  }
  const touch = (name) => changeOpened((m) => { m.set(name, new Date().toISOString()); });

  // ---- the list -------------------------------------------------------------

  // loadProjects reloads the list (the picker's rows and the workspace's
  // [1]): one at a time; asks meanwhile make one more after it.
  let listing = null;
  let listAgain = false;
  function loadProjects() {
    if (listing) {
      listAgain = true;
      return listing;
    }
    page.busy++;
    listing = (async () => {
      do {
        listAgain = false;
        await loadOnce();
      } while (listAgain);
    })().finally(() => {
      listing = null;
      page.busy--;
    });
    return listing;
  }

  async function loadOnce() {
    const res = await bridge.send("list");
    if (res.ok) {
      page.projects = res.projects;
      page.incomplete = Array.isArray(res.incomplete) ? res.incomplete : [];
      page.disk = Array.isArray(res.disk) ? res.disk : [];
      page.diskError = String(res.diskError || "");
      page.diskToken = !!res.diskToken;
      page.listGen++;
      ctx.showStatus(res);
    }
    renderPicker(res);
    for (const f of listeners) f();
  }

  function renderPicker(res) {
    const list = $("project-list");
    list.replaceChildren();
    if (!res.ok && (res.fatal || page.error)) {
      // The engine is gone: say so, not "no projects".
      list.append(h("li", { class: "empty failed" }, "The engine failed (" + (res.error || page.error) + "): reload the page to see your projects."));
      return;
    }
    if (page.projects.length === 0) list.append(h("li", { class: "empty" }, "No projects yet: create one below."));
    for (const name of page.projects) {
      const label = h("span", { class: "grow" }, name + (name === page.project ? (page.writable ? "  (open)" : "  (open, read-only)") : ""));
      const openBtn = h("button", { type: "button", class: "btn plain small", "data-action": "open" }, "Open");
      openBtn.onclick = () => openProject(name);
      const rm = h("button", { type: "button", class: "btn plain small", "data-action": "remove" }, "Remove");
      rm.onclick = () => {
        $("projects").close();
        deleteProject(name);
      };
      const li = h("li", { class: name === page.project ? "current" : "", "data-project": name }, label, openBtn, rm);
      list.append(li);
    }
    // Disk projects: open only (copy and export are the Projects
    // workspace's); never removed from here.
    const dl = $("disk-list");
    dl.replaceChildren();
    if (!page.disk.length) dl.append(h("li", { class: "empty" }, diskEmpty()));
    for (const p of page.disk) {
      const open = p.key === page.project;
      const label = h("span", { class: "grow" }, oneLine(p.name || "a project on disk") + (open ? (page.writable ? "  (open)" : "  (open, read-only)") : p.status !== "ok" ? "  (" + p.status + ")" : p.held ? "  (open in another tab)" : ""));
      const li = h("li", { class: open ? "current" : "", "data-disk": p.key }, label);
      if (p.status === "ok") {
        const b = h("button", { type: "button", class: "btn plain small", "data-action": "open" }, "Open");
        b.onclick = () => openProject(p.key);
        li.append(b);
      }
      dl.append(li);
    }
  }

  // diskEmpty is why no disk project is listed.
  function diskEmpty() {
    if (!page.diskToken) return NO_TOKEN;
    if (page.diskError) return "The files API could not be read: " + oneLine(page.diskError, 300);
    return "domainforge serve serves no project directory (start it with --project DIR).";
  }

  // ---- the gate -------------------------------------------------------------

  // switching says why a project verb cannot start now ("" when it can):
  // a switch or another project verb in flight, or a write or reload of
  // the session (it would land on the project the verb changes). The verbs
  // work with no project open and in a read-only tab: this, not the
  // session's blocked(), is their gate.
  function switching() {
    if (page.error) return "The engine failed: reload the page";
    if (page.switching > 0) return "Busy: another project is opening; try again when it has";
    if (!session.busy()) return "";
    return "Busy: a write is in flight; try again when it lands";
  }

  // switchSpan runs a project verb: while it is in flight every write and
  // workspace key is busy and the command bar refuses.
  async function switchSpan(fn) {
    ctx.lockNotice(); // a refusal an earlier verb left is not this one's
    page.switching++;
    page.busy++;
    session.chromeAll();
    try {
      return await fn();
    } finally {
      page.busy--;
      page.switching--;
      session.renderAll();
    }
  }

  // report says what a verb did or why it was refused: the toast of the
  // workspace on screen, and the notice for a refusal.
  function report(text, failed = false) {
    if (failed) notice(text);
    session.toast(text);
    ctx.say(text);
  }

  // refuse is a verb refused up front: why, and nothing sent.
  function refuse(why) {
    report(why, true);
    return why;
  }

  // ---- open -----------------------------------------------------------------

  function openProject(name) {
    const why = switching() || diskRefusal(name);
    if (why) return Promise.resolve(refuse(why));
    return switchSpan(() => openProjectNow(name));
  }

  async function openProjectNow(name) {
    const res = await bridge.send("open", { project: name });
    if (!res.ok) {
      await loadProjects(); // first: its status clears the notice
      report(res.error, true);
      return res.error;
    }
    touch(name);
    ctx.showStatus(res);
    if ($("projects").open) $("projects").close();
    await loadProjects();
    await ctx.refreshCounts();
    return "";
  }

  // ---- create ---------------------------------------------------------------

  // nameError is why name cannot be a new project's ("" when it can).
  function nameError(name) {
    if (!NAME.test(name)) return NAME_RULE;
    if (page.projects.includes(name)) return "Project " + name + " exists already: choose another name.";
    if (page.incomplete.includes(name)) return INCOMPLETE(name);
    return "";
  }

  async function createProject(name, template = "") {
    const why = switching();
    if (why) return refuse(why);
    const bad = nameError(name);
    if (bad) return refuse(bad);
    return switchSpan(() => createProjectNow(name, template));
  }

  async function createProjectNow(name, template) {
    const res = await bridge.send("create", { project: name });
    if (!res.ok) {
      report(res.error, true);
      return res.error;
    }
    ctx.showStatus(res);
    if ($("projects").open) $("projects").close();
    await ctx.run("init " + quote(name) + (template ? " --template " + quote(template) : ""));
    touch(name);
    await loadProjects(); // after init: the list has finished projects only
    return "";
  }

  // newProject is n: a form for a blank project, or one from the example
  // template (the workspace's [2]); the flow is createProject.
  function newProject(template = null) {
    const why = switching();
    if (why) return refuse(why);
    const t = template ? page.templates.find((x) => x.name === template) : null;
    if (template && !t) return refuse("No example " + template);
    openForm({
      title: t ? "New from example: " + (t.title || t.name) : "New project",
      note: t ? "init NAME --template " + t.name + ": " + (t.summary || "") : "init NAME in a new project in this browser",
      submitLabel: "Create",
      fields: [{ name: "name", label: "Project name (lower case, digits, . _ -)", value: t ? freeName(EXAMPLE_NAMES.get(t.name) || t.name) : "", required: true }],
      onSubmit: async (v) => {
        const name = v.name.trim();
        const bad = nameError(name) || switching();
        if (bad) return { error: bad };
        const err = await switchSpan(() => createProjectNow(name, t ? t.name : ""));
        return err ? { error: err } : true;
      },
    });
    return "";
  }

  // freeName is base, or base-2, base-3… when a project has it.
  function freeName(base) {
    base = base.slice(0, 64);
    const taken = (n) => page.projects.includes(n) || page.incomplete.includes(n);
    if (!taken(base)) return base;
    for (let i = 2; i < 1000; i++) {
      const n = base.slice(0, 64 - String(i).length - 1) + "-" + i;
      if (!taken(n)) return n;
    }
    return base;
  }

  // ---- duplicate ------------------------------------------------------------

  // duplicateLine is the CLI form of a duplicate (the worker's argv).
  const duplicateLine = (src, dest, name) => cliOf(cmd(["project", "duplicate"], ["/projects/" + src, "/projects/" + dest], name ? [["--name", name]] : []));

  // duplicateProject is D: a form for the copy's directory and name, then
  // core's project duplicate through the worker. The source is read
  // without its lock and never modified.
  function duplicateProject(src) {
    const why = switching();
    if (why) return refuse(why);
    if (isDiskKey(src)) return refuse(DISK_CLI(page.nameOf(src)));
    openForm({
      title: "Duplicate " + src,
      note: "A new project with new identities: the model, the schema.org release and the generator settings (never the generated files). " + src + " is not changed.",
      submitLabel: "Duplicate",
      fields: [
        { name: "dest", label: "New project (lower case, digits, . _ -)", value: freeName(src.slice(0, 59) + "-copy"), required: true },
        { name: "name", label: "The copy's project name (empty: the source's name and Copy)", value: "" },
      ],
      onSubmit: async (v) => {
        const dest = v.dest.trim();
        const bad = nameError(dest) || switching();
        if (bad) return { error: bad };
        return switchSpan(() => duplicateNow(src, dest, v.name.trim()));
      },
    });
    return "";
  }

  async function duplicateNow(src, dest, name) {
    const res = await bridge.send("duplicate", { source: src, dest, name });
    const line = res.run ? String(res.run.line || "").replace(/^domainforge --json /, "domainforge ") : duplicateLine(src, dest, name);
    if (res.run) {
      ctx.setLast(line);
      ctx.log({ shown: line, exit: res.run.exit, summary: res.ok ? "duplicated " + src + " as " + dest : (res.run.stderr || firstProblem(res.run.stdout) || "it failed").trim() });
    }
    await loadProjects();
    if (!res.ok) {
      const err = res.error || (res.run && (firstProblem(res.run.stdout) || res.run.stderr)) || "the duplicate failed";
      report("Can't duplicate " + src + ": " + oneLine(err), true);
      return { error: oneLine(err, 1000) };
    }
    for (const f of listeners) f({ select: dest });
    report("✓ Duplicated " + src + " as " + dest + " (new identities)");
    return true;
  }

  function firstProblem(stdout) {
    try {
      const env = JSON.parse(stdout);
      return (env.problems || []).filter((p) => p.severity === "error").map((p) => p.message).join("; ");
    } catch {
      return "";
    }
  }

  // ---- rename ---------------------------------------------------------------

  // identOf is what a delete or rename form saw of the project when it
  // opened (the hash of its domainforge.yaml and its file count): the
  // worker refuses the verb when it changed since. "" with a refusal said.
  async function identOf(name) {
    const r = await bridge.send("ident", { project: name });
    if (r.ok) return r.ident;
    await loadProjects();
    refuse(oneLine(r.error));
    return null;
  }

  // renameProject is r: the OPFS directory (copy then remove under both
  // names' locks); refused while another tab holds the project.
  async function renameProject(name) {
    const why = switching();
    if (why) return refuse(why);
    if (isDiskKey(name)) return refuse(DISK_CLI(page.nameOf(name)));
    if (name === page.project && !page.writable) return refuse("Read-only: " + name + " is open in another tab, which holds it; rename it there");
    if (page.incomplete.includes(name)) return refuse(name + " is incomplete: delete it (d)");
    const id = await identOf(name);
    if (id === null) return "";
    openForm({
      title: "Rename " + name,
      note: "Renames the project's directory in this browser (its project name, in Settings, stays)." + (name === page.project ? " The project reopens under the new name; undo starts empty." : ""),
      submitLabel: "Rename",
      fields: [{ name: "to", label: "New name (lower case, digits, . _ -)", value: name, required: true }],
      onSubmit: async (v) => {
        const to = v.to.trim();
        if (to === name) return { error: "That is its name now: give another." };
        const bad = nameError(to) || switching();
        if (bad) return { error: bad };
        return switchSpan(() => renameNow(name, to, id));
      },
    });
    return "";
  }

  async function renameNow(from, to, id) {
    const wasOpen = from === page.project;
    const res = await bridge.send("rename", { project: from, to, ident: id });
    if (!res.ok) {
      await loadProjects();
      report("Can't rename " + from + ": " + oneLine(res.error), true);
      return { error: res.error };
    }
    changeOpened((m) => {
      if (!m.has(from)) return false;
      m.set(to, m.get(from));
      m.delete(from);
      return true;
    });
    if (store.get("project", "") === from) store.set("project", to);
    ctx.log({ shown: "(rename " + from + " → " + to + ")", exit: 0, summary: "renamed the project's directory" });
    if (wasOpen) {
      ctx.showStatus(res); // another project name: the session resets
      await loadProjects();
      await ctx.refreshCounts();
    } else {
      await loadProjects();
    }
    for (const f of listeners) f({ select: to });
    if (res.warning) report("⚠ " + oneLine(res.warning), true);
    else report("✓ Renamed " + from + " to " + to);
    return true;
  }

  // ---- delete ---------------------------------------------------------------

  // deleteProject is d (and the picker's Remove): a form where the name
  // must be typed, then the worker's remove (refused while another tab
  // holds the project).
  async function deleteProject(name) {
    const why = switching();
    if (why) return refuse(why);
    if (isDiskKey(name)) return refuse(DISK_CLI(page.nameOf(name)));
    const id = await identOf(name);
    if (id === null) return "";
    openForm({
      title: "Delete " + name,
      note: "Removes " + name + " and every file in it from this browser. This cannot be undone: export it first to keep a copy.",
      submitLabel: "Delete",
      cls: "danger",
      fields: [{ name: "confirm", label: "Type " + name + " to delete it", value: "", required: true }],
      onSubmit: async (v) => {
        if (v.confirm.trim() !== name) return { error: "Type the project's name exactly (" + name + ") to delete it." };
        const bad = switching();
        if (bad) return { error: bad };
        return switchSpan(() => removeNow(name, id));
      },
    });
    return "";
  }

  async function removeNow(name, id) {
    const res = await bridge.send("remove", { project: name, ident: id });
    if (!res.ok) {
      await loadProjects();
      report("Can't delete " + name + ": " + oneLine(res.error), true);
      return { error: res.error };
    }
    ctx.showStatus(res);
    if (store.get("project", "") === name) store.set("project", "");
    changeOpened((m) => m.delete(name));
    ctx.log({ shown: "(delete " + name + ")", exit: 0, summary: "removed the project and its files from this browser" });
    await loadProjects();
    await ctx.refreshCounts();
    report("✓ Deleted " + name);
    return true;
  }

  // ---- export ---------------------------------------------------------------

  // exportProject is x: the Export .zip dialog for name (another project
  // than the open one is zipped without its lock).
  function exportProject(name) {
    const why = switching();
    if (why) return refuse(why);
    const bad = diskRefusal(name);
    if (bad) return refuse(bad);
    ctx.openExport(name);
    return "";
  }

  // diskRefusal is why a disk project cannot be opened, exported or copied
  // ("" when it can, or name is no disk project): only an ok one can.
  function diskRefusal(name) {
    if (!isDiskKey(name)) return "";
    const p = page.disk.find((x) => x.key === name);
    if (!p) return "That project is no longer served by domainforge serve";
    if (p.status !== "ok") return oneLine(p.name) + " is " + p.status + " on disk: it cannot be opened, exported or copied";
    return "";
  }

  // ---- copy into this browser -----------------------------------------------

  // slug is a disk project's name as an OPFS project name.
  const slug = (s) => String(s || "").toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+/, "").slice(0, 64) || "disk-project";

  // copyProject is c on a disk project: a form for the new OPFS project's
  // name, then the worker's copy (the project's export, imported through
  // import's own path); the copy opens, as an import does. The disk
  // project is not changed.
  function copyProject(key) {
    const why = switching();
    if (why) return refuse(why);
    if (!isDiskKey(key)) return refuse("Copy into this browser is for a project on disk; D duplicates a project in this browser");
    const bad = diskRefusal(key);
    if (bad) return refuse(bad);
    const label = page.nameOf(key);
    openForm({
      title: "Copy " + label + " into this browser",
      note: "A new project in this browser with " + label + "'s files (its export: dot files, .github/ and node_modules are left out). The files on disk are not changed; the copy opens.",
      submitLabel: "Copy",
      fields: [{ name: "dest", label: "New project in this browser (lower case, digits, . _ -)", value: freeName(slug(label)), required: true }],
      onSubmit: async (v) => {
        const dest = v.dest.trim();
        const err = nameError(dest) || switching();
        if (err) return { error: err };
        return switchSpan(() => copyNow(key, label, dest));
      },
    });
    return "";
  }

  async function copyNow(key, label, dest) {
    const res = await bridge.send("copy", { project: key, dest });
    if (!res.ok) {
      await loadProjects();
      const err = (res.code ? res.code + ": " : "") + (res.error || "the copy failed");
      report("Can't copy " + label + ": " + oneLine(err), true);
      return { error: oneLine(err, 1000) };
    }
    ctx.showStatus(res);
    touch(dest);
    ctx.log({ shown: "(copy " + oneLine(label) + " → " + dest + ")", exit: 0, summary: "copied the project on disk into this browser: " + (res.files || 0) + " files" });
    await loadProjects();
    await ctx.refreshCounts();
    for (const f of listeners) f({ select: dest });
    report("✓ Copied " + label + " into this browser as " + dest);
    return true;
  }

  // ---- the picker's examples ------------------------------------------------

  // The examples: init's templates, each with a name to give it.
  const EXAMPLE_NAMES = new Map([["commerce", "checkout"], ["booking", "booking"], ["crud", "catalog"], ["event-sourced", "accounts"]]);
  function renderExamples() {
    const ul = $("example-list");
    ul.replaceChildren();
    for (const t of page.templates) {
      const label = h("label", { class: "grow", for: "example-" + t.name }, h("strong", {}, t.title || t.name), h("span", { class: "dim" }, " · " + (t.summary || "")));
      const input = h("input", { type: "text", id: "example-" + t.name, class: "example-name", spellcheck: "false", autocomplete: "off",
        "aria-label": "Project name for " + (t.title || t.name), "aria-describedby": "example-error" });
      input.value = EXAMPLE_NAMES.get(t.name) || t.name;
      const btn = h("button", { type: "button", class: "btn small", "data-action": "example", "aria-label": "Create " + (t.title || t.name) + " as the name given" }, "Create");
      btn.onclick = async () => {
        const name = input.value.trim();
        $("example-error").textContent = "";
        const bad = nameError(name);
        if (bad) {
          $("example-error").textContent = bad;
          input.focus();
          return;
        }
        const err = await createProject(name, t.name);
        if (err) $("example-error").textContent = err;
      };
      ul.append(h("li", { "data-template": t.name }, label, input, btn));
    }
  }

  $("project-button").addEventListener("click", async () => {
    await loadProjects();
    $("projects").showModal();
  });
  $("projects-close").addEventListener("click", () => $("projects").close());
  $("create-form").addEventListener("submit", (ev) => {
    ev.preventDefault();
    createProject($("project-name").value.trim());
    $("project-name").value = "";
  });

  return {
    loadProjects, openProject, switching, createProject, renderExamples, newProject, duplicateProject, renameProject, deleteProject, exportProject,
    copyProject, diskRefusal,
    duplicateLine, nameError,
    lastOpened: (name) => opened.get(name) || "",
    INCOMPLETE,
    // onList registers a listener for each list that lands ({select}: a
    // verb made that project, the workspace selects it).
    onList: (f) => listeners.push(f),
    get listing() { return !!listing; },
  };
}
