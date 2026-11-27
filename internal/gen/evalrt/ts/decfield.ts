// The decimal part (parts.ts): what a bundle with decimal fields needs and
// one without does not. A decimal field's conversion (a number or text to
// an exact decimal, its scale), DomainForge's decimal operators (@dec.*:
// equality, ordering and membership that keep decimals exact; arithmetic
// and ordering on a decimal are unsupported). The decimal value itself is
// the core's (decimal.ts): a payload's JSON number with a fraction is one
// in any bundle.

import { Decimal, DecimalError, decFromInt, parseDecimal } from "./decimal.ts";
import { isTime, metereds, opAdd, opMul, opNeg, opSub, singles, timeUnsupported, type Args, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { mismatch, type DocType, type P } from "./payload.ts";
import { formatG } from "./text.ts";
import {
  CelMap,
  EvalErr,
  KindBadValue,
  KindNoOverload,
  KindScale,
  KindTooLarge,
  KindUnsupported,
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

function decArith(op: (a: Args) => Value): (a: Args) => Value {
  return (a) => (hasDecimal(a) ? errorf(KindUnsupported, "decimal arithmetic") : op(a));
}

function decOrdering(holds: (c: number) => boolean): (r: Meter, a: Args) => Value {
  return (r, a) => {
    if (hasDecimal(a)) return errorf(KindUnsupported, "decimal comparison");
    if (!comparable(a[0])) return isTime(a[0]) ? timeUnsupported() : noOverload("ordering", ...a);
    if (typeof a[0] === "string" && typeof a[1] === "string" && scanPair(r, a[0], a[1])) return costly();
    const c = compare(a[0], a[1]);
    return c instanceof EvalErr ? c : holds(c);
  };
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
  ...singles(2, decArith(opAdd), "@dec.add"),
  ...singles(2, decArith(opSub), "@dec.sub"),
  ...singles(2, decArith(opMul), "@dec.mul"),
  ...singles(1, (a) => (a[0] instanceof Decimal ? errorf(KindUnsupported, "decimal arithmetic") : opNeg(a)), "@dec.neg"),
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
];

/** decimalPart is the decimal part, for load. */
export const decimalPart: Part = { name: "decimal", overloads, decimal: { coerce: coerceDecimal } };
