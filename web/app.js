// The playground page: the shell (the header, the notice, the Log's
// output), the workspace registry (Domain, Schema, Generate and Log, whose
// output is exactly what a terminal shows: stdout, then stderr, then the
// exit code when it is not 0), the key dispatch and the command bar that
// runs the real CLI in the worker. Domain, Schema and Generate share one
// session (session.js): the snapshot, the undo stack, the write gate and
// the busy rule of the open project. The project picker is projects.js;
// Export and Import are transfer.js.
import { Bridge } from "./bridge.js";
import { createSession, cliOf, cmd, IGNORED } from "./session.js";
import { createDomain } from "./domain.js";
import { createSchema } from "./schema.js";
import { createGenerate } from "./generate.js";
import { createFlows } from "./flows.js";
import { createRules } from "./rules.js";
import { createProjects } from "./projects.js";
import { createProjectsWS } from "./projects-ws.js";
import { createTransfer } from "./transfer.js";
import { anyOpen } from "./forms.js";
import { openPalette, BAR_KEY } from "./palette.js";
import { h, $ } from "./dom.js";
import { createShell } from "./shell.js";
import { createCmdAssist } from "./cmdassist.js";
import { createLogCards } from "./log-simple.js";
import { limits, setLimits } from "./limits.js";

// ?dftest (the browser tests) turns on the worker's test pauses (worker.js).
const bridge = new Bridge("worker.js" + (new URLSearchParams(location.search).has("dftest") ? "?dftest" : ""));

// What the page knows; window.dfPage exposes it read-only for the browser
// exit test (internal/playground/browser_test.go).
const page = {
  ready: false,
  error: "",
  project: "",
  writable: false,
  projects: [],
  incomplete: [], // directories in OPFS projects/ that are no finished project (Projects lists them with delete)
  // Disk projects (serve --project; docs/playground.md, Disk projects):
  // the served list [{key: "disk:<id>", id, name, status, files, bytes,
  // held}], why it could not be read, and whether this tab has the token.
  disk: [],
  diskError: "",
  diskToken: !!(window.dfFiles && window.dfFiles.token),
  label: "", // what the header and messages call the open project (a disk project's name)
  stamps: { asked: 0, dropped: 0, reloads: 0, notices: 0 }, // the disk stamp checks (session.js checkDisk; the exit test)
  listGen: 0, // lists of projects loaded (the Projects workspace's reads of other projects follow it)
  entries: [],
  busy: 0,
  running: 0, // the id of the command in flight (Cancel)
  counts: 0, // snapshot loads (each runs validate for the counts; the exit test checks when)
  workspace: "command",
  limits, // limits.js: Go's, from the engine once it is ready
  switching: 0, // a project verb (open, create, example, import, duplicate, rename, remove) is in flight
  templates: [], // init --template's, from the engine
  lastExport: null, // {name, files, size, url}: the last zip handed to the browser (the exit test)
  lastImport: null, // the last import's reply
  engineLimits: null, // the limits the engine's ready status carried (the exit test: Go's, every key)
};
// send is the worker protocol itself, for the exit test and the console.
page.send = (type, payload) => bridge.send(type, payload);
page.bridge = bridge; // the exit test fakes an engine death through it
bridge.expect = () => page.project;
window.dfPage = page;
// isDisk: a disk project's key; nameOf is what the page calls a project
// (a disk project by its name, never its id or /disk/<id>).
const isDisk = (key) => /^disk:[0-9a-f]{16}$/.test(String(key));
function nameOf(key) {
  if (!isDisk(key)) return key;
  if (key === page.project && page.label) return page.label;
  const e = page.disk.find((p) => p.key === key);
  return e && e.name ? e.name : "a project on disk";
}
page.nameOf = nameOf;
page.isDisk = isDisk;
// The files token goes to the worker before anything it would serve.
bridge.send("disk", { token: (window.dfFiles && window.dfFiles.token) || "", filesApi: (window.dfFiles && window.dfFiles.base) || "" });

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
// shell is the Simplified layout (shell.js), made before start-up.
let shell = null;
// The Log's cards in the Simplified layout (log-simple.js): Run again puts
// the line in the command sheet (Run there sends it).
const logCards = createLogCards({
  page,
  runAgain(line) {
    $("cmd").value = line;
    if (shell) shell.focusBar();
    if (assist) assist.changed();
  },
});
page.logCards = logCards;
// focusBar is ; and every "Focus the command bar": the docked bar, or in
// Simplified the command sheet.
function focusBar() {
  if (shell) shell.focusBar();
  else $("cmd").focus();
}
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

