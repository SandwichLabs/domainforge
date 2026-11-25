// The worker's half of disk projects (docs/playground.md, Disk projects;
// contract.md, Files API): the files API calls the worker makes itself,
// beside the engine's (store.HTTPBackend, in Go): the list, a project's
// tree for its sizes and text, and its stamp. Every call carries the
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

  // DiskError is a files API failure: its problem's code and message.
  class DiskError extends Error {
    constructor(code, message) {
      super(message);
      this.code = code;
    }
  }

  // NO_TOKEN is the refusal without a token: nothing is sent.
  const NO_TOKEN = "this page has no files token: open the URL domainforge serve --project printed (it ends in #t=…)";

  // call GETs route under the base and resolves the envelope's data; a
  // failure is a DiskError with the envelope's first problem (a transport
  // failure, a non-envelope: files.unavailable).
  async function call(route, timeoutMs = 35000) {
    if (!conf.token) throw new DiskError("files.unauthorized", NO_TOKEN);
    if (!conf.base) throw new DiskError("files.unavailable", "the files API is not connected");
    calls++;
    const ac = new AbortController();
    const timer = setTimeout(() => ac.abort(), timeoutMs);
    let resp;
    try {
      resp = await fetch(conf.base + route, { headers: { "X-Domainforge-Token": conf.token }, signal: ac.signal, cache: "no-store" });
    } catch (e) {
      throw new DiskError("files.unavailable", "domainforge serve did not answer (" + String((e && e.message) || e) + "): is it still running?");
    } finally {
      clearTimeout(timer);
    }
    let env = null;
    try { env = await resp.json(); } catch { /* not an envelope */ }
    if (!env || typeof env !== "object") throw new DiskError("files.unavailable", "domainforge serve answered " + resp.status + " without an envelope");
    if (env.ok && resp.ok) return env.data;
    const p = (Array.isArray(env.problems) && env.problems[0]) || {};
    const code = String(p.code || "files.unavailable");
    let msg = String(p.message || "the files API failed (" + resp.status + ")");
    if (code === "files.unauthorized") msg = "domainforge serve refused this page's token (a page from an earlier launch?): open the URL it printed this time";
    throw new DiskError(code, msg);
  }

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
      const files = (t && Array.isArray(t.files) ? t.files : []).map((f) => ({ path: String(f.path), size: Number(f.size) || 0, data: f.data }));
      files.sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
      return { name: String((t && t.name) || ""), files, stamp: String((t && t.stamp) || "") };
    },
    async sizes(key) {
      return (await self.dfDisk.tree(key)).files.map((f) => ({ path: f.path, size: f.size }));
    },
    // files is the project's files as text, {path: content}.
    async files(key) {
      const dec = new TextDecoder();
      const out = {};
      for (const f of (await self.dfDisk.tree(key)).files) out[f.path] = dec.decode(b64(f.data));
      return out;
    },
    // stamp is GET /{id}/stamp: the fingerprint of the files on disk now.
    async stamp(key) {
      const id = self.dfDisk.idOf(key);
      if (!id) throw new DiskError("files.not_found", "not a disk project");
      const d = await call("/" + id + "/stamp");
      return String((d && d.stamp) || "");
    },
  };
})();
