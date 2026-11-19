// The OPFS half of the browser's core.Files (internal/store/opfs_js.go
// calls these; each returns a promise the Go side awaits) and the project
// directories the picker manages. Projects live in OPFS projects/<name>/.
// Semantics (W1's spike, Chrome): createWritable + close replaces a file
// atomically (abort keeps the old bytes); move() replaces its target; names
// are case-sensitive; there are no links.
"use strict";

const MAX_FILES = 10000; // store.MaxBrowserFiles
const MAX_BYTES = 256 * 1024 * 1024; // store.MaxBrowserBytes
const NAME = /^[a-z0-9][a-z0-9._-]{0,63}$/;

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

async function readTree(dir, asText) {
  const root = await dirAt(dir, false);
  const files = [];
  const dirs = [];
  let bytes = 0;
  async function walk(h, prefix) {
    for await (const [name, child] of h.entries()) {
      const p = prefix ? prefix + "/" + name : name;
      if (child.kind === "directory") {
        dirs.push(p);
        await walk(child, p);
        continue;
      }
      if (files.length >= MAX_FILES) throw new RangeError("the project has over " + MAX_FILES + " files");
      const f = await child.getFile();
      bytes += f.size;
      if (bytes > MAX_BYTES) throw new RangeError("the project is over 256 MiB");
      files.push([p, asText ? await f.text() : new Uint8Array(await f.arrayBuffer())]);
    }
  }
  await walk(root, "");
  return { files, dirs };
}

self.dfOPFS = {
  load: (dir) => readTree(dir, false),

  async write(dir, name, bytes) {
    const [d, base] = await parentOf(dir, name, true);
    const h = await d.getFileHandle(base, { create: true });
    const w = await h.createWritable();
    try {
      await w.write(bytes);
      await w.close();
    } catch (e) {
      try { await w.abort(); } catch { /* the write already failed */ }
      throw e;
    }
  },

  async rename(dir, from, to) {
    const [fd, fb] = await parentOf(dir, from, false);
    const [td, tb] = await parentOf(dir, to, true);
    const h = await fd.getFileHandle(fb);
    if (typeof h.move !== "function") throw new TypeError("this browser cannot move files in OPFS");
    await h.move(td, tb);
  },

  async remove(dir, name) {
    const [d, base] = await parentOf(dir, name, false);
    await d.removeEntry(base);
  },
};

// The picker's side.
self.dfProjects = {
  valid: (name) => NAME.test(String(name)),
  dir: (name) => "/projects/" + name,

  async list() {
    const root = await dirAt("/projects", true);
    const names = [];
    for await (const [name, h] of root.entries()) {
      if (h.kind === "directory" && NAME.test(name)) names.push(name);
    }
    return names.sort();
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

  async remove(name) {
    const root = await dirAt("/projects", false);
    await root.removeEntry(name, { recursive: true });
  },

  // files is the project's files as text, {path: content}.
  async files(name) {
    const { files } = await readTree("/projects/" + name, true);
    return Object.fromEntries(files);
  },
};
