// The Rules workspace's main pane (rules.js is the workspace): the rule's
// tabs as the TUI's rules_view.go draws them, in HTML. Expression (the
// expression highlighted by the Go lexer's roles, read-only), Tests (the
// cases with their last current run, the add row, x's trace (rules-trace.js), S's proposal), Output
// (gen locate: where the rule appears in the generated files) and Links
// (the requirements it satisfies). Model text only through textContent
// (h, cell, oneLine, clean); lists windowed.
import { h, put, oneLine, clean, cell, windowed } from "./dom.js";
import { plural } from "./session.js";
import { payloadText, offer } from "./rules-edit.js";
import { sourcesBlock } from "./sources.js";
import { importOf, importMark } from "./imports.js";
import { whyBox, defaultNode } from "./rules-trace.js";
export { offer };

// ENF is each enforcement's glyph and sentence (the TUI's glyphs:
// native ✓, extension ~, docs ✎).
export const ENF = new Map([
  ["native", ["✓", "native: the generated schemas enforce it"]],
  ["extension", ["~", "extension: only x-domainforge aware generators enforce it"]],
  ["docs", ["✎", "docs only: written into descriptions; your code must implement it"]],
]);
export const enfGlyph = (enf) => (ENF.get(enf) || ENF.get("docs"))[0];


// locWhat says how a generated line carries the rule, from its pointer.
function locWhat(l) {
  const p = String(l.pointer || "");
  if (p.includes("/x-domainforge-rules")) return "x-domainforge-rules entry";
  if (p.includes("/x-domainforge-lifecycle")) return "x-domainforge-lifecycle transition";
  if (p.includes("/x-domainforge-transitions")) return "x-domainforge-transitions entry";
  if (p.endsWith("/description")) return "description line";
  if (p.includes("/required/")) return "required";
  if (p.includes("/properties/")) return "native keywords";
  return p;
}

