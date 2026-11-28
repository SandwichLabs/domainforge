// The expression interpreter (evalrt's expr.go): a lowered expression's
// nodes, evaluated as cel-go evaluates the checked expression they come
// from. Calls dispatch by overload ID through one table; an ID the table
// lacks is unsupported, never guessed.

import { isDuration, isTimestamp } from "./brand.ts";
import type { Parts } from "./parts.ts";
import { MAX_INT64, MAX_UINT64, MIN_INT64, clipText, formatDouble, parseBool, parseInt64, parseUint64, runeCount, sortCodePoint, utf8Len } from "./text.ts";
import {
  CelMap,
  EvalErr,
  KindAbsent,
  KindBadValue,
  KindDivideByZero,
  KindIndex,
  KindNoOverload,
  KindNoSuchKey,
  KindOverflow,
  KindTooCostly,
  KindUnsupported,
  costly,
  Uint,
  celEqual,
  comparable,
  compare,
  doubleToInt64Checked,
  doubleToUint64Checked,
  eqErr,
  eqTrue,
  errorf,
  isErr,
  isNaNValue,
  noOverload,
  scanKey,
  scanPair,
  scanText,
  typeName,
  valEqual,
  type Meter,
  type Value,
} from "./value.ts";

import { STEP_BUDGET } from "./value.ts";
export { STEP_BUDGET };

export const MAX_DEPTH = 512;
export const MAX_NODES = 8192;
export const MAX_ARGS = 64;
export const MAX_NAME = 1024;
export const MAX_TEXT = 64 << 10;

const fnAnd = "_&&_";
const fnOr = "_||_";
const fnCond = "_?_:_";
const fnEq = "_==_";
const fnNe = "_!=_";
const fnIndex = "_[_]";
const fnNotStrictly = "@not_strictly_false";

const specialArgs = new Map<string, number>([
  [fnAnd, 2],
  [fnOr, 2],
  [fnCond, 3],
  [fnEq, 2],
  [fnNe, 2],
  [fnIndex, 2],
  [fnNotStrictly, 1],
]);

/** ENode is a compiled node. */
export type ENode =
  | { k: "lit"; lit: Value }
  | { k: "var"; name: string }
  | { k: "sel"; name: string; x: ENode; test: boolean }
  | CallNode
  | { k: "list"; args: ENode[] }
  | { k: "map"; keys: ENode[]; args: ENode[] }
  | { k: "unsupported"; why: string }
  | CompNode;

/** CallNode is a call: app marks a step's append to its own comprehension's accumulator, re a matches call's compiled pattern. */
export type CallNode = { k: "call"; fn: string; ovs: Overload[]; missing: string; args: ENode[]; app?: boolean; re?: Matcher; zone?: Zone };

/** Zone is a getter's literal zone, read at generation: its offset in seconds east of UTC, or the error cel-go gives for it. */
export type Zone = { readonly off: number; readonly err: string };

/** CompNode is a comprehension in cel-go's expanded form. */
export type CompNode = { k: "comp"; iter: string; accu: string; rng: ENode; init: ENode; cond: ENode; step: ENode; result: ENode };

/** Matcher is a matches call's pattern: its match (whether it matched, and the visits to charge; it stops past limit visits), or the error of a pattern that is not RE2. */
export type Matcher = { readonly err: string; match(s: string, limit: number): { readonly matched: boolean; readonly visits: number } };

/** Args are a call's arguments, as many as its overload's arity (the first three typed as present: an implementation reads only those its arity has). */
export type Args = readonly Value[] & { readonly 0: Value; readonly 1: Value; readonly 2: Value };

/** Overload is one entry of the table: a singleton (args null: one implementation dispatching on the values) or a guarded overload taking the argument kinds args. */
export type Overload = {
  id: string;
  arity: number;
  args: string[] | null;
  fn: (a: Args) => Value;
  /** metered, when set, is the implementation instead: one that charges the steps it takes (an equality's pairs) to the run. */
  metered: ((r: Meter, a: Args) => Value) | null;
  /** zoned, on a timestamp getter with a zone, is its implementation given the zone the call carries. */
  zoned?: (a: Args, z: Zone) => Value;
};

