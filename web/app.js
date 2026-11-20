// The playground page: a project picker, the workspaces (Domain, Schema,
// Generate and Log, whose output is exactly what a terminal shows: stdout, then
// stderr, then the exit code when it is not 0) and the command bar that
// runs the real CLI in the worker. Domain, Schema and Generate share one session
// (session.js): the snapshot, the undo stack, the write gate and the busy
// rule of the open project.
import { Bridge } from "./bridge.js";
import { createSession, quote, plural } from "./session.js";
import { createDomain } from "./domain.js";
import { createSchema } from "./schema.js";
import { createGenerate } from "./generate.js";
import { anyOpen } from "./forms.js";
import { openPalette, BAR_KEY } from "./palette.js";
import { h, oneLine, $ } from "./dom.js";

const bridge = new Bridge("worker.js");

// What the page knows; window.dfPage exposes it read-only for the browser
// exit test (internal/playground/browser_test.go).
const page = {
  ready: false,
  error: "",
  project: "",
  writable: false,
  projects: [],
  entries: [],
  busy: 0,
  running: 0, // the id of the command in flight (Cancel)
  counts: 0, // snapshot loads (each runs validate for the counts; the exit test checks when)
  workspace: "command",
  limits: { files: 16, bytes: 16 << 20, archive: 272 << 20, expr: 4096 }, // the bridge's, from the engine
  switching: 0, // an open, create, example, import or remove of a project is in flight
  templates: [], // init --template's, from the engine
  lastExport: null, // {name, files, size, url}: the last zip handed to the browser (the exit test)
  lastImport: null, // the last import's reply
};
// send is the worker protocol itself, for the exit test and the console.
page.send = (type, payload) => bridge.send(type, payload);
page.bridge = bridge; // the exit test fakes an engine death through it
bridge.expect = () => page.project;
window.dfPage = page;

const store = {
  get(key, fallback) {
    try {
      const v = localStorage.getItem("domainforge." + key);
      return v === null ? fallback : JSON.parse(v);
    } catch {
      return fallback;
    }
  },
  set(key, value) {
    try {
      localStorage.setItem("domainforge." + key, JSON.stringify(value));
    } catch { /* private mode: history is per session */ }
  },
};

const history = store.get("history", []);
let cursor = history.length;
let attached = {};
let attachError = "";

function notice(text, reload = false) {
  $("notice-text").textContent = text;
  $("notice-reload").hidden = !reload;
  $("notice").hidden = !text;
}

// say puts a short line in the screen reader's live region.
function say(text) {
  $("run-status").textContent = text;
}

function showStatus(s) {
  if (s.error) {
    page.error = s.error;
    $("engine").textContent = "engine failed";
    notice(s.error, !!s.fatal);
  }
  if (s.engine === "ready") {
    page.ready = true;
    if (s.limits) page.limits = s.limits;
    if (Array.isArray(s.templates)) {
      page.templates = s.templates.filter((t) => t && t.name !== "blank");
      renderExamples();
    }
    $("engine").textContent = "engine ready · " + s.load_ms + " ms";
  }
  if (s.project !== undefined) {
    if (s.project !== page.project) session.reset(); // another project: nothing carries over
    page.project = s.project;
    page.writable = !!s.writable;
    $("project-button").textContent = (s.project || "no project") + " ▾";
    const lock = $("lock-state");
    lock.hidden = !s.project || s.writable;
    lock.textContent = "read-only";
    if (s.project && !s.writable && !page.error) {
      notice("Read-only: " + s.project + " is open in another tab, so this tab refuses writes. It becomes writable when the other tab closes the project.");
    } else if (!page.error) {
      notice("");
    }
    if (s.project) store.set("project", s.project);
  }
  if (s.removed) {
    // Another tab removed the project this one was waiting on.
    if (store.get("project", "") === s.removed) store.set("project", "");
    const text = s.notice || "project " + s.removed + " was removed in another tab";
    if (!page.error) notice(text);
    page.busy++; // until the picker and counts are current
    loadProjects()
      .then(() => { if (!page.error) notice(text); })
      .then(refreshCounts)
      .finally(() => { page.busy--; });
  }
  // The lock came to this tab (writes wait until the snapshot is current),
  // or the tab holding it wrote: the snapshot and counts may have changed.
  if (s.changed) session.reload("foreign");
  else if (s.files === "changed") refreshCounts();
  session.renderAll();
}
bridge.onstatus = showStatus;

