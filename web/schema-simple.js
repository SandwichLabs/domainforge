// Schema in the Simplified layout (docs/playground.md, Simplified layout:
// Schema; board MobileSchema): the query, the mode toggle and the result
// cards are the Search panel's own; a tap on a result opens the type's
// sheet, non-modal, over the results: its breadcrumb, why it matched, and
// for the object Schema was opened for a box per field with its mapping or
// best candidate. "Map N to Object" is one write, schema map OBJ TYPE
// --field F=P …, all or none, one undo step; the line it runs is shown,
// built from the same argv it sends, and sent with the stamp of the
// snapshot the rows were drawn from (--field names fields by name:
// page.changed_since_shown). All props
// (the Properties tab) and Batch suggest are the main pane, behind ‹ Back.
// Nothing here runs in Advanced.
import { h, $, fill, oneLine, cell } from "./dom.js";
import { cmd, cliOf, done, plural, changedSinceShown } from "./session.js";
import { confirm, problemText } from "./forms.js";
import { simple, needs } from "./layout.js";
import { refused } from "./workspace.js";

const FLOOR = 0.6; // suggest's own floor: a candidate this good starts checked
const short = (id) => String(id ?? "").replace(/^schema:/, "");

// schemaSimpleOf: host is Schema's internals (schema.js): SC, P, page, BA,
// forObj, suggestions, term, propRows, isTypeKind, toast, render,
// focusPanel, goneFor, tabs (TYPE_TABS).
export function schemaSimpleOf(host) {
  needs("schema-simple", host, ["SC", "P", "page", "BA", "forObj", "suggestions", "term", "propRows", "isTypeKind", "toast", "render", "focusPanel", "goneFor", "tabs"]);
  const { SC, P, page, BA } = host;
  const wsEl = $("ws-schema");
  const sheet = $("sc-sheet");
  // open: the type the sheet shows, captured by id when it opened (the
  // results may change under it); want: the boxes the user changed, by
  // row (field fragment, name and property: wantKey); shown: what the
  // last draw offered (argv and the snapshot stamp it was drawn from).
  const SS = { open: null, want: new Map(), shown: null, maps: 0 };
  // detail: the main pane is on screen (All props, Batch suggest, or a
  // key that focused it: enter, 2, m's Properties), behind ‹ Back.
  const detail = () => SC.focus === "main" || BA.on;
  const wantKey = (row) => row.fieldId + "\u0000" + row.field + "\u0000" + row.prop;
  const defaultOn = (row) => row.mapped || (row.checkable && !row.identity && row.score !== null && row.score >= FLOOR);
  const checked = (row) => (row.mapped ? true : SS.want.has(wantKey(row)) ? SS.want.get(wantKey(row)) : defaultOn(row));

  // open is a tap on a result: the sheet for it.
  function openType(x) {
    if (!x) return;
    if (!SS.open || SS.open.id !== x.id) SS.want.clear();
    SS.open = { id: x.id, label: x.label || short(x.id), parent: x.parent || "", kind: x.kind || "", why: x };
    render();
    $("sc-sheet-close")?.focus({ preventScroll: true });
  }
  function close() {
    SS.open = null;
    SS.want.clear();
    render();
  }

  // plan is what Map would send now: the rows, the checked ones not yet
  // mapped, the argv. null fields while the suggestions load.
  function plan() {
    const x = SS.open;
    const r = host.forObj();
    if (!x || !r || !host.isTypeKind(x.kind)) return { r, rows: [], picks: [], argv: null, why: !SC.forT ? "none" : !r ? "gone" : "kind" };
    const s = host.suggestions(x.id);
    const show = host.term("show", x.id);
    if (!s || !s.fresh) return { r, rows: [], picks: [], argv: null, why: "loading", s };
    if (!s.data) return { r, rows: [], picks: [], argv: null, why: "failed", s };
    const rows = host.propRows(x.id, show && show.data, s, r).filter((row) => row.field);
    const picks = rows.filter((row) => row.checkable && !row.mapped && checked(row));
    const objNeeds = (r.o.schema || "") !== x.id;
    const argv = picks.length || objNeeds ? cmd(["schema", "map"], [r.ref, x.id], picks.map((row) => ["--field", row.field + "=" + row.prop])) : null;
    return { r, rows, picks, argv, why: "", s, objNeeds };
  }

  // map is Map N to Object: one write, refused when what it would send is
  // not what the sheet showed (the project changed since the last draw).
  async function map() {
    const x = SS.open;
    if (!x) return null;
    if (refused(P, host.toast)) return null;
    const shown = SS.shown;
    const p = plan();
    if (p.why === "gone") return host.goneFor();
    if (p.why === "loading") return host.toast("The mapping suggestions are updating: try again when they land");
    if (!p.argv) return host.toast("Nothing to map: check a field, or the object is mapped to " + oneLine(x.id) + " already");
    if (!shown || cliOf(p.argv) !== shown.cli) {
      render();
      return host.toast("The project changed since the sheet showed this: nothing was changed; look again");
    }
    const cur = p.r.o.schema || "";
    if (cur && cur !== x.id) {
      const yes = await confirm({ title: "Map " + oneLine(p.r.ref) + " to " + oneLine(x.id) + "?", lines: [oneLine(p.r.ref) + " is mapped to " + oneLine(cur) + ".", "Map it to " + oneLine(x.id) + " instead, with the fields checked, in one write?"], action: "Map" });
      if (!yes) return host.toast("Kept " + oneLine(p.r.ref) + " mapped to " + oneLine(cur));
      const now = SS.shown;
      if (SS.open !== x || !now || now.cli !== shown.cli || now.stamp !== shown.stamp) return host.toast("The project changed while asking: nothing was changed; look again");
    }
    SS.maps++;
    // --field names each field by its name (schema map has no other way):
    // the write is aimed at what the rows showed, so it carries the stamp
    // they were drawn from (docs/playground.md, Writes aimed at what was
    // shown): a field removed and made again under its name behind the
    // page refuses it, and the page reloads.
    const res = await P.write(p.argv, { shown: shown.stamp });
    if (res.refused) return null;
    if (changedSinceShown(res)) return host.toast("The project changed since the sheet showed this (another tab, the command bar): nothing was changed; look again");
    if (res.ok) {
      SS.want.clear();
      host.toast(done("Mapped " + oneLine(p.r.ref) + " to " + oneLine(x.id) + (p.picks.length ? " and " + plural(p.picks.length, "field") : ""), res.problems));
    } else host.toast("Can't map: " + oneLine(problemText(res.problems)));
    render();
    return null;
  }

  function sheetBody() {
    const x = SS.open;
    const out = [];
    const tree = host.term("tree", x.id);
    const path = tree && tree.data ? ((tree.data.ancestors || [])[0] || []).map((t) => t.label) : [];
    out.push(h("div", { class: "ts-head" },
      h("h2", { id: "sc-sheet-title" }, oneLine(x.id, 80)),
      h("span", { class: "mono small muted" }, oneLine(path.length ? path.join(" › ") : x.parent, 120))));
    const w = x.why;
    const terms = (w.matched_terms || []).join(", ");
    out.push(h("p", { class: "muted small ts-why" }, terms ? ["Matched on ", h("strong", {}, oneLine(terms, 120)), w.closest_sentence ? ": " : ""] : "", w.closest_sentence ? cell(w.closest_sentence, "", 200) : terms ? "" : (w.keyword_rank ? "keyword #" + w.keyword_rank : "") + (w.semantic_rank ? " semantic #" + w.semantic_rank : "")));
    const p = plan();
    SS.shown = null;
    if (p.why === "none" || p.why === "kind") {
      const show = host.term("show", x.id);
      const props = show && show.data ? (show.data.properties || []).slice(0, 30) : [];
      out.push(h("p", { class: "muted" }, p.why === "kind" ? oneLine(x.id) + " is a " + oneLine(x.kind || "term") + ": objects map to types." : "Open Schema from an object (Domain: Find type, or s) to map it; the type's properties:"));
      if (props.length) out.push(h("ul", { class: "ts-props mono small" }, props.map((q) => h("li", {}, oneLine(q.label || short(q.id), 60)))));
    } else if (p.why === "gone") {
      out.push(h("p", { class: "error-text" }, oneLine(SC.forT.ctxName + "." + SC.forT.name) + " is gone: nothing to map"));
    } else if (p.why === "loading") {
      out.push(h("p", { class: "muted" }, "Reading the mapping suggestions (schema suggest " + oneLine(p.r.ref) + " --type " + oneLine(x.id) + ")…"));
    } else if (p.why === "failed") {
      out.push(h("p", { class: "error-text" }, "No mapping suggestions: " + oneLine(problemText(p.s.problems) || p.s.error)));
    } else {
      const list = h("ul", { class: "ts-rows", "aria-label": "Fields of " + oneLine(p.r.ref) });
      p.rows.forEach((row, i) => {
        const box = h("input", { type: "checkbox", id: "ts-box-" + i, "data-field": row.field });
        box.checked = checked(row);
        box.disabled = !row.checkable || row.mapped;
        box.onchange = () => {
          if (P.busy()) {
            box.checked = !box.checked; // put back: ignored, counted
            P.ignoreOne();
            return;
          }
          SS.want.set(wantKey(row), box.checked);
          render();
        };
        const what = row.mapped ? "mapped" : row.custom ? "custom" : row.prop ? (row.score !== null ? Math.round(row.score * 100) + "%" : "") : "no candidate";
        list.append(h("li", {}, h("label", { class: "ts-row", for: "ts-box-" + i }, box,
          cell(row.prop ? short(row.prop) : "—", "strong grow", 60), h("span", { class: "muted" }, "→ " + oneLine(row.field, 60)), h("span", { class: "dim small" }, " " + what))));
      });
      if (!p.rows.length) list.append(h("li", { class: "muted" }, "No fields to map."));
      out.push(list);
      if (p.argv) {
        SS.shown = { cli: cliOf(p.argv), stamp: (P.S.snap && P.S.snap.stamp) || "" };
        out.push(h("div", { class: "mono small runs", id: "ts-runs" }, "Runs: " + SS.shown.cli));
      }
    }
    const n = p.picks.length;
    const name = p.r ? oneLine(p.r.o.name, 40) : "";
    const mb = h("button", { type: "button", class: "btn primary grow", id: "ts-map", "data-write": "", "data-n": String(n) },
      p.argv ? (n ? "Map " + n + " to " + name : "Map " + name + " to " + oneLine(short(x.id), 40)) : "Map");
    mb.disabled = !p.argv || !!P.blocked();
    mb.dataset.off = p.argv ? "0" : "1"; // the frame's decorate keeps it off
    mb.onclick = () => map();
    const all = h("button", { type: "button", class: "btn", id: "ts-all" }, "All props");
    all.onclick = () => {
      const i = SC.res.findIndex((y) => y.id === x.id);
      if (i < 0) return host.toast(oneLine(x.id) + " is no longer in the results: search for it again");
      SC.cur = i;
      SC.sel = x.id;
      SC.tab.type = host.tabs.indexOf("Properties");
      host.focusPanel("main");
      return null;
    };
    out.push(h("div", { class: "actions ts-actions" }, mb, all));
    return out;
  }

  // render draws the sheet and marks what the CSS shows (the results, or
  // the main pane behind ‹ Back).
  function render() {
    const on = simple();
    // Kept in Advanced too (the CSS reads it only in Simplified), so a flip
    // to Simplified draws the focused pane at once, never hides it first.
    wsEl.dataset.detail = detail() ? "1" : "0";
    if (!on || !SS.open || detail() || page.workspace !== "schema") {
      sheet.hidden = true;
      return;
    }
    sheet.hidden = false;
    const keep = document.activeElement && sheet.contains(document.activeElement) ? document.activeElement.id : "";
    const head = h("div", { class: "ts-grip" }, h("span", { class: "grip", "aria-hidden": "true" }),
      h("button", { type: "button", class: "btn plain small", id: "sc-sheet-close", "aria-label": "Close the type sheet" }, "✕"));
    head.querySelector("button").onclick = close;
    fill(sheet, head, ...sheetBody());
    if (keep && $(keep)) $(keep).focus({ preventScroll: true });
  }

  $("sc-back").addEventListener("click", () => {
    if (BA.on) BA.toggle();
    host.focusPanel("search");
  });
  $("sc-batch-open").addEventListener("click", () => {
    if (!BA.on) BA.toggle();
    host.focusPanel("main");
  });

  return {
    render,
    openType,
    close,
    reset() {
      SS.open = null;
      SS.want.clear();
      SS.shown = null;
    },
    state: () => ({ open: SS.open ? SS.open.id : "", detail: detail(), shown: SS.shown ? SS.shown.cli : "", maps: SS.maps, n: SS.open ? plan().picks.length : 0 }),
  };
}
