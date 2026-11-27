// The decimal part (parts.ts): what a bundle with decimal fields needs and
// one without does not. A decimal field's conversion (a number or text to
// an exact decimal, its scale), DomainForge's decimal operators (@dec.*:
// exact arithmetic, ordering, equality and membership), its conversions,
// decimals.round and decimals.divide, and the decimal sum. The decimal value itself is
// the core's (decimal.ts): a payload's JSON number with a fraction is one
// in any bundle.

import { Decimal, DecimalError, decFromInt, decFromParts, parseDecimal } from "./decimal.ts";
import { guardedMetered, guardedOverload, metereds, opAdd, opMul, opNeg, opSub, singles, type Args, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { mismatch, type DocType, type P } from "./payload.ts";
import { clipText, formatG } from "./text.ts";
import {
  CelMap,
  EvalErr,
  KindBadValue,
  KindDivideByZero,
  KindNoOverload,
  KindOverflow,
  KindScale,
  KindTooLarge,
  Uint,
  celEqualPair,
  comparable,
  compare,
  costly,
  decValEqual,
  eqErr,
  eqFalse,
  eqTrue,
  errorf,
  noOverload,
  scanKey,
  scanPair,
  scanText,
  typeName,
  type Eq,
  type Meter,
  type Value,
} from "./value.ts";

/** decFromFloat is the shortest decimal that reads back as f. */
export function decFromFloat(f: number): Decimal {
  if (!Number.isFinite(f)) throw new DecimalError(`${formatG(f)} is not a decimal`);
  return parseDecimal(formatG(f));
}

/** coerceDecimal converts a payload value to a decimal field: a decimal, an int, a double (its shortest digits) or decimal text, within the field's scale. */
export function coerceDecimal(t: DocType, v: P, path: string): Value | EvalErr {
  let d: Decimal;
  try {
    if (v instanceof Decimal) d = v;
    else if (typeof v === "bigint") d = decFromInt(v);
    else if (typeof v === "number") d = decFromFloat(v);
    else if (typeof v === "string") {
      try {
        d = parseDecimal(v);
      } catch {
        return mismatch(path, v, "a decimal");
      }
    } else return mismatch(path, v, "a decimal");
  } catch (e) {
    if (e instanceof DecimalError) return errorf(KindBadValue, `${path}: ${e.message}`);
    throw e;
  }
  if (t.scale !== null && d.places() > t.scale) {
    return errorf(KindScale, `${path}: ${d.toString()} has ${d.places()} decimal places; the field's scale is ${t.scale}`);
  }
  return d;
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
      const e = decDeepEqual(r, a[i] as Value, b[i] as Value, depth + 1);
      if (e instanceof EvalErr) return e;
      if (e !== eqTrue) out = eqFalse;
    }
    return out;
  }
  if (a instanceof CelMap && b instanceof CelMap) {
    if (a.len() !== b.len()) return eqFalse;
    let out: Eq = eqTrue;
    for (let i = 0; i < a.keys.length; i++) {
      if (scanKey(r, a.keys[i] as Value)) return costly();
      const vb = b.find(a.keys[i] as Value);
      if (vb === undefined) {
        out = eqFalse;
        continue;
      }
      const e = decDeepEqual(r, a.vals[i] as Value, vb, depth + 1);
      if (e instanceof EvalErr) return e;
      if (e !== eqTrue) out = eqFalse;
    }
    return out;
  }
  const e = celEqualPair(r, a, b);
  return e === eqErr ? decDoubleErr() : e;
}

function hasDecimal(a: Args): boolean {
  return a.some((v) => v instanceof Decimal);
}

// Decimal arithmetic (internal/decimal, as evalrt's decops.go writes it again).

const decDivZero = () => errorf(KindDivideByZero, "decimal division by zero");

/** decTry is a decimal result, or the scale error of one past the limits. */
function decTry(f: () => Decimal): Value {
  try {
    return f();
  } catch (e) {
    if (e instanceof DecimalError) return errorf(KindScale, e.message);
    throw e;
  }
}

function align(d: Decimal, e: Decimal): [bigint, bigint, number] {
  const [a, pa] = d.parts();
  const [b, pb] = e.parts();
  const p = Math.max(pa, pb);
  return [a * 10n ** BigInt(p - pa), b * 10n ** BigInt(p - pb), p];
}

function decNeg(d: Decimal): Decimal {
  const [c, p] = d.parts();
  return decFromParts(-c, p);
}

function decSign(d: Decimal): number {
  const [c] = d.parts();
  return c < 0n ? -1 : c > 0n ? 1 : 0;
}

