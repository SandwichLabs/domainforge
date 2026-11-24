// The Simplified layout (docs/playground.md, Simplified layout): a second
// presentation of the same page, never a second UI. It sets data-layout
// (simple or advanced) and data-nav (bar below 1024 px, rail from 1024 px)
// on <html> from the viewport's width and the viewer's choice; the CSS
// keys on them. The workspace tabs are the bottom bar and the rail; the
// command bar itself moves into the command sheet and back; More is a
// panel; dialogs become bottom sheets in CSS alone. Nothing reloads and no
// workspace state changes when the layout does.
import { h, $ } from "./dom.js";
import { panel } from "./forms.js";

const WIDE = 1024; // from here the toggle is offered
const DESK = 1200; // from here Advanced is the default
const RECENT = 5;

// mode is the layout for a width and a stored choice: Simplified only
// below WIDE; else the choice, else the width's default.
export function mode(width, choice) {
  if (width < WIDE) return "simple";
  if (choice === "simple" || choice === "advanced") return choice;
  return width < DESK ? "simple" : "advanced";
}

// createShell wires the layout. ctx: store (app.js's: try/catch inside),
// page, history() (the bar's lines), countsClick (the counts' busy-gated
// handler), switchTo.
export function createShell(ctx) {
  const root = document.documentElement;
  const wideQ = matchMedia("(min-width: " + WIDE + "px)");
  const deskQ = matchMedia("(min-width: " + DESK + "px)");
  // The choice: what the store held at start-up, then what the toggle set
  // (kept here too, so a store that throws keeps it for the page's life).
  let choice = ctx.store.get("layout", null);
  if (choice !== "simple" && choice !== "advanced") choice = null;
  const state = { mode: "", nav: "", choice, wide: false };
  ctx.page.layout = state;

  const bar = document.querySelector(".bar");
  const home = document.createComment("command bar");
  bar.before(home);
  const sheet = $("cmd-sheet");
  const slot = $("cmd-sheet-slot");

  function width() {
    return wideQ.matches ? (deskQ.matches ? DESK : WIDE) : 0;
  }

  function apply() {
    const wide = wideQ.matches;
    const m = mode(width(), state.choice);
    const nav = wide ? "rail" : "bar";
    state.wide = wide;
    $("layout-toggle").hidden = !wide;
    $("layout-simple").setAttribute("aria-pressed", String(m === "simple"));
    $("layout-advanced").setAttribute("aria-pressed", String(m === "advanced"));
    root.dataset.nav = nav;
    state.nav = nav;
    if (m !== state.mode) {
      if (m === "advanced") {
        if (sheet.open) sheet.close();
        home.after(bar);
      } else {
        slot.append(bar);
      }
      root.dataset.layout = m;
      state.mode = m;
    }
    sync();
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
  }
  $("cmd-open").addEventListener("click", openCommand);
  $("cmd-sheet-close").addEventListener("click", () => sheet.close());
  sheet.addEventListener("close", () => {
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