// lockNotice puts back the notice the project and its lock call for (the
// read-only one, or none), dropping a refusal an earlier verb left.
function lockNotice() {
  if (page.error) return;
  if (page.project && !page.writable) notice(readOnlyText(nameOf(page.project)));
  else notice("");
}
const readOnlyText = (name) => "Read-only: " + name + " is open in another tab, so this tab refuses writes. It becomes writable when the other tab closes the project.";

function showStatus(s) {
  if (s.error) {
    page.error = s.error;
    $("engine").textContent = "engine failed";
    notice(s.error, !!s.fatal);
  }
  if (s.engine === "ready") {
    page.ready = true;
    page.engineLimits = s.limits || null;
    setLimits(s.limits);
    if (Array.isArray(s.templates)) {
      page.templates = s.templates.filter((t) => t && t.name !== "blank");
      projects.renderExamples();
    }
    $("engine").textContent = "engine ready · " + s.load_ms + " ms";
  }
  if (s.project !== undefined) {
    if (s.project !== page.project) session.reset(); // another project: nothing carries over
    // The notice follows the project and the lock: a status that changes
    // neither (a list another tab's change asked for) leaves what it says.
    const moved = s.project !== page.project || !!s.writable !== page.writable;
    page.project = s.project;
    page.writable = !!s.writable;
    page.label = isDisk(s.project) && typeof s.label === "string" ? s.label : "";
    $("project-button").textContent = (s.project ? nameOf(s.project) + (isDisk(s.project) ? " (disk)" : "") : "no project") + " ▾";
    const lock = $("lock-state");
    lock.hidden = !s.project || s.writable;
    lock.textContent = "read-only";
    if (!moved) { /* the notice stays */ } else if (s.project && !s.writable && !page.error) {
      notice(readOnlyText(nameOf(s.project)));
    } else if (!page.error) {
      notice("");
    }
    if (s.project) store.set("project", s.project);
    // The banner says where the open project lives.
    $("banner").textContent = isDisk(s.project)
      ? "This project is on disk, served by domainforge serve: writes go to its files (the CLI, an editor or git may change them too; the page reloads when they do)."
      : "This project is stored only in this browser. Export it to keep it or to open it in the CLI.";
  }
  if (s.removed) {
    // Another tab removed the project this one was waiting on.
    if (store.get("project", "") === s.removed) store.set("project", "");
    const text = s.notice || "project " + s.removed + " was removed in another tab";
    if (!page.error) notice(text);
    page.busy++; // until the picker and counts are current
    projects.loadProjects()
      .then(() => { if (!page.error) notice(text); })
      .then(refreshCounts)
      .finally(() => { page.busy--; });
  }
  // The lock came to this tab (writes wait until the snapshot is current),
  // or the tab holding it wrote: the snapshot and counts may have changed.
  if (s.changed) session.reload("foreign");
  else if (s.files === "changed") refreshCounts();
  // Another tab created, imported, duplicated, renamed or removed a
  // project: the list reloads (coalesced).
  if (s.projects === "changed") projects.loadProjects();
  session.renderAll();
  if (shell) shell.sync();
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
  logCards.note("run", e, div);
}

