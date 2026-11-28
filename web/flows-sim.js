// The Flows workspace's simulator (the TUI's flows_sim.go): step a machine
// through events from a state without writing anything. x starts from the
// focused state and opens the next-event form; each event (with its
// payload) runs machine simulate over the whole history, a read, so the tab
// shows each step's outcome and every guard's pass or fail. E edits the
// object's payload, backspace takes the last event back. While a step is
// in flight the keys that act on the simulation are ignored (the frame's
// wait; no queue). A run that fails undoes only what its caller changed:
// the event just added, or the object's payload just edited (kept as a
// draft E opens again). One Log entry per simulation, replaced as it grows.
import { h, put, oneLine, cell } from "./dom.js";
import { cmd, cliOf, envOf, cancelled, frag, plural, bytes } from "./session.js";
import { picker } from "./picker.js";
import { limits } from "./limits.js";
import { payloadRef } from "./forms.js";
import { hostOf } from "./layout.js";

// The page's bounds before anything is sent (limits.js, Go's): core's
// payload cap (limits.payload; the bridge's per-argument cap is the same
// 64 KiB), core's event cap (limits.simEvents), and the bridge's
// MaxArgBytes (limits.argBytes, cliform.MaxLine), checked on the whole
// command line of the simulation: past it the page says so plainly rather
// than send what the bridge refuses.

