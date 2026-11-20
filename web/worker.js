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

// switchedReply refuses a request made for another project than the one
// open now (the page sent it before a switch it had not seen land).
function switchedMessage(expect) {
  return "this request was for " + (expect ? "project " + expect : "no project") + ", but " +
    (state.project ? "project " + state.project : "no project") + " is open now, so nothing ran; try again";
}
function switchedReply(argv, expect) {
  const json = Array.isArray(argv) && (argv.includes("--json") || argv.includes("-ojson"));
  const env = { ok: false, data: null, problems: [{ code: "project.switched", severity: "error", message: switchedMessage(expect) }], next: [] };
  return {
    argv: argv || [],
    exit: 5,
    stdout: json ? JSON.stringify(env, null, 2) + "\n" : "",
    stderr: json ? "" : "error: " + switchedMessage(expect) + "\n",
    wrote: false,
    switched: true,
  };
}
// stale: msg names a project (expect) other than the open one.
const stale = (msg) => Object.hasOwn(msg, "expect") && String(msg.expect ?? "") !== state.project;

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
    limits: { files: self.domainforge.maxFiles, bytes: self.domainforge.maxDocumentBytes, archive: self.domainforge.maxArchive, expr: self.domainforge.maxCheckExpr },
    templates: JSON.parse(self.domainforge.templates || "[]"),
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
  adopt(name, release);
  if (release) await sweep(name);
  return status();
}

