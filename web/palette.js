// The command palette (: in a workspace), shared by the workspaces: one
// box over the workspace's commands (each with its key and its CLI form for
// the element it acts on now) and its elements. Ranked exact, prefix,
// substring, then fuzzy; a disabled command says why when chosen.
import { h, put, fill, cell } from "./dom.js";
import { panel } from "./forms.js";

// BAR_KEY focuses the command bar from every workspace (app.js); bound
// nowhere else. Each palette's "Focus the command bar" shows it.
export const BAR_KEY = ";";

// score ranks a palette entry for a query: an exact name, then a prefix,
// then a substring, then the letters in order (fuzzy); -1 is no match.
export function score(q, text, extra) {
  q = q.toLowerCase();
  const s = text.toLowerCase();
  if (!q) return 0;
  if (s === q) return 4;
  if (s.startsWith(q)) return 3;
  if (s.includes(q)) return 2;
  const all = (s + " " + extra.toLowerCase());
  let i = 0;
  for (const ch of all) if (ch === q[i]) i++;
  return i === q.length ? 1 : -1;
}

// openPalette opens the palette over entries: [{group, text, key, cli,
// off (why it cannot run now: a string, or true with why), run}]. toast
// reports a disabled entry. busy() is the workspace's busy rule, asked when
// an entry is chosen (the palette may have opened before the workspace
// got busy): true means the choice is ignored (and counted), and the
// palette stays open.
export function openPalette({ entries, why = "", toast, busy = () => false }) {
  panel("Command palette", (dlg, close) => {
    const input = h("input", { type: "text", id: "palette-q", role: "combobox", "aria-expanded": "true", "aria-controls": "palette-list", "aria-autocomplete": "list", spellcheck: "false", autocomplete: "off", "aria-label": "Search commands and elements" });
    const ul = h("ul", { id: "palette-list", role: "listbox", class: "list palette", "aria-label": "Results" });
    let cur = 0;
    let rows = [];
    const all = entries;
    const draw = () => {
      const q = input.value.trim();
      rows = all.map((e, i) => ({ e, i, sc: score(q, e.text, e.cli || "") })).filter((x) => x.sc >= 0)
        .sort((a, b) => b.sc - a.sc || a.i - b.i).slice(0, 60).map((x) => x.e);
      cur = Math.min(cur, Math.max(rows.length - 1, 0));
      fill(ul, ...rows.map((e, i) => {
        const li = h("li", { role: "option", id: "pal-" + i, "aria-selected": i === cur ? "true" : "false", "aria-disabled": e.off ? "true" : null, class: "row" + (i === cur ? " on" : "") + (e.off ? " off" : "") },
          h("span", { class: "dim grp" }, e.group), cell(e.text, "grow", 120), e.cli ? cell(e.cli, "dim cli", 80) : null, e.key ? h("span", { class: "key" }, e.key) : null);
        li.onclick = () => choose(i);
        return li;
      }));
      if (!rows.length) put(ul, h("li", { class: "empty" }, "Nothing matches"));
      input.setAttribute("aria-activedescendant", rows.length ? "pal-" + cur : "");
    };
    const choose = (i) => {
      const e = rows[i];
      if (!e) return;
      if (busy()) return;
      if (e.off) {
        toast(typeof e.off === "string" ? e.off : why);
        return;
      }
      close();
      e.run();
    };
    input.addEventListener("input", () => { cur = 0; draw(); });
    input.addEventListener("keydown", (ev) => {
      if (ev.isComposing || ev.keyCode === 229) return; // an IME is composing: its keys are not ours
      if (ev.key === "ArrowDown") { cur = Math.min(cur + 1, rows.length - 1); draw(); ev.preventDefault(); }
      else if (ev.key === "ArrowUp") { cur = Math.max(cur - 1, 0); draw(); ev.preventDefault(); }
      else if (ev.key === "Enter") { choose(cur); ev.preventDefault(); }
    });
    put(dlg, h("div", { class: "fields" }, h("label", { for: "palette-q", class: "sr-only" }, "Search commands and elements"), input, ul));
    draw();
    setTimeout(() => input.focus(), 0);
  }, "palette-dialog");
  document.getElementById("palette-q")?.focus();
}
