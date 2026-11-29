// Objects (evalrt's object.go): checkObject (an instance's fields, as
// model.CheckInstance, and its rules, as the simulator's baseline) and
// testRule (a rule on a payload, as rule test), over a loaded bundle.

import { EvaluationError, isDuration, isTimestamp } from "./brand.ts";
import { Decimal } from "./decimal.ts";
import { loadDocument, type DocCase, type Expression, type Field, type Loaded, type MachineExample, type Obj, type Rule } from "./document.ts";
import { Run } from "./expr.ts";
import type { Part } from "./parts.ts";
import { checkPayload, coerce, describe, readPayload, sortedKeys, type DocType, type P, type PMap, type Scope } from "./payload.ts";
import { Double, JsonNumber } from "./payload.ts";
import { clipText, utf8Len } from "./text.ts";
import { CelMap, EvalErr, KindBadValue, KindNoOverload, KindTypeError, KindUnsupported, errorf, typeName, type Value } from "./value.ts";

export const MAX_ISSUES = 1000;
const maxIssueMessage = 1024;

/** ErrorInfo is an evaluation's error as a result carries it: its kind and a message in this runtime's own words. */
export type ErrorInfo = { kind: string; message: string };

/** FieldIssue is one way a state is not a valid instance. */
export type FieldIssue = {
  path: string;
  /** required, null, type, scale, enum, min, max, min_length, max_length, pattern, format, constraint, constraint_error or unsupported */
  kind: string;
  /** the constraint a constraint, constraint_error or unsupported issue is about */
  constraint?: string;
  message: string;
};

export type RuleOutcome = "pass" | "fail" | "error" | "unchecked" | "unsupported" | "prose";

/** RuleResult is a rule's result on a state or a payload. */
export type RuleResult = {
  id: string;
  severity: string;
  message: string;
  requirements: string[];
  result: RuleOutcome;
  error?: ErrorInfo;
  missing?: string[];
};

/** ObjectCheck is checkObject's result: ok when no field has an issue and no rule of severity error fails, errs or is unsupported. */
export type ObjectCheck = { ok: boolean; fields: FieldIssue[]; truncated?: boolean; rules: RuleResult[] };

/** Case is one of a rule's test cases; its payload is an input value, JSON-safe (an int past 2^53 a JsonNumber, a decimal a Decimal, each written as its text). */
export type Case = { rule: string; name: string; expect: "pass" | "fail"; payload: Record<string, unknown> };

export { EvaluationError };

export function info(e: EvalErr): ErrorInfo {
  return { kind: e.kind, message: e.message };
}

/**
 * load reads and checks a bundle document with the runtime parts parts
 * (index.ts's load passes the ones its module was generated with); it
 * throws when the document is refused, a LoadError naming the part when
 * it needs one it was not given.
 */
export function load(data: string, parts: readonly Part[] = []): Evaluator {
  return new Evaluator(loadDocument(data, parts));
}

/** toInput is a payload value as a caller gives it, JSON-safe: an int past 2^53 a JsonNumber of its digits (which reads back as the int), a whole double a Double. */
function toInput(v: P): unknown {
  if (v === null || typeof v === "boolean" || typeof v === "string" || v instanceof Decimal || isTimestamp(v) || isDuration(v)) return v;
  if (typeof v === "bigint") return v >= -9007199254740991n && v <= 9007199254740991n ? Number(v) : new JsonNumber(v.toString());
  if (typeof v === "number") return Number.isSafeInteger(v) ? new Double(v) : v;
  if (Array.isArray(v)) return v.map(toInput);
  return mapInput(v);
}

function mapInput(m: PMap): Record<string, unknown> {
  const o: Record<string, unknown> = {};
  for (const [k, x] of m) Object.defineProperty(o, k, { value: toInput(x), enumerable: true, writable: true, configurable: true });
  return o;
}