function setCounts(warnings, errors) {
  $("warnings").textContent = "⚠ " + warnings;
  $("errors").textContent = "✖ " + errors;
  $("warnings").setAttribute("aria-label", warnings + " warnings: show the problems");
  $("errors").setAttribute("aria-label", errors + " errors: show the problems");
  $("problems-button").textContent = "✖ " + errors + " ⚠ " + warnings;
  $("problems-button").setAttribute("aria-label", errors + " errors and " + warnings + " warnings: show the problems");
  $("problems-button").classList.toggle("err", errors > 0);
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
  $("run-cancel").hidden = false; // Simplified's, outside the command sheet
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
      stdin: extra.stdin !== undefined, // Run again would not have it: none offered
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
      $("run-cancel").hidden = true;
    }
    page.busy--;
    session.checkDisk(); // after each command: a disk project's stamp
  }
}

// A disk project's stamp is asked again when the tab comes back: it is
// visible again, or the window has the focus (session.js checkDisk; a
// read that never holds input).
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") session.checkDisk();
});
window.addEventListener("focus", () => session.checkDisk());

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
  logCards.note("action", e, div);
}

// logRead records a read a workspace logs once per run that grows (the
// simulator: one entry per simulation, replaced as it grows): key names
// the entry; while it is the last in the output it is replaced in place.
const readEntries = new Map();
function logRead(key, e) {
  const out = $("output");
  let div = readEntries.get(key);
  if (!div || div !== out.lastElementChild) {
    div = document.createElement("div");
    readEntries.set(key, div);
    if (readEntries.size > 50) readEntries.delete(readEntries.keys().next().value);
    out.append(div);
  }
  div.className = "entry read" + (e.exit === 0 ? "" : " failed");
  const line = document.createElement("div");
  line.className = "cmdline";
  line.textContent = "$ " + e.shown;
  const sum = document.createElement("pre");
  sum.className = e.exit === 0 ? "stdout" : "stderr";
  sum.textContent = (e.exit === 0 ? "✓ " : "✖ exit " + e.exit + ": ") + e.summary;
  div.replaceChildren(line, sum);
  out.scrollTop = out.scrollHeight;
  logCards.note("read", e, div, key);
}

// The workspace registry: each entry's id is its page id (the Log's is
// "command": the store key, the DOM ids and the exit test say so) and
// view the session's view (the Log has none: toasts stay where they were);
// keys the workspace whose keys apply (null: the Log's are app.js's).
// shown() runs when it is switched to, left() when it is switched away
// from. focus(start) puts the focus where its keys act after a go-to (g s,
// g o, the Log's palette, esc back: Domain and the Log leave it where it
// is) or, with start, at start-up (Domain's lists and Generate only with a
// project open); false when it took none (start-up then focuses the bar).
const registry = {
  projects: {
    id: "projects", get view() { return projectsWS.view; }, get keys() { return projectsWS; },
    shown: () => projectsWS.shown(), left() {},
    focus() {
      projectsWS.focus();
      return true;
    },
  },
  domain: {
    id: "domain", get view() { return domain.view; }, get keys() { return domain; },
    shown: () => domain.render(), left() {},
    focus(start) {
      if (!start || !page.project) return false;
      $("l-contexts").focus();
      return true;
    },
  },
  schema: {
    id: "schema", get view() { return schema.view; }, get keys() { return schema; },
    shown: () => schema.shown(), left: () => schema.left(),
    focus() {
      schema.focus();
      return true;
    },
  },
  flows: {
    id: "flows", get view() { return flowsWS.view; }, get keys() { return flowsWS; },
    shown: () => flowsWS.shown(), left: () => flowsWS.left(),
    focus(start) {
      if (start && !page.project) return false;
      flowsWS.focus();
      return true;
    },
  },
  rules: {
    id: "rules", get view() { return rulesWS.view; }, get keys() { return rulesWS; },
    shown: () => rulesWS.shown(), left: () => rulesWS.left(),
    focus(start) {
      if (start && !page.project) return false;
      rulesWS.focus();
      return true;
    },
  },
  generate: {
    id: "generate", get view() { return generate.view; }, get keys() { return generate; },
    shown: () => generate.shown(), left() {},
    focus(start) {
      if (start && !page.project) return false;
      generate.focus();
      return true;
    },
  },
  log: { id: "command", view: null, keys: null, shown() {}, left() {}, focus: () => false },
};
const WS = Object.values(registry);
const wsOf = (id) => WS.find((w) => w.id === id) || registry.domain;

