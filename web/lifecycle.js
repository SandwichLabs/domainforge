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
import { h, oneLine, cell } from "./dom.js";
import { cmd, done, frag, pick, plural, AMBIG } from "./session.js";
import { problemText } from "./forms.js";
import { picker } from "./picker.js";
import { exprField, guardScope, docObject } from "./expr.js";
import { limits } from "./limits.js";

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

// limits.effects (limits.js) is model.MaxEffects: the most effects a
// transition has.

// effectsOf is a transition's effects (the export's effects: {field:
// expression}) as [field, expression] pairs by field, as core writes them.
export function effectsOf(t) {
  const e = t && t.effects;
  if (!e || typeof e !== "object" || Array.isArray(e)) return [];
  return Object.entries(e).map(([f, x]) => [f, String(x ?? "")]).sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
}

// isFieldName is model.IsIdentifier: what can name a field, so an effect's
// key (an ASCII letter, then ASCII letters, digits or underscores;
// internal/model/testdata/names.json pins the two together).
export const isFieldName = (s) => /^[A-Za-z][A-Za-z0-9_]*$/.test(String(s));

// effectsLine is a transition's effects as one line: f = expr; g = expr.
export const effectsLine = (pairs) => pairs.map(([f, x]) => f + " = " + x).join("; ");

// writableFields are the fields of o an effect may set: its top-level
// fields but a machine's status field and an identity (model.EffectTarget).
function writableFields(o) {
  const status = new Set((o.machines || []).map((m) => m.field).filter(Boolean));
  return (o.fields || []).filter((f) => !f.identity && !status.has(f.name));
}

// effectProblems are the problems (of the transition, by fragment) about
// one of its effects, by the field they name ("effects/<field>").
function effectProblems(ps) {
  const out = new Map();
  for (const p of ps || []) {
    const f = String(p.field || "");
    if (!f.startsWith("effects/")) continue;
    const k = f.slice("effects/".length);
    if (!out.has(k)) out.set(k, []);
    out.get(k).push(p);
  }
  return out;
}

// effectsCells shows a transition's effects in a row: "set f = expr, …",
// an effect with an error problem marked ✖ (ps: the transition's
// problems). max caps each expression. null when it has none.
export function effectsCells(t, ps, max = 60) {
  const pairs = effectsOf(t);
  if (!pairs.length) return null;
  const marks = effectProblems(ps);
  const parts = [h("span", { class: "dim" }, "set ")];
  pairs.forEach(([f, x], i) => {
    if (i) parts.push(h("span", { class: "dim" }, ", "));
    const bad = (marks.get(f) || []).some((p) => p.severity === "error");
    if (bad) parts.push(h("span", { class: "err-t", "aria-label": "error" }, "✖"));
    parts.push(cell(f, "strong", 60), h("span", { class: "dim" }, " = "), cell(x, "", max));
  });
  return h("span", { class: "effects mono" }, ...parts);
}

