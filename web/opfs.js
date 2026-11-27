// The OPFS half of the browser's core.Files (internal/store/opfs_js.go
// calls these; each returns a promise the Go side awaits) and the project
// directories the picker manages. Projects live in OPFS projects/<name>/.
// Semantics (the playground's OPFS spike, Chrome): createWritable + close replaces a file
// atomically (abort keeps the old bytes); move() replaces its target; names
// are case-sensitive; there are no links.
"use strict";

const MAX_ENTRIES = 10000; // store.MaxBrowserEntries: files and directories
const MAX_DEPTH = 32; // store.MaxBrowserDepth: directories along a path
const MAX_BYTES = 256 * 1024 * 1024; // store.MaxBrowserBytes
// A project directory's name: the bridge's otherDir
// (internal/bridge/testdata/project-dirs.json, web's TestJSNameRules).
const NAME = /^[a-z0-9][a-z0-9._-]{0,63}$/;
// model.WriteTemp's names: .<base>.<16 hex>.tmp next to the file.
const TEMP = /^\..+\.[0-9a-f]{16}\.tmp$/;
// WRITING_MARK is the sentinel a write run of the lock holder's project puts at
// the project's root before its first OPFS write and removes after the run
// (writingMark below; the worker's run sets self.dfWriting): a tab reading
// the project without its lock (worker-lock.js consistent) sees a write in
// flight even while the writer pauses between two of its calls. It is no
// project content: walks leave it out, and a crash's is swept by the next
// lock holder or list. docs/specs/OpfsProjects.tla, NoMidWriteRead.
const WRITING_MARK = ".domainforge-writing";

// writingMark makes the sentinel before the first write of a run into dir
// (once per run).
async function writingMark(dir) {
  const w = self.dfWriting;
  if (!w || w.made || w.dir !== dir) return;
  w.made = true;
  const d = await dirAt(dir, false);
  const s = await (await d.getFileHandle(WRITING_MARK, { create: true })).createWritable();
  await s.close();
}
// wroteOnce pauses after a run's first write for the browser tests
// (worker.js pause: only in a worker started with ?dftest).
async function wroteOnce(dir) {
  const w = self.dfWriting;
  if (!w || w.paused || w.dir !== dir) return;
  w.paused = true;
  if (self.dfPause) await self.dfPause("write.first");
}

// LoadError is a load failure with the code the Go side maps to a problem
// (store.NotFound, store.TooLarge, store.Unreadable).
class LoadError extends Error {
  constructor(code, message) {
    super(message);
    this.code = code;
  }
}

function segments(path) {
  const parts = String(path).split("/").filter((s) => s !== "");
  for (const s of parts) {
    if (s === "." || s === "..") throw new TypeError("bad path: " + path);
  }
  return parts;
}

async function dirAt(path, create) {
  let d = await navigator.storage.getDirectory();
  for (const s of segments(path)) d = await d.getDirectoryHandle(s, { create });
  return d;
}

// parentOf returns the directory holding name (under dir) and its base name.
async function parentOf(dir, name, create) {
  const parts = segments(name);
  if (parts.length === 0) throw new TypeError("bad path: " + name);
  const base = parts.pop();
  let d = await dirAt(dir, false);
  for (const s of parts) d = await d.getDirectoryHandle(s, { create });
  return [d, base];
}

// walkTree visits every entry under dir, depth first, within the caps:
// visit(path, handle, depth) for each file and directory. A missing dir is
// not_found; anything over a cap is too_large.
async function walkTree(dir, visit) {
  let root;
  try {
    root = await dirAt(dir, false);
  } catch (e) {
    if (e && e.name === "NotFoundError") throw new LoadError("not_found", "no such project directory");
    throw e;
  }
  let entries = 0;
  async function walk(h, prefix, depth) {
    for await (const [name, child] of h.entries()) {
      if (++entries > MAX_ENTRIES) throw new LoadError("too_large", "over " + MAX_ENTRIES + " files and directories");
      const p = prefix ? prefix + "/" + name : name;
      if (child.kind === "directory") {
        if (depth + 1 > MAX_DEPTH) throw new LoadError("too_large", "nested over " + MAX_DEPTH + " directories deep");
        await visit(p, child, depth);
        await walk(child, p, depth + 1);
        continue;
      }
      await visit(p, child, depth);
    }
  }
  await walk(root, "", 0);
}