/** Evaluator evaluates one bundle. */
export class Evaluator {
  /** d is the loaded bundle and scope its conversions' (machine.ts reads them). */
  readonly d: Loaded;
  readonly scope: Scope;
  constructor(d: Loaded) {
    this.d = d;
    const cache = new Map<string, Map<string, DocType>>();
    const fields = (name: string): Map<string, DocType> | undefined => {
      let m = cache.get(name);
      if (m === undefined) {
        const o = d.objects.get(name);
        if (o === undefined) return undefined;
        m = new Map(o.fields.map((f) => [f.name, f.typ]));
        cache.set(name, m);
      }
      return m;
    };
    this.scope = { fields, parts: d.parts };
  }
  /** model is the model the bundle was generated from. */
  model(): string {
    return this.d.model;
  }
  fingerprint(): string {
    return this.d.fingerprint;
  }
  /** objects lists the bundle's objects, in model order. */
  objects(): string[] {
    return this.d.order.map((o) => o.name);
  }
  /** cases lists every rule's test cases, in model order (fresh copies). */
  cases(): Case[] {
    return this.d.cases.map((c: DocCase) => ({ rule: c.rule, name: c.name, expect: c.expect as "pass" | "fail", payload: mapInput(c.payload) }));
  }
  /** machineExamples lists every machine's examples (one step DomainForge took at generation), in model order. */
  machineExamples(): MachineExample[] {
    return this.d.examples.map((x) => ({ ...x }));
  }

  /**
   * checkObject checks a state against an object: its fields (presence,
   * types, enums, constraints) and its rules. It throws an Error for an
   * unknown object, and an EvaluationError for a state over the payload
   * limits (too_large) or one that is no mapping (bad_value).
   */
  checkObject(name: string, state: unknown): ObjectCheck {
    return this.checkObjectPaths(name, state).check;
  }

  /**
   * checkObjectPaths is checkObject, with each field issue's path as
   * segments (paths[i] is fields[i]'s): an object key a string, a list
   * index a number, built as the check walks, so a key holding "." or "["
   * is one segment (standard.ts's issues; the Go runtime has no
   * counterpart); and copy, the state as it was read and checked (each
   * property read once, before any check) as a plain object, as
   * toInput writes a payload value. It throws as checkObject does.
   */
  checkObjectPaths(name: string, state: unknown): { check: ObjectCheck; paths: PathSegment[][]; copy: () => Record<string, unknown> } {
    const o = this.d.objects.get(name);
    if (o === undefined) throw new Error(`the bundle has no object ${JSON.stringify(clipText(name))}`);
    const raw = this.read(state);
    const ic = new InstanceCheck(this.d, this.scope);
    ic.object(o, raw, "", null, "");
    const rs: PMap = new Map();
    for (const [k, v] of raw) if (!ic.bad.has(k)) rs.set(k, v);
    const e = checkPayload(rs);
    if (e !== undefined) throw new EvaluationError(e);
    const bound = coerce(this.scope, { kind: "object", elem: null, object: o.name, scale: null, date: false }, rs, "object", 0);
    if (bound instanceof EvalErr) throw new EvaluationError(bound);
    const rules = o.rules.map((rl) => baseline(rl, bound as CelMap, ic.bad));
    const ok =
      ic.issues.length === 0 &&
      !rules.some((r) => r.severity === "error" && (r.result === "fail" || r.result === "error" || r.result === "unsupported"));
    const check: ObjectCheck = ic.truncated ? { ok, fields: ic.issues, truncated: true, rules } : { ok, fields: ic.issues, rules };
    return { check, paths: ic.at.map(segments), copy: () => mapInput(raw) };
  }

  private read(state: unknown): PMap {
    if (state === null || state === undefined) {
      throw new EvaluationError(errorf(KindBadValue, "the state is null: give a mapping of field names to values ({} is an empty one)"));
    }
    const v = readPayload(state);
    if (v instanceof EvalErr) throw new EvaluationError(v);
    if (!(v instanceof Map)) throw new EvaluationError(errorf(KindBadValue, "the state is not a mapping of field names to values"));
    return v;
  }