// backWS is the workspace a jump came from (Schema's c, Domain's s):
// esc there goes back; any other switch forgets it.
let backWS = "";

// switchTo shows a workspace (by id: domain, schema, generate or command,
// the Log's). back: the workspace to return to with esc.
function switchTo(id, back = "") {
  const w = wsOf(id);
  const was = page.workspace;
  page.workspace = w.id;
  backWS = back;
  store.set("workspace", w.id);
  for (const x of WS) {
    $("ws-" + x.id).hidden = x !== w;
    $("keys-" + x.id).hidden = x !== w;
    const tab = $("ws-tab-" + x.id);
    tab.classList.toggle("on", x === w);
    if (x === w) tab.setAttribute("aria-current", "page");
    else tab.removeAttribute("aria-current");
  }
  $("schema-info").hidden = w.id !== "schema";
  // Toasts go to the workspace on screen; Log keeps the last one.
  if (w.view) session.activate(w.view);
  if (was !== w.id) wsOf(was).left();
  w.shown();
  if (w.id === "command") logCards.render();
  if (shell) shell.sync();
}

// go is a go-to: the workspace, and its focus.
function go(w) {
  switchTo(w.id);
  w.focus(false);
}

// goBack returns to the workspace a jump came from.
function goBack() {
  const to = backWS;
  if (!to) return false;
  go(wsOf(to));
  return true;
}

const session = createSession({ bridge, page, say, setLast, log, setCounts });
page.session = session;

// openProblems is ! in every workspace and the header's counts: one list
// (problems.js, on Domain's state) with Generate's gen.* findings in it.
const openProblems = () => domain.openProblems();

const domain = createDomain({
  bridge,
  page,
  say,
  notice,
  switchTo,
  focusBar,
  // The problems list's jump and the quick fixes of a rule finding: Rules
  // on the rule (esc comes back where the list was opened); mode "edit"
  // opens its editor, "test" runs its tests. false: no rule of it here.
  rulesProblem: Object.assign((p, mode = "", want = null) => {
    if (!rulesWS.isRuleOf(p)) return false;
    if (page.workspace !== "rules") switchTo("rules", page.workspace);
    return rulesWS.openProblem(p, mode, want);
  }, { peek: (p) => rulesWS.isRuleOf(p) }),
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
  // f: the object's machine in Flows (on the Lifecycle row's state or
  // transition); esc there comes back. false: the object has none.
  openFlows: (c, o, key) => {
    switchTo("flows", "domain");
    if (flowsWS.openAt(c, o, key)) return true;
    switchTo("domain");
    return false;
  },
  // The problems list's jump: a machine, state, transition, flow or step
  // problem goes to Flows (esc comes back where the list was opened).
  flowsProblem: Object.assign((p) => {
    const at = flowsWS.locateProblem(p);
    if (!at) return false;
    switchTo("flows", page.workspace === "flows" ? "" : page.workspace);
    flowsWS.openProblem(at);
    return true;
  }, { peek: (p) => !!flowsWS.locateProblem(p), flowsFile: (p) => !!flowsWS.flowsFile(p) }),
  // s: Schema for this object; esc there comes back.
  openSchema: (co) => {
    schema.openFor(co); // first, so showing Schema runs its one search
    switchTo("schema", "domain");
    schema.focus();
  },
  openProblems,
  // The problems list's gen.* rows: the current run's findings, and enter
  // on one opens Generate's Lint there (esc comes back where it was opened).
  genFindings: () => generate.findings(),
  openLint: (p) => {
    if (page.workspace !== "generate") switchTo("generate", page.workspace);
    generate.openLint(p);
  },
}, session);
page.domain = domain;

