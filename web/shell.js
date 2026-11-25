// The Simplified layout (docs/playground.md, Simplified layout): one page
// in two presentations, never a second UI. boot.js sets data-layout
// (simple or advanced) and data-nav (bar below 1024 px, rail from 1024 px)
// on <html> before first paint; this keeps them following the viewport's
// width, the viewer's choice and other tabs' changes, and the CSS keys on
// them. The workspace tabs are the bottom bar and the rail; the command
// bar itself moves into the command sheet and back, keeping the focus; More
// is a panel; dialogs become bottom sheets in CSS alone. Nothing reloads
// and no workspace state changes when the layout does.
import { h, $ } from "./dom.js";
import { panel } from "./forms.js";

const RECENT = 5;
const { mode, width } = window.dfLayout;

// createShell wires the layout. ctx: store (app.js's: try/catch inside),
// page, history() (the bar's lines), countsClick (the counts' busy-gated
// handler), cancelRun (Cancel's handler).
export function createShell(ctx) {
  const root = document.documentElement;
  const wideQ = matchMedia("(min-width: " + window.dfLayout.WIDE + "px)");
  const deskQ = matchMedia("(min-width: " + window.dfLayout.DESK + "px)");
  const splitQ = matchMedia("(min-width: " + window.dfLayout.SPLIT + "px)");
  // The choice: what the store held at start-up, then what the toggle set
  // (kept here too, so a store that throws keeps it for the page's life).
  let choice = ctx.store.get("layout", null);
  if (choice !== "simple" && choice !== "advanced") choice = null;
  const state = { mode: "", nav: "", pane: "", choice, wide: false, deferred: 0 };
  ctx.page.layout = state;

  const bar = document.querySelector(".bar");
  const home = document.createComment("command bar");
  bar.before(home);
  const sheet = $("cmd-sheet");
  const slot = $("cmd-sheet-slot");
  // An IME composition in the bar: a move would end it, so the layout
  // waits for compositionend (pending).
  let composing = false;
  let pending = false;
  bar.addEventListener("compositionstart", () => { composing = true; }, true);
  bar.addEventListener("compositionend", () => {
    composing = false;
    if (pending) {
      pending = false;
      apply();
    }
  }, true);
  // flipCloses counts the sheet's closes a layout change made: their close
  // events must not move the focus to >_ (a later flip may be Simplified).
  let flipCloses = 0;

  // held is the bar's element that has the focus (with its caret), or null.
  function held() {
    const a = document.activeElement;
    if (!a || a === document.body || !(bar.contains(a) || sheet.contains(a))) return null;
    const el = bar.contains(a) ? a : $("cmd");
    const caret = typeof el.selectionStart === "number" ? [el.selectionStart, el.selectionEnd, el.selectionDirection] : null;
    return { el, caret };
  }

  function apply() {
    const m = mode(width(), state.choice);
    if (m !== state.mode && composing && bar.contains(document.activeElement)) {
      pending = true;
      state.deferred++;
      return;
    }
    const wide = wideQ.matches;
    const nav = wide ? "rail" : "bar";
    state.wide = wide;
    $("layout-toggle").hidden = !wide;
    $("layout-simple").setAttribute("aria-pressed", String(m === "simple"));
    $("layout-advanced").setAttribute("aria-pressed", String(m === "advanced"));
    root.dataset.nav = nav;
    state.nav = nav;
    const pane = splitQ.matches ? "split" : "drill";
    const paneChanged = pane !== state.pane;
    root.dataset.pane = pane;
    state.pane = pane;
    const modeChanged = m !== state.mode;
    if (m !== state.mode) {
      const had = state.mode ? held() : null;
      if (m === "advanced") {
        if (sheet.open) {
          flipCloses++;
          sheet.close();
        }
        home.after(bar);
      } else {
        slot.append(bar);
      }
      root.dataset.layout = m;
      state.mode = m;
      // The focus stays where it was typing: the docked bar, or the sheet
      // opened around it; the caret and the text with it.
      if (had) {
        if (m === "simple") openCommand();
        had.el.focus({ preventScroll: true });
        if (had.caret) {
          try {
            had.el.setSelectionRange(...had.caret);
          } catch { /* not a text control */ }
        }
      }
    }
    sync();
    // The workspaces drawn differently in Simplified (Domain's cards,
    // Projects' cards) render again.
    if ((modeChanged || paneChanged) && ctx.changed) ctx.changed();
  }

  // choose is the toggle: the viewer's choice, stored (in memory when the
  // store throws).
  function choose(m) {
    state.choice = m;
    ctx.store.set("layout", m);
    apply();
  }
  $("layout-simple").addEventListener("click", () => choose("simple"));
  $("layout-advanced").addEventListener("click", () => choose("advanced"));
  wideQ.addEventListener("change", apply);
  deskQ.addEventListener("change", apply);
  splitQ.addEventListener("change", apply);

  // sync marks More current while a workspace it holds is shown (switchTo
  // and showStatus call it).
  function sync() {
    const more = $("ws-tab-more");
    const on = ["flows", "rules", "command"].includes(ctx.page.workspace);
    more.classList.toggle("on", on);
    if (on && state.nav === "bar" && state.mode === "simple") more.setAttribute("aria-current", "page");
    else more.removeAttribute("aria-current");
    // The command sheet's read-only line follows the lock (showStatus).
    $("cmd-sheet-ro").hidden = !(ctx.page.project && !ctx.page.writable);
  }

  // The theme: system (no attribute), light or dark; stored.
  function theme(t) {
    if (t === "light" || t === "dark") root.dataset.theme = t;
    else delete root.dataset.theme;
  }
  theme(ctx.store.get("theme", "system"));

  // The command sheet: the bar inside, Recent from its history.
  function msg(text) {
    $("cmd-sheet-msg").textContent = text;
  }
  function recent() {
    const lines = [];
    const hist = ctx.history();
    for (let i = hist.length - 1; i >= 0 && lines.length < RECENT; i--) {
      if (!lines.includes(hist[i])) lines.push(hist[i]);
    }
    const ul = $("cmd-recent");
    ul.replaceChildren(...lines.map((line, i) => {
      const b = h("button", { type: "button", class: "btn plain recent", id: "cmd-recent-" + i }, line);
      b.addEventListener("click", () => {
        $("cmd").value = line;
        $("cmd").focus();
        if (ctx.lineSet) ctx.lineSet(); // the preview of the line before goes
      });
      return h("li", {}, b);
    }));
    $("cmd-recent-wrap").hidden = lines.length === 0;
  }
  function openCommand() {
    if (state.mode !== "simple") return;
    sync();
    msg("");
    recent();
    if (!sheet.open) sheet.showModal();
    $("cmd").focus();
    if (ctx.opened) ctx.opened(); // the completions for what the bar holds
  }
  $("cmd-open").addEventListener("click", openCommand);
  $("cmd-sheet-close").addEventListener("click", () => sheet.close());
  sheet.addEventListener("close", () => {
    if (flipCloses > 0) {
      flipCloses--;
      return;
    }
    if (state.mode === "simple") $("cmd-open").focus({ preventScroll: true });
  });

  // focusBar is ; and every "Focus the command bar": the sheet in
  // Simplified, the docked bar in Advanced.
  function focusBar() {
    if (state.mode === "simple") openCommand();
    else $("cmd").focus();
  }

  // More: the workspaces the bar leaves out, the theme, Import and Export.
  function openMore() {
    panel("More", (dlg, close) => {
      const body = h("div", { class: "fields more-sheet" });
      const go = (id, label) => {
        const b = h("button", { type: "button", class: "btn plain more-row", id: "more-" + id }, label);
        b.addEventListener("click", () => {
          close();
          $("ws-tab-" + id).click();
        });
        return b;
      };
      body.append(
        h("div", { class: "more-group", role: "group", "aria-label": "Workspaces" }, go("flows", "Flows"), go("rules", "Rules"), go("command", "Log")),
      );
      // Imports: the open project's, read-only (Projects' Imports tab).
      const imp = h("button", { type: "button", class: "btn plain more-row", id: "more-imports" }, "Imports (read-only)");
      imp.addEventListener("click", () => {
        close();
        if (ctx.imports) ctx.imports();
      });
      body.append(h("div", { class: "more-group", role: "group", "aria-label": "Project" }, imp));
      const cur = root.dataset.theme || "system";
      const themes = h("div", { class: "seg", role: "group", "aria-label": "Theme" });
      for (const [t, label] of [["system", "System"], ["light", "Light"], ["dark", "Dark"]]) {
        const b = h("button", { type: "button", class: "btn", id: "theme-" + t, "aria-pressed": String(cur === t) }, label);
        b.addEventListener("click", () => {
          theme(t);
          ctx.store.set("theme", t);
          for (const x of themes.children) x.setAttribute("aria-pressed", String(x === b));
        });
        themes.append(b);
      }
      body.append(h("div", { class: "muted small" }, "Theme"), themes);
      const xfer = (id, label, target) => {
        const b = h("button", { type: "button", class: "btn" + (id === "export" ? " primary" : ""), id: "more-" + id }, label);
        b.addEventListener("click", () => {
          close();
          $(target).click();
        });
        return b;
      };
      body.append(h("div", { class: "actions" }, xfer("import", "Import .zip", "import-button"), xfer("export", "Export .zip", "export-button")));
      body.append(h("p", { class: "muted" }, $("banner").textContent));
      body.append(h("p", { class: "muted" }, "Advanced, the keyboard-first layout, is offered on screens 1024 px and wider."));
      dlg.append(body);
    }, "sheet");
    $("more-flows").focus();
  }
  $("ws-tab-more").addEventListener("click", openMore);
  $("problems-button").addEventListener("click", ctx.countsClick);
  $("run-cancel").addEventListener("click", ctx.cancelRun);

  // Another tab changed the choice or the theme: this one follows.
  addEventListener("storage", (ev) => {
    if (ev.key === "domainforge.layout") {
      const v = window.dfLayout.read("layout");
      state.choice = v === "simple" || v === "advanced" ? v : null;
      apply();
    } else if (ev.key === "domainforge.theme") {
      theme(window.dfLayout.read("theme"));
    }
  });

  apply();
  return {
    state,
    sync,
    focusBar,
    simple: () => state.mode === "simple",
    // sent: the bar's submit sent the command (the Log shows it): the
    // sheet closes. refused: it did not; the sheet says why.
    sent() {
      if (sheet.open) sheet.close();
    },
    refused(text) {
      if (sheet.open) msg(text);
    },
  };
}
