// The Flows workspace's main pane (flows.js has the workspace): the
// Diagram (internal/diagram's layout from the bridge, the focus drawn
// here: the focused box's border heavy, the focused transition's cells
// heavy, as the TUI draws them), the Table, the Swimlane, the Simulate tab
// (flows-sim.js), Analysis and Source. Model text reaches the DOM only as
// text (h, cell, oneLine); the drawing is aria-hidden under a listbox of
// the states.
import { h, put, oneLine, clean, cell, windowStart, WIN } from "./dom.js";
import { plural } from "./session.js";
import { trKey, effectsCells } from "./lifecycle.js";
import { sourcesBlock } from "./sources.js";
import { hostOf } from "./layout.js";
import { importOf, importMark } from "./imports.js";
import { jsonText } from "./rules-edit.js";

const LINE = 20; // px per diagram row (style.css .diagram's line-height)
const WITH_SHOWN = 8; // an instance's with: pairs drawn before "and N more"
const WITH_CHARS = 200; // and at most this many characters of them
const FIELD_NAME = /^[A-Za-z][A-Za-z0-9_]*$/; // a with: key shown bare; any other is quoted

// withText is an instance's with: values (the field values it starts
// with, read-only: set with the CLI) as field=value pairs, keys sorted
// (one that is not a plain field name quoted, so "a=1, b" reads as one),
// each value one line of JSON (a number the page cannot hold exactly as
// the export wrote it: the snapshot's lossy), the first WITH_SHOWN, then
// how many more; "" for none. Callers draw it through cell or oneLine,
// which escape it and cap it at WITH_CHARS.
export function withText(w, lossy) {
  if (!w || typeof w !== "object" || Array.isArray(w)) return "";
  const keys = Object.keys(w).sort();
  if (!keys.length) return "";
  const m = lossy && lossy.get(w);
  const pairs = keys.slice(0, WITH_SHOWN).map((k) => (FIELD_NAME.test(k) ? k : JSON.stringify(k)) + "=" + (typeof w[k] === "number" && m && m.has(k) ? m.get(k) : jsonText(w[k], lossy, "?")));
  return pairs.join(", ") + (keys.length > WITH_SHOWN ? ", and " + (keys.length - WITH_SHOWN) + " more" : "");
}

// reqsLine is a flow's requirements as drawn over its steps (Advanced's
// Swimlane, Simplified's summary): each ID, an imported one marked
// (importOf: read-only), a local one the project does not have said so;
// the first max, then how many more.
export function reqsLine(doc, reqs, max = 50) {
  const have = new Set(((doc && doc.requirements) || []).map((q) => q.id));
  const out = [];
  for (const r of (reqs || []).slice(0, max)) {
    const imp = importOf(doc, r);
    out.push(h("span", { class: "req", "data-req": String(r) }, cell(r, "", 80), imp ? [" ", importMark(imp)] : have.has(r) ? null : h("span", { class: "warn-t" }, " (missing)")));
  }
  if ((reqs || []).length > max) out.push(h("span", { class: "dim" }, "and " + (reqs.length - max) + " more"));
  return out;
}
const TAIL = "\u0000"; // a wide rune's tail cell (the bridge's)
const ROLE_FOCUS = 6;
const ROLE_CLASS = ["", "d-box", "d-name", "d-edge", "d-label", "d-guard", "d-focus", "d-init", "d-term", "d-muted", "d-err"];

// machineSection is the part of an object file that holds the machine
// named name (the TUI's machineSection): the list item under machines:,
// the whole file when it is not found.
function machineSection(src, name) {
  const lines = src.split("\n");
  let inM = false;
  let start = -1;
  let end = lines.length;
  let indent = -1;
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i];
    const trim = l.replace(/^ +/, "");
    const ind = l.length - trim.length;
    if (!inM && l === "machines:") inM = true;
    else if (inM && start < 0 && trim.startsWith("- name: ") && trim.slice(8).trim() === name) {
      start = i;
      indent = ind;
    } else if (inM && start >= 0 && trim !== "" && (ind < indent || (ind === indent && trim.startsWith("- ")))) end = i;
    else if (inM && start < 0 && trim !== "" && ind === 0) inM = false;
    if (start >= 0 && end < lines.length) break;
  }
  if (start < 0) return src;
  return "machines:\n" + lines.slice(start, end).join("\n");
}

