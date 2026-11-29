// Flows (evalrt's flow.go): runFlow, one run of a flow, as DomainForge's
// flow simulate runs it (docs/eval.md, Flows outside
// DomainForge): each step's event to its instances' machines (all or
// none), a blocked step's failure path and its compensation, an
// interruption in place of a step, and the locks another run holds. Each
// instance is an Engine (machine.ts) with no followed machine; every name
// the flow writes was worked out at generation.

import { EvaluationError } from "./brand.ts";
import type { Flow, FlowEvent, FlowExample, FlowInstance, FlowStep as DocStep, Machine } from "./document.ts";
import { Budget, CallCostly, CALL_BUDGET, Engine, block, fail, finitePayload, objType, ruleChange, wire, type BoundEvent, type Change, type MachineStep, type MPart, type Prepared, type Reason, type RuleChange, type RuleNow, type Unchecked } from "./machine.ts";
import type { Evaluator } from "./object.ts";
import { JsonNumber, checkPayload, coerce, readPayload, value, type P, type PMap } from "./payload.ts";
import type { Part } from "./parts.ts";
import { clipText, sortCodePoint } from "./text.ts";
import { CelMap, EvalErr, KindBadValue, KindTooCostly, KindTooLarge, KindUnsupported, errorf, type Value } from "./value.ts";

/** flowPart is the flow part: runFlow (this file), which index.ts hands to load when the bundle has flows; it adds no overloads. */
export const flowPart: Part = { name: "flow", overloads: [] };

const maxFlowInputs = 1000;
const maxFlowSteps = 1000;

export type FlowStatus = "done" | "failed" | "stuck" | "interrupted";

/** NothingReason is why a target drives nothing (the step just completes). */
export type NothingReason = "no_machine" | "no_event" | "unknown_event";
/** PartReason is the stable code for one target's part of a step (docs/eval.md, Flows outside DomainForge, the reason table). */
export type PartReason = NothingReason | Reason | "no_listener";
/** StepReason is the stable code for a step's outcome. */
export type StepReason = PartReason | "no_target" | "locked";
/** DeliveryReason is the stable code for a compensation delivered to one instance. */
export type DeliveryReason = "taken" | "not_taken" | "no_listener" | "too_large" | "locked";
export type StepOutcome = "fired" | "completed" | "blocked";

/** FlowInput is a flow run's input; a key present (null included, undefined not) is an input given. */
export type FlowInput = {
  flow: string;
  objects?: Record<string, unknown> | undefined;
  payloads?: Record<string, unknown> | undefined;
  failures?: Record<string, string | number | bigint | JsonNumber> | undefined;
  failurePayloads?: Record<string, unknown> | undefined;
  interrupt?: { when: string | number | bigint | JsonNumber; at: string; payload?: unknown } | undefined;
  held?: string[] | undefined;
};

export type FlowState = { machine: string; state: string; terminal: boolean };
export type FlowStart = { instance: string; object: string; implicit: boolean; reason?: "no_machine"; note?: string; machines: FlowState[]; start_rules: RuleChange[] };
export type FlowPart = { instance: string; event?: string; reason: PartReason; note?: string; machines: MachineStep[]; changes: Change[]; rules: RuleChange[] };
export type FlowDelivery = { instance: string; event: string; reason: DeliveryReason; note?: string; machines: MachineStep[]; changes: Change[]; rules: RuleChange[]; skipped?: "locked" };
export type FlowFailure = { when: string; number: number; event?: string; deliveries: FlowDelivery[] };
export type FlowInterruption = FlowFailure;
export type FlowStepResult = {
  step: number;
  command: string;
  instance?: string;
  event?: string;
  outcome: StepOutcome;
  reason: StepReason;
  note?: string;
  machines: MachineStep[];
  changes: Change[];
  rules: RuleChange[];
  locked?: string;
  holding?: string[];
  refused_by?: string;
  instances?: FlowPart[];
  failure?: FlowFailure;
};
export type FlowFinal = { instance: string; machines: FlowState[]; states: Record<string, string>; state: Record<string, unknown>; unchecked: Unchecked[] };
export type FlowRun = {
  flow: string;
  status: FlowStatus;
  at?: number;
  at_step?: string;
  reason?: "interruption_not_reached";
  note?: string;
  instances: FlowStart[];
  steps: FlowStepResult[];
  interruption?: FlowInterruption;
  final: FlowFinal[];
};

