// The lifecycle editor: the verbs on a state machine, as the TUI's
// internal/tui/lifecycle_edit.go has them, for the Domain workspace's
// Lifecycle tab (and later Flows): one implementation, one core op per
// action (one log line, one undo step), every write through the session's
// write and its blocked(). Each verb takes captures by identity (the machine,
// state or transition, and its object, captured when the verb was invoked)
// and re-resolves them right before it sends (host.resolve; gone is
// refused with a notice and nothing sent), and a select callback that puts
// the caller's cursor on what the write made or changed.
//
// host: {bridge, page, doc(), openForm, confirm, edit(argv, select), write,
// toast, resolve(t), gone(t), label(t), removalLines(data, problems),
// recent: [] (the events picked this session, latest first)}.
import { oneLine } from "./dom.js";
import { cmd, done, frag, pick, plural, AMBIG } from "./session.js";
import { problemText } from "./forms.js";
import { picker } from "./picker.js";
import { exprField, guardScope, docObject } from "./expr.js";

// trKey is a transition's name, From:Event:To, as references take it.
export const trKey = (t) => t.from + ":" + (t.event || "") + ":" + t.to;

// resolveMachine finds a captured machine, state or transition ({kind,
// obj: objectOf's capture, mach: {id, name, shared}, el: {id, name,
// shared}}) in the session's snapshot by identity: {r, missed}, r null
// when it is gone or ambiguous (missed "ambiguous"). One resolver for
// every workspace that edits machines (Domain's Lifecycle tab, Flows).
export function resolveMachine(P, t) {
  let missed = "";
  const at = (xs, sel, idf, namef) => {
    const i = pick(xs, sel, idf, namef);
    if (i === AMBIG) missed = "ambiguous";
    return i >= 0 ? xs[i] : null;
  };
  const byFrag = (x) => frag(x.meta);
  const co = P.findObject(t.obj);
  if (P.missed) missed = P.missed;
  if (!co) return { r: null, missed };
  const m = at(co.o.machines || [], t.mach, byFrag, (x) => x.name);
  if (!m) return { r: null, missed };
  const mref = co.ref + "#" + m.name;
  const base = { c: co.c, o: co.o, m, objRef: co.ref };
  if (t.kind === "machine") return { r: { ...base, ref: mref }, missed };
  if (t.kind === "state") {
    const st = at(m.states || [], t.el, byFrag, (x) => x.name);
    return { r: st ? { ...base, s: st, ref: mref + "/" + st.name } : null, missed };
  }
  const tr = at(m.transitions || [], t.el, byFrag, trKey);
  // Two transitions with one From:Event:To: the CLI's reference cannot
  // tell them apart (a hand-written duplicate), so neither is acted on.
  if (tr && (m.transitions || []).filter((x) => trKey(x) === trKey(tr)).length > 1) return { r: null, missed: "ambiguous" };
  return { r: tr ? { ...base, tr, ref: mref + "/" + trKey(tr) } : null, missed };
}

// machineLabel is a machine target as a notice names it.
export function machineLabel(t) {
  return t.kind + " " + t.obj.ctxName + "." + t.obj.name + "#" + t.mach.name + (t.el ? "/" + t.el.name : "");
}

