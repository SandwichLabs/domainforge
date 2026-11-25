// Sources (citations and code locations) in the workspaces: how they are
// shown and how they are edited, shared by Domain (contexts, objects,
// fields, terms, requirements, machines, transitions), Rules (rules) and
// Flows (flows, steps), never a copy per workspace. docs/playground.md
// (Sources) has the rules; in short:
//
//   - A source is shown as text (ref, path:line, symbol, note); its url is
//     a link only when it parses as an absolute http or https URL with a
//     host and no user information (the href is the parsed URL), opened in
//     a new tab with rel="noopener noreferrer". The page never fetches it.
//     Anything else (a hand-written javascript: URL, which validate reports)
//     is text.
//   - Sources have no identity: "edit one" and "remove one" are positional.
//     Every editor captures the element by identity and its list of sources
//     when it opens; at submit it re-resolves the element and refuses when
//     the list is not the one shown (another tab, the command bar), and a
//     positional write (set, clear) carries the snapshot's stamp as a
//     shown guard (page.changed_since_shown). One write per save: add is
//     `source add`, an edit or a removal `source set` with the whole list
//     (`source clear` when none is left), clear `source clear`.
import { h, put, oneLine, clean, cell } from "./dom.js";
import { confirm, panel, problemText } from "./forms.js";
import { cmd, cliOf, plural, done, summary, changedSinceShown } from "./session.js";
import { limits } from "./limits.js";
import { refused } from "./workspace.js";

// limits.sources is an element's most sources (model.MaxSources);
// limits.argBytes the bridge's cap on a run's arguments in all
// (bridge.MaxArgBytes, which is cliform.MaxLine), in UTF-16 units as it
// counts them: a list of sources the page would send past it is refused
// before sending. Both are Go's (limits.js).
const KEYS = ["ref", "path", "line", "symbol", "url", "note"];
// The CLI's --kind words for a target's kind (req is the page's name).
const KIND_WORD = new Map([["context", "context"], ["object", "object"], ["field", "field"], ["term", "term"], ["req", "requirement"],
  ["machine", "machine"], ["transition", "transition"], ["rule", "rule"], ["flow", "flow"], ["step", "step"]]);
export const carriesSources = (kind) => KIND_WORD.has(kind);
const sourceKind = (kind) => KIND_WORD.get(kind) || "";

// linkOf is the href a source's url may be shown with, or "" (text).
function linkOf(url) {
  if (typeof url !== "string" || !url || url.length > 2048) return "";
  let u;
  try {
    u = new URL(url);
  } catch {
    return "";
  }
  if ((u.protocol !== "https:" && u.protocol !== "http:") || !u.hostname || u.username || u.password) return "";
  return u.href;
}

// sourceLine is a source as one line of text (the palette, a confirm).
function sourceLine(s) {
  if (!s || typeof s !== "object") return "";
  const parts = [];
  if (s.ref) parts.push(s.ref);
  if (s.path) parts.push(s.path + (s.line ? ":" + s.line : ""));
  if (s.symbol) parts.push(s.symbol);
  if (s.url) parts.push(s.url);
  return oneLine(parts.join(" · ") || s.note || "(empty)", 200);
}

const listOf = (el) => (el && Array.isArray(el.sources) ? el.sources : []);

// sourcesBlock is an element's sources for its detail: a heading and one
// item per source, or a note that there are none.
export function sourcesBlock(el, { empty = "None. w adds a source: a citation, a link or a place in the code.", head = "Sources" } = {}) {
  const xs = listOf(el);
  const out = [h("h3", {}, head + (xs.length ? " (" + xs.length + ")" : ""))];
  if (!xs.length) {
    out.push(h("p", { class: "muted" }, empty));
    return out;
  }
  out.push(h("ul", { class: "plain sources" }, xs.map((s, i) => sourceItem(s, i))));
  return out;
}

function sourceItem(s, i) {
  const li = h("li", { class: "source-item", "data-source": i });
  if (!s || typeof s !== "object") return put(li, h("span", { class: "dim" }, "(not a source)"));
  const top = [];
  if (s.ref) top.push(cell(s.ref, "strong", 200));
  if (s.path) top.push(cell(s.path + (s.line ? ":" + s.line : ""), "mono", 200));
  else if (s.line) top.push(cell(":" + s.line, "mono"));
  if (s.symbol) top.push(cell(s.symbol, "mono dim", 200));
  const sep = [];
  top.forEach((x, j) => { if (j) sep.push(h("span", { class: "dim" }, " · ")); sep.push(x); });
  put(li, h("div", {}, sep.length ? sep : h("span", { class: "dim" }, "(no ref, path or url)")));
  if (s.url) {
    const href = linkOf(s.url);
    if (href) {
      const a = h("a", { href, target: "_blank", rel: "noopener noreferrer", referrerpolicy: "no-referrer", class: "source-url mono" }, oneLine(s.url, 200));
      // The title is the parsed URL: an internationalised host shows as
      // its punycode, the host the browser really opens.
      a.title = href;
      put(li, h("div", {}, a));
    } else {
      put(li, h("div", {}, cell(s.url, "source-url mono", 200), h("span", { class: "err-t" }, "  (not an http or https link: shown as text)")));
    }
  }
  if (s.note) put(li, h("div", { class: "pre muted" }, clean(s.note)));
  return li;
}

