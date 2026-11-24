// The Schema workspace: the TUI's Schema workspace in HTML
// (internal/tui/schema*.go), drawn after the WebSchema board. docs/playground.md
// (Schema) has the rules; in short:
//
//   - Nothing is read before db status says the server has a database
//     (the playground never downloads one): until then the workspace says
//     so, with the server's answer.
//   - A search is `schema search Q --limit 20 --why [--mode M] --json`
//     through the worker (the server's database), debounced 150 ms; a newer
//     query cancels the run in flight (cancel with its id), and results
//     carry the query and mode they answer (ranKey). The query's prefixes
//     are core's (type:, k:, sub:…): the text goes as typed; Hybrid sends
//     no --mode, so a k: or s: prefix decides, and Keyword or Semantic with
//     a prefix that says otherwise is core's conflict error, inline.
//   - Keys and clicks that act on a result (m space c w enter a) act only
//     when the results shown answer the current query and mode, and the
//     mapping suggestions the current snapshot, object and type; otherwise
//     they are ignored with a notice. Nothing waits in a queue.
//   - Writes (schema map, schema unmap, object add from Domain's form) go
//     through the session: its gate, its busy rule (input ignored, counted)
//     and its one undo stack, shared with Domain.
//   - for: is the object Domain's s opened Schema for, captured by
//     identity; a write re-resolves it (and each field) right before it is
//     sent, and refuses when it is gone. --for is never passed to search
//     (it would load the project); the mapping view is schema suggest.
import { h, put, fill, oneLine, clean, cell, $, windowed, pageFrom } from "./dom.js";
import { confirm, problemText } from "./forms.js";
import { frag, cmd, cliOf, plural, pick, windowStart, done, envOf, cancelled } from "./session.js";
import { createFrame, act, undoActions, navActions } from "./workspace.js";
import { glyphOf } from "./domain.js";
import { batchOf } from "./schema-batch.js";
import { schemaSimpleOf, simple } from "./schema-simple.js";

const LIMIT = 20; // results per search, as the TUI's
const DEBOUNCE = 150; // ms
const ACCEPT_FLOOR = 0.6; // a: suggest's own floor for proposing a mapping
const MODES = [["hybrid", "Hybrid"], ["keyword", "Keyword"], ["semantic", "Semantic"]];
const TYPE_TABS = ["Definition", "Properties", "Examples", "Used by"];
const PROP_TABS = ["Definition", "Domain/Range"];
const MAX_TERMS = 300; // cached show and tree reads
const UPDATING = "The results are updating: try again when they land";
const SUGG_UPDATING = "The mapping suggestions are updating: try again when they land";
// Lookups keyed by database data are Maps.
const KIND_NAME = new Map([["type", "Type"], ["property", "Property"], ["enumeration", "Enumeration"], ["member", "Enumeration member"], ["datatype", "Data type"]]);
const isTypeKind = (k) => k === "type" || k === "enumeration" || !k;
const short = (id) => String(id ?? "").replace(/^schema:/, "");
const shortList = (ids, sep = " | ") => (ids || []).map(short).join(sep);

// kebabWords is model.Kebab's word split with spaces: OrderItem -> "order
// item", HTTPServer -> "http server".
function kebabWords(name) {
  const s = String(name ?? "");
  let out = "";
  const sep = () => { if (out && !out.endsWith(" ")) out += " "; };
  for (let i = 0; i < s.length; i++) {
    const r = s[i];
    const lower = r >= "a" && r <= "z";
    const upper = r >= "A" && r <= "Z";
    const digit = r >= "0" && r <= "9";
    if (!lower && !upper && !digit) { sep(); continue; }
    if (upper && i > 0) {
      const p = s[i - 1];
      const prevLD = (p >= "a" && p <= "z") || (p >= "0" && p <= "9");
      const prevU = p >= "A" && p <= "Z";
      const nextL = i + 1 < s.length && s[i + 1] >= "a" && s[i + 1] <= "z";
      if (prevLD || (prevU && nextL)) sep();
    }
    out += r.toLowerCase();
  }
  return out.trim();
}