  /**
   * testRule evaluates a rule on a payload as rule test RULE --payload
   * does. It throws an Error for an unknown rule; a payload that does not
   * bind is the result error.
   */
  testRule(id: string, payload?: unknown): RuleResult {
    const rl = this.d.rules.get(id);
    if (rl === undefined) throw new Error(`the bundle has no rule ${JSON.stringify(clipText(id))}`);
    const res = ruleResult(rl);
    if (rl.ex === null) return { ...res, result: "prose" };
    if (rl.ex.typeError !== "") return { ...res, result: "error", error: { kind: KindTypeError, message: `it does not type-check: ${rl.ex.typeError}` } };
    const vars = this.bind(rl.obj, payload);
    if (vars instanceof EvalErr) return { ...res, result: "error", error: info(vars) };
    return outcome(res, rl.ex, vars);
  }

  private bind(o: Obj, payload: unknown): Map<string, Value> | EvalErr {
    const v = readPayload(payload === null || payload === undefined ? {} : payload);
    if (v instanceof EvalErr) return v;
    if (!(v instanceof Map)) return errorf(KindBadValue, "the payload is not a mapping of field names to values");
    const raw = v;
    const self: P = raw.has("self") ? (raw.get("self") as P) : raw;
    const e = checkPayload(self);
    if (e !== undefined) return e;
    const vars = new Map<string, Value>();
    for (const name of sortedKeys(raw)) {
      const f = o.byName.get(name);
      if (f !== undefined) {
        const cv = coerce(this.scope, f.typ, raw.get(name) as P, name, 0);
        if (cv instanceof EvalErr) return cv;
        vars.set(name, cv);
      }
    }
    if (!o.byName.has("self")) {
      const cv = coerce(this.scope, { kind: "object", elem: null, object: o.name, scale: null, date: false }, self, "self", 0);
      if (cv instanceof EvalErr) return cv;
      vars.set("self", cv);
    }
    return vars;
  }
}

function ruleResult(rl: Rule): { id: string; severity: string; message: string; requirements: string[] } {
  return { id: rl.id, severity: rl.severity, message: rl.message, requirements: [...rl.requirements] };
}

type Base = ReturnType<typeof ruleResult>;

function baseline(rl: Rule, obj: CelMap, dropped: ReadonlySet<string> | null): RuleResult {
  return baselineSteps(rl, obj, dropped)[0];
}

/**
 * baselineSteps is a rule on a bound object as the simulator's baseline evaluates it (evalRule, docs/eval.md, Rule
 * results), and the steps its evaluation took: unchecked without evaluating it when it reads a field in dropped
 * (checkObject's fields that do not convert), else evaluated, and unchecked when that ended in an absent-field error.
 */
export function baselineSteps(rl: Rule, obj: CelMap, dropped: ReadonlySet<string> | null): [RuleResult, number] {
  const res = ruleResult(rl);
  if (rl.ex === null) return [{ ...res, result: "prose" }, 0];
  if (rl.ex.typeError !== "") return [{ ...res, result: "error", error: { kind: KindTypeError, message: `it does not type-check: ${rl.ex.typeError}` } }, 0];
  const missing = dropped === null ? [] : rl.ex.reads.filter((f) => dropped.has(f));
  if (missing.length > 0) return [{ ...res, result: "unchecked", missing }, 0];
  const [out, n, absent] = outcomeAbsent(res, rl.ex, objectVars(obj));
  if (out.result === "error" && absent !== "" && obj.get(absent) === undefined) return [{ ...res, result: "unchecked", missing: [absent] }, n];
  return [out, n];
}

/** objectVars binds a bound object to a rule's variables: each key it has, and self (unless it has a key self). */
export function objectVars(obj: CelMap): Map<string, Value> {
  const vars = new Map<string, Value>();
  for (let i = 0; i < obj.keys.length; i++) vars.set(obj.keys[i] as string, obj.vals[i] as Value);
  if (!vars.has("self")) vars.set("self", obj);
  return vars;
}

function outcome(res: Base, ex: Expression, vars: Map<string, Value>): RuleResult {
  return outcomeAbsent(res, ex, vars)[0];
}