/** flowExamples lists every flow's examples, in model order. */
export function flowExamples(ev: Evaluator): FlowExample[] {
  return ev.d.flowExamples.map((x) => ({ ...x }));
}

/** flows lists the bundle's flows, in model order. */
export function flows(ev: Evaluator): string[] {
  return ev.d.flowOrder.map((f) => f.name);
}

/**
 * runFlow runs a flow, as flow simulate does. It throws an Error for an
 * unknown flow and an EvaluationError for a call that cannot run (its
 * kind says why). The input is never changed.
 */
export function runFlow(ev: Evaluator, input: FlowInput): FlowRun {
  // What a JSON caller cannot give (Go's FlowInput is a struct of maps
  // and a slice): checked first, before the flow is looked up.
  if (input === null || typeof input !== "object" || Array.isArray(input)) fail(errorf(KindBadValue, "the input is not a flow run: give {flow, ...}"));
  for (const k of ["objects", "payloads", "failures", "failurePayloads", "interrupt"] as const) {
    const v: unknown = input[k];
    if (v !== undefined && v !== null && (typeof v !== "object" || Array.isArray(v))) fail(errorf(KindBadValue, `${k} is not a mapping`));
  }
  if (input.held !== undefined && input.held !== null && (!Array.isArray(input.held) || input.held.some((n) => typeof n !== "string"))) {
    fail(errorf(KindBadValue, "held is not a list of instance names"));
  }
  const f = ev.d.flows.get(input.flow);
  if (f === undefined) throw new Error(`the bundle has no flow ${JSON.stringify(clipText(String(input.flow)))}`);
  try {
    return new Run(ev, f, input).run();
  } catch (e) {
    if (e instanceof CallCostly) throw new EvaluationError(errorf(KindTooCostly, `the call is too costly to evaluate (more than ${CALL_BUDGET} steps in all)`));
    throw e;
  }
}

/** given are a record's keys whose value is not undefined, as Go's map keys. */
function given(r: Record<string, unknown> | undefined): string[] {
  if (r === undefined || r === null) return [];
  return sortCodePoint(Object.keys(r).filter((k) => r[k] !== undefined));
}

function has(r: Record<string, unknown> | undefined, k: string): boolean {
  return r !== undefined && r !== null && Object.prototype.hasOwnProperty.call(r, k) && r[k] !== undefined;
}

/** flowNumber reads an integer: a safe-integer number, a bigint, or a JsonNumber that is one. */
function flowNumber(v: unknown): bigint | undefined {
  if (typeof v === "number") return Number.isSafeInteger(v) ? BigInt(v) : v % 1 === 0 && Number.isFinite(v) ? -1n : undefined;
  if (typeof v === "bigint") return v;
  if (v instanceof JsonNumber) return /^-?[0-9]+$/.test(v.text) ? BigInt(v.text) : -1n;
  return undefined;
}

/** flowIndex is the failure path or interruption ref picks among whens: a string its when exactly (one of them), an integer its number. */
function flowIndex(whens: string[], ref: unknown, what: string): number {
  const n = flowNumber(ref);
  if (n !== undefined) {
    if (n < 1n || n > BigInt(whens.length)) fail(errorf(KindBadValue, `${what} number ${n}: there are ${whens.length}`));
    return Number(n) - 1;
  }
  if (typeof ref !== "string") return fail(errorf(KindBadValue, `${what}: give its when (a string) or its number`));
  let found = -1;
  whens.forEach((w, i) => {
    if (w !== ref) return;
    if (found >= 0) fail(errorf(KindBadValue, `${what} ${JSON.stringify(clipText(ref))} names several; give its number`));
    found = i;
  });
  if (found < 0) fail(errorf(KindBadValue, `${what} ${JSON.stringify(clipText(ref))} names none`));
  return found;
}

