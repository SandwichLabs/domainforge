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
import { cmd, done, frag, pick, plural, AMBIG, envOf, cancelled } from "./session.js";
import { problemText } from "./forms.js";
import { exprField } from "./expr.js";

export const SEVERITIES = ["error", "warning", "info"]; // model.RuleSeverities
export const EXPECTS = ["pass", "fail"]; // model.RuleExpectations
// MAX_PAYLOAD is core's payload cap and the bridge's per-argument cap
// (cliform.MaxLine): a payload over it is refused before it is sent.
export const MAX_PAYLOAD = 64 << 10;
export const CHANGED_SINCE_SHOWN = "page.changed_since_shown";

const bytes = (s) => new TextEncoder().encode(s).length;

// caseNameIsNumber is model.CaseNameIsNumber: after trimming, only the
// digits 0-9 (and at least one). Such a name would name a case by
// position.
export function caseNameIsNumber(name) {
  const t = String(name ?? "").replace(/^[\s\u0085]+|[\s\u0085]+$/gu, "");
  return t !== "" && /^[0-9]+$/.test(t);
}

// caseRef names case i of tests as rule case edit|rm take it: its name,
// else its number (1 is the first).
export const caseRef = (t, i) => (t.name ? t.name : String(i + 1));

// caseRefOf is caseRef and whether it names case i: an unnamed case's
// number names another case when a sibling is called that number (written
// by hand: the commands refuse such names), since a name is matched first;
// a name two cases share names only the first.
export function caseRefOf(tests, i) {
  const ref = caseRef(tests[i], i);
  if (tests[i].name) {
    // Two cases with one name (written by hand): the name names the first,
    // so neither can be told apart.
    const twins = tests.filter((t) => t.name === ref).length;
    if (twins > 1) return { ref, ok: false, why: plural(twins, "case") + " are named \"" + oneLine(ref, 40) + "\": rule case edit and rm would act on the first of them; rename one in the file first" };
    return { ref, ok: true };
  }
  for (let j = 0; j < tests.length; j++) {
    if (j !== i && tests[j].name === ref) {
      return { ref, ok: false, why: "case " + (i + 1) + " has no name, and case " + (j + 1) + " is named \"" + oneLine(ref, 40) + "\", which is what rule case edit and rm would act on: give case " + (j + 1) + " a name first" };
    }
  }
  return { ref, ok: true };
}

// payloadText is a case's payload as one line of JSON.
export function payloadText(p) {
  try { return JSON.stringify(p || {}); } catch { return "{}"; }
}