const asUTF8 = new TextDecoder("utf-8", { ignoreBOM: true });

// readTree reads every file (bytes, or text) and directory under dir.
async function readTree(dir, { asText = false, skipTemp = false } = {}) {
  const files = [];
  const dirs = [];
  let bytes = 0;
  await walkTree(dir, async (p, h) => {
    if (h.kind === "directory") {
      dirs.push(p);
      return;
    }
    if (skipTemp && TEMP.test(h.name)) return;
    if (p === WRITING_MARK) return; // no project content
    const f = await h.getFile();
    bytes += f.size;
    if (bytes > MAX_BYTES) throw new LoadError("too_large", "over 256 MiB");
    // As text, a byte order mark is kept (Blob.text() strips it), so a hash
    // of the text's UTF-8 is the file's (the undo stack's check).
    files.push([p, asText ? asUTF8.decode(await f.arrayBuffer()) : new Uint8Array(await f.arrayBuffer())]);
  });
  return { files, dirs };
}

// readTreeOnce retries a walk that lost an entry (another tab removed it
// while this one read: NotFoundError) once.
async function readTreeOnce(dir, opts) {
  try {
    return await readTree(dir, opts);
  } catch (e) {
    if (e && e.name === "NotFoundError") return await readTree(dir, opts);
    throw e;
  }
}

// Leftovers: files a failed write created and could not remove at once.
// They are recorded outside the projects (OPFS .domainforge-leftovers/,
// one JSON list per project directory) and removed by the next sweep (a
// lock-holder's open, and before each of its runs); a later write that
// succeeds at the same path takes it off the list. Only the lock holder
// writes, so its in-memory copy (loaded by each sweep) is current.
const LEFTOVERS = ".domainforge-leftovers";
const leftovers = new Map(); // dir -> Set of paths

async function leftoverHandle(dir, create) {
  const root = await navigator.storage.getDirectory();
  const d = await root.getDirectoryHandle(LEFTOVERS, { create });
  return [d, encodeURIComponent(dir) + ".json"];
}

async function loadLeftovers(dir) {
  let set = new Set();
  try {
    const [d, name] = await leftoverHandle(dir, false);
    const list = JSON.parse(await (await (await d.getFileHandle(name)).getFile()).text());
    if (Array.isArray(list)) set = new Set(list.filter((p) => typeof p === "string").slice(0, MAX_ENTRIES));
  } catch { /* none recorded */ }
  leftovers.set(dir, set);
  return set;
}

async function saveLeftovers(dir, set) {
  const [d, name] = await leftoverHandle(dir, set.size > 0);
  if (set.size === 0) {
    try { await d.removeEntry(name); } catch { /* not there */ }
    return;
  }
  const w = await (await d.getFileHandle(name, { create: true })).createWritable();
  await w.write(JSON.stringify([...set]));
  await w.close();
}

const pause = (ms) => new Promise((r) => setTimeout(r, ms));

// removeRetry removes base from d, trying again a few times: right after a
// failed write Chrome may still hold the file until the stream lets go.
// A file that is not there counts as removed.
async function removeRetry(d, base) {
  for (let i = 0; i < 6; i++) {
    try {
      await d.removeEntry(base);
      return true;
    } catch (e) {
      if (e && e.name === "NotFoundError") return true;
    }
    await pause(10 << i);
  }
  return false;
}

