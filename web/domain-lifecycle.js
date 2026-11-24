// The Domain workspace's Lifecycle tab (domain.js has the workspace; the
// TUI's behaviour.go): its rows, the cursor anchored by row key, the row
// targets captured by identity, and the verbs, which are the shared
// lifecycle editor's (lifecycle.js). D is Domain's host (domain.js): its
// state and helpers, called late (via).
import { h, put, fill, oneLine, cell } from "./dom.js";
import { confirm } from "./forms.js";
import { WIN, frag, cmd, cliOf, windowStart } from "./session.js";
import { lifecycleEditor, trKey, effectsCells, effectsList, effectsOf, effectsLine } from "./lifecycle.js";
import { act, via } from "./workspace.js";

export function lifecycleOf(D) {
  const { S } = D;
  const { selObject, objKey, shared, worst, problemsFor, problemList, inLc, target, resolve, gone, label, toast, render, focusMain, quietFocus, focusSelection, openForm, edit, write, doc, removalLines } = via(D, ["selObject", "objKey", "shared", "worst", "problemsFor", "problemList", "inLc", "target", "resolve", "gone", "label", "toast", "render", "focusMain", "quietFocus", "focusSelection", "openForm", "edit", "write", "doc", "removalLines"]);

  // lcRows are the selected object's Lifecycle rows: per machine its row,
  // its states, an add row, its transitions, an add row; then the row that
  // adds a lifecycle.
  function lcRows(o) {
    const out = [];
    if (!o) return out;
    for (const m of o.machines || []) {
      out.push({ kind: "machine", key: "m:" + m.name, m });
      for (const st of m.states || []) out.push({ kind: "state", key: "s:" + m.name + "/" + st.name, m, s: st });
      out.push({ kind: "+s", key: "+s:" + m.name, m });
      for (const t of m.transitions || []) out.push({ kind: "transition", key: "t:" + m.name + "/" + trKey(t), m, tr: t });
      out.push({ kind: "+t", key: "+t:" + m.name, m });
    }
    out.push({ kind: "+m", key: "+m" });
    return out;
  }
  function lcRowNow() {
    const so = selObject();
    return so ? lcRows(so.o)[S.lcRow] || null : null;
  }
  // syncLc keeps the Lifecycle cursor on its row: by key after a reload
  // (byKey), else where it moved; another object starts at the top.
  function syncLc(byKey) {
    const so = selObject();
    const rows = so ? lcRows(so.o) : [];
    const key = so ? objKey(so.c, so.o) : "";
    if (key !== S.lcObj) {
      S.lcObj = key;
      S.lcRow = 0;
      S.lcWin = 0;
      S.lcSel = "";
      byKey = false;
    }
    if (byKey && S.lcSel) {
      const i = rows.findIndex((r) => r.key === S.lcSel);
      if (i >= 0) S.lcRow = i;
    }
    S.lcRow = Math.min(Math.max(S.lcRow, 0), Math.max(rows.length - 1, 0));
    S.lcSel = rows[S.lcRow] ? rows[S.lcRow].key : "";
  }
  // lcSelect puts the cursor on what a write made, by key.
  const lcSelect = (key) => {
    S.lcSel = key;
    syncLc(true);
  };

  // lcTarget captures a Lifecycle row by identity: the object (as Schema's
  // for: does), the machine, and the state or transition (fragment and
  // name; a transition's name is From:Event:To). An add row of a machine
  // is the machine; the add-a-lifecycle row is the object.
  function lcTarget(row) {
    const so = selObject();
    if (!row || !so) return null;
    if (row.kind === "+m") return target("object");
    const obj = D.P.objectOf(so.c, so.o);
    const cap = (x, name) => ({ id: frag(x.meta), name, shared: shared(frag(x.meta)) });
    const t = { kind: "machine", obj, mach: cap(row.m, row.m.name), row: row.kind };
    if (row.kind === "state") return { ...t, kind: "state", el: cap(row.s, row.s.name) };
    if (row.kind === "transition") return { ...t, kind: "transition", el: cap(row.tr, trKey(row.tr)) };
    return t;
  }

  // The Lifecycle tab (W5, the TUI's behaviour.go): one persistent
  // listbox (like the Fields grid, so a dialog opened from it gives the
  // focus back to it) whose aria-activedescendant is the row under the
  // cursor; rows are 44 px options, windowed like the lists. ✖/⚠ mark a
  // row validate has problems with (by URI fragment), and the cursor row's
  // problems show under the list.
  const lcEl = h("ul", { id: "d-lc", role: "listbox", tabindex: "0", class: "list rows lc" });
  const sevMark = (meta) => {
    const sev = worst([frag(meta)]);
    return sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t", title: sev, "aria-label": sev }, sev === "error" ? "✖" : "⚠") : null;
  };
  function lcRowEl(r, i, sel, on) {
    const li = h("li", { role: "option", id: "lc-" + i, "data-lc": r.key, "data-index": i, "aria-selected": sel ? "true" : "false", class: "row lc-" + r.kind.replace("+", "add-") + (on ? " on" : "") + (sel ? " sel" : "") });
    switch (r.kind) {
      case "machine": {
        put(li, h("span", { class: "glyph", "aria-hidden": "true" }, "⟳"), cell(r.m.name, "strong"),
          r.m.field ? h("span", { class: "dim" }, " field " + oneLine(r.m.field, 60)) : null,
          r.m.description ? cell(" · " + r.m.description, "dim grow", 120) : h("span", { class: "grow" }), sevMark(r.m.meta));
        li.setAttribute("aria-label", "machine " + oneLine(r.m.name) + (r.m.field ? ", on field " + oneLine(r.m.field) : ""));
        break;
      }
      case "state": {
        const st = r.s;
        const mark = st.initial ? "▶" : st.terminal ? "■" : "";
        put(li, h("span", { class: "glyph " + (st.initial ? "init" : st.terminal ? "term" : ""), "aria-hidden": "true" }, mark), cell(st.name, "strong"),
          st.initial ? h("span", { class: "dim" }, "initial") : null, st.terminal ? h("span", { class: "dim" }, "terminal") : null,
          st.description ? cell(st.description, "dim grow", 120) : h("span", { class: "grow" }), sevMark(st.meta));
        li.setAttribute("aria-label", "state " + oneLine(st.name) + (st.initial ? ", initial" : "") + (st.terminal ? ", terminal" : ""));
        break;
      }
      case "transition": {
        const t = r.tr;
        put(li, sevMark(t.meta) || h("span", { class: "glyph", "aria-hidden": "true" }),
          cell(t.from, "strong"), h("span", { class: "dim" }, "—"), cell(t.event || "", "ev"), h("span", { class: "dim" }, "→"), cell(t.to, "strong"),
          t.command ? h("span", { class: "dim" }, "(" + oneLine(t.command, 60) + ")") : null,
          t.guard ? h("span", { class: "grow guard mono" }, h("span", { class: "dim" }, "if "), cell(t.guard, "", 200)) : h("span", { class: "grow" }),
          effectsCells(t, problemsFor([frag(t.meta)])));
        const eff = effectsOf(t);
        li.setAttribute("aria-label", "transition " + oneLine(t.from) + " to " + oneLine(t.to) + " on " + oneLine(t.event || "") + (t.guard ? ", if " + oneLine(t.guard, 200) : "") + (eff.length ? ", sets " + oneLine(effectsLine(eff), 300) : ""));
        break;
      }
      case "+s": put(li, h("span", { class: "dim grow" }, "+ add a state (n)")); break;
      case "+t": put(li, h("span", { class: "dim grow" }, "+ add a transition (n)")); break;
      default: put(li, h("span", { class: "dim grow" }, "+ add a lifecycle (n)"));
    }
    li.onclick = () => {
      S.lcRow = i;
      S.focus = "main";
      syncLc(false);
      render();
      quietFocus(lcEl);
    };
    return li;
  }

  function lifecycle(o) {
    const rows = lcRows(o);
    const n = rows.length;
    const focused = inLc();
    S.lcWin = windowStart(S.lcRow, S.lcWin, n);
    const start = S.lcWin;
    const end = Math.min(n, start + WIN);
    const els = [];
    for (let i = start; i < end; i++) {
      const r = rows[i];
      const prev = rows[i - 1];
      // Section heads: the machine's States and Transitions.
      const first = i === start || !prev;
      if ((r.kind === "state" || r.kind === "+s") && (first || prev.kind === "machine")) els.push(h("li", { role: "presentation", class: "lc-head dim" }, "States"));
      if ((r.kind === "transition" || r.kind === "+t") && (first || prev.kind === "+s")) els.push(h("li", { role: "presentation", class: "lc-head dim" }, "Transitions"));
      els.push(lcRowEl(r, i, i === S.lcRow, focused && i === S.lcRow));
    }
    lcEl.setAttribute("aria-label", "Lifecycle of " + oneLine(o.name));
    if (n) lcEl.setAttribute("aria-activedescendant", "lc-" + S.lcRow);
    else lcEl.removeAttribute("aria-activedescendant");
    fill(lcEl, els);
    const out = [];
    if (!(o.machines || []).length) out.push(h("p", { class: "muted" }, "No lifecycle yet: its states and the events that move between them."));
    if (start > 0) {
      const up = h("button", { type: "button", class: "btn plain more", id: "lu-lc" }, "↑ " + start + " earlier");
      up.onclick = () => { S.lcRow = Math.max(S.lcWin - WIN, 0); S.lcWin = S.lcRow; S.focus = "main"; syncLc(false); render(); focusMain(); };
      out.push(up);
    }
    out.push(lcEl);
    if (end < n) {
      const down = h("button", { type: "button", class: "btn plain more", id: "lm-lc" }, "↓ " + (n - end) + " more");
      down.onclick = () => { S.lcRow = Math.min(S.lcWin + WIN, n - 1); S.lcWin = S.lcRow; S.focus = "main"; syncLc(false); render(); focusMain(); };
      out.push(down);
    }
    // The cursor row's problems (the TUI's strip).
    const r = rows[S.lcRow];
    const meta = r && (r.tr || r.s || (r.kind === "machine" && r.m) || null);
    const ps = meta ? problemsFor([frag(meta.meta)]) : [];
    // The cursor transition's effects, one per line (the row shows them cut).
    if (r && r.kind === "transition" && effectsOf(r.tr).length) out.push(h("div", { class: "lc-effects" }, h("p", { class: "dim small" }, "Effects of " + oneLine(trKey(r.tr), 200) + " (e edits them)"), effectsList(r.tr, ps, "lc-effects")));
    if (ps.length) out.push(h("div", { class: "lc-problems" }, problemList(ps.slice(0, 3))));
    // The cursor's machine or transition's sources (a state has none).
    const src = r && (r.kind === "transition" ? r.tr : r.m && r.kind !== "state" ? r.m : null);
    if (src) out.push(h("div", { class: "lc-sources" }, D.sourcesBlock(src, { head: "Sources of " + (r.kind === "transition" ? oneLine(trKey(r.tr), 120) : "machine " + oneLine(r.m.name, 80)), empty: "None. w adds one." })));
    out.push(h("p", { class: "muted small" }, focused
      ? "n add · enter on a state: a transition from it · c guard · e effects · I/T initial/terminal · r rename · d remove · w sources · u undo"
      : "enter focuses the lifecycle: n adds, I/T mark initial/terminal, c edits a guard, e its effects, d removes"));
    return out;
  }

  // The lifecycle editor's verbs (lifecycle.js), on the row under the
  // cursor: each captures its target by identity now and re-resolves it
  // when it fires.
  const LC = lifecycleEditor({
    bridge: D.bridge, page: D.page, doc, openForm, confirm, edit, write, toast, resolve, gone, label, removalLines, shared,
    get recent() { return S.recent; },
    removed: () => focusSelection(),
  });
  // lcSel is where a verb's write puts the cursor (by key, in the machine
  // the verb captured; a machine renamed meanwhile is followed by name).
  function lcSel(t) {
    const mach = () => (resolve(t) || {}).m?.name || t.mach.name;
    return {
      added: (name) => lcSelect("+s:" + name),
      machine: (name) => lcSelect("m:" + name),
      state: (name) => lcSelect("s:" + mach() + "/" + name),
      transition: (key) => lcSelect("t:" + mach() + "/" + key),
    };
  }
  function lcNew(enter = false) {
    const r = lcRowNow();
    const t = target();
    if (!r || !t) return toast("Select an object to edit its lifecycle");
    if (r.kind === "+m") return LC.machineForm(t, lcSel({ mach: { name: "" } }));
    const mt = { kind: "machine", obj: t.obj, mach: t.mach, row: t.row }; // the row's machine
    if (r.kind === "state" && enter) return LC.transitionForm(mt, r.s.name, lcSel(mt));
    if (r.kind === "+t" || r.kind === "transition") return LC.transitionForm(mt, "", lcSel(mt));
    return LC.stateForm(mt, lcSel(mt)); // a machine, a state or the add-a-state row
  }
  function lcMark(initial) {
    const t = target();
    if (!t || t.kind !== "state") return toast("Select a state: I marks it initial, T terminal");
    return LC.markState(t, initial);
  }
  function lcGuard() {
    const t = target();
    if (!t || t.kind !== "transition") return toast("Select a transition: c edits its guard");
    return LC.guardForm(t, lcSel(t));
  }
  function lcEffects() {
    const t = target();
    if (!t || t.kind !== "transition") return toast("Select a transition: e edits its effects");
    return LC.effectsForm(t, lcSel(t));
  }
  function lcRename() {
    const t = target();
    if (!t || (t.kind !== "state" && t.kind !== "machine") || t.row !== t.kind) return toast("Select a state or a machine to rename it");
    return LC.renameForm(t, lcSel(t));
  }
  function lcRemove() {
    const t = target();
    if (!t || t.row !== t.kind) return toast("Select a state, a transition or a machine to remove it");
    return LC.remove(t);
  }

  // lcActions are the Lifecycle tab's commands (workspace.js's action
  // records), for the row under the cursor: the toolbar and the palette
  // while the tab has the focus.
  function lcActions() {
    const r = lcRowNow();
    const t = target();
    const rr = t ? resolve(t) : null;
    const ref = (rr && rr.ref) || "";
    const kind = r ? r.kind : "";
    const mref = ((rr && rr.objRef) || "") + "#" + ((r && r.m && r.m.name) || "");
    const newTitle = { "+m": "+ Lifecycle", "+t": "+ Transition", transition: "+ Transition" }[kind] || "+ State";
    const newCli = kind === "+m" ? cliOf(cmd(["machine", "add"], [ref + "#lifecycle"], [["--field", "FIELD"]]))
      : kind === "+t" || kind === "transition" ? cliOf(cmd(["machine", "transition", "add"], [mref, "FROM", "TO"], [["--event", "EVENT"]]))
        : cliOf(cmd(["machine", "state", "add"], [mref, "NAME"]));
    const on = (k, why) => () => (k.includes(kind) ? "" : why);
    return [
      act({ id: "lc-new", key: "n", write: true, toolbar: true, title: () => newTitle, cli: () => newCli, enabled: () => (r ? "" : "Select an object"), run: () => lcNew() }),
      act({ id: "lc-from", key: "enter", write: true, title: () => "Transition from this state", cli: () => cliOf(cmd(["machine", "transition", "add"], [mref, (r && r.s && r.s.name) || "FROM", "TO"], [["--event", "EVENT"]])), enabled: on(["state"], "Select a state"), run: () => lcNew(true) }),
      act({ id: "lc-initial", key: "I", write: true, toolbar: true, title: () => "Initial", cli: () => (kind === "state" ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.initial ? "--initial=false" : "--initial"]])) : ""), enabled: on(["state"], "Select a state"), run: () => lcMark(true) }),
      act({ id: "lc-terminal", key: "T", write: true, toolbar: true, title: () => "Terminal", cli: () => (kind === "state" ? cliOf(cmd(["machine", "state", "edit"], [ref], [[r.s.terminal ? "--terminal=false" : "--terminal"]])) : ""), enabled: on(["state"], "Select a state"), run: () => lcMark(false) }),
      act({ id: "lc-guard", key: "c", write: true, toolbar: true, title: () => "Guard", cli: () => (kind === "transition" ? cliOf(cmd(["machine", "transition", "edit"], [ref], [["--guard", "EXPR"]])) : ""), enabled: on(["transition"], "Select a transition"), run: lcGuard }),
      act({ id: "lc-effects", key: "e", write: true, toolbar: true, title: () => "Effects", cli: () => (kind === "transition" ? cliOf(cmd(["machine", "transition", "edit"], [ref], [["--effects-clear"], ["--effect", "FIELD=EXPR"]])) : ""), enabled: on(["transition"], "Select a transition"), run: lcEffects }),
      act({ id: "lc-rename", key: "r", write: true, toolbar: true, title: () => "Rename", cli: () => (kind === "state" || kind === "machine" ? cliOf(cmd(["rename"], [ref, "NEW"], [["--kind", kind]])) : ""), enabled: on(["state", "machine"], "Select a state or a machine"), run: lcRename }),
      act({ id: "lc-remove", key: "d", write: true, toolbar: true, title: () => "Remove", cli: () => (["state", "transition", "machine"].includes(kind) ? cliOf(cmd(["rm"], [ref], [["--kind", kind], ["--yes"]])) : ""), enabled: on(["state", "transition", "machine"], "Select a state, a transition or a machine"), run: lcRemove }),
    ];
  }

  return { lcRows, lcRowNow, syncLc, lcSelect, lcTarget, lifecycle, lcNew, lcMark, lcGuard, lcEffects, lcRename, lcRemove, lcActions };
}
