// The Flows workspace (g f): the TUI's Flows workspace
// (internal/tui/flows*.go) on the shared session and the workspace frame.
// docs/playground.md (Flows) has the rules; in short:
//
//   - Panels: [1] every machine, [2] the machine's states and transitions,
//     [3] the flows of its context (with the selected element's problems
//     under them). The main pane: Diagram, Table, Swimlane, Simulate,
//     Analysis, Source (flows-view.js draws them; flows-sim.js is the
//     simulator).
//   - Everything comes from the snapshot; only the diagram's layout (the
//     bridge's diagram: internal/diagram, the TUI's), Analysis, Source and
//     the simulator read, latest-wins, never busy.
//   - What a verb acts on is target(): one resolver for the verbs, the
//     toolbar, the palette, the strip and o. Machine verbs are the shared
//     lifecycle editor's (lifecycle.js); flow verbs one core op each. Every
//     write through the session's write and its blocked(); every target
//     captured by identity and re-resolved when the action fires.
import { h, put, fill, oneLine, cell, $, windowed, pageFrom } from "./dom.js";
import { openForm as openFormRaw, confirm, anyOpen, problemText } from "./forms.js";
import { frag, uriFrag, cmd, cliOf, plural, summary, pick, AMBIG, done, envOf, cancelled } from "./session.js";
import { lifecycleEditor, resolveMachine, machineLabel, removalLines, trKey, effectsCells, effectsOf, effectsLine } from "./lifecycle.js";
import { picker } from "./picker.js";
import { cancelChecks } from "./expr.js";
import { createFrame, act, undoActions, navActions } from "./workspace.js";
import { viewsOf } from "./flows-view.js";
import { simOf } from "./flows-sim.js";
import { runOf } from "./flows-run.js";
import { sourcesEditor } from "./sources.js";
import { flowsSimpleOf, simple } from "./flows-simple.js";

export const TABS = ["Diagram", "Table", "Swimlane", "Simulate", "Analysis", "Source"];
const NONE = "(none)";
// SPACED: text with white space at either end as Go's unicode.IsSpace has
// it (JS's \s, which adds U+FEFF, plus U+0085).
const SPACED = /^[\s\u0085]|[\s\u0085]$/u;