function entry(e) {
  const div = document.createElement("div");
  div.className = "entry" + (e.exit === 0 ? "" : " failed");
  div.dataset.exit = String(e.exit);
  const line = document.createElement("div");
  line.className = "cmdline";
  line.textContent = "$ " + e.shown;
  div.append(line);
  for (const [cls, text] of [["stdout", e.stdout], ["stderr", e.stderr]]) {
    if (!text) continue;
    const pre = document.createElement("pre");
    pre.className = cls;
    pre.textContent = text;
    div.append(pre);
  }
  if (e.exit !== 0) {
    const exit = document.createElement("div");
    exit.className = "exit";
    exit.textContent = "exit " + e.exit;
    div.append(exit);
  }
  const out = $("output");
  out.append(div);
  out.scrollTop = out.scrollHeight;
}

function setCounts(warnings, errors) {
  $("warnings").textContent = "⚠ " + warnings;
  $("errors").textContent = "✖ " + errors;
  $("warnings").setAttribute("aria-label", warnings + " warnings: show the problems");
  $("errors").setAttribute("aria-label", errors + " errors: show the problems");
}

// refreshCounts loads the Domain workspace's snapshot (export, validate
// for the counts, term list --usage): on open, after a command that wrote,
// and when another tab's write lands. One load runs at a time; asks while
// one is in flight make one more load after it, however many there were
// (a burst of the other tab's writes). The command bar's writes are not the
// Domain's own, so they may have changed files on its undo stack.
function refreshCounts() {
  return session.reload("foreign");
}

// run sends one command line and records what came back. The line goes to
// Go as typed: cliform.Split drops one leading domainforge, and the worker
// returns the command as the CLI prints it.
async function run(line, extra = {}) {
  line = line.trim();
  if (!line) return null;
  page.busy++;
  const { id, done } = bridge.start("run", { line, ...extra });
  page.running = id;
  $("cancel").hidden = false;
  try {
    const res = await done;
    const failed = res.ok === false; // the engine is gone
    const e = {
      line,
      shown: res.line || "domainforge " + line,
      argv: res.argv || [],
      exit: failed ? 70 : res.exit,
      stdout: res.stdout ?? "",
      stderr: failed ? "error: " + res.error + "\n" : res.stderr ?? "",
      wrote: !!res.wrote,
    };
    page.entries.push(e);
    entry(e);
    setLast(e.shown);
    say((e.exit === 0 ? "Done: " : "Failed, exit " + e.exit + ": ") + e.shown);
    if (e.wrote) await refreshCounts();
    return e;
  } finally {
    if (page.running === id) {
      page.running = 0;
      $("cancel").hidden = true;
    }
    page.busy--;
  }
}

function setLast(text) {
  $("last").textContent = text;
}

// log records a Domain edit in the output: its command line and what came
// of it (the envelope stays out: the edit's result is the workspace).
function log(e) {
  const div = document.createElement("div");
  div.className = "entry action" + (e.exit === 0 ? "" : " failed");
  const line = document.createElement("div");
  line.className = "cmdline";
  line.textContent = "$ " + e.shown;
  const sum = document.createElement("pre");
  sum.className = e.exit === 0 ? "stdout" : "stderr";
  sum.textContent = (e.exit === 0 ? "✓ " : "✖ exit " + e.exit + ": ") + e.summary;
  div.append(line, sum);
  const out = $("output");
  out.append(div);
  out.scrollTop = out.scrollHeight;
}

const WORKSPACES = ["domain", "schema", "generate", "command"];

// backWS is the workspace a jump came from (Schema's c, Domain's s):
// esc there goes back; any other switch forgets it.
let backWS = "";