/** Run is one evaluation: its variables and its steps. */
export class Run {
  readonly vars: Map<string, Value>;
  /** locals are the comprehensions' variables, innermost last. */
  readonly locals: { name: string; val: Value }[] = [];
  steps = 0;
  over = false;
  constructor(vars: Map<string, Value>) {
    this.vars = vars;
  }
  /** charge adds n steps: true once past the budget (and from then on). */
  charge(n: number): boolean {
    if (this.over) return true;
    this.steps += n;
    if (this.steps > STEP_BUDGET) this.over = true;
    return this.over;
  }
  /** evaluate evaluates an expression's root: its value, or an EvalErr. */
  evaluate(n: ENode): Value {
    const v = this.eval(n);
    if (this.over) return costly();
    return v;
  }
  eval(n: ENode): Value {
    if (this.charge(1)) return costly();
    switch (n.k) {
      case "lit":
        return n.lit;
      case "var": {
        for (let i = this.locals.length - 1; i >= 0; i--) {
          const l = this.locals[i] as { name: string; val: Value };
          if (l.name === n.name) return l.val;
        }
        const v = this.vars.get(n.name);
        if (v === undefined) {
          const e = errorf(KindAbsent, `no such attribute: ${n.name}`);
          e.absent = n.name;
          return e;
        }
        return v;
      }
      case "sel": {
        const x = this.eval(n.x);
        if (isErr(x)) return x;
        const v = selectField(x, n.name, n.test);
        if (v instanceof EvalErr && x instanceof CelMap && !n.test && n.x.k === "var" && n.x.name === "self" && v.kind === KindNoSuchKey && !this.locals.some((l) => l.name === "self")) {
          v.absent = n.name; // self.f with f absent: an absent-field error
        }
        return v;
      }
      case "list": {
        const out: Value[] = [];
        for (const a of n.args) {
          const v = this.eval(a);
          if (isErr(v)) return v;
          out.push(v);
        }
        if (this.charge(out.length)) return costly();
        return out;
      }
      case "map": {
        const m = new CelMap();
        for (let i = 0; i < n.keys.length; i++) {
          const k = this.eval(n.keys[i] as ENode);
          if (isErr(k)) return k;
          const v = this.eval(n.args[i] as ENode);
          if (isErr(v)) return v;
          if (!(typeof k === "string" || typeof k === "bigint" || k instanceof Uint || typeof k === "boolean")) {
            return errorf(KindUnsupported, `a map key of type ${typeName(k)}`);
          }
          if (scanKey(this, k)) return costly();
          m.set(k, v);
        }
        if (this.charge(m.len())) return costly();
        return m;
      }
      case "unsupported":
        return errorf(KindUnsupported, n.why);
      case "call":
        return this.call(n);
      case "comp":
        return this.comp(n);
    }
  }
  comp(n: CompNode): Value {
    const rng = this.eval(n.rng);
    if (isErr(rng)) return rng;
    let elems: readonly Value[];
    if (Array.isArray(rng)) elems = rng;
    else if (rng instanceof CelMap) elems = rng.keys;
    else if (rng === null) return errorf(KindAbsent, "cannot iterate over null (expected iterable type)");
    else return errorf(KindNoOverload, `cannot iterate over a ${typeName(rng)}`);
    const acc = this.eval(n.init);
    const base = this.locals.length;
    const accu = { name: n.accu, val: acc };
    const iter = { name: n.iter, val: null as Value };
    this.locals.push(accu, iter);
    try {
      for (const el of elems) {
        if (this.charge(1)) return costly();
        iter.val = el;
        const c = this.eval(n.cond);
        if (this.over) return costly();
        if (typeof c === "boolean") {
          if (!c) break;
        } else if (c instanceof EvalErr) {
          // unsupported: not known to be true or false, so go on (as the
          // error it stands for would have been made true)
          if (c.kind !== KindUnsupported) return c;
        } else break;
        accu.val = this.eval(n.step);
        if (this.over) return costly();
      }
      this.locals.length = base + 1; // the result does not see the iteration variable
      return this.eval(n.result);
    } finally {
      this.locals.length = base;
    }
  }
  call(n: CallNode): Value {
    // The loader checked each special function's arity.
    const arg = (i: number) => n.args[i] as ENode;
    switch (n.fn) {
      case fnAnd:
      case fnOr:
        return this.logic(n, n.fn === fnAnd);
      case fnCond: {
        const c = this.eval(arg(0));
        if (isErr(c)) return c;
        if (typeof c !== "boolean") return noOverload("_?_:_", c);
        return c ? this.eval(arg(1)) : this.eval(arg(2));
      }
      case fnNotStrictly: {
        const v = this.eval(arg(0));
        if (typeof v === "boolean") return v;
        if (v instanceof EvalErr && v.kind === KindUnsupported) return v;
        return true;
      }
    }
    const vals: Value[] = [];
    for (const a of n.args) {
      const v = this.eval(a);
      if (isErr(v)) return v;
      vals.push(v);
    }
    const args = vals as unknown as Args;
    if (n.app === true) {
      const [x, y] = args;
      if (Array.isArray(x) && Array.isArray(y)) {
        if (this.charge(y.length)) return costly();
        for (const e of y) x.push(e);
        return x;
      }
    }
    if (n.zone !== undefined) {
      const o = n.ovs[0];
      if (o?.zoned === undefined) return errorf(KindUnsupported, `the overload ${o?.id ?? n.fn} is not implemented by this runtime`);
      return o.zoned(args, n.zone);
    }
    if (n.re !== undefined) {
      const [x, y] = args;
      if (typeof x !== "string" || typeof y !== "string") return noOverload(n.fn, ...args);
      if (n.re.err !== "") return errorf(KindBadValue, `the pattern is not RE2: ${clipText(n.re.err)}`);
      if (this.over) return costly();
      const m = n.re.match(x, STEP_BUDGET - this.steps);
      if (this.charge(m.visits)) return costly();
      return m.matched;
    }
    switch (n.fn) {
      case fnEq: {
        const r = celEqual(this, args[0], args[1]);
        if (r === eqTrue) return true;
        if (r === eqErr) return errorf(KindNoOverload, "a decimal compares only with a decimal, not a double");
        return false;
      }
      case fnNe:
        return celEqual(this, args[0], args[1]) !== eqTrue;
      case fnIndex:
        if (args[0] instanceof CelMap && scanKey(this, args[1])) return costly();
        return index(args[0], args[1]);
    }
    if (n.missing !== "") return errorf(KindUnsupported, `the overload ${n.missing} is not implemented by this runtime`);
    for (const o of n.ovs) {
      if (o.args === null || matches(o, args)) return this.apply(o, args);
    }
    return noOverload(n.fn, ...args);
  }
  apply(o: Overload, args: Args): Value {
    if (args.length !== o.arity) return noOverload(o.id, ...args);
    // What a call builds is charged before it is built.
    if (args.length === 2 && (o.id.startsWith("add_") || o.id === "@dec.add")) {
      const [x, y] = args;
      if (typeof x === "string" && typeof y === "string" && this.charge(utf8Len(x) + utf8Len(y))) return costly();
      if (Array.isArray(x) && Array.isArray(y) && this.charge(x.length + y.length)) return costly();
    }
    const v = o.metered !== null ? o.metered(this, args) : o.fn(args);
    if (typeof v === "string" && args.length === 1 && this.charge(utf8Len(v))) return costly();
    return v;
  }
  logic(n: { fn: string; args: ENode[] }, and: boolean): Value {
    let firstErr: EvalErr | undefined;
    let unsup: EvalErr | undefined;
    for (const a of n.args) {
      const v = this.eval(a);
      if (typeof v === "boolean") {
        if (v !== and) return v;
        continue;
      }
      if (v instanceof EvalErr) {
        if (v.kind === KindUnsupported || v.kind === KindTooCostly) {
          if (unsup === undefined) unsup = v;
        } else if (firstErr === undefined) firstErr = v;
        continue;
      }
      if (firstErr === undefined) firstErr = noOverload(n.fn, v);
    }
    if (unsup !== undefined) return unsup;
    if (firstErr !== undefined) return firstErr;
    return and;
  }
}