/** roundDiv is n / q rounded to an integer, half away from zero or half to even (decimal.RoundDiv). */
function roundDiv(n: bigint, q: bigint, halfEven: boolean): bigint {
  let quo = n / q;
  const rem = n % q;
  if (rem === 0n) return quo;
  const abs = (x: bigint) => (x < 0n ? -x : x);
  const twice = abs(rem) * 2n;
  const c = twice > abs(q) ? 1 : twice < abs(q) ? -1 : 0;
  let up = c > 0;
  if (c === 0) up = !halfEven || abs(quo) % 2n === 1n;
  if (up) quo += n < 0n === q < 0n ? 1n : -1n;
  return quo;
}

function decRound(d: Decimal, places: number, halfEven: boolean): Decimal {
  const [c, p] = d.parts();
  if (p <= places) return d;
  return decFromParts(roundDiv(c, 10n ** BigInt(p - places), halfEven), places);
}

function decDiv(d: Decimal, e: Decimal, places: number, halfEven: boolean): Value {
  let [a, pa] = d.parts();
  let [b, pb] = e.parts();
  if (b === 0n) return decDivZero();
  const x = places + pb - pa;
  if (x >= 0) a *= 10n ** BigInt(x);
  else b *= 10n ** BigInt(-x);
  return decTry(() => decFromParts(roundDiv(a, b, halfEven), places));
}

/** toDec converts an operand of a decimal operator (expr's toDec): a decimal, an int or a uint exactly, a double by its shortest text. */
function toDec(v: Value): Decimal | EvalErr {
  if (v instanceof Decimal) return v;
  if (typeof v === "bigint") return decFromInt(v);
  if (v instanceof Uint) return decFromInt(v.u);
  if (typeof v === "number") {
    if (!Number.isFinite(v)) return errorf(KindBadValue, `the double ${formatG(v)} cannot meet a decimal`);
    try {
      return decFromFloat(v);
    } catch (e) {
      if (e instanceof DecimalError) return errorf(KindScale, `the double ${formatG(v)} is outside the decimal range (at most 38 digits and 38 places)`);
      throw e;
    }
  }
  if (v instanceof EvalErr) return v;
  return errorf(KindNoOverload, `no such overload: a decimal with ${typeName(v)}`);
}

function decArith(name: "_+_" | "_-_" | "_*_", op: (a: Args) => Value): (a: Args) => Value {
  return (a) => {
    if (!hasDecimal(a)) return op(a);
    const x = toDec(a[0]);
    if (x instanceof EvalErr) return x;
    const y = toDec(a[1]);
    if (y instanceof EvalErr) return y;
    return decTry(() => {
      if (name === "_*_") {
        const [c1, p1] = x.parts();
        const [c2, p2] = y.parts();
        return decFromParts(c1 * c2, p1 + p2);
      }
      const [c1, c2, p] = align(x, y);
      return decFromParts(name === "_+_" ? c1 + c2 : c1 - c2, p);
    });
  };
}

function decOrdering(holds: (c: number) => boolean): (r: Meter, a: Args) => Value {
  return (r, a) => {
    if (hasDecimal(a)) {
      const x = toDec(a[0]);
      if (x instanceof EvalErr) return x;
      const y = toDec(a[1]);
      if (y instanceof EvalErr) return y;
      return holds(x.cmp(y));
    }
    if (!comparable(a[0])) return noOverload("ordering", ...a);
    if (typeof a[0] === "string" && typeof a[1] === "string" && scanPair(r, a[0], a[1])) return costly();
    const c = compare(a[0], a[1]);
    return c instanceof EvalErr ? c : holds(c);
  };
}

function decParse(s: string): Value {
  try {
    return parseDecimal(s);
  } catch (e) {
    if (e instanceof DecimalError) return e.overflow ? errorf(KindScale, e.message) : errorf(KindBadValue, `${JSON.stringify(clipText(s))} is not a decimal`);
    throw e;
  }
}

function mode(a: readonly Value[]): boolean | EvalErr {
  if (a.length === 0) return false;
  if (a[0] === "half_up") return false;
  if (a[0] === "half_even") return true;
  return errorf(KindBadValue, `rounding mode ${JSON.stringify(clipText(String(a[0])))}: one of half_up, half_even`);
}

