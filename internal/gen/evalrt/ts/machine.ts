// Machines (evalrt's machine.go): step (one event) and simulate (a
// sequence of them), as DomainForge's machine simulate runs them
// (docs/eval.md, Machines outside DomainForge): every
// machine of the object takes an event together or not at all, the first
// candidate whose guard passes fires, effects are evaluated on the object
// before the event and set at once, and the rules that read a changed
// field are evaluated again.

import { Decimal } from "./decimal.ts";
import { EvaluationError, isDuration, isTimestamp } from "./brand.ts";
import type { Expression, Field, Machine, MachineExample, Obj, Rule, Transition } from "./document.ts";
import { Run } from "./expr.ts";
import { baselineSteps, info, objectVars, type ErrorInfo, type Evaluator, type RuleResult } from "./object.ts";
import { JsonNumber, checkPayload, coerce, readPayload, value, type DocType, type P, type PMap } from "./payload.ts";
import { MAX_INT64, clipText, sortCodePoint, utf8Len } from "./text.ts";
import { CelMap, EvalErr, KindBadValue, KindNoOverload, KindTooCostly, KindTooLarge, KindTypeError, KindUnsupported, Uint, errorf, typeName, type Value } from "./value.ts";
import type { Part } from "./parts.ts";

/** machinePart is the machine part: step and simulate (this file), which index.ts hands to load when the bundle has machines; it adds no overloads. */
export const machinePart: Part = { name: "machine", overloads: [] };

/** MAX_SIM_EVENTS is the most events one simulation takes. */
export const MAX_SIM_EVENTS = 1000;
/** CALL_BUDGET is the most steps one call's evaluations take in all. */
export const CALL_BUDGET = 10_000_000;
const maxSimValue = 256;
const maxNative = 64;

export type Outcome = "fired" | "rejected" | "blocked" | "unknown";

/** Reason is the stable code for a machine's outcome (docs/eval.md, Machine results); in a flow run a machine whose instance's step did not take the event together is instance_refused. */
export type Reason = "fired" | "no_transition" | "unknown_event" | "no_guard_passed" | "guard_error" | "effect_error" | "unsupported" | "machine_refused" | "too_large" | "instance_refused";

/** RuleNow is a rule's result after a step, or at the start (a rule with an expression is never prose). */
export type RuleNow = "pass" | "fail" | "error" | "unsupported" | "unchecked";

/** Candidate is one transition that could take an event, with its guard's result (or its effects' error). */
export type Candidate = { transition: string; to: string; result: "pass" | "fail" | "error"; error?: ErrorInfo };

/** MachineStep is what one machine did with an event. */
export type MachineStep = {
  machine: string;
  from: string;
  to: string;
  outcome: Outcome;
  fired?: string;
  candidates: Candidate[];
  reason: Reason;
  refused_by?: string;
};

/** Change is one value the effects changed: full values (JSON-safe), and the text DomainForge shows for a side whose JSON is over 256 bytes. */
export type Change = { path: string; before: unknown; after: unknown; truncated?: boolean; clipped?: { before?: string; after?: string } };

/** RuleChange is a rule whose result changed with a step, or one that does not hold at the start. */
export type RuleChange = { id: string; result: RuleNow; was?: RuleNow; missing?: string[]; error?: ErrorInfo };

/** Unchecked is a rule not checked: evaluating it needed a field the object leaves out. */
export type Unchecked = { id: string; missing: string[] };

/** StepResult is what one event did. */
export type StepResult = { event: string; outcome: Outcome; taken: boolean; machines: MachineStep[]; changes: Change[]; rules: RuleChange[] };

/** StepOutput is step's result: the step, the object and states after it, and the rules not checked. */
export type StepOutput = StepResult & { state: Record<string, unknown>; states: Record<string, string>; unchecked: Unchecked[] };

/** SimEvent is one event of a simulation. */
export type SimEvent = { name: string; payload?: unknown };

/** SimInput is a simulation: the object, the machine followed (default its first), its start state, other machines' states, the state and the events. */
export type SimInput = { object: string; machine?: string | undefined; from?: string | undefined; states?: Record<string, string> | undefined; state?: unknown; events: SimEvent[] };

/** SimResult is a simulation's result (model.SimOutput's projection). */
export type SimResult = {
  machine: string;
  start: string;
  final: string;
  terminal: boolean;
  completed: boolean;
  start_rules: RuleChange[];
  unchecked: Unchecked[];
  steps: StepResult[];
  state: Record<string, unknown>;
  states: Record<string, string>;
};

