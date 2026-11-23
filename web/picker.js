// A picker field for the forms (forms.js, type "custom"): the TUI's choice
// field with create (internal/tui/form.go), used for a transition's event.
// Typing filters the choices fuzzily (best first; ties keep the given
// order, recent first); up and down move through them, and while the typed
// text names none of them the list ends with "+ create new <what> <text>".
// Only that row, chosen explicitly (up/down or a click), creates: the value
// is the chosen row's, never the typed text, so enter on text that names no
// choice is refused (missing says why) and nothing is created by accident.
// A combobox over a listbox with aria-activedescendant.
import { h, fill, oneLine } from "./dom.js";

// fuzzy is the TUI's fuzzy match (internal/tui/palette.go): the letters of
// q in order in s, scored for runs, word starts and capitals; scattered
// letters are no match. Returns the score, or -1.
function fuzzy(q, s) {
  const qr = [...q.toLowerCase()];
  const orig = [...s];
  const sr = [...s.toLowerCase()];
  if (sr.length !== orig.length) return -1; // a case mapping changed the length: no fuzzy match
  const letter = (c) => /[\p{L}\p{N}]/u.test(c);
  let score = 0;
  let j = 0;
  let last = -2;
  let runs = 0;
  for (let i = 0; i < sr.length; i++) {
    const r = sr[i];
    if (j < qr.length && r === qr[j]) {
      score++;
      if (i === last + 1) score += 3;
      else if (qr[j] !== " ") runs++;
      if (i === 0 || !letter(sr[i - 1]) || (orig[i] !== orig[i].toLowerCase() && orig[i] === orig[i].toUpperCase())) score += 2;
      last = i;
      j++;
    }
  }
  if (j < qr.length || runs > Math.floor((qr.length + 1) / 2)) return -1;
  const ls = s.toLowerCase();
  const lq = q.toLowerCase();
  const name = ls.split(" ")[0];
  if (name === lq || name.endsWith("." + lq)) score += 20;
  if (ls.startsWith(lq)) score += 15;
  else if (ls.includes(lq)) score += 10;
  return score - Math.floor(sr.length / 12);
}

let seq = 0;

