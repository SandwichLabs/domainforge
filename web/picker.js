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
    if (act) {
      input.setAttribute("aria-activedescendant", act.id);
      // The list scrolls to the chosen row, never the dialog under it
      // (scrollIntoView would scroll the form too, and when the list
      // closes on blur the form jumps back: a click on Save would land on
      // whatever moved under the pointer). The list is the row's
      // offsetParent (absolutely positioned).
      const top = act.offsetTop;
      const bottom = top + act.offsetHeight;
      if (top < ul.scrollTop) ul.scrollTop = top;
      else if (bottom > ul.scrollTop + ul.clientHeight) ul.scrollTop = bottom - ul.clientHeight;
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
  });
  input.addEventListener("focus", () => { open = true; draw(); });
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
