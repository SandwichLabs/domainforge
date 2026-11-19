// The playground's engine: one long-lived Go wasm instance running the real
// CLI (cmd/domainforge/main_js.go), and the project's Web Lock. Requests
// are {id, type, ...} and each gets one reply {id, ...}; they are handled
// one at a time in arrival order, so writes are exclusive by construction.
// docs/contract.md has the protocol; CLAUDE.md (Browser playground) the
// rules.
"use strict";

importScripts("wasm_exec.js", "opfs.js");

const LOCK = (name) => "domainforge:project:" + name;
const API = self.location.origin + "/api/schema";

const state = {
  project: "", // the open project's name
  writable: false, // this tab holds its lock
  release: null, // lets go of the lock
  waiting: null, // aborts the queued request for the lock
  channel: null, // the project's BroadcastChannel: "the files changed"
  attached: {}, // {path: content}: the page's attached files (attach), for every run
  running: 0, // the id of the run in flight
  stop: 0, // the id of the run in flight a cancel asked to stop
  cancelled: new Set(), // ids of queued runs already answered run.cancelled
};

// cancelledReply is what a run cancelled before it started gets.
function cancelledReply(argv) {
  const json = Array.isArray(argv) && (argv.includes("--json") || argv.includes("-ojson"));
  const env = { ok: false, data: null, problems: [{ code: "run.cancelled", severity: "error", message: "cancelled" }], next: [] };
  return {
    argv: argv || [],
    exit: 4,
    stdout: json ? JSON.stringify(env, null, 2) + "\n" : "",
    stderr: json ? "" : "error: cancelled\n",
    wrote: false,
    cancelled: true,
  };
}

function status(extra = {}) {
  return { type: "status", project: state.project, writable: state.writable, ...extra };
}

// dead rejects when the Go instance exits (a fatal error kills it): every
// request in flight or queued fails with it instead of waiting forever.
let died;
const dead = new Promise((_, reject) => { died = reject; });
dead.catch(() => { /* observed by the requests that race it */ });

const engine = (async () => {
  if (!self.navigator.storage || !self.navigator.locks) {
    throw new Error("this page needs browser storage (OPFS) and Web Locks: open it on http://127.0.0.1 or https");
  }
  const go = new self.Go();
  const t0 = performance.now();
  const { instance } = await WebAssembly.instantiateStreaming(fetch("domainforge.wasm"), go.importObject);
  go.run(instance).then(
    () => died(new Error("the engine stopped")),
    (e) => died(new Error("the engine stopped: " + String((e && e.message) || e))),
  );
  // instantiateStreaming above has no timeout: fetching and compiling the
  // bundle takes as long as it takes (the page says "loading the engine").
  // Go's main then sets self.domainforge; allow it the same 60 s as the
  // exit test's first-load poll, and stop at once if the instance exits.
  let exited = false;
  dead.catch(() => { exited = true; });
  const deadline = performance.now() + 60000;
  while (!self.domainforge && !exited && performance.now() < deadline) await new Promise((r) => setTimeout(r, 10));
  if (exited) await dead;
  if (!self.domainforge) throw new Error("the engine did not start within 60 s");
  postMessage(status({
    engine: "ready",
    load_ms: Math.round(performance.now() - t0),
    limits: { files: self.domainforge.maxFiles, bytes: self.domainforge.maxDocumentBytes },
  }));
  return self.domainforge;
})();
engine.catch((e) => postMessage(status({ error: String(e.message || e), fatal: true })));
dead.catch((e) => postMessage(status({ error: e.message + "; reload the page", fatal: true })));

// channel tells the project's other tabs that its files changed (this tab
// wrote), and tells this page when another tab's did.
function listen(name) {
  if (state.channel) state.channel.close();
  state.channel = null;
  if (!name || typeof BroadcastChannel !== "function") return;
  state.channel = new BroadcastChannel(LOCK(name));
  state.channel.onmessage = () => postMessage(status({ files: "changed" }));
}

// sweep removes temp files an interrupted write left; only the lock
// holder calls it.
async function sweep(name) {
  try {
    await self.dfOPFS.sweep(self.dfProjects.dir(name));
  } catch { /* the project's commands report what is wrong with it */ }
}

// take tries for the project's lock without waiting; held until release.
function take(name) {
  return new Promise((resolve, reject) => {
    navigator.locks.request(LOCK(name), { ifAvailable: true }, (lock) => {
      if (!lock) {
        resolve(null);
        return undefined;
      }
      return new Promise((release) => resolve(release));
    }).catch(reject);
  });
}

// wait queues a request for the lock: the tab turns writable when the other
// tab lets go, unless that tab removed the project.
function wait(name) {
  const ac = new AbortController();
  navigator.locks.request(LOCK(name), { signal: ac.signal }, async (lock) => {
    if (!lock || state.project !== name || state.writable) return undefined;
    const exists = await self.dfProjects.exists(name);
    // The tab may have switched project while we looked.
    if (state.project !== name || state.writable) return undefined;
    if (!exists) {
      state.waiting = null;
      close();
      postMessage(status({ removed: name, notice: "project " + name + " was removed in another tab" }));
      return undefined; // lets go of the lock at once
    }
    await sweep(name);
    if (state.project !== name || state.writable) return undefined;
    return new Promise((release) => {
      state.release = release;
      state.writable = true;
      state.waiting = null;
      postMessage(status({ changed: true }));
    });
  }).catch(() => { /* aborted: the tab closed or switched project */ });
  return ac;
}

