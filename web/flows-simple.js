// Flows in the Simplified layout (docs/playground.md, Simplified layout:
// Flows; board MobileFlows): the flow's Swimlane drawn vertically with its
// instances as lanes (each step card in the lanes it drives, what the last
// run did to each instance on it), a card per step with its run mark, a dashed card per failure path with Run this
// path (flow simulate --failure STEP=WHEN, the other inputs kept), and Run
// flow under them (x). The instances are boxes at the top, with the state
// each ended in after a run. A tap on a step card selects it and edits it
// (enter's), on a failure card's Edit its edit; the verbs, their gates and
// their reads are Flows' own. Nothing here runs in Advanced.
import { h, oneLine, cell, clean } from "./dom.js";
import { plural, frag } from "./session.js";
import { simple, needs } from "./layout.js";
import { reqsLine, withText } from "./flows-view.js";

const MAX_LANES = 4; // lanes drawn side by side; more is one column

// flowsSimpleOf: host is Flows' (flows.js): W, P, flow(), stepRows(),
// run (flows-run.js), problemsOf, selectStep(i), verb(id) (an action record,
// by id: the frame's verb), toast.
export function flowsSimpleOf(host) {
  needs("flows-simple", host, ["W", "doc", "flow", "stepRows", "run", "problemsOf", "selectStep", "verb", "toast"]);
  const { W } = host;

  function finals(fe) {
    const res = host.run.result(fe);
    const m = new Map();
    for (const fo of (res && res.out.final) || []) m.set(fo.instance, (fo.machines || []).map((x) => x.state).join(", "));
    return m;
  }

  // instances: declared ones, else each aggregate a step names.
  function instances(fe) {
    const xs = (fe.f.instances || []).map((x) => ({ name: x.name, what: x.aggregate + (x.start ? " · starts " + x.start : "") }));
    if (xs.length) return xs;
    const seen = new Set();
    for (const s of fe.f.steps || []) {
      if (!s.aggregate || s.instance) continue;
      const k = s.aggregate.includes(".") ? s.aggregate : fe.c.name + "." + s.aggregate;
      if (!seen.has(k)) {
        seen.add(k);
        xs.push({ name: k, what: "" });
      }
    }
    return xs;
  }

  // keyOf is a step's instance keys, in order: its instances, else its
  // instance, else its aggregate's implicit instance (qualified).
  function keysOf(fe, s) {
    if ((s.instances || []).length) return [...s.instances];
    if (s.instance) return [s.instance];
    if (s.aggregate) return [s.aggregate.includes(".") ? s.aggregate : fe.c.name + "." + s.aggregate];
    return [];
  }

  // place puts a card in its instances' lanes (from the first to the last
  // it names; none: across every lane).
  function place(li, lanes, keys) {
    if (lanes.length < 2) return;
    const at = keys.map((k) => lanes.indexOf(k)).filter((x) => x >= 0);
    const a = at.length ? Math.min(...at) + 1 : 1;
    const b = at.length ? Math.max(...at) + 2 : lanes.length + 1;
    li.style.gridColumn = a + " / " + b;
  }

  // moves is what the last run did to each instance at the step: "order ·
  // Placed → Paid" (the machines' from → to).
  function moves(fe, s) {
    const res = host.run.result(fe);
    const st = res && host.run.stepOut(fe, res.out, s);
    if (!st) return [];
    const xs = (st.instances || []).length > 1 ? st.instances : [{ instance: st.instance, machines: st.machines }];
    return xs.filter((x) => x.instance).slice(0, 8).map((x) => oneLine(x.instance, 40) + " · " + ((x.machines || []).map((m) => m.outcome === "fired" ? m.from + " → " + m.to : m.from + " (" + m.outcome + ")").join(", ") || "—"));
  }

  // locks is what a step's locks say (read-only here: flow step edit
  // --holds and --releases in the command bar), or "".
  function locks(s) {
    const parts = [];
    if ((s.holds || []).length) parts.push("holds " + s.holds.join(", "));
    if ((s.releases || []).length) parts.push("releases " + s.releases.join(", "));
    return parts.join("; ");
  }

  function stepCard(fe, r, i, n, lanes) {
    const s = r.s;
    const rm = host.run.stepMark(fe, s);
    const probs = host.problemsOf(s.meta);
    const sev = probs.some((p) => p.severity === "error") ? "error" : probs.length ? "warning" : "";
    const keys = keysOf(fe, s);
    const mv = moves(fe, s);
    const b = h("button", { type: "button", class: "btn plain card step-card" + (i === W.stepCur ? " sel" : ""), id: "fs-step-" + i, "data-key": r.key },
      h("span", { class: "card-meta mono" }, rm ? rm.node : null, h("strong", {}, " " + n), s.actor ? h("span", { class: "muted" }, " " + oneLine(s.actor, 40)) : null,
        sev ? h("span", { class: "badge " + sev }, sev === "error" ? "✖" : "⚠") : null),
      cell(s.command, "card-name strong", 80),
      s.event ? h("span", { class: "card-sub mono" }, "↯ " + oneLine(s.event, 80)) : null,
      keys.length && lanes.length < 2 ? h("span", { class: "card-sub mono muted" }, "◇ " + oneLine(keys.join(", "), 120)) : null,
      mv.length ? h("span", { class: "moves" }, mv.map((t) => h("span", { class: "move mono" }, t))) : null,
      locks(s) ? h("span", { class: "card-sub mono muted" }, oneLine(locks(s), 160)) : null,
      s.policy ? h("span", { class: "card-sub muted" }, oneLine(s.policy, 160)) : null);
    b.setAttribute("aria-label", "step " + n + " " + oneLine(s.command) + (keys.length ? ", on " + oneLine(keys.join(", "), 120) : "") + (s.event ? ", raises " + oneLine(s.event) : "") + (rm ? ", " + rm.label : "") + ": tap to edit");
    b.onclick = () => {
      host.selectStep(i);
      host.verb("edit-step");
    };
    const li = h("li", {}, b);
    place(li, lanes, keys);
    return li;
  }

  function failureCard(fe, r, i, n, lanes) {
    const fl = r.fl;
    const fm = host.run.failureMark(fe, r.s, r.i);
    const run = h("button", { type: "button", class: "btn small", id: "fs-path-" + i, "data-step": String(n), "data-when": fl.when }, "Run this path");
    const stepId = frag(r.s.meta);
    run.onclick = () => {
      if (host.run.busy()) return host.toast("The flow is running… (ignored)");
      host.selectStep(i);
      return host.run.runPath(n, stepId, fl.when);
    };
    const edit = h("button", { type: "button", class: "btn plain small", id: "fs-fedit-" + i }, "Edit");
    edit.onclick = () => {
      host.selectStep(i);
      host.verb("edit-step");
    };
    const tg = (fl.instances || []).length ? fl.instances.join(", ") : fl.instance || "";
    const li = h("li", {}, h("article", { class: "fail-card" + (i === W.stepCur ? " sel" : ""), id: "fs-fail-" + i, "data-key": r.key },
      h("div", { class: "card-meta mono" }, fm && fm.label ? fm.node : h("span", { class: "muted", "aria-hidden": "true" }, "⊘"), h("strong", { class: "err-t" }, " Failure · step " + n),
        fl.event ? h("span", { class: "grow pp-where" }, "↯ " + oneLine(fl.event, 80)) : null),
      cell(fl.when, "fail-when", 300),
      h("div", { class: "fail-foot" }, h("span", { class: "grow mono small muted" }, [tg ? "to ◇ " + oneLine(tg, 80) : "", fl.compensation ? (tg ? " · " : "") + "→ " + oneLine(fl.compensation, 80) : ""].join("")), edit, run)));
    place(li, lanes, []);
    li.firstChild.setAttribute("aria-label", "failure of step " + n + " " + oneLine(r.s.command) + ": " + oneLine(fl.when) + (fm && fm.label ? ", " + fm.label : ""));
    return li;
  }

  // lane is the Swimlane tab's body in Simplified.
  function lane() {
    const fe = host.flow();
    if (!fe) return [h("p", { class: "muted" }, "Pick a flow: ‹ Flows lists them.")];
    const rows = host.stepRows(fe);
    const out = [];
    const nSteps = (fe.f.steps || []).length;
    const ins = instances(fe);
    out.push(h("p", { class: "mono small muted flow-reqs", id: "fs-sum" }, plural(nSteps, "step") + " · " + plural(ins.length, "instance"), ...((fe.f.requirements || []).length ? [" · ", ...reqsLine(host.doc(), fe.f.requirements)] : [])));
    if (fe.f.description) out.push(h("p", { class: "muted" }, clean(fe.f.description)));
    const fin = finals(fe);
    // The instances are the lanes (up to MAX_LANES; more, or one, is one
    // column): each step card sits in the lanes of the instances it
    // drives, a failure path across them all.
    const lanes = ins.length >= 2 && ins.length <= MAX_LANES ? ins.map((x) => x.name) : [];
    const cols = (el) => { if (lanes.length) el.style.gridTemplateColumns = "repeat(" + lanes.length + ", minmax(0, 1fr))"; return el; };
    if (ins.length) {
      out.push(cols(h("div", { class: "inst-boxes" + (lanes.length ? " lanes" : ""), id: "fs-instances" }, ins.slice(0, 20).map((x) => h("div", { class: "inst-box mono", "data-instance": x.name },
        cell(x.name, "strong", 60), h("span", { class: "small" }, oneLine(x.what, 80), fin.has(x.name) ? [" → ", h("strong", { class: "accent-t" }, oneLine(fin.get(x.name), 60))] : null))))));
    }
    const ul = cols(h("ul", { class: "cards lane-cards" + (lanes.length ? " lanes lanes-" + lanes.length : ""), id: "fw-lane", tabindex: "0", "aria-label": "Steps of " + oneLine(fe.ref) + (lanes.length ? ", in lanes " + oneLine(lanes.join(", "), 200) : "") }));
    let n = 0;
    rows.forEach((r, i) => {
      if (r.kind === "step") ul.append(stepCard(fe, r, i, ++n, lanes));
      else if (r.kind === "failure") ul.append(failureCard(fe, r, i, n, lanes));
    });
    out.push(ul);
    const add = h("button", { type: "button", class: "btn", id: "fs-add-step" }, "+ Add step");
    add.onclick = () => {
      host.selectStep(rows.length - 1); // the add row
      host.verb("new");
    };
    // The end of the last run, and Run flow.
    const res = host.run.result(fe);
    const end = res ? res.out : null;
    const glyph = end ? (end.end === "done" ? "✓" : end.end === "interrupted" ? "⌁" : "✖") : "";
    const lines = host.run.lines(fe).filter((x) => x && x.classList && x.classList.contains("error-text"));
    const runB = h("button", { type: "button", class: "btn primary grow", id: "fs-run" }, host.run.busy() ? "Running…" : "Run flow");
    runB.onclick = () => host.verb("run-flow");
    const pay = h("button", { type: "button", class: "btn", id: "fs-payloads" }, "Inputs…");
    pay.onclick = () => host.verb("run-payloads");
    out.push(h("div", { class: "sfoot lane-foot", id: "fs-foot" },
      end ? h("div", { class: "mono small run-end", id: "fs-end" }, h("strong", { class: end.end === "done" ? "good" : "err-t" }, glyph + " " + oneLine(end.end, 20)),
        " " + ((end.steps || []).filter((x) => x.outcome === "fired" || x.outcome === "completed").length) + " of " + plural(nSteps, "step") + (end.at ? " · at step " + end.at : "") + (res.stale ? " · the model changed since" : "")) : null,
      ...lines,
      h("div", { class: "actions" }, add, pay, runB)));
    out.push(h("div", { class: "mono small runs", id: "fs-runs" }, "Runs: " + host.run.cli(fe)));
    return out;
  }

  return { lane };
}
