// The worker's half of disk projects (docs/playground.md, Disk projects;
// contract.md, Files API): the files API calls the worker makes itself,
// beside the engine's (store.HTTPBackend, in Go): the list, a project's
// sizes, its tree for its text, and its stamp. Every call carries the
// launch's token (X-Domainforge-Token), which the page moved from the
// URL's #t= to sessionStorage and posted here; without one nothing is sent.
// A disk project is keyed "disk:<id>" in the page and the worker (no OPFS
// name has a colon) and is the directory /disk/<id> in the engine.
"use strict";

(() => {
  const ID = /^[0-9a-f]{16}$/;
  const KEY = /^disk:([0-9a-f]{16})$/;
  const conf = { base: "", token: "" };
  let calls = 0; // fetches made (the browser tests: none without a token)
  const names = new Map(); // key -> the name the last list gave it (messages never show a key)

  // DiskError is a files API failure: its problem's code and message.
  class DiskError extends Error {
    constructor(code, message) {
      super(message);
      this.code = code;
    }
  }

  // NO_TOKEN is the refusal without a token: nothing is sent.
  const NO_TOKEN = "this page has no files token: open the URL domainforge serve --project printed (it ends in #t=…)";

  // The caps on what a call reads (Go's: filesapi.MaxResponse and
  // MaxEntries, pinned by web/limits_test.go): a reply over MAX_RESPONSE
  // bytes is files.unavailable, a tree over MAX_ENTRIES files
  // project.too_large, never read on into memory.
  const MAX_RESPONSE = 96 * 1024 * 1024;
  const MAX_ENTRIES = 10000;
  // MAX_IMPORTS is how many imports a stamp check asks for (Go's
  // model.MaxImports, which store.HTTPImports.Stamps caps its lines at;
  // pinned by web/limits_test.go): a project with more never reloads on
  // a focus for the lines one side would leave out.
  const MAX_IMPORTS = 64;
  const TIMEOUT_MS = 35000; // filesapi's 30 s walk deadline plus 5 s
  let timeoutMs = TIMEOUT_MS; // the browser tests shorten it (testDiskTimeout)

  // byCodePoint orders strings by code point, as Go's string order does
  // (store.HTTPImports.Stamps sorts its paths so): JavaScript's < compares
  // UTF-16 code units, which puts an astral character (a surrogate pair,
  // D800–DFFF) before U+E000–U+FFFF.
  function byCodePoint(a, b) {
    const n = Math.min(a.length, b.length);
    for (let i = 0; i < n; i++) {
      if (a.charCodeAt(i) !== b.charCodeAt(i)) return a.codePointAt(i) < b.codePointAt(i) ? -1 : 1;
    }
    return a.length - b.length;
  }

  // body reads resp's body through a stream, at most cap bytes.
  async function body(resp, cap) {
    const over = () => new DiskError("files.unavailable", "domainforge serve's answer is over " + (cap >> 20) + " MiB");
    const len = Number(resp.headers.get("Content-Length"));
    if (Number.isFinite(len) && len > cap) {
      try { await resp.body?.cancel(); } catch { /* gone */ }
      throw over();
    }
    if (!resp.body) return new Uint8Array(0);
    const reader = resp.body.getReader();
    const parts = [];
    let n = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      n += value.length;
      if (n > cap) {
        try { await reader.cancel(); } catch { /* gone */ }
        throw over();
      }
      parts.push(value);
    }
    const out = new Uint8Array(n);
    let at = 0;
    for (const p of parts) {
      out.set(p, at);
      at += p.length;
    }
    return out;
  }

  // call GETs route under the base and resolves the envelope's data; a
  // failure is a DiskError with the envelope's first problem (a transport
  // failure, a non-envelope, a redirect, a reply over the cap, or none
  // within the deadline, which runs to the body's last byte:
  // files.unavailable).
  async function call(route) {
    if (!conf.token) throw new DiskError("files.unauthorized", NO_TOKEN);
    if (!conf.base) throw new DiskError("files.unavailable", "the files API is not connected");
    calls++;
    const ms = timeoutMs;
    const ac = new AbortController();
    let timedOut = false;
    const timer = setTimeout(() => { timedOut = true; ac.abort(); }, ms);
    const late = () => new DiskError("files.unavailable", "domainforge serve did not answer within " + Math.round(ms / 1000) + " s: is it still running?");
    let resp, raw;
    try {
      try {
        resp = await fetch(conf.base + route, { headers: { "X-Domainforge-Token": conf.token }, signal: ac.signal, cache: "no-store", redirect: "error" });
      } catch (e) {
        if (timedOut) throw late();
        throw new DiskError("files.unavailable", "domainforge serve did not answer (" + String((e && e.message) || e) + "): is it still running?");
      }
      try {
        raw = await body(resp, MAX_RESPONSE);
      } catch (e) {
        if (e instanceof DiskError) throw e;
        if (timedOut) throw late();
        throw new DiskError("files.unavailable", "domainforge serve's answer broke off (" + String((e && e.message) || e) + "): is it still running?");
      }
    } finally {
      clearTimeout(timer);
    }
    let env = null;
    try { env = JSON.parse(new TextDecoder().decode(raw)); } catch { /* not an envelope */ }
    if (!env || typeof env !== "object") throw new DiskError("files.unavailable", "domainforge serve answered " + resp.status + " without an envelope");
    if (env.ok && resp.ok) return env.data;
    const p = (Array.isArray(env.problems) && env.problems[0]) || {};
    const code = String(p.code || "files.unavailable");
    let msg = String(p.message || "the files API failed (" + resp.status + ")");
    if (code === "files.unauthorized") msg = "domainforge serve refused this page's token (a page from an earlier launch?): open the URL it printed this time";
    throw new DiskError(code, msg);
  }

  // tooMany refuses a reply listing more files than a tree may hold.
  const tooMany = (list) => {
    if (list.length > MAX_ENTRIES) throw new DiskError("project.too_large", "the project has over " + MAX_ENTRIES + " files: too large to open here");
    return list;
  };

  // b64 decodes a base64 string to bytes.
  function b64(s) {
    const bin = atob(String(s || ""));
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  self.dfDisk = {
    DiskError,
    NO_TOKEN,
    get calls() { return calls; },
    // setTimeout is the browser tests' shorter deadline (0: the default).
    setTimeout(ms) { timeoutMs = Number(ms) > 0 ? Number(ms) : TIMEOUT_MS; },
    // configure takes the page's token and the files API's base.
    configure(base, token) {
      conf.base = typeof base === "string" ? base.replace(/\/+$/, "") : "";
      conf.token = typeof token === "string" ? token : "";
    },
    get token() { return conf.token; },
    get base() { return conf.base; },
    has: () => !!conf.token,
    isKey: (key) => KEY.test(String(key)),
    idOf(key) {
      const m = KEY.exec(String(key));
      return m ? m[1] : "";
    },
    // nameOf is what a message calls a disk project: its name from the
    // last list, else "a project on disk" (never its key or id).
    nameOf: (key) => names.get(String(key)) || "a project on disk",
    keyOf: (id) => (ID.test(String(id)) ? "disk:" + id : ""),
    dir: (key) => "/disk/" + self.dfDisk.idOf(key),
    lock: (key) => "domainforge:disk:" + self.dfDisk.idOf(key),
    // list is the served projects, [{key, id, name, status, files, bytes}],
    // in the server's order; an entry whose id is not one is dropped.
    async list() {
      const data = await call("/");
      const out = [];
      for (const p of (data && Array.isArray(data.projects) ? data.projects : []).slice(0, 1000)) {
        if (!p || !ID.test(String(p.id))) continue;
        names.set("disk:" + p.id, String(p.name ?? "").slice(0, 256));
        out.push({
          key: "disk:" + p.id, id: String(p.id), name: String(p.name ?? "").slice(0, 256),
          status: ["ok", "incomplete", "missing"].includes(p.status) ? p.status : "missing",
          files: Number(p.files) || 0, bytes: Number(p.bytes) || 0,
        });
      }
      return out;
    },
    // entry is one served project by key, or null.
    async entry(key) {
      const id = self.dfDisk.idOf(key);
      if (!id) return null;
      return (await self.dfDisk.list()).find((p) => p.id === id) || null;
    },
    // tree is the project's tree: {name, files: [{path, size, data}], stamp}
    // (temp files are never in it; skipped entries are not files).
    async tree(key) {
      const id = self.dfDisk.idOf(key);
      if (!id) throw new DiskError("files.not_found", "not a disk project");
      const t = await call("/" + id + "/tree");
      const files = tooMany(t && Array.isArray(t.files) ? t.files : []).map((f) => ({ path: String(f.path), size: Number(f.size) || 0, data: f.data }));
      files.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
      return { name: String((t && t.name) || ""), files, stamp: String((t && t.stamp) || "") };
    },
    // sizes is GET /{id}/sizes: the files a tree would read and their
    // sizes, from a walk that reads nothing (no file's bytes are sent).
    async sizes(key) {
      const id = self.dfDisk.idOf(key);
      if (!id) throw new DiskError("files.not_found", "not a disk project");
      const d = await call("/" + id + "/sizes");
      const files = tooMany(d && Array.isArray(d.files) ? d.files : []).map((f) => ({ path: String(f.path), size: Number(f.size) || 0 }));
      files.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
      return files;
    },
    // files is the project's files as text, {path: content}.
    async files(key) {
      const dec = new TextDecoder();
      const out = {};
      for (const f of (await self.dfDisk.tree(key)).files) out[f.path] = dec.decode(b64(f.data));
      return out;
    },
    // stamp is GET /{id}/stamp: the fingerprint of the files on disk now.
    // With imports (the paths the snapshot's run read, from its
    // diskStamp), each import's stamp is added as the bridge adds it
    // (store.HTTPImports.Stamps): "\n" path "\t" stamp, in path order, a
    // refused one "!" and its code; so an outside edit to an import
    // differs too (docs/playground.md, Changes on disk).
    async stamp(key, imports) {
      const id = self.dfDisk.idOf(key);
      if (!id) throw new DiskError("files.not_found", "not a disk project");
      const d = await call("/" + id + "/stamp");
      let out = String((d && d.stamp) || "");
      const paths = [...new Set(Array.isArray(imports) ? imports.map(String) : [])].sort(byCodePoint).slice(0, MAX_IMPORTS);
      for (const p of paths) {
        let s;
        try {
          const r = await call("/" + id + "/import/stamp?path=" + encodeURIComponent(p));
          s = String((r && r.stamp) || "");
        } catch (e) {
          if (!(e instanceof DiskError) || e.code === "files.unavailable" || e.code === "files.unauthorized") throw e;
          s = "!" + e.code;
        }
        out += "\n" + p + "\t" + s;
      }
      return out;
    },
  };
})();