/** StepOptions are step's options: the machine followed and machines' states by name. */
export type StepOptions = { machine?: string | undefined; states?: Record<string, string> | undefined };

/** machineExamples lists every machine's examples, in model order. */
export function machineExamples(ev: Evaluator): MachineExample[] {
  return ev.machineExamples();
}

/** step delivers one event to the object's machines, on the state given (never changed): simulate with one event. */
export function step(ev: Evaluator, object: string, state: unknown, event: string, payload?: unknown, opts?: StepOptions): StepOutput {
  const res = simulate(ev, { object, machine: opts?.machine, states: opts?.states, state, events: [{ name: event, payload }] });
  return { ...(res.steps[0] as StepResult), state: res.state, states: res.states, unchecked: res.unchecked };
}

/** CallCostly stops a call past CALL_BUDGET (flow.ts catches it too). */
export class CallCostly {}

/** Budget is one call's steps across its evaluations, shared by a flow run's instances. */
export class Budget {
  n = 0;
  spend(k: number): void {
    this.n += k;
    if (this.n > CALL_BUDGET) throw new CallCostly();
  }
}

/**
 * simulate steps the object's machines through the events, as machine
 * simulate does. It throws an Error for an unknown object and an
 * EvaluationError for a call that cannot run (its kind says why).
 */
export function simulate(ev: Evaluator, input: SimInput): SimResult {
  // What a JSON caller cannot give (Go's SimInput is a struct and its
  // events a slice): checked first, before the object is looked up.
  if (input === null || typeof input !== "object") fail(errorf(KindBadValue, "the input is not a simulation: give {object, events, ...}"));
  if (input.events !== undefined && input.events !== null && !Array.isArray(input.events)) fail(errorf(KindBadValue, "events is not a list of events"));
  const o = ev.d.objects.get(input.object);
  if (o === undefined) throw new Error(`the bundle has no object ${JSON.stringify(clipText(String(input.object)))}`);
  try {
    return new Sim(ev, o, input).run();
  } catch (e) {
    if (e instanceof CallCostly) throw new EvaluationError(errorf(KindTooCostly, `the call is too costly to evaluate (more than ${CALL_BUDGET} steps in all)`));
    throw e;
  }
}

/** BoundEvent is an event's name, what it resolves to, and its payload bound to that (err: it does not convert there). */
export type BoundEvent = { name: string; target: string; value: Value; err?: EvalErr | undefined };

/** MPart is one machine's part of an event. */
export type MPart = { m: Machine; step: MachineStep; set: Map<Field, Value> | null; listen: boolean };

/** Prepared is an event's fired transitions worked out and checked, not yet applied. */
export type Prepared = { next: CelMap; effectFields: Field[]; moved: Map<Machine, string> };

export const fail = (e: EvalErr): never => {
  throw new EvaluationError(e);
};

export const objType = (name: string): DocType => ({ kind: "object", elem: null, object: name, scale: null, date: false });

/** readMap reads a state or an event's payload (what: how the refusal names it): a mapping, within the limits, holding no NaN and no infinity. */
export function readMap(v: unknown, what: string): PMap {
  if (v === null || v === undefined) return new Map();
  const r = readPayload(v);
  if (r instanceof EvalErr) fail(r);
  if (!(r instanceof Map)) fail(errorf(KindBadValue, "a payload is not a mapping of field names to values"));
  if (!finitePayload(r as PMap)) fail(errorf(KindBadValue, `${what} holds a NaN or an infinity: not a finite number`));
  return r as PMap;
}

/** finitePayload reports whether a read payload value holds no NaN and no infinite double, at any depth and under any key (evalrt's finitePayload). */
export function finitePayload(v: P): boolean {
  if (typeof v === "number") return Number.isFinite(v);
  if (Array.isArray(v)) return v.every(finitePayload);
  if (v instanceof Map) {
    for (const e of v.values()) if (!finitePayload(e)) return false;
  }
  return true;
}

/** Engine is one object's machines, states and rules during a call (Sim's, and each instance's in a flow run, flow.ts). */
export class Engine {
  readonly ev: Evaluator;
  readonly o: Obj;
  /** m is the machine followed; null in a flow run. */
  m: Machine | null = null;
  readonly states = new Map<Machine, string>();
  obj: CelMap = new CelMap();
  readonly budget: Budget;
  readonly ruleWas = new Map<Rule, RuleNow>();
  readonly unchecked = new Map<Rule, string[]>();
  /** evErr is why the event being delivered does not bind to its object: each guard and effect evaluated on it errs so. */
  private evErr: EvalErr | undefined;

