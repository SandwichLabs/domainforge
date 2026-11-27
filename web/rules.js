// The Rules workspace (g r): the TUI's Rules workspace
// (internal/tui/rules*.go) on the shared session and the workspace frame.
// docs/playground.md (Rules) has the rules; in short:
//
//   - Panels: [1] rule sets (each context, then each object with rules),
//     [2] the set's field constraints, rules and guards in rule list's
//     order, [3] validate's rule.* and model.unknown_payload_key problems
//     (moving its cursor selects its problem's rule). The main pane:
//     Expression, Tests, Output, Links (rules-view.js draws them).
//   - Everything comes from the snapshot, indexed once per snapshot; only
//     rule report (t, T), rule test --trace (x), rule scaffold (S), gen locate (Output) and the
//     editor's rule check read, latest-wins, never busy.
//   - What a verb acts on is target(): the entry under [2]'s cursor,
//     captured by identity and re-resolved when the action fires. Rules
//     and cases through the shared rule editor (rules-edit.js), guards
//     through the shared lifecycle editor's guard form (lifecycle.js).
import { h, fill, oneLine, cell, $, windowed, pageFrom } from "./dom.js";
import { openForm as openFormRaw, confirm, anyOpen, problemText } from "./forms.js";
import { frag, uriFrag, cmd, cliOf, plural, summary, pick, AMBIG, done, envOf, envExact, cancelled, bytes } from "./session.js";
import { lifecycleEditor, resolveMachine, machineLabel, removalLines, trKey } from "./lifecycle.js";
import { ruleEditor, ruleCap, caseRef, lossyIn, payloadText } from "./rules-edit.js";
import { limits } from "./limits.js";
import { cancelChecks } from "./expr.js";
import { createFrame, act, undoActions, navActions, refused } from "./workspace.js";
import { viewsOf, enfGlyph, ENF } from "./rules-view.js";
import { sourcesEditor } from "./sources.js";
import { rulesSimpleOf } from "./rules-simple.js";
import { spanU16, visibleNodes, defaultNode } from "./rules-trace.js";
import { simple } from "./layout.js";

const TABS = ["Expression", "Tests", "Output", "Links"];
const PANELS = ["sets", "rules", "probs"];
const LIST = { sets: "l-rsets", rules: "l-rrules", probs: "l-rprobs" };
const FILTER = { sets: "f-rsets", rules: "f-rrules" };

// isRuleProblem: a problem [3] lists (the TUI's isRuleProblem).
const isRuleProblem = (p) => String(p.code || "").startsWith("rule.") || p.code === "model.unknown_payload_key";
const probKey = (p) => [p.code, p.uri || "", p.message].join("\u0000");
// locElement is the element a problem's location names in parentheses.
const locElement = (loc) => {
  const m = /\(([^()]*)\)$/.exec(String(loc || ""));
  return m ? m[1] : "";
};
const num = (v) => String(v);

// constraintParts are a field's constraints, one each.
function constraintParts(f) {
  const out = [];
  if (f.min !== undefined && f.min !== null) out.push("min " + num(f.min));
  if (f.max !== undefined && f.max !== null) out.push("max " + num(f.max));
  if (f.min_length !== undefined && f.min_length !== null) out.push("min_length " + f.min_length);
  if (f.max_length !== undefined && f.max_length !== null) out.push("max_length " + f.max_length);
  if (f.pattern) out.push("pattern " + JSON.stringify(f.pattern));
  if (f.format) out.push("format " + f.format);
  return out;
}
const hasConstraints = (f) => constraintParts(f).length > 0;

// entry builders: one per rule-like element (the TUI's ruleEntry).
function fieldEntry(c, o, f) {
  return { kind: "field", c, o, f, meta: f.meta, ref: c.name + "." + o.name + "." + f.name, id: o.name + "." + f.name, loc: o.name + "." + f.name };
}
function ruleEntry(c, o, r) {
  return { kind: "rule", c, o, r, meta: r.meta, ref: r.id, id: r.id, loc: r.id };
}
function guardEntry(c, o, m, tr) {
  return { kind: "guard", c, o, m, tr, meta: tr.meta, ref: c.name + "." + o.name + "#" + m.name + "/" + trKey(tr), id: trKey(tr), loc: o.name + "#" + m.name + "/" + trKey(tr) };
}
// objectRules: an object's entries in rule list's order.
function objectRules(c, o) {
  const out = [];
  for (const f of o.fields || []) if (hasConstraints(f)) out.push(fieldEntry(c, o, f));
  for (const r of o.rules || []) out.push(ruleEntry(c, o, r));
  for (const m of o.machines || []) for (const tr of m.transitions || []) if (tr.guard) out.push(guardEntry(c, o, m, tr));
  return out;
}
const enforcement = (e) => (e.kind === "field" ? "native" : e.kind === "guard" ? "extension" : e.r.expression ? "extension" : "docs");
const severity = (e) => (e.kind === "rule" && e.r.severity ? e.r.severity : "error");
const kindName = (e) => (e.kind === "field" ? "field" : e.kind === "guard" ? "guard" : "rule");
function entrySummary(e) {
  if (e.kind === "field") return e.f.name + ": " + constraintParts(e.f).join(", ");
  if (e.kind === "guard") return e.tr.guard || "";
  return e.r.expression || e.r.message || "";
}

