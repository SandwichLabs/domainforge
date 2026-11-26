// Values at run time and the operations every expression shares:
// equality (CEL's own and DomainForge's decimal equality), ordering, and
// the map a payload or a map literal becomes (evalrt's value.go, line for
// line; docs/project-behaviour.md, Evaluating outside DomainForge).

import { Decimal, decFromInt } from "./decimal.ts";
import { Duration, Timestamp } from "./time.ts";
import { MAX_INT64, cmpCodePoint } from "./text.ts";

/** Error kinds. */
export const KindAbsent = "absent";
export const KindNoOverload = "no_overload";
export const KindOverflow = "overflow";
export const KindDivideByZero = "divide_by_zero";
export const KindIndex = "index";
export const KindNoSuchKey = "no_such_key";
export const KindBadValue = "bad_value";
export const KindTooLarge = "too_large";
export const KindRange = "range";
export const KindScale = "scale";
export const KindTooCostly = "too_costly";
export const KindUnsupported = "unsupported";
export const KindTypeError = "type_error";

/** STEP_BUDGET is the most steps one evaluation takes (docs/project-behaviour.md, Limits and errors). */
export const STEP_BUDGET = 1_000_000;

/** Meter is what an equality charges its steps to (the run). */
export type Meter = { charge(n: number): boolean; readonly over: boolean };

/** costly is the error past the step budget: a new value each time. */
export function costly(): EvalErr {
  return errorf(KindTooCostly, `it is too costly to evaluate (more than ${STEP_BUDGET} steps)`);
}

/** EvalErr is an evaluation's error, a value until something decides the result: a kind and a message in this runtime's own words. */
export class EvalErr {
  readonly kind: string;
  readonly message: string;
  constructor(kind: string, message: string) {
    this.kind = kind;
    this.message = message;
  }
}

export function errorf(kind: string, message: string): EvalErr {
  return new EvalErr(kind, message);
}

/** Uint is CEL's uint (a uint64). */
export class Uint {
  readonly u: bigint;
  constructor(u: bigint) {
    this.u = u;
  }
}

/** Value is a value at run time: null, a boolean, an int (bigint), a Uint, a double (number), a string, a Decimal, a Timestamp, a Duration, a list, a CelMap, or an EvalErr. */
export type Value = null | boolean | bigint | Uint | number | string | Decimal | Timestamp | Duration | Value[] | CelMap | EvalErr;

function keyTag(k: Value): string | undefined {
  switch (typeof k) {
    case "string":
      return "s" + k;
    case "bigint":
      return "i" + k.toString();
    case "boolean":
      return k ? "bt" : "bf";
  }
  if (k instanceof Uint) return "u" + k.u.toString();
  return undefined;
}

/** CelMap is a mapping: a payload's (string keys) or a map literal's (string, int, uint or bool keys), in the order its keys were first set. */
export class CelMap {
  readonly keys: Value[] = [];
  readonly vals: Value[] = [];
  private readonly index = new Map<string, number>();
  len(): number {
    return this.keys.length;
  }
  /** set sets k to v: a key already set keeps its place and takes the new value. */
  set(k: Value, v: Value): void {
    const i = this.exact(k);
    if (i >= 0) {
      this.vals[i] = v;
      return;
    }
    const t = keyTag(k);
    if (t !== undefined) this.index.set(t, this.keys.length);
    this.keys.push(k);
    this.vals.push(v);
  }
  /** exact is the index of the key equal to k with the same type, or -1. */
  exact(k: Value): number {
    const t = keyTag(k);
    if (t === undefined) return -1;
    return this.index.get(t) ?? -1;
  }
  get(k: string): Value | undefined {
    const i = this.exact(k);
    return i >= 0 ? this.vals[i] : undefined;
  }
  /** find looks k up as cel-go's maps do: the key itself, then a number by its value as another numeric key type, when lossless. */
  find(k: Value): Value | undefined {
    const i = this.exact(k);
    if (i >= 0) return this.vals[i];
    if (typeof k === "number") {
      const n = doubleToInt64Lossless(k);
      if (n !== undefined) {
        const v = this.lookup(n);
        if (v !== undefined) return v;
      }
      const u = doubleToUint64Lossless(k);
      if (u !== undefined) return this.lookup(new Uint(u));
      return undefined;
    }
    if (typeof k === "bigint") {
      return k >= 0n ? this.lookup(new Uint(k)) : undefined;
    }
    if (k instanceof Uint) {
      return k.u <= MAX_INT64 ? this.lookup(k.u) : undefined;
    }
    return undefined;
  }
  private lookup(k: Value): Value | undefined {
    const i = this.exact(k);
    return i >= 0 ? this.vals[i] : undefined;
  }
}

const TWO63 = 9223372036854775808;
const TWO64 = 18446744073709551616;

export function doubleToInt64Checked(v: number): bigint | EvalErr {
  if (!Number.isFinite(v) || v <= -TWO63 || v >= TWO63) {
    return errorf(KindOverflow, `the double ${v} is outside the int range`);
  }
  return BigInt(Math.trunc(v));
}