// switchTo shows a workspace (domain, schema, generate or command, the
// Log's id). back: the
// workspace to return to with esc.
function switchTo(ws, back = "") {
  if (!WORKSPACES.includes(ws)) ws = "domain";
  const was = page.workspace;
  page.workspace = ws;
  backWS = back;
  store.set("workspace", ws);
  for (const w of WORKSPACES) {
    $("ws-" + w).hidden = w !== ws;
    $("keys-" + w).hidden = w !== ws;
    const tab = $("ws-tab-" + w);
    tab.classList.toggle("on", w === ws);
    if (w === ws) tab.setAttribute("aria-current", "page");
    else tab.removeAttribute("aria-current");
  }
  $("schema-info").hidden = ws !== "schema";
  // Toasts go to the workspace on screen; Log keeps the last one.
  if (ws === "domain") session.activate(domain.view);
  else if (ws === "schema") session.activate(schema.view);
  else if (ws === "generate") session.activate(generate.view);
  if (was === "schema" && ws !== "schema") schema.left();
  if (ws === "domain") domain.render();
  if (ws === "schema") schema.shown();
  if (ws === "generate") generate.shown();
}

// goBack returns to the workspace a jump came from.
function goBack() {
  const to = backWS;
  if (!to) return false;
  switchTo(to);
  if (to === "schema") schema.focus();
  if (to === "generate") generate.focus();
  return true;
}


const session = createSession({ bridge, page, say, setLast, log, setCounts });
page.session = session;

const domain = createDomain({
  bridge,
  page,
  say,
  notice,
  switchTo,
  focusBar: () => $("cmd").focus(),
  // A quick fix with no workspace here (a rule's): the command, not run.
  prefillLine: (text) => {
    $("cmd").value = text;
    $("cmd").focus();
  },
  // lineOf is argv as the command bar takes it (cliform.Quote per word).
  lineOf: (argv) => argv.map(quote).join(" "),
  // swallow: a key a dialog acted on; its keypress must not type.
  swallow: (k) => { swallow = k; },
  runLine: (line) => {
    switchTo("command");
    run(line);
  },
  // Trace: a generated line in Generate's Preview; esc there comes back.
  openGenerate: (path, line) => {
    switchTo("generate", "domain");
    generate.openAt(path, line);
  },
  // s: Schema for this object; esc there comes back.
  openSchema: (co) => {
    schema.openFor(co); // first, so showing Schema runs its one search
    switchTo("schema", "domain");
    schema.focus();
  },
}, session);
page.domain = domain;

const schema = createSchema({
  bridge,
  page,
  say,
  focusBar: () => $("cmd").focus(),
  switchTo,
  // c: Domain's new-object form, prefilled from the type; esc in Domain
  // comes back.
  createObject: (o) => {
    switchTo("domain", "schema");
    domain.newObjectFrom(o);
  },
  // Used by: the object in Domain; esc there comes back.
  showObject: (c, o) => {
    switchTo("domain", "schema");
    domain.jumpObject(c, o);
  },
}, session);
page.schema = schema;

const generate = createGenerate({
  bridge,
  page,
  say,
  store,
  switchTo,
  focusBar: () => $("cmd").focus(),
  // jump: Trace's source or Lint's finding in Domain; esc there comes back.
  jump: (p) => {
    if (!domain.locate(p)) return false;
    switchTo("domain", "generate");
    domain.jump(p);
    return true;
  },
}, session);
page.generate = generate;
session.activate(domain.view);

// Cancel stops the command in flight (or drops it if it has not started):
// it ends run.cancelled, exit 4.
$("cancel").addEventListener("click", () => {
  if (page.running) bridge.send("cancel", { target: page.running });
});

