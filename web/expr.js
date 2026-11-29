// Expression editing for the forms (forms.js, type "custom"): the TUI's
// exprhl.go and exprcheck.go in HTML. One lexer: the highlight roles, the
// "inside a string" test and the field path before the cursor come from
// the Go lexer the TUI uses (internal/exprlex, the worker's exprLex,
// answered outside its queue), never from a second tokenizer here.
//
//   - Highlighting: the input's text is drawn by a mirror under it
//     (aria-hidden) in role colours; roles apply only when they were lexed
//     for exactly the text shown, so the mirror never colours stale text.
//   - Completion: field paths from the snapshot (exprScope.complete): the
//     object's fields, self, event for a guard (the event's payload),
//     embedded objects' fields after a dot; lists and references end a
//     path; nothing inside a string; at most 12, depth 8. Up and down
//     replace the path before the cursor (past the list, the word as
//     typed), as the TUI's; a click picks one. A listbox with
//     aria-activedescendant on the input.
//   - Live check: rule typecheck (read-only) on each pause in typing (150 ms);
//     a newer edit cancels the read in flight (latest wins), and a result
//     applies only to the field and the edit it started from. A write
//     starting cancels the checks of the open forms (cancelChecks), and a
//     cancelled check shows nothing. The result shows under the field
//     (its own element), never as the form's error.
import { h, fill, oneLine, clean } from "./dom.js";
import { cmd, envOf, cancelled } from "./session.js";
import { limits } from "./limits.js";

const DEBOUNCE = 150; // ms, the TUI's
const MAX_COMPLETIONS = 12;
const COMPLETE_DEPTH = 8;
// PRIMITIVES are model.Primitives in declaration order (Domain's type
// picker lists them in this order).
export const PRIMITIVES = ["string", "text", "integer", "number", "decimal", "boolean", "date", "datetime", "duration", "uuid", "uri", "email"];
const PRIMITIVE = new Set(PRIMITIVES);
const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/;

// parseType is model.ParseType for completion: {list, ref, primitive,
// context, name}, or null when it is not a type.
function parseType(s) {
  let toks = String(s ?? "").split(/\s+/).filter(Boolean);
  const t = { list: false, ref: false, primitive: "", context: "", name: "" };
  if (toks[0] === "list") { t.list = true; toks = toks.slice(1); }
  if (toks[0] === "ref") { t.ref = true; toks = toks.slice(1); }
  if (toks.length !== 1) return null;
  const name = toks[0];
  if (PRIMITIVE.has(name)) {
    if (t.ref) return null;
    t.primitive = name;
    return t;
  }
  const dot = name.indexOf(".");
  const ctx = dot < 0 ? "" : name.slice(0, dot);
  const obj = dot < 0 ? name : name.slice(dot + 1);
  if ((dot >= 0 && !IDENT.test(ctx)) || !IDENT.test(obj)) return null;
  t.context = ctx;
  t.name = obj;
  return t;
}

// docObject finds an object by name, in c unless ctx qualifies it.
export function docObject(doc, c, ctx, name) {
  for (const dc of doc.contexts || []) {
    if ((ctx === "" && dc !== c) || (ctx !== "" && dc.name !== ctx)) continue;
    for (const o of dc.objects || []) if (o.name === name) return { o, c: dc };
  }
  return null;
}

// scope is what an expression can name: {doc, c, o} (a rule), and for a
// guard event (the event object, if it resolves) and guard: true.
export function guardScope(doc, c, o, ev) {
  const dot = String(ev || "").indexOf(".");
  const ctx = dot < 0 ? "" : ev.slice(0, dot);
  const name = dot < 0 ? ev || "" : ev.slice(dot + 1);
  const hit = name ? docObject(doc, c, ctx, name) : null;
  return { doc, c, o, event: hit ? hit.o : null, guard: true };
}

const hasField = (o, name) => (o.fields || []).some((f) => f.name === name);

// embedded is the object a field of o embeds (not a list, a reference or
// a primitive), with its context.
function embedded(sc, c, o, field) {
  for (const f of o.fields || []) {
    if (f.name !== field) continue;
    const t = parseType(f.type);
    if (!t || t.list || t.ref || t.primitive) return null;
    return docObject(sc.doc, c, t.context, t.name);
  }
  return null;
}

function root(sc, name) {
  if (name === "self" && !hasField(sc.o, name)) return { o: sc.o, c: sc.c };
  if (name === "event" && sc.guard && !hasField(sc.o, name)) return sc.event ? { o: sc.event, c: sc.c } : null;
  return embedded(sc, sc.c, sc.o, name);
}