const schema = createSchema({
  bridge,
  page,
  say,
  focusBar,
  switchTo,
  openProblems,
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
  openProblems,
  focusBar,
  // jump: Trace's source or Lint's finding in Domain; esc there comes back.
  jump: (p) => {
    if (!domain.locate(p)) return false;
    switchTo("domain", "generate");
    domain.jump(p);
    return true;
  },
}, session);
page.generate = generate;

const flowsWS = createFlows({
  bridge,
  page,
  say,
  switchTo,
  openProblems,
  logRead,
  focusBar,
  // o: the machine, state or transition in Domain's Lifecycle tab; esc
  // there comes back.
  openLifecycle: (c, o, key) => {
    switchTo("domain", "flows");
    domain.openLifecycle(c, o, key);
  },
}, session);
page.flows = flowsWS;

const rulesWS = createRules({
  bridge,
  page,
  say,
  switchTo,
  openProblems,
  logRead,
  focusBar,
  // o: the entry's object in Domain on the tab that edits it; esc there
  // comes back.
  openField: (c, o, f) => {
    switchTo("domain", "rules");
    domain.openField(c, o, f);
  },
  openLifecycle: (c, o, key) => {
    switchTo("domain", "rules");
    domain.openLifecycle(c, o, key);
  },
  openObject: (c, o) => {
    switchTo("domain", "rules");
    domain.openObject(c, o);
  },
  // Output: a generated line in Generate's Preview; esc there comes back.
  openGenerate: (path, line) => {
    switchTo("generate", "rules");
    generate.openAt(path, line);
  },
  // . on [3]: the problems list's quick fix of that problem.
  quickFix: (p) => domain.quickFix(p),
  // enter on [3] for a problem about no rule here: Domain's jump.
  jump: (p) => {
    if (!domain.locate(p)) return false;
    switchTo("domain", "rules");
    domain.jump(p);
    return true;
  },
}, session);
page.rules = rulesWS;
session.activate(domain.view);

const projects = createProjects({ bridge, page, store, session, notice, lockNotice, run, showStatus, refreshCounts, say, setLast, log, openExport: (name) => transfer.openExport(name) });
const projectsWS = createProjectsWS({ bridge, page, say, switchTo, openProblems, focusBar }, session, projects);
page.projectsWS = projectsWS;
const transfer = createTransfer({ bridge, page, session, notice, say, log, entry, switching: projects.switching, loadProjects: projects.loadProjects, refreshCounts, showStatus });

// Cancel stops the command in flight (or drops it if it has not started):
// it ends run.cancelled, exit 4.
// Simplified's header Cancel (#run-cancel) is the same handler.
function cancelRun() {
  if (page.running) bridge.send("cancel", { target: page.running });
}
$("cancel").addEventListener("click", cancelRun);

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
    shell.refused(text);
    return;
  }
  if (attachError) {
    $("attach-error").textContent = attachError + " Attach other files, or clear them, to run a command.";
    shell.refused(attachError);
    $("attach").focus();
    return;
  }
  if (history[history.length - 1] !== line) history.push(line);
  history.splice(0, Math.max(0, history.length - 200));
  store.set("history", history);
  cursor = history.length;
  // Run on the line the sheet previewed carries the preview's stamp: a
  // model changed since refuses (cmdassist.js).
  const guard = assist.guardFor();
  input.value = "";
  assist.sent();
  shell.sent(); // the command sheet closes onto the Log
  switchTo("command"); // the reply is the output
  const extra = {}; // attached files went to the worker when attached
  if (!$("stdin-row").hidden) extra.stdin = $("stdin").value;
  if (guard) extra.guard = guard;
  await run(line, extra);
});