async function loadProjects() {
  const res = await bridge.send("list");
  if (res.ok) {
    page.projects = res.projects;
    showStatus(res);
  }
  const list = $("project-list");
  list.replaceChildren();
  if (!res.ok && (res.fatal || page.error)) {
    // The engine is gone: say so, not "no projects".
    const li = document.createElement("li");
    li.className = "empty failed";
    li.textContent = "The engine failed (" + (res.error || page.error) + "): reload the page to see your projects.";
    list.append(li);
    return;
  }
  if (page.projects.length === 0) {
    const li = document.createElement("li");
    li.className = "empty";
    li.textContent = "No projects yet: create one below.";
    list.append(li);
  }
  for (const name of page.projects) {
    const li = document.createElement("li");
    li.className = name === page.project ? "current" : "";
    li.dataset.project = name;
    const label = document.createElement("span");
    label.className = "grow";
    label.textContent = name + (name === page.project ? (page.writable ? "  (open)" : "  (open, read-only)") : "");
    const openBtn = document.createElement("button");
    openBtn.type = "button";
    openBtn.className = "btn plain small";
    openBtn.textContent = "Open";
    openBtn.dataset.action = "open";
    openBtn.onclick = () => openProject(name);
    const rm = document.createElement("button");
    rm.type = "button";
    rm.className = "btn plain small";
    rm.textContent = "Remove";
    rm.dataset.action = "remove";
    rm.onclick = () => removeProject(name);
    li.append(label, openBtn, rm);
    list.append(li);
  }
}

// switchSpan runs a project switch (open, create, example, import,
// remove): while it is in flight every write and workspace key is busy and
// the command bar refuses, so nothing typed meanwhile lands on the project
// it opens (the worker refuses a request for the old one too).
async function switchSpan(fn) {
  page.switching++;
  session.chromeAll();
  try {
    return await fn();
  } finally {
    page.switching--;
    session.renderAll();
  }
}

function openProject(name) {
  return switchSpan(() => openProjectNow(name));
}

async function openProjectNow(name) {
  const res = await bridge.send("open", { project: name });
  if (!res.ok) {
    notice(res.error);
    return;
  }
  showStatus(res);
  await loadProjects();
  await refreshCounts();
}

async function removeProject(name) {
  if (!confirm("Remove " + name + " and every file in it from this browser? This cannot be undone.")) return;
  await switchSpan(() => removeProjectNow(name));
}

async function removeProjectNow(name) {
  const res = await bridge.send("remove", { project: name });
  if (!res.ok) {
    notice(res.error);
    return;
  }
  showStatus(res);
  if (store.get("project", "") === name) store.set("project", "");
  await loadProjects();
  await refreshCounts();
}

// switching: Import and New from example open another project; a write
// or reload in flight would land on the old one, so they wait for idle.
function switching() {
  if (page.switching > 0) return "Busy: another project is opening; try again when it has";
  if (!session.busy()) return "";
  return "Busy: a write is in flight; try again when it lands";
}

async function createProject(name, template = "") {
  const why = switching();
  if (why) {
    notice(why);
    return why;
  }
  return switchSpan(() => createProjectNow(name, template));
}

async function createProjectNow(name, template) {
  const res = await bridge.send("create", { project: name });
  if (!res.ok) {
    notice(res.error);
    return res.error;
  }
  showStatus(res);
  $("projects").close();
  await run("init " + quote(name) + (template ? " --template " + quote(template) : ""));
  await loadProjects(); // after init: the picker lists finished projects only
  return "";
}

// The examples: init's templates, each with a name to give it.
const EXAMPLE_NAMES = new Map([["commerce", "checkout"], ["booking", "booking"], ["crud", "catalog"], ["event-sourced", "accounts"]]);
function renderExamples() {
  const ul = $("example-list");
  ul.replaceChildren();
  for (const t of page.templates) {
    const li = document.createElement("li");
    li.dataset.template = t.name;
    const label = document.createElement("label");
    label.className = "grow";
    label.htmlFor = "example-" + t.name;
    const strong = document.createElement("strong");
    strong.textContent = t.title || t.name;
    const sum = document.createElement("span");
    sum.className = "dim";
    sum.textContent = " · " + (t.summary || "");
    label.append(strong, sum);
    const input = document.createElement("input");
    input.type = "text";
    input.id = "example-" + t.name;
    input.className = "example-name";
    input.spellcheck = false;
    input.autocomplete = "off";
    input.value = EXAMPLE_NAMES.get(t.name) || t.name;
    input.setAttribute("aria-label", "Project name for " + (t.title || t.name));
    input.setAttribute("aria-describedby", "example-error");
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn small";
    btn.textContent = "Create";
    btn.dataset.action = "example";
    btn.setAttribute("aria-label", "Create " + (t.title || t.name) + " as the name given");
    btn.onclick = async () => {
      const name = input.value.trim();
      $("example-error").textContent = "";
      if (page.projects.includes(name)) {
        $("example-error").textContent = "Project " + name + " exists already: choose another name.";
        input.focus();
        return;
      }
      const err = await createProject(name, t.name);
      if (err) $("example-error").textContent = err;
    };
    li.append(label, input, btn);
    ul.append(li);
  }
}

