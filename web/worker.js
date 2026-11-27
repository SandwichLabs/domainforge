// The playground's engine: one long-lived Go wasm instance running the real
// CLI (cmd/domainforge/main_js.go), and the project's Web Lock. Requests
// are {id, type, ...} and each gets one reply {id, ...}; they are handled
// one at a time in arrival order, so writes are exclusive by construction.
// docs/contract.md has the protocol; docs/playground.md the
// rules.
"use strict";

importScripts("wasm_exec.js", "opfs.js", "disk.js");

const LOCK = (name) => "domainforge:project:" + name;
const API = self.location.origin + "/api/schema";
// A disk project (serve --project; docs/playground.md, Disk projects) is
// keyed "disk:<id>" (no OPFS name has a colon): its lock is
// domainforge:disk:<id>, its engine directory /disk/<id>, and none of the
// OPFS sweeps, markers or leftovers below run for it.
const isDisk = (key) => self.dfDisk.isKey(key);
const lockOf = (key) => (isDisk(key) ? self.dfDisk.lock(key) : LOCK(key));
const dirOf = (key) => (isDisk(key) ? self.dfDisk.dir(key) : self.dfProjects.dir(key));
// diskOpts are a bridge call's files API options for a disk project.
const diskOpts = (key) => (isDisk(key) ? { filesApi: self.dfDisk.base, token: self.dfDisk.token } : {});
// DISK_CLI refuses the verbs a disk project does not have here.
const DISK_CLI = (label) => label + " is a project on disk (domainforge serve --project): rename, delete and duplicate are CLI only; here it opens, exports .zip and copies into this browser";

const state = {
  project: "", // the open project's key: its OPFS name, or disk:<id>
  label: "", // what messages call it: the OPFS name, or the disk project's name
  writable: false, // this tab holds its lock
  release: null, // lets go of the lock
  waiting: null, // aborts the queued request for the lock
  channel: null, // the project's BroadcastChannel: "the files changed"
  attached: {}, // {path: content}: the page's attached files (attach), for every run
  running: 0, // the id of the run in flight
  stop: 0, // the id of the run in flight a cancel asked to stop
  cancelled: new Set(), // ids of queued runs already answered run.cancelled
  openedHash: "", // read-only: the hash of the opened project's domainforge.yaml (rename records)
};

// Test pauses, only in a worker started with ?dftest (the browser tests'
// pages, app.js; never otherwise): a test arms a point (testArm), waits
// until the worker reaches it (testWait), changes OPFS or takes a lock
// behind the worker's back, then lets it go on (testResume). The points
// sit between two awaits a real interleaving can split: rename.taken
// (rename's old lock taken, before its look at the kind), consistent.taken
// and consistent.signed (a consistent read's lock taken, or its first
// signature taken, before the look), write.first (a write run's first OPFS
// write landed, opfs.js wroteOnce). None of these messages is queued.
const TESTING = new URLSearchParams(self.location.search).has("dftest");
const pauses = new Map(); // point -> {hit, go}: deferreds
function deferred() {
  let resolve;
  const p = new Promise((r) => { resolve = r; });
  return { p, resolve };
}
async function testPause(point) {
  const e = TESTING ? pauses.get(point) : undefined;
  if (!e || e.used) return;
  e.used = true;
  e.hit.resolve();
  await e.go.p;
  pauses.delete(point);
}
self.dfPause = testPause;
// With ?dftest, every fetch of the files API from this worker is counted
// (testDiskCalls): disk.js's and the engine's alike.
let filesFetches = 0;
if (TESTING) {
  const real = self.fetch.bind(self);
  self.fetch = (input, init) => {
    const u = typeof input === "string" ? input : (input && input.url) || String(input);
    if (u.includes("/api/files")) filesFetches++;
    return real(input, init);
  };
}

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
// A disk project is named by its name, never its key (disk:<id>): the
// reply reaches the Log.
function switchedMessage(expect) {
  return "this request was for " + (expect ? "project " + labelOf(expect) : "no project") + ", but " +
    (state.project ? "project " + labelOf(state.project) : "no project") + " is open now, so nothing ran; try again";
}
// labelOf is what a message calls the project keyed key: an OPFS
// project's name; a disk project's name (the open one's label, else the
// last list's), never its key.
function labelOf(key) {
  key = String(key ?? "");
  if (!isDisk(key)) return key;
  if (key === state.project && state.label) return state.label;
  return self.dfDisk.nameOf(key);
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
  return { type: "status", project: state.project, label: state.label || labelOf(state.project), writable: state.writable, ...extra };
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
    limits: JSON.parse(self.domainforge.limits || "{}"), // bridge.Limits (web/limits.js)
    templates: JSON.parse(self.domainforge.templates || "[]"),
  }));
  return self.domainforge;
})();
engine.catch((e) => postMessage(status({ error: String(e.message || e), fatal: true })));
dead.catch((e) => postMessage(status({ error: e.message + "; reload the page", fatal: true })));

