// Run flow (the TUI's flows_run.go): x on a flow runs its steps end to end
// (flow simulate, one read) and the Swimlane marks each step with what it
// did (✓ fired, · completed, ✖ failed with → on the failure path taken, ⊘
// stuck, ⌁ where the interruption took its place); a line under it says
// how the run ended and where each instance is. p edits the run's inputs
// in one form (each instance's starting object, each step's event
// payload), then runs. While a run is in flight its keys are ignored (the
// frame's wait; no queue), and only the latest run's reply installs. One
// Log entry per flow, replaced as it reruns. The step-by-step simulator
// (flows-sim.js) is unchanged.
import { h, oneLine, cell } from "./dom.js";
import { cmd, cliOf, envOf, cancelled, frag, bytes } from "./session.js";
import { limits } from "./limits.js";
import { payloadRef } from "./forms.js";
import { hostOf } from "./layout.js";
import { withText } from "./flows-view.js";

// Core's payload cap (64 KiB) is checked on each payload as the form is
// submitted; the bridge takes at most 64 KiB of arguments in all
// (bridge.MaxArgBytes, cliform.MaxLine), a smaller bound than core's, so a
// run whose command line passes it is refused before it is sent, saying
// so (the CLI takes core's caps: docs/playground.md, Run flow). Both are
// Go's (limits.js: limits.payload, limits.argBytes).
const given = (s) => { const t = (s || "").trim(); return t !== "" && t !== "{}"; };
const SHOWN = 64; // per-instance results and deliveries listed before "and N more"

// machinesText is what an event did to an instance's machines: "Pending →
// Captured", or "Placed (blocked)", each machine's name when it has
// several.
function machinesText(ms) {
  ms = ms || [];
  if (!ms.length) return "no machine takes it";
  return ms.slice(0, 8).map((m) => (ms.length > 1 ? String(m.machine || "").split("#").pop() + " " : "") + (m.outcome === "fired" ? m.from + " → " + m.to : m.from + " (" + m.outcome + ")")).join(", ") +
    (ms.length > 8 ? ", and " + (ms.length - 8) + " more" : "");
}
// outcomeOf is an instance's part of a step: fired when every machine
// fired, blocked when one did not, completed with none.
const outcomeOf = (x) => {
  const ms = x.machines || [];
  if (!ms.length) return "completed";
  return ms.every((m) => m.outcome === "fired") ? "fired" : "blocked";
};
// several is a step's per-instance results (only a step with several
// instances has them) and a failure's deliveries (only with several).
const together = (step) => ((step && step.instances) || []).length > 1 ? step.instances : [];
const deliveries = (step) => ((step && step.failure && step.failure.deliveries) || []).length > 1 ? step.failure.deliveries : [];

