// The Flows workspace's verbs (flows.js has the workspace): new, edit, rename and delete of states, transitions,
// flows, steps and failures, the step and failure forms, and o (to Domain). Every write through the host's edit and write.
import { oneLine } from "./dom.js";
import { confirm, problemText } from "./forms.js";
import { frag, cmd, pick, done } from "./session.js";
import { removalLines, trKey } from "./lifecycle.js";
import { picker } from "./picker.js";
import { hostOf } from "./layout.js";

const NONE = "(none)";

export function editsOf(host) {
  host = hostOf("flows-edit", host); // a missing name throws, naming the part
  const { ctx, P, W, doc, openForm, toast, machine, flow, inLane, machCap, flowCap, target, resolve, failureArg, label, gone, write, edit, LC, lcSel, render, focusPanel } = host;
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

  return { newItem, addFrom, guard, effects, mark, rename, remove, editStep, failureForm, toDomain };
}
