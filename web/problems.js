// The problems list and its quick fixes, shared by every workspace (! and
// the header's counts open it; docs/playground.md, Quick fixes): where a
// problem's element is (locate), the jump there (jumpTo), the list, and
// the TUI's quickFixFor (fixOf, quickFix; the palette's fixEntries). It
// works on Domain's state: D is Domain's host (domain.js), called late
// (via); ctx is Domain's ctx from app.js (switchTo, genFindings, openLint,
// rulesProblem, flowsProblem, swallow, runLine, notice).
import { h, put, fill, oneLine, cell, $ } from "./dom.js";
import { simple } from "./domain-simple.js";
import { panel, problemText } from "./forms.js";
import { IGNORED, frag, uriFrag, cmd, cliOf, done } from "./session.js";
import { trKey } from "./lifecycle.js";
import { via } from "./workspace.js";

export function problemsOf(D) {
  const { S, P, ctx, page, fieldBy, TABS, KIND_OF } = D;
  const { doc, shared, resolve, gone, toast, render, restore, focusMain, quietFocus, editItem, renameItem, newTerm, lcSelect, lcGuard, lcEffects, write, blocked } = via(D, ["doc", "shared", "resolve", "gone", "toast", "render", "restore", "focusMain", "quietFocus", "editItem", "renameItem", "newTerm", "lcSelect", "lcGuard", "lcEffects", "write", "blocked"]);

  // problemList draws problems as rows (the main pane's too); with jump,
  // each row is a button that goes to the element, shows its quick fix
  // (fixes) and remembers its problem (rowProblem: . acts on the row's own
  // problem, never an index).
  const rowProblem = new WeakMap();
  const rowSig = new WeakMap(); // the row's button -> the fix it showed (fixSig)
  function problemList(ps, jump = false, fixes = false) {
    if (!ps.length) return h("p", { class: "muted" }, "No problems.");
    const ul = h("ul", { class: "problems" });
    for (const p of ps.slice(0, 200)) {
      const li = h("li", { class: p.severity, "data-code": p.code });
      const glyph = p.severity === "error" ? "✖" : p.severity === "warning" ? "⚠" : "ℹ";
      const text = [h("span", { class: "sev", "aria-label": p.severity }, glyph), " ", cell(p.message, "", 400), p.location ? h("span", { class: "dim" }, "  " + oneLine(p.location, 120)) : null];
      let sig = "";
      if (fixes) {
        const fx = fixOf(p);
        sig = fixSig(fx);
        if (fx.hint) text.push(h("span", { class: "fix" }, "fix: " + oneLine(fx.hint, 300)));
      }
      if (jump) {
        const b = h("button", { type: "button", class: "plainrow" }, text);
        b.onclick = () => jump(p);
        rowProblem.set(b, p);
        rowSig.set(b, sig);
        put(li, b);
      } else put(li, ...text);
      put(ul, li);
    }
    if (ps.length > 200) put(ul, h("li", { class: "dim" }, "and " + (ps.length - 200) + " more"));
    return ul;
  }

  // ---- locate and jump --------------------------------------------------

  // locate finds a problem's element: by its URI's fragment when exactly
  // one element has it; else (none, or a copy shares it) by the element
  // its location names in parentheses, context-qualified first
  // (Ordering.Order.total), then bare (Order.total) only when exactly one
  // element in the project has that name. Ambiguous is null: never a guess
  // across contexts.
  // accept, when given, keeps only the candidates of the kinds a caller
  // can act on (a quick fix on an object never lands on a context, a term
  // or a requirement that happens to share its name).
  function locate(p, accept = null) {
    const f = uriFrag(p.uri);
    let elem = "";
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    if (m) elem = m[1];
    if (String(p.uri || "").includes("/requirements/")) elem = p.uri.slice(p.uri.lastIndexOf("/") + 1);
    const d = doc();
    const reqs = d.requirements.filter((q) => elem && elem === q.id);
    if (reqs.length === 1 && (!accept || accept({ p: "reqs" }))) return { p: "reqs", sel: { id: reqs[0].id, name: reqs[0].id } };
    let all = [];
    for (const t of d.glossary) all.push({ frag: frag(t.meta), at: { p: "terms", sel: { id: frag(t.meta), name: t.name } } });
    for (const c of d.contexts) {
      const cs = { id: frag(c.meta), name: c.name };
      all.push({ frag: cs.id, qual: c.name, bare: c.name, at: { p: "contexts", sel: cs } });
      for (const o of c.objects || []) {
        const at = { p: "objects", ctx: cs, sel: { id: frag(o.meta), name: o.name } };
        all.push({ frag: at.sel.id, qual: c.name + "." + o.name, bare: o.name, at });
        for (const fl of o.fields || []) {
          all.push({ frag: frag(fl.meta), qual: c.name + "." + o.name + "." + fl.name, bare: o.name + "." + fl.name, at: { ...at, field: { id: frag(fl.meta), name: fl.name } } });
        }
      }
    }
    if (accept) all = all.filter((x) => accept(x.at));
    let pool = f ? all.filter((x) => x.frag === f) : [];
    if (pool.length === 1) return pool[0].at;
    if (!pool.length) pool = all;
    if (!elem) return null;
    for (const k of ["qual", "bare"]) {
      const hit = pool.filter((x) => x[k] === elem);
      if (hit.length === 1) return hit[0].at;
      if (hit.length > 1) return null;
    }
    return null;
  }

  function jumpTo(at) {
    if (at.ctx) S.sel.contexts = at.ctx;
    S.sel[at.p] = at.sel;
    S.last = at.p;
    S.focus = at.p;
    S.filter[at.p] = "";
    if (at.ctx) S.filter.contexts = "";
    if (at.field) {
      if (S.fieldObj) fieldBy.set(S.fieldObj, S.field); // the object left keeps its row
      S.field = at.field;
      S.fieldObj = at.sel.id || at.ctx.name + "." + at.sel.name;
      S.tab.object = TABS.object.indexOf("Fields");
      if (D.SM) S.stab = ""; // Simplified's own view gives way to Fields
      S.focus = "main";
    }
    restore();
    if (D.SM) D.SM.jumped(); // Simplified: a jump lands on the detail
    render();
    if (S.focus === "main") focusMain();
    else quietFocus($("l-" + S.focus));
  }

  // toDomain shows Domain before a jump or a fix lands there, when the
  // list was opened in another workspace (! is global): esc in Domain then
  // goes back to it.
  function toDomain() {
    if (page.workspace !== "domain") ctx.switchTo("domain", page.workspace);
  }

  // The problems list (! in every workspace, and the header's counts) is
  // the TUI's problemItems: the last failed edit's problems, validate's,
  // then the current dry run's gen.* findings (Generate's, when its run is
  // the current snapshot's; ! never starts one). It shows them as they
  // were when it opened; a snapshot landing meanwhile only says so
  // (probNote): its rows stay, and a fix acts on its row's problem, whose
  // element it finds by identity in the snapshot of the moment (gone:
  // refused). Enter on a row goes to its element in Domain; on a gen.*
  // finding, to Generate's Lint tab.
  let probNote = null;
  function openProblems() {
    if (!page.project) return ctx.notice("Open a project to see its problems.");
    const gens = ctx.genFindings();
    const genSet = new Set(gens);
    const ps = [...S.lastFailed.map((p) => ({ ...p, failed: true })), ...(S.snap ? S.snap.problems : []), ...gens];
    panel("Problems (" + ps.length + ")", (dlg, close) => {
      const body = h("div", { class: "fields" });
      put(body, h("p", { class: "muted" }, "From validate" + (S.lastFailed.length ? " and the last failed edit" : "") + (gens.length ? " and the dry run (gen findings)" : "") + ". Choose one to go to its element" + (gens.length ? " (a gen finding: Generate's Lint)" : "") + "; . applies its quick fix."));
      probNote = h("p", { class: "muted", id: "problems-note", role: "status" });
      put(body, probNote);
      // A row's jump (enter, a click) is navigation into a workspace: while
      // busy it is ignored and counted like ., and the list stays. Messages
      // go into the list (#problems-note: the toast is behind the modal, or
      // in a hidden workspace when the list was opened from the Log).
      const go = (p) => {
        if (P.busy()) {
          P.ignoreOne();
          probNote.textContent = IGNORED + " (" + P.ignored + ")";
          return null;
        }
        if (genSet.has(p)) {
          close();
          return ctx.openLint(p);
        }
        // An object rule's finding: Rules, on the rule (its Tests for a
        // failing case).
        if (ctx.rulesProblem && ctx.rulesProblem.peek(p)) {
          close();
          const b = behaviourOf(p);
          if (!ctx.rulesProblem(p, "", b && b.rule)) P.toast("The rule of this problem is gone, or a copy shares its identity (meta.duplicate_id): nothing was opened");
          return null;
        }
        // A machine, state, transition, flow or step: Flows, on its row.
        if (ctx.flowsProblem && ctx.flowsProblem.peek(p)) {
          close();
          ctx.flowsProblem(p);
          return null;
        }
        // A problem located in a flows file is a flow's: never an object
        // that happens to share the flow's name.
        const at = ctx.flowsProblem && ctx.flowsProblem.flowsFile(p) ? null : locate(p);
        if (!at) {
          const text = "This problem names no element to go to";
          probNote.textContent = text;
          P.toast(text);
          return null;
        }
        close();
        toDomain();
        jumpTo(at);
        return null;
      };
      // Simplified (board MobileProblems): an All/Errors/Warnings filter and
      // cards, each with Go to and its quick fix, bound to the card's own
      // problem (never an index into the filtered list).
      if (simple()) {
        put(body, problemCards(ps, go, close));
        put(dlg, body);
        return;
      }
      const ul = problemList(ps, go, true);
      // . on a row is its quick fix. Keys in a dialog never reach app.js,
      // so the busy rule, auto-repeat and an IME are minded here; the
      // character the key types is swallowed (it would land in the form
      // the fix opens).
      ul.addEventListener("keydown", (ev) => {
        if (ev.key !== "." || ev.ctrlKey || ev.metaKey || ev.altKey || ev.isComposing || ev.keyCode === 229) return;
        const b = ev.target instanceof Element ? ev.target.closest("button.plainrow") : null;
        const p = b ? rowProblem.get(b) : null;
        if (!p) return;
        ev.preventDefault();
        ev.stopPropagation();
        ctx.swallow(".");
        if (ev.repeat) return;
        if (P.busy()) {
          P.ignoreOne(); // ignored, counted; the list stays
          probNote.textContent = IGNORED + " (" + P.ignored + ")";
          return;
        }
        quickFix(p, close, rowSig.get(b));
      });
      put(body, ul);
      const v = h("button", { type: "button", class: "btn", "data-action": "validate" }, "Run validate in the command output");
      v.onclick = () => { close(); ctx.runLine("validate"); };
      put(body, h("div", { class: "actions" }, v));
      put(dlg, body);
    }, "problems-dialog");
    return null;
  }

  // fixLabel is a card's fix button: what the fix does, in a word or two.
  function fixLabel(fx) {
    if (fx.kind === "rules") return fx.mode === "edit" ? "Edit rule" : "Run tests";
    if (fx.kind === "guard") return "Edit guard";
    if (fx.kind === "effects") return "Edit effects";
    if (fx.kind === "form") return "Fix…";
    return "Fix";
  }

  // problemCards is the Simplified problems sheet: the filter, then a card
  // per problem (at most 200, as the list), each with Go to and, when it
  // has one, its quick fix. A tap while busy is ignored and counted.
  function problemCards(ps, go, close) {
    const errs = ps.filter((p) => p.severity === "error").length;
    const warns = ps.filter((p) => p.severity === "warning").length;
    let show = "all";
    const wrap = h("div", { class: "pcards-list" });
    const seg = h("div", { class: "seg prob-filter", role: "group", "aria-label": "Show" });
    const note = probNote;
    const draw = () => {
      for (const b of seg.children) b.setAttribute("aria-pressed", String(b.dataset.v === show));
      const xs = ps.filter((p) => show === "all" || p.severity === show);
      if (!xs.length) return fill(wrap, h("p", { class: "muted" }, "No problems" + (show === "all" ? "." : " of this kind.")));
      const out = xs.slice(0, 200).map((p, i) => {
        const glyph = p.severity === "error" ? "✖" : p.severity === "warning" ? "⚠" : "ℹ";
        const fx = fixOf(p);
        const sig = fixSig(fx);
        const to = h("button", { type: "button", class: "btn", id: "pc-go-" + i }, "Go to");
        to.onclick = () => go(p);
        const btns = [to];
        if (fx.kind !== "hint" && fx.kind !== "gone") {
          const fb = h("button", { type: "button", class: "btn primary", id: "pc-fix-" + i, title: oneLine(fx.hint || "", 300) }, fixLabel(fx));
          fb.onclick = () => {
            if (P.busy()) {
              P.ignoreOne();
              note.textContent = IGNORED + " (" + P.ignored + ")";
              return;
            }
            quickFix(p, close, sig);
          };
          btns.push(fb);
        }
        return h("li", { class: "pcard-p " + p.severity, "data-code": p.code || "" },
          h("div", { class: "pp-head mono small" }, h("span", { class: "sev", "aria-label": p.severity }, glyph), h("strong", {}, oneLine(p.code || "", 80)),
            h("span", { class: "grow muted pp-where" }, oneLine(p.location || "", 120))),
          cell(p.message, "pp-msg", 400),
          fx.hint ? h("span", { class: "muted small pp-hint" }, oneLine(fx.cli || fx.hint, 300)) : null,
          h("div", { class: "actions pp-actions" }, btns));
      });
      if (xs.length > 200) out.push(h("li", { class: "dim" }, "and " + (xs.length - 200) + " more"));
      fill(wrap, h("ul", { class: "cards prob-cards", "aria-label": "Problems" }, out));
    };
    for (const [v, label] of [["all", "All " + ps.length], ["error", "✖ Errors " + errs], ["warning", "⚠ Warn " + warns]]) {
      const b = h("button", { type: "button", class: "btn", "data-v": v, id: "pf-" + v }, label);
      b.onclick = () => { show = v; draw(); };
      seg.append(b);
    }
    draw();
    return [seg, wrap];
  }

  // ---- quick fixes (the TUI's quickFixFor, ruleQuickFix and quickFix) ----

  const QF = {
    aggregate: "ddd.entity_without_aggregate",
    schema: "model.schema_unknown",
    synonym: "glossary.forbidden_synonym",
    term: "glossary.missing_term",
    typeError: "rule.type_error",
    failed: "rule.test_failed",
    payload: "model.unknown_payload_key",
  };
  const RULE_CODES = new Set([QF.typeError, QF.failed, QF.payload]);
  // An effect's findings (machine.effect_*, field "effects/<field>"): the
  // Lifecycle tab's effects editor on its transition.
  const EFFECT_CODES = new Set(["machine.effect_type", "machine.effect_unknown_field", "machine.effect_status", "machine.effect_identity"]);
  const FIXABLE = new Set([...Object.values(QF), ...EFFECT_CODES]);

  // behaviourOf finds the rule or the transition (a guard) a problem is
  // about, as the TUI's ruleOfProblem: by its URI's fragment when exactly
  // one has it, else by the element its location names (a rule's ID; a
  // transition's Obj#machine/From:Event:To, or with its context) when
  // exactly one matches. Web's locate knows neither (Generate uses it).
  function behaviourOf(p) {
    const f = uriFrag(p.uri);
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    const elem = m ? m[1] : "";
    const rules = [];
    const trs = [];
    for (const c of doc().contexts) {
      for (const o of c.objects || []) {
        for (const r of o.rules || []) rules.push({ c, o, r });
        for (const mm of o.machines || []) for (const tr of mm.transitions || []) trs.push({ c, o, m: mm, tr });
      }
    }
    // A fragment nothing has any more is gone: never a namesake made since
    // (the name decides only between copies sharing it, or without one).
    if (f) {
      const r = rules.filter((x) => frag(x.r.meta) === f);
      const t = trs.filter((x) => frag(x.tr.meta) === f);
      if (r.length + t.length === 1) return r.length ? { rule: r[0] } : { tr: t[0] };
      if (r.length + t.length === 0) return null;
    }
    if (!elem) return null;
    const r = rules.filter((x) => x.r.id === elem);
    if (r.length === 1) return { rule: r[0] };
    const name = (x) => x.o.name + "#" + x.m.name + "/" + trKey(x.tr);
    const t = trs.filter((x) => elem === name(x) || elem === x.c.name + "." + name(x));
    return t.length === 1 ? { tr: t[0] } : null;
  }

  // capture: the element a located problem names, as a target (identity).
  function capture(at) {
    const ctxName = at.ctx ? at.ctx.name : "";
    const obj = { id: at.sel.id, name: at.sel.name, shared: shared(at.sel.id), ctxName };
    if (at.field) return { kind: "field", id: at.field.id, name: at.field.name, shared: shared(at.field.id), objId: obj.id, objName: obj.name, objShared: obj.shared, ctxName };
    return { kind: KIND_OF[at.p], ...obj };
  }

  // fixOf is what . does for a problem now, from the snapshot of the
  // moment (the problem's element found by identity): kind "write" (one
  // op: argv), "form" (jump and open a form: open), "guard" (the
  // Lifecycle guard editor), "effects" (its effects editor), "rules" (the Rules workspace on the rule: its
  // editor for a type error, its Tests with a run for a failing case),
  // "gone" (its element is gone or cannot be told from a copy), or "hint"
  // (no fix: the problem's own hint). hint is the row's text, cli the
  // palette's.
  function fixOf(p) {
    const none = { kind: "hint", hint: p.hint || "", cli: "" };
    if (!FIXABLE.has(p.code)) return none;
    const goneFix = { kind: "gone", hint: "", cli: "" };
    if (EFFECT_CODES.has(p.code)) {
      const b = behaviourOf(p);
      if (!b || !b.tr) return goneFix;
      const x = b.tr;
      const ref = x.c.name + "." + x.o.name + "#" + x.m.name + "/" + trKey(x.tr);
      const field = String(p.field || "").startsWith("effects/") ? String(p.field).slice("effects/".length) : "FIELD";
      return { kind: "effects", b: x, hint: "press . to edit the effects (Lifecycle tab)", cli: cliOf(["machine", "transition", "edit", ref, "--effect", field + "=EXPR"]) };
    }
    if (RULE_CODES.has(p.code)) {
      const b = behaviourOf(p);
      if (!b) return goneFix;
      if (b.tr) {
        if (p.code !== QF.typeError) return none;
        const x = b.tr;
        const ref = x.c.name + "." + x.o.name + "#" + x.m.name + "/" + trKey(x.tr);
        return { kind: "guard", b: x, hint: "press . to edit the guard (Lifecycle tab)", cli: cliOf(["machine", "transition", "edit", ref, "--guard", "EXPR"]) };
      }
      const id = b.rule.r.id;
      if (p.code === QF.typeError) return { kind: "rules", rule: b.rule, mode: "edit", hint: "press . to edit " + id + " in Rules (the live check)", cli: cliOf(["rule", "edit", id, "--expression", "EXPR"]) };
      return { kind: "rules", rule: b.rule, mode: "test", hint: "press . to run " + id + "'s tests in Rules (its Tests tab)", cli: cliOf(["rule", "report", "--rule", id]) };
    }
    // locate falls back to the location's name when no element has the
    // fragment (Generate's jumps want that); a fix never does: an element
    // removed since, with a namesake made after it, is gone, not the
    // namesake.
    const f = uriFrag(p.uri);
    if (f && !P.has(f)) return goneFix;
    // The kinds each code is about: objects for an aggregate or a term,
    // fields for a mapping, either for a synonym.
    const isObj = (a) => a.p === "objects" && !a.field;
    const isField = (a) => a.p === "objects" && !!a.field;
    const kinds = { [QF.aggregate]: isObj, [QF.term]: isObj, [QF.schema]: isField, [QF.synonym]: (a) => isObj(a) || isField(a) }[p.code];
    const at = locate(p, kinds);
    if (!at) return goneFix;
    const t = capture(at);
    const r = resolve(t);
    if (!r) return goneFix;
    switch (p.code) {
      case QF.aggregate: {
        if (t.kind !== "object") return none;
        const roots = (r.c.objects || []).filter((o) => o.kind === "aggregate").map((o) => o.name);
        if (roots.length === 1 && r.o.kind === "entity") {
          const argv = cmd(["object", "edit"], [r.ref], [["--aggregate", roots[0]]]);
          return { kind: "write", t, argv, ok: r.ref + " belongs to " + roots[0], hint: "press . to set its aggregate to " + roots[0], cli: cliOf(argv) };
        }
        return { kind: "form", at, open: editItem, hint: "press . to set its aggregate (the edit form)", cli: cliOf(["object", "edit", r.ref, "--aggregate", "ROOT"]) };
      }
      case QF.schema: {
        if (t.kind !== "field") return none;
        const argv = cmd(["object", "field", "edit"], [r.ref], [["--custom"]]);
        return { kind: "write", t, argv, ok: r.ref + " is custom: deliberately unmapped", hint: "press . to mark the field custom (deliberately unmapped)", cli: cliOf(argv) };
      }
      case QF.synonym: {
        const verb = { context: ["context", "rename"], object: ["object", "rename"], term: ["term", "rename"], field: ["object", "field", "rename"] }[t.kind];
        if (!verb) return none;
        return { kind: "form", at, open: renameItem, hint: "press . to rename it", cli: cliOf([...verb, r.ref, "NEW"]) };
      }
      case QF.term: {
        if (t.kind !== "object") return none;
        const name = r.o.name;
        return { kind: "form", at, open: () => newTerm(name), terms: true, hint: "press . to add " + name + " to the glossary", cli: cliOf(["term", "add", name]) };
      }
    }
    return none;
  }

  // quickFix applies a problem's fix (the TUI's quickFixFor): one write,
  // or the form, editor or command that fixes it. close closes the
  // problems list (when it is the caller) once the fix acts.
  // fixSig is what a fix does, for comparing the fix shown with the fix
  // of the moment: its kind, argv or command, and the element it acts on.
  function fixSig(fx) {
    const at = fx.at ? [fx.at.p, fx.at.sel.id, fx.at.sel.name, fx.at.field ? [fx.at.field.id, fx.at.field.name] : null] : null;
    const b = fx.b ? [frag(fx.b.tr.meta), fx.b.c.name, fx.b.o.name, fx.b.m.name, trKey(fx.b.tr)] : null;
    const t = fx.t ? [fx.t.kind, fx.t.id, fx.t.name] : null;
    const r = fx.rule ? [frag(fx.rule.r.meta), fx.rule.c.name, fx.rule.o.name, fx.rule.r.id, fx.mode] : null;
    return JSON.stringify([fx.kind, fx.argv || null, fx.text || "", fx.cli || "", at, b, t, r]);
  }

  // quickFix applies a problem's fix. shown is the fix its row (or palette
  // entry) showed (fixSig): a fix that is not that one now is refused,
  // never applied in its place. Messages go into the list while it stays
  // open (#problems-note: the toast is behind the modal), and to the toast.
  async function quickFix(p, close = () => {}, shown = null) {
    const fx = fixOf(p);
    const say = (text) => {
      if (probNote && probNote.isConnected) probNote.textContent = oneLine(text, 600);
      P.toast(text);
    };
    if (fx.kind === "gone") return say("The element of this problem is gone (removed or changed since the list was shown), or a copy shares its identity: nothing was changed");
    if (shown !== null && fixSig(fx) !== shown) return say("The fix changed since it was shown (the project changed): nothing was changed — press ! to see it again");
    if (fx.kind === "hint") return say(fx.hint ? "No quick fix here; on the command line: " + oneLine(fx.hint, 300) : "No quick fix for this problem");
    // A rule's: Rules on the rule. Its tests are a read (they run
    // read-only too); its editor writes, so it is refused up front like
    // the keys that open it.
    if (fx.kind === "rules") {
      if (fx.mode === "edit") {
        const why = blocked();
        if (why) return say(why);
      }
      close();
      if (!ctx.rulesProblem(p, fx.mode, fx.rule)) return say("The rule of this problem is gone, or a copy shares its identity (meta.duplicate_id): nothing was changed");
      return null;
    }
    // The rest write, or open what writes: refused up front while read-only
    // or busy, as the keys that open them are.
    const why = blocked();
    if (why) return say(why);
    close();
    toDomain();
    if (fx.kind === "write") {
      const r = resolve(fx.t); // by identity, right before it sends
      if (!r) return gone(fx.t);
      const res = await write(fx.argv);
      if (res.ok) toast(done(oneLine(fx.ok), res.problems));
      else if (!res.refused) toast("Can't fix it: " + oneLine(problemText(res.problems)));
      return null;
    }
    if (fx.kind === "guard" || fx.kind === "effects") {
      const x = fx.b;
      jumpTo({ p: "objects", ctx: { id: frag(x.c.meta), name: x.c.name }, sel: { id: frag(x.o.meta), name: x.o.name } });
      S.tab.object = TABS.object.indexOf("Lifecycle");
      S.focus = "main";
      lcSelect("t:" + x.m.name + "/" + trKey(x.tr));
      render();
      focusMain();
      return fx.kind === "effects" ? lcEffects() : lcGuard();
    }
    jumpTo(fx.at);
    if (fx.terms) {
      S.focus = "terms";
      S.last = "terms";
      render();
      quietFocus($("l-terms"));
    }
    return fx.open();
  }

  // fixEntries are the palette's quick fixes: the snapshot's problems that
  // have one (at most 50), each re-derived when chosen.
  function fixEntries(why) {
    const out = [];
    for (const p of S.snap ? S.snap.problems : []) {
      if (!FIXABLE.has(p.code)) continue;
      const fx = fixOf(p);
      if (fx.kind === "hint" || fx.kind === "gone") continue;
      const sig = fixSig(fx);
      out.push({ group: "Quick fixes", text: "Quick fix: " + oneLine(p.message, 160), key: ".", cli: fx.cli, off: fx.kind === "rules" && fx.mode === "test" ? "" : why, run: () => quickFix(p, () => {}, sig) });
      if (out.length === 50) break;
    }
    return out;
  }

  // loaded: a snapshot landed under an open list; it says so.
  function loaded() {
    if (probNote && probNote.isConnected) probNote.textContent = "The project changed since this list opened (! again shows the current problems); a fix still acts on its problem's element, found again by identity.";
  }

  return { problemList, locate, jumpTo, openProblems, fixOf, quickFix, fixEntries, loaded };
}