function decimalFunctions(): Overload[] {
  const conv = (a: Args): Value => toDec(a[0]);
  const out: Overload[] = [
    guardedOverload("decimal_decimal", conv, "decimal"),
    guardedOverload("int_to_decimal", conv, "int"),
    guardedOverload("double_to_decimal", conv, "double"),
    guardedMetered("string_to_decimal", (r, a) => (scanText(r, a[0] as string) ? costly() : decParse(a[0] as string)), "string"),
    guardedOverload("decimal_to_double", (a) => (a[0] as Decimal).float64(), "decimal"),
    guardedOverload("decimal_to_int", (a) => (a[0] as Decimal).int64() ?? errorf(KindOverflow, `${(a[0] as Decimal).toString()} is too large for an integer`), "decimal"),
    guardedOverload("decimal_to_string", (a) => (a[0] as Decimal).toString(), "decimal"),
    guardedOverload("math_abs_decimal", (a) => (decSign(a[0] as Decimal) < 0 ? decNeg(a[0] as Decimal) : a[0]), "decimal"),
    guardedOverload("math_sign_decimal", (a) => decFromInt(BigInt(decSign(a[0] as Decimal))), "decimal"),
  ];
  const round = (a: Args): Value => {
    const x = toDec(a[0]);
    if (x instanceof EvalErr) return x;
    const even = mode(a.slice(2));
    if (even instanceof EvalErr) return even;
    return decTry(() => decRound(x, Number(a[1] as bigint), even));
  };
  const divide = (a: Args): Value => {
    const x = toDec(a[0]);
    if (x instanceof EvalErr) return x;
    const y = toDec(a[1]);
    if (y instanceof EvalErr) return y;
    const even = mode(a.slice(3));
    if (even instanceof EvalErr) return even;
    return decDiv(x, y, Number(a[2] as bigint), even);
  };
  for (const x of ["decimal", "int"]) {
    out.push(guardedOverload(`decimals_round_${x}`, round, x, "int"), guardedOverload(`decimals_round_${x}_mode`, round, x, "int", "string"));
    for (const y of ["decimal", "int"]) {
      out.push(
        guardedOverload(`decimals_divide_${x}_${y}`, divide, x, y, "int"),
        guardedOverload(`decimals_divide_${x}_${y}_mode`, divide, x, y, "int", "string"),
      );
    }
  }
  out.push(
    guardedMetered(
      "list_decimal_sum",
      (r, a) => {
        const l = a[0] as Value[];
        if (r.charge(l.length)) return costly();
        let acc = decFromInt(0n);
        for (const v of l) {
          const d = toDec(v);
          if (d instanceof EvalErr) return d;
          const sum = decArith("_+_", opAdd)([acc, d] as unknown as Args);
          if (sum instanceof EvalErr) return sum;
          acc = sum as Decimal;
        }
        return acc;
      },
      "list(decimal)",
    ),
  );
  return out;
}

function decIn(r: Meter, a: Args): Value {
  const c = a[1];
  if (Array.isArray(c)) {
    for (const e of c) {
      const res = decDeepEqual(r, a[0], e, 0);
      if (res instanceof EvalErr) return res;
      if (res === eqTrue) return true;
    }
    return false;
  }
  if (c instanceof CelMap) {
    if (!(a[0] instanceof Decimal)) {
      if (scanKey(r, a[0])) return costly();
      return c.find(a[0]) !== undefined;
    }
    for (const k of c.keys) {
      const res = decDeepEqual(r, a[0], k, 0);
      if (res instanceof EvalErr) return res;
      if (res === eqTrue) return true;
    }
    return false;
  }
  return noOverload("in", ...a);
}

const overloads: Overload[] = [
  ...singles(2, decArith("_+_", opAdd), "@dec.add"),
  ...singles(2, decArith("_-_", opSub), "@dec.sub"),
  ...singles(2, decArith("_*_", opMul), "@dec.mul"),
  ...singles(1, (a) => (a[0] instanceof Decimal ? decNeg(a[0]) : opNeg(a)), "@dec.neg"),
  ...metereds(2, decOrdering((c) => c < 0), "@dec.lt"),
  ...metereds(2, decOrdering((c) => c <= 0), "@dec.le"),
  ...metereds(2, decOrdering((c) => c > 0), "@dec.gt"),
  ...metereds(2, decOrdering((c) => c >= 0), "@dec.ge"),
  ...metereds(
    2,
    (r, a) => {
      const res = decDeepEqual(r, a[0], a[1], 0);
      return res instanceof EvalErr ? res : res === eqTrue;
    },
    "@dec.eq",
  ),
  ...metereds(
    2,
    (r, a) => {
      const res = decDeepEqual(r, a[0], a[1], 0);
      return res instanceof EvalErr ? res : res !== eqTrue;
    },
    "@dec.ne",
  ),
  ...metereds(2, decIn, "@dec.in"),
  ...decimalFunctions(),
];

/** decimalPart is the decimal part, for load. */
export const decimalPart: Part = { name: "decimal", overloads, decimal: { coerce: coerceDecimal } };