// sweepLeftovers removes the recorded leftovers of dir; those that still
// will not go stay recorded.
async function sweepLeftovers(dir, fresh) {
  const set = fresh || !leftovers.has(dir) ? await loadLeftovers(dir) : leftovers.get(dir);
  if (set.size === 0) return 0;
  let n = 0;
  for (const p of [...set]) {
    let gone = false;
    try {
      const [d, base] = await parentOf(dir, p, false);
      // A failed write leaves the file it created empty (createWritable
      // writes to a swap file). One with content was written since, by a
      // write whose record update did not land: keep it.
      const f = await (await d.getFileHandle(base)).getFile();
      gone = f.size > 0 || (await removeRetry(d, base));
    } catch (e) {
      gone = !!e && e.name === "NotFoundError"; // its directory went
    }
    if (gone) {
      set.delete(p);
      n++;
    }
  }
  try { await saveLeftovers(dir, set); } catch { /* tried again next time */ }
  return n;
}

function asLoadError(e) {
  if (e instanceof LoadError) return { code: e.code, message: e.message };
  return { code: "unreadable", message: String((e && e.message) || e) };
}

self.dfOPFS = {
  // load resolves {files, dirs}, or {error: {code, message}}: the Go side
  // (internal/store/opfs_js.go) turns the code into its problem.
  async load(dir) {
    try {
      return await readTreeOnce(dir, {});
    } catch (e) {
      return { error: asLoadError(e) };
    }
  },

  // write creates or replaces name; a failed write removes a file it
  // created, so no empty or partial file is left behind (or, when it will
  // not go, records it for the next sweep and says so in the error).
  async write(dir, name, bytes) {
    await writingMark(dir);
    const [d, base] = await parentOf(dir, name, true);
    let existed = true;
    try {
      await d.getFileHandle(base);
    } catch (e) {
      if (!e || e.name !== "NotFoundError") throw e;
      existed = false;
    }
    let w;
    try {
      const h = await d.getFileHandle(base, { create: true });
      w = await h.createWritable();
      await w.write(bytes);
      await w.close();
    } catch (e) {
      if (w) {
        // Let go of the file fully before removing it: abort, or close a
        // stream that is already errored.
        try {
          await w.abort();
        } catch {
          try { await w.close(); } catch { /* the stream is done */ }
        }
      }
      if (!existed && !(await removeRetry(d, base))) {
        const set = leftovers.get(dir) || (await loadLeftovers(dir));
        set.add(name);
        try { await saveLeftovers(dir, set); } catch { /* still in memory: this tab's next sweep */ }
        throw new Error(String((e && e.message) || e) + "; the write left an empty " + name +
          ", removed the next time this project is opened or written");
      }
      throw e;
    }
    const set = leftovers.get(dir);
    if (set && set.delete(name)) {
      try { await saveLeftovers(dir, set); } catch { /* a stale record: the sweep keeps a file with content */ }
    }
    await wroteOnce(dir);
  },

  async rename(dir, from, to) {
    await writingMark(dir);
    const [fd, fb] = await parentOf(dir, from, false);
    const [td, tb] = await parentOf(dir, to, true);
    const h = await fd.getFileHandle(fb);
    if (typeof h.move !== "function") throw new TypeError("this browser cannot move files in OPFS");
    await h.move(td, tb);
  },

  async remove(dir, name) {
    await writingMark(dir);
    const [d, base] = await parentOf(dir, name, false);
    await d.removeEntry(base);
  },

  // clearWriting removes the write sentinel at dir's root (the run that
  // made it is over, or a lock holder sweeps a crash's); none is fine.
  async clearWriting(dir) {
    try {
      await (await dirAt(dir, false)).removeEntry(WRITING_MARK);
    } catch (e) {
      if (!e || e.name !== "NotFoundError") throw e;
    }
  },

  // sweep removes the temp files an interrupted write left (model.WriteTemp's
  // names). Only the tab holding the project's lock calls it: another
  // tab's would be a write in flight. It returns how many went.
  async sweep(dir) {
    await this.clearWriting(dir); // a crashed run's: this tab holds the lock now
    let n = await sweepLeftovers(dir, true);
    const temps = [];
    await walkTree(dir, async (p, h) => {
      if (h.kind === "file" && TEMP.test(h.name)) temps.push(p);
    });
    for (const p of temps) {
      try {
        await this.remove(dir, p);
        n++;
      } catch { /* gone already, or busy: the next take tries again */ }
    }
    return n;
  },

  // sweepLeftovers removes what failed writes left (see above); the
  // worker calls it before each run of the lock holder.
  sweepLeftovers: (dir) => sweepLeftovers(dir, false),

  // leftovers are the paths still recorded for dir; dropLeftovers forgets
  // them (a renamed project's old directory is gone).
  async leftovers(dir) {
    return new Set(await loadLeftovers(dir));
  },
  async dropLeftovers(dir) {
    leftovers.delete(dir);
    try {
      const [d, name] = await leftoverHandle(dir, false);
      await d.removeEntry(name);
    } catch { /* none recorded */ }
  },
};