/** readFlowPayload reads an input payload: null is {}, any other non-mapping bad_value. */
function readFlowPayload(v: unknown, what: string): PMap {
  if (v === null || v === undefined) return new Map();
  const r = readPayload(v);
  if (r instanceof EvalErr) return fail(errorf(r.kind, `${what}: ${r.message}`));
  if (!(r instanceof Map)) return fail(errorf(KindBadValue, `${what} is not a mapping of field names to values`));
  if (!finitePayload(r)) return fail(errorf(KindBadValue, `${what} holds a NaN or an infinity: not a finite number`));
  return r;
}

function clonePayload(v: P): P {
  if (Array.isArray(v)) return v.map(clonePayload);
  if (v instanceof Map) return new Map([...v].map(([k, x]) => [k, clonePayload(x)]));
  return v;
}

/** spell is the flow's event target as fi's object names it: the bare name in its own context, else qualified. */
function spell(fi: FlowInstance, target: string): string {
  const dot = target.indexOf(".");
  const own = fi.o.name.slice(0, fi.o.name.indexOf("."));
  return target.slice(0, dot) === own ? target.slice(dot + 1) : target;
}

function stepsOf(parts: MPart[]): MachineStep[] {
  return parts.map((p) => p.step);
}

type Part0 = { fi: FlowInstance; reason: NothingReason | ""; note: string; ev: BoundEvent; parts: MPart[]; ok: boolean; pre: Prepared | null; res: { changes: Change[]; rules: RuleChange[] } };

/** Run is one call. */
class Run {
  private readonly ev: Evaluator;
  private readonly f: Flow;
  private readonly insts = new Map<FlowInstance, Engine>();
  private readonly payloads = new Map<number, PMap>();
  private readonly fails = new Map<number, number>();
  private readonly fpay = new Map<number, PMap>();
  private it = -1;
  private itAt = 0;
  private itPay: PMap | null = null;
  private readonly elsewhere = new Set<string>();
  private holding: string[] = [];

