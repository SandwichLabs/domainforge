// Imports, read-only (docs/project-federation.md; docs/playground.md,
// Imports): the marks on imported names wherever Domain and Rules draw
// them, and the Projects workspace's Imports tab, drawn from import list.
// A project in this browser has no Deps.Imports, so every import is
// unloaded there; a project on disk reads its imports through serve
// (store.HTTPImports), and its imported terms show in Domain's Language
// panel (importedTerms). import add, rm and pin are the CLI's. Model text only through
// textContent (h, cell, oneLine).
import { h, oneLine, cell } from "./dom.js";
import { problemText } from "./forms.js";

const IDENT = /^[A-Za-z][A-Za-z0-9_]*$/;

// importOf is the import a written name points into ("" for a local one):
// a field's type (list, ref and list ref of a qualified object) or a
// requirement link, qualified when the part before its first colon is an
// identifier that names one of the project's imports (exactly, as core
// matches it). Syntactic: nothing is loaded.
export function importOf(doc, written) {
  let s = String(written || "").trim();
  for (const p of ["list ", "ref "]) if (s.startsWith(p)) s = s.slice(p.length).trim();
  const i = s.indexOf(":");
  if (i <= 0 || i === s.length - 1) return "";
  const name = s.slice(0, i);
  if (!IDENT.test(name)) return "";
  return ((doc && doc.imports) || []).some((x) => x && x.name === name) ? name : "";
}

// importMark marks an imported name: read-only here.
export function importMark(name) {
  return h("span", { class: "chip import", title: "imported from " + oneLine(name) + ", read-only", "aria-label": "imported from " + oneLine(name) + ", read-only" }, "⇲ " + oneLine(name, 40));
}

const LABEL = new Map([
  ["ok", "ok"],
  ["changed", "changed (pin drift)"],
  ["not_allowed", "not allowed"],
  ["missing", "missing"],
  ["unloaded", "unloaded"],
]);

// statusText is an import's status as the view shows it.
export function statusText(v) {
  const s = String(v.status || "");
  if (LABEL.has(s)) return LABEL.get(s);
  return "error (" + oneLine(v.state || s || "unknown", 60) + ")";
}

const CLI_ONLY = "Read-only: import add, import rm and import pin are CLI only (domainforge import add|rm|pin in a terminal). A project in this browser cannot read another project, so every import is unloaded there (import.unavailable); a project on disk (domainforge serve --project) reads its imports through serve, under your import_roots.";

// MAX_TERMS_SHOWN caps the imported terms drawn per import (core carries
// at most 500, term_count says how many there are).
const MAX_TERMS_SHOWN = 200;

// termsOf are a loaded import's terms as import list carries them.
const termsOf = (v) => (Array.isArray(v && v.terms) ? v.terms : []);

// termItem is one imported term, read-only: its mark, name and definition.
function termItem(v, t) {
  return h("li", { class: "imported-term", "data-term": String((t && t.qualified) || "") }, importMark(v.name), " ", cell(t && t.name, "mono", 200),
    t && t.definition ? h("span", { class: "dim" }, "  " + oneLine(t.definition, 200)) : null);
}