  /** dated is v with each value its declared type t makes a date (a date field's, a list date's elements, an embedded object's date fields) written as its UTC day, 2026-03-02: DomainForge's PayloadValue form of a declared field. Any other timestamp stays one, written RFC 3339. */
  dated(v: Value | undefined, t: DocType | null, depth: number): Value | undefined {
    if (t === null || depth > 32) return v;
    if (isTimestamp(v)) return t.date ? v.toString().slice(0, 10) : v;
    if (Array.isArray(v)) {
      const elem = t.kind === "list" ? t.elem : null;
      return elem === null ? v : v.map((e) => this.dated(e, elem, depth + 1) as Value);
    }
    if (v instanceof CelMap) {
      const o = t.kind === "object" ? this.ev.d.objects.get(t.object) : undefined;
      if (o === undefined) return v;
      const out = new CelMap();
      v.keys.forEach((k, i) => out.set(k, this.dated(v.vals[i], (typeof k === "string" ? o.byName.get(k)?.typ : undefined) ?? null, depth + 1) as Value));
      return out;
    }
    return v;
  }

  constructor(ev: Evaluator, o: Obj, budget: Budget) {
    this.ev = ev;
    this.o = o;
    this.budget = budget;
  }
  /** resolve is the object name resolves to from the object (Resolution.Object), or "". */
  resolve(name: string): string {
    const t = this.o.names.get(name);
    if (t !== undefined) return t;
    if (name.includes(":")) return this.ev.d.imported.has(name) ? name : "";
    let full = name;
    if (!name.includes(".")) full = this.o.name.slice(0, this.o.name.indexOf(".")) + "." + name;
    return this.ev.d.objects.has(full) ? full : "";
  }

  spend(n: number): void {
    this.budget.spend(n);
  }

  setStatus(): void {
    for (const m of this.o.machines) {
      const st = this.states.get(m);
      if (st !== undefined && m.field !== "") this.obj.set(m.field, (m.byName.get(st) as { value: string }).value);
    }
    this.obj = sortedMap(this.obj);
  }

  exprRules(): Rule[] {
    return this.o.rules.filter((r) => r.ex !== null);
  }

  evalRule(rl: Rule): RuleResult {
    const [res, n] = baselineSteps(rl, this.obj, null);
    this.spend(n);
    if (res.result === "unchecked") this.unchecked.set(rl, res.missing ?? []);
    else this.unchecked.delete(rl);
    return res;
  }

  on(t: Transition, e: BoundEvent): boolean {
    return t.event === e.name || (e.target !== "" && t.target === e.target);
  }

  vars(e: BoundEvent): Map<string, Value> {
    const vars = objectVars(this.obj);
    if (!this.o.byName.has("event")) vars.set("event", e.value);
    return vars;
  }

  evaluate(ex: Expression, vars: Map<string, Value>): Value {
    if (ex.typeError !== "") return errorf(KindTypeError, `it does not type-check: ${ex.typeError}`);
    if (ex.unsupported !== "") return errorf(KindUnsupported, ex.unsupported);
    const r = new Run(vars);
    const v = r.evaluate(ex.node as NonNullable<Expression["node"]>);
    this.spend(r.steps);
    return v;
  }

  guard(t: Transition, vars: Map<string, Value>): [Candidate["result"], EvalErr | undefined] {
    const g = t.guard as Expression;
    if (this.evErr !== undefined && g.typeError === "" && g.unsupported === "") return ["error", this.evErr];
    const v = this.evaluate(t.guard as Expression, vars);
    if (typeof v === "boolean") return [v ? "pass" : "fail", undefined];
    if (v instanceof EvalErr) return ["error", v];
    return ["error", errorf(KindNoOverload, `the guard gave a ${typeName(v)}, not true or false`)];
  }

