// The command sheet's completion and dry-run preview (docs/playground.md,
// Simplified layout: The command sheet). Both hang off the command bar
// itself (the .bar node that moves between its dock and the sheet), so
// there is one implementation; they are drawn only in Simplified (in
// Advanced the bar is as it was).
//
// Completion is the worker's complete (internal/bridge's Complete over the
// generated catalog, answered outside the queue): the line is never split
// in JS. A reply applies only to the text and cursor it was asked for;
// a tap replaces exactly the range it gave.
//
// The preview is the reply's dry-run argv (--json --dry-run after the
// command's path, built in Go), run as a read: no log, no undo, no Last:
// line, latest wins (a newer edit cancels the one in flight). It asks for
// the stamp of what it read; Run on the line (and Input) it previewed
// carries that stamp as its guard, so a model changed since (this tab or
// another) refuses the write (gen.changed_since_dry_run, exit 5, nothing
// written) instead of writing what was not shown. Any edit drops the
// preview, so Run on an edited line is the plain bar's run.
import { h, $, fill, oneLine } from "./dom.js";
import { envOf } from "./session.js";

const DEBOUNCE = 300; // ms after the last edit before a preview runs
const MAX_LINES = 400; // diff lines drawn in all
const MAX_FILES = 50; // files drawn