// sameList: two lists of sources are equal key by key.
function sameList(a, b) {
  return JSON.stringify(canon(a)) === JSON.stringify(canon(b));
}
function canon(xs) {
  return (xs || []).map((s) => {
    const o = {};
    for (const k of KEYS) if (s && s[k] !== undefined && s[k] !== null && s[k] !== "") o[k] = s[k];
    return o;
  });
}

// asArg is a source as the --source argument: JSON (YAML's subset), with
// the keys in the file's order and empty values left out.
const asArg = (s) => JSON.stringify(canon([s])[0]);

// formSource reads the form's values as a source, or an error to show.
function formSource(v) {
  const s = {};
  for (const k of ["ref", "path", "symbol", "url"]) {
    const x = String(v[k] ?? "").trim();
    if (x) s[k] = x;
  }
  const line = String(v.line ?? "").trim();
  if (line) {
    if (!/^[0-9]{1,10}$/.test(line) || Number(line) < 1 || Number(line) > 2147483647) return { error: "line is a number from 1 to 2147483647" };
    if (!s.path) return { error: "a line needs a path" };
    s.line = Number(line);
  }
  if (typeof v.note === "string" && v.note.trim()) s.note = v.note;
  if (!s.ref && !s.path && !s.url) return { error: "give a ref, a path or a url (source.empty)" };
  return { s };
}