// allRules lists every object rule of the snapshot with its place.
export function allRules(doc) {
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
export function resolveRule(P, t) {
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
export function runOf(stamp, rr) {
  return { stamp, running: false, passed: rr.passed || 0, failed: rr.failed || 0, unchecked: rr.unchecked || 0,
    errored: (rr.issues || []).length > 0, results: rr.results || [], issues: rr.issues || [], failure: "" };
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
      { name: "severity", label: "Severity", type: "select", value: "error", options: SEVERITIES });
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
    const was = { expression: r.r.expression || "", message: r.r.message || "", severity: r.r.severity || "error" };
    const ex = exprField({ bridge, page, value: was.expression, checkNow: true,
      scope: () => ruleScope(resolve(t)), check: { object: () => (resolve(t) || {}).objRef || "" } });
    host.openForm({ title: "Edit rule " + oneLine(r.ref) + " of " + oneLine(r.objRef), submitLabel: "Save", cls: "wide",
      note: "The expression is checked as you type (↑↓ picks a completion); empty makes it a rule in prose only." + (/[\r\n]/.test(was.expression) ? " Its lines are shown on one line; unchanged, it is not sent." : ""),
      fields: [{ name: "expression", label: "Expression", type: "custom", widget: ex },
        { name: "message", label: "Message", value: was.message },
        { name: "severity", label: "Severity", type: "select", value: was.severity, options: SEVERITIES }],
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
    }
    const shown = stamp();
    const payload = tc ? JSON.stringify(tc.payload || {}, null, 2) : "{}";
    host.openForm({ title: tc ? "Edit case " + oneLine(ref) + " of " + oneLine(r.ref) : "New test case of " + oneLine(r.ref), submitLabel: tc ? "Save" : "Add", cls: "wide",
      note: "The payload is the object's fields as JSON or YAML (at most 64 KiB); the rule should pass or fail it.",
      fields: [{ name: "payload", label: "Payload", type: "textarea", value: payload },
        { name: "expect", label: "Expect", type: "select", value: tc ? tc.expect : "pass", options: EXPECTS },
        { name: "name", label: "Name", value: tc ? tc.name || "" : "", hint: "optional; not a number (numbers name cases by position)" }],
      onSubmit: (v, { initial }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const name = v.name.trim();
        if (caseNameIsNumber(name)) return { error: "a case's name may not be a number (" + oneLine(name, 40) + "): numbers name cases by their position; give it a word" };
        if (bytes(v.payload) > MAX_PAYLOAD) return { error: "the payload is " + bytes(v.payload) + " bytes: at most " + MAX_PAYLOAD + " (64 KiB)" };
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
        return host.edit(cmd(["rule", "case", "edit"], [n.ref, ref], flags), () => sel({ id: n.r.id, objRef: n.objRef, caseName: name || "", caseAt: i }), opts);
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
    const what = tc.name ? "case " + c.ref + " of " + r.ref : "case " + (i + 1) + " of " + r.ref + " (" + oneLine(payloadText(tc.payload), 80) + ")";
    const guard = { guard: shown, guardShown: true };
    const changed = (ps) => ps.some((p) => p.code === CHANGED_SINCE_SHOWN);
    const dry = await host.write(cmd(["rule", "case", "rm"], [r.ref, c.ref], [["--dry-run"]]), { dryRun: true, ...guard });
    if (dry.refused) return null;
    if (!dry.ok) {
      host.toast((changed(dry.problems) ? "Can't delete " + oneLine(what) + ": the project changed since it was shown; nothing was written: look again (the list reloads), then retry" : "Can't delete " + oneLine(what) + ": " + oneLine(problemText(dry.problems))));
      if (changed(dry.problems)) P.reload();
      return null;
    }
    const { lines, list, after } = host.removalLines(dry.data, dry.problems);
    const yes = await host.confirm({ title: "Delete " + oneLine(what) + "?", lines: [...lines.filter((l) => l !== "Nothing else refers to it."), "Its payload: " + oneLine(payloadText(tc.payload), 200)], list, after, action: "Delete" });
    if (!yes) return host.toast("Kept " + oneLine(what));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await host.write(cmd(["rule", "case", "rm"], [n.ref, c.ref], [["--yes"]]), guard);
    if (res.ok) host.toast(done("Deleted " + oneLine(what), res.problems));
    else if (!res.refused) {
      host.toast(changed(res.problems) ? "Can't delete " + oneLine(what) + ": the project changed since it was shown; nothing was written: look again, then retry" : "Can't delete " + oneLine(what) + ": " + oneLine(problemText(res.problems)));
      if (changed(res.problems)) P.reload();
    }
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
  function report(flags, ids, summarise) {
    cancelTest();
    const st = stamp();
    const tk = ++token;
    for (const id of ids) host.runs.set(id, { stamp: st, running: true, token: tk });
    const { id, done: reply } = bridge.start("run", { argv: ["--json", ...cmd(["rule", "report"], [], flags)], files: {} });
    testRead = { id, token: tk };
    page.busy++;
    host.render();
    reply.then((res) => {
      if (!testRead || testRead.id !== id) return;
      testRead = null;
      const env = envOf(res);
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
      for (const rr of env.data.rules || []) host.runs.set(rr.rule, runOf(st, rr));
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

  return { resolve, gone, get missed() { return missed; }, ruleForm, ruleEditForm, caseForm, removeRule, removeCase, testRule, testAll, runShown, cancelTest, get testing() { return !!testRead; } };
}