export function createRules(ctx, P) {
  const { bridge, page } = ctx;
  const wsEl = $("ws-rules");
  const W = {
    focus: "sets", // sets, rules, probs or main
    last: "sets",
    setSel: { id: "", name: "" }, // [1]'s set: fragment and ref (a context's name, or Ctx.Obj)
    setCur: 0,
    setWin: 0,
    ruleSel: { id: "", name: "" }, // [2]'s entry: fragment and ref
    ruleCur: 0,
    ruleWin: 0,
    probKey: "",
    probCur: 0,
    probWin: 0,
    filter: { sets: "", rules: "" },
    tab: 0,
    caseCur: 0, // the Tests tab's row (the add row is the cases' count)
    caseKey: "", // the case under it, by name ("" for an unnamed case or the add row)
    caseWin: 0,
    linkCur: 0,
    linkKey: "",
    linkWin: 0,
    outRow: 0,
    outWin: 0,
    entryKey: "", // the entry the main pane's cursors were set for
    runs: new Map(), // rule ID -> its last run, with the stamp it ran on
    scaf: null, // {id, stamp, busy, out, err}: S's proposal
    scafRead: null, // {id}
    // x's (Why?) case: the rule's capture and R-nnn, the case (its index and
    // name) and the stamp it was asked on; sel, fold, all: the tree's
    // selected node, folded nodes and (Simplified) show-all. The trace is
    // the rule's traced run (runs); shown only while all of it is current.
    why: null,
    out: new Map(), // entry ref -> {stamp, data, problems, error}: gen locate
    outRead: null, // {key, id}
    outAsked: "", // the entry and stamp Output last asked for
    lex: new Map(), // expression text -> roles (the Go lexer's)
    lexing: 0,
    reads: 0,
    recent: [],
    toast: "",
  };
  const visible = () => page.workspace === "rules";
  const holding = () => P.S.writing || P.S.hold > 0 || P.S.chain > 0 || P.loading || page.switching > 0;
  const doc = () => P.doc();
  const stamp = () => (P.S.snap && P.S.snap.stamp) || "";
  const openForm = (o) => openFormRaw({ onDone: () => focusPanel(W.focus, true), ...o });

  const F = createFrame(P, {
    el: wsEl,
    state: W,
    say: ctx.say,
    ids: { toast: "r-toast", busy: "r-busy", toolbar: "r-toolbar", button: "rb-", tab: "r-tab-", body: "r-body" },
    visible,
    actions,
    action,
    handled: handledClick,
    help: { title: "Rules", rows: () => HELP },
    entries: paletteEntries,
    focusButton: (b) => b.focus(),
    focusFallback: () => focusPanel(W.focus, true),
    // A key that acts on a read's result waits for it (no queue).
    wait: (ev, a) => (a.wait ? a.wait() : ""),
    decorate() {
      for (const p of PANELS) $("s-r" + p).classList.toggle("on", W.focus === p);
      $("r-main").classList.toggle("on", W.focus === "main");
    },
  });
  const toast = (t) => F.toast(t);

  // ---- the index: built once per snapshot ---------------------------------

  let X = null;
  function index() {
    if (X && X.gen === P.S.gen && X.snap === P.S.snap) return X;
    const x = { gen: P.S.gen, snap: P.S.snap, sets: [], problems: [], entryFrag: new Map(), entryLoc: new Map() };
    const push = (m, k, v) => { if (!m.has(k)) m.set(k, []); m.get(k).push(v); };
    // Every entry by fragment and by the element a location names (a guard
    // with or without its context), each a list: a copied file shares its
    // original's fragments, and a name may be shared too.
    const objs = [];
    for (const c of doc().contexts) {
      for (const o of c.objects || []) {
        const rs = objectRules(c, o);
        if (!rs.length) continue;
        for (const e of rs) {
          const f = frag(e.meta);
          if (f) push(x.entryFrag, f, e);
          push(x.entryLoc, e.loc, e);
          if (e.kind === "guard") push(x.entryLoc, c.name + "." + e.loc, e);
        }
        objs.push([c, o, rs]);
      }
    }
    const one = (es) => (es && es.length === 1 ? es[0] : null);
    // ofProblem is the entry a problem is about, as the problems list's
    // behaviourOf: by its URI's fragment when exactly one entry has it,
    // else (a fragment a copy shares) by its location's element when
    // exactly one entry is that and has the fragment; a fragment nothing
    // has is gone, never a namesake. Without a fragment, by the location.
    const ofProblem = (p) => {
      const f = uriFrag(p.uri);
      const el = locElement(p.location);
      if (f) {
        const es = x.entryFrag.get(f) || [];
        if (es.length <= 1) return es[0] || null;
        const l = (x.entryLoc.get(el) || []).filter((e) => es.includes(e));
        return l.length === 1 ? l[0] : null;
      }
      return p.uri ? null : one(x.entryLoc.get(el));
    };
    x.ofProblem = ofProblem;
    const problems = (P.S.snap && P.S.snap.problems) || [];
    const errs = [];
    const rest = [];
    const mine = new Map(); // entry -> its problems, errors first
    const warns = new Map();
    for (const p of problems) {
      if (isRuleProblem(p)) (p.severity === "error" ? errs : rest).push(p);
      if (p.severity !== "error" && p.severity !== "warning") continue;
      const e = ofProblem(p);
      if (e) push(p.severity === "error" ? mine : warns, e, p);
    }
    for (const [e, ws] of warns) for (const p of ws) push(mine, e, p);
    x.problems = [...errs, ...rest];
    const probsOf = (e) => mine.get(e) || [];
    x.probsOf = probsOf;
    const add = (c, o, rules) => {
      const bad = rules.some((e) => probsOf(e).some((p) => p.severity === "error"));
      x.sets.push({ c, o, rules, bad, ref: o ? c.name + "." + o.name : c.name, id: frag(o ? o.meta : c.meta) });
    };
    for (const c of doc().contexts) {
      const mineC = objs.filter(([cc]) => cc === c);
      add(c, null, mineC.flatMap(([, , rs]) => rs));
      for (const [, o, rs] of mineC) add(c, o, rs);
    }
    X = x;
    return x;
  }
  const entryProblems = (e) => index().probsOf(e);
  function worst(e) {
    const ps = entryProblems(e);
    if (ps.some((p) => p.severity === "error")) return "error";
    return ps.some((p) => p.severity === "warning") ? "warning" : "";
  }

  const matches = (s, q) => !q || s.toLowerCase().includes(q.toLowerCase());
  const sets = () => index().sets.filter((s) => matches(s.ref, W.filter.sets));
  const set = () => sets()[W.setCur] || null;
  const entries = () => {
    const s = set();
    return s ? s.rules.filter((e) => matches(e.id + " " + entrySummary(e), W.filter.rules)) : [];
  };
  const entry = () => entries()[W.ruleCur] || null;
  const probs = () => index().problems;

  // ruleOfProblem finds the entry a problem is about (index's ofProblem).
  const ruleOfProblem = (p) => index().ofProblem(p);

  const shows = () => TABS[W.tab];

  // ---- anchoring -------------------------------------------------------------

  // anchor keeps every cursor on its element by identity across reloads
  // (fragment, then name); a list that lost it keeps the cursor's index.
  function anchor() {
    const ss = sets();
    let i = ss.length ? pick(ss, W.setSel, (s) => s.id, (s) => s.ref, true) : -1;
    if (i < 0) i = Math.min(Math.max(W.setCur, 0), Math.max(ss.length - 1, 0));
    W.setCur = i;
    const s = ss[i];
    W.setSel = s ? { id: s.id, name: s.ref } : W.setSel;
    const es = entries();
    let j = es.length ? pick(es, W.ruleSel, (e) => frag(e.meta), (e) => e.ref, true) : -1;
    if (j < 0) j = Math.min(Math.max(W.ruleCur, 0), Math.max(es.length - 1, 0));
    W.ruleCur = j;
    const e = es[j];
    if (e) W.ruleSel = { id: frag(e.meta), name: e.ref };
    const ps = probs();
    const k = ps.findIndex((p) => probKey(p) === W.probKey);
    W.probCur = k >= 0 ? k : Math.min(Math.max(W.probCur, 0), Math.max(ps.length - 1, 0));
    W.probKey = ps[W.probCur] ? probKey(ps[W.probCur]) : "";
    const ek = e ? W.ruleSel.id || e.ref : "";
    if (ek !== W.entryKey) {
      W.entryKey = ek;
      W.caseCur = 0;
      W.caseKey = "";
      W.caseWin = 0;
      W.linkCur = 0;
      W.linkKey = "";
      W.linkWin = 0;
      W.outRow = 0;
      W.outWin = 0;
    }
    // The Tests and Links cursors: by the case's name (an unnamed case by
    // its index) and the requirement's ID.
    if (e && e.kind === "rule") {
      const tests = e.r.tests || [];
      // A name two cases share anchors nothing: the index stays.
      const at = W.caseKey && tests.filter((t) => t.name === W.caseKey).length === 1 ? tests.findIndex((t) => t.name === W.caseKey) : -1;
      W.caseCur = at >= 0 ? at : Math.min(Math.max(W.caseCur, 0), tests.length);
      W.caseKey = tests[W.caseCur] ? tests[W.caseCur].name || "" : "";
      const reqs = e.r.requirements || [];
      const li = W.linkKey ? reqs.indexOf(W.linkKey) : -1;
      W.linkCur = li >= 0 ? li : Math.min(Math.max(W.linkCur, 0), Math.max(reqs.length - 1, 0));
      W.linkKey = reqs[W.linkCur] || "";
    } else {
      W.caseCur = 0;
      W.caseKey = "";
      W.linkCur = 0;
      W.linkKey = "";
    }
  }

  // selectEntry puts [1] on e's object (or keeps its context when that is
  // the set shown) and [2] on e.
  function selectEntry(e) {
    const s = set();
    if (!s || s.c !== e.c || (s.o && s.o !== e.o)) {
      W.filter.sets = "";
      W.setSel = { id: frag(e.o.meta), name: e.c.name + "." + e.o.name };
    }
    W.filter.rules = "";
    W.ruleSel = { id: frag(e.meta), name: e.ref };
    anchor();
  }
  // selectRule is the rule editor's select: [2] on the rule core named,
  // [1] keeping a set that lists it, else its object's; the Tests cursor
  // on a case.
  function selectRule({ id, objRef, caseName, caseAt }) {
    W.ruleSel = { id: "", name: id };
    const s = set();
    const [cn, on] = [objRef.slice(0, objRef.indexOf(".")), objRef.slice(objRef.indexOf(".") + 1)];
    const keep = s && s.c.name === cn && (!s.o || s.o.name === on);
    if (!keep) {
      W.setSel = { id: "", name: objRef };
      if (!matches(objRef, W.filter.sets)) W.filter.sets = "";
    }
    // A filter that would hide what the write made would leave the cursor
    // elsewhere: cleared then (and only then), as a jump does.
    const into = keep ? s : index().sets.find((x) => x.ref === objRef);
    if (W.filter.rules && !(into && into.rules.some((e) => e.ref === id && matches(e.id + " " + entrySummary(e), W.filter.rules)))) W.filter.rules = "";
    if (caseAt !== undefined) {
      W.entryKey = ""; // set below, keeping these
      anchor();
      W.caseCur = caseAt;
      W.caseKey = caseName || "";
    }
    anchor();
  }

  // followProblem selects [3]'s problem's rule in [1] and [2].
  function followProblem() {
    const p = probs()[W.probCur];
    const e = p ? ruleOfProblem(p) : null;
    if (e) selectEntry(e);
  }

  // ---- targets ---------------------------------------------------------------

  const cap = (x, name) => ({ id: frag(x.meta), name, shared: P.shared(frag(x.meta)) });
  // target is what the verbs act on: the entry under [2]'s cursor, as a
  // capture by identity.
  function target(e = entry()) {
    if (!e) return null;
    if (e.kind === "rule") return { ...ruleCap(P, e.r), entry: "rule" };
    if (e.kind === "guard") return { kind: "transition", entry: "guard", obj: P.objectOf(e.c, e.o), mach: cap(e.m, e.m.name), el: cap(e.tr, trKey(e.tr)) };
    return { kind: "field", entry: "field", obj: P.objectOf(e.c, e.o), el: cap(e.f, e.f.name) };
  }
  let missed = "";
  function resolve(t) {
    missed = "";
    if (!t) return null;
    if (t.kind === "rule") {
      const r = RE.resolve(t);
      missed = RE.missed;
      return r;
    }
    if (t.kind === "transition" || t.kind === "machine" || t.kind === "state") {
      const { r, missed: m } = resolveMachine(P, t);
      missed = m;
      return r;
    }
    if (t.kind === "field") {
      const co = P.findObject(t.obj);
      if (P.missed) missed = P.missed;
      if (!co) return null;
      const fs = co.o.fields || [];
      const i = pick(fs, t.el, (f) => frag(f.meta), (f) => f.name);
      if (i === AMBIG) missed = "ambiguous";
      return i >= 0 ? { ...co, f: fs[i], ref: co.ref + "." + fs[i].name } : null;
    }
    return null;
  }
  function label(t) {
    if (!t) return "";
    if (t.mach) return t.entry === "guard" ? "guard of " + machineLabel(t).replace(/^transition /, "") : machineLabel(t);
    if (t.kind === "field") return "field " + t.obj.ctxName + "." + t.obj.name + "." + t.el.name;
    return "rule " + t.name;
  }
  function gone(t) {
    if (t && t.kind === "rule") return RE.gone(t);
    const text = missed === "ambiguous"
      ? oneLine(label(t)) + " shares its identity with a copy (meta.duplicate_id: see ! problems; fmt gives the copy its own): nothing was changed"
      : oneLine(label(t)) + " is gone (removed or changed since you chose it): nothing was changed";
    toast(text);
    render();
    return { error: text };
  }

  // ---- writes -----------------------------------------------------------------

  const write = (argv, opts) => P.write(argv, opts);
  async function edit(argv, select, opts = {}) {
    const r = await write(argv, opts);
    if (r.refused) return { error: r.refused };
    if (!r.ok) return { problems: r.problems };
    if (select) select(r.data);
    toast(done(oneLine(summary(r.data)), r.problems));
    render();
    return true;
  }

  const host = {
    bridge, page, P, doc, openForm, confirm, edit, write, toast, removalLines, runs: W.runs,
    render: () => render(),
    logRead: (key, e) => ctx.logRead(key, e),
    removed: () => { render(); focusPanel(W.focus, true); },
  };
  const RE = ruleEditor(host);
  // Sources (sources.js, shared with Domain and Flows): w on the entry
  // under [2]'s cursor (a rule, a guard's transition, a field).
  const SR = sourcesEditor({
    P, openForm, toast: (x) => toast(x), render: () => render(), label: (x) => label(x), gone: (x) => gone(x),
    resolve: (x) => {
      const r = resolve(x);
      if (!r) return null;
      const el = x.kind === "rule" ? r.r : x.kind === "transition" ? r.tr : x.kind === "field" ? r.f : null;
      return el ? { ref: r.ref, el } : null;
    },
  });
  const editSources = () => {
    const t = target();
    return t ? SR.open(t) : toast("Select a rule, a guard or a field to edit its sources");
  };
  // The shared lifecycle editor, for the guards.
  const LC = lifecycleEditor({
    bridge, page, doc, openForm, confirm, edit, write, toast, resolve, gone, label, removalLines, shared: P.shared,
    get recent() { return W.recent; },
    removed: () => { render(); focusPanel(W.focus, true); },
  });
  const guardSel = (t) => ({
    added: () => {}, machine: () => {}, state: () => {},
    transition: (key) => {
      const r = resolveMachine(P, { ...t, kind: "machine" }).r;
      if (r) W.ruleSel = { id: t.el.id, name: r.ref + "/" + key };
    },
  });

  // ---- verbs ------------------------------------------------------------------

  const ruleOnly = (why) => {
    const t = target();
    if (!t || t.kind !== "rule") {
      toast(why);
      return null;
    }
    return t;
  };

  // newRule is n: a new rule, of [1]'s object (or the rule's) by default;
  // the form's object select chooses another.
  function newRule() {
    const s = set();
    const e = entry();
    let o = null;
    if (s && s.o) o = P.objectOf(s.c, s.o);
    else if (e) o = P.objectOf(e.c, e.o);
    else if (s && (s.c.objects || []).length) o = P.objectOf(s.c, s.c.objects[0]);
    return RE.ruleForm(o, true, selectRule);
  }

  // editEntry is e: the rule's editor, the guard's (shared), or for a
  // field's constraints the way to Domain.
  function editEntry() {
    const t = target();
    if (!t) return toast("Select a rule ([2]) to edit it");
    if (t.kind === "field") return toast("Field constraints are edited in Domain › Fields: o opens " + oneLine(label(t).replace(/^field /, "")) + " there");
    W.tab = 0;
    if (t.kind === "transition") return LC.guardForm(t, guardSel(t));
    return RE.ruleEditForm(t, selectRule);
  }

  function newCase() {
    const t = ruleOnly("Only object rules (R-nnn) have test cases: select one in [2]");
    if (!t) return null;
    W.tab = TABS.indexOf("Tests");
    return RE.caseForm(t, -1, selectRule);
  }
  function editCase() {
    const t = ruleOnly("Select a rule's case: enter edits it");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    if (W.caseCur >= (r.r.tests || []).length) return RE.caseForm(t, -1, selectRule);
    return RE.caseForm(t, W.caseCur, selectRule);
  }
  function removeCase() {
    const t = ruleOnly("Select a rule's case: d deletes it");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    if (W.caseCur >= (r.r.tests || []).length) return toast("Select a case: d deletes it");
    return RE.removeCase(t, W.caseCur);
  }

  // remove is d on [2]: the rule (with its cases), after the confirm.
  function remove() {
    const t = target();
    if (!t) return toast("Select a rule ([2]) to delete it");
    if (t.kind === "field") return toast("Field constraints are removed in Domain › Fields: o opens the field there");
    if (t.kind === "transition") return toast("A guard goes with its transition: e and an empty guard clears it");
    return RE.removeRule(t);
  }

  function test() {
    const t = target();
    if (!t) return toast("Select a rule ([2]): t runs its test cases");
    if (t.kind !== "rule") return toast("Only object rules have stored cases: domainforge rule test " + oneLine((resolve(t) || {}).ref || "") + " --payload '{…}' evaluates one");
    W.tab = TABS.indexOf("Tests");
    return RE.testRule(t);
  }

  // whyKey is x: only on the Tests tab, where the case under the cursor
  // is shown and selected (the TUI's Tests), else it says where it works.
  function whyKey() {
    if (shows() !== "Tests" || W.focus !== "main") return toast("x works on a case: open the Tests tab (] or enter), move to the case, then x");
    return why();
  }

  // why traces the case under the Tests cursor, alone: rule test R-nnn
  // --payload P --trace with the case's payload as the snapshot has it
  // (a read, latest-wins: a newer x replaces it, a write cancels it). The
  // case is captured now (the rule by identity, the case by its index and
  // name, the snapshot's stamp) and its trace is drawn only while the rule
  // resolves to it, the stamp is the snapshot's and the files' the read
  // loaded, and the case at that index has that name: a read that loaded
  // other files, an edit, or another rule or case selected never shows it
  // elsewhere.
  function why() {
    const t = ruleOnly("x shows why a case of an object rule (R-nnn) got its result: select one in [2]");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const id = r.r.id;
    const tests = r.r.tests || [];
    if (!(r.r.expression || "")) return toast(id + " is a rule in prose only: there is nothing to trace");
    if (!tests.length) return toast(id + " has no test cases yet: c adds one, S scaffolds two");
    if (W.caseCur >= tests.length) return toast("Select a case: x shows why it got its result");
    const at = W.caseCur;
    const tc = tests[at];
    const name = tc.name || "";
    const shown = name || "case " + (at + 1);
    const lossy = (P.S.snap && P.S.snap.lossy) || null;
    // The payload goes back as the snapshot wrote it: one the page cannot
    // hold exactly, or over the argument cap, is refused (nothing sent).
    if (lossyIn(tc.payload, lossy)) return toast(oneLine(shown, 80) + " holds a number the page cannot hold exactly: domainforge rule report --rule " + id + " --trace traces it");
    const payload = payloadText(tc.payload, lossy);
    if (bytes(payload) > limits.payload) return toast(oneLine(shown, 80) + "'s payload is over 64 KiB: domainforge rule report --rule " + id + " --trace traces it");
    cancelWhy();
    W.tab = TABS.indexOf("Tests");
    const st = stamp();
    const { id: rid, done: reply } = bridge.start("run", { argv: ["--json", ...cmd(["rule", "test"], [id], [["--payload", payload], ["--trace"]])], files: {}, stamp: true });
    const w = { t, id, caseAt: at, caseName: name, expect: tc.expect, stamp: st, ran: "", read: rid, res: null, lossy: null, failure: "", sel: 0, fold: new Set(), all: false };
    W.why = w;
    W.reads++;
    page.busy++;
    reply.then((res) => {
      if (W.why !== w || w.read !== rid) return;
      w.read = null;
      const { env, lossy: lz } = envExact(res);
      if (cancelled(env)) {
        W.why = null;
        return;
      }
      w.ran = (typeof res.stamp === "string" && res.stamp) || st;
      const line = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      const r0 = env && env.ok && env.data ? (env.data.results || [])[0] : null;
      if (!r0) {
        w.failure = problemText((env && env.problems && env.problems.length ? env.problems : [{ severity: "error", message: res.error || res.stderr || "rule test failed" }]));
        ctx.logRead("rules:why", { shown: line, exit: res.exit || 1, summary: w.failure });
        return;
      }
      // rule test --payload has no expectation: ok is the case's (as
      // model's TestResult: the result is what it expects).
      w.res = { ...r0, expect: w.expect, ok: r0.result === w.expect };
      w.lossy = lz;
      const tr = r0.trace || {};
      const say = tr.why && tr.why[0] ? "Why: " + tr.why[0] : tr.omitted ? "No trace: " + tr.omitted : "Traced " + id;
      ctx.logRead("rules:why", { shown: line, exit: 0, summary: id + " " + oneLine(shown, 80) + ": " + r0.result });
      if (whyShown()) toast(say);
    }).finally(() => {
      page.busy--;
      render();
    });
    if (simple()) RS.openWhy();
    render();
    return null;
  }
  // cancelWhy drops a trace in flight (a newer x, a write, the sheet closed).
  function cancelWhy() {
    if (!W.why || !W.why.read) return false;
    bridge.send("cancel", { target: W.why.read });
    W.why = null;
    return true;
  }
  // whyShown is x's case, when e is its rule and everything is current:
  // {w} (w.read set while it is traced, then w.res or w.failure).
  function whyShown(e = entry()) {
    const w = W.why;
    if (!w || !e || e.kind !== "rule" || e.r.id !== w.id || frag(e.r.meta) !== w.t.id || w.stamp !== stamp()) return null;
    const tc = (e.r.tests || [])[w.caseAt];
    if (!tc || (tc.name || "") !== w.caseName) return null;
    if (!w.read && w.ran !== w.stamp) return null; // it loaded other files
    return { w };
  }
  // The tree's controls (buttons: the busy rule ignores them while busy).
  const whyClick = (fn) => {
    if (P.busy()) return P.ignoreOne();
    if (!W.why) return null;
    fn(W.why);
    render();
    return null;
  };
  const whySel = (id) => whyClick((w) => { w.sel = id; });
  const whyFold = (id) => whyClick((w) => { if (w.fold.has(id)) w.fold.delete(id); else w.fold.add(id); });
  const whyAll = (sheet, nodes) => whyClick((w) => {
    if (sheet) w.all = !w.all;
    else if (w.fold.size) w.fold.clear();
    else for (const n of nodes) if (nodes.some((m) => m.parent === n.id)) w.fold.add(n.id);
  });
  // whyCase is a Simplified case card's Why?: the cursor on the case (the
  // card tapped is shown), then why.
  function whyCase(i) {
    const e = entry();
    if (!e || e.kind !== "rule") return null;
    W.caseCur = i;
    W.caseKey = ((e.r.tests || [])[i] || {}).name || "";
    return why();
  }
  // whyClosed: the sheet was closed; a trace still running is dropped.
  function whyClosed() {
    cancelWhy();
    W.why = null;
    render();
  }

  // testAll is T: every rule's cases.
  function testAll() {
    W.tab = TABS.indexOf("Tests");
    return RE.testAll();
  }

  // scaffold is S: rule scaffold proposes a valid and an invalid sample,
  // shown in the Tests tab; a accepts them as cases.
  function scaffold() {
    const t = ruleOnly("S scaffolds cases of an object rule (R-nnn): select one in [2]");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const id = r.r.id;
    if (!r.r.expression) return toast(id + " is a rule in prose only: there is nothing to sample");
    W.tab = TABS.indexOf("Tests");
    cancelScaffold();
    const st = stamp();
    W.scaf = { id, stamp: st, busy: true, out: null, err: null };
    // stamp: the proposal is kept with the stamp of the files the read
    // loaded, not the snapshot's at the time it was asked.
    const { id: rid, done: reply } = bridge.start("run", { argv: ["--json", ...cmd(["rule", "scaffold"], [id])], files: {}, stamp: true });
    W.scafRead = { id: rid };
    W.reads++;
    page.busy++;
    render();
    reply.then((res) => {
      if (!W.scafRead || W.scafRead.id !== rid) return;
      W.scafRead = null;
      const env = envOf(res);
      if (cancelled(env)) {
        W.scaf = null;
        return;
      }
      const sc = W.scaf;
      if (!sc || sc.id !== id || sc.stamp !== st) return;
      sc.busy = false;
      if (typeof res.stamp === "string" && res.stamp) sc.stamp = res.stamp;
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      if (!env || !env.ok) {
        sc.err = (env && env.problems && env.problems.length ? env.problems : [{ severity: "error", message: res.error || res.stderr || "rule scaffold failed" }]);
        ctx.logRead("rules:scaffold", { shown, exit: res.exit || 1, summary: problemText(sc.err) });
        return;
      }
      sc.out = env.data;
      ctx.logRead("rules:scaffold", { shown, exit: 0, summary: "proposed " + (env.data.invalid ? "2 samples" : "1 sample") + " for " + id });
    }).finally(() => {
      page.busy--;
      render();
    });
    return null;
  }
  function cancelScaffold() {
    if (!W.scafRead) return;
    bridge.send("cancel", { target: W.scafRead.id });
    W.scafRead = null;
    if (W.scaf && W.scaf.busy) W.scaf = null;
  }
  // scaffoldShown is the proposal for the rule shown, if it is the
  // current snapshot's.
  function scaffoldShown(e = entry()) {
    const sc = W.scaf;
    if (!e || e.kind !== "rule" || !sc || sc.id !== e.r.id || sc.stamp !== stamp()) return null;
    return sc;
  }

  // accept is a: the scaffolded samples as new cases, through the shared
  // editor's form (one rule case add --case … --case …: one write, one
  // undo step, all or none).
  function accept() {
    const sc = scaffoldShown();
    if (!sc) return toast("S proposes test cases first; a accepts them");
    if (!sc.out) {
      const why = sc.err && sc.err[0] ? oneLine(sc.err[0].message, 200) : "the proposal did not run";
      if ((sc.err || []).some((p) => p.code === "rule.type_error")) return toast("Nothing to accept: " + sc.id + " does not type-check (" + why + "); fix the rule first (e), then S");
      return toast("Nothing to accept: " + why + "; S again");
    }
    const t = target();
    return RE.acceptForm(t, sc, (sel) => {
      W.scaf = null;
      selectRule(sel);
    });
  }

  // link is L: a requirement the rule does not link yet (rule link).
  function link() {
    const t = ruleOnly("Only object rules (R-nnn) link requirements");
    if (!t) return null;
    if (resolve(t)) W.tab = TABS.indexOf("Links");
    return RE.linkForm(t, (req) => { W.linkKey = req; });
  }

  // unlink is d in the Links tab: the link under the cursor, after a
  // confirm naming it (Cancel first); captured now.
  function unlink() {
    const t = ruleOnly("Select a rule's link: d unlinks it");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const req = (r.r.requirements || [])[W.linkCur];
    if (!req) return toast("Select a link: d unlinks it");
    return RE.unlink(t, req);
  }

  // toDomain is o: the entry's object in Domain, on the tab that edits it.
  function toDomain() {
    const t = target();
    if (!t) return toast("Select a rule ([2]) to open it in Domain");
    const r = resolve(t);
    if (!r) return gone(t);
    if (t.kind === "field") return ctx.openField(r.c, r.o, r.f);
    if (t.kind === "transition") return ctx.openLifecycle(r.c, r.o, "t:" + r.m.name + "/" + trKey(r.tr));
    return ctx.openObject(r.c, r.o); // its Overview: Domain has no Rules tab here
  }

  // quickFix is . on [3] (or on a rule with problems): the problem's fix.
  function quickFix() {
    let p = null;
    if (W.focus === "probs") p = probs()[W.probCur] || null;
    else {
      const e = entry();
      if (e) p = entryProblems(e)[0] || null;
    }
    if (!p) return toast("No problem here to fix");
    return ctx.quickFix(p);
  }

  // problemJump is enter on [3]: the main pane on the problem's rule (its
  // Tests for a failing case, else its Expression), or Domain for a
  // problem about no rule here.
  function problemJump() {
    const p = probs()[W.probCur];
    if (!p) return toast("No problem to go to");
    const e = ruleOfProblem(p);
    if (!e) return ctx.jump(p) ? null : toast("This problem names no element to go to");
    selectEntry(e);
    W.tab = p.code === "rule.test_failed" || p.code === "model.unknown_payload_key" ? TABS.indexOf("Tests") : 0;
    focusPanel("main");
    return null;
  }

  // ---- reads ------------------------------------------------------------------

  // rolesOf is the Go lexer's roles for an expression (cached; asked once).
  function rolesOf(text) {
    if (W.lex.has(text)) return W.lex.get(text);
    W.lex.set(text, "");
    W.lexing++;
    bridge.send("exprLex", { text, cursor: 0 }).then((r) => {
      if (r && r.ok && typeof r.roles === "string" && r.roles.length === text.length) W.lex.set(text, r.roles);
      while (W.lex.size > 64) W.lex.delete(W.lex.keys().next().value);
    }).finally(() => {
      W.lexing--;
      render();
    });
    return "";
  }

  // outputShown is the Output tab's locations of e, for this snapshot.
  function outputShown(e) {
    const o = W.out.get(e.ref);
    return o && o.stamp === stamp() ? o : null;
  }
  function wants() {
    if (!visible() || holding() || !P.S.snap) return;
    const e = entry();
    if (!e || shows() !== "Output") return;
    if (outputShown(e) || (W.outRead && W.outRead.key === e.ref + "\u0000" + stamp())) return;
    // Asked once per entry and snapshot: a read that loaded other files
    // (its stamp is not the snapshot's) is not asked again until the
    // snapshot moves.
    if (W.outAsked === e.ref + "\u0000" + stamp()) return;
    if (W.outRead) bridge.send("cancel", { target: W.outRead.id });
    const st = stamp();
    const key = e.ref + "\u0000" + st;
    const ref = e.ref;
    const { id, done: reply } = bridge.start("run", { argv: ["--json", "gen", "locate", ref], files: {}, stamp: true });
    W.outRead = { key, id };
    W.outAsked = key;
    W.reads++;
    page.busy++;
    reply.then((res) => {
      if (!W.outRead || W.outRead.id !== id) return;
      W.outRead = null;
      const env = envOf(res);
      if (cancelled(env)) return;
      W.out.set(ref, { stamp: (typeof res.stamp === "string" && res.stamp) || st, data: env && env.ok ? env.data : null, problems: (env && env.problems) || [], error: env ? "" : res.error || res.stderr || "it failed" });
      while (W.out.size > 64) W.out.delete(W.out.keys().next().value);
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // writing: a write or reload is about to queue; reads in flight are
  // cancelled (Output asked again after; a test run or a proposal is not).
  function writing() {
    W.outAsked = "";
    if (W.outRead) {
      bridge.send("cancel", { target: W.outRead.id });
      W.outRead = null;
    }
    cancelScaffold();
    // A trace a write overtakes is dropped, not drawn later.
    cancelWhy();
    RE.cancelTest();
    cancelChecks();
  }

  // ---- views --------------------------------------------------------------------

  const V = viewsOf({
    W, doc, shows, entryProblems, severity, constraintParts, rolesOf, outputShown, scaffoldShown, lossy: () => (P.S.snap && P.S.snap.lossy) || null,
    runShown: (id) => RE.runShown(id),
    simple, whyShown, whySel, whyFold, whyAll, whyCase,
    clickCase: (i) => { W.caseCur = i; W.caseKey = ((entry() || {}).r?.tests || [])[i]?.name || ""; W.focus = "main"; render(); V.focusEl()?.focus({ preventScroll: true }); },
    clickOut: (i) => { W.outRow = i; W.focus = "main"; render(); V.focusEl()?.focus({ preventScroll: true }); },
    clickLink: (i) => { W.linkCur = i; W.linkKey = ((entry() || {}).r?.requirements || [])[i] || ""; W.focus = "main"; render(); V.focusEl()?.focus({ preventScroll: true }); },
  });

  // verb runs one of the Simplified buttons' verbs, by name, under the
  // write gate when it writes (the tests and the proposal are reads).
  const VERBS = new Map([["newCase", [newCase, true]], ["editEntry", [editEntry, true]], ["newRule", [newRule, true]], ["scaffold", [scaffold, false]], ["test", [test, false]]]);
  const verb = (name) => {
    const [fn, writes] = VERBS.get(name);
    if (writes && refused(P, toast)) return null;
    return fn();
  };
  const RS = rulesSimpleOf({
    W, entry, entries, verb, worst, shows, tabs: TABS, V, whyShown, whyClosed,
    focusPanel: (p) => focusPanel(p),
    pickRule: (i) => { W.ruleCur = i; selRule(); W.focus = "main"; render(); },
  });

  function render() {
    if (!P.S.snap) {
      if (visible()) {
        fill($("l-rsets"), h("li", { class: "empty" }, page.project ? "Loading the project…" : "Open a project (g p) to see its rules."));
        fill($("l-rrules"));
        fill($("l-rprobs"));
        fill($("r-strip"));
        fill($("r-body"));
        fill($("r-enf"));
        $("r-title").textContent = "Rules";
        F.chrome();
      }
      return;
    }
    anchor();
    wants();
    RS.sync();
    if (!visible()) return;
    renderSets();
    renderRules();
    renderProbs();
    renderMain();
    F.chrome();
  }

  const sevMark = (sev) => (sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null);

  function filterBox(p) {
    const fl = $(FILTER[p]);
    if (document.activeElement !== fl) fl.value = W.filter[p];
    fl.hidden = !W.filter[p] && document.activeElement !== fl;
  }

  function renderSets() {
    const ss = sets();
    const total = index().sets.length;
    $("n-rsets").textContent = W.filter.sets ? ss.length + " of " + total : total ? String(total) : "";
    filterBox("sets");
    const { start, rows } = windowed({
      n: ss.length, cur: W.setCur, win: W.setWin, up: $("u-rsets"), down: $("m-rsets"),
      draw: (i) => {
        const s = ss[i];
        const on = i === W.setCur;
        const li = h("li", { role: "option", id: "rs-" + i, "data-index": i, "data-ref": s.ref, "aria-selected": on ? "true" : "false", class: "row" + (s.o ? " sub" : " ctx") + (on ? (W.focus === "sets" ? " on" : " sel") : "") },
          h("span", { class: "glyph", "aria-hidden": "true" }, s.o ? "◆" : "▣"), cell(s.o ? s.o.name : s.c.name, "grow strong"), h("span", { class: "dim" }, String(s.rules.length)), s.bad ? sevMark("error") : null);
        li.setAttribute("aria-label", (s.o ? "object " : "context ") + oneLine(s.ref) + ", " + plural(s.rules.length, "rule") + (s.bad ? ", with errors" : ""));
        li.onclick = () => clickRow("sets", i);
        return li;
      },
      onPage: (d) => { W.setCur = pageFrom(d, W.setWin, sets().length); W.setWin = W.setCur; selSet(); render(); },
    });
    W.setWin = start;
    if (!ss.length) rows.push(h("li", { class: "empty", role: "presentation" }, W.filter.sets ? "Nothing matches “" + oneLine(W.filter.sets, 40) + "”" : "No contexts yet: Domain's n adds one."));
    fill($("l-rsets"), ...rows);
    $("l-rsets").setAttribute("aria-activedescendant", ss.length ? "rs-" + W.setCur : "");
  }

  // runMark is a rule row's last current run.
  function runMark(e) {
    if (e.kind !== "rule") return null;
    const run = RE.runShown(e.r.id);
    if (!run) return null;
    if (run.running) return h("span", { class: "accent-t", "aria-label": "testing" }, "…");
    const bad = run.failure || (run.issues || []).length || run.failed > 0;
    const n = run.passed + run.failed;
    return h("span", { class: bad ? "err-t" : "good", "aria-label": bad ? "tests failed" : "tests passed" }, (bad ? "✖ " : "✓ ") + run.passed + "/" + n);
  }

  function renderRules() {
    const es = entries();
    const s = set();
    $("h-rrules").textContent = "2 · " + (s ? "Rules of " + oneLine(s.ref, 40) : "Rules");
    $("n-rrules").textContent = s ? (W.filter.rules ? es.length + " of " + s.rules.length : String(s.rules.length)) : "";
    filterBox("rules");
    const ctxSet = s && !s.o;
    const { start, rows } = windowed({
      n: es.length, cur: W.ruleCur, win: W.ruleWin, up: $("u-rrules"), down: $("m-rrules"),
      draw: (i) => {
        const e = es[i];
        const on = i === W.ruleCur;
        const enf = enforcement(e);
        const li = h("li", { role: "option", id: "rr-" + i, "data-index": i, "data-ref": e.ref, "data-kind": e.kind, "data-enf": enf, "data-sev": severity(e), "aria-selected": on ? "true" : "false", class: "row rule" + (on ? (W.focus === "rules" ? " on" : " sel") : "") },
          h("span", { class: "glyph enf enf-" + enf, "aria-hidden": "true" }, enfGlyph(enf)), cell(e.id, "strong", 60), cell(entrySummary(e), "grow mono dim", 120),
          ctxSet ? h("span", { class: "dim" }, oneLine(e.o.name, 30)) : null, h("span", { class: "dim" }, kindName(e) === "rule" ? severity(e) : kindName(e)), sevMark(worst(e)), runMark(e));
        li.setAttribute("aria-label", kindName(e) + " " + oneLine(e.id) + ", " + (ENF.get(enf) || ENF.get("docs"))[1].split(":")[0] + ", " + severity(e) + (worst(e) ? ", " + worst(e) : ""));
        li.onclick = () => clickRow("rules", i);
        return li;
      },
      onPage: (d) => { W.ruleCur = pageFrom(d, W.ruleWin, entries().length); W.ruleWin = W.ruleCur; selRule(); render(); },
    });
    W.ruleWin = start;
    if (!es.length) rows.push(h("li", { class: "empty", role: "presentation" }, W.filter.rules ? "Nothing matches “" + oneLine(W.filter.rules, 40) + "”" : s ? "No rules here: n adds one." : "Select a rule set in [1]."));
    fill($("l-rrules"), ...rows);
    $("l-rrules").setAttribute("aria-activedescendant", es.length ? "rr-" + W.ruleCur : "");
  }

  function renderProbs() {
    const ps = probs();
    $("n-rprobs").textContent = ps.length ? String(ps.length) : "";
    const { start, rows } = windowed({
      n: ps.length, cur: W.probCur, win: W.probWin, up: $("u-rprobs"), down: $("m-rprobs"),
      draw: (i) => {
        const p = ps[i];
        const on = i === W.probCur;
        const li = h("li", { role: "option", id: "rp-" + i, "data-index": i, "data-code": p.code, "aria-selected": on ? "true" : "false", class: "row prob" + (on ? (W.focus === "probs" ? " on" : " sel") : "") },
          sevMark(p.severity === "error" ? "error" : "warning"), cell(p.message, "grow", 200), p.location ? cell(locElement(p.location) || p.location, "dim", 60) : null);
        li.setAttribute("aria-label", oneLine(p.severity) + ": " + oneLine(p.message, 200));
        li.onclick = () => clickRow("probs", i);
        return li;
      },
      onPage: (d) => { W.probCur = pageFrom(d, W.probWin, probs().length); W.probWin = W.probCur; selProb(); render(); },
    });
    W.probWin = start;
    if (!ps.length) rows.push(h("li", { class: "empty", role: "presentation" }, "No rule problems."));
    fill($("l-rprobs"), ...rows);
    $("l-rprobs").setAttribute("aria-activedescendant", ps.length ? "rp-" + W.probCur : "");
  }

  function renderMain() {
    const e = entry();
    $("r-title").textContent = e ? oneLine(e.id, 120) : "Rules";
    const ps = e ? entryProblems(e) : [];
    const errs = ps.filter((p) => p.severity === "error").length;
    const warns = ps.filter((p) => p.severity === "warning").length;
    fill($("r-chips"), e ? h("span", { class: "chip kind" }, kindName(e) + " of " + oneLine(e.c.name + "." + e.o.name, 60)) : null,
      e ? h("span", { class: "chip" }, severity(e)) : null,
      errs ? h("span", { class: "chip err" }, "✖ " + errs) : null, warns ? h("span", { class: "chip warn" }, "⚠ " + warns) : null,
      !page.writable && page.project ? h("span", { class: "chip lock" }, "read-only") : null);
    const enf = e ? enforcement(e) : "";
    fill($("r-enf"), e ? [h("span", { class: "glyph enf enf-" + enf, "aria-hidden": "true" }, enfGlyph(enf)), " ", (ENF.get(enf) || ENF.get("docs"))[1]] : null);
    const tabs = $("r-tabs");
    const a0 = document.activeElement;
    const tabFocus = a0 && tabs.contains(a0) ? a0.id : "";
    fill(tabs, ...TABS.map((lbl, i) => {
      const b = F.tabButton(i);
      b.textContent = lbl;
      b.classList.toggle("on", i === W.tab);
      b.setAttribute("aria-selected", i === W.tab ? "true" : "false");
      b.tabIndex = i === W.tab ? 0 : -1;
      b.onclick = () => { W.tab = i; W.focus = "main"; render(); };
      return b;
    }));
    if (tabFocus) $(tabFocus)?.focus({ preventScroll: true });
    const body = $("r-body");
    const keep = document.activeElement && body.contains(document.activeElement) ? document.activeElement.id : "";
    fill(body, ...((simple() && RS.body(e)) || V.body(e)));
    if (keep && $(keep)) $(keep).focus({ preventScroll: true });
    else if (W.focus === "main" && body.contains(document.activeElement) === false && document.activeElement === document.body) V.focusEl()?.focus({ preventScroll: true });
    fill($("r-strip"), ps.length ? h("ul", { class: "problems" }, ps.slice(0, 3).map((p) => h("li", { class: p.severity }, sevMark(p.severity === "error" ? "error" : "warning"), " ", cell(p.message, "", 300)))) : null);
  }

  // ---- keys -------------------------------------------------------------------

  const inMain = (tab) => W.focus === "main" && shows() === tab;
  const outWait = () => {
    const e = entry();
    return e && !outputShown(e) ? "The locations are updating… (the key was ignored)" : "";
  };
  const scafWait = () => (W.scaf && W.scaf.busy ? "The proposal is updating… (the key was ignored)" : "");

  function action(k) {
    if (inMain("Tests")) {
      switch (k) {
        case "Enter": case "e": return { write: true, run: editCase };
        case "c": case "n": return { write: true, run: newCase };
        case "d": return { write: true, run: removeCase };
      }
    }
    if (inMain("Links")) {
      switch (k) {
        case "Enter": case "n": return { write: true, run: link };
        case "d": return { write: true, run: unlink };
      }
    }
    if (inMain("Output") && k === "Enter") return { run: openOutput, wait: outWait };
    if (inMain("Expression") && k === "Enter") return { write: true, run: editEntry };
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "1": return { run: () => focusPanel("sets") };
      case "2": return { run: () => focusPanel("rules") };
      case "3": return { run: () => focusPanel("probs") };
      case "[": return { run: () => switchTab(-1) };
      case "]": return { run: () => switchTab(1) };
      case "Enter": case "l": case "ArrowRight":
        if (W.focus === "main") return k === "Enter" ? null : { run: () => {} };
        return { run: drill };
      case "Escape": case "h": case "ArrowLeft":
        if (W.focus === "main") return { run: () => focusPanel(W.last) };
        return null; // esc in a panel: app.js goes back after a jump
      case "n": return { write: true, run: newRule };
      case "e": return { write: true, run: editEntry };
      case "c": return { write: true, run: newCase };
      case "d": return { write: true, run: remove };
      case "t": return { run: test };
      case "T": return { run: testAll };
      case "x": return { run: whyKey };
      case "S": return { run: scaffold };
      case "a": return { write: true, run: accept, wait: scafWait };
      case "L": return { write: true, run: link };
      case "w": return { write: true, run: editSources };
      case "/": return { run: startFilter };
      case "o": return { run: toDomain };
      case ".": return { run: quickFix };
      case "u": return { write: true, run: () => P.undoRedo(false) };
      case "U": return { write: true, run: () => P.undoRedo(true) };
      case "!": return { run: () => ctx.openProblems() };
      case ":": return { run: () => F.openPalette() };
      case "?": return { run: () => F.openHelp() };
    }
    return null;
  }
  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

  function openOutput() {
    const e = entry();
    const o = e ? outputShown(e) : null;
    const l = o && o.data ? (o.data.locations || [])[W.outRow] : null;
    if (!l) return toast("No generated line to open");
    ctx.openGenerate(l.file, l.from);
    return null;
  }

  // drill is enter/l on a panel: the main pane (on [3], the problem's rule).
  function drill() {
    if (W.focus === "probs") return problemJump();
    if (!entry()) return toast("Select a rule in [2] first");
    focusPanel("main");
    return null;
  }

  const clamp = (v, n) => Math.min(Math.max(v, 0), Math.max(n - 1, 0));
  function selSet() {
    const s = sets()[W.setCur];
    W.setSel = s ? { id: s.id, name: s.ref } : { id: "", name: "" };
    W.ruleCur = 0;
    W.ruleSel = { id: "", name: "" };
  }
  function selRule() {
    const e = entries()[W.ruleCur];
    W.ruleSel = e ? { id: frag(e.meta), name: e.ref } : { id: "", name: "" };
  }
  function selProb() {
    const p = probs()[W.probCur];
    W.probKey = p ? probKey(p) : "";
    followProblem();
  }

  function move(d) {
    if (W.focus === "sets") {
      W.setCur = clamp(W.setCur + d, sets().length);
      selSet();
    } else if (W.focus === "rules") {
      W.ruleCur = clamp(W.ruleCur + d, entries().length);
      selRule();
    } else if (W.focus === "probs") {
      W.probCur = clamp(W.probCur + d, probs().length);
      selProb();
    } else if (shows() === "Tests") {
      const e = entry();
      if (e && e.kind === "rule") {
        const tests = e.r.tests || [];
        W.caseCur = clamp(W.caseCur + d, tests.length + 1);
        W.caseKey = tests[W.caseCur] ? tests[W.caseCur].name || "" : "";
      }
    } else if (shows() === "Links") {
      const e = entry();
      if (e && e.kind === "rule") {
        const reqs = e.r.requirements || [];
        W.linkCur = clamp(W.linkCur + d, reqs.length);
        W.linkKey = reqs[W.linkCur] || "";
      }
    } else if (shows() === "Output") {
      const e = entry();
      const o = e ? outputShown(e) : null;
      W.outRow = clamp(W.outRow + d, o && o.data ? (o.data.locations || []).length : 0);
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
    if (p === "probs") followProblem();
    if (!quiet) render();
    else F.chrome();
    const el = p === "main" ? V.focusEl() || $("r-body") : $(LIST[p]);
    el.focus({ preventScroll: p === "main" });
  }

  function clickRow(p, i) {
    W.focus = p;
    W.last = p;
    if (p === "sets") { W.setCur = i; selSet(); }
    if (p === "rules") { W.ruleCur = i; selRule(); }
    if (p === "probs") { W.probCur = i; selProb(); }
    // Simplified: a set opens its entries, an entry or a problem its rule.
    if (simple()) return focusPanel(p === "sets" ? "rules" : "main");
    render();
    $(LIST[p]).focus();
  }

  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#ws-rules li.row[data-index], #r-tabs [role=tab]")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // startFilter is /: the filter of [1] or [2] (the panel focused, or the
  // one the main pane came from).
  function startFilter() {
    const p = W.focus === "main" ? W.last : W.focus;
    if (p !== "sets" && p !== "rules") return toast("/ filters [1] Rule sets and [2] Rules");
    W.focus = p;
    const fl = $(FILTER[p]);
    fl.hidden = false;
    fl.focus();
    F.chrome();
    return null;
  }

  // ---- help, palette, actions ------------------------------------------------

  const HELP = [
    ["1 2 3", "focus Rule sets, Rules, Problems"], ["enter l", "the main pane ([3]: the problem's rule)"], ["esc h", "back to the panel; esc in a panel goes back after a jump"],
    ["j k ↑ ↓  < >", "move (the main pane: cases, lines, links)"], ["[ ]", "tabs: Expression, Tests, Output, Links"],
    ["n", "new rule (object, expression with the live check, message, severity)"], ["e", "edit the rule, or the guard (enter on Expression too)"],
    ["c", "new test case (Tests: enter or e edits the case)"], ["d", "delete the rule ([2]), the case (Tests) or the link (Links), after a confirm"],
    ["t T", "test the rule, every rule (rule report)"], ["x", "Tests: why the case under the cursor got its result (rule test --payload --trace): the why, the nodes, the span marked"],["S a", "scaffold samples, accept them as cases (one write)"], ["L", "link a requirement"], ["w", "sources of the rule, the guard's transition or the field (add, edit, remove, clear)"],
    ["/", "filter [1] or [2]"], ["o", "open in Domain (Fields for a constraint, Lifecycle for a guard; esc comes back)"], [".", "the quick fix of the problem"], ["u U", "undo, redo"],
    ["!", "problems"], [":", "command palette"], [";", "focus the command bar"], ["g p g d g s g f g r g o g l", "the workspaces"], ["?", "this help"],
  ];

  function actions() {
    const e = entry();
    const t = target(e);
    const isRule = !!e && e.kind === "rule";
    const id = isRule ? e.r.id : "R-NNN";
    const objRef = e ? e.c.name + "." + e.o.name : (set() && set().o ? set().ref : "CONTEXT.OBJECT");
    const tests = isRule ? e.r.tests || [] : [];
    const onCase = inMain("Tests") && isRule && W.caseCur < tests.length;
    const onLink = inMain("Links") && isRule && W.linkCur < (e.r.requirements || []).length;
    const caseCli = onCase ? cliOf(cmd(["rule", "case", "rm"], [id, caseRef(tests[W.caseCur], W.caseCur)], [["--yes"]])) : "";
    const delCli = onLink ? cliOf(cmd(["rule", "unlink"], [id, e.r.requirements[W.linkCur]])) : onCase ? caseCli : isRule ? cliOf(cmd(["rm"], [id], [["--kind", "rule"], ["--yes"]])) : "";
    const editCli = isRule ? cliOf(cmd(["rule", "edit"], [id], [["--expression", "EXPR"]])) : e && e.kind === "guard" ? cliOf(cmd(["machine", "transition", "edit"], [e.ref], [["--guard", "EXPR"]])) : "";
    const sc = scaffoldShown(e);
    return [
      act({ id: "new", key: "n", write: true, toolbar: true, title: () => "+ Rule", cli: () => cliOf(cmd(["rule", "add"], [objRef], [["--expression", "EXPR"]])), run: newRule }),
      act({ id: "edit", key: "e", write: true, toolbar: () => !!editCli, title: () => (e && e.kind === "guard" ? "Edit guard" : "Edit"), cli: () => editCli, enabled: () => (editCli ? "" : "Select a rule or a guard"), run: editEntry }),
      act({ id: "case", key: "c", write: true, toolbar: () => isRule, title: () => "+ Case", cli: () => (isRule ? cliOf(cmd(["rule", "case", "add"], [id], [["--payload", "PAYLOAD"], ["--expect", "pass"]])) : ""), enabled: () => (isRule ? "" : "Select a rule (R-nnn)"), run: newCase }),
      act({ id: "delete", key: "d", write: true, toolbar: () => !!delCli, title: () => (onLink ? "Unlink" : onCase ? "Delete case" : "Delete"), cli: () => delCli, enabled: () => (delCli ? "" : "Select a rule, a case (Tests) or a link (Links)"), run: () => (onLink ? unlink() : onCase ? removeCase() : remove()) }),
      act({ id: "test", key: "t", toolbar: () => isRule, title: () => "Test", cli: () => (isRule ? cliOf(cmd(["rule", "report"], [], [["--rule", id]])) : ""), enabled: () => (isRule ? "" : "Select a rule (R-nnn)"), run: test }),
      act({ id: "test-all", key: "T", toolbar: true, title: () => "Test all", cli: () => cliOf(cmd(["rule", "report"], [])), run: testAll }),
      act({ id: "why", key: "x", toolbar: () => isRule && shows() === "Tests", title: () => "Why?", cli: () => (isRule ? cliOf(cmd(["rule", "test"], [id], [["--payload", "PAYLOAD"], ["--trace"]])) : ""), enabled: () => (!isRule ? "Select a rule (R-nnn)" : !inMain("Tests") ? "On the Tests tab, x traces the case under the cursor" : W.caseCur < tests.length ? "" : "Select a case"), run: whyKey }),
      act({ id: "scaffold", key: "S", toolbar: () => isRule, title: () => "Scaffold", cli: () => (isRule ? cliOf(cmd(["rule", "scaffold"], [id])) : ""), enabled: () => (isRule ? "" : "Select a rule (R-nnn)"), run: scaffold }),
      act({ id: "accept", key: "a", write: true, toolbar: () => !!(sc && sc.out), title: () => "Accept cases", cli: () => (sc && sc.out ? cliOf(cmd(["rule", "case", "add"], [id], [["--case", "JSON"]])) : ""), enabled: () => (sc && sc.busy ? "The proposal is updating…" : sc && sc.out ? "" : "S proposes test cases first"), run: () => (W.scaf && W.scaf.busy ? toast("The proposal is updating… (ignored)") : accept()) }),
      act({ id: "link", key: "L", write: true, toolbar: () => isRule, title: () => "Link", cli: () => (isRule ? cliOf(cmd(["rule", "link"], [id, "REQ-NNN"])) : ""), enabled: () => (isRule ? "" : "Select a rule (R-nnn)"), run: link }),
      act({ id: "sources", key: "w", write: true, title: () => "Sources", cli: () => SR.cli(t), enabled: () => (t ? "" : "Select a rule, a guard or a field"), run: editSources }),
      act({ id: "domain-open", key: "o", toolbar: () => !!t, title: () => "Open in Domain", run: toDomain, enabled: () => (t ? "" : "Select a rule") }),
      act({ id: "filter", key: "/", title: () => "Filter the list", run: startFilter }),
      act({ id: "fix", key: ".", title: () => "Quick fix", run: quickFix }),
      ...undoActions(P),
      ...TABS.map((lbl, i) => act({ id: "tab-" + i, key: "", title: () => "Show " + lbl, run: () => { W.tab = i; focusPanel("main"); } })),
      ...navActions(ctx, { help: () => F.openHelp(), rules: false }),
    ];
  }

  // paletteEntries are every rule, to jump to.
  function paletteEntries() {
    const out = [];
    for (const s of index().sets) {
      if (!s.o) continue;
      for (const e of s.rules) {
        if (e.kind !== "rule") continue;
        out.push({ group: "Rules", text: e.id + "  " + oneLine(e.c.name + "." + e.o.name, 60) + "  " + oneLine(entrySummary(e), 80), key: "", cli: "", run: () => { selectEntry(e); focusPanel("rules"); } });
        if (out.length >= 500) return out;
      }
    }
    return out;
  }

  // ---- wiring -------------------------------------------------------------------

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
    if (p === "probs") followProblem();
    if (pointerDown) {
      deferred = true;
      F.chrome();
    } else render();
  };
  for (const p of PANELS) $(LIST[p]).addEventListener("focus", () => focusList(p));
  for (const p of ["sets", "rules"]) {
    const fl = $(FILTER[p]);
    fl.addEventListener("input", () => {
      // While busy, typing is ignored and counted like any key: the text
      // goes back to the filter's, so nothing typed acts afterwards.
      if (P.busy()) {
        fl.value = W.filter[p];
        P.ignoreOne();
        return;
      }
      W.filter[p] = fl.value;
      if (p === "sets") { W.setCur = 0; W.setWin = 0; selSet(); } else { W.ruleCur = 0; W.ruleWin = 0; selRule(); }
      render();
    });
    fl.addEventListener("keydown", (ev) => {
      if (ev.isComposing || ev.keyCode === 229) return;
      if ((ev.key === "Escape" || ev.key === "Enter" || ev.key === "ArrowDown") && P.busy()) {
        ev.preventDefault();
        ev.stopPropagation();
        P.ignoreOne();
        return;
      }
      if (ev.key === "Escape") {
        W.filter[p] = "";
        fl.value = "";
        if (p === "sets") selSet(); else selRule();
        $(LIST[p]).focus();
        render();
        ev.preventDefault();
        ev.stopPropagation();
      } else if (ev.key === "Enter" || ev.key === "ArrowDown") {
        $(LIST[p]).focus();
        ev.preventDefault();
      }
    });
    fl.addEventListener("blur", () => {
      if (!pointerDown) return render();
      deferred = true;
    });
  }
  $("r-body").addEventListener("focusin", () => { if (W.focus !== "main") { W.focus = "main"; F.chrome(); } });
  $("r-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    ev.preventDefault();
    ev.stopPropagation();
    if (P.busy()) return P.ignoreOne();
    switchTab(ev.key === "ArrowRight" ? 1 : -1);
    $("r-tab-" + W.tab)?.focus();
  });

  function loaded() {
    X = null;
  }

  function reset() {
    writing();
    X = null;
    W.runs.clear();
    W.scaf = null;
    W.why = null;
    W.out.clear();
    W.outAsked = "";
    W.recent = [];
    W.setSel = { id: "", name: "" };
    W.setCur = 0;
    W.ruleSel = { id: "", name: "" };
    W.ruleCur = 0;
    W.probKey = "";
    W.probCur = 0;
    W.filter = { sets: "", rules: "" };
    W.entryKey = "";
    W.focus = "sets";
    W.last = "sets";
    F.idle();
  }

  const view = P.view({ loaded, render, chrome: () => F.chrome(), reset, toast, writing, idle: () => F.idle() });

  // openProblem shows a problem's rule (the problems list's jump and its
  // quick fixes): on Tests for a failing case or an unknown payload key,
  // else on Expression; mode "edit" opens its editor, "test" runs its
  // tests. False when no rule here is the problem's.
  function openProblem(p, mode = "", want = null) {
    const e = ruleOfProblem(p);
    if (!e || e.kind !== "rule") return false;
    // The fix's rule, captured when . was pressed: this must be it, and
    // the cursor must land on it (a copy sharing its identity is told
    // apart by its R-nnn), or nothing opens.
    if (want && want.r !== e.r) return false;
    selectEntry(e);
    if (entry() !== e) return false;
    W.tab = p.code === "rule.test_failed" || p.code === "model.unknown_payload_key" ? TABS.indexOf("Tests") : 0;
    focusPanel("main");
    if (mode === "edit") editEntry();
    if (mode === "test") test();
    return true;
  }

  // whyState is x's trace as the exit test reads it: null unless it is
  // shown for e (whyShown); sel and mark are the selected node's text and
  // the source's text its span marks (UTF-16 offsets from code points).
  function whyState(e) {
    const s = e ? whyShown(e) : null;
    if (!s) return W.why ? { asked: true, shown: false } : null;
    const res = s.w.res;
    const tr = res && res.trace;
    const nodes = (tr && tr.nodes) || [];
    const selId = s.w.sel || defaultNode(nodes);
    const sel = nodes.find((n) => n.id === selId);
    const [a, b] = sel ? spanU16(tr.source, sel.start, sel.end) : [0, 0];
    return {
      asked: true, shown: true, running: !!s.w.read, case: s.w.caseName || "#" + (s.w.caseAt + 1), result: res ? res.result : "", failure: s.w.failure,
      why: (tr && tr.why) || [], omitted: (tr && tr.omitted) || "", nodes: nodes.length, decided: nodes.filter((n) => n.decided).length,
      rows: visibleNodes(nodes, s.w.fold, simple() && !s.w.all).length, sel: sel ? sel.text : "", mark: sel ? String(tr.source).slice(a, b) : "", folded: s.w.fold.size, all: s.w.all,
    };
  }

  return {
    view,
    key,
    ignore,
    render,
    toast,
    openProblem,
    // rulesProblem: whether a problem is about an object rule this
    // workspace shows (the problems list sends it here).
    isRuleOf: (p) => { const e = ruleOfProblem(p); return !!e && e.kind === "rule"; },
    shown() { render(); },
    left() {},
    focus() { focusPanel(W.focus === "main" ? "main" : W.last, true); },
    get state() {
      const e = entry();
      const sc = scaffoldShown(e);
      const run = e && e.kind === "rule" ? RE.runShown(e.r.id) : null;
      return {
        focus: W.focus, last: W.last, tab: shows(), set: (set() || {}).ref || "", sets: sets().map((s) => s.ref), rule: e ? e.ref : "", rules: entries().map((x) => x.ref),
        kind: e ? e.kind : "", probs: probs().map((p) => p.code + " " + p.message), prob: W.probCur, caseCur: W.caseCur, caseKey: W.caseKey, linkCur: W.linkCur, outRow: W.outRow,
        filter: { ...W.filter }, toast: W.toast, reads: W.reads, ignored: P.ignored, stamp: stamp(),
        run: run ? { running: !!run.running, passed: run.passed || 0, failed: run.failed || 0, failure: run.failure || "", issues: (run.issues || []).length, results: (run.results || []).map((r) => r.result + (r.ok ? "" : "!")) } : null,
        scaf: sc ? { busy: !!sc.busy, ok: !!sc.out, valid: sc.out ? sc.out.valid.result : "", invalid: sc.out && sc.out.invalid ? sc.out.invalid.result : "" } : null,
        why: whyState(e),
        out: e && outputShown(e) && outputShown(e).data ? (outputShown(e).data.locations || []).length : -1,
        settled: !W.outRead && !W.scafRead && !RE.testing && !(W.why && W.why.read) && W.lexing === 0 && page.switching === 0,
      };
    },
    get anyDialog() { return anyOpen(); },
  };
}