// drawCells is the layout's canvas rows [y0, y1) with the focus drawn over
// them: the focused state's box border mapped light to heavy (the
// layout's heavy pairs) and its name in the focus role, then the focused
// transition's cells (their heavy runes) written over it.
// internal/diagram's test checks this is the TUI's focused layout. Only
// the rows in the window are built.
function drawCells(L, focusState, focusTr, y0 = 0, y1 = L.rows.length) {
  const rows = [];
  for (let y = y0; y < y1; y++) {
    const cs = Array.from(L.rows[y] || "");
    const roles = L.roles[y] || "";
    rows.push(cs.map((s, x) => [s, roles.charCodeAt(x) - 48]));
  }
  const at = (x, y) => {
    const row = rows[y - y0];
    while (row.length <= x) row.push([" ", 0]);
    return row[x];
  };
  const inWin = (y) => y >= y0 && y < y1;
  const box = L.boxes.find((b) => b.name === focusState);
  if (box) {
    const heavy = new Map(L.heavy);
    for (let y = Math.max(box.y, y0); y < Math.min(box.y + box.h, y1); y++) {
      for (let x = box.x; x < box.x + box.w; x++) {
        const c = at(x, y);
        const border = y === box.y || y === box.y + box.h - 1 || x === box.x || x === box.x + box.w - 1;
        if (border) {
          if (heavy.has(c[0])) c[0] = heavy.get(c[0]);
          c[1] = ROLE_FOCUS;
        } else if (c[1] !== 0) c[1] = ROLE_FOCUS;
      }
    }
  }
  const edge = L.edges.find((e) => e.key === focusTr);
  if (edge) for (const [x, y, s] of edge.cells) if (inWin(y)) { const c = at(x, y); c[0] = s; c[1] = ROLE_FOCUS; }
  return rows;
}

// cellRect is the drawn rect of the cell at column x of a row (rowEl's):
// the code point at that column, a wide rune's tail cells left out.
function cellRect(row, x) {
  const tails = row.dataset.tails ? row.dataset.tails.split(",").map(Number) : [];
  let i = x - tails.filter((t) => t < x).length;
  const w = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
  let node;
  while ((node = w.nextNode())) {
    const cps = Array.from(node.data);
    if (i < cps.length) {
      const off = cps.slice(0, i).join("").length;
      const r = document.createRange();
      r.setStart(node, off);
      r.setEnd(node, off + cps[i].length);
      return r.getBoundingClientRect();
    }
    i -= cps.length;
  }
  return null;
}

// rowEl draws one canvas row as spans, one per run of a role. A glyph the
// mono face may lack (▸ ◉ λ ▶ ◀, a wide rune: anything but ASCII and box
// drawing) gets a span of its own exactly one cell wide (two for a wide
// rune), so a fallback font never shifts the columns after it and the
// state options over the boxes stay aligned.
const plain = (c) => c.codePointAt(0) < 0x80 || (c.codePointAt(0) >= 0x2500 && c.codePointAt(0) <= 0x257f);
function rowEl(cells) {
  const div = h("div", { class: "d-row" });
  let run = "";
  let role = -1;
  const flush = () => {
    if (run) div.append(h("span", { class: ROLE_CLASS[role] || null }, run));
    run = "";
  };
  const tails = [];
  cells.forEach(([s, r], x) => {
    if (s === TAIL) {
      tails.push(x);
      return;
    }
    if (!plain(s)) {
      flush();
      const wide = cells[x + 1] && cells[x + 1][0] === TAIL;
      div.append(h("span", { class: "d-g" + (wide ? " w2" : "") + (ROLE_CLASS[r] ? " " + ROLE_CLASS[r] : "") }, s));
      role = -1;
      return;
    }
    if (r !== role) {
      flush();
      role = r;
    }
    run += s;
  });
  flush();
  if (tails.length) div.dataset.tails = tails.join(",");
  if (!div.childNodes.length) div.append(" ");
  return div;
}