export function createFlows(ctx, P) {
  const { bridge, page } = ctx;
  const wsEl = $("ws-flows");
  const W = {
    focus: "machines", // machines, states, flows or main
    last: "machines", // the panel last focused (what the main pane's Swimlane or machine came from)
    mSel: { id: "", name: "" }, // [1]'s machine: fragment and Ctx.Obj#name
    mCur: 0,
    mWin: 0,
    sKey: "", // [2]'s row: s:State, +s, t:From:Event:To, +t
    sCur: 0,
    sWin: 0,
    fSel: { id: "", name: "" }, // [3]'s flow: fragment and Ctx.Name ("+f" the add row)
    fCur: 0,
    fWin: 0,
    tab: 0,
    onTr: false, // the main pane highlights [2]'s transition (entered from a transition row)
    stepKey: "", // the Swimlane's row: s:Command, f:Command\0when, +s
    stepCur: 0,
    stepWin: 0,
    tblWin: 0,
    dWin: 0, // the Diagram's first row drawn
    machKey: "", // the machine the cursors were set for (a new one starts at its initial state)
    recent: [], // events picked this session, latest first (the shared editor's)
    probs: new Map(), // fragment -> validate's problems
    // Reads: per snapshot, latest-wins.
    diag: new Map(), // machine JSON -> {gen, layout | error}
    diagRead: null, // {json, id}
    an: new Map(), // machine ref -> {gen, data, problems, error}
    anRead: null, // {key, id}
    src: new Map(), // object ref -> {gen, data, error}
    srcRead: null,
    anRow: 0,
    reads: 0,
    toast: "",
  };
  const visible = () => page.workspace === "flows";
  const holding = () => P.S.writing || P.S.hold > 0 || P.S.chain > 0 || P.loading || page.switching > 0;
  const doc = () => P.doc();
  const openForm = (o) => openFormRaw({ onDone: () => focusPanel(W.focus, true), ...o });

  const F = createFrame(P, {
    el: wsEl,
    state: W,
    say: ctx.say,
    ids: { toast: "f-toast", busy: "f-busy", toolbar: "f-toolbar", button: "fb-", tab: "f-tab-", body: "f-body" },
    visible,
    actions,
    action,
    handled: handledClick,
    help: { title: "Flows", rows: () => HELP },
    entries: paletteEntries,
    focusButton: (b) => b.focus(),
    focusFallback: () => focusPanel(W.focus, true),
    // A simulation key waits while a step is in flight (no queue).
    // So does a run of the whole flow while one is in flight.
    wait: (ev, a) => (a.sim && SIM.busy() ? "The simulation is running… (the key was ignored)" : a.flowRun && RUN.busy() ? "The flow is running… (the key was ignored)" : ""),
    decorate() {
      $("s-fmachines").classList.toggle("on", W.focus === "machines");
      $("s-fstates").classList.toggle("on", W.focus === "states");
      $("s-fflows").classList.toggle("on", W.focus === "flows");
      $("f-main").classList.toggle("on", W.focus === "main");
    },
  });
  const toast = (t) => F.toast(t);

  // ---- the snapshot's elements ---------------------------------------------

  // machines lists every machine, by context and object in directory order.
  function machines() {
    const out = [];
    for (const c of doc().contexts) for (const o of c.objects || []) for (const m of o.machines || []) out.push({ c, o, m, ref: c.name + "." + o.name + "#" + m.name });
    return out;
  }
  const machine = () => machines()[W.mCur] || null;

  // keyer makes row keys unique: a second row with one key (a hand-written
  // duplicate) gets #2, a third #3, so the cursor moves past it; what such
  // a row names stays ambiguous (resolve refuses it).
  function keyer() {
    const seen = new Map();
    return (key) => {
      const n = (seen.get(key) || 0) + 1;
      seen.set(key, n);
      return n === 1 ? key : key + "#" + n;
    };
  }

  // stateRows are [2]'s rows: the machine's states, an add row, its
  // transitions, an add row (Domain's Lifecycle tab without the machine row).
  function stateRows(e = machine()) {
    if (!e) return [];
    const out = [];
    for (const s of e.m.states || []) out.push({ kind: "state", key: "s:" + s.name, s });
    out.push({ kind: "+s", key: "+s" });
    const tk = keyer();
    for (const t of e.m.transitions || []) out.push({ kind: "transition", key: tk("t:" + trKey(t)), tr: t });
    out.push({ kind: "+t", key: "+t" });
    return out;
  }
  const stateRow = () => stateRows()[W.sCur] || null;
  const focusedState = () => {
    const r = stateRow();
    return r && r.kind === "state" ? r.s : null;
  };
  const focusedTr = () => {
    const r = stateRow();
    return r && r.kind === "transition" ? r.tr : null;
  };

  // flows are [3]'s: the machine's context's flows first, then the other
  // contexts' (the TUI lists only the context's, so a flow of a context
  // without a machine could not be reached); then the add row.
  function flows() {
    const e = machine();
    const own = [];
    const other = [];
    for (const c of doc().contexts) for (const f of c.flows || []) (e && c === e.c ? own : other).push({ c, f, ref: c.name + "." + f.name });
    return [...own, ...other];
  }
  const flowRows = () => [...flows(), { add: true }];
  const flow = () => {
    const r = flowRows()[W.fCur];
    return r && !r.add ? r : null;
  };

  // stepRows are the Swimlane's rows: each step, its failures under it,
  // then the add row. A failure's key is its step's command and its when
  // text (a failure has no ID).
  function stepRows(fe = flow()) {
    if (!fe) return [];
    const out = [];
    const k = keyer();
    for (const s of fe.f.steps || []) {
      out.push({ kind: "step", key: k("s:" + s.command), s });
      (s.failures || []).forEach((fl, i) => out.push({ kind: "failure", key: k("f:" + s.command + "\u0000" + fl.when), s, fl, i }));
    }
    out.push({ kind: "+step", key: "+s" });
    return out;
  }
  const stepRow = () => stepRows()[W.stepCur] || null;

  const shows = () => TABS[W.tab];
  const inDiagram = () => W.focus === "main" && (shows() === "Diagram" || shows() === "Table");
  const inLane = () => W.focus === "main" && shows() === "Swimlane";
  const inSim = () => W.focus === "main" && shows() === "Simulate";

  // ---- anchoring -------------------------------------------------------------

  // anchor keeps every cursor on its element by identity across reloads
  // (fragment, then name); a list that lost it keeps the cursor's index.
  function anchor() {
    const ms = machines();
    let i = ms.length ? pick(ms, W.mSel, (x) => frag(x.m.meta), (x) => x.ref, true) : -1;
    if (i < 0) i = Math.min(Math.max(W.mCur, 0), Math.max(ms.length - 1, 0));
    W.mCur = i;
    const e = ms[i] || null;
    W.mSel = e ? { id: frag(e.m.meta), name: e.ref } : { id: "", name: "" };
    const mk = e ? W.mSel.id || e.ref : "";
    if (mk !== W.machKey) machineChanged(e, mk);
    const rows = stateRows(e);
    const j = rows.findIndex((r) => r.key === W.sKey);
    W.sCur = j >= 0 ? j : Math.min(Math.max(W.sCur, 0), Math.max(rows.length - 1, 0));
    W.sKey = rows[W.sCur] ? rows[W.sCur].key : "";
    const fr = flowRows();
    let k = W.fSel.name === "+f" ? fr.length - 1 : pick(fr.slice(0, -1), W.fSel, (x) => frag(x.f.meta), (x) => x.ref, true);
    if (k < 0) k = Math.min(Math.max(W.fCur, 0), fr.length - 1);
    W.fCur = k;
    const fe = fr[k];
    // The add row is anchored only when there were flows to choose from
    // (a list with none would keep it once they arrive).
    W.fSel = fe.add ? { id: "", name: fr.length > 1 ? "+f" : "" } : { id: frag(fe.f.meta), name: fe.ref };
    const sr = stepRows();
    const l = sr.findIndex((r) => r.key === W.stepKey);
    W.stepCur = l >= 0 ? l : Math.min(Math.max(W.stepCur, 0), Math.max(sr.length - 1, 0));
    W.stepKey = sr[W.stepCur] && sr.length > 1 ? sr[W.stepCur].key : "";
  }

  // machineChanged: another machine starts at its initial state.
  function machineChanged(e, mk) {
    W.machKey = mk;
    W.onTr = false;
    W.sWin = 0;
    W.tblWin = 0;
    W.dWin = 0;
    W.anRow = 0;
    const init = e ? (e.m.states || []).find((s) => s.initial) || (e.m.states || [])[0] : null;
    W.sKey = init ? "s:" + init.name : "";
    W.sCur = 0;
  }

  function indexProblems() {
    W.probs = new Map();
    for (const p of (P.S.snap && P.S.snap.problems) || []) {
      const f = uriFrag(p.uri);
      if (!f) continue;
      if (!W.probs.has(f)) W.probs.set(f, []);
      W.probs.get(f).push(p);
    }
  }
  const problemsOf = (meta) => (frag(meta) && W.probs.get(frag(meta))) || [];
  function worst(meta) {
    const ps = problemsOf(meta);
    if (ps.some((p) => p.severity === "error")) return "error";
    return ps.some((p) => p.severity === "warning") ? "warning" : "";
  }

  // ---- targets: what an action acts on ---------------------------------------

  const cap = (x, name) => ({ id: frag(x.meta), name, shared: P.shared(frag(x.meta)) });
  const machCap = (e) => ({ kind: "machine", obj: P.objectOf(e.c, e.o), mach: cap(e.m, e.m.name) });
  const flowCap = (fe) => ({ kind: "flow", ...cap(fe.f, fe.f.name), ctxName: fe.c.name, ctxId: frag(fe.c.meta) });

  // target is the element the verbs act on now (the TUI's fwList): the
  // focused panel's row; the main pane's Diagram and Table: the state under
  // the cursor, or the transition it was entered on; the Swimlane: its row.
  function target() {
    const e = machine();
    const st = (s) => ({ ...machCap(e), kind: "state", el: cap(s, s.name), row: "state" });
    const tr = (t) => ({ ...machCap(e), kind: "transition", el: cap(t, trKey(t)), row: "transition" });
    const laneT = () => {
      const fe = flow();
      const r = stepRow();
      if (!fe || !r) return null;
      const ft = flowCap(fe);
      if (r.kind === "+step") return { kind: "+step", flow: ft, row: "+step" };
      const sc = { kind: "step", flow: ft, el: cap(r.s, r.s.command), row: r.kind };
      // The snapshot's stamp as shown: a failure named by its number
      // (byNumber, below) is written only while the project is as shown.
      if (r.kind === "failure") return { kind: "failure", flow: ft, step: sc.el, when: r.fl.when, i: r.i, row: "failure", shown: (P.S.snap && P.S.snap.stamp) || "" };
      return sc;
    };
    switch (W.focus === "main" ? mainList() : W.focus) {
      case "machines": return e ? { ...machCap(e), row: "machine" } : null;
      case "states": {
        if (!e) return null;
        const r = stateRow();
        if (!r) return null;
        if (r.kind === "state") return st(r.s);
        if (r.kind === "transition") return tr(r.tr);
        return { ...machCap(e), row: r.kind };
      }
      case "flows": {
        const fe = flow();
        if (fe) return { ...flowCap(fe), row: "flow" };
        return { kind: "+f", row: "+f", ctx: e ? { id: frag(e.c.meta), name: e.c.name } : null };
      }
      case "lane": return laneT();
      case "diagram": {
        if (!e) return null;
        if (W.onTr && focusedTr()) return tr(focusedTr());
        const s = focusedState();
        return s ? st(s) : { ...machCap(e), row: "machine" };
      }
    }
    return e ? { ...machCap(e), row: "machine" } : null;
  }
  // mainList is what the main pane's verbs act on: the Swimlane's rows, the
  // diagram's state (or transition), else the machine.
  function mainList() {
    if (shows() === "Swimlane") return "lane";
    if (shows() === "Diagram" || shows() === "Table") return "diagram";
    return "machines";
  }

  // resolve finds a capture in the snapshot of the moment (null: gone or
  // ambiguous; missed says which).
  let missed = "";
  function resolve(t) {
    missed = "";
    if (!t) return null;
    if (t.kind === "machine" || t.kind === "state" || t.kind === "transition") {
      const { r, missed: m } = resolveMachine(P, t);
      missed = m;
      return r;
    }
    const flowOf = (ft) => {
      const all = [];
      for (const c of doc().contexts) for (const f of c.flows || []) all.push({ c, f, ref: c.name + "." + f.name });
      const i = pick(all, { id: ft.id, name: ft.ctxName + "." + ft.name, shared: ft.shared }, (x) => frag(x.f.meta), (x) => x.ref);
      if (i === AMBIG) missed = "ambiguous";
      return i >= 0 ? all[i] : null;
    };
    if (t.kind === "flow") return flowOf(t);
    if (t.kind !== "step" && t.kind !== "failure") return null; // an add row
    const fe = flowOf(t.flow);
    if (!fe) return null;
    const steps = fe.f.steps || [];
    const sc = t.kind === "step" ? t.el : t.step;
    const i = pick(steps, sc, (x) => frag(x.meta), (x) => x.command);
    if (i === AMBIG) missed = "ambiguous";
    if (i < 0) return null;
    const s = steps[i];
    // Two steps with one command: the CLI's reference cannot tell them.
    if (steps.filter((x) => x.command === s.command).length > 1) {
      missed = "ambiguous";
      return null;
    }
    const base = { ...fe, s, flowRef: fe.ref, ref: fe.ref + "/" + s.command };
    if (t.kind === "step") return base;
    // A failure: its when text, exactly once, with no white space around
    // it as Go sees it (unicode.IsSpace: U+0085 too; JS's trim keeps it),
    // so core's lookup (exact, then trimmed, then a number as an index)
    // provably lands on this failure.
    // A when that names no failure alone (another has it,
    // flow.duplicate_failure) or is all digits: the failure is named by its
    // number (core's lookup), still
    // at that number with that when, and written only while the project
    // is as it was shown (guard: the stamp it was captured with).
    const hits = (s.failures || []).filter((x) => x.when === t.when);
    if (!t.when || SPACED.test(t.when)) return null; // core would read it trimmed: refused (flow.failure_space)
    const byNumber = hits.length > 1 || /^[0-9]+$/.test(t.when);
    if (byNumber) {
      const fl = (s.failures || [])[t.i];
      if (!fl || fl.when !== t.when || !t.shown) {
        missed = hits.length > 1 ? "ambiguous" : missed;
        return null;
      }
      return { ...base, fl, num: t.i + 1, guard: { guard: t.shown, guardShown: true } };
    }
    if (!hits.length || !t.when) return null;
    return { ...base, fl: hits[0] };
  }

  // Sources (sources.js, shared with Domain and Rules): w on the target
  // (a machine, a transition, a flow, a step; a failure path's are its
  // step's, a state has none).
  const SR = sourcesEditor({
    P, openForm, toast: (x) => toast(x), render: () => render(), label: (x) => label(x), gone: (x) => gone(x),
    resolve: (x) => {
      const r = resolve(x);
      if (!r) return null;
      const el = { machine: r.m, transition: r.tr, flow: r.f, step: r.s }[x.kind];
      return el ? { ref: r.ref, el } : null;
    },
  });
  function editSources() {
    let t = target();
    if (t && t.kind === "failure") t = { kind: "step", flow: t.flow, el: t.step, row: "step" };
    if (!t || t.kind === "+step" || t.kind === "+f") return toast("Select a machine, transition, flow or step to edit its sources");
    return SR.open(t);
  }

  // failureArg names a resolved failure on the command line: its when, or
  // its number when the when names no failure alone (resolve's byNumber).
  const failureArg = (r) => (r.num ? String(r.num) : r.fl.when);

  function label(t) {
    if (!t) return "";
    if (t.mach) return machineLabel(t);
    if (t.kind === "flow") return "flow " + t.ctxName + "." + t.name;
    if (t.kind === "step") return "step " + t.flow.ctxName + "." + t.flow.name + "/" + t.el.name;
    if (t.kind === "failure") return "failure \"" + t.when + "\" of " + t.flow.ctxName + "." + t.flow.name + "/" + t.step.name;
    return t.kind;
  }

  // gone refuses an action whose element left the snapshot, or that cannot
  // be told apart from a copy (or, for a failure, from another failure).
  function gone(t) {
    let text;
    if (missed === "ambiguous") {
      text = t.kind === "failure"
        ? oneLine(label(t)) + ": the step has several failures with that text, so it cannot be told which: nothing was changed (remove it from the command bar by its number)"
        : oneLine(label(t)) + " shares its identity with a copy (meta.duplicate_id: see ! problems; fmt gives the copy its own): nothing was changed";
    } else if (t.kind === "failure" && SPACED.test(t.when)) {
      text = oneLine(label(t)) + " has white space around its text (flow.failure_space), so it cannot be named safely: nothing was changed (edit the flow's file)";
    } else text = oneLine(label(t)) + " is gone (removed or changed since you chose it): nothing was changed";
    toast(text);
    render();
    return { error: text };
  }

  // ---- writes ---------------------------------------------------------------

  const write = (argv, opts) => P.write(argv, opts);

  // edit runs a form's write: closes on success and puts the cursor on
  // what the write names (select), or keeps the form with its problems.
  async function edit(argv, select, opts) {
    const r = await write(argv, opts || {});
    if (r.refused) return { error: r.refused };
    if (!r.ok) return { problems: r.problems };
    if (select) select(r.data);
    toast(done(oneLine(summary(r.data)), r.problems));
    render();
    return true;
  }

  // The shared lifecycle editor (lifecycle.js), on Flows' targets.
  const LC = lifecycleEditor({
    bridge, page, doc, openForm, confirm, edit, write, toast, resolve, gone, label, removalLines, shared: P.shared,
    get recent() { return W.recent; },
    removed: () => { render(); focusPanel(W.focus, true); },
  });
  // lcSel puts [1]'s and [2]'s cursors on what a lifecycle write made.
  function lcSel(t) {
    const objRef = () => (resolve({ ...t, kind: "machine" }) || {}).objRef || t.obj.ctxName + "." + t.obj.name;
    return {
      added: () => {},
      machine: (name) => { W.mSel = { id: t.mach.id, name: objRef() + "#" + name }; },
      state: (name) => { W.sKey = "s:" + name; W.onTr = false; },
      transition: (key) => { W.sKey = "t:" + key; W.onTr = W.focus === "main"; },
    };
  }

  // ---- verbs ----------------------------------------------------------------

  const machineT = () => {
    const e = machine();
    return e ? { ...machCap(e), row: "machine" } : null;
  };

  // newItem is n: what the row (or pane) asks for.
  function newItem() {
    const t = target();
    if (W.focus === "flows" || (t && t.kind === "+f") || (t && t.kind === "flow" && W.focus !== "main")) return flowForm();
    if (inLane()) return stepForm();
    if (W.focus === "machines") return toast("A lifecycle is added on its object: o opens it in Domain (its Lifecycle tab, n)");
    const mt = machineT();
    if (!mt) return toast("No machine yet: in Domain, an object's Lifecycle tab (n) adds one");
    if (t && (t.kind === "transition" || t.row === "+t")) return LC.transitionForm(mt, "", lcSel(mt));
    return LC.stateForm(mt, lcSel(mt));
  }

  // addFrom is a: a transition from the focused state.
  function addFrom() {
    const t = target();
    if (!t || t.kind !== "state") return toast("Select a state: a adds a transition from it");
    const mt = { kind: "machine", obj: t.obj, mach: t.mach, row: "machine" }; // the state's machine
    return LC.transitionForm(mt, t.el.name, lcSel(mt));
  }
  function guard() {
    const t = target();
    if (!t || t.kind !== "transition") return toast("Select a transition ([2], or the diagram's after enter on it): c edits its guard");
    return LC.guardForm(t, lcSel(t));
  }
  // effects is e, one action everywhere in Flows: a transition's effects
  // editor, else a notice (in the Swimlane too: e never edits a step,
  // whose row may be out of view; enter does).
  function effects() {
    const t = target();
    if (!t || t.kind !== "transition") return toast("Select a transition ([2], or the diagram's after enter on it): e edits its effects" + (inLane() ? "; enter edits the step" : ""));
    return LC.effectsForm(t, lcSel(t));
  }
  function mark(initial) {
    const t = target();
    if (!t || t.kind !== "state") return toast("Select a state: I marks it initial, T terminal");
    return LC.markState(t, initial);
  }
  function rename() {
    const t = target();
    if (!t) return toast("Select a state, a machine or a step to rename it");
    if (t.kind === "step") return renameStep(t);
    if ((t.kind === "state" && t.row === "state") || (t.kind === "machine" && t.row === "machine" && W.focus === "machines")) return LC.renameForm(t, lcSel(t));
    return toast("Select a state ([2]), a machine ([1]) or a step (Swimlane) to rename it");
  }
  function remove() {
    const t = target();
    if (!t) return toast("Select a state, transition, machine, flow, step or failure to delete it");
    // A flow's failure paths, instances and interruptions are values with
    // no element (rm's also_refs does not list them): counted from the
    // snapshot.
    if (t.kind === "flow") return removeVia(t, (ref, r, f) => cmd(["rm"], [ref], [["--kind", "flow"], ...f]), (r) => [["failure path", (r.f.steps || []).reduce((a, s) => a + (s.failures || []).length, 0)],
      ["instance", (r.f.instances || []).length], ["interruption", (r.f.interruptions || []).length]]);
    if (t.kind === "step") return removeVia(t, (ref, r, f) => cmd(["rm"], [ref], [["--kind", "step"], ...f]), (r) => [["failure path", (r.s.failures || []).length]]);
    if (t.kind === "failure") return removeVia(t, (ref, r, f) => cmd(["flow", "failure", "rm"], [r.ref, failureArg(r)], f), () => []);
    if ((t.kind === "state" || t.kind === "transition") && t.row === t.kind) return LC.remove(t);
    if (t.kind === "machine" && W.focus === "machines") return LC.remove(t);
    return toast("Select a state, transition, machine ([1]), flow ([3]), step or failure to delete it");
  }

  // removeVia removes a flow, a step or a failure: the dry run, the
  // confirm listing what goes with it, then the write, the target
  // re-resolved before each.
  async function removeVia(t, argvOf, extra) {
    const r = resolve(t);
    if (!r) return gone(t);
    const what = label(t);
    // The flags go through cmd, before a "--" (a when that starts with -),
    // so what runs is the palette's CLI form.
    const dry = await write(argvOf(r.ref, r, [["--dry-run"]]), { dryRun: true, ...(r.guard || {}) });
    if (dry.refused) return null;
    if (!dry.ok) return toast("Can't delete " + oneLine(what) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = removalLines(dry.data, dry.problems, extra(r));
    const yes = await confirm({ title: "Delete " + oneLine(what) + "?", lines, list, after, action: "Delete" });
    if (!yes) return toast("Kept " + oneLine(what));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await write(argvOf(n.ref, n, [["--yes"]]), n.guard || {});
    if (res.ok) toast(done("Deleted " + oneLine(what), res.problems));
    else if (!res.refused) toast("Can't delete " + oneLine(what) + ": " + oneLine(problemText(res.problems)));
    render();
    focusPanel(W.focus, true);
    return null;
  }

  // objectChoices are a step picker's choices: (none), the flow's
  // context's objects of kind (bare), then the others' (Context.Name); a
  // reference the step has already that names none of them stays offered.
  function objectChoices(c, kind, cur) {
    const own = [];
    const other = [];
    for (const cx of doc().contexts) {
      for (const o of cx.objects || []) {
        if (o.kind !== kind) continue;
        if (cx === c) own.push(o.name);
        else other.push(cx.name + "." + o.name);
      }
    }
    const out = [NONE, ...own, ...other];
    if (cur && !out.includes(cur)) out.splice(1, 0, cur);
    return out;
  }
  const optPicker = (what, choices, cur) => picker({ what, choices, create: false, value: cur || NONE, lead: "" });
  const optValue = (v) => (v === NONE ? "" : v);

  // Instance targets (a step's, a failure path's): instance: is one name,
  // instances: several, in the order named (the order of delivery). A
  // form field holds them comma-separated; --instances takes them as one
  // CSV value (pflag's), so a name with a quote is quoted there.
  const targetsOf = (x) => ((x.instances || []).length ? [...x.instances] : x.instance ? [x.instance] : []);
  const namesIn = (v) => String(v || "").split(",").map((n) => n.trim()).filter(Boolean);
  const csvOf = (names) => names.map((n) => (/[",]/.test(n) ? '"' + n.replaceAll('"', '""') + '"' : n)).join(",");
  const sameNames = (a, b) => a.length === b.length && a.every((n, i) => n === b[i]);
  // twice is the first name a list repeats (core refuses it), or "".
  const twice = (names) => names.find((n, i) => names.indexOf(n) !== i) || "";
  // targetsField is the form's Instances field when the flow declares
  // instances (or the element already names some): the names it takes.
  function targetsField(f, cur, label, hint) {
    const declared = (f.instances || []).map((x) => x.name);
    if (!declared.length && !cur.length) return null;
    return { name: "instances", label, value: cur.join(", "),
      hint: hint + (declared.length ? " (the flow's: " + oneLine(declared.slice(0, 12).join(", "), 200) + (declared.length > 12 ? ", …" : "") + ")" : "") };
  }

  // flowForm is n in [3]: flow add Ctx.Name, the context the machine's (or
  // the flow row's), captured by identity.
  function flowForm() {
    const ctxs = doc().contexts;
    if (!ctxs.length) return toast("Add a context first (Domain, n)");
    const e = machine();
    const fe = flow();
    const at = fe ? fe.c : e ? e.c : ctxs[0];
    const caps = ctxs.map((c) => ({ id: frag(c.meta), name: c.name, shared: P.shared(frag(c.meta)) }));
    return openForm({ title: "New flow", submitLabel: "Add", note: "A flow is a use case of the context: ordered steps (actor, command, aggregate, resulting event, policy) and what can go wrong at each.",
      fields: [{ name: "ctx", label: "Context", type: "select", value: at.name, options: ctxs.map((c) => c.name) },
        { name: "name", label: "Flow name", required: true, hint: "an identifier: PlaceOrder" },
        { name: "description", label: "What it is for" }],
      onSubmit: (v) => {
        const i = ctxs.findIndex((c) => c.name === v.ctx);
        const ci = pick(doc().contexts, caps[i] || { name: v.ctx }, (x) => frag(x.meta), (x) => x.name);
        if (ci < 0) return { error: "context " + oneLine(v.ctx) + " is gone (removed or renamed since the form opened): nothing was changed" };
        const c = doc().contexts[ci];
        const name = v.name.trim();
        if (!name) return { error: "give the flow a name: PlaceOrder" };
        const flags = v.description.trim() ? [["--description", v.description.trim()]] : [];
        return edit(cmd(["flow", "add"], [c.name + "." + name], flags), () => {
          W.fSel = { id: "", name: c.name + "." + name };
          W.focus = "flows";
          W.last = "flows";
        });
      } });
  }

  // stepForm is n in the Swimlane: flow step add FLOW COMMAND with the
  // fields given; the pickers create nothing.
  function stepForm() {
    const fe = flow();
    if (!fe) return toast("Pick a flow in [3] first: n there adds one");
    const ft = flowCap(fe);
    const agg = optPicker("aggregate", objectChoices(fe.c, "aggregate", ""), "");
    const ev = optPicker("event", objectChoices(fe.c, "event", ""), "");
    const tf = targetsField(fe.f, [], "Instances", "or the flow's instances that take the event, comma-separated, instead of an aggregate: payment, order");
    return openForm({ title: "New step of " + oneLine(fe.ref), submitLabel: "Add", cls: "wide",
      note: "The command names the step; the aggregate and the event are objects of the model (type to filter; flow step add creates none)." +
        (tf ? " A step names an aggregate or the flow's instances: several take its one event together (all or none)." : ""),
      fields: [{ name: "command", label: "Command", required: true, hint: "an identifier: PlaceOrder" },
        { name: "actor", label: "Actor", hint: "who or what sends it: Customer" },
        { name: "aggregate", label: "Aggregate", type: "custom", widget: agg },
        ...(tf ? [tf] : []),
        { name: "event", label: "Resulting event", type: "custom", widget: ev },
        { name: "policy", label: "Policy", hint: "what happens next, as prose" }],
      onSubmit: (v) => {
        const n = resolve(ft);
        if (!n) return gone(ft);
        const command = v.command.trim();
        if (!command) return { error: "give the step its command: PlaceOrder" };
        const names = namesIn(v.instances);
        if (twice(names)) return { error: "the instance " + oneLine(twice(names), 60) + " is named twice: each takes the event once" };
        if (names.length && optValue(v.aggregate)) return { error: "a step names its aggregate or its instances, not both: clear one" };
        const flags = [];
        if (v.actor.trim()) flags.push(["--actor", v.actor.trim()]);
        if (optValue(v.aggregate)) flags.push(["--aggregate", optValue(v.aggregate)]);
        if (names.length) flags.push(["--instances", csvOf(names)]);
        if (optValue(v.event)) flags.push(["--event", optValue(v.event)]);
        if (v.policy.trim()) flags.push(["--policy", v.policy.trim()]);
        return edit(cmd(["flow", "step", "add"], [n.ref, command], flags), () => { W.stepKey = "s:" + command; });
      } });
  }

  // editStep is enter on a step: flow step edit with what changed;
  // refused at submit when the step changed since the form opened.
  function editStep() {
    const t = target();
    if (t && t.row === "+step") return stepForm();
    if (t && t.kind === "failure") return editFailure(t);
    if (!t || t.kind !== "step") return toast("Select a step or a failure in the Swimlane: enter edits it");
    const r = resolve(t);
    if (!r) return gone(t);
    // The targets (instance: or instances:) are one field, comma-separated;
    // an untouched field sends nothing, so a step on an instance keeps it.
    // What the form was filled from is checked again at submit: a step
    // that changed since is refused, nothing sent.
    const stepNow = (s) => ({ actor: s.actor || "", aggregate: s.aggregate || "", instances: targetsOf(s).join(", "), event: s.event || "", policy: s.policy || "" });
    const was = stepNow(r.s);
    const wasT = targetsOf(r.s);
    const agg = optPicker("aggregate", objectChoices(r.c, "aggregate", was.aggregate), was.aggregate);
    const ev = optPicker("event", objectChoices(r.c, "event", was.event), was.event);
    const tf = targetsField(r.f, wasT, "Instances", "the flow's instances that take the event, comma-separated, in order; empty clears");
    const note = "Empty, or (none), clears." + (wasT.length === 1 ? " This step drives the flow's instance " + oneLine(wasT[0], 60) + "." : wasT.length ? " This step drives the flow's instances " + oneLine(wasT.join(", "), 200) + " together (one event to each, all or none)." : "") +
      (tf ? " Choosing an aggregate replaces the instances; naming instances replaces the aggregate." : "");
    return openForm({ title: "Edit step " + oneLine(r.ref), submitLabel: "Save", cls: "wide", note,
      fields: [{ name: "actor", label: "Actor", value: was.actor },
        { name: "aggregate", label: "Aggregate", type: "custom", widget: agg },
        ...(tf ? [tf] : []),
        { name: "event", label: "Resulting event", type: "custom", widget: ev },
        { name: "policy", label: "Policy", value: was.policy }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const now = stepNow(n.s);
        const moved = Object.keys(was).find((k) => now[k] !== was[k]);
        if (moved) return { error: "The step's " + moved + " changed since the form opened (it is " + (oneLine(now[moved]) || "empty") + " now): Cancel and edit it again" };
        // Untouched, the field sends nothing (a hand-written name it cannot
        // say back, with a comma or white space, is kept as it is).
        const names = tf && v.instances !== initial.instances ? namesIn(v.instances) : wasT;
        const tChanged = !sameNames(names, wasT);
        const aChanged = optValue(v.aggregate) !== was.aggregate;
        if (tChanged && twice(names)) return { error: "the instance " + oneLine(twice(names), 60) + " is named twice: each takes the event once" };
        if (tChanged && aChanged && names.length && optValue(v.aggregate)) return { error: "a step names its aggregate or its instances, not both: clear one" };
        const flags = [];
        for (const k of ["actor", "policy"]) if (v[k] !== initial[k]) flags.push(["--" + k, v[k].trim()]);
        for (const k of ["aggregate", "event"]) if (optValue(v[k]) !== was[k]) flags.push(["--" + k, optValue(v[k])]);
        if (tChanged) flags.push(["--instances", csvOf(names)]);
        if (!flags.length) {
          toast("Nothing changed");
          return true;
        }
        return edit(cmd(["flow", "step", "edit"], [n.ref], flags), () => { W.stepKey = "s:" + n.s.command; });
      } });
  }

  // failureForm is F on a step (or a failure's step): flow failure add.
  function failureForm() {
    const t = target();
    if (!t || (t.kind !== "step" && t.kind !== "failure")) return toast("Select a step in the Swimlane: F adds what can go wrong at it");
    const st = t.kind === "step" ? t : { kind: "step", flow: t.flow, el: t.step };
    const r = resolve(st);
    if (!r) return gone(st);
    const ev = optPicker("event", objectChoices(r.c, "event", ""), "");
    const tf = targetsField(r.f, [], "Delivered to", "the instances its event goes to, comma-separated, in order; empty: the step's");
    return openForm({ title: "New failure of " + oneLine(r.ref), submitLabel: "Add", cls: "wide",
      fields: [{ name: "when", label: "When", required: true, hint: "what goes wrong: The card is declined" },
        { name: "event", label: "Event raised", type: "custom", widget: ev },
        ...(tf ? [tf] : []),
        { name: "compensation", label: "Compensation", hint: "how it is put right: Cancel the order" }],
      onSubmit: (v) => {
        const n = resolve(st);
        if (!n) return gone(st);
        const when = v.when.trim();
        if (!when) return { error: "say what goes wrong (When)" };
        const names = namesIn(v.instances);
        if (twice(names)) return { error: "the instance " + oneLine(twice(names), 60) + " is named twice: its event goes to each once" };
        const flags = [["--when", when]];
        if (optValue(v.event)) flags.push(["--event", optValue(v.event)]);
        if (names.length) flags.push(["--instances", csvOf(names)]);
        if (v.compensation.trim()) flags.push(["--compensation", v.compensation.trim()]);
        return edit(cmd(["flow", "failure", "add"], [n.ref], flags), () => { W.stepKey = "f:" + n.s.command + "\u0000" + when; });
      } });
  }

  // editFailure is enter on a failure row: flow failure edit STEP WHEN
  // with only what changed. The failure is captured as its step and its
  // when (it has no identity) and re-resolved at submit: gone, ambiguous
  // or changed since the form opened is refused, nothing sent. The cursor
  // follows the failure by its (new) when.
  function editFailure(t) {
    const r = resolve(t);
    if (!r) return gone(t);
    const valueNow = (fl) => ({ when: fl.when, event: fl.event || "", instances: targetsOf(fl).join(", "), compensation: fl.compensation || "" });
    const was = valueNow(r.fl);
    const wasT = targetsOf(r.fl);
    const ev = optPicker("event", objectChoices(r.c, "event", was.event), was.event);
    const tf = targetsField(r.f, wasT, "Delivered to", "the instances its event goes to, comma-separated, in order; empty: the step's");
    return openForm({ title: "Edit failure \"" + oneLine(r.fl.when, 80) + "\" of " + oneLine(r.ref), submitLabel: "Save", cls: "wide",
      note: "Empty, or (none), clears." + (tf ? " Left empty, Delivered to is the step's instances." : ""),
      fields: [{ name: "when", label: "When", value: was.when, required: true },
        { name: "event", label: "Event raised", type: "custom", widget: ev },
        ...(tf ? [tf] : []),
        { name: "compensation", label: "Compensation", value: was.compensation }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const now = valueNow(n.fl);
        const moved = Object.keys(was).find((k) => now[k] !== was[k]);
        if (moved) return { error: "The failure's " + (moved === "instances" ? "targets" : moved) + " changed since the form opened (it is " + (oneLine(now[moved]) || "empty") + " now): Cancel and edit it again" };
        const when = v.when.trim();
        if (!when) return { error: "say what goes wrong (When)" };
        if (when !== was.when && (n.s.failures || []).some((x) => x !== n.fl && x.when === when)) return { error: "the step has a failure \"" + oneLine(when, 80) + "\" already" };
        const names = tf && v.instances !== initial.instances ? namesIn(v.instances) : wasT;
        const tChanged = !sameNames(names, wasT);
        if (tChanged && twice(names)) return { error: "the instance " + oneLine(twice(names), 60) + " is named twice: its event goes to each once" };
        const flags = [];
        if (v.when !== initial.when && when !== was.when) flags.push(["--when", when]);
        if (optValue(v.event) !== was.event) flags.push(["--event", optValue(v.event)]);
        if (tChanged) flags.push(["--instances", csvOf(names)]);
        if (v.compensation !== initial.compensation && v.compensation.trim() !== was.compensation) flags.push(["--compensation", v.compensation.trim()]);
        if (!flags.length) {
          toast("Nothing changed");
          return true;
        }
        return edit(cmd(["flow", "failure", "edit"], [n.ref, failureArg(n)], flags), () => { W.stepKey = "f:" + n.s.command + "\u0000" + when; }, n.guard);
      } });
  }

  function renameStep(t) {
    const r = resolve(t);
    if (!r) return gone(t);
    return openForm({ title: "Rename step " + oneLine(r.ref), submitLabel: "Rename", note: "Its command: the transitions and flows that name it are not rewritten (a command is the step's name).",
      fields: [{ name: "name", label: "New command", value: r.s.command, required: true }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        if (v.name === initial.name) {
          toast("Nothing changed");
          return true;
        }
        return edit(cmd(["rename"], [n.ref, v.name.trim()], [["--kind", "step"]]), () => { W.stepKey = "s:" + v.name.trim(); });
      } });
  }

  // toDomain is o: the machine, state or transition in Domain's Lifecycle
  // tab on that row; esc there comes back.
  function toDomain() {
    const t = target();
    if (!t || !t.mach) return toast(W.focus === "flows" || inLane() ? "A flow has no page in Domain: enter shows its steps here" : "No machine to go to");
    const r = resolve(t);
    if (!r) return gone(t);
    const key = t.kind === "state" ? "s:" + r.m.name + "/" + r.s.name : t.kind === "transition" ? "t:" + r.m.name + "/" + trKey(r.tr) : "m:" + r.m.name;
    ctx.openLifecycle(r.c, r.o, key);
    return null;
  }

  // ---- reads ----------------------------------------------------------------

  // read is one latest-wins read through the worker (never busy): slot
  // names the read in flight, key what it is for; the reply installs into
  // cache under key only while it is the latest.
  function read(slot, cache, key, argv) {
    if (W[slot] && W[slot].key === key) return;
    if (W[slot]) bridge.send("cancel", { target: W[slot].id });
    const gen = P.S.gen;
    const { id, done: reply } = bridge.start("run", { argv: ["--json", ...argv], files: {} });
    W[slot] = { key, id };
    W.reads++;
    page.busy++;
    reply.then((res) => {
      if (!W[slot] || W[slot].id !== id) return;
      W[slot] = null;
      const env = envOf(res);
      if (cancelled(env)) return;
      if (gen !== P.S.gen) return; // asked again for the current snapshot
      cache.set(key, { gen, data: env && env.ok ? env.data : null, problems: (env && env.problems) || [], error: env ? "" : res.error || res.stderr || "it failed" });
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // layoutOf is the machine's diagram from the bridge (cached per machine
  // JSON and snapshot), or null while it is asked for.
  function layoutOf(m) {
    const json = JSON.stringify(m);
    const have = W.diag.get(json);
    if (have) return have;
    if (holding() || (W.diagRead && W.diagRead.json === json)) return null;
    const { id, done: reply } = bridge.start("diagram", { machine: json });
    W.diagRead = { json, id };
    W.reads++;
    page.busy++;
    reply.then((res) => {
      if (!W.diagRead || W.diagRead.id !== id) return;
      W.diagRead = null;
      let v;
      if (!res.ok) v = { error: res.error || "the engine failed" };
      else if (res.error) v = { error: res.error };
      else {
        try { v = { layout: JSON.parse(res.layout) }; } catch { v = { error: "the layout does not read" }; }
      }
      // At most 8 layouts kept, the oldest dropped first.
      W.diag.delete(json);
      W.diag.set(json, v);
      while (W.diag.size > 8) W.diag.delete(W.diag.keys().next().value);
    }).finally(() => {
      page.busy--;
      render();
    });
    return null;
  }

  // wants starts the reads the pane on screen lacks (Analysis, Source).
  function wants() {
    if (!visible() || holding() || !P.S.snap) return;
    const e = machine();
    if (!e) return;
    if (shows() === "Analysis") {
      const have = W.an.get(e.ref);
      if (!have || have.gen !== P.S.gen) read("anRead", W.an, e.ref, ["machine", "analyze", e.ref]);
    }
    if (shows() === "Source") {
      const ref = e.c.name + "." + e.o.name;
      const have = W.src.get(ref);
      if (!have || have.gen !== P.S.gen) read("srcRead", W.src, ref, ["object", "show", ref, "--source"]);
    }
  }

  // writing: a write or reload is about to queue; reads in flight are
  // cancelled (asked again after), and so are the live checks.
  function writing() {
    for (const slot of ["anRead", "srcRead"]) {
      if (W[slot]) {
        bridge.send("cancel", { target: W[slot].id });
        W[slot] = null;
      }
    }
    SIM.writing();
    RUN.writing();
    cancelChecks();
  }

  // ---- the simulator and the views ------------------------------------------

  const host = {
    W, P, ctx, bridge, page, doc, machine, machCap, resolve, gone, toast, render: () => render(), openForm, stateRows, stepRows, focusedState, focusedTr,
    flow, layoutOf, problemsOf, worst, shows, focusPanel: (p, q) => focusPanel(p, q), selectState, selectStep, analysisJump, inDiagram,
  };
  const SIM = simOf(host);
  host.sim = SIM;
  const RUN = runOf(host);
  host.run = RUN;
  const V = viewsOf(host);
  // verb runs one of the Simplified cards' verbs, by name: the verb
  // itself (never the key map, whose meaning depends on the focus and the
  // tab) under the write gate, or the flow run's "running" wait.
  host.verb = (name) => {
    const writes = { editStep, newItem };
    if (writes[name]) {
      const why = P.blocked();
      if (why) return toast(why);
      return writes[name]();
    }
    if (RUN.busy()) return toast("The flow is running… (ignored)");
    return name === "payloads" ? RUN.payloads() : RUN.start();
  };
  const FS = flowsSimpleOf(host);
  $("f-back").addEventListener("click", () => focusPanel(W.last === "states" ? "machines" : W.last));

  // selectState puts the diagram's cursor on a state (a click on its box).
  function selectState(name) {
    W.sKey = "s:" + name;
    W.onTr = false;
    W.focus = "main";
    anchor();
    render();
    $("fw-diagram")?.focus({ preventScroll: true });
  }
  function selectStep(i) {
    W.stepCur = i;
    W.stepKey = (stepRows()[i] || {}).key || "";
    W.focus = "main";
    render();
    $("fw-lane")?.focus({ preventScroll: true });
  }
  // analysisJump: enter on a finding goes to its state or transition in [2].
  function analysisJump(p) {
    const f = uriFrag(p.uri);
    const e = machine();
    if (!e) return null;
    const rows = stateRows(e);
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    const i = rows.findIndex((r) => (r.s && frag(r.s.meta) === f) || (r.tr && frag(r.tr.meta) === f) || (m && r.s && m[1].endsWith("/" + r.s.name)));
    if (i < 0) return toast("This finding names no state or transition");
    W.sKey = rows[i].key;
    focusPanel("states");
    return null;
  }

  // ---- rendering ------------------------------------------------------------

  function render() {
    if (!P.S.snap) {
      if (visible()) {
        fill($("l-fmachines"), h("li", { class: "empty" }, page.project ? "Loading the project…" : "Open a project (g p) to see its machines and flows."));
        fill($("l-fstates"));
        fill($("l-fflows"));
        fill($("f-strip"));
        fill($("f-body"));
        $("f-title").textContent = "Flows";
        F.chrome();
      }
      return;
    }
    anchor();
    wants();
    wsEl.dataset.detail = W.focus === "main" ? "1" : "0";
    if (!visible()) return;
    renderMachines();
    renderStates();
    renderFlows();
    renderMain();
    F.chrome();
  }

  const sevMark = (meta) => {
    const sev = worst(meta);
    return sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null;
  };

  function renderMachines() {
    const ms = machines();
    $("n-fmachines").textContent = ms.length ? String(ms.length) : "";
    const { start, rows } = windowed({
      n: ms.length, cur: W.mCur, win: W.mWin, up: $("u-fmachines"), down: $("m-fmachines"),
      draw: (i) => {
        const e = ms[i];
        const on = i === W.mCur;
        const li = h("li", { role: "option", id: "fm-" + i, "data-index": i, "data-ref": e.ref, "aria-selected": on ? "true" : "false", class: "row" + (on ? (W.focus === "machines" ? " on" : " sel") : "") },
          h("span", { class: "glyph", "aria-hidden": "true" }, "⟳"), cell(e.o.name + "#" + e.m.name, "grow strong"), h("span", { class: "dim" }, oneLine(e.c.name, 60)), sevMark(e.m.meta));
        li.setAttribute("aria-label", "machine " + oneLine(e.ref) + ", " + plural((e.m.states || []).length, "state"));
        li.onclick = () => clickRow("machines", i);
        return li;
      },
      onPage: (d) => { W.mCur = pageFrom(d, W.mWin, machines().length); W.mWin = W.mCur; selMachine(); render(); },
    });
    W.mWin = start;
    if (!ms.length) rows.push(h("li", { class: "empty", role: "presentation" }, "No machines yet: in Domain, an object's Lifecycle tab (n) adds one; Domain's f opens it here."));
    fill($("l-fmachines"), ...rows);
    $("l-fmachines").setAttribute("aria-activedescendant", ms.length ? "fm-" + W.mCur : "");
  }

  function renderStates() {
    const e = machine();
    const rs = stateRows(e);
    $("h-fstates").textContent = "2 · " + (e ? "States and transitions of " + oneLine(e.m.name, 40) : "States and transitions");
    const { start, rows } = windowed({
      n: rs.length, cur: W.sCur, win: W.sWin, up: $("u-fstates"), down: $("m-fstates"),
      draw: (i) => {
        const r = rs[i];
        const on = i === W.sCur;
        const li = h("li", { role: "option", id: "fs-" + i, "data-index": i, "data-key": r.key, "aria-selected": on ? "true" : "false", class: "row lc-" + r.kind.replace("+", "add-") + (on ? (W.focus === "states" ? " on" : " sel") : "") });
        if (r.kind === "state") {
          const st = r.s;
          put(li, h("span", { class: "glyph " + (st.initial ? "init" : ""), "aria-hidden": "true" }, st.initial ? "▶" : st.terminal ? "■" : ""), cell(st.name, "grow strong"),
            st.initial ? h("span", { class: "dim" }, "initial") : null, st.terminal ? h("span", { class: "dim" }, "terminal") : null, sevMark(st.meta));
          li.setAttribute("aria-label", "state " + oneLine(st.name) + (st.initial ? ", initial" : "") + (st.terminal ? ", terminal" : ""));
        } else if (r.kind === "transition") {
          const t = r.tr;
          put(li, sevMark(t.meta) || h("span", { class: "glyph", "aria-hidden": "true" }), cell(t.from, "strong"), h("span", { class: "dim" }, "—"), cell(t.event || "", "ev"), h("span", { class: "dim" }, "→"), cell(t.to, "strong"),
            t.guard ? h("span", { class: "grow dim mono" }, "λ ", cell(t.guard, "", 80)) : h("span", { class: "grow" }), effectsCells(t, problemsOf(t.meta), 40));
          const eff = effectsOf(t);
          li.setAttribute("aria-label", "transition " + oneLine(t.from) + " to " + oneLine(t.to) + " on " + oneLine(t.event || "") + (t.guard ? ", if " + oneLine(t.guard, 200) : "") + (eff.length ? ", sets " + oneLine(effectsLine(eff), 300) : ""));
        } else put(li, h("span", { class: "dim grow" }, r.kind === "+s" ? "+ add a state (n)" : "+ add a transition (n)"));
        li.onclick = () => clickRow("states", i);
        return li;
      },
      onPage: (d) => { W.sCur = pageFrom(d, W.sWin, stateRows().length); W.sWin = W.sCur; W.sKey = (stateRows()[W.sCur] || {}).key || ""; render(); },
    });
    W.sWin = start;
    if (!e) rows.push(h("li", { class: "empty", role: "presentation" }, "Select a machine in [1]."));
    fill($("l-fstates"), ...rows);
    $("l-fstates").setAttribute("aria-activedescendant", rs.length ? "fs-" + W.sCur : "");
  }

  function renderFlows() {
    const fr = flowRows();
    const e = machine();
    $("h-fflows").textContent = "3 · Flows" + (e ? " (" + oneLine(e.c.name, 40) + " first)" : "");
    $("n-fflows").textContent = fr.length > 1 ? String(fr.length - 1) : "";
    const { start, rows } = windowed({
      n: fr.length, cur: W.fCur, win: W.fWin, up: $("u-fflows"), down: $("m-fflows"),
      draw: (i) => {
        const r = fr[i];
        const on = i === W.fCur;
        const li = h("li", { role: "option", id: "ff-" + i, "data-index": i, "data-ref": r.add ? "+f" : r.ref, "aria-selected": on ? "true" : "false", class: "row" + (on ? (W.focus === "flows" ? " on" : " sel") : "") });
        if (r.add) put(li, h("span", { class: "dim grow" }, "+ add a flow (n)"));
        else {
          const nf = (r.f.steps || []).reduce((a, s) => a + (s.failures || []).length, 0);
          const ni = (r.f.instances || []).length;
          const nx = (r.f.interruptions || []).length;
          put(li, h("span", { class: "glyph", "aria-hidden": "true" }, "⇢"), cell(r.f.name, "grow strong"), h("span", { class: "dim" }, plural((r.f.steps || []).length, "step") + (nf ? " · " + plural(nf, "failure") : "") +
            (ni ? " · " + plural(ni, "instance") : "") + (nx ? " · " + plural(nx, "interruption") : "")), flowSev(r));
          li.setAttribute("aria-label", "flow " + oneLine(r.ref) + ", " + plural((r.f.steps || []).length, "step"));
        }
        li.onclick = () => clickRow("flows", i);
        return li;
      },
      onPage: (d) => { W.fCur = pageFrom(d, W.fWin, flowRows().length); W.fWin = W.fCur; selFlow(); render(); },
    });
    W.fWin = start;
    fill($("l-fflows"), ...rows);
    $("l-fflows").setAttribute("aria-activedescendant", "ff-" + W.fCur);
    // The strip: the problems of what the verbs act on.
    const t = target();
    const r = t ? resolve(t) : null;
    const meta = r && (r.tr || r.s || (t.kind === "flow" && r.f) || (t.kind === "machine" && r.m) || null);
    const ps = meta ? problemsOf(meta.meta) : [];
    fill($("f-strip"), ps.length ? h("ul", { class: "problems" }, ps.slice(0, 3).map((p) => h("li", { class: p.severity }, h("span", { class: "sev", "aria-label": p.severity }, p.severity === "error" ? "✖" : "⚠"), " ", cell(p.message, "", 300)))) : null);
  }
  function flowSev(r) {
    let sev = worst(r.f.meta);
    for (const s of r.f.steps || []) {
      const w = worst(s.meta);
      if (w === "error" || (w && !sev)) sev = w;
    }
    return sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null;
  }

  function renderMain() {
    const e = machine();
    const fe = flow();
    const lane = shows() === "Swimlane";
    $("f-title").textContent = lane ? (fe ? oneLine(fe.ref) : "Swimlane") : e ? oneLine(e.ref) : "Flows";
    fill($("f-chips"), lane && fe ? h("span", { class: "chip kind" }, "flow") : e && !lane ? h("span", { class: "chip kind" }, "machine") : null,
      !page.writable && page.project ? h("span", { class: "chip lock" }, "read-only") : null);
    const tabs = $("f-tabs");
    const a0 = document.activeElement;
    const tabFocus = a0 && tabs.contains(a0) ? a0.id : "";
    fill(tabs, ...TABS.map((label, i) => {
      const b = F.tabButton(i);
      b.textContent = label;
      b.classList.toggle("on", i === W.tab);
      b.setAttribute("aria-selected", i === W.tab ? "true" : "false");
      b.tabIndex = i === W.tab ? 0 : -1;
      b.onclick = () => { W.tab = i; W.focus = "main"; render(); };
      return b;
    }));
    if (tabFocus) $(tabFocus)?.focus({ preventScroll: true });
    const body = $("f-body");
    const keep = document.activeElement && body.contains(document.activeElement) ? document.activeElement.id : "";
    fill(body, ...(simple() && lane ? FS.lane() : V.body()));
    if (keep && $(keep)) $(keep).focus({ preventScroll: true });
    V.after();
  }

  // ---- keys -----------------------------------------------------------------

  function action(k) {
    const sim = (run) => ({ run, sim: true });
    if (inSim()) {
      switch (k) {
        case "n": case "Enter": return sim(() => SIM.next());
        case "Backspace": return sim(() => SIM.back());
        case "E": return sim(() => SIM.objectPayload());
      }
    }
    if (inLane()) {
      switch (k) {
        case "Enter": return { write: true, run: editStep };
        case "F": return { write: true, run: failureForm };
      }
    }
    if (W.focus === "main" && shows() === "Analysis" && k === "Enter") return { run: () => V.analysisEnter() };
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "1": return { run: () => focusPanel("machines") };
      case "2": return { run: () => focusPanel("states") };
      case "3": return { run: () => focusPanel("flows") };
      case "[": return { run: () => switchTab(-1) };
      case "]": return { run: () => switchTab(1) };
      case "Enter": case "l": case "ArrowRight": return W.focus === "main" ? (k === "Enter" ? null : { run: () => {} }) : { write: W.focus === "flows" && !flow(), run: drill };
      case "Escape": case "h": case "ArrowLeft":
        if (W.focus === "main") return { run: () => focusPanel(W.last) };
        return null; // esc in a panel: app.js goes back after a jump
      case "n": return { write: true, run: newItem };
      case "a": return { write: true, run: addFrom };
      case "c": return { write: true, run: guard };
      case "I": return { write: true, run: () => mark(true) };
      case "T": return { write: true, run: () => mark(false) };
      case "r": return { write: true, run: rename };
      case "d": return { write: true, run: remove };
      case "e": return { write: true, run: effects };
      case "F": return { run: () => toast("Select a step in the Swimlane (enter on a flow in [3]): F adds what can go wrong at it") };
      case "x": return onFlow() ? { run: () => RUN.start(), flowRun: true } : sim(() => SIM.start());
      case "p": return onFlow() ? { run: () => RUN.payloads(), flowRun: true } : null;
      case "o": return { run: toDomain };
      case "w": return { write: true, run: editSources };
      case "u": return { write: true, run: () => P.undoRedo(false) };
      case "U": return { write: true, run: () => P.undoRedo(true) };
      case "!": return { run: () => ctx.openProblems() };
      case ":": return { run: () => F.openPalette() };
      case "?": return { run: () => F.openHelp() };
    }
    return null;
  }
  // onFlow: the verbs act on a flow (the Swimlane, or [3] on a flow), so
  // x runs it and p gives its payloads.
  function onFlow() {
    return (inLane() || W.focus === "flows") && !!flow();
  }
  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

  // drill is enter/l on a panel: the main pane (on [3], the Swimlane; on
  // [3]'s add row, the new-flow form).
  function drill() {
    if (W.focus === "flows") {
      if (!flow()) {
        // The add row: n's form, so gated like n (read-only, busy).
        const why = P.blocked();
        return why ? toast(why) : newItem();
      }
      W.tab = TABS.indexOf("Swimlane");
    } else if (W.tab === TABS.indexOf("Swimlane")) W.tab = 0;
    W.onTr = W.focus === "states" && !!focusedTr();
    focusPanel("main");
    return null;
  }

  const clamp = (v, n) => Math.min(Math.max(v, 0), Math.max(n - 1, 0));
  function selMachine() {
    const e = machines()[W.mCur];
    W.mSel = e ? { id: frag(e.m.meta), name: e.ref } : { id: "", name: "" };
  }
  function selFlow() {
    const r = flowRows()[W.fCur];
    W.fSel = !r || r.add ? { id: "", name: "+f" } : { id: frag(r.f.meta), name: r.ref };
    W.stepCur = 0;
    W.stepKey = "";
  }

  function move(d) {
    if (W.focus === "machines") {
      W.mCur = clamp(W.mCur + d, machines().length);
      selMachine();
    } else if (W.focus === "states") {
      W.sCur = clamp(W.sCur + d, stateRows().length);
      W.sKey = (stateRows()[W.sCur] || {}).key || "";
    } else if (W.focus === "flows") {
      W.fCur = clamp(W.fCur + d, flowRows().length);
      selFlow();
    } else if (inLane()) {
      W.stepCur = clamp(W.stepCur + d, stepRows().length);
      W.stepKey = (stepRows()[W.stepCur] || {}).key || "";
    } else if (inDiagram()) {
      // The states only, in order; [2] follows.
      const states = (machine() || { m: {} }).m.states || [];
      if (!states.length) return null;
      const cur = focusedState();
      const i = cur ? states.indexOf(cur) : -1;
      const j = clamp((i < 0 ? 0 : i) + (i < 0 ? 0 : d), states.length);
      W.sKey = "s:" + states[j].name;
      W.onTr = false;
    } else if (inSim()) {
      SIM.move(d);
    } else if (W.focus === "main" && shows() === "Analysis") {
      W.anRow = Math.max(W.anRow + d, 0);
    }
    render();
    return null;
  }

  function switchTab(d) {
    W.tab = (W.tab + d + TABS.length) % TABS.length;
    render();
  }

  function focusPanel(p, quiet = false) {
    W.focus = p;
    if (p !== "main") W.last = p;
    if (!quiet) render();
    else F.chrome();
    const el = p === "machines" ? $("l-fmachines") : p === "states" ? $("l-fstates") : p === "flows" ? $("l-fflows") : V.focusEl() || $("f-body");
    el.focus({ preventScroll: p === "main" });
  }

  function clickRow(p, i) {
    W.focus = p;
    W.last = p;
    if (p === "machines") { W.mCur = i; selMachine(); }
    if (p === "states") { W.sCur = i; W.sKey = (stateRows()[i] || {}).key || ""; }
    if (p === "flows") { W.fCur = i; selFlow(); if (flow()) W.tab = TABS.indexOf("Swimlane"); }
    // Simplified: a tap on a machine or a flow opens it (the add row: n's form).
    if (simple() && (p === "machines" || p === "flows")) {
      if (p === "flows" && !flow()) {
        render();
        const why = P.blocked();
        return why ? toast(why) : newItem();
      }
      if (p === "machines" && W.tab === TABS.indexOf("Swimlane")) W.tab = 0;
      return focusPanel("main");
    }
    render();
    $(p === "machines" ? "l-fmachines" : p === "states" ? "l-fstates" : "l-fflows").focus();
  }

  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#ws-flows li.row[data-index], #f-tabs [role=tab], #fw-diagram [role=option], #fw-table tr[data-index], #fw-lane li[data-index], #fw-sim li[data-index], #fw-analysis li[data-index]")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // ---- help, palette, actions -----------------------------------------------

  const HELP = [
    ["1 2 3", "focus Machines, States and transitions, Flows"], ["enter l", "the main pane (a flow: its Swimlane)"], ["esc h", "back to the panel; esc in a panel goes back after a jump"],
    ["j k ↑ ↓  < >", "move (Diagram and Table: the states)"], ["[ ]", "tabs: Diagram, Table, Swimlane, Simulate, Analysis, Source"],
    ["n", "new: a state or transition ([2]), a flow ([3]), a step (Swimlane)"], ["a", "a transition from the focused state"], ["c", "the transition's guard (live check)"], ["e", "the transition's effects: the fields it sets (anywhere else: select a transition)"],
    ["I T", "mark the state initial, terminal"], ["r", "rename a state, the machine ([1]) or a step"], ["d", "delete a state, transition, machine, flow, step or failure (after a confirm)"],
    ["enter", "Swimlane: edit the step, or the failure path (its when, event, the instances it goes to, compensation)"], ["F", "Swimlane: add a failure path to the step"],
    ["x", "simulate from the focused state; on a flow (Swimlane, [3]), run it end to end"], ["p", "on a flow: its run's payloads (instance objects, step events), then run it"], ["n enter", "Simulate: the next event (with its payload)"], ["backspace", "Simulate: take the last event back"], ["E", "Simulate: the object's payload"],
    ["o", "open the machine, state or transition in Domain (esc comes back)"], ["w", "sources of the machine, transition, flow or step (a failure path: its step's): add, edit, remove, clear"], ["u U", "undo, redo"],
    ["!", "problems"], [":", "command palette"], [";", "focus the command bar"], ["g p g d g s g f g o g l", "the workspaces"], ["?", "this help"],
  ];

  function actions() {
    const t = target();
    const r = t ? resolve(t) : null;
    const ref = (r && r.ref) || "";
    const kind = t ? t.kind : "";
    const e = machine();
    const mref = e ? e.ref : "MACHINE";
    const fe = flow();
    const isState = kind === "state" && t.row === "state";
    const isTr = kind === "transition" && t.row === "transition";
    const lane = inLane();
    const simOn = shows() === "Simulate";
    const newTitle = W.focus === "flows" ? "+ Flow" : lane ? "+ Step" : isTr || (t && t.row === "+t") ? "+ Transition" : "+ State";
    const newCli = W.focus === "flows" ? cliOf(cmd(["flow", "add"], [(e ? e.c.name : "CONTEXT") + ".NAME"]))
      : lane ? cliOf(cmd(["flow", "step", "add"], [fe ? fe.ref : "FLOW", "COMMAND"]))
        : isTr || (t && t.row === "+t") ? cliOf(cmd(["machine", "transition", "add"], [mref, "FROM", "TO"], [["--event", "EVENT"]]))
          : cliOf(cmd(["machine", "state", "add"], [mref, "NAME"]));
    const delCli = kind === "flow" ? cliOf(cmd(["rm"], [ref], [["--kind", "flow"], ["--yes"]]))
      : kind === "step" ? cliOf(cmd(["rm"], [ref], [["--kind", "step"], ["--yes"]]))
        : kind === "failure" && r ? cliOf(cmd(["flow", "failure", "rm"], [r.ref, failureArg(r)], [["--yes"]]))
          : isState || isTr || (kind === "machine" && W.focus === "machines") ? cliOf(cmd(["rm"], [ref], [["--kind", kind], ["--yes"]])) : "";
    const simEv = SIM.cli();
    return [
      act({ id: "new", key: "n", write: true, toolbar: true, title: () => newTitle, cli: () => newCli, run: newItem }),
      act({ id: "from", key: "a", write: true, toolbar: () => isState && !lane, title: () => "Transition from here", cli: () => (isState ? cliOf(cmd(["machine", "transition", "add"], [mref, t.el.name, "TO"], [["--event", "EVENT"]])) : ""), enabled: () => (isState ? "" : "Select a state"), run: addFrom }),
      act({ id: "guard", key: "c", write: true, toolbar: () => isTr, title: () => "Guard", cli: () => (isTr ? cliOf(cmd(["machine", "transition", "edit"], [ref], [["--guard", "EXPR"]])) : ""), enabled: () => (isTr ? "" : "Select a transition"), run: guard }),
      act({ id: "effects", key: "e", write: true, toolbar: () => isTr && !lane, title: () => "Effects", cli: () => (isTr ? cliOf(cmd(["machine", "transition", "edit"], [ref], [["--effects-clear"], ["--effect", "FIELD=EXPR"]])) : ""), enabled: () => (isTr ? "" : "Select a transition"), run: effects }),
      act({ id: "initial", key: "I", write: true, toolbar: () => isState, title: () => "Initial", cli: () => (isState && r ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.initial ? "--initial=false" : "--initial"]])) : ""), enabled: () => (isState ? "" : "Select a state"), run: () => mark(true) }),
      act({ id: "terminal", key: "T", write: true, toolbar: () => isState, title: () => "Terminal", cli: () => (isState && r ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.terminal ? "--terminal=false" : "--terminal"]])) : ""), enabled: () => (isState ? "" : "Select a state"), run: () => mark(false) }),
      act({ id: "rename", key: "r", write: true, toolbar: () => isState || kind === "step" || (kind === "machine" && W.focus === "machines"), title: () => "Rename", cli: () => (isState || kind === "machine" || kind === "step" ? cliOf(cmd(["rename"], [ref, "NEW"], [["--kind", kind]])) : ""), enabled: () => (isState || kind === "step" || (kind === "machine" && W.focus === "machines") ? "" : "Select a state, a machine ([1]) or a step"), run: rename }),
      act({ id: "delete", key: "d", write: true, toolbar: () => !!delCli, title: () => "Delete", cli: () => delCli, enabled: () => (delCli ? "" : "Select a state, transition, machine, flow, step or failure"), run: remove }),
      act({ id: "edit-step", key: "enter", write: true, toolbar: () => lane && kind === "step", title: () => "Edit step", cli: () => (kind === "step" ? cliOf(cmd(["flow", "step", "edit"], [ref], [["--actor", "ACTOR"]])) : ""), enabled: () => (lane && kind === "step" ? "" : "Select a step in the Swimlane"), run: editStep }),
      act({ id: "edit-failure", key: "enter", write: true, toolbar: () => lane && kind === "failure", title: () => "Edit failure", cli: () => (kind === "failure" && r ? cliOf(cmd(["flow", "failure", "edit"], [r.ref, failureArg(r)], [["--compensation", "TEXT"]])) : ""), enabled: () => (lane && kind === "failure" ? "" : "Select a failure in the Swimlane"), run: editStep }),
      act({ id: "failure", key: "F", write: true, toolbar: () => lane && (kind === "step" || kind === "failure"), title: () => "+ Failure", cli: () => (r && r.s ? cliOf(cmd(["flow", "failure", "add"], [r.flowRef + "/" + r.s.command], [["--when", "WHEN"]])) : ""), enabled: () => (lane && (kind === "step" || kind === "failure") ? "" : "Select a step in the Swimlane"), run: failureForm }),
      act({ id: "run-flow", key: "x", toolbar: () => onFlow(), title: () => "Run flow", cli: () => RUN.cli(), enabled: () => (onFlow() ? "" : "Select a flow"), run: () => runOr(() => RUN.start()) }),
      act({ id: "run-payloads", key: "p", toolbar: () => onFlow(), title: () => "Run payloads", cli: () => "", enabled: () => (onFlow() ? "" : "Select a flow"), run: () => runOr(() => RUN.payloads()) }),
      act({ id: "simulate", key: "x", toolbar: () => !onFlow(), title: () => "Simulate", cli: () => SIM.startCli(), enabled: () => (focusedState() || isState ? "" : "Select a state"), run: () => simOr(() => SIM.start()) }),
      act({ id: "sim-next", key: "n", toolbar: () => simOn && SIM.active(), title: () => "Next event", cli: () => simEv, enabled: () => (SIM.active() ? "" : "x starts a simulation"), run: () => simOr(() => { W.focus = "main"; SIM.next(); }) }),
      act({ id: "sim-back", key: "backspace", toolbar: () => simOn && SIM.active(), title: () => "Step back", cli: () => "", enabled: () => (SIM.active() ? "" : "x starts a simulation"), run: () => simOr(() => SIM.back()) }),
      act({ id: "sim-object", key: "E", toolbar: () => simOn && SIM.active(), title: () => "Object payload", cli: () => "", enabled: () => (SIM.active() ? "" : "x starts a simulation"), run: () => simOr(() => SIM.objectPayload()) }),
      act({ id: "sources", key: "w", write: true, title: () => "Sources", cli: () => SR.cli(t && t.kind === "failure" ? { kind: "step", flow: t.flow, el: t.step } : t), enabled: () => (t && ["machine", "transition", "flow", "step", "failure"].includes(t.kind) ? "" : "Select a machine, transition, flow or step"), run: editSources }),
      act({ id: "domain-open", key: "o", toolbar: () => !!(t && t.mach), title: () => "Open in Domain", cli: () => "", enabled: () => (t && t.mach ? "" : "Select a machine, state or transition"), run: toDomain }),
      ...undoActions(P),
      ...TABS.map((lbl, i) => act({ id: "tab-" + i, key: "", title: () => "Show " + lbl, run: () => { W.tab = i; focusPanel("main"); } })),
      ...navActions(ctx, { help: () => F.openHelp(), flows: false }),
    ];
  }

  // runOr runs a run action from the toolbar or the palette, or says it
  // waits while a run is in flight.
  function runOr(f) {
    if (RUN.busy()) return toast("The flow is running… (ignored)");
    return f();
  }

  // simOr runs a simulation action from the toolbar or the palette, or
  // says it waits while a step is in flight (as the keys do: no queue).
  function simOr(f) {
    if (SIM.busy()) return toast("The simulation is running… (ignored)");
    return f();
  }

  // paletteEntries are the machines and flows, to jump to.
  function paletteEntries() {
    const out = [];
    machines().slice(0, 500).forEach((e) => out.push({ group: "Machines", text: e.ref, key: "", cli: "", run: () => { W.mSel = { id: frag(e.m.meta), name: e.ref }; anchor(); focusPanel("machines"); } }));
    for (const c of doc().contexts) for (const f of c.flows || []) out.push({ group: "Flows", text: c.name + "." + f.name, key: "", cli: "", run: () => openFlowNamed(c, f) });
    return out;
  }
  function openFlowNamed(c, f) {
    W.fSel = { id: frag(f.meta), name: c.name + "." + f.name };
    W.tab = TABS.indexOf("Swimlane");
    anchor();
    focusPanel("flows");
  }

  // ---- wiring ---------------------------------------------------------------

  let pointerDown = false;
  let deferred = false;
  wsEl.addEventListener("pointerdown", () => { pointerDown = true; }, true);
  const up = () => {
    pointerDown = false;
    if (!deferred) return;
    deferred = false;
    setTimeout(render, 0);
  };
  for (const ev of ["pointerup", "pointercancel"]) window.addEventListener(ev, up, true);
  window.addEventListener("blur", up);
  const focusList = (p) => {
    if (W.focus === p) return;
    W.focus = p;
    W.last = p;
    if (pointerDown) {
      deferred = true;
      F.chrome();
    } else render();
  };
  // The diagram's options are placed from drawn glyphs: a web font that
  // lands later, or a resize, moves the glyphs, so they are placed again.
  const replace = () => { if (visible() && shows() === "Diagram") V.after(); };
  if (document.fonts) {
    document.fonts.addEventListener("loadingdone", replace);
    document.fonts.ready.then(replace);
  }
  window.addEventListener("resize", replace);
  $("l-fmachines").addEventListener("focus", () => focusList("machines"));
  $("l-fstates").addEventListener("focus", () => focusList("states"));
  $("l-fflows").addEventListener("focus", () => focusList("flows"));
  $("f-body").addEventListener("focusin", () => { if (W.focus !== "main") { W.focus = "main"; F.chrome(); } });
  $("f-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    ev.preventDefault();
    ev.stopPropagation();
    if (P.busy()) return P.ignoreOne();
    switchTab(ev.key === "ArrowRight" ? 1 : -1);
    $("f-tab-" + W.tab)?.focus();
  });

  // loaded: a snapshot landed (the open forms' live checks run again from
  // Domain's hook, which every expression field shares).
  // The layouts stay: they are keyed by the machine's JSON, so an unchanged
  // machine is not asked again.
  function loaded() {
    indexProblems();
  }

  function reset() {
    writing();
    W.an.clear();
    W.src.clear();
    W.diag.clear();
    W.diagRead = null;
    W.recent = [];
    W.mSel = { id: "", name: "" };
    W.mCur = 0;
    W.sKey = "";
    W.machKey = "";
    W.fSel = { id: "", name: "" };
    W.fCur = 0;
    W.stepKey = "";
    W.focus = "machines";
    W.last = "machines";
    SIM.reset();
    RUN.reset();
    F.idle();
  }

  const view = P.view({ loaded, render, chrome: () => F.chrome(), reset, toast, writing, idle: () => F.idle() });

  // openAt shows a machine (Domain's f) on a row: m:machine, s:machine/State
  // or t:machine/From:Event:To of the object c.o.
  function openAt(c, o, key) {
    const ms = machines();
    const name = key.slice(2).split("/")[0];
    const e = ms.find((x) => x.c === c && x.o === o && x.m.name === name) || ms.find((x) => x.c === c && x.o === o);
    if (!e) return false;
    W.mSel = { id: frag(e.m.meta), name: e.ref };
    anchor();
    const rest = key.slice(2 + name.length + 1);
    if (key.startsWith("s:") && rest) W.sKey = "s:" + rest;
    if (key.startsWith("t:") && rest) W.sKey = "t:" + rest;
    W.tab = 0;
    W.onTr = key.startsWith("t:");
    anchor();
    focusPanel(key.startsWith("m:") ? "machines" : "states");
    return true;
  }

  // locateProblem is where the problems list's jump goes in Flows: the
  // machine, state, transition, flow or step a problem's fragment names
  // (exactly one), else a flow its location names; null when none.
  function locateProblem(p) {
    const f = uriFrag(p.uri);
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    const elem = m ? m[1] : "";
    const dir = flowsFile(p);
    const hits = [];
    const byName = [];
    for (const c of doc().contexts) {
      for (const o of c.objects || []) {
        for (const mm of o.machines || []) {
          const base = { c, o, m: mm };
          if (f && frag(mm.meta) === f) hits.push({ ...base, key: "m:" + mm.name });
          for (const s of mm.states || []) if (f && frag(s.meta) === f) hits.push({ ...base, key: "s:" + mm.name + "/" + s.name });
          for (const t of mm.transitions || []) if (f && frag(t.meta) === f) hits.push({ ...base, key: "t:" + mm.name + "/" + trKey(t) });
        }
      }
      for (const fl of c.flows || []) {
        if (f && frag(fl.meta) === f) hits.push({ c, f: fl });
        for (const s of fl.steps || []) if (f && frag(s.meta) === f) hits.push({ c, f: fl, step: s.command });
        // validate names a flow bare (flowLoc: Name, stepLoc: Name/Command)
        // in its context's flows file: matched only within that context.
        if (elem && dir && ctxDir(c) === dir && (elem === fl.name || elem.startsWith(fl.name + "/"))) byName.push({ c, f: fl, step: elem.startsWith(fl.name + "/") ? elem.slice(fl.name.length + 1) : "" });
      }
    }
    if (hits.length === 1) return hits[0];
    if (hits.length > 1 || (f && P.has(f))) return null;
    return byName.length === 1 ? byName[0] : null;
  }
  // flowsFile is the context directory of a problem located in a flows
  // file ("" otherwise): such a problem is a flow's, never an object's.
  function flowsFile(p) {
    const m = /^contexts\/([^/]+)\/flows\//.exec(String(p.location || ""));
    return m ? m[1] : "";
  }
  // ctxDir is a context's directory, the path of its meta URI.
  function ctxDir(c) {
    const u = String((c.meta && c.meta.uri) || "");
    const i = u.indexOf("://");
    const path = (i < 0 ? u : u.slice(i + 3)).split("#")[0];
    const parts = path.split("/");
    return parts.length > 1 ? parts[1] : "";
  }
  // openProblem goes to a located problem's element.
  function openProblem(at) {
    if (at.m) return openAt(at.c, at.o, at.key);
    openFlowNamed(at.c, at.f);
    if (at.step) {
      W.stepKey = "s:" + at.step;
      anchor();
      focusPanel("main");
    }
    return true;
  }

  return {
    view,
    key,
    ignore,
    render,
    toast,
    openAt,
    locateProblem,
    openProblem,
    flowsFile,
    shown() { render(); },
    left() { /* reads stay cached; the simulator keeps its run */ },
    focus() { focusPanel(W.focus === "main" ? "main" : W.last, true); },
    get state() {
      const t = target();
      const r = t ? resolve(t) : null;
      const e = machine();
      return {
        focus: W.focus, last: W.last, tab: shows(), machine: e ? e.ref : "", row: W.sKey, rows: stateRows().map((x) => x.key),
        flow: (flow() || {}).ref || "", flows: flowRows().map((x) => (x.add ? "+f" : x.ref)), step: W.stepKey, steps: stepRows().map((x) => x.key),
        target: t ? t.kind : "", ref: (r && r.ref) || "", onTr: W.onTr, toast: W.toast, reads: W.reads, ignored: P.ignored, recent: [...W.recent],
        sim: SIM.state(), run: RUN.state(), layout: e ? !!W.diag.get(JSON.stringify(e.m)) : false, anRow: W.anRow,
        settled: !W.diagRead && !W.anRead && !W.srcRead && !SIM.busy() && !RUN.busy() && page.switching === 0,
      };
    },
    get anyDialog() { return anyOpen(); },
  };
}