// ---- Export .zip and Import -------------------------------------------------

// download hands bytes to the browser as a file, through a Blob URL.
function download(name, bytes) {
  const url = URL.createObjectURL(new Blob([bytes], { type: "application/zip" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.hidden = true;
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60000);
  return url;
}

$("export-button").addEventListener("click", () => {
  if (!page.project) {
    notice("Open a project to export it.");
    return;
  }
  $("export-error").textContent = "";
  $("export-title").textContent = "Export " + page.project + ".zip";
  $("export-dlg").showModal();
  $("export-go").focus();
});
$("export-cancel").addEventListener("click", () => $("export-dlg").close());
$("export-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const go = $("export-go");
  if (go.disabled) return;
  go.disabled = true;
  try {
    const specs = $("export-specs").checked;
    const res = await bridge.send("export", { specsOnly: specs });
    if (!res.ok) {
      $("export-error").textContent = res.error || "the export failed";
      return;
    }
    const name = res.name + (specs ? "-specs" : "") + ".zip";
    const bytes = res.data;
    const url = download(name, bytes);
    page.lastExport = { name, files: res.files, size: bytes.byteLength, url };
    $("export-dlg").close();
    const text = "Exported " + name + ": " + plural(res.files.length, "file") + ", " + bytes.byteLength + " bytes";
    log({ shown: "(export " + name + ")", exit: 0, summary: text });
    say(text);
    session.toast(text);
  } finally {
    go.disabled = false;
  }
});

// nameFrom is a project name from a file name: lower case, the allowed
// characters, at most 64.
function nameFrom(file) {
  const base = String(file || "").replace(/\.(zip|ya?ml|json)$/i, "").replace(/-specs$/, "");
  const n = base.toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+/, "").slice(0, 64);
  return n || "imported";
}

