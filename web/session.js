// The open project as every workspace sees it (shared by Domain, Schema
// and Generate; docs/playground.md, The shared session): one snapshot, one
// undo stack, one write gate and one busy rule per open project. A
// workspace registers a view ({loaded, render, chrome, reset, toast, idle,
// writing}) and acts through this session; it never loads the snapshot,
// writes or undoes on its own.
//
//   - The snapshot is three runs through the worker, sent together so they
//     queue back to back: export, validate and term list --usage.
//   - Every write is one core op sent as argv with --json and inproc, so the
//     reply carries the files' bytes for undo; every write goes through
//     write and its blocked() (read-only, busy, the project loads).
//   - Busy: a write and the reload after it, any outside reload, a chain of
//     writes (one action that writes several times) and a command-bar run.
//     While busy, the workspaces ignore their keys and clicks (ignore and
//     ignoreOne count them); nothing is queued.
//   - Identity: pick finds a captured element by URI fragment, kind and
//     name (a copied file shares a fragment until a write gives the copy
//     its own).
import { oneLine } from "./dom.js";
import { problemText } from "./forms.js";
import { Stack, entryOf, restoreDoc, line as undoLine, sha256 } from "./undo.js";
import { limits } from "./limits.js";

// WIN and windowStart are dom.js's (windowed lists), here for the callers
// that import them from the session.
export { WIN, windowStart } from "./dom.js";
const BUSY = "Busy: a write is in flight";
export const IGNORED = "Busy — input ignored";
// NO_STAMP refuses a write aimed at what was shown when the snapshot has
// no stamp to guard it with (write's shown).
const NO_STAMP = "The snapshot has no stamp, so this cannot be named safely: reload the page, or run it from the command bar";
const SWITCHING = "Busy: another project is opening, or a project verb is in flight (an import, an example, the picker, Projects)";

// frag is the identity part of a meta URI (after #), or "".
export function frag(meta) {
  return uriFrag(meta && meta.uri);
}
export function uriFrag(u) {
  if (typeof u !== "string") return "";
  const i = u.indexOf("#");
  return i < 0 ? "" : u.slice(i + 1);
}

// cmd mirrors cliform's builder: path, positionals, then flags; a
// positional that looks like a flag goes after "--".
export function cmd(path, args, flags = []) {
  const out = [...path];
  const f = [];
  for (const x of flags) {
    if (x.length === 1) f.push(x[0]);
    else f.push(x[0], String(x[1]));
  }
  if (args.some((a) => a.startsWith("-"))) return [...out, ...f, "--", ...args];
  return [...out, ...args, ...f];
}

// quote is textsafe.ShellQuote: one shell word, single-quoted when it needs to
// be. Only for showing and prefilling lines; Go splits what is run.
export function quote(s) {
  if (s !== "" && !s.startsWith("=") && /^[A-Za-z0-9\-_./:,=@+%]+$/.test(s)) return s;
  return "'" + s.replaceAll("'", "'\\''") + "'";
}

// envOf is a run's JSON envelope, or null when its stdout is not one (an
// engine failure, a command without --json).
export function envOf(res) {
  try { return JSON.parse(res.stdout); } catch { return null; }
}

// decimalOf is a JSON number's text as sign, digits and exponent with no
// leading or trailing zeros ("0" for zero, either sign), so two texts of
// one value compare equal: 1.50 and 15e-1 are both "15e-1".
function decimalOf(t) {
  const m = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(t);
  if (!m) return null;
  let digits = (m[2] + (m[3] || "")).replace(/^0+/, "");
  let exp = Number(m[4] || 0) - (m[3] || "").length;
  if (!digits) return "0";
  const z = digits.length - digits.replace(/0+$/, "").length;
  digits = digits.slice(0, digits.length - z);
  exp += z;
  return m[1] + digits + "e" + exp;
}

// envExact is envOf for a run whose numbers must be shown as written
// (the export: rule cases' payloads): it parses with the source text of
// each number (JSON.parse's context.source) and records every number the
// page cannot hold exactly (an integer past 2^53, a decimal no double
// is) in lossy, a WeakMap from the object or array holding it to its
// keys' source texts. Without context.source nothing is recorded (unsafe
// integers are still caught by value: lossyIn).
export function envExact(res) {
  const lossy = new WeakMap();
  try {
    const env = JSON.parse(res.stdout, function (k, v, c) {
      if (typeof v === "number" && c && typeof c.source === "string" && decimalOf(c.source) !== decimalOf(String(v))) {
        let m = lossy.get(this);
        if (!m) lossy.set(this, (m = new Map()));
        m.set(k, c.source);
      }
      return v;
    });
    return { env, lossy };
  } catch {
    return { env: null, lossy };
  }
}

