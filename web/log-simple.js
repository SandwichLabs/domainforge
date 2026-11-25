// The Log in the Simplified layout (docs/playground.md, Simplified layout:
// Log; board MobileLog): the session's commands as cards, newest first:
// the CLI line, the result glyph (✓, ⚠ with problems, ✖ failed), when, a
// one-line result and the problem counts; a tap expands one to its output,
// with Copy and Run again (the line in the command sheet: Run there sends
// it, as typed, through the bar's submit). Filter chips: All, ✖ (failed or
// with errors), ⚠ (with warnings) and Writes (wrote a file). The output
// pane (#output) stays what Advanced shows; the cards are a second view of
// the same entries. Nothing here runs in Advanced.
import { h, $, fill, oneLine } from "./dom.js";
import { simple, needs } from "./layout.js";

const MAX = 500; // cards kept; older ones drop off (the output keeps them)
const SHOWN = 100; // drawn before "N earlier"


// counts reads an envelope's problems (a bar run with --json), else none.
function countsOf(stdout) {
  const t = String(stdout || "").trim();
  if (!t.startsWith("{") || t.length > 4 << 20) return null;
  try {
    const env = JSON.parse(t);
    return Array.isArray(env.problems) ? env.problems : null;
  } catch {
    return null;
  }
}

