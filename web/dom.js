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
// mark) and the line and paragraph separators are shown escaped as the TUI
// and the diagram show them (internal/textsafe: \u200b, and \ue0001 past
// the BMP, \u and at least four hex digits), so two names that differ only
// by one are told apart. That is the one escape for a format character in
// every front end (the CLI's printable too). A carriage return ends a line
// only before a newline (\r\n); a lone one is dropped, as any other control
// character. internal/textsafe/testdata/vectors.json pins the two together.
// Long text is cut (the full text goes in the title).
const CONTROL = /[\u0000-\u0008\u000B-\u001F\u007F-\u009F]/g;
const FORMAT = /[\u2028\u2029\p{Cf}]/gu;
function escapeFormat(s) {
  return s.replace(FORMAT, (c) => "\\u" + c.codePointAt(0).toString(16).padStart(4, "0"));
}
export function oneLine(s, max = 300) {
  s = escapeFormat(String(s ?? "").replace(/\r?\n/g, "\\n").replace(/\t/g, " ").replace(CONTROL, ""));
  return s.length > max ? s.slice(0, max - 1) + "…" : s;
}

// clean keeps newlines (a description shown as a paragraph), drops the
// other control characters (a lone carriage return too) and escapes format
// characters as oneLine does; a tab is four spaces (textsafe.Clean).
export function clean(s) {
  return escapeFormat(String(s ?? "").replace(/\r\n/g, "\n").replace(/\t/g, "    ").replace(CONTROL, ""));
}

// cell is a single-line text span with its full text as the title.
export function cell(s, cls = "", max = 300) {
  const t = oneLine(s, max);
  const el = h("span", { class: cls || null }, t);
  if (t !== String(s ?? "")) el.title = clean(s).slice(0, 2000);
  return el;
}

export const $ = (id) => document.getElementById(id);

// clamp keeps a cursor v inside a list of n rows (0 when it is empty).
export const clamp = (v, n) => Math.min(Math.max(v, 0), Math.max(n - 1, 0));

// matches is a list filter's test: s holds q, ignoring case (anything is
// read as text); an empty q matches everything.
export const matches = (s, q) => !q || String(s ?? "").toLowerCase().includes(String(q).toLowerCase());

// sevMark is a row's worst problem as its mark: ✖ for an error, ⚠ for a
// warning, nothing else.
export const sevMark = (sev) => (sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", title: sev, "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null);

export const WIN = 100; // list rows rendered at once

// windowStart is the first row of a window of size rows over n rows that
// keeps cur in view, moving start as little as possible: lists render only
// that window, so 500 objects (or 3,000 fields) stay bounded.
export function windowStart(cur, start, n, size = WIN) {
  if (cur < start) start = cur;
  if (cur >= start + size) start = cur - size + 1;
  return Math.max(0, Math.min(start, Math.max(n - size, 0)));
}

// windowed is a list drawn as a window of size rows over n that keeps cur
// in view, moving as little as possible from win (windowStart): it returns
// {start, end, rows}, rows being draw(i) for each row in the window (the
// caller keeps start as its new win). up and down, when given, are the
// list's own "↑ N earlier" / "↓ N more" buttons: their text is set and each
// is hidden when no row lies that way; onPage(dir) is a click on one
// (-1 earlier, 1 later), which moves the cursor a page (pageFrom).
export function windowed({ n, cur, win, draw, up = null, down = null, onPage = null, size = WIN }) {
  const start = windowStart(cur, win, n, size);
  const end = Math.min(n, start + size);
  const rows = [];
  for (let i = start; i < end; i++) rows.push(draw(i));
  if (up) {
    up.hidden = start === 0;
    up.textContent = "↑ " + start + " earlier";
    if (onPage) up.onclick = () => onPage(-1);
  }
  if (down) {
    down.hidden = end >= n;
    down.textContent = "↓ " + (n - end) + " more";
    if (onPage) down.onclick = () => onPage(1);
  }
  return { start, end, rows };
}

// pageFrom is the cursor a page earlier (dir -1) or later than the window
// starting at win, over n rows: the window then starts there.
export function pageFrom(dir, win, n, size = WIN) {
  return dir < 0 ? Math.max(win - size, 0) : Math.min(win + size, n - 1);
}