export function viewsOf(host) {
  const { W } = host;

  // highlighted draws an expression in the lexer's role colours (only a
  // lex of exactly this text colours it; until it lands, plain).
  function highlighted(text) {
    const roles = host.rolesOf(text);
    const pre = h("pre", { class: "expr-view mono", role: "code", "aria-label": "expression" });
    if (!roles) return put(pre, clean(text));
    let i = 0;
    while (i < text.length) {
      const r = roles[i] || "0";
      let j = i + 1;
      while (j < text.length && (roles[j] || "0") === r) j++;
      put(pre, h("span", { class: "hl-" + r }, clean(text.slice(i, j))));
      i = j;
    }
    return pre;
  }

  const kv = (k, v, cls = "") => h("div", { class: "kv" }, h("span", { class: "k dim" }, k), cell(v, "v " + cls, 400));
  // satisfies is a rule's requirement links, an imported one marked (read-only).
  const satisfies = (r) => {
    const ids = r.requirements || [];
    if (!ids.length) return kv("Satisfies", "(none: L links one)");
    const parts = [];
    ids.forEach((id, i) => {
      if (i) parts.push(" ");
      parts.push(cell(id, "", 120));
      const imp = importOf(host.doc(), id);
      if (imp) parts.push(" ", importMark(imp));
    });
    return h("div", { class: "kv", id: "r-satisfies" }, h("span", { class: "k dim" }, "Satisfies"), h("span", { class: "v" }, parts));
  };

  // checkMark is what validate says of the expression: its type error,
  // else that it type-checks.
  function checkMark(e) {
    const te = host.entryProblems(e).find((p) => p.code === "rule.type_error");
    return te ? h("p", { class: "error-text check" }, "✖ ", cell(te.message, "", 400)) : h("p", { class: "good check" }, "✓ type-checks");
  }

  function expressionTab(e) {
    const out = [];
    if (e.kind === "field") {
      out.push(h("p", { class: "dim" }, "Constraints of " + oneLine(e.ref) + " (read-only here)"));
      out.push(h("ul", { class: "constraints mono" }, host.constraintParts(e.f).map((x) => h("li", {}, oneLine(x, 400)))));
      out.push(kv("Type", e.f.type || ""));
      out.push(h("p", { class: "dim" }, "Edit them in Domain › Fields: o opens the field there (esc comes back)."));
      out.push(...sourcesBlock(e.f, { head: "Sources of the field" }));
      return out;
    }
    if (e.kind === "guard") {
      out.push(h("p", { class: "dim" }, "Guard of " + oneLine(e.ref)));
      out.push(highlighted(e.tr.guard || ""), checkMark(e));
      out.push(kv("Event", (e.tr.event || "") + " (its payload is event)"), kv("Reads", "the fields, self and event"));
      out.push(h("p", { class: "dim" }, "e edits it (the guard editor Flows and the Lifecycle tab share); empty clears it."));
      out.push(...sourcesBlock(e.tr, { head: "Sources of the transition" }));
      return out;
    }
    const r = e.r;
    out.push(h("p", { class: "dim" }, "Expression"));
    if (r.expression) out.push(highlighted(r.expression), checkMark(e));
    else out.push(h("p", { class: "warn-t" }, "none: a rule in prose only — e adds a CEL expression"));
    out.push(kv("Message", r.message || "(none)"), kv("Severity", host.severity(e)), satisfies(r), kv("Cases", plural((r.tests || []).length, "case")));
    out.push(h("p", { class: "dim" }, "e edits (the expression is checked as you type; ↑↓ completes a field)"));
    out.push(...sourcesBlock(r));
    return out;
  }

  // runState is the Tests tab's line about the last run.
  function runState(run) {
    if (!run) return h("span", { class: "dim" }, "not run on this version — t runs them");
    if (run.running) return h("span", { class: "accent-t" }, "testing…");
    if (run.failure) return h("span", { class: "err-t" }, "✖ ", cell(run.failure, "", 200));
    if ((run.issues || []).length) return h("span", { class: "err-t" }, "✖ does not type-check: ", cell(run.issues[0].message, "", 200));
    const n = run.passed + run.failed;
    const txt = run.passed + "/" + n + " pass" + (run.unchecked ? " · " + run.unchecked + " not run: time ran out" : "");
    return h("span", { class: run.failed ? "err-t" : "good" }, (run.failed ? "✖ " : "✓ ") + txt);
  }

  function testsTab(e) {
    if (e.kind !== "rule") return [h("p", { class: "dim" }, "Only object rules have stored test cases. On the command line, domainforge rule test " + oneLine(e.ref) + " --payload '{…}' evaluates one.")];
    const r = e.r;
    const tests = r.tests || [];
    const run = host.runShown(r.id);
    const out = [h("div", { class: "tests-head" }, h("span", { class: "dim grow" }, plural(tests.length, "case") + " · t runs · S scaffolds · c adds"), runState(run))];
    const n = tests.length + 1;
    const on = W.focus === "main";
    const ul = h("ul", { class: "rows", role: "listbox", id: "rw-tests", tabindex: "0", "aria-label": "Test cases of " + oneLine(r.id) });
    const { start, rows } = windowed({
      n, cur: W.caseCur, win: W.caseWin,
      draw: (i) => {
        const sel = i === W.caseCur;
        const cls = "row case" + (sel ? (on ? " on" : " sel") : "");
        if (i === tests.length) {
          const li = h("li", { role: "option", id: "rc-" + i, "data-index": i, "data-key": "+c", "aria-selected": sel ? "true" : "false", class: cls }, h("span", { class: "dim grow" }, "+ add a test case (c)"));
          li.onclick = () => host.clickCase(i);
          return li;
        }
        const t = tests[i];
        const res = run && !run.running && i < (run.results || []).length ? run.results[i] : null;
        const glyph = res ? (res.ok ? h("span", { class: "good", "aria-label": "passed" }, "✓") : h("span", { class: "err-t", "aria-label": "failed" }, "✖")) : h("span", { class: "dim", "aria-hidden": "true" }, "·");
        const name = t.name ? t.name : "case " + (i + 1);
        const li = h("li", { role: "option", id: "rc-" + i, "data-index": i, "data-key": t.name ? "n:" + t.name : "#" + (i + 1), "aria-selected": sel ? "true" : "false", class: cls },
          h("div", { class: "case-line" }, glyph, cell(name, "strong grow", 120), h("span", { class: "dim" }, "expects " + oneLine(t.expect, 20) + (res ? " · got " + oneLine(res.result, 20) : ""))),
          cell(payloadText(t.payload, host.lossy()), "dim mono payload", 300),
          res && res.error ? h("div", { class: "err-t mono" }, cell(res.error, "", 400)) : null);
        li.setAttribute("aria-label", oneLine(name, 120) + ", expects " + oneLine(t.expect, 20) + (res ? ", got " + oneLine(res.result, 20) + (res.ok ? ", passed" : ", failed") : ""));
        li.onclick = () => host.clickCase(i);
        // Simplified: the case card's Why? (x on the case: its trace in a sheet).
        if (host.simple()) {
          const b = h("button", { type: "button", class: "btn small why-btn", id: "rc-why-" + i, "aria-label": "Why? " + oneLine(name, 120) }, "Why?");
          b.onclick = (ev) => {
            ev.stopPropagation();
            host.whyCase(i);
          };
          put(li.firstChild, b);
        }
        return li;
      },
    });
    W.caseWin = start;
    put(ul, rows);
    ul.setAttribute("aria-activedescendant", "rc-" + W.caseCur);
    out.push(ul);
    // Advanced: the trace of the case x asked about, under the cases
    // (Simplified shows it in a sheet: rules-simple.js).
    const s = host.simple() ? null : host.whyShown(e);
    if (s) out.push(h("div", { class: "proposal why-box", id: "rw-why", role: "region", "aria-label": "Why" }, whyBody(s, false)));
    out.push(...scaffoldLines(e));
    return out;
  }

  // whyBody is the trace of the case x (Why?) asked about: s is
  // host.whyShown's {w, run, res}; sheet: the Simplified sheet (the
  // decided nodes, a show-all toggle), else Advanced (every node, folds).
  function whyBody(s, sheet) {
    const { w, run, res } = s;
    const name = w.caseName ? w.caseName : "case " + (w.caseAt + 1);
    const head = h("p", { class: "why-head" }, h("b", {}, "Why? "), cell(name, "strong", 120),
      res ? h("span", { class: "dim" }, " · expects " + oneLine(res.expect, 20) + " · got " + oneLine(res.result, 20) + " ") : null,
      res ? (res.ok ? h("span", { class: "good", "aria-label": "passed" }, "✓") : h("span", { class: "err-t", "aria-label": "failed" }, "✖")) : null);
    if (!run || run.running) return [head, h("p", { class: "accent-t" }, "tracing…")];
    if (run.failure) return [head, h("p", { class: "err-t" }, "✖ ", cell(run.failure, "", 300))];
    if ((run.issues || []).length) return [head, h("p", { class: "err-t" }, "✖ does not type-check, so no case ran: ", cell(run.issues[0].message, "", 200))];
    if (!run.traced) return [head, h("p", { class: "dim" }, "These results have no trace: x traces them")];
    if (!res) return [head, h("p", { class: "warn-t" }, "Not run: the time budget ran out")];
    const nodes = (res.trace && res.trace.nodes) || [];
    return [head, ...whyBox({
      trace: res.trace, lossy: run.lossy, sel: w.sel || defaultNode(nodes), fold: w.fold, decidedOnly: sheet && !w.all,
      idp: sheet ? "rs-why" : "rw-why", roles: host.rolesOf,
      onSel: (id) => host.whySel(id), onFold: (id) => host.whyFold(id), onAll: () => host.whyAll(sheet, nodes),
      allLabel: sheet ? (w.all ? "Decided only" : "Show all") : w.fold.size ? "Expand all" : "Collapse all",
    })];
  }

  // scaffoldLines draw S's proposal: each sample, what the rule makes of
  // it, its payload and what it could not satisfy.
  function scaffoldLines(e) {
    const sc = host.scaffoldShown(e);
    if (!sc) return [];
    const box = h("div", { class: "proposal", id: "rw-proposal" });
    if (sc.busy) return [put(box, h("p", { class: "accent-t" }, "scaffolding samples…"))];
    if (!sc.out) return [put(box, h("p", { class: "err-t" }, "✖ ", cell(sc.err && sc.err[0] ? sc.err[0].message : "the proposal did not run", "", 400)))];
    put(box, h("p", {}, h("b", {}, "Proposed cases"), h("span", { class: "dim" }, " (S: from the field types and constraints) · a adds them")));
    const sample = (s, invalid) => {
      const { tick, why } = offer(s, invalid);
      const res = !tick ? h("span", { class: "warn-t" }, "the rule: " + oneLine(s.result, 20) + " — " + why + ": offered unticked")
        : s.result === "fail" && !invalid ? h("span", { class: "warn-t" }, "the rule: fail — " + why) : h("span", { class: "good" }, "the rule: " + oneLine(s.result, 20));
      put(box, h("div", { class: "sample", "data-sample": invalid ? "invalid" : "valid" }, h("div", { class: "case-line" }, cell(s.name, "strong grow", 120), res),
        cell(payloadText(s.payload), "dim mono payload", 600), s.violates ? h("div", { class: "dim" }, "breaks: ", cell(s.violates, "", 200)) : null,
        s.error ? h("div", { class: "err-t mono" }, cell(s.error, "", 400)) : null));
    };
    sample(sc.out.valid, false);
    if (sc.out.invalid) sample(sc.out.invalid, true);
    for (const n of sc.out.notes || []) put(box, h("p", { class: "warn-t" }, "⚠ ", cell(n, "", 400)));
    return [box];
  }

  function outputTab(e) {
    const out = [h("p", { class: "dim" }, "Where " + oneLine(e.id) + " appears in the generated files · enter opens one in Generate")];
    const o = host.outputShown(e);
    if (!o) return [...out, h("p", { class: "accent-t" }, "locating…")];
    if (o.error || !o.data) return [...out, h("p", { class: "err-t" }, "✖ ", cell(o.error || (o.problems[0] && o.problems[0].message) || "gen locate failed", "", 300))];
    const locs = o.data.locations || [];
    if (!locs.length) return [...out, h("p", { class: "dim" }, "No generated line comes from it — docs only, or no target enabled.")];
    const on = W.focus === "main";
    const ul = h("ul", { class: "rows", role: "listbox", id: "rw-out", tabindex: "0", "aria-label": "Generated lines from " + oneLine(e.id) });
    const { start, rows } = windowed({
      n: locs.length, cur: W.outRow, win: W.outWin,
      draw: (i) => {
        const l = locs[i];
        const sel = i === W.outRow;
        const head = i === 0 || locs[i - 1].file !== l.file ? h("div", { class: "file-head" }, cell(l.file, "strong", 200), h("span", { class: "dim" }, "  " + oneLine(l.target, 40))) : null;
        const at = String(l.from) + (l.to > l.from ? "-" + l.to : "");
        const li = h("li", { role: "option", id: "ro-" + i, "data-index": i, "aria-selected": sel ? "true" : "false", class: "row loc" + (sel ? (on ? " on" : " sel") : "") },
          head, h("div", { class: "case-line" }, h("span", { class: "mono" }, at), h("span", { class: "accent-t" }, oneLine(locWhat(l), 40)), cell(String(l.text || "").trim(), "dim mono grow", 200)));
        li.setAttribute("aria-label", oneLine(l.file) + " line " + at + ", " + oneLine(locWhat(l), 40));
        li.onclick = () => host.clickOut(i);
        return li;
      },
    });
    W.outWin = start;
    put(ul, rows);
    ul.setAttribute("aria-activedescendant", "ro-" + W.outRow);
    return [...out, ul];
  }

  function linksTab(e) {
    if (e.kind !== "rule") return [h("p", { class: "dim" }, "Only object rules (R-nnn) link requirements; " + oneLine(e.c.name + "." + e.o.name) + " itself links them in Domain (L on [2] Objects).")];
    const r = e.r;
    const reqs = r.requirements || [];
    const out = [h("p", { class: "dim" }, "Requirements " + oneLine(r.id) + " satisfies · L links one · d unlinks")];
    if (!reqs.length) return [...out, h("p", { class: "dim" }, "None yet: L links one.")];
    const byId = new Map(host.doc().requirements.map((q) => [q.id, q]));
    const on = W.focus === "main";
    const ul = h("ul", { class: "rows", role: "listbox", id: "rw-links", tabindex: "0", "aria-label": "Requirements " + oneLine(r.id) + " satisfies" });
    const { start, rows } = windowed({
      n: reqs.length, cur: W.linkCur, win: W.linkWin,
      draw: (i) => {
        const id = reqs[i];
        const q = byId.get(id);
        const sel = i === W.linkCur;
        const li = h("li", { role: "option", id: "rl-" + i, "data-index": i, "data-req": id, "aria-selected": sel ? "true" : "false", class: "row" + (sel ? (on ? " on" : " sel") : "") },
          cell(id, "strong", 40), q ? cell(q.title || "", "grow", 200) : importOf(host.doc(), id) ? h("span", { class: "grow" }, importMark(importOf(host.doc(), id))) : h("span", { class: "err-t grow" }, "✖ no such requirement"), h("span", { class: "dim" }, q ? oneLine(q.status || "", 20) : ""));
        li.onclick = () => host.clickLink(i);
        return li;
      },
    });
    W.linkWin = start;
    put(ul, rows);
    ul.setAttribute("aria-activedescendant", "rl-" + W.linkCur);
    return [...out, ul];
  }

  function body(e) {
    if (!e) return [h("p", { class: "dim" }, "No rule selected — n adds one; [1] picks a context or object.")];
    switch (host.shows()) {
      case "Tests": return testsTab(e);
      case "Output": return outputTab(e);
      case "Links": return linksTab(e);
    }
    return expressionTab(e);
  }

  // focusEl is the main pane's list for the tab shown (the focus goes
  // there), else the body.
  function focusEl() {
    const id = { Tests: "rw-tests", Output: "rw-out", Links: "rw-links" }[host.shows()];
    return (id && document.getElementById(id)) || null;
  }

  return { body, focusEl, offer, whyBody };
}