// cancelled: the envelope is a run cancelled before it finished
// (run.cancelled), which shows nothing rather than a guess.
export const cancelled = (env) => !!env && (env.problems || []).some((p) => p.code === "run.cancelled");

// isDiskKey: a disk project's key (serve --project: disk:<16 hex>); no
// OPFS name has a colon.
export const isDiskKey = (key) => /^disk:[0-9a-f]{16}$/.test(String(key));

// changedSinceShown: a write aimed at what was shown (its guard the
// snapshot's stamp, guardShown) was refused because the project changed
// since (page.changed_since_shown). x is the write's result or its
// problems; the caller reloads, so what is shown is what a retry names.
export function changedSinceShown(x) {
  const ps = Array.isArray(x) ? x : x && x.problems;
  return Array.isArray(ps) && ps.some((p) => !!p && p.code === "page.changed_since_shown");
}

// bytes is s's length in UTF-8 bytes, as core counts a payload's.
export const bytes = (s) => new TextEncoder().encode(s).length;

// cliOf is argv as a palette or toolbar shows it: "domainforge " and
// cliform.Line's words. An empty word shows as ph (a placeholder), never
// as '', so a line names nothing it would not run with.
export function cliOf(argv, ph = "ARG") {
  return "domainforge " + argv.map((a) => quote(a === "" ? ph : a)).join(" ");
}

export function plural(n, word) {
  return n + " " + word + (n === 1 ? "" : "s");
}

// summary is a write's result in a few words: "updated object Ordering.Order".
export function summary(data) {
  if (!data) return "";
  const what = [data.action, data.element].filter(Boolean).join(" ");
  const also = (data.also || []).length ? " (also " + data.also.length + ")" : "";
  return what + also;
}

// done is a successful write's toast: ✓ and what it did, or, when the write
// introduced problems (the envelope of a write that went ahead carries the
// problems the change introduced), ⚠ with their count and the first one.
export function done(text, problems) {
  const ps = (problems || []).filter((p) => p && (p.severity === "error" || p.severity === "warning"));
  if (!ps.length) return "✓ " + text;
  return "⚠ " + text + " — " + plural(ps.length, "problem") + " it introduced: " + oneLine(ps[0].message, 200) + (ps.length > 1 ? " (! lists them)" : "");
}

// An identity is the URI fragment, the kind (the list it is in) and the
// name. A copied file makes two elements share a fragment until a write
// gives the copy its own (meta.duplicate_id), so a fragment alone names an
// element only when exactly one has it. pick finds sel ({id, name, shared}:
// shared says the fragment was shared when sel was captured) among xs and
// returns its index, -1 when it is gone, AMBIG when it cannot tell which:
//   - one element has the fragment and it was not shared: that one (a
//     rename follows it);
//   - several have it: the one with the name too; several, or none: AMBIG;
//   - it was shared, and now one element has it: that one if the name
//     matches; else the copy got its own fragment since, so by name;
//   - none has it: gone, unless byName (cursor restore) or it was shared.
export const AMBIG = -2;
export function pick(xs, sel, idf, namef, byName = false) {
  const all = (pred) => xs.reduce((a, x, i) => (pred(x) ? (a.push(i), a) : a), []);
  const one = (is) => (is.length === 1 ? is[0] : is.length > 1 ? AMBIG : -1);
  if (sel.id) {
    const ids = all((x) => idf(x) === sel.id);
    if (ids.length === 1 && !sel.shared) return ids[0];
    if (ids.length > 1) {
      const named = ids.filter((i) => namef(xs[i]) === sel.name);
      return named.length === 1 ? named[0] : AMBIG;
    }
    if (ids.length === 1 && namef(xs[ids[0]]) === sel.name) return ids[0];
    if (!sel.shared && !byName) return -1;
  }
  if (!sel.name) return -1;
  return one(all((x) => namef(x) === sel.name));
}

