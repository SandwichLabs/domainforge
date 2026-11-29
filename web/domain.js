// The Domain workspace: the TUI's Domain workspace in HTML
// (internal/tui/domain.go and friends). docs/playground.md
// (Domain) has the rules; in short:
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
//
// The workspace is split along its seams: this file (state, selection,
// identity, the lists, the main pane, keys, wiring), domain-fields.js (the
// Fields tab), domain-lifecycle.js (the Lifecycle tab), domain-forms.js
// (the forms) and problems.js (the problems list and quick fixes, which
// every workspace opens with !). They share one host, D, whose functions
// they call late (workspace.js's via); the frame (toast, toolbar, keys,
// busy rule, help, palette) is workspace.js's.
import { h, put, fill, oneLine, clean, cell, $, windowed, pageFrom, matches } from "./dom.js";
import { openForm as openFormRaw, anyOpen, problemText } from "./forms.js";
import { frag, uriFrag, cmd, cliOf, plural, summary, pick, AMBIG, done } from "./session.js";
import { resolveMachine, machineLabel, trKey } from "./lifecycle.js";
import { recheckAll, cancelChecks, settled as exprSettled, states as exprStates } from "./expr.js";
import { createFrame, act, undoActions, navActions, viaCheck } from "./workspace.js";
import { fieldsOf } from "./domain-fields.js";
import { lifecycleOf } from "./domain-lifecycle.js";
import { formsOf, kindLabel, KIND_LABEL } from "./domain-forms.js";
import { problemsOf } from "./problems.js";
import { simpleOf } from "./domain-simple.js";
import { simple } from "./layout.js";
import { sourcesEditor, sourcesBlock, carriesSources } from "./sources.js";
import { importOf, importedTerms } from "./imports.js";