// complete is exprScope.complete over the lexer's view of the text before
// the cursor (lexed: {in_string, token}): the field paths that extend it.
function complete(sc, lexed) {
  if (!sc || !sc.o || !lexed || lexed.in_string) return [];
  const tok = lexed.token || "";
  if (!tok || !/^[\p{L}_]/u.test(tok)) return [];
  const parts = tok.split(".");
  if (parts.length > COMPLETE_DEPTH) return [];
  const head = parts.slice(0, -1);
  const last = parts[parts.length - 1];
  let names = [];
  if (!head.length) {
    names = (sc.o.fields || []).map((f) => f.name);
    names.push("self");
    if (sc.guard) names.push("event");
  } else {
    let at = root(sc, head[0]);
    for (const seg of head.slice(1)) {
      if (!at) break;
      at = embedded(sc, at.c, at.o, seg);
    }
    if (!at) return [];
    names = (at.o.fields || []).map((f) => f.name);
  }
  const prefix = head.length ? head.join(".") + "." : "";
  const out = [];
  for (const n of names) {
    if (n.startsWith(last) && n !== last && !out.includes(prefix + n)) out.push(prefix + n);
    if (out.length === MAX_COMPLETIONS) break;
  }
  return out;
}

// ---- the live checks of open forms ---------------------------------------

const live = new Set(); // the expression fields of open forms

// cancelChecks cancels every check in flight (a write is about to queue:
// it never waits behind one); a cancelled check shows nothing.
export function cancelChecks() {
  for (const f of live) f.cancel();
}

// recheckAll blanks every open field's result and checks it again: a
// snapshot reload may have changed what it reads (Domain's loaded hook).
export function recheckAll() {
  for (const f of live) f.recheck();
}

// settled reports whether every open expression field shows the result for
// what it holds: no pause pending, no check or lex in flight.
export function settled() {
  for (const f of live) if (!f.settled()) return false;
  return true;
}

// states is each open expression field's check, for the tests.
export function states() {
  return [...live].map((f) => f.state());
}

let seq = 0;