export function createSchema(ctx, P) {
  const { bridge, page } = ctx;
  const wsEl = $("ws-schema");
  const stack = P.stack;
  const SC = {
    status: "unknown", // db status: unknown, checking, ready, missing, failed
    version: "",
    dbProblems: [],
    query: "",
    mode: "hybrid",
    deb: 0, // the debounce timer
    run: null, // {id, key, argv}: the search in flight
    runs: 0, // searches started
    installs: [], // the keys whose results were shown, in order (the exit test)
    res: [],
    total: 0,
    resMode: "",
    ranKey: null, // the query and mode the results (or err) answer
    ranQuery: "",
    err: [], // the search's failure
    probs: [], // its warnings (semantic off)
    lastArgv: [],
    lastStdout: "",
    cur: 0,
    win: 0,
    sel: "", // the selected hit by id, kept across a re-run of the same query
    focus: "search", // or "main"
    tab: { type: 0, property: 0 },
    why: true,
    redo: false, // a write cancelled the search: run it again after
    resume: false, // leaving Schema cancelled a search: run it again on return
    forT: null, // the for: object, captured by identity (session.objectOf)
    terms: new Map(), // "show|tree\0id" -> {data, problems, error}
    termReads: new Map(), // key -> run id
    sugg: null, // {key, objId, type, gen, data, problems, error}: the mapping view's suggestions
    suggRead: null, // {key, id}
    want: new Map(), // wantKey(row) -> checked: the boxes the user changed
    prow: 0, // the Properties table's cursor
    pwin: 0,
    toast: "",
  };

  let SSI = null; // the Simplified layout's (schema-simple.js)
  const visible = () => page.workspace === "schema";
  const keyOf = () => SC.query.trim() + "\u0000" + SC.mode;
  // stale: the results shown do not (yet) answer the current query and
  // mode: an edit's debounce is pending, a search is in flight, or they
  // answer another.
  // Without a database there are no results to be stale: the keys say so.
  const stale = () => SC.status !== "missing" && SC.status !== "failed" && (!!SC.deb || !!SC.run || SC.ranKey !== keyOf());
  // hit is the selected result: none when a re-run of the same query left
  // the selected term out (the TUI's: nothing until the cursor moves).
  const hit = () => {
    const x = SC.res[SC.cur];
    return x && x.id === SC.sel ? x : null;
  };
  const doc = () => P.doc();
  // The batch suggest view (schema-batch.js): B shows it in the main pane.
  const BA = batchOf({ bridge, page, P, ready: () => SC.status === "ready", visible: () => visible(), render: () => render(), toast: (t) => toast(t) });
  const inBatch = () => BA.on && SC.focus === "main";
  // While the batch view is on, the main pane shows no type: the verbs
  // that act on one (m a c space and the Properties table) are the view's
  // whatever the focus, so none writes against a table not on screen.
  const BATCH_ONLY = "In the batch view: m maps the row's best candidate, its buttons map one; B goes back to the type";

  // The workspace frame (workspace.js): toast, toolbar, keys, busy rule,
  // help and palette; Schema's own parts are the hooks.
  const F = createFrame(P, {
    el: wsEl,
    state: SC,
    say: ctx.say,
    ids: { toast: "sc-toast", busy: "sc-busy", toolbar: "sc-toolbar", button: "sb-", tab: "sc-tab-", body: "sc-body" },
    visible,
    actions,
    action,
    handled: handledClick,
    help: { title: "Schema", rows: () => HELP },
    entries: paletteEntries,
    focusButton: (b) => b.focus(),
    focusFallback: () => focusPanel(SC.focus, true),
    decorate(why) {
      for (const b of wsEl.querySelectorAll("[data-write]")) b.disabled = !!why || b.dataset.off === "1";
      $("s-search").classList.toggle("on", SC.focus === "search");
      $("sc-main").classList.toggle("on", SC.focus === "main");
    },
    // A key on a focused Properties box acts on that box's row: the
    // cursor goes there first (space toggles the box focused, not another).
    before(ev) {
      const t = ev.target;
      if (t instanceof HTMLInputElement && t.type === "checkbox" && /^pc-\d+$/.test(t.id) && propsEl.contains(t)) {
        SC.prow = Number(t.id.slice(3));
        SC.focus = "main";
      }
    },
    // A key that acts on a result waits for the results of the current
    // query and mode (checked before the write gate).
    wait(ev) {
      if (BA.on) return "";
      const onResult = RESULT_KEYS.has(ev.key) || ((ev.key === "l" || ev.key === "ArrowRight") && SC.focus === "search");
      return onResult && stale() ? UPDATING : "";
    },
    waitFirst: true,
  });


  // ---- db status ---------------------------------------------------------

  // checkDB asks the server whether it has a database (db status: the
  // client's status call; it never downloads one). Searches wait for it.
  function checkDB() {
    if (SC.status === "checking") return;
    SC.status = "checking";
    page.busy++;
    render();
    bridge.send("run", { argv: ["--json", "db", "status"], files: {} }).then((res) => {
      const e = envOf(res);
      if (e && e.ok && e.data && e.data.active) {
        SC.status = "ready";
        SC.version = e.data.active;
        SC.dbProblems = [];
      } else {
        SC.status = e && e.ok ? "missing" : "failed";
        SC.dbProblems = (e && e.problems) || [{ severity: "error", message: res.error || res.stderr || "db status failed" }];
      }
      info();
      if (SC.status === "ready") startSearch();
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  function info() {
    const el = $("schema-info");
    el.textContent = SC.status === "ready" ? "schema.org " + oneLine(SC.version, 40) + " · search runs on the playground server"
      : SC.status === "checking" ? "checking the playground server's database…" : SC.status === "unknown" ? "" : "no schema.org database on the playground server";
  }

  // ---- search ---------------------------------------------------------------

  function schedule() {
    clearTimeout(SC.deb);
    SC.deb = setTimeout(() => {
      SC.deb = 0;
      startSearch();
    }, DEBOUNCE);
    render();
  }

  function cancelSearch() {
    clearTimeout(SC.deb);
    SC.deb = 0;
    if (SC.run) {
      bridge.send("cancel", { target: SC.run.id });
      SC.run = null;
    }
  }

  // startSearch cancels the search in flight and runs the current query
  // (latest wins: a reply for any other run is dropped).
  function startSearch() {
    // The current query's search is already in flight: let it land.
    if (SC.run && SC.run.key === keyOf()) {
      clearTimeout(SC.deb);
      SC.deb = 0;
      return render();
    }
    cancelSearch();
    SC.redo = false;
    SC.resume = false;
    const key = keyOf();
    const q = SC.query.trim();
    if (!q) {
      install(key, q, null, []);
      return render();
    }
    if (SC.status !== "ready") return render(); // it runs once db status says ready
    const flags = [["--limit", String(LIMIT)], ["--why"]];
    if (SC.mode !== "hybrid") flags.push(["--mode", SC.mode]);
    const argv = ["--json", ...cmd(["schema", "search"], [q], flags)];
    const { id, done } = bridge.start("run", { argv, files: {} });
    SC.run = { id, key, argv };
    SC.runs++;
    page.busy++;
    render();
    done.then((res) => {
      if (!SC.run || SC.run.id !== id) return; // a newer search replaced it
      SC.run = null;
      const e = envOf(res);
      if (cancelled(e)) return;
      SC.lastArgv = argv;
      SC.lastStdout = res.stdout || "";
      if (e && e.ok) install(key, q, e.data, e.problems || []);
      else {
        SC.err = (e && e.problems && e.problems.length) ? e.problems : [{ severity: "error", message: res.error || (res.stderr || "").trim() || "the search failed" }];
        SC.res = [];
        SC.total = 0;
        SC.ranKey = key;
        SC.ranQuery = q;
        SC.sel = "";
      }
    }).finally(() => {
      page.busy--;
      render();
    });
  }

  // install shows a search's results. A re-run of the same query keeps
  // the selected term (by id); a new query starts at the top.
  function install(key, q, data, problems) {
    const same = SC.ranKey === key;
    SC.res = (data && data.results) || [];
    SC.total = data ? Math.max(data.total || 0, SC.res.length) : 0;
    SC.resMode = (data && data.mode) || "";
    if (data && data.schemaorg_version) SC.version = data.schemaorg_version;
    SC.err = [];
    SC.probs = problems;
    SC.ranKey = key;
    SC.ranQuery = q;
    SC.installs.push(key);
    if (SC.installs.length > 50) SC.installs.splice(0, SC.installs.length - 50);
    if (same && SC.sel) {
      // A re-run of the same query: the cursor follows the selected term;
      // when it left, nothing is selected until the cursor moves.
      const i = SC.res.findIndex((r) => r.id === SC.sel);
      if (i >= 0) SC.cur = i;
      else SC.sel = "";
    } else {
      SC.cur = 0;
      SC.sel = SC.res[0] ? SC.res[0].id : "";
    }
    // A failed term read gets another try with the new results.
    for (const [k, v] of SC.terms) if (!v.data) SC.terms.delete(k);
  }

  // ---- lazy reads: the selected term, the mapping suggestions ----------

  // term returns a cached show or tree read of id, or starts it (a read of
  // another term in flight is cancelled: j/k over results never queues a
  // read per row) and returns null. Only while Schema is shown.
  function term(kind, id) {
    const key = kind + "\u0000" + id;
    const have = SC.terms.get(key);
    if (have) return have;
    if (!visible() || SC.status !== "ready" || SC.termReads.has(key) || P.S.chain > 0 || P.S.writing) return null;
    for (const [k, rid] of SC.termReads) {
      if (!k.endsWith("\u0000" + id)) {
        bridge.send("cancel", { target: rid });
        SC.termReads.delete(k);
      }
    }
    const argv = ["--json", ...cmd(["schema", kind], [id])];
    const { id: rid, done } = bridge.start("run", { argv, files: {} });
    SC.termReads.set(key, rid);
    page.busy++;
    done.then((res) => {
      if (SC.termReads.get(key) !== rid) return;
      SC.termReads.delete(key);
      const e = envOf(res);
      if (cancelled(e)) return;
      SC.terms.set(key, { data: e && e.ok ? e.data : null, problems: (e && e.problems) || [], error: e ? "" : res.error || res.stderr || "failed" });
      while (SC.terms.size > MAX_TERMS) SC.terms.delete(SC.terms.keys().next().value);
    }).finally(() => {
      page.busy--;
      render();
    });
    return null;
  }

  // forObj resolves the for: object now ({ref, c, o}), or null.
  const forObj = () => (SC.forT ? P.findObject(SC.forT) : null);
  const suggKey = (r, type) => (r ? frag(r.o.meta) + "\u0000" + r.ref + "\u0000" + type + "\u0000" + P.S.gen : "");

  // suggestions are schema suggest OBJ --type T for the for: object and
  // the shown type, per snapshot: {fresh, data} (data may be the previous
  // snapshot's while the current one loads: fresh says whether it is
  // current), or null.
  function suggestions(type) {
    const r = forObj();
    if (!r || !type) return null;
    const key = suggKey(r, type);
    const s = SC.sugg;
    if (s && s.key === key) return { fresh: true, ...s };
    if (visible() && SC.status === "ready" && !P.S.chain && !P.S.writing && (!SC.suggRead || SC.suggRead.key !== key)) {
      if (SC.suggRead) bridge.send("cancel", { target: SC.suggRead.id });
      const argv = ["--json", ...cmd(["schema", "suggest"], [r.ref], [["--type", type]])];
      const { id, done } = bridge.start("run", { argv, files: {} });
      SC.suggRead = { key, id };
      page.busy++;
      done.then((res) => {
        if (!SC.suggRead || SC.suggRead.id !== id) return;
        SC.suggRead = null;
        const e = envOf(res);
        if (cancelled(e)) return;
        SC.sugg = { key, objId: frag(r.o.meta), type, data: e && e.ok ? e.data : null, problems: (e && e.problems) || [], error: e ? "" : res.error || res.stderr || "failed" };
      }).finally(() => {
        page.busy--;
        render();
      });
    }
    // The previous snapshot's, for the same object and type, while it loads.
    if (s && s.objId === frag(r.o.meta) && s.type === type) return { fresh: false, ...s };
    return null;
  }

  // writing: a write or a reload is about to queue in the worker; the
  // reads in flight would delay it, so they are cancelled and asked again
  // after (render asks for what is missing; the search runs again).
  function writing() {
    if (SC.run) {
      bridge.send("cancel", { target: SC.run.id });
      SC.run = null;
      SC.redo = true;
    }
    for (const rid of SC.termReads.values()) bridge.send("cancel", { target: rid });
    SC.termReads.clear();
    BA.writing();
    if (SC.suggRead) {
      bridge.send("cancel", { target: SC.suggRead.id });
      SC.suggRead = null;
    }
  }

  // ---- the Properties table ---------------------------------------------

  // propRows are the Properties tab's rows for the type id. With a for:
  // object and its suggestions: one row per field (its mapping, else its
  // best candidate), then the type's other properties; without, the
  // type's properties. Mapping state is the snapshot's (the fields'
  // schema), never the suggestions'.
  function propRows(id, show, sugg, r) {
    const props = [];
    if (show) {
      for (const p of show.properties || []) props.push({ ...p, from: "" });
      for (const inh of show.inherited || []) for (const p of inh.properties || []) props.push({ ...p, from: inh.from ? inh.from.label : "" });
    }
    const byId = new Map(props.map((p) => [p.id, p]));
    const rows = [];
    const used = new Set();
    if (sugg && sugg.data && r) {
      const fields = new Map((r.o.fields || []).map((f) => [f.name, f]));
      for (const fs of sugg.data.fields || []) {
        const f = fields.get(fs.field);
        if (!f) continue; // gone since the suggestions were read
        const cur = f.schema || "";
        const cands = fs.candidates || [];
        let prop = "";
        let cand = null;
        if (cur) {
          prop = cur;
          cand = cands.find((c) => c.id === cur) || null;
        } else if (!f.custom && cands.length) {
          cand = cands[0];
          prop = cand.id;
        }
        const p = byId.get(prop);
        if (prop) used.add(prop);
        rows.push({
          key: "f:" + fs.field, field: fs.field, fieldId: frag(f.meta), prop, label: p ? p.label : short(prop),
          range: cand ? cand.range : p ? p.range : [], from: cand ? (cand.from && cand.from !== id ? short(cand.from) : "") : p ? p.from : "",
          score: cand ? cand.score : null, mapped: !!cur && cur === prop, custom: !!f.custom, identity: !!f.identity,
          checkable: !!prop && !f.custom,
        });
      }
    }
    for (const p of props) {
      if (used.has(p.id)) continue;
      rows.push({ key: "p:" + p.id, field: "", prop: p.id, label: p.label, range: p.range || [], from: p.from, score: null, mapped: false, checkable: false });
    }
    return rows;
  }

  // A box the user changed counts only for the row it was on: the field
  // (fragment and name) and the property the row showed. When the field
  // is renamed, its name reused, or its best candidate changes, the row is
  // another and shows its mapping again.
  const wantKey = (row) => row.fieldId + "\u0000" + row.field + "\u0000" + row.prop;
  const wanted = (row) => (SC.want.has(wantKey(row)) ? SC.want.get(wantKey(row)) : row.mapped);

  // ---- writes ------------------------------------------------------------

  // mapWrite runs one mapping op through the session's gate. schema map and
  // unmap never ask first (they take no --yes: core cannot answer
  // confirm.required for them), so there is no confirm path here.
  const mapWrite = (argv, chained) => P.write(argv, { chained });

  // gone refuses an action whose for: object left the snapshot.
  function goneFor() {
    const what = SC.forT ? SC.forT.ctxName + "." + SC.forT.name : "the object";
    toast(oneLine(what) + (P.missed === "ambiguous" ? " shares its identity with a copy (meta.duplicate_id): nothing was changed" : " is gone (removed or changed since Schema opened for it): nothing was changed"));
    render();
  }

  // runJobs runs an action's writes one after another as one busy span
  // (session chain): each job resolves its target right before its write;
  // a refusal (a command-bar run landed in between) stops the rest.
  async function runJobs(jobs) {
    let ok = 0;
    const failed = [];
    const introduced = []; // problems the writes that went ahead introduced
    let stopped = "";
    await P.chain(async () => {
      for (const j of jobs) {
        const argv = j.argv();
        if (!argv) {
          failed.push(j.what + " (gone)");
          continue;
        }
        const r = await mapWrite(argv, true);
        if (r.refused) {
          stopped = r.refused;
          break;
        }
        if (r.ok) {
          ok++;
          introduced.push(...(r.problems || []));
        }
        else {
          failed.push(j.what + ": " + problemText(r.problems));
          // The fields' maps need the object's: when it fails, the rest
          // would map properties of a type the object is not mapped to.
          if (j.first) {
            stopped = "failed";
            break;
          }
        }
      }
    });
    return { ok, failed, stopped, n: jobs.length, introduced };
  }

  function report(what, out) {
    if (out.stopped === "failed") toast(what + ": " + out.failed[0] + "; stopped, nothing else written");
    else if (out.stopped) toast(what + ": " + out.ok + " of " + out.n + " done, then refused: " + out.stopped);
    else if (out.failed.length) toast(what + ": " + out.ok + " of " + out.n + " done; failed: " + out.failed.join("; "));
    else toast(done(what + ": " + plural(out.ok, "write"), out.introduced));
  }

  // fieldJob maps (term) or unmaps (term "") one field of the for: object,
  // re-resolved by identity when it runs.
  // The capture is taken when the job is built, not when it fires: a write
  // earlier in the chain gives a copy its own fragment, and a fragment that
  // was shared must still be told apart by name.
  function fieldJob(field, fieldId, term) {
    const sel = { id: fieldId, name: field, shared: P.shared(fieldId) };
    return {
      what: field,
      argv: () => {
        const r = forObj();
        if (!r) return null;
        const fs = r.o.fields || [];
        const i = pick(fs, sel, (f) => frag(f.meta), (f) => f.name);
        if (i < 0) return null;
        const ref = r.ref + "." + fs[i].name;
        return term ? cmd(["schema", "map"], [ref, term]) : cmd(["schema", "unmap"], [ref]);
      },
    };
  }

  function objectJob(type) {
    return {
      what: "the object",
      first: true,
      argv: () => {
        const r = forObj();
        return r ? cmd(["schema", "map"], [r.ref, type]) : null;
      },
    };
  }

  // needFor says why a mapping action cannot run ("" when it can), and
  // gives the for: object and the type.
  function mapping() {
    const x = hit();
    if (!x) return { why: "Search for a type first, then m maps the object to it" };
    if (!SC.forT) return { why: "m maps the object Schema was opened for: select one in Domain and press s" };
    if (!isTypeKind(x.kind)) return { why: "Objects map to types: " + x.id + " is a " + (x.kind || "term") + " (type: scopes the search to types)" };
    const r = forObj();
    if (!r) return { gone: true };
    return { why: "", r, type: x.id };
  }

  // mapKey is m: map the for: object to the type when it is not (asking
  // first when it is mapped to another), else apply the checked boxes
  // (map the checked, unmap the unchecked mapped ones).
  async function mapKey() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why);
    const blockedWhy = P.blocked();
    if (blockedWhy) return toast(blockedWhy);
    if ((m.r.o.schema || "") !== m.type) return mapObject(m);
    // Mapped already: m applies the boxes, which only the Properties tab
    // shows; elsewhere it opens that tab (as the TUI's openMapping).
    if (curTab() !== "Properties") return openProperties(oneLine(m.r.ref) + " is mapped to " + oneLine(m.type) + ": space checks rows, m maps the checked ones");
    return mapSelected(m);
  }

  // openProperties shows the Properties tab (the mapping view), focused.
  function openProperties(text) {
    SC.tab.type = TYPE_TABS.indexOf("Properties");
    SC.focus = "main";
    toast(text);
    render();
    focusPanel("main", true);
    return null;
  }

  async function mapObject(m) {
    const cur = m.r.o.schema || "";
    const what = m.r.ref + " to " + m.type;
    if (cur) {
      const yes = await confirm({ title: "Map " + oneLine(what) + "?", lines: [oneLine(m.r.ref) + " is mapped to " + oneLine(cur) + ".", "Map it to " + oneLine(m.type) + " instead? Its fields keep their properties; validate reports any " + oneLine(m.type) + " lacks."], action: "Map" });
      if (!yes) return toast("Kept " + oneLine(m.r.ref) + " mapped to " + oneLine(cur));
    }
    const argv = objectJob(m.type).argv();
    if (!argv) return goneFor();
    const r = await mapWrite(argv, false);
    if (r.refused || r.declined) return;
    if (r.ok) {
      // Boxes checked on the preview stay checked: m maps them next.
      const kept = [...SC.want.values()].filter(Boolean).length;
      SC.tab.type = TYPE_TABS.indexOf("Properties");
      toast(done("Mapped " + what + ": the Properties tab maps its fields" + (kept ? "; " + plural(kept, "checked row") + " kept: m maps them" : ""), r.problems));
    } else toast("Can't map " + oneLine(what) + ": " + oneLine(problemText(r.problems)));
    render();
  }

  // ready gives the suggestions an action may act on: current for this
  // snapshot, object and type; else a notice and null.
  function freshSuggestions(m) {
    const s = suggestions(m.type);
    if (!s || !s.fresh) {
      toast(SUGG_UPDATING);
      return null;
    }
    if (!s.data) {
      toast("No mapping suggestions: " + oneLine(problemText(s.problems) || s.error));
      return null;
    }
    return s;
  }

  async function mapSelected(m) {
    const s = freshSuggestions(m);
    if (!s) return null;
    const show = term("show", m.type);
    const rows = propRows(m.type, show && show.data, s, m.r);
    const jobs = [];
    for (const row of rows) {
      if (!row.checkable || !row.field) continue;
      const want = wanted(row);
      if (want && !row.mapped) jobs.push(fieldJob(row.field, row.fieldId, row.prop));
      else if (!want && row.mapped) jobs.push(fieldJob(row.field, row.fieldId, ""));
    }
    if (!jobs.length) return toast("Nothing to change: space checks or unchecks the row under the cursor, then m maps the checked rows");
    const out = await runJobs(jobs);
    SC.want.clear();
    report("Map selected on " + m.r.ref, out);
    render();
    return null;
  }

  // acceptAll is a: map every unmapped, non-custom, non-identity field
  // whose best candidate scores ACCEPT_FLOOR or more (the TUI's rule),
  // after mapping the object to the type when it is not.
  async function acceptAll() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why.replace(/^m /, "a ").replace("then m maps", "then a maps"));
    const blockedWhy = P.blocked();
    if (blockedWhy) return toast(blockedWhy);
    // a acts on the suggestions the Properties tab shows; elsewhere it opens it.
    if (curTab() !== "Properties") return openProperties("The suggestions for " + oneLine(m.r.ref) + ": a accepts every one scoring " + ACCEPT_FLOOR.toFixed(2) + " or more");
    const s = freshSuggestions(m);
    if (!s) return null;
    const fields = new Map((m.r.o.fields || []).map((f) => [f.name, f]));
    const jobs = [];
    for (const fs of s.data.fields || []) {
      const f = fields.get(fs.field);
      if (!f || f.schema || f.custom || f.identity) continue;
      const c = (fs.candidates || [])[0];
      if (c && c.score >= ACCEPT_FLOOR) jobs.push(fieldJob(f.name, frag(f.meta), c.id));
    }
    const cur = m.r.o.schema || "";
    if (cur !== m.type) {
      if (cur) return toast(oneLine(m.r.ref) + " is mapped to " + oneLine(cur) + ": m maps it to " + oneLine(m.type) + " first");
      jobs.unshift(objectJob(m.type));
    }
    if (!jobs.length) return toast("Nothing scores " + ACCEPT_FLOOR.toFixed(2) + " or more to accept; space checks a row, m maps the checked ones");
    const out = await runJobs(jobs);
    SC.want.clear();
    report("Accept all on " + m.r.ref, out);
    render();
    return null;
  }

  // toggleRow is space in the Properties table: check or uncheck the row
  // under the cursor (nothing is written until m).
  function toggleRow() {
    const m = mapping();
    if (m.gone) return goneFor();
    if (m.why) return toast(m.why);
    const s = freshSuggestions(m);
    if (!s) return null;
    const show = term("show", m.type);
    const rows = propRows(m.type, show && show.data, s, m.r);
    const row = rows[Math.min(SC.prow, rows.length - 1)];
    if (!row) return null;
    if (!row.checkable) return toast(row.custom ? row.field + " is custom: deliberately unmapped" : "No field suggested for " + row.label + ": nothing to map");
    SC.want.set(wantKey(row), !wanted(row));
    render();
    return null;
  }

  // create is c: Domain's new-object form, prefilled from the type.
  function create() {
    const x = hit();
    if (!x) return toast("Search for a type first, then c creates an object from it");
    if (!isTypeKind(x.kind)) return toast("c creates an object from a type: " + x.id + " is a " + (x.kind || "term"));
    if (!page.project) return toast("Open a project to create objects");
    const r = forObj();
    ctx.createObject({ ctxName: r ? r.c.name : "", name: x.label || short(x.id), schema: x.id });
    return null;
  }

  // ---- rendering ------------------------------------------------------------

  // toast is the frame's (oneLine: its text interpolates model and
  // database strings).
  function toast(text) {
    return F.toast(text);
  }

  function render() {
    info();
    // A write or a reload cancelled the search: run it again once idle.
    if (SC.redo && visible() && !P.S.writing && !P.loading) startSearch();
    BA.idle();
    if (SSI) SSI.render();
    if (!visible()) return;
    renderSearch();
    renderMain();
    chrome();
  }

  function chrome() {
    F.chrome();
  }

  function renderSearch() {
    const r = forObj();
    const label = $("q-label");
    if (SC.forT) {
      fill(label, "Find a schema.org type for ", h("span", { class: "mono" }, oneLine(r ? r.ref : SC.forT.ctxName + "." + SC.forT.name, 120)), r ? null : " (gone)");
    } else label.textContent = "Search schema.org";
    const q = $("q");
    if (document.activeElement !== q && q.value !== SC.query) q.value = SC.query;
    for (const b of $("modes").querySelectorAll("button[data-mode]")) {
      const on = b.dataset.mode === SC.mode;
      b.setAttribute("aria-pressed", on ? "true" : "false");
      b.classList.toggle("on", on);
    }
    const msg = $("sch-msg");
    const st = stale();
    const ul = $("l-results");
    ul.setAttribute("aria-busy", st ? "true" : "false");
    ul.classList.toggle("stale", st && SC.res.length > 0);
    $("n-search").textContent = SC.ranKey !== null && SC.query.trim() ? SC.res.length + " of " + SC.total : "";
    if (SC.status === "checking" || SC.status === "unknown") {
      fill(msg, h("span", { class: "muted" }, "Checking the playground server's schema.org database (db status)…"));
    } else if (SC.status !== "ready") {
      const b = h("button", { type: "button", class: "btn plain small", id: "db-again" }, "Check again");
      b.onclick = () => checkDB();
      fill(msg, h("p", { class: "error-text" }, SC.status === "missing"
        ? "The playground server has no schema.org database installed (db status: none active). Install one where the server runs (domainforge db pull); the playground never downloads one."
        : "db status failed: " + problemText(SC.dbProblems)), b);
    } else if (SC.err.length && SC.ranKey === keyOf()) {
      fill(msg, h("p", { class: "error-text" }, problemText(SC.err)));
    } else if (st && SC.query.trim()) {
      fill(msg, h("span", { class: "muted" }, SC.res.length && SC.ranQuery ? "Searching “" + oneLine(SC.query.trim(), 80) + "”… (the rows below are for “" + oneLine(SC.ranQuery, 60) + "”)" : "Searching…"));
    } else if (!SC.query.trim()) {
      fill(msg, h("span", { class: "muted" }, "Type to search: plain text is " + SC.mode + "; type: prop: k: s: sub:Type p: narrow it."));
    } else {
      const warn = (SC.probs || []).find((p) => p.severity === "warning");
      fill(msg, h("span", { class: "muted" }, "mode " + oneLine(SC.resMode) + (warn ? " · " + oneLine(warn.message, 200) : "")));
    }
    // Results: a window that follows the cursor.
    const n = SC.res.length;
    SC.cur = Math.min(Math.max(SC.cur, 0), Math.max(n - 1, 0));
    // The window and its "earlier"/"more" buttons (dom.js's windowed): a
    // click on one moves the cursor a page.
    const { start, rows } = windowed({
      n, cur: SC.cur, win: SC.win, up: $("u-results"), down: $("m-results"),
      draw: (i) => resultRow(SC.res[i], i),
      onPage: (d) => { SC.cur = pageFrom(d, SC.win, SC.res.length); SC.win = SC.cur; SC.sel = SC.res[SC.cur]?.id || ""; render(); },
    });
    SC.win = start;
    if (!n) rows.push(h("li", { class: "empty", role: "presentation" }, SC.status !== "ready" ? "No database" : SC.query.trim() ? (st ? "…" : "Nothing found") : "No query yet"));
    fill(ul, ...rows);
    ul.setAttribute("aria-activedescendant", hit() ? "r-" + SC.cur : "");
    if (SC.focus === "search" && n && document.activeElement === ul) ul.querySelector("#r-" + SC.cur)?.scrollIntoView({ block: "nearest" });
    renderWhy();
  }

  function resultRow(x, i) {
    const on = i === SC.cur && x.id === SC.sel;
    const pct = Math.round(Math.max(0, Math.min(1, Number(x.score) || 0)) * 100);
    const k = (x.keyword_rank || 0) > 0;
    const s = (x.semantic_rank || 0) > 0;
    // The CSP has no inline styles: the bar's width goes through the CSSOM.
    const bar = h("span", { class: "fillbar" });
    bar.style.width = pct + "%";
    const li = h("li", { role: "option", id: "r-" + i, "aria-selected": on ? "true" : "false", class: "row hit" + (on ? " on" : ""), "data-index": i, "data-id": x.id },
      cell(x.label || short(x.id), "name strong"),
      cell(x.parent || "", "parent dim"),
      h("span", { class: "bar", "aria-hidden": "true" }, bar),
      h("span", { class: "pct" }, pct + "%"),
      h("span", { class: "sig" + (k ? " yes" : ""), title: k ? "keyword match" : "no keyword match" }, "K"),
      h("span", { class: "sig" + (s ? " yes" : ""), title: s ? "semantic match" : "no semantic match" }, "S"));
    li.setAttribute("aria-label", oneLine(x.label || x.id) + (x.parent ? ", under " + oneLine(x.parent) : "") + ", " + oneLine(x.kind || "") + ", " + pct + "%" + (k ? ", keyword match" : "") + (s ? ", semantic match" : ""));
    li.onclick = () => clickResult(i);
    return li;
  }

  function clickResult(i) {
    if (stale()) return toast(UPDATING);
    SC.cur = i;
    SC.sel = SC.res[i] ? SC.res[i].id : "";
    SC.focus = "search";
    SC.prow = 0;
    if (SSI && simple()) SSI.openType(SC.res[i]); // Simplified: the type's sheet
    render();
    if (!(SSI && simple())) $("l-results").focus();
    return null;
  }

  function renderWhy() {
    const el = $("why");
    const x = hit();
    el.hidden = !SC.why || !x || SC.ranKey === null;
    if (el.hidden) return fill(el);
    const parts = [];
    if ((x.matched_terms || []).length) parts.push(["keywords ", h("strong", {}, oneLine((x.matched_terms || []).join(", "), 200))]);
    else if (!x.keyword_rank) parts.push("no keyword match");
    if (x.keyword_rank) parts.push("K #" + x.keyword_rank);
    if (x.semantic_rank) parts.push("S #" + x.semantic_rank);
    if ((x.signals || [])[0] === "exact") parts.push("exact name");
    const line = [];
    parts.forEach((p, i) => { if (i) line.push(" · "); line.push(p); });
    fill(el, h("div", {}, "Why ", h("strong", {}, oneLine(x.label || short(x.id), 80)), " matched: ", line),
      x.closest_sentence ? h("div", { class: "muted" }, "“" + clean(x.closest_sentence) + "”") : null);
  }

  // ---- the main pane -------------------------------------------------------

  const tabButton = (i) => F.tabButton(i);
  const tabsOf = (x) => (x && (x.kind === "property" || x.kind === "member") ? PROP_TABS : TYPE_TABS);
  const tabKey = (x) => (tabsOf(x) === PROP_TABS ? "property" : "type");
  function curTab() {
    const x = hit();
    if (!x) return "";
    const tabs = tabsOf(x);
    return tabs[Math.min(SC.tab[tabKey(x)], tabs.length - 1)];
  }

  // The Properties table is one element for the session, focusable, with
  // the row under the cursor as its aria-activedescendant.
  // aria-readonly only while nothing in it toggles (no for: object).
  const propsEl = h("table", { id: "sc-props", role: "grid", tabindex: "0", class: "grid props" });

  function renderMain() {
    const body = $("sc-body");
    const title = $("sc-title");
    const tabs = $("sc-tabs");
    const a = document.activeElement;
    const tab = a && a.parentElement === tabs && a.id ? a.id : "";
    const inPane = a && (a === body || body.contains(a));
    fill($("sc-chips"));
    fill(tabs);
    fill($("sc-crumb"));
    body.removeAttribute("aria-labelledby");
    try {
      renderMainBody(body, title, tabs);
    } finally {
      if (tab && document.activeElement !== $(tab)) $(tab)?.focus({ preventScroll: true });
      else if (inPane && SC.focus === "main") {
        const want = (curTab() === "Properties" && propsEl.isConnected && propsEl) || body;
        if (document.activeElement !== want) want.focus({ preventScroll: true });
      }
    }
  }

  function renderMainBody(body, title, tabs) {
    if (BA.on) return BA.render(body, title);
    if (SC.status !== "ready") {
      title.textContent = "Schema";
      fill(body, h("p", { class: "muted" }, SC.status === "checking" || SC.status === "unknown" ? "Checking the database…" : "No schema.org database on the playground server: nothing to search or show."));
      return;
    }
    const x = hit();
    if (!x) {
      title.textContent = "Schema";
      fill(body, h("p", { class: "muted" }, SC.forT ? "Search for a type for " + oneLine(SC.forT.ctxName + "." + SC.forT.name) + " (/ edits the query); m maps it." : "Search schema.org (/ edits the query): types and properties, keyword and semantic."));
      return;
    }
    title.textContent = oneLine(x.id, 120);
    title.title = clean(x.id).slice(0, 2000);
    const show = term("show", x.id);
    const tree = term("tree", x.id);
    if (tree && tree.data) {
      const path = ((tree.data.ancestors || [])[0] || []).map((t) => t.label);
      $("sc-crumb").textContent = oneLine([...path, x.label || short(x.id)].join(" › "), 160);
    }
    const chips = $("sc-chips");
    put(chips, h("span", { class: "chip kind" }, KIND_NAME.get(x.kind) || "Term"));
    if (x.section === "pending") put(chips, h("span", { class: "chip unmapped" }, "pending"));
    const r = forObj();
    if (r && r.o.schema && r.o.schema === x.id) put(chips, h("span", { class: "chip mapped" }, "⇄ " + oneLine(r.ref, 60)));
    const names = tabsOf(x);
    const t = Math.min(SC.tab[tabKey(x)], names.length - 1);
    fill(tabs, names.map((name, i) => {
      const b = tabButton(i);
      b.textContent = name;
      b.setAttribute("aria-selected", i === t ? "true" : "false");
      b.setAttribute("tabindex", i === t ? "0" : "-1");
      b.className = i === t ? "on" : "";
      b.onclick = () => {
        SC.tab[tabKey(x)] = i;
        render();
        $("sc-tab-" + i)?.focus();
      };
      return b;
    }));
    body.setAttribute("aria-labelledby", "sc-tab-" + t);
    fill(body, tabBody(names[t], x, show, tree, r));
  }

  function kv(label, text) {
    return h("div", { class: "kv" }, h("span", { class: "k" }, label), h("span", { class: "v pre" }, text ? clean(text) : "—"));
  }

  function loadingOr(read, what) {
    if (!read) return h("p", { class: "muted" }, "Loading… (domainforge " + what + ")");
    return h("p", { class: "error-text" }, problemText(read.problems) || read.error);
  }

  function tabBody(tab, x, show, tree, r) {
    if (tab === "Examples") {
      return [h("p", { class: "muted" }, "No examples in this database."),
        h("p", { class: "muted" }, "DomainForge's schema.org database holds terms, not schema.org's JSON-LD examples. The type's page on schema.org has them: " + "https://schema.org/" + short(x.id))];
    }
    if (tab === "Used by") return usedBy(x);
    if (!show || !show.data) return loadingOr(show, "schema show " + oneLine(x.id));
    const d = show.data;
    if (tab === "Definition") {
      const out = [h("p", { class: "pre" }, d.description ? clean(d.description) : "No description.")];
      if (d.superseded_by) out.push(kv("Superseded", "use " + d.superseded_by));
      if ((d.parents || []).length) out.push(kv("Parents", d.parents.map((p) => p.label).join(", ")));
      if (tree && tree.data) out.push(kv(x.kind === "property" ? "Subproperties" : "Subtypes", String((tree.data.descendants || []).filter((y) => y.depth === 1).length)));
      out.push(kv("Section", d.section === "pending" ? "pending (a proposal, not yet in core)" : d.section));
      if (x.kind === "property") {
        out.push(kv("Expected", (d.range || []).map((y) => y.label).join(" | ")), kv("Defined on", (d.domain || []).map((y) => y.label).join(", ")));
      } else {
        const inh = (d.inherited || []).reduce((n, y) => n + (y.properties || []).length, 0);
        out.push(kv("Properties", (d.properties || []).length + " own, " + inh + " inherited (] for the Properties tab)"));
      }
      if ((d.members || []).length) out.push(kv("Members", d.members.map((y) => y.label).join(", ")));
      out.push(kv("schema.org", "https://schema.org/" + short(d.id || x.id)));
      return out;
    }
    if (tab === "Domain/Range") {
      return [h("h3", {}, "Expected types (range)"), list((d.range || []).map((y) => y.label + " (" + y.id + ")"), "None."),
        h("h3", {}, "Defined on (domain)"), list((d.domain || []).map((y) => y.label + " (" + y.id + ")"), "None.")];
    }
    return propertiesTab(x, d, r);
  }

  function list(xs, empty) {
    if (!xs.length) return h("p", { class: "muted" }, empty);
    return h("ul", { class: "plain" }, xs.slice(0, 500).map((s) => h("li", {}, cell(s))));
  }

  function usedBy(x) {
    if (!page.project) return h("p", { class: "muted" }, "Open a project to see which of its objects map to " + x.id + ".");
    const out = [];
    for (const c of doc().contexts) {
      for (const o of c.objects || []) {
        if ((o.schema || "") !== x.id) continue;
        const b = h("button", { type: "button", class: "plainrow", "data-ref": c.name + "." + o.name }, h("span", { "aria-hidden": "true" }, glyphOf(o.kind)[0] + " "), cell(c.name + "." + o.name));
        b.onclick = () => ctx.showObject(c, o);
        out.push(h("li", {}, b));
      }
    }
    if (!out.length) {
      return h("p", { class: "muted" }, "No object is mapped to " + oneLine(x.id) + " yet." + (SC.forT ? " m maps " + oneLine(SC.forT.ctxName + "." + SC.forT.name) + " to it." : ""));
    }
    return [h("h3", {}, "Mapped from (Domain shows it)"), h("ul", { class: "problems" }, out)];
  }

  // propertiesTab is the board's table: Property, Expected type, Maps to
  // field and Match, with a box per row a field could map through.
  function propertiesTab(x, d, r) {
    const mappable = !!r && isTypeKind(x.kind);
    const s = mappable ? suggestions(x.id) : null;
    const rows = propRows(x.id, d, s, r);
    const n = rows.length;
    SC.prow = Math.min(Math.max(SC.prow, 0), Math.max(n - 1, 0));
    SC.pwin = windowStart(SC.prow, SC.pwin, n);
    const start = SC.pwin;
    const end = Math.min(n, start + 100);
    const head = h("tr", { "aria-rowindex": "1" }, ["", "Property", "Expected type", "Maps to field", "Match"].map((t, i) => h("th", { scope: "col", class: i === 4 ? "right" : null }, t)));
    const trs = rows.slice(start, end).map((row, j) => {
      const i = start + j;
      const want = row.checkable && wanted(row);
      const changed = row.checkable && want !== row.mapped;
      // One tab stop for the grid (j/k and space): the boxes are for the pointer.
      const box = h("input", { type: "checkbox", id: "pc-" + i, tabindex: "-1", "aria-label": row.checkable ? "Map " + oneLine(row.field) + " to " + oneLine(row.label) : "Nothing to map to " + oneLine(row.label) });
      box.checked = !!want;
      box.disabled = !row.checkable;
      box.onclick = (ev) => {
        if (stale() || !s || !s.fresh) {
          ev.preventDefault();
          return toast(stale() ? UPDATING : SUGG_UPDATING);
        }
        SC.prow = i;
        SC.want.set(wantKey(row), box.checked);
        SC.focus = "main";
        render();
        return null;
      };
      const fieldText = row.custom ? "custom" : row.field ? row.field + (row.mapped ? "" : " ?") : "—";
      const tr = h("tr", { id: "pr-" + i, "aria-rowindex": String(i + 2), class: (i === SC.prow ? "sel" : "") + (i === SC.prow && SC.focus === "main" ? " on" : "") + (changed ? " changed" : ""), "aria-selected": i === SC.prow ? "true" : "false", "aria-checked": row.checkable ? (want ? "true" : "false") : null, "data-field": row.field || null, "data-prop": row.prop },
        h("td", { class: "box" }, box),
        h("td", {}, cell(row.label, "strong")),
        h("td", {}, cell(shortList(row.range) + (row.from ? " · from " + row.from : ""), "dim")),
        h("td", {}, cell(fieldText, row.field && !row.mapped && !row.custom ? "strong" : row.field ? "" : "dim")),
        h("td", { class: "right dim" }, row.score === null || row.score === undefined ? "" : Number(row.score).toFixed(2)));
      tr.onclick = (ev) => {
        if (ev.target === box) return;
        SC.prow = i;
        SC.focus = "main";
        render();
        propsEl.focus();
      };
      return tr;
    });
    propsEl.setAttribute("aria-label", "Properties of " + oneLine(x.id));
    if (mappable) propsEl.removeAttribute("aria-readonly");
    else propsEl.setAttribute("aria-readonly", "true");
    propsEl.setAttribute("aria-rowcount", String(n + 1));
    if (n) propsEl.setAttribute("aria-activedescendant", "pr-" + SC.prow);
    else propsEl.removeAttribute("aria-activedescendant");
    fill(propsEl, h("thead", {}, head), h("tbody", {}, trs));
    const out = [];
    if (mappable && !s) out.push(h("p", { class: "muted" }, "Loading the mapping suggestions… (domainforge schema suggest " + oneLine(r.ref) + " --type " + oneLine(x.id) + ")"));
    else if (s && !s.data) out.push(h("p", { class: "error-text" }, problemText(s.problems) || s.error));
    else if (s && !s.fresh) out.push(h("p", { class: "muted" }, "Updating the suggestions…"));
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "pu-props" }, "↑ " + start + " earlier");
      up.onclick = () => { SC.prow = Math.max(start - 100, 0); SC.pwin = SC.prow; render(); };
      out.push(up);
    }
    out.push(h("div", { class: "scroll" }, propsEl));
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "pm-props" }, "↓ " + (n - end) + " more");
      down.onclick = () => { SC.prow = Math.min(start + 100, n - 1); SC.pwin = SC.prow; render(); };
      out.push(down);
    }
    if (!n) out.push(h("p", { class: "muted" }, "No properties."));
    if (mappable) {
      const fields = r.o.fields || [];
      const mapped = fields.filter((f) => f.schema).length;
      const objMapped = (r.o.schema || "") === x.id;
      const mapB = h("button", { type: "button", class: "btn primary", id: "sc-map", "data-write": "1" }, objMapped ? "Map selected " : "Map " + oneLine(r.ref, 40) + " to " + oneLine(short(x.id), 40) + " ", h("span", { class: "key" }, "m"));
      mapB.onclick = () => (stale() ? toast(UPDATING) : mapKey());
      const accB = h("button", { type: "button", class: "btn", id: "sc-accept", "data-write": "1" }, "Accept all suggestions ", h("span", { class: "key" }, "a"));
      accB.onclick = () => (stale() ? toast(UPDATING) : acceptAll());
      out.push(h("div", { class: "mapbar" }, mapB, accB,
        h("span", { class: "good", id: "sc-count" }, mapped + " of " + plural(fields.length, "field") + " mapped"),
        h("span", { class: "muted" }, "Unmapped fields stay custom, which is fine.")));
    } else if (!SC.forT && isTypeKind(x.kind)) {
      out.push(h("p", { class: "muted small" }, "To map fields to these properties, open Schema from an object: in Domain select it and press s."));
    }
    return out;
  }

  // ---- focus and keys --------------------------------------------------------

  function focusPanel(p, quiet = false) {
    SC.focus = p;
    if (!quiet) render();
    if (p === "search") $("l-results").focus();
    else ((curTab() === "Properties" && propsEl.isConnected && propsEl) || $("sc-body")).focus();
  }

  function move(d) {
    if (SC.focus === "main") {
      if (curTab() === "Properties") {
        SC.prow = Math.max(SC.prow + d, 0); // clamped by the render
        render();
      } else $("sc-body").scrollBy(0, d > 0 ? 60 : -60);
      return;
    }
    const n = SC.res.length;
    if (!n) return;
    SC.cur = Math.min(Math.max(SC.cur + d, 0), n - 1);
    SC.sel = SC.res[SC.cur].id;
    SC.prow = 0;
    render();
  }

  function startQuery() {
    const q = $("q");
    q.focus();
    q.select();
  }

  function switchTab(d) {
    const x = hit();
    if (!x) return;
    const k = tabKey(x);
    const n = tabsOf(x).length;
    SC.tab[k] = (Math.min(SC.tab[k], n - 1) + d + n) % n;
    render();
  }

  // RESULT_KEYS act on a result (or the mapping view drawn from it): they
  // act only while the results shown answer the current query and mode.
  const RESULT_KEYS = new Set(["m", " ", "c", "w", "Enter", "a"]);

  // action is what a key does in Schema now (null: not one of its keys,
  // and its default stays: Tab, an Escape with no use, F-keys).
  function action(k, el) {
    const onButton = el instanceof HTMLButtonElement;
    // c opens a form that writes: refused up front while busy or read-only,
    // as Domain's n.
    if (k === "B") return { run: () => { BA.toggle(); if (BA.on) focusPanel("main"); } };
    if (BA.on) {
      // The batch view's keys (schema-batch.js): m maps the cursor row's
      // best candidate, R runs the batch again, and (in the main pane)
      // j/k move the rows; the type's verbs say so.
      // m maps the batch row only in the view's pane (inBatch); from
      // Search it says so (the type's mapping view is not on screen).
      switch (k) {
        case "m": return inBatch() ? { write: true, run: () => BA.map(BA.B.cur) } : { run: () => toast(BATCH_ONLY) };
        case "R": return { run: () => BA.run() };
        case "a": case "c": case " ": case "[": case "]": case "w": return { run: () => toast(BATCH_ONLY) };
      }
      if (inBatch()) {
        switch (k) {
          case "j": case "ArrowDown": return { run: () => BA.move(1) };
          case "k": case "ArrowUp": return { run: () => BA.move(-1) };
          case "<": return { run: () => BA.move(-1e9) };
          case ">": return { run: () => BA.move(1e9) };
          case "Enter": case "l": case "ArrowRight": return { run: () => {} };
        }
      }
    }
    const writes = { m: mapKey, a: acceptAll, c: create, u: () => P.undoRedo(false), U: () => P.undoRedo(true) };
    if (Object.hasOwn(writes, k)) return { write: true, run: writes[k] };
    switch (k) {
      case "j": case "ArrowDown": return { run: () => move(1) };
      case "k": case "ArrowUp": return { run: () => move(-1) };
      case "<": return { run: () => move(-1e9) };
      case ">": return { run: () => move(1e9) };
      case "Home": return onButton ? null : { run: () => move(-1e9) };
      case "End": return onButton ? null : { run: () => move(1e9) };
      case "1": return { run: () => focusPanel("search") };
      case "2": return { run: () => focusPanel("main") };
      case "/": return { run: startQuery };
      case "[": return { run: () => switchTab(-1) };
      case "]": return { run: () => switchTab(1) };
      case "w": return { run: () => { SC.why = !SC.why; render(); } };
      case " ":
        if (SC.focus === "main" && curTab() === "Properties") return { run: toggleRow };
        return SC.focus === "search" ? { run: () => (hit() ? focusPanel("main") : null) } : null;
      case "Enter": case "l": case "ArrowRight":
        if (SC.focus === "search") return { run: () => (hit() ? focusPanel("main") : null) };
        return k === "Enter" ? null : { run: () => {} };
      case "Escape":
        if (SC.focus !== "main") return null; // app.js: back to Domain when it sent us here
      // falls through
      case "h": case "ArrowLeft":
        return { run: () => { if (SC.focus === "main") focusPanel("search"); } };
      case ":": return { run: openPalette };
      case "?": return { run: openHelp };
      case "!": return { run: () => ctx.openProblems() };
    }
    return null;
  }

  // key and ignore are the frame's (the write gate, auto-repeat, the
  // results' wait, the busy rule).
  const key = (ev) => F.key(ev);
  const ignore = (ev, gArg) => F.ignore(ev, gArg);

  // handledClick: a click Schema acts on (a result, a mode, a tab, a
  // Properties row or box, a button of the workspace).
  function handledClick(el) {
    if (!el || !el.closest) return false;
    if (el.closest("#l-results li.row, #sc-tabs [role=tab], #sc-props tr, #sc-props input, #sb-rows li.row")) return true;
    const b = el.closest("button");
    return !!b && wsEl.contains(b);
  }

  // ---- help, palette -------------------------------------------------------

  const HELP = [
    ["/", "edit the query (enter or esc back to the results)"], ["1 2", "focus Search, the type"], ["j k ↑ ↓", "move"], ["< >", "first, last"],
    ["enter space l", "open the result in the main pane"], ["esc h", "back to the results; esc there returns to Domain when it sent you"],
    ["[ ]", "previous, next tab"], ["m", "map: the object to the type, or (Properties) the checked rows"], ["space", "Properties: check or uncheck the row"],
    ["a", "accept all suggestions scoring 0.60 or more"], ["w", "why matched: keyword terms, ranks, the closest sentence"], ["c", "create an object from the type (in Domain)"],
    ["B", "batch suggest: every unmapped object and field of the project or a context in one read (m maps a row's best, R runs it again, B back)"],
    ["u U", "undo, redo (one history with Domain)"], ["!", "problems (every workspace's: validate's and the dry run's gen findings)"], [":", "command palette"], [";", "focus the command bar"], ["g p  g d  g s  g f  g o  g l", "Projects, Domain, Schema, Flows, Generate, Log"], ["?", "this help"],
    ["query", "plain text is the mode's; type: prop: k: s: sub:Type p: narrow it"],
  ];

  const openHelp = () => F.openHelp();

  // actions are the palette's commands and the toolbar's buttons, each with
  // its key and CLI form for what it acts on now.
  function actions() {
    const x = hit();
    const r = forObj();
    const ref = r ? r.ref : SC.forT ? SC.forT.ctxName + "." + SC.forT.name : "CTX.OBJECT";
    const type = x ? x.id : "schema:TYPE";
    const objMapped = !!(r && x && r.o.schema === x.id);
    return [
      act({ id: "map", key: "m", write: true, toolbar: true, title: () => (BA.on ? "Map the row" : objMapped ? "Map selected" : "Map to type"), cli: () => (BA.on ? cliOf(cmd(["schema", "map"], ["REF", "schema:TERM"])) : objMapped ? cliOf(cmd(["schema", "map"], [ref + ".FIELD", "schema:property"])) : cliOf(cmd(["schema", "map"], [ref, type]))), enabled: () => (BA.on ? "" : SC.forT ? (x ? "" : "Search for a type first") : "Open Schema from an object (Domain, s)"), run: () => (BA.on ? BA.map(BA.B.cur) : stale() ? toast(UPDATING) : mapKey()) }),
      act({ id: "accept", key: "a", write: true, title: () => "Accept all suggestions", cli: () => cliOf(cmd(["schema", "suggest"], [ref], [["--type", type]])) + "; schema map … each", enabled: () => (BA.on ? BATCH_ONLY : SC.forT && x ? "" : "Open Schema from an object and pick a type"), run: () => (BA.on ? toast(BATCH_ONLY) : stale() ? toast(UPDATING) : acceptAll()) }),
      act({ id: "create", key: "c", write: true, toolbar: true, title: () => "Create object", cli: () => cliOf(cmd(["object", "add"], ["CTX." + ((x && (x.label || short(x.id))) || "NAME")], [["--kind", "aggregate"], ["--schema", type]])), enabled: () => (BA.on ? BATCH_ONLY : x && isTypeKind(x.kind) ? "" : "Pick a type first"), run: () => (BA.on ? toast(BATCH_ONLY) : stale() ? toast(UPDATING) : create()) }),
      act({ id: "batch", key: "B", toolbar: true, title: () => (BA.on ? "Back to the type" : "Batch suggest"), cli: () => cliOf(cmd(["schema", "suggest"], [], BA.B.scope ? [["--context", BA.B.scope]] : [["--all"]])), run: () => { BA.toggle(); if (BA.on) focusPanel("main"); } }),
      ...undoActions(P),
      ...MODES.map(([m, label]) => act({ id: "mode-" + m, key: "", title: () => "Search mode: " + label, cli: () => cliOf(cmd(["schema", "search"], [SC.query || "QUERY"], m === "hybrid" ? [] : [["--mode", m]]), "QUERY"), run: () => setMode(m) })),
      act({ id: "query", key: "/", title: () => "Edit the query", cli: () => cliOf(cmd(["schema", "search"], [SC.query || "QUERY"]), "QUERY"), run: startQuery }),
      act({ id: "why", key: "w", title: () => (SC.why ? "Hide why matched" : "Show why matched"), cli: () => cliOf(cmd(["schema", "search"], [SC.query || "QUERY"], [["--why"]]), "QUERY"), run: () => { SC.why = !SC.why; render(); } }),
      ...navActions(ctx, { help: openHelp }),
    ];
  }

  const openPalette = () => F.openPalette();

  // paletteEntries are the palette's results after the commands. A result
  // is chosen by id when it runs: the results may have changed since the
  // palette opened.
  function paletteEntries() {
    const out = [];
    const st = stale();
    for (const x of SC.res) {
      const id = x.id;
      out.push({ group: "Results", text: id, cli: x.parent ? "under " + x.parent : "", off: st ? UPDATING : "", run: () => {
        const i = SC.res.findIndex((y) => y.id === id);
        return i < 0 ? toast(id + " is no longer in the results") : clickResult(i);
      } });
    }
    return out;
  }

  function setMode(m) {
    if (SC.mode === m) return;
    SC.mode = m;
    startSearch();
  }

  // ---- wiring ---------------------------------------------------------------

  const q = $("q");
  q.addEventListener("input", () => {
    SC.query = q.value;
    schedule();
  });
  q.addEventListener("keydown", (ev) => {
    if (ev.isComposing || ev.keyCode === 229) return; // an IME is composing: its keys are not ours
    if (ev.key === "Enter") {
      if (SC.deb || SC.ranKey !== keyOf()) startSearch(); // now, not after the debounce
      focusPanel("search");
      ev.preventDefault();
    } else if (ev.key === "Escape" || ev.key === "ArrowDown") {
      focusPanel("search");
      ev.preventDefault();
      ev.stopPropagation();
    }
  });
  for (const b of $("modes").querySelectorAll("button[data-mode]")) b.onclick = () => setMode(b.dataset.mode);
  $("l-results").addEventListener("focus", () => { SC.focus = "search"; chrome(); });
  $("sc-body").addEventListener("focusin", () => { if (SC.focus !== "main") { SC.focus = "main"; chrome(); } });
  $("sc-tabs").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    switchTab(ev.key === "ArrowRight" ? 1 : -1);
    const x = hit();
    if (x) $("sc-tab-" + Math.min(SC.tab[tabKey(x)], tabsOf(x).length - 1))?.focus();
    ev.preventDefault();
    ev.stopPropagation();
  });

  // loaded: after a snapshot, the for: object follows its identity (a
  // rename or a move in Domain); a reload makes the suggestions stale.
  function loaded() {
    BA.loaded();
    if (!SC.forT) return;
    const r = P.findObject(SC.forT);
    if (r) {
      SC.forT = { ...SC.forT, name: r.o.name, ctxName: r.c.name };
    }
  }

  function reset() {
    if (SSI) SSI.reset();
    BA.reset();
    SC.forT = null;
    SC.want.clear();
    SC.sugg = null;
    SC.toast = "";
  }

  SSI = schemaSimpleOf({ SC, P, page, BA, forObj, suggestions, term, propRows, isTypeKind, toast, render, focusPanel, goneFor, tabs: TYPE_TABS });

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
    // shown: Schema is on screen: db status once, then the search a leave
    // cancelled (or that never ran).
    shown() {
      if (SC.status === "unknown") checkDB();
      else if (SC.status === "ready" && (SC.resume || SC.redo || (SC.ranKey !== keyOf() && !SC.deb && !SC.run))) startSearch();
      render();
    },
    // left: Schema is hidden: its search in flight is cancelled, to run
    // again on return.
    left() {
      BA.left();
      if (SC.run || SC.deb) {
        cancelSearch();
        SC.resume = true;
      }
    },
    // focus puts the focus where Schema's keys act: the query when there is
    // none yet, else the panel last focused.
    focus() {
      if (!SC.query.trim()) {
        SC.focus = "search";
        return startQuery();
      }
      return focusPanel(SC.focus, true);
    },
    // openFor is Domain's s: Schema for the object, with the query
    // pre-filled from its name (types only).
    openFor({ c, o }) {
      // Domain's s is about one object: the batch view goes, so m maps
      // the object, never a batch row.
      BA.off();
      SC.forT = P.objectOf(c, o);
      SC.want.clear();
      SC.query = "type: " + kebabWords(o.name);
      $("q").value = SC.query;
      SC.focus = "search";
      SC.tab.type = 0;
      SC.prow = 0;
      SC.ranKey = null;
      SC.res = [];
      SC.sel = "";
      // Hidden (app.js shows Schema after this): shown() runs the one
      // search, or db status first.
      if (!visible()) return;
      if (SC.status === "ready") startSearch();
      else if (SC.status !== "checking") checkDB();
      render();
      $("l-results").focus();
    },
    get state() {
      const x = hit();
      const r = forObj();
      let rows = [];
      if (x && SC.status === "ready") {
        const show = SC.terms.get("show\u0000" + x.id);
        const s = r && SC.sugg && SC.sugg.key === suggKey(r, x.id) ? { fresh: true, ...SC.sugg } : null;
        rows = propRows(x.id, show && show.data, s, r).map((row) => ({ field: row.field, prop: row.prop, mapped: row.mapped, want: row.checkable && wanted(row), score: row.score }));
      }
      return {
        status: SC.status, version: SC.version, query: SC.query, mode: SC.mode, key: keyOf(), ranKey: SC.ranKey, ranQuery: SC.ranQuery,
        stale: stale(), searching: !!SC.run, debouncing: !!SC.deb, runs: SC.runs, installs: [...SC.installs],
        settled: SC.status !== "checking" && SC.status !== "unknown" && !stale() && SC.termReads.size === 0 && !SC.suggRead,
        results: SC.res.map((y) => y.id), cur: SC.cur, sel: SC.sel, focus: SC.focus, tab: curTab(), why: SC.why,
        forRef: r ? r.ref : "", toast: SC.toast, err: SC.err.length ? problemText(SC.err) : "",
        lastArgv: [...SC.lastArgv], lastStdout: SC.lastStdout, rows, prow: SC.prow,
        suggFresh: !!(r && x && SC.sugg && SC.sugg.key === suggKey(r, x.id)),
        undo: stack.undo.length, redo: stack.redo.length, ignored: P.ignored, writing: P.S.writing, hold: P.S.hold, gen: P.S.gen,
        batch: BA.state(), batchSettled: BA.settled(), simple: SSI ? SSI.state() : null,
      };
    },
  };
}
