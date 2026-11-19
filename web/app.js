// The playground page (W1): a project picker and a command bar that runs
// the real CLI in the worker. Output is exactly what a terminal shows:
// stdout, then stderr, then the exit code when it is not 0.
import { Bridge } from "./bridge.js";

const $ = (id) => document.getElementById(id);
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
};
// send is the worker protocol itself, for the exit test and the console.
page.send = (type, payload) => bridge.send(type, payload);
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

function notice(text) {
  $("notice").textContent = text;
  $("notice").hidden = !text;
}

function showStatus(s) {
  if (s.error) {
    page.error = s.error;
    $("engine").textContent = "engine failed";
    notice(s.error);
  }
  if (s.engine === "ready") {
    page.ready = true;
    $("engine").textContent = "engine ready · " + s.load_ms + " ms";
  }
  if (s.project !== undefined) {
    page.project = s.project;
    page.writable = !!s.writable;
    $("project-button").textContent = (s.project || "no project") + " ▾";
    const lock = $("lock-state");
    lock.hidden = !s.project || s.writable;
    lock.textContent = "read-only";
    if (s.project && !s.writable) {
      notice("Read-only: " + s.project + " is open in another tab, so this tab refuses writes. It becomes writable when the other tab closes the project.");
    } else if (!page.error) {
      notice("");
    }
    if (s.project) store.set("project", s.project);
  }
}
bridge.onstatus = showStatus;

function entry(e) {
  const div = document.createElement("div");
  div.className = "entry" + (e.exit === 0 ? "" : " failed");
  div.dataset.exit = String(e.exit);
  const line = document.createElement("div");
  line.className = "cmdline";
  line.textContent = "$ domainforge " + e.line;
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

async function refreshCounts() {
  if (!page.project) {
    $("warnings").textContent = "⚠ 0";
    $("errors").textContent = "✖ 0";
    return;
  }
  const res = await bridge.send("run", { argv: ["validate", "--json"] });
  let warnings = 0;
  let errors = 0;
  try {
    for (const p of JSON.parse(res.stdout).problems) {
      if (p.severity === "error") errors++;
      else if (p.severity === "warning") warnings++;
    }
  } catch { /* no project files yet */ }
  $("warnings").textContent = "⚠ " + warnings;
  $("errors").textContent = "✖ " + errors;
  $("warnings").setAttribute("aria-label", warnings + " warnings");
  $("errors").setAttribute("aria-label", errors + " errors");
}

// run sends one command line and records what came back.
async function run(line, extra = {}) {
  line = line.trim().replace(/^domainforge(\s+|$)/, "");
  if (!line) return null;
  page.busy++;
  try {
    const res = await bridge.send("run", { line, ...extra });
    const e = { line, argv: res.argv || [], exit: res.exit ?? 70, stdout: res.stdout ?? "", stderr: res.stderr ?? res.error ?? "" };
    page.entries.push(e);
    entry(e);
    $("last").textContent = "domainforge " + line;
    await refreshCounts();
    return e;
  } finally {
    page.busy--;
  }
}

async function loadProjects() {
  const res = await bridge.send("list");
  if (res.ok) {
    page.projects = res.projects;
    showStatus(res);
  }
  const list = $("project-list");
  list.replaceChildren();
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

async function openProject(name) {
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

async function createProject(name) {
  const res = await bridge.send("create", { project: name });
  if (!res.ok) {
    notice(res.error);
    return;
  }
  showStatus(res);
  $("projects").close();
  await loadProjects();
  await run("init " + name);
}

$("cmd-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const input = $("cmd");
  const line = input.value;
  if (!line.trim()) return;
  if (history[history.length - 1] !== line) history.push(line);
  history.splice(0, Math.max(0, history.length - 200));
  store.set("history", history);
  cursor = history.length;
  input.value = "";
  const extra = { files: attached };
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

document.addEventListener("keydown", (ev) => {
  const typing = ev.target instanceof HTMLInputElement || ev.target instanceof HTMLTextAreaElement;
  if (ev.ctrlKey && ev.key === "l") {
    ev.preventDefault();
    $("output").replaceChildren();
  } else if (ev.key === ":" && !typing && !$("projects").open) {
    ev.preventDefault();
    $("cmd").focus();
  }
});

$("stdin-toggle").addEventListener("click", () => {
  const row = $("stdin-row");
  row.hidden = !row.hidden;
  $("stdin-toggle").setAttribute("aria-expanded", String(!row.hidden));
});

$("attach").addEventListener("change", async (ev) => {
  attached = {};
  for (const f of ev.target.files) attached[f.name] = await f.text();
  $("attached").textContent = Object.keys(attached).join(", ");
});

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
  await loadProjects();
  const last = store.get("project", "");
  if (last && page.projects.includes(last)) await openProject(last);
  $("cmd").focus();
})();
