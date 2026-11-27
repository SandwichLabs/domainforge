// The rule editor: the verbs on an object's rules, as the TUI's
// internal/tui/rules_edit.go has them, for the Rules workspace (and
// Domain's Rules tab, should the browser get one: it must call these, never
// a copy). One core op per action (one log line, one undo step), every
// write through the session's write and its blocked(). Each verb takes a
// capture by identity (the rule: its fragment and R-nnn; an object:
// objectOf's capture) and re-resolves it right before it sends (gone or
// ambiguous is refused with a notice and nothing sent), and a select
// callback that puts the caller's cursor on what the write made.
//
// Test runs are rule report (a read that reports every case's result as
// data, exit 0), stored per rule with the stamp of the snapshot they ran
// on (host.runs): shown only while that stamp is the snapshot's.
//
// host: {bridge, page, P (the session), doc(), openForm, confirm,
// edit(argv, select, opts), write, toast, render(), logRead(key, entry),
// runs: Map, removalLines}.
import { oneLine } from "./dom.js";
import { cmd, done, frag, pick, plural, quote, AMBIG, envOf, envExact, cancelled, changedSinceShown, bytes } from "./session.js";
import { problemText } from "./forms.js";
import { exprField } from "./expr.js";
import { picker } from "./picker.js";
import { limits } from "./limits.js";

// The severities (model.RuleSeverities), the expectations
// (model.RuleExpectations) and core's payload cap (also the bridge's
// per-argument cap, cliform.MaxLine: a payload over it is refused before
// it is sent) are Go's: limits.js.

// caseNameIsNumber is model.CaseNameIsNumber: after trimming, only the
// digits 0-9 (and at least one). Such a name would name a case by
// position. It trims what strings.TrimSpace trims, exactly (GO_SPACE:
// unicode.IsSpace, which JavaScript's \s is not: \s has U+FEFF and lacks
// U+0085); internal/model/testdata/names.json pins the two together.
const GO_SPACE = "\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000";
const GO_TRIM = new RegExp("^[" + GO_SPACE + "]+|[" + GO_SPACE + "]+$", "gu");
export function caseNameIsNumber(name) {
  const t = String(name ?? "").replace(GO_TRIM, "");
  return t !== "" && /^[0-9]+$/.test(t);
}

// caseRef names case i of tests as rule case edit|rm take it: its name,
// else its number (1 is the first).
export const caseRef = (t, i) => (t.name ? t.name : String(i + 1));

// trimAll trims what Go's strings.TrimSpace could trim: JavaScript's white
// space and U+0085 (a superset of unicode.IsSpace), so a name that might
// trim to a reference is never taken for one that cannot.
const trimAll = (t) => String(t ?? "").replace(/^[\s\u0085]+|[\s\u0085]+$/gu, "");

// caseRefOf is caseRef and whether it provably names case i as core's
// findCase resolves it: a name exactly first, then trimmed, then a number.
// A named case is named by its exact name, which works unless an earlier
// case has that name too (two with one name). An unnamed case's number
// works only when no other case is called that number, with or without
// white space around it (a name is matched first).
function caseRefOf(tests, i) {
  const ref = caseRef(tests[i], i);
  if (tests[i].name) {
    const twins = tests.filter((t) => t.name === ref).length;
    if (twins > 1) return { ref, ok: false, why: plural(twins, "case") + " are named \"" + oneLine(ref, 40) + "\": rule case edit and rm would act on the first of them; undo, or remove one from the command bar" };
    return { ref, ok: true };
  }
  for (let j = 0; j < tests.length; j++) {
    if (j !== i && tests[j].name && (tests[j].name === ref || trimAll(tests[j].name) === ref)) {
      return { ref, ok: false, why: "case " + (i + 1) + " has no name, and case " + (j + 1) + " is named \"" + oneLine(tests[j].name, 40) + "\", which is what rule case edit and rm would act on: give case " + (j + 1) + " another name first" };
    }
  }
  return { ref, ok: true };
}

// siblingNamed is the other case (not i) whose name is name, or is once
// trimmed: core refuses such a name (rule case add and edit), so the form
// does too. -1 when none.
function siblingNamed(tests, name, i) {
  if (!name) return -1;
  return tests.findIndex((t, j) => j !== i && t.name && (t.name === name || trimAll(t.name) === name));
}