export function runOf(host) {
  host = hostOf("flows-run", host); // a missing name throws, naming the part
  const { P, ctx, bridge, page } = host;
  // run is the shown flow's run: the flow (identity and ref), its inputs
  // and the last result.
  let run = null;
  let seq = 0;
  let runs = 0;

  // forFlow is fe's run: kept while the same flow (by identity, then ref).
  function forFlow(fe) {
    const id = frag(fe.f.meta);
    if (!run || run.id !== id || run.ref !== fe.ref) {
      runs++;
      run = { id, ref: fe.ref, objects: new Map(), payloads: new Map(), failures: new Map(), interrupt: "", interruptAt: "", out: null, err: [], probs: [], busy: false, seq: 0, gen: 0, log: "run-" + runs };
    }
    return run;
  }
  const busy = () => !!run && run.busy;
  const mine = (fe) => !!run && !!fe && run.id === frag(fe.f.meta) && run.ref === fe.ref;

  // keys are the instance keys, as the CLI takes them, one per instance:
  // each declared instance's name, then each object a step names as
  // aggregate, qualified (Ordering.Order), for its implicit instance, so a
  // declared instance named like an object never hides the implicit one.
  function keys(fe) {
    const out = [];
    for (const x of fe.f.instances || []) out.push(x.name);
    for (const s of fe.f.steps || []) {
      if (!s.aggregate || s.instance) continue;
      const k = s.aggregate.includes(".") ? s.aggregate : fe.c.name + "." + s.aggregate;
      if (!out.includes(k)) out.push(k);
    }
    return out;
  }

  // argv is the run as a command line.
  function argv(r, fe, path = null) {
    const f = fe.f;
    const flags = [];
    for (const k of keys(fe)) if (given(r.objects.get(k))) flags.push(["--instance-payload", k + "=" + r.objects.get(k).trim()]);
    for (const s of f.steps || []) if (s.event && given(r.payloads.get(s.command))) flags.push(["--payload", s.command + "=" + r.payloads.get(s.command).trim()]);
    for (const s of f.steps || []) {
      if (path && s === path.step) {
        flags.push(["--failure", path.ref + "=" + path.when]);
        continue;
      }
      const w = r.failures.get(s.command);
      if (w !== undefined && (s.failures || []).some((x) => x.when === w)) flags.push(["--failure", s.command + "=" + w]);
    }
    if (r.interrupt && (f.interruptions || []).some((x) => x.when === r.interrupt)) flags.push(["--interrupt", r.interrupt], ["--interrupt-at", r.interruptAt]);
    return cmd(["flow", "simulate"], [r.ref], flags);
  }

  // start is x on a flow: run it with its inputs.
  function start() {
    const fe = host.flow();
    if (!fe) return host.toast("Select a flow ([3]): x runs it end to end");
    return go(forFlow(fe), fe, "");
  }

  // runPath is a failure card's Run this path (Simplified): one run with
  // that failure path chosen for the step shown, named by its number
  // (--failure N=WHEN: a flow may have two steps with one command), the
  // failure by its when; the step is checked by identity (its fragment at
  // that number). The choice is this run's only: a later Run flow is the
  // plain one.
  function runPath(stepNo, stepId, when) {
    const fe = host.flow();
    if (!fe) return host.toast("Select a flow first");
    const steps = fe.f.steps || [];
    const s = steps[stepNo - 1];
    if (!s || frag(s.meta) !== stepId || !(s.failures || []).some((x) => x.when === when)) return host.toast("That failure path is gone (removed or changed since it was shown): nothing was run");
    // A number core would read as a command (a step named "2") names the
    // step by its command instead, when that is unique.
    let ref = String(stepNo);
    if (steps.some((x) => x.command === ref)) {
      if (steps.filter((x) => x.command === s.command).length !== 1) return host.toast("This flow's steps cannot be told apart on the command line (a step is named like a number): run it from the command bar");
      ref = s.command;
    }
    return go(forFlow(fe), fe, "", { step: s, id: stepId, ref, when });
  }

  // repath is a path run's choice after a snapshot: the same step by its
  // fragment (its number may have moved), else none (the run goes plain
  // and its marks say what happened).
  function repath(path, fe) {
    const steps = fe.f.steps || [];
    const i = steps.findIndex((x) => frag(x.meta) === path.id && (x.failures || []).some((y) => y.when === path.when));
    if (i < 0) return null;
    const ref = steps.some((x) => x.command === String(i + 1)) ? steps[i].command : String(i + 1);
    return { ...path, step: steps[i], ref };
  }

  // startsWith names the with: values a declared instance k starts with
  // (read-only here: the CLI sets them), which its object's payload
  // overrides field by field; "" for none.
  function startsWith(fe, k) {
    const x = (fe.f.instances || []).find((y) => y.name === k);
    const wt = x ? withText(x.with, (P.S.snap && P.S.snap.lossy) || null) : "";
    return wt ? oneLine("Starts with " + wt + " (with:, set with the CLI); a field given here replaces its value", 300) : "";
  }

  // payloads is p on a flow: the run's inputs in one form, then a run.
  function payloads() {
    const fe = host.flow();
    if (!fe) return host.toast("Select a flow ([3]): p gives its run's payloads");
    const r = forFlow(fe);
    const ks = keys(fe);
    const steps = (fe.f.steps || []).filter((s) => s.event).map((s) => s.command);
    // The failure path a step with several takes, and the interruption
    // (none, or one in place of a step): the → and ⌁ marks.
    const multi = (fe.f.steps || []).filter((s) => (s.failures || []).length > 1);
    const ints = fe.f.interruptions || [];
    const cmds = (fe.f.steps || []).map((s) => s.command);
    if (!ks.length && !steps.length && !multi.length && !(ints.length && cmds.length)) return host.toast("This flow has no instance or event to give a payload");
    const fields = [
      ...ks.map((k, i) => ({ name: "o" + i, label: "Object of " + oneLine(k), type: "textarea", value: r.objects.get(k) || "{}", hint: startsWith(fe, k) })),
      ...steps.map((c, i) => ({ name: "p" + i, label: "Payload of " + oneLine(c), type: "textarea", value: r.payloads.get(c) || "{}" })),
      ...multi.map((s, i) => ({ name: "f" + i, label: "Failure path of " + oneLine(s.command), type: "select",
        options: [["", "(its first)"], ...s.failures.map((x) => [x.when, oneLine(x.when)])], value: r.failures.get(s.command) || "" })),
    ];
    if (ints.length && cmds.length) {
      fields.push({ name: "int", label: "Interruption", type: "select", options: [["", "(none)"], ...ints.map((x) => [x.when, oneLine(x.when)])], value: r.interrupt || "" },
        { name: "intAt", label: "In place of step", type: "select", options: cmds.map((c) => [c, oneLine(c)]), value: r.interruptAt || cmds[0] });
    }
    // What the form opens on is what the next run uses: a run in flight
    // with the old inputs is dropped (its reply clears busy).
    seq++;
    r.seq = seq;
    return host.openForm({ title: "Run " + oneLine(fe.ref) + ": payloads", submitLabel: "Run", cls: "wide",
      note: "Each instance's starting object and each step's event payload, as JSON or YAML (left {} : not given). Nothing is written.",
      fields,
      onSubmit: (v) => {
        const now = host.flow();
        if (run !== r || !mine(now)) return { error: "The flow changed: nothing was run" };
        const big = [...ks.map((k, i) => [k, v["o" + i]]), ...steps.map((c, i) => [c, v["p" + i]])].find(([, t]) => bytes((t || "").trim()) > limits.payload);
        if (big) return { error: "The payload of " + oneLine(big[0]) + " is over 64 KiB, the most a run takes" };
        const refs = [...ks.map((k, i) => [k, v["o" + i]]), ...steps.map((c, i) => [c, v["p" + i]])].map(([k, t]) => payloadRef(t, "the payload of " + oneLine(k))).find((e) => e);
        if (refs) return { error: refs };
        ks.forEach((k, i) => r.objects.set(k, v["o" + i] || ""));
        steps.forEach((c, i) => r.payloads.set(c, v["p" + i] || ""));
        multi.forEach((s, i) => { if (v["f" + i]) r.failures.set(s.command, v["f" + i]); else r.failures.delete(s.command); });
        if (ints.length && cmds.length) [r.interrupt, r.interruptAt] = [v.int || "", v.intAt || ""];
        go(r, now, "");
        return true;
      } });
  }

  // go runs r; only the latest run's reply installs (seq).
  function go(r, fe, toast, path = null) {
    seq++;
    r.seq = seq;
    const my = seq;
    const words = argv(r, fe, path);
    r.sent = words; // what this run sends (state's argv)
    if (bytes(words.join(" ")) > limits.argBytes) {
      r.err = [{ severity: "error", message: "The run is too long to send here: its command line is over 64 KiB (the payloads). Shorten them (p)." }];
      host.render();
      return null;
    }
    r.busy = true;
    r.pending = my;
    r.again = null;
    r.toastText = toast;
    const gen = P.S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", ...words], files: {} });
    r.reqId = id;
    page.busy++;
    host.render();
    done.then((res) => {
      const env = envOf(res);
      if (run === r && r.seq === my && r.again) {
        // A write or reload queued (writing): run again after it, busy
        // meanwhile, whether the cancel won or the run finished first (its
        // reply is for the model before the write: it installs nothing).
        r.again = null;
        // After the write or reload has landed (its snapshot installed), so
        // the result is for the model as it is then, not marked stale.
        const again = () => {
          if (P.loading || P.S.writing || P.S.hold > 0) return void setTimeout(again, 25);
          const now = host.flow();
          if (run === r && r.seq === my && mine(now)) go(r, now, toast, path ? repath(path, now) : null);
          else { r.busy = false; host.render(); }
        };
        setTimeout(again, 0);
        return;
      }
      if (run === r && r.pending === my) r.busy = false; // this run is no longer in flight, kept or not
      if (run !== r || r.seq !== my || cancelled(env)) return; // another flow, a newer run (or p since), or cancelled
      r.busy = false;
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      const ok = !!env && env.ok === true && res.exit === 0;
      if (res.ok !== false) ctx.logRead(r.log, { shown, exit: res.exit, summary: ok ? summary(env.data) : (env && env.problems && env.problems[0] ? env.problems[0].message : res.error || res.stderr || "it failed") });
      if (!ok) {
        // The last good run's marks no longer describe the inputs.
        r.out = null;
        r.probs = [];
        r.err = (env && env.problems && env.problems.length) ? env.problems : [{ severity: "error", message: res.error || res.stderr || "the run failed" }];
      } else {
        r.out = env.data;
        r.probs = env.problems || [];
        r.err = [];
        r.gen = gen;
        if (toast) host.toast(toast);
      }
    }).finally(() => {
      page.busy--;
      host.render();
    });
    return null;
  }

  function summary(d) {
    if (!d) return "";
    return d.end + (d.at ? " at step " + d.at + " (" + oneLine(d.at_step) + ")" : "");
  }

  // writing: a write or reload is about to queue; a run in flight is
  // cancelled and run again after it.
  function writing() {
    if (!run || !run.busy || !run.reqId || run.again) return;
    run.again = true;
    bridge.send("cancel", { target: run.reqId });
  }

  // shown is fe's run with a result, or null.
  const shown = (fe) => (mine(fe) && run.out ? run : null);

  // stepOut is the run's result for step s: by its number (two steps may
  // share a command), its command checked.
  function stepOut(fe, d, s) {
    const n = (fe.f.steps || []).indexOf(s) + 1;
    return (d.steps || []).find((x) => x.step === n && x.command === s.command) || null;
  }

  // stepMark is a step row's mark in the run column, or null with no run.
  function stepMark(fe, s) {
    const r = shown(fe);
    if (!r) return null;
    const d = r.out;
    const step = stepOut(fe, d, s);
    let g = " ", cls = "dim", what = "not reached";
    if (step) {
      if (step.outcome === "fired") [g, cls, what] = ["✓", "good", "fired"];
      else if (step.outcome === "completed") [g, cls, what] = ["·", "dim", "completed"];
      else if (step.failure) [g, cls, what] = ["✖", "err-t", "failed: took the failure path " + oneLine(step.failure.when)];
      else [g, cls, what] = ["⊘", "err-t", "stuck"];
    } else if (d.end === "interrupted" && d.at_step === s.command) [g, cls, what] = ["⌁", "warn-t", "interrupted here"];
    const xs = together(step);
    if (xs.length) what += " (" + xs.slice(0, SHOWN).map((x) => oneLine(x.instance, 60) + " " + outcomeOf(x) + ": " + oneLine(machinesText(x.machines), 200)).join("; ") + (xs.length > SHOWN ? "; and " + (xs.length - SHOWN) + " more" : "") + ")";
    return { node: h("span", { class: "run-mark " + cls, "aria-hidden": "true" }, g), label: "run: " + what };
  }

  // failureMark marks the failure path the run took.
  function failureMark(fe, s, i) {
    const r = shown(fe);
    if (!r) return null;
    const step = stepOut(fe, r.out, s);
    // By the failure's when, never its number (a failure added or removed
    // since the run moves the numbers).
    const taken = !!(step && step.failure && (s.failures || [])[i] && step.failure.when === s.failures[i].when);
    const ds = taken ? deliveries(step) : [];
    const to = ds.length ? ", its event delivered to " + ds.slice(0, SHOWN).map((x) => oneLine(x.instance, 60) + " (" + oneLine(machinesText(x.machines), 200) + ")").join(", ") + (ds.length > SHOWN ? " and " + (ds.length - SHOWN) + " more" : "") : "";
    return { node: h("span", { class: "run-mark err-t", "aria-hidden": "true" }, taken ? "→" : " "), label: taken ? "run: taken" + to : "" };
  }

  // lines are under the Swimlane: an error, running, the end, the states.
  function lines(fe) {
    if (!mine(fe)) return [];
    const out = [];
    for (const p of run.err) out.push(h("p", { class: "error-text", role: "alert" }, "✖ " + oneLine(p.message, 1000)));
    if (run.busy) out.push(h("p", { class: "muted small" }, h("span", { class: "chip busy", role: "status" }, "running"), " " + oneLine(run.ref)));
    const d = run.out;
    if (!d) return out;
    const bad = d.end === "failed" || d.end === "stuck";
    const last = (d.steps || [])[(d.steps || []).length - 1];
    out.push(h("p", { class: "mono small", id: "fw-run-end" }, run.gen !== P.S.gen ? h("span", { class: "warn-t", id: "fw-run-stale" }, "⚠ the model changed since: x runs again · ") : null,
      h("span", { class: bad ? "err-t" : d.end === "interrupted" ? "warn-t" : "good" }, "Run: " + d.end),
      d.at ? cell(" at step " + d.at + " (" + d.at_step + ")", "", 120) : null,
      d.at && last && last.command === d.at_step && last.note ? cell(": " + last.note, "dim", 300) : null));
    const detail = details(d);
    if (detail) out.push(detail);
    const parts = (d.final || []).map((fo) => fo.instance + " " + ((fo.machines || []).map((m) => m.state + (m.terminal ? " ◉" : "")).join(", ") || "—"));
    if (parts.length) out.push(h("p", { class: "mono small", id: "fw-run-final" }, h("span", { class: "dim" }, "now "), cell(parts.join(" · "), "", 400)));
    return out;
  }

  // details lists what a step with several instances did to each (one
  // event, all or none) and where a failure path's event went when it
  // went to several: #fw-run-detail, under the run's end.
  function details(d) {
    const rows = [];
    for (const st of d.steps || []) {
      const xs = together(st);
      if (xs.length) {
        rows.push(h("li", { class: "run-together", "data-step": st.command }, cell("step " + st.step + " " + st.command, "strong", 120), h("span", { class: "dim" }, " — one event to each, all or none:")));
        for (const x of xs.slice(0, SHOWN)) {
          const o = outcomeOf(x);
          rows.push(h("li", { class: "run-instance", "data-instance": x.instance },
            h("span", { class: "run-mark " + (o === "fired" ? "good" : o === "blocked" ? "err-t" : "dim"), "aria-hidden": "true" }, o === "fired" ? "✓" : o === "blocked" ? "✖" : "·"),
            h("span", { class: "glyph", "aria-hidden": "true" }, " ◇ "), cell(x.instance, "strong", 60), ": ", cell(machinesText(x.machines), "", 200),
            x.event && x.event !== st.event ? h("span", { class: "dim" }, " (↯ " + oneLine(x.event, 80) + ")") : null,
            o !== "fired" && x.note ? cell(" — " + x.note, "dim", 300) : null));
        }
        if (xs.length > SHOWN) rows.push(h("li", { class: "dim" }, "and " + (xs.length - SHOWN) + " more"));
      }
      const ds = deliveries(st);
      if (ds.length) {
        rows.push(h("li", { class: "run-deliveries", "data-step": st.command }, cell("step " + st.step + " " + st.command, "strong", 120), h("span", { class: "dim" }, " — its failure path's event went to:")));
        for (const x of ds.slice(0, SHOWN)) {
          rows.push(h("li", { class: "run-delivery", "data-instance": x.instance }, h("span", { class: "err-t", "aria-hidden": "true" }, "→"),
            h("span", { class: "glyph", "aria-hidden": "true" }, " ◇ "), cell(x.instance, "strong", 60), ": ", cell(machinesText(x.machines), "", 200),
            x.event ? h("span", { class: "dim" }, " (↯ " + oneLine(x.event, 80) + ")") : null));
        }
        if (ds.length > SHOWN) rows.push(h("li", { class: "dim" }, "and " + (ds.length - SHOWN) + " more"));
      }
      if (rows.length > 4 * SHOWN) break;
    }
    return rows.length ? h("ul", { class: "plain mono small", id: "fw-run-detail", "aria-label": "What the run did to each instance" }, rows) : null;
  }

  function reset() {
    run = null;
    seq++;
  }

  const cli = (fe = host.flow()) => {
    if (!fe) return "";
    if (mine(fe)) return cliOf(argv(run, fe));
    return cliOf(cmd(["flow", "simulate"], [fe.ref]));
  };

  // shownRun is fe's run with a result (the Simplified lane's end line).
  const result = (fe) => (shown(fe) ? { out: run.out, stale: run.gen !== P.S.gen } : null);

  function state() {
    if (!run) return null;
    const fe = host.flow();
    const f = fe && mine(fe) ? fe.f : null;
    return { ref: run.ref, busy: run.busy, reqId: run.reqId, end: run.out ? run.out.end : "", at: run.out ? run.out.at || 0 : 0,
      outcomes: run.out ? (run.out.steps || []).map((s) => s.command + " " + s.outcome) : [],
      final: run.out ? (run.out.final || []).map((fo) => fo.instance + " " + (fo.machines || []).map((m) => m.state).join(",")) : [],
      marks: f ? (f.steps || []).map((s) => { const m = stepMark(fe, s); return m ? m.node.textContent : ""; }) : [],
      err: run.err.map((p) => p.message), argv: f ? run.sent || argv(run, fe) : [], next: f ? argv(run, fe) : [], stale: !!run.out && run.gen !== P.S.gen,
      together: run.out ? (run.out.steps || []).filter((s) => together(s).length).map((s) => s.command + " " + together(s).map((x) => x.instance + ":" + outcomeOf(x)).join(",")) : [],
      deliveries: run.out ? (run.out.steps || []).filter((s) => deliveries(s).length).map((s) => s.command + " " + deliveries(s).map((x) => x.instance + ":" + (x.machines || []).map((m) => m.to).join("/")).join(",")) : [] };
  }

  return { start, runPath, result, stepOut, payloads, busy, writing, reset, stepMark, failureMark, lines, cli, state };
}