// createLogCards: ctx gives page and runAgain(line).
export function createLogCards(ctx) {
  needs("log-simple", ctx, ["page", "runAgain"]);
  const { page } = ctx;
  const items = [];
  let seq = 0;
  let filter = "all";
  const open = new Set();
  const hhmm = () => {
    const d = new Date();
    return String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0");
  };

  // note records an entry: kind is run (the bar's), action (a workspace's
  // write) or read (a workspace's read, replaced in place by key while it
  // is the last).
  function note(kind, e, el, key = "") {
    const ps = kind === "run" ? countsOf(e.stdout) : e.problems || null;
    const errors = ps ? ps.filter((p) => p.severity === "error").length : 0;
    const warnings = ps ? ps.filter((p) => p.severity === "warning").length : 0;
    const last = items[items.length - 1];
    let it = key && last && last.key === key ? last : null;
    if (!it) {
      it = { id: ++seq, key };
      items.push(it);
      if (items.length > MAX) items.splice(0, items.length - MAX);
    }
    // Run again is for the bar's own commands only: a real command line
    // (domainforge …), typed, with no Input (stdin) it would lose; never a
    // workspace's write, an undo's project restore, an import's runs or an
    // action shown in parentheses ((export …), (rename …), (delete …)).
    const again = kind === "run" && /^domainforge /.test(String(e.shown || "")) && !e.stdin && !e.noAgain && !!String(e.line || "").trim();
    Object.assign(it, { again, kind, shown: String(e.shown || ""), line: kind === "run" ? String(e.line || "") : String(e.shown || "").replace(/^domainforge /, ""), exit: e.exit, wrote: !!e.wrote, errors, warnings, summary: String(e.summary || ""), el, at: hhmm() });
    render();
  }
  function clear() {
    items.length = 0;
    open.clear();
    render();
  }

  const failed = (it) => it.exit !== 0 || it.errors > 0;
  const FILTERS = [["all", "All", () => true], ["err", "✖", failed], ["warn", "⚠", (it) => it.warnings > 0], ["writes", "Writes", (it) => it.wrote]];

  function card(it) {
    const glyph = failed(it) ? "✖" : it.warnings ? "⚠" : "✓";
    const cls = failed(it) ? "err-t" : it.warnings ? "warn-t" : "good";
    const isOpen = open.has(it.id);
    const count = [it.errors ? "✖ " + it.errors : "", it.warnings ? "⚠ " + it.warnings : ""].filter(Boolean).join(" ");
    const meta = it.at + " · " + (it.exit !== 0 ? "exit " + it.exit : it.wrote ? "wrote files" : it.kind === "read" ? "read" : "done") + (it.summary ? " · " + oneLine(it.summary, 120) : "");
    const b = h("button", { type: "button", class: "btn plain log-card" + (isOpen ? " open" : ""), id: "lc-" + it.id, "aria-expanded": String(isOpen) },
      h("span", { class: "log-glyph " + cls, "aria-hidden": "true" }, glyph),
      h("span", { class: "log-text" }, h("span", { class: "log-line" }, oneLine(it.shown, 400)), h("span", { class: "log-meta muted" }, meta)),
      count ? h("span", { class: "log-count " + (it.errors ? "err-t" : "") }, count) : null);
    b.setAttribute("aria-label", (failed(it) ? "failed: " : it.warnings ? "with warnings: " : "done: ") + oneLine(it.shown, 200) + ", " + meta + (count ? ", " + count : ""));
    b.onclick = () => {
      if (open.has(it.id)) open.delete(it.id);
      else open.add(it.id);
      render();
      $("lc-" + it.id)?.focus({ preventScroll: true });
    };
    const li = h("li", { "data-kind": it.kind }, b);
    if (isOpen) {
      const text = it.el ? [...it.el.querySelectorAll("pre, .exit")].map((x) => x.textContent).join("\n") : it.summary;
      const copy = h("button", { type: "button", class: "btn small", id: "lc-copy-" + it.id }, "Copy");
      copy.onclick = () => {
        try {
          navigator.clipboard.writeText(it.line).catch(() => {});
        } catch { /* no clipboard here */ }
      };
      const again = h("button", { type: "button", class: "btn small primary", id: "lc-again-" + it.id }, "Run again");
      again.title = "Puts the line in the command sheet: Run there sends it";
      again.onclick = () => ctx.runAgain(it.line);
      li.append(h("div", { class: "log-detail" }, h("pre", { class: "mono small" }, text ? text.slice(0, 1 << 16) : "(no output)"),
        h("div", { class: "actions" }, copy, it.again ? again : null)));
    }
    return li;
  }

  function render() {
    const el = $("log-simple");
    if (!simple() || page.workspace !== "command") return;
    const shownItems = [...items].reverse();
    const pick = FILTERS.find((f) => f[0] === filter) || FILTERS[0];
    const chips = FILTERS.map(([k, label, fn]) => {
      const n = items.filter(fn).length;
      const b = h("button", { type: "button", class: "btn chip-f" + (k === "err" ? " err-t" : ""), id: "lf-" + k, "aria-pressed": String(filter === k) }, label + " " + n);
      b.onclick = () => {
        filter = k;
        render();
        $("lf-" + k)?.focus({ preventScroll: true });
      };
      return b;
    });
    const xs = shownItems.filter(pick[2]);
    const list = h("ul", { class: "log-cards", "aria-label": "Commands, newest first" }, xs.slice(0, SHOWN).map(card));
    if (!xs.length) list.append(h("li", { class: "muted pad" }, items.length ? "None of this kind." : "No commands yet: >_ opens the command sheet."));
    const more = xs.length > SHOWN ? h("p", { class: "muted small" }, (xs.length - SHOWN) + " earlier (the full output is in Advanced, or Export)") : null;
    const keep = document.activeElement && el.contains(document.activeElement) ? document.activeElement.id : "";
    fill(el, h("div", { class: "simple-head" }, h("h1", {}, "Log"), h("span", { class: "mono small muted" }, "This session · " + items.length + " commands, newest first")),
      h("div", { class: "log-chips", role: "group", "aria-label": "Filter" }, chips), list, more);
    if (keep && $(keep)) $(keep).focus({ preventScroll: true });
  }

  return { note, clear, render, state: () => ({ items: items.map((it) => ({ again: it.again, shown: it.shown, exit: it.exit, wrote: it.wrote, errors: it.errors, warnings: it.warnings, kind: it.kind })), filter, open: [...open] }) };
}