// exprField builds an expression input. ctx: {bridge, page}. check: {object
// () => "Ctx.Obj", event: () => "" (a guard's event), newEvent, field: () =>
// "" (an effect's field: checked as its value)}; scope() is
// the completion scope now. value is the initial text; checkNow runs the
// check at once (the guard editor shows the current guard's problem).
export function exprField({ bridge, page, value = "", scope, check, checkNow = false }) {
  const max = limits.expr; // core.MaxCheckExpr (bytes), Go's (limits.js)
  const id = "ex-" + ++seq;
  const input = h("input", { type: "text", id, class: "expr-input", role: "combobox", "aria-autocomplete": "list", "aria-expanded": "false", "aria-controls": id + "-c", spellcheck: "false", autocomplete: "off" });
  input.value = value;
  input.maxLength = max; // UTF-16 units; the bytes are checked below
  const mirror = h("pre", { class: "expr-mirror", "aria-hidden": "true" });
  const ul = h("ul", { id: id + "-c", role: "listbox", class: "list palette completions", "aria-label": "Completions" });
  ul.hidden = true;
  const result = h("div", { class: "expr-check", id: id + "-r", role: "status" });
  const wrap = h("div", { class: "expr-wrap" }, mirror, input);

  // ---- highlighting and the lexer --------------------------------------
  let lexSeq = 0;
  let lexing = 0; // lex requests in flight
  let lexed = null; // {text, cursor, roles, in_string, token_start, token}
  const drawMirror = () => {
    const text = input.value;
    const roles = lexed && lexed.text === text ? lexed.roles : "";
    const spans = [];
    let i = 0;
    while (i < text.length) {
      const r = roles ? roles[i] : "0";
      let j = i + 1;
      while (j < text.length && (roles ? roles[j] : "0") === r) j++;
      spans.push(h("span", { class: "hl-" + (r || "0") }, text.slice(i, j)));
      i = j;
    }
    spans.push(" "); // the caret after the last character
    fill(mirror, spans);
    mirror.scrollLeft = input.scrollLeft;
  };
  const lex = () => {
    const text = input.value;
    const cursor = input.selectionStart ?? text.length;
    const n = ++lexSeq;
    lexing++;
    bridge.send("exprLex", { text, cursor }).then((r) => {
      if (n !== lexSeq || input.value !== text) return; // a newer edit: its own lex comes
      lexed = r && r.ok && typeof r.roles === "string" ? { text, cursor, ...r } : { text, cursor, roles: "", in_string: false, token: "", token_start: cursor };
      drawMirror();
      drawCompletions();
    }).finally(() => { lexing--; });
  };

  // ---- completion --------------------------------------------------------
  let sugg = [];
  let suggIdx = -1;
  let typedTok = null; // the word as typed, which picking past the list restores
  let openList = false;
  const drawCompletions = () => {
    if (typedTok === null) {
      sugg = lexed && lexed.text === input.value && lexed.cursor === (input.selectionStart ?? input.value.length) ? complete(scope(), lexed) : [];
      suggIdx = -1;
    }
    fill(ul, sugg.map((s, i) => {
      const li = h("li", { role: "option", id: id + "-o" + i, "aria-selected": i === suggIdx ? "true" : "false", class: "row" + (i === suggIdx ? " on" : ""), "data-value": s }, h("span", { class: "grow mono" }, oneLine(s, 120)));
      li.onmousedown = (ev) => ev.preventDefault(); // the input keeps the focus
      li.onclick = () => { pick(i); finishPick(); };
      return li;
    }));
    ul.hidden = !openList || sugg.length === 0;
    input.setAttribute("aria-expanded", ul.hidden ? "false" : "true");
    if (suggIdx >= 0) input.setAttribute("aria-activedescendant", id + "-o" + suggIdx);
    else input.removeAttribute("aria-activedescendant");
  };
  // pick puts suggestion i (or, past the list, the word as typed) in
  // place of the path before the cursor.
  const fresh = () => !!lexed && lexed.text === input.value && lexed.cursor === (input.selectionStart ?? input.value.length);
  const pick = (i) => {
    // A pick starts only from a lex of exactly what the input holds now
    // (typing since would replace the wrong word).
    if (typedTok === null && !fresh()) return;
    if (typedTok === null) typedTok = { start: lexed.token_start, word: lexed.token };
    const word = i >= 0 && i < sugg.length ? sugg[i] : typedTok.word;
    const cur = input.selectionStart ?? input.value.length;
    input.value = input.value.slice(0, typedTok.start) + word + input.value.slice(cur);
    const at = typedTok.start + word.length;
    input.setSelectionRange(at, at);
    suggIdx = i;
    drawCompletions();
    edited(false);
    lex(); // the colours of the new text (the list stays: a pick is in progress)
  };
  // finishPick ends a pick: the list is computed again for the new text.
  const finishPick = () => {
    typedTok = null;
    lex();
  };

  // ---- the live check -----------------------------------------------------
  const C = { seq: 0, ranSeq: 0, busy: false, valid: false, issues: [], failed: "", runs: 0, timer: 0, run: null, cancelled: false };
  const current = () => C.ranSeq === C.seq && C.ranSeq > 0;
  const drawResult = () => {
    const text = input.value;
    let line = "";
    let cls = "expr-check";
    if (!text.trim()) line = "";
    else if (C.busy) { line = "checking…"; cls += " muted"; }
    else if (!current()) line = "";
    else if (C.failed) { line = "✖ " + oneLine(C.failed, 300); cls += " error-text"; }
    else if (C.issues.length) {
      const is = C.issues[0];
      // A target refused (an effect on a status or identity field) has no
      // position.
      line = "✖ " + oneLine(is.message, 300) + (is.column > 0 ? " · col " + is.column : "") + (C.issues.length > 1 ? " (+" + (C.issues.length - 1) + ")" : "");
      cls += " error-text";
    } else { line = "✓ type-checks"; cls += " good"; }
    result.className = cls;
    result.textContent = line;
  };
  const cancel = () => {
    if (C.timer) {
      // A pause pending: no check runs for it (shows nothing, like a
      // cancelled one) until the next edit or a recheck.
      clearTimeout(C.timer);
      C.timer = 0;
      C.cancelled = true;
      drawResult();
    }
    if (C.run) {
      bridge.send("cancel", { target: C.run.id });
      C.run = null;
      C.busy = false;
      C.cancelled = true;
      drawResult();
    }
  };
  const start = () => {
    C.timer = 0;
    cancel();
    C.cancelled = false;
    const s = C.seq;
    const text = input.value;
    if (new TextEncoder().encode(text).length > max) {
      Object.assign(C, { ranSeq: s, busy: false, valid: false, issues: [], failed: "an expression is at most " + max + " bytes; this one has " + new TextEncoder().encode(text).length });
      drawResult();
      return;
    }
    if (!text.trim()) {
      // No expression: nothing to check, nothing to show.
      Object.assign(C, { ranSeq: s, busy: false, valid: true, issues: [], failed: "" });
      drawResult();
      return;
    }
    const object = check.object();
    if (!object) {
      Object.assign(C, { ranSeq: s, busy: false, valid: false, issues: [], failed: "choose the object first" });
      drawResult();
      return;
    }
    // An effect's value is checked as what its field can take (--field);
    // with no field chosen nothing is sent (a check without it would read
    // the expression as a condition).
    const field = check.field ? String(check.field() || "").trim() : "";
    if (check.field && !field) {
      Object.assign(C, { ranSeq: s, busy: false, valid: false, issues: [], failed: "choose the field first" });
      drawResult();
      return;
    }
    const flags = [["--object", object], ["--expression", text]];
    const ev = check.event ? String(check.event() || "").trim() : "";
    if (ev) flags.push(["--event", ev]);
    if (field) flags.push(["--field", field]);
    if (check.newEvent && ev) flags.push(["--new-event"]);
    const argv = ["--json", ...cmd(["rule", "typecheck"], [], flags)];
    const { id: rid, done } = bridge.start("run", { argv, files: {} });
    const run = { id: rid };
    C.run = run;
    C.busy = true;
    C.runs++;
    page.busy++;
    drawResult();
    done.then((res) => {
      if (C.run === run) { C.run = null; C.busy = false; }
      if (!live.has(api) || C.seq !== s) return drawResult(); // a newer edit, or the form closed: dropped
      const env = envOf(res);
      if (cancelled(env)) return drawResult(); // show nothing rather than a guess
      if (C.cancelled) return drawResult();
      Object.assign(C, { ranSeq: s, failed: "", issues: [], valid: false });
      if (!env || !env.ok) {
        C.failed = (env && env.problems && env.problems[0] && clean(env.problems[0].message)) || "the check did not run";
      } else {
        C.valid = !!env.data.valid;
        C.issues = env.data.issues || [];
      }
      drawResult();
    }).finally(() => { page.busy--; });
  };
  // schedule debounces a check after an edit (or a change of what the
  // check reads: the form's event).
  const schedule = () => {
    C.seq++;
    clearTimeout(C.timer);
    C.timer = setTimeout(start, DEBOUNCE);
    drawResult();
  };
  // edited: the text changed (typing, or a pick); fromInput: typed, so a
  // pick in progress ends.
  const edited = (fromInput) => {
    if (fromInput) typedTok = null;
    drawMirror();
    if (fromInput) lex();
    schedule();
  };

  input.addEventListener("input", () => {
    // The list was for the text before: gone until the lex of this one.
    sugg = [];
    suggIdx = -1;
    openList = true;
    drawCompletions();
    edited(true);
  });
  for (const t of ["scroll", "select"]) input.addEventListener(t, () => { mirror.scrollLeft = input.scrollLeft; });
  input.addEventListener("keyup", (ev) => {
    mirror.scrollLeft = input.scrollLeft;
    if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(ev.key)) { typedTok = null; lex(); }
  });
  input.addEventListener("click", () => { typedTok = null; lex(); });
  input.addEventListener("focus", () => { openList = true; drawCompletions(); });
  input.addEventListener("blur", () => { openList = false; typedTok = null; drawCompletions(); });
  input.addEventListener("keydown", (ev) => {
    if (ev.isComposing || ev.keyCode === 229) return; // an IME is composing: its keys are not ours
    if (ev.key === "Escape" && !ul.hidden) {
      // Escape closes the list first, not the dialog.
      openList = false;
      typedTok = null;
      drawCompletions();
      ev.preventDefault();
      ev.stopPropagation();
      return;
    }
    if ((ev.key === "ArrowDown" || ev.key === "ArrowUp") && (typedTok !== null || (sugg.length && fresh()))) {
      openList = true;
      const n = sugg.length;
      let i = suggIdx;
      // Down from the last, or up from the first, is the word as typed.
      if (ev.key === "ArrowDown") i = i + 1 >= n ? -1 : i + 1;
      else i = i <= -1 ? n - 1 : i - 1;
      pick(i);
      ev.preventDefault();
    }
  });

  const api = {
    cancel,
    // recheck: blank the result and check again (a reload).
    recheck: () => {
      C.ranSeq = 0;
      if (input.value.trim()) schedule();
      else drawResult();
    },
    // A field never asked to check (an effect row not yet scrolled to)
    // has nothing pending.
    settled: () => !C.timer && !C.busy && lexing === 0 && (!input.value.trim() || C.seq === 0 || current() || C.cancelled),
    state: () => ({ id, text: input.value, seq: C.seq, ranSeq: C.ranSeq, busy: C.busy, valid: C.valid, issues: C.issues, failed: C.failed, runs: C.runs, result: result.textContent, completions: [...sugg], roles: lexed && lexed.text === input.value ? lexed.roles : "" }),
  };
  live.add(api);
  drawMirror();
  lex();
  if (checkNow) { C.seq++; start(); }

  return {
    input,
    el: h("div", { class: "expr-field" }, wrap, ul, result),
    describedBy: result.id,
    value: () => input.value.replace(/\r?\n/g, " "),
    // recheck: what the check reads changed (the form's event): the text
    // is checked again for it.
    recheck: () => { if (input.value.trim()) schedule(); },
    // check runs the check now, without the pause (a row come into view).
    check: () => { if (input.value.trim()) { C.seq++; start(); } },
    dispose() {
      clearTimeout(C.timer);
      C.timer = 0;
      cancel();
      live.delete(api);
    },
  };
}
