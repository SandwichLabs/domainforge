// The Domain workspace (W2): the TUI's Domain workspace in HTML
// (internal/tui/domain.go and friends). CLAUDE.md (Browser playground,
// Domain workspace) has the rules; in short:
//
//   - The snapshot is three runs through the worker, sent together so they
//     queue back to back: export, validate and term list --usage. Never a
//     show op per element: object show (--source) and gen locate load
//     lazily for the selection, one at a time (a newer one cancels the
//     older), and only for the tab that shows them.
//   - Every edit is one core op, sent as argv (never a line built here)
//     with --json and inproc, so the reply carries the files' bytes for
//     undo. The "Last:" line shows the command as the CLI prints it.
//   - While a write is in flight, and until the snapshot after it lands,
//     write actions are refused ("busy"); reads and navigation go on.
//   - Selections are anchored by identity (URI fragment, then name); an
//     action captures its target's identity when invoked and re-resolves
//     it when it fires, refusing if the element is gone.
import { h, oneLine, clean, cell, $ } from "./dom.js";
import { openForm, confirm, panel, anyOpen, problemText } from "./forms.js";
import { Stack, entryOf, restoreDoc, line as undoLine, sha256 } from "./undo.js";

const LISTS = ["contexts", "objects", "terms", "reqs"];
const TITLES = { contexts: "Contexts", objects: "Objects", terms: "Language", reqs: "Requirements" };
const KIND_OF = { contexts: "context", objects: "object", terms: "term", reqs: "req" };
const TABS = {
  context: ["Overview", "Context map"],
  object: ["Overview", "Fields", "Relations", "Lifecycle", "Trace", "Source"],
  term: ["Definition", "Usage"],
  req: ["Body", "Links"],
};
const KINDS = ["aggregate", "entity", "value_object", "event", "service"];
const KIND_GLYPH = { aggregate: ["◆", "AR"], entity: ["●", "E"], value_object: ["○", "VO"], event: ["↯", "EV"], service: ["⚙", "SVC"] };
const KIND_LABEL = { aggregate: "Aggregate root", entity: "Entity", value_object: "Value object", event: "Domain event", service: "Domain service" };
const STATUSES = ["draft", "accepted", "done", "dropped"];
const STATUS_GLYPH = { done: "✓", accepted: "~", draft: "·", dropped: "−" };
const PRIMITIVES = ["string", "text", "integer", "number", "decimal", "boolean", "date", "datetime", "duration", "uuid", "uri", "email"];
const CARDS = ["1", "0..1", "1..*", "0..*"];
const WIN = 100; // list rows rendered at once

// frag is the identity part of a meta URI (after #), or "".
function frag(meta) {
  const u = meta && meta.uri;
  if (typeof u !== "string") return "";
  const i = u.indexOf("#");
  return i < 0 ? "" : u.slice(i + 1);
}
function uriFrag(u) {
  if (typeof u !== "string") return "";
  const i = u.indexOf("#");
  return i < 0 ? "" : u.slice(i + 1);
}

// cmd mirrors cliform's builder: path, positionals, then flags; a
// positional that looks like a flag goes after "--".
function cmd(path, args, flags = []) {
  const out = [...path];
  const f = [];
  for (const x of flags) {
    if (x.length === 1) f.push(x[0]);
    else f.push(x[0], String(x[1]));
  }
  if (args.some((a) => a.startsWith("-"))) return [...out, ...f, "--", ...args];
  return [...out, ...args, ...f];
}

function plural(n, word) {
  return n + " " + word + (n === 1 ? "" : "s");
}

function cardOf(f) {
  const list = (f.type || "").startsWith("list ");
  const req = !!(f.required || f.identity);
  return list ? (req ? "1..*" : "0..*") : req ? "1" : "0..1";
}

function shownType(t) {
  t = t || "";
  if (t.startsWith("ref ")) return "→ " + t.slice(4);
  if (t.startsWith("list ref ")) return "list → " + t.slice(9);
  return t;
}

function rulesOf(f, machines) {
  const out = [];
  if (f.enum && f.enum.length) out.push("enum " + f.enum.length);
  if (f.min !== undefined || f.max !== undefined) out.push((f.min ?? "") + "…" + (f.max ?? ""));
  if (f.min_length !== undefined || f.max_length !== undefined) out.push("len " + (f.min_length ?? "") + "…" + (f.max_length ?? ""));
  if (f.pattern) out.push("pattern");
  if (f.format) out.push(f.format);
  if (machines.some((m) => m.field === f.name)) out.push("→ FSM");
  return out.join(" · ") || "—";
}