export function doubleToUint64Checked(v: number): bigint | EvalErr {
  if (!Number.isFinite(v) || v < 0 || v >= TWO64) {
    return errorf(KindOverflow, `the double ${v} is outside the uint range`);
  }
  return BigInt(Math.trunc(v));
}

function doubleToInt64Lossless(v: number): bigint | undefined {
  const i = doubleToInt64Checked(v);
  if (i instanceof EvalErr || Number(i) !== v) return undefined;
  return i;
}

function doubleToUint64Lossless(v: number): bigint | undefined {
  const u = doubleToUint64Checked(v);
  if (u instanceof EvalErr || Number(u) !== v) return undefined;
  return u;
}

export function isErr(v: unknown): v is EvalErr {
  return v instanceof EvalErr;
}

/** typeName names a value's type, as the overload table's guards do. */
export function typeName(v: Value): string {
  if (v === null) return "null";
  switch (typeof v) {
    case "boolean":
      return "bool";
    case "bigint":
      return "int";
    case "number":
      return "double";
    case "string":
      return "string";
  }
  if (v instanceof Uint) return "uint";
  if (v instanceof Decimal) return "decimal";
  if (v instanceof Timestamp) return "timestamp";
  if (v instanceof Duration) return "duration";
  if (Array.isArray(v)) return "list";
  if (v instanceof CelMap) return "map";
  return "error";
}

/** noOverload is an operator or function given values of types it does not take; an error among them is the result instead. */
export function noOverload(fn: string, ...args: Value[]): EvalErr {
  for (const a of args) if (a instanceof EvalErr) return a;
  return errorf(KindNoOverload, `no such overload: ${fn}[${args.map(typeName).join(" ")}]`);
}

/** Eq is the outcome of an equality: false, true, or an error. */
export const eqFalse = 0;
export const eqTrue = 1;
export const eqErr = 2;
export type Eq = 0 | 1 | 2;

function eqOf(b: boolean): Eq {
  return b ? eqTrue : eqFalse;
}

/** celEqual is cel-go's types.Equal: null equals only null; otherwise the left value's Equal. It charges r one step for the pair, and one for each pair of elements it compares; over the budget it is eqErr. */
export function celEqual(r: Meter, a: Value, b: Value): Eq {
  if (r.charge(1)) return eqErr;
  return celEqualPair(r, a, b);
}

/** celEqualPair is celEqual of a pair already charged. */
function celEqualPair(r: Meter, a: Value, b: Value): Eq {
  if (a === null || b === null) return eqOf(a === null && b === null);
  return valEqual(r, a, b);
}

/** valEqual is a's Equal method, per type (cel-go common/types). */
export function valEqual(r: Meter, a: Value, b: Value): Eq {
  if (a === null) return eqOf(b === null);
  if (typeof a === "boolean") return eqOf(typeof b === "boolean" && a === b);
  if (typeof a === "string") return eqOf(typeof b === "string" && a === b);
  if (typeof a === "bigint") {
    if (typeof b === "number") return Number.isNaN(b) ? eqFalse : eqOf(compareIntDouble(a, b) === 0);
    if (typeof b === "bigint") return eqOf(a === b);
    if (b instanceof Uint) return eqOf(compareIntUint(a, b) === 0);
    return eqFalse;
  }
  if (a instanceof Uint) {
    if (typeof b === "number") return Number.isNaN(b) ? eqFalse : eqOf(-compareDoubleUint(b, a) === 0);
    if (typeof b === "bigint") return eqOf(-compareIntUint(b, a) === 0);
    if (b instanceof Uint) return eqOf(a.u === b.u);
    return eqFalse;
  }
  if (typeof a === "number") {
    if (Number.isNaN(a)) return eqFalse;
    if (typeof b === "number") return Number.isNaN(b) ? eqFalse : eqOf(a === b);
    if (typeof b === "bigint") return eqOf(compareDoubleInt(a, b) === 0);
    if (b instanceof Uint) return eqOf(compareDoubleUint(a, b) === 0);
    return eqFalse;
  }
  if (a instanceof Decimal) return decValEqual(a, b);
  if (a instanceof Timestamp) return eqOf(b instanceof Timestamp && a.ns === b.ns);
  if (a instanceof Duration) return eqOf(b instanceof Duration && a.ns === b.ns);
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return eqFalse;
    for (let i = 0; i < a.length; i++) {
      const e = celEqual(r, a[i], b[i]);
      if (e === eqFalse) return eqFalse;
      if (e === eqErr && r.over) return eqErr;
    }
    return eqTrue;
  }
  if (a instanceof CelMap) {
    if (!(b instanceof CelMap) || a.len() !== b.len()) return eqFalse;
    for (let i = 0; i < a.keys.length; i++) {
      const ov = b.find(a.keys[i]);
      if (ov === undefined) return eqFalse;
      const e = celEqual(r, a.vals[i], ov);
      if (e === eqFalse) return eqFalse;
      if (e === eqErr && r.over) return eqErr;
    }
    return eqTrue;
  }
  return eqFalse;
}

