// Rules in the Simplified layout (docs/playground.md, Simplified layout:
// Rules; boards MobileRules and TabletLandscape): the rule sets and their
// entries as a drill-down on a phone (beside the rule from 744 px), the
// rule's other rules of its object as a switcher, the expression with its
// type check and the test cases (✓/✖ after a run) on one screen, and the
// board's buttons: Run tests (t: rule report --rule R-nnn, a read), + Add
// case (c), Edit rule (e), Suggest cases (S). Each is the verb itself under
// its gate, whatever tab or panel has the focus. Nothing here runs in Advanced.
import { h, $, oneLine, put, fill } from "./dom.js";
import { cmd, cliOf } from "./session.js";
import { simple, needs } from "./layout.js";
import { panel } from "./forms.js";


// rulesSimpleOf: host is Rules' (rules.js): W, entry(), entries(),
// verb(id): the verb's action record, by id, under its own gate (workspace.js's
// frame verb; never the key map,
// whose meaning depends on the tab and the focus), pickRule(i), worst(e),
// shows(), tabs, V (views).
export function rulesSimpleOf(host) {
  needs("rules-simple", host, ["W", "entry", "entries", "verb", "pickRule", "worst", "shows", "tabs", "V", "focusPanel", "whyShown", "whyClosed"]);
  const { W } = host;
  const wsEl = $("ws-rules");

  // sync marks what is on screen (the CSS keys on it).
  function sync() {
    wsEl.dataset.detail = W.focus === "main" ? "1" : "0";
    wsEl.dataset.show = W.focus === "main" ? W.last : W.focus;
    refresh();
    if (!simple()) return;
    const e = host.entry();
    $("r-back").textContent = W.last === "probs" ? "‹ Problems" : "‹ Rules";
    $("r-back").hidden = !(W.focus === "main" || W.focus === "rules");
    if (W.focus === "rules") $("r-back").textContent = "‹ Rule sets";
    void e;
  }

  // switcher: the object's rules (the entries of its kind rule), when it
  // has several.
  function switcher(e) {
    const es = host.entries();
    const mine = es.map((x, i) => ({ x, i })).filter(({ x }) => x.kind === "rule" && x.o === e.o);
    if (mine.length < 2) return null;
    return h("div", { class: "seg rule-seg", role: "group", "aria-label": "Rules of " + oneLine(e.o.name, 60) }, mine.slice(0, 12).map(({ x, i }) => {
      const sev = host.worst(x);
      const b = h("button", { type: "button", class: "btn", id: "rs-pick-" + i, "aria-pressed": String(x === e) }, oneLine(x.id, 20), sev ? h("span", { class: sev === "error" ? "err-t" : "warn-t" }, sev === "error" ? " ✖" : " ⚠") : null);
      b.onclick = () => host.pickRule(i);
      return b;
    }));
  }

  // body is the main pane's in Simplified: the Expression tab shows the
  // test cases under the expression (the board's one screen).
  function body(e) {
    const out = [];
    if (!e) return null;
    const sw = switcher(e);
    if (sw) out.push(sw);
    if (host.shows() === "Expression") {
      out.push(...host.V.body(e));
      if (e.kind === "rule") {
        const was = W.tab;
        W.tab = host.tabs.indexOf("Tests");
        try {
          out.push(h("h3", { class: "mono small caps" }, "Test cases"), ...host.V.body(e));
        } finally {
          W.tab = was;
        }
      }
    } else out.push(...host.V.body(e));
    const btn = (id, label, k, cls = "btn") => {
      const b = h("button", { type: "button", class: cls, id }, label);
      b.onclick = () => host.verb(k);
      return b;
    };
    if (e.kind === "rule") {
      out.push(h("div", { class: "mono small runs", id: "rs-runs" }, "Runs: " + cliOf(cmd(["rule", "report"], [], [["--rule", e.id]]))));
      out.push(h("div", { class: "sfoot", id: "rs-foot" }, btn("rs-add", "+ Add case", "case"), btn("rs-edit", "Edit rule", "edit"), btn("rs-suggest", "Suggest cases", "scaffold"), btn("rs-test", "Run tests", "test", "btn primary grow")));
    } else if (e.kind === "guard") out.push(h("div", { class: "sfoot", id: "rs-foot" }, btn("rs-edit", "Edit guard", "edit", "btn primary grow")));
    return out;
  }

  // The Why? sheet: a case card's Why? (x) opens it at the tap with
  // "tracing…"; the trace fills only this sheet, and only while it is the
  // case it opened for (host.whyShown's record, the same object). A reply
  // never opens a dialog. Closing it drops the record (and a trace still
  // running).
  let sheet = null; // {dlg, body, w}
  function openWhy() {
    const s = host.whyShown();
    if (!s) return;
    if (sheet && sheet.w === s.w) return refresh();
    if (sheet) sheet.dlg.close();
    const name = s.w.caseName ? s.w.caseName : "case " + (s.w.caseAt + 1);
    const me = { dlg: null, body: h("div", { class: "why-sheet", id: "rs-why" }), w: s.w };
    me.dlg = panel("Why? " + oneLine(s.w.id, 40) + " · " + oneLine(name, 80), (dlg) => put(dlg, me.body), "why-dialog");
    me.dlg.addEventListener("close", () => {
      if (sheet !== me) return;
      sheet = null;
      host.whyClosed();
    });
    sheet = me;
    refresh();
  }
  function refresh() {
    if (!sheet) return;
    const s = host.whyShown();
    const a = document.activeElement;
    const keep = a && sheet.body.contains(a) ? a.id : "";
    if (!s || s.w !== sheet.w) fill(sheet.body, h("p", { class: "warn-t", id: "rs-why-gone" }, "The project or the rule changed since you asked: close this and tap Why? again."));
    else fill(sheet.body, ...host.V.whyBody(s, true));
    if (keep && document.getElementById(keep)) document.getElementById(keep).focus({ preventScroll: true });
  }

  // The new-rule button under the lists.
  $("rs-new").addEventListener("click", () => host.verb("new"));
  $("r-back").addEventListener("click", () => {
    if (W.focus === "main") host.focusPanel(W.last === "sets" ? "rules" : W.last);
    else host.focusPanel("sets");
  });

  return { sync, body, openWhy };
}