// sourcesEditor builds the editor for a workspace. host: {P (the
// session), openForm, toast, render, label(t), resolve(t) -> {ref, el} or
// null (gone), gone(t), afterWrite?()}.
export function sourcesEditor(host) {
  const P = host.P;

  // capture is what an editor holds from its opening: the element by
  // identity (t), its list and the snapshot's stamp.
  function capture(t) {
    const r = host.resolve(t);
    if (!r) return null;
    return { t, ref: r.ref, list: canon(listOf(r.el)), stamp: (P.S.snap && P.S.snap.stamp) || "" };
  }

  // fresh re-resolves a capture at submit: the element, under its current
  // reference, with the list it was shown with; else why not. Once the
  // list matches the snapshot of the moment, the guard is that snapshot's
  // stamp: a change elsewhere that a reload has shown does not refuse a
  // retry, while one no reload has shown yet still does (the bridge).
  function fresh(c) {
    const r = host.resolve(c.t);
    if (!r) {
      host.gone(c.t);
      return { error: oneLine(host.label(c.t)) + " is gone (removed or changed since you chose it): nothing was changed" };
    }
    if (!sameList(listOf(r.el), c.list)) {
      host.render();
      return { error: "The sources of " + oneLine(host.label(c.t)) + " changed since this was shown (another tab or the command bar): nothing was changed; look again" };
    }
    c.stamp = (P.S.snap && P.S.snap.stamp) || "";
    return { ref: r.ref };
  }

  const kindFlag = (t) => [["--kind", sourceKind(t.kind)]];
  const argvAdd = (ref, t, s) => cmd(["source", "add"], [ref], [...kindFlag(t), ["--source", asArg(s)]]);
  const argvSet = (ref, t, list) => (list.length ? cmd(["source", "set"], [ref], [...kindFlag(t), ...list.map((s) => ["--source", asArg(s)])]) : cmd(["source", "clear"], [ref], kindFlag(t)));

  // send is one write; a positional one is guarded by the stamp shown.
  async function send(c, argv, guarded) {
    const size = ["--json", ...argv].reduce((n, x) => n + x.length, 0);
    if (size > limits.argBytes) {
      return { error: "These sources are over the page's " + (limits.argBytes >> 10) + " KiB command (a source set sends the whole list): nothing was changed; Clear all (one source clear) still works, or edit them with the CLI, or with the command bar's apply -f - and a document" };
    }
    const opts = guarded && c.stamp ? { guard: c.stamp, guardShown: true } : {};
    const r = await P.write(argv, opts);
    if (r.refused) return { error: r.refused };
    if (!r.ok) {
      if (changedSinceShown(r)) P.reload("foreign");
      return { problems: r.problems };
    }
    host.toast(done(oneLine(summary(r.data)), r.problems));
    host.render();
    if (host.afterWrite) host.afterWrite();
    return true;
  }

  function sourceForm(c, i) {
    const s = i >= 0 ? c.list[i] || {} : {};
    const title = (i >= 0 ? "Edit source " + (i + 1) + " of " : "Add a source to ") + oneLine(host.label(c.t));
    return host.openForm({ title, submitLabel: i >= 0 ? "Save" : "Add", cls: "wide",
      note: i >= 0 ? "Sources have no identity: saving replaces the list (source set) and is refused if it changed since it was shown." : "At least a ref, a path or a url. The page never opens a url; it is a link for you.",
      fields: [
        { name: "ref", label: "Ref", value: s.ref || "", hint: "the citation as people quote it: MCC § 13-72-065(A), RFC 9457 §3.1, JIRA-1234" },
        { name: "url", label: "URL", value: s.url || "", hint: "an absolute http or https link" },
        { name: "path", label: "Path", value: s.path || "", hint: "a file in the code, relative to the source base: app/src/payout.service.ts" },
        { name: "line", label: "Line", value: s.line ? String(s.line) : "", hint: "a line in that file (needs a path)" },
        { name: "symbol", label: "Symbol", value: s.symbol || "", hint: "a name in the code: PayoutService.schedule" },
        { name: "note", label: "Note", type: "textarea", value: s.note || "" },
      ],
      onSubmit: async (v, { initial }) => {
        const got = formSource(v);
        if (got.error) return { error: got.error };
        if (i >= 0 && KEYS.every((k) => String(v[k] ?? "") === String(initial[k] ?? ""))) {
          host.toast("Nothing changed");
          return true;
        }
        const f = fresh(c);
        if (f.error) return f;
        if (i < 0) {
          if (c.list.length >= limits.sources) return { error: "An element has at most " + limits.sources + " sources" };
          return send(c, argvAdd(f.ref, c.t, got.s), false);
        }
        const next = c.list.slice();
        next[i] = got.s;
        return send(c, argvSet(f.ref, c.t, next), true);
      } });
  }

  async function removeOne(c, i) {
    const yes = await confirm({ title: "Remove source " + (i + 1) + " of " + oneLine(host.label(c.t)) + "?", action: "Remove", lines: [sourceLine(c.list[i])] });
    if (!yes) return host.toast("Kept the source");
    const f = fresh(c);
    if (f.error) return host.toast(f.error);
    const next = c.list.filter((_, j) => j !== i);
    const r = await send(c, argvSet(f.ref, c.t, next), true);
    if (r !== true) host.toast(r.error || problemText(r.problems));
    return null;
  }

  async function clearAll(c) {
    const yes = await confirm({ title: "Remove every source of " + oneLine(host.label(c.t)) + "?", action: "Clear", lines: [plural(c.list.length, "source") + " go."] });
    if (!yes) return host.toast("Kept the sources");
    const f = fresh(c);
    if (f.error) return host.toast(f.error);
    const r = await send(c, cmd(["source", "clear"], [f.ref], kindFlag(c.t)), true);
    if (r !== true) host.toast(r.error || problemText(r.problems));
    return null;
  }

  // open is w: the element's sources, each with Edit and Remove, then Add
  // and Clear. A choice closes this panel and opens its own form or
  // confirm (never a dialog over a dialog).
  function open(t) {
    if (!t) return host.toast("Select something that carries sources");
    if (!carriesSources(t.kind)) return host.toast(t.kind === "state" ? "A state carries no sources: cite its machine or the transitions into it" : "This carries no sources");
    if (refused(P, host.toast)) return null;
    const c = capture(t);
    if (!c) return host.gone(t);
    return panel("Sources of " + oneLine(host.label(t)), (dlg, close) => {
      const body = h("div", { class: "fields sources-panel" });
      const btn = (text, action, fn, extra = {}) => {
        const b = h("button", { type: "button", class: "btn small", "data-action": action, ...extra }, text);
        b.onclick = () => { close(); fn(); };
        if (P.blocked()) b.disabled = true;
        return b;
      };
      if (!c.list.length) body.append(h("p", { class: "muted" }, "No sources yet."));
      else {
        body.append(h("ul", { class: "plain sources" }, c.list.map((s, i) => {
          const li = sourceItem(s, i);
          put(li, h("div", { class: "actions left" },
            btn("Edit", "edit-source", () => sourceForm(c, i), { "data-index": i, title: cliOf(cmd(["source", "set"], [c.ref], [...kindFlag(t), ["--source", "SOURCE"]]), "SOURCE") }),
            btn("Remove", "remove-source", () => removeOne(c, i), { "data-index": i })));
          return li;
        })));
      }
      const add = btn("Add a source", "add-source", () => sourceForm(c, -1), { title: cliOf(cmd(["source", "add"], [c.ref], [...kindFlag(t), ["--source", "SOURCE"]]), "SOURCE") });
      if (c.list.length >= limits.sources) add.disabled = true;
      const acts = [add];
      if (c.list.length) acts.push(btn("Clear all", "clear-sources", () => clearAll(c), { class: "btn small danger", title: cliOf(cmd(["source", "clear"], [c.ref], kindFlag(t))) }));
      body.append(h("div", { class: "actions" }, acts), h("p", { class: "muted small" }, cliOf(cmd(["source", "list"], [], [["--within", c.ref]]))));
      dlg.append(body);
      setTimeout(() => (dlg.querySelector("button[data-action]:not([disabled])") || dlg.querySelector("button"))?.focus(), 0);
    }, "sources");
  }

  // cli is the action's CLI form for the palette and the toolbar.
  function cli(t) {
    const r = t && carriesSources(t.kind) ? host.resolve(t) : null;
    return cliOf(cmd(["source", "add"], [r ? r.ref : "REF"], [["--kind", r ? sourceKind(t.kind) : "KIND"], ["--source", "SOURCE"]]), "SOURCE");
  }

  return { open, cli };
}
