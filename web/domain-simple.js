// The Domain workspace in the Simplified layout (docs/playground.md,
// Simplified layout: Domain): the same workspace, state and verbs drawn
// as the canvas's phone and tablet boards (MobileDomain, MobileObject,
// TabletPortrait, DesktopSimplified). Nothing here runs in Advanced.
//
// - Where a phone is (data-pane="drill", below 744 px) follows the
//   workspace's own focus: a list (contexts, objects, terms, reqs) or the
//   detail ("main"), so the keys (1–4, enter, esc) and a problem's jump
//   move it too. A tap on a context opens its objects, on an object, term
//   or requirement its detail; Back goes up. From 744 px (split) the list
//   is beside the detail.
// - The object's views are Fields, Lifecycle, Rules and Sources first,
//   then the rest; Rules and Sources are Simplified's only (S.stab), so
//   Advanced, which never reads S.stab, shows its own tab as before.
// - Fields are cards; a tap opens the field's edit sheet: one
//   object field edit with only what changed, refused when the field
//   changed since the sheet opened (another tab, the command bar); the
//   write names the field by its meta URI (its identity), so no shown
//   stamp is sent.
import { h, $, fill, oneLine, cell } from "./dom.js";
import { frag, cmd, cliOf, WIN, windowStart, plural } from "./session.js";
import { openForm } from "./forms.js";
import { via, gated } from "./workspace.js";
import { cardOf } from "./domain-fields.js";
import { simple, drill, needs } from "./layout.js";
import { importOf, importMark } from "./imports.js";

// The object's views in Simplified, in the boards' order.
const SIMPLE_OBJECT_TABS = ["Fields", "Lifecycle", "Rules", "Sources", "Overview", "Relations", "Trace", "Source"];
const OWN = new Set(["Rules", "Sources"]); // not Advanced's TABS.object
const NEW_LABEL = new Map([["contexts", "+ New context"], ["objects", "+ New object"], ["terms", "+ New term"], ["reqs", "+ New requirement"]]);
const CARDS = [["1", "1"], ["0..1", "0..1"], ["1..*", "1..*"], ["0..*", "0..*"]];


