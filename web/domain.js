// The Domain workspace (W2): the TUI's Domain workspace in HTML
// (internal/tui/domain.go and friends). CLAUDE.md (Browser playground,
// Domain workspace) has the rules; in short:
//
//   - The snapshot is three runs through the worker, sent together so they
//     queue back to back: export, validate and term list --usage. Never a
//     show op per element: object show (--source) and gen locate load
//     lazily for the selection, one at a time (a newer one cancels the
//     older), and only for the tab that shows them.
//   - Every edit is one core op, sent as argv (never a line built here)
//     with --json and inproc, so the reply carries the files' bytes for
//     undo. The "Last:" line shows the command as the CLI prints it.
//   - While a write is in flight, and until the snapshot after it lands,
//     the workspace ignores its keys and clicks ("busy"; none is queued,
//     so nothing typed then acts later on what the write changed).
//   - Selections are anchored by identity (URI fragment, kind and name:
//     pick); an action captures its target's identity when invoked and
//     re-resolves it when it fires, refusing if the element is gone or
//     cannot be told apart from a copy.
import { h, put, fill, oneLine, clean, cell, $ } from "./dom.js";
import { openForm as openFormRaw, confirm, panel, anyOpen, problemText } from "./forms.js";
import { line as undoLine } from "./undo.js";
import { WIN, IGNORED, frag, uriFrag, cmd, plural, summary, pick, AMBIG, windowStart, done } from "./session.js";
import { openPalette as palette, BAR_KEY } from "./palette.js";
import { lifecycleEditor, trKey } from "./lifecycle.js";
import { cancelChecks, recheckAll, settled as exprSettled, states as exprStates } from "./expr.js";

const LISTS = ["contexts", "objects", "terms", "reqs"];
const TITLES = { contexts: "Contexts", objects: "Objects", terms: "Language", reqs: "Requirements" };
const KIND_OF = { contexts: "context", objects: "object", terms: "term", reqs: "req" };
const TABS = {
  context: ["Overview", "Context map"],
  object: ["Overview", "Fields", "Relations", "Lifecycle", "Trace", "Source"],
  term: ["Definition", "Usage"],
  req: ["Body", "Links"],
};
export const KINDS = ["aggregate", "entity", "value_object", "event", "service"];
// Lookups keyed by model data are Maps: a kind or status named
// "__proto__" or "constructor" is just an unknown one.
export const KIND_GLYPH = new Map([["aggregate", ["◆", "AR"]], ["entity", ["●", "E"]], ["value_object", ["○", "VO"]], ["event", ["↯", "EV"]], ["service", ["⚙", "SVC"]]]);
const KIND_LABEL = new Map([["aggregate", "Aggregate root"], ["entity", "Entity"], ["value_object", "Value object"], ["event", "Domain event"], ["service", "Domain service"]]);
const STATUSES = ["draft", "accepted", "done", "dropped"];
const STATUS_GLYPH = new Map([["done", "✓"], ["accepted", "~"], ["draft", "·"], ["dropped", "−"]]);
export const glyphOf = (kind) => KIND_GLYPH.get(kind) || ["?", "?"];
export const kindLabel = (kind) => KIND_LABEL.get(kind) || "Unknown kind";
const statusGlyph = (st) => STATUS_GLYPH.get(st) || "?";
const PRIMITIVES = ["string", "text", "integer", "number", "decimal", "boolean", "date", "datetime", "duration", "uuid", "uri", "email"];
const CARDS = ["1", "0..1", "1..*", "0..*"];

function cardOf(f) {
  const list = (f.type || "").startsWith("list ");
  const req = !!(f.required || f.identity);
  return list ? (req ? "1..*" : "0..*") : req ? "1" : "0..1";
}

function shownType(t) {
  t = t || "";
  if (t.startsWith("ref ")) return "→ " + t.slice(4);
  if (t.startsWith("list ref ")) return "list → " + t.slice(9);
  return t;
}

function rulesOf(f, machines) {
  const out = [];
  if (f.enum && f.enum.length) out.push("enum " + f.enum.length);
  if (f.min !== undefined || f.max !== undefined) out.push((f.min ?? "") + "…" + (f.max ?? ""));
  if (f.min_length !== undefined || f.max_length !== undefined) out.push("len " + (f.min_length ?? "") + "…" + (f.max_length ?? ""));
  if (f.pattern) out.push("pattern");
  if (f.format) out.push(f.format);
  if (machines.some((m) => m.field === f.name)) out.push("→ FSM");
  return out.join(" · ") || "—";
}

