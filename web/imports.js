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
import { isDiskKey } from "./session.js";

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

// listOf is the session's import list entry (P.imports.have) as the
// views read it: {gen, data, error}, error the problems' text when the
// list did not run; null for none.
export function listOf(have) {
  if (!have) return null;
  const error = have.error || (have.data ? "" : problemText(have.problems) || "import list failed");
  return { gen: have.gen, data: have.data, error: String(error || "") };
}

// importedTerms is Domain's Language panel's view of the open project's
// imported glossary terms, from the session's one import list per
// snapshot (P.imports: the Imports tab reads the same list). Only a
// project on disk asks for it: in this browser every import is unloaded,
// so none has terms. A failed list shows its error for its snapshot and
// is asked again only for a new snapshot (a reload, the stamp's among
// them), never in a loop off its own render.
export function importedTerms(P, page) {
  // shown is the list for the current snapshot, or null.
  const shown = () => {
    const have = listOf(P.imports.have);
    return have && have.gen === P.S.gen ? have : null;
  };
  return {
    get state() {
      const have = listOf(P.imports.have);
      return { reads: P.imports.reads, read: P.imports.read, have: have ? { gen: have.gen, error: have.error } : null };
    },
    // want asks when the snapshot's project is on disk and declares
    // imports, never while a write or a reload is about to run (holding).
    want() {
      const s = P.S;
      if (P.holding() || !s || !s.snap || !isDiskKey(page.project) || !((s.snap.doc && s.snap.doc.imports) || []).length) return;
      P.imports.want();
    },
    // count is how many imported terms the snapshot's list carries (each
    // import's term_count, else the terms it carries), 0 while unread.
    count() {
      const have = shown();
      if (!have || have.error) return 0;
      return ((have.data && have.data.imports) || []).reduce((n, v) => n + (Number(v.term_count) || termsOf(v).length), 0);
    },
    // body is the Language panel's imported section for this snapshot
    // (filtered by filter, matched as the local list is), or [].
    body(filter, matches) {
      const have = shown();
      if (!have) return [];
      if (have.error) return [h("li", { class: "imported-error dim", role: "presentation" }, "Imported terms could not be read: " + oneLine(have.error, 300))];
      const out = [];
      for (const v of ((have.data && have.data.imports) || []).filter((x) => termsOf(x).length)) {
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