  constructor(ev: Evaluator, f: Flow, input: FlowInput) {
    this.ev = ev;
    this.f = f;
    // 1. Counts (declared instances, as model.RunFlow counts them).
    if (f.steps.length > maxFlowSteps || f.instances.filter((x) => !x.implicit).length > maxFlowSteps) fail(errorf(KindTooLarge, `a flow run takes at most ${maxFlowSteps} steps and ${maxFlowSteps} instances`));
    const held = input.held ?? [];
    for (const n of [given(input.objects).length, given(input.payloads).length, given(input.failures).length, given(input.failurePayloads).length, held.length]) {
      if (n > maxFlowInputs) fail(errorf(KindTooLarge, `a flow run takes at most ${maxFlowInputs} entries of each input`));
    }
    // 2. Unsupported.
    if (f.unsupported !== "") fail(errorf(KindUnsupported, `the flow ${f.name}: ${f.unsupported}`));
    for (const fi of f.instances) {
      const fields = new Set<string>();
      for (const m of fi.o.machines) {
        if (m.field !== "" && fields.has(m.field)) fail(errorf(KindUnsupported, `two machines of ${clipText(fi.o.name)} share the status field ${clipText(m.field)}`));
        fields.add(m.field);
      }
    }
    // 3. Names.
    for (const k of given(input.objects)) {
      if (!f.byName.has(k)) fail(errorf(KindBadValue, `${JSON.stringify(clipText(k))} is no instance of the flow ${f.name}`));
    }
    const step = (k: string, what: string): number => {
      const i = f.byCommand.get(k);
      if (i === undefined) return fail(errorf(KindBadValue, `${what}: ${JSON.stringify(clipText(k))} is no step of the flow ${f.name}`));
      return i;
    };
    for (const k of given(input.payloads)) {
      if ((f.steps[step(k, "a payload")] as DocStep).event === "") fail(errorf(KindBadValue, `step ${k} has no event to carry a payload`));
    }
    for (const k of given(input.failures)) {
      const i = step(k, "a failure");
      const whens = (f.steps[i] as DocStep).failures.map((x) => x.when);
      this.fails.set(i, flowIndex(whens, (input.failures as Record<string, unknown>)[k], `step ${k}'s failure path`));
    }
    for (const k of given(input.failurePayloads)) {
      const i = step(k, "a failure payload");
      const st = f.steps[i] as DocStep;
      if (st.failures.length === 0 || (st.failures[this.fails.get(i) ?? 0] as FlowEvent).event === "") fail(errorf(KindBadValue, `step ${k}'s failure path has no event to carry a payload`));
    }
    const it = input.interrupt;
    if (it !== undefined && it !== null) {
      this.it = flowIndex(
        f.interruptions.map((x) => x.when),
        it.when,
        "the interruption",
      );
      if (typeof it.at !== "string" || it.at === "") fail(errorf(KindBadValue, "an interruption takes the place of a step: name it"));
      this.itAt = step(it.at, "the interruption's step");
      if (it.payload !== undefined && (f.interruptions[this.it] as FlowEvent).event === "") fail(errorf(KindBadValue, "the interruption has no event to carry a payload"));
    }
    held.forEach((n, i) => {
      const fi = f.byName.get(n);
      if (fi === undefined || fi.implicit) fail(errorf(KindBadValue, `${JSON.stringify(clipText(String(n)))} is no declared instance of the flow ${f.name}`));
      if (!f.held.has(n)) fail(errorf(KindBadValue, `the instance ${n} has no lock: no step holds it, or it is not shared`));
      if (held.slice(0, i).includes(n)) fail(errorf(KindBadValue, `the instance ${n} is held twice`));
      this.elsewhere.add(n);
    });
    // 4. Reading, in flow order.
    f.steps.forEach((st, i) => {
      if (has(input.payloads, st.command)) this.payloads.set(i, readFlowPayload((input.payloads as Record<string, unknown>)[st.command], `the payload of step ${st.command}`));
    });
    f.steps.forEach((st, i) => {
      if (has(input.failurePayloads, st.command)) this.fpay.set(i, readFlowPayload((input.failurePayloads as Record<string, unknown>)[st.command], `the failure payload of step ${st.command}`));
    });
    if (it !== undefined && it !== null && it.payload !== undefined) this.itPay = readFlowPayload(it.payload, "the interruption's payload");
    const givenObj = new Map<FlowInstance, PMap>();
    for (const fi of f.instances) {
      if (has(input.objects, fi.name)) givenObj.set(fi, readFlowPayload((input.objects as Record<string, unknown>)[fi.name], `the object of the instance ${fi.name}`));
    }
    const starts = new Map<FlowInstance, PMap>();
    for (const fi of f.instances) {
      let obj = givenObj.get(fi) ?? null;
      if (fi.with !== null) {
        const merged: PMap = new Map();
        for (const [k, v] of fi.with) merged.set(k, clonePayload(v));
        for (const [k, v] of givenObj.get(fi) ?? new Map<string, P>()) merged.set(k, v);
        obj = merged;
      }
      obj ??= new Map();
      const err = checkPayload(obj);
      if (err !== undefined) fail(errorf(err.kind, `the object of the instance ${fi.name}: ${err.message}`));
      starts.set(fi, obj);
    }
    // 5. Conversions, in the same order.
    const conv = (target: string, p: PMap | undefined | null, what: string): void => {
      if (p === undefined || p === null || target === "") return;
      const v = coerce(ev.scope, objType(target), p, "event", 0);
      if (v instanceof EvalErr) fail(errorf(v.kind, `${what}: ${v.message}`));
    };
    f.steps.forEach((st, i) => conv(st.target, this.payloads.get(i), `the payload of step ${st.command}`));
    f.steps.forEach((st, i) => {
      const p = this.fpay.get(i);
      if (p !== undefined) conv((st.failures[this.fails.get(i) ?? 0] as FlowEvent).target, p, `the failure payload of step ${st.command}`);
    });
    if (this.it >= 0) conv((f.interruptions[this.it] as FlowEvent).target, this.itPay, "the interruption's payload");
    const budget = new Budget();
    for (const fi of f.instances) {
      const bound = coerce(ev.scope, objType(fi.o.name), starts.get(fi) as PMap, "object", 0);
      if (bound instanceof EvalErr) fail(errorf(bound.kind, `the object of the instance ${fi.name}: ${bound.message}`));
      const s = new Engine(ev, fi.o, budget);
      s.obj = bound as CelMap;
      for (const m of fi.o.machines) {
        let st = fi.starts.get(m.name) ?? "";
        if (st === "") {
          const init = m.states.find((x) => x.initial);
          if (init === undefined) continue; // it never moves
          st = init.name;
        }
        s.states.set(m, st);
      }
      this.insts.set(fi, s);
    }
  }