$("import-button").addEventListener("click", () => {
  const why = switching();
  if (why) {
    notice(why);
    return;
  }
  $("import-error").textContent = "";
  $("import-file").value = "";
  $("import-name").value = "";
  $("import-dlg").showModal();
  $("import-file").focus();
});
$("import-cancel").addEventListener("click", () => { if (!importing) $("import-dlg").close(); });
// While the import runs the dialog stays (Esc does nothing): its reply
// says what happened, and the page switches only then.
let importing = false;
$("import-dlg").addEventListener("cancel", (ev) => { if (importing) ev.preventDefault(); });
$("import-file").addEventListener("change", () => {
  const f = $("import-file").files[0];
  if (f && !$("import-name").value) $("import-name").value = nameFrom(f.name);
});
$("import-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const go = $("import-go");
  if (go.disabled) return;
  const err = (t) => { $("import-error").textContent = t; };
  err("");
  const f = $("import-file").files[0];
  const name = $("import-name").value.trim();
  if (!f) return err("Choose a .zip or an apply document first.");
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(name)) return err("A project name is lower case letters, digits and . _ -, up to 64 characters.");
  if (page.projects.includes(name)) return err("Project " + name + " exists already: choose another name.");
  const why = switching();
  if (why) return err(why);
  go.disabled = true;
  $("import-cancel").disabled = true;
  importing = true;
  page.busy++;
  page.switching++;
  session.chromeAll();
  try {
    const head = new Uint8Array(await f.slice(0, 4).arrayBuffer());
    const zip = head[0] === 0x50 && head[1] === 0x4b; // PK
    let res;
    if (zip) {
      // The archive's own cap is checked in Go before it is parsed; a file
      // far over it is not even read here.
      if (f.size > page.limits.archive) return err(f.name + " is over " + Math.floor(page.limits.archive / (1 << 20)) + " MiB, the most an import reads.");
      res = await bridge.send("import", { project: name, kind: "zip", data: await f.arrayBuffer() });
    } else {
      if (f.size > page.limits.bytes) return err(f.name + " is over " + Math.floor(page.limits.bytes / (1 << 20)) + " MiB, the most an apply document holds.");
      res = await bridge.send("import", { project: name, kind: "document", data: await f.text(), filename: f.name });
    }
    page.lastImport = res;
    for (const r of res.runs || []) {
      const e = { line: r.line, shown: r.line, argv: r.argv, exit: r.exit, stdout: r.stdout, stderr: r.stderr, wrote: true };
      page.entries.push(e);
      entry(e);
    }
    if (!res.ok) {
      err(oneLine((res.code ? res.code + ": " : "") + (res.error || "the import failed"), 1000) + " Nothing was imported.");
      return null;
    }
    showStatus(res);
    $("import-dlg").close();
    const skipped = res.skipped || [];
    const text = zip
      ? "Imported " + plural(res.files, "file") + " into " + name + (skipped.length ? "; skipped " + skipped.length + ": " + skipped.slice(0, 5).map((x) => x.path + " (" + x.why + ")").join(", ") + (skipped.length > 5 ? ", …" : "") : "")
      : "Imported " + f.name + " into " + name + " (init, then apply -f)";
    await loadProjects();
    await refreshCounts();
    // It opens and validates: its problems are shown (the counts, and
    // here), never a reason to undo the import.
    const ps = (session.S.snap && session.S.snap.problems) || [];
    const nErr = ps.filter((p) => p.severity === "error").length;
    const nWarn = ps.filter((p) => p.severity === "warning").length;
    const full = text + " · validate: " + plural(nErr, "error") + ", " + plural(nWarn, "warning") + (nErr + nWarn ? " (⚠ ✖ in the header list them)" : "");
    // Names from the archive are shown escaped, as rows show model text.
    log({ shown: oneLine("(import " + f.name + " → " + name + ")"), exit: 0, summary: oneLine(full, 2000) });
    say(full);
    session.toast(full);
    return null;
  } finally {
    go.disabled = false;
    $("import-cancel").disabled = false;
    importing = false;
    page.switching--;
    page.busy--;
    session.renderAll();
  }
});

$("cmd-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const input = $("cmd");
  const line = input.value;
  if (!line.trim()) return;
  // A project switch in flight: the command would run on the project it
  // opens (or be refused by the worker); refused here, nothing sent.
  if (page.switching > 0) {
    const text = "Busy: another project is opening; the command was not run (it is still in the bar)";
    notice(text);
    say(text);
    return;
  }
  if (attachError) {
    $("attach-error").textContent = attachError + " Attach other files, or clear them, to run a command.";
    $("attach").focus();
    return;
  }
  if (history[history.length - 1] !== line) history.push(line);
  history.splice(0, Math.max(0, history.length - 200));
  store.set("history", history);
  cursor = history.length;
  input.value = "";
  switchTo("command"); // the reply is the output
  const extra = {}; // attached files went to the worker when attached
  if (!$("stdin-row").hidden) extra.stdin = $("stdin").value;
  await run(line, extra);
});

$("cmd").addEventListener("keydown", (ev) => {
  if (ev.key === "ArrowUp" && cursor > 0) {
    cursor--;
    ev.target.value = history[cursor];
    ev.preventDefault();
  } else if (ev.key === "ArrowDown" && cursor < history.length) {
    cursor++;
    ev.target.value = history[cursor] ?? "";
    ev.preventDefault();
  }
});