  effects(t: Transition, vars: Map<string, Value>): Map<Field, Value> | EvalErr {
    const set = new Map<Field, Value>();
    if (this.evErr !== undefined && !t.effects.some((ef) => ef.ex.typeError !== "" || ef.ex.unsupported !== "")) return this.evErr;
    for (const ef of t.effects) {
      const v = this.evaluate(ef.ex, vars);
      if (v instanceof EvalErr) return errorf(v.kind, `the effect on ${ef.field.name}: ${v.message}`);
      const pv = native(v, 0);
      if (pv instanceof EvalErr) return errorf(pv.kind, `the effect on ${ef.field.name}: ${pv.message}`);
      const cv = coerce(this.ev.scope, ef.field.typ, pv, ef.field.name, 0);
      if (cv instanceof EvalErr) return errorf(cv.kind, `the effect on ${ef.field.name}: its value does not fit the field: ${cv.message}`);
      if (cv === null) return errorf(KindBadValue, `the effect on ${ef.field.name} gave null; an effect sets a value`);
      if (nonFinite(cv, 0)) return errorf(KindBadValue, `the effect on ${ef.field.name}: its value is or holds a NaN or an infinity, which no field can hold`);
      set.set(ef.field, cv);
    }
    return set;
  }

  deliver(m: Machine, e: BoundEvent, vars: Map<string, Value>): MPart {
    const state = this.states.get(m) as string;
    const st: MachineStep = { machine: m.name, from: state, to: state, outcome: "rejected", candidates: [], reason: "no_transition" };
    const p: MPart = { m, step: st, set: null, listen: m.transitions.some((t) => this.on(t, e)) };
    let stopped = false;
    let reason: Reason = "guard_error";
    let fired = "";
    for (const t of m.transitions) {
      if (t.from !== state || !this.on(t, e)) continue;
      if (stopped) break;
      const cand: Candidate = { transition: t.key, to: t.to, result: "pass" };
      let err: EvalErr | undefined;
      if (t.guard !== null) [cand.result, err] = this.guard(t, vars);
      let effectErr = false;
      if (cand.result === "pass" && fired === "" && t.effects.length > 0) {
        const set = this.effects(t, vars);
        if (set instanceof EvalErr) {
          cand.result = "error";
          err = set;
          effectErr = true;
        } else p.set = set;
      }
      if (err !== undefined && cand.result === "error") cand.error = info(err);
      if (cand.result === "pass" && fired === "") {
        fired = t.key;
        st.to = t.to;
      } else if (cand.result === "error" && fired === "") {
        stopped = true;
        reason = effectErr ? "effect_error" : "guard_error";
        if (err !== undefined && err.kind === KindUnsupported) reason = "unsupported";
      }
      st.candidates.push(cand);
    }
    if (fired !== "") {
      st.outcome = "fired";
      st.fired = fired;
      st.reason = "fired";
    } else if (stopped) {
      st.outcome = "blocked";
      st.reason = reason;
    } else if (e.target === "" && !p.listen) {
      st.outcome = "unknown";
      st.reason = "unknown_event";
    } else if (st.candidates.length === 0) {
      st.outcome = "rejected";
      st.reason = "no_transition";
    } else {
      st.outcome = "blocked";
      st.reason = "no_guard_passed";
    }
    return p;
  }

  ruleChanges(changed: Set<string>): RuleChange[] {
    const out: RuleChange[] = [];
    for (const rl of this.exprRules()) {
      const ex = rl.ex as Expression;
      if (ex.typeError === "" && !ex.reads.some((f) => changed.has(f)) && !(ex.deep && ex.reads.length === 0)) continue;
      const res = this.evalRule(rl);
      const before = this.ruleWas.get(rl) as RuleNow;
      const now = res.result as RuleNow; // a rule with an expression is never prose
      this.ruleWas.set(rl, now);
      if (now === before) continue;
      out.push(ruleChange(rl.id, now, before, res.error, res.missing));
    }
    return out;
  }

  /** parts works out each machine's part of e on the object before it, applying nothing: the followed machine's first (when there is one), then each other with a transition on the event. */
  parts(e: BoundEvent): MPart[] {
    const vars = this.vars(e);
    this.evErr = e.err;
    try {
      const parts: MPart[] = [];
      if (this.m !== null) parts.push(this.deliver(this.m, e, vars));
      for (const m of this.o.machines) {
        if (m === this.m || !this.states.has(m)) continue;
        const p = this.deliver(m, e, vars);
        if (p.listen) parts.push(p);
      }
      return parts;
    } finally {
      this.evErr = undefined;
    }
  }

  /** decide works out what every machine does with e: ok when they take it together; else those that fired are blocked, naming the first that did not. */
  decide(e: BoundEvent): [MPart[], boolean] {
    const parts = this.parts(e);
    let refuser = -1;
    let anyFired = false;
    parts.forEach((p, i) => {
      if (p.listen && p.step.outcome !== "fired" && refuser < 0) refuser = i;
      anyFired = anyFired || p.step.outcome === "fired";
    });
    if (refuser >= 0 && anyFired) block(parts, "machine_refused", (parts[refuser] as MPart).m.name);
    return [parts, refuser < 0 && anyFired];
  }