export function createDomain(ctx) {
  const { bridge, page } = ctx;
  const stack = new Stack();
  const S = {
    snap: null, // {doc, problems, usage, failed}
    gen: 0, // snapshots loaded
    focus: "contexts", // a list, or "main"
    last: "contexts", // the list the main pane describes
    sel: { contexts: {}, objects: {}, terms: {}, reqs: {} }, // {id, name}
    cur: { contexts: 0, objects: 0, terms: 0, reqs: 0 },
    win: { contexts: 0, objects: 0, terms: 0, reqs: 0 },
    filter: { contexts: "", objects: "", terms: "", reqs: "" },
    tab: { context: 0, object: 1, term: 0, req: 0 },
    field: { id: "", name: "" }, // the Fields table's row, anchored
    fieldRow: 0,
    writing: false, // a write, or the snapshot after it, is in flight
    hold: 0, // other reasons writes wait (the lock just came here)
    details: new Map(), // lazy reads: key -> {gen, data | error}
    reading: null, // {key, id}: the lazy read in flight
    toast: "",
    gpending: false,
    lastFailed: [], // the last failed write's problems
  };

  // ---- snapshot -------------------------------------------------------

  let loading = null;
  let again = false;
  let foreign = false;
  let holdOnLoad = false;

  // reload loads the snapshot: one at a time; asks meanwhile make one more
  // after it (however many), and the promise resolves after a load that
  // started after the ask. reason "own" is the reload after this tab's
  // write; anything else may have changed files on the undo stack.
  function reload(reason = "foreign", { hold = false } = {}) {
    if (reason !== "own") foreign = true;
    if (hold && !holdOnLoad) {
      holdOnLoad = true;
      S.hold++;
      chrome();
    }
    if (loading) {
      again = true;
      return loading;
    }
    page.busy++;
    loading = (async () => {
      do {
        again = false;
        await loadOnce();
      } while (again);
    })().finally(() => {
      loading = null;
      page.busy--;
      if (holdOnLoad) {
        holdOnLoad = false;
        S.hold--;
      }
      render();
    });
    return loading;
  }

  async function loadOnce() {
    if (!page.project) {
      S.snap = null;
      ctx.setCounts(0, 0);
      render();
      return;
    }
    page.counts++;
    const wasForeign = foreign;
    foreign = false;
    const runs = [["export", "--json"], ["validate", "--json"], ["term", "list", "--usage", "--json"]]
      .map((argv) => bridge.send("run", { argv, files: {} }));
    const [ex, va, tl] = await Promise.all(runs);
    const env = (r) => {
      try { return JSON.parse(r.stdout); } catch { return null; }
    };
    const e1 = env(ex);
    const e2 = env(va);
    const e3 = env(tl);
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
      usage: new Map(((e3 && e3.data && e3.data.usage) || []).map((u) => [u.term, u])),
    };
    for (const k of ["contexts", "glossary", "requirements"]) S.snap.doc[k] = S.snap.doc[k] || [];
    indexProblems();
    S.gen++;
    S.details.clear();
    restore();
    if (wasForeign && !stack.empty) await checkStack();
    render();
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
      toast(oneLine(path) + " changed outside the Domain workspace: undo history cleared");
    }
  }

  // Problems by element identity (URI fragment): the worst severity.
  let probBy = new Map();
  function indexProblems() {
    probBy = new Map();
    for (const p of S.snap.problems) {
      const f = uriFrag(p.uri);
      if (!f) continue;
      if (p.severity === "error" || !probBy.has(f)) probBy.set(f, p.severity);
    }
  }
  function worst(frags) {
    let w = "";
    for (const f of frags) {
      const s = probBy.get(f);
      if (s === "error") return "error";
      if (s === "warning") w = "warning";
    }
    return w;
  }

  // ---- lists and selection -------------------------------------------

  const matches = (s, f) => !f || String(s).toLowerCase().includes(f.toLowerCase());
  const doc = () => (S.snap ? S.snap.doc : { contexts: [], glossary: [], requirements: [] });

  function items(p) {
    const d = doc();
    switch (p) {
      case "contexts":
        return d.contexts.filter((c) => matches(c.name, S.filter.contexts));
      case "objects": {
        const c = selected("contexts");
        return c ? (c.objects || []).filter((o) => matches(o.name, S.filter.objects)) : [];
      }
      case "terms":
        return d.glossary.filter((t) => matches(t.name, S.filter.terms));
      case "reqs":
        return d.requirements.filter((q) => matches(q.id + " " + (q.title || ""), S.filter.reqs));
    }
    return [];
  }
  const idOf = (p, x) => (p === "reqs" ? x.id : frag(x.meta));
  const nameOf = (p, x) => (p === "reqs" ? x.id : x.name);

  function selected(p) {
    const xs = items(p);
    return xs[S.cur[p]] || null;
  }

  function find(xs, p, sel) {
    if (sel.id) {
      const i = xs.findIndex((x) => idOf(p, x) === sel.id);
      if (i >= 0) return i;
    }
    if (sel.name) return xs.findIndex((x) => nameOf(p, x) === sel.name);
    return -1;
  }

  // restore puts each cursor back on its element by identity (then name)
  // after a reload; contexts first, since objects are the context's.
  function restore() {
    for (const p of LISTS) {
      const xs = items(p);
      const i = find(xs, p, S.sel[p]);
      if (i >= 0) S.cur[p] = i;
      S.cur[p] = Math.min(Math.max(S.cur[p], 0), Math.max(xs.length - 1, 0));
      const x = xs[S.cur[p]];
      S.sel[p] = x ? { id: idOf(p, x), name: nameOf(p, x) } : {};
    }
    syncField(true);
  }

  // record notes the elements under the cursors (after a move).
  function record() {
    const prevCtx = S.sel.contexts.id + "|" + S.sel.contexts.name;
    for (const p of LISTS) {
      const xs = items(p);
      S.cur[p] = Math.min(Math.max(S.cur[p], 0), Math.max(xs.length - 1, 0));
      const x = xs[S.cur[p]];
      S.sel[p] = x ? { id: idOf(p, x), name: nameOf(p, x) } : {};
      if (p === "contexts" && S.sel.contexts.id + "|" + S.sel.contexts.name !== prevCtx) {
        S.cur.objects = 0;
        S.win.objects = 0;
      }
    }
    syncField(false);
  }

  function selObject() {
    const c = selected("contexts");
    const o = selected("objects");
    return c && o ? { c, o } : null;
  }

  function syncField(byIdentity) {
    const so = selObject();
    const fs = so ? so.o.fields || [] : [];
    if (byIdentity) {
      let i = S.field.id ? fs.findIndex((f) => frag(f.meta) === S.field.id) : -1;
      if (i < 0 && S.field.name) i = fs.findIndex((f) => f.name === S.field.name);
      if (i >= 0) S.fieldRow = i;
    }
    S.fieldRow = Math.min(Math.max(S.fieldRow, 0), Math.max(fs.length - 1, 0));
    const f = fs[S.fieldRow];
    S.field = f ? { id: frag(f.meta), name: f.name } : { id: "", name: "" };
  }

  function selKind() {
    return selected(S.last) ? KIND_OF[S.last] : "";
  }
  function curTab() {
    const k = selKind();
    if (!k) return "";
    const t = Math.min(S.tab[k], TABS[k].length - 1);
    return TABS[k][t];
  }
  const inFields = () => S.focus === "main" && selKind() === "object" && curTab() === "Fields";

  // ---- targets: what an action acts on ---------------------------------

  // target captures the selected element (or the Fields row) by identity.
  function target(kind = "") {
    const k = kind || (inFields() ? "field" : selKind());
    const c = selected("contexts");
    switch (k) {
      case "context":
        return c ? { kind: k, id: frag(c.meta), name: c.name } : null;
      case "object": {
        const so = selObject();
        return so ? { kind: k, id: frag(so.o.meta), name: so.o.name, ctxId: frag(so.c.meta), ctxName: so.c.name } : null;
      }
      case "field": {
        const so = selObject();
        const f = so && (so.o.fields || [])[S.fieldRow];
        return f ? { kind: k, id: frag(f.meta), name: f.name, objId: frag(so.o.meta), objName: so.o.name, ctxId: frag(so.c.meta), ctxName: so.c.name } : null;
      }
      case "term": {
        const t = selected("terms");
        return t ? { kind: k, id: frag(t.meta), name: t.name } : null;
      }
      case "req": {
        const q = selected("reqs");
        return q ? { kind: k, id: q.id, name: q.id } : null;
      }
    }
    return null;
  }

  const same = (x, id, name) => (id ? frag(x.meta) === id : x.name === name);

  // resolve finds a captured target in the current snapshot, by identity;
  // null when it is gone. ref is how the CLI names it now.
  function resolve(t) {
    if (!t) return null;
    const d = doc();
    const findCtx = (id, name) => d.contexts.find((c) => same(c, id, name));
    switch (t.kind) {
      case "context": {
        const c = findCtx(t.id, t.name);
        return c ? { ref: c.name, c } : null;
      }
      case "object":
      case "field": {
        const oid = t.kind === "object" ? t.id : t.objId;
        const oname = t.kind === "object" ? t.name : t.objName;
        for (const c of d.contexts) {
          const o = (c.objects || []).find((x) => same(x, oid, oname) && (oid || c.name === t.ctxName));
          if (!o) continue;
          if (t.kind === "object") return { ref: c.name + "." + o.name, c, o };
          const f = (o.fields || []).find((x) => same(x, t.id, t.name));
          return f ? { ref: c.name + "." + o.name + "." + f.name, c, o, f } : null;
        }
        return null;
      }
      case "term": {
        const x = d.glossary.find((y) => same(y, t.id, t.name));
        return x ? { ref: x.name, t: x } : null;
      }
      case "req": {
        const q = d.requirements.find((y) => y.id === t.id);
        return q ? { ref: q.id, q } : null;
      }
    }
    return null;
  }

  function label(t) {
    if (!t) return "";
    if (t.kind === "object") return "object " + t.ctxName + "." + t.name;
    if (t.kind === "field") return "field " + t.ctxName + "." + t.objName + "." + t.name;
    if (t.kind === "req") return "requirement " + t.name;
    return t.kind + " " + t.name;
  }

  // gone refuses an action whose element left the snapshot.
  function gone(t) {
    toast(oneLine(label(t)) + " is gone (removed or changed since you chose it): nothing was changed");
    render();
    return { error: oneLine(label(t)) + " is gone: nothing was changed" };
  }

  // ---- writes ---------------------------------------------------------

  // blocked says why a write cannot run now ("" when it can).
  function blocked() {
    if (!page.project) return "Open a project first";
    if (page.error) return "The engine failed: reload the page";
    if (!page.writable) return "Read-only: this project is open in another tab";
    if (S.writing || S.hold > 0) return "Busy: a write is in flight";
    if (!S.snap || S.snap.failed) return "The project does not load; fix it from the command bar";
    return "";
  }

  // write runs one operation (argv without --json) and, when it wrote,
  // reloads the snapshot before it returns. opts: label (shown after the
  // line), stdin, noUndo, dryRun (a removal's dry run: no reload, no log).
  async function write(argv, opts = {}) {
    const why = blocked();
    if (why) {
      toast(why);
      return { ok: false, refused: why, problems: [] };
    }
    S.writing = true;
    page.busy++;
    chrome();
    try {
      // --json goes first: after a "--" (a name that looks like a flag) it
      // would be a positional; first, it is also exactly what to strip
      // from the line shown.
      const req = { argv: ["--json", ...argv], inproc: !opts.dryRun && !opts.noUndo, files: {} };
      if (opts.stdin !== undefined) req.stdin = opts.stdin;
      const res = await bridge.send("run", req);
      if (res.ok === false) {
        toast("The engine failed: " + oneLine(res.error));
        return { ok: false, problems: [{ severity: "error", message: res.error || "the engine failed" }] };
      }
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      let env = null;
      try { env = JSON.parse(res.stdout); } catch { /* not an envelope */ }
      const ok = res.exit === 0 && !!env && env.ok === true;
      const problems = (env && env.problems) || (res.stderr ? [{ severity: "error", message: res.stderr.trim() }] : []);
      if (!opts.dryRun) {
        ctx.setLast(shown + (opts.label ? "  " + opts.label : ""));
        ctx.log({ shown, exit: res.exit, summary: ok ? summary(env.data) : problemText(problems) });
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
      return { ok, env, data: env && env.data, problems, exit: res.exit };
    } finally {
      S.writing = false;
      page.busy--;
      render();
    }
  }

  function summary(data) {
    if (!data) return "";
    const what = [data.action, data.element].filter(Boolean).join(" ");
    const also = (data.also || []).length ? " (also " + data.also.length + ")" : "";
    return what + also;
  }

  // edit runs a form's write: closes on success and puts the cursor on
  // what the write names (select), or keeps the form with its problems.
  async function edit(argv, select, opts = {}) {
    const r = await write(argv, opts);
    if (r.refused) return { error: r.refused };
    if (!r.ok) return { problems: r.problems };
    if (select) select(r.data);
    toast("✓ " + oneLine(summary(r.data)));
    render();
    return true;
  }

  // ---- undo -----------------------------------------------------------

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
    render();
  }

  // ---- lazy reads -----------------------------------------------------

  // detail returns a cached lazy read for this snapshot, or starts it (a
  // newer read cancels the one in flight) and returns null.
  function detail(argv) {
    const key = argv.join("\u0000");
    const have = S.details.get(key);
    if (have && have.gen === S.gen) return have;
    if (S.reading && S.reading.key === key) return null;
    if (S.reading) bridge.send("cancel", { target: S.reading.id });
    const gen = S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", ...argv], files: {} });
    S.reading = { key, id };
    page.busy++;
    done.then((res) => {
      if (S.reading && S.reading.id === id) S.reading = null;
      let env = null;
      try { env = JSON.parse(res.stdout); } catch { /* engine failure */ }
      if (env && env.problems && env.problems.some((p) => p.code === "run.cancelled")) return;
      if (gen !== S.gen) {
        renderMain(); // the snapshot moved on: ask again for the current one
        return;
      }
      S.details.set(key, { gen, data: env && env.ok ? env.data : null, problems: (env && env.problems) || [], error: env ? "" : res.error || res.stderr || "failed" });
      renderMain();
    }).finally(() => { page.busy--; });
    return null;
  }

  // ---- rendering ------------------------------------------------------

  function toast(text) {
    S.toast = text;
    const el = $("d-toast");
    if (el) el.textContent = text;
    ctx.say(text);
  }

  function render() {
    if (!$("ws-domain")) return;
    for (const p of LISTS) renderList(p);
    renderMain();
    chrome();
  }

  // chrome updates what depends on busy and lock: the toolbar and footer.
  function chrome() {
    const why = blocked();
    const bar = $("d-toolbar");
    if (!bar) return;
    bar.replaceChildren();
    for (const a of toolbarActions()) {
      const b = h("button", { type: "button", class: "btn small", "data-action": a.id, title: a.cli ? a.cli() : a.title() }, a.title(), " ", h("span", { class: "key" }, a.key));
      const off = (a.write && why) || (a.enabled && a.enabled());
      if (off) {
        b.disabled = true;
        b.title = typeof off === "string" ? off : why;
      }
      b.onclick = () => a.run();
      bar.append(b);
    }
    $("d-busy").hidden = !(S.writing || S.hold > 0);
    $("d-toast").textContent = S.toast;
  }

  function renderList(p) {
    const ul = $("l-" + p);
    const xs = items(p);
    const n = xs.length;
    const cur = S.cur[p];
    if (cur < S.win[p]) S.win[p] = cur;
    if (cur >= S.win[p] + WIN) S.win[p] = cur - WIN + 1;
    S.win[p] = Math.max(0, Math.min(S.win[p], Math.max(n - WIN, 0)));
    const start = S.win[p];
    const end = Math.min(n, start + WIN);
    const head = $("n-" + p);
    const total = p === "objects" ? (selected("contexts")?.objects || []).length : p === "contexts" ? doc().contexts.length : p === "terms" ? doc().glossary.length : doc().requirements.length;
    head.textContent = S.filter[p] ? n + " of " + total : String(total) + (p === "terms" ? " terms" : "");
    if (p === "objects") {
      const c = selected("contexts");
      $("h-objects").textContent = "2 · Objects" + (c ? " · " + oneLine(c.name, 40) : "");
    }
    $("s-" + p).classList.toggle("on", S.focus === p);
    const rows = [];
    for (let i = start; i < end; i++) rows.push(row(p, xs[i], i, i === cur && S.sel[p].name !== undefined));
    if (n === 0) rows.push(h("li", { class: "empty", role: "presentation" }, emptyText(p)));
    ul.replaceChildren(...rows);
    ul.setAttribute("aria-activedescendant", n ? "o-" + p + "-" + cur : "");
    if (S.focus === p && n) ul.querySelector("#o-" + p + "-" + cur)?.scrollIntoView({ block: "nearest" });
    const up = $("u-" + p);
    const down = $("m-" + p);
    up.hidden = start === 0;
    up.textContent = "↑ " + start + " earlier";
    down.hidden = end >= n;
    down.textContent = "↓ " + (n - end) + " more";
    const fl = $("f-" + p);
    if (document.activeElement !== fl) fl.value = S.filter[p];
    fl.hidden = !S.filter[p] && document.activeElement !== fl;
  }

  function emptyText(p) {
    if (!page.project) return "No project open";
    if (S.snap && S.snap.failed) return "The project does not load";
    if (S.filter[p]) return "Nothing matches “" + oneLine(S.filter[p], 40) + "”";
    if (p === "objects" && !selected("contexts")) return "Add a context first (1, then n)";
    return "None yet: n adds one";
  }

  function row(p, x, i, on) {
    const li = h("li", { role: "option", id: "o-" + p + "-" + i, "aria-selected": on ? "true" : "false", class: on ? "row on" : "row", "data-index": i, "data-name": nameOf(p, x) });
    switch (p) {
      case "contexts":
        li.append(cell(x.name, "grow strong"), h("span", { class: "dim" }, String((x.objects || []).length)));
        break;
      case "objects": {
        const [g, code] = KIND_GLYPH[x.kind] || ["?", oneLine(x.kind || "?", 4)];
        const sev = worst([frag(x.meta), ...(x.fields || []).map((f) => frag(f.meta))]);
        li.append(h("span", { class: "glyph", "aria-hidden": "true" }, g), cell(x.name, "grow strong"),
          sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", title: sev }, sev === "error" ? "✖" : "⚠") : null,
          x.schema ? h("span", { class: "map", title: "mapped to " + oneLine(x.schema) }, "⇄") : null,
          h("span", { class: "dim code" }, code));
        li.setAttribute("aria-label", oneLine(x.name) + ", " + (KIND_LABEL[x.kind] || oneLine(x.kind || "")) + (x.schema ? ", mapped to " + oneLine(x.schema) : "") + (sev ? ", has " + sev + "s" : ""));
        break;
      }
      case "terms": {
        const u = S.snap.usage.get(x.name);
        const bad = u && (u.forbidden_uses || []).length;
        li.append(cell(x.name, "grow"));
        if (bad) {
          li.classList.add("flag");
          li.append(h("span", { class: "strong" }, "⚠ forbidden synonym ×" + bad));
        } else {
          li.append(h("span", { class: "dim" }, u ? "used " + (u.used_by || []).length + "×" : ""));
        }
        break;
      }
      case "reqs": {
        const st = x.status || "draft";
        li.append(h("span", { class: "dim" }, oneLine(x.id)), cell(x.title || "", "grow"),
          h("span", { class: "status " + st, title: st }, STATUS_GLYPH[st] || "?"));
        li.setAttribute("aria-label", oneLine(x.id) + " " + oneLine(x.title || "") + ", " + oneLine(st));
        break;
      }
    }
    li.onclick = () => {
      S.cur[p] = i;
      S.last = p;
      S.focus = p;
      record();
      render();
      $("l-" + p).focus();
    };
    return li;
  }

  function renderMain() {
    const body = $("d-body");
    const title = $("d-title");
    const chips = $("d-chips");
    const tabs = $("d-tabs");
    if (!body) return;
    $("d-main").classList.toggle("on", S.focus === "main");
    chips.replaceChildren();
    tabs.replaceChildren();
    if (!page.project) {
      title.textContent = "No project open";
      body.replaceChildren(h("p", { class: "muted" }, "Open or create a project with the project button above; the Domain workspace shows its contexts, objects, language and requirements."));
      return;
    }
    if (!S.snap) {
      title.textContent = "Loading…";
      body.replaceChildren();
      return;
    }
    if (S.snap.failed) {
      title.textContent = "The project does not load";
      body.replaceChildren(h("p", {}, "Fix these with the command bar (or the CLI), then the workspace reloads:"), problemList(S.snap.failed));
      return;
    }
    const k = selKind();
    if (!k) {
      title.textContent = page.project;
      body.replaceChildren(h("p", { class: "muted" }, "Select a context, object, term or requirement (1–4, j/k), or press n to add one."));
      return;
    }
    const x = selected(S.last);
    title.textContent = oneLine(k === "req" ? x.id + " " + (x.title || "") : x.name, 120);
    title.title = clean(k === "req" ? x.id : x.name).slice(0, 2000);
    if (k === "object") {
      chips.append(h("span", { class: "chip kind" }, (KIND_GLYPH[x.kind] || ["?"])[0] + " " + (KIND_LABEL[x.kind] || oneLine(x.kind || "no kind"))));
      chips.append(x.schema ? h("span", { class: "chip mapped" }, "⇄ " + oneLine(x.schema, 60)) : h("span", { class: "chip unmapped" }, "not mapped: s finds a type"));
    } else if (k === "req") {
      chips.append(h("span", { class: "chip kind" }, (STATUS_GLYPH[x.status || "draft"] || "") + " " + oneLine(x.status || "draft")));
    } else {
      chips.append(h("span", { class: "chip kind" }, k === "context" ? "Bounded context" : "Glossary term"));
    }
    const names = TABS[k];
    const t = Math.min(S.tab[k], names.length - 1);
    names.forEach((name, i) => {
      const b = h("button", { type: "button", role: "tab", id: "t-" + i, "aria-selected": i === t ? "true" : "false", "aria-controls": "d-body", tabindex: i === t ? "0" : "-1", class: i === t ? "on" : "" }, name);
      b.onclick = () => { S.tab[k] = i; render(); };
      tabs.append(b);
    });
    body.setAttribute("aria-labelledby", "t-" + t);
    body.replaceChildren(...[].concat(tabBody(k, names[t], x)));
  }

  function para(label, text) {
    return h("div", { class: "kv" }, h("span", { class: "k" }, label), h("span", { class: "v pre" }, text ? clean(text) : "—"));
  }

  function problemsFor(frags) {
    const set = new Set(frags.filter(Boolean));
    return S.snap.problems.filter((p) => set.has(uriFrag(p.uri)));
  }

  function problemList(ps, jump = false) {
    if (!ps.length) return h("p", { class: "muted" }, "No problems.");
    const ul = h("ul", { class: "problems" });
    for (const p of ps.slice(0, 200)) {
      const li = h("li", { class: p.severity });
      const glyph = p.severity === "error" ? "✖" : p.severity === "warning" ? "⚠" : "ℹ";
      const text = [h("span", { class: "sev", "aria-label": p.severity }, glyph), " ", cell(p.message, "", 400), p.location ? h("span", { class: "dim" }, "  " + oneLine(p.location, 120)) : null];
      if (jump) {
        const b = h("button", { type: "button", class: "plainrow" }, text);
        b.onclick = () => jump(p);
        li.append(b);
      } else li.append(...text);
      ul.append(li);
    }
    if (ps.length > 200) ul.append(h("li", { class: "dim" }, "and " + (ps.length - 200) + " more"));
    return ul;
  }

  function tabBody(k, tab, x) {
    const d = doc();
    if (k === "context") {
      if (tab === "Overview") {
        const byKind = {};
        for (const o of x.objects || []) byKind[o.kind] = (byKind[o.kind] || 0) + 1;
        return [para("Description", x.description),
          para("Objects", Object.entries(byKind).map(([kk, n]) => n + " " + (KIND_LABEL[kk] || kk).toLowerCase()).join(", ") || "none"),
          para("Flows", String((x.flows || []).length)),
          h("h3", {}, "Problems"), problemList(problemsFor([frag(x.meta)]))];
      }
      const rels = x.relations || [];
      if (!rels.length) return h("p", { class: "muted" }, "No relations to other contexts (domainforge context relate).");
      return h("table", { class: "grid" }, h("thead", {}, h("tr", {}, ["To", "Kind", "Role", "Note"].map((s) => h("th", {}, s)))),
        h("tbody", {}, rels.map((r) => h("tr", {}, h("td", {}, cell(r.to)), h("td", {}, cell(r.kind || "")), h("td", {}, cell(r.role || "")), h("td", {}, cell(r.note || ""))))));
    }
    if (k === "term") {
      const u = S.snap.usage.get(x.name) || { used_by: [], forbidden_uses: [] };
      if (tab === "Definition") {
        return [para("Definition", x.definition), para("Synonyms", (x.synonyms || []).join(", ")), para("Forbidden", (x.forbidden || []).join(", ")),
          (u.forbidden_uses || []).length ? h("p", { class: "flag strong" }, "⚠ A forbidden synonym is in use: see Usage.") : null];
      }
      return [h("h3", {}, "Used by"), list(u.used_by || [], "Not used by any object or field."),
        h("h3", {}, "Forbidden synonyms in use"), list((u.forbidden_uses || []).map((f) => typeof f === "string" ? f : JSON.stringify(f)), "None.")];
    }
    if (k === "req") {
      if (tab === "Body") return [para("Title", x.title), para("Status", x.status || "draft"), para("Body", x.body), h("h3", {}, "Acceptance criteria"), list(x.acceptance || [], "None.")];
      const linked = [];
      for (const c of d.contexts) for (const o of c.objects || []) if ((o.requirements || []).includes(x.id)) linked.push(c.name + "." + o.name);
      return [h("h3", {}, "Objects that realise it"), list(linked, "No object links it (L on an object links it).")];
    }
    const so = selObject();
    const ref = so.c.name + "." + so.o.name;
    switch (tab) {
      case "Overview":
        return [para("Description", x.description), para("Kind", KIND_LABEL[x.kind] || x.kind), x.aggregate ? para("Aggregate", x.aggregate) : null,
          para("schema.org", x.schema || "not mapped"),
          para("Requirements", (x.requirements || []).map((id) => {
            const q = d.requirements.find((y) => y.id === id);
            return id + (q ? " " + (q.title || "") : " (missing)");
          }).join("\n")),
          para("Contents", plural((x.fields || []).length, "field") + ", " + plural((x.machines || []).length, "machine") + ", " + plural((x.rules || []).length, "rule")),
          h("h3", {}, "Problems"), problemList(problemsFor([frag(x.meta), ...(x.fields || []).map((f) => frag(f.meta))]))];
      case "Fields":
        return fieldsTable(x);
      case "Lifecycle":
        return lifecycle(x);
      case "Relations":
      case "Source": {
        const dd = detail(["object", "show", ref, "--source"]);
        if (!dd) return h("p", { class: "muted" }, "Loading… (domainforge object show " + oneLine(ref) + " --source)");
        if (!dd.data) return h("p", { class: "error-text" }, problemText(dd.problems) || dd.error);
        if (tab === "Source") return [h("p", { class: "muted" }, oneLine(dd.data.file)), h("pre", { class: "source" }, clean(dd.data.source))];
        const refs = (rs) => rs.length ? h("ul", { class: "plain" }, rs.map((r) => h("li", {}, cell(r.from + " → " + r.to, "", 200), h("span", { class: "dim" }, "  " + oneLine(r.text, 80))))) : h("p", { class: "muted" }, "None.");
        return [h("h3", {}, "References from it"), refs(dd.data.references || []), h("h3", {}, "Referenced by"), refs(dd.data.referenced_by || [])];
      }
      case "Trace": {
        const dd = detail(["gen", "locate", ref]);
        if (!dd) return h("p", { class: "muted" }, "Loading… (domainforge gen locate " + oneLine(ref) + ")");
        if (!dd.data) return h("p", { class: "error-text" }, problemText(dd.problems) || dd.error);
        const locs = dd.data.locations || [];
        if (!locs.length) return h("p", { class: "muted" }, "It generates no spec lines (is a target enabled?).");
        return h("table", { class: "grid" }, h("thead", {}, h("tr", {}, ["File", "Lines", "From", "Text"].map((s) => h("th", {}, s)))),
          h("tbody", {}, locs.slice(0, 300).map((l) => h("tr", {}, h("td", {}, cell(l.file)), h("td", {}, l.from + "–" + l.to), h("td", {}, cell(l.label, "", 80)), h("td", { class: "mono" }, cell(l.text, "", 120))))));
      }
    }
    return null;
  }

  function list(xs, empty) {
    if (!xs.length) return h("p", { class: "muted" }, empty);
    return h("ul", { class: "plain" }, xs.slice(0, 500).map((s) => h("li", {}, cell(s))));
  }

  function fieldsTable(o) {
    const fs = o.fields || [];
    const machines = o.machines || [];
    const head = h("tr", {}, ["Field", "Type", "Req", "Card", "schema.org", "Rules"].map((s) => h("th", { scope: "col" }, s)));
    const rows = fs.map((f, i) => {
      const on = S.focus === "main" && i === S.fieldRow;
      const sel = i === S.fieldRow;
      const sev = worst([frag(f.meta)]);
      const tr = h("tr", { class: (sel ? "sel" : "") + (on ? " on" : ""), "aria-selected": sel ? "true" : "false", "data-field": f.name },
        h("td", {}, cell(f.name, "strong"), f.identity ? h("span", { class: "dim", title: "identity" }, " ◈") : null, sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t" }, sev === "error" ? " ✖" : " ⚠") : null),
        h("td", {}, cell(shownType(f.type))),
        h("td", { class: "good" }, f.required || f.identity ? "✓" : ""),
        h("td", { class: "dim" }, cardOf(f)),
        h("td", {}, f.custom ? h("span", { class: "strong" }, "custom") : f.schema ? cell(f.schema, "good") : h("span", { class: "dim" }, "—")),
        h("td", { class: "right" }, rulesOf(f, machines)));
      tr.onclick = () => {
        S.fieldRow = i;
        S.focus = "main";
        syncField(false);
        render();
        $("d-body").focus();
      };
      tr.ondblclick = () => editField();
      return tr;
    });
    const table = h("table", { class: "grid fields", "aria-label": "Fields of " + oneLine(o.name) }, h("thead", {}, head), h("tbody", {}, rows));
    const out = [h("div", { class: "scroll" }, table)];
    if (!fs.length) out.push(h("p", { class: "muted" }, "No fields yet."));
    out.push(h("p", { class: "muted small" }, "enter (in the table) or e edits the row · r renames · space toggles Req · J/K move it · d deletes"));
    return out;
  }

  function lifecycle(o) {
    const ms = o.machines || [];
    if (!ms.length) return h("p", { class: "muted" }, "No state machine. (Editing lifecycles arrives with the Flows workspace; domainforge machine add works now.)");
    const out = [];
    for (const m of ms) {
      out.push(h("h3", {}, "Machine " + oneLine(m.name) + (m.field ? " · field " + oneLine(m.field) : "")));
      if (m.description) out.push(h("p", { class: "muted" }, clean(m.description)));
      out.push(h("ul", { class: "states" }, (m.states || []).map((s) => h("li", {}, (s.initial ? "▶ " : "") + oneLine(s.name) + (s.terminal ? " ■" : ""), s.description ? h("span", { class: "dim" }, "  " + oneLine(s.description, 120)) : null))));
      out.push(h("table", { class: "grid" }, h("thead", {}, h("tr", {}, ["From", "To", "On", "Command", "Guard"].map((s) => h("th", {}, s)))),
        h("tbody", {}, (m.transitions || []).map((t) => h("tr", {}, h("td", {}, cell(t.from)), h("td", {}, cell(t.to)), h("td", {}, cell(t.event || "")), h("td", {}, cell(t.command || "")), h("td", { class: "mono" }, cell(t.guard || "")))))));
    }
    out.push(h("p", { class: "muted small" }, "Read-only here in W2: states and transitions are edited in the Flows workspace (later), or with domainforge machine …."));
    return out;
  }

  // ---- forms: one per action, each one core op -------------------------

  function selectAfter(p, name) {
    return () => {
      S.sel[p] = { name };
      S.last = p;
      S.focus = p;
      restore();
      render();
    };
  }

  function newItem() {
    if (inFields()) return newField();
    const p = S.focus === "main" ? S.last : S.focus;
    if (p === "contexts") {
      return openForm({ title: "New context", submitLabel: "Add", fields: [{ name: "name", label: "Name", required: true, hint: "an identifier: Ordering" }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => edit(cmd(["context", "add"], [v.name], v.desc ? [["--description", v.desc]] : []), selectAfter("contexts", v.name)) });
    }
    if (p === "objects") {
      const t = target("context");
      if (!t) return toast("Add a context first: press 1, then n");
      const c = resolve(t).c;
      const aggs = (c.objects || []).filter((o) => o.kind === "aggregate").map((o) => o.name);
      return openForm({ title: "New object in " + oneLine(c.name), submitLabel: "Add",
        fields: [{ name: "name", label: "Name", required: true }, { name: "kind", label: "Kind", type: "select", value: "aggregate", options: KINDS.map((x) => [x, KIND_LABEL[x]]) },
          { name: "agg", label: "Aggregate (entities)", suggest: aggs }, { name: "desc", label: "Description", type: "textarea" }],
        onSubmit: (v) => {
          const r = resolve(t);
          if (!r) return gone(t);
          const flags = [["--kind", v.kind]];
          if (v.agg) flags.push(["--aggregate", v.agg]);
          if (v.desc) flags.push(["--description", v.desc]);
          return edit(cmd(["object", "add"], [r.ref + "." + v.name], flags), () => { selectAfter("objects", v.name)(); });
        } });
    }
    if (p === "terms") {
      return openForm({ title: "New term", submitLabel: "Add", fields: [{ name: "name", label: "Term", required: true }, { name: "def", label: "Definition", type: "textarea" }],
        onSubmit: (v) => edit(cmd(["term", "add"], [v.name], v.def ? [["--definition", v.def]] : []), selectAfter("terms", v.name)) });
    }
    if (p === "reqs") {
      return openForm({ title: "New requirement", submitLabel: "Add",
        fields: [{ name: "title", label: "Title", required: true }, { name: "status", label: "Status", type: "select", value: "draft", options: STATUSES }, { name: "body", label: "Body", type: "textarea", hint: "When …, the system shall …" }],
        onSubmit: (v) => {
          const flags = [["--title", v.title], ["--status", v.status]];
          if (v.body) flags.push(["--body", v.body]);
          return edit(cmd(["req", "add"], [], flags), (data) => selectAfter("reqs", String(data.element || "").replace(/^requirement /, ""))());
        } });
    }
    return null;
  }

  function editItem() {
    if (inFields()) return editField();
    const t = target();
    if (!t) return toast("Select something to edit");
    const r = resolve(t);
    if (t.kind === "context") {
      const was = r.c.description || "";
      return openForm({ title: "Edit context " + oneLine(r.ref), fields: [{ name: "desc", label: "Description", type: "textarea", value: was }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          if (v.desc.trim() === was.trim()) return nothing();
          return edit(cmd(["context", "edit"], [n.ref], [["--description", v.desc]]));
        } });
    }
    if (t.kind === "object") {
      const o = r.o;
      const was = { kind: o.kind || "", agg: o.aggregate || "", desc: o.description || "", schema: o.schema || "" };
      const aggs = (r.c.objects || []).filter((x) => x.kind === "aggregate").map((x) => x.name);
      return openForm({ title: "Edit " + oneLine(r.ref),
        fields: [{ name: "kind", label: "Kind", type: "select", value: was.kind, options: KINDS.map((x) => [x, KIND_LABEL[x]]) },
          { name: "agg", label: "Aggregate (entities)", value: was.agg, suggest: aggs },
          { name: "schema", label: "schema.org type", value: was.schema, hint: "schema:Order; empty clears" },
          { name: "desc", label: "Description", type: "textarea", value: was.desc }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.kind !== was.kind) flags.push(["--kind", v.kind]);
          if (v.agg.trim() !== was.agg.trim()) flags.push(["--aggregate", v.agg]);
          if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema]);
          if (v.desc.trim() !== was.desc.trim()) flags.push(["--description", v.desc]);
          if (!flags.length) return nothing();
          return edit(cmd(["object", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "term") {
      const x = r.t;
      const was = { def: x.definition || "", syn: (x.synonyms || []).join(", "), forb: (x.forbidden || []).join(", ") };
      return openForm({ title: "Edit term " + oneLine(r.ref),
        fields: [{ name: "def", label: "Definition", type: "textarea", value: was.def }, { name: "syn", label: "Synonyms", value: was.syn, hint: "comma-separated" }, { name: "forb", label: "Forbidden", value: was.forb, hint: "comma-separated: words not to use for it" }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.def.trim() !== was.def.trim()) flags.push(["--definition", v.def]);
          if (v.syn !== was.syn) for (const s of splitList(v.syn)) flags.push(["--synonym", s]);
          if (v.forb !== was.forb) for (const s of splitList(v.forb)) flags.push(["--forbidden", s]);
          if (!flags.length) return nothing();
          return edit(cmd(["term", "edit"], [n.ref], flags));
        } });
    }
    if (t.kind === "req") {
      const q = r.q;
      const was = { title: q.title || "", status: q.status || "draft", body: q.body || "" };
      return openForm({ title: "Edit " + oneLine(q.id),
        fields: [{ name: "title", label: "Title", value: was.title }, { name: "status", label: "Status", type: "select", value: was.status, options: STATUSES }, { name: "body", label: "Body", type: "textarea", value: was.body }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          const flags = [];
          if (v.title.trim() !== was.title.trim()) flags.push(["--title", v.title]);
          if (v.status !== was.status) flags.push(["--status", v.status]);
          if (v.body.trim() !== was.body.trim()) flags.push(["--body", v.body]);
          if (!flags.length) return nothing();
          return edit(cmd(["req", "edit"], [n.ref], flags));
        } });
    }
    return null;
  }

  function nothing() {
    toast("Nothing changed");
    return true;
  }

  // splitList splits a comma list; an empty one clears (one empty value).
  function splitList(s) {
    const out = s.split(",").map((x) => x.trim()).filter(Boolean);
    return out.length ? out : [""];
  }

  function renameItem() {
    const t = target();
    if (!t) return toast("Select something to rename");
    if (t.kind === "req") return toast("Requirement IDs are fixed; press e to change the title");
    const verb = { context: ["context", "rename"], object: ["object", "rename"], term: ["term", "rename"], field: ["object", "field", "rename"] }[t.kind];
    return openForm({ title: "Rename " + oneLine(label(t)), submitLabel: "Rename", note: "References follow: the rename rewrites them.",
      fields: [{ name: "name", label: "New name", value: t.name, required: true }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        if (v.name === t.name) return nothing();
        return edit(cmd(verb, [n.ref, v.name]), () => {
          if (t.kind === "field") S.field = { id: t.id, name: v.name };
          else S.sel[{ context: "contexts", object: "objects", term: "terms" }[t.kind]].name = v.name;
          restore();
        });
      } });
  }

  async function deleteItem() {
    const t = target();
    if (!t) return toast("Select something to delete");
    const why = blocked();
    if (why) return toast(why);
    const verb = { context: ["context", "rm"], object: ["object", "rm"], term: ["term", "rm"], req: ["req", "rm"], field: ["object", "field", "rm"] }[t.kind];
    const r = resolve(t);
    if (!r) return gone(t);
    const dry = await write(cmd(verb, [r.ref], [["--dry-run"]]), { dryRun: true });
    if (dry.refused) return null;
    if (!dry.ok) return toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(dry.problems)));
    const { lines, list, after } = removalLines(dry.data, dry.problems);
    const yes = await confirm({ title: "Delete " + oneLine(label(t)) + "?", lines, list, after });
    if (!yes) return toast("Kept " + oneLine(label(t)));
    const n = resolve(t);
    if (!n) return gone(t);
    const res = await write(cmd(verb, [n.ref], [["--yes"]]));
    if (res.ok) toast("✓ Deleted " + oneLine(label(t)));
    else if (!res.refused) toast("Can't delete " + oneLine(label(t)) + ": " + oneLine(problemText(res.problems)));
    return null;
  }

  // removalLines is the confirm's text from a removal's dry run, as the
  // TUI says it: what goes with the element (relation removed, counted by
  // kind), what else it changes or breaks (listed with the relation), and
  // the problems it would leave.
  function removalLines(data, problems) {
    const counts = new Map();
    const rest = [];
    (data.also_refs || []).forEach((a, i) => {
      if (a.relation === "removed") counts.set(a.kind, (counts.get(a.kind) || 0) + 1);
      else rest.push(oneLine((data.also || [])[i] || a.label) + " (" + oneLine(a.relation || "changed") + ")");
    });
    const lines = [];
    if (counts.size) lines.push("Removes " + [...counts].map(([k, n]) => plural(n, k)).join(", ") + " with it.");
    if (rest.length) lines.push("Also changes:");
    const list = rest.slice(0, 20);
    if (rest.length > 20) list.push("and " + (rest.length - 20) + " more");
    const after = [];
    if (problems.length) {
      after.push(plural(problems.length, "problem") + " it would leave:");
      for (const p of problems.slice(0, 4)) after.push("⚠ " + oneLine(p.message, 200));
      if (problems.length > 4) after.push("… and " + (problems.length - 4) + " more");
    }
    if (!rest.length && !problems.length) lines.push("Nothing else refers to it.");
    return { lines, list, after };
  }

  // Fields --------------------------------------------------------------

  function typeSuggestions(c) {
    const out = [...PRIMITIVES];
    for (const o of c.objects || []) {
      if (o.kind === "aggregate") out.push("ref " + o.name);
      else if (o.kind === "value_object" || o.kind === "entity") out.push(o.name);
    }
    for (const x of doc().contexts) {
      if (x === c) continue;
      for (const o of x.objects || []) if (o.kind === "aggregate") out.push("ref " + x.name + "." + o.name);
    }
    return out;
  }

  function newField() {
    const t = target("object");
    if (!t) return toast("Select an object to add a field");
    const r = resolve(t);
    return openForm({ title: "New field of " + oneLine(r.ref), submitLabel: "Add",
      fields: [{ name: "name", label: "Field", required: true }, { name: "type", label: "Type", required: true, suggest: typeSuggestions(r.c), hint: "a primitive, an object's name (embeds it), ref X or list T" },
        { name: "req", label: "Required", type: "checkbox" }, { name: "desc", label: "Description" }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const flags = [];
        if (v.req) flags.push(["--required"]);
        if (v.desc) flags.push(["--description", v.desc]);
        return edit(cmd(["object", "field", "add"], [n.ref, v.name, v.type], flags), () => { S.field = { id: "", name: v.name }; S.focus = "main"; restore(); });
      } });
  }

  const num = (x) => (x === undefined || x === null ? "" : String(x));

  function editField() {
    const t = target("field");
    if (!t) return newField();
    const r = resolve(t);
    const f = r.f;
    const base = (f.type || "").replace(/^list /, "");
    const was = {
      type: base, card: cardOf(f), identity: !!f.identity, desc: f.description || "", schema: f.schema || "", custom: !!f.custom,
      enum: (f.enum || []).join(","), min: num(f.min), max: num(f.max), minlen: num(f.min_length), maxlen: num(f.max_length), pattern: f.pattern || "", format: f.format || "",
    };
    return openForm({ title: "Edit " + oneLine(r.ref), cls: "wide",
      fields: [
        { name: "type", label: "Type", value: was.type, suggest: typeSuggestions(r.c), hint: "a primitive, an object's name, ref X; the cardinality says whether it is a list" },
        { name: "card", label: "Cardinality", type: "select", value: was.card, options: [["1", "1 (required)"], ["0..1", "0..1 (optional)"], ["1..*", "1..* (a list, required)"], ["0..*", "0..* (a list, optional)"]] },
        { name: "identity", label: "Identity", type: "checkbox", value: was.identity },
        { name: "schema", label: "schema.org property", value: was.schema, hint: "schema:orderDate; empty clears" },
        { name: "custom", label: "Custom: deliberately unmapped", type: "checkbox", value: was.custom },
        { name: "enum", label: "Enum", value: was.enum, hint: "allowed values, comma-separated; empty clears" },
        { name: "min", label: "Min", value: was.min }, { name: "max", label: "Max", value: was.max },
        { name: "minlen", label: "Min length", value: was.minlen }, { name: "maxlen", label: "Max length", value: was.maxlen },
        { name: "pattern", label: "Pattern", value: was.pattern, hint: "RE2" }, { name: "format", label: "Format", value: was.format, hint: "email, uri, date-time, uuid…" },
        { name: "desc", label: "Description", type: "textarea", value: was.desc },
      ],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const flags = [];
        const list = v.card.endsWith("*");
        const type = (list ? "list " : "") + v.type.trim();
        if (v.type.trim() !== was.type || list !== was.card.endsWith("*")) flags.push(["--type", type]);
        const req = v.card.startsWith("1");
        if (req !== was.card.startsWith("1")) flags.push([req ? "--required" : "--required=false"]);
        if (v.identity !== was.identity) flags.push([v.identity ? "--identity" : "--identity=false"]);
        if (v.custom !== was.custom) flags.push([v.custom ? "--custom" : "--custom=false"]);
        if (v.schema.trim() !== was.schema) flags.push(["--schema", v.schema.trim()]);
        if (v.enum.replace(/\s/g, "") !== was.enum.replace(/\s/g, "")) flags.push(["--enum", v.enum.split(",").map((s) => s.trim()).filter(Boolean).join(",")]);
        for (const [k, fl] of [["min", "--min"], ["max", "--max"], ["minlen", "--min-length"], ["maxlen", "--max-length"], ["pattern", "--pattern"], ["format", "--format"]]) {
          if (v[k].trim() !== was[k]) flags.push([fl, v[k].trim()]);
        }
        if (v.desc.trim() !== was.desc.trim()) flags.push(["--description", v.desc]);
        if (!flags.length) return nothing();
        return edit(cmd(["object", "field", "edit"], [n.ref], flags));
      } });
  }

  async function toggleRequired() {
    const t = target("field");
    if (!t) return null;
    const r = resolve(t);
    const on = !r.f.required;
    const res = await write(cmd(["object", "field", "edit"], [r.ref], [[on ? "--required" : "--required=false"]]));
    if (res.ok) toast("✓ " + oneLine(r.ref) + (on ? " is required" : " is optional"));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  async function moveField(d) {
    const t = target("field");
    if (!t) return null;
    const why = blocked();
    if (why) return toast(why);
    const r = resolve(t);
    const fs = r.o.fields || [];
    const i = fs.indexOf(r.f);
    const j = i + d;
    if (j < 0 || j >= fs.length) return toast(d < 0 ? "It is the first field" : "It is the last field");
    const res = await write(cmd(["object", "field", "mv"], [r.ref], [[d < 0 ? "--before" : "--after", fs[j].name]]));
    if (res.ok) toast("✓ Moved " + oneLine(r.ref));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  // Object verbs ---------------------------------------------------------

  function moveObject() {
    const t = target("object");
    if (S.last !== "objects" || !t) return toast("Select an object to move it");
    const others = doc().contexts.filter((c) => c.name !== t.ctxName).map((c) => c.name);
    if (!others.length) return toast("There is no other context to move it to");
    return openForm({ title: "Move " + oneLine(label(t)), submitLabel: "Move", note: "References follow: the move rewrites them.",
      fields: [{ name: "to", label: "To context", type: "select", value: others[0], options: others }],
      onSubmit: (v) => {
        const n = resolve(t);
        if (!n) return gone(t);
        return edit(cmd(["object", "mv"], [n.ref, v.to]), () => { S.sel.contexts = { name: v.to }; S.sel.objects = { id: t.id, name: t.name }; restore(); });
      } });
  }

  function linkReq() {
    const k = selKind();
    if (k === "object") {
      const t = target("object");
      const r = resolve(t);
      const reqs = doc().requirements.filter((q) => !(r.o.requirements || []).includes(q.id));
      if (!reqs.length) return toast("No requirement left to link; add one in 4 with n");
      return openForm({ title: "Link " + oneLine(r.ref) + " to a requirement", submitLabel: "Link",
        fields: [{ name: "id", label: "Requirement", type: "select", value: reqs[0].id, options: reqs.map((q) => [q.id, q.id + " " + oneLine(q.title || "", 60)]) }],
        onSubmit: (v) => {
          const n = resolve(t);
          if (!n) return gone(t);
          return edit(cmd(["req", "link"], [v.id, n.ref]));
        } });
    }
    if (k === "req") {
      const t = target("req");
      const objs = [];
      for (const c of doc().contexts) for (const o of c.objects || []) if (!(o.requirements || []).includes(t.id)) objs.push(c.name + "." + o.name);
      if (!objs.length) return toast("Every object already links " + t.id);
      return openForm({ title: "Link " + oneLine(t.id) + " to an object", submitLabel: "Link",
        fields: [{ name: "obj", label: "Object", type: "select", value: objs[0], options: objs }],
        onSubmit: (v) => (resolve(t) ? edit(cmd(["req", "link"], [t.id, v.obj])) : gone(t)) });
    }
    return toast("Select an object or a requirement to link them");
  }

  // findSchema: the Schema workspace arrives in W3. Until then s puts a
  // schema search for the object into the command bar (not run).
  function findSchema() {
    const t = target("object");
    if (selKind() !== "object" || !t) return toast("Select an object to find its schema.org type");
    ctx.prefill(cmd(["schema", "search"], ["type:" + t.name], [["--for", t.ctxName + "." + t.name]]));
    toast("The Schema workspace arrives later: the search is in the command bar; enter runs it");
    return null;
  }

  // ---- problems, help, palette ------------------------------------------

  // locate finds a problem's element: by its URI's identity, else by the
  // element its location names in parentheses (Order.total).
  function locate(p) {
    const f = uriFrag(p.uri);
    let elem = "";
    const m = /\(([^()]*)\)$/.exec(p.location || "");
    if (m) elem = m[1];
    if (String(p.uri || "").includes("/requirements/")) elem = p.uri.slice(p.uri.lastIndexOf("/") + 1);
    const d = doc();
    for (const q of d.requirements) if (elem === q.id) return { p: "reqs", sel: { id: q.id, name: q.id } };
    for (const t of d.glossary) if (f && frag(t.meta) === f) return { p: "terms", sel: { id: f, name: t.name } };
    for (const c of d.contexts) {
      if (f && frag(c.meta) === f) return { p: "contexts", sel: { id: f, name: c.name } };
      for (const o of c.objects || []) {
        const at = { p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } };
        if ((f && frag(o.meta) === f) || elem === o.name || elem === c.name + "." + o.name) return at;
        for (const fl of o.fields || []) {
          if ((f && frag(fl.meta) === f) || elem === o.name + "." + fl.name || elem === c.name + "." + o.name + "." + fl.name) {
            return { ...at, field: { id: frag(fl.meta), name: fl.name } };
          }
        }
      }
    }
    return null;
  }

  function jumpTo(at) {
    if (at.ctx) S.sel.contexts = at.ctx;
    S.sel[at.p] = at.sel;
    S.last = at.p;
    S.focus = at.p;
    S.filter[at.p] = "";
    if (at.ctx) S.filter.contexts = "";
    if (at.field) {
      S.field = at.field;
      S.tab.object = TABS.object.indexOf("Fields");
      S.focus = "main";
    }
    restore();
    render();
    (S.focus === "main" ? $("d-body") : $("l-" + S.focus)).focus();
  }

  function openProblems() {
    if (!page.project) return ctx.notice("Open a project to see its problems.");
    const ps = [...S.lastFailed.map((p) => ({ ...p, failed: true })), ...(S.snap ? S.snap.problems : [])];
    panel("Problems (" + ps.length + ")", (dlg, close) => {
      const body = h("div", { class: "fields" });
      body.append(h("p", { class: "muted" }, "From validate" + (S.lastFailed.length ? " and the last failed edit" : "") + ". Choose one to go to its element."));
      body.append(problemList(ps, (p) => {
        const at = locate(p);
        close();
        if (at) jumpTo(at);
        else toast("This problem names no element to go to");
      }));
      const v = h("button", { type: "button", class: "btn", "data-action": "validate" }, "Run validate in the command output");
      v.onclick = () => { close(); ctx.runLine("validate"); };
      body.append(h("div", { class: "actions" }, v));
      dlg.append(body);
    }, "problems-dialog");
    return null;
  }

  const HELP = [
    ["1 2 3 4", "focus Contexts, Objects, Language, Requirements"], ["j k ↑ ↓", "move"], ["< >", "first, last"], ["enter l", "drill into the details"], ["esc h", "back to the list; esc clears a filter"],
    ["[ ]", "previous, next tab"], ["n", "new (in Fields: a field)"], ["e", "edit"], ["r", "rename (references follow)"], ["d", "delete (asks first)"],
    ["m", "move an object to another context"], ["L", "link an object and a requirement"], ["space", "Fields: toggle Req"], ["J K", "Fields: move the field down, up"],
    ["s", "find a schema.org type (into the command bar)"], ["u U", "undo, redo"], ["/", "filter the focused list"], [":", "command palette"], ["!", "problems"], ["g d  g c", "Domain, Command"], ["?", "this help"],
  ];

  function openHelp() {
    panel("Keys: Domain", (dlg) => {
      dlg.append(h("dl", { class: "help" }, HELP.map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])));
    }, "help-dialog");
  }

  // actions are the palette's commands (and the toolbar's buttons): each
  // with its key and its CLI form for the element it acts on now.
  function actions() {
    const t = target();
    const ref = t ? (resolve(t) || {}).ref || "" : "";
    const k = t ? t.kind : "";
    const kindCmd = { context: "context", object: "object", term: "term", req: "req", field: "object field" }[k] || "";
    const listP = S.focus === "main" ? S.last : S.focus;
    const newCli = inFields() ? "domainforge object field add " + oneLine((resolve(target("object")) || {}).ref || "") + " NAME TYPE"
      : { contexts: "domainforge context add NAME", objects: "domainforge object add " + oneLine(S.sel.contexts.name || "CTX") + ".NAME --kind KIND", terms: "domainforge term add NAME", reqs: "domainforge req add --title TITLE" }[listP];
    return [
      { id: "new", key: "n", write: true, title: () => (inFields() ? "+ Field" : "+ New"), cli: () => newCli, run: newItem },
      { id: "edit", key: "e", write: true, title: () => "Edit", cli: () => (k ? "domainforge " + kindCmd + " edit " + oneLine(ref) : ""), enabled: () => (t ? "" : "Select something to edit"), run: editItem },
      { id: "rename", key: "r", write: true, title: () => "Rename", cli: () => (k && k !== "req" ? "domainforge " + kindCmd + " rename " + oneLine(ref) + " NEW" : ""), enabled: () => (!t ? "Select something to rename" : k === "req" ? "Requirement IDs are fixed" : ""), run: renameItem },
      { id: "delete", key: "d", write: true, title: () => "Delete", cli: () => (k ? "domainforge " + kindCmd + " rm " + oneLine(ref) + " --yes" : ""), enabled: () => (t ? "" : "Select something to delete"), run: deleteItem },
      { id: "move", key: "m", write: true, palette: true, title: () => "Move object", cli: () => (k === "object" ? "domainforge object mv " + oneLine(ref) + " CONTEXT" : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: moveObject },
      { id: "link", key: "L", write: true, palette: true, title: () => "Link requirement", cli: () => "domainforge req link REQ-nnn OBJECT", enabled: () => (k === "object" || k === "req" ? "" : "Select an object or a requirement"), run: linkReq },
      { id: "required", key: "space", write: true, palette: true, title: () => "Toggle Req", cli: () => "domainforge object field edit " + oneLine(ref) + " --required", enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: toggleRequired },
      { id: "up", key: "K", write: true, palette: true, title: () => "Move field up", cli: () => "domainforge object field mv " + oneLine(ref) + " --before FIELD", enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(-1) },
      { id: "down", key: "J", write: true, palette: true, title: () => "Move field down", cli: () => "domainforge object field mv " + oneLine(ref) + " --after FIELD", enabled: () => (k === "field" ? "" : "Focus the Fields table"), run: () => moveField(1) },
      { id: "undo", key: "u", write: true, title: () => "Undo", cli: () => (stack.undo.length ? undoLine(stack.undo.at(-1), "undo") : "nothing to undo"), enabled: () => (stack.undo.length ? "" : "Nothing to undo"), run: () => undoRedo(false) },
      { id: "redo", key: "U", write: true, title: () => "Redo", cli: () => (stack.redo.length ? undoLine(stack.redo.at(-1), "redo") : "nothing to redo"), enabled: () => (stack.redo.length ? "" : "Nothing to redo"), run: () => undoRedo(true) },
      { id: "schema", key: "s", palette: true, title: () => "Find schema.org type", cli: () => (k === "object" ? "domainforge schema search 'type:" + oneLine(t.name) + "' --for " + oneLine(ref) : ""), enabled: () => (k === "object" ? "" : "Select an object"), run: findSchema },
      { id: "filter", key: "/", palette: true, title: () => "Filter the list", cli: () => "", run: () => startFilter() },
      { id: "problems", key: "!", palette: true, title: () => "Problems", cli: () => "domainforge validate", run: openProblems },
      { id: "help", key: "?", palette: true, title: () => "Help: keys", cli: () => "", run: openHelp },
      { id: "command", key: "g c", palette: true, title: () => "Command workspace (output)", cli: () => "", run: () => ctx.switchTo("command") },
      { id: "bar", key: "", palette: true, title: () => "Focus the command bar", cli: () => "", run: () => ctx.focusBar() },
    ];
  }

  function toolbarActions() {
    return actions().filter((a) => !a.palette || (inFields() && ["required", "up", "down"].includes(a.id)) || (a.id === "move" && selKind() === "object" && !inFields()));
  }

  // score ranks a palette entry for a query: an exact name, then a prefix,
  // then a substring, then the letters in order (fuzzy); -1 is no match.
  function score(q, text, extra) {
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

  function openPalette() {
    panel("Command palette", (dlg, close) => {
      const input = h("input", { type: "text", id: "palette-q", role: "combobox", "aria-expanded": "true", "aria-controls": "palette-list", "aria-autocomplete": "list", spellcheck: "false", autocomplete: "off", "aria-label": "Search commands and elements" });
      const ul = h("ul", { id: "palette-list", role: "listbox", class: "list palette", "aria-label": "Results" });
      let cur = 0;
      let rows = [];
      const why = blocked();
      const entries = () => {
        const out = [];
        for (const a of actions()) {
          const off = (a.write && why) || (a.enabled && a.enabled());
          out.push({ group: "Commands", text: a.title(), key: a.key, cli: a.cli(), off, run: a.run });
        }
        const d = doc();
        for (const c of d.contexts) {
          out.push({ group: "Contexts", text: c.name, run: () => jumpTo({ p: "contexts", sel: { id: frag(c.meta), name: c.name } }) });
          for (const o of c.objects || []) out.push({ group: "Objects", text: c.name + "." + o.name, run: () => jumpTo({ p: "objects", ctx: { id: frag(c.meta), name: c.name }, sel: { id: frag(o.meta), name: o.name } }) });
        }
        for (const t of d.glossary) out.push({ group: "Terms", text: t.name, run: () => jumpTo({ p: "terms", sel: { id: frag(t.meta), name: t.name } }) });
        for (const q of d.requirements) out.push({ group: "Requirements", text: q.id + " " + (q.title || ""), run: () => jumpTo({ p: "reqs", sel: { id: q.id, name: q.id } }) });
        return out;
      };
      const all = entries();
      const draw = () => {
        const q = input.value.trim();
        rows = all.map((e, i) => ({ e, i, sc: score(q, e.text, e.cli || "") })).filter((x) => x.sc >= 0)
          .sort((a, b) => b.sc - a.sc || a.i - b.i).slice(0, 60).map((x) => x.e);
        cur = Math.min(cur, Math.max(rows.length - 1, 0));
        ul.replaceChildren(...rows.map((e, i) => {
          const li = h("li", { role: "option", id: "pal-" + i, "aria-selected": i === cur ? "true" : "false", "aria-disabled": e.off ? "true" : null, class: "row" + (i === cur ? " on" : "") + (e.off ? " off" : "") },
            h("span", { class: "dim grp" }, e.group), cell(e.text, "grow", 120), e.cli ? cell(e.cli, "dim cli", 80) : null, e.key ? h("span", { class: "key" }, e.key) : null);
          li.onclick = () => choose(i);
          return li;
        }));
        if (!rows.length) ul.append(h("li", { class: "empty" }, "Nothing matches"));
        input.setAttribute("aria-activedescendant", rows.length ? "pal-" + cur : "");
      };
      const choose = (i) => {
        const e = rows[i];
        if (!e) return;
        if (e.off) {
          toast(typeof e.off === "string" ? e.off : why);
          return;
        }
        close();
        e.run();
      };
      input.addEventListener("input", () => { cur = 0; draw(); });
      input.addEventListener("keydown", (ev) => {
        if (ev.key === "ArrowDown") { cur = Math.min(cur + 1, rows.length - 1); draw(); ev.preventDefault(); }
        else if (ev.key === "ArrowUp") { cur = Math.max(cur - 1, 0); draw(); ev.preventDefault(); }
        else if (ev.key === "Enter") { choose(cur); ev.preventDefault(); }
      });
      dlg.append(h("div", { class: "fields" }, h("label", { for: "palette-q", class: "sr-only" }, "Search commands and elements"), input, ul));
      draw();
      setTimeout(() => input.focus(), 0);
    }, "palette-dialog");
  }

  // ---- keys -------------------------------------------------------------

  function startFilter() {
    const p = S.focus === "main" ? S.last : S.focus;
    S.focus = p;
    const fl = $("f-" + p);
    fl.hidden = false;
    fl.focus();
  }

  function move(d) {
    if (S.focus === "main") {
      if (inFields()) {
        const n = (selObject()?.o.fields || []).length;
        S.fieldRow = Math.min(Math.max(S.fieldRow + d, 0), Math.max(n - 1, 0));
        syncField(false);
        render();
      } else {
        $("d-body").scrollBy(0, d > 0 ? 60 : -60);
      }
      return;
    }
    const p = S.focus;
    const n = items(p).length;
    if (!n) return;
    S.cur[p] = Math.min(Math.max(S.cur[p] + d, 0), n - 1);
    S.last = p;
    record();
    render();
  }

  function focusPanel(p) {
    S.focus = p;
    if (p !== "main") {
      if (items(p).length) S.last = p;
      $("l-" + p).focus();
    } else {
      $("d-body").focus();
    }
    record();
    render();
  }

  // key handles a key in the workspace; true when it acted.
  function key(ev) {
    const k = ev.key;
    const write = { n: newItem, e: editItem, r: renameItem, d: deleteItem, m: moveObject, L: linkReq, u: () => undoRedo(false), U: () => undoRedo(true) };
    if (inFields()) {
      Object.assign(write, { " ": toggleRequired, J: () => moveField(1), K: () => moveField(-1), Enter: editField });
    }
    if (write[k]) {
      const why = blocked();
      if (why) {
        toast(why);
        return true;
      }
      write[k]();
      return true;
    }
    switch (k) {
      case "j": case "ArrowDown": move(1); return true;
      case "k": case "ArrowUp": move(-1); return true;
      case "<": case "Home": move(-1e9); return true;
      case ">": case "End": move(1e9); return true;
      case "1": case "2": case "3": case "4": focusPanel(LISTS[Number(k) - 1]); return true;
      case "Enter": case "l": case "ArrowRight":
        if (S.focus !== "main" && selKind()) focusPanel("main");
        return true;
      case "Escape": case "h": case "ArrowLeft":
        if (S.focus === "main") focusPanel(S.last);
        else if (S.filter[S.focus]) { S.filter[S.focus] = ""; restore(); render(); }
        return true;
      case "]": case "[": {
        const kk = selKind();
        if (kk) {
          const n = TABS[kk].length;
          S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (k === "]" ? 1 : n - 1)) % n;
          render();
        }
        return true;
      }
      case "Tab":
        return false;
      case "/": startFilter(); return true;
      case ":": openPalette(); return true;
      case "?": openHelp(); return true;
      case "!": openProblems(); return true;
      case "s": findSchema(); return true;
    }
    return false;
  }

  // ---- wiring -------------------------------------------------------------

  for (const p of LISTS) {
    const ul = $("l-" + p);
    // Focus restyles only: a mousedown focuses the list before its click,
    // and rebuilding the rows in between would lose the click.
    ul.addEventListener("focus", () => {
      if (S.focus === p) return;
      const was = S.last;
      S.focus = p;
      if (items(p).length) S.last = p;
      focusStyle();
      if (S.last !== was) {
        renderMain();
        chrome();
      }
    });
    const fl = $("f-" + p);
    fl.addEventListener("input", () => {
      S.filter[p] = fl.value;
      S.cur[p] = 0;
      S.win[p] = 0;
      if (items(p).length) S.last = p;
      record();
      render();
    });
    fl.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") {
        S.filter[p] = "";
        fl.value = "";
        restore();
        ul.focus();
        render();
        ev.preventDefault();
        ev.stopPropagation();
      } else if (ev.key === "Enter" || ev.key === "ArrowDown") {
        ul.focus();
        ev.preventDefault();
      }
    });
    fl.addEventListener("blur", () => render());
    $("u-" + p).onclick = () => { S.cur[p] = Math.max(S.win[p] - WIN, 0); S.win[p] = S.cur[p]; S.last = p; record(); render(); };
    $("m-" + p).onclick = () => { S.cur[p] = Math.min(S.win[p] + WIN, items(p).length - 1); S.win[p] = S.cur[p]; S.last = p; record(); render(); };
  }
  $("d-body").addEventListener("focus", () => {
    if (S.focus !== "main" && selKind()) {
      S.focus = "main";
      focusStyle();
      chrome();
    }
  });

  // focusStyle marks the focused panel (and the Fields row's focus)
  // without rebuilding anything.
  function focusStyle() {
    for (const p of LISTS) $("s-" + p).classList.toggle("on", S.focus === p);
    $("d-main").classList.toggle("on", S.focus === "main");
    for (const tr of document.querySelectorAll("#d-body tr.sel")) tr.classList.toggle("on", S.focus === "main");
  }
  $("d-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    const kk = selKind();
    const n = TABS[kk].length;
    S.tab[kk] = (Math.min(S.tab[kk], n - 1) + (ev.key === "ArrowRight" ? 1 : n - 1)) % n;
    render();
    $("t-" + S.tab[kk])?.focus();
    ev.preventDefault();
    ev.stopPropagation();
  });

  // The read-only view for the exit test (internal/playground/browser_test.go).
  // reset forgets everything about the project: another one opened, or
  // none. The undo stack is the project's.
  function reset() {
    stack.clear();
    S.snap = null;
    S.details.clear();
    S.lastFailed = [];
    S.toast = "";
    for (const p of LISTS) {
      S.sel[p] = {};
      S.cur[p] = 0;
      S.win[p] = 0;
      S.filter[p] = "";
    }
    S.field = { id: "", name: "" };
    S.fieldRow = 0;
    S.focus = "contexts";
    S.last = "contexts";
  }

  const api = {
    reload,
    reset,
    render,
    key,
    openProblems,
    get state() {
      const t = target();
      return {
        gen: S.gen, focus: S.focus, last: S.last, kind: selKind(), tab: curTab(), ref: t ? (resolve(t) || {}).ref || "" : "",
        field: S.field.name, writing: S.writing, hold: S.hold, toast: S.toast, undo: stack.undo.length, redo: stack.redo.length,
        filter: { ...S.filter },
      };
    },
    get anyDialog() { return anyOpen(); },
  };
  return api;
}