/** outcomeAbsent is a rule's result on vars, the steps it took, and the absent field the error it ended in arose reading ("" when none). */
function outcomeAbsent(res: Base, ex: Expression, vars: Map<string, Value>): [RuleResult, number, string] {
  if (ex.unsupported !== "") return [{ ...res, result: "unsupported", error: { kind: KindUnsupported, message: ex.unsupported } }, 0, ""];
  const r = new Run(vars);
  const v = r.evaluate(ex.node as NonNullable<Expression["node"]>);
  if (typeof v === "boolean") return [{ ...res, result: v ? "pass" : "fail" }, r.steps, ""];
  if (v instanceof EvalErr) return [{ ...res, result: v.kind === KindUnsupported ? "unsupported" : "error", error: info(v) }, r.steps, v.absent];
  return [{ ...res, result: "error", error: { kind: KindNoOverload, message: `it gave a ${typeName(v)}, not true or false` } }, r.steps, ""];
}

/** PathSegment is one step of a field issue's path: an object key, or a list index. */
export type PathSegment = string | number;

/** Seg is a path's last segment and the path above it (null: the top), shared as the check walks. */
type Seg = { readonly up: Seg | null; readonly key: PathSegment };

function segments(s: Seg | null): PathSegment[] {
  const out: PathSegment[] = [];
  for (let x = s; x !== null; x = x.up) out.push(x.key);
  return out.reverse();
}

/** InstanceCheck is one checkObject's field checks (model.CheckInstance). */
class InstanceCheck {
  readonly issues: FieldIssue[] = [];
  /** at is each issue's path, as segments (issues[i]'s is at[i]). */
  readonly at: (Seg | null)[] = [];
  truncated = false;
  readonly bad = new Set<string>();
  private bads = 0;
  private readonly d: Loaded;
  private readonly scope: Scope;
  constructor(d: Loaded, scope: Scope) {
    this.d = d;
    this.scope = scope;
  }

  add(path: string, at: Seg | null, kind: string, msg0: string, constraint?: string): void {
    if (this.issues.length >= MAX_ISSUES) {
      this.truncated = true;
      return;
    }
    this.at.push(at);
    const msg = clipBytes(msg0, maxIssueMessage);
    this.issues.push(constraint === undefined ? { path, kind, message: msg } : { path, kind, constraint, message: msg });
  }

  object(o: Obj, m: PMap, prefix: string, up: Seg | null, top: string): void {
    for (const f of o.fields) {
      const path = prefix === "" ? f.name : prefix + "." + f.name;
      const at: Seg = { up, key: f.name };
      const t = top === "" ? f.name : top;
      if (!m.has(f.name)) {
        if (f.required || f.identity) {
          this.add(path, at, "required", `${path} is ${f.required ? "required" : "an identity field"} and absent`);
        }
        continue;
      }
      this.field(f, m.get(f.name) as P, path, at, t);
    }
  }

  field(f: Field, x: P, path: string, at: Seg, top: string): void {
    if (x === null) {
      this.add(path, at, "null", `${path} is null: null is no value; leave the field out`);
      return;
    }
    let converted = true;
    if (f.typ.kind === "list") {
      if (!Array.isArray(x)) {
        this.typeIssue(f.typ, x, path, at, top);
        return;
      }
      x.forEach((el, i) => {
        if (!this.value(f, f.typ.elem as DocType, el, `${path}[${i}]`, { up: at, key: i }, top)) converted = false;
      });
    } else converted = this.value(f, f.typ, x, path, at, top);
    if (converted) this.constraints(f, x, path, at);
  }

  value(f: Field, t: DocType, x: P, path: string, at: Seg, top: string): boolean {
    if (x === null) {
      this.add(path, at, "null", `${path} is null: null is no value; leave the field out`);
      return true;
    }
    if (t.kind === "dyn" || t.kind === "list") return true;
    if (t.kind === "object") {
      if (!(x instanceof Map)) {
        this.typeIssue(t, x, path, at, top);
        return false;
      }
      const before = this.bads;
      this.object(this.d.objects.get(t.object) as Obj, x, path, at, top);
      return this.bads === before;
    }
    const cv = coerce(this.scope, { ...t, scale: null }, x, path, 0);
    if (cv instanceof EvalErr) {
      this.typeIssue(t, x, path, at, top);
      return false;
    }
    if (t.scale !== null && cv instanceof Decimal && cv.places() > t.scale) {
      this.add(path, at, "scale", `${path}: ${cv.toString()} has more places than its scale ${t.scale}`);
      this.bad.add(top);
      this.bads++;
      return false;
    }
    if (f.enum.length > 0 && !f.enumValues.some((e) => enumEqual(e, cv))) {
      this.add(path, at, "enum", `${path} is not one of its values (${f.enum.join(", ")})`);
    }
    return true;
  }