const LISTS = ["contexts", "objects", "terms", "reqs"];
const KIND_OF = { contexts: "context", objects: "object", terms: "term", reqs: "req" };
const TABS = {
  context: ["Overview", "Context map"],
  object: ["Overview", "Fields", "Relations", "Lifecycle", "Trace", "Source"],
  term: ["Definition", "Usage"],
  req: ["Body", "Links"],
};
// Lookups keyed by model data are Maps: a kind or status named
// "__proto__" or "constructor" is just an unknown one (the kinds and their
// labels are domain-forms.js's).
const KIND_GLYPH = new Map([["aggregate", ["◆", "AR"]], ["entity", ["●", "E"]], ["value_object", ["○", "VO"]], ["event", ["↯", "EV"]], ["service", ["⚙", "SVC"]]]);
const STATUS_GLYPH = new Map([["done", "✓"], ["accepted", "~"], ["draft", "·"], ["dropped", "−"]]);
export const glyphOf = (kind) => KIND_GLYPH.get(kind) || ["?", "?"];
const statusGlyph = (st) => STATUS_GLYPH.get(st) || "?";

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

  // D is the host the workspace's modules share (see the top): the state
  // here, their functions and this file's, assigned before any runs.
  const D = { ctx, P, S, bridge, page, TABS, KIND_OF, LISTS, fieldBy: new Map() };
  const fieldBy = D.fieldBy;
  const FL = fieldsOf(D);
  const LT = lifecycleOf(D);
  const FM = formsOf(D);
  const PR = problemsOf(D);
  Object.assign(D, FL, LT, FM, PR);
  // The Simplified layout's drawing of this workspace (domain-simple.js).
  const SM = simpleOf(D);
  D.SM = SM;
  const { syncField, fieldsTable, editField, toggleRequired, toggleCustom, moveField } = FL;
  const { lcRows, lcRowNow, syncLc, lcTarget, lifecycle, lcNew, lcMark, lcGuard, lcEffects, lcRename, lcRemove, lcActions } = LT;
  const { newItem, editItem, renameItem, deleteItem, moveObject, linkReq, findSchema, newObjectFrom } = FM;
  const { problemList, locate, jumpTo, openProblems, fixOf, fixEntries, quickFix } = PR;
  // Sources (sources.js, shared with Rules and Flows): w on what the
  // cursor names (the Fields row, the Lifecycle row, else the selection).
  const SR = sourcesEditor({
    P, openForm, toast: (t) => toast(t), render: () => render(), label: (t) => label(t), gone: (t) => gone(t),
    resolve: (t) => {
      const r = resolve(t);
      if (!r) return null;
      const el = { context: r.c, object: r.o, field: r.f, term: r.t, req: r.q, machine: r.m, transition: r.tr }[t.kind];
      return el ? { ref: r.ref, el } : null;
    },
    afterWrite: () => focusSelection(),
  });
  D.sourcesBlock = sourcesBlock;
  const editSources = () => {
    const t = target();
    if (!t) return toast("Select something to edit its sources");
    return SR.open(t);
  };

  // The workspace frame (workspace.js): toast, toolbar, keys, busy rule,
  // help and palette; Domain's own parts are the hooks.
  const F = createFrame(P, {
    el: wsEl,
    state: S,
    say: ctx.say,
    ids: { toast: "d-toast", busy: "d-busy", toolbar: "d-toolbar", button: "tb-", tab: "t-", body: "d-body" },
    actions,
    action,
    handled: handledClick,
    help: { title: "Domain", rows: () => HELP },
    entries: paletteEntries,
    // Focus on a rebuilt button goes to its successor, or (it is disabled
    // now: a write started) to the element's row.
    focusButton: (b) => quietFocus(b),
    focusFallback: () => focusSelection(),
    // A write without a form re-renders the toolbar: the focus goes to the
    // element's row, never to the page.
    afterRun() {
      if (!anyOpen() && (!document.activeElement || document.activeElement === document.body || !document.activeElement.isConnected)) focusSelection();
    },
  });

  // loaded runs after each snapshot load (session.js): problems by
  // element, the lazy reads' cache, and the cursors put back by identity.
  function loaded() {
    indexProblems();
    PR.loaded();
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

  function selKind() {
    return selected(S.last) ? KIND_OF[S.last] : "";
  }
  function curTab() {
    const k = selKind();
    if (!k) return "";
    return SM.tabName(k);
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
        // The shared resolver (lifecycle.js): Flows resolves the same way.
        const { r, missed: m } = resolveMachine(P, t);
        if (m) missed = m;
        return r;
      }
    }
    return null;
  }

  function label(t) {
    if (!t) return "";
    if (t.kind === "object") return "object " + t.ctxName + "." + t.name;
    if (t.kind === "field") return "field " + t.ctxName + "." + t.objName + "." + t.name;
    if (t.kind === "req") return "requirement " + t.name;
    if (t.mach) return machineLabel(t);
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

  // Every write goes through the session's write and its blocked() (busy,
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

  // detail returns a cached lazy read for this snapshot, or starts it (the
  // session's lazyRead: a newer read cancels the one in flight) and returns
  // null. A reply of an older snapshot renders too, which asks again for
  // the current one; a superseded reply that was not cancelled still
  // installs under its own key.
  function detail(argv) {
    const key = argv.join("\u0000");
    const have = S.details.get(key);
    if (have && have.gen === S.gen) return have;
    P.lazyRead({ holder: S, slot: "reading", cache: S.details, key, argv, settled: (o) => { if (o === "installed" || o === "stale") renderMain(); } });
    return null;
  }

  // ---- rendering ------------------------------------------------------

  // toast is the frame's (oneLine: its text interpolates model strings).
  function toast(text) {
    return F.toast(text);
  }

  // The imported terms of a disk project's imports (imports.js): read
  // once per snapshot while Domain renders, shown below the local terms,
  // read-only (no row, no verb).
  const IT = importedTerms(P, page);

  function render() {
    if (!$("ws-domain")) return;
    SM.sync();
    for (const p of LISTS) renderList(p);
    IT.want();
    const xt = $("x-terms");
    if (xt) {
      const rows = IT.body(S.filter.terms, matches);
      fill(xt, ...rows);
      xt.hidden = !rows.length;
    }
    renderMain();
    chrome();
  }

  // chrome updates what depends on busy and lock: the toolbar and footer.
  function chrome() {
    F.chrome();
  }

  function renderList(p) {
    const ul = $("l-" + p);
    const xs = items(p);
    const n = xs.length;
    const cur = S.cur[p];
    // The window and its "earlier"/"more" buttons (dom.js's windowed): a
    // click on one moves the cursor a page.
    const { start, rows } = windowed({
      n, cur, win: S.win[p], up: $("u-" + p), down: $("m-" + p),
      draw: (i) => row(p, xs[i], i, i === cur && S.sel[p].name !== undefined),
      onPage: (d) => { S.cur[p] = pageFrom(d, S.win[p], items(p).length); S.win[p] = S.cur[p]; S.last = p; record(); render(); },
    });
    S.win[p] = start;
    const head = $("n-" + p);
    const total = p === "objects" ? (selected("contexts")?.objects || []).length : p === "contexts" ? doc().contexts.length : p === "terms" ? doc().glossary.length : doc().requirements.length;
    head.textContent = S.filter[p] ? n + " of " + total : String(total) + (p === "terms" ? " terms" : "");
    if (p === "objects") {
      const c = selected("contexts");
      $("h-objects").textContent = "2 · Objects" + (c ? " · " + oneLine(c.name, 40) : "");
    }
    $("s-" + p).classList.toggle("on", S.focus === p);
    if (n === 0) rows.push(h("li", { class: "empty", role: "presentation" }, emptyText(p)));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", n ? "o-" + p + "-" + cur : "");
    if (S.focus === p && n) ul.querySelector("#o-" + p + "-" + cur)?.scrollIntoView({ block: "nearest" });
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
          h("span", { class: "dim code" }, code),
          // Simplified's second line (hidden in Advanced).
          h("span", { class: "row-meta", "aria-hidden": "true" }, kindLabel(x.kind) + " · " + plural((x.fields || []).length, "field") + ((x.machines || []).length ? " · lifecycle" : "")));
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
        put(li, h("span", { class: "dim" }, oneLine(x.id)), x.external_id ? cell(x.external_id, "dim ext", 40) : null, cell(x.title || "", "grow"),
          h("span", { class: "status " + st, title: st }, statusGlyph(st)));
        li.setAttribute("aria-label", oneLine(x.id) + (x.external_id ? " (" + oneLine(x.external_id) + ")" : "") + " " + oneLine(x.title || "") + ", " + oneLine(st));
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
    SM.clicked(p); // Simplified: a context opens its objects, else the detail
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
  const tabButton = (i) => F.tabButton(i);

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
      title.textContent = page.nameOf ? page.nameOf(page.project) : page.project;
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
    const names = SM.tabNames(k);
    const t = Math.max(names.indexOf(SM.tabName(k)), 0);
    fill(tabs, names.map((name, i) => {
      const b = tabButton(i);
      b.textContent = name;
      b.setAttribute("aria-selected", i === t ? "true" : "false");
      b.setAttribute("tabindex", i === t ? "0" : "-1");
      b.className = i === t ? "on" : "";
      b.onclick = () => {
        SM.setTab(k, name);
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


  function tabBody(k, tab, x) {
    const sb = SM.body(k, tab, x); // Simplified's Fields cards, Rules, Sources
    if (sb) return sb;
    const d = doc();
    if (k === "context") {
      if (tab === "Overview") {
        const byKind = new Map();
        for (const o of x.objects || []) byKind.set(kindLabel(o.kind), (byKind.get(kindLabel(o.kind)) || 0) + 1);
        return [para("Description", x.description),
          para("Objects", [...byKind].map(([kk, n]) => n + " " + kk.toLowerCase()).join(", ") || "none"),
          para("Flows", String((x.flows || []).length)),
          sourcesBlock(x),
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
          x.shard ? para("Shard", "glossary/" + x.shard + ".yaml") : null,
          (u.forbidden_uses || []).length ? h("p", { class: "flag strong" }, "⚠ A forbidden synonym is in use: see Usage.") : null,
          sourcesBlock(x)];
      }
      return [h("h3", {}, "Used by"), list(u.used_by || [], "Not used by any object or field."),
        h("h3", {}, "Forbidden synonyms in use"), list((u.forbidden_uses || []).map((f) => typeof f === "string" ? f : JSON.stringify(f)), "None.")];
    }
    if (k === "req") {
      if (tab === "Body") {
        return [para("Title", x.title), x.external_id ? para("External ID", x.external_id) : null, para("Status", x.status || "draft"),
          x.shard ? para("Shard", "requirements/" + x.shard + ".yaml") : null, para("Body", x.body),
          h("h3", {}, "Acceptance criteria"), list(x.acceptance || [], "None."), sourcesBlock(x)];
      }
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
            const imp = q ? "" : importOf(d, id);
            return id + (q ? " " + (q.title || "") : imp ? " (⇲ imported from " + imp + ", read-only)" : " (missing)");
          }).join("\n")),
          para("Contents", plural((x.fields || []).length, "field") + ", " + plural((x.machines || []).length, "machine") + ", " + plural((x.rules || []).length, "rule")),
          sourcesBlock(x),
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




  const HELP = [
    ["1 2 3 4", "focus Contexts, Objects, Language, Requirements"], ["j k ↑ ↓", "move"], ["< >", "first, last"], ["enter l", "drill into the details"], ["esc h", "back to the list; esc clears a filter"],
    ["[ ]", "previous, next tab"], ["n", "new (in Fields: a field)"], ["e", "edit"], ["r", "rename (references follow)"], ["d", "delete (asks first)"],
    ["m", "move an object to another context"], ["L", "link an object and a requirement"], ["w", "sources: the citations, links and code locations of what the cursor names (add, edit, remove, clear)"], ["space", "Fields: toggle Req"], [".", "Fields: toggle Custom (deliberately unmapped); in the problems list: the quick fix"], ["J K", "Fields: move the field down, up"],
    ["Lifecycle: n", "add a state, a transition or a lifecycle (the row says which)"], ["Lifecycle: enter", "on a state: a transition from it"],
    ["Lifecycle: I T", "mark the state initial, terminal"], ["Lifecycle: c", "edit the transition's guard"], ["Lifecycle: e", "edit the transition's effects (the fields it sets)"], ["Lifecycle: r d", "rename a state or machine; remove a state, transition or machine"],
    ["s", "find a schema.org type (the Schema workspace)"], ["f", "the object's lifecycle in Flows (on the Lifecycle row's state or transition)"], ["u U", "undo, redo"], ["/", "filter the focused list"], [":", "command palette"], ["!", "problems"], [";", "focus the command bar"], ["g p  g d  g s  g f  g o  g l", "Projects, Domain, Schema, Flows, Generate, Log"], ["esc", "back to Schema, Flows or Generate, when it sent you here"], ["?", "this help"],
  ];


  function actions() {
    if (inLc()) {
      const keep = new Set(["sources", "undo", "redo", "schema", "problems", "help", "command", "bar"]);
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
    const newCli = inFields() ? cliOf(cmd(["object", "field", "add"], [(resolve(target("object")) || {}).ref || "CTX.OBJECT", "NAME", "TYPE"]))
      : { contexts: () => cliOf(cmd(["context", "add"], ["NAME"])), objects: () => cliOf(cmd(["object", "add"], [(S.sel.contexts.name || "CTX") + ".NAME"], [["--kind", "KIND"]])), terms: () => cliOf(cmd(["term", "add"], ["NAME"])), reqs: () => cliOf(cmd(["req", "add"], [], [["--title", "TITLE"]])) }[listP]?.() || "";
    return [
      act({ id: "new", key: "n", write: true, toolbar: true, title: () => (inFields() ? "+ Field" : "+ New"), cli: () => newCli, run: newItem }),
      act({ id: "edit", key: "e", write: true, toolbar: true, title: () => "Edit", cli: () => (k ? cliOf(cmd([...kindCmd, "edit"], [ref])) : ""), enabled: () => (t ? "" : "Select something to edit"), run: editItem }),
      act({ id: "rename", key: "r", write: true, toolbar: true, title: () => "Rename", cli: () => (k && k !== "req" ? cliOf(cmd([...kindCmd, "rename"], [ref, "NEW"])) : ""), enabled: () => (!t ? "Select something to rename" : k === "req" ? "Requirement IDs are fixed" : ""), run: renameItem }),
      act({ id: "delete", key: "d", write: true, toolbar: true, title: () => "Delete", cli: () => (k ? cliOf(cmd([...kindCmd, "rm"], [ref], [["--yes"]])) : ""), enabled: () => (t ? "" : "Select something to delete"), run: deleteItem }),
      act({ id: "move", key: "m", write: true, toolbar: () => selKind() === "object" && !inFields() && !inLc(), title: () => "Move object", cli: () => (k === "object" ? cliOf(cmd(["object", "mv"], [ref, "CONTEXT"])) : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: moveObject }),
      act({ id: "link", key: "L", write: true, title: () => "Link requirement", cli: () => cliOf(cmd(["req", "link"], k === "req" ? [ref, "OBJECT"] : k === "object" ? ["REQ-nnn", ref] : ["REQ-nnn", "OBJECT"])), enabled: () => (k === "object" || k === "req" ? "" : "Select an object or a requirement"), run: linkReq }),
      act({ id: "sources", key: "w", write: true, title: () => "Sources", cli: () => SR.cli(t), enabled: () => (t && carriesSources(t.kind) ? "" : t && t.kind === "state" ? "A state carries no sources" : "Select something that carries sources"), run: editSources }),
      act({ id: "required", key: "space", write: true, toolbar: () => inFields(), title: () => "Toggle Req", cli: () => cliOf(cmd(["object", "field", "edit"], [k === "field" ? ref : "FIELD"], [[fieldNow && fieldNow.required ? "--required=false" : "--required"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: toggleRequired }),
      act({ id: "custom", key: ".", write: true, toolbar: () => inFields(), title: () => "Toggle Custom", cli: () => (k === "field" ? cliOf(cmd(["object", "field", "edit"], [ref], [[fieldNow && fieldNow.custom ? "--custom=false" : "--custom"]])) : ""), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: toggleCustom }),
      act({ id: "up", key: "K", write: true, toolbar: () => inFields(), title: () => "Move field up", cli: () => cliOf(cmd(["object", "field", "reorder"], [k === "field" ? ref : "FIELD"], [["--before", "FIELD"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(-1) }),
      act({ id: "down", key: "J", write: true, toolbar: () => inFields(), title: () => "Move field down", cli: () => cliOf(cmd(["object", "field", "reorder"], [k === "field" ? ref : "FIELD"], [["--after", "FIELD"]])), enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(1) }),
      ...undoActions(P),
      act({ id: "schema", key: "s", title: () => "Find schema.org type", cli: () => (k === "object" ? cliOf(cmd(["schema", "suggest"], [ref])) : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: findSchema }),
      act({ id: "filter", key: "/", title: () => "Filter the list", cli: () => "", run: () => startFilter() }),
      ...navActions(ctx, { help: openHelp, domain: false }),
    ];
  }

  // paletteEntries are the palette's quick fixes and the elements, after
  // the commands.
  function paletteEntries(why) {
    const out = [...fixEntries(why)];
    const d = doc();
    for (const c of d.contexts) {
      out.push({ group: "Contexts", text: c.name, run: () => jumpTo({ p: "contexts", sel: { id: frag(c.meta), name: c.name } }) });
      for (const o of c.objects || []) out.push({ group: "Objects", text: c.name + "." + o.name, run: () => jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } }) });
    }
    for (const t of d.glossary) out.push({ group: "Terms", text: t.name, run: () => jumpTo({ p: "terms", sel: { id: frag(t.meta), name: t.name } }) });
    for (const q of d.requirements) out.push({ group: "Requirements", text: q.id + " " + (q.title || ""), run: () => jumpTo({ p: "reqs", sel: { id: q.id, name: q.id } }) });
    return out;
  }

  const openHelp = () => F.openHelp();
  const openPalette = () => F.openPalette();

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
    const writes = { n: newItem, e: editItem, r: renameItem, d: deleteItem, m: moveObject, L: linkReq, w: editSources, u: () => undoRedo(false), U: () => undoRedo(true) };
    if (inFields()) Object.assign(writes, { " ": toggleRequired, ".": toggleCustom, J: () => moveField(1), K: () => moveField(-1), Enter: simple() ? SM.fieldSheet : editField });
    if (inLc()) {
      // The Lifecycle tab's verbs (the TUI's lifecycleTabKey): n adds what the
      // row asks for, enter on a state (or an add row) starts a transition
      // (or the add), I/T mark, c edits a guard, e its effects, r renames,
      // d removes.
      Object.assign(writes, { n: () => lcNew(), I: () => lcMark(true), T: () => lcMark(false), c: lcGuard, e: lcEffects, r: lcRename, d: lcRemove });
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
          if (simple()) SM.cycle(kk, k === "]" ? 1 : -1);
          else {
            const n = TABS[kk].length;
            S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (k === "]" ? 1 : n - 1)) % n;
          }
          render();
        } };
      case "/": return { run: () => startFilter() };
      case ":": return { run: () => openPalette() };
      case "?": return { run: () => openHelp() };
      case "!": return { run: () => openProblems() };
      case "s": return { run: () => findSchema() };
      case "f": return { run: () => openFlowsFor() };
    }
    return null;
  }

  // openFlowsFor is f: the selected object's machine in Flows (on the
  // Lifecycle tab, the row's state or transition), esc there coming back;
  // an object without a machine opens its Lifecycle tab, where n adds one.
  function openFlowsFor() {
    const so = selObject();
    if (!so || selKind() !== "object") return toast("Select an object: f opens its lifecycle in Flows");
    const ms = so.o.machines || [];
    if (!ms.length) {
      S.tab.object = TABS.object.indexOf("Lifecycle");
      S.focus = "main";
      render();
      focusMain();
      return toast("No lifecycle yet: n adds one here, then f shows it in Flows");
    }
    let key = "m:" + ms[0].name;
    const r = inLc() ? lcRowNow() : null;
    if (r && r.m) {
      key = "m:" + r.m.name;
      if (r.kind === "state") key = "s:" + r.m.name + "/" + r.s.name;
      if (r.kind === "transition") key = "t:" + r.m.name + "/" + trKey(r.tr);
    }
    if (!ctx.openFlows(so.c, so.o, key)) toast("Its lifecycle is not in the snapshot yet: try again");
    return null;
  }

  // key and ignore are the frame's (workspace.js): writes refused while
  // blocked and never run by auto-repeat; the busy rule (docs/playground.md,
  // Domain, Busy and targets): while the workspace is busy (its write, the
  // reload after it, any outside reload, a command-bar run), every key and
  // click it would handle, navigation included, is ignored: not queued, so
  // nothing typed or clicked then has any effect afterwards. A status
  // counts them ("Busy — input ignored (N)") and clears when the workspace
  // is idle again.
  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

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
  // the press before them (the frame's guard, session.js).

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
    if (simple()) SM.cycle(kk, ev.key === "ArrowRight" ? 1 : -1);
    else {
      const n = TABS[kk].length;
      S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (ev.key === "ArrowRight" ? 1 : n - 1)) % n;
    }
    render();
    $("t-" + Math.max(SM.tabNames(kk).indexOf(SM.tabName(kk)), 0))?.focus();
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
    idle: () => F.idle(),
    // A write or reload is about to queue: the live checks in flight are
    // cancelled (it never waits behind one; a cancelled check shows
    // nothing).
    writing() { cancelChecks(); },
  });

  // This file's functions for the modules (D, above).
  Object.assign(D, {
    doc, items, selected, selObject, objKey, shared, selKind, curTab, inFields, inLc, target, resolve, label, gone,
    blocked, write, edit, toast, render, renderMain, restore, record, worst, problemsFor, openForm,
    focusMain, quietFocus, focusSelection, focusPanel, findSchema, newItem, editSources, sourcesBlock,
    importedCount: () => IT.count(),
  });
  // Every name the modules call late (via) is one of D's functions now.
  viaCheck("domain", D);

  const api = {
    view,
    render,
    focusSelection,
    newObjectFrom,
    toast,
    // jump selects an object (Schema's Used by): its context, then it.
    // openLifecycle shows an object's Lifecycle tab on a row (Flows' o):
    // m:machine, s:machine/State or t:machine/From:Event:To.
    openLifecycle(c, o, key) {
      jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } });
      S.tab.object = TABS.object.indexOf("Lifecycle");
      S.lcObj = objKey(c, o);
      S.lcSel = key;
      LT.syncLc(true);
      S.focus = "main";
      render();
      focusMain();
    },
    jumpObject(c, o) {
      jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } });
    },
    // openObject shows an object's Overview (Rules' o on a rule: Domain
    // has no Rules tab here).
    openObject(c, o) {
      jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } });
      S.tab.object = 0;
      render();
    },
    // openField shows an object's field in the Fields tab (Rules' o on a
    // field's constraints).
    openField(c, o, f) {
      jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name }, field: { id: frag(f.meta), name: f.name } });
    },
    // quickFix applies a problem's fix (Rules' . on [3]): the problems
    // list's, from whichever workspace is shown.
    quickFix: (p) => quickFix(p),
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
        // The Language panel's imported terms (imports.js): the reads
        // asked, the one in flight, and what is installed for which
        // snapshot (the tests' view).
        imported: { reads: IT.state.reads, reading: !!IT.state.read, gen: IT.state.have ? IT.state.have.gen : -1, error: IT.state.have ? IT.state.have.error : "", count: IT.count() },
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