// picker builds the field: what ("event") names the elements, choices the
// names in order (recent first). onChange runs when the value changes.
// The value is "" until a row is chosen; value chooses one at the start.
// create: false has no "+ create new" row (a flow step's pickers: core
// creates no object for them), and label shows a choice (lead: "on").
export function picker({ what, choices, onChange = () => {}, create = true, value: start = "", lead = "on" }) {
  const id = "pk-" + ++seq;
  const input = h("input", { type: "text", id, role: "combobox", "aria-autocomplete": "list", "aria-expanded": "false", "aria-controls": id + "-l", spellcheck: "false", autocomplete: "off" });
  const ul = h("ul", { id: id + "-l", role: "listbox", class: "list palette picker", "aria-label": "Choices" });
  const note = h("div", { class: "muted hint", id: id + "-n" });
  ul.hidden = true;
  let choice = start && choices.includes(start) ? choices.indexOf(start) : -1; // index into options(); -1: nothing chosen
  let open = false;

  const typed = () => input.value.trim();
  const filtered = () => {
    const q = input.value.trim().toLowerCase(); // as typed() reads it
    if (!q) return choices;
    return choices.map((c, i) => ({ c, i, sc: fuzzy(q, c) })).filter((x) => x.sc >= 0)
      .sort((a, b) => b.sc - a.sc || a.i - b.i).map((x) => x.c);
  };
  // createRow is the index of the "+ create new" row, or -1: nothing
  // typed, or the text names a choice.
  const createRow = () => (!create || !typed() || choices.includes(typed()) ? -1 : filtered().length);
  const count = () => filtered().length + (createRow() >= 0 ? 1 : 0);
  const creating = () => choice >= 0 && choice === createRow();
  const value = () => {
    if (creating()) return typed();
    const fl = filtered();
    return choice >= 0 && choice < fl.length ? fl[choice] : "";
  };
  let was = value();
  const changed = () => {
    const v = value();
    if (v !== was) {
      was = v;
      onChange(v);
    }
  };
  // missing is why the field has no value (the TUI's words).
  const missing = () => {
    if (!create) return typed() && filtered().length === 0 ? "no such " + what + ": pick one of the list (↑↓)" : "pick the " + what + " (↑↓)";
    if (typed() && filtered().length === 0) return "no such " + what + " — choose + create new " + what + " (↑↓)";
    return "pick an " + what + ", or type a new one's name and choose + create new";
  };

  // band is the part of the page the field's scrolled ancestors (the
  // form's fields, the dialog) and the viewport leave visible: {top,
  // bottom} in client coordinates, and sc the nearest of those ancestors.
  const band = () => {
    let top = 0;
    let bottom = window.innerHeight;
    let sc = null;
    for (let p = ul.parentElement; p && p !== document.body; p = p.parentElement) {
      const s = getComputedStyle(p);
      if (s.overflowY !== "visible") {
        const r = p.getBoundingClientRect();
        top = Math.max(top, r.top + p.clientTop);
        bottom = Math.min(bottom, r.top + p.clientTop + p.clientHeight);
        sc = sc || p;
      }
      if (p.tagName === "DIALOG") break;
    }
    return { top, bottom, sc };
  };
  // fit sizes the open list to the visible part below the input (above
  // it when there is more room there), so every row the list scrolls to
  // is on screen: a list that ran past the form's clipped bottom would
  // hide its chosen row with nothing left to scroll. Below, it also stops
  // at the end of the form's content: a list that grew the form's
  // scrollable height would shrink it again as it closes on blur, the form
  // would move under the pointer, and a click on a button there would land
  // on what moved (an absolutely placed list counts in its scroll
  // container's scrollable area).
  const fit = () => {
    ul.classList.remove("above");
    ul.style.maxHeight = "";
    const b = band();
    let end = b.bottom;
    if (b.sc) {
      ul.hidden = true;
      const sh = b.sc.scrollHeight; // the content without the list
      ul.hidden = false;
      end = Math.min(end, b.sc.getBoundingClientRect().top + b.sc.clientTop - b.sc.scrollTop + sh);
    }
    const cap = ul.getBoundingClientRect().height; // the CSS max (30vh) or less
    const ir = input.getBoundingClientRect();
    const below = end - ir.bottom - 6;
    const above = ir.top - b.top - 6;
    const up = below < Math.min(cap, 160) && above > below;
    if (up) ul.classList.add("above");
    ul.style.maxHeight = Math.max(Math.min(cap, up ? above : below), 44) + "px";
  };
  // reveal scrolls only the list, never the form or the dialog under it
  // (scrollIntoView scrolls every ancestor: the form moved, jumped back
  // when the list closed on blur, and a click on Save landed on whatever
  // moved under the pointer). Offsets are taken relative to the list's
  // visible part.
  const reveal = (act) => {
    const lr = ul.getBoundingClientRect();
    const b = band();
    const top = Math.max(lr.top + ul.clientTop, b.top);
    const bottom = Math.min(lr.top + ul.clientTop + ul.clientHeight, b.bottom);
    const ar = act.getBoundingClientRect();
    if (ar.top < top || bottom - top < ar.height) ul.scrollTop -= top - ar.top;
    else if (ar.bottom > bottom) ul.scrollTop += ar.bottom - bottom;
  };

  const draw = () => {
    const fl = filtered();
    // A window of 50 rows that keeps the chosen one in it.
    const start = Math.max(0, Math.min(choice - 25, fl.length - 50));
    const rows = fl.slice(start, start + 50).map((c, j) => {
      const i = start + j;
      const li = h("li", { role: "option", id: id + "-o" + i, "aria-selected": i === choice ? "true" : "false", class: "row" + (i === choice ? " on" : ""), "data-value": c }, h("span", { class: "grow" }, oneLine(c, 120)));
      li.onmousedown = (ev) => ev.preventDefault(); // the input keeps the focus
      li.onclick = () => { choice = i; draw(); changed(); };
      return li;
    });
    const cr = createRow();
    if (cr >= 0 && cr < start + 51) {
      const on = choice === cr;
      const li = h("li", { role: "option", id: id + "-o" + cr, "aria-selected": on ? "true" : "false", class: "row create" + (on ? " on" : ""), "data-create": "true" },
        h("span", { class: "grow" }, "+ create new " + what + " " + oneLine(typed(), 120)));
      li.onmousedown = (ev) => ev.preventDefault();
      li.onclick = () => { choice = cr; draw(); changed(); };
      rows.push(li);
    }
    fill(ul, rows);
    ul.hidden = !open || rows.length === 0;
    input.setAttribute("aria-expanded", ul.hidden ? "false" : "true");
    const act = choice >= 0 ? ul.querySelector("#" + id + "-o" + choice) : null;
    if (!ul.hidden) fit();
    if (act) {
      input.setAttribute("aria-activedescendant", act.id);
      if (!ul.hidden) reveal(act);
    } else input.removeAttribute("aria-activedescendant");
    const v = value();
    note.textContent = v ? (creating() ? "creates the " + what + " " + oneLine(v, 120) : lead + " " + oneLine(v, 120)) : missing();
  };

  input.addEventListener("input", () => {
    open = true;
    // The first match after the filter changed; none with no match (the
    // create row is never chosen for the user).
    choice = filtered().length ? 0 : -1;
    draw();
    changed();
    startWatch();
  });
  // While the list is open, what is around it may move (a check's result
  // line appears above the field, a row is added): each frame the list is
  // fitted again when the input or the visible part moved, and the chosen
  // row kept in view, so it is never left clipped.
  let watching = 0;
  let last = "";
  const watch = () => {
    watching = 0;
    if (!open || ul.hidden || !input.isConnected) return;
    const ir = input.getBoundingClientRect();
    const b = band();
    const now = ir.top + "," + ir.bottom + "," + b.top + "," + b.bottom;
    if (now !== last) {
      last = now;
      fit();
      const act = choice >= 0 ? ul.querySelector("#" + id + "-o" + choice) : null;
      if (act) reveal(act);
    }
    watching = requestAnimationFrame(watch);
  };
  const startWatch = () => { if (!watching) { last = ""; watching = requestAnimationFrame(watch); } };
  input.addEventListener("focus", () => { open = true; draw(); startWatch(); });
  input.addEventListener("blur", () => { open = false; draw(); });
  input.addEventListener("keydown", (ev) => {
    if (ev.isComposing || ev.keyCode === 229) return; // an IME is composing: its keys are not ours
    if (ev.key === "Escape" && !ul.hidden) {
      // Escape closes the list first, not the dialog.
      open = false;
      draw();
      ev.preventDefault();
      ev.stopPropagation();
      return;
    }
    if (ev.key !== "ArrowDown" && ev.key !== "ArrowUp") return;
    const n = count();
    open = true;
    if (n) choice = ev.key === "ArrowDown" ? Math.min(choice + 1, n - 1) : Math.max(choice - 1, 0);
    draw();
    changed();
    startWatch();
    ev.preventDefault();
  });
  draw();

  return {
    input,
    el: h("div", { class: "picker-wrap" }, input, ul, note),
    describedBy: note.id,
    value,
    missing,
    creating,
    // choices may be replaced (another tab added one): the chosen value
    // is kept when it is still there.
    get choices() { return choices; },
  };
}