// lossyIn says whether a payload holds a number the page cannot hold
// exactly: one the export's parse recorded (lossy, envExact), or an
// integer past 2^53 found by value. Such a payload is never sent back from
// the page (its edit would write the rounded number).
function lossyIn(v, lossy, depth = 0) {
  if (typeof v === "number") return Number.isInteger(v) && !Number.isSafeInteger(v);
  if (!v || typeof v !== "object" || depth > 64) return false;
  const m = lossy && lossy.get(v);
  if (m && m.size) return true;
  for (const x of Array.isArray(v) ? v : Object.values(v)) if (lossyIn(x, lossy, depth + 1)) return true;
  return false;
}

// payloadText is a case's payload as one line of JSON. A number the page
// cannot hold exactly is shown as written when the export's parse kept its
// text (lossy), else marked ≈ (its value is rounded).
const APPROX = "\u0000\u2248";
export function payloadText(p, lossy) {
  return jsonText(p || {}, lossy, "{}");
}

// jsonText is any value as one line of JSON, its numbers as payloadText
// shows them (a trace's values: rules-trace.js); bad is what a value JSON
// cannot write shows.
export function jsonText(p, lossy, bad = "") {
  try {
    const out = JSON.stringify(p, function (k, v) {
      if (typeof v !== "number") return v;
      const m = lossy && lossy.get(this);
      if (m && m.has(k) && typeof JSON.rawJSON === "function") return JSON.rawJSON(m.get(k));
      if ((m && m.has(k)) || (Number.isInteger(v) && !Number.isSafeInteger(v))) return APPROX + String(v);
      return v;
    });
    if (out === undefined) return bad;
    return out.replace(/"\\u0000\u2248([^"]*)"/g, "\u2248$1");
  } catch { return bad; }
}

// offer is how a scaffolded sample is offered as a case (the TUI's
// offer): ticked only when the rule does what the sample is for (passes
// the valid one, fails the invalid one), and why not otherwise.
export function offer(s, invalid) {
  if (s.result === "error") return { tick: false, why: "the rule cannot evaluate it" };
  if (invalid && s.result === "pass") return { tick: false, why: "the rule does not catch this" };
  if (!invalid && s.result === "fail") return { tick: true, why: "the rule fails a sample its types allow" };
  return { tick: true, why: "" };
}

// allRules lists every object rule of the snapshot with its place.
function allRules(doc) {
  const out = [];
  for (const c of doc.contexts || []) for (const o of c.objects || []) for (const r of o.rules || []) out.push({ c, o, r, objRef: c.name + "." + o.name });
  return out;
}

// ruleCap captures a rule by identity: its fragment, its ID and whether
// the fragment was shared (a copied file).
export function ruleCap(P, r) {
  return { kind: "rule", id: frag(r.meta), name: r.id, shared: P.shared(frag(r.meta)) };
}

// resolveRule finds a captured rule in the session's snapshot: {r, missed}
// with r = {c, o, r, objRef, ref} (ref: the R-nnn the CLI takes), null when
// it is gone or ambiguous (missed "ambiguous": a copy shares its fragment,
// or two rules have its ID, which no reference can tell apart).
function resolveRule(P, t) {
  if (!t) return { r: null, missed: "" };
  const xs = allRules(P.doc());
  const i = pick(xs, t, (x) => frag(x.r.meta), (x) => x.r.id);
  if (i === AMBIG) return { r: null, missed: "ambiguous" };
  if (i < 0) return { r: null, missed: "" };
  const x = xs[i];
  if (xs.filter((y) => y.r.id === x.r.id).length > 1) return { r: null, missed: "ambiguous" };
  return { r: { ...x, ref: x.r.id }, missed: "" };
}

// runOf is a rule report entry as a stored run.
// traced: the run asked for traces (x: rule report --trace), each result's
// trace then in results[i].trace; lossy: the numbers its parse could not
// hold exactly (envExact), for the trace's values.
export function runOf(stamp, rr, traced = false, lossy = null) {
  return { stamp, running: false, passed: rr.passed || 0, failed: rr.failed || 0, unchecked: rr.unchecked || 0,
    errored: (rr.issues || []).length > 0, results: rr.results || [], issues: rr.issues || [], failure: "", traced, lossy };
}

