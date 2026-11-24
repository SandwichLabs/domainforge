// The Generate workspace: the TUI's Generate workspace in HTML
// (internal/tui/generate*.go and gensettings.go), in the playground's
// brutalist look. docs/playground.md (Generate) has
// the rules; in short:
//
//   - The dry run (gen all --dry-run, or gen <target> --dry-run after x) is
//     a read through the worker with inproc (each file's bytes and hunks)
//     and stamp (the fingerprint of the files it saw). It runs when
//     Generate is shown and after any snapshot change; a newer one cancels
//     the one in flight, and a reply for any other is dropped.
//   - The keys that act on the run (w, enter on a file, J/K, t) act only
//     while the run shown is the current snapshot's; otherwise they are
//     ignored with "the run is updating". Nothing waits in a queue.
//   - w writes gen all (or gen <target>) through the session's gate,
//     guarded by the run's stamp: the bridge refuses
//     (gen.changed_since_dry_run) when the model or the outputs changed
//     since, and the dry run runs again. Hand-edited outputs get a confirm
//     listing them first. Generated files are not on the undo stack.
//   - Targets (enable, disable) and the Settings tab (gen set, gen unset)
//     are ordinary writes: one op each, through the gate, undoable.
//   - No git in the browser: no history, no commit (the panel says so).
//   - C is gen check --report (the built-in model checker on the tla
//     target's modules, under the bridge's browser caps): a read like the
//     dry run (never busy; the latest wins; a write cancels it and says
//     so); the Check tab lists every check and the trace of the one under
//     the cursor. A change of the snapshot marks the result stale: C runs
//     it again (a check is never started on its own).
import { h, put, fill, oneLine, cell, $, windowed, pageFrom } from "./dom.js";
import { confirm, openForm, problemText } from "./forms.js";
import { b64bytes } from "./undo.js";
import { WIN, cmd, cliOf, plural, windowStart, done as doneText, envOf, cancelled } from "./session.js";
import { createFrame, act, undoActions, navActions } from "./workspace.js";
import { genSimpleOf, simple } from "./generate-simple.js";

const TABS = ["Preview", "Diff", "Trace", "Lint", "Settings", "Check"];
// SIDE_MIN is the workspace width side by side needs (the TUI's 140
// columns); narrower, the diff is unified and says why.
const SIDE_MIN = 1100;
const UPDATING = "The run is updating: try again when it lands";
const NO_GIT = "No git in the browser: export the zip and commit from the CLI (or the TUI's c)";
// Lookups keyed by data are Maps.
const STATUS = new Map([["new", ["+", "new"]], ["changed", ["~", "changed"]], ["unchanged", ["=", "unchanged"]], ["removed", ["−", "removed"]], ["stale", ["!", "stale"]]]);
const STATE = new Map([["up_to_date", ["✓", "up to date"]], ["stale", ["~", "stale"]], ["edited", ["✎", "edited by hand"]], ["never", ["·", "never generated"]]]);
const statusOf = (s) => STATUS.get(s) || ["?", String(s)];
const stateOf = (s) => STATE.get(s) || ["?", String(s || "")];
// writes: a run writes or removes f (not when it is unchanged, nor stale:
// left alone outside where its target writes now).
const writes = (f) => f.status !== "unchanged" && f.status !== "stale";

const utf8 = new TextDecoder("utf-8", { ignoreBOM: true });