// Keys act only when focus is not in a text field or a dialog, never with
// ctrl, meta or alt (the browser's own), and never while an IME composes
// (isComposing, or keyCode 229 on the keydown that starts it). g starts a
// two-key go-to that lapses after 1.5 s.
let gPending = false;
let gTimer = 0;
function gDone() {
  gPending = false;
  clearTimeout(gTimer);
  $("g-pending").hidden = true;
}

// The workspaces' footers end with the keys they share, written once
// here; the g hint is one element, moved into the footer on screen when
// g is pressed (Log's footer lists its own keys and shows no hint).
const SHARED_KEYS = [[":", "command palette"], [BAR_KEY, "command bar"], ["u U", "undo redo"], ["?", "help"]];
for (const w of ["domain", "schema", "generate"]) {
  $("keys-" + w).append(...SHARED_KEYS.map(([k, what]) => h("span", {}, h("b", {}, k), " " + what)));
}
function gShow() {
  if (page.workspace === "command") return;
  const hint = $("g-pending");
  $("keys-" + page.workspace).append(hint);
  hint.hidden = false;
}

// NOT_TEXT are the input types whose keys are the workspace's: a checkbox
// (the Properties table's; space is the workspace's toggle). Every other
// input keeps its keys (the file picker's enter and space open it).
const NOT_TEXT = new Set(["checkbox"]);

// current is the workspace whose keys apply (null: Log).
function current() {
  if (page.workspace === "domain") return domain;
  if (page.workspace === "schema") return schema;
  if (page.workspace === "generate") return generate;
  return null;
}
// swallow is the key the workspace just acted on: the keypress that may
// follow it (a test driver sends the character apart from the keydown we
// cancelled) must not type into the field the key opened. The next
// keydown clears it, so nothing typed later is ever dropped.
let swallow = "";
document.addEventListener("keydown", () => { swallow = ""; }, true);
document.addEventListener("keypress", (ev) => {
  if (swallow && ev.key === swallow) ev.preventDefault();
  swallow = "";
}, true);
document.addEventListener("keydown", (ev) => {
  const t = ev.target;
  // A checkbox is not text: the workspace's keys act on it (space is the
  // workspace's toggle, under the busy rule, never the box's own).
  const typing = (t instanceof HTMLInputElement && !NOT_TEXT.has(t.type)) || t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement || (t instanceof HTMLElement && t.isContentEditable);
  if (typing || anyOpen() || ev.ctrlKey || ev.metaKey || ev.altKey || ev.isComposing || ev.keyCode === 229) return;
  const onButton = t instanceof HTMLButtonElement || t instanceof HTMLAnchorElement;
  // enter and space on a button press it; they are not the list's keys. A
  // held Enter's auto-repeat presses nothing (it would reopen a dialog).
  if ((ev.key === "Enter" || ev.key === " ") && onButton) {
    if (ev.repeat) {
      ev.preventDefault();
      swallow = ev.key; // and the keypress, which is what presses it
    }
    return;
  }
  // While a workspace is busy, the keys it would handle (a g prefix and
  // its argument too) are ignored, not queued.
  // esc goes back where a jump came from (goBack) when the workspace has
  // no use for it: then it is the workspace's key too, so busy ignores it.
  const ws = current();
  if (ws && ws.ignore(ev, gPending || (ev.key === "Escape" && !!backWS))) {
    if (gPending) gDone();
    ev.preventDefault();
    swallow = ev.key;
    return;
  }
  if (dispatch(ev)) {
    ev.preventDefault();
    swallow = ev.key;
  }
});

