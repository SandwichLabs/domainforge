// The Domain workspace's Fields tab (domain.js has the workspace): the
// grid, its cursor (per object, anchored by field identity) and the field
// verbs, each one core op through the session's write gate, its target
// captured by identity and resolved again when it fires. D is Domain's
// host (domain.js): its state and helpers, called late (via).
import { h, fill, oneLine, cell } from "./dom.js";
import { problemText } from "./forms.js";
import { WIN, frag, cmd, pick, windowStart, done } from "./session.js";
import { PRIMITIVES } from "./expr.js";
import { via, gated, refused } from "./workspace.js";
import { importOf, importMark } from "./imports.js";

export function cardOf(f) {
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

export function fieldsOf(D) {
  const { S, fieldBy } = D;
  const { selObject, objKey, shared, worst, toast, render, focusMain, target, resolve, gone, openForm, edit, write, doc, nothing, restore } = via(D, ["selObject", "objKey", "shared", "worst", "toast", "render", "focusMain", "target", "resolve", "gone", "openForm", "edit", "write", "doc", "nothing", "restore"]);

  // The Fields cursor is per object: leaving an object keeps its row (by
  // field identity) for when it is selected again.
  function syncField(byIdentity) {
    const so = selObject();
    const fs = so ? so.o.fields || [] : [];
    const key = so ? objKey(so.c, so.o) : "";
    if (key !== S.fieldObj) {
      if (S.fieldObj && S.field.name !== undefined) fieldBy.set(S.fieldObj, S.field);
      S.fieldObj = key;
      S.field = fieldBy.get(key) || { id: "", name: "" };
      S.fieldRow = 0;
      byIdentity = true;
    }
    if (byIdentity) {
      const i = pick(fs, S.field, (f) => frag(f.meta), (f) => f.name, true);
      if (i >= 0) S.fieldRow = i;
    }
    S.fieldRow = Math.min(Math.max(S.fieldRow, 0), Math.max(fs.length - 1, 0));
    const f = fs[S.fieldRow];
    S.field = f ? { id: frag(f.meta), name: f.name, shared: shared(frag(f.meta)) } : { id: "", name: "" };
  }

  // typeMark marks a type into an import: the field is this project's,
  // what it names is the import's, read-only here.
  function typeMark(f) {
    const imp = importOf(doc(), f.type);
    return imp ? [" ", importMark(imp)] : [];
  }

  // fieldsTable is the Fields grid: focusable, with the row under the
  // cursor as its aria-activedescendant (so j/k are announced), and a
  // window of WIN rows that follows the cursor, like the lists.
  function fieldsTable(o) {
    const fs = o.fields || [];
    const machines = o.machines || [];
    const n = fs.length;
    S.fieldWin = windowStart(S.fieldRow, S.fieldWin, n);
    const start = S.fieldWin;
    const end = Math.min(n, start + WIN);
    const head = h("tr", { "aria-rowindex": "1" }, ["Field", "Type", "Req", "Card", "schema.org", "Rules"].map((s) => h("th", { scope: "col" }, s)));
    const rows = fs.slice(start, end).map((f, j) => {
      const i = start + j;
      const on = S.focus === "main" && i === S.fieldRow;
      const sel = i === S.fieldRow;
      const sev = worst([frag(f.meta)]);
      const tr = h("tr", { id: "fr-" + i, "aria-rowindex": String(i + 2), class: (sel ? "sel" : "") + (on ? " on" : ""), "aria-selected": sel ? "true" : "false", "data-field": f.name },
        h("td", {}, cell(f.name, "strong"), f.identity ? h("span", { class: "dim", title: "identity" }, " ◈") : null, sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t" }, sev === "error" ? " ✖" : " ⚠") : null),
        h("td", {}, cell(shownType(f.type)), ...typeMark(f)),
        h("td", { class: "good" }, f.required || f.identity ? "✓" : ""),
        h("td", { class: "dim" }, cardOf(f)),
        h("td", {}, f.custom ? h("span", { class: "strong" }, "custom") : f.schema ? cell(f.schema, "good") : h("span", { class: "dim" }, "—")),
        h("td", { class: "right" }, rulesOf(f, machines)));
      tr.onclick = () => clickField(i);
      tr.ondblclick = gated(D, toast, () => editField());
      return tr;
    });
    // One table element for the session: a dialog opened from the grid
    // gives the focus back to the element it came from, which must still
    // be in the page after the renders the dialog's write caused.
    const table = gridEl;
    table.setAttribute("aria-label", "Fields of " + oneLine(o.name));
    table.setAttribute("aria-rowcount", String(n + 1));
    if (n) table.setAttribute("aria-activedescendant", "fr-" + S.fieldRow);
    else table.removeAttribute("aria-activedescendant");
    fill(table, h("thead", {}, head), h("tbody", {}, rows));
    const out = [];
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "fu-fields" }, "↑ " + start + " earlier");
      up.onclick = () => { S.fieldRow = Math.max(S.fieldWin - WIN, 0); S.fieldWin = S.fieldRow; S.focus = "main"; syncField(false); render(); focusMain(); };
      out.push(up);
    }
    out.push(h("div", { class: "scroll" }, table));
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "fm-fields" }, "↓ " + (n - end) + " more");
      down.onclick = () => { S.fieldRow = Math.min(S.fieldWin + WIN, n - 1); S.fieldWin = S.fieldRow; S.focus = "main"; syncField(false); render(); focusMain(); };
      out.push(down);
    }
    if (!fs.length) out.push(h("p", { class: "muted" }, "No fields yet."));
    const cur = fs[S.fieldRow];
    if (cur) out.push(h("div", { class: "field-sources" }, D.sourcesBlock(cur, { head: "Sources of " + oneLine(cur.name, 80), empty: "None. w (in the table) adds one." })));
    out.push(h("p", { class: "muted small" }, "enter (in the table) or e edits the row · r renames · space toggles Req · J/K move it · d deletes · w sources"));
    return out;
  }

  function clickField(i) {
    S.fieldRow = i;
    S.focus = "main";
    syncField(false);
    render();
    focusMain();
  }

  const gridEl = h("table", { id: "d-grid", role: "grid", tabindex: "0", "aria-readonly": "true", class: "grid fields" });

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
    if (!r) return gone(t);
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
    if (!r) return gone(t);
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
      onSubmit: (v, { initial: was }) => {
        const n = resolve(t);
        if (!n) return gone(t);
        const flags = [];
        const list = v.card.endsWith("*");
        const type = (list ? "list " : "") + v.type.trim();
        if (v.type.trim() !== was.type.trim() || list !== was.card.endsWith("*")) flags.push(["--type", type]);
        const req = v.card.startsWith("1");
        if (req !== was.card.startsWith("1")) flags.push([req ? "--required" : "--required=false"]);
        if (v.identity !== was.identity) flags.push([v.identity ? "--identity" : "--identity=false"]);
        if (v.custom !== was.custom) flags.push([v.custom ? "--custom" : "--custom=false"]);
        if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema.trim()]);
        if (v.enum.replace(/\s/g, "") !== was.enum.replace(/\s/g, "")) flags.push(["--enum", v.enum.split(",").map((s) => s.trim()).filter(Boolean).join(",")]);
        for (const [k, fl] of [["min", "--min"], ["max", "--max"], ["minlen", "--min-length"], ["maxlen", "--max-length"], ["pattern", "--pattern"], ["format", "--format"]]) {
          if (v[k].trim() !== was[k].trim()) flags.push([fl, v[k].trim()]);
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
    if (!r) return gone(t);
    // The Req column shows required || identity: an identity field is
    // always required, so there is nothing to toggle.
    if (r.f.identity) return toast(oneLine(r.ref) + " is an identity field, always required: clear Identity (e) to make it optional");
    const on = !r.f.required;
    const res = await write(cmd(["object", "field", "edit"], [r.ref], [[on ? "--required" : "--required=false"]]));
    if (res.ok) toast(done(oneLine(r.ref) + (on ? " is required" : " is optional"), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  // toggleCustom is Fields' . (the TUI's): mark the field deliberately
  // unmapped, or not (custom also clears a mapping).
  async function toggleCustom() {
    const t = target("field");
    if (!t) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const on = !r.f.custom;
    const res = await write(cmd(["object", "field", "edit"], [r.ref], [[on ? "--custom" : "--custom=false"]]));
    if (res.ok) toast(done(oneLine(r.ref) + (on ? " is custom: deliberately unmapped" : " is no longer custom"), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  async function moveField(d) {
    const t = target("field");
    if (!t) return null;
    if (refused(D, toast)) return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const fs = r.o.fields || [];
    const i = fs.indexOf(r.f);
    const j = i + d;
    if (j < 0 || j >= fs.length) return toast(d < 0 ? "It is the first field" : "It is the last field");
    const res = await write(cmd(["object", "field", "mv"], [r.ref], [[d < 0 ? "--before" : "--after", fs[j].name]]));
    if (res.ok) toast(done("Moved " + oneLine(r.ref), res.problems));
    else if (!res.refused) toast(oneLine(problemText(res.problems)));
    return null;
  }

  return { syncField, fieldsTable, clickField, gridEl, typeSuggestions, newField, editField, toggleRequired, toggleCustom, moveField };
}