function matches(o: Overload, args: Args): boolean {
  if (o.args === null || args.length !== o.args.length) return false;
  for (let i = 0; i < o.args.length; i++) if (!kindMatches(o.args[i] as string, args[i] as Value)) return false;
  return true;
}

/** kindMatches is a guard's test of one argument: its type by name; a "list(T)" is a list that is empty or whose first element is a T. */
function kindMatches(k: string, v: Value): boolean {
  if (k.startsWith("list(")) return Array.isArray(v) && (v.length === 0 || typeName(v[0] as Value) === k.slice(5, -1));
  return typeName(v) === k;
}

function selectField(x: Value, f: string, test: boolean): Value {
  if (x instanceof CelMap) {
    const v = x.find(f);
    if (v !== undefined) return test ? true : v;
    if (test) return false;
    return errorf(KindNoSuchKey, `no such key: ${f}`);
  }
  if (Array.isArray(x)) return errorf(KindNoOverload, "unsupported index type 'string' in list");
  if (x === null) {
    if (test) return false;
    return errorf(KindAbsent, `no such key: ${f} (on null)`);
  }
  if (test) return false;
  return errorf(KindNoSuchKey, `no such key: ${f}`);
}

function display(v: Value): string {
  if (typeof v === "string") return clipText(v);
  if (typeof v === "bigint" || typeof v === "number" || typeof v === "boolean") return String(v);
  if (v instanceof Uint) return v.u.toString();
  return typeName(v);
}