  /** prepare works out the object after the fired transitions (values and status fields at once) and checks it against the payload limits: null when it would pass them (every part that fired is then blocked). */
  prepare(parts: MPart[]): Prepared | null {
    const next = new CelMap();
    this.obj.keys.forEach((k, i) => next.set(k, this.obj.vals[i] as Value));
    const effectFields: Field[] = [];
    const moved = new Map<Machine, string>();
    for (const p of parts) {
      if (p.step.outcome !== "fired") continue;
      moved.set(p.m, p.step.to);
      for (const f of this.o.fields) {
        if (p.set !== null && p.set.has(f)) {
          next.set(f.name, p.set.get(f) as Value);
          effectFields.push(f);
        }
      }
    }
    for (const m of this.o.machines) {
      const to = moved.get(m);
      if (to !== undefined && m.field !== "") next.set(m.field, (m.byName.get(to) as { value: string }).value);
    }
    const sorted = sortedMap(next);
    if (checkPayload(payloadValue(this.dated(sorted, objType(this.o.name), 0)) as P) !== undefined) {
      block(parts, "too_large", "");
      return null;
    }
    return { next: sorted, effectFields, moved };
  }

  /** commit applies a prepared event, and lists the changes and the rules whose result changed. */
  commit(pre: Prepared, out: { changes: Change[]; rules: RuleChange[] }): void {
    const sorted = pre.next;
    const changed = new Set<string>();
    sorted.keys.forEach((k, i) => {
      const before = this.obj.get(k as string);
      if (goJSON(before) !== goJSON(sorted.vals[i] as Value)) changed.add(k as string);
    });
    for (const f of this.o.fields) {
      if (!pre.effectFields.includes(f)) continue;
      out.changes.push(...changes(f.name, this.dated(this.obj.get(f.name), f.typ, 0), this.dated(sorted.get(f.name), f.typ, 0)));
    }
    this.obj = sorted;
    for (const [m, to] of pre.moved) this.states.set(m, to);
    out.rules = this.ruleChanges(changed);
  }
}

/** Sim is one call. */
class Sim extends Engine {
  private readonly events: BoundEvent[] = [];

  constructor(ev: Evaluator, o: Obj, input: SimInput) {
    super(ev, o, new Budget());
    if (o.machines.length === 0) fail(errorf(KindUnsupported, `object ${clipText(o.name)} has no machine`));
    const fields = new Set<string>();
    for (const m of o.machines) {
      if (m.field !== "" && fields.has(m.field)) fail(errorf(KindUnsupported, `two machines of ${clipText(o.name)} share the status field ${clipText(m.field)}`));
      fields.add(m.field);
    }
    const events = input.events ?? [];
    if (events.length > MAX_SIM_EVENTS) fail(errorf(KindTooLarge, `a simulation takes at most ${MAX_SIM_EVENTS} events; this one has ${events.length}`));
    const raw = readMap(input.state, "the state");
    const payloads: PMap[] = [];
    events.forEach((e, i) => {
      if (e === undefined || e === null || typeof e.name !== "string" || e.name === "") fail(errorf(KindBadValue, `event ${i + 1} has no name`));
      payloads.push(readMap(e.payload, `the payload of event ${i + 1} (${clipText(e.name)})`));
    });
    this.m = o.machines[0] as Machine;
    this.starts(input, raw);
    events.forEach((e, i) => {
      const be: BoundEvent = { name: e.name, target: this.resolve(e.name), value: null };
      const pl = payloads[i] as PMap;
      if (be.target !== "" && !be.target.includes(":") && ev.d.objects.has(be.target)) {
        const v = coerce(ev.scope, objType(be.target), pl, "event", 0);
        if (v instanceof EvalErr) fail(errorf(v.kind, `the payload of event ${i + 1} (${clipText(e.name)}): ${v.message}`));
        be.value = v as Value;
      } else be.value = value(pl);
      this.events.push(be);
    });
    const bound = coerce(ev.scope, objType(o.name), raw, "object", 0);
    if (bound instanceof EvalErr) fail(bound);
    this.obj = bound as CelMap;
  }

