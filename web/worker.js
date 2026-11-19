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
};

function status(extra = {}) {
  return { type: "status", project: state.project, writable: state.writable, ...extra };
}

const engine = (async () => {
  if (!self.navigator.storage || !self.navigator.locks) {
    throw new Error("this page needs browser storage (OPFS) and Web Locks: open it on http://127.0.0.1 or https");
  }
  const go = new self.Go();
  const t0 = performance.now();
  const { instance } = await WebAssembly.instantiateStreaming(fetch("domainforge.wasm"), go.importObject);
  go.run(instance).then(() => postMessage(status({ error: "the engine stopped; reload the page" })));
  for (let i = 0; i < 200 && !self.domainforge; i++) await new Promise((r) => setTimeout(r, 10));
  if (!self.domainforge) throw new Error("the engine did not start");
  postMessage(status({ engine: "ready", load_ms: Math.round(performance.now() - t0) }));
  return self.domainforge;
})();
engine.catch((e) => postMessage(status({ error: String(e.message || e) })));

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
// tab lets go.
function wait(name) {
  const ac = new AbortController();
  navigator.locks.request(LOCK(name), { signal: ac.signal }, (lock) => {
    if (!lock || state.project !== name || state.writable) return undefined;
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
  Object.assign(state, { project: "", writable: false, release: null, waiting: null });
}

async function open(name) {
  if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
  if (!(await self.dfProjects.exists(name))) throw new Error("no project " + name + " in this browser");
  if (state.project === name) return status();
  close();
  const release = await take(name);
  state.project = name;
  if (release) {
    state.writable = true;
    state.release = release;
  } else {
    state.waiting = wait(name);
  }
  return status();
}

const handlers = {
  async run(msg) {
    const df = await engine;
    let argv = msg.argv;
    if (!Array.isArray(argv)) {
      const split = df.split(String(msg.line ?? ""));
      if (split.error) return { exit: 2, stdout: "", stderr: "error: " + split.error + "\n" };
      argv = split.argv;
    }
    const res = await df.run(argv, {
      project: state.project ? self.dfProjects.dir(state.project) : "",
      writable: state.writable,
      api: API,
      files: msg.files ?? {},
      stdin: typeof msg.stdin === "string" ? msg.stdin : "",
      inproc: !!msg.inproc,
    });
    return { argv, exit: res.exit, stdout: res.stdout, stderr: res.stderr, inproc: res.inproc };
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
self.onmessage = (e) => {
  const msg = e.data || {};
  const handler = handlers[msg.type];
  queue = queue
    .then(() => (handler ? handler(msg) : Promise.reject(new Error("unknown request type " + msg.type))))
    .then(
      (reply) => postMessage({ id: msg.id, ...reply }),
      (err) => postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) }),
    );
};