export function createGenerate(ctx, P) {
  const { bridge, page } = ctx;
  const wsEl = $("ws-generate");
  const stack = P.stack;
  const G = {
    run: null, // {gen, only, data, problems, error, stamp}: the dry run shown
    running: null, // {id, gen, only}: the dry run in flight
    runs: 0, // dry runs started (the exit test)
    again: false, // run again even for the same snapshot (a refused write)
    only: "", // the target x ran alone ("" for every enabled one)
    info: null, // {gen, targets, settings, tProblems, sProblems}: gen targets and gen settings
    infoRead: null, // {gen, ids}
    traces: new Map(), // "file:line" -> {data, problems, error}
    traceRead: null, // {key, id}
    traceAt: "", // the Trace tab's FILE:LINE
    lines: new Map(), // path -> [lines] of the run shown
    rows: new Map(), // path -> diff rows of the run shown
    srows: new Map(), // path -> side-by-side rows of the run shown
    // side: the viewer chose side by side (s, the toggle); kept per viewer
    // (localStorage, which may be missing) and across projects.
    side: !!(ctx.store && ctx.store.get("gen.side", false)),
    shownSide: false, // the layout the last render drew (a resize may change it)
    shownWide: false, // whether it was drawn wide enough (the toggle and the note)
    focus: "outputs", // targets, outputs or main
    last: "outputs",
    tCur: 0,
    tName: "", // the target under [1]'s cursor, by name
    oCur: 0,
    oWin: 0,
    sel: "", // the focused output, by path
    tab: 0,
    row: 0, // the cursor in Preview or Diff
    rowTab: 0, // which layout row is in (0 Preview, 1 Diff unified, 2 Diff side by side)
    win: 0,
    lintRow: 0,
    srcRow: 0, // the Trace tab's source under the cursor
    setKey: "enabled", // the Settings tab's row, by key
    setTarget: "", // the target the Settings tab shows
    want: null, // {path, line}: Domain's Trace asked for this line
    check: null, // {gen, data, problems, error}: the gen check shown
    checking: null, // {id, gen}: the gen check in flight
    checks: 0, // gen checks started (the tests)
    stopped: "", // what stopped the last check before it landed ("" when none did)
    cRow: 0, // the Check tab's cursor: a check's index in checkRows()
    toast: "",
  };

  let GS = null; // the Simplified layout's (generate-simple.js)
  const visible = () => page.workspace === "generate";
  const holding = () => P.S.writing || P.S.hold > 0 || P.S.chain > 0 || P.loading || page.switching > 0;
  // current: the run shown is the current snapshot's.
  const current = () => !!G.run && !G.running && !G.again && G.run.gen === P.S.gen;
  const files = () => (G.run && G.run.data ? G.run.data.files || [] : []);
  const file = () => files().find((f) => f.path === G.sel) || null;
  const errors = () => (P.S.snap ? P.S.snap.problems.filter((p) => p.severity === "error").length : 0);

  // The workspace frame (workspace.js): toast, toolbar, keys, busy rule,
  // help and palette; Generate's own parts are the hooks.
  const F = createFrame(P, {
    el: wsEl,
    state: G,
    say: ctx.say,
    ids: { toast: "g-toast", busy: "g-busy", toolbar: "g-toolbar", button: "gb-", tab: "g-tab-", body: "g-body" },
    visible,
    actions,
    action,
    handled: handledClick,
    help: { title: "Generate", rows: () => HELP },
    entries: paletteEntries,
    focusButton: (b) => b.focus(),
    focusFallback: () => focusPanel(G.focus, true),
    decorate() {
      $("s-targets").classList.toggle("on", G.focus === "targets");
      $("s-outputs").classList.toggle("on", G.focus === "outputs");
      $("g-main").classList.toggle("on", G.focus === "main");
    },
    // The keys that act on the dry run wait for the current snapshot's
    // (checked after the write gate).
    wait(ev, a) {
      if ((RUN_KEYS.has(ev.key) || a.onRun) && !current()) return page.writable ? UPDATING : "Read-only: no dry run in this tab";
      return "";
    },
  });

  // ---- reads ----------------------------------------------------------------

  // dryRun runs gen all --dry-run (or gen <only> --dry-run): the latest
  // wins, an older one in flight is cancelled.
  function dryRun(only) {
    if (G.running) bridge.send("cancel", { target: G.running.id });
    G.only = only;
    G.again = false;
    const gen = P.S.gen;
    const argv = ["--json", ...(only ? ["gen", only, "--dry-run"] : ["gen", "all", "--dry-run"])];
    const { id, done } = bridge.start("run", { argv, files: {}, inproc: true, stamp: true });
    G.running = { id, gen, only };
    G.runs++;
    page.busy++;
    render();
    done.then((res) => {
      if (!G.running || G.running.id !== id) return; // a newer run replaced it
      G.running = null;
      const e = envOf(res);
      if (cancelled(e)) {
        G.again = true; // asked again when idle
        return;
      }
      let data = null;
      if (e && e.ok) {
        try { data = JSON.parse(res.inproc); } catch { data = e.data; }
      }
      G.run = {
        gen, only, data, stamp: res.stamp || "",
        problems: (e && e.problems) || [],
        error: e && e.ok ? null : (e && e.problems && e.problems.length ? e.problems : [{ severity: "error", message: res.error || (res.stderr || "").trim() || "the dry run failed" }]),
      };
      G.lines.clear();
      G.rows.clear();
      G.srows.clear();
      G.traces.clear();
      syncOutputs();
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // runCheck runs gen check --report: the latest wins (one in flight is
  // cancelled), and only its reply installs. A read, so a read-only tab
  // checks too.
  function runCheck() {
    if (!page.project) return toast("No project");
    bridge.preempt = null; // this run replaces it: cancelled just below
    if (G.checking) bridge.send("cancel", { target: G.checking.id });
    const gen = P.S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", "gen", "check", "--report"], files: {} });
    G.checking = { id, gen };
    G.stopped = "";
    // Any later read or write the page sends stops it (a read: the latest
    // wins), and the Check tab says by what.
    bridge.preempt = {
      id,
      stop(argv) {
        if (!G.checking || G.checking.id !== id) return;
        bridge.send("cancel", { target: id });
        G.checking = null;
        G.stopped = "The check was stopped by " + oneLine(argv.filter((a) => a !== "--json").join(" "), 120) + ": C checks again.";
        render();
      },
    };
    G.checks++;
    G.tab = TABS.indexOf("Check");
    G.focus = "main";
    page.busy++;
    render();
    done.then((res) => {
      if (!G.checking || G.checking.id !== id) return; // a newer check replaced it
      G.checking = null;
      const e = envOf(res);
      if (cancelled(e)) return;
      G.check = {
        gen,
        data: e && e.ok ? e.data : null,
        problems: (e && e.problems) || [],
        error: e && e.ok ? null : (e && e.problems && e.problems.length ? e.problems : [{ severity: "error", message: res.error || (res.stderr || "").trim() || "the check failed" }]),
      };
      G.cRow = 0;
    }).finally(() => {
      if (bridge.preempt && bridge.preempt.id === id) bridge.preempt = null;
      page.busy--;
      render();
    });
    return null;
  }

  // checkRows are the check's runs, module by module.
  function checkRows() {
    const out = [];
    const d = G.check && G.check.data;
    for (const m of (d && d.modules) || []) for (const c of m.checks || []) out.push({ module: m.module, c });
    return out;
  }

  // loadInfo reads gen targets and gen settings for the snapshot (both
  // read-only, so a read-only tab has them too).
  function loadInfo() {
    const gen = P.S.gen;
    const reads = [["gen", "targets"], ["gen", "settings"]].map((a) => bridge.start("run", { argv: ["--json", ...a], files: {} }));
    G.infoRead = { gen, ids: reads.map((r) => r.id) };
    page.busy++;
    Promise.all(reads.map((r) => r.done)).then(([t, s]) => {
      if (!G.infoRead || G.infoRead.gen !== gen || G.infoRead.ids[0] !== reads[0].id) return;
      G.infoRead = null;
      const et = envOf(t);
      const es = envOf(s);
      if (cancelled(et) || cancelled(es)) return;
      G.info = {
        gen,
        targets: et && et.ok ? et.data.targets || [] : [],
        tProblems: (et && et.problems) || [],
        settings: es && es.ok ? es.data.targets || [] : [],
        sProblems: (es && es.problems) || [],
      };
      if (!G.tName && targetRows().length) G.tName = targetRows()[0].name;
      if (!G.setTarget) G.setTarget = G.tName;
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // trace reads gen trace FILE:LINE for the Trace tab (one at a time: a
  // newer one cancels the read in flight).
  function trace(at) {
    const have = G.traces.get(at);
    if (have) return have;
    if (!visible() || holding() || (G.traceRead && G.traceRead.key === at)) return null;
    if (G.traceRead) bridge.send("cancel", { target: G.traceRead.id });
    const { id, done } = bridge.start("run", { argv: ["--json", ...cmd(["gen", "trace"], [at])], files: {} });
    G.traceRead = { key: at, id };
    page.busy++;
    done.then((res) => {
      if (!G.traceRead || G.traceRead.id !== id) return;
      G.traceRead = null;
      const e = envOf(res);
      if (cancelled(e)) return;
      G.traces.set(at, { data: e && e.ok ? e.data : null, problems: (e && e.problems) || [], error: e ? "" : res.error || res.stderr || "failed" });
    }).finally(() => {
      page.busy--;
      render();
    });
    return null;
  }

  // wants starts what the workspace on screen lacks: the targets and
  // settings, and the dry run, for the current snapshot. Never while a
  // write or a reload is about to run (they would queue behind it).
  function wants() {
    if (!visible() || !page.project || !P.S.snap || holding()) return;
    if ((!G.info || G.info.gen !== P.S.gen) && (!G.infoRead || G.infoRead.gen !== P.S.gen)) loadInfo();
    if (!page.writable) return; // the dry run needs the project's lock
    const stale = !G.run || G.again || G.run.gen !== P.S.gen;
    if (stale && (!G.running || G.running.gen !== P.S.gen || G.again)) dryRun(G.only);
  }

  // writing: a write or a reload is about to queue; the reads in flight
  // are cancelled and asked again after (the snapshot changes anyway).
  function writing() {
    if (G.running) {
      bridge.send("cancel", { target: G.running.id });
      G.running = null;
    }
    if (G.infoRead) {
      for (const id of G.infoRead.ids) bridge.send("cancel", { target: id });
      G.infoRead = null;
    }
    if (G.traceRead) {
      bridge.send("cancel", { target: G.traceRead.id });
      G.traceRead = null;
    }
    if (G.checking) {
      if (bridge.preempt && bridge.preempt.id === G.checking.id) bridge.preempt = null;
      bridge.send("cancel", { target: G.checking.id });
      G.checking = null;
      G.stopped = "The check was stopped by a write: C checks again.";
      toast("The check was cancelled by a write: C checks again");
    }
  }

  // checkError is a failed check's problems with their hints (gen enable
  // tla, when the target is off).
  const checkError = (ps) => ps.map((p) => String(p.message || "") + (p.hint ? " — " + p.hint : "")).join("; ");

  // ---- the run's files ------------------------------------------------------

  // syncOutputs keeps the focused output on its path across runs (else
  // the first file that changes), and applies a jump that waited.
  function syncOutputs() {
    const fs = files();
    if (G.want) {
      const w = G.want;
      G.want = null;
      if (fs.some((f) => f.path === w.path)) {
        G.sel = w.path;
        G.tab = 0;
        G.rowTab = 0;
        G.row = Math.max(w.line - 1, 0);
        G.focus = "main";
        G.last = "outputs";
      } else toast(oneLine(w.path) + " is not a file of this run");
    }
    let i = fs.findIndex((f) => f.path === G.sel);
    if (i < 0) {
      i = Math.max(fs.findIndex(writes), 0);
      G.row = 0;
    }
    G.oCur = i;
    G.sel = fs[i] ? fs[i].path : "";
  }

  function linesOf(f) {
    if (!f) return [];
    let ls = G.lines.get(f.path);
    if (ls) return ls;
    const b = b64bytes(f.data);
    if (!b) ls = [];
    else {
      const text = utf8.decode(b);
      ls = text.split("\n");
      if (ls.length && ls[ls.length - 1] === "") ls.pop();
    }
    G.lines.set(f.path, ls);
    return ls;
  }

  // diffRows are the file's hunks as rows: a header per hunk, then its
  // lines with their old and new numbers.
  function diffRows(f) {
    if (!f) return [];
    let rows = G.rows.get(f.path);
    if (rows) return rows;
    rows = [];
    for (const hk of f.hunks || []) {
      // diff.Hunk.Header: GNU's ranges, a count of one left out.
      const range = (start, n) => (n === 1 ? String(start) : start + "," + n);
      rows.push({ head: true, text: "@@ -" + range(hk.old_start, hk.old_lines) + " +" + range(hk.new_start, hk.new_lines) + " @@" });
      for (const l of hk.lines || []) rows.push({ kind: l.kind, text: l.text, old: l.old, new: l.new });
    }
    G.rows.set(f.path, rows);
    return rows;
  }

  // sideRows are the file's hunks side by side (the TUI's sideRows): a
  // header per hunk, then rows of the old line (left) and the new line
  // (right): an unchanged line on both sides, a run of removed lines
  // beside the added lines that replace it, row by row, the longer run's
  // rest against blanks. new and old are the row's line numbers (0: none).
  function sideRows(f) {
    if (!f) return [];
    let rows = G.srows.get(f.path);
    if (rows) return rows;
    rows = [];
    const heads = diffRows(f).filter((r) => r.head);
    (f.hunks || []).forEach((hk, hi) => {
      rows.push({ head: true, text: heads[hi].text });
      const ls = hk.lines || [];
      const pair = (l, r) => rows.push({ l, r, old: l ? l.old || 0 : 0, new: r ? r.new || 0 : 0 });
      for (let i = 0; i < ls.length; i++) {
        const l = ls[i];
        if (l.kind === "+") pair(null, l);
        else if (l.kind !== "-") pair(l, l);
        else {
          let j = i;
          while (j < ls.length && ls[j].kind === "-") j++;
          let k = j;
          while (k < ls.length && ls[k].kind === "+") k++;
          for (let n = 0; n < Math.max(j - i, k - j); n++) pair(i + n < j ? ls[i + n] : null, j + n < k ? ls[j + n] : null);
          i = k - 1;
        }
      }
    });
    G.srows.set(f.path, rows);
    return rows;
  }

  // wide: the workspace is wide enough for side by side; sideOn: it is
  // drawn so.
  const wide = () => wsEl.clientWidth >= SIDE_MIN;
  const sideOn = () => G.side && wide();
  // rowsOf are the Diff rows of a layout (1 unified, 2 side by side).
  const rowsOf = (f, tab) => (tab === 2 ? sideRows(f) : diffRows(f));

  // remap moves the cursor to the layout tab draws (0 Preview, 1 or 2 the
  // Diff's), onto the same line: a hunk's header to its header, a line by
  // its new number, else its old one; else the top.
  function remap(f, tab) {
    if (G.rowTab === tab) return;
    const from = G.rowTab;
    const want = from === 0 ? { new: G.row + 1 } : rowsOf(f, from)[G.row] || {};
    G.rowTab = tab;
    if (tab === 0) {
      G.row = Math.max((want.new || 1) - 1, 0);
      return;
    }
    const rows = rowsOf(f, tab);
    // A removed line is found by its old number (its new one is none, or
    // the addition beside it, which is another line).
    const removal = from === 1 ? want.kind === "-" : !!(want.l && want.l.kind === "-");
    const byOld = () => rows.findIndex((r) => !r.head && r.old === want.old);
    const byNew = () => rows.findIndex((r) => r.new === want.new);
    let i = -1;
    if (want.head) {
      const nth = rowsOf(f, from).slice(0, G.row + 1).filter((r) => r.head).length;
      for (let k = 0, seen = 0; k < rows.length; k++) if (rows[k].head && ++seen === nth) { i = k; break; }
    } else if (removal && want.old) i = byOld();
    else if (want.new) i = byNew();
    else if (want.old) i = byOld();
    G.row = i >= 0 ? i : 0;
  }

  // cursorLine is the generated line under the cursor (Preview's, or the
  // Diff row's new line); 0 when none (a removed line, a header).
  function cursorLine() {
    const f = file();
    if (!f || f.status === "removed") return 0;
    if (G.rowTab === 0) return linesOf(f).length ? G.row + 1 : 0;
    const r = rowsOf(f, G.rowTab)[G.row];
    return r && !r.head && r.new ? r.new : 0;
  }
  const traceAt = () => {
    const n = cursorLine();
    return n ? G.sel + ":" + n : "";
  };

  // ---- targets --------------------------------------------------------------

  // targetRows: gen targets', else (gen: does not resolve) gen settings'.
  function targetRows() {
    if (!G.info) return [];
    if (G.info.targets.length) return G.info.targets;
    return G.info.settings.map((s) => ({ name: s.name, summary: s.summary, enabled: s.enabled, output: "", state: "" }));
  }
  function target() {
    const ts = targetRows();
    const i = ts.findIndex((t) => t.name === G.tName);
    G.tCur = i >= 0 ? i : Math.min(G.tCur, Math.max(ts.length - 1, 0));
    return ts[G.tCur] || null;
  }

  // ---- writes ---------------------------------------------------------------

  // infoFresh: the targets and settings shown are the current
  // snapshot's; their writes act only then (a quick second space would
  // otherwise send the same enable or disable again).
  const INFO_UPDATING = "The targets and settings are updating: try again when they land";
  const infoFresh = () => !!G.info && G.info.gen === P.S.gen && !G.infoRead;

  async function toggleTarget(name, on) {
    if (!name) return;
    if (!infoFresh()) return toast(INFO_UPDATING);
    const r = await P.write(["gen", on ? "disable" : "enable", name]);
    report(r, (on ? "Disabled " : "Enabled ") + name);
  }

  function report(r, done) {
    if (!r || r.refused) return;
    if (r.ok) toast(doneText(done, r.problems));
    else toast("✖ " + problemText(r.problems));
  }

  // write is w: gen all (or gen <target> after x) as the dry run showed it.
  async function write() {
    if (!current()) return toast(UPDATING);
    const run = G.run; // what the user saw: the write is pinned to it
    const n = errors();
    if (n) return toast("Write is off: " + plural(n, "error") + " — press ! to view");
    if (G.run.error) return toast("Nothing to write: the dry run failed (Lint says why)");
    const fs = files();
    if (!fs.some(writes)) return toast("Nothing to write: every file is up to date");
    const edited = fs.filter((f) => f.edited).map((f) => f.path);
    if (edited.length && !(await confirmOverwrite(edited))) return null;
    return writeRun(run, edited.length > 0);
  }

  function confirmOverwrite(paths) {
    return confirm({
      title: "Overwrite hand edits?",
      lines: [plural(paths.length, "generated file") + " changed by hand since the last run:"],
      list: paths.slice(0, 50).map((p) => "✎ " + oneLine(p, 200)).concat(paths.length > 50 ? ["… and " + (paths.length - 50) + " more"] : []),
      after: ["Writing replaces the hand edits with what the model generates."],
      action: "Overwrite",
    });
  }

  async function writeRun(run, yes) {
    // A run replaced while a confirm was open is not what was confirmed.
    if (G.run !== run || !current()) return toast(UPDATING);
    if (!run.stamp) {
      G.again = true;
      render();
      return toast("The dry run has no stamp of the files it saw, so w runs it again first");
    }
    const argv = run.only ? ["gen", run.only] : ["gen", "all"];
    if (yes) argv.push("--yes");
    const r = await P.write(argv, { noUndo: true, guard: run.stamp });
    if (!r || r.refused) return null;
    const ps = r.problems || [];
    if (r.ok) {
      const n = ((r.data && r.data.files) || []).filter((f) => writes(f) && f.path !== "gen/.manifest").length;
      // A run's problems are its findings (the Lint tab), not problems the
      // write introduced into the model: ✓.
      return toast("✓ Wrote " + plural(n, "file") + " · Export .zip keeps them (no git in the browser)");
    }
    if (ps[0] && ps[0].code === "gen.changed_since_dry_run") {
      G.again = true;
      render();
      return toast("The files changed since that dry run: review the new one, then w");
    }
    if (ps[0] && ps[0].code === "confirm.required") {
      const paths = ps.slice(1).map((p) => p.location).filter(Boolean);
      if (await confirmOverwrite(paths)) return writeRun(run, true);
      return null;
    }
    return toast("✖ " + problemText(ps));
  }

  // ---- settings -------------------------------------------------------------

  function setTargetData() {
    if (!G.info) return null;
    return G.info.settings.find((t) => t.name === G.setTarget) || G.info.settings[0] || null;
  }
  // setRows: enabled, then the target's keys as gen settings reads them.
  function setRows(t) {
    if (!t) return [];
    const rows = [{ key: "enabled", value: t.enabled ? "true" : "false", kind: "bool", source: "", doc: "whether gen all runs it (gen enable, gen disable)", declared: true, values: [] }];
    for (const k of t.keys || []) rows.push(k);
    return rows;
  }
  function setCur() {
    const t = setTargetData();
    const rows = setRows(t);
    let i = rows.findIndex((r) => r.key === G.setKey);
    if (i < 0) i = 0;
    return { t, rows, i, row: rows[i] || null };
  }

  function setEdit() {
    if (!infoFresh()) return toast(INFO_UPDATING);
    const { t, row } = setCur();
    if (!t || !row) return;
    if (row.key === "enabled") return toggleTarget(t.name, row.value === "true");
    if (!row.declared) return toast(oneLine(row.key) + " is not a setting of " + t.name + ": x removes it");
    const name = t.name;
    const key = row.key;
    const field = row.kind === "bool" ? { type: "select", options: ["true", "false"] } : row.kind === "enum" ? { type: "select", options: row.values || [] } : { type: "text" };
    openForm({
      title: "Set " + name + " " + key,
      note: row.doc || "",
      fields: [{ name: "value", label: key, value: row.value, ...field, hint: "now " + (row.source || "default") + (row.problem ? " · " + row.problem : "") }],
      submitLabel: "Set",
      onSubmit: async (v, handle) => {
        if (v.value === handle.initial.value) return true; // nothing changed: nothing sent
        const r = await P.write(cmd(["gen", "set"], [name, key, v.value]));
        if (r.refused) return { error: r.refused };
        if (!r.ok) return { problems: r.problems };
        toast(doneText("Set " + name + " " + key, r.problems));
        return true;
      },
      onDone: () => focusPanel("main", true),
    });
  }

  function setFlip() {
    if (!infoFresh()) return toast(INFO_UPDATING);
    const { t, row } = setCur();
    if (!t || !row) return;
    if (row.key === "enabled") return toggleTarget(t.name, row.value === "true");
    if (row.kind !== "bool") return toast("space flips a yes/no setting; enter edits " + oneLine(row.key));
    return P.write(cmd(["gen", "set"], [t.name, row.key, row.value === "true" ? "false" : "true"])).then((r) => report(r, "Set " + t.name + " " + row.key));
  }

  function setUnset() {
    if (!infoFresh()) return toast(INFO_UPDATING);
    const { t, row } = setCur();
    if (!t || !row) return;
    if (row.key === "enabled") return toast("enabled has no default to return to: space flips it");
    if (row.declared && row.source !== "project") return toast(oneLine(row.key) + " is already the default");
    return P.write(cmd(["gen", "unset"], [t.name, row.key])).then((r) => report(r, "Unset " + t.name + " " + row.key));
  }

  // ---- jumps ----------------------------------------------------------------

  // jumpSource goes from the Trace tab to the element in Domain: the
  // source under the cursor, else the next enclosing one Domain shows.
  function jumpSource() {
    const tr = G.traceAt ? G.traces.get(G.traceAt) : null;
    const srcs = (tr && tr.data && tr.data.sources) || [];
    if (!srcs.length) return toast("Nothing traced yet");
    for (const s of srcs.slice(Math.min(G.srcRow, srcs.length - 1))) {
      if (s.kind === "project") break;
      const i = String(s.label || "").indexOf(" ");
      const loc = s.file + (i >= 0 ? " (" + s.label.slice(i + 1) + ")" : "");
      if (ctx.jump({ uri: s.uri, location: loc })) return null;
    }
    return toast("The source is the project itself: nothing to go to in Domain");
  }

  function lintProblems() {
    if (!G.run) return [];
    return G.run.error || G.run.problems || [];
  }
  function jumpLint(p) {
    if (p && ctx.jump(p)) return null;
    return toast("This finding names no element to go to");
  }

  // ---- rendering ------------------------------------------------------------

  // toast is the frame's (oneLine).
  function toast(text) {
    return F.toast(text);
  }

  function render() {
    wants();
    if (!visible()) return;
    renderTargets();
    renderOutputs();
    renderMain();
    if (GS) GS.render();
    chrome();
  }

  function chrome() {
    F.chrome();
  }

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
      h("span", { class: "muted" }, " · " + t.checks + " checks in " + (d.modules || []).length + " modules: " + t.holds + " hold, " + t.reached + " witnesses reached, " +
        t.violated + " violated, " + t.unreached + " unreached, " + t.errors + " not finished"))];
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
        h("span", { class: "dim" }, "should " + (c.expect === "holds" ? "hold" : "be violated") + " · " + c.verdict + " · " + c.states + " states" + (c.depth ? " · depth " + c.depth : "") + " · " + c.trust));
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

  // ---- focus and keys -------------------------------------------------------

  function focusPanel(p, quiet = false) {
    G.focus = p;
    if (p !== "main") {
      G.last = p;
      followTarget();
    }
    if (!quiet) render();
    if (p === "targets") $("l-targets").focus();
    else if (p === "outputs") $("l-outputs").focus();
    else (linesEl.isConnected || sideEl.isConnected ? viewEl() : $("g-body")).focus();
  }

  // followTarget: the Settings tab shows [1]'s target while [1] has the
  // focus or was the last panel, else the focused output's.
  function followTarget() {
    const f = file();
    G.setTarget = G.last === "targets" || !f || !f.target ? G.tName : f.target;
  }

  function clickTarget(name) {
    G.tName = name;
    G.focus = "targets";
    G.last = "targets";
    followTarget();
    render();
    $("l-targets").focus();
  }

  function clickOutput(path) {
    if (!current()) return toast(UPDATING);
    // Simplified: a tap shows the file's diff (a new file's preview).
    if (simple()) {
      const f = files().find((x) => x.path === path);
      G.tab = TABS.indexOf(f && f.status === "new" ? "Preview" : "Diff");
    }
    G.sel = path;
    G.row = 0;
    G.win = 0;
    G.focus = "outputs";
    G.last = "outputs";
    followTarget();
    render();
    $("l-outputs").focus();
    return null;
  }

  function move(d) {
    const clamp = (v, n) => Math.min(Math.max(v, 0), Math.max(n - 1, 0));
    if (G.focus === "targets") {
      const ts = targetRows();
      G.tCur = clamp(G.tCur + d, ts.length);
      G.tName = ts[G.tCur] ? ts[G.tCur].name : "";
      followTarget();
    } else if (G.focus === "outputs") {
      const fs = files();
      G.oCur = clamp(G.oCur + d, fs.length);
      if (fs[G.oCur] && fs[G.oCur].path !== G.sel) {
        G.sel = fs[G.oCur].path;
        G.row = 0;
        G.win = 0;
      }
      followTarget();
    } else {
      switch (TABS[G.tab]) {
        case "Lint": G.lintRow = clamp(G.lintRow + d, lintProblems().length); break;
        case "Trace": G.srcRow = Math.max(G.srcRow + d, 0); break;
        case "Check": G.cRow = clamp(G.cRow + d, checkRows().length); break;
        case "Settings": {
          const { rows, i } = setCur();
          if (rows.length) G.setKey = rows[clamp(i + d, rows.length)].key;
          break;
        }
        default: G.row = Math.max(G.row + d, 0); // clamped by the render
      }
    }
    render();
  }

  function switchTab(d) {
    G.tab = (G.tab + d + TABS.length) % TABS.length;
    followTarget();
    render();
  }

  // nextHunk moves the Diff cursor to the next (or previous) hunk.
  function nextHunk(down) {
    if (TABS[G.tab] !== "Diff") {
      G.tab = 1;
      G.focus = "main";
    }
    const f = file();
    const lay = sideOn() ? 2 : 1;
    const rows = rowsOf(f, lay);
    if (G.rowTab === 0) {
      G.rowTab = lay;
      G.row = 0;
    } else remap(f, lay);
    const d = down ? 1 : -1;
    for (let i = G.row + d; i >= 0 && i < rows.length; i += d) {
      if (rows[i].head) {
        G.row = i;
        break;
      }
    }
    focusPanel("main");
  }

  function openFile() {
    if (G.focus === "targets") return focusPanel("main");
    if (G.focus === "outputs") {
      if (!file()) return null;
      return focusPanel("main");
    }
    if (TABS[G.tab] === "Trace") return jumpSource();
    if (TABS[G.tab] === "Lint") return jumpLint(lintProblems()[G.lintRow]);
    if (TABS[G.tab] === "Settings") return setEdit();
    return null;
  }

  function traceKey() {
    const at = traceAt();
    if (!at) return toast("No generated line under the cursor to trace");
    G.traceAt = at;
    G.srcRow = 0;
    G.tab = TABS.indexOf("Trace");
    focusPanel("main");
    return null;
  }

  const inSettings = () => G.focus === "main" && TABS[G.tab] === "Settings";
  // RUN_KEYS act on the dry run shown: only while it is current.
  const RUN_KEYS = new Set(["w", "J", "K", "t"]);

  // action is what a key does in Generate now (null: not one of its keys,
  // and its default stays).
  function action(k, el) {
    const onButton = el instanceof HTMLButtonElement;
    if (inSettings()) {
      const s = { Enter: setEdit, e: setEdit, " ": setFlip, x: setUnset, Backspace: setUnset };
      if (Object.hasOwn(s, k)) return { write: true, run: s[k] };
    }
    const writesK = { w: write, u: () => P.undoRedo(false), U: () => P.undoRedo(true) };
    if (Object.hasOwn(writesK, k)) return { write: true, run: writesK[k] };
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "Home": return onButton ? null : { run: () => move(-1e9) };
      case "End": return onButton ? null : { run: () => move(1e9) };
      case "1": return { run: () => focusPanel("targets") };
      case "2": return { run: () => focusPanel("outputs") };
      case "3": return { run: () => focusPanel("main") };
      case "[": return { run: () => switchTab(-1) };
      case "]": return { run: () => switchTab(1) };
      case " ":
        if (G.focus === "targets") {
          return { write: true, run: () => { const t = target(); return t ? toggleTarget(t.name, t.enabled) : null; } };
        }
        return { run: () => toast("space toggles the target under the cursor in [1] Targets") };
      case "Enter": case "l": case "ArrowRight":
        if (onButton && k === "Enter") return null;
        return { run: openFile, onRun: G.focus === "outputs" };
      case "Escape":
        if (G.focus !== "main") return null; // app.js: back where a jump came from
      // falls through
      case "h": case "ArrowLeft":
        return { run: () => { if (G.focus === "main") focusPanel(G.last); } };
      case "x": return { run: () => { const f = file(); const t = G.focus !== "targets" && f && f.target ? f.target : (target() || {}).name; if (t) dryRun(t); } };
      case "X": return { run: () => dryRun("") };
      case "C": return { run: runCheck };
      case "t": return { run: traceKey };
      case "J": return { run: () => nextHunk(true) };
      case "K": return { run: () => nextHunk(false) };
      case "s": return { run: toggleSide };
      case "c": return { run: () => toast("Commit is off: " + NO_GIT) };
      case "H": return { run: () => toast("No post-generate hook: domainforge.yaml's gen: has no hook setting yet") };
      case "!": return { run: () => ctx.openProblems() };
      case ":": return { run: openPalette };
      case "?": return { run: openHelp };
    }
    return null;
  }

  // key and ignore are the frame's (the write gate, auto-repeat, the
  // run's wait, the busy rule).
  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

  // handledClick: a click Generate acts on.
  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#l-targets li.row, #l-outputs li.row, #g-tabs [role=tab], #g-settings tr, #g-lines .line, #g-side tr.line")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // A click on a line moves the cursor there.
  for (const el of [linesEl, sideEl]) {
    el.addEventListener("click", (ev) => {
      const row = ev.target.closest && ev.target.closest(".line");
      if (!row || row.id.indexOf("-") < 0) return;
      G.row = Number(row.id.slice(row.id.indexOf("-") + 1));
      G.focus = "main";
      render();
      viewEl().focus();
    });
  }
  // A resize of the workspace may change the layout the Diff is drawn in.
  const relayout = () => {
    if (visible() && TABS[G.tab] === "Diff" && (sideOn() !== G.shownSide || wide() !== G.shownWide)) render();
  };
  if (typeof ResizeObserver === "function") new ResizeObserver(relayout).observe(wsEl);
  window.addEventListener("resize", relayout);

  // ---- help, palette --------------------------------------------------------

  const HELP = [
    ["1 2 3", "focus Targets, Outputs, the main pane"], ["j k ↑ ↓", "move"], ["< >", "first, last"], ["enter l", "open the file; in Trace and Lint, go to the element"], ["esc h", "back to the panel"],
    ["[ ]", "previous, next tab: Preview, Diff, Trace, Lint, Settings, Check"], ["C", "model-check the TLA+ (gen check): the Check tab"], ["x", "dry run the focused target"], ["X", "dry run every enabled target"], ["w", "write the files the dry run shows"],
    ["space", "Targets: enable or disable the target"], ["t", "trace the line under the cursor"], ["J K", "next, previous hunk"], ["s", "Diff: side by side or unified (side by side from " + SIDE_MIN + " px)"],
    ["Settings", "enter edits, space flips, x unsets"], ["u U", "undo, redo (targets and settings; generated files are not undone)"],
    ["c", "commit: not in the browser (no git)"], ["!", "problems (every workspace's, with this run's gen findings; enter on one opens Lint)"], [":", "command palette"], [";", "focus the command bar"], ["g p  g d  g s  g f  g o  g l", "Projects, Domain, Schema, Flows, Generate, Log"], ["?", "this help"],
  ];

  const openHelp = () => F.openHelp();

  // actions are the palette's commands and the toolbar's buttons, each with
  // its key and CLI form for what it acts on now.
  function actions() {
    const t = target();
    const f = file();
    const only = G.run ? G.run.only : G.only;
    const runOff = () => (current() ? "" : UPDATING);
    return [
      act({ id: "dry", key: "x", toolbar: true, title: () => "Dry run " + (t ? t.name : "target"), cli: () => cliOf(cmd(["gen", (t && t.name) || "TARGET"], [], [["--dry-run"]])), enabled: () => (page.writable ? (t ? "" : "No target") : "Read-only: the dry run needs the project's lock"), run: () => (t ? dryRun(t.name) : null) }),
      act({ id: "dryall", key: "X", toolbar: true, title: () => "Dry run all", cli: () => cliOf(cmd(["gen", "all"], [], [["--dry-run"]])), enabled: () => (page.writable ? "" : "Read-only: the dry run needs the project's lock"), run: () => dryRun("") }),
      act({ id: "write", key: "w", write: true, toolbar: true, title: () => "Write files", cli: () => cliOf(cmd(["gen", only || "all"], [])), enabled: () => runOff() || (errors() ? plural(errors(), "error") + ": write is off" : ""), run: () => write() }),
      act({ id: "toggle", key: "space", write: true, toolbar: true, title: () => (t && t.enabled ? "Disable " : "Enable ") + (t ? t.name : "target"), cli: () => cliOf(cmd(["gen", t && t.enabled ? "disable" : "enable"], [(t && t.name) || "TARGET"])), enabled: () => (t ? "" : "No target"), run: () => (t ? toggleTarget(t.name, t.enabled) : null) }),
      act({ id: "trace", key: "t", title: () => "Trace the line", cli: () => cliOf(cmd(["gen", "trace"], [traceAt() || "FILE:LINE"])), enabled: () => runOff() || (traceAt() ? "" : "No generated line under the cursor"), run: traceKey }),
      act({ id: "next", key: "J", title: () => "Next hunk", cli: () => "", enabled: () => runOff() || (f ? "" : "No file"), run: () => nextHunk(true) }),
      act({ id: "prev", key: "K", title: () => "Previous hunk", cli: () => "", enabled: () => runOff() || (f ? "" : "No file"), run: () => nextHunk(false) }),
      act({ id: "side", key: "s", title: () => (G.side ? "Diff: unified" : "Diff: side by side"), cli: () => "", enabled: () => (wide() ? "" : "Side by side needs the workspace " + SIDE_MIN + " px wide"), run: toggleSide }),
      act({ id: "check", key: "C", toolbar: true, title: () => "Check TLA+", cli: () => cliOf(cmd(["gen", "check"], [], [["--report"]])), enabled: () => (page.project ? "" : "No project"), run: runCheck }),
      act({ id: "commit", key: "c", toolbar: true, title: () => "Commit", cli: () => "git commit (not in the browser)", enabled: () => NO_GIT, run: () => toast("Commit is off: " + NO_GIT) }),
      ...undoActions(P),
      ...TABS.map((name, i) => act({ id: "tab-" + i, key: "", title: () => "Show " + name, run: () => { G.tab = i; focusPanel("main"); } })),
      ...navActions(ctx, { help: openHelp }),
    ];
  }

  const openPalette = () => F.openPalette();

  // paletteEntries are the palette's outputs after the commands. A file is
  // chosen by path when it runs: the run may have changed.
  function paletteEntries() {
    const out = [];
    for (const f of files()) {
      const p = f.path;
      out.push({ group: "Outputs", text: p, cli: statusOf(f.status)[1], off: current() ? "" : UPDATING, run: () => (files().some((x) => x.path === p) ? clickOutput(p) : toast(p + " is no longer in the run")) });
    }
    return out;
  }

  // ---- wiring ---------------------------------------------------------------

  $("l-targets").addEventListener("focus", () => { if (G.focus !== "targets") { G.focus = "targets"; G.last = "targets"; chrome(); } });
  $("l-outputs").addEventListener("focus", () => { if (G.focus !== "outputs") { G.focus = "outputs"; G.last = "outputs"; chrome(); } });
  $("g-body").addEventListener("focusin", () => { if (G.focus !== "main") { G.focus = "main"; chrome(); } });
  $("g-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    switchTab(ev.key === "ArrowRight" ? 1 : -1);
    $("g-tab-" + G.tab)?.focus();
    ev.preventDefault();
    ev.stopPropagation();
  });

  // loaded: a snapshot landed, so the run shown is stale (current() says
  // so by its gen); targets anchor by name.
  function loaded() {
    G.traces.clear();
  }

  function reset() {
    if (G.running) bridge.send("cancel", { target: G.running.id });
    if (G.checking) bridge.send("cancel", { target: G.checking.id });
    if (bridge.preempt) bridge.preempt = null;
    Object.assign(G, { check: null, checking: null, cRow: 0, stopped: "", run: null, running: null, again: false, only: "", info: null, infoRead: null, traceRead: null, traceAt: "", sel: "", tName: "", setTarget: "", setKey: "enabled", want: null, toast: "", row: 0, win: 0, oCur: 0, oWin: 0 });
    G.traces.clear();
    G.lines.clear();
    G.rows.clear();
    G.srows.clear();
  }

  GS = genSimpleOf({ G, P, page, files, current, errors, writes, targetRows, toggleTarget, write, toast });

  const view = P.view({
    loaded,
    render,
    chrome,
    reset,
    toast,
    writing,
    idle: () => F.idle(),
  });

  return {
    view,
    key,
    ignore,
    render,
    toast,
    shown() { render(); },
    // findings are the current run's gen.* findings, for the shared
    // problems list (the model's own problems are validate's, there
    // already); none while the run shown is not the current snapshot's.
    findings() {
      return current() ? lintProblems().filter((p) => String(p.code || "").startsWith("gen.")) : [];
    },
    // openLint is enter on a gen.* finding in the shared problems list:
    // the Lint tab, the cursor on that finding (the TUI's).
    openLint(p) {
      const same = (x) => x === p || (x.code === p.code && x.message === p.message && (x.location || "") === (p.location || "") && (x.uri || "") === (p.uri || ""));
      const i = lintProblems().findIndex(same);
      G.tab = TABS.indexOf("Lint");
      if (i >= 0) G.lintRow = i;
      focusPanel("main");
      if (i < 0) toast("That finding is no longer in the dry run");
    },
    focus() { focusPanel(G.focus === "main" ? "main" : G.last, true); },
    // openAt is Domain's Trace: Preview of path at line, once the run for
    // the current snapshot has landed.
    openAt(path, line) {
      G.want = { path, line };
      G.tab = 0;
      if (current()) syncOutputs();
      render();
      if (G.focus === "main") focusPanel("main", true);
    },
    get state() {
      const f = file();
      const t = target();
      const { rows: srows, i: si } = setCur();
      return {
        current: current(), running: !!G.running, runs: G.runs, gen: P.S.gen, runGen: G.run ? G.run.gen : -1, only: G.run ? G.run.only : "",
        stamp: G.run ? G.run.stamp : "", error: G.run && G.run.error ? problemText(G.run.error) : "",
        files: files().map((x) => ({ path: x.path, status: x.status, added: x.added, removed: x.removed, edited: !!x.edited })),
        totals: G.run && G.run.data ? G.run.data.totals : null,
        sel: G.sel, focus: G.focus, tab: TABS[G.tab], row: G.row, line: cursorLine(),
        preview: f && f.status !== "removed" ? linesOf(f).join("\n") : "",
        diff: f ? diffRows(f).map((r) => (r.head ? r.text : r.kind + r.text)) : [],
        side: G.side, sideOn: sideOn(), wide: wide(), width: wsEl.clientWidth,
        sideRows: f ? sideRows(f).map((r) => (r.head ? { head: r.text } : { l: r.l ? { kind: r.l.kind, no: r.l.old, text: r.l.text } : null, r: r.r ? { kind: r.r.kind, no: r.r.new, text: r.r.text } : null })) : [],
        traceAt: G.traceAt, trace: G.traceAt && G.traces.get(G.traceAt) && G.traces.get(G.traceAt).data ? G.traces.get(G.traceAt).data.sources.map((s) => s.label) : [],
        lint: lintProblems().map((p) => p.code),
        targets: targetRows().map((x) => ({ name: x.name, enabled: x.enabled, state: x.state })), target: t ? t.name : "",
        setTarget: (setTargetData() || {}).name || "", setKey: srows[si] ? srows[si].key : "", settings: srows.map((r) => ({ key: r.key, value: r.value, source: r.source })),
        settled: !G.running && !G.infoRead && !G.traceRead && !G.checking && (!page.writable || current()) && !!G.info && G.info.gen === P.S.gen,
        check: {
          running: !!G.checking, checks: G.checks, stopped: G.stopped, gen: G.check ? G.check.gen : -1, passed: !!(G.check && G.check.data && G.check.data.passed),
          error: G.check && G.check.error ? checkError(G.check.error) : "", totals: G.check && G.check.data ? G.check.data.totals : null,
          rows: checkRows().map((r) => ({ module: r.module, name: r.c.name, expect: r.c.expect, verdict: r.c.verdict, states: r.c.states, depth: r.c.depth, trust: r.c.trust })),
          row: G.cRow, trace: (checkRows()[G.cRow] ? checkRows()[G.cRow].c.trace || [] : []).map((x) => x.action),
        },
        toast: G.toast, ignored: P.ignored, writing: P.S.writing, hold: P.S.hold, undo: stack.undo.length, redo: stack.redo.length,
      };
    },
  };
}