  private eng(fi: FlowInstance): Engine {
    return this.insts.get(fi) as Engine;
  }

  run(): FlowRun {
    const f = this.f;
    const out: FlowRun = { flow: f.name, status: "done", instances: [], steps: [], final: [] };
    for (const fi of f.instances) {
      const s = this.eng(fi);
      s.setStatus();
      const fs: FlowStart = { instance: fi.name, object: fi.o.name, implicit: fi.implicit, machines: [], start_rules: [] };
      if (fi.o.machines.length === 0) {
        fs.reason = "no_machine";
        fs.note = `${fi.o.name} has no machine`;
      }
      fs.machines = flowStates(s);
      for (const rl of s.exprRules()) {
        const res = s.evalRule(rl);
        const now = res.result as RuleNow; // a rule with an expression is never prose
        s.ruleWas.set(rl, now);
        if (now === "fail" || now === "error" || now === "unsupported") fs.start_rules.push(ruleChange(rl.id, now, "", res.error));
      }
      out.instances.push(fs);
    }
    for (let i = 0; i < f.steps.length; i++) {
      const st = f.steps[i] as DocStep;
      if (this.it >= 0 && this.itAt === i) {
        out.interruption = this.interrupt();
        out.status = "interrupted";
        out.at = i + 1;
        out.at_step = st.command;
        break;
      }
      const res = this.step(i, st);
      if (res.outcome !== "blocked") {
        this.lock(st, res);
        out.steps.push(res);
        continue;
      }
      out.status = "stuck";
      out.at = i + 1;
      out.at_step = st.command;
      if (st.failures.length > 0) {
        res.failure = this.failure(i, st);
        out.status = "failed";
      }
      out.steps.push(res);
      if (this.it >= 0 && this.itAt > i) {
        out.reason = "interruption_not_reached";
        out.note = `the run ended ${out.status} at step ${i + 1}, before the interruption at step ${this.itAt + 1}`;
      }
      break;
    }
    for (const fi of f.instances) {
      const s = this.eng(fi);
      s.setStatus();
      const states: Record<string, string> = {};
      for (const [m, st] of s.states) states[m.name] = st;
      const unchecked: Unchecked[] = [];
      for (const rl of s.o.rules) {
        const missing = s.unchecked.get(rl);
        if (missing !== undefined) unchecked.push({ id: rl.id, missing: [...missing] });
      }
      out.final.push({ instance: fi.name, machines: flowStates(s), states, state: wire(s.dated(s.obj, objType(s.o.name), 0)) as Record<string, unknown>, unchecked });
    }
    return out;
  }

  /** bind is the event target names, spelt and resolved for fi, with its payload p bound to what it resolves to. */
  private bind(fi: FlowInstance, target: string, p: PMap | null | undefined): BoundEvent {
    const s = this.eng(fi);
    const name = spell(fi, target);
    const be: BoundEvent = { name, target: s.resolve(name), value: null };
    const pl: PMap = p ?? new Map();
    if (be.target !== "" && !be.target.includes(":") && this.ev.d.objects.has(be.target)) {
      const v = coerce(this.ev.scope, objType(be.target), pl, "event", 0);
      if (v instanceof EvalErr) {
        be.err = v;
        be.value = value(pl);
      } else be.value = v as Value;
      return be;
    }
    be.value = value(pl);
    return be;
  }

