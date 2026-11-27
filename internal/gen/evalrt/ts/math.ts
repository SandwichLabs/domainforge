// The math part (parts.ts): cel-go's math extension (ext/math.go), as
// evalrt's ext.go ports it. math.least and math.greatest are macros that
// become math.@min and math.@max; a list of them is charged one step an
// element. A bundle that calls none of it has no use for it.

import { guardedMetered, guardedOverload, type Args, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { MIN_INT64 } from "./text.ts";
import { comparable, compare, costly, EvalErr, errorf, KindNoOverload, KindOverflow, KindRange, noOverload, Uint, type Meter, type Value } from "./value.ts";

const kinds = ["double", "int", "uint"];

/** minMaxPair is ext/math's minPair (better is c === 1) or maxPair (c === -1). */
function minMaxPair(first: Value, second: Value, better: (c: number) => boolean): Value {
  if (first instanceof EvalErr) return first;
  if (!comparable(first)) return noOverload("math.@min", first);
  const c = compare(first, second);
  if (c instanceof EvalErr) return c;
  return better(c) ? second : first;
}

function minMaxList(l: readonly Value[], better: (c: number) => boolean): Value {
  if (l.length === 0) return errorf(KindRange, "math.@min(list) argument must not be empty");
  let m = l[0] as Value;
  for (let i = 1; i < l.length; i++) m = minMaxPair(m, l[i] as Value, better);
  if (typeof m === "bigint" || typeof m === "number" || m instanceof Uint) return m;
  return errorf(KindNoOverload, "no such overload: math.@min");
}

/** round is Go's math.Round: half away from zero. */
function round(x: number): number {
  if (!Number.isFinite(x) || x === 0) return x;
  let t = Math.trunc(x);
  if (Math.abs(x - t) >= 0.5) t += Math.sign(x);
  return t === 0 ? (x < 0 ? -0 : 0) : t;
}

const overloads: Overload[] = [];
for (const fn of ["min", "max"]) {
  const better = fn === "min" ? (c: number) => c === 1 : (c: number) => c === -1;
  for (const k of kinds) {
    overloads.push(guardedOverload(`math_@${fn}_${k}`, (a) => a[0], k));
    for (const k2 of kinds) overloads.push(guardedOverload(`math_@${fn}_${k}_${k2}`, (a) => minMaxPair(a[0], a[1], better), k, k2));
    overloads.push(
      guardedMetered(
        `math_@${fn}_list_${k}`,
        (r: Meter, a: Args) => {
          const l = a[0] as Value[];
          if (r.charge(l.length)) return costly();
          return minMaxList(l, better);
        },
        `list(${k})`,
      ),
    );
  }
}
const dbl = (id: string, f: (x: number) => Value) => overloads.push(guardedOverload(id, (a) => f(a[0] as number), "double"));
dbl("math_ceil_double", Math.ceil);
dbl("math_floor_double", Math.floor);
dbl("math_round_double", round);
dbl("math_trunc_double", Math.trunc);
dbl("math_isInf_double", (x) => x === Infinity || x === -Infinity);
dbl("math_isNaN_double", Number.isNaN);
dbl("math_isFinite_double", Number.isFinite);
dbl("math_abs_double", Math.abs);
dbl("math_sign_double", (x) => (Number.isNaN(x) ? x : x > 0 ? 1 : x < 0 ? -1 : 0));
dbl("math_sqrt_double", Math.sqrt);
overloads.push(
  guardedOverload("math_abs_int", (a) => {
    const v = a[0] as bigint;
    if (v === MIN_INT64) return errorf(KindOverflow, "integer overflow");
    return v < 0n ? -v : v;
  }, "int"),
  guardedOverload("math_abs_uint", (a) => a[0], "uint"),
  guardedOverload("math_sign_int", (a) => {
    const v = a[0] as bigint;
    return v < 0n ? -1n : v > 0n ? 1n : 0n;
  }, "int"),
  guardedOverload("math_sign_uint", (a) => new Uint((a[0] as Uint).u === 0n ? 0n : 1n), "uint"),
  guardedOverload("math_sqrt_int", (a) => Math.sqrt(Number(a[0] as bigint)), "int"),
  guardedOverload("math_sqrt_uint", (a) => Math.sqrt(Number((a[0] as Uint).u)), "uint"),
);
const ii = (id: string, f: (x: bigint, y: bigint) => bigint) =>
  overloads.push(guardedOverload(id, (a) => BigInt.asIntN(64, f(a[0] as bigint, a[1] as bigint)), "int", "int"));
const uu = (id: string, f: (x: bigint, y: bigint) => bigint) =>
  overloads.push(guardedOverload(id, (a) => new Uint(BigInt.asUintN(64, f((a[0] as Uint).u, (a[1] as Uint).u))), "uint", "uint"));
ii("math_bitAnd_int_int", (x, y) => x & y);
ii("math_bitOr_int_int", (x, y) => x | y);
ii("math_bitXor_int_int", (x, y) => x ^ y);
uu("math_bitAnd_uint_uint", (x, y) => x & y);
uu("math_bitOr_uint_uint", (x, y) => x | y);
uu("math_bitXor_uint_uint", (x, y) => x ^ y);
overloads.push(
  guardedOverload("math_bitNot_int_int", (a) => BigInt.asIntN(64, ~(a[0] as bigint)), "int"),
  guardedOverload("math_bitNot_uint_uint", (a) => new Uint(BigInt.asUintN(64, ~(a[0] as Uint).u)), "uint"),
);
const negative = (fn: string, bs: bigint) => errorf(KindRange, `math.${fn}() negative offset: ${bs}`);
overloads.push(
  guardedOverload("math_bitShiftLeft_int_int", (a) => {
    const bs = a[1] as bigint;
    if (bs < 0n) return negative("bitShiftLeft", bs);
    return bs >= 64n ? 0n : BigInt.asIntN(64, (a[0] as bigint) << bs);
  }, "int", "int"),
  guardedOverload("math_bitShiftLeft_uint_int", (a) => {
    const bs = a[1] as bigint;
    if (bs < 0n) return negative("bitShiftLeft", bs);
    return new Uint(bs >= 64n ? 0n : BigInt.asUintN(64, (a[0] as Uint).u << bs));
  }, "uint", "int"),
  guardedOverload("math_bitShiftRight_int_int", (a) => {
    const bs = a[1] as bigint;
    if (bs < 0n) return negative("bitShiftRight", bs);
    return bs >= 64n ? 0n : BigInt.asIntN(64, BigInt.asUintN(64, a[0] as bigint) >> bs);
  }, "int", "int"),
  guardedOverload("math_bitShiftRight_uint_int", (a) => {
    const bs = a[1] as bigint;
    if (bs < 0n) return negative("bitShiftRight", bs);
    return new Uint(bs >= 64n ? 0n : (a[0] as Uint).u >> bs);
  }, "uint", "int"),
);

/** mathPart is the math part, for load. */
export const mathPart: Part = { name: "math", overloads };