function index(x: Value, i: Value): Value {
  if (x instanceof CelMap) {
    const v = x.find(i);
    if (v !== undefined) return v;
    return errorf(KindNoSuchKey, `no such key: ${display(i)}`);
  }
  if (Array.isArray(x)) {
    let n: bigint;
    if (typeof i === "bigint") n = i;
    else if (typeof i === "number") {
      const k = doubleToInt64Checked(i);
      if (k instanceof EvalErr || Number(k) !== i) return errorf(KindIndex, `unsupported index value ${i} in list`);
      n = k;
    } else if (i instanceof Uint) {
      if (i.u > MAX_INT64) return errorf(KindIndex, `unsupported index value ${i.u} in list`);
      n = i.u;
    } else return errorf(KindNoOverload, `unsupported index type '${typeName(i)}' in list`);
    if (n < 0n || n >= BigInt(x.length)) return errorf(KindIndex, `index '${n}' out of range in list size '${x.length}'`);
    return x[Number(n)] as Value;
  }
  if (x === null) return errorf(KindAbsent, `no such key: ${display(i)} (on null)`);
  return errorf(KindNoSuchKey, `no such key: ${display(i)}`);
}

// The table.

const table = new Map<string, Overload>();

/** singles are overloads of the IDs ids: one implementation each, dispatching on the values. */
export function singles(arity: number, fn: (a: Args) => Value, ...ids: string[]): Overload[] {
  return ids.map((id) => ({ id, arity, args: null, fn, metered: null }));
}

/** metereds are overloads whose implementation charges its steps to the run. */
export function metereds(arity: number, fn: (r: Meter, a: Args) => Value, ...ids: string[]): Overload[] {
  return ids.map((id) => ({ id, arity, args: null, fn: () => null, metered: fn }));
}

/** guardedOverload is an overload taking the argument kinds kinds. */
export function guardedOverload(id: string, fn: (a: Args) => Value, ...kinds: string[]): Overload {
  return { id, arity: kinds.length, args: kinds, fn, metered: null };
}

/** guardedMetered is a guarded overload whose implementation charges its steps to the run. */
export function guardedMetered(id: string, fn: (r: Meter, a: Args) => Value, ...kinds: string[]): Overload {
  return { id, arity: kinds.length, args: kinds, fn: () => null, metered: fn };
}

function single(arity: number, fn: (a: Args) => Value, ...ids: string[]): void {
  for (const o of singles(arity, fn, ...ids)) table.set(o.id, o);
}

function metered(arity: number, fn: (r: Meter, a: Args) => Value, ...ids: string[]): void {
  for (const o of metereds(arity, fn, ...ids)) table.set(o.id, o);
}

function guarded(id: string, fn: (a: Args) => Value, ...kinds: string[]): void {
  table.set(id, guardedOverload(id, fn, ...kinds));
}

function guardedM(id: string, fn: (r: Meter, a: Args) => Value, ...kinds: string[]): void {
  table.set(id, guardedMetered(id, fn, ...kinds));
}

const intOverflow = () => errorf(KindOverflow, "int overflow");
const uintOverflow = () => errorf(KindOverflow, "uint overflow");

function int(r: bigint): Value {
  return r < MIN_INT64 || r > MAX_INT64 ? intOverflow() : r;
}

function uint(r: bigint): Value {
  return r < 0n || r > MAX_UINT64 ? uintOverflow() : new Uint(r);
}