// createSession is the open project's shared state. ctx: bridge, page,
// setCounts, setLast, log, say.
export function createSession(ctx) {
  const { bridge, page } = ctx;
  const stack = new Stack();
  const S = {
    snap: null, // {doc, problems, usage, failed}
    gen: 0, // snapshots loaded
    writing: false, // a write, or the snapshot after it, is in flight
    hold: 0, // other reasons writes wait (an outside reload)
    chain: 0, // an action that writes several times is running
    lastFailed: [], // the last failed write's problems
  };
  const views = [];
  let active = null; // the workspace last shown: never cleared, so a toast always lands

  const each = (hook) => {
    for (const v of views) if (v[hook]) v[hook]();
  };
  const renderAll = () => each("render");
  const chromeAll = () => each("chrome");

  // toast goes to the workspace on screen (the one whose key or click
  // started what is being reported).
  function toast(text) {
    if (active && active.toast) active.toast(text);
    else ctx.say(text);
  }

  // ---- snapshot -------------------------------------------------------

  let loading = null;
  let again = false;
  let foreign = false;
  let holdOnLoad = false;
  let quiet = false; // the load in flight is a disk stamp's reload alone (never busy)

  // reload loads the snapshot: one at a time; asks meanwhile make one more
  // after it (however many), and the promise resolves after a load that
  // started after the ask. reason "own" is the reload after this tab's
  // write; anything else may have changed files on the undo stack. "disk"
  // is the reload a disk project's stamp asked for (checkDisk): a read
  // that never holds writes or input (docs/playground.md, Changes on
  // disk); any other ask while it is in flight makes it an ordinary one.
  function reload(reason = "foreign") {
    if (!loading) quiet = reason === "disk";
    else if (reason !== "disk" && quiet) {
      // Another reload joins the quiet one in flight: an ordinary one now,
      // so the workspaces' reads in flight are cancelled as it would have.
      quiet = false;
      each("writing");
    }
    // Every reload but the one after this tab's own write (and the disk
    // stamp's) holds writes, and the workspaces ignore input until it
    // lands (busy).
    if (reason !== "own") foreign = true;
    if (reason !== "own" && reason !== "disk" && !holdOnLoad) {
      holdOnLoad = true;
      S.hold++;
      chromeAll();
    }
    if (loading) {
      again = true;
      return loading;
    }
    page.busy++;
    // The workspaces' reads in flight are cancelled (they would delay the
    // load in the worker's queue), but not for a disk stamp's quiet reload:
    // it never interrupts what the viewer started (a rule test, a
    // simulation, a search). Their replies land before the load's (one
    // queue), so the new snapshot's loaded hooks and render come after
    // them (a rule test's result is kept by the stamp it ran on).
    if (!quiet) each("writing");
    loading = (async () => {
      do {
        again = false;
        await loadOnce();
      } while (again);
    })().finally(() => {
      loading = null;
      quiet = false;
      page.busy--;
      if (holdOnLoad) {
        holdOnLoad = false;
        S.hold--;
      }
      renderAll();
      if (stampPending) checkDisk();
    });
    return loading;
  }

  // ---- disk projects: the stamp check -----------------------------------

  // checkDisk asks the server for the open disk project's stamp (when the
  // tab becomes visible, on focus, after each command) and, when it is not
  // the stamp of the tree the snapshot read, reloads the snapshot (a read,
  // never busy) and says "changed on disk; reloaded". It never holds or
  // interrupts input. Latest wins: a reply to an older ask is dropped, and
  // so is one for a project no longer open or a snapshot that moved on
  // (docs/specs/PageSwitch.tla, StampGuard). While a load, a write, a
  // command or a switch is in flight it waits for it (asked again after).
  let stampAsk = 0;
  let stampPending = false;
  const diskOpen = () => isDiskKey(page.project);
  const inFlight = () => !!loading || S.writing || S.chain > 0 || !!page.running || page.switching > 0;
  function checkDisk() {
    if (!diskOpen() || page.error) return;
    if (inFlight()) {
      stampPending = true;
      return;
    }
    stampPending = false;
    if (!S.snap) return;
    const ask = ++stampAsk;
    const project = page.project;
    const gen = S.gen;
    // A snapshot without a disk stamp is one whose load failed (files.busy,
    // serve gone): any stamp differs from it, so the next focus, visible
    // tab or command loads it again, without the notice (nothing is known
    // to have changed).
    const want = S.snap.diskStamp || "";
    page.stamps.asked++;
    page.busy++;
    // The imports its run read follow the project's stamp, one line each
    // ("\n" path "\t" stamp): asked again with it.
    // At most limits.imports (Go's model.MaxImports: the lines the run's
    // stamp carries; disk.js caps them too).
    const imports = want.split("\n").slice(1, 1 + limits.imports).map((l) => l.split("\t")[0]);
    bridge.send("stamp", { project, imports }).then((r) => {
      if (ask !== stampAsk) return; // a newer ask replaced it
      if (page.project !== project || S.gen !== gen || r.stale) {
        page.stamps.dropped++; // another project, or another snapshot, since
        return;
      }
      if (!r.ok) return; // the next command says why (serve gone, the token)
      if (r.stamp === want) return;
      if (inFlight()) {
        stampPending = true;
        return;
      }
      page.stamps.reloads++;
      reload("disk").then(() => {
        if (page.project !== project || !want) return;
        page.stamps.notices++;
        toast("changed on disk; reloaded");
        ctx.say("changed on disk; reloaded");
      });
    }).finally(() => { page.busy--; });
  }

  async function loadOnce() {
    if (!page.project) {
      S.snap = null;
      ctx.setCounts(0, 0);
      renderAll();
      return;
    }
    page.counts++;
    const wasForeign = foreign;
    foreign = false;
    // The export takes the stamp of the files it read: the snapshot's
    // stamp (a write aimed at what was shown, a case named by its number,
    // carries it as a guard; test runs and proposals are kept per stamp).
    const project = page.project;
    const gen = S.gen;
    const runs = [["export", "--json"], ["validate", "--report", "--json"], ["term", "list", "--usage", "--json"]]
      .map((argv, i) => bridge.send("run", { argv, files: {}, stamp: i === 0 }));
    const [ex, va, tl] = await Promise.all(runs);
    // The project closed or changed under the load (the worker's wait()
    // callback closes a read-only tab's project another tab removed, and
    // its status can land before the export's reply): this snapshot is of
    // a project no longer open, never shown, even when the same name is
    // open again (reset bumped gen); the reset, and the reload the new
    // project asks for, follow (docs/specs/README.md).
    if (page.project !== project || S.gen !== gen) return;
    const { env: e1, lossy } = envExact(ex);
    const e2 = envOf(va);
    const e3 = envOf(tl);
    const problems = (e2 && e2.problems) || (e1 && e1.problems) || [];
    let warnings = 0;
    let errors = 0;
    for (const p of problems) {
      if (p.severity === "error") errors++;
      else if (p.severity === "warning") warnings++;
    }
    ctx.setCounts(warnings, errors);
    const doc = e1 && e1.ok && e1.data ? e1.data : null;
    S.snap = {
      doc: doc || { contexts: [], glossary: [], requirements: [] },
      failed: doc ? null : (e1 && e1.problems) || [{ code: "engine", severity: "error", message: ex.error || ex.stderr || "export failed" }],
      problems,
      stamp: (doc && typeof ex.stamp === "string" && ex.stamp) || "",
      // A disk project's: the files API's stamp of the tree this export
      // read (checkDisk compares the server's with it).
      diskStamp: (typeof ex.diskStamp === "string" && ex.diskStamp) || "",
      lossy, // numbers the page cannot hold exactly (envExact)
      usage: new Map(((e3 && e3.data && e3.data.usage) || []).map((u) => [u.term, u])),
    };
    for (const k of ["contexts", "glossary", "requirements"]) S.snap.doc[k] = S.snap.doc[k] || [];
    countFrags();
    S.gen++;
    each("loaded");
    if (wasForeign && !stack.empty) await checkStack();
    renderAll();
  }

  // checkStack clears undo and redo when a stacked file changed behind
  // this tab's back (a command-bar write, another tab's write before the
  // lock came here): what they would restore is no longer what was there.
  async function checkStack() {
    const res = await bridge.send("files");
    if (!res.ok) return;
    const enc = new TextEncoder();
    const hashes = new Map();
    for (const path of stack.known.keys()) {
      if (typeof res.files[path] === "string") hashes.set(path, await sha256(enc.encode(res.files[path])));
    }
    const path = stack.stale(hashes);
    if (path) {
      stack.clear();
      toast(oneLine(path) + " changed outside the workspaces: undo history cleared");
    }
  }

  const doc = () => (S.snap ? S.snap.doc : { contexts: [], glossary: [], requirements: [] });

  // fragCount counts each fragment in the snapshot (every kind), so a
  // capture can say whether its fragment was shared.
  let fragCount = new Map();
  function countFrags() {
    fragCount = new Map();
    const add = (m) => {
      const f = frag(m);
      if (f) fragCount.set(f, (fragCount.get(f) || 0) + 1);
    };
    const d = doc();
    for (const c of d.contexts) {
      add(c.meta);
      for (const o of c.objects || []) {
        add(o.meta);
        for (const f of o.fields || []) add(f.meta);
        for (const r of o.rules || []) add(r.meta);
        for (const m of o.machines || []) {
          add(m.meta);
          for (const st of m.states || []) add(st.meta);
          for (const t of m.transitions || []) add(t.meta);
        }
      }
      for (const f of c.flows || []) {
        add(f.meta);
        for (const st of f.steps || []) add(st.meta);
      }
    }
    for (const t of d.glossary) add(t.meta);
    for (const q of d.requirements) if (q.id) fragCount.set("req:" + q.id, (fragCount.get("req:" + q.id) || 0) + 1);
  }
  const shared = (id, req = false) => !!id && (fragCount.get(req ? "req:" + id : id) || 0) > 1;
  // has: some element of the snapshot (a context, object, field, rule,
  // machine, state, transition, flow, step or term) has the fragment.
  const has = (id) => !!id && fragCount.has(id);

  // objectOf captures an object ({c, o} of the snapshot) by identity;
  // findObject resolves such a capture now (null: gone; ambiguous sets
  // missed), with its CLI reference.
  function objectOf(c, o) {
    const id = frag(o.meta);
    return { kind: "object", id, name: o.name, shared: shared(id), ctxName: c.name };
  }
  let missed = "";
  function findObject(t) {
    missed = "";
    if (!t) return null;
    const objs = [];
    for (const c of doc().contexts) for (const o of c.objects || []) objs.push({ c, o });
    const i = pick(objs, { id: t.id, name: t.ctxName + "." + t.name, shared: t.shared }, (x) => frag(x.o.meta), (x) => x.c.name + "." + x.o.name);
    if (i === AMBIG) missed = "ambiguous";
    if (i < 0) return null;
    const { c, o } = objs[i];
    return { ref: c.name + "." + o.name, c, o };
  }

  // ---- writes ---------------------------------------------------------

  // blocked says why a write cannot run now ("" when it can): every write
  // the workspaces send goes through write, and write through blocked, so
  // no path (a key, the palette, the toolbar, a click, a dialog's submit)
  // writes while busy or read-only; each action resolves its captured
  // target by identity right before it calls write. chained: the write is
  // the next of a chain already running (chain), which holds the other
  // writes but not its own.
  function blocked(chained = false) {
    if (!page.project) return "Open a project first";
    if (page.error) return "The engine failed: reload the page";
    if (!page.writable) return "Read-only: this project is open in another tab";
    if (page.switching > 0) return SWITCHING;
    if (S.writing || S.hold > 0 || page.running || (S.chain > 0 && !chained)) return BUSY;
    if (!S.snap || S.snap.failed) return "The project does not load; fix it from the command bar";
    return "";
  }

  // write runs one operation (argv without --json) and, when it wrote,
  // reloads the snapshot before it returns. opts: label (shown after the
  // line), stdin, noUndo, dryRun (a removal's dry run: no reload, no log),
  // chained (the next write of a chain), guard (the stamp of the files the
  // write must still find: Generate's w after its dry run), shown (the
  // shown-stamp rule, docs/playground.md, Writes aimed at what was shown).
  //
  // shown: a write aimed at an element without a stable identity (a case
  // or a failure named by its number, a source by its position) carries
  // the stamp of the snapshot its target was drawn from. The bridge
  // refuses it with page.changed_since_shown (nothing written) once the
  // project's files changed since, and the snapshot reloads here, so what
  // is shown is what a retry names. A shown that is no stamp (a snapshot
  // without one) is refused before anything is sent: such a write is never
  // sent unguarded. A write aimed at an element with an identity (a
  // fragment, a name) sends none: core re-resolves it.
  async function write(argv, opts = {}) {
    const why = blocked(!!opts.chained) || ("shown" in opts && !(typeof opts.shown === "string" && opts.shown) ? NO_STAMP : "");
    if (why) {
      toast(why);
      return { ok: false, refused: why, problems: [] };
    }
    S.writing = true;
    page.busy++;
    each("writing"); // the workspaces' reads in flight would delay it in the worker's queue
    chromeAll();
    try {
      // --json goes first: after a "--" (a name that looks like a flag) it
      // would be a positional; first, it is also exactly what to strip
      // from the line shown.
      const req = { argv: ["--json", ...argv], inproc: !opts.dryRun && !opts.noUndo, files: {} };
      if (opts.stdin !== undefined) req.stdin = opts.stdin;
      // guard: the stamp the files must still have (Generate's w after its
      // dry run): the bridge refuses the write otherwise.
      if (typeof opts.guard === "string") req.guard = opts.guard;
      // shown: the guard is the stamp of what was shown, not of a dry run
      // (guardShown: page.changed_since_shown).
      if (opts.shown) {
        req.guard = opts.shown;
        req.guardShown = true;
      }
      const res = await bridge.send("run", req);
      if (res.ok === false) {
        toast("The engine failed: " + oneLine(res.error));
        return { ok: false, problems: [{ severity: "error", message: res.error || "the engine failed" }] };
      }
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      const env = envOf(res);
      const ok = res.exit === 0 && !!env && env.ok === true;
      const problems = (env && env.problems) || (res.stderr ? [{ severity: "error", message: res.stderr.trim() }] : []);
      if (!opts.dryRun) {
        ctx.setLast(shown + (opts.label ? "  " + opts.label : ""));
        ctx.log({ shown, exit: res.exit, summary: ok ? summary(env.data) : problemText(problems), problems, wrote: !!res.wrote });
        S.lastFailed = ok ? [] : problems;
      }
      if (ok && !opts.noUndo && !opts.dryRun && env.data && !env.data.dry_run && res.inproc) {
        try {
          const e = await entryOf(shown, JSON.parse(res.inproc).files);
          if (e) stack.push(e);
        } catch {
          stack.clear();
          toast("This edit wrote a file that is not UTF-8 text, so it cannot be undone: undo history cleared");
        }
      }
      if (res.wrote) await reload("own");
      // Refused as changed since shown: the snapshot reloads (the shown
      // rule), so the caller only says why.
      else if (!ok && opts.shown && changedSinceShown(problems)) await reload("foreign");
      return { ok, env, data: env && env.data, problems, exit: res.exit, line: shown };
    } finally {
      S.writing = false;
      page.busy--;
      renderAll();
      if (!opts.chained) checkDisk(); // after each command (a chain's after its last: chain)
    }
  }

  // chain runs fn, an action that writes several times (write with
  // chained: true for each), as one busy span: input is ignored from its
  // first write to the reload after its last, never in between.
  async function chain(fn) {
    S.chain++;
    chromeAll();
    try {
      return await fn();
    } finally {
      S.chain--;
      renderAll();
      checkDisk();
    }
  }

  // ---- undo -----------------------------------------------------------

  // undoRedo puts back the files of the last write (or undo) on the one
  // stack every workspace shares: a mapping made in Schema undoes from
  // Domain and the other way round.
  async function undoRedo(redo) {
    const verb = redo ? "redo" : "undo";
    const list = redo ? stack.redo : stack.undo;
    if (!page.writable) return toast("Read-only: this tab has no undo");
    if (list.length === 0) return toast("Nothing to " + verb);
    const e = list[list.length - 1];
    const lbl = undoLine(e, verb);
    const r = await write(["project", "restore", "-f", "-", "--yes"], { stdin: restoreDoc(e, redo), noUndo: true, label: lbl });
    if (r.refused) return;
    if (r.ok) {
      stack.moved(redo);
      toast("✓ " + (redo ? "Redid" : "Undid") + ": " + oneLine(e.label.replace(/^domainforge /, "")));
    } else if (r.problems.some((p) => p.code === "model.conflict")) {
      stack.clear();
      toast("Can't " + verb + ": " + oneLine(r.problems[0].message) + " (undo history cleared)");
    } else {
      toast("Can't " + verb + ": " + oneLine(problemText(r.problems)));
    }
    renderAll();
  }

  // ---- busy -----------------------------------------------------------

  // busy: the workspaces ignore their input (docs/playground.md, Domain,
  // Busy and targets): their write, the reload after it, any outside
  // reload, a chain of writes, a command-bar run.
  // A disk stamp's reload alone (quiet) is never busy: input acts on the
  // snapshot shown, and its writes carry their own staleness rules.
  const busy = () => S.writing || S.hold > 0 || (!!loading && !quiet) || !!page.running || S.chain > 0 || page.switching > 0;
  // holding: a write, a reload, a chain or a switch is about to run or
  // runs, so a workspace asks no read now (it would queue ahead of it in
  // the worker); its reads are asked again after.
  const holding = () => S.writing || S.hold > 0 || S.chain > 0 || !!loading || page.switching > 0;
  let ignoredN = 0;
  let idleTimer = 0;

  // ignoreOne counts an ignored key or click and says so.
  function ignoreOne() {
    ignoredN++;
    toast(IGNORED + " (" + ignoredN + ")");
    watchIdle();
  }

  // watchIdle clears the count once idle (a command-bar run ends without
  // a render here, so it looks again shortly).
  function watchIdle() {
    if (idleTimer) return;
    idleTimer = setTimeout(() => {
      idleTimer = 0;
      if (busy()) return watchIdle();
      ignoredN = 0;
      each("idle");
    }, 100);
  }

  // ignoreKey is a workspace's busy rule for a key outside fields and
  // dialogs (app.js asks it before the g prefix): true when the key is the
  // workspace's (mine(ev)) and it is busy, so it is ignored (and its
  // default prevented). gArg: a g prefix is pending, so this key would be
  // its argument.
  function ignoreKey(ev, gArg, mine) {
    if (!busy()) return false;
    if (!gArg && ev.key !== "g" && !mine(ev)) return false; // not the workspace's: its default stays
    ignoreOne();
    return true;
  }

  // guard makes el's clicks follow the busy rule: a click the workspace
  // would act on (handled(target)) is ignored while busy, and so is the
  // press before it (it would focus a list, changing what a verb acts on);
  // a checkbox's click is cancelled, so it does not toggle either.
  function guard(el, handled) {
    el.addEventListener("mousedown", (ev) => {
      if (busy() && handled(ev.target)) ev.preventDefault();
    }, true);
    el.addEventListener("click", (ev) => {
      if (!busy() || !handled(ev.target)) return;
      ev.preventDefault();
      ev.stopPropagation();
      ignoreOne();
    }, true);
    el.addEventListener("dblclick", (ev) => {
      if (!busy() || !handled(ev.target)) return;
      ev.preventDefault();
      ev.stopPropagation();
    }, true);
  }

  // lazyRead is one latest-wins read through the worker for the snapshot on
  // screen (a pane's details: Domain's Source and Trace, Flows' Analysis
  // and Source, Projects' project show, the import list, Generate's Trace,
  // Rules' x, S and Output). It is never busy for the write gate, but
  // page.busy counts it (the exit test waits for it). holder[slot] is the
  // read in flight ({key, id, gen}): a read of the same key is not asked
  // again (false) unless again is set; another cancels it. The reply goes
  // in cache (anything with set(key, v)) under key as {gen, data, problems,
  // error, line, exit} unless it was cancelled, the snapshot moved on
  // (stale: ask again for the current one) or, with latestOnly, it is no
  // longer holder[slot] (a newer read, a cancel or a writing hook cleared
  // it). Options:
  //   - stamp: it asks for the stamp of the files it loaded and the entry
  //     carries it (stamp, "" for none); such a result is current by that
  //     stamp, so a snapshot that moved does not make it stale;
  //   - project: a reply for another project than the one open when it
  //     was asked installs nothing (stale);
  //   - exact: the envelope is parsed with each number's source text
  //     (envExact) and the entry carries lossy;
  //   - inproc: it asks for the in-process fields, and the entry's data is
  //     the operation's data with them (core.InProcessJSON).
  // settled(outcome, entry) runs after page.busy counts it off: outcome
  // "installed", "stale", "cancelled" or "dropped". fail is the error text
  // when the reply carries no envelope. true: the read was sent.
  function lazyRead({ holder, slot, cache, key, argv, fail = "failed", latestOnly = false, again = false, stamp = false, project = false, exact = false, inproc = false, settled = () => {} }) {
    if (!again && holder[slot] && holder[slot].key === key) return false;
    if (holder[slot]) bridge.send("cancel", { target: holder[slot].id });
    const gen = S.gen;
    const proj = page.project;
    const req = { argv: ["--json", ...argv], files: {} };
    if (stamp) req.stamp = true;
    if (inproc) req.inproc = true;
    const { id, done } = bridge.start("run", req);
    holder[slot] = { key, id, gen };
    page.busy++;
    let outcome = "dropped";
    let got = null;
    done.then((res) => {
      const latest = !!holder[slot] && holder[slot].id === id;
      if (latest) holder[slot] = null;
      if (latestOnly && !latest) return;
      if (project && page.project !== proj) {
        outcome = "stale";
        return;
      }
      let { env, lossy } = exact ? envExact(res) : { env: envOf(res), lossy: null };
      if (cancelled(env)) {
        outcome = "cancelled";
        return;
      }
      if (!stamp && gen !== S.gen) {
        outcome = "stale";
        return;
      }
      let data = env && env.ok ? env.data : null;
      if (data && inproc && typeof res.inproc === "string") {
        // The in-process data, parsed as the envelope was (exact: each
        // number's source text); else the envelope's data stays.
        const x = exact ? envExact({ stdout: res.inproc }) : { env: (() => { try { return JSON.parse(res.inproc); } catch { return null; } })(), lossy: null };
        if (x.env) {
          data = x.env;
          if (exact) lossy = x.lossy;
        }
      }
      got = { gen, data, problems: (env && env.problems) || [], error: env ? "" : res.error || res.stderr || fail, line: String(res.line || ""), exit: res.exit };
      if (stamp) got.stamp = (typeof res.stamp === "string" && res.stamp) || "";
      if (exact) got.lossy = lossy;
      cache.set(key, got);
      outcome = "installed";
    }).finally(() => {
      page.busy--;
      settled(outcome, got);
    });
    return true;
  }

  // imports is the open project's import list, one read per snapshot for
  // every reader (Projects' Imports tab, Domain's imported terms;
  // docs/playground.md, Imports): have is the last list installed for the
  // open project ({gen, project, data, problems, error}: an older
  // snapshot's while the current one is read), want() asks for the
  // current snapshot's (a lazyRead: latest wins, a write's writing hook and
  // a reset cancel it, a reply installs only for the project and snapshot
  // it was asked for), and every view renders when it settles. A failed
  // read installs its error for its snapshot, so it is asked again only
  // for a new snapshot.
  const IL = { have: null, read: null, reads: 0 };
  const importsCache = { set: (_, v) => { IL.have = { ...v, project: page.project }; } };
  const imports = {
    get have() { return IL.have && IL.have.project === page.project ? IL.have : null; },
    get read() { return IL.read; },
    get reads() { return IL.reads; },
    want() {
      if (!S.snap || !page.project) return false;
      const have = imports.have;
      if (have && have.gen === S.gen) return false;
      const sent = lazyRead({ holder: IL, slot: "read", cache: importsCache, key: page.project + "\u0000" + S.gen, argv: ["import", "list"], fail: "import list failed", latestOnly: true, project: true, settled: () => renderAll() });
      if (sent) IL.reads++;
      return sent;
    },
    cancel() {
      if (IL.read) bridge.send("cancel", { target: IL.read.id });
      IL.read = null;
    },
  };
  views.push({ writing: () => imports.cancel(), reset: () => { imports.cancel(); IL.have = null; } });

  // reset forgets everything about the project: another one opened, or
  // none. The undo stack is the project's.
  function reset() {
    S.gen++; // a load started before is of what was open then (loadOnce): p, q, then p again too
    stampPending = false; // a stamp reply in flight is dropped by gen (checkDisk)
    stack.clear();
    S.snap = null;
    S.lastFailed = [];
    ignoredN = 0;
    each("reset");
  }

  return {
    S,
    stack,
    doc,
    reload,
    get loading() { return !!loading; },
    checkDisk,
    blocked,
    write,
    chain,
    lazyRead,
    imports,
    undoRedo,
    busy,
    holding,
    ignoreOne,
    ignoreKey,
    guard,
    get ignored() { return ignoredN; },
    reset,
    toast,
    shared,
    has,
    objectOf,
    findObject,
    get missed() { return missed; },
    renderAll,
    chromeAll,
    // view registers a workspace's hooks; activate says which is on screen.
    view(v) { views.push(v); return v; },
    activate(v) { active = v; },
  };
}