$("cmd").addEventListener("keydown", (ev) => {
  if (ev.key === "ArrowUp" && cursor > 0) {
    cursor--;
    ev.target.value = history[cursor];
    ev.preventDefault();
    assist.changed(); // no input event: the preview shown goes
  } else if (ev.key === "ArrowDown" && cursor < history.length) {
    cursor++;
    ev.target.value = history[cursor] ?? "";
    ev.preventDefault();
    assist.changed();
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
const SHARED_KEYS = [[":", "command palette"], ["!", "problems"], [BAR_KEY, "command bar"], ["u U", "undo redo"], ["?", "help"]];
for (const w of ["projects", "domain", "schema", "flows", "rules", "generate"]) {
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
const current = () => wsOf(page.workspace).keys;

// The Log's busy rule is the workspaces': while busy, its keys (: and !)
// and a g prefix with its argument are ignored and counted, never queued.
// The Log is never the session's active view (toasts stay where they
// were), so its count shows in its own line (#log-toast), cleared when
// idle like the workspaces' toasts.
const LOG_KEYS = new Set([":", "!"]);
function logToast(text) {
  $("log-toast").textContent = text;
  say(text);
}
session.view({ idle() { if ($("log-toast").textContent.startsWith(IGNORED)) $("log-toast").textContent = ""; } });
function logIgnore(ev, gArg) {
  if (!session.ignoreKey(ev, gArg, (e) => LOG_KEYS.has(e.key))) return false;
  logToast(IGNORED + " (" + session.ignored + ")");
  return true;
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
  const gArg = gPending || (ev.key === "Escape" && !!backWS);
  if (ws ? ws.ignore(ev, gArg) : logIgnore(ev, gArg)) {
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

// GO are the g prefix's go-tos.
const GO = new Map([["p", registry.projects], ["d", registry.domain], ["s", registry.schema], ["f", registry.flows], ["r", registry.rules], ["o", registry.generate], ["l", registry.log]]);

// dispatch runs a key outside fields and dialogs (the g prefix, then the
// workspace's keys); true when it acted.
function dispatch(ev) {
  if (gPending) {
    gDone();
    const w = GO.get(ev.key);
    if (w) go(w);
    else if (ev.key === "c") {
      say("The output is the Log workspace now: g l");
      session.toast("The output is the Log workspace now: g l");
    }
    else if (ev.key !== "Escape") say("g " + ev.key + ": no such workspace (g p, g d, g s, g f, g r, g o, g l)");
    return true;
  }
  // ; focuses the command bar in every workspace (BAR_KEY; bound nowhere
  // else, so it never shadows a workspace's key).
  if (ev.key === BAR_KEY) {
    focusBar();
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
  // ! is the problems list everywhere.
  if (ev.key === ":") {
    logPalette();
    return true;
  }
  if (ev.key === "!") {
    openProblems();
    return true;
  }
  return false;
}

// logPalette is the Log workspace's palette: it has no elements, so its
// commands are the switches, the command bar and clearing the output.
function logPalette() {
  openPalette({
    entries: [
      { group: "Commands", text: "Focus the command bar", key: BAR_KEY, cli: "", run: focusBar },
      { group: "Commands", text: "Projects workspace", key: "g p", cli: "", run: () => go(registry.projects) },
      { group: "Commands", text: "Domain workspace", key: "g d", cli: "", run: () => go(registry.domain) },
      { group: "Commands", text: "Schema workspace", key: "g s", cli: "", run: () => go(registry.schema) },
      { group: "Commands", text: "Flows workspace", key: "g f", cli: "", run: () => go(registry.flows) },
      { group: "Commands", text: "Rules workspace", key: "g r", cli: "", run: () => go(registry.rules) },
      { group: "Commands", text: "Generate workspace", key: "g o", cli: "", run: () => go(registry.generate) },
      { group: "Commands", text: "Problems", key: "!", cli: cliOf(cmd(["validate"], [])), run: openProblems },
      { group: "Commands", text: "Clear the output", key: "", cli: "", run: () => $("clear").click() },
    ],
    toast: say,
  });
}

for (const w of WS) {
  $("ws-tab-" + w.id).addEventListener("click", () => switchTo(w.id));
}

$("clear").addEventListener("click", () => {
  $("output").replaceChildren();
  logCards.clear();
  say("Output cleared");
});

// The counts open the problems list, which jumps to an element: like !,
// not while busy (ignored and counted). Simplified's one button is the same.
function countsClick() {
  if (session.busy()) {
    session.ignoreOne();
    if (page.workspace === "command") logToast(IGNORED + " (" + session.ignored + ")");
    return;
  }
  openProblems();
}
for (const id of ["warnings", "errors"]) $(id).addEventListener("click", countsClick);

$("notice-reload").addEventListener("click", () => location.reload());

$("stdin-toggle").addEventListener("click", () => assist.changed()); // the preview ran with or without Input
$("stdin-toggle").addEventListener("click", () => {
  const row = $("stdin-row");
  row.hidden = !row.hidden;
  $("stdin-toggle").setAttribute("aria-expanded", String(!row.hidden));
});

// Attached files are checked against the bridge's limits when attached,
// so a command never carries files the bridge would refuse.
// The preview (cmdassist.js) is of the line, Input and these files:
// page.attachKey names them (a new one per change: names, sizes, a hash);
// while they are read (page.attaching) none runs, and the line's preview
// is asked again once they are with the worker.
let attachGen = 0;
page.attachKey = "";
page.attaching = 0;
$("attach").addEventListener("change", async (ev) => {
  attached = {};
  attachError = "";
  page.attaching++;
  page.attachKey = "reading:" + ++attachGen;
  assist.changed(); // the preview of the files before goes now
  $("run").disabled = true; // until the files are read and with the worker
  try {
    await attach(ev);
  } finally {
    $("run").disabled = false;
    page.attaching--;
    page.attachKey = attachKeyOf(++attachGen);
    assist.changed();
  }
});

// attachKeyOf names the attached files' content (FNV-1a over each).
function attachKeyOf(gen) {
  const parts = [String(gen), attachError ? "error" : ""];
  for (const [name, text] of Object.entries(attached)) {
    let x = 0x811c9dc5;
    for (let i = 0; i < text.length; i++) x = Math.imul(x ^ text.charCodeAt(i), 16777619) >>> 0;
    parts.push(name + ":" + text.length + ":" + x.toString(16));
  }
  return parts.join("|");
}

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


if (!window.isSecureContext) {
  notice("This page is not a secure context (plain http on a non-local address), so the browser gives it no storage. Open it on http://127.0.0.1.");
}

const assist = createCmdAssist({ bridge, page, simple: () => !!shell && shell.simple(), sheetOpen: () => $("cmd-sheet").open });
page.assist = assist;
// changed: the layout or the pane changed: the workspaces Simplified draws
// differently (Domain's cards and drill-down, Projects' cards) render
// again; the focus a render dropped goes back where the workspace says.
const layoutChanged = () => {
  assist.changed(); // a preview is the sheet's: a flip drops it (and Run's label)
  const a = document.activeElement;
  domain.render();
  projectsWS.render();
  schema.render();
  generate.render();
  flowsWS.render();
  rulesWS.render();
  logCards.render();
  if (a && a !== document.body && !a.isConnected && page.workspace === "domain") domain.focusSelection();
};
shell = createShell({ store, page, history: () => history, countsClick, cancelRun, opened: () => assist.opened(), lineSet: () => assist.changed(), changed: layoutChanged, imports: () => projectsWS.showImports() });
page.shell = shell;

// Start-up: the workspace last shown, the project last open, and the
// focus where the workspace's keys act (the bar when it takes none).
(async () => {
  switchTo(store.get("workspace", "domain"));
  await projects.loadProjects();
  const last = store.get("project", "");
  // A disk project's id is stable across launches: it reopens while it is
  // served ok.
  if (last && (page.projects.includes(last) || page.disk.some((p) => p.key === last && p.status === "ok"))) await projects.openProject(last);
  // In Simplified the bar is in the closed command sheet: no focus there.
  if (!wsOf(page.workspace).focus(true) && !shell.simple()) $("cmd").focus();
})();