/** decValEqual is the decimal's Equal (DomainForge's decVal.Equal). */
export function decValEqual(d: Decimal, b: Value): Eq {
  if (b instanceof Decimal) return eqOf(d.cmp(b) === 0);
  if (typeof b === "bigint") return eqOf(d.cmp(decFromInt(b)) === 0);
  if (b instanceof Uint) return eqOf(d.cmp(decFromInt(b.u)) === 0);
  if (typeof b === "number") return eqErr;
  return eqFalse;
}

const maxEqualDepth = 64;

const decDoubleErr = () => errorf(KindNoOverload, "a decimal compares only with a decimal, not a double");

/** decDeepEqual is DomainForge's decimal equality (@dec.eq). */
export function decDeepEqual(r: Meter, a0: Value, b0: Value, depth: number): Eq | EvalErr {
  if (r.charge(1)) return costly();
  if (depth > maxEqualDepth) return errorf(KindTooLarge, `values nest more than ${maxEqualDepth} levels deep`);
  let a = a0;
  let b = b0;
  if (b instanceof Decimal && !(a instanceof Decimal)) [a, b] = [b, a];
  if (a instanceof Decimal) {
    const e = decValEqual(a, b);
    return e === eqErr ? decDoubleErr() : e;
  }
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return eqFalse;
    let out: Eq = eqTrue;
    for (let i = 0; i < a.length; i++) {
      const e = decDeepEqual(r, a[i], b[i], depth + 1);
      if (e instanceof EvalErr) return e;
      if (e !== eqTrue) out = eqFalse;
    }
    return out;
  }
  if (a instanceof CelMap && b instanceof CelMap) {
    if (a.len() !== b.len()) return eqFalse;
    let out: Eq = eqTrue;
    for (let i = 0; i < a.keys.length; i++) {
      const vb = b.find(a.keys[i]);
      if (vb === undefined) {
        out = eqFalse;
        continue;
      }
      const e = decDeepEqual(r, a.vals[i], vb, depth + 1);
      if (e instanceof EvalErr) return e;
      if (e !== eqTrue) out = eqFalse;
    }
    return out;
  }
  const e = celEqualPair(r, a, b);
  return e === eqErr ? decDoubleErr() : e;
}

function compareNum(a: number, b: number): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

export function compareDoubleInt(d: number, i: bigint): number {
  if (d < -TWO63) return -1;
  if (d > TWO63) return 1;
  return compareNum(d, Number(i));
}

export function compareIntDouble(i: bigint, d: number): number {
  return -compareDoubleInt(d, i);
}

export function compareDoubleUint(d: number, u: Uint): number {
  if (d < 0) return -1;
  if (d > TWO64) return 1;
  return compareNum(d, Number(u.u));
}

export function compareIntUint(i: bigint, u: Uint): number {
  if (i < 0n || u.u > MAX_INT64) return -1;
  const c = i - u.u;
  return c < 0n ? -1 : c > 0n ? 1 : 0;
}

const nanErr = () => errorf(KindNoOverload, "NaN values cannot be ordered");

/** compare is the left value's Compare (cel-go's traits.Comparer): -1, 0 or 1, or an error. */
export function compare(a: Value, b: Value): number | EvalErr {
  if (typeof a === "bigint") {
    if (typeof b === "number") return Number.isNaN(b) ? nanErr() : compareIntDouble(a, b);
    if (typeof b === "bigint") return a < b ? -1 : a > b ? 1 : 0;
    if (b instanceof Uint) return compareIntUint(a, b);
  } else if (a instanceof Uint) {
    if (typeof b === "number") return Number.isNaN(b) ? nanErr() : -compareDoubleUint(b, a);
    if (typeof b === "bigint") return -compareIntUint(b, a);
    if (b instanceof Uint) return a.u < b.u ? -1 : a.u > b.u ? 1 : 0;
  } else if (typeof a === "number") {
    if (Number.isNaN(a)) return nanErr();
    if (typeof b === "number") return Number.isNaN(b) ? nanErr() : compareNum(a, b);
    if (typeof b === "bigint") return compareDoubleInt(a, b);
    if (b instanceof Uint) return compareDoubleUint(a, b);
  } else if (typeof a === "string") {
    if (typeof b === "string") return cmpCodePoint(a, b);
  } else if (typeof a === "boolean") {
    if (typeof b === "boolean") return a === b ? 0 : !a && b ? -1 : 1;
  }
  return noOverload("compare", a, b);
}

/** comparable reports whether v has cel-go's Comparer trait among the types the evaluator orders. */
export function comparable(v: Value): boolean {
  return typeof v === "bigint" || v instanceof Uint || typeof v === "number" || typeof v === "string" || typeof v === "boolean";
}

export function isNaNValue(v: Value): boolean {
  return typeof v === "number" && Number.isNaN(v);
}