export function viewsOf(host) {
  host = hostOf("flows-view", host); // a missing name throws, naming the part
  const { W, P } = host;

  function body() {
    const tab = host.shows();
    const e = host.machine();
    if (tab === "Swimlane") return lane();
    if (!e) return [h("p", { class: "muted" }, "No machine selected. A lifecycle is added in Domain (an object's Lifecycle tab, n; Domain's f opens it here). Flows are in [3].")];
    if (tab === "Diagram") return diagram(e);
    if (tab === "Table") return table(e);
    if (tab === "Simulate") return host.sim.body(e);
    if (tab === "Analysis") return analysis(e);
    return source(e);
  }

  const focusTrKey = () => (W.onTr && host.focusedTr() ? trKey(host.focusedTr()) : "");

  // ---- Diagram ------------------------------------------------------------

  function diagram(e) {
    if (!(e.m.states || []).length) return [h("p", { class: "muted" }, "No states yet: n in [2] adds one.")];
    const lv = host.layoutOf(e.m);
    if (!lv) return [h("p", { class: "muted", role: "status" }, "Laying out " + oneLine(e.ref) + "…")];
    if (lv.error) {
      return [h("p", { class: lv.error === "too_large" ? "muted" : "error-text" }, lv.error === "too_large"
        ? "This machine is too large to draw (over 300 states, 1 000 transitions or the canvas cap): the Table lists it."
        : "The diagram failed: " + oneLine(lv.error, 400))];
    }
    const L = lv.layout;
    const fs = host.focusedState();
    const ftr = focusTrKey();
    // A window of rows around the focus keeps a tall machine bounded:
    // only its rows are built.
    const box = fs ? L.boxes.find((b) => b.name === fs.name) : null;
    const edge = ftr ? L.edges.find((x) => x.key === ftr) : null;
    const fy = edge ? edge.row : box ? box.y : 0;
    const size = 4 * WIN;
    const height = L.rows.length;
    W.dWin = windowStart(fy, W.dWin || 0, height, size);
    const y0 = W.dWin;
    const y1 = Math.min(height, y0 + size);
    const cells = drawCells(L, fs ? fs.name : "", ftr, y0, y1);
    const pre = h("div", { class: "diagram", "aria-hidden": "true" });
    for (const row of cells) pre.append(rowEl(row));
    pre.style.width = "max-content";
    pre.style.height = (y1 - y0) * LINE + "px";
    const outs = new Map();
    for (const t of e.m.transitions || []) {
      if (!outs.has(t.from)) outs.set(t.from, []);
      outs.get(t.from).push(t);
    }
    const ul = h("ul", { id: "fw-diagram", class: "d-states", role: "listbox", tabindex: "0", "aria-label": "States of " + oneLine(e.ref) + " (the diagram): j k move, a adds a transition from the state, x simulates" });
    L.boxes.forEach((b, i) => {
      if (b.y + b.h <= y0 || b.y >= y1) return;
      const st = (e.m.states || []).find((s) => s.name === b.name);
      const on = fs && fs.name === b.name;
      const ts = outs.get(b.name) || [];
      const li = h("li", { role: "option", id: "fd-" + i, "data-state": b.name, "aria-selected": on ? "true" : "false", class: "d-opt" + (on ? " on" : "") });
      // Placed in px from the measured cell width once drawn (place).
      li.dataset.x = String(b.x);
      li.dataset.w = String(b.w);
      li.dataset.row = String(b.y - y0);
      li.dataset.h = String(b.h);
      li.style.top = (b.y - y0) * LINE + "px";
      li.style.height = b.h * LINE + "px";
      li.setAttribute("aria-label", "state " + oneLine(b.name) + (st && st.initial ? ", initial" : "") + (st && st.terminal ? ", terminal" : "") + "; " +
        (ts.length ? ts.slice(0, 8).map((t) => "on " + oneLine(t.event || "") + " to " + oneLine(t.to) + (t.guard ? " if guarded" : "")).join("; ") + (ts.length > 8 ? "; and " + (ts.length - 8) + " more" : "") : "no way out"));
      li.onclick = () => host.selectState(b.name);
      ul.append(li);
      if (on) ul.setAttribute("aria-activedescendant", li.id);
    });
    const stage = h("div", { class: "d-stage" }, pre, ul);
    const out = [];
    // A highlighted transition (entered from [2]'s transition row) is said,
    // not only drawn: the listbox's options are states.
    const ht = ftr ? host.focusedTr() : null;
    const htEff = ht ? effectsCells(ht, host.problemsOf(ht.meta), 120) : null;
    out.push(h("p", { class: "mono small", id: "fw-highlight", role: "status" }, ht ? ["Highlighted: ", cell(ht.from, "strong"), " —", cell(ht.event || "", "ev"), "→ ", cell(ht.to, "strong"), ht.guard ? " (guarded)" : "", htEff ? [" · ", htEff] : "", h("span", { class: "dim" }, "  · j/k move the state, c edits its guard, e its effects")] : ""));
    if (y0 > 0) out.push(h("p", { class: "dim small" }, "↑ " + y0 + " rows earlier (the window follows the focus)"));
    out.push(h("div", { class: "hscroll d-scroll" }, stage));
    if (y1 < height) out.push(h("p", { class: "dim small" }, "↓ " + (height - y1) + " rows more"));
    if (L.other.length) {
      const trs = new Map((e.m.transitions || []).map((t) => [trKey(t), t]));
      out.push(h("h3", {}, "Not drawn in the graph"), h("ul", { class: "plain mono small", id: "fw-other" }, L.other.slice(0, 200).map((o) => {
        const t = trs.get(o.key);
        return h("li", { class: o.key === ftr ? "strong" : null }, t ? [cell(t.from, "strong"), " —", cell(t.event || "", "ev"), "→ ", cell(t.to, "strong"), t.guard ? " λ" : "", h("span", { class: "dim" }, "  (" + o.kind + ")")] : cell(o.key));
      })));
    }
    // Sources: the machine's, and the highlighted transition's (w on [1]
    // or on the transition edits them; a state has none).
    out.push(h("div", { class: "lane-sources" }, sourcesBlock(e.m, { head: "Sources of the machine", empty: "None. w in [1] adds one." })));
    if (ht) out.push(h("div", { class: "lane-sources" }, sourcesBlock(ht, { head: "Sources of " + oneLine(trKey(ht), 120) })));
    out.push(h("p", { class: "muted small" }, "j k move the focused state · a adds a transition from it · enter on [2]'s transition highlights it · c guard · e effects · x simulate · o open in Domain · w sources"));
    return out;
  }

  // ---- Table ----------------------------------------------------------------

  function table(e) {
    const states = e.m.states || [];
    if (!states.length) return [h("p", { class: "muted" }, "No states yet: n in [2] adds one.")];
    const trs = e.m.transitions || [];
    if (!trs.length) return [h("p", { class: "muted" }, "No transitions yet: a adds one from the focused state.")];
    const events = [];
    for (const t of trs) if (!events.includes(t.event)) events.push(t.event);
    const fs = host.focusedState();
    const ftr = focusTrKey();
    const fi = fs ? states.indexOf(fs) : 0;
    W.tblWin = windowStart(Math.max(fi, 0), W.tblWin, states.length);
    const start = W.tblWin;
    const end = Math.min(states.length, start + WIN);
    const head = h("tr", {}, h("th", { scope: "col" }, "State"), events.map((ev) => h("th", { scope: "col" }, cell(ev || "", "", 60))));
    const body = h("tbody", {});
    for (let i = start; i < end; i++) {
      const s = states[i];
      const on = fs === s;
      const tr = h("tr", { id: "ft-" + i, "data-index": i, "data-state": s.name, role: "row", "aria-selected": on ? "true" : "false", class: on ? "on sel" : null },
        h("th", { scope: "row", role: "rowheader" }, h("span", { class: "glyph", "aria-hidden": "true" }, s.initial ? "▶ " : s.terminal ? "■ " : ""), cell(s.name, "strong", 60)),
        events.map((ev) => {
          const here = trs.filter((t) => t.from === s.name && t.event === ev);
          const focus = here.some((t) => trKey(t) === ftr);
          return h("td", { role: "gridcell", class: focus ? "d-focus" : here.length ? null : "dim" }, here.length ? here.map((t) => (t.guard ? "λ→ " : "→ ") + oneLine(t.to, 60)).join(", ") : "");
        }));
      tr.onclick = () => host.selectState(s.name);
      body.append(tr);
    }
    const tbl = h("table", { class: "grid ftable", id: "fw-table", role: "grid", tabindex: "0", "aria-readonly": "true", "aria-label": "Transitions of " + oneLine(e.ref) + " by state and event" }, h("thead", {}, head), body);
    if (fs && fi >= start && fi < end) tbl.setAttribute("aria-activedescendant", "ft-" + fi);
    const out = [];
    if (start > 0) out.push(h("p", { class: "dim small" }, "↑ " + start + " states earlier"));
    out.push(h("div", { class: "hscroll" }, tbl));
    if (end < states.length) out.push(h("p", { class: "dim small" }, "↓ " + (states.length - end) + " states more"));
    out.push(h("p", { class: "muted small" }, "blank: not allowed (no transition takes the event there) · → To: fires · λ→ To: fires when its guard holds"));
    return out;
  }

  // ---- Swimlane ---------------------------------------------------------------

  // refMark is validate's verdict on one reference of a step (or of the
  // flow, for its instances and interruptions), by the problem's code and
  // field (aggregate, instance, instances, instances/<j>, event,
  // failures/<i>/event|instance|instances|instances/<j>,
  // instances/<i>/aggregate|start, interruptions/<i>/event|when|instance|
  // instances|instances/<j>), never its message: the severity of the worst
  // reference problem there.
  const REF_CODES = new Set(["flow.unknown_object", "flow.wrong_kind", "flow.unknown_instance", "flow.bad_step", "flow.bad_target", "flow.unknown_state", "flow.failure_space"]);
  const REF_TITLE = new Map([["flow.unknown_object", "names no object"], ["flow.wrong_kind", "an object of another kind"], ["flow.unknown_instance", "names no instance of the flow"],
    ["flow.bad_step", "names its target twice: by aggregate and instances, a name repeated, by neither, or an implicit instance beside declared ones"], ["flow.unknown_state", "names no state of the aggregate's machine"],
    ["flow.bad_target", "names its targets by both instance and instances, or a name twice"], ["flow.failure_space", "white space around the text"]]);
  function refMark(meta, field) {
    let sev = "";
    let title = "";
    for (const p of host.problemsOf(meta)) {
      if (p.field !== field || !REF_CODES.has(p.code)) continue;
      if (p.severity === "error") return { sev: "error", title: REF_TITLE.get(p.code) };
      if (!sev) { sev = "warning"; title = REF_TITLE.get(p.code); }
    }
    return { sev, title };
  }
  const marked = (text, mark, cls, max = 80) => {
    if (!text) return h("span", { class: "dim" }, "—");
    if (mark.sev === "error") return h("span", { class: "err-t", title: mark.title || "error" }, "✖ ", cell(text, "", max));
    if (mark.sev === "warning") return h("span", { class: "warn-t", title: mark.title || "warning" }, "⚠ ", cell(text, "", max));
    return cell(text, cls, max);
  };
  // The fields of a step the row draws a mark on; a problem with any
  // other field (or none) is the row's leading glyph.
  const STEP_INLINE = /^(aggregate|instance|instances(\/\d+)?|event|failures|failures\/\d+\/(event|instance|instances(\/\d+)?))$/;
  const unreachable = (s) => host.problemsOf(s.meta).some((p) => p.code === "flow.failure_unreachable" && p.field === "failures");
  const SHOWN = 50; // instances and interruptions drawn before "and N more"

  // instanceText is an instance as the lane says it: old: Order (starts
  // Placed), or (starts in its initial state).
  const startText = (x) => (x.start ? "starts " + x.start : "starts in its initial state");

  // targets are the instances a step, failure path or interruption names,
  // each with the field validate marks it at (at prefixes it): instance:
  // first, then instances: (both is flow.bad_step or flow.bad_target).
  const targets = (x, at) => [...(x.instance ? [{ name: x.instance, field: at + "instance" }] : []),
    ...(x.instances || []).map((name, j) => ({ name, field: at + "instances/" + j }))];
  // targetsNode is "◇ order, payment", each name marked by its field and
  // the list by the field instances (two kinds of target, a name twice).
  function targetsNode(meta, x, at) {
    const ts = targets(x, at);
    if (!ts.length) return null;
    const whole = refMark(meta, at + "instances");
    const out = h("span", { class: "lane-targets" }, h("span", { class: "glyph", "aria-hidden": "true" }, "◇ "));
    if (whole.sev && !(x.instances || []).length) whole.sev = "";
    if (whole.sev) out.append(h("span", { class: whole.sev === "error" ? "err-t" : "warn-t", title: whole.title }, whole.sev === "error" ? "✖ " : "⚠ "));
    ts.slice(0, 64).forEach((t, j) => {
      if (j) out.append(", ");
      out.append(marked(t.name, refMark(meta, t.field), "strong", 40));
    });
    if (ts.length > 64) out.append(h("span", { class: "dim" }, " and " + (ts.length - 64) + " more"));
    return out;
  }
  // targetsLabel says the same: "order, payment", a name the flow lacks or
  // a list in error said so.
  function targetsLabel(meta, x, at) {
    const ts = targets(x, at);
    const whole = (x.instances || []).length ? refMark(meta, at + "instances") : { sev: "" };
    return ts.slice(0, 64).map((t) => { const m = refMark(meta, t.field); return oneLine(t.name, 60) + (m.sev ? " (" + m.sev + ": " + m.title + ")" : ""); }).join(", ") +
      (ts.length > 64 ? " and " + (ts.length - 64) + " more" : "") + (whole.sev ? " (" + whole.sev + ": " + whole.title + ")" : "");
  }
  // lockText is what a step's locks say before its policy (read-only
  // here: flow step edit --holds and --releases in the command bar).
  function lockText(s) {
    const parts = [];
    if ((s.holds || []).length) parts.push("holds " + s.holds.join(", "));
    if ((s.releases || []).length) parts.push("releases " + s.releases.join(", "));
    return parts.length ? parts.join("; ") + "  " : "";
  }

  // instancesBlock lists the flow's declared instances above the steps.
  function instancesBlock(fe) {
    const xs = fe.f.instances || [];
    if (!xs.length) return null;
    const ul = h("ul", { id: "fw-instances", class: "plain mono small", "aria-label": "Instances of " + oneLine(fe.ref) + " (read-only here: flow instance add, edit and rm in the command bar)" });
    xs.slice(0, SHOWN).forEach((x, i) => {
      const at = "instances/" + i + "/";
      const lead = host.problemsOf(fe.f.meta).filter((p) => p.field && p.field.startsWith(at) && !REF_CODES.has(p.code));
      const am = refMark(fe.f.meta, at + "aggregate");
      const sm = refMark(fe.f.meta, at + "start");
      const wt = withText(x.with, (P.S.snap && P.S.snap.lossy) || null);
      const li = h("li", { "data-instance": x.name, "data-index": i },
        lead.length ? h("span", { class: lead.some((p) => p.severity === "error") ? "err-t" : "warn-t", "aria-label": lead[0].severity }, lead.some((p) => p.severity === "error") ? "✖ " : "⚠ ") : null,
        h("span", { class: "glyph", "aria-hidden": "true" }, "◇ "), cell(x.name, "strong", 60), ": ", marked(x.aggregate || "", am, "map"), " (",
        sm.sev ? marked(startText(x), sm, "") : cell(startText(x), "dim", 80), ")",
        x.shared ? [" ", h("span", { class: "chip shared", title: "one aggregate every run drives (the tla target's runs)" }, "shared")] : null,
        wt ? [" ", h("span", { class: "dim" }, "with "), cell(wt, "with", WITH_CHARS)] : null);
      if (x.shared) li.dataset.shared = "true";
      li.setAttribute("aria-label", "instance " + oneLine(x.name) + " of " + (oneLine(x.aggregate || "") || "no aggregate") + ", " + oneLine(startText(x)) +
        (x.shared ? ", shared by every run" : "") + (wt ? ", starts with " + oneLine(wt, WITH_CHARS) : "") + (am.sev || sm.sev ? ", " + (am.sev === "error" || sm.sev === "error" ? "error" : "warning") : ""));
      ul.append(li);
    });
    if (xs.length > SHOWN) ul.append(h("li", { class: "dim" }, "and " + (xs.length - SHOWN) + " more"));
    return [h("h3", { class: "small" }, "Instances"), ul];
  }

  // interruptionsBlock lists what may cut the flow short at any step.
  function interruptionsBlock(fe) {
    const xs = fe.f.interruptions || [];
    if (!xs.length) return null;
    const ul = h("ul", { id: "fw-interruptions", class: "plain mono small", "aria-label": "Interruptions of " + oneLine(fe.ref) + ": each may happen at any step and ends the flow interrupted (read-only here: flow interruption add, edit and rm in the command bar)" });
    xs.slice(0, SHOWN).forEach((x, i) => {
      const at = "interruptions/" + i + "/";
      const wm = refMark(fe.f.meta, at + "when");
      const em = refMark(fe.f.meta, at + "event");
      const tn = targetsNode(fe.f.meta, x, at);
      const li = h("li", { "data-index": i }, h("span", { class: "dim" }, "interruption: "), marked(x.when, wm, "", 120),
        x.event ? [" → ", marked("↯ " + x.event, em, "ev")] : null,
        tn ? [h("span", { class: "dim" }, " to "), tn] : null,
        x.compensation ? [h("span", { class: "dim" }, " · "), cell(x.compensation, "", 120)] : null);
      li.setAttribute("aria-label", "interruption: " + oneLine(x.when) + (x.event ? ", delivers " + oneLine(x.event) + (tn ? " to " + targetsLabel(fe.f.meta, x, at) : " to every instance") : "") +
        (x.compensation ? ", compensated by " + oneLine(x.compensation) : "") + (wm.sev || em.sev ? ", " + (wm.sev === "error" || em.sev === "error" ? "error" : "warning") : ""));
      ul.append(li);
    });
    if (xs.length > SHOWN) ul.append(h("li", { class: "dim" }, "and " + (xs.length - SHOWN) + " more"));
    return [h("h3", { class: "small" }, "Interruptions (any step; the flow ends interrupted)"), ul];
  }

  // targetCell is a step's Aggregate column: its aggregate, or the
  // instance it drives with that instance's aggregate and start (both when
  // a hand edit wrote both: flow.bad_step marks it).
  function targetCell(fe, s) {
    const out = [];
    if ((s.instances || []).length) {
      // Several: one event, delivered to each at once (all or none).
      const tn = targetsNode(s.meta, { instances: s.instances }, "");
      tn.classList.add("lane-instance", "lane-instances");
      tn.title = "one event, delivered to each of these instances at once: all take it or none moves";
      out.push(tn);
    }
    if (s.instance) {
      const x = new Map((fe.f.instances || []).map((y) => [y.name, y])).get(s.instance);
      const im = refMark(s.meta, "instance");
      const span = h("span", { class: "lane-instance" }, h("span", { class: "glyph", "aria-hidden": "true" }, "◇ "), marked(s.instance, im, "strong", 40));
      if (x) put(span, ": ", cell(x.aggregate || "", "map", 60), h("span", { class: "dim" }, " (" + oneLine(startText(x), 80) + ")"));
      out.push(span);
    }
    if (s.aggregate || !out.length) out.push(marked(s.aggregate || "", refMark(s.meta, "aggregate"), "map"));
    if (out.length === 1) return out[0];
    const both = h("span", {});
    out.forEach((x, i) => both.append(...(i ? [" + ", x] : [x])));
    return both;
  }
  const targetLabel = (fe, s) => {
    const parts = [];
    if ((s.instances || []).length) parts.push(", drives instances " + targetsLabel(s.meta, { instances: s.instances }, "") + " together (one event to each, all or none)");
    if (s.instance) {
      const x = new Map((fe.f.instances || []).map((y) => [y.name, y])).get(s.instance);
      parts.push(", drives instance " + oneLine(s.instance) + (x ? " (" + oneLine(x.aggregate || "") + ", " + oneLine(startText(x)) + ")" : ", which the flow does not declare"));
    }
    if (s.aggregate) parts.push(", on " + oneLine(s.aggregate));
    return parts.join("");
  };

  function lane() {
    const fe = host.flow();
    if (!fe) return [h("p", { class: "muted" }, "Pick a flow in [3] (enter shows its steps here); n there adds one.")];
    const rows = host.stepRows(fe);
    W.stepWin = windowStart(W.stepCur, W.stepWin, rows.length);
    const start = W.stepWin;
    const end = Math.min(rows.length, start + WIN);
    const ul = h("ul", { id: "fw-lane", class: "rows lc lane", role: "listbox", tabindex: "0", "aria-label": "Steps of " + oneLine(fe.ref) + ": n adds, enter edits the step or failure, F adds a failure, d deletes" });
    const out = [];
    if (fe.f.description) out.push(h("p", { class: "muted" }, clean(fe.f.description)));
    if ((fe.f.requirements || []).length) out.push(h("p", { class: "flow-reqs mono small", id: "fw-reqs", "aria-label": "Requirements " + oneLine(fe.ref) + " satisfies" }, h("span", { class: "dim" }, "Requirements"), ...reqsLine(host.doc(), fe.f.requirements, SHOWN)));
    const ins = instancesBlock(fe);
    if (ins) out.push(...ins);
    out.push(h("div", { class: "lane-head mono small dim", "aria-hidden": "true" }, h("span", {}, "Actor"), h("span", {}, "Command"), h("span", {}, (fe.f.instances || []).length ? "Aggregate / instance" : "Aggregate"), h("span", {}, "Event"), h("span", {}, "Policy")));
    for (let i = start; i < end; i++) {
      const r = rows[i];
      const on = i === W.stepCur;
      const li = h("li", { role: "option", id: "fl-" + i, "data-index": i, "data-key": r.key, "aria-selected": on ? "true" : "false", class: "row lane-" + r.kind.replace("+", "add-") + (on ? (W.focus === "main" ? " on" : " sel") : "") });
      if (r.kind === "step") {
        const s = r.s;
        const others = host.problemsOf(s.meta).filter((p) => !p.field || !STEP_INLINE.test(p.field));
        const rm = host.run.stepMark(fe, s);
        put(li, rm ? rm.node : null, others.length ? h("span", { class: others.some((p) => p.severity === "error") ? "err-t" : "warn-t", "aria-label": others[0].severity }, others.some((p) => p.severity === "error") ? "✖" : "⚠") : null,
          marked(s.actor || "", {}, ""), cell(s.command, "strong"), targetCell(fe, s),
          marked(s.event ? "↯ " + s.event : "", refMark(s.meta, "event"), "ev"), cell(lockText(s) + (s.policy || ""), "dim grow", 120));
        li.setAttribute("aria-label", "step " + oneLine(s.command) + (s.actor ? ", by " + oneLine(s.actor) : "") + targetLabel(fe, s) + (s.event ? ", raises " + oneLine(s.event) : "") + ((s.failures || []).length ? ", " + plural(s.failures.length, "failure path") : "") + (rm ? ", " + rm.label : ""));
      } else if (r.kind === "failure") {
        const fl = r.fl;
        const never = unreachable(r.s);
        const fm = host.run.failureMark(fe, r.s, r.i);
        const at = "failures/" + r.i + "/";
        const tn = targetsNode(r.s.meta, fl, at);
        put(li, fm ? fm.node : null, h("span", { class: "lane-indent err-t", "aria-hidden": "true" }, "└"),
          never ? h("span", { class: "warn-t unreachable", title: "never taken: nothing can block the step (no guard says when)", "aria-hidden": "true" }, "⚠") : null, cell(fl.when, "grow"),
          fl.event ? [h("span", { class: "dim" }, "raises"), marked("↯ " + fl.event, refMark(r.s.meta, at + "event"), "ev")] : null,
          tn ? [h("span", { class: "dim" }, "to"), tn] : null,
          fl.compensation ? [h("span", { class: "dim" }, "→"), cell(fl.compensation, "", 120)] : null);
        li.setAttribute("aria-label", "failure of " + oneLine(r.s.command) + ": " + oneLine(fl.when) + (fl.event ? ", raises " + oneLine(fl.event) : "") +
          (tn ? (fl.event ? ", delivered to " : ", names the instances ") + targetsLabel(r.s.meta, fl, at) : "") +
          (fl.compensation ? ", compensated by " + oneLine(fl.compensation) : "") + (never ? ", never taken (warning)" : "") + (fm && fm.label ? ", " + fm.label : ""));
      } else put(li, h("span", { class: "dim grow" }, "+ add a step (n)"));
      li.onclick = () => host.selectStep(i);
      ul.append(li);
    }
    ul.setAttribute("aria-activedescendant", "fl-" + W.stepCur);
    if (start > 0) out.push(h("p", { class: "dim small" }, "↑ " + start + " rows earlier"));
    out.push(ul);
    if (end < rows.length) out.push(h("p", { class: "dim small" }, "↓ " + (rows.length - end) + " rows more"));
    const ints = interruptionsBlock(fe);
    if (ints) out.push(...ints);
    // Sources: the flow's, and the cursor's step's (a failure path's are
    // its step's; it has none of its own).
    out.push(h("div", { class: "lane-sources" }, sourcesBlock(fe.f, { head: "Sources of the flow" })));
    const cur = rows[W.stepCur];
    if (cur && cur.s) out.push(h("div", { class: "lane-sources" }, sourcesBlock(cur.s, { head: "Sources of step " + oneLine(cur.s.command, 80) })));
    out.push(...host.run.lines(fe));
    out.push(h("p", { class: "muted small" }, W.focus === "main" ? "n add step · enter edit (step or failure) · F add failure · r rename · d delete · x run · p payloads" : "enter shows the steps: n adds one, enter edits a step or failure, F adds a failure, d deletes · x runs the flow, p its payloads"));
    return out;
  }

  // ---- Analysis and Source ------------------------------------------------------

  function analysisShown(e) {
    const a = W.an.get(e.ref);
    return a && a.gen === P.S.gen ? a : null;
  }

  function analysis(e) {
    const a = analysisShown(e);
    if (!a) return [h("p", { class: "muted", role: "status" }, "Analysing " + oneLine(e.ref) + "…")];
    if (!a.data) return [h("p", { class: "error-text" }, "✖ " + oneLine(((a.problems || [])[0] || {}).message || a.error || "machine analyze failed", 600))];
    const o = a.data;
    const ps = a.problems || [];
    W.anRow = Math.min(W.anRow, Math.max(ps.length - 1, 0));
    const out = [h("p", { class: "mono" }, plural((o.states || []).length, "state") + " · " + (o.unreachable || []).length + " unreachable · " + plural((o.dead_ends || []).length, "dead end"))];
    if (!ps.length) {
      out.push(h("p", { class: "good" }, "✓ No findings: every state is reachable, every non-terminal state has a way out, no guards overlap."));
      return out;
    }
    const ul = h("ul", { id: "fw-analysis", class: "rows lc", role: "listbox", tabindex: "0", "aria-label": "Findings: enter goes to the state or transition", "aria-activedescendant": "fa-" + W.anRow });
    ps.slice(0, 500).forEach((p, i) => {
      const on = i === W.anRow;
      const li = h("li", { role: "option", id: "fa-" + i, "data-index": i, "aria-selected": on ? "true" : "false", class: "row" + (on && W.focus === "main" ? " on" : on ? " sel" : "") },
        h("span", { class: p.severity === "error" ? "err-t" : "warn-t", "aria-label": p.severity }, p.severity === "error" ? "✖" : "⚠"), cell(p.code, "dim"), cell(p.message, "grow", 300));
      li.onclick = () => { W.anRow = i; W.focus = "main"; host.render(); document.getElementById("fw-analysis")?.focus(); };
      ul.append(li);
      if (p.hint) ul.append(h("li", { role: "presentation", class: "cand dim small" }, "fix: " + oneLine(p.hint, 300)));
    });
    out.push(ul, h("p", { class: "muted small" }, "enter goes to the state or transition"));
    return out;
  }
  function analysisEnter() {
    const e = host.machine();
    const a = e ? analysisShown(e) : null;
    const p = a && (a.problems || [])[W.anRow];
    if (!p) return null;
    return host.analysisJump(p);
  }

  function source(e) {
    const ref = e.c.name + "." + e.o.name;
    const s = W.src.get(ref);
    if (!s || s.gen !== P.S.gen) return [h("p", { class: "muted", role: "status" }, "Reading " + oneLine(ref) + "…")];
    if (!s.data) return [h("p", { class: "error-text" }, "✖ " + oneLine(((s.problems || [])[0] || {}).message || s.error || "object show failed", 600))];
    return [h("p", { class: "mono small dim" }, oneLine(s.data.file || "") + " (read-only here: the command bar or Domain edits it)"),
      h("pre", { class: "source", id: "fw-source" }, clean(machineSection(s.data.source || "", e.m.name)))];
  }

  function focusEl() {
    const id = { Diagram: "fw-diagram", Table: "fw-table", Swimlane: "fw-lane", Simulate: "fw-sim", Analysis: "fw-analysis" }[host.shows()];
    return (id && document.getElementById(id)) || null;
  }

  // place positions each diagram option over its box exactly: from the
  // drawn rects of the box's corner cells (a Range over the row's text),
  // so no font's advance or a fallback glyph can shift it. The glyphs that
  // get a cell of their own take the cell width measured on a row.
  function place() {
    const pre = document.querySelector("#f-body .diagram");
    if (!pre) return;
    const stage = pre.closest(".d-stage");
    const rows = pre.querySelectorAll(".d-row");
    const base = stage.getBoundingClientRect();
    for (const li of stage.querySelectorAll(".d-opt")) {
      const x = Number(li.dataset.x);
      const w = Number(li.dataset.w);
      const y = Number(li.dataset.row);
      const h = Number(li.dataset.h);
      const a = rows[Math.max(y, 0)] && cellRect(rows[Math.max(y, 0)], x);
      const b = rows[Math.min(y + h - 1, rows.length - 1)] && cellRect(rows[Math.min(y + h - 1, rows.length - 1)], x + w - 1);
      if (!a || !b) continue;
      li.style.left = a.left - base.left + "px";
      li.style.width = b.right - a.left + "px";
    }
  }

  // after a render: the diagram's options placed, the focused box (or
  // row) scrolled into view.
  function after() {
    if (host.shows() === "Diagram") {
      place();
      const el = document.querySelector("#fw-diagram [aria-selected=true]");
      if (el) el.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  }

  return { body, after, focusEl, analysisEnter };
}