// MARKER is written first into a project an import makes and removed
// last: a directory that still has it is an import that never finished
// (its tab closed), hidden from the picker and removed by the next tab
// that can take its lock.
const MARKER = ".domainforge-import";

// The picker's side.
self.dfProjects = {
  valid: (name) => NAME.test(String(name)),
  dir: (name) => "/projects/" + name,
  marker: MARKER,
  writing: WRITING_MARK,

  // writingIn says whether a signature (below) holds the write sentinel.
  writingIn: (sig) => sig.split("\n").some((l) => l.startsWith(WRITING_MARK + "\u0000")),

  // hasWriting: a project's root holds the write sentinel (a run in flight,
  // or a crash's).
  async hasWriting(name) {
    try {
      await (await dirAt("/projects/" + name, false)).getFileHandle(WRITING_MARK);
      return true;
    } catch {
      return false;
    }
  },

  // all lists every project directory, finished or not.
  async all() {
    // A walk that an entry vanishing under it breaks is taken again (a
    // few times): another tab's rename removes a directory mid-list.
    for (let tries = 0; ; tries++) {
      const root = await dirAt("/projects", true);
      const names = [];
      try {
        for await (const [name, h] of root.entries()) {
          if (h.kind === "directory" && NAME.test(name)) names.push(name);
        }
        return names.sort();
      } catch (e) {
        if (!e || e.name !== "NotFoundError" || tries >= 4) throw e;
      }
    }
  },

  // kind says what a project directory holds: "none" (no directory),
  // "importing" (the marker: an import in flight, or one that never
  // finished), "complete" (domainforge.yaml), "empty", or "incomplete"
  // (files, but no domainforge.yaml).
  async kind(name) {
    let d;
    try {
      d = await dirAt("/projects/" + name, false);
    } catch {
      return "none";
    }
    let n = 0;
    let yaml = false;
    try {
      for await (const [entry, h] of d.entries()) {
        if (entry === MARKER) return "importing";
        if (entry === "domainforge.yaml" && h.kind === "file") yaml = true;
        n++;
      }
    } catch (e) {
      // The directory went while it was walked (another tab's rename or
      // remove): it is no project now, so it is skipped, never a failed
      // list.
      if (e && e.name === "NotFoundError") return "none";
      throw e;
    }
    return yaml ? "complete" : n === 0 ? "empty" : "incomplete";
  },

  // list is the projects the picker offers: only directories that hold a
  // finished project (domainforge.yaml, no import marker).
  async list() {
    const out = [];
    for (const name of await this.all()) {
      if ((await this.kind(name)) === "complete") out.push(name);
    }
    return out;
  },

  async exists(name) {
    try {
      await dirAt("/projects/" + name, false);
      return true;
    } catch {
      return false;
    }
  },

  async create(name) {
    await dirAt("/projects/" + name, true);
  },

  // remove removes a project's directory, recursively. The import marker
  // goes in first (unless one is there: a rename's "renamed to N" keeps
  // its target) and out last: every other entry is removed before the
  // directory goes with the marker alone in it, so a remove cut short (the
  // tab or the browser closed, an error part way) leaves a directory that
  // reads as unfinished, never as a project with files missing. One
  // recursive removeEntry of the whole directory would take its entries in
  // whatever order the browser does, the marker possibly before
  // domainforge.yaml (docs/specs/OpfsProjects.tla, NoTornProject).
  async remove(name) {
    const root = await dirAt("/projects", false);
    const d = await root.getDirectoryHandle(name);
    let marked = true;
    try {
      await d.getFileHandle(MARKER);
    } catch (e) {
      if (!e || e.name !== "NotFoundError") throw e;
      marked = false;
    }
    if (!marked) await self.dfOPFS.write("/projects/" + name, MARKER, new TextEncoder().encode("removing\n"));
    const rest = [];
    for await (const [entry] of d.entries()) {
      if (entry !== MARKER) rest.push(entry);
    }
    for (const entry of rest) {
      try {
        await d.removeEntry(entry, { recursive: true });
      } catch (e) {
        if (!e || e.name !== "NotFoundError") throw e;
      }
    }
    // Then the marker alone, then the empty directory (neither recursive:
    // anything put back in since stops the remove here, marked).
    await d.removeEntry(MARKER);
    await root.removeEntry(name);
  },

  // stat is what a walk of a project's directory says, with no lock and
  // no load (the Projects workspace's Overview of another project):
  // {files, bytes, yaml}. Temp files are left out.
  async stat(name) {
    let files = 0;
    let bytes = 0;
    let yaml = false;
    await walkTree("/projects/" + name, async (p, h) => {
      if (h.kind !== "file" || TEMP.test(h.name) || p === MARKER || p === WRITING_MARK) return;
      files++;
      bytes += (await h.getFile()).size;
      if (p === "domainforge.yaml") yaml = true;
    });
    return { files, bytes, yaml };
  },

  // signature is every entry of a project's directory with its size and
  // last-modified time, temp files included (a write in flight shows): a
  // read of a project another tab may be writing is consistent when the
  // signature before it equals the one after. A NotFoundError (an entry
  // went while it walked) is thrown as is.
  async signature(name) {
    const out = [];
    const root = await dirAt("/projects/" + name, false);
    async function walk(h, prefix) {
      for await (const [n, child] of h.entries()) {
        const p = prefix ? prefix + "/" + n : n;
        if (out.length > MAX_ENTRIES) throw new LoadError("too_large", "over " + MAX_ENTRIES + " files and directories");
        if (child.kind === "directory") {
          out.push(p + "/");
          await walk(child, p);
        } else {
          const f = await child.getFile();
          out.push(p + "\u0000" + f.size + "\u0000" + f.lastModified);
        }
      }
    }
    await walk(root, "");
    return out.sort().join("\n");
  },

  // read is one file of a project as bytes, or null when it is not there.
  async read(name, path) {
    try {
      const [d, base] = await parentOf("/projects/" + name, path, false);
      return new Uint8Array(await (await (await d.getFileHandle(base)).getFile()).arrayBuffer());
    } catch {
      return null;
    }
  },

  // sizes lists a project's files with their sizes, [{path, size}] in path
  // order, without temp files or the import marker (a listing: no lock).
  async sizes(name) {
    const out = [];
    await walkTree("/projects/" + name, async (p, h) => {
      if (h.kind !== "file" || TEMP.test(h.name) || p === MARKER || p === WRITING_MARK) return;
      out.push({ path: p, size: (await h.getFile()).size });
    });
    return out.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  },

  // copy copies every file (as bytes) and directory of project from into
  // project to, which exists (a rename: OPFS directories have no move()).
  // skip: recorded leftovers, not copied while empty. The import marker
  // and temp files never go.
  async copy(from, to, skip = new Set()) {
    const { files, dirs } = await readTreeOnce("/projects/" + from, { skipTemp: true });
    const root = "/projects/" + to;
    for (const d of dirs) await dirAt(root + "/" + d, true);
    for (const [p, bytes] of files) {
      // A recorded leftover is skipped only while it is still empty (one
      // with content was written since: it is the project's).
      if (p === MARKER || (skip.has(p) && bytes.length === 0)) continue;
      await self.dfOPFS.write(root, p, bytes);
    }
    return files.length;
  },

  // files is the project's files as text, {path: content}, without the
  // temp files of a write in flight or one that was interrupted.
  async files(name) {
    const { files } = await readTreeOnce("/projects/" + name, { asText: true, skipTemp: true });
    return Object.fromEntries(files);
  },
};