export function createCmdAssist({ bridge, page, simple, sheetOpen }) {
  const input = $("cmd");
  const S = {
    seq: 0, // the latest completion asked
    asking: 0, // completions in flight
    items: [],
    range: null, // {start, end, text}: what the items replace, for text
    timer: 0,
    run: null, // {id, key}: the preview in flight
    preview: null, // {key, stamp, files, problems, ok, error}
  };
  // key is what a preview is of: the line, the Input panel's text when it
  // is open, and the attached files (app.js's attachKey).
  const key = () => input.value + "\u0000" + ($("stdin-row").hidden ? "" : "stdin:" + $("stdin").value) + "\u0000" + (page.attachKey || "");
  const active = () => simple() && sheetOpen();

  function clearPreview() {
    if (S.timer) clearTimeout(S.timer);
    S.timer = 0;
    if (S.run) {
      bridge.send("cancel", { target: S.run.id });
      S.run = null;
    }
    S.preview = null;
    drawPreview();
  }

  // ask asks for the completions at the cursor; a reply for any other
  // text or cursor is dropped.
  function ask() {
    if (!active()) return;
    const text = input.value;
    const cursor = input.selectionStart ?? text.length;
    const seq = ++S.seq;
    // An empty line lists nothing: Recent is what the sheet offers then.
    if (!text.trim()) {
      S.items = [];
      S.range = null;
      drawItems(null);
      return;
    }
    S.asking++;
    bridge.send("complete", { line: text, cursor }).then((r) => {
      S.asking--;
      if (seq !== S.seq || input.value !== text || (input.selectionStart ?? text.length) !== cursor) return;
      if (!r.ok || r.error) {
        S.items = [];
        S.range = null;
        drawItems(null);
        return;
      }
      S.items = r.items || [];
      S.range = { start: r.start, end: r.end, text };
      drawItems(r);
      schedule(r);
    });
  }

  // schedule runs the preview a pause after the last edit, when the
  // line has one to show and it is not the one shown.
  // The key is the one the reply was for: a line (or Input) set since,
  // without an input event (Recent, history), runs no preview of it.
  function schedule(r) {
    const k = key();
    if (S.preview && S.preview.key === k) return;
    if (S.timer) clearTimeout(S.timer);
    S.timer = 0;
    if (!r.preview) return;
    const argv = r.preview;
    S.timer = setTimeout(() => {
      S.timer = 0;
      if (key() === k) preview(argv, k);
    }, DEBOUNCE);
  }

  function preview(argv, k) {
    if (!active() || page.switching > 0 || page.attaching > 0) return;
    const payload = { argv, stamp: true };
    if (!$("stdin-row").hidden) payload.stdin = $("stdin").value;
    const { id, done } = bridge.start("run", payload);
    if (S.run) bridge.send("cancel", { target: S.run.id });
    S.run = { id, key: k };
    $("cmd-preview").hidden = false;
    $("cmd-preview-head").textContent = "Dry run · running…";
    done.then((res) => {
      if (!S.run || S.run.id !== id) return;
      S.run = null;
      if (key() !== k) return;
      const env = envOf(res);
      const data = env && env.data;
      S.preview = {
        key: k,
        stamp: res.ok !== false && env && env.ok && typeof res.stamp === "string" ? res.stamp : "",
        ok: !!(env && env.ok),
        files: (data && data.files) || [],
        problems: (env && env.problems) || [],
        error: env ? "" : oneLine(res.stderr || res.error || "the dry run failed", 300),
      };
      drawPreview();
    });
  }

  function drawItems(r) {
    $("cmd-usage").textContent = r && r.usage ? r.usage + (r.summary ? " · " + r.summary : "") : "";
    const ul = $("cmd-items");
    fill(ul, ...S.items.map((it, i) => {
      const b = h("button", { type: "button", class: "btn plain completion", id: "cmd-item-" + i, "data-text": it.text },
        h("span", { class: "c-name" }, oneLine(it.text, 80)), h("span", { class: "c-usage muted" }, oneLine(it.usage || "", 160)));
      b.addEventListener("click", () => choose(i));
      return h("li", {}, b);
    }));
    $("cmd-complete").hidden = S.items.length === 0;
    $("cmd-complete-kind").textContent = S.items.length && S.items[0].kind === "flag" ? "Flags" : "Commands";
  }

  // choose puts item i in place of the word it completes (only while the
  // text is still what the items were for), then a blank, and asks again.
  function choose(i) {
    const it = S.items[i];
    const r = S.range;
    if (!it || !r || input.value !== r.text) return;
    const before = r.text.slice(0, r.start);
    const after = r.text.slice(r.end);
    const ins = it.text + (after.startsWith(" ") ? "" : " ");
    input.value = before + ins + after;
    const at = before.length + ins.length;
    input.focus();
    input.setSelectionRange(at, at);
    changed();
  }

  function drawPreview() {
    const box = $("cmd-preview");
    const p = S.preview;
    const runBtn = $("run");
    if (!p) {
      box.hidden = !S.run;
      fill($("cmd-preview-body"));
      $("cmd-preview-foot").textContent = "";
      runBtn.textContent = "Run";
      return;
    }
    box.hidden = false;
    const body = $("cmd-preview-body");
    if (p.error) {
      $("cmd-preview-head").textContent = "Dry run";
      fill(body, h("div", { class: "error-text" }, p.error));
      $("cmd-preview-foot").textContent = "";
      runBtn.textContent = "Run";
      return;
    }
    $("cmd-preview-head").textContent = "Dry run · " + (p.ok ? p.files.length + (p.files.length === 1 ? " file" : " files") : "refused");
    const rows = [];
    let lines = 0;
    for (const f of p.files.slice(0, MAX_FILES)) {
      rows.push(h("div", { class: "pv-file mono" }, oneLine((f.op || "") + " " + (f.path || ""), 200), h("span", { class: "muted" }, " +" + (f.added || 0) + " −" + (f.removed || 0))));
      for (const ln of String(f.diff || "").split("\n")) {
        if (lines >= MAX_LINES) break;
        if (ln.startsWith("---") || ln.startsWith("+++") || ln === "") continue;
        lines++;
        const cls = ln.startsWith("+") ? "pv add" : ln.startsWith("-") ? "pv del" : ln.startsWith("@@") ? "pv hunk" : "pv";
        rows.push(h("div", { class: cls + " mono" }, oneLine(ln, 400)));
      }
    }
    if (lines >= MAX_LINES || p.files.length > MAX_FILES) rows.push(h("div", { class: "muted" }, "… " + (p.files.length > MAX_FILES ? (p.files.length - MAX_FILES) + " more files; " : "") + "the rest is in the Log after Run"));
    if (!p.ok) rows.push(h("div", { class: "error-text" }, oneLine((p.problems[0] && p.problems[0].message) || "refused", 300)));
    fill(body, ...rows);
    const errs = p.problems.filter((x) => x.severity === "error").length;
    const warns = p.problems.filter((x) => x.severity === "warning").length;
    $("cmd-preview-foot").textContent = p.ok ? (errs + warns ? "✖ " + errs + " ⚠ " + warns + " it would introduce" : "✓ no new problems") : "";
    runBtn.textContent = p.ok && p.files.length ? "Run · writes " + p.files.length + (p.files.length === 1 ? " file" : " files") : "Run";
  }

  // changed: the text (or Input) changed: the preview shown is dropped,
  // the completions are asked again.
  function changed() {
    if (S.preview || S.run || S.timer) clearPreview();
    S.items = [];
    S.range = null;
    drawItems(null);
    ask();
  }

  input.addEventListener("input", changed);
  // Editing the Input drops the preview and asks again (debounced, latest
  // wins, as the line).
  $("stdin").addEventListener("input", changed);
  input.addEventListener("click", () => ask());
  input.addEventListener("keyup", (ev) => { if (ev.key.startsWith("Arrow") || ev.key === "Home" || ev.key === "End") ask(); });

  return {
    // changed: the line or Input was set without an input event (Recent,
    // the history, the Input panel, an attached file, a layout flip): the
    // preview shown goes, and the completions are asked again.
    changed,
    // opened: the sheet opened (or the layout became Simplified with it).
    opened() {
      ask();
    },
    // guardFor is the stamp Run carries for the text it sends: the
    // preview's, only when it is of exactly this line and Input.
    guardFor() {
      const p = S.preview;
      return p && p.ok && p.stamp && p.key === key() ? p.stamp : "";
    },
    // sent: the line went (the input is cleared): nothing shown stays.
    sent() {
      clearPreview();
      S.items = [];
      S.range = null;
      drawItems(null);
      S.seq++;
    },
    // The test hook: no completion, pause or preview in flight.
    get settled() {
      return S.asking === 0 && !S.timer && !S.run;
    },
    get state() {
      return {
        items: S.items.map((x) => x.text),
        preview: S.preview && { ok: S.preview.ok, files: S.preview.files.map((f) => f.path), stamp: !!S.preview.stamp, error: S.preview.error },
      };
    },
  };
}
