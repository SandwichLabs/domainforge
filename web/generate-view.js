// The Generate workspace's drawing (generate.js has the workspace): the Targets and Outputs lists and the main pane,
// its Preview, Diff (unified or side by side), Trace, Lint, Settings and Check tabs.
import { h, put, fill, oneLine, cell, $, windowed, pageFrom } from "./dom.js";
import { problemText } from "./forms.js";
import { WIN, plural, windowStart } from "./session.js";
import { hostOf } from "./layout.js";

const STATE = new Map([["up_to_date", ["✓", "up to date"]], ["stale", ["~", "stale"]], ["edited", ["✎", "edited by hand"]], ["never", ["·", "never generated"]], ["failing", ["✖", "failing: generating it fails"]]]);
const stateOf = (s) => STATE.get(s) || ["?", String(s || "")];

// checkVerdict is a check's verdict as the text says it: a witness's
// violated is reached, its holds unreached (core.CheckWords).
function checkVerdict(c) {
  if (c.expect !== "violated") return c.verdict;
  return c.verdict === "violated" ? "reached" : c.verdict === "holds" ? "unreached" : c.verdict;
}

export function genViewOf(host) {
  host = hostOf("generate-view", host); // a missing name throws, naming the part
  const { ctx, P, page, G, F, wsEl, TABS, SIDE_MIN, statusOf, checkError, checkRows, clickOutput, clickTarget, current, errors, file, files, focusPanel, followTarget, jumpLint, jumpSource, linesOf, lintProblems, remap, render, rowsOf, setCur, sideOn, target, targetRows, toast, trace, traceAt, wide } = host;
  function renderTargets() {
    const ul = $("l-targets");
    const ts = targetRows();
    const cur = target();
    const on = ts.filter((t) => t.enabled).length;
    $("n-targets").textContent = ts.length ? on + " of " + ts.length + " on" : "";
    const rows = ts.map((t, i) => {
      const [g, label] = stateOf(t.state);
      const li = h("li", { role: "option", id: "gt-" + i, "data-name": t.name, "aria-selected": cur && cur.name === t.name ? "true" : "false", class: "row" + (cur && cur.name === t.name ? " on" : "") },
        h("span", { class: "glyph mono", "aria-hidden": "true" }, t.enabled ? "[x]" : "[ ]"),
        cell(t.name, "grow strong"),
        t.state ? h("span", { class: "dim", title: label }, g + " " + label) : null);
      li.setAttribute("aria-label", t.name + ", " + (t.enabled ? "enabled" : "disabled") + (t.state ? ", " + label : "") + (t.output ? ", writes " + oneLine(t.output) : ""));
      li.onclick = () => clickTarget(t.name);
      return li;
    });
    if (!ts.length) rows.push(h("li", { class: "empty", role: "presentation" }, G.info ? problemText(G.info.tProblems) || "No targets" : "Loading… (domainforge gen targets)"));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", cur ? "gt-" + G.tCur : "");
  }

  function renderOutputs() {
    const ul = $("l-outputs");
    const fs = files();
    const st = !current();
    ul.setAttribute("aria-busy", st ? "true" : "false");
    ul.classList.toggle("stale", st && fs.length > 0);
    const t = G.run && G.run.data ? G.run.data.totals : null;
    $("n-outputs").textContent = t ? "+" + t.new + " ~" + t.changed + " =" + t.unchanged + (t.removed ? " −" + t.removed : "") : "";
    const msg = $("g-runmsg");
    if (!page.project) fill(msg, "Open a project to generate.");
    else if (!page.writable) fill(msg, h("span", {}, "Read-only: the dry run needs this project's lock, which another tab holds (gen all --dry-run is refused here). Targets and settings show; the run comes back when the other tab closes the project."));
    else if (G.running) fill(msg, h("span", { class: "muted" }, "Dry run… (domainforge gen " + (G.running.only || "all") + " --dry-run)" + (fs.length ? " · the rows below are the last run's" : "")));
    else if (G.run && G.run.error) fill(msg, h("span", { class: "error-text" }, problemText(G.run.error)));
    else if (G.run && st) fill(msg, h("span", { class: "muted" }, "The model changed: the dry run runs again."));
    else if (G.run) fill(msg, h("span", { class: "muted" }, "dry run of " + (G.run.only || "every enabled target") + (errors() ? " · " + plural(errors(), "error") + ": w is off" : "")));
    else fill(msg, h("span", { class: "muted" }, "Dry run…"));
    const n = fs.length;
    G.oCur = Math.min(Math.max(G.oCur, 0), Math.max(n - 1, 0));
    // The window and its "earlier"/"more" buttons (dom.js's windowed): a
    // click on one moves the cursor a page.
    const { start, rows } = windowed({
      n, cur: G.oCur, win: G.oWin, up: $("u-outputs"), down: $("m-outputs"), draw: outputRow,
      onPage: (d) => { G.oCur = pageFrom(d, G.oWin, files().length); G.oWin = G.oCur; G.sel = files()[G.oCur]?.path || ""; render(); },
    });
    G.oWin = start;
    if (!n) rows.push(h("li", { class: "empty", role: "presentation" }, G.run && !G.run.error ? "No files: enable a target in [1]" : "…"));
    // The directories the run's removals leave empty, after the files: one
    // line each, never a cursor row.
    const dirs = G.run && G.run.data && Array.isArray(G.run.data.dirs) ? G.run.data.dirs : [];
    for (const d of dirs.slice(0, 64)) {
      rows.push(h("li", { class: "row out dir removed", role: "presentation", "data-dir": String(d.path) },
        h("span", { class: "glyph st", "aria-hidden": "true" }, "−"),
        cell(String(d.path) + "/", "grow"),
        h("span", { class: "muted" }, "empty directory")));
    }
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", G.sel ? "go-" + G.oCur : "");
  }

  // outputRow is the Outputs row of the run's file i.
  function outputRow(i) {
    const f = files()[i];
    const [g, label] = statusOf(f.status);
    const on = f.path === G.sel;
    const li = h("li", { role: "option", id: "go-" + i, "data-path": f.path, "data-status": f.status, "aria-selected": on ? "true" : "false", class: "row out " + f.status + (on ? " on" : "") },
      h("span", { class: "glyph st", "aria-hidden": "true" }, g),
      cell(f.path, "grow"),
      f.edited ? h("span", { class: "warn-t", title: "edited by hand since the last run" }, "✎") : null,
      f.added ? h("span", { class: "add-n" }, "+" + f.added) : null,
      f.removed ? h("span", { class: "del-n" }, "−" + f.removed) : null);
    li.setAttribute("aria-label", oneLine(f.path) + ", " + label + (f.edited ? ", edited by hand" : "") + (f.added ? ", " + f.added + " lines added" : "") + (f.removed ? ", " + f.removed + " removed" : ""));
    li.onclick = () => clickOutput(f.path);
    return li;
  }

  const tabButton = (i) => F.tabButton(i);
  // The lines view is one element for the session, focusable, with the
  // line under the cursor as its aria-activedescendant.
  const linesEl = h("div", { id: "g-lines", role: "listbox", tabindex: "0", class: "lines mono", "aria-label": "Lines" });
  // The side-by-side diff is one grid for the session too: column headers,
  // read-only, the cursor row as its aria-activedescendant.
  const sideBody = h("tbody", {});
  const sideEl = h("table", { id: "g-side", role: "grid", tabindex: "0", class: "lines side mono", "aria-label": "Diff, side by side", "aria-readonly": "true" },
    h("thead", {}, h("tr", { role: "row" }, ["Old line", "Old", "New line", "New"].map((x) => h("th", { scope: "col", role: "columnheader" }, x)))), sideBody);
  // The grid scrolls sideways in its own box when lines are long.
  const sideWrap = h("div", { class: "hscroll" }, sideEl);
  const viewEl = () => (sideEl.isConnected ? sideEl : linesEl);

  function renderMain() {
    const f = file();
    const title = $("g-title");
    title.textContent = f ? oneLine(f.path, 200) : "Generate";
    const chips = [];
    if (f) {
      const [g, label] = statusOf(f.status);
      chips.push(h("span", { class: "chip kind" }, g + " " + label));
      if (f.target) chips.push(h("span", { class: "chip unmapped" }, f.target));
      if (f.edited) chips.push(h("span", { class: "chip lock" }, "✎ edited by hand"));
    }
    fill($("g-chips"), ...chips);
    const tabs = $("g-tabs");
    const a0 = document.activeElement;
    const tabFocus = a0 && tabs.contains(a0) ? a0.id : "";
    fill(tabs, ...TABS.map((name, i) => {
      const b = tabButton(i);
      b.textContent = name;
      b.classList.toggle("on", i === G.tab);
      b.setAttribute("aria-selected", i === G.tab ? "true" : "false");
      b.tabIndex = i === G.tab ? 0 : -1;
      b.onclick = () => { G.tab = i; followTarget(); render(); };
      return b;
    }));
    if (tabFocus) $(tabFocus)?.focus({ preventScroll: true });
    const body = $("g-body");
    const keep = document.activeElement === linesEl || document.activeElement === sideEl;
    fill(body, ...tabBody(f));
    if (keep && (linesEl.isConnected || sideEl.isConnected)) viewEl().focus({ preventScroll: true });
  }

  function tabBody(f) {
    const name = TABS[G.tab];
    if (name === "Lint") return lintTab();
    if (name === "Settings") return settingsTab();
    if (name === "Check") return checkTab();
    if (!page.writable && page.project) return [h("p", { class: "muted" }, "Read-only tab: no dry run, so no files to show.")];
    if (!f) return [h("p", { class: "muted" }, G.run ? "Pick a file in [2] Outputs." : "The dry run is on its way.")];
    if (name === "Preview") return previewTab(f);
    if (name === "Diff") return diffTab(f);
    return traceTab(f);
  }

  function lineRow(i, on, ...cells) {
    return h("div", { role: "option", id: "gl-" + i, class: "line" + (on ? " on" : ""), "aria-selected": on ? "true" : "false" }, ...cells);
  }

  function previewTab(f) {
    if (f.status === "removed") return [h("p", { class: "muted" }, "The run removes this file: the model no longer generates it.")];
    const ls = linesOf(f);
    if (!ls.length) return [h("p", { class: "muted" }, "The file is empty.")];
    if (G.rowTab !== 0) {
      G.row = Math.max(cursorFromDiff() - 1, 0);
      G.rowTab = 0;
    }
    G.row = Math.min(Math.max(G.row, 0), ls.length - 1);
    G.win = windowStart(G.row, G.win, ls.length);
    const end = Math.min(ls.length, G.win + WIN);
    const rows = [];
    for (let i = G.win; i < end; i++) rows.push(lineRow(i, i === G.row, h("span", { class: "no" }, String(i + 1)), h("span", { class: "txt", title: oneLine(ls[i], 20000) }, oneLine(ls[i], 2000))));
    fill(linesEl, ...rows);
    linesEl.setAttribute("aria-activedescendant", "gl-" + G.row);
    return [h("p", { class: "muted small" }, "Lines " + (G.win + 1) + "–" + end + " of " + ls.length + " · t traces the line under the cursor"), linesEl];
  }

  // cursorFromDiff is the Diff cursor's line in the new file (for Preview).
  function cursorFromDiff() {
    const r = rowsOf(file(), G.rowTab)[G.row];
    return r && r.new ? r.new : 1;
  }

  // sideToggle is the Diff tab's side-by-side button (aria-pressed: the
  // viewer's choice; disabled while the workspace is too narrow).
  function sideToggle() {
    // aria-pressed is what is drawn; disabled, the note under it says why.
    const b = h("button", { type: "button", id: "g-side-toggle", class: "btn small", "aria-pressed": sideOn() ? "true" : "false" }, "Side by side", " ", h("span", { class: "key" }, "s"));
    if (!wide()) {
      b.disabled = true;
      b.title = "Side by side needs the workspace " + SIDE_MIN + " px wide";
      b.setAttribute("aria-describedby", "g-side-note");
    }
    b.onclick = () => toggleSide();
    return b;
  }

  function diffTab(f) {
    const side = sideOn();
    G.shownSide = side;
    G.shownWide = wide();
    const rows = rowsOf(f, side ? 2 : 1);
    if (!rows.length) return [h("p", { class: "muted" }, f.status === "stale" ? "Stale: a file the manifest lists outside where its target writes now; a run leaves it (remove it by hand)." : "Unchanged: the file is what the model generates.")];
    remap(f, side ? 2 : 1);
    if (side) return sideTab(f, rows);
    G.row = Math.min(Math.max(G.row, 0), rows.length - 1);
    G.win = windowStart(G.row, G.win, rows.length);
    const end = Math.min(rows.length, G.win + WIN);
    const out = [];
    for (let i = G.win; i < end; i++) {
      const r = rows[i];
      if (r.head) {
        out.push(lineRow(i, i === G.row, h("span", { class: "no" }, ""), h("span", { class: "no" }, ""), h("span", { class: "sign" }, ""), h("span", { class: "txt hunk" }, r.text)));
        continue;
      }
      const kind = r.kind === "+" ? "add" : r.kind === "-" ? "del" : "ctx";
      const row = lineRow(i, i === G.row, h("span", { class: "no" }, r.old ? String(r.old) : ""), h("span", { class: "no" }, r.new ? String(r.new) : ""),
        h("span", { class: "sign", "aria-label": kind === "add" ? "added" : kind === "del" ? "removed" : null }, r.kind === "-" ? "−" : r.kind === "+" ? "+" : " "),
        h("span", { class: "txt", title: oneLine(r.text, 20000) }, oneLine(r.text, 2000)));
      row.classList.add(kind);
      out.push(row);
    }
    fill(linesEl, ...out);
    linesEl.setAttribute("aria-activedescendant", "gl-" + G.row);
    const hunks = rows.filter((r) => r.head).length;
    const narrow = !wide() ? h("p", { class: "muted small", id: "g-side-note" }, (G.side ? "Unified: side" : "Side") + " by side needs the workspace " + SIDE_MIN + " px wide (it is " + wsEl.clientWidth + " px).") : null;
    return [h("div", { class: "diffhead" }, h("p", { class: "muted small grow" }, "+" + f.added + " −" + f.removed + " · " + plural(hunks, "hunk") + " · J K next, previous hunk · rows " + (G.win + 1) + "–" + end + " of " + rows.length), sideToggle()), narrow, linesEl];
  }

  // sideTab draws the side-by-side rows in a window of WIN around the
  // cursor: one persistent grid with column headers, the cursor row its
  // aria-activedescendant; each side has its line number, the sign as text
  // and the text, tinted like the unified rows.
  function sideTab(f, rows) {
    G.row = Math.min(Math.max(G.row, 0), rows.length - 1);
    G.win = windowStart(G.row, G.win, rows.length);
    const end = Math.min(rows.length, G.win + WIN);
    const half = (l, newSide) => {
      if (!l) return [h("td", { class: "no" }, ""), h("td", { class: "txt blank" }, "")];
      const kind = l.kind === "+" ? "add" : l.kind === "-" ? "del" : "ctx";
      const no = newSide ? l.new : l.old;
      return [h("td", { class: "no " + kind }, no ? String(no) : ""),
        h("td", { class: "txt " + kind, title: oneLine(l.text, 20000) }, h("span", { class: "sign", "aria-label": kind === "add" ? "added" : kind === "del" ? "removed" : null }, kind === "add" ? "+" : kind === "del" ? "−" : " "), " ", oneLine(l.text, 2000))];
    };
    const out = [];
    for (let i = G.win; i < end; i++) {
      const r = rows[i];
      const on = i === G.row;
      const tr = h("tr", { role: "row", id: "gs-" + i, class: "line" + (on ? " on" : "") + (r.head ? " head" : ""), "aria-selected": on ? "true" : "false" });
      if (r.head) put(tr, h("td", { class: "txt hunk", colspan: "4" }, r.text));
      else put(tr, ...half(r.l, false), ...half(r.r, true));
      out.push(tr);
    }
    fill(sideBody, ...out);
    sideEl.setAttribute("aria-activedescendant", "gs-" + G.row);
    const hunks = rows.filter((r) => r.head).length;
    return [h("div", { class: "diffhead" }, h("p", { class: "muted small grow" }, "+" + f.added + " −" + f.removed + " · " + plural(hunks, "hunk") + " · side by side, old left, new right · J K next, previous hunk · rows " + (G.win + 1) + "–" + end + " of " + rows.length), sideToggle()), sideWrap];
  }

  // toggleSide is s and the toggle: side by side or unified, kept for this
  // viewer. Refused while the workspace is too narrow (the TUI's).
  function toggleSide() {
    const onToggle = document.activeElement && document.activeElement.id === "g-side-toggle";
    if (!wide()) return toast("Side by side needs the workspace " + SIDE_MIN + " px wide (it is " + wsEl.clientWidth + " px)");
    G.side = !G.side;
    if (ctx.store) ctx.store.set("gen.side", G.side);
    const f = file();
    if (f && G.rowTab !== 0) remap(f, sideOn() ? 2 : 1);
    toast(G.side ? "Diff: side by side (s for unified)" : "Diff: unified (s for side by side)");
    render();
    if (onToggle && $("g-side-toggle")) $("g-side-toggle").focus();
    else if (G.focus === "main") focusPanel("main", true);
    return null;
  }

  function traceTab(f) {
    if (!G.traceAt || !G.traceAt.startsWith(f.path + ":")) G.traceAt = traceAt();
    if (!G.traceAt) return [h("p", { class: "muted" }, "No generated line under the cursor: pick one in Preview or Diff, then t.")];
    const tr = trace(G.traceAt);
    if (!tr) return [h("p", { class: "muted" }, "Loading… (domainforge gen trace " + oneLine(G.traceAt) + ")")];
    if (!tr.data) return [h("p", { class: "error-text" }, problemText(tr.problems) || tr.error)];
    const d = tr.data;
    const srcs = d.sources || [];
    G.srcRow = Math.min(Math.max(G.srcRow, 0), Math.max(srcs.length - 1, 0));
    const ul = h("ul", { class: "problems sources", id: "g-sources" });
    srcs.forEach((s, i) => {
      const b = h("button", { type: "button", class: "plainrow" + (i === G.srcRow ? " on" : ""), "data-index": i },
        h("span", { class: "strong" }, oneLine(s.kind)), " ", cell(String(s.label || "").replace(/^\S+ /, ""), "", 200), h("span", { class: "dim" }, "  " + oneLine(s.file) + (s.line ? ":" + s.line : "")));
      b.onclick = () => { G.srcRow = i; jumpSource(); };
      put(ul, h("li", {}, b));
    });
    const stale = d.stale ? h("p", { class: "muted" }, "⚠ the file on disk is not what the model generates now, so its lines may not match") : null;
    return [h("p", { class: "mono" }, oneLine(d.file) + ":" + d.line + (d.pointer ? "  #" + oneLine(d.pointer, 200) : "")),
      h("pre", { class: "source" }, oneLine(d.text, 2000)), stale,
      h("h3", {}, "Comes from (enter goes to it in Domain)"), srcs.length ? ul : h("p", { class: "muted" }, "Nothing.")];
  }

  function lintTab() {
    const ps = lintProblems();
    if (!G.run) return [h("p", { class: "muted" }, page.writable ? "The dry run is on its way." : "No dry run in a read-only tab.")];
    G.lintRow = Math.min(Math.max(G.lintRow, 0), Math.max(ps.length - 1, 0));
    if (!ps.length) return [h("p", { class: "muted" }, "No findings: the specs generate cleanly.")];
    const ul = h("ul", { class: "problems", id: "g-lint" });
    ps.slice(0, 300).forEach((p, i) => {
      const glyph = p.severity === "error" ? "✖" : p.severity === "warning" ? "⚠" : "ℹ";
      const b = h("button", { type: "button", class: "plainrow" + (i === G.lintRow ? " on" : ""), "data-index": i },
        h("span", { class: "sev", "aria-label": p.severity }, glyph), " ", h("span", { class: "dim" }, oneLine(p.code || "", 60)), " ", cell(p.message, "", 400),
        p.location ? h("span", { class: "dim" }, "  " + oneLine(p.location, 120)) : null);
      b.onclick = () => { G.lintRow = i; jumpLint(p); };
      put(ul, h("li", { class: p.severity }, b));
    });
    return [h("p", { class: "muted" }, "The run's findings and the model's problems that block it; enter goes to the element."), ul];
  }

  function settingsTab() {
    const { t, rows, i } = setCur();
    if (!G.info) return [h("p", { class: "muted" }, "Loading… (domainforge gen settings)")];
    if (!t) return [h("p", { class: "error-text" }, problemText(G.info.sProblems) || "No targets")];
    const tb = h("tbody", {});
    rows.forEach((r, j) => {
      const tr = h("tr", { id: "gs-" + j, "data-key": r.key, class: (j === i ? "sel" : "") + (j === i && G.focus === "main" ? " on" : "") },
        h("td", { class: "strong" }, cell(r.key, "", 60)), h("td", {}, cell(r.value, "", 120)), h("td", { class: "dim" }, r.key === "enabled" ? "" : r.declared ? r.source : "not a setting"),
        h("td", { class: "dim" }, cell(r.problem ? "✖ " + r.problem : r.doc, "", 200)));
      tr.onclick = () => { G.setKey = r.key; G.focus = "main"; render(); };
      put(tb, tr);
    });
    return [h("p", {}, h("strong", {}, oneLine(t.name)), h("span", { class: "muted" }, " · " + oneLine(t.summary, 200)), t.problem ? h("span", { class: "error-text" }, " · " + oneLine(t.problem, 300)) : null),
      h("table", { class: "grid settings", id: "g-settings" }, h("thead", {}, h("tr", {}, ["Key", "Value", "From", "What it does"].map((s) => h("th", { scope: "col" }, s)))), tb),
      h("p", { class: "muted small" }, "enter edits · space flips a yes/no or enabled · x unsets (back to the default) · each is one write you can undo (u)")];
  }

  // checkTab is gen check's result: the totals, a row per check (module,
  // check, what it should be, what it is, states, depth, trust) and the
  // trace of the check under the cursor, step by step with what each
  // step changed.
  function checkTab() {
    if (G.checking) return [h("p", { class: "muted" }, "Checking… (domainforge gen check: one worker, 128 MiB, a million states, a minute in the browser)")];
    const note = G.stopped ? h("p", { class: "error-text", id: "g-check-stopped" }, G.stopped) : null;
    if (!G.check) return [note, h("p", { class: "muted" }, "C model-checks the tla target's modules with the built-in checker (domainforge gen check): every check of every module, and the trace of each violation.")];
    if (note) return [note, ...checkResult()];
    return checkResult();
  }

  function checkResult() {
    if (!G.check) return [h("p", { class: "muted" }, "C model-checks the tla target's modules with the built-in checker (domainforge gen check): every check of every module, and the trace of each violation.")];
    if (G.check.error) return [h("p", { class: "error-text" }, oneLine(checkError(G.check.error), 600))];
    const d = G.check.data;
    const t = d.totals || {};
    const rows = checkRows();
    G.cRow = Math.min(Math.max(G.cRow, 0), Math.max(rows.length - 1, 0));
    const head = [h("p", {}, h("strong", {}, d.passed ? "✓ Passed" : "✖ Failed"),
      h("span", { class: "muted" }, " · " + t.checks + " checks in " + (d.modules || []).length + " modules: properties " + t.holds + " hold, " + t.violated + " violated; witnesses " +
        t.reached + " reached, " + t.unreached + " unreached; " + t.errors + " not finished"))];
    if (G.check.gen !== P.S.gen) head.push(h("p", { class: "error-text" }, "The model changed since this check: C checks it again."));
    if (d.stale) head.push(h("p", { class: "muted small" }, "gen/tla is not what the model generates now: what it generates was checked."));
    const ul = h("ul", { id: "g-checks", class: "list", role: "listbox", tabindex: "0", "aria-label": "Checks" });
    const start = windowStart(G.cRow, 0, rows.length);
    rows.slice(start, start + WIN).forEach((r, k) => {
      const i = start + k;
      const c = r.c;
      const bad = !c.passed;
      const li = h("li", { role: "option", id: "gc-" + i, class: "row" + (i === G.cRow ? " on" : "") + (bad ? " error" : ""), "aria-selected": i === G.cRow ? "true" : "false", "data-index": i },
        h("span", { class: "sev", "aria-label": bad ? "failed" : "passed" }, bad ? "✖" : "✓"), " ",
        cell(r.module, "dim", 80), " ", cell(c.name, "strong", 80), " ",
        h("span", { class: "dim" }, "should " + (c.expect === "holds" ? "hold" : "be reached") + " · " + checkVerdict(c) + " · " + c.states + " states" + (c.depth ? " · depth " + c.depth : "") + " · " + c.trust));
      li.onclick = () => { G.cRow = i; G.focus = "main"; render(); };
      put(ul, li);
    });
    ul.setAttribute("aria-activedescendant", "gc-" + G.cRow);
    return [...head, ul, ...checkTrace(rows[G.cRow])];
  }

  // checkTrace is the trace of a check: each step's action and the
  // variables it changed (every one in the initial state).
  function checkTrace(r) {
    if (!r) return [];
    const c = r.c;
    if (c.verdict === "error" || c.verdict === "unchecked") return [h("p", { class: "error-text", id: "g-check-trace" }, oneLine(c.message || c.problem || "", 600))];
    if (!c.trace || !c.trace.length) return [h("p", { class: "muted", id: "g-check-trace" }, c.name + " holds over " + c.states + " distinct states.")];
    // Steps carry their number in the whole trace: a cut one (truncated)
    // shows the gap.
    const ol = h("ul", { id: "g-check-trace", class: "trace mono" });
    c.trace.forEach((s, i) => {
      const prev = i > 0 ? c.trace[i - 1].index : 0;
      if (i > 0 && s.index > prev + 1) put(ol, h("li", { class: "dim small" }, "… " + (s.index - prev - 1) + " states left out …"));
      const loop = c.kind === "property" && s.index - 1 === c.loop && !c.stutter;
      put(ol, h("li", {}, h("span", { class: "dim" }, s.index + ". "), h("strong", {}, oneLine(s.action || "Init", 200)), s.line ? h("span", { class: "dim" }, " (line " + s.line + ")") : null,
        loop ? h("span", { class: "dim" }, "  ← the cycle starts here") : null,
        ...(s.changed || []).map((v) => h("div", { class: "small" }, oneLine(v.name, 80) + " = " + oneLine(v.value, 2000)))));
    });
    const tail = c.kind === "property" ? (c.stutter ? "then stutters forever" : "then back to state " + (c.loop + 1)) : "";
    return [h("p", { class: "muted small" }, c.name + " is violated" + (c.depth ? " at depth " + c.depth : "") + " (" + c.trust + "):"), ol, tail ? h("p", { class: "muted small" }, tail) : null,
      c.truncated ? h("p", { class: "muted small" }, "The trace is cut: only its first and last states, and long values end in …") : null];
  }

  return { renderTargets, renderOutputs, renderMain, linesEl, sideEl, viewEl, toggleSide };
}