function close() {
  if (state.release) state.release();
  if (state.waiting) state.waiting.abort();
  listen("");
  Object.assign(state, { project: "", writable: false, release: null, waiting: null });
}

async function open(name) {
  if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
  if (!(await self.dfProjects.exists(name))) throw new Error("no project " + name + " in this browser");
  if (state.project === name) return status();
  close();
  const release = await take(name);
  state.project = name;
  listen(name);
  if (release) {
    state.writable = true;
    state.release = release;
    await sweep(name);
  } else {
    state.waiting = wait(name);
  }
  return status();
}

const handlers = {
  async run(msg) {
    const df = await Promise.race([engine, dead]);
    if (state.writable && state.project) {
      // What a failed write of an earlier run could not remove at once.
      try { await self.dfOPFS.sweepLeftovers(self.dfProjects.dir(state.project)); } catch { /* the run reports it */ }
    }
    let argv = msg.argv;
    if (!Array.isArray(argv)) {
      const split = df.split(String(msg.line ?? ""));
      if (split.error) return { exit: 2, stdout: "", stderr: "error: " + split.error + "\n", wrote: false };
      argv = split.argv;
    }
    if (state.stop === msg.id) return cancelledReply(argv);
    const project = state.project;
    const res = await Promise.race([df.run(argv, {
      id: msg.id,
      project: project ? self.dfProjects.dir(project) : "",
      writable: state.writable,
      api: API,
      files: msg.files ?? state.attached,
      stdin: typeof msg.stdin === "string" ? msg.stdin : "",
      inproc: !!msg.inproc,
    }), dead]);
    if (res.wrote && state.channel && state.project === project) state.channel.postMessage({ wrote: true });
    return { argv, line: df.line(argv), exit: res.exit, stdout: res.stdout, stderr: res.stderr, inproc: res.inproc, wrote: !!res.wrote };
  },

  // attach keeps the page's attached files for every later run (sent once,
  // when they change, not with each command).
  async attach(msg) {
    const files = msg.files && typeof msg.files === "object" ? msg.files : {};
    state.attached = Object.fromEntries(Object.entries(files).filter(([, v]) => typeof v === "string"));
    return { ok: true, files: Object.keys(state.attached).length };
  },

  async list() {
    return { ok: true, projects: await self.dfProjects.list(), ...status() };
  },

  async create(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    if (await self.dfProjects.exists(name)) throw new Error("project " + name + " exists already");
    await self.dfProjects.create(name);
    return { ok: true, ...(await open(name)) };
  },

  async open(msg) {
    return { ok: true, ...(await open(String(msg.project ?? ""))) };
  },

  async close() {
    close();
    return { ok: true, ...status() };
  },

  // remove needs the project's lock: this tab's, or one no tab holds.
  async remove(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
    if (state.project === name) {
      if (!state.writable) throw new Error("project " + name + " is open in another tab; close it there first");
      await self.dfProjects.remove(name);
      close();
      return { ok: true, ...status() };
    }
    const release = await take(name);
    if (!release) throw new Error("project " + name + " is open in another tab; close it there first");
    try {
      await self.dfProjects.remove(name);
    } finally {
      release();
    }
    return { ok: true, ...status() };
  },

  async files() {
    if (!state.project) throw new Error("no project is open");
    return { ok: true, files: await self.dfProjects.files(state.project) };
  },

  async status() {
    return { ok: true, ...status() };
  },
};

let queue = Promise.resolve();
const queued = new Map(); // run ids waiting their turn -> argv (null for a line)
self.onmessage = (e) => {
  const msg = e.data || {};
  // cancel is not queued: {target} is a run in flight (its context is
  // cancelled) or still queued (answered run.cancelled now, and skipped
  // when its turn comes). Any other target is a no-op.
  if (msg.type === "cancel") {
    const target = msg.target;
    let cancelled = false;
    if (typeof target === "number" && target === state.running) {
      state.stop = target; // if Go has not started it yet
      engine.then((df) => df.cancel(target), () => {});
      cancelled = true;
    } else if (typeof target === "number" && queued.has(target)) {
      state.cancelled.add(target);
      postMessage({ id: target, ...cancelledReply(queued.get(target)) });
      queued.delete(target);
      cancelled = true;
    }
    postMessage({ id: msg.id, ok: true, cancelled });
    return;
  }
  const handler = handlers[msg.type];
  if (msg.type === "run" && typeof msg.id === "number") queued.set(msg.id, Array.isArray(msg.argv) ? msg.argv : null);
  queue = queue
    .then(() => {
      queued.delete(msg.id);
      if (state.cancelled.delete(msg.id)) return null; // answered already
      if (!handler) return Promise.reject(new Error("unknown request type " + msg.type));
      if (msg.type !== "run") return handler(msg);
      state.running = msg.id;
      return handler(msg).finally(() => { state.running = 0; });
    })
    .then(
      (reply) => { if (reply) postMessage({ id: msg.id, ...reply }); },
      (err) => postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) }),
    );
};
