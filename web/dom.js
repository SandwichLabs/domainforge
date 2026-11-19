// DOM helpers for the workspaces. Everything model-derived goes into the
// page as text: h() sets attributes and text nodes only, never innerHTML,
// so a name like <img onerror=…> is shown, not parsed.

// h builds an element: h("li", {class: "row", role: "option"}, "text", child).
// Attributes named on* are refused (handlers go through .onclick in code);
// a null or false attribute is left out; children are strings (text
// nodes), nodes, arrays of either, or null.
export function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k.startsWith("on")) throw new Error("h: no inline handlers (" + k + ")");
    if (k === "class") el.className = v;
    else if (k === "text") el.textContent = v;
    else el.setAttribute(k, v === true ? "" : String(v));
  }
  append(el, children);
  return el;
}

// put appends children to el as h() does: strings become text nodes, arrays
// are flattened, and null, undefined and false are skipped (the DOM's own
// append would show them as "null"). fill replaces el's children the same
// way. Every child list built from model data goes through one of them.
export function put(el, ...children) {
  append(el, children);
  return el;
}

export function fill(el, ...children) {
  el.replaceChildren();
  append(el, children);
  return el;
}

function append(el, children) {
  for (const c of children) {
    if (c === null || c === undefined || c === false) continue;
    if (Array.isArray(c)) append(el, c);
    else if (c instanceof Node) el.append(c);
    else el.append(document.createTextNode(String(c)));
  }
}

// oneLine makes model or operation text fit a single-line cell: newlines
// show as \n, tabs as a space, other control characters (C0, DEL, C1) are
// dropped, and every format character (Unicode Cf, as Go's unicode.Cf:
// bidi controls, zero-width characters, the soft hyphen, a byte order
// mark) and the line and paragraph separators are shown escaped as the CLI
// and the TUI show them (\u200b; \U000e0001 past the BMP), so two names
// that differ only by one are told apart. Long text is cut (the full text
// goes in the title).
const CONTROL = /[\u0000-\u0008\u000B-\u001F\u007F-\u009F]/g;
const FORMAT = /[\u2028\u2029\p{Cf}]/gu;
function escapeFormat(s) {
  return s.replace(FORMAT, (c) => {
    const cp = c.codePointAt(0);
    return cp > 0xffff ? "\\U" + cp.toString(16).padStart(8, "0") : "\\u" + cp.toString(16).padStart(4, "0");
  });
}
export function oneLine(s, max = 300) {
  s = escapeFormat(String(s ?? "").replace(/\r\n|\r|\n/g, "\\n").replace(/\t/g, " ").replace(CONTROL, ""));
  return s.length > max ? s.slice(0, max - 1) + "…" : s;
}

// clean keeps newlines (a description shown as a paragraph), drops the
// other control characters and escapes format characters as oneLine does.
export function clean(s) {
  return escapeFormat(String(s ?? "").replace(/\r\n|\r/g, "\n").replace(/\t/g, "  ").replace(CONTROL, ""));
}

// cell is a single-line text span with its full text as the title.
export function cell(s, cls = "", max = 300) {
  const t = oneLine(s, max);
  const el = h("span", { class: cls || null }, t);
  if (t !== String(s ?? "")) el.title = clean(s).slice(0, 2000);
  return el;
}

export const $ = (id) => document.getElementById(id);