export function createDomain(ctx, P) {
  const { bridge, page } = ctx;
  const stack = P.stack;
  const wsEl = $("ws-domain");
  // A form that wrote gives the focus to the element's row (its list, or
  // the Fields grid), not back to the button that opened it.
  const openForm = (o) => openFormRaw({ onDone: () => focusSelection(), ...o });
  const S = {
    // The project's, shared with the other workspaces (session.js).
    get snap() { return P.S.snap; },
    get gen() { return P.S.gen; },
    get writing() { return P.S.writing; },
    get hold() { return P.S.hold; },
    get lastFailed() { return P.S.lastFailed; },
    focus: "contexts", // a list, or "main"
    last: "contexts", // the list the main pane describes
    sel: { contexts: {}, objects: {}, terms: {}, reqs: {} }, // {id, name}
    cur: { contexts: 0, objects: 0, terms: 0, reqs: 0 },
    win: { contexts: 0, objects: 0, terms: 0, reqs: 0 },
    filter: { contexts: "", objects: "", terms: "", reqs: "" },
    tab: { context: 0, object: 1, term: 0, req: 0 },
    field: { id: "", name: "" }, // the Fields table's row, anchored
    fieldRow: 0,
    fieldWin: 0, // the first Fields row rendered
    fieldObj: "", // the object S.field belongs to (objKey)
    details: new Map(), // lazy reads: key -> {gen, data | error}
    reading: null, // {key, id}: the lazy read in flight
    toast: "",
    gpending: false,
    // The Lifecycle tab's cursor: a row index and its key (the TUI's
    // lcRow.key: m:machine, s:machine/State, t:machine/From:Event:To, the
    // add rows +s:machine, +t:machine, +m), restored by key after a reload;
    // per object (another object starts at the top).
    lcRow: 0,
    lcSel: "",
    lcObj: "",
    lcWin: 0,
    recent: [], // events picked this session in a transition form, latest first
  };

  // loaded runs after each snapshot load (session.js): problems by
  // element, the lazy reads' cache, and the cursors put back by identity.
  function loaded() {
    indexProblems();
    if (probNote && probNote.isConnected) probNote.textContent = "The project changed since this list opened (! again shows the current problems); a fix still acts on its problem's element, found again by identity.";
    S.details.clear();
    restore();
    // A ✓/✖ under an open expression field was for the snapshot before:
    // blanked and checked again.
    recheckAll();
  }

  // Problems by element identity (URI fragment): the worst severity.
  let probBy = new Map();
  function indexProblems() {
    probBy = new Map();
    for (const p of S.snap.problems) {
      const f = uriFrag(p.uri);
      if (!f) continue;
      if (p.severity === "error" || !probBy.has(f)) probBy.set(f, p.severity);
    }
  }
  function worst(frags) {
    let w = "";
    for (const f of frags) {
      const s = probBy.get(f);
      if (s === "error") return "error";
      if (s === "warning") w = "warning";
    }
    return w;
  }

  // ---- lists and selection -------------------------------------------

  const matches = (s, f) => !f || String(s).toLowerCase().includes(f.toLowerCase());
  const doc = () => (S.snap ? S.snap.doc : { contexts: [], glossary: [], requirements: [] });

  function items(p) {
    const d = doc();
    switch (p) {
      case "contexts":
        return d.contexts.filter((c) => matches(c.name, S.filter.contexts));
      case "objects": {
        const c = selected("contexts");
        return c ? (c.objects || []).filter((o) => matches(o.name, S.filter.objects)) : [];
      }
      case "terms":
        return d.glossary.filter((t) => matches(t.name, S.filter.terms));
      case "reqs":
        return d.requirements.filter((q) => matches(q.id + " " + (q.title || ""), S.filter.reqs));
    }
    return [];
  }
  const idOf = (p, x) => (p === "reqs" ? x.id : frag(x.meta));
  const nameOf = (p, x) => (p === "reqs" ? x.id : x.name);

  function selected(p) {
    const xs = items(p);
    return xs[S.cur[p]] || null;
  }

  // Identities (URI fragment, kind and name) are found by pick (session.js).

  const shared = P.shared;
  const selOf = (p, x) => (x ? { id: idOf(p, x), name: nameOf(p, x), shared: shared(idOf(p, x), p === "reqs") } : {});

  // restore puts each cursor back on its element by identity (then name)
  // after a reload; contexts first, since objects are the context's.
  function restore() {
    for (const p of LISTS) {
      const xs = items(p);
      const i = pick(xs, S.sel[p], (x) => idOf(p, x), (x) => nameOf(p, x), true);
      if (i >= 0) S.cur[p] = i;
      S.cur[p] = Math.min(Math.max(S.cur[p], 0), Math.max(xs.length - 1, 0));
      S.sel[p] = selOf(p, xs[S.cur[p]]);
    }
    syncField(true);
    syncLc(true);
  }

  // record notes the elements under the cursors (after a move).
  function record() {
    const prevCtx = S.sel.contexts.id + "|" + S.sel.contexts.name;
    for (const p of LISTS) {
      const xs = items(p);
      S.cur[p] = Math.min(Math.max(S.cur[p], 0), Math.max(xs.length - 1, 0));
      S.sel[p] = selOf(p, xs[S.cur[p]]);
      if (p === "contexts" && S.sel.contexts.id + "|" + S.sel.contexts.name !== prevCtx) {
        S.cur.objects = 0;
        S.win.objects = 0;
      }
    }
    syncField(false);
    syncLc(false);
  }

  function selObject() {
    const c = selected("contexts");
    const o = selected("objects");
    return c && o ? { c, o } : null;
  }

  // The Fields cursor is per object: leaving an object keeps its row (by
  // field identity) for when it is selected again.
  const objKey = (c, o) => frag(o.meta) || c.name + "." + o.name;
  const fieldBy = new Map();
  function syncField(byIdentity) {
    const so = selObject();
    const fs = so ? so.o.fields || [] : [];
    const key = so ? objKey(so.c, so.o) : "";
    if (key !== S.fieldObj) {
      if (S.fieldObj && S.field.name !== undefined) fieldBy.set(S.fieldObj, S.field);
      S.fieldObj = key;
      S.field = fieldBy.get(key) || { id: "", name: "" };
      S.fieldRow = 0;
      byIdentity = true;
    }
    if (byIdentity) {
      const i = pick(fs, S.field, (f) => frag(f.meta), (f) => f.name, true);
      if (i >= 0) S.fieldRow = i;
    }
    S.fieldRow = Math.min(Math.max(S.fieldRow, 0), Math.max(fs.length - 1, 0));
    const f = fs[S.fieldRow];
    S.field = f ? { id: frag(f.meta), name: f.name, shared: shared(frag(f.meta)) } : { id: "", name: "" };
  }

  // lcRows are the selected object's Lifecycle rows: per machine its row,
  // its states, an add row, its transitions, an add row; then the row that
  // adds a lifecycle.
  function lcRows(o) {
    const out = [];
    if (!o) return out;
    for (const m of o.machines || []) {
      out.push({ kind: "machine", key: "m:" + m.name, m });
      for (const st of m.states || []) out.push({ kind: "state", key: "s:" + m.name + "/" + st.name, m, s: st });
      out.push({ kind: "+s", key: "+s:" + m.name, m });
      for (const t of m.transitions || []) out.push({ kind: "transition", key: "t:" + m.name + "/" + trKey(t), m, tr: t });
      out.push({ kind: "+t", key: "+t:" + m.name, m });
    }
    out.push({ kind: "+m", key: "+m" });
    return out;
  }
  function lcRowNow() {
    const so = selObject();
    return so ? lcRows(so.o)[S.lcRow] || null : null;
  }
  // syncLc keeps the Lifecycle cursor on its row: by key after a reload
  // (byKey), else where it moved; another object starts at the top.
  function syncLc(byKey) {
    const so = selObject();
    const rows = so ? lcRows(so.o) : [];
    const key = so ? objKey(so.c, so.o) : "";
    if (key !== S.lcObj) {
      S.lcObj = key;
      S.lcRow = 0;
      S.lcWin = 0;
      S.lcSel = "";
      byKey = false;
    }
    if (byKey && S.lcSel) {
      const i = rows.findIndex((r) => r.key === S.lcSel);
      if (i >= 0) S.lcRow = i;
    }
    S.lcRow = Math.min(Math.max(S.lcRow, 0), Math.max(rows.length - 1, 0));
    S.lcSel = rows[S.lcRow] ? rows[S.lcRow].key : "";
  }
  // lcSelect puts the cursor on what a write made, by key.
  const lcSelect = (key) => {
    S.lcSel = key;
    syncLc(true);
  };

  function selKind() {
    return selected(S.last) ? KIND_OF[S.last] : "";
  }
  function curTab() {
    const k = selKind();
    if (!k) return "";
    const t = Math.min(S.tab[k], TABS[k].length - 1);
    return TABS[k][t];
  }
  const inFields = () => S.focus === "main" && selKind() === "object" && curTab() === "Fields";
  const inLc = () => S.focus === "main" && selKind() === "object" && curTab() === "Lifecycle";

  // ---- targets: what an action acts on ---------------------------------

  // target captures the selected element (or the Fields row) by identity.
  function target(kind = "") {
    if (!kind && inLc()) return lcTarget(lcRowNow());
    const k = kind || (inFields() ? "field" : selKind());
    const c = selected("contexts");
    switch (k) {
      case "context":
        return c ? { kind: k, id: frag(c.meta), name: c.name, shared: shared(frag(c.meta)) } : null;
      case "object": {
        const so = selObject();
        return so ? { kind: k, id: frag(so.o.meta), name: so.o.name, shared: shared(frag(so.o.meta)), ctxName: so.c.name } : null;
      }
      case "field": {
        const so = selObject();
        const f = so && (so.o.fields || [])[S.fieldRow];
        return f ? { kind: k, id: frag(f.meta), name: f.name, shared: shared(frag(f.meta)), objId: frag(so.o.meta), objName: so.o.name, objShared: shared(frag(so.o.meta)), ctxName: so.c.name } : null;
      }
      case "term": {
        const t = selected("terms");
        return t ? { kind: k, id: frag(t.meta), name: t.name, shared: shared(frag(t.meta)) } : null;
      }
      case "req": {
        const q = selected("reqs");
        return q ? { kind: k, id: q.id, name: q.id, shared: shared(q.id, true) } : null;
      }
    }
    return null;
  }

  // lcTarget captures a Lifecycle row by identity: the object (as Schema's
  // for: does), the machine, and the state or transition (fragment and
  // name; a transition's name is From:Event:To). An add row of a machine
  // is the machine; the add-a-lifecycle row is the object.
  function lcTarget(row) {
    const so = selObject();
    if (!row || !so) return null;
    if (row.kind === "+m") return target("object");
    const obj = P.objectOf(so.c, so.o);
    const cap = (x, name) => ({ id: frag(x.meta), name, shared: shared(frag(x.meta)) });
    const t = { kind: "machine", obj, mach: cap(row.m, row.m.name), row: row.kind };
    if (row.kind === "state") return { ...t, kind: "state", el: cap(row.s, row.s.name) };
    if (row.kind === "transition") return { ...t, kind: "transition", el: cap(row.tr, trKey(row.tr)) };
    return t;
  }

  // resolve finds a captured target in the current snapshot by identity
  // (pick); null when it is gone or ambiguous (missed says which). ref is
  // how the CLI names it now.
  let missed = "";
  function resolve(t) {
    missed = "";
    if (!t) return null;
    const d = doc();
    const at = (xs, sel, idf, namef) => {
      const i = pick(xs, sel, idf, namef);
      if (i === AMBIG) missed = "ambiguous";
      return i >= 0 ? xs[i] : null;
    };
    const byFrag = (x) => frag(x.meta);
    switch (t.kind) {
      case "context": {
        const c = at(d.contexts, t, byFrag, (x) => x.name);
        return c ? { ref: c.name, c } : null;
      }
      case "object":
      case "field": {
        const objs = [];
        for (const c of d.contexts) for (const o of c.objects || []) objs.push({ c, o });
        const sel = t.kind === "object" ? { id: t.id, name: t.ctxName + "." + t.name, shared: t.shared } : { id: t.objId, name: t.ctxName + "." + t.objName, shared: t.objShared };
        const co = at(objs, sel, (x) => frag(x.o.meta), (x) => x.c.name + "." + x.o.name);
        if (!co) return null;
        const { c, o } = co;
        if (t.kind === "object") return { ref: c.name + "." + o.name, c, o };
        const f = at(o.fields || [], t, byFrag, (x) => x.name);
        return f ? { ref: c.name + "." + o.name + "." + f.name, c, o, f } : null;
      }
      case "term": {
        const x = at(d.glossary, t, byFrag, (y) => y.name);
        return x ? { ref: x.name, t: x } : null;
      }
      case "req": {
        const q = at(d.requirements, t, (y) => y.id, (y) => y.id);
        return q ? { ref: q.id, q } : null;
      }
      case "machine":
      case "state":
      case "transition": {
        const co = P.findObject(t.obj);
        if (P.missed) missed = P.missed;
        if (!co) return null;
        const m = at(co.o.machines || [], t.mach, byFrag, (x) => x.name);
        if (!m) return null;
        const mref = co.ref + "#" + m.name;
        const base = { c: co.c, o: co.o, m, objRef: co.ref };
        if (t.kind === "machine") return { ...base, ref: mref };
        if (t.kind === "state") {
          const st = at(m.states || [], t.el, byFrag, (x) => x.name);
          return st ? { ...base, s: st, ref: mref + "/" + st.name } : null;
        }
        const tr = at(m.transitions || [], t.el, byFrag, trKey);
        return tr ? { ...base, tr, ref: mref + "/" + trKey(tr) } : null;
      }
    }
    return null;
  }

  function label(t) {
    if (!t) return "";
    if (t.kind === "object") return "object " + t.ctxName + "." + t.name;
    if (t.kind === "field") return "field " + t.ctxName + "." + t.objName + "." + t.name;
    if (t.kind === "req") return "requirement " + t.name;
    if (t.mach) return t.kind + " " + t.obj.ctxName + "." + t.obj.name + "#" + t.mach.name + (t.el ? "/" + t.el.name : "");
    return t.kind + " " + t.name;
  }

  // gone refuses an action whose element left the snapshot, or that
  // cannot be told apart from a copy (resolve set missed).
  function gone(t) {
    if (missed === "ambiguous") {
      const text = oneLine(label(t)) + " shares its identity with a copy (meta.duplicate_id: see ! problems; fmt gives the copy its own): nothing was changed";
      toast(text);
      render();
      return { error: text };
    }
    toast(oneLine(label(t)) + " is gone (removed or changed since you chose it): nothing was changed");
    render();
    return { error: oneLine(label(t)) + " is gone: nothing was changed" };
  }

  // ---- writes ---------------------------------------------------------

  // Every write goes through the session's write and its gate() (busy,
  // read-only, the project loads); each action resolves its captured
  // target by identity right before it calls write (resolve, gone).
  const blocked = () => P.blocked();
  const write = (argv, opts) => P.write(argv, opts);

  // edit runs a form's write: closes on success and puts the cursor on
  // what the write names (select), or keeps the form with its problems.
  async function edit(argv, select, opts = {}) {
    const r = await write(argv, opts);
    if (r.refused) return { error: r.refused };
    if (!r.ok) return { problems: r.problems };
    if (select) select(r.data);
    toast(done(oneLine(summary(r.data)), r.problems));
    render();
    return true;
  }

  // ---- undo -----------------------------------------------------------

  // One stack per open project, shared with Schema (session.js).
  const undoRedo = (redo) => P.undoRedo(redo);

  // ---- lazy reads -----------------------------------------------------

  // detail returns a cached lazy read for this snapshot, or starts it (a
  // newer read cancels the one in flight) and returns null.
  function detail(argv) {
    const key = argv.join("\u0000");
    const have = S.details.get(key);
    if (have && have.gen === S.gen) return have;
    if (S.reading && S.reading.key === key) return null;
    if (S.reading) bridge.send("cancel", { target: S.reading.id });
    const gen = S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", ...argv], files: {} });
    S.reading = { key, id };
    page.busy++;
    done.then((res) => {
      if (S.reading && S.reading.id === id) S.reading = null;
      let env = null;
      try { env = JSON.parse(res.stdout); } catch { /* engine failure */ }
      if (env && env.problems && env.problems.some((p) => p.code === "run.cancelled")) return;
      if (gen !== S.gen) {
        renderMain(); // the snapshot moved on: ask again for the current one
        return;
      }
      S.details.set(key, { gen, data: env && env.ok ? env.data : null, problems: (env && env.problems) || [], error: env ? "" : res.error || res.stderr || "failed" });
      renderMain();
    }).finally(() => { page.busy--; });
    return null;
  }

  // ---- rendering ------------------------------------------------------

  // toast escapes what it shows as rows do (oneLine): its text interpolates
  // model strings.
  function toast(text) {
    text = oneLine(text, 600);
    S.toast = text;
    const el = $("d-toast");
    if (el) el.textContent = text;
    ctx.say(text);
  }

  function render() {
    if (!$("ws-domain")) return;
    for (const p of LISTS) renderList(p);
    renderMain();
    chrome();
  }

  // chrome updates what depends on busy and lock: the toolbar and footer.
  function chrome() {
    const why = blocked();
    const bar = $("d-toolbar");
    if (!bar) return;
    // The buttons are rebuilt: focus on one goes to its successor, or (it
    // is disabled now: a write started) to the element's row.
    const a0 = document.activeElement;
    const had = a0 && bar.contains(a0) ? a0.id : "";
    fill(bar);
    for (const a of toolbarActions()) {
      const b = h("button", { type: "button", id: "tb-" + a.id, class: "btn small", "data-action": a.id, title: a.cli ? a.cli() : a.title() }, a.title(), " ", h("span", { class: "key" }, a.key));
      const off = (a.write && why) || (a.enabled && a.enabled());
      if (off) {
        b.disabled = true;
        b.title = typeof off === "string" ? off : why;
      }
      b.onclick = () => {
        a.run();
        // A write without a form re-renders the toolbar: the focus goes to
        // the element's row, never to the page.
        if (!anyOpen() && (!document.activeElement || document.activeElement === document.body || !document.activeElement.isConnected)) focusSelection();
      };
      put(bar, b);
    }
    if (had && document.activeElement !== $(had)) {
      const b = $(had);
      if (b && !b.disabled) quietFocus(b);
      else focusSelection();
    }
    $("d-busy").hidden = !(S.writing || S.hold > 0 || P.S.chain > 0);
    $("d-toast").textContent = S.toast;
  }

  function renderList(p) {
    const ul = $("l-" + p);
    const xs = items(p);
    const n = xs.length;
    const cur = S.cur[p];
    S.win[p] = windowStart(cur, S.win[p], n);
    const start = S.win[p];
    const end = Math.min(n, start + WIN);
    const head = $("n-" + p);
    const total = p === "objects" ? (selected("contexts")?.objects || []).length : p === "contexts" ? doc().contexts.length : p === "terms" ? doc().glossary.length : doc().requirements.length;
    head.textContent = S.filter[p] ? n + " of " + total : String(total) + (p === "terms" ? " terms" : "");
    if (p === "objects") {
      const c = selected("contexts");
      $("h-objects").textContent = "2 · Objects" + (c ? " · " + oneLine(c.name, 40) : "");
    }
    $("s-" + p).classList.toggle("on", S.focus === p);
    const rows = [];
    for (let i = start; i < end; i++) rows.push(row(p, xs[i], i, i === cur && S.sel[p].name !== undefined));
    if (n === 0) rows.push(h("li", { class: "empty", role: "presentation" }, emptyText(p)));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", n ? "o-" + p + "-" + cur : "");
    if (S.focus === p && n) ul.querySelector("#o-" + p + "-" + cur)?.scrollIntoView({ block: "nearest" });
    const up = $("u-" + p);
    const down = $("m-" + p);
    up.hidden = start === 0;
    up.textContent = "↑ " + start + " earlier";
    down.hidden = end >= n;
    down.textContent = "↓ " + (n - end) + " more";
    const fl = $("f-" + p);
    if (document.activeElement !== fl) fl.value = S.filter[p];
    fl.hidden = !S.filter[p] && document.activeElement !== fl;
  }

  function emptyText(p) {
    if (!page.project) return "No project open";
    if (S.snap && S.snap.failed) return "The project does not load";
    if (S.filter[p]) return "Nothing matches “" + oneLine(S.filter[p], 40) + "”";
    if (p === "objects" && !selected("contexts")) return "Add a context first (1, then n)";
    return "None yet: n adds one";
  }

  function row(p, x, i, on) {
    const li = h("li", { role: "option", id: "o-" + p + "-" + i, "aria-selected": on ? "true" : "false", class: on ? "row on" : "row", "data-index": i, "data-name": nameOf(p, x) });
    switch (p) {
      case "contexts":
        put(li, cell(x.name, "grow strong"), h("span", { class: "dim" }, String((x.objects || []).length)));
        break;
      case "objects": {
        const [g, code] = glyphOf(x.kind);
        const sev = worst([frag(x.meta), ...(x.fields || []).map((f) => frag(f.meta))]);
        put(li, h("span", { class: "glyph", "aria-hidden": "true" }, g), cell(x.name, "grow strong"),
          sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", title: sev }, sev === "error" ? "✖" : "⚠") : null,
          x.schema ? h("span", { class: "map", title: "mapped to " + oneLine(x.schema) }, "⇄") : null,
          h("span", { class: "dim code" }, code));
        li.setAttribute("aria-label", oneLine(x.name) + ", " + kindLabel(x.kind).toLowerCase() + (x.schema ? ", mapped to " + oneLine(x.schema) : "") + (sev ? ", has " + sev + "s" : ""));
        break;
      }
      case "terms": {
        const u = S.snap.usage.get(x.name);
        const bad = u && (u.forbidden_uses || []).length;
        put(li, cell(x.name, "grow"));
        if (bad) {
          li.classList.add("flag");
          put(li, h("span", { class: "strong" }, "⚠ forbidden synonym ×" + bad));
        } else {
          put(li, h("span", { class: "dim" }, u ? "used " + (u.used_by || []).length + "×" : ""));
        }
        break;
      }
      case "reqs": {
        const st = x.status || "draft";
        put(li, h("span", { class: "dim" }, oneLine(x.id)), cell(x.title || "", "grow"),
          h("span", { class: "status " + st, title: st }, statusGlyph(st)));
        li.setAttribute("aria-label", oneLine(x.id) + " " + oneLine(x.title || "") + ", " + oneLine(st));
        break;
      }
    }
    li.onclick = () => clickRow(p, i);
    return li;
  }

  function clickRow(p, i) {
    S.cur[p] = i;
    S.last = p;
    S.focus = p;
    record();
    render();
    quietFocus($("l-" + p));
  }

  function renderMain() {
    const body = $("d-body");
    const title = $("d-title");
    const chips = $("d-chips");
    const tabs = $("d-tabs");
    if (!body) return;
    // The tabs and the Fields grid are rebuilt: focus on one of them (a
    // tab just activated, the grid j/k move in) goes to its successor.
    // Focus in the pane (the panel, the grid, a button in it) goes back to
    // the pane, but only while the workspace says the pane has it
    // (S.focus): the grid when Fields shows, else the panel, so [ and ]
    // into or out of Fields keep it where j/k act and are announced. A
    // render on the way to a list (focusPanel, jumpTo) leaves it to them.
    // Either way quietly: a render never changes S.focus.
    const a = document.activeElement;
    const tab = a && a.parentElement === tabs && a.id ? a.id : "";
    const pane = a && (a === body || body.contains(a)) && S.focus === "main";
    try {
      renderMainBody(body, title, chips, tabs);
    } finally {
      if (tab && document.activeElement !== $(tab)) quietFocus($(tab), { preventScroll: true });
      else if (pane) {
        const want = (inFields() && $("d-grid")) || (inLc() && $("d-lc")) || body;
        if (document.activeElement !== want) quietFocus(want, { preventScroll: true });
      }
    }
  }

  // The view tabs are a pool of buttons reused by index (as the grid is
  // one table): a dialog opened from a tab gives the focus back to it.
  const tabBtns = [];
  function tabButton(i) {
    if (!tabBtns[i]) tabBtns[i] = h("button", { type: "button", role: "tab", id: "t-" + i, "aria-controls": "d-body" });
    return tabBtns[i];
  }

  function renderMainBody(body, title, chips, tabs) {
    $("d-main").classList.toggle("on", S.focus === "main");
    fill(chips);
    fill(tabs);
    $("d-body").removeAttribute("aria-labelledby");
    if (!page.project) {
      title.textContent = "No project open";
      fill(body, h("p", { class: "muted" }, "Open or create a project with the project button above; the Domain workspace shows its contexts, objects, language and requirements."));
      return;
    }
    if (!S.snap) {
      title.textContent = "Loading…";
      fill(body);
      return;
    }
    if (S.snap.failed) {
      title.textContent = "The project does not load";
      fill(body, h("p", {}, "Fix these with the command bar (or the CLI), then the workspace reloads:"), problemList(S.snap.failed));
      return;
    }
    const k = selKind();
    if (!k) {
      title.textContent = page.project;
      fill(body, h("p", { class: "muted" }, "Select a context, object, term or requirement (1–4, j/k), or press n to add one."));
      return;
    }
    const x = selected(S.last);
    title.textContent = oneLine(k === "req" ? x.id + " " + (x.title || "") : x.name, 120);
    title.title = clean(k === "req" ? x.id : x.name).slice(0, 2000);
    if (k === "object") {
      put(chips, h("span", { class: "chip kind" }, glyphOf(x.kind)[0] + " " + kindLabel(x.kind)));
      put(chips, x.schema ? h("span", { class: "chip mapped" }, "⇄ " + oneLine(x.schema, 60)) : h("span", { class: "chip unmapped" }, "not mapped: s finds a type"));
    } else if (k === "req") {
      put(chips, h("span", { class: "chip kind" }, statusGlyph(x.status || "draft") + " " + oneLine(x.status || "draft")));
    } else {
      put(chips, h("span", { class: "chip kind" }, k === "context" ? "Bounded context" : "Glossary term"));
    }
    const names = TABS[k];
    const t = Math.min(S.tab[k], names.length - 1);
    fill(tabs, names.map((name, i) => {
      const b = tabButton(i);
      b.textContent = name;
      b.setAttribute("aria-selected", i === t ? "true" : "false");
      b.setAttribute("tabindex", i === t ? "0" : "-1");
      b.className = i === t ? "on" : "";
      b.onclick = () => {
        S.tab[k] = i;
        render();
        $("t-" + i)?.focus(); // the activated tab keeps the focus
      };
      return b;
    }));
    body.setAttribute("aria-labelledby", "t-" + t);
    fill(body, tabBody(k, names[t], x));
    if (k === "object" && names[t] === "Fields" && S.focus === "main") $("fr-" + S.fieldRow)?.scrollIntoView({ block: "nearest" });
    if (k === "object" && names[t] === "Lifecycle" && S.focus === "main") $("lc-" + S.lcRow)?.scrollIntoView({ block: "nearest" });
  }

  function para(label, text) {
    return h("div", { class: "kv" }, h("span", { class: "k" }, label), h("span", { class: "v pre" }, text ? clean(text) : "—"));
  }

  function problemsFor(frags) {
    const set = new Set(frags.filter(Boolean));
    return S.snap.problems.filter((p) => set.has(uriFrag(p.uri)));
  }

  // problemList draws problems as rows; with jump, each row is a button
  // that goes to the element, shows its quick fix (fixes) and remembers its
  // problem (rowProblem: . acts on the row's own problem, never an index).
  const rowProblem = new WeakMap();
  const rowSig = new WeakMap(); // the row's button -> the fix it showed (fixSig)
  function problemList(ps, jump = false, fixes = false) {
    if (!ps.length) return h("p", { class: "muted" }, "No problems.");
    const ul = h("ul", { class: "problems" });
    for (const p of ps.slice(0, 200)) {
      const li = h("li", { class: p.severity, "data-code": p.code });
      const glyph = p.severity === "error" ? "✖" : p.severity === "warning" ? "⚠" : "ℹ";
      const text = [h("span", { class: "sev", "aria-label": p.severity }, glyph), " ", cell(p.message, "", 400), p.location ? h("span", { class: "dim" }, "  " + oneLine(p.location, 120)) : null];
      let sig = "";
      if (fixes) {
        const fx = fixOf(p);
        sig = fixSig(fx);
        if (fx.hint) text.push(h("span", { class: "fix" }, "fix: " + oneLine(fx.hint, 300)));
      }
      if (jump) {
        const b = h("button", { type: "button", class: "plainrow" }, text);
        b.onclick = () => jump(p);
        rowProblem.set(b, p);
        rowSig.set(b, sig);
        put(li, b);
      } else put(li, ...text);
      put(ul, li);
    }
    if (ps.length > 200) put(ul, h("li", { class: "dim" }, "and " + (ps.length - 200) + " more"));
    return ul;
  }

  function tabBody(k, tab, x) {
    const d = doc();
    if (k === "context") {
      if (tab === "Overview") {
        const byKind = new Map();
        for (const o of x.objects || []) byKind.set(kindLabel(o.kind), (byKind.get(kindLabel(o.kind)) || 0) + 1);
        return [para("Description", x.description),
          para("Objects", [...byKind].map(([kk, n]) => n + " " + kk.toLowerCase()).join(", ") || "none"),
          para("Flows", String((x.flows || []).length)),
          h("h3", {}, "Problems"), problemList(problemsFor([frag(x.meta)]))];
      }
      const rels = x.relations || [];
      if (!rels.length) return h("p", { class: "muted" }, "No relations to other contexts (domainforge context relate).");
      return h("table", { class: "grid" }, h("thead", {}, h("tr", {}, ["To", "Kind", "Role", "Note"].map((s) => h("th", {}, s)))),
        h("tbody", {}, rels.map((r) => h("tr", {}, h("td", {}, cell(r.to)), h("td", {}, cell(r.kind || "")), h("td", {}, cell(r.role || "")), h("td", {}, cell(r.note || ""))))));
    }
    if (k === "term") {
      const u = S.snap.usage.get(x.name) || { used_by: [], forbidden_uses: [] };
      if (tab === "Definition") {
        return [para("Definition", x.definition), para("Synonyms", (x.synonyms || []).join(", ")), para("Forbidden", (x.forbidden || []).join(", ")),
          (u.forbidden_uses || []).length ? h("p", { class: "flag strong" }, "⚠ A forbidden synonym is in use: see Usage.") : null];
      }
      return [h("h3", {}, "Used by"), list(u.used_by || [], "Not used by any object or field."),
        h("h3", {}, "Forbidden synonyms in use"), list((u.forbidden_uses || []).map((f) => typeof f === "string" ? f : JSON.stringify(f)), "None.")];
    }
    if (k === "req") {
      if (tab === "Body") return [para("Title", x.title), para("Status", x.status || "draft"), para("Body", x.body), h("h3", {}, "Acceptance criteria"), list(x.acceptance || [], "None.")];
      const linked = [];
      for (const c of d.contexts) for (const o of c.objects || []) if ((o.requirements || []).includes(x.id)) linked.push(c.name + "." + o.name);
      return [h("h3", {}, "Objects that realise it"), list(linked, "No object links it (L on an object links it).")];
    }
    const so = selObject();
    const ref = so.c.name + "." + so.o.name;
    switch (tab) {
      case "Overview":
        return [para("Description", x.description), para("Kind", KIND_LABEL.has(x.kind) ? kindLabel(x.kind) : kindLabel(x.kind) + " (" + oneLine(x.kind ?? "") + ")"), x.aggregate ? para("Aggregate", x.aggregate) : null,
          para("schema.org", x.schema || "not mapped"),
          para("Requirements", (x.requirements || []).map((id) => {
            const q = d.requirements.find((y) => y.id === id);
            return id + (q ? " " + (q.title || "") : " (missing)");
          }).join("\n")),
          para("Contents", plural((x.fields || []).length, "field") + ", " + plural((x.machines || []).length, "machine") + ", " + plural((x.rules || []).length, "rule")),
          h("h3", {}, "Problems"), problemList(problemsFor([frag(x.meta), ...(x.fields || []).map((f) => frag(f.meta))]))];
      case "Fields":
        return fieldsTable(x);
      case "Lifecycle":
        return lifecycle(x);
      case "Relations":
      case "Source": {
        const dd = detail(["object", "show", ref, "--source"]);
        if (!dd) return h("p", { class: "muted" }, "Loading… (domainforge object show " + oneLine(ref) + " --source)");
        if (!dd.data) return h("p", { class: "error-text" }, problemText(dd.problems) || dd.error);
        if (tab === "Source") return [h("p", { class: "muted" }, oneLine(dd.data.file)), h("pre", { class: "source" }, clean(dd.data.source))];
        const refs = (rs) => rs.length ? h("ul", { class: "plain" }, rs.map((r) => h("li", {}, cell(r.from + " → " + r.to, "", 200), h("span", { class: "dim" }, "  " + oneLine(r.text, 80))))) : h("p", { class: "muted" }, "None.");
        return [h("h3", {}, "References from it"), refs(dd.data.references || []), h("h3", {}, "Referenced by"), refs(dd.data.referenced_by || [])];
      }
      case "Trace": {
        const dd = detail(["gen", "locate", ref]);
        if (!dd) return h("p", { class: "muted" }, "Loading… (domainforge gen locate " + oneLine(ref) + ")");
        if (!dd.data) return h("p", { class: "error-text" }, problemText(dd.problems) || dd.error);
        const locs = dd.data.locations || [];
        if (!locs.length) return h("p", { class: "muted" }, "It generates no spec lines (is a target enabled?).");
        // A location opens Generate's Preview at its first line (esc
        // there comes back).
        const open = (l) => {
          const b = h("button", { type: "button", class: "btn plain small", "data-action": "open-gen", title: "Open in Generate: " + oneLine(l.file) + ":" + l.from }, cell(l.file));
          b.onclick = () => ctx.openGenerate(l.file, l.from);
          return b;
        };
        return h("table", { class: "grid" }, h("thead", {}, h("tr", {}, ["File", "Lines", "From", "Text"].map((s) => h("th", {}, s)))),
          h("tbody", {}, locs.slice(0, 300).map((l) => h("tr", {}, h("td", {}, open(l)), h("td", {}, l.from + "–" + l.to), h("td", {}, cell(l.label, "", 80)), h("td", { class: "mono" }, cell(l.text, "", 120))))));
      }
    }
    return null;
  }

  function list(xs, empty) {
    if (!xs.length) return h("p", { class: "muted" }, empty);
    return h("ul", { class: "plain" }, xs.slice(0, 500).map((s) => h("li", {}, cell(s))));
  }

  // fieldsTable is the Fields grid: focusable, with the row under the
  // cursor as its aria-activedescendant (so j/k are announced), and a
  // window of WIN rows that follows the cursor, like the lists.
  function fieldsTable(o) {
    const fs = o.fields || [];
    const machines = o.machines || [];
    const n = fs.length;
    S.fieldWin = windowStart(S.fieldRow, S.fieldWin, n);
    const start = S.fieldWin;
    const end = Math.min(n, start + WIN);
    const head = h("tr", { "aria-rowindex": "1" }, ["Field", "Type", "Req", "Card", "schema.org", "Rules"].map((s) => h("th", { scope: "col" }, s)));
    const rows = fs.slice(start, end).map((f, j) => {
      const i = start + j;
      const on = S.focus === "main" && i === S.fieldRow;
      const sel = i === S.fieldRow;
      const sev = worst([frag(f.meta)]);
      const tr = h("tr", { id: "fr-" + i, "aria-rowindex": String(i + 2), class: (sel ? "sel" : "") + (on ? " on" : ""), "aria-selected": sel ? "true" : "false", "data-field": f.name },
        h("td", {}, cell(f.name, "strong"), f.identity ? h("span", { class: "dim", title: "identity" }, " ◈") : null, sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t" }, sev === "error" ? " ✖" : " ⚠") : null),
        h("td", {}, cell(shownType(f.type))),
        h("td", { class: "good" }, f.required || f.identity ? "✓" : ""),
        h("td", { class: "dim" }, cardOf(f)),
        h("td", {}, f.custom ? h("span", { class: "strong" }, "custom") : f.schema ? cell(f.schema, "good") : h("span", { class: "dim" }, "—")),
        h("td", { class: "right" }, rulesOf(f, machines)));
      tr.onclick = () => clickField(i);
      tr.ondblclick = () => {
        const why = blocked();
        if (why) return toast(why);
        return editField();
      };
      return tr;
    });
    // One table element for the session: a dialog opened from the grid
    // gives the focus back to the element it came from, which must still
    // be in the page after the renders the dialog's write caused.
    const table = gridEl;
    table.setAttribute("aria-label", "Fields of " + oneLine(o.name));
    table.setAttribute("aria-rowcount", String(n + 1));
    if (n) table.setAttribute("aria-activedescendant", "fr-" + S.fieldRow);
    else table.removeAttribute("aria-activedescendant");
    fill(table, h("thead", {}, head), h("tbody", {}, rows));
    const out = [];
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "fu-fields" }, "↑ " + start + " earlier");
      up.onclick = () => { S.fieldRow = Math.max(S.fieldWin - WIN, 0); S.fieldWin = S.fieldRow; S.focus = "main"; syncField(false); render(); focusMain(); };
      out.push(up);
    }
    out.push(h("div", { class: "scroll" }, table));
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "fm-fields" }, "↓ " + (n - end) + " more");
      down.onclick = () => { S.fieldRow = Math.min(S.fieldWin + WIN, n - 1); S.fieldWin = S.fieldRow; S.focus = "main"; syncField(false); render(); focusMain(); };
      out.push(down);
    }
    if (!fs.length) out.push(h("p", { class: "muted" }, "No fields yet."));
    out.push(h("p", { class: "muted small" }, "enter (in the table) or e edits the row · r renames · space toggles Req · J/K move it · d deletes"));
    return out;
  }

  function clickField(i) {
    S.fieldRow = i;
    S.focus = "main";
    syncField(false);
    render();
    focusMain();
  }

  const gridEl = h("table", { id: "d-grid", role: "grid", tabindex: "0", "aria-readonly": "true", class: "grid fields" });

  // The Lifecycle tab (W5, the TUI's behaviour.go): one persistent
  // listbox (like the Fields grid, so a dialog opened from it gives the
  // focus back to it) whose aria-activedescendant is the row under the
  // cursor; rows are 44 px options, windowed like the lists. ✖/⚠ mark a
  // row validate has problems with (by URI fragment), and the cursor row's
  // problems show under the list.
  const lcEl = h("ul", { id: "d-lc", role: "listbox", tabindex: "0", class: "list rows lc" });
  const sevMark = (meta) => {
    const sev = worst([frag(meta)]);
    return sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", title: sev, "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null;
  };
  function lcRowEl(r, i, sel, on) {
    const li = h("li", { role: "option", id: "lc-" + i, "data-lc": r.key, "data-index": i, "aria-selected": sel ? "true" : "false", class: "row lc-" + r.kind.replace("+", "add-") + (on ? " on" : "") + (sel ? " sel" : "") });
    switch (r.kind) {
      case "machine": {
        put(li, h("span", { class: "glyph", "aria-hidden": "true" }, "⟳"), cell(r.m.name, "strong"),
          r.m.field ? h("span", { class: "dim" }, " field " + oneLine(r.m.field, 60)) : null,
          r.m.description ? cell(" · " + r.m.description, "dim grow", 120) : h("span", { class: "grow" }), sevMark(r.m.meta));
        li.setAttribute("aria-label", "machine " + oneLine(r.m.name) + (r.m.field ? ", on field " + oneLine(r.m.field) : ""));
        break;
      }
      case "state": {
        const st = r.s;
        const mark = st.initial ? "▶" : st.terminal ? "■" : "";
        put(li, h("span", { class: "glyph " + (st.initial ? "init" : st.terminal ? "term" : ""), "aria-hidden": "true" }, mark), cell(st.name, "strong"),
          st.initial ? h("span", { class: "dim" }, "initial") : null, st.terminal ? h("span", { class: "dim" }, "terminal") : null,
          st.description ? cell(st.description, "dim grow", 120) : h("span", { class: "grow" }), sevMark(st.meta));
        li.setAttribute("aria-label", "state " + oneLine(st.name) + (st.initial ? ", initial" : "") + (st.terminal ? ", terminal" : ""));
        break;
      }
      case "transition": {
        const t = r.tr;
        put(li, sevMark(t.meta) || h("span", { class: "glyph", "aria-hidden": "true" }),
          cell(t.from, "strong"), h("span", { class: "dim" }, "—"), cell(t.event || "", "ev"), h("span", { class: "dim" }, "→"), cell(t.to, "strong"),
          t.command ? h("span", { class: "dim" }, "(" + oneLine(t.command, 60) + ")") : null,
          t.guard ? h("span", { class: "grow guard mono" }, h("span", { class: "dim" }, "if "), cell(t.guard, "", 200)) : h("span", { class: "grow" }));
        li.setAttribute("aria-label", "transition " + oneLine(t.from) + " to " + oneLine(t.to) + " on " + oneLine(t.event || "") + (t.guard ? ", if " + oneLine(t.guard, 200) : ""));
        break;
      }
      case "+s": put(li, h("span", { class: "dim grow" }, "+ add a state (n)")); break;
      case "+t": put(li, h("span", { class: "dim grow" }, "+ add a transition (n)")); break;
      default: put(li, h("span", { class: "dim grow" }, "+ add a lifecycle (n)"));
    }
    li.onclick = () => {
      S.lcRow = i;
      S.focus = "main";
      syncLc(false);
      render();
      quietFocus(lcEl);
    };
    return li;
  }

  function lifecycle(o) {
    const rows = lcRows(o);
    const n = rows.length;
    const focused = inLc();
    S.lcWin = windowStart(S.lcRow, S.lcWin, n);
    const start = S.lcWin;
    const end = Math.min(n, start + WIN);
    const els = [];
    for (let i = start; i < end; i++) {
      const r = rows[i];
      const prev = rows[i - 1];
      // Section heads: the machine's States and Transitions.
      const first = i === start || !prev;
      if ((r.kind === "state" || r.kind === "+s") && (first || prev.kind === "machine")) els.push(h("li", { role: "presentation", class: "lc-head dim" }, "States"));
      if ((r.kind === "transition" || r.kind === "+t") && (first || prev.kind === "+s")) els.push(h("li", { role: "presentation", class: "lc-head dim" }, "Transitions"));
      els.push(lcRowEl(r, i, i === S.lcRow, focused && i === S.lcRow));
    }
    lcEl.setAttribute("aria-label", "Lifecycle of " + oneLine(o.name));
    if (n) lcEl.setAttribute("aria-activedescendant", "lc-" + S.lcRow);
    else lcEl.removeAttribute("aria-activedescendant");
    fill(lcEl, els);
    const out = [];
    if (!(o.machines || []).length) out.push(h("p", { class: "muted" }, "No lifecycle yet: its states and the events that move between them."));
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "lu-lc" }, "↑ " + start + " earlier");
      up.onclick = () => { S.lcRow = Math.max(S.lcWin - WIN, 0); S.lcWin = S.lcRow; S.focus = "main"; syncLc(false); render(); focusMain(); };
      out.push(up);
    }
    out.push(lcEl);
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "lm-lc" }, "↓ " + (n - end) + " more");
      down.onclick = () => { S.lcRow = Math.min(S.lcWin + WIN, n - 1); S.lcWin = S.lcRow; S.focus = "main"; syncLc(false); render(); focusMain(); };
      out.push(down);
    }
    // The cursor row's problems (the TUI's strip).
    const r = rows[S.lcRow];
    const meta = r && (r.tr || r.s || (r.kind === "machine" && r.m) || null);
    const ps = meta ? problemsFor([frag(meta.meta)]) : [];
    if (ps.length) out.push(h("div", { class: "lc-problems" }, problemList(ps.slice(0, 3))));
    out.push(h("p", { class: "muted small" }, focused
      ? "n add · enter on a state: a transition from it · c guard · I/T initial/terminal · r rename · d remove · u undo"
      : "enter focuses the lifecycle: n adds, I/T mark initial/terminal, c edits a guard, d removes"));
    return out;
  }

  // The lifecycle editor's verbs (lifecycle.js), on the row under the
  // cursor: each captures its target by identity now and re-resolves it
  // when it fires.
  const LC = lifecycleEditor({
    bridge, page, doc, openForm, confirm, edit, write, toast, resolve, gone, label, removalLines, shared,
    get recent() { return S.recent; },
    removed: () => focusSelection(),
  });
  // lcSel is where a verb's write puts the cursor (by key, in the machine
  // the verb captured; a machine renamed meanwhile is followed by name).
  function lcSel(t) {
    const mach = () => (resolve(t) || {}).m?.name || t.mach.name;
    return {
      added: (name) => lcSelect("+s:" + name),
      machine: (name) => lcSelect("m:" + name),
      state: (name) => lcSelect("s:" + mach() + "/" + name),
      transition: (key) => lcSelect("t:" + mach() + "/" + key),
    };
  }
  function lcNew(enter = false) {
    const r = lcRowNow();
    const t = target();
    if (!r || !t) return toast("Select an object to edit its lifecycle");
    if (r.kind === "+m") return LC.machineForm(t, lcSel({ mach: { name: "" } }));
    const mt = { kind: "machine", obj: t.obj, mach: t.mach, row: t.row }; // the row's machine
    if (r.kind === "state" && enter) return LC.transitionForm(mt, r.s.name, lcSel(mt));
    if (r.kind === "+t" || r.kind === "transition") return LC.transitionForm(mt, "", lcSel(mt));
    return LC.stateForm(mt, lcSel(mt)); // a machine, a state or the add-a-state row
  }
  function lcMark(initial) {
    const t = target();
    if (!t || t.kind !== "state") return toast("Select a state: I marks it initial, T terminal");
    return LC.markState(t, initial);
  }
  function lcGuard() {
    const t = target();
    if (!t || t.kind !== "transition") return toast("Select a transition: c edits its guard");
    return LC.guardForm(t, lcSel(t));
  }
  function lcRename() {
    const t = target();
    if (!t || (t.kind !== "state" && t.kind !== "machine") || t.row !== t.kind) return toast("Select a state or a machine to rename it");
    return LC.renameForm(t, lcSel(t));
  }
  function lcRemove() {
    const t = target();
    if (!t || t.row !== t.kind) return toast("Select a state, a transition or a machine to remove it");
    return LC.remove(t);
  }

  // ---- forms: one per action, each one core op -------------------------

  function selectAfter(p, name) {
    return () => {
      S.sel[p] = { name };
      S.last = p;
      S.focus = p;
      restore();
      render();
    };
  }

  function newItem() {
    if (inFields()) return newField();
    const p = S.focus === "main" ? S.last : S.focus;
    if (p === "contexts") {
      return openForm({ title: "New context", submitLabel: "Add", fields: [{ name: "name", label: "Name", required: true, hint: "an identifier: Ordering" }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => edit(cmd(["context", "add"], [v.name], v.desc ? [["--description", v.desc]] : []), selectAfter("contexts", v.name)) });
    }
    if (p === "objects") {
      const t = target("context");
      if (!t) return toast("Add a context first: press 1, then n");
      const rc = resolve(t);
      if (!rc) return gone(t);
      const c = rc.c;
      const aggs = (c.objects || []).filter((o) => o.kind === "aggregate").map((o) => o.name);
      return openForm({ title: "New object in " + oneLine(c.name), submitLabel: "Add",
        fields: [{ name: "name", label: "Name", required: true }, { name: "kind", label: "Kind", type: "select", value: "aggregate", options: KINDS.map((x) => [x, kindLabel(x)]) },
          { name: "agg", label: "Aggregate (entities)", suggest: aggs }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => {
          const r = resolve(t);
          if (!r) return gone(t);
          const flags = [["--kind", v.kind]];
          if (v.agg) flags.push(["--aggregate", v.agg]);
          if (v.desc) flags.push(["--description", v.desc]);
          return edit(cmd(["object", "add"], [r.ref + "." + v.name], flags), () => { selectAfter("objects", v.name)(); });
        } });
    }
    if (p === "terms") return newTerm();
    if (p === "reqs") {
      return openForm({ title: "New requirement", submitLabel: "Add",
        fields: [{ name: "title", label: "Title", required: true }, { name: "status", label: "Status", type: "select", value: "draft", options: STATUSES }, { name: "body", label: "Body", type: "textarea", hint: "When …, the system shall …" }],
        onSubmit: (v) => {
          const flags = [["--title", v.title], ["--status", v.status]];
          if (v.body) flags.push(["--body", v.body]);
          return edit(cmd(["req", "add"], [], flags), (data) => selectAfter("reqs", String(data.element || "").replace(/^requirement /, ""))());
        } });
    }
    return null;
  }

  // newTerm is the new-term form; name prefills it (the missing-term
  // quick fix).
  function newTerm(name = "") {
    return openForm({ title: "New term", submitLabel: "Add", fields: [{ name: "name", label: "Term", required: true, value: name }, { name: "def", label: "Definition", type: "textarea" }],
      onSubmit: (v) => edit(cmd(["term", "add"], [v.name], v.def ? [["--definition", v.def]] : []), selectAfter("terms", v.name)) });
  }

  function editItem() {
    if (inFields()) return editField();
    const t = target();
    if (!t) return toast("Select something to edit");
    const r = resolve(t);
    if (!r) return gone(t);
    if (t.kind === "context") {
      const was = r.c.description || "";
      return openForm({ title: "Edit context " + oneLine(r.ref), fields: [{ name: "desc", label: "Description", type: "textarea", value: was }],
        onSubmit: (v, { initial }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          if (v.desc.trim() === initial.desc.trim()) return nothing();
          return edit(cmd(["context", "edit"], [n.ref], [["--description", v.desc]]));
        } });
    }
    if (t.kind === "object") {
      const o = r.o;
      const was = { kind: o.kind || "", agg: o.aggregate || "", desc: o.description || "", schema: o.schema || "" };
      const aggs = (r.c.objects || []).filter((x) => x.kind === "aggregate").map((x) => x.name);
      return openForm({ title: "Edit " + oneLine(r.ref),
        fields: [{ name: "kind", label: "Kind", type: "select", value: was.kind, options: KINDS.map((x) => [x, kindLabel(x)]) },
          { name: "agg", label: "Aggregate (entities)", value: was.agg, suggest: aggs },
          { name: "schema", label: "schema.org type", value: was.schema, hint: "schema:Order; empty clears" },
          { name: "desc", label: "Description", type: "textarea", value: was.desc }],
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.kind !== was.kind) flags.push(["--kind", v.kind]);
          if (v.agg.trim() !== was.agg.trim()) flags.push(["--aggregate", v.agg]);
          if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema]);
          if (v.desc.trim() !== was.desc.trim()) flags.push(["--description", v.desc]);
          if (!flags.length) return nothing();
          return edit(cmd(["object", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "term") {
      const x = r.t;
      const was = { def: x.definition || "", syn: (x.synonyms || []).join(", "), forb: (x.forbidden || []).join(", ") };
      return openForm({ title: "Edit term " + oneLine(r.ref),
        fields: [{ name: "def", label: "Definition", type: "textarea", value: was.def }, { name: "syn", label: "Synonyms", value: was.syn, hint: "comma-separated" }, { name: "forb", label: "Forbidden", value: was.forb, hint: "comma-separated: words not to use for it" }],
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.def.trim() !== was.def.trim()) flags.push(["--definition", v.def]);
          if (v.syn !== was.syn) for (const s of splitList(v.syn)) flags.push(["--synonym", s]);
          if (v.forb !== was.forb) for (const s of splitList(v.forb)) flags.push(["--forbidden", s]);
          if (!flags.length) return nothing();
          return edit(cmd(["term", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "req") {
      const q = r.q;
      const was = { title: q.title || "", status: q.status || "draft", body: q.body || "" };
      return openForm({ title: "Edit " + oneLine(q.id),
        fields: [{ name: "title", label: "Title", value: was.title }, { name: "status", label: "Status", type: "select", value: was.status, options: STATUSES }, { name: "body", label: "Body", type: "textarea", value: was.body }],
        onSubmit: (v, { initial: was }) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.title.trim() !== was.title.trim()) flags.push(["--title", v.title]);
          if (v.status !== was.status) flags.push(["--status", v.status]);
          if (v.body.trim() !== was.body.trim()) flags.push(["--body", v.body]);
          if (!flags.length) return nothing();
          return edit(cmd(["req", "edit"], [n.ref], flags));
        } });
    }
    return null;
  }

  function nothing() {
    toast("Nothing changed");
    return true;
  }

  // splitList splits a comma list; an empty one clears (one empty value).
  function splitList(s) {
    const out = s.split(",").map((x) => x.trim()).filter(Boolean);
    return out.length ? out : [""];
  }

  function renameItem() {
    const t = target();
    if (!t) return toast("Select something to rename");
    if (t.kind === "req") return toast("Requirement IDs are fixed; press e to change the title");
    const verb = { context: ["context", "rename"], object: ["object", "rename"], term: ["term", "rename"], field: ["object", "field", "rename"] }[t.kind];
    return openForm({ title: "Rename " + oneLine(label(t)), submitLabel: "Rename", note: "References follow: the rename rewrites them.",
      fields: [{ name: "name", label: "New name", value: t.name, required: true }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        if (v.name === initial.name) return nothing();
        return edit(cmd(verb, [n.ref, v.name]), () => {
          if (t.kind === "field") S.field = { id: t.id, name: v.name };
          else S.sel[{ context: "contexts", object: "objects", term: "terms" }[t.kind]].name = v.name;
          restore();
        });
      } });
  }

  async function deleteItem() {
    const t = target();
    if (!t) return toast("Select something to delete");
    const why = blocked();
    if (why) return toast(why);
    const verb = { context: ["context", "rm"], object: ["object", "rm"], term: ["term", "rm"], req: ["req", "rm"], field: ["object", "field", "rm"] }[t.kind];
    const r = resolve(t);
    if (!r) return gone(t);
    const dry = await write(cmd(verb, [r.ref], [["--dry-run"]]), { dryRun: true });
    if (dry.refused) return null;
    if (!dry.ok) return toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = removalLines(dry.data, dry.problems);
    const yes = await confirm({ title: "Delete " + oneLine(label(t)) + "?", lines, list, after });
    if (!yes) return toast("Kept " + oneLine(label(t)));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await write(cmd(verb, [n.ref], [["--yes"]]));
    if (res.ok) {
      toast(done("Deleted " + oneLine(label(t)), res.problems));
      focusSelection(); // the row that took its place
    }
    else if (!res.refused) toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(res.problems)));
    return null;
  }

  // removalLines is the confirm's text from a removal's dry run, as the
  // TUI says it: what goes with the element (relation removed, counted by
  // kind), what else it changes or breaks (listed with the relation), and
  // the problems it would leave.
  function removalLines(data, problems) {
    const counts = new Map();
    const rest = [];
    (data.also_refs || []).forEach((a, i) => {
      if (a.relation === "removed") counts.set(a.kind, (counts.get(a.kind) || 0) + 1);
      else rest.push(oneLine((data.also || [])[i] || a.label) + " (" + oneLine(a.relation || "changed") + ")");
    });
    const lines = [];
    if (counts.size) lines.push("Removes " + [...counts].map(([k, n]) => plural(n, k)).join(", ") + " with it.");
    if (rest.length) lines.push("Also changes:");
    const list = rest.slice(0, 20);
    if (rest.length > 20) list.push("and " + (rest.length - 20) + " more");
    const after = [];
    if (problems.length) {
      after.push(plural(problems.length, "problem") + " it would leave:");
      for (const p of problems.slice(0, 4)) after.push("⚠ " + oneLine(p.message, 200));
      if (problems.length > 4) after.push("… and " + (problems.length - 4) + " more");
    }
    if (!rest.length && !problems.length) lines.push("Nothing else refers to it.");
    return { lines, list, after };
  }

  // Fields --------------------------------------------------------------

  function typeSuggestions(c) {
    const out = [...PRIMITIVES];
    for (const o of c.objects || []) {
      if (o.kind === "aggregate") out.push("ref " + o.name);
      else if (o.kind === "value_object" || o.kind === "entity") out.push(o.name);
    }
    for (const x of doc().contexts) {
      if (x === c) continue;
      for (const o of x.objects || []) if (o.kind === "aggregate") out.push("ref " + x.name + "." + o.name);
    }
    return out;
  }

  function newField() {
    const t = target("object");
    if (!t) return toast("Select an object to add a field");
    const r = resolve(t);
    if (!r) return gone(t);
    return openForm({ title: "New field of " + oneLine(r.ref), submitLabel: "Add",
      fields: [{ name: "name", label: "Field", required: true }, { name: "type", label: "Type", required: true, suggest: typeSuggestions(r.c), hint: "a primitive, an object's name (embeds it), ref X or list T" },
        { name: "req", label: "Required", type: "checkbox" }, { name: "desc", label: "Description" }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const flags = [];
        if (v.req) flags.push(["--required"]);
        if (v.desc) flags.push(["--description", v.desc]);
        return edit(cmd(["object", "field", "add"], [n.ref, v.name, v.type], flags), () => { S.field = { id: "", name: v.name }; S.focus = "main"; restore(); });
      } });
  }

  const num = (x) => (x === undefined || x === null ? "" : String(x));

  function editField() {
    const t = target("field");
    if (!t) return newField();
    const r = resolve(t);
    if (!r) return gone(t);
    const f = r.f;
    const base = (f.type || "").replace(/^list /, "");
    const was = {
      type: base, card: cardOf(f), identity: !!f.identity, desc: f.description || "", schema: f.schema || "", custom: !!f.custom,
      enum: (f.enum || []).join(","), min: num(f.min), max: num(f.max), minlen: num(f.min_length), maxlen: num(f.max_length), pattern: f.pattern || "", format: f.format || "",
    };
    return openForm({ title: "Edit " + oneLine(r.ref), cls: "wide",
      fields: [
        { name: "type", label: "Type", value: was.type, suggest: typeSuggestions(r.c), hint: "a primitive, an object's name, ref X; the cardinality says whether it is a list" },
        { name: "card", label: "Cardinality", type: "select", value: was.card, options: [["1", "1 (required)"], ["0..1", "0..1 (optional)"], ["1..*", "1..* (a list, required)"], ["0..*", "0..* (a list, optional)"]] },
        { name: "identity", label: "Identity", type: "checkbox", value: was.identity },
        { name: "schema", label: "schema.org property", value: was.schema, hint: "schema:orderDate; empty clears" },
        { name: "custom", label: "Custom: deliberately unmapped", type: "checkbox", value: was.custom },
        { name: "enum", label: "Enum", value: was.enum, hint: "allowed values, comma-separated; empty clears" },
        { name: "min", label: "Min", value: was.min }, { name: "max", label: "Max", value: was.max },
        { name: "minlen", label: "Min length", value: was.minlen }, { name: "maxlen", label: "Max length", value: was.maxlen },
        { name: "pattern", label: "Pattern", value: was.pattern, hint: "RE2" }, { name: "format", label: "Format", value: was.format, hint: "email, uri, date-time, uuid…" },
        { name: "desc", label: "Description", type: "textarea", value: was.desc },
      ],
      onSubmit: (v, { initial: was }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const flags = [];
        const list = v.card.endsWith("*");
        const type = (list ? "list " : "") + v.type.trim();
        if (v.type.trim() !== was.type.trim() || list !== was.card.endsWith("*")) flags.push(["--type", type]);
        const req = v.card.startsWith("1");
        if (req !== was.card.startsWith("1")) flags.push([req ? "--required" : "--required=false"]);
        if (v.identity !== was.identity) flags.push([v.identity ? "--identity" : "--identity=false"]);
        if (v.custom !== was.custom) flags.push([v.custom ? "--custom" : "--custom=false"]);
        if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema.trim()]);
        if (v.enum.replace(/\s/g, "") !== was.enum.replace(/\s/g, "")) flags.push(["--enum", v.enum.split(",").map((s) => s.trim()).filter(Boolean).join(",")]);
        for (const [k, fl] of [["min", "--min"], ["max", "--max"], ["minlen", "--min-length"], ["maxlen", "--max-length"], ["pattern", "--pattern"], ["format", "--format"]]) {
          if (v[k].trim() !== was[k].trim()) flags.push([fl, v[k].trim()]);
        }
        if (v.desc.trim() !== was.desc.trim()) flags.push(["--description", v.desc]);
        if (!flags.length) return nothing();
        return edit(cmd(["object", "field", "edit"], [n.ref], flags));
      } });
  }

  async function toggleRequired() {
    const t = target("field");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    // The Req column shows required || identity: an identity field is
    // always required, so there is nothing to toggle.
    if (r.f.identity) return toast(oneLine(r.ref) + " is an identity field, always required: clear Identity (e) to make it optional");
    const on = !r.f.required;
    const res = await write(cmd(["object", "field", "edit"], [r.ref], [[on ? "--required" : "--required=false"]]));
    if (res.ok) toast(done(oneLine(r.ref) + (on ? " is required" : " is optional"), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  // toggleCustom is Fields' . (the TUI's): mark the field deliberately
  // unmapped, or not (custom also clears a mapping).
  async function toggleCustom() {
    const t = target("field");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const on = !r.f.custom;
    const res = await write(cmd(["object", "field", "edit"], [r.ref], [[on ? "--custom" : "--custom=false"]]));
    if (res.ok) toast(done(oneLine(r.ref) + (on ? " is custom: deliberately unmapped" : " is no longer custom"), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  async function moveField(d) {
    const t = target("field");
    if (!t) return null;
    const why = blocked();
    if (why) return toast(why);
    const r = resolve(t);
    if (!r) return gone(t);
    const fs = r.o.fields || [];
    const i = fs.indexOf(r.f);
    const j = i + d;
    if (j < 0 || j >= fs.length) return toast(d < 0 ? "It is the first field" : "It is the last field");
    const res = await write(cmd(["object", "field", "mv"], [r.ref], [[d < 0 ? "--before" : "--after", fs[j].name]]));
    if (res.ok) toast(done("Moved " + oneLine(r.ref), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  // Object verbs ---------------------------------------------------------

  function moveObject() {
    const t = target("object");
    if (S.last !== "objects" || !t) return toast("Select an object to move it");
    const others = doc().contexts.filter((c) => c.name !== t.ctxName).map((c) => c.name);
    if (!others.length) return toast("There is no other context to move it to");
    return openForm({ title: "Move " + oneLine(label(t)), submitLabel: "Move", note: "References follow: the move rewrites them.",
      fields: [{ name: "to", label: "To context", type: "select", value: others[0], options: others }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        return edit(cmd(["object", "mv"], [n.ref, v.to]), () => { S.sel.contexts = { name: v.to }; S.sel.objects = { id: t.id, name: t.name }; restore(); });
      } });
  }

  function linkReq() {
    const k = selKind();
    if (k === "object") {
      const t = target("object");
      const r = resolve(t);
      if (!r) return gone(t);
      const reqs = doc().requirements.filter((q) => !(r.o.requirements || []).includes(q.id));
      if (!reqs.length) return toast("No requirement left to link; add one in 4 with n");
      return openForm({ title: "Link " + oneLine(r.ref) + " to a requirement", submitLabel: "Link",
        fields: [{ name: "id", label: "Requirement", type: "select", value: reqs[0].id, options: reqs.map((q) => [q.id, q.id + " " + oneLine(q.title || "", 60)]) }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          return edit(cmd(["req", "link"], [v.id, n.ref]));
        } });
    }
    if (k === "req") {
      const t = target("req");
      const objs = [];
      for (const c of doc().contexts) for (const o of c.objects || []) if (!(o.requirements || []).includes(t.id)) objs.push(c.name + "." + o.name);
      if (!objs.length) return toast("Every object already links " + t.id);
      return openForm({ title: "Link " + oneLine(t.id) + " to an object", submitLabel: "Link",
        fields: [{ name: "obj", label: "Object", type: "select", value: objs[0], options: objs }],
        onSubmit: (v) => (resolve(t) ? edit(cmd(["req", "link"], [t.id, v.obj])) : gone(t)) });
    }
    return toast("Select an object or a requirement to link them");
  }

  // findSchema opens the Schema workspace for the selected object (s): its
  // for: target is the object, captured by identity there.
  function findSchema() {
    const t = target("object");
    if (selKind() !== "object" || !t) return toast("Select an object to find its schema.org type");
    const r = resolve(t);
    if (!r) return gone(t);
    ctx.openSchema({ c: r.c, o: r.o });
    return null;
  }

  // newObjectFrom is Schema's c: the new-object form, prefilled from a
  // schema.org type (its name and the mapping), in a context chosen by
  // identity. One object add with --schema.
  function newObjectFrom({ ctxName, name, schema }) {
    const cs = doc().contexts;
    if (!cs.length) return toast("Add a context first: press 1, then n");
    const caps = cs.map((c) => ({ id: frag(c.meta), name: c.name, shared: shared(frag(c.meta)) }));
    let def = cs.findIndex((c) => c.name === ctxName);
    if (def < 0) def = Math.max(cs.findIndex((c) => c.name === S.sel.contexts.name), 0);
    return openForm({ title: "New object from " + oneLine(schema), submitLabel: "Add", note: "Creates the object mapped to " + schema + ".",
      fields: [{ name: "ctx", label: "Context", type: "select", value: String(def), options: cs.map((c, i) => [String(i), oneLine(c.name)]) },
        { name: "name", label: "Name", required: true, value: name, focus: true },
        { name: "kind", label: "Kind", type: "select", value: "aggregate", options: KINDS.map((x) => [x, kindLabel(x)]) },
        { name: "schema", label: "schema.org type", value: schema, hint: "empty: no mapping" },
        { name: "desc", label: "Description", type: "textarea" }],
      onSubmit: (v) => {
        const cap = caps[Number(v.ctx)];
        const i = cap ? pick(doc().contexts, cap, (x) => frag(x.meta), (x) => x.name) : -1;
        if (i < 0) return { error: "context " + oneLine(cap ? cap.name : "") + " is gone (removed or changed since the form opened): nothing was changed" };
        const c = doc().contexts[i];
        const flags = [["--kind", v.kind]];
        if (v.schema.trim()) flags.push(["--schema", v.schema.trim()]);
        if (v.desc) flags.push(["--description", v.desc]);
        return edit(cmd(["object", "add"], [c.name + "." + v.name], flags), () => {
          S.sel.contexts = { id: frag(c.meta), name: c.name };
          selectAfter("objects", v.name)();
        });
      } });
  }

  // ---- problems, help, palette ------------------------------------------

  // locate finds a problem's element: by its URI's fragment when exactly
  // one element has it; else (none, or a copy shares it) by the element
  // its location names in parentheses, context-qualified first
  // (Ordering.Order.total), then bare (Order.total) only when exactly one
  // element in the project has that name. Ambiguous is null: never a guess
  // across contexts.
  // accept, when given, keeps only the candidates of the kinds a caller
  // can act on (a quick fix on an object never lands on a context, a term
  // or a requirement that happens to share its name).
  function locate(p, accept = null) {
    const f = uriFrag(p.uri);
    let elem = "";
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    if (m) elem = m[1];
    if (String(p.uri || "").includes("/requirements/")) elem = p.uri.slice(p.uri.lastIndexOf("/") + 1);
    const d = doc();
    const reqs = d.requirements.filter((q) => elem && elem === q.id);
    if (reqs.length === 1 && (!accept || accept({ p: "reqs" }))) return { p: "reqs", sel: { id: reqs[0].id, name: reqs[0].id } };
    let all = [];
    for (const t of d.glossary) all.push({ frag: frag(t.meta), at: { p: "terms", sel: { id: frag(t.meta), name: t.name } } });
    for (const c of d.contexts) {
      const cs = { id: frag(c.meta), name: c.name };
      all.push({ frag: cs.id, qual: c.name, bare: c.name, at: { p: "contexts", sel: cs } });
      for (const o of c.objects || []) {
        const at = { p: "objects", ctx: cs, sel: { id: frag(o.meta), name: o.name } };
        all.push({ frag: at.sel.id, qual: c.name + "." + o.name, bare: o.name, at });
        for (const fl of o.fields || []) {
          all.push({ frag: frag(fl.meta), qual: c.name + "." + o.name + "." + fl.name, bare: o.name + "." + fl.name, at: { ...at, field: { id: frag(fl.meta), name: fl.name } } });
        }
      }
    }
    if (accept) all = all.filter((x) => accept(x.at));
    let pool = f ? all.filter((x) => x.frag === f) : [];
    if (pool.length === 1) return pool[0].at;
    if (!pool.length) pool = all;
    if (!elem) return null;
    for (const k of ["qual", "bare"]) {
      const hit = pool.filter((x) => x[k] === elem);
      if (hit.length === 1) return hit[0].at;
      if (hit.length > 1) return null;
    }
    return null;
  }

  function jumpTo(at) {
    if (at.ctx) S.sel.contexts = at.ctx;
    S.sel[at.p] = at.sel;
    S.last = at.p;
    S.focus = at.p;
    S.filter[at.p] = "";
    if (at.ctx) S.filter.contexts = "";
    if (at.field) {
      if (S.fieldObj) fieldBy.set(S.fieldObj, S.field); // the object left keeps its row
      S.field = at.field;
      S.fieldObj = at.sel.id || at.ctx.name + "." + at.sel.name;
      S.tab.object = TABS.object.indexOf("Fields");
      S.focus = "main";
    }
    restore();
    render();
    if (S.focus === "main") focusMain();
    else quietFocus($("l-" + S.focus));
  }

  // The problems list shows the problems as they were when it opened; a
  // snapshot landing meanwhile only says so (probNote): its rows stay, and
  // a fix acts on its row's problem, whose element it finds by identity in
  // the snapshot of the moment (gone: refused).
  let probNote = null;
  function openProblems() {
    if (!page.project) return ctx.notice("Open a project to see its problems.");
    const ps = [...S.lastFailed.map((p) => ({ ...p, failed: true })), ...(S.snap ? S.snap.problems : [])];
    panel("Problems (" + ps.length + ")", (dlg, close) => {
      const body = h("div", { class: "fields" });
      put(body, h("p", { class: "muted" }, "From validate" + (S.lastFailed.length ? " and the last failed edit" : "") + ". Choose one to go to its element; . applies its quick fix."));
      probNote = h("p", { class: "muted", id: "problems-note", role: "status" });
      put(body, probNote);
      const ul = problemList(ps, (p) => {
        const at = locate(p);
        close();
        if (at) jumpTo(at);
        else toast("This problem names no element to go to");
      }, true);
      // . on a row is its quick fix. Keys in a dialog never reach app.js,
      // so the busy rule, auto-repeat and an IME are minded here; the
      // character the key types is swallowed (it would land in the form
      // the fix opens).
      ul.addEventListener("keydown", (ev) => {
        if (ev.key !== "." || ev.ctrlKey || ev.metaKey || ev.altKey || ev.isComposing || ev.keyCode === 229) return;
        const b = ev.target instanceof Element ? ev.target.closest("button.plainrow") : null;
        const p = b ? rowProblem.get(b) : null;
        if (!p) return;
        ev.preventDefault();
        ev.stopPropagation();
        ctx.swallow(".");
        if (ev.repeat) return;
        if (P.busy()) {
          P.ignoreOne(); // ignored, counted; the list stays
          probNote.textContent = IGNORED + " (" + P.ignored + ")";
          return;
        }
        quickFix(p, close, rowSig.get(b));
      });
      put(body, ul);
      const v = h("button", { type: "button", class: "btn", "data-action": "validate" }, "Run validate in the command output");
      v.onclick = () => { close(); ctx.runLine("validate"); };
      put(body, h("div", { class: "actions" }, v));
      put(dlg, body);
    }, "problems-dialog");
    return null;
  }

  // ---- quick fixes (the TUI's quickFixFor, ruleQuickFix and quickFix) ----

  const QF = {
    aggregate: "ddd.entity_without_aggregate",
    schema: "model.schema_unknown",
    synonym: "glossary.forbidden_synonym",
    term: "glossary.missing_term",
    typeError: "rule.type_error",
    failed: "rule.test_failed",
    payload: "model.unknown_payload_key",
  };
  const RULE_CODES = new Set([QF.typeError, QF.failed, QF.payload]);
  const FIXABLE = new Set(Object.values(QF));
  const cliOf = (argv) => "domainforge " + ctx.lineOf(argv);

  // behaviourOf finds the rule or the transition (a guard) a problem is
  // about, as the TUI's ruleOfProblem: by its URI's fragment when exactly
  // one has it, else by the element its location names (a rule's ID; a
  // transition's Obj#machine/From:Event:To, or with its context) when
  // exactly one matches. Web's locate knows neither (Generate uses it).
  function behaviourOf(p) {
    const f = uriFrag(p.uri);
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    const elem = m ? m[1] : "";
    const rules = [];
    const trs = [];
    for (const c of doc().contexts) {
      for (const o of c.objects || []) {
        for (const r of o.rules || []) rules.push({ c, o, r });
        for (const mm of o.machines || []) for (const tr of mm.transitions || []) trs.push({ c, o, m: mm, tr });
      }
    }
    // A fragment nothing has any more is gone: never a namesake made since
    // (the name decides only between copies sharing it, or without one).
    if (f) {
      const r = rules.filter((x) => frag(x.r.meta) === f);
      const t = trs.filter((x) => frag(x.tr.meta) === f);
      if (r.length + t.length === 1) return r.length ? { rule: r[0] } : { tr: t[0] };
      if (r.length + t.length === 0) return null;
    }
    if (!elem) return null;
    const r = rules.filter((x) => x.r.id === elem);
    if (r.length === 1) return { rule: r[0] };
    const name = (x) => x.o.name + "#" + x.m.name + "/" + trKey(x.tr);
    const t = trs.filter((x) => elem === name(x) || elem === x.c.name + "." + name(x));
    return t.length === 1 ? { tr: t[0] } : null;
  }

  // capture: the element a located problem names, as a target (identity).
  function capture(at) {
    const ctxName = at.ctx ? at.ctx.name : "";
    const obj = { id: at.sel.id, name: at.sel.name, shared: shared(at.sel.id), ctxName };
    if (at.field) return { kind: "field", id: at.field.id, name: at.field.name, shared: shared(at.field.id), objId: obj.id, objName: obj.name, objShared: obj.shared, ctxName };
    return { kind: KIND_OF[at.p], ...obj };
  }

  // fixOf is what . does for a problem now, from the snapshot of the
  // moment (the problem's element found by identity): kind "write" (one
  // op: argv), "form" (jump and open a form: open), "guard" (the
  // Lifecycle guard editor), "bar" (a command put in the command bar, not
  // run: there is no Rules workspace here), "gone" (its element is gone or
  // cannot be told from a copy), or "hint" (no fix: the problem's own
  // hint). hint is the row's text, cli the palette's.
  function fixOf(p) {
    const none = { kind: "hint", hint: p.hint || "", cli: "" };
    if (!FIXABLE.has(p.code)) return none;
    const goneFix = { kind: "gone", hint: "", cli: "" };
    if (RULE_CODES.has(p.code)) {
      const b = behaviourOf(p);
      if (!b) return goneFix;
      if (b.tr) {
        if (p.code !== QF.typeError) return none;
        const x = b.tr;
        const ref = x.c.name + "." + x.o.name + "#" + x.m.name + "/" + trKey(x.tr);
        return { kind: "guard", b: x, hint: "press . to edit the guard (Lifecycle tab)", cli: cliOf(["machine", "transition", "edit", ref, "--guard", "EXPR"]) };
      }
      const id = b.rule.r.id;
      // Trailing newlines (a YAML block scalar's) are not the expression's.
      const expr = (b.rule.r.expression || "").replace(/[\r\n]+$/, "");
      let text;
      let empty = false;
      if (p.code === QF.typeError) {
        // A multi-line expression does not fit the one-line bar: the flag
        // is left for the user to fill.
        empty = /[\r\n]/.test(expr);
        text = empty ? ctx.lineOf(["rule", "edit", id]) + " --expression " : ctx.lineOf(["rule", "edit", id, "--expression", expr]);
      } else text = ctx.lineOf(["rule", "report", "--rule", id]);
      return { kind: "bar", text, empty, hint: "press . to put domainforge " + text + " in the command bar (no Rules workspace here)", cli: "domainforge " + text };
    }
    // locate falls back to the location's name when no element has the
    // fragment (Generate's jumps want that); a fix never does: an element
    // removed since, with a namesake made after it, is gone, not the
    // namesake.
    const f = uriFrag(p.uri);
    if (f && !P.has(f)) return goneFix;
    // The kinds each code is about: objects for an aggregate or a term,
    // fields for a mapping, either for a synonym.
    const isObj = (a) => a.p === "objects" && !a.field;
    const isField = (a) => a.p === "objects" && !!a.field;
    const kinds = { [QF.aggregate]: isObj, [QF.term]: isObj, [QF.schema]: isField, [QF.synonym]: (a) => isObj(a) || isField(a) }[p.code];
    const at = locate(p, kinds);
    if (!at) return goneFix;
    const t = capture(at);
    const r = resolve(t);
    if (!r) return goneFix;
    switch (p.code) {
      case QF.aggregate: {
        if (t.kind !== "object") return none;
        const roots = (r.c.objects || []).filter((o) => o.kind === "aggregate").map((o) => o.name);
        if (roots.length === 1 && r.o.kind === "entity") {
          const argv = cmd(["object", "edit"], [r.ref], [["--aggregate", roots[0]]]);
          return { kind: "write", t, argv, ok: r.ref + " belongs to " + roots[0], hint: "press . to set its aggregate to " + roots[0], cli: cliOf(argv) };
        }
        return { kind: "form", at, open: editItem, hint: "press . to set its aggregate (the edit form)", cli: cliOf(["object", "edit", r.ref, "--aggregate", "ROOT"]) };
      }
      case QF.schema: {
        if (t.kind !== "field") return none;
        const argv = cmd(["object", "field", "edit"], [r.ref], [["--custom"]]);
        return { kind: "write", t, argv, ok: r.ref + " is custom: deliberately unmapped", hint: "press . to mark the field custom (deliberately unmapped)", cli: cliOf(argv) };
      }
      case QF.synonym: {
        const verb = { context: ["context", "rename"], object: ["object", "rename"], term: ["term", "rename"], field: ["object", "field", "rename"] }[t.kind];
        if (!verb) return none;
        return { kind: "form", at, open: renameItem, hint: "press . to rename it", cli: cliOf([...verb, r.ref, "NEW"]) };
      }
      case QF.term: {
        if (t.kind !== "object") return none;
        const name = r.o.name;
        return { kind: "form", at, open: () => newTerm(name), terms: true, hint: "press . to add " + name + " to the glossary", cli: cliOf(["term", "add", name]) };
      }
    }
    return none;
  }

  // quickFix applies a problem's fix (the TUI's quickFixFor): one write,
  // or the form, editor or command that fixes it. close closes the
  // problems list (when it is the caller) once the fix acts.
  // fixSig is what a fix does, for comparing the fix shown with the fix
  // of the moment: its kind, argv or command, and the element it acts on.
  function fixSig(fx) {
    const at = fx.at ? [fx.at.p, fx.at.sel.id, fx.at.sel.name, fx.at.field ? [fx.at.field.id, fx.at.field.name] : null] : null;
    const b = fx.b ? [frag(fx.b.tr.meta), fx.b.c.name, fx.b.o.name, fx.b.m.name, trKey(fx.b.tr)] : null;
    const t = fx.t ? [fx.t.kind, fx.t.id, fx.t.name] : null;
    return JSON.stringify([fx.kind, fx.argv || null, fx.text || "", fx.cli || "", at, b, t]);
  }

  // quickFix applies a problem's fix. shown is the fix its row (or palette
  // entry) showed (fixSig): a fix that is not that one now is refused,
  // never applied in its place. Messages go into the list while it stays
  // open (#problems-note: the toast is behind the modal), and to the toast.
  async function quickFix(p, close = () => {}, shown = null) {
    const fx = fixOf(p);
    const say = (text) => {
      if (probNote && probNote.isConnected) probNote.textContent = oneLine(text, 600);
      P.toast(text);
    };
    if (fx.kind === "gone") return say("The element of this problem is gone (removed or changed since the list was shown), or a copy shares its identity: nothing was changed");
    if (shown !== null && fixSig(fx) !== shown) return say("The fix changed since it was shown (the project changed): nothing was changed — press ! to see it again");
    if (fx.kind === "hint") return say(fx.hint ? "No quick fix here; on the command line: " + oneLine(fx.hint, 300) : "No quick fix for this problem");
    if (fx.kind === "bar") {
      close();
      ctx.prefillLine(fx.text);
      return say("No Rules workspace in the browser: the command bar holds domainforge " + oneLine(fx.text, 300) + (fx.empty ? " (fill in the expression, then enter runs it)" : " (enter runs it)"));
    }
    // The rest write, or open what writes: refused up front while read-only
    // or busy, as the keys that open them are.
    const why = blocked();
    if (why) return say(why);
    close();
    if (page.workspace !== "domain") ctx.switchTo("domain");
    if (fx.kind === "write") {
      const r = resolve(fx.t); // by identity, right before it sends
      if (!r) return gone(fx.t);
      const res = await write(fx.argv);
      if (res.ok) toast(done(oneLine(fx.ok), res.problems));
      else if (!res.refused) toast("Can't fix it: " + oneLine(problemText(res.problems)));
      return null;
    }
    if (fx.kind === "guard") {
      const x = fx.b;
      jumpTo({ p: "objects", ctx: { id: frag(x.c.meta), name: x.c.name }, sel: { id: frag(x.o.meta), name: x.o.name } });
      S.tab.object = TABS.object.indexOf("Lifecycle");
      S.focus = "main";
      lcSelect("t:" + x.m.name + "/" + trKey(x.tr));
      render();
      focusMain();
      return lcGuard();
    }
    jumpTo(fx.at);
    if (fx.terms) {
      S.focus = "terms";
      S.last = "terms";
      render();
      quietFocus($("l-terms"));
    }
    return fx.open();
  }

  // fixEntries are the palette's quick fixes: the snapshot's problems that
  // have one (at most 50), each re-derived when chosen.
  function fixEntries(why) {
    const out = [];
    for (const p of S.snap ? S.snap.problems : []) {
      if (!FIXABLE.has(p.code)) continue;
      const fx = fixOf(p);
      if (fx.kind === "hint" || fx.kind === "gone") continue;
      const sig = fixSig(fx);
      out.push({ group: "Quick fixes", text: "Quick fix: " + oneLine(p.message, 160), key: ".", cli: fx.cli, off: fx.kind === "bar" ? "" : why, run: () => quickFix(p, () => {}, sig) });
      if (out.length === 50) break;
    }
    return out;
  }

  const HELP = [
    ["1 2 3 4", "focus Contexts, Objects, Language, Requirements"], ["j k ↑ ↓", "move"], ["< >", "first, last"], ["enter l", "drill into the details"], ["esc h", "back to the list; esc clears a filter"],
    ["[ ]", "previous, next tab"], ["n", "new (in Fields: a field)"], ["e", "edit"], ["r", "rename (references follow)"], ["d", "delete (asks first)"],
    ["m", "move an object to another context"], ["L", "link an object and a requirement"], ["space", "Fields: toggle Req"], [".", "Fields: toggle Custom (deliberately unmapped); in the problems list: the quick fix"], ["J K", "Fields: move the field down, up"],
    ["Lifecycle: n", "add a state, a transition or a lifecycle (the row says which)"], ["Lifecycle: enter", "on a state: a transition from it"],
    ["Lifecycle: I T", "mark the state initial, terminal"], ["Lifecycle: c", "edit the transition's guard"], ["Lifecycle: r d", "rename a state or machine; remove a state, transition or machine"],
    ["s", "find a schema.org type (the Schema workspace)"], ["u U", "undo, redo"], ["/", "filter the focused list"], [":", "command palette"], ["!", "problems"], [";", "focus the command bar"], ["g d  g s  g o  g l", "Domain, Schema, Generate, Log"], ["esc", "back to Schema or Generate, when it sent you here"], ["?", "this help"],
  ];

  function openHelp() {
    panel("Keys: Domain", (dlg) => {
      put(dlg, h("dl", { class: "help" }, HELP.map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])));
    }, "help-dialog");
  }

  // actions are the palette's commands (and the toolbar's buttons): each
  // with its key and its CLI form for the element it acts on now.
  // lcActions are the Lifecycle tab's commands, for the row under the
  // cursor (the toolbar and the palette while the tab has the focus).
  function lcActions() {
    const r = lcRowNow();
    const t = target();
    const rr = t ? resolve(t) : null;
    const ref = (rr && rr.ref) || "";
    const kind = r ? r.kind : "";
    const mref = ((rr && rr.objRef) || "") + "#" + ((r && r.m && r.m.name) || "");
    const newTitle = { "+m": "+ Lifecycle", "+t": "+ Transition", transition: "+ Transition" }[kind] || "+ State";
    const newCli = kind === "+m" ? cliOf(cmd(["machine", "add"], [ref + "#lifecycle"], [["--field", "FIELD"]]))
      : kind === "+t" || kind === "transition" ? cliOf(cmd(["machine", "transition", "add"], [mref, "FROM", "TO"], [["--event", "EVENT"]]))
        : cliOf(cmd(["machine", "state", "add"], [mref, "NAME"]));
    const on = (k, why) => () => (k.includes(kind) ? "" : why);
    return [
      { id: "lc-new", key: "n", write: true, title: () => newTitle, cli: () => newCli, enabled: () => (r ? "" : "Select an object"), run: () => lcNew() },
      { id: "lc-from", key: "enter", write: true, palette: true, title: () => "Transition from this state", cli: () => cliOf(cmd(["machine", "transition", "add"], [mref, (r && r.s && r.s.name) || "FROM", "TO"], [["--event", "EVENT"]])), enabled: on(["state"], "Select a state"), run: () => lcNew(true) },
      { id: "lc-initial", key: "I", write: true, title: () => "Initial", cli: () => (kind === "state" ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.initial ? "--initial=false" : "--initial"]])) : ""), enabled: on(["state"], "Select a state"), run: () => lcMark(true) },
      { id: "lc-terminal", key: "T", write: true, title: () => "Terminal", cli: () => (kind === "state" ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.terminal ? "--terminal=false" : "--terminal"]])) : ""), enabled: on(["state"], "Select a state"), run: () => lcMark(false) },
      { id: "lc-guard", key: "c", write: true, title: () => "Guard", cli: () => (kind === "transition" ? cliOf(cmd(["machine", "transition", "edit"], [ref], [["--guard", "EXPR"]])) : ""), enabled: on(["transition"], "Select a transition"), run: lcGuard },
      { id: "lc-rename", key: "r", write: true, title: () => "Rename", cli: () => (kind === "state" || kind === "machine" ? cliOf(cmd(["rename"], [ref, "NEW"], [["--kind", kind]])) : ""), enabled: on(["state", "machine"], "Select a state or a machine"), run: lcRename },
      { id: "lc-remove", key: "d", write: true, title: () => "Remove", cli: () => (["state", "transition", "machine"].includes(kind) ? cliOf(cmd(["rm"], [ref], [["--kind", kind], ["--yes"]])) : ""), enabled: on(["state", "transition", "machine"], "Select a state, a transition or a machine"), run: lcRemove },
    ];
  }

  function actions() {
    if (inLc()) {
      const keep = new Set(["undo", "redo", "schema", "problems", "help", "command", "bar"]);
      return [...lcActions(), ...baseActions().filter((a) => keep.has(a.id))];
    }
    return baseActions();
  }

  function baseActions() {
    const t = target();
    const rt = t ? resolve(t) : null;
    const ref = rt ? rt.ref || "" : "";
    const fieldNow = rt && rt.f ? rt.f : null; // what the toggles send depends on it
    const k = t ? t.kind : "";
    const kindCmd = { context: ["context"], object: ["object"], term: ["term"], req: ["req"], field: ["object", "field"] }[k] || [];
    const listP = S.focus === "main" ? S.last : S.focus;
    const newCli = inFields() ? cliOf(cmd(["object", "field", "add"], [(resolve(target("object")) || {}).ref || "", "NAME", "TYPE"]))
      : { contexts: () => cliOf(cmd(["context", "add"], ["NAME"])), objects: () => cliOf(cmd(["object", "add"], [(S.sel.contexts.name || "CTX") + ".NAME"], [["--kind", "KIND"]])), terms: () => cliOf(cmd(["term", "add"], ["NAME"])), reqs: () => cliOf(cmd(["req", "add"], [], [["--title", "TITLE"]])) }[listP]?.() || "";
    return [
      { id: "new", key: "n", write: true, title: () => (inFields() ? "+ Field" : "+ New"), cli: () => newCli, run: newItem },
      { id: "edit", key: "e", write: true, title: () => "Edit", cli: () => (k ? cliOf(cmd([...kindCmd, "edit"], [ref])) : ""), enabled: () => (t ? "" : "Select something to edit"), run: editItem },
      { id: "rename", key: "r", write: true, title: () => "Rename", cli: () => (k && k !== "req" ? cliOf(cmd([...kindCmd, "rename"], [ref, "NEW"])) : ""), enabled: () => (!t ? "Select something to rename" : k === "req" ? "Requirement IDs are fixed" : ""), run: renameItem },
      { id: "delete", key: "d", write: true, title: () => "Delete", cli: () => (k ? cliOf(cmd([...kindCmd, "rm"], [ref], [["--yes"]])) : ""), enabled: () => (t ? "" : "Select something to delete"), run: deleteItem },
      { id: "move", key: "m", write: true, palette: true, title: () => "Move object", cli: () => (k === "object" ? cliOf(cmd(["object", "mv"], [ref, "CONTEXT"])) : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: moveObject },
      { id: "link", key: "L", write: true, palette: true, title: () => "Link requirement", cli: () => cliOf(cmd(["req", "link"], k === "req" ? [ref, "OBJECT"] : k === "object" ? ["REQ-nnn", ref] : ["REQ-nnn", "OBJECT"])), enabled: () => (k === "object" || k === "req" ? "" : "Select an object or a requirement"), run: linkReq },
      { id: "required", key: "space", write: true, palette: true, title: () => "Toggle Req", cli: () => cliOf(cmd(["object", "field", "edit"], [k === "field" ? ref : "FIELD"], [[fieldNow && fieldNow.required ? "--required=false" : "--required"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: toggleRequired },
      { id: "custom", key: ".", write: true, palette: true, title: () => "Toggle Custom", cli: () => (k === "field" ? cliOf(cmd(["object", "field", "edit"], [ref], [[fieldNow && fieldNow.custom ? "--custom=false" : "--custom"]])) : ""), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: toggleCustom },
      { id: "up", key: "K", write: true, palette: true, title: () => "Move field up", cli: () => cliOf(cmd(["object", "field", "mv"], [k === "field" ? ref : "FIELD"], [["--before", "FIELD"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(-1) },
      { id: "down", key: "J", write: true, palette: true, title: () => "Move field down", cli: () => cliOf(cmd(["object", "field", "mv"], [k === "field" ? ref : "FIELD"], [["--after", "FIELD"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(1) },
      { id: "undo", key: "u", write: true, title: () => "Undo", cli: () => (stack.undo.length ? undoLine(stack.undo.at(-1), "undo") : "nothing to undo"), enabled: () => (stack.undo.length ? "" : "Nothing to undo"), run: () => undoRedo(false) },
      { id: "redo", key: "U", write: true, title: () => "Redo", cli: () => (stack.redo.length ? undoLine(stack.redo.at(-1), "redo") : "nothing to redo"), enabled: () => (stack.redo.length ? "" : "Nothing to redo"), run: () => undoRedo(true) },
      { id: "schema", key: "s", palette: true, title: () => "Find schema.org type", cli: () => (k === "object" ? cliOf(cmd(["schema", "suggest"], [ref])) : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: findSchema },
      { id: "filter", key: "/", palette: true, title: () => "Filter the list", cli: () => "", run: () => startFilter() },
      { id: "problems", key: "!", palette: true, title: () => "Problems", cli: () => "domainforge validate", run: openProblems },
      { id: "help", key: "?", palette: true, title: () => "Help: keys", cli: () => "", run: openHelp },
      { id: "command", key: "g l", palette: true, title: () => "Log workspace (command output)", cli: () => "", run: () => ctx.switchTo("command") },
      { id: "bar", key: BAR_KEY, palette: true, title: () => "Focus the command bar", cli: () => "", run: () => ctx.focusBar() },
    ];
  }

  function toolbarActions() {
    return actions().filter((a) => !a.palette || (inFields() && ["required", "custom", "up", "down"].includes(a.id)) || (a.id === "move" && selKind() === "object" && !inFields() && !inLc()));
  }

  // openPalette is the shared palette (palette.js) over Domain's commands
  // and elements.
  function openPalette() {
    const why = blocked();
    const out = [];
    for (const a of actions()) {
      const off = (a.write && why) || (a.enabled && a.enabled());
      out.push({ group: "Commands", text: a.title(), key: a.key, cli: a.cli(), off, run: a.run });
    }
    out.push(...fixEntries(why));
    const d = doc();
    for (const c of d.contexts) {
      out.push({ group: "Contexts", text: c.name, run: () => jumpTo({ p: "contexts", sel: { id: frag(c.meta), name: c.name } }) });
      for (const o of c.objects || []) out.push({ group: "Objects", text: c.name + "." + o.name, run: () => jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } }) });
    }
    for (const t of d.glossary) out.push({ group: "Terms", text: t.name, run: () => jumpTo({ p: "terms", sel: { id: frag(t.meta), name: t.name } }) });
    for (const q of d.requirements) out.push({ group: "Requirements", text: q.id + " " + (q.title || ""), run: () => jumpTo({ p: "reqs", sel: { id: q.id, name: q.id } }) });
    palette({ entries: out, why, toast, busy: () => P.busy() && (P.ignoreOne(), true) });
  }

  // ---- keys -------------------------------------------------------------

  function startFilter() {
    const p = S.focus === "main" ? S.last : S.focus;
    S.focus = p;
    const fl = $("f-" + p);
    fl.hidden = false;
    fl.focus();
    focusStyle();
    chrome(); // the toolbar acts on the filter's list
  }

  function move(d) {
    if (S.focus === "main") {
      if (inFields()) {
        const n = (selObject()?.o.fields || []).length;
        S.fieldRow = Math.min(Math.max(S.fieldRow + d, 0), Math.max(n - 1, 0));
        syncField(false);
        render();
      } else if (inLc()) {
        const n = lcRows(selObject()?.o).length;
        S.lcRow = Math.min(Math.max(S.lcRow + d, 0), Math.max(n - 1, 0));
        syncLc(false);
        render();
      } else {
        $("d-body").scrollBy(0, d > 0 ? 60 : -60);
      }
      return;
    }
    const p = S.focus;
    const n = items(p).length;
    if (!n) return;
    S.cur[p] = Math.min(Math.max(S.cur[p] + d, 0), n - 1);
    S.last = p;
    record();
    render();
  }

  function focusPanel(p) {
    S.focus = p;
    if (p !== "main" && items(p).length) S.last = p;
    record();
    render();
    if (p !== "main") quietFocus($("l-" + p));
    else focusMain();
  }

  // focusMain focuses the main pane: the Fields grid when it shows, else
  // the tab panel.
  function focusMain() {
    const g = (inFields() && $("d-grid")) || (inLc() && $("d-lc"));
    quietFocus(g || $("d-body"));
  }

  // quietFocus moves the focus where the workspace already decided it is
  // (S.focus is set first): the focus handlers that follow the user's own
  // focus changes (a click, Tab) do not run for it.
  let quiet = 0;
  function quietFocus(el, opts) {
    if (!el) return;
    quiet++;
    try {
      el.focus(opts);
    } finally {
      quiet--;
    }
  }

  // focusSelection puts the focus on the element under the cursor: its
  // list, or the Fields grid (after a form's write, after a delete).
  function focusSelection() {
    if (S.focus === "main") focusMain();
    else quietFocus($("l-" + S.focus));
  }

  // action is what a key does in the workspace now (null: not one of its
  // keys, and then nothing prevents its default: Tab, an Escape it has no
  // use for, F-keys, PageUp/Down, Home/End on a button). write marks the
  // verbs that write (refused while blocked, never run by auto-repeat).
  function action(k, el) {
    const onButton = el instanceof HTMLButtonElement;
    const writes = { n: newItem, e: editItem, r: renameItem, d: deleteItem, m: moveObject, L: linkReq, u: () => undoRedo(false), U: () => undoRedo(true) };
    if (inFields()) Object.assign(writes, { " ": toggleRequired, ".": toggleCustom, J: () => moveField(1), K: () => moveField(-1), Enter: editField });
    if (inLc()) {
      // The Lifecycle tab's verbs (the TUI's lifecycleKey): n adds what the
      // row asks for, enter on a state (or an add row) starts a transition
      // (or the add), I/T mark, c edits a guard, r renames, d removes; e
      // has no use here.
      delete writes.e;
      Object.assign(writes, { n: () => lcNew(), I: () => lcMark(true), T: () => lcMark(false), c: lcGuard, r: lcRename, d: lcRemove });
      const row = lcRowNow();
      if (row && row.kind !== "transition" && row.kind !== "machine") writes.Enter = () => lcNew(true);
    }
    if (Object.hasOwn(writes, k)) return { write: true, undo: k === "u" || k === "U", run: writes[k] };
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "Home": return onButton ? null : { run: () => move(-1e9) };
      case "End": return onButton ? null : { run: () => move(1e9) };
      case "1": case "2": case "3": case "4": return { run: () => focusPanel(LISTS[Number(k) - 1]) };
      case "Enter": case "l": case "ArrowRight":
        return S.focus !== "main" && selKind() ? { run: () => focusPanel("main") } : k === "Enter" ? null : { run: () => {} };
      case "Escape":
        if (S.focus !== "main" && !S.filter[S.focus]) return null;
      // falls through
      case "h": case "ArrowLeft":
        return { run: () => {
          if (S.focus === "main") focusPanel(S.last);
          else if (S.filter[S.focus]) { S.filter[S.focus] = ""; restore(); render(); }
        } };
      case "]": case "[":
        return { run: () => {
          const kk = selKind();
          if (!kk) return;
          const n = TABS[kk].length;
          S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (k === "]" ? 1 : n - 1)) % n;
          render();
        } };
      case "/": return { run: () => startFilter() };
      case ":": return { run: () => openPalette() };
      case "?": return { run: () => openHelp() };
      case "!": return { run: () => openProblems() };
      case "s": return { run: () => findSchema() };
    }
    return null;
  }

  // key handles a key in the workspace; true when it acted.
  function key(ev) {
    const a = action(ev.key, ev.target);
    if (!a) return false;
    if (a.write) {
      // A held key repeats: a write (or undo) runs once per press, never
      // per auto-repeat.
      if (ev.repeat) return true;
      const why = blocked();
      if (why) {
        toast(why);
        return true;
      }
    }
    a.run();
    return true;
  }

  // The busy rule (CLAUDE.md, Domain workspace, Busy): while the
  // workspace is busy (its write, the reload after it, any outside reload,
  // a command-bar run), every key and click it would handle, navigation
  // included, is ignored: not queued, so nothing typed or clicked then has
  // any effect afterwards. A status counts them ("Busy — input ignored
  // (N)") and clears when the workspace is idle again.
  // ignore is asked by app.js for every key outside fields and dialogs
  // (the session's ignoreKey): the workspace's keys, a g prefix and its
  // argument are ignored while busy.
  const ignore = (ev, gArg) => P.ignoreKey(ev, gArg, (e) => !!action(e.key, e.target));

  // handled reports a click the workspace would act on: a row, a Fields
  // row, a view tab, a button of the pane.
  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#ws-domain li.row[data-index], #d-body tr[data-field], #d-lc li[data-lc], #d-tabs [role=tab]")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // ---- wiring -------------------------------------------------------------

  // Clicks the workspace would act on are ignored while busy, and so is
  // the press before them (session.js, guard).
  P.guard(wsEl, handledClick);

  // pointerDown is a press in progress; it ends with the pointer up, a
  // cancelled pointer, a lost capture or the window losing focus (a press
  // that never comes up must not hold a render back for ever). A render a
  // filter's blur deferred runs then.
  let pointerDown = false;
  let afterPointer = null;
  document.addEventListener("pointerdown", () => { pointerDown = true; }, true);
  const pointerEnd = () => {
    pointerDown = false;
    if (afterPointer) {
      const f = afterPointer;
      afterPointer = null;
      setTimeout(f, 0);
    }
  };
  for (const t of ["pointerup", "pointercancel", "lostpointercapture"]) document.addEventListener(t, pointerEnd, true);
  window.addEventListener("blur", pointerEnd);

  for (const p of LISTS) {
    const ul = $("l-" + p);
    // Focus restyles only: a mousedown focuses the list before its click,
    // and rebuilding the rows in between would lose the click.
    ul.addEventListener("focus", () => {
      if (quiet || S.focus === p) return;
      const was = S.last;
      S.focus = p;
      if (items(p).length) S.last = p;
      focusStyle();
      if (S.last !== was) renderMain();
      chrome();
    });
    const fl = $("f-" + p);
    fl.addEventListener("input", () => {
      S.filter[p] = fl.value;
      S.cur[p] = 0;
      S.win[p] = 0;
      if (items(p).length) S.last = p;
      record();
      render();
    });
    fl.addEventListener("keydown", (ev) => {
      if (ev.isComposing || ev.keyCode === 229) return; // an IME is composing: its keys are not ours
      if (ev.key === "Escape") {
        S.filter[p] = "";
        fl.value = "";
        restore();
        ul.focus();
        render();
        ev.preventDefault();
        ev.stopPropagation();
      } else if (ev.key === "Enter" || ev.key === "ArrowDown") {
        ul.focus();
        ev.preventDefault();
      }
    });
    // Blur restyles only. A press on another control blurs the filter
    // before its click; rendering then would rebuild or move the rows under
    // the pointer (an empty filter hides) and the click would be lost, so
    // the render waits until the pointer is up and the click has run.
    fl.addEventListener("blur", () => {
      focusStyle();
      if (!pointerDown) return render();
      afterPointer = render;
    });
    $("u-" + p).onclick = () => { S.cur[p] = Math.max(S.win[p] - WIN, 0); S.win[p] = S.cur[p]; S.last = p; record(); render(); };
    $("m-" + p).onclick = () => { S.cur[p] = Math.min(S.win[p] + WIN, items(p).length - 1); S.win[p] = S.cur[p]; S.last = p; record(); render(); };
  }
  $("d-body").addEventListener("focusin", () => {
    if (!quiet && S.focus !== "main" && selKind()) {
      S.focus = "main";
      focusStyle();
      chrome();
    }
  });

  // focusStyle marks the focused panel (and the Fields row's focus)
  // without rebuilding anything.
  function focusStyle() {
    for (const p of LISTS) $("s-" + p).classList.toggle("on", S.focus === p);
    $("d-main").classList.toggle("on", S.focus === "main");
    for (const tr of document.querySelectorAll("#d-body tr.sel")) tr.classList.toggle("on", S.focus === "main");
    for (const li of document.querySelectorAll("#d-lc li.sel")) li.classList.toggle("on", S.focus === "main");
  }
  $("d-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    const kk = selKind();
    const n = TABS[kk].length;
    S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (ev.key === "ArrowRight" ? 1 : n - 1)) % n;
    render();
    $("t-" + S.tab[kk])?.focus();
    ev.preventDefault();
    ev.stopPropagation();
  });

  // reset forgets the workspace's state of the project: another one
  // opened, or none (the session clears the snapshot and the undo stack).
  function reset() {
    S.details.clear();
    S.toast = "";
    for (const p of LISTS) {
      S.sel[p] = {};
      S.cur[p] = 0;
      S.win[p] = 0;
      S.filter[p] = "";
    }
    S.field = { id: "", name: "" };
    S.fieldRow = 0;
    S.fieldWin = 0;
    S.fieldObj = "";
    fieldBy.clear();
    S.lcRow = 0;
    S.lcSel = "";
    S.lcObj = "";
    S.lcWin = 0;
    S.recent = [];
    S.focus = "contexts";
    S.last = "contexts";
  }

  // The hooks the session calls (session.js).
  const view = P.view({
    loaded,
    render,
    chrome,
    reset,
    toast,
    idle() { if (S.toast.startsWith(IGNORED)) toast(""); },
    // A write or reload is about to queue: the live checks in flight are
    // cancelled (it never waits behind one; a cancelled check shows
    // nothing).
    writing() { cancelChecks(); },
  });

  const api = {
    view,
    render,
    newObjectFrom,
    toast,
    // jump selects an object (Schema's Used by): its context, then it.
    jumpObject(c, o) {
      jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } });
    },
    key,
    ignore,
    // locate for the exit test: where a problem would jump, as a ref.
    locate(p) {
      const at = locate(p);
      if (!at) return "";
      return (at.ctx ? at.ctx.name + "." : "") + at.sel.name + (at.field ? "." + at.field.name : "");
    },
    openProblems,
    // fixOf for the exit test: what . would do for a problem now.
    fixOf(p) {
      const fx = fixOf(p);
      return { kind: fx.kind, hint: fx.hint, cli: fx.cli || "", argv: fx.argv || null, text: fx.text || "" };
    },
    // jump goes to a problem's (or a trace source's) element, by the same
    // locate as the problems list; false when it names none Domain shows.
    jump(p) {
      const at = locate(p);
      if (!at) return false;
      jumpTo(at);
      return true;
    },
    get state() {
      const t = target();
      return {
        gen: S.gen, focus: S.focus, last: S.last, kind: selKind(), tab: curTab(), ref: t ? (resolve(t) || {}).ref || "" : "",
        field: S.field.name, writing: S.writing, hold: S.hold, toast: S.toast, undo: stack.undo.length, redo: stack.redo.length, ignored: P.ignored,
        filter: { ...S.filter },
        lc: S.lcSel, lcRow: S.lcRow, lcRows: (() => { const so = selObject(); return so ? lcRows(so.o).map((r) => r.key) : []; })(),
        recent: [...S.recent],
      };
    },
    // The open forms' expression fields (expr.js): settled when each shows
    // the check for what it holds (no pause pending, nothing in flight).
    get exprSettled() { return exprSettled(); },
    get exprStates() { return exprStates(); },
    get anyDialog() { return anyOpen(); },
  };
  return api;
}