// importedTerms is the reader of the open project's imported glossary
// terms for Domain's Language panel (import list, a read like the Imports
// tab's: latest wins, a write's writing hook or a reset cancels it, and a
// reply installs only for the project and snapshot it was asked for).
// Only a project on disk reads one: in this browser every import is
// unloaded, so none has terms. A read that fails installs its error for
// its snapshot as the Imports tab does ({gen, project, error}), so it is
// asked again only for a new snapshot (a reload, the stamp's among them),
// never in a loop off its own render.
export function importedTerms(bridge, page, snap) {
  const st = { have: null, read: null, reads: 0 }; // have: {gen, project, list, error}; read: {id, gen, project}
  const cancel = () => {
    if (st.read) bridge.send("cancel", { target: st.read.id });
    st.read = null;
  };
  return {
    get state() { return st; },
    cancel,
    reset() { cancel(); st.have = null; },
    // want reads when the snapshot's project declares imports and the
    // terms shown are not this snapshot's; onDone renders.
    want(onDone) {
      const s = snap();
      if (!s || !s.snap || !/^disk:/.test(String(page.project)) || !((s.snap.doc && s.snap.doc.imports) || []).length) return;
      if ((st.have && st.have.gen === s.gen && st.have.project === page.project) || (st.read && st.read.gen === s.gen)) return;
      cancel();
      const gen = s.gen;
      const project = page.project;
      const { id, done } = bridge.start("run", { argv: ["--json", "import", "list"], files: {} });
      st.read = { id, gen, project };
      st.reads++;
      page.busy++;
      done.then((res) => {
        if (!st.read || st.read.id !== id) return; // cancelled or replaced
        st.read = null;
        if (page.project !== project || snap().gen !== gen) return; // another project or snapshot since
        let env = null;
        try { env = JSON.parse((res && res.stdout) || ""); } catch { /* none */ }
        if (env && (env.problems || []).some((p) => p.code === "run.cancelled")) return; // asked again by the next render
        if (!env || !env.ok || !env.data) {
          const error = env ? problemText(env.problems) : (res && (res.error || res.stderr)) || "import list failed";
          st.have = { gen, project, list: [], error: String(error || "import list failed") };
          return;
        }
        st.have = { gen, project, list: (env.data.imports || []).filter((v) => termsOf(v).length), error: "" };
      }, (err) => {
        if (!st.read || st.read.id !== id) return;
        st.read = null;
        if (page.project === project && snap().gen === gen) st.have = { gen, project, list: [], error: String((err && err.message) || err || "import list failed") };
      }).finally(() => {
        page.busy--;
        onDone();
      });
    },
    // body is the Language panel's imported section for this snapshot
    // (filtered by filter, matched as the local list is), or [].
    body(gen, filter, matches) {
      const have = st.have;
      if (!have || have.gen !== gen || have.project !== page.project) return [];
      if (have.error) return [h("li", { class: "imported-error dim", role: "presentation" }, "Imported terms could not be read: " + oneLine(have.error, 300))];
      const out = [];
      for (const v of have.list) {
        const ts = termsOf(v).filter((t) => !filter || matches(String((t && t.name) || ""), filter));
        if (!ts.length) continue;
        out.push(h("li", { class: "imported-head dim", role: "presentation" }, "Imported from " + oneLine(v.name, 128) + " · read-only (" + (Number(v.term_count) || ts.length) + ")"));
        for (const t of ts.slice(0, MAX_TERMS_SHOWN)) out.push(termItem(v, t));
        if (ts.length > MAX_TERMS_SHOWN) out.push(h("li", { class: "dim small" }, (ts.length - MAX_TERMS_SHOWN) + " more (domainforge import list lists them)"));
      }
      return out;
    },
  };
}

// importsBody is the Imports tab of the open project: have is
// {gen, data | error} (import list's), stale when it is an older
// snapshot's (a read again is on its way).
export function importsBody(have, stale) {
  if (!have) return [h("p", { class: "muted" }, "Reading the imports… (domainforge import list)"), h("p", { class: "muted small" }, CLI_ONLY)];
  if (have.error) return [h("p", { class: "error-text" }, oneLine(have.error, 1000)), h("p", { class: "muted small" }, CLI_ONLY)];
  const list = (have.data && have.data.imports) || [];
  const out = [];
  if (stale) out.push(h("p", { class: "muted small", id: "p-imports-stale" }, "The project changed since this list: reading it again…"));
  if (!list.length) {
    out.push(h("p", { class: "muted", id: "p-imports-none" }, "This project imports nothing (imports: in domainforge.yaml)."), h("p", { class: "muted small" }, CLI_ONLY));
    return out;
  }
  const sections = list.slice(0, 64).map((v, i) => {
    const uses = Array.isArray(v.uses) ? v.uses : [];
    const kv = (k, val) => [h("dt", {}, k), h("dd", { class: "mono" }, oneLine(String(val || ""), 300) || "—")];
    return h("section", { class: "import", id: "pi-" + i, "data-import": v.name, "data-status": String(v.status || "") },
      h("h3", {}, cell(v.name, "strong", 128), " ", h("span", { class: "chip " + (v.status === "ok" ? "kind" : "lock"), "data-status": String(v.status || "") }, statusText(v))),
      h("dl", { class: "pkv" }, kv("Path", v.path), kv("Namespace", v.namespace), kv("Pin", v.pin || "not pinned"), kv("Fingerprint", v.fingerprint || "none: it does not load here")),
      v.message ? h("p", { class: "muted small" }, oneLine(v.message, 1000)) : null,
      h("h4", {}, "Used here (" + uses.length + ")"),
      uses.length
        ? h("ul", { class: "plain", "aria-label": "Names " + oneLine(v.name) + " provides that this project writes" }, uses.slice(0, 500).map((u) =>
          h("li", { "data-use": String(u.name || "") }, importMark(v.name), " ", cell(u.name, "mono", 200), h("span", { class: "dim" }, "  " + oneLine(u.as || "", 20) + " · " + oneLine((u.by && u.by.label) || "", 200)))))
        : h("p", { class: "muted small" }, "Nothing in this project names it yet."),
      termsOf(v).length
        ? [h("h4", {}, "Its terms (" + (Number(v.term_count) || termsOf(v).length) + ")"),
          h("ul", { class: "plain", "aria-label": "Terms " + oneLine(v.name) + " provides, read-only" }, termsOf(v).slice(0, MAX_TERMS_SHOWN).map((t) => termItem(v, t)))]
        : null);
  });
  const more = list.length > 64 ? [h("p", { class: "muted small", id: "p-imports-more" }, (list.length - 64) + " more not shown (domainforge import list lists them all)")] : [];
  return [...out, ...sections, ...more, h("p", { class: "muted small", id: "p-imports-cli" }, CLI_ONLY)];
}