// removalLines is the confirm's text from a removal's dry run, as the
// TUI says it: what goes with the element (relation removed, counted by
// kind; extra adds counts the dry run cannot list, a step's failure
// paths), what else it changes or breaks (listed with the relation), and
// the problems it would leave.
export function removalLines(data, problems, extra = []) {
  const counts = new Map();
  const rest = [];
  (data.also_refs || []).forEach((a, i) => {
    if (a.relation === "removed") counts.set(a.kind, (counts.get(a.kind) || 0) + 1);
    else rest.push(oneLine((data.also || [])[i] || a.label) + " (" + oneLine(a.relation || "changed") + ")");
  });
  for (const [k, n] of extra) if (n > 0) counts.set(k, (counts.get(k) || 0) + n);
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

// eventChoices are the events a transition of m can name: those picked
// this session first, then the machine's own (latest first), then the
// context's other event objects.
function eventChoices(c, m, recent) {
  const known = new Set();
  for (const o of c.objects || []) if (o.kind === "event") known.add(o.name);
  for (const t of m.transitions || []) if (t.event) known.add(t.event);
  const out = [];
  const add = (e) => { if (e && known.has(e) && !out.includes(e)) out.push(e); };
  for (const e of recent) add(e);
  const ts = m.transitions || [];
  for (let i = ts.length - 1; i >= 0; i--) add(ts[i].event);
  for (const o of c.objects || []) if (o.kind === "event") add(o.name);
  return out;
}

// eventExists reports whether ev (Event, or Context.Event) names an
// object now.
function eventExists(doc, c, ev) {
  const dot = ev.indexOf(".");
  return !!(dot < 0 ? docObject(doc, c, "", ev) : docObject(doc, c, ev.slice(0, dot), ev.slice(dot + 1)));
}

// capture records elements offered in a form (states, fields) by identity:
// {id, name, shared}; resolveIn finds one now (pick): its current name, or
// why not (gone, or a copy shares its identity).
function capture(xs, shared) {
  return xs.map((x) => ({ id: frag(x.meta), name: x.name, shared: shared(frag(x.meta)) }));
}
function resolveIn(xs, cap, what) {
  const i = pick(xs || [], cap, (x) => frag(x.meta), (x) => x.name);
  if (i >= 0) return { name: xs[i].name };
  if (i === AMBIG) return { error: what + " " + oneLine(cap.name) + " shares its identity with a copy (meta.duplicate_id): nothing was changed" };
  return { error: what + " " + oneLine(cap.name) + " is gone (removed or changed since the form opened): nothing was changed" };
}

export function lifecycleEditor(host) {
  const { bridge, page } = host;

  // remember puts ev first in the session's recent events (at most 8).
  function remember(ev) {
    const i = host.recent.indexOf(ev);
    if (i >= 0) host.recent.splice(i, 1);
    host.recent.unshift(ev);
    host.recent.length = Math.min(host.recent.length, 8);
  }

  // machineForm adds a lifecycle to an object (ot: its capture): the
  // field that holds the state, and the machine's name (lifecycle unless
  // the object has one by that name).
  function machineForm(ot, sel) {
    const r = host.resolve(ot);
    if (!r) return host.gone(ot);
    const fields = (r.o.fields || []).map((f) => f.name);
    const fieldCaps = capture(r.o.fields || [], host.shared);
    if (!fields.length) return host.toast("Add the field that holds the state first: the Fields tab, n");
    const def = fields.find((f) => f === "status" || f === "state") || fields[0];
    const taken = new Set((r.o.machines || []).map((m) => m.name));
    return host.openForm({ title: "New lifecycle of " + oneLine(r.ref), submitLabel: "Add",
      fields: [{ name: "field", label: "Lifecycle on field", type: "select", value: def, options: fields, hint: "the field holds the state" },
        { name: "name", label: "Machine name", value: taken.has("lifecycle") ? "" : "lifecycle", required: true }],
      onSubmit: (v) => {
        const n = host.resolve(ot);
        if (!n) return host.gone(ot);
        const name = v.name.trim();
        if (!name) return { error: "give the machine a name: lifecycle" };
        // The field chosen, by identity: renamed since, its new name; gone,
        // refused.
        const f = resolveIn(n.o.fields, fieldCaps[fields.indexOf(v.field)] || { name: v.field }, "field");
        if (f.error) return { error: f.error };
        return host.edit(cmd(["machine", "add"], [n.ref + "#" + name], [["--field", f.name]]), () => sel.added(name));
      } });
  }

  // stateForm adds a state to a machine (mt); the first state is initial
  // by default.
  function stateForm(mt, sel) {
    const r = host.resolve(mt);
    if (!r) return host.gone(mt);
    const initial = !(r.m.states || []).some((s) => s.initial);
    return host.openForm({ title: "New state of " + oneLine(r.ref), submitLabel: "Add",
      fields: [{ name: "name", label: "State", required: true, hint: "an identifier: Placed" },
        { name: "initial", label: "Initial: a new object starts here", type: "checkbox", value: initial },
        { name: "terminal", label: "Terminal: there is no way out", type: "checkbox" }],
      onSubmit: (v) => {
        const n = host.resolve(mt);
        if (!n) return host.gone(mt);
        const flags = [];
        if (v.initial) flags.push(["--initial"]);
        if (v.terminal) flags.push(["--terminal"]);
        return host.edit(cmd(["machine", "state", "add"], [n.ref, v.name], flags), () => sel.state(v.name));
      } });
  }

  // transitionForm adds a transition, the brief's sentence: From [state]
  // → To [state] on [event] if [guard]. Its defaults never depend on which
  // transition the cursor is on: From is from (the state under the
  // cursor), else the initial state; To is empty until chosen; on is a
  // picker over the context's events whose "+ create new event" row must
  // be chosen explicitly; if is an optional guard, checked as it is typed
  // (with --new-event: the event the add would create reads as one with
  // no fields).
  function transitionForm(mt, from, sel) {
    const r = host.resolve(mt);
    if (!r) return host.gone(mt);
    const states = (r.m.states || []).map((s) => s.name);
    const stateCaps = capture(r.m.states || [], host.shared);
    if (!states.length) return host.toast("Add the lifecycle's states first: n on the add-a-state row");
    const initial = ((r.m.states || []).find((s) => s.initial) || {}).name || "";
    if (!from || !states.includes(from)) from = initial || states[0];
    let guard = null;
    const on = picker({ what: "event", choices: eventChoices(r.c, r.m, host.recent), onChange: () => guard && guard.recheck() });
    guard = exprField({ bridge, page,
      scope: () => {
        const n = host.resolve(mt);
        return n ? guardScope(host.doc(), n.c, n.o, on.value()) : null;
      },
      check: { object: () => (host.resolve(mt) || {}).objRef || "", event: () => on.value(), newEvent: true } });
    return host.openForm({ title: "New transition of " + oneLine(r.ref), submitLabel: "Add", cls: "wide",
      note: "on: an event of " + r.c.name + " (↑↓ picks; + create new makes one) · if: an optional CEL guard over the fields, self and event",
      fields: [{ name: "from", label: "From", type: "select", value: from, options: states },
        { name: "to", label: "→ To", type: "select", value: "", options: [["", "(choose the state it enters)"], ...states.map((s) => [s, s])] },
        { name: "on", label: "on (event)", type: "custom", widget: on },
        { name: "guard", label: "if (guard)", type: "custom", widget: guard }],
      onSubmit: async (v) => {
        const n = host.resolve(mt);
        if (!n) return host.gone(mt);
        if (!v.to) return { error: "choose the state it enters (To)" };
        // From and To as offered, by identity: renamed since, the new
        // names; gone, refused.
        const from = resolveIn(n.m.states, stateCaps[states.indexOf(v.from)], "state");
        if (from.error) return { error: from.error };
        const to = resolveIn(n.m.states, stateCaps[states.indexOf(v.to)], "state");
        if (to.error) return { error: to.error };
        const ev = v.on;
        if (!ev) return { error: on.missing() };
        // An event chosen from the list must still exist: core creates any
        // event it is given, so one removed since (in another tab), or one
        // only a broken transition names, would be made without asking.
        if (!on.creating() && !eventExists(host.doc(), n.c, ev)) {
          return { error: "event " + oneLine(ev) + " does not exist (removed since the form opened, or named only by a broken transition): type its name and choose + create new to make it" };
        }
        const flags = [["--event", ev]];
        if (v.guard.trim()) flags.push(["--guard", v.guard.trim()]);
        const argv = cmd(["machine", "transition", "add"], [n.ref, from.name, to.name], flags);
        // A new event follows core's rule (an identifier or Context.Event,
        // never a non-event or an unknown context): the dry run asks core
        // before anything is sent, and its message shows inline.
        if (on.creating()) {
          const dry = await host.write([...argv, "--dry-run"], { dryRun: true });
          if (dry.refused) return { error: dry.refused };
          if (!dry.ok) return { problems: dry.problems };
        }
        return host.edit(argv, (data) => {
          // The transition as core named it (an own-context Context.Event
          // is stored bare).
          let key = from.name + ":" + ev + ":" + to.name;
          const el = String((data && data.element) || "");
          const i = el.lastIndexOf("/");
          if (i >= 0) key = el.slice(i + 1);
          const p = key.split(":");
          remember(p.length === 3 ? p[1] : ev);
          sel.transition(key);
        });
      } });
  }

  // guardForm edits a transition's guard (tt): one expression, checked
  // at once and on each pause in typing; empty clears.
  function guardForm(tt, sel) {
    const r = host.resolve(tt);
    if (!r) return host.gone(tt);
    const was = r.tr.guard || "";
    const ev = r.tr.event || "";
    const liveEvent = () => ((host.resolve(tt) || {}).tr || {}).event || "";
    const g = exprField({ bridge, page, value: was, checkNow: true,
      scope: () => {
        const n = host.resolve(tt);
        return n ? guardScope(host.doc(), n.c, n.o, n.tr.event || "") : null;
      },
      check: { object: () => (host.resolve(tt) || {}).objRef || "", event: liveEvent } });
    return host.openForm({ title: "Guard of " + oneLine(r.ref), submitLabel: "Save", cls: "wide",
      note: "A CEL condition over the fields, self and event (the " + ev + " payload); empty clears it.",
      fields: [{ name: "guard", label: "if (guard)", type: "custom", widget: g }],
      onSubmit: (v, { initial }) => {
        const n = host.resolve(tt);
        if (!n) return host.gone(tt);
        const text = v.guard.trim();
        // Changed since the form opened (another tab): refused, showing
        // the guard now, rather than written over unseen.
        const now = n.tr.guard || "";
        if (now !== was) return { error: "The guard changed since the form opened; it is now: " + (now ? oneLine(now, 300) : "(none)") + ". Cancel and edit it again." };
        if (text === initial.guard.trim()) {
          host.toast("The guard is unchanged");
          return true;
        }
        const key = trKey(n.tr);
        return host.edit(cmd(["machine", "transition", "edit"], [n.ref], [["--guard", text]]), () => sel.transition(key));
      } });
  }

  // renameForm renames a state or a machine (rename --kind): the
  // transitions and references that name it follow.
  function renameForm(t, sel) {
    const r = host.resolve(t);
    if (!r) return host.gone(t);
    const name = t.kind === "machine" ? r.m.name : r.s.name;
    return host.openForm({ title: "Rename " + oneLine(host.label(t)), submitLabel: "Rename", note: "Transitions that name it follow: the rename rewrites them.",
      fields: [{ name: "name", label: "New name", value: name, required: true }],
      onSubmit: (v, { initial }) => {
        const n = host.resolve(t);
        if (!n) return host.gone(t);
        if (v.name === initial.name) {
          host.toast("Nothing changed");
          return true;
        }
        return host.edit(cmd(["rename"], [n.ref, v.name], [["--kind", t.kind]]), () => (t.kind === "machine" ? sel.machine(v.name) : sel.state(v.name)));
      } });
  }

  // markState flips a state's initial (I) or terminal (T) mark.
  async function markState(st, initial) {
    const r = host.resolve(st);
    if (!r) return host.gone(st);
    const on = initial ? !r.s.initial : !r.s.terminal;
    const flag = initial ? "--initial" : "--terminal";
    const res = await host.write(cmd(["machine", "state", "edit"], [r.ref], [[on ? flag : flag + "=false"]]));
    const what = initial ? "initial" : "terminal";
    if (res.ok) host.toast(done(oneLine(r.s.name) + (on ? " is " + what : " is no longer " + what), res.problems));
    else if (!res.refused) host.toast(oneLine(problemText(res.problems)));
    return null;
  }

  // remove asks to remove a state, transition or machine after the dry
  // run that lists what goes with it and what it would break.
  async function remove(t) {
    const r = host.resolve(t);
    if (!r) return host.gone(t);
    const what = host.label(t);
    const dry = await host.write(cmd(["rm"], [r.ref], [["--kind", t.kind], ["--dry-run"]]), { dryRun: true });
    if (dry.refused) return null;
    if (!dry.ok) return host.toast("Can't remove " + oneLine(what) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = host.removalLines(dry.data, dry.problems);
    const yes = await host.confirm({ title: "Remove " + oneLine(what) + "?", lines, list, after, action: "Remove" });
    if (!yes) return host.toast("Kept " + oneLine(what));
    const n = host.resolve(t);
    if (!n) return host.gone(t);
    const res = await host.write(cmd(["rm"], [n.ref], [["--kind", t.kind], ["--yes"]]));
    if (res.ok) {
      host.toast(done("Removed " + oneLine(what), res.problems));
      host.removed();
    } else if (!res.refused) host.toast("Can't remove " + oneLine(what) + ": " + oneLine(problemText(res.problems)));
    return null;
  }

  return { machineForm, stateForm, transitionForm, guardForm, renameForm, markState, remove };
}