  private starts(input: SimInput, raw: PMap): void {
    const o = this.o;
    const states = input.states ?? {};
    if (input.machine !== undefined && input.machine !== "") {
      const m = o.machines.find((x) => x.name === input.machine);
      if (m === undefined) fail(errorf(KindBadValue, `${clipText(o.name)} has no machine ${clipText(String(input.machine))}`));
      this.m = m as Machine;
    }
    const followed = this.m as Machine;
    for (const k of sortCodePoint(Object.keys(states))) {
      if (!o.machines.some((m) => m.name === k)) fail(errorf(KindBadValue, `${clipText(o.name)} has no machine ${clipText(k)}`));
    }
    for (const m of o.machines) {
      let st = Object.prototype.hasOwnProperty.call(states, m.name) ? String(states[m.name] ?? "") : "";
      if (m === followed && input.from !== undefined && input.from !== "") st = input.from;
      if (st === "" && m.field !== "" && raw.has(m.field)) {
        const v = raw.get(m.field);
        if (typeof v !== "string") fail(errorf(KindBadValue, `${m.field}: the status value of ${m.name} is not a string`));
        const named = m.states.filter((s) => s.value === v);
        if (named.length !== 1) fail(errorf(KindBadValue, `${m.field}: ${JSON.stringify(clipText(v as string))} names ${named.length} states of ${m.name}; give its state in states`));
        st = (named[0] as { name: string }).name;
      }
      if (st === "") {
        const init = m.states.find((s) => s.initial);
        if (init === undefined) {
          if (m === followed) fail(errorf(KindBadValue, `${m.name} has no initial state; give the state to start from`));
          continue;
        }
        st = init.name;
      }
      if (!m.byName.has(st)) fail(errorf(KindBadValue, `${m.name} has no state ${clipText(st)}`));
      this.states.set(m, st);
    }
  }

  run(): SimResult {
    this.setStatus();
    const followed = this.m as Machine;
    const startRules: RuleChange[] = [];
    for (const rl of this.exprRules()) {
      const res = this.evalRule(rl);
      const now = res.result as RuleNow; // a rule with an expression is never prose
      this.ruleWas.set(rl, now);
      if (now === "fail" || now === "error" || now === "unsupported") startRules.push(ruleChange(rl.id, now, "", res.error));
    }
    const start = this.states.get(followed) as string;
    const steps: StepResult[] = [];
    let completed = true;
    for (const e of this.events) {
      const st = this.event(e);
      completed = completed && st.outcome === "fired";
      steps.push(st);
    }
    const final = this.states.get(followed) as string;
    const unchecked: Unchecked[] = [];
    for (const rl of this.o.rules) {
      const missing = this.unchecked.get(rl);
      if (missing !== undefined) unchecked.push({ id: rl.id, missing: [...missing] });
    }
    const states: Record<string, string> = {};
    // Defined, not assigned: a machine named __proto__ (a hand-made bundle) is a key like any other.
    for (const [m, st] of this.states) Object.defineProperty(states, m.name, { value: st, enumerable: true, writable: true, configurable: true });
    return {
      machine: followed.name,
      start,
      final,
      terminal: (followed.byName.get(final) as { terminal: boolean }).terminal,
      completed,
      start_rules: startRules,
      unchecked,
      steps,
      state: wire(this.dated(this.obj, objType(this.o.name), 0)) as Record<string, unknown>,
      states,
    };
  }

  private event(e: BoundEvent): StepResult {
    const [parts, ok] = this.decide(e);
    const out: StepResult = { event: e.name, outcome: "rejected", taken: false, machines: [], changes: [], rules: [] };
    if (ok) {
      const pre = this.prepare(parts);
      if (pre !== null) {
        this.commit(pre, out);
        out.taken = true;
      }
    }
    out.machines = parts.map((p) => p.step);
    out.outcome = (parts[0] as MPart).step.outcome;
    return out;
  }
}

export function ruleChange(id: string, result: RuleNow, was0: RuleNow | "", error: ErrorInfo | undefined, missing?: string[]): RuleChange {
  const r: RuleChange = { id, result };
  if (was0 !== "") r.was = was0;
  if (missing !== undefined && missing.length > 0) r.missing = [...missing];
  if (error !== undefined) r.error = error;
  return r;
}

export function block(parts: MPart[], reason: Reason, by: string): void {
  for (const p of parts) {
    const st = p.step;
    if (st.outcome !== "fired") continue;
    st.outcome = "blocked";
    st.to = st.from;
    delete st.fired;
    st.reason = reason;
    if (by !== "") st.refused_by = by;
  }
}