  private step(i: number, st: DocStep): FlowStepResult {
    const out: FlowStepResult = { step: i + 1, command: st.command, outcome: "completed", reason: "no_target", machines: [], changes: [], rules: [] };
    if (st.targets.length > 0) out.instance = (st.targets[0] as FlowInstance).name;
    if (st.event !== "") out.event = st.event;
    for (const n of st.named) {
      if (this.elsewhere.has(n)) {
        out.outcome = "blocked";
        out.reason = "locked";
        out.locked = n;
        out.note = `another run holds the lock of ${n}`;
        return out;
      }
    }
    if (st.targets.length === 0) {
      out.reason = "no_target";
      out.note = "the step drives no instance";
      return out;
    }
    const parts: Part0[] = [];
    let drives = 0;
    let refused = -1;
    st.targets.forEach((fi, k) => {
      const [reason, note] = drivesNothing(fi, st);
      const p: Part0 = { fi, reason, note, ev: { name: "", target: "", value: null }, parts: [], ok: false, pre: null, res: { changes: [], rules: [] } };
      parts.push(p);
      if (reason !== "") return;
      drives++;
      const s = this.eng(fi);
      p.ev = this.bind(fi, st.target, this.payloads.get(i));
      [p.parts, p.ok] = s.decide(p.ev);
      if (p.ok) {
        p.pre = s.prepare(p.parts);
        if (p.pre === null) p.ok = false;
      }
      if (!p.ok && refused < 0) refused = k;
    });
    const first = parts[0] as Part0;
    if (drives === 0) {
      out.reason = first.reason as NothingReason;
      out.note = first.note;
      if (parts.length === 1) return out;
    } else if (refused < 0) {
      for (const p of parts) if (p.pre !== null) this.eng(p.fi).commit(p.pre, p.res);
      out.outcome = "fired";
      out.reason = "fired";
    } else {
      out.outcome = "blocked";
      if (parts.length === 1) [out.reason, out.note] = blockedWhy(first.fi, first.ev.name, first.parts);
      else {
        const by = (parts[refused] as Part0).fi.name;
        out.reason = "instance_refused";
        out.refused_by = by;
        out.note = `the instance ${by} does not take ${st.event}, so none moves`;
        parts.forEach((p, k) => {
          if (k !== refused && p.reason === "") block(p.parts, "instance_refused", by);
        });
      }
    }
    parts.forEach((p, k) => {
      const fp: FlowPart = { instance: p.fi.name, reason: p.reason === "" ? "fired" : p.reason, machines: stepsOf(p.parts), changes: p.res.changes, rules: p.res.rules };
      let note = p.note;
      if (p.reason === "") {
        fp.event = p.ev.name;
        if (out.outcome === "fired") fp.reason = "fired";
        else if (!p.ok) [fp.reason, note] = blockedWhy(p.fi, p.ev.name, p.parts);
        else {
          fp.reason = "instance_refused";
          note = `the instance ${out.refused_by ?? ""} does not take ${st.event}, so none moves`;
        }
      }
      if (note !== "") fp.note = note;
      if (k === 0) {
        out.machines = fp.machines;
        out.changes = fp.changes;
        out.rules = fp.rules;
      }
      if (parts.length > 1) (out.instances ??= []).push(fp);
    });
    if (out.note === "") delete out.note;
    return out;
  }

  private lock(st: DocStep, out: FlowStepResult): void {
    for (const n of st.holds) if (!this.holding.includes(n)) this.holding.push(n);
    for (const n of st.releases) this.holding = this.holding.filter((x) => x !== n);
    if (this.holding.length > 0) out.holding = [...this.holding];
  }

