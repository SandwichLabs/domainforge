// A test case's trace (x, Why?: rule test R-nnn --payload P --trace, read
// with inproc; docs/project-behaviour.md, Why a rule failed: traces),
// drawn for the Rules workspace as the TUI draws it: the why lines, the
// expression with the selected node's span marked, and the nodes as a tree
// from their depth and parent, the decided ones marked, each with core's
// own text on one line (text_line) and value as people read it (shown),
// literals left out (their text is their value) as the CLI's text output
// does. Pure helpers and drawing only: rules.js keeps the
// state, rules-view.js (Advanced) and rules-simple.js (the sheet) call
// whyBox. Model text and values only through textContent (h, cell, clean).
import { h, put, clean, cell, oneLine } from "./dom.js";
import { jsonText } from "./rules-edit.js";

// u16Offsets maps each code point index of s to its UTF-16 offset (one
// entry more than s has code points: the last is s.length). A trace's
// spans count code points (Go's runes), JavaScript strings UTF-16 units:
// an astral character is one of the first and two of the second.
export function u16Offsets(s) {
  const out = [0];
  let i = 0;
  for (const ch of String(s ?? "")) {
    i += ch.length;
    out.push(i);
  }
  return out;
}

// spanU16 is a node's [start, end) in code points as UTF-16 offsets into
// s, clamped to s (a span past the end, a negative or non-integer bound,
// or an end before its start never throws: it shrinks, to nothing at
// worst).
export function spanU16(s, start, end, offs = u16Offsets(s)) {
  const n = offs.length - 1;
  const at = (v) => (Number.isInteger(v) ? Math.min(Math.max(v, 0), n) : 0);
  const a = at(start);
  const b = Math.max(at(end), a);
  return [offs[a], offs[b]];
}

// valueText is what a node had: core's value as people read it (shown, in
// process: a decimal as 7.5), else its value as one line of JSON (numbers
// the page cannot hold exactly as written, lossy: envExact's), an error,
// or skipped. A cut or opaque value is text already, shown as it is.
export function valueText(n, lossy) {
  if (n.state === "error") return "error: " + String(n.error ?? "");
  if (n.state === "skipped") return "skipped";
  if (typeof n.shown === "string" && n.shown !== "") return n.shown;
  if (!("value" in n)) return "";
  if ((n.truncated || n.opaque) && typeof n.value === "string") return n.value;
  const m = lossy && typeof n.value === "number" ? lossy.get(n) : null;
  if (m && m.has("value")) return m.get("value");
  if (typeof n.value === "number" && !Number.isSafeInteger(n.value) && Number.isInteger(n.value)) return "≈" + String(n.value);
  return jsonText(n.value, lossy, "?");
}

// traceNodes are the nodes drawn: every one but the literals (their text
// is their value), as the TUI and the CLI's text output leave them out.
export const traceNodes = (tr) => ((tr && tr.nodes) || []).filter((n) => n && n.op !== "literal");

// nodeText is a node's text on one line: core's (text_line, in process),
// else its text.
const nodeText = (n) => (typeof n.text_line === "string" && n.text_line !== "" ? n.text_line : String(n.text ?? ""));

// kidsOf counts each node's children (by parent id).
function kidsOf(nodes) {
  const kids = new Map();
  for (const n of nodes) kids.set(n.parent, (kids.get(n.parent) || 0) + 1);
  return kids;
}

// visibleNodes are the nodes shown: none under a folded node (fold: a Set
// of ids), and with decidedOnly only the decided ones (they form a tree
// from the root). A node whose parent the caps cut is shown at its depth.
export function visibleNodes(nodes, fold, decidedOnly = false) {
  const hidden = new Set();
  const out = [];
  for (const n of nodes || []) {
    const p = n.parent;
    if ((p && (hidden.has(p) || fold.has(p))) || (decidedOnly && !n.decided)) hidden.add(n.id);
    else out.push(n);
  }
  return out;
}

// defaultNode is the node selected first: the first decided node no other
// decided node is under (what the why words), else the root.
export function defaultNode(nodes) {
  const ns = nodes || [];
  const decidedParent = new Set(ns.filter((n) => n.decided).map((n) => n.parent));
  const n = ns.find((x) => x.decided && !decidedParent.has(x.id));
  return n ? n.id : ns[0] ? ns[0].id : 0;
}

// sourceView draws the trace's source in the lexer's role colours (roles:
// one per UTF-16 unit, "" until the lex lands) with [a, b) marked. Each
// piece is sliced by UTF-16 offsets first and then cleaned, so cleaning
// never moves the mark.
export function sourceView(source, roles, a, b, id) {
  const pre = h("pre", { class: "expr-view mono trace-src", id, role: "code", "aria-label": "expression, the selected node marked" });
  const s = String(source ?? "");
  const role = (i) => (roles && roles.length === s.length ? roles[i] || "0" : "0");
  const inside = (i) => i >= a && i < b;
  let i = 0;
  while (i < s.length) {
    const r = role(i);
    const m = inside(i);
    let j = i + 1;
    while (j < s.length && role(j) === r && inside(j) === m) j++;
    put(pre, h(m ? "mark" : "span", { class: "hl-" + r }, clean(s.slice(i, j))));
    i = j;
  }
  return pre;
}