export function opAdd(a: Args): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x + y) : noOverload("_+_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u + y.u) : noOverload("_+_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x + y : noOverload("_+_", ...a);
  if (typeof x === "string") return typeof y === "string" ? x + y : noOverload("_+_", ...a);
  if (Array.isArray(x)) return Array.isArray(y) ? [...x, ...y] : noOverload("_+_", ...a);
  if (isTimestamp(x) || isDuration(x)) return x.plus(y) as Value;
  return noOverload("_+_", ...a);
}

export function opSub(a: Args): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x - y) : noOverload("_-_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u - y.u) : noOverload("_-_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x - y : noOverload("_-_", ...a);
  if (isTimestamp(x) || isDuration(x)) return x.minus(y) as Value;
  return noOverload("_-_", ...a);
}

export function opMul(a: Args): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x * y) : noOverload("_*_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u * y.u) : noOverload("_*_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x * y : noOverload("_*_", ...a);
  return noOverload("_*_", ...a);
}

export function opDiv(a: Args): Value {
  const [x, y] = a;
  if (typeof x === "bigint") {
    if (typeof y !== "bigint") return noOverload("_/_", ...a);
    if (y === 0n) return errorf(KindDivideByZero, "divide by zero");
    if (x === MIN_INT64 && y === -1n) return intOverflow();
    return x / y;
  }
  if (x instanceof Uint) {
    if (!(y instanceof Uint)) return noOverload("_/_", ...a);
    if (y.u === 0n) return errorf(KindDivideByZero, "divide by zero");
    return new Uint(x.u / y.u);
  }
  if (typeof x === "number") return typeof y === "number" ? x / y : noOverload("_/_", ...a);
  return noOverload("_/_", ...a);
}

export function opMod(a: Args): Value {
  const [x, y] = a;
  if (typeof x === "bigint") {
    if (typeof y !== "bigint") return noOverload("_%_", ...a);
    if (y === 0n) return errorf(KindDivideByZero, "modulus by zero");
    if (x === MIN_INT64 && y === -1n) return intOverflow();
    return x % y;
  }
  if (x instanceof Uint) {
    if (!(y instanceof Uint)) return noOverload("_%_", ...a);
    if (y.u === 0n) return errorf(KindDivideByZero, "modulus by zero");
    return new Uint(x.u % y.u);
  }
  return noOverload("_%_", ...a);
}

export function opNeg(a: Args): Value {
  const x = a[0];
  if (typeof x === "bigint") return x === MIN_INT64 ? intOverflow() : -x;
  if (typeof x === "number") return -x;
  if (isDuration(x)) return x.negate() as Value;
  return noOverload("-_", ...a);
}

export function opNot(a: Args): Value {
  return typeof a[0] === "boolean" ? !a[0] : noOverload("!_", ...a);
}

/** ordering is <, <=, > or >=: false beside a NaN, else the left value's comparison. */
export function ordering(holds: (c: number) => boolean): (r: Meter, a: Args) => Value {
  return (r, a) => {
    if (!comparable(a[0])) return noOverload("ordering", ...a);
    if (isNaNValue(a[0]) || isNaNValue(a[1])) return false;
    if (typeof a[0] === "string" && typeof a[1] === "string" && scanPair(r, a[0], a[1])) return costly();
    const c = compare(a[0], a[1]);
    return c instanceof EvalErr ? c : holds(c);
  };
}

function opIn(r: Meter, a: Args): Value {
  const c = a[1];
  if (Array.isArray(c)) {
    for (const e of c) {
      if (r.charge(1)) return costly();
      if (valEqual(r, a[0], e) === eqTrue) return true;
      if (r.over) return costly();
    }
    return false;
  }
  if (c instanceof CelMap) {
    if (scanKey(r, a[0])) return costly();
    return c.find(a[0]) !== undefined;
  }
  return noOverload("@in", ...a);
}

export function opSize(a: Args): Value {
  const x = a[0];
  if (typeof x === "string") return BigInt(runeCount(x));
  if (Array.isArray(x)) return BigInt(x.length);
  if (x instanceof CelMap) return BigInt(x.len());
  return noOverload("size", ...a);
}

const strFn = (f: (s: string, sub: string) => boolean) => (r: Meter, a: Args) => (scanText(r, a[0] as string) ? costly() : f(a[0] as string, a[1] as string));
const ident = (a: Args) => a[0];