// dispatch runs a key outside fields and dialogs (the g prefix, then the
// workspace's keys); true when it acted.
function dispatch(ev) {
  if (gPending) {
    gDone();
    if (ev.key === "d") switchTo("domain");
    else if (ev.key === "s") {
      switchTo("schema");
      schema.focus();
    } else if (ev.key === "o") {
      switchTo("generate");
      generate.focus();
    } else if (ev.key === "l") switchTo("command");
    else if (ev.key === "c") {
      say("The output is the Log workspace now: g l");
      session.toast("The output is the Log workspace now: g l");
    }
    else if (ev.key !== "Escape") say("g " + ev.key + ": that workspace arrives in a later slice");
    return true;
  }
  // ; focuses the command bar in every workspace (BAR_KEY; bound nowhere
  // else, so it never shadows a workspace's key).
  if (ev.key === BAR_KEY) {
    $("cmd").focus();
    return true;
  }
  if (ev.key === "g") {
    gPending = true;
    clearTimeout(gTimer);
    gTimer = setTimeout(gDone, 1500);
    gShow();
    return true;
  }
  const ws = current();
  if (ws) {
    if (ws.key(ev)) return true;
    // esc that the workspace has no use for goes back where a jump came from.
    return ev.key === "Escape" && goBack();
  }
  // : is the palette everywhere; Log's lists the workspaces and the bar.
  if (ev.key === ":") {
    logPalette();
    return true;
  }
  return false;
}

// logPalette is the Log workspace's palette: it has no elements, so its
// commands are the switches, the command bar and clearing the output.
function logPalette() {
  openPalette({
    entries: [
      { group: "Commands", text: "Focus the command bar", key: BAR_KEY, cli: "", run: () => $("cmd").focus() },
      { group: "Commands", text: "Domain workspace", key: "g d", cli: "", run: () => switchTo("domain") },
      { group: "Commands", text: "Schema workspace", key: "g s", cli: "", run: () => { switchTo("schema"); schema.focus(); } },
      { group: "Commands", text: "Generate workspace", key: "g o", cli: "", run: () => { switchTo("generate"); generate.focus(); } },
      { group: "Commands", text: "Clear the output", key: "", cli: "", run: () => $("clear").click() },
    ],
    toast: say,
  });
}

for (const w of WORKSPACES) {
  $("ws-tab-" + w).addEventListener("click", () => switchTo(w));
}

$("clear").addEventListener("click", () => {
  $("output").replaceChildren();
  say("Output cleared");
});

// The counts open the problems list, which jumps to an element.
for (const id of ["warnings", "errors"]) {
  $(id).addEventListener("click", () => domain.openProblems());
}

$("notice-reload").addEventListener("click", () => location.reload());

$("stdin-toggle").addEventListener("click", () => {
  const row = $("stdin-row");
  row.hidden = !row.hidden;
  $("stdin-toggle").setAttribute("aria-expanded", String(!row.hidden));
});

// Attached files are checked against the bridge's limits when attached,
// so a command never carries files the bridge would refuse.
$("attach").addEventListener("change", async (ev) => {
  attached = {};
  attachError = "";
  $("run").disabled = true; // until the files are read and with the worker
  try {
    await attach(ev);
  } finally {
    $("run").disabled = false;
  }
});

async function attach(ev) {
  const files = [...ev.target.files];
  const big = files.find((f) => f.size > page.limits.bytes);
  if (files.length > page.limits.files) {
    attachError = "At most " + page.limits.files + " files can be attached; these are " + files.length + ".";
  } else if (big) {
    attachError = big.name + " is over " + Math.floor(page.limits.bytes / (1 << 20)) + " MiB, the most a command reads.";
  } else {
    for (const f of files) attached[f.name] = await f.text();
  }
  $("attach-error").textContent = attachError;
  $("attached").textContent = attachError ? "" : Object.keys(attached).join(", ");
  // Sent once, now: every later command reads them in the worker.
  await bridge.send("attach", { files: attachError ? {} : attached });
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

if (!window.isSecureContext) {
  notice("This page is not a secure context (plain http on a non-local address), so the browser gives it no storage. Open it on http://127.0.0.1.");
}

(async () => {
  switchTo(store.get("workspace", "domain"));
  await loadProjects();
  const last = store.get("project", "");
  if (last && page.projects.includes(last)) await openProject(last);
  if (page.workspace === "domain" && page.project) $("l-contexts").focus();
  else if (page.workspace === "schema") schema.focus();
  else if (page.workspace === "generate" && page.project) generate.focus();
  else $("cmd").focus();
})();
