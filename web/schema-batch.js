// The Schema workspace's batch suggest view (B): `schema suggest --all`
// or `--context C` in one read, one row per target (an unmapped object
// with its ranked types, an unmapped field of a mapped object with its
// candidate properties), each mapped through the existing `schema map`.
// docs/playground.md (Schema, Batch suggest) has the rules; in short:
//
//   - One read per scope, latest wins: a newer run (another scope, R)
//     cancels the one in flight and only its reply installs; a write or a
//     reload cancels it (the writing hook) and it runs again once idle;
//     leaving Schema cancels it and it runs again on return.
//   - Rows are captured by identity when they install (the object's
//     fragment, the field's) and re-resolved when a map fires: a row whose
//     element is gone, or that was mapped since (another row's map, the
//     command bar, another tab), is refused with nothing sent. A map never
//     invalidates the other rows (a batch can take 30 seconds): each row
//     shows what the snapshot says of it now.
//   - The budget (schema.suggest.unfinished), the row cap
//     (schema.suggest.too_large) and semantic search being off are said
//     above the rows.
import { h, put, fill, oneLine, cell } from "./dom.js";
import { problemText } from "./forms.js";
import { frag, cmd, cliOf, plural, pick, done, summary, envOf, cancelled, IGNORED } from "./session.js";
import { limits } from "./limits.js";
import { hostOf } from "./layout.js";

const SHOW = 3; // candidates shown per row
// limits.suggestTargets is core's cap (schema.suggest.too_large).