single(2, opAdd, "add_int64", "add_uint64", "add_double", "add_string", "add_list");
single(2, opSub, "subtract_int64", "subtract_uint64", "subtract_double");
single(2, opMul, "multiply_int64", "multiply_uint64", "multiply_double");
single(2, opDiv, "divide_int64", "divide_uint64", "divide_double");
single(2, opMod, "modulo_int64", "modulo_uint64");
single(1, opNeg, "negate_int64", "negate_double");
single(1, opNot, "logical_not");
const cmpIDs = (op: string) =>
  ["bool", "int64", "int64_double", "int64_uint64", "uint64", "uint64_double", "uint64_int64", "double", "double_int64", "double_uint64", "string"].map(
    (s) => op + "_" + s,
  );
metered(2, ordering((c) => c < 0), ...cmpIDs("less"));
metered(2, ordering((c) => c <= 0), ...cmpIDs("less_equals"));
metered(2, ordering((c) => c > 0), ...cmpIDs("greater"));
metered(2, ordering((c) => c >= 0), ...cmpIDs("greater_equals"));
metered(2, opIn, "in_list", "in_map");
metered(1, (r, a) => (typeof a[0] === "string" && scanText(r, a[0]) ? costly() : opSize(a)), "size_string", "size_list", "size_map", "string_size", "list_size", "map_size");
single(1, ident, "to_dyn");
guardedM("contains_string", strFn((s, sub) => s.includes(sub)), "string", "string");
guardedM("starts_with_string", strFn((s, sub) => s.startsWith(sub)), "string", "string");
guardedM("ends_with_string", strFn((s, sub) => s.endsWith(sub)), "string", "string");
guarded("int64_to_int64", ident, "int");
guarded("uint64_to_int64", (a) => ((a[0] as Uint).u > MAX_INT64 ? errorf(KindOverflow, `${(a[0] as Uint).u} is past the int range`) : (a[0] as Uint).u), "uint");
guarded("double_to_int64", (a) => doubleToInt64Checked(a[0] as number), "double");
guardedM(
  "string_to_int64",
  (r, a) => (scanText(r, a[0] as string) ? costly() : (parseInt64(a[0] as string) ?? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not an int`))),
  "string",
);
guarded("uint64_to_uint64", ident, "uint");
guarded("int64_to_uint64", (a) => ((a[0] as bigint) < 0n ? errorf(KindOverflow, `${a[0]} is below the uint range`) : new Uint(a[0] as bigint)), "int");
guarded(
  "double_to_uint64",
  (a) => {
    const u = doubleToUint64Checked(a[0] as number);
    return u instanceof EvalErr ? u : new Uint(u);
  },
  "double",
);
guardedM(
  "string_to_uint64",
  (r, a) => {
    if (scanText(r, a[0] as string)) return costly();
    const u = parseUint64(a[0] as string);
    return u === undefined ? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not a uint`) : new Uint(u);
  },
  "string",
);
guarded("double_to_double", ident, "double");
guarded("int64_to_double", (a) => Number(a[0] as bigint), "int");
guarded("uint64_to_double", (a) => Number((a[0] as Uint).u), "uint");
guarded("bool_to_bool", ident, "bool");
guarded(
  "string_to_bool",
  (a) => parseBool(a[0] as string) ?? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not a bool`),
  "string",
);
guarded("string_to_string", ident, "string");
guarded("bool_to_string", (a) => String(a[0]), "bool");
guarded("int64_to_string", (a) => (a[0] as bigint).toString(), "int");
guarded("uint64_to_string", (a) => (a[0] as Uint).u.toString(), "uint");
guarded("double_to_string", (a) => formatDouble(a[0] as number), "double");
/** overloads lists the overload IDs this runtime implements with the parts parts, sorted. */
export function overloads(parts?: Parts): string[] {
  return sortCodePoint([...new Set([...table.keys(), ...(parts?.overloads.keys() ?? [])])]);
}

/** special lists the functions the interpreter evaluates itself, sorted. */
export function special(): string[] {
  return sortCodePoint([...specialArgs.keys()]);
}

/** CompileError is a node the document cannot hold. */
export class CompileError extends Error {}

export function lookupOverload(id: string, parts: Parts): Overload | undefined {
  return table.get(id) ?? parts.overloads.get(id);
}

export function specialArity(fn: string): number | undefined {
  return specialArgs.get(fn);
}
