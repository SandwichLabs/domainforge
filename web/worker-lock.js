// The worker's project protocol (worker.js loads it with importScripts, at
// the point its code stood): the projects channel and rename records, each
// project's Web Lock (take, wait, waitDisk, close, adopt), opening a
// project (open, openDisk), consistent reads, claiming a new name, and
// what a delete or rename form saw (ident). It is a classic script sharing
// worker.js's global scope: it uses worker.js's state, status, labelOf,
// testPause, LOCK, lockOf and isDisk, and worker.js's handlers call it.
// docs/specs/OpfsProjects.tla and PageSwitch.tla model it; change them
// with it (docs/specs/README.md).
"use strict";

// projects tells the other tabs that the list of projects changed (this
// tab created, imported, duplicated, renamed or removed one): their pages
// reload their lists. A channel does not deliver to its own poster.
const PROJECTS = "domainforge:projects";
// renamed: old name -> new, as other tabs said, for the notice of a tab
// waiting on the old name's lock. A record goes when it is used, and when
// any tab says the name is a project again (names: created, imported,
// duplicated or opened), so it never names a later project's removal. A
// record carries the hash of the renamed project's domainforge.yaml (the
// copy's bytes are the original's), and the waiting tab uses it only for
// the project it opened (state.openedHash): a late message about an
// earlier project of the same name is never this one's rename
// (docs/specs/OpfsProjects.tla, NoWrongNotice).
const renamed = new Map(); // old name -> {to, hash}
const projectsChannel = typeof BroadcastChannel === "function" ? new BroadcastChannel(PROJECTS) : null;
if (projectsChannel) {
  projectsChannel.onmessage = (e) => {
    const d = e.data || {};
    for (const n of Array.isArray(d.names) ? d.names : []) renamed.delete(String(n));
    if (Array.isArray(d.renamed) && d.renamed.length === 2) {
      renamed.delete(String(d.renamed[1]));
      renamed.set(String(d.renamed[0]), { to: String(d.renamed[1]), hash: String(d.hash ?? "") });
    }
    if (d.changed) postMessage(status({ projects: "changed" }));
  };
}
// announce tells the other tabs: changed (their lists reload), names (these
// names are projects now: a rename record for them is stale).
function announce(extra = {}, changed = true) {
  for (const n of Array.isArray(extra.names) ? extra.names : []) renamed.delete(String(n));
  if (projectsChannel) projectsChannel.postMessage({ changed, ...extra });
}

// channel tells the project's other tabs that its files changed (this tab
// wrote), and tells this page when another tab's did.
function listen(name) {
  if (state.channel) state.channel.close();
  state.channel = null;
  if (!name || typeof BroadcastChannel !== "function") return;
  state.channel = new BroadcastChannel(lockOf(name));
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
    navigator.locks.request(lockOf(name), { ifAvailable: true }, (lock) => {
      if (!lock) {
        resolve(null);
        return undefined;
      }
      return new Promise((release) => resolve(release));
    }).catch(reject);
  });
}