export function batchOf(host) {
  host = hostOf("schema-batch", host); // a missing name throws, naming the part
  const { bridge, page, P } = host;
  const B = {
    on: false,
    scope: "", // "" every context, else a context's name
    read: null, // {id, key}: the run in flight
    res: null, // {key, rows, problems, error, mode}
    redo: false, // a write or a leave cancelled the run: run it again
    cur: 0,
    runs: 0,
    installs: [],
  };
  const keyOf = () => B.scope;
  const argvOf = (scope) => ["--json", ...cmd(["schema", "suggest"], [], scope ? [["--context", scope]] : [["--all"]])];

  // capture is a row's identity in the snapshot it installed into: the
  // object (session.objectOf) and, for a field row, the field.
  function capture(row) {
    const ref = row.kind === "field" ? row.object : row.target;
    const d = P.doc();
    for (const c of d.contexts) {
      for (const o of c.objects || []) {
        if (c.name + "." + o.name !== ref) continue;
        const obj = P.objectOf(c, o);
        if (row.kind !== "field") return { obj };
        const name = row.target.slice(ref.length + 1);
        const f = (o.fields || []).find((x) => x.name === name);
        return f ? { obj, field: { id: frag(f.meta), name: f.name, shared: P.shared(frag(f.meta)) } } : null;
      }
    }
    return null;
  }

  // now is what the snapshot says of a row: {ref, mapped, why} (why: it
  // cannot be mapped from here).
  function now(row) {
    if (!row.cap) return { why: "not in the snapshot" };
    const co = P.findObject(row.cap.obj);
    if (!co) return { why: P.missed === "ambiguous" ? "shares its identity with a copy" : "gone" };
    if (row.kind !== "field") return { ref: co.ref, mapped: co.o.schema || "" };
    if ((co.o.schema || "") !== row.type) return { ref: co.ref, why: "its object is mapped to " + (co.o.schema || "nothing") + " now" };
    const fs = co.o.fields || [];
    const i = pick(fs, row.cap.field, (f) => frag(f.meta), (f) => f.name);
    if (i < 0) return { why: "gone" };
    const f = fs[i];
    if (f.custom) return { ref: co.ref + "." + f.name, why: "marked custom since" };
    return { ref: co.ref + "." + f.name, mapped: f.schema || "" };
  }

  function cancel() {
    if (B.read) {
      bridge.send("cancel", { target: B.read.id });
      B.read = null;
      return true;
    }
    return false;
  }

  // run reads the scope's batch (latest wins).
  function run() {
    cancel();
    B.redo = false;
    if (!host.ready()) {
      B.redo = B.on; // it runs once db status says ready
      return host.render();
    }
    const key = keyOf();
    const argv = argvOf(B.scope);
    const { id, done: settled } = bridge.start("run", { argv, files: {} });
    B.read = { id, key };
    B.runs++;
    page.busy++;
    host.render();
    settled.then((res) => {
      if (!B.read || B.read.id !== id) return; // a newer run replaced it
      B.read = null;
      const e = envOf(res);
      if (cancelled(e)) return;
      const rows = e && e.ok && e.data && Array.isArray(e.data.targets) ? e.data.targets.slice(0, limits.suggestTargets) : [];
      for (const r of rows) r.cap = capture(r);
      B.res = { key, rows, mode: (e && e.data && e.data.mode) || "", problems: (e && e.problems) || [], error: e && e.ok ? "" : e ? problemText(e.problems) : res.error || (res.stderr || "").trim() || "schema suggest failed" };
      B.installs.push(key);
      if (B.installs.length > 50) B.installs.splice(0, B.installs.length - 50);
      B.cur = Math.min(B.cur, Math.max(rows.length - 1, 0));
    }).finally(() => {
      page.busy--;
      host.render();
    });
  }

  const shown = () => !!B.res && B.res.key === keyOf() && !B.read;

  // candidates are a row's choices, best first: {id, score}.
  const candidates = (row) => (row.kind === "field" ? row.candidates || [] : row.types || []).filter((c) => c && typeof c.id === "string").slice(0, SHOW);

  // map writes one row's choice (the best when id is empty), re-resolving
  // the row first.
  async function map(i, id = "") {
    if (!shown()) return host.toast("The batch is updating: try again when it lands");
    const row = B.res.rows[i];
    if (!row) return host.toast("Select a row first");
    const c = id || (candidates(row)[0] || {}).id;
    if (!c) return host.toast(oneLine(row.target) + " has no candidate to map");
    const n = now(row);
    if (n.why) return host.toast(oneLine(row.target) + ": " + n.why + ": nothing was changed");
    if (n.mapped) return host.toast(oneLine(n.ref) + " is mapped to " + oneLine(n.mapped) + " already: nothing was changed");
    const r = await P.write(cmd(["schema", "map"], [n.ref, c]));
    if (r.refused) return null;
    if (r.ok) host.toast(done(oneLine(summary(r.data)), r.problems));
    else host.toast("Can't map " + oneLine(n.ref) + ": " + oneLine(problemText(r.problems)));
    host.render();
    return null;
  }

  function setScope(s) {
    if (B.scope === s && (B.read || shown())) return;
    B.scope = s;
    B.cur = 0;
    run();
  }

  // ---- drawing ---------------------------------------------------------------

  function render(body, title) {
    title.textContent = "Batch suggest";
    const out = [];
    const cs = P.doc().contexts.map((c) => c.name);
    const sel = h("select", { id: "sb-scope", "aria-label": "Scope of the batch" }, h("option", { value: "" }, "Every context (--all)"), cs.map((n) => h("option", { value: n }, oneLine(n, 80))));
    sel.value = cs.includes(B.scope) || B.scope === "" ? B.scope : "";
    sel.onchange = () => {
      if (P.busy()) {
        sel.value = B.scope;
        P.ignoreOne();
        return host.toast(IGNORED + " (" + P.ignored + ")");
      }
      setScope(sel.value);
    };
    const again = h("button", { type: "button", class: "btn small", id: "sb-run", title: cliOf(argvOf(B.scope).slice(1)) }, "Run again (R)");
    // As the scope select: while busy the click is put back and counted
    // (the frame's click guard ignores it first; this is the same rule).
    again.onclick = () => {
      if (P.busy()) {
        P.ignoreOne();
        return host.toast(IGNORED + " (" + P.ignored + ")");
      }
      return run();
    };
    out.push(h("div", { class: "batch-head" }, h("label", { for: "sb-scope", class: "strong" }, "Scope "), sel, again, h("span", { class: "muted mono small" }, cliOf(argvOf(B.scope).slice(1)))));
    if (!host.ready()) {
      out.push(h("p", { class: "muted" }, "No schema.org database on the playground server: nothing to suggest."));
      return fill(body, out);
    }
    if (B.read || !B.res || B.res.key !== keyOf()) {
      out.push(h("p", { class: "muted", role: "status" }, B.read || B.redo || B.on ? "Reading suggestions for " + (B.scope ? oneLine(B.scope, 80) : "every context") + "… (one read; a batch can take up to 30 seconds)" : "R runs it."));
      return fill(body, out);
    }
    const res = B.res;
    if (res.error) {
      out.push(h("p", { class: "error-text" }, res.error));
      return fill(body, out);
    }
    for (const p of res.problems) {
      if (p.code === "schema.suggest.unfinished") out.push(h("p", { class: "warn-t strong", role: "status" }, "⚠ ", cell(p.message, "", 400), " (the 30-second budget ran out: narrow the scope to a context)"));
      else if (p.code === "search.semantic_disabled") out.push(h("p", { class: "muted" }, "Keyword only: ", cell(p.message, "", 300)));
      else out.push(h("p", { class: p.severity === "error" ? "error-text" : "warn-t" }, cell(p.message, "", 400)));
    }
    const rows = res.rows;
    if (!rows.length) {
      out.push(h("p", { class: "muted" }, "Nothing to suggest: every object is mapped and every field of a mapped object is mapped or custom."));
      return fill(body, out);
    }
    out.push(h("p", { class: "muted small" }, plural(rows.length, "row") + " · mode " + oneLine(res.mode) + " · j/k move · m maps the best candidate · a candidate's button maps it · R runs it again · B back to the type"));
    const ul = h("ul", { class: "rows batch", role: "listbox", id: "sb-rows", tabindex: "0", "aria-label": "Batch suggestions" });
    B.cur = Math.min(Math.max(B.cur, 0), rows.length - 1);
    rows.forEach((row, i) => {
      const n = now(row);
      const on = i === B.cur;
      const li = h("li", { role: "option", id: "sbr-" + i, "data-index": i, "data-target": row.target, "aria-selected": on ? "true" : "false", class: "row batch-row" + (on ? " on" : "") });
      put(li, h("span", { class: "dim code" }, row.kind === "field" ? "field " : "object "), cell(row.target, "strong", 120));
      if (row.kind === "field") put(li, h("span", { class: "dim" }, " of " + oneLine(row.type, 60)));
      if (n.why) put(li, h("span", { class: "dim" }, " · " + n.why));
      else if (n.mapped) put(li, h("span", { class: "good" }, " ⇄ " + oneLine(n.mapped, 60)));
      const cands = candidates(row);
      if (!cands.length) put(li, h("span", { class: "dim" }, " · no candidate"));
      for (const c of cands) {
        // Only a row that can be mapped has write buttons (the frame
        // turns data-write buttons off while blocked, and on again after).
        const off = !!(n.why || n.mapped);
        const b = h("button", { type: "button", class: "btn small", "data-write": off ? null : "true", "data-cand": c.id, title: cliOf(cmd(["schema", "map"], [n.ref || row.target, c.id])) }, oneLine(c.id, 60) + " " + Math.round(Math.max(0, Math.min(1, Number(c.score) || 0)) * 100) + "%");
        b.disabled = off || !!P.blocked();
        b.onclick = () => {
          B.cur = i;
          return map(i, c.id);
        };
        put(li, b);
      }
      li.onclick = (ev) => {
        if (ev.target instanceof HTMLButtonElement) return;
        B.cur = i;
        host.render();
      };
      ul.append(li);
    });
    ul.setAttribute("aria-activedescendant", "sbr-" + B.cur);
    out.push(ul);
    fill(body, out);
    return null;
  }

  return {
    B,
    get on() { return B.on; },
    // toggle is B: the view on (running the scope's batch when none is
    // shown) or off (back to the type).
    // off: the view goes (Domain's s), its read in flight cancelled.
    off() {
      if (!B.on) return;
      B.on = false;
      if (cancel()) B.redo = true;
    },
    toggle() {
      B.on = !B.on;
      if (B.on && !B.read && (!B.res || B.res.key !== keyOf() || B.redo)) run();
      else if (!B.on && cancel()) B.redo = true;
      host.render();
    },
    run,
    map,
    move(d) {
      if (!B.res) return;
      B.cur = Math.min(Math.max(B.cur + d, 0), Math.max(B.res.rows.length - 1, 0));
      host.render();
    },
    render,
    // writing: a write or reload is about to queue: the read in flight is
    // cancelled and runs again once idle.
    writing() {
      if (cancel()) B.redo = true;
    },
    // idle: what a write or a leave cancelled runs again.
    idle() {
      if (B.on && B.redo && host.ready() && host.visible() && !P.S.writing && !P.loading && !P.busy()) run();
    },
    left() {
      if (cancel()) B.redo = true;
    },
    // loaded: a scope whose context is gone (renamed, removed) is dropped
    // with its rows; the view reads every context again.
    loaded() {
      if (!B.scope || P.doc().contexts.some((c) => c.name === B.scope)) return;
      cancel();
      B.scope = "";
      B.res = null;
      B.cur = 0;
      B.redo = B.on;
    },
    reset() {
      cancel();
      B.on = false;
      B.res = null;
      B.scope = "";
      B.cur = 0;
      B.redo = false;
    },
    settled: () => !B.on || (!B.read && !!B.res && B.res.key === keyOf()),
    state() {
      return {
        on: B.on, scope: B.scope, runs: B.runs, installs: [...B.installs], reading: !!B.read, cur: B.cur,
        rows: B.res ? B.res.rows.map((r) => {
          const n = now(r);
          return { target: r.target, kind: r.kind, best: (candidates(r)[0] || {}).id || "", mapped: n.mapped || "", why: n.why || "" };
        }) : [],
        problems: B.res ? B.res.problems.map((p) => p.code || "") : [],
        error: B.res ? B.res.error : "",
      };
    },
  };
}
