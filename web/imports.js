// Imports, read-only (docs/project-federation.md; docs/playground.md,
// Imports): the marks on imported names wherever Domain and Rules draw
// them, and the Projects workspace's Imports tab, drawn from import list.
// The playground has no Deps.Imports, so every import is unloaded here;
// import add, rm and pin are the CLI's. Model text only through
// textContent (h, cell, oneLine).
import { h, oneLine, cell } from "./dom.js";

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

const CLI_ONLY = "Read-only: import add, import rm and import pin are CLI only (domainforge import add|rm|pin in a terminal). The playground cannot read another project, so every import is unloaded here (import.unavailable); what this project names in it is listed all the same.";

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
        : h("p", { class: "muted small" }, "Nothing in this project names it yet."));
  });
  const more = list.length > 64 ? [h("p", { class: "muted small", id: "p-imports-more" }, (list.length - 64) + " more not shown (domainforge import list lists them all)")] : [];
  return [...out, ...sections, ...more, h("p", { class: "muted small", id: "p-imports-cli" }, CLI_ONLY)];
}