/** sortedMap is m with its (string) keys in code-point order, as a payload's. */
function sortedMap(m: CelMap): CelMap {
  const out = new CelMap();
  for (const k of sortCodePoint(m.keys as string[])) out.set(k, m.get(k) as Value);
  return out;
}

/** native is an effect's value as plain payload values (internal/expr's native): a uint an int, a map's keys strings, at most 64 levels. */
function native(v: Value, depth: number): P | EvalErr {
  if (depth > maxNative) return errorf(KindTooLarge, "the value nests too deeply");
  if (v === null || typeof v === "string" || typeof v === "bigint" || typeof v === "number" || typeof v === "boolean") return v;
  if (v instanceof Decimal || isTimestamp(v) || isDuration(v)) return v;
  if (v instanceof Uint) {
    if (v.u > MAX_INT64) return errorf(KindBadValue, `${v.u} is too large for an integer`);
    return v.u;
  }
  if (Array.isArray(v)) {
    const out: P[] = [];
    for (const e of v) {
      const n = native(e, depth + 1);
      if (n instanceof EvalErr) return n;
      out.push(n);
    }
    return out;
  }
  if (v instanceof CelMap) {
    const out: PMap = new Map();
    for (let i = 0; i < v.keys.length; i++) {
      const k = v.keys[i];
      if (typeof k !== "string") return errorf(KindBadValue, `a map key ${String(k instanceof Uint ? k.u : k)} is not a string`);
      const n = native(v.vals[i] as Value, depth + 1);
      if (n instanceof EvalErr) return n;
      out.set(k, n);
    }
    return out;
  }
  return errorf(KindBadValue, `a value of type ${typeName(v)} cannot be stored in a field`);
}

/** nonFinite reports whether v is or holds a NaN or an infinite double. */
function nonFinite(v: Value, depth: number): boolean {
  if (depth > 72) return false;
  if (typeof v === "number") return !Number.isFinite(v);
  if (Array.isArray(v)) return v.some((e) => nonFinite(e, depth + 1));
  if (v instanceof CelMap) return v.vals.some((e) => nonFinite(e, depth + 1));
  return false;
}

/** changes lists what differs between two values at path: two mappings key by key (keys sorted), anything else as one value, compared by the JSON text of their PayloadValue form. */
function changes(path: string, before: Value | undefined, after: Value | undefined): Change[] {
  if (before instanceof CelMap && after instanceof CelMap) {
    const keys = new Set<string>([...(before.keys as string[]), ...(after.keys as string[])]);
    const out: Change[] = [];
    for (const k of sortCodePoint([...keys])) out.push(...changes(path + "." + k, before.get(k), after.get(k)));
    return out;
  }
  const bj = goJSON(before);
  const aj = goJSON(after);
  if (bj === aj) return [];
  const ch: Change = { path, before: wire(before), after: wire(after) };
  const cb = clipJSON(bj);
  const ca = clipJSON(aj);
  if (cb !== undefined || ca !== undefined) {
    ch.truncated = true;
    ch.clipped = {};
    if (cb !== undefined) ch.clipped.before = cb;
    if (ca !== undefined) ch.clipped.after = ca;
  }
  return [ch];
}

/**
 * clipJSON is DomainForge's cut of a JSON text over 256 bytes: its first
 * 256 bytes less the multi-byte UTF-8 sequence the 256th byte belongs to
 * (complete or not), then how long it was. In code points: those that end
 * within the first 256 bytes, less a multi-byte one ending at the 256th.
 */
function clipJSON(text: string): string | undefined {
  const total = utf8Len(text);
  if (total <= maxSimValue) return undefined;
  let used = 0;
  let end = 0;
  for (const ch of text) {
    const w = utf8Len(ch);
    if (used + w > maxSimValue || (used + w === maxSimValue && w > 1)) break;
    used += w;
    end += ch.length;
    if (used === maxSimValue) break;
  }
  return `${text.slice(0, end)}… (truncated: ${total} bytes)`;
}

/** payloadValue is a value in DomainForge's PayloadValue form, as a payload: a timestamp, a duration and a decimal their text. */
function payloadValue(v: Value | undefined): P {
  if (v === undefined || v === null) return null;
  if (isTimestamp(v)) return v.toString();
  if (isDuration(v)) return goDuration(v.ns);
  if (v instanceof Decimal) return v.toString();
  if (v instanceof Uint) return v.u;
  if (Array.isArray(v)) return v.map(payloadValue);
  if (v instanceof CelMap) {
    const out: PMap = new Map();
    v.keys.forEach((k, i) => out.set(k as string, payloadValue(v.vals[i])));
    return out;
  }
  return v as P;
}