  /** compensate delivers a compensation event to fi: each machine with a transition on it moves on its own. */
  private compensate(fi: FlowInstance, target: string, p: PMap | null | undefined): FlowDelivery {
    const s = this.eng(fi);
    const ev = this.bind(fi, target, p);
    const parts = s.parts(ev);
    const d: FlowDelivery = { instance: fi.name, event: ev.name, reason: "taken", machines: [], changes: [], rules: [] };
    const fired = parts.some((x) => x.step.outcome === "fired");
    if (parts.length === 0) {
      d.reason = "no_listener";
      d.note = `no machine of ${fi.o.name} has a transition on ${ev.name}`;
    } else if (!fired) {
      d.reason = "not_taken";
      d.note = `no machine of ${fi.o.name} can take ${ev.name} now`;
    } else {
      const pre = s.prepare(parts);
      if (pre === null) {
        d.reason = "too_large";
        d.note = `the effects of ${ev.name} would pass the payload limits, so nothing moves`;
      } else {
        const res = { changes: [] as Change[], rules: [] as RuleChange[] };
        s.commit(pre, res);
        d.reason = "taken";
        d.changes = res.changes;
        d.rules = res.rules;
      }
    }
    d.machines = stepsOf(parts);
    return d;
  }

  private failure(i: number, st: DocStep): FlowFailure {
    const fi = this.fails.get(i) ?? 0;
    const fp = st.failures[fi] as FlowEvent;
    const out: FlowFailure = { when: fp.when, number: fi + 1, deliveries: [] };
    if (fp.event !== "") out.event = fp.event;
    if (fp.target === "") return out;
    for (const inst of fp.targets) {
      if (this.elsewhere.has(inst.name)) out.deliveries.push(skipped(inst, spell(inst, fp.target)));
      else out.deliveries.push(this.compensate(inst, fp.target, this.fpay.get(i)));
    }
    return out;
  }

  private interrupt(): FlowInterruption {
    const it = this.f.interruptions[this.it] as FlowEvent;
    const out: FlowInterruption = { when: it.when, number: this.it + 1, deliveries: [] };
    if (it.event !== "") out.event = it.event;
    if (it.target === "") return out;
    for (const inst of it.targets) {
      if (this.elsewhere.has(inst.name)) {
        const name = spell(inst, it.target);
        if (listens(this.eng(inst), name)) out.deliveries.push(skipped(inst, name));
        continue;
      }
      const d = this.compensate(inst, it.target, this.itPay);
      if (d.machines.length > 0) out.deliveries.push(d);
    }
    return out;
  }
}

function skipped(fi: FlowInstance, ev: string): FlowDelivery {
  return { instance: fi.name, event: ev, reason: "locked", note: `another run holds the lock of ${fi.name}`, machines: [], changes: [], rules: [], skipped: "locked" };
}

/** listens reports whether a machine of s with a state has a transition on the event name names (no guard is evaluated). */
function listens(s: Engine, name: string): boolean {
  const ev: BoundEvent = { name, target: s.resolve(name), value: null };
  return s.o.machines.some((m) => s.states.has(m) && m.transitions.some((t) => s.on(t, ev)));
}

/** drivesNothing is why step st drives nothing on fi, or "". */
function drivesNothing(fi: FlowInstance, st: DocStep): [NothingReason | "", string] {
  if (fi.o.machines.length === 0) return ["no_machine", `${fi.o.name} has no machine`];
  if (st.event === "") return ["no_event", "the step has no event"];
  if (st.target === "") return ["unknown_event", `the event ${st.event} resolves to nothing`];
  return ["", ""];
}

/** blockedWhy is the reason and note of an instance that did not take an event: no listener, or the first machine listed that did not fire. */
function blockedWhy(fi: FlowInstance, ev: string, parts: MPart[]): [Reason | "no_listener", string] {
  for (const p of parts) {
    if (p.step.outcome !== "fired") return [p.step.reason, `machine ${p.m.name} is ${p.step.outcome}: ${p.step.reason}`];
  }
  return ["no_listener", `no machine of ${fi.o.name} has a transition on ${ev}`];
}

function flowStates(s: Engine): FlowState[] {
  const out: FlowState[] = [];
  for (const m of s.o.machines) {
    const st = s.states.get(m);
    if (st !== undefined) out.push({ machine: m.name, state: st, terminal: ((m as Machine).byName.get(st) as { terminal: boolean }).terminal });
  }
  return out;
}
