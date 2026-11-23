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
import { cmd, cliOf, envOf, cancelled, frag } from "./session.js";

// The bridge's per-argument cap and core's payload cap (64 KiB), checked on
// the whole command line: past it the page says so rather than send it.
const MAX_ARGV = 64 << 10;
const bytes = (s) => new TextEncoder().encode(s).length;
const given = (s) => { const t = (s || "").trim(); return t !== "" && t !== "{}"; };

export function runOf(host) {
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
      run = { id, ref: fe.ref, objects: new Map(), payloads: new Map(), out: null, err: [], probs: [], busy: false, seq: 0, gen: 0, log: "run-" + runs };
    }
    return run;
  }
  const busy = () => !!run && run.busy;
  const mine = (fe) => !!run && !!fe && run.id === frag(fe.f.meta) && run.ref === fe.ref;

  // keys are the instance keys, as the CLI takes them: each declared
  // instance's name, then each aggregate a step names for its implicit
  // instance (as the step spells it).
  function keys(f) {
    const out = [];
    for (const x of f.instances || []) out.push(x.name);
    for (const s of f.steps || []) if (s.aggregate && !s.instance && !out.includes(s.aggregate)) out.push(s.aggregate);
    return out;
  }

  // argv is the run as a command line.
  function argv(r, f) {
    const flags = [];
    for (const k of keys(f)) if (given(r.objects.get(k))) flags.push(["--object", k + "=" + r.objects.get(k).trim()]);
    for (const s of f.steps || []) if (s.event && given(r.payloads.get(s.command))) flags.push(["--payload", s.command + "=" + r.payloads.get(s.command).trim()]);
    return cmd(["flow", "simulate"], [r.ref], flags);
  }

  // start is x on a flow: run it with its inputs.
  function start() {
    const fe = host.flow();
    if (!fe) return host.toast("Select a flow ([3]): x runs it end to end");
    return go(forFlow(fe), fe, "");
  }

  // payloads is p on a flow: the run's inputs in one form, then a run.
  function payloads() {
    const fe = host.flow();
    if (!fe) return host.toast("Select a flow ([3]): p gives its run's payloads");
    const r = forFlow(fe);
    const ks = keys(fe.f);
    const steps = (fe.f.steps || []).filter((s) => s.event).map((s) => s.command);
    if (!ks.length && !steps.length) return host.toast("This flow has no instance or event to give a payload");
    const fields = [
      ...ks.map((k, i) => ({ name: "o" + i, label: "Object of " + oneLine(k), type: "textarea", value: r.objects.get(k) || "{}" })),
      ...steps.map((c, i) => ({ name: "p" + i, label: "Payload of " + oneLine(c), type: "textarea", value: r.payloads.get(c) || "{}" })),
    ];
    return host.openForm({ title: "Run " + oneLine(fe.ref) + ": payloads", submitLabel: "Run", cls: "wide",
      note: "Each instance's starting object and each step's event payload, as JSON or YAML (left {} : not given). Nothing is written.",
      fields,
      onSubmit: (v) => {
        const now = host.flow();
        if (run !== r || !mine(now)) return { error: "The flow changed: nothing was run" };
        ks.forEach((k, i) => r.objects.set(k, v["o" + i] || ""));
        steps.forEach((c, i) => r.payloads.set(c, v["p" + i] || ""));
        go(r, now, "");
        return true;
      } });
  }

  // go runs r; only the latest run's reply installs (seq).
  function go(r, fe, toast) {
    seq++;
    r.seq = seq;
    const my = seq;
    const words = argv(r, fe.f);
    if (bytes(words.join(" ")) > MAX_ARGV) {
      r.err = [{ severity: "error", message: "The run is too long to send here: its command line is over 64 KiB (the payloads). Shorten them (p)." }];
      host.render();
      return null;
    }
    r.busy = true;
    r.again = null;
    r.toastText = toast;
    const gen = P.S.gen;
    const { id, done } = bridge.start("run", { argv: ["--json", ...words], files: {} });
    r.reqId = id;
    page.busy++;
    host.render();
    done.then((res) => {
      if (run !== r || r.seq !== my) return; // another flow, or a newer run
      const env = envOf(res);
      if (cancelled(env)) {
        // A write or reload queued (writing): run again after it.
        if (r.again) {
          r.again = null;
          setTimeout(() => { const now = host.flow(); if (run === r && r.seq === my && mine(now)) go(r, now, toast); else r.busy = false; }, 0);
          return;
        }
        r.busy = false;
        return;
      }
      r.busy = false;
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      const ok = !!env && env.ok === true && res.exit === 0;
      if (res.ok !== false) ctx.logRead(r.log, { shown, exit: res.exit, summary: ok ? summary(env.data) : (env && env.problems && env.problems[0] ? env.problems[0].message : res.error || res.stderr || "it failed") });
      if (!ok) {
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

  // stepMark is a step row's mark in the run column, or null with no run.
  function stepMark(fe, s) {
    const r = shown(fe);
    if (!r) return null;
    const d = r.out;
    const step = (d.steps || []).find((x) => x.command === s.command);
    let g = " ", cls = "dim", what = "not reached";
    if (step) {
      if (step.outcome === "fired") [g, cls, what] = ["✓", "good", "fired"];
      else if (step.outcome === "completed") [g, cls, what] = ["·", "dim", "completed"];
      else if (step.failure) [g, cls, what] = ["✖", "err-t", "failed: took the failure path " + oneLine(step.failure.when)];
      else [g, cls, what] = ["⊘", "err-t", "stuck"];
    } else if (d.end === "interrupted" && d.at_step === s.command) [g, cls, what] = ["⌁", "warn-t", "interrupted here"];
    return { node: h("span", { class: "run-mark " + cls, "aria-hidden": "true" }, g), label: "run: " + what };
  }

  // failureMark marks the failure path the run took.
  function failureMark(fe, s, i) {
    const r = shown(fe);
    if (!r) return null;
    const step = (r.out.steps || []).find((x) => x.command === s.command);
    const taken = !!(step && step.failure && step.failure.number === i + 1);
    return { node: h("span", { class: "run-mark err-t", "aria-hidden": "true" }, taken ? "→" : " "), label: taken ? "run: taken" : "" };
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
    out.push(h("p", { class: "mono small", id: "fw-run-end" }, h("span", { class: bad ? "err-t" : d.end === "interrupted" ? "warn-t" : "good" }, "Run: " + d.end),
      d.at ? cell(" at step " + d.at + " (" + d.at_step + ")", "", 120) : null,
      d.at && last && last.command === d.at_step && last.note ? cell(": " + last.note, "dim", 300) : null,
      run.gen !== P.S.gen ? h("span", { class: "warn-t" }, "  ⚠ the model changed since: x runs again") : null));
    const parts = (d.final || []).map((fo) => fo.instance + " " + ((fo.machines || []).map((m) => m.state + (m.terminal ? " ◉" : "")).join(", ") || "—"));
    if (parts.length) out.push(h("p", { class: "mono small", id: "fw-run-final" }, h("span", { class: "dim" }, "now "), cell(parts.join(" · "), "", 400)));
    return out;
  }

  function reset() {
    run = null;
    seq++;
  }

  const cli = (fe = host.flow()) => {
    if (!fe) return "";
    if (mine(fe)) return cliOf(argv(run, fe.f));
    return cliOf(cmd(["flow", "simulate"], [fe.ref]));
  };

  function state() {
    if (!run) return null;
    const fe = host.flow();
    const f = fe && mine(fe) ? fe.f : null;
    return { ref: run.ref, busy: run.busy, end: run.out ? run.out.end : "", at: run.out ? run.out.at || 0 : 0,
      outcomes: run.out ? (run.out.steps || []).map((s) => s.command + " " + s.outcome) : [],
      final: run.out ? (run.out.final || []).map((fo) => fo.instance + " " + (fo.machines || []).map((m) => m.state).join(",")) : [],
      marks: f ? (f.steps || []).map((s) => { const m = stepMark(fe, s); return m ? m.node.textContent : ""; }) : [],
      err: run.err.map((p) => p.message), argv: f ? argv(run, f) : [] };
  }

  return { start, payloads, busy, writing, reset, stepMark, failureMark, lines, cli, state };
}