const GLYPH = new Map([["decided", "*"], ["skipped", "-"], ["error", "!"]]);
const nodeMark = (n) => (n.state === "error" ? "error" : n.state === "skipped" ? "skipped" : n.decided ? "decided" : "");

// whyBox draws a case's trace. o: {trace, lossy, sel (the selected node's
// id), fold (a Set), decidedOnly, idp (the ids' prefix), roles(text),
// onSel(id), onFold(id), onAll() (the fold or show-all toggle), allLabel}.
export function whyBox(o) {
  const tr = o.trace;
  const out = [];
  if (!tr) return [h("p", { class: "dim" }, "No trace for this case.")];
  if (tr.omitted) {
    out.push(h("p", { class: "warn-t", id: o.idp + "-omitted" }, "No trace: ", cell(tr.omitted, "", 300)));
    for (const w of tr.why || []) out.push(h("p", { class: "why-line" }, cell(w, "", 300)));
    return out;
  }
  const nodes = traceNodes(tr);
  const why = h("ul", { class: "why-lines", id: o.idp + "-lines", "aria-label": "why" }, (tr.why || []).map((w) => h("li", {}, cell(w, "", 300))));
  if ((tr.why || []).length) out.push(why);
  if (tr.truncated) out.push(h("p", { class: "dim", id: o.idp + "-cut" }, "The trace is cut: ", cell(tr.truncated, "", 40), " (the decided nodes are kept first)"));
  const sel = nodes.find((n) => n.id === o.sel) || null;
  const offs = u16Offsets(tr.source);
  const [a, b] = sel ? spanU16(tr.source, sel.start, sel.end, offs) : [0, 0];
  out.push(sourceView(tr.source, o.roles(String(tr.source ?? "")), a, b, o.idp + "-src"));
  const kids = kidsOf(nodes);
  const shown = visibleNodes(nodes, o.fold, o.decidedOnly);
  const ul = h("ul", { class: "trace-tree", role: "tree", id: o.idp + "-tree", "aria-label": "the expression's sub-expressions and their values" });
  for (const n of shown) {
    const mark = nodeMark(n);
    const has = (kids.get(n.id) || 0) > 0;
    const folded = has && o.fold.has(n.id);
    const on = sel === n;
    const li = h("li", { role: "treeitem", class: "tnode" + (on ? " on" : "") + (mark ? " t-" + mark : ""), "data-id": n.id, "aria-level": (Number(n.depth) || 0) + 1, "aria-selected": on ? "true" : "false", "aria-expanded": has ? String(!folded) : null });
    li.style.paddingLeft = Math.min(Number(n.depth) || 0, 24) * 14 + "px";
    if (has) {
      const t = h("button", { type: "button", class: "btn plain small tfold", id: o.idp + "-f-" + n.id, "aria-label": (folded ? "expand " : "collapse ") + oneLine(nodeText(n), 60) }, folded ? "▸" : "▾");
      t.onclick = () => o.onFold(n.id);
      put(li, t);
    } else put(li, h("span", { class: "tfold", "aria-hidden": "true" }, " "));
    const btn = h("button", { type: "button", class: "tsel", id: o.idp + "-n-" + n.id, "aria-pressed": on ? "true" : "false" },
      h("span", { class: "tglyph", "aria-hidden": "true" }, GLYPH.get(mark) || " "),
      cell(nodeText(n), "mono grow ttext", 120), n.op ? h("span", { class: "dim mono" }, oneLine(n.op, 20)) : null,
      cell(valueText(n, o.lossy), "mono tval" + (n.state === "error" ? " err-t" : n.state === "skipped" ? " dim" : ""), 200));
    btn.setAttribute("aria-label", oneLine(nodeText(n), 120) + (mark ? ", " + mark : "") + (n.state === "value" ? ", " + oneLine(valueText(n, o.lossy), 120) : n.state === "error" ? ", " + oneLine(n.error, 120) : ""));
    btn.onclick = () => o.onSel(n.id);
    put(li, btn);
    ul.append(li);
  }
  out.push(ul);
  const all = h("button", { type: "button", class: "btn small", id: o.idp + "-all" }, o.allLabel);
  all.onclick = () => o.onAll();
  out.push(h("div", { class: "why-foot" }, h("span", { class: "dim grow" }, shown.length + " of " + nodes.length + " nodes · * decided, - skipped, ! error"), all));
  return out;
}