// effectsList is the detail of a transition's effects: one line each,
// with its problems.
export function effectsList(t, ps, id) {
  const pairs = effectsOf(t);
  if (!pairs.length) return null;
  const marks = effectProblems(ps);
  return h("ul", { class: "plain mono small effects-list", id, "aria-label": "Effects" }, pairs.map(([f, x]) => {
    const mine = marks.get(f) || [];
    return h("li", { "data-field": f }, mine.length ? h("span", { class: mine.some((p) => p.severity === "error") ? "err-t" : "warn-t", "aria-label": mine[0].severity }, "✖ ") : null,
      cell(f, "strong", 80), h("span", { class: "dim" }, " = "), cell(x, "", 400),
      mine.length ? h("div", { class: "err-t" }, oneLine(mine[0].message, 300)) : null);
  }));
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

  // effectsForm edits a transition's effects (tt): rows of field =
  // expression, the field picked from the object's writable fields (and
  // any an effect names now, so a broken one shows, to fix or remove),
  // the expression highlighted, completed and checked as a value of that
  // field (rule typecheck --field) as it is typed, and on open only for the
  // rows in view (one check per row scrolled to, never one per row at
  // once). Saving sends one write that replaces them all: machine
  // transition edit --effects-clear --effect F=EXPR…; no rows clears them.
  // Bounded on open: at most limits.effects rows are drawn; a hand-written
  // transition with more shows the first ones and a note, and Save is
  // refused until "drop the rest" or "remove all" says what goes. An
  // effect keyed by what is no field name (model.IsIdentifier: "=",
  // white space, ".", a newline, empty) is a read-only row, never sent as
  // --effect; Save is refused until it is removed (✕).
  function effectsForm(tt, sel) {
    const r = host.resolve(tt);
    if (!r) return host.gone(tt);
    const was = effectsOf(r.tr);
    const wasKey = JSON.stringify(was);
    if (was.some(([f, x]) => isFieldName(f) && /[\r\n]/.test(x.replace(/[\r\n]+$/, "")))) {
      return host.toast("An effect of " + oneLine(r.ref) + " spans several lines: the one-line editor would join them; edit it in the command bar (;)");
    }
    const shown = was.slice(0, limits.effects);
    const hidden = was.length - shown.length; // not drawn: kept unless dropped
    let dropped = false; // the user dropped the hidden ones, or removed all
    const choices = writableFields(r.o).map((f) => f.name);
    for (const [f] of shown) if (isFieldName(f) && !choices.includes(f)) choices.push(f);
    // The fields offered, by identity: one renamed since is sent by its
    // new name; one gone is refused.
    const caps = new Map();
    for (const f of r.o.fields || []) if (choices.includes(f.name)) caps.set(f.name, { id: frag(f.meta), name: f.name, shared: host.shared(frag(f.meta)) });
    const liveEvent = () => ((host.resolve(tt) || {}).tr || {}).event || "";
    const rows = [];
    const made = [];
    let n = 0;
    const list = h("div", { class: "effect-rows" });
    const add = h("button", { type: "button", class: "btn plain small effect-add" }, "+ add an effect");
    const more = h("div", { class: "effect-more" });
    // Rows with an expression are checked when they come into view (the
    // dialog's fields scroll), not all at once.
    const seen = new IntersectionObserver((es) => {
      for (const e of es) {
        if (!e.isIntersecting) continue;
        seen.unobserve(e.target);
        const row = rows.find((x) => x.el === e.target);
        if (row && row.ex) row.ex.check();
      }
    });
    const removeRow = (row, focus = true) => {
      const at = rows.indexOf(row);
      if (at < 0) return;
      rows.splice(at, 1);
      row.el.remove();
      seen.unobserve(row.el);
      if (row.ex) row.ex.dispose();
      if (focus) (rows[Math.min(at, rows.length - 1)]?.input || add).focus();
    };
    const rmButton = () => h("button", { type: "button", class: "btn plain small effect-rm", "aria-label": "Remove this effect", title: "Remove this effect" }, "✕");
    // addRow adds a row; written: an effect the transition has (whose key
    // may name no field), not a row the user added.
    const addRow = (field, expr, written = false) => {
      const i = n++;
      const rm = rmButton();
      let row;
      if (written && !isFieldName(field)) {
        // Read-only: a key that names no field cannot be written back by
        // name; it can only go.
        row = { bad: true, field, expr, input: rm,
          el: h("div", { class: "effect-row bad", "data-row": String(i), "data-bad": "true" },
            h("div", { class: "effect-field mono err-t", title: "not a field name" }, "✖ ", cell(JSON.stringify(field), "", 60)),
            h("span", { class: "dim effect-eq", "aria-hidden": "true" }, "="),
            h("div", { class: "effect-expr mono" }, cell(expr, "", 200), h("div", { class: "err-t small" }, "not a field name: remove it (✕) to save")), rm) };
      } else {
        let ex = null;
        const pk = picker({ what: "field", choices, create: false, value: field || "", lead: "sets", onChange: () => ex && ex.recheck() });
        pk.input.name = "field-" + i;
        pk.input.setAttribute("aria-label", "Field the effect sets");
        ex = exprField({ bridge, page, value: expr,
          scope: () => {
            const nn = host.resolve(tt);
            return nn ? guardScope(host.doc(), nn.c, nn.o, nn.tr.event || "") : null;
          },
          check: { object: () => (host.resolve(tt) || {}).objRef || "", event: liveEvent, field: () => pk.value() } });
        ex.input.name = "expr-" + i;
        ex.input.setAttribute("aria-label", "Its value: a CEL expression");
        row = { pk, ex, input: pk.input, el: h("div", { class: "effect-row", "data-row": String(i) }, h("div", { class: "effect-field" }, pk.el), h("span", { class: "dim effect-eq", "aria-hidden": "true" }, "="), h("div", { class: "effect-expr" }, ex.el), rm) };
      }
      rm.onclick = () => removeRow(row);
      rows.push(row);
      made.push(row);
      list.append(row.el);
      return row;
    };
    for (const [f, x] of shown) addRow(f, x, true);
    if (!rows.length) addRow("", "");
    const drop = h("button", { type: "button", class: "btn plain small effect-drop" });
    const clear = h("button", { type: "button", class: "btn plain small effect-clear" }, "Remove all");
    const drawMore = () => {
      drop.textContent = "Drop the " + plural(hidden, "effect") + " not shown";
      more.replaceChildren(...(hidden > 0 && !dropped ? [
        h("div", { class: "warn-t small", role: "note" }, "This transition has " + was.length + " effects; a transition has at most " + limits.effects + " and the editor shows the first " + limits.effects + ". To save, drop the " + plural(hidden, "effect") + " not shown or remove all (one write: --effects-clear and the rows kept)."),
        h("div", { class: "row-btns" }, drop, clear)] : dropped && hidden > 0 ? [h("div", { class: "muted small", role: "note" }, "Saving drops the " + plural(hidden, "effect") + " not shown.")] : []));
    };
    drop.onclick = () => { dropped = true; drawMore(); add.focus(); };
    clear.onclick = () => {
      for (const row of [...rows]) removeRow(row, false);
      dropped = true;
      drawMore();
      addRow("", "").input.focus();
    };
    drawMore();
    add.onclick = () => {
      if (rows.length >= limits.effects) return host.toast("A transition has at most " + limits.effects + " effects");
      addRow("", "").input.focus();
      return null;
    };
    const widget = {
      input: add,
      el: h("div", { class: "effects-edit" }, more, list, add),
      // A fresh list each call: the form's initial values never alias the
      // rows.
      value: () => rows.map((x) => (x.bad ? { field: x.field, expr: x.expr, bad: true } : { field: x.pk.value(), expr: x.ex.value().trim() })),
      dispose() {
        seen.disconnect();
        for (const x of made) if (x.ex) x.ex.dispose();
      },
    };
    const canon = (vs) => JSON.stringify(vs.filter((e) => e.field || e.expr).map((e) => [e.field, e.expr]).sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0)));
    const handle = host.openForm({ title: "Effects of " + oneLine(r.ref), submitLabel: "Save", cls: "wide",
      note: "Fields it sets as it fires: each a CEL expression over the fields, self and event (the " + (r.tr.event || "") + " payload), all read before the transition. A machine's status field and identity fields cannot be set. No rows clears them.",
      fields: [{ name: "effects", label: "Effects (field = expression)", type: "custom", widget }],
      onSubmit: (v, { initial }) => {
        const nt = host.resolve(tt);
        if (!nt) return host.gone(tt);
        // Changed since the form opened (another tab): refused, showing
        // them now, rather than written over unseen.
        const now = effectsOf(nt.tr);
        if (JSON.stringify(now) !== wasKey) return { error: "The effects changed since the form opened; they are now: " + (now.length ? oneLine(effectsLine(now), 300) : "(none)") + ". Cancel and edit them again." };
        if (hidden > 0 && !dropped) return { error: "This transition has " + was.length + " effects and the editor shows " + limits.effects + ": drop the " + plural(hidden, "effect") + " not shown, or remove all, to save" };
        const bad = v.effects.find((e) => e.bad);
        if (bad) return { error: "the effect keyed " + oneLine(JSON.stringify(bad.field), 80) + " names no field: remove it (✕) to save" };
        const want = [];
        const names = new Set();
        for (const [k, e] of v.effects.entries()) {
          if (!e.field && !e.expr) continue;
          if (!e.field) return { error: "choose the field effect " + (k + 1) + " sets (↑↓), or remove it (✕)" };
          if (!e.expr) return { error: "give the effect on " + oneLine(e.field) + " an expression, or remove it (✕)" };
          let name = e.field;
          const cap = caps.get(e.field);
          if (cap) {
            const f = resolveIn(nt.o.fields, cap, "field");
            if (f.error) return { error: f.error };
            name = f.name;
          }
          if (!isFieldName(name)) return { error: "the effect keyed " + oneLine(JSON.stringify(name), 80) + " names no field: remove it (✕) to save" };
          if (names.has(name)) return { error: oneLine(name) + " is set twice: one effect per field" };
          names.add(name);
          want.push([name, e.expr]);
        }
        if (want.length > limits.effects) return { error: "a transition has at most " + limits.effects + " effects; this has " + want.length };
        if (!dropped && canon(v.effects) === canon(initial.effects)) {
          host.toast("The effects are unchanged");
          return true;
        }
        const key = trKey(nt.tr);
        const flags = [["--effects-clear"], ...want.map(([f, x]) => ["--effect", f + "=" + x])];
        return host.edit(cmd(["machine", "transition", "edit"], [nt.ref], flags), () => sel.transition(key));
      } });
    if (handle) {
      // The first row's expression when there are effects (as the guard
      // editor's), else the new row's field.
      const first = rows[0];
      if (first) (was.length && first.ex ? first.ex.input : first.input).focus();
      // The rows in view are checked now, the rest as they are scrolled
      // to.
      const box = list.closest(".fields") || list.closest("dialog");
      const vr = box ? box.getBoundingClientRect() : { top: 0, bottom: window.innerHeight };
      const top = Math.max(vr.top, 0);
      const bottom = Math.min(vr.bottom, window.innerHeight);
      for (const row of rows) {
        if (!row.ex || !row.ex.input.value.trim()) continue;
        const rr = row.el.getBoundingClientRect();
        if (rr.bottom > top && rr.top < bottom) row.ex.check();
        else seen.observe(row.el);
      }
    } else seen.disconnect();
    return handle;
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

  return { machineForm, stateForm, transitionForm, guardForm, effectsForm, renameForm, markState, remove };
}