  typeIssue(t: DocType, x: P, path: string, at: Seg, top: string): void {
    let msg = `${path}: the payload gives ${describe(x)}, which is not of its type`;
    const e = coerce(this.scope, t, x, path, 0);
    if (e instanceof EvalErr) msg = e.message;
    this.add(path, at, "type", msg);
    this.bad.add(top);
    this.bads++;
  }

  constraints(f: Field, x: P, path: string, at: Seg): void {
    for (const c of f.constraints) {
      if (c.ex.typeError !== "") {
        this.add(path, at, "constraint", `${path}: its ${c.kind} constraint cannot be checked: ${c.ex.typeError}`, c.kind);
        continue;
      }
      if (c.ex.unsupported !== "") {
        this.add(path, at, "unsupported", `${path}: its ${c.kind} constraint is not supported by this evaluator: ${c.ex.unsupported}`, c.kind);
        continue;
      }
      if (c.kind === "format") {
        if (Array.isArray(x)) x.forEach((el, i) => this.formatOne(f, c, el, `${path}[${i}]`, { up: at, key: i }));
        else this.formatOne(f, c, x, path, at);
        continue;
      }
      let v: Value;
      const cv = coerce(this.scope, f.typ, x, f.name, 0);
      if (cv instanceof EvalErr) v = cv;
      else v = new Run(new Map([[f.name, cv]])).evaluate(c.ex.node as NonNullable<Expression["node"]>);
      this.verdict(c, v, path, at);
    }
  }

  /** formatOne runs a format constraint on one value, a string once converted. */
  formatOne(f: Field, c: Field["constraints"][number], x: P, path: string, at: Seg): void {
    if (typeof x !== "string") return;
    const v = new Run(new Map([[f.name, x]])).evaluate(c.ex.node as NonNullable<Expression["node"]>);
    if (v === false) this.add(path, at, "format", `${path}: ${c.message}`, "format");
    else this.verdict(c, v, path, at);
  }

  verdict(c: Field["constraints"][number], v: Value, path: string, at: Seg): void {
    if (typeof v === "boolean") {
      if (!v) this.add(path, at, c.kind, `${path}: it breaks its ${c.kind} constraint`, c.kind);
    } else if (v instanceof EvalErr) {
      if (v.kind === KindUnsupported) {
        this.add(path, at, "unsupported", `${path}: its ${c.kind} constraint is not supported by this evaluator: ${v.message}`, c.kind);
      } else {
        this.add(path, at, "constraint_error", `${path}: its ${c.kind} constraint could not be evaluated, so it is neither held nor broken: ${v.message}`, c.kind);
      }
    } else {
      this.add(path, at, "constraint_error", `${path}: its ${c.kind} constraint could not be evaluated`, c.kind);
    }
  }
}

function enumEqual(e: Value, v: Value): boolean {
  if (typeof e === "string") return typeof v === "string" && e === v;
  if (typeof e === "bigint") return typeof v === "bigint" && e === v;
  if (typeof e === "number") return typeof v === "number" && e === v;
  if (e instanceof Decimal) return v instanceof Decimal && e.cmp(v) === 0;
  if (typeof e === "boolean") return typeof v === "boolean" && e === v;
  if (isTimestamp(e)) return isTimestamp(v) && e.ns === v.ns;
  if (isDuration(e)) return isDuration(v) && e.ns === v.ns;
  return false;
}

/** clipBytes is s cut to at most n UTF-8 bytes at a code point, with an ellipsis, when it is longer. */
function clipBytes(s: string, n: number): string {
  if (utf8Len(s) <= n) return s;
  let used = 0;
  let i = 0;
  for (const ch of s) {
    const w = utf8Len(ch);
    if (used + w > n) break;
    used += w;
    i += ch.length;
  }
  return s.slice(0, i) + "…";
}