// wait queues a request for the lock: the tab turns writable when the other
// tab lets go, unless the directory is no finished project by then (the
// other tab removed it, a rename marked it as the old copy and its tab
// closed before the remove, an import marker, no domainforge.yaml): kind,
// looked at under the granted lock, decides, never mere existence; such a
// directory is never opened writable.
function wait(name) {
  const ac = new AbortController();
  navigator.locks.request(LOCK(name), { signal: ac.signal }, async (lock) => {
    if (!lock || state.project !== name || state.writable) return undefined;
    // A directory that cannot be read counts as no finished project:
    // never left silently read-only, never opened writable.
    let kind;
    let unreadable = "";
    try {
      kind = await self.dfProjects.kind(name);
    } catch (e) {
      kind = "incomplete";
      unreadable = String((e && e.message) || e);
    }
    // The tab may have switched project while we looked.
    if (state.project !== name || state.writable) return undefined;
    if (kind !== "complete") {
      // A rename announces itself before it removes the old directory;
      // its message may still be on its way. The project closes after,
      // in the same turn as the notice, so the page sees both at once.
      if (kind === "none" && !renamed.has(name)) await new Promise((r) => setTimeout(r, 100));
      if (state.project !== name || state.writable) return undefined;
      // A record is used once, and only while its target is a project; a
      // marked old directory names its target in the marker (a rename
      // whose tab closed before the remove).
      const rec = renamed.get(name);
      let to = (rec && rec.hash !== "" && rec.hash === state.openedHash ? rec.to : "") ||
        (kind === "importing" ? await markedTarget(name).catch(() => "") : "");
      renamed.delete(name);
      if (to && (await self.dfProjects.kind(to).catch(() => "")) !== "complete") to = "";
      if (state.project !== name || state.writable) return undefined;
      state.waiting = null;
      close();
      const what = to ? " was renamed to " + to + " in another tab"
        : kind === "none" ? " was removed in another tab"
          : kind === "importing" ? " was removed in another tab (its directory is marked as an unfinished import, duplicate or rename)"
            : unreadable ? " could not be read (" + unreadable.slice(0, 200) + "): it was closed; Projects lists it"
              : " is no finished project any more (no domainforge.yaml): Projects lists it as incomplete";
      postMessage(status({ removed: name, notice: "project " + name + what }));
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

// waitDisk is wait for a disk project: the tab turns writable when the
// other tab lets go of domainforge:disk:<id>, only while the server still
// lists the project ok; one no longer ok (its directory gone, or no
// longer the one served: missing; no domainforge.yaml: incomplete) or
// unreadable closes with a notice, never left silently read-only.
function waitDisk(key) {
  const ac = new AbortController();
  navigator.locks.request(lockOf(key), { signal: ac.signal }, async (lock) => {
    if (!lock || state.project !== key || state.writable) return undefined;
    let e = null;
    let why = "";
    try {
      e = await self.dfDisk.entry(key);
    } catch (err) {
      why = String((err && err.message) || err).slice(0, 200);
    }
    if (state.project !== key || state.writable) return undefined;
    if (!e || e.status !== "ok") {
      const label = labelOf(key);
      state.waiting = null;
      close();
      const what = why ? " could not be read (" + why + "): it was closed"
        : !e ? " is no longer served by domainforge serve: it was closed"
          : e.status === "incomplete" ? " has no domainforge.yaml any more: it was closed (On this machine lists it as incomplete)"
            : " is missing on disk (its directory is gone or was replaced): it was closed";
      postMessage(status({ removed: key, notice: "project " + label + what }));
      return undefined;
    }
    return new Promise((release) => {
      state.release = release;
      state.writable = true;
      state.waiting = null;
      postMessage(status({ changed: true }));
    });
  }).catch(() => { /* aborted: the tab closed or switched project */ });
  return ac;
}

// markedTarget is the new name a rename's marker on its old directory
// records ("renamed to NAME"), or "".
async function markedTarget(name) {
  const b = await self.dfProjects.read(name, self.dfProjects.marker);
  const m = b && b.length <= 256 ? /^renamed to ([a-z0-9][a-z0-9._-]{0,63})\n?$/.exec(new TextDecoder().decode(b)) : null;
  return m && m[1] !== name ? m[1] : "";
}

function close() {
  if (state.release) state.release();
  if (state.waiting) state.waiting.abort();
  listen("");
  Object.assign(state, { project: "", label: "", writable: false, release: null, waiting: null, openedHash: "" });
}

// openDisk opens a disk project, only one the server lists ok: with its
// Web Lock taken ifAvailable, else read-only, waiting for it (waitDisk).
// The lock is the page's convenience (one origin and profile); the server's
// lease serialises writers (docs/playground.md, Two tabs, two browsers
// and the CLI). No sweep, marker or leftovers: the disk is serve's.
async function openDisk(key) {
  const e = await self.dfDisk.entry(key);
  if (!e) throw new Error("no such project on this machine (domainforge serve no longer serves it?)");
  if (e.status !== "ok") throw new Error("project " + e.name + (e.status === "incomplete" ? " has no domainforge.yaml: it cannot open" : " is missing on disk: it cannot open"));
  if (state.project === key) return status();
  const release = await take(key);
  close();
  state.project = key;
  state.label = e.name || self.dfDisk.nameOf(key);
  listen(key);
  if (release) {
    state.writable = true;
    state.release = release;
  } else {
    state.waiting = waitDisk(key);
  }
  return status();
}

// diskEntry is the served project key names, refused unless it is ok
// (an incomplete or missing one is not opened, exported or copied).
async function diskEntry(key) {
  const e = await self.dfDisk.entry(key);
  if (!e) throw new Error("no such project on this machine (domainforge serve no longer serves it?)");
  if (e.status !== "ok") throw new Error("project " + e.name + " is " + e.status + " on disk: it cannot be opened, exported or copied");
  return e;
}

// diskList is list's part for disk projects: {disk: [{key, id, name,
// status, files, bytes, held}], diskError, diskToken}. Without a token
// nothing is sent (diskToken false). held: another tab of this browser
// holds its Web Lock (held, from navigator.locks.query, takes nothing).
async function diskList(held) {
  if (!self.dfDisk.has()) return { disk: [], diskError: "", diskToken: false };
  try {
    const ps = await self.dfDisk.list();
    for (const p of ps) p.held = held.has(lockOf(p.key)) && !(p.key === state.project && state.writable);
    return { disk: ps, diskError: "", diskToken: true };
  } catch (e) {
    return { disk: [], diskError: String((e && e.message) || e), diskToken: true };
  }
}

// slug is a disk project's name as a file or OPFS name.
function slug(name) {
  const s = String(name || "").toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+/, "").slice(0, 64);
  return s || "disk-project";
}

async function open(name) {
  if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
  if (!(await self.dfProjects.exists(name))) throw new Error("no project " + name + " in this browser");
  if (state.project === name) return status();
  const release = await take(name);
  // Looked at again under the lock, before the open project closes: a tab
  // that marked the directory (a rename's old copy, an import) and closed
  // between the handler's kind check and take leaves no finished project,
  // never one to open writable; the refused open leaves the open project
  // as it was.
  let adopted = false;
  try {
    if (release) {
      const kind = await self.dfProjects.kind(name);
      if (kind !== "complete") throw new Error(kind === "none" ? "no project " + name + " in this browser" : "project " + name + " is no finished project (" + kind + "): Projects lists it");
    }
    adopt(name, release);
    adopted = true;
  } finally {
    // Any throw before the project is adopted lets go of its lock.
    if (!adopted && release) release();
  }
  announce({ names: [name] }, false);
  if (release) await sweep(name);
  // Read-only, the tab waits for the lock: what it opened, to know a
  // rename record is this project's (wait()).
  else state.openedHash = await yamlHash(name).catch(() => "");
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

// consistent runs read(), a read of project name, so that what it read is
// one state of the project, never a mix of a write in flight in another
// tab: this tab's own lock (its writes are this worker's, one at a time),
// else the lock taken ifAvailable for the read, else (another tab holds
// it) the directory's signature before and after the read must agree,
// tried a few times with a short backoff, then refused. read resolves
// {ok, ..., undo?}: undo removes what a torn attempt made. An entry that
// vanished mid-walk counts as a write in flight, never as not found.
const WRITING = (name) => name + " is being written in another tab; try again";
const vanished = (e) => !!e && e.name === "NotFoundError";
async function consistent(name, read) {
  if (name === state.project && state.writable) return read();
  const release = await take(name);
  if (release) {
    try {
      await testPause("consistent.taken");
      // Looked at again under the lock: a tab that marked it (a remove or
      // a rename cut short) after the caller's check leaves no finished
      // project to read (docs/specs/OpfsProjects.tla, NoUnfinishedRead).
      await finished(name);
      return await read();
    } finally {
      release();
    }
  }
  for (let i = 0; i < 5; i++) {
    if (i > 0) await new Promise((r) => setTimeout(r, 25 << i));
    let before;
    try { before = await self.dfProjects.signature(name); } catch (e) { if (vanished(e)) continue; throw e; }
    // A write run of the holder in flight (its sentinel, opfs.js WRITING):
    // even paused between two calls, it is a write in flight: tried again.
    if (self.dfProjects.writingIn(before)) continue;
    await testPause("consistent.signed");
    // A finished project still, looked at between the two signatures
    // (they cover the marker), so the read is of one. A walk an entry
    // vanished under ("none") is a write in flight: tried again.
    const k = await self.dfProjects.kind(name);
    if (k === "none") continue;
    if (k !== "complete") throw new Error(name + " is not a finished project (a remove or rename in another tab did not finish?): Projects lists it");
    const r = await read();
    let after = null;
    try { after = await self.dfProjects.signature(name); } catch (e) { if (!vanished(e)) throw e; }
    const lost = !r.ok && /not_found|unreadable/.test(String(r.code || ""));
    if (after === before && !lost && !self.dfProjects.writingIn(after)) return r;
    if (r.undo) await r.undo();
  }
  throw new Error(WRITING(name));
}

// finished refuses a name that is not a finished project in this browser
// (gone: removed in another tab, or never made).
async function finished(name) {
  if (!self.dfProjects.valid(name)) throw new Error("not a project name: " + name);
  const kind = await self.dfProjects.kind(name);
  if (kind === "none") throw new Error("no project " + name + " in this browser (removed in another tab?)");
  if (kind !== "complete") throw new Error(name + " is not a finished project");
}

// INCOMPLETE is the refusal for a name an incomplete directory holds (no
// domainforge.yaml, or a marker no tab is finishing): the Projects
// workspace lists it as incomplete and offers to delete it.
const INCOMPLETE = (name) => name + " is an incomplete project directory (no domainforge.yaml, or an import, duplicate or rename that did not finish): delete it in Projects (d) first, or choose another name";

// claim takes a new project's lock and checks, under it, that the name is
// free: an import that never finished is removed (and the name checked
// again), an empty directory is reused, an incomplete one or a project
// refuses. It resolves the lock's release.
async function claim(name) {
  if (name === state.project) throw new Error("project " + name + " exists already: choose another name");
  const release = await take(name);
  if (!release) throw new Error("project " + name + " is open in another tab");
  try {
    let kind = await self.dfProjects.kind(name);
    if (kind === "importing") {
      try { await self.dfProjects.remove(name); } catch { /* checked next */ }
      kind = await self.dfProjects.kind(name);
    }
    if (kind === "none" || kind === "empty") return release;
    if (kind === "complete") throw new Error("project " + name + " exists already: choose another name");
    throw new Error(INCOMPLETE(name));
  } catch (e) {
    release();
    throw e;
  }
}

// ident is what a delete or rename form saw of a project when it opened:
// the hash of its domainforge.yaml (none: "") and its file count. The
// worker refuses the verb when it changed since.
async function ident(name) {
  const st = await self.dfProjects.stat(name);
  return (await yamlHash(name)) + ":" + st.files;
}
// yamlHash is the SHA-256 of a project's domainforge.yaml ("" without one).
async function yamlHash(name) {
  const yaml = await self.dfProjects.read(name, "domainforge.yaml");
  if (!yaml) return "";
  return [...new Uint8Array(await crypto.subtle.digest("SHA-256", yaml))].map((x) => x.toString(16).padStart(2, "0")).join("");
}
async function sameIdent(name, msg) {
  if (msg.ident === undefined) return;
  if ((await ident(name)) !== String(msg.ident)) throw new Error(name + " changed since the form opened (another tab wrote it?): close the form and look again");
}