export function simpleOf(D) {
  // D's values; its functions are assigned later and bound through via.
  needs("domain-simple", D, ["S", "TABS", "P", "page", "ctx"]);
  const { S, TABS } = D;
  const { selected, selKind, focusPanel, toast, render, target, resolve, gone, edit, nothing, doc, worst, clickField, findSchema, newItem, editField, renameItem, typeSuggestions, sourcesBlock, editSources, importedCount } = via(D);
  const wsEl = $("ws-domain");
  S.stab = ""; // Simplified's own object view (Rules, Sources), or none
  // Any choice of an Advanced view for the object (a jump to Lifecycle
  // from Flows, Overview from Rules, a quick fix) wins over S.stab: every
  // assignment to S.tab.object clears it.
  {
    let object = S.tab.object;
    Object.defineProperty(S.tab, "object", {
      enumerable: true,
      get: () => object,
      set: (v) => {
        object = v;
        S.stab = "";
      },
    });
  }

  // gate runs a write's opener only when the session would take a write.
  const gate = (fn) => gated(D, toast, fn);

  // level is the list on screen (and whether the detail is).
  const level = () => (S.focus === "main" ? S.last : S.focus);

  // sync marks what is on screen; the CSS keys on it (render calls it).
  function sync() {
    wsEl.dataset.show = level();
    wsEl.dataset.detail = S.focus === "main" ? "1" : "0";
    if (!simple()) return;
    crumbs();
    const d = doc();
    // The imported terms (a disk project's imports, read-only) count too.
    const imported = importedCount();
    $("d-to-terms").textContent = "Language · " + d.glossary.length + (imported ? " + " + imported + " imported" : "");
    $("d-to-reqs").textContent = "Requirements · " + d.requirements.length;
    // The floating button adds to the list on screen (an object needs its
    // context).
    const lv = level();
    const fab = $("d-new");
    fab.textContent = NEW_LABEL.get(lv) || "+ New";
    fab.hidden = (drill() && S.focus === "main") || (lv === "objects" && !selected("contexts")) || !D.page.project;
  }

  // crumbs is the way back: the list above the one shown (or, from the
  // detail, its list), and where it is.
  function crumbs() {
    const el = $("d-crumbs");
    const c = selected("contexts");
    const lv = level();
    const back = (label, to) => {
      const b = h("button", { type: "button", class: "btn plain crumb", id: "d-back" }, "‹ " + label);
      b.onclick = () => focusPanel(to);
      return b;
    };
    const here = (t) => h("span", { class: "muted crumb-here" }, "/ " + t);
    const out = [];
    if (drill() && S.focus === "main") {
      const k = selKind();
      if (k === "object" && c) out.push(back(oneLine(c.name, 40), "objects"));
      else if (k === "context") out.push(back("Objects", "objects"));
      else if (k === "term") out.push(back("Language", "terms"));
      else if (k === "req") out.push(back("Requirements", "reqs"));
      else out.push(back("Contexts", "contexts"));
    } else if (lv !== "contexts") {
      out.push(back("Contexts", "contexts"));
      if (lv === "objects" && c) {
        out.push(here(oneLine(c.name, 40)));
        const about = h("button", { type: "button", class: "btn plain crumb", id: "d-about" }, "About");
        about.onclick = () => {
          S.last = "contexts";
          focusPanel("main");
        };
        out.push(about);
      }
    }
    fill(el, ...out);
    el.hidden = out.length === 0;
  }

  // clicked: a row was tapped (domain.js's clickRow selected it): a
  // context opens its objects, anything else its detail.
  function clicked(p) {
    if (!simple()) return false;
    focusPanel(p === "contexts" ? "objects" : "main");
    return true;
  }

  // The object's views.
  function tabNames(k) {
    return simple() && k === "object" ? SIMPLE_OBJECT_TABS : TABS[k];
  }
  function tabName(k) {
    if (simple() && k === "object" && OWN.has(S.stab)) return S.stab;
    return TABS[k][Math.min(S.tab[k], TABS[k].length - 1)];
  }
  function setTab(k, name) {
    if (OWN.has(name)) {
      S.stab = name;
      return;
    }
    S.stab = "";
    S.tab[k] = Math.max(TABS[k].indexOf(name), 0);
  }
  // cycle is [ and ] over the views shown.
  function cycle(k, d) {
    const names = tabNames(k);
    const i = names.indexOf(tabName(k));
    setTab(k, names[(Math.max(i, 0) + (d > 0 ? 1 : names.length - 1)) % names.length]);
  }

  // ---- the object's views -------------------------------------------

  function rulesBody(o) {
    const rs = o.rules || [];
    if (!rs.length) return h("p", { class: "muted" }, "No rules yet: More › Rules adds one (n there).");
    return h("ul", { class: "cards" }, rs.map((r) => {
      const sev = worst([frag(r.meta)]);
      const b = h("button", { type: "button", class: "btn plain card rule-card", "data-rule": r.id || "" },
        h("span", { class: "card-name" }, oneLine(r.id || "", 40), sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t" }, sev === "error" ? " ✖" : " ⚠") : null),
        h("span", { class: "card-sub mono" }, oneLine(r.expression || r.description || "", 200)),
        h("span", { class: "card-meta muted" }, plural((r.tests || []).length, "case") + " · opens in Rules"));
      b.onclick = () => {
        if (!D.ctx.rulesProblem || !D.ctx.rulesProblem({ uri: r.meta && r.meta.uri, code: "", message: "", severity: "info" })) toast("This rule is not in Rules' snapshot yet: try again");
      };
      return h("li", {}, b);
    }));
  }

  function sourcesBody(o) {
    const b = h("button", { type: "button", class: "btn", id: "d-edit-sources" }, "Edit sources");
    b.onclick = gate(() => editSources());
    return [...sourcesBlock(o, { empty: "None yet: Edit sources adds a citation, a link or a place in the code." }), h("div", { class: "actions" }, b)];
  }

  function shownType(t) {
    t = (t || "").replace(/^list /, "");
    return t.startsWith("ref ") ? "→ " + t.slice(4) : t;
  }

  // fieldCards is Fields as cards (windowed like the grid); a tap opens
  // the edit sheet.
  function fieldCards(o) {
    const fs = o.fields || [];
    const n = fs.length;
    S.fieldWin = windowStart(S.fieldRow, S.fieldWin, n);
    const start = S.fieldWin;
    const end = Math.min(n, start + WIN);
    const out = [];
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "fu-cards" }, "↑ " + start + " earlier");
      up.onclick = () => { S.fieldRow = Math.max(start - WIN, 0); S.fieldWin = S.fieldRow; render(); };
      out.push(up);
    }
    const machines = o.machines || [];
    const cards = fs.slice(start, end).map((f, j) => {
      const i = start + j;
      const sev = worst([frag(f.meta)]);
      const req = f.required || f.identity;
      const flags = [req ? "REQ" : "", cardOf(f), machines.some((m) => m.field === f.name) ? "lifecycle" : ""].filter(Boolean).join(" · ");
      const b = h("button", { type: "button", class: "btn plain card fcard" + (i === S.fieldRow ? " sel" : ""), id: "fc-" + i, "data-field": f.name },
        h("span", { class: "card-name mono" }, cell(f.name, "strong", 80), " ", h("span", { class: "muted" }, oneLine(shownType(f.type), 60)),
          importOf(doc(), f.type) ? [" ", importMark(importOf(doc(), f.type))] : null,
          f.identity ? h("span", { class: "dim", title: "identity" }, " ◈") : null),
        h("span", { class: "card-sub mono " + (f.schema ? "good" : "muted") }, f.custom ? "custom" : f.schema ? "⇄ " + oneLine(f.schema, 60) : "not mapped"),
        h("span", { class: "card-meta mono" }, flags, sev ? h("span", { class: "badge " + sev }, sev === "error" ? "✖" : "⚠") : null));
      b.onclick = () => {
        clickField(i);
        gate(() => fieldSheet())();
      };
      return h("li", {}, b);
    });
    out.push(h("ul", { class: "cards fcards", "aria-label": "Fields of " + oneLine(o.name) }, cards));
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "fm-cards" }, "↓ " + (n - end) + " more");
      down.onclick = () => { S.fieldRow = Math.min(end, n - 1); S.fieldWin = S.fieldRow; render(); };
      out.push(down);
    }
    if (!n) out.push(h("p", { class: "muted" }, "No fields yet."));
    const add = h("button", { type: "button", class: "btn", id: "d-add-field" }, "+ Add field");
    add.onclick = gate(() => { S.focus = "main"; return newItem(); });
    out.push(h("div", { class: "actions" }, add));
    // The lifecycle strip (tablet and wider): the first machine's states.
    const m = machines[0];
    if (m) {
      const st = m.states || [];
      out.push(h("div", { class: "lc-strip", "aria-label": "Lifecycle" },
        h("div", { class: "assist-head" }, h("span", { class: "grow" }, "Lifecycle · " + oneLine(m.field || m.name, 40)), h("span", {}, plural(st.length, "state"))),
        h("div", { class: "lc-states" }, st.slice(0, 60).map((s) => h("span", { class: "lc-state" + (s.initial ? " init" : "") + (s.terminal ? " end" : "") }, (s.initial ? "▸ " : s.terminal ? "◉ " : "") + oneLine(s.name, 40))))));
    }
    return out;
  }

  function body(k, tab, x) {
    if (!simple() || k !== "object") return null;
    if (tab === "Fields") return fieldCards(x);
    if (tab === "Rules") return rulesBody(x);
    if (tab === "Sources") return sourcesBody(x);
    return null;
  }

  // ---- the field's edit sheet -----------------------------------------

  const shape = (f) => JSON.stringify([f.type || "", !!f.required, !!f.identity, f.schema || "", !!f.custom]);

  // segmented is the cardinality: four buttons, one pressed.
  function segmented(value) {
    let v = value;
    const group = h("div", { role: "group", class: "seg card-seg", tabindex: "-1" });
    const draw = () => { for (const b of group.children) b.setAttribute("aria-pressed", String(b.dataset.v === v)); };
    for (const [val, label] of CARDS) {
      const b = h("button", { type: "button", class: "btn", "data-v": val }, label);
      b.onclick = () => {
        v = val;
        draw();
        group.dispatchEvent(new Event("input", { bubbles: true }));
      };
      group.append(b);
    }
    draw();
    return {
      input: group, el: group, value: () => v,
      // set changes the value from the Required box (no input event: the
      // box's own is the form's).
      set(x) {
        v = x;
        draw();
      },
    };
  }

  // flagsOf is the one object field edit's flags: only what changed. An
  // identity field is always required: its Required is never sent.
  function flagsOf(v, was, identity) {
    const flags = [];
    const list = v.card.endsWith("*");
    if (v.type.trim() !== was.type.trim() || list !== was.card.endsWith("*")) flags.push(["--type", (list ? "list " : "") + v.type.trim()]);
    const req = v.card.startsWith("1");
    if (!identity && req !== was.card.startsWith("1")) flags.push([req ? "--required" : "--required=false"]);
    if (v.custom !== was.custom) flags.push([v.custom ? "--custom" : "--custom=false"]);
    if (v.schema.trim() !== was.schema.trim()) flags.push(["--schema", v.schema.trim()]);
    return flags;
  }

  function fieldSheet() {
    const t = target("field");
    if (!t || t.kind !== "field") return null;
    const r = resolve(t);
    if (!r) return gone(t);
    const f = r.f;
    // What the sheet shows, captured: a change to it since is refused.
    const cap = { shape: shape(f), uri: (f.meta && f.meta.uri) || "" };
    const card = segmented(cardOf(f));
    // An identity field is required, fixed: only 1 and 1..* are offered.
    if (f.identity) for (const b of card.el.children) if (!b.dataset.v.startsWith("1")) b.disabled = true;
    const handle = openForm({
      title: "Edit field " + oneLine(r.ref), cls: "field-sheet",
      fields: [
        { name: "type", label: "Type", value: (f.type || "").replace(/^list /, ""), suggest: typeSuggestions(r.c) },
        { name: "card", label: "Cardinality", type: "custom", widget: card },
        // Required is the cardinality's lower bound (1, 1..*), kept in step.
        { name: "req", label: f.identity ? "Required (an identity field always is)" : "Required", type: "checkbox", value: cardOf(f).startsWith("1") },
        { name: "schema", label: "schema.org property", value: f.schema || "", hint: "schema:orderDate; empty clears" },
        { name: "custom", label: "Custom: deliberately unmapped", type: "checkbox", value: !!f.custom },
      ],
      onSubmit: (v, { initial: was }) => {
        const n = resolve(t);
        if (!n) return gone(t) || { error: oneLine(r.ref) + " is gone (removed or changed since the sheet opened): nothing was changed" };
        // The sheet shows (and its Runs: line names) r.ref: a field, object
        // or context renamed since is a change too, never written under
        // the new name unseen.
        if (n.ref !== r.ref) {
          render();
          const why = oneLine(r.ref) + " is " + oneLine(n.ref) + " now (renamed since this sheet opened): nothing was changed; close it and look again";
          toast(why);
          return { error: why };
        }
        if (shape(n.f) !== cap.shape) {
          render();
          return { error: oneLine(n.ref) + " changed since this sheet opened (another tab or the command bar): nothing was changed; close it and look again" };
        }
        const flags = flagsOf(v, was, !!f.identity);
        if (!flags.length) return nothing();
        // The field has an identity: the write names it by its meta URI,
        // which core resolves by that identity (a field removed and made
        // again under its name behind the page is gone, exit 3), so it
        // sends no shown stamp (docs/playground.md, Writes aimed at what
        // was shown). A field without one (no meta yet) is named by its
        // name under the stamp it was shown with.
        const uri = (n.f.meta && n.f.meta.uri) || "";
        if (uri && uri !== cap.uri) return { error: oneLine(n.ref) + " is another field now (made again since this sheet opened): nothing was changed; close it and look again" };
        if (uri) return edit(cmd(["object", "field", "edit"], [uri], flags), null);
        return edit(cmd(["object", "field", "edit"], [n.ref], flags), null, { shown: (D.P.S.snap && D.P.S.snap.stamp) || "" });
      },
    });
    // The mapping hint, the line it will run, and the rest of the field.
    const form = handle.el.querySelector("form");
    const err = form.querySelector("[role=alert]");
    const runs = h("div", { class: "mono small runs", id: "fs-runs" });
    const update = () => {
      const flags = flagsOf(handle.values(), handle.initial, !!f.identity);
      runs.textContent = flags.length ? "Runs: " + cliOf(cmd(["object", "field", "edit"], [r.ref], flags)) : "Nothing changed yet";
    };
    // Required and the cardinality follow each other.
    const reqBox = handle.inputs.req;
    if (f.identity) reqBox.disabled = true;
    reqBox.addEventListener("change", () => {
      const c = card.value();
      const list = c.endsWith("*");
      card.set(reqBox.checked ? (list ? "1..*" : "1") : list ? "0..*" : "0..1");
    });
    card.el.addEventListener("input", () => { reqBox.checked = card.value().startsWith("1"); });
    const extras = [];
    if (!f.schema && !f.custom) {
      const find = h("button", { type: "button", class: "btn small", id: "fs-find" }, "Find type");
      find.onclick = () => {
        handle.close();
        findSchema();
      };
      extras.push(h("div", { class: "map-warn" }, h("span", { class: "grow" }, h("strong", {}, "⚠ No schema.org mapping. "), "Custom fields are fine; Schema finds a type for the object and its fields."), find));
    }
    // Rename… and All properties… act on the sheet's field: resolved again
    // by identity and put under the cursor first (a reload since may have
    // moved the cursor to a neighbour); gone, nothing opens.
    const onField = (fn) => () => {
      handle.close();
      const n = resolve(t);
      if (!n) return gone(t);
      const i = (n.o.fields || []).indexOf(n.f);
      S.fieldRow = i;
      S.field = { id: frag(n.f.meta), name: n.f.name, shared: D.P.shared(frag(n.f.meta)) };
      S.focus = "main";
      render();
      const now = target("field");
      const at = now && resolve(now);
      if (!at || at.f !== n.f) return gone(t);
      return fn();
    };
    const all = h("button", { type: "button", class: "btn plain small", id: "fs-all" }, "All properties…");
    all.onclick = onField(() => editField());
    // The name is its own op (object field rename, references follow), so
    // Save stays one write: Rename… opens its form.
    const ren = h("button", { type: "button", class: "btn plain small", id: "fs-rename" }, "Rename…");
    ren.onclick = onField(() => renameItem());
    extras.push(runs, h("div", { class: "fs-more" }, ren, all));
    for (const x of extras) form.insertBefore(x, err);
    form.addEventListener("input", update);
    form.addEventListener("change", update);
    update();
    return null;
  }

  // jumped: a jump (the problems list, the palette) lands on the detail.
  function jumped() {
    if (simple() && S.focus !== "main" && selKind()) S.focus = "main";
  }

  // Wiring: the entries, the floating button.
  $("d-to-terms").addEventListener("click", () => focusPanel("terms"));
  $("d-to-reqs").addEventListener("click", () => focusPanel("reqs"));
  $("d-new").addEventListener("click", gate(() => {
    S.focus = level();
    render(); // the toolbar and the list follow the focus before the form opens
    return newItem();
  }));

  return { sync, clicked, tabNames, tabName, setTab, cycle, body, fieldSheet, jumped, level };
}
