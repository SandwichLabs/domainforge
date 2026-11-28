// The Rules workspace's reads (docs/playground.md, Rules reads): x's
// trace of one case (rule test --trace), S's proposal (rule scaffold),
// the Output tab's locations (gen locate) and the Go lexer's roles. Each
// keeps its state on the workspace's W; rules.js passes its host.
import { cmd, envOf, envExact, cancelled, bytes, frag } from "./session.js";
import { problemText } from "./forms.js";
import { oneLine } from "./dom.js";
import { lossyIn, payloadText } from "./rules-edit.js";
import { limits } from "./limits.js";

// readsOf is the reads on host: {W, P, bridge, page, ctx, toast, render,
// stamp, entry, shows, visible, holding, ruleOnly, resolve, gone, tabs,
// simple, openWhy}.
export function readsOf(host) {
  const { W, P, bridge, page, ctx, toast, stamp, entry, shows, visible, holding, ruleOnly, resolve, gone, simple } = host;
  const TABS = host.tabs;
  const render = () => host.render();
  const RS = { openWhy: () => host.openWhy() };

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

  return { why, cancelWhy, whyShown, whySel, whyFold, whyAll, whyCase, whyClosed, scaffold, cancelScaffold, scaffoldShown, rolesOf, outputShown, wants };
}