export function simOf(host) {
  host = hostOf("flows-sim", host); // a missing name throws, naming the part
  const { W, P, ctx, bridge, page } = host;
  // sim is the simulation: the machine it runs on (captured by identity,
  // and its CLI ref when it started), where it starts, the object's
  // payload, the events so far and the last run's result.
  let sim = null;
  let seq = 0;
  let runs = 0;

  const active = () => !!sim && !!host.machine() && sameMachine();
  function sameMachine() {
    const e = host.machine();
    return !!sim && !!e && frag(e.m.meta) === sim.mach.mach.id && e.ref === sim.ref;
  }
  const busy = () => !!sim && sim.busy;

  // now is the state the simulation is in.
  function now() {
    if (!sim) return "";
    if (sim.out && sim.out.steps.length === sim.events.length) return sim.out.final;
    return sim.from;
  }

  // allowed are the events of the transitions out of state, in order.
  function allowed(m, state) {
    const out = [];
    for (const t of m.transitions || []) if (t.from === state && t.event && !out.includes(t.event)) out.push(t.event);
    return out;
  }

  // start is x: a new simulation from the focused state (the object's
  // payload is kept for the same machine), then the next-event form.
  function start() {
    const e = host.machine();
    const s = host.focusedState();
    if (!e || !s) return host.toast("Select a state ([2], or the diagram's): x simulates from it");
    const object = sim && sim.mach.mach.id === frag(e.m.meta) ? sim.object : "";
    seq++;
    runs++;
    sim = { mach: host.machCap(e), ref: e.ref, from: s.name, object, draft: "", evDraft: null, events: [], out: null, err: [], probs: [], busy: false, seq, gen: P.S.gen, row: 0, log: "sim-" + runs };
    W.tab = 3; // Simulate
    W.focus = "main";
    host.render();
    host.focusPanel("main", true);
    return next();
  }

  // resolveNow is the simulation's machine in the snapshot of the moment
  // (gone: refused).
  function resolveNow() {
    const r = host.resolve({ ...sim.mach, kind: "machine" });
    if (!r) {
      host.gone({ ...sim.mach, kind: "machine" });
      return null;
    }
    return r;
  }

  // next opens the next-event form: a picker over the events allowed in
  // the state the simulation is in, and the event's payload.
  function next() {
    if (!active()) return host.toast("Select a state ([2]) and press x to simulate from it");
    const r = resolveNow();
    if (!r) return null;
    const at = now();
    const evs = allowed(r.m, at);
    if (!evs.length) return host.toast("No transition leaves " + oneLine(at) + ": the simulation ends here (x starts again)");
    if (sim.events.length >= limits.simEvents) return host.toast("A simulation takes at most " + limits.simEvents + " events: x starts again");
    // A failed event's text is kept as a draft and offered again (the
    // event, if still allowed here, and its payload).
    const draft = sim.evDraft && evs.includes(sim.evDraft.name) ? sim.evDraft : null;
    const pk = picker({ what: "event", choices: evs, create: false, value: draft ? draft.name : evs[0] });
    const mine = sim;
    return host.openForm({ title: "Next event in " + oneLine(at), submitLabel: "Fire", cls: "wide",
      note: "An event allowed in " + at + "; its payload as JSON or YAML (the event's fields: event in a guard). Nothing is written.",
      fields: [{ name: "event", label: "Event", type: "custom", widget: pk },
        { name: "payload", label: "Payload", type: "textarea", value: draft ? draft.payload : "{}" }],
      onSubmit: (v) => {
        if (sim !== mine || !active()) return { error: "The simulation was restarted or its machine changed: nothing was run" };
        if (!v.event) return { error: pk.missing() };
        // The whole --event argument (Name=PAYLOAD) within the bridge's
        // per-argument cap, which is core's payload cap too.
        if (bytes(v.event + "=" + v.payload.trim()) > limits.payload) return { error: "The payload is over 64 KiB, the most a simulation takes" };
        const refused = payloadRef(v.payload, "the payload of " + oneLine(v.event));
        if (refused) return { error: refused };
        sim.events.push({ name: v.event, payload: v.payload });
        sim.evDraft = null;
        sim.row = sim.events.length - 1;
        const ev = { name: v.event, payload: v.payload };
        run(() => { sim.events.pop(); sim.evDraft = ev; sim.row = Math.max(sim.events.length - 1, 0); }, "");
        return true;
      } });
  }

  // back takes the last event back and runs the rest again.
  function back() {
    if (!active() || !sim.events.length) return host.toast(active() ? "No event to take back" : "x starts a simulation first");
    const popped = sim.events.pop();
    sim.row = Math.max(sim.events.length - 1, 0);
    if (!sim.events.length) {
      sim.out = null;
      sim.err = [];
      sim.probs = [];
      seq++;
      sim.seq = seq;
      host.render();
      return null;
    }
    // A rerun that fails puts the event back, so now() still reads the
    // last good result.
    const mine = sim;
    return run(() => { mine.events.push(popped); mine.row = mine.events.length - 1; }, "");
  }

  // objectPayload is E: the object's payload (its fields; the status field
  // is set as the machine moves), then the events again on it. One that
  // does not read leaves the payload as it was, kept as a draft.
  function objectPayload() {
    if (!active()) return host.toast("x starts a simulation first");
    const mine = sim;
    const text = sim.draft || sim.object || "{}";
    return host.openForm({ title: "Object payload of " + oneLine(sim.ref), submitLabel: "Use", cls: "wide",
      note: "The object's fields as JSON or YAML; the machine's status field is set as it moves. A payload that does not read is kept here to fix.",
      fields: [{ name: "object", label: "Object payload", type: "textarea", value: text }],
      onSubmit: (v) => {
        if (sim !== mine || !active()) return { error: "The simulation was restarted or its machine changed: nothing was run" };
        const t = v.object.trim();
        if (bytes(t) > limits.payload) return { error: "The payload is over 64 KiB, the most a simulation takes" };
        const refused = payloadRef(t, "the object payload");
        if (refused) return { error: refused };
        const was = sim.object;
        sim.object = t === "{}" ? "" : t;
        sim.draft = "";
        run(() => { sim.object = was; sim.draft = t; }, sim.events.length ? "" : "The object's payload is set: n picks an event");
        return true;
      } });
  }

  // argv is the simulation as a command line.
  function argv(s = sim) {
    const flags = [["--from", s.from]];
    if (s.object) flags.push(["--object", s.object]);
    for (const e of s.events) {
      const p = e.payload.trim();
      flags.push(["--event", p && p !== "{}" ? e.name + "=" + p : e.name]);
    }
    return cmd(["machine", "simulate"], [s.ref], flags);
  }

  // run runs machine simulate over the whole history; only the latest
  // run's reply installs (seq). A failure calls undo, which takes back what
  // the caller changed, and keeps the last good result.
  function run(undo, toast) {
    seq++;
    const mine = sim;
    mine.seq = seq;
    mine.busy = true;
    mine.undo = undo;
    mine.toastText = toast;
    const my = seq;
    const gen = P.S.gen;
    const words = argv(mine);
    if (bytes(words.join(" ")) > limits.argBytes) {
      mine.busy = false;
      mine.err = [{ severity: "error", message: "The simulation is too long to run here: its command line is over 64 KiB (the events and payloads). Take events back (backspace) or start again (x)." }];
      if (undo) undo();
      host.render();
      return null;
    }
    const { id, done } = bridge.start("run", { argv: ["--json", ...words], files: {} });
    mine.id = id;
    mine.again = null;
    page.busy++;
    host.render();
    done.then((res) => {
      if (sim !== mine || mine.seq !== my) return; // restarted, or a newer run
      const env = envOf(res);
      if (cancelled(env)) {
        // A write or reload queued (writing): asked again after it, the
        // same run (its result then says whether the model changed).
        if (mine.again) {
          const again = mine.again;
          mine.again = null;
          setTimeout(() => { if (sim === mine && mine.seq === my) run(again.undo, again.toast); }, 0);
          return;
        }
        mine.busy = false;
        if (undo) undo();
        return;
      }
      mine.busy = false;
      const shown = String(res.line || "").replace(/^domainforge --json /, "domainforge ");
      const ok = !!env && env.ok === true && res.exit === 0;
      if (res.ok !== false) ctx.logRead(mine.log, { shown, exit: res.exit, summary: ok ? simSummary(env.data) : (env && env.problems && env.problems[0] ? env.problems[0].message : res.error || res.stderr || "it failed") });
      if (!ok) {
        mine.err = (env && env.problems && env.problems.length) ? env.problems : [{ severity: "error", message: res.error || res.stderr || "the simulation failed" }];
        if (undo) undo();
      } else {
        mine.out = env.data;
        mine.probs = env.problems || [];
        mine.err = [];
        mine.gen = gen;
        if (toast) host.toast(toast);
      }
      mine.row = Math.max(mine.events.length - 1, 0);
    }).finally(() => {
      page.busy--;
      host.render();
    });
    return null;
  }

  function simSummary(d) {
    if (!d) return "";
    return plural((d.steps || []).length, "event") + ", " + oneLine(d.start) + " → " + oneLine(d.final) + (d.terminal ? " (terminal)" : "") + (d.completed ? "" : " (not every event fired)");
  }

  // writing: a write or reload is about to queue; a step in flight is
  // cancelled (it would delay the write in the worker's queue) and run
  // again after it, still busy meanwhile.
  function writing() {
    if (!sim || !sim.busy || !sim.id || sim.again) return;
    sim.again = { undo: sim.undo, toast: sim.toastText };
    bridge.send("cancel", { target: sim.id });
  }

  function reset() {
    sim = null;
    seq++;
  }

  function move(d) {
    if (sim) sim.row = Math.min(Math.max(sim.row + d, 0), Math.max(sim.events.length - 1, 0));
  }

  // body is the Simulate tab.
  function body(e) {
    if (!sim || !sameMachine()) {
      return [h("p", { class: "muted" }, "x on a state ([2], or the diagram's focused one) simulates from it: pick the events allowed, give each a payload, see every guard pass or fail. Nothing is written.")];
    }
    const out = [];
    const at = now();
    const term = (e.m.states || []).some((s) => s.name === at && s.terminal);
    out.push(h("p", { class: "mono" }, h("span", { class: "dim" }, "from "), cell(sim.from, "strong"), h("span", { class: "dim" }, " · now "), cell(at, "strong"), term ? h("span", { class: "good" }, " ◉ terminal") : null,
      sim.busy ? h("span", { class: "chip busy", role: "status" }, "running") : null));
    out.push(h("p", { class: "mono small" }, h("span", { class: "dim" }, "object "), cell(sim.object || "{}", "", 300), h("span", { class: "dim" }, "  (E edits it)"),
      sim.draft ? h("span", { class: "err-t" }, "  a draft that did not read is kept: E opens it") : null));
    if (sim.evDraft) out.push(h("p", { class: "mono small err-t" }, "the event ↯ " + oneLine(sim.evDraft.name) + " did not run: n offers it again with its payload"));
    if (sim.out && sim.gen !== P.S.gen) out.push(h("p", { class: "warn-t" }, "⚠ the model changed since this ran: x starts again"));
    for (const p of sim.err) out.push(h("p", { class: "error-text", role: "alert" }, "✖ " + oneLine(p.message, 1000)));
    // The run's rules: those that do not hold on the starting object (the
    // baseline a step's rules are compared with) and those never checked.
    const d = sim.out;
    if (d && (d.start_rules || []).length) {
      out.push(h("p", { class: "mono small", id: "fw-sim-start" }, h("span", { class: "dim" }, "at the start: "),
        ...d.start_rules.flatMap((rr, i) => [i ? h("span", { class: "dim" }, ", ") : null, cell(rr.rule, "strong", 80), " ", h("span", { class: "err-t" }, rr.result === "error" ? "cannot be evaluated" : "fails")])));
    }
    if (d && (d.unchecked || []).length) {
      out.push(h("p", { class: "mono small muted", id: "fw-sim-unchecked" }, plural(d.unchecked.length, "rule") + " not checked (the object leaves out a field they need): ",
        ...d.unchecked.slice(0, 20).flatMap((u, i) => [i ? ", " : "", cell(u.rule, "strong", 80), cell(" (" + (u.missing || []).join(", ") + ")", "dim", 120)]), d.unchecked.length > 20 ? " …" : ""));
    }
    if (!sim.events.length) {
      out.push(h("p", { class: "muted" }, "No events yet: n or enter picks one allowed in " + oneLine(at) + "."));
      return out;
    }
    const ul = h("ul", { class: "rows lc", id: "fw-sim", role: "listbox", tabindex: "0", "aria-label": "Simulation steps", "aria-activedescendant": "fsi-" + sim.row });
    sim.events.forEach((ev, i) => {
      const step = sim.out && i < sim.out.steps.length ? sim.out.steps[i] : null;
      const on = i === sim.row;
      const li = h("li", { role: "option", id: "fsi-" + i, "data-index": i, "aria-selected": on ? "true" : "false", class: "row sim" + (on && W.focus === "main" ? " on" : on ? " sel" : "") });
      const pl = ev.payload.trim() && ev.payload.trim() !== "{}" ? cell("  " + ev.payload.trim(), "dim", 120) : null;
      if (!step) put(li, h("span", { class: "dim" }, String(i + 1)), h("span", { class: "dim" }, "…"), cell("↯ " + ev.name, "ev"), pl);
      else {
        const fired = step.outcome === "fired";
        put(li, h("span", { class: "dim" }, String(i + 1)), h("span", { class: fired ? "good" : "err-t", "aria-label": step.outcome }, fired ? "✓" : "✖"), cell("↯ " + ev.name, "ev"),
          fired ? cell(step.from + " → " + step.to, "grow") : cell(step.outcome + " in " + step.from, "grow err-t"), pl);
        li.setAttribute("aria-label", "event " + oneLine(ev.name) + ": " + step.outcome + (fired ? ", " + oneLine(step.from) + " to " + oneLine(step.to) : " in " + oneLine(step.from)));
      }
      li.onclick = () => { sim.row = i; W.focus = "main"; host.render(); document.getElementById("fw-sim")?.focus(); };
      ul.append(li);
      if (step) {
        for (const c of step.candidates || []) {
          if (!c.guard && c.result === "pass" && didFire(step)) continue;
          const res = c.result === "pass" ? h("span", { class: "good" }, "pass") : h("span", { class: "err-t" }, c.result);
          ul.append(h("li", { role: "presentation", class: "cand mono small" }, cell(c.transition, "dim"), "  ", c.guard ? cell("λ " + c.guard, "", 200) : h("span", { class: "dim" }, "no guard"), "  ", res,
            c.result === "error" && c.error ? h("div", { class: "err-t" }, oneLine(c.error, 1000)) : null));
        }
        // The object's other machines with a transition on the event:
        // they take it together with this one, or none moves.
        for (const o of step.others || []) {
          const ok = o.outcome === "fired";
          ul.append(h("li", { role: "presentation", class: "cand other mono small" }, h("span", { class: "dim" }, "also "), cell(o.machine, "strong", 120), "  ",
            ok ? cell(o.from + " → " + o.to, "", 120) : cell(o.outcome + " in " + o.from, "err-t", 120), o.fired ? cell("  " + o.fired, "dim", 120) : null,
            o.note ? h("div", { class: ok ? "dim" : "err-t" }, oneLine(o.note, 600)) : null));
        }
        // What the fired transitions' effects changed (a value over 256
        // bytes comes cut, as text), then the object's rules whose result
        // changed with the step (a report, not a stop).
        for (const c of step.changes || []) {
          // A cut value is text ending "… (truncated: N bytes)": shown
          // as it is, the other as JSON.
          const v = (x) => (c.truncated && typeof x === "string" && /… \(truncated: \d+ bytes\)$/.test(x) ? x : valueText(x));
          ul.append(h("li", { role: "presentation", class: "cand change mono small" }, h("span", { class: "dim" }, "set "), cell(c.path, "strong", 120), h("span", { class: "dim" }, ": "),
            c.before === null || c.before === undefined ? h("span", { class: "dim" }, "(absent)") : cell(v(c.before), "", 200), h("span", { class: "dim" }, " → "), cell(v(c.after), "", 200),
            c.truncated ? h("span", { class: "dim" }, " (truncated)") : null));
        }
        for (const rr of step.rules || []) ul.append(ruleLine(rr));
        if (step.note) ul.append(h("li", { role: "presentation", class: "cand dim small" }, oneLine(step.note, 600)));
      }
    });
    out.push(ul);
    if (d && (d.note || d.changes_cut)) out.push(h("p", { class: "muted small", id: "fw-sim-note" }, oneLine(d.note || "the changes passed 64 KiB: later ones are not listed", 600)));
    // The object at the end (the status field and what effects set), when
    // it is the result of every event shown.
    if (sim.out && sim.out.object && typeof sim.out.object === "object" && sim.out.steps.length === sim.events.length) {
      out.push(h("p", { class: "mono small", id: "fw-sim-object" }, h("span", { class: "dim" }, "object now "), cell(valueText(sim.out.object), "", 400)));
    }
    out.push(h("p", { class: "muted small" }, "n enter next event · backspace takes one back · E object payload · x restarts from the focused state"));
    return out;
  }
  const didFire = (step) => step.outcome === "fired";
  // ruleLine is a rule whose result changed with a step: it fails now,
  // cannot be evaluated, holds again (after a fail or an error), now holds
  // (after unchecked) or is not checked (was: its result before).
  const ruleLine = (rr) => {
    if (rr.result === "unchecked") {
      return h("li", { role: "presentation", class: "cand rule-unchecked mono small" },
        h("span", { class: "dim", "aria-label": rr.result }, "· "), cell(rr.rule, "strong", 80), " ", h("span", { class: "dim" }, "is not checked: the object leaves out "), cell((rr.missing || []).join(", "), "", 120));
    }
    const again = rr.result === "pass";
    const what = again ? (rr.was === "unchecked" ? "now holds" : "holds again") : rr.result === "error" ? "cannot be evaluated" : "fails";
    return h("li", { role: "presentation", class: "cand rule-" + (again ? "pass" : "failed") + " mono small" },
      h("span", { class: again ? "good" : "warn-t", "aria-label": rr.result }, again ? "✓ " : "⚠ "), cell(rr.rule, "strong", 80), " ", h("span", { class: again ? "good" : "err-t" }, what),
      rr.was && !again ? h("span", { class: "dim" }, " (was " + (rr.was === "pass" ? "holding" : rr.was === "error" ? "an error" : rr.was === "unchecked" ? "not checked" : "failing") + ")") : null,
      rr.message && !again ? [h("span", { class: "dim" }, ": "), cell(rr.message, "", 300)] : null, rr.result === "error" && rr.error ? h("div", { class: "err-t" }, oneLine(rr.error, 1000)) : null);
  };
  // valueText is a payload value as one line of JSON (core writes them as
  // payloads are: a timestamp as RFC 3339, a duration as 1h30m).
  const valueText = (v) => {
    try {
      return JSON.stringify(v) ?? String(v);
    } catch {
      return String(v);
    }
  };

  function state() {
    if (!sim) return null;
    return { ref: sim.ref, from: sim.from, now: now(), events: sim.events.map((e) => e.name), payloads: sim.events.map((e) => e.payload), object: sim.object, draft: sim.draft, evDraft: sim.evDraft ? sim.evDraft.payload : "", busy: sim.busy,
      outcomes: sim.out ? sim.out.steps.map((s) => s.outcome) : [], final: sim.out ? sim.out.final : "",
      changes: sim.out ? sim.out.steps.map((s) => (s.changes || []).map((c) => c.path + ": " + (c.before === null || c.before === undefined ? "(absent)" : valueText(c.before)) + " → " + valueText(c.after))) : [],
      rules: sim.out ? sim.out.steps.map((s) => (s.rules || []).map((r) => r.rule + " " + r.result)) : [],
      others: sim.out ? sim.out.steps.map((s) => (s.others || []).map((o) => o.machine + " " + o.outcome + " " + o.from + "→" + o.to)) : [],
      truncated: sim.out ? sim.out.steps.map((s) => (s.changes || []).filter((c) => c.truncated).map((c) => c.path)) : [],
      startRules: sim.out ? (sim.out.start_rules || []).map((r) => r.rule + " " + r.result) : [],
      unchecked: sim.out ? (sim.out.unchecked || []).map((u) => u.rule) : [], note: sim.out ? sim.out.note || "" : "", changesCut: !!(sim.out && sim.out.changes_cut), err: sim.err.map((p) => p.message), argv: argv() };
  }
  const startCli = () => {
    const e = host.machine();
    const s = host.focusedState();
    return e && s ? cliOf(cmd(["machine", "simulate"], [e.ref], [["--from", s.name], ["--event", "EVENT"]])) : "";
  };
  const cli = () => (active() ? cliOf(argv()) : "");

  return { start, next, back, objectPayload, busy, active, writing, reset, move, body, state, startCli, cli };
}