// adopt makes name the open project, with its lock when release is given
// (else read-only, waiting for the lock).
function adopt(name, release) {
  close();
  state.project = name;
  listen(name);
  if (release) {
    state.writable = true;
    state.release = release;
  } else {
    state.waiting = wait(name);
  }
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
    if (stale(msg)) return switchedReply(argv, msg.expect);
    const project = state.project;
    const res = await Promise.race([df.run(argv, {
      id: msg.id,
      project: project ? self.dfProjects.dir(project) : "",
      writable: state.writable,
      api: API,
      files: msg.files ?? state.attached,
      stdin: typeof msg.stdin === "string" ? msg.stdin : "",
      inproc: !!msg.inproc,
      stamp: !!msg.stamp,
      guard: msg.guard, // as sent: the bridge refuses one that is not a stamp, never drops it
    }), dead]);
    if (res.wrote && state.channel && state.project === project) state.channel.postMessage({ wrote: true });
    return { argv, line: df.line(argv), exit: res.exit, stdout: res.stdout, stderr: res.stderr, inproc: res.inproc, wrote: !!res.wrote, stamp: res.stamp };
  },

  // export zips the open project (Export .zip): {ok, data (bytes), files,
  // name}. specsOnly: the generated files and gen/.manifest only.
  async export(msg) {
    if (stale(msg)) return { ok: false, code: "project.switched", error: switchedMessage(msg.expect) };
    if (!state.project) throw new Error("no project is open (pick or create one)");
    const df = await Promise.race([engine, dead]);
    const res = await Promise.race([df.exportZip({ project: self.dfProjects.dir(state.project), specsOnly: !!msg.specsOnly }), dead]);
    if (!res.ok) return { ok: false, code: res.code || "", error: res.error };
    return { ok: true, data: res.data, files: res.files, name: state.project };
  },

  // import makes a new project from a zip (kind "zip", data: bytes) or an
  // apply document (kind "document", data: text, filename): the archive is
  // checked first (every cap, before anything is written); then the
  // project's lock is taken before it is looked for, so the rollback (any
  // failure removes the project it made) never removes another tab's.
  async import(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    const df = await Promise.race([engine, dead]);
    const zip = msg.kind === "zip";
    let bytes = null;
    if (zip) {
      bytes = msg.data instanceof Uint8Array ? msg.data : new Uint8Array(msg.data || new ArrayBuffer(0));
      const chk = await Promise.race([df.checkZip(bytes), dead]);
      if (!chk.ok) return { ok: false, code: chk.code || "", error: chk.error };
    } else if (typeof msg.data !== "string") {
      throw new Error("an apply document is text");
    }
    if (name === state.project) throw new Error("project " + name + " exists already: choose another name");
    const release = await take(name);
    if (!release) throw new Error("project " + name + " is open in another tab");
    // Under its lock: an import marker left there is an import that
    // never finished (its tab closed), so it goes; an empty directory is
    // reused; anything else is a project.
    const kind = await self.dfProjects.kind(name);
    if (kind === "importing") {
      try { await self.dfProjects.remove(name); } catch { /* checked next */ }
    } else if (kind !== "none" && kind !== "empty") {
      release();
      throw new Error("project " + name + " exists already: choose another name");
    }
    // The open project stays open until the import succeeded: the new one
    // is written through its own directory under the lock taken here, and
    // adopted only then.
    let ok = false;
    try {
      await self.dfProjects.create(name);
      const dir = self.dfProjects.dir(name);
      // The marker first, removed last: a tab closed in between leaves an
      // import the picker hides and the next lock holder removes.
      await self.dfOPFS.write(dir, self.dfProjects.marker, new TextEncoder().encode("import in progress\n"));
      const runs = [];
      let fail = null;
      let done = null;
      try {
        if (zip) {
          const res = await Promise.race([df.importZip(bytes, { project: dir }), dead]);
          if (!res.ok) fail = { code: res.code || "", error: res.error };
          else done = { files: res.files, skipped: res.skipped, wrapper: res.wrapper };
        } else {
          const file = String(msg.filename || "document.yaml").slice(0, 200);
          const opts = { project: dir, writable: true, api: API, files: {}, stdin: "", inproc: false };
          for (const argv of [["init", name], ["apply", "-f", file]]) {
            const res = await Promise.race([df.run(argv, { ...opts, files: argv[0] === "apply" ? { [file]: msg.data } : {} }), dead]);
            runs.push({ argv, line: df.line(argv), exit: res.exit, stdout: res.stdout, stderr: res.stderr });
            if (res.exit !== 0) {
              fail = { code: "", error: (res.stderr || res.stdout || "").trim() || df.line(argv) + " failed" };
              break;
            }
          }
          if (!fail) done = { files: 0, skipped: [] };
        }
      } catch (e) {
        fail = { code: "", error: String((e && e.message) || e) };
      }
      if (done) {
        await self.dfOPFS.remove(dir, self.dfProjects.marker);
        adopt(name, release);
        ok = true;
        return { ok: true, ...done, runs, ...status() };
      }
      // All or nothing: the project this request made goes (under its
      // lock, which is let go after); the open project stays as it was.
      try { await self.dfProjects.remove(name); } catch { /* an empty directory at worst */ }
      return { ok: false, ...fail, runs, ...status() };
    } finally {
      if (!ok) release();
    }
  },

  // attach keeps the page's attached files for every later run (sent once,
  // when they change, not with each command).
  async attach(msg) {
    const files = msg.files && typeof msg.files === "object" ? msg.files : {};
    state.attached = Object.fromEntries(Object.entries(files).filter(([, v]) => typeof v === "string"));
    return { ok: true, files: Object.keys(state.attached).length };
  },

  async list() {
    // Imports that never finished: removed by whoever can take their lock
    // (a tab importing holds it, so its import is left alone).
    for (const name of await self.dfProjects.all()) {
      if (name === state.project || (await self.dfProjects.kind(name)) !== "importing") continue;
      const release = await take(name);
      if (!release) continue;
      try {
        if ((await self.dfProjects.kind(name)) === "importing") await self.dfProjects.remove(name);
      } catch { /* tried again next time */ } finally {
        release();
      }
    }
    return { ok: true, projects: await self.dfProjects.list(), ...status() };
  },

  async create(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    // An empty directory (a create whose init never ran) is reused.
    const kind = await self.dfProjects.kind(name);
    if (kind !== "none" && kind !== "empty") throw new Error("project " + name + " exists already");
    await self.dfProjects.create(name);
    return { ok: true, ...(await open(name)) };
  },

  // open opens a finished project only: one an import is still writing
  // (or never finished), or a directory without domainforge.yaml, is not
  // one.
  async open(msg) {
    const name = String(msg.project ?? "");
    if (self.dfProjects.valid(name) && name !== state.project) {
      const kind = await self.dfProjects.kind(name);
      if (kind === "importing") throw new Error("project " + name + " is being imported (or its import never finished): it opens once the import is done");
      if (kind === "empty" || kind === "incomplete") throw new Error(name + " is not a project: it has no domainforge.yaml");
    }
    return { ok: true, ...(await open(name)) };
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
  // exprLex is not queued either: the expression editor's lexer (pure Go,
  // no project, no OPFS) answers at once, so highlighting never waits
  // behind a run. {text, cursor} -> {roles, in_string, token_start, token}.
  if (msg.type === "exprLex") {
    // Always one reply: a throw (the engine gone mid-call) is an error reply.
    engine.then((df) => {
      try {
        postMessage({ id: msg.id, ok: true, ...df.exprLex(String(msg.text ?? ""), Number(msg.cursor) || 0) });
      } catch (err) {
        postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) });
      }
    }).catch((err) => postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) }));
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
      (reply) => {
        if (!reply) return;
        // An export's bytes move to the page rather than being copied.
        if (reply.data instanceof Uint8Array) postMessage({ id: msg.id, ...reply }, [reply.data.buffer]);
        else postMessage({ id: msg.id, ...reply });
      },
      (err) => postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) }),
    );
};