// The project protocol (the projects channel, locks, open, consistent
// reads, claim, ident), loaded here so it runs where its code stood.
importScripts("worker-lock.js");

const handlers = {
  async run(msg) {
    const df = await Promise.race([engine, dead]);
    if (state.writable && state.project && !isDisk(state.project)) {
      // What a failed write of an earlier run could not remove at once.
      try { await self.dfOPFS.sweepLeftovers(self.dfProjects.dir(state.project)); } catch { /* the run reports it */ }
    }
    let argv = msg.argv;
    if (!Array.isArray(argv)) {
      const split = df.split(String(msg.line ?? ""));
      if (split.error) return { exit: 2, stdout: "", stderr: "error: " + split.error + "\n", wrote: false };
      argv = split.argv;
    }
    // run.held:<command> (the browser tests): this run held before it
    // starts, as a long run queued ahead of others would be; a cancel
    // meanwhile answers it cancelled.
    if (TESTING) await testPause("run.held:" + argv.filter((a) => !String(a).startsWith("-")).slice(0, 2).join(" "));
    if (state.stop === msg.id) return cancelledReply(argv);
    if (stale(msg)) return switchedReply(argv, msg.expect);
    const project = state.project;
    // A write run of the open project marks it before its first OPFS write
    // (opfs.js writingMark) and unmarks it after: a tab reading it without
    // the lock (consistent) waits for the whole write, however it pauses.
    // A disk project has no sentinel: the server's lease keeps its writes
    // out of other readers (docs/playground.md, Writes and conflicts).
    const writing = state.writable && project && !isDisk(project) ? { dir: self.dfProjects.dir(project), made: false } : null;
    self.dfWriting = writing;
    let res;
    try {
      res = await Promise.race([df.run(argv, {
        id: msg.id,
        project: project ? dirOf(project) : "",
        writable: state.writable,
        api: API,
        ...diskOpts(project),
        files: msg.files ?? state.attached,
        stdin: typeof msg.stdin === "string" ? msg.stdin : "",
        inproc: !!msg.inproc,
        stamp: !!msg.stamp,
        guard: msg.guard, // as sent: the bridge refuses one that is not a stamp, never drops it
        guardShown: !!msg.guardShown, // the guard is the stamp of what the page showed (page.changed_since_shown)
      }), dead]);
    } finally {
      self.dfWriting = null;
      if (writing && writing.made) {
        try { await self.dfOPFS.clearWriting(writing.dir); } catch { /* the next lock holder's sweep, or list */ }
      }
    }
    if (res.wrote && state.channel && state.project === project) state.channel.postMessage({ wrote: true });
    // init made a project the other tabs' lists can show now.
    if (res.wrote && argv.find((a) => !a.startsWith("-")) === "init") announce();
    return { argv, line: df.line(argv), exit: res.exit, stdout: res.stdout, stderr: res.stderr, inproc: res.inproc, wrote: !!res.wrote, stamp: res.stamp, diskStamp: res.diskStamp };
  },

  // export zips the open project (Export .zip): {ok, data (bytes), files,
  // name}. specsOnly: the generated files and gen/.manifest only.
  // project: another project than the open one (the Projects workspace's
  // x), zipped without its lock, as a read-only tab reads.
  async export(msg) {
    if (stale(msg)) return { ok: false, code: "project.switched", error: switchedMessage(msg.expect) };
    const target = msg.project !== undefined ? String(msg.project) : state.project;
    if (isDisk(target)) {
      // One tree: one state (the server's lease keeps a command's writes
      // out of it); skipped entries are never in the zip. No consistent():
      // that is OPFS's.
      const e = await diskEntry(target);
      const df = await Promise.race([engine, dead]);
      const res = await Promise.race([df.exportZip({ project: dirOf(target), specsOnly: !!msg.specsOnly, ...diskOpts(target) }), dead]);
      if (!res.ok) return { ok: false, code: res.code || "", error: res.error };
      return { ok: true, data: res.data, files: res.files, name: slug(e.name) };
    }
    let name = state.project;
    if (msg.project !== undefined && String(msg.project) !== state.project) {
      name = String(msg.project);
      await finished(name);
    }
    if (!name) throw new Error("no project is open (pick or create one)");
    const df = await Promise.race([engine, dead]);
    // A consistent read (consistent): another tab may be writing it.
    const res = await consistent(name, () => Promise.race([df.exportZip({ project: self.dfProjects.dir(name), specsOnly: !!msg.specsOnly }), dead]));
    if (!res.ok) return { ok: false, code: res.code || "", error: res.error };
    return { ok: true, data: res.data, files: res.files, name };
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
    // Under its lock (claim): an import that never finished goes, an
    // empty directory is reused, anything else refuses.
    const release = await claim(name);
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
        announce({ names: [name] });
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

  // copy is "copy into this browser": a disk project's export, imported as
  // a new OPFS project named dest through import's own path (claim, the
  // marker, all or nothing), which then opens, as an import does.
  async copy(msg) {
    const key = String(msg.project ?? "");
    if (!isDisk(key)) throw new Error("copy into this browser is for a project on disk");
    const e = await diskEntry(key);
    const df = await Promise.race([engine, dead]);
    const zip = await Promise.race([df.exportZip({ project: dirOf(key), specsOnly: false, ...diskOpts(key) }), dead]);
    if (!zip.ok) return { ok: false, code: zip.code || "", error: zip.error, ...status() };
    const res = await handlers.import({ project: msg.dest, kind: "zip", data: zip.data });
    return { ...res, source: e.name };
  },

  // attach keeps the page's attached files for every later run (sent once,
  // when they change, not with each command).
  async attach(msg) {
    const files = msg.files && typeof msg.files === "object" ? msg.files : {};
    state.attached = Object.fromEntries(Object.entries(files).filter(([, v]) => typeof v === "string"));
    return { ok: true, files: Object.keys(state.attached).length };
  },

  async list() {
    // Which locks other tabs hold, asked before the cleanup below takes
    // any (a lock it lets go of is released a moment later).
    let held = new Set();
    try {
      held = new Set(((await navigator.locks.query()).held || []).map((l) => l.name));
    } catch { /* unknown: listed */ }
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
    // A write sentinel a crashed run left (no tab holds the lock): cleared
    // under the lock, so reads of the project stop waiting for it.
    for (const name of await self.dfProjects.all()) {
      if (name === state.project || held.has(LOCK(name)) || !(await self.dfProjects.hasWriting(name))) continue;
      const release = await take(name);
      if (!release) continue;
      try {
        await self.dfOPFS.clearWriting(self.dfProjects.dir(name));
      } catch { /* tried again next time */ } finally {
        release();
      }
    }
    // Incomplete directories no tab is working on (none holds their lock):
    // the Projects workspace lists them with delete.
    const incomplete = [];
    for (const name of await self.dfProjects.all()) {
      if (name === state.project || held.has(LOCK(name))) continue;
      const kind = await self.dfProjects.kind(name);
      if (kind === "incomplete" || kind === "importing" || kind === "empty") incomplete.push(name);
    }
    return { ok: true, projects: await self.dfProjects.list(), incomplete, ...(await diskList(held)), ...status() };
  },

  async create(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    // Under the name's lock (claim): an empty directory (a create whose
    // init never ran) is reused; anything else refuses.
    const release = await claim(name);
    try {
      await self.dfProjects.create(name);
    } catch (e) {
      release();
      throw e;
    }
    adopt(name, release);
    announce({ names: [name] }, false);
    return { ok: true, ...status() };
  },

  // open opens a finished project only: one an import is still writing
  // (or never finished), or a directory without domainforge.yaml, is not
  // one.
  async open(msg) {
    const name = String(msg.project ?? "");
    if (isDisk(name)) return { ok: true, ...(await openDisk(name)) };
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
    if (isDisk(name)) throw new Error(DISK_CLI(name === state.project ? state.label : "this project"));
    if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
    if (state.project === name) {
      if (!state.writable) throw new Error("project " + name + " is open in another tab; close it there first");
      await sameIdent(name, msg);
      try {
        await self.dfProjects.remove(name);
      } catch (e) {
        // A remove cut short leaves the directory marked: no finished
        // project, so this tab does not stay writable on it (it closes, as
        // a tab whose project was removed does; Projects lists it as
        // incomplete). docs/specs/OpfsProjects.tla, WritableOnlyOnProjects.
        let kind = "incomplete";
        try { kind = await self.dfProjects.kind(name); } catch { /* unreadable: closed */ }
        if (kind !== "complete") {
          close();
          announce();
          throw new Error("project " + name + " could not be removed (" + String((e && e.message) || e) + "): it is closed and Projects lists it as incomplete; delete it there");
        }
        throw e;
      }
      close();
      announce();
      return { ok: true, ...status() };
    }
    if (!(await self.dfProjects.exists(name))) throw new Error("no project " + name + " in this browser");
    const release = await take(name);
    if (!release) throw new Error("project " + name + " is open in another tab; close it there first");
    try {
      await sameIdent(name, msg);
      await self.dfProjects.remove(name);
    } finally {
      release();
    }
    announce();
    return { ok: true, ...status() };
  },

  // files: the open project's files as text; with sizes, any project's
  // file list with sizes (a listing, no lock).
  async files(msg) {
    // A disk project's, from its tree (no OPFS read, no lock).
    const target = msg.sizes ? String(msg.project ?? state.project) : state.project;
    if (isDisk(target)) {
      if (msg.sizes) {
        await diskEntry(target);
        return { ok: true, project: target, files: await self.dfDisk.sizes(target) };
      }
      return { ok: true, files: await self.dfDisk.files(target) };
    }
    if (msg.sizes) {
      const name = String(msg.project ?? state.project);
      await finished(name);
      return { ok: true, project: name, files: await self.dfProjects.sizes(name) };
    }
    if (!state.project) throw new Error("no project is open");
    return { ok: true, files: await self.dfProjects.files(state.project) };
  },

  // info is what the Projects workspace shows of a project without its
  // lock and without loading it: a walk of its directory, and whether a
  // tab holds its lock now (navigator.locks.query takes nothing).
  async info(msg) {
    const name = String(msg.project ?? "");
    if (isDisk(name)) {
      // The server's list entry (a walk that reads nothing), and whether
      // another tab holds its lock: never taken to show it.
      const e = await self.dfDisk.entry(name);
      if (!e) throw new Error("no such project on this machine (domainforge serve no longer serves it?)");
      let held = false;
      try {
        held = ((await navigator.locks.query()).held || []).some((l) => l.name === lockOf(name));
      } catch { /* unknown: shown as not held */ }
      const mine = name === state.project && state.writable;
      return { ok: true, project: name, disk: true, name: e.name, status: e.status, files: e.files, bytes: e.bytes, yaml: e.status === "ok", held: held && !mine, mine };
    }
    await finished(name);
    const st = await self.dfProjects.stat(name);
    let held = false;
    try {
      const q = await navigator.locks.query();
      held = (q.held || []).some((l) => l.name === LOCK(name));
    } catch { /* unknown: shown as not held */ }
    const mine = name === state.project && state.writable;
    return { ok: true, project: name, ...st, held: held && !mine, mine };
  },

  // ident is a project's identity for a delete or rename form (ident).
  async ident(msg) {
    const name = String(msg.project ?? "");
    if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
    if ((await self.dfProjects.kind(name)) === "none") throw new Error("no project " + name + " in this browser (removed in another tab?)");
    return { ok: true, project: name, ident: await ident(name) };
  },

  // duplicate is core's project duplicate SOURCE DEST: the source opened
  // read-only and without its lock (as a read-only tab reads), the copy
  // made under its own lock with the import marker first and removed on
  // any failure. Only this handler gives the bridge other directories.
  async duplicate(msg) {
    const src = String(msg.source ?? "");
    const dest = String(msg.dest ?? "");
    if (isDisk(src) || isDisk(dest)) throw new Error(DISK_CLI("this project") + " (copy into this browser makes an OPFS copy)");
    await finished(src);
    if (!self.dfProjects.valid(dest)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    const df = await Promise.race([engine, dead]);
    const release = await claim(dest);
    const dir = self.dfProjects.dir(dest);
    const argv = ["--json", "project", "duplicate", self.dfProjects.dir(src), dir];
    if (typeof msg.name === "string" && msg.name !== "") argv.push("--name", msg.name);
    let ok = false;
    try {
      // The source is read consistently (consistent): a torn attempt's
      // copy is removed and the copy made again.
      const res = await consistent(src, async () => {
        await self.dfProjects.create(dest);
        await self.dfOPFS.write(dir, self.dfProjects.marker, new TextEncoder().encode("duplicate in progress\n"));
        const r = await Promise.race([df.run(argv, {
          project: "", writable: true, api: API, files: {}, stdin: "", inproc: false,
          others: { [self.dfProjects.dir(src)]: false, [dir]: true },
        }), dead]);
        return { ok: r.exit === 0, exit: r.exit, stdout: r.stdout, stderr: r.stderr, code: r.exit === 3 ? "not_found" : "", undo: () => self.dfProjects.remove(dest).catch(() => {}) };
      });
      const run = { argv, line: df.line(argv), exit: res.exit, stdout: res.stdout, stderr: res.stderr };
      if (res.exit === 0) {
        await self.dfOPFS.remove(dir, self.dfProjects.marker);
        ok = true;
        announce({ names: [dest] });
        return { ok: true, run, ...status() };
      }
      return { ok: false, run, ...status() };
    } finally {
      if (!ok) {
        try { await self.dfProjects.remove(dest); } catch { /* an empty directory at worst */ }
      }
      release();
    }
  },

  // rename moves a project's directory: OPFS directories have no move(),
  // so it is a copy then a remove, under both names' locks. The marker on
  // the copy is the commit point: removing it is one operation; the old
  // directory goes after. The open project keeps its lock throughout and
  // adopts the new name (its lock taken first) once the old one is gone.
  async rename(msg) {
    const from = String(msg.project ?? "");
    const to = String(msg.to ?? "");
    if (isDisk(from) || isDisk(to)) throw new Error(DISK_CLI(from === state.project ? state.label : "this project"));
    await finished(from);
    if (!self.dfProjects.valid(to)) throw new Error("a project name is lower case letters, digits and . _ -, up to 64 characters");
    if (to === from) throw new Error("the new name is the project's name");
    const open = from === state.project;
    if (open && !state.writable) throw new Error("project " + from + " is open in another tab, which holds it; rename it there, or close it there first");
    const oldRelease = open ? null : await take(from);
    if (!open && !oldRelease) throw new Error("project " + from + " is open in another tab; close it there first");
    let newRelease = null;
    let committed = false;
    try {
      // Looked at again under the old lock, as open does: a tab that marked
      // it (a remove or a rename cut short) and closed after finished above
      // leaves no finished project to copy (docs/specs/OpfsProjects.tla).
      if (!open) {
        await testPause("rename.taken");
        await finished(from);
      }
      await sameIdent(from, msg);
      newRelease = await claim(to);
      const oldDir = self.dfProjects.dir(from);
      const newDir = self.dfProjects.dir(to);
      await sweep(from);
      const skip = await self.dfOPFS.leftovers(oldDir);
      await self.dfProjects.create(to);
      await self.dfOPFS.write(newDir, self.dfProjects.marker, new TextEncoder().encode("rename in progress\n"));
      await self.dfProjects.copy(from, to, skip);
      await self.dfOPFS.remove(newDir, self.dfProjects.marker); // the commit point
      committed = true;
      // Before the old directory goes: a tab waiting on its lock names the
      // new one (and knows it by the hash of what it opened).
      announce({ renamed: [from, to], names: [to], hash: await yamlHash(to).catch(() => "") });
      // After the commit the rename has happened: the old directory gets
      // the marker first (a tab closed now leaves it for list to remove),
      // then goes. A failure here is a warning, never a failed rename.
      let warning = "";
      let marked = false;
      try {
        await self.dfOPFS.write(oldDir, self.dfProjects.marker, new TextEncoder().encode("renamed to " + to + "\n"));
        marked = true;
        await self.dfProjects.remove(from);
        await self.dfOPFS.dropLeftovers(oldDir);
        // Again once the old directory is gone: a list another tab took
        // between the commit and the remove saw both (or a walk the remove
        // broke), and must not be its last.
        announce();
      } catch (e) {
        // Unmarked, the old directory is still a finished project, sharing
        // the copy's identities (accepted: docs/specs/README.md).
        warning = marked
          ? "renamed, but the old directory " + from + " could not be removed (" + String((e && e.message) || e) + "): Projects lists it as incomplete; delete it there"
          : "renamed, but the old directory " + from + " could not be marked as renamed (" + String((e && e.message) || e) + "): it is still listed as a project, a copy of " + to + " with the same identities; delete it there";
      }
      if (open) {
        adopt(to, newRelease); // lets go of the old lock: a waiting tab finds it gone
        newRelease = null;
      }
      return { ok: true, from, to, warning, ...status() };
    } finally {
      if (!committed && newRelease) {
        try { await self.dfProjects.remove(to); } catch { /* the next list removes a marked copy */ }
      }
      if (newRelease) newRelease();
      if (oldRelease) oldRelease();
    }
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
  // disk is the page's files token and the files API's base (the page
  // read the token from #t=; workers have no sessionStorage): not queued,
  // so it lands before the list the page sends after it.
  if (msg.type === "disk") {
    self.dfDisk.configure(String(msg.filesApi ?? ""), String(msg.token ?? ""));
    postMessage({ id: msg.id, ok: true, token: self.dfDisk.has() });
    return;
  }
  // stamp is GET /{id}/stamp of the open disk project, {project} the one
  // the page asked for: not queued (a fetch, no wasm, never behind a run),
  // so it never holds input. A request for another project than the one
  // open is answered stale, nothing sent; the page drops a reply for a
  // project no longer open (docs/specs/PageSwitch.tla, StampGuard).
  if (msg.type === "stamp") {
    const key = String(msg.project ?? "");
    if (!isDisk(key) || key !== state.project) {
      postMessage({ id: msg.id, ok: false, stale: true, project: key });
      return;
    }
    self.dfDisk.stamp(key, msg.imports).then(
      async (stamp) => {
        await testPause("stamp.reply");
        postMessage({ id: msg.id, ok: true, project: key, stamp });
      },
      (err) => postMessage({ id: msg.id, ok: false, project: key, code: (err && err.code) || "", error: String((err && err.message) || err) }),
    );
    return;
  }
  // testDiskCalls is how many files API calls the worker made: disk.js's
  // (calls) and every fetch of /api/files from this worker, the engine's
  // (Go's net/http over fetch) among them (fetches): only with ?dftest.
  if (msg.type === "testDiskCalls") {
    postMessage(TESTING ? { id: msg.id, ok: true, calls: self.dfDisk.calls, fetches: filesFetches } : { id: msg.id, ok: false, error: "test pauses are off (no ?dftest)" });
    return;
  }
  // testDiskTimeout shortens disk.js's deadline (ms; 0: the default):
  // only with ?dftest (a stalled serve fails in seconds, not 35).
  if (msg.type === "testDiskTimeout") {
    if (TESTING) self.dfDisk.setTimeout(msg.ms);
    postMessage(TESTING ? { id: msg.id, ok: true } : { id: msg.id, ok: false, error: "test pauses are off (no ?dftest)" });
    return;
  }
  // testRunning is the id of the run in flight (0 for none): not queued,
  // and only with ?dftest (a test cancels a run it knows has started).
  if (msg.type === "testRunning") {
    postMessage(TESTING ? { id: msg.id, ok: true, running: state.running } : { id: msg.id, ok: false, error: "test pauses are off (no ?dftest)" });
    return;
  }
  // The test pauses (above): not queued, and only with ?dftest.
  if (msg.type === "testArm" || msg.type === "testWait" || msg.type === "testResume") {
    const point = String(msg.point ?? "");
    if (!TESTING) {
      postMessage({ id: msg.id, ok: false, error: "test pauses are off (no ?dftest)" });
      return;
    }
    if (msg.type === "testArm") {
      pauses.set(point, { hit: deferred(), go: deferred(), used: false });
      postMessage({ id: msg.id, ok: true });
    } else if (msg.type === "testWait") {
      const e = pauses.get(point);
      if (!e) postMessage({ id: msg.id, ok: false, error: "not armed: " + point });
      else e.hit.p.then(() => postMessage({ id: msg.id, ok: true }));
    } else {
      const e = pauses.get(point);
      if (e) e.go.resolve();
      postMessage({ id: msg.id, ok: !!e });
    }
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
  // complete is not queued either: the command sheet's completion and its
  // dry run's argv (internal/bridge's Complete over the generated catalog;
  // pure Go, no project, no OPFS), so typing never waits behind a run.
  // {line, cursor} -> {start, end, items, command, usage, summary,
  // read_only, dry_run, preview?} or {error}.
  if (msg.type === "complete") {
    engine.then((df) => {
      try {
        postMessage({ id: msg.id, ok: true, ...df.complete(String(msg.line ?? ""), Number(msg.cursor) || 0) });
      } catch (err) {
        postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) });
      }
    }).catch((err) => postMessage({ id: msg.id, ok: false, error: String((err && err.message) || err) }));
    return;
  }
  // diagram is not queued either: the Flows Diagram's layout
  // (internal/diagram, pure Go over the machine the page sends, no project).
  // {machine: JSON} -> {layout: JSON} or {error}.
  if (msg.type === "diagram") {
    engine.then((df) => {
      try {
        postMessage({ id: msg.id, ok: true, ...df.diagram(String(msg.machine ?? "")) });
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