const hex = "0123456789abcdef";

/** goQuote is s as Go's encoding/json writes a string: HTML-escaped, U+2028 and U+2029 escaped, a lone surrogate as U+FFFD itself (3 bytes, unescaped), as Go writes the U+FFFD its decoder reads one as, and invalid UTF-8. */
function goQuote(s: string): string {
  let out = '"';
  for (const ch of s) {
    const c = ch.codePointAt(0) as number;
    if (c < 0x80) {
      if (c >= 0x20 && c !== 0x22 && c !== 0x5c && c !== 0x3c && c !== 0x3e && c !== 0x26) out += ch;
      else if (c === 0x22) out += '\\"';
      else if (c === 0x5c) out += "\\\\";
      else if (c === 0x08) out += "\\b";
      else if (c === 0x0c) out += "\\f";
      else if (c === 0x0a) out += "\\n";
      else if (c === 0x0d) out += "\\r";
      else if (c === 0x09) out += "\\t";
      else out += "\\u00" + hex[c >> 4] + hex[c & 0xf];
    } else if (c >= 0xd800 && c <= 0xdfff) out += "\ufffd";
    else if (c === 0x2028 || c === 0x2029) out += "\\u202" + hex[c & 0xf];
    else out += ch;
  }
  return out + '"';
}

/** goJSON is the JSON text Go's encoding/json writes of a value's PayloadValue form (absent is null). */
export function goJSON(v: Value | undefined): string {
  return goJSONOf(payloadValue(v));
}

function goJSONOf(p: P): string {
  if (p === null) return "null";
  if (typeof p === "boolean") return p ? "true" : "false";
  if (typeof p === "bigint") return p.toString();
  if (typeof p === "number") return Object.is(p, -0) ? "-0" : String(p);
  if (typeof p === "string") return goQuote(p);
  if (Array.isArray(p)) return "[" + p.map(goJSONOf).join(",") + "]";
  if (p instanceof Map) return "{" + sortCodePoint([...p.keys()]).map((k) => goQuote(k) + ":" + goJSONOf(p.get(k) as P)).join(",") + "}";
  return goQuote(String(p));
}

/** goDuration is Go's time.Duration.String. */
export function goDuration(ns: bigint): string {
  const neg = ns < 0n;
  let u = neg ? -ns : ns;
  let out = "";
  const frac = (prec: number): void => {
    let digits = "";
    let print = false;
    for (let i = 0; i < prec; i++) {
      const d = u % 10n;
      print = print || d !== 0n;
      if (print) digits = d.toString() + digits;
      u /= 10n;
    }
    if (print) out = "." + digits + out;
  };
  if (u < 1000000000n) {
    if (u === 0n) return "0s";
    let unit: string;
    let prec: number;
    if (u < 1000n) [unit, prec] = ["ns", 0];
    else if (u < 1000000n) [unit, prec] = ["µs", 3];
    else [unit, prec] = ["ms", 6];
    out = unit;
    frac(prec);
    out = u.toString() + out;
  } else {
    out = "s";
    frac(9);
    out = (u % 60n).toString() + out;
    u /= 60n;
    if (u > 0n) {
      out = (u % 60n).toString() + "m" + out;
      u /= 60n;
      if (u > 0n) out = u.toString() + "h" + out;
    }
  }
  return neg ? "-" + out : out;
}

const maxSafe = 9007199254740991n;

/** wire is a value in the wire form: JSON-safe, an int outside ±(2^53 − 1) a JsonNumber (its JSON the string of its digits), which an int field takes back. */
export function wire(v: Value | undefined): unknown {
  if (v === undefined || v === null) return null;
  if (typeof v === "bigint") return v > maxSafe || v < -maxSafe ? new JsonNumber(v.toString()) : Number(v);
  if (v instanceof Uint) return v.u > maxSafe ? new JsonNumber(v.u.toString()) : Number(v.u);
  if (Array.isArray(v)) return v.map(wire);
  if (v instanceof CelMap) {
    const o: Record<string, unknown> = {};
    v.keys.forEach((k, i) => Object.defineProperty(o, k as string, { value: wire(v.vals[i]), enumerable: true, writable: true, configurable: true }));
    return o;
  }
  const p = payloadValue(v);
  return p;
}