export function ruleEditor(host) {
  const { bridge, page, P } = host;
  let missed = "";
  const resolve = (t) => {
    const r = resolveRule(P, t);
    missed = r.missed;
    return r.r;
  };
  // gone refuses an action on a rule that left the snapshot (or cannot be
  // told apart from a copy).
  function gone(t) {
    const text = missed === "ambiguous"
      ? "rule " + oneLine(t.name) + " shares its identity or its ID with another rule (meta.duplicate_id or rule.duplicate_id: see ! problems): nothing was changed"
      : "rule " + oneLine(t.name) + " is gone (removed or changed since you chose it): nothing was changed";
    host.toast(text);
    host.render();
    return { error: text };
  }
  const objects = () => {
    const out = [];
    for (const c of host.doc().contexts || []) for (const o of c.objects || []) out.push({ c, o, ref: c.name + "." + o.name });
    return out;
  };
  const stamp = () => (P.S.snap && P.S.snap.stamp) || "";
  const lossyOf = () => (P.S.snap && P.S.snap.lossy) || null;
  const ruleScope = (co) => (co ? { doc: host.doc(), c: co.c, o: co.o } : null);

  // ruleForm adds a rule to an object: objCap's (the default, or the only
  // one with pickObj false), or one chosen from every object. The
  // expression is checked against the chosen object as it is typed (and
  // again when the object changes).
  function ruleForm(objCap, pickObj, sel) {
    const objs = objects();
    if (!objs.length) return host.toast("Add an object first: rules constrain an object's fields");
    let def = objCap ? P.findObject(objCap) : null;
    if (objCap && !def && !pickObj) return host.toast("object " + oneLine(objCap.ctxName + "." + objCap.name) + " is gone: nothing was changed");
    if (!def) def = objs[0];
    const caps = objs.map((x) => P.objectOf(x.c, x.o));
    const refs = objs.map((x) => x.ref);
    let handle = null;
    // chosen is the object the form names now, by identity.
    const chosen = () => {
      if (!pickObj) return P.findObject(objCap);
      const v = handle ? handle.inputs.object.value : def.ref;
      const i = refs.indexOf(v);
      return i < 0 ? null : P.findObject(caps[i]);
    };
    const ex = exprField({ bridge, page, scope: () => ruleScope(chosen()), check: { object: () => (chosen() || {}).ref || "" } });
    const fields = [];
    if (pickObj) fields.push({ name: "object", label: "Object", type: "select", value: def.ref, options: refs, hint: "the object whose fields the rule reads" });
    fields.push({ name: "expression", label: "Expression", type: "custom", widget: ex, focus: true },
      { name: "message", label: "Message", hint: "what it says, as people read it (shown when it is broken)" },
      { name: "severity", label: "Severity", type: "select", value: "error", options: limits.severities });
    handle = host.openForm({ title: pickObj ? "New rule" : "New rule of " + oneLine(def.ref), submitLabel: "Add", cls: "wide",
      note: "A CEL expression over the fields (size(name) > 0), what it says, or both. ↑↓ picks a completion; the expression is checked as you type.",
      fields,
      onSubmit: (v) => {
        const co = chosen();
        if (!co) return { error: "the object is gone (removed or renamed since the form opened, or a copy shares its identity): nothing was changed" };
        const expression = v.expression.trim();
        const message = v.message.trim();
        if (!expression && !message) return { error: "give the rule an expression, a message, or both" };
        const flags = [];
        if (expression) flags.push(["--expression", expression]);
        if (message) flags.push(["--message", message]);
        if (v.severity !== "error") flags.push(["--severity", v.severity]); // error is the default
        return host.edit(cmd(["rule", "add"], [co.ref], flags), (data) => {
          const id = String((data && data.element) || "").replace(/^rule /, "");
          sel({ id, objRef: co.ref });
        });
      } });
    if (handle && handle.inputs.object) handle.inputs.object.addEventListener("change", () => ex.recheck());
    return null;
  }

  // ruleEditForm edits a rule: its expression (highlighted, completed,
  // checked at once and as it is typed), message and severity; rule edit
  // with what changed. Refused at submit when the rule changed since the
  // form opened (another tab), showing what it is now.
  function ruleEditForm(t, sel) {
    const r = resolve(t);
    if (!r) return gone(t);
    // The editor is one line: an expression of several lines (a YAML
    // block) would be joined silently; such a rule is edited from the
    // command bar. Trailing newlines (a block scalar's) are not its own.
    if (/[\r\n]/.test((r.r.expression || "").replace(/[\r\n]+$/, ""))) {
      return host.toast(oneLine(r.ref) + "'s expression has more than one line, which this editor would join: edit it from the command bar, domainforge rule edit " + oneLine(r.ref) + " --expression '…'");
    }
    const was = { expression: r.r.expression || "", message: r.r.message || "", severity: r.r.severity || "error" };
    const ex = exprField({ bridge, page, value: was.expression, checkNow: true,
      scope: () => ruleScope(resolve(t)), check: { object: () => (resolve(t) || {}).objRef || "" } });
    host.openForm({ title: "Edit rule " + oneLine(r.ref) + " of " + oneLine(r.objRef), submitLabel: "Save", cls: "wide",
      note: "The expression is checked as you type (↑↓ picks a completion); empty makes it a rule in prose only.",
      fields: [{ name: "expression", label: "Expression", type: "custom", widget: ex },
        { name: "message", label: "Message", value: was.message },
        { name: "severity", label: "Severity", type: "select", value: was.severity, options: limits.severities }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const now = { expression: n.r.expression || "", message: n.r.message || "", severity: n.r.severity || "error" };
        const moved = Object.keys(was).find((k) => now[k] !== was[k]);
        if (moved) return { error: "The rule's " + moved + " changed since the form opened (it is " + (oneLine(now[moved], 200) || "empty") + " now): Cancel and edit it again" };
        const flags = [];
        if (v.expression.trim() !== initial.expression.trim()) flags.push(["--expression", v.expression.trim()]);
        if (v.message.trim() !== initial.message.trim()) flags.push(["--message", v.message.trim()]);
        if (v.severity !== initial.severity) flags.push(["--severity", v.severity]);
        if (!flags.length) {
          host.toast(oneLine(n.ref) + " is unchanged");
          return true;
        }
        return host.edit(cmd(["rule", "edit"], [n.ref], flags), () => sel({ id: n.r.id, objRef: n.objRef }));
      } });
    return null;
  }

  // caseForm adds a test case to a rule or, with i >= 0, edits case i
  // (rule case edit with what changed). A case named by its number is
  // guarded by the stamp of the snapshot it was shown from.
  function caseForm(t, i, sel) {
    const r = resolve(t);
    if (!r) return gone(t);
    const tests = r.r.tests || [];
    const tc = i >= 0 ? tests[i] : null;
    if (i >= 0 && !tc) return host.toast("Select a case: enter edits it");
    let ref = "";
    if (tc) {
      const c = caseRefOf(tests, i);
      if (!c.ok) return host.toast(c.why);
      ref = c.ref;
      // A number the page cannot hold exactly would be written back
      // rounded: such a payload is edited from the command bar.
      if (lossyIn(tc.payload, lossyOf())) {
        return host.toast("Case " + oneLine(ref, 40) + " of " + oneLine(r.ref) + " holds a number the page cannot hold exactly (an integer past 2^53, or a decimal no double is): edit it from the command bar, domainforge rule case edit " + oneLine(r.ref) + " " + quote(ref) + " --payload '…'");
      }
    }
    const shown = stamp();
    const payload = tc ? JSON.stringify(tc.payload || {}, null, 2) : "{}";
    host.openForm({ title: tc ? "Edit case " + oneLine(ref) + " of " + oneLine(r.ref) : "New test case of " + oneLine(r.ref), submitLabel: tc ? "Save" : "Add", cls: "wide",
      note: "The payload is the object's fields as JSON or YAML (at most 64 KiB); the rule should pass or fail it.",
      fields: [{ name: "payload", label: "Payload", type: "textarea", value: payload },
        { name: "expect", label: "Expect", type: "select", value: tc ? tc.expect : "pass", options: limits.expectations },
        { name: "name", label: "Name", value: tc ? tc.name || "" : "", hint: "optional; not a number (numbers name cases by position)" }],
      onSubmit: async (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const name = v.name.trim();
        if (caseNameIsNumber(name)) return { error: "a case's name may not be a number (" + oneLine(name, 40) + "): numbers name cases by their position; give it a word" };
        // Another case's name (or one with white space around it): core
        // refuses it, so does the form. The case itself is skipped: by its
        // name now, an unnamed one by its row (the stamp guards that).
        const now0 = n.r.tests || [];
        const self = !tc ? -1 : tc.name ? now0.findIndex((x) => x.name === tc.name) : i;
        const twin = name && (!tc || name !== (tc.name || "")) ? siblingNamed(now0, name, self) : -1;
        if (twin >= 0) return { error: "case " + (twin + 1) + " of " + oneLine(n.ref) + " is named \"" + oneLine(n.r.tests[twin].name, 40) + "\" already: give this one another name" };
        if (bytes(v.payload) > limits.payload) return { error: "the payload is " + bytes(v.payload) + " bytes: at most " + limits.payload + " (64 KiB)" };
        if (!tc) {
          const flags = [];
          if (v.payload.trim()) flags.push(["--payload", v.payload.trim()]);
          flags.push(["--expect", v.expect]);
          if (name) flags.push(["--name", name]);
          const at = (n.r.tests || []).length; // the new case goes last
          return host.edit(cmd(["rule", "case", "add"], [n.ref], flags), () => sel({ id: n.r.id, objRef: n.objRef, caseName: name, caseAt: at }));
        }
        // The case, again: by its name; an unnamed one by its number, which
        // the guard keeps to the snapshot it was shown from.
        const now = n.r.tests || [];
        if (tc.name && now.filter((x) => x.name === tc.name).length !== 1) return { error: "case " + oneLine(tc.name) + " of " + oneLine(n.ref) + " is gone (removed or renamed since the form opened): nothing was changed" };
        if (!tc.name && !shown) return { error: "this case has no name and the snapshot has no stamp, so it cannot be named safely: give it a name from the command bar" };
        const flags = [];
        if (v.payload !== initial.payload) flags.push(["--payload", v.payload.trim()]);
        if (v.expect !== initial.expect) flags.push(["--expect", v.expect]);
        if (v.name.trim() !== initial.name.trim()) flags.push(["--name", name]);
        if (!flags.length) {
          host.toast("The case is unchanged");
          return true;
        }
        const opts = tc.name ? {} : { guard: shown, guardShown: true };
        const res = await host.edit(cmd(["rule", "case", "edit"], [n.ref, ref], flags), () => sel({ id: n.r.id, objRef: n.objRef, caseName: name || "", caseAt: i }), opts);
        // Renumbered since it was shown: the list reloads (as removeCase
        // does), so what is shown is what a retry names.
        if (changedSinceShown(res)) P.reload();
        return res;
      } });
    return null;
  }

  // removeRule asks to remove a rule after its dry run, naming the test
  // cases that go with it.
  async function removeRule(t) {
    const r = resolve(t);
    if (!r) return gone(t);
    const what = "rule " + r.ref;
    const dry = await host.write(cmd(["rm"], [r.ref], [["--kind", "rule"], ["--dry-run"]]), { dryRun: true });
    if (dry.refused) return null;
    if (!dry.ok) return host.toast("Can't delete " + oneLine(what) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = host.removalLines(dry.data, dry.problems, [["test case", (r.r.tests || []).length]]);
    const yes = await host.confirm({ title: "Delete " + oneLine(what) + "?", lines, list, after, action: "Delete" });
    if (!yes) return host.toast("Kept " + oneLine(what));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await host.write(cmd(["rm"], [n.ref], [["--kind", "rule"], ["--yes"]]));
    if (res.ok) {
      host.toast(done("Deleted " + oneLine(what), res.problems));
      if (host.removed) host.removed();
    } else if (!res.refused) host.toast("Can't delete " + oneLine(what) + ": " + oneLine(problemText(res.problems)));
    host.render();
    return null;
  }

  // removeCase asks to remove case i of a rule. A case has no identity but
  // its name (else its number), so the removal holds only while the
  // project is as it was when the row was shown: the dry run and the write
  // carry the snapshot's stamp as a guard (page.changed_since_shown).
  async function removeCase(t, i) {
    const r = resolve(t);
    if (!r) return gone(t);
    const tests = r.r.tests || [];
    const tc = tests[i];
    if (!tc) return host.toast("Select a case: d deletes it");
    const c = caseRefOf(tests, i);
    if (!c.ok) return host.toast(c.why);
    const shown = stamp();
    if (!shown) return host.toast("The snapshot has no stamp, so the case cannot be named safely: remove it from the command bar");
    const what = tc.name ? "case " + c.ref + " of " + r.ref : "case " + (i + 1) + " of " + r.ref + " (" + oneLine(payloadText(tc.payload, lossyOf()), 80) + ")";
    const guard = { guard: shown, guardShown: true };
    const dry = await host.write(cmd(["rule", "case", "rm"], [r.ref, c.ref], [["--dry-run"]]), { dryRun: true, ...guard });
    if (dry.refused) return null;
    if (!dry.ok) {
      host.toast((changedSinceShown(dry) ? "Can't delete " + oneLine(what) + ": the project changed since it was shown; nothing was written: look again (the list reloads), then retry" : "Can't delete " + oneLine(what) + ": " + oneLine(problemText(dry.problems))));
      if (changedSinceShown(dry)) P.reload();
      return null;
    }
    const { lines, list, after } = host.removalLines(dry.data, dry.problems);
    const yes = await host.confirm({ title: "Delete " + oneLine(what) + "?", lines: [...lines.filter((l) => l !== "Nothing else refers to it."), "Its payload: " + oneLine(payloadText(tc.payload, lossyOf()), 200)], list, after, action: "Delete" });
    if (!yes) return host.toast("Kept " + oneLine(what));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await host.write(cmd(["rule", "case", "rm"], [n.ref, c.ref], [["--yes"]]), guard);
    if (res.ok) host.toast(done("Deleted " + oneLine(what), res.problems));
    else if (!res.refused) {
      host.toast(changedSinceShown(res) ? "Can't delete " + oneLine(what) + ": the project changed since it was shown; nothing was written: look again, then retry" : "Can't delete " + oneLine(what) + ": " + oneLine(problemText(res.problems)));
      if (changedSinceShown(res)) P.reload();
    }
    host.render();
    return null;
  }

  // acceptForm accepts a proposal (sc: rule scaffold's data for the rule,
  // with the stamp it ran on) through a form: a box and an expectation per
  // sample, ticked only when the rule does what the sample is for (offer);
  // one rule case add --case … --case … (one write, one undo step, all or
  // none). sel({id, objRef, caseName, caseAt}) after the write.
  function acceptForm(t, sc, sel) {
    const id = sc.id;
    const st = sc.stamp;
    const cands = [{ s: sc.out.valid, invalid: false }];
    if (sc.out.invalid) cands.push({ s: sc.out.invalid, invalid: true });
    const fields = [];
    cands.forEach((c, i) => {
      const { tick, why } = offer(c.s, c.invalid);
      fields.push({ name: "add" + i, label: "Add " + oneLine(c.s.name, 80) + (why ? " (" + why + ")" : ""), type: "checkbox", value: tick },
        { name: "expect" + i, label: "it expects", type: "select", value: c.s.result === "error" ? "fail" : c.s.result, options: limits.expectations });
    });
    return host.openForm({ title: "Scaffolded cases of " + oneLine(id), submitLabel: "Add the ticked ones", cls: "wide",
      note: "Each sample is offered with what the rule makes of it now; a sample is ticked only when the rule does what it is for. The ticked ones are added in one write: all or none.",
      fields,
      onSubmit: (v) => {
        if (st !== stamp()) return { error: "The project changed since the proposal: Cancel, then S again" };
        const n = resolve(t);
        if (!n) return gone(t);
        const picked = cands.filter((c, i) => v["add" + i]);
        if (!picked.length) {
          host.toast("Nothing ticked: no case added");
          return true;
        }
        if (picked.some((c) => lossyIn(c.s.payload, null))) return { error: "a sample holds a number the page cannot hold exactly: add it from the command bar" };
        const adds = picked.map((c) => JSON.stringify({ name: c.s.name, expect: v["expect" + cands.indexOf(c)], payload: c.s.payload || {} }));
        if (adds.some((a) => bytes(a) > limits.payload)) return { error: "a sample is over 64 KiB: add it from the command bar" };
        const at = (n.r.tests || []).length;
        return host.edit(cmd(["rule", "case", "add"], [n.ref], adds.map((a) => ["--case", a])), () => sel({ id: n.r.id, objRef: n.objRef, caseName: picked[0].s.name, caseAt: at }));
      } });
  }

  // linkForm links the rule to a requirement it does not link yet (a
  // picker; rule link: a delta, the others stay). sel(req) after.
  function linkForm(t, sel) {
    const r = resolve(t);
    if (!r) return gone(t);
    const have = new Set(r.r.requirements || []);
    const reqs = host.doc().requirements.filter((q) => !have.has(q.id));
    if (!reqs.length) return host.toast("No requirement left to link: Domain's [4] adds one");
    const choices = reqs.map((q) => q.id + "  " + oneLine(q.title || "", 120));
    const pk = picker({ what: "requirement", choices, create: false, value: choices[0], lead: "satisfies" });
    return host.openForm({ title: "Link " + oneLine(r.ref) + " to a requirement", submitLabel: "Link",
      note: "Type to filter; ↑↓ picks. One link is added (rule link); the others stay.",
      fields: [{ name: "req", label: "Satisfies", type: "custom", widget: pk }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const req = String(v.req || "").split(" ")[0];
        if (!req) return { error: pk.missing() };
        if (!host.doc().requirements.some((q) => q.id === req)) return { error: "requirement " + oneLine(req) + " is gone (removed since the form opened): nothing was changed" };
        return host.edit(cmd(["rule", "link"], [n.ref, req]), () => sel(req));
      } });
  }

  // unlink removes the rule's link to req after a confirm naming it
  // (Cancel first; rule unlink: a delta).
  async function unlink(t, req) {
    const r = resolve(t);
    if (!r) return gone(t);
    const q = host.doc().requirements.find((x) => x.id === req);
    const what = q ? oneLine(q.title || "") : "a requirement that is not in the project (the link dangles)";
    const yes = await host.confirm({ title: "Unlink " + oneLine(r.ref) + " from " + oneLine(req) + "?", action: "Unlink",
      lines: [oneLine(r.ref) + " will no longer say it satisfies " + oneLine(req) + ": " + what + ".", "The rule and the requirement stay."] });
    if (!yes) return host.toast("Kept the link");
    const n = resolve(t);
    if (!n) return gone(t);
    if (!(n.r.requirements || []).includes(req)) return host.toast(oneLine(n.ref) + " no longer links " + oneLine(req) + ": nothing was changed");
    const res = await host.write(cmd(["rule", "unlink"], [n.ref, req]));
    if (res.ok) host.toast(done("Unlinked " + oneLine(n.ref) + " from " + oneLine(req), res.problems));
    else if (!res.refused) host.toast("Can't unlink: " + oneLine(problemText(res.problems)));
    host.render();
    return null;
  }

  // ---- test runs (rule report: reads, latest wins) --------------------------

  let testRead = null; // {id, token}
  let token = 0;
  // cancelTest drops the run in flight (a newer one, a write about to
  // queue): its rules are no longer "running".
  function cancelTest() {
    if (!testRead) return;
    bridge.send("cancel", { target: testRead.id });
    for (const [id, run] of host.runs) if (run.running && run.token === testRead.token) host.runs.delete(id);
    testRead = null;
  }

  // report runs rule report (argv's flags) and stores each rule's result
  // for the stamp it ran on; ids are the rules it marks as running.
  function report(flags, ids, summarise, traced = false) {
    cancelTest();
    const st = stamp();
    const tk = ++token;
    for (const id of ids) host.runs.set(id, { stamp: st, running: true, token: tk, traced });
    // stamp: results are kept with the stamp of the files the run loaded.
    const { id, done: reply } = bridge.start("run", { argv: ["--json", ...cmd(["rule", "report"], [], traced ? [...flags, ["--trace"]] : flags)], files: {}, stamp: true });
    testRead = { id, token: tk, traced };
    page.busy++;
    host.render();
    reply.then((res) => {
      if (!testRead || testRead.id !== id) return;
      testRead = null;
      // A trace's values are shown as written (envExact keeps the source
      // text of a number the page cannot hold exactly).
      const { env, lossy } = traced ? envExact(res) : { env: envOf(res), lossy: null };
      for (const [rid, run] of host.runs) if (run.running && run.token === tk) host.runs.delete(rid);
      if (cancelled(env)) return;
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      if (!env || !env.ok) {
        const msg = problemText((env && env.problems) || [{ severity: "error", message: res.error || res.stderr || "rule report failed" }]);
        for (const rid of ids) host.runs.set(rid, { stamp: st, running: false, errored: true, failure: msg, results: [], issues: [], passed: 0, failed: 0, unchecked: 0 });
        host.logRead("rules:report", { shown, exit: res.exit || 1, summary: msg });
        host.toast("Can't run the tests: " + oneLine(msg));
        return;
      }
      const ran = (typeof res.stamp === "string" && res.stamp) || st;
      for (const rr of env.data.rules || []) host.runs.set(rr.rule, runOf(ran, rr, traced, lossy));
      const d = env.data;
      host.logRead("rules:report", { shown, exit: 0, summary: plural((d.rules || []).length, "rule") + ": " + d.passed + " passed, " + d.failed + " failed" + (d.broken ? ", " + d.broken + " do not type-check" : "") + (d.unchecked ? ", " + d.unchecked + " not run" : "") });
      host.toast(summarise(d));
    }).finally(() => {
      page.busy--;
      host.render();
    });
  }

  // testRule is t: rule report --rule R-nnn; the result is the rule's, for
  // the snapshot it ran on (a change since makes it stale, not shown).
  function testRule(t) {
    const r = resolve(t);
    if (!r) return gone(t);
    const id = r.r.id;
    if (!(r.r.expression || "")) return host.toast(id + " is a rule in prose only: there is nothing to test");
    if (!(r.r.tests || []).length) return host.toast(id + " has no test cases yet: c adds one, S scaffolds two");
    report([["--rule", id]], [id], () => runSummary(id, host.runs.get(id)));
    return null;
  }

  // traceRule is x: rule report --rule R-nnn --trace, stored as t stores
  // its run (traced: each result carries its trace); summarise(run) is the
  // toast, asked after the run is stored.
  function traceRule(t, summarise) {
    const r = resolve(t);
    if (!r) return gone(t);
    const id = r.r.id;
    report([["--rule", id]], [id], () => summarise(host.runs.get(id)), true);
    return null;
  }

  // testAll is T: rule report over every rule, each result stored as t
  // stores it.
  function testAll() {
    const ids = allRules(host.doc()).filter((x) => (x.r.expression || "") && (x.r.tests || []).length).map((x) => x.r.id);
    if (!ids.length) return host.toast("No rule has test cases yet: c on a rule's Tests tab adds one, S scaffolds two");
    report([], ids, (d) => {
      let msg = "✓ " + plural((d.rules || []).length, "rule") + ": " + d.passed + " cases passed, " + d.failed + " failed";
      if (d.failed > 0 || d.broken > 0) msg = "Ran " + plural((d.rules || []).length, "rule") + ": " + d.passed + " cases passed, " + d.failed + " failed, " + d.broken + " do not type-check (marked in [2])";
      else if (d.unchecked > 0) msg = "Ran " + plural((d.rules || []).length, "rule") + ": " + d.passed + " cases passed, " + d.failed + " failed";
      if (d.unchecked > 0) msg += ", " + d.unchecked + " not run (time ran out)";
      return msg;
    });
    return null;
  }

  // runSummary is a run's toast: ✓ only when every case ran and passed.
  function runSummary(id, run) {
    if (!run) return "Ran " + id;
    if (run.failure) return "Can't run " + id + ": " + oneLine(run.failure);
    const counts = run.passed + " passed, " + run.failed + " failed" + (run.unchecked ? ", " + run.unchecked + " not run (time ran out)" : "");
    if (run.issues.length) return id + " does not type-check: no case ran (its Expression tab shows why)";
    if (run.failed > 0) return "Ran " + id + ": " + counts + " (its Tests tab shows which)";
    if (run.unchecked > 0) return "Ran " + id + ": " + counts;
    return "✓ " + id + ": " + counts;
  }

  // runShown is a rule's last run when it is for the current snapshot.
  function runShown(id) {
    const run = host.runs.get(id);
    return run && run.stamp === stamp() ? run : null;
  }

  return { resolve, gone, get missed() { return missed; }, ruleForm, ruleEditForm, caseForm, removeRule, removeCase, acceptForm, linkForm, unlink, testRule, testAll, traceRule, runShown, cancelTest, get testing() { return !!testRead; }, get tracing() { return !!testRead && testRead.traced; } };
}
