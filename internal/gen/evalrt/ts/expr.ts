// The expression interpreter (evalrt's expr.go): a lowered expression's
// nodes, evaluated as cel-go evaluates the checked expression they come
// from. Calls dispatch by overload ID through one table; an ID the table
// lacks is unsupported, never guessed.

import { Decimal } from "./decimal.ts";
import { Duration, Timestamp } from "./time.ts";
import {
  MAX_INT64,
  MAX_UINT64,
  MIN_INT64,
  clipText,
  formatDouble,
  parseBool,
  parseFloat64,
  parseInt64,
  parseUint64,
  runeCount,
  sortCodePoint,
  utf8Len,
} from "./text.ts";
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
  decDeepEqual,
  doubleToInt64Checked,
  doubleToUint64Checked,
  eqErr,
  eqTrue,
  errorf,
  isErr,
  isNaNValue,
  noOverload,
  typeName,
  valEqual,
  type Meter,
  type Value,
} from "./value.ts";

import { STEP_BUDGET } from "./value.ts";
export { STEP_BUDGET };

export const MAX_DEPTH = 256;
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
  | { k: "call"; fn: string; ovs: Overload[]; missing: string; args: ENode[] }
  | { k: "list"; args: ENode[] }
  | { k: "map"; keys: ENode[]; args: ENode[] }
  | { k: "unsupported"; why: string };

/** Overload is one entry of the table: a singleton (args null: one implementation dispatching on the values) or a guarded overload taking the argument kinds args. */
export type Overload = {
  id: string;
  arity: number;
  args: string[] | null;
  fn: (a: Value[]) => Value;
  /** metered, when set, is the implementation instead: one that charges the steps it takes (an equality's pairs) to the run. */
  metered: ((r: Meter, a: Value[]) => Value) | null;
};

/** Run is one evaluation: its variables and its steps. */
export class Run {
  readonly vars: Map<string, Value>;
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
        const v = this.vars.get(n.name);
        if (v === undefined) return errorf(KindAbsent, `no such attribute: ${n.name}`);
        return v;
      }
      case "sel": {
        const x = this.eval(n.x);
        if (isErr(x)) return x;
        return selectField(x, n.name, n.test);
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
          const k = this.eval(n.keys[i]);
          if (isErr(k)) return k;
          const v = this.eval(n.args[i]);
          if (isErr(v)) return v;
          if (!(typeof k === "string" || typeof k === "bigint" || k instanceof Uint || typeof k === "boolean")) {
            return errorf(KindUnsupported, `a map key of type ${typeName(k)}`);
          }
          m.set(k, v);
        }
        if (this.charge(m.len())) return costly();
        return m;
      }
      case "unsupported":
        return errorf(KindUnsupported, n.why);
      case "call":
        return this.call(n);
    }
  }
  call(n: { fn: string; ovs: Overload[]; missing: string; args: ENode[] }): Value {
    switch (n.fn) {
      case fnAnd:
      case fnOr:
        return this.logic(n, n.fn === fnAnd);
      case fnCond: {
        const c = this.eval(n.args[0]);
        if (isErr(c)) return c;
        if (typeof c !== "boolean") return noOverload("_?_:_", c);
        return c ? this.eval(n.args[1]) : this.eval(n.args[2]);
      }
      case fnNotStrictly: {
        const v = this.eval(n.args[0]);
        if (typeof v === "boolean") return v;
        if (v instanceof EvalErr && v.kind === KindUnsupported) return v;
        return true;
      }
    }
    const args: Value[] = [];
    for (const a of n.args) {
      const v = this.eval(a);
      if (isErr(v)) return v;
      args.push(v);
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
        return index(args[0], args[1]);
    }
    if (n.missing !== "") return errorf(KindUnsupported, `the overload ${n.missing} is not implemented by this runtime`);
    for (const o of n.ovs) {
      if (o.args === null || matches(o, args)) return this.apply(o, args);
    }
    return noOverload(n.fn, ...args);
  }
  apply(o: Overload, args: Value[]): Value {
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

function matches(o: Overload, args: Value[]): boolean {
  if (o.args === null || args.length !== o.args.length) return false;
  for (let i = 0; i < o.args.length; i++) if (typeName(args[i]) !== o.args[i]) return false;
  return true;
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
    return x[Number(n)];
  }
  if (x === null) return errorf(KindAbsent, `no such key: ${display(i)} (on null)`);
  return errorf(KindNoSuchKey, `no such key: ${display(i)}`);
}

// The table.

const table = new Map<string, Overload>();

function single(arity: number, fn: (a: Value[]) => Value, ...ids: string[]): void {
  for (const id of ids) table.set(id, { id, arity, args: null, fn, metered: null });
}

function metered(arity: number, fn: (r: Meter, a: Value[]) => Value, ...ids: string[]): void {
  for (const id of ids) table.set(id, { id, arity, args: null, fn: () => null, metered: fn });
}

function guarded(id: string, fn: (a: Value[]) => Value, ...kinds: string[]): void {
  table.set(id, { id, arity: kinds.length, args: kinds, fn, metered: null });
}

function isTime(v: Value): boolean {
  return v instanceof Timestamp || v instanceof Duration;
}

function timeUnsupported(): Value {
  return errorf(KindUnsupported, "timestamp and duration operators");
}

const intOverflow = () => errorf(KindOverflow, "int overflow");
const uintOverflow = () => errorf(KindOverflow, "uint overflow");

function int(r: bigint): Value {
  return r < MIN_INT64 || r > MAX_INT64 ? intOverflow() : r;
}

function uint(r: bigint): Value {
  return r < 0n || r > MAX_UINT64 ? uintOverflow() : new Uint(r);
}

function opAdd(a: Value[]): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x + y) : noOverload("_+_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u + y.u) : noOverload("_+_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x + y : noOverload("_+_", ...a);
  if (typeof x === "string") return typeof y === "string" ? x + y : noOverload("_+_", ...a);
  if (Array.isArray(x)) return Array.isArray(y) ? [...x, ...y] : noOverload("_+_", ...a);
  if (isTime(x)) return timeUnsupported();
  return noOverload("_+_", ...a);
}

function opSub(a: Value[]): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x - y) : noOverload("_-_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u - y.u) : noOverload("_-_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x - y : noOverload("_-_", ...a);
  if (isTime(x)) return timeUnsupported();
  return noOverload("_-_", ...a);
}

function opMul(a: Value[]): Value {
  const [x, y] = a;
  if (typeof x === "bigint") return typeof y === "bigint" ? int(x * y) : noOverload("_*_", ...a);
  if (x instanceof Uint) return y instanceof Uint ? uint(x.u * y.u) : noOverload("_*_", ...a);
  if (typeof x === "number") return typeof y === "number" ? x * y : noOverload("_*_", ...a);
  return noOverload("_*_", ...a);
}

function opDiv(a: Value[]): Value {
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

function opMod(a: Value[]): Value {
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

function opNeg(a: Value[]): Value {
  const x = a[0];
  if (typeof x === "bigint") return x === MIN_INT64 ? intOverflow() : -x;
  if (typeof x === "number") return -x;
  if (x instanceof Duration) return timeUnsupported();
  return noOverload("-_", ...a);
}

function opNot(a: Value[]): Value {
  return typeof a[0] === "boolean" ? !a[0] : noOverload("!_", ...a);
}

function ordering(holds: (c: number) => boolean): (a: Value[]) => Value {
  return (a) => {
    if (!comparable(a[0])) return isTime(a[0]) ? timeUnsupported() : noOverload("ordering", ...a);
    if (isNaNValue(a[0]) || isNaNValue(a[1])) return false;
    const c = compare(a[0], a[1]);
    return c instanceof EvalErr ? c : holds(c);
  };
}

function opIn(r: Meter, a: Value[]): Value {
  const c = a[1];
  if (Array.isArray(c)) {
    for (const e of c) {
      if (r.charge(1)) return costly();
      if (valEqual(r, a[0], e) === eqTrue) return true;
      if (r.over) return costly();
    }
    return false;
  }
  if (c instanceof CelMap) return c.find(a[0]) !== undefined;
  return noOverload("@in", ...a);
}

function opSize(a: Value[]): Value {
  const x = a[0];
  if (typeof x === "string") return BigInt(runeCount(x));
  if (Array.isArray(x)) return BigInt(x.length);
  if (x instanceof CelMap) return BigInt(x.len());
  return noOverload("size", ...a);
}

function hasDecimal(a: Value[]): boolean {
  return a.some((v) => v instanceof Decimal);
}

function decArith(op: (a: Value[]) => Value): (a: Value[]) => Value {
  return (a) => (hasDecimal(a) ? errorf(KindUnsupported, "decimal arithmetic") : op(a));
}

function decOrdering(holds: (c: number) => boolean): (a: Value[]) => Value {
  return (a) => {
    if (hasDecimal(a)) return errorf(KindUnsupported, "decimal comparison");
    if (!comparable(a[0])) return isTime(a[0]) ? timeUnsupported() : noOverload("ordering", ...a);
    const c = compare(a[0], a[1]);
    return c instanceof EvalErr ? c : holds(c);
  };
}

function decIn(r: Meter, a: Value[]): Value {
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
    if (!(a[0] instanceof Decimal)) return c.find(a[0]) !== undefined;
    for (const k of c.keys) {
      const res = decDeepEqual(r, a[0], k, 0);
      if (res instanceof EvalErr) return res;
      if (res === eqTrue) return true;
    }
    return false;
  }
  return noOverload("in", ...a);
}

const strFn = (f: (s: string, sub: string) => boolean) => (a: Value[]) => f(a[0] as string, a[1] as string);
const ident = (a: Value[]) => a[0];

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
single(2, ordering((c) => c < 0), ...cmpIDs("less"));
single(2, ordering((c) => c <= 0), ...cmpIDs("less_equals"));
single(2, ordering((c) => c > 0), ...cmpIDs("greater"));
single(2, ordering((c) => c >= 0), ...cmpIDs("greater_equals"));
metered(2, opIn, "in_list", "in_map");
single(1, opSize, "size_string", "size_list", "size_map", "string_size", "list_size", "map_size");
single(1, ident, "to_dyn");
guarded("contains_string", strFn((s, sub) => s.includes(sub)), "string", "string");
guarded("starts_with_string", strFn((s, sub) => s.startsWith(sub)), "string", "string");
guarded("ends_with_string", strFn((s, sub) => s.endsWith(sub)), "string", "string");
guarded("int64_to_int64", ident, "int");
guarded("uint64_to_int64", (a) => ((a[0] as Uint).u > MAX_INT64 ? errorf(KindOverflow, `${(a[0] as Uint).u} is past the int range`) : (a[0] as Uint).u), "uint");
guarded("double_to_int64", (a) => doubleToInt64Checked(a[0] as number), "double");
guarded(
  "string_to_int64",
  (a) => parseInt64(a[0] as string) ?? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not an int`),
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
guarded(
  "string_to_uint64",
  (a) => {
    const u = parseUint64(a[0] as string);
    return u === undefined ? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not a uint`) : new Uint(u);
  },
  "string",
);
guarded("double_to_double", ident, "double");
guarded("int64_to_double", (a) => Number(a[0] as bigint), "int");
guarded("uint64_to_double", (a) => Number((a[0] as Uint).u), "uint");
guarded(
  "string_to_double",
  (a) => parseFloat64(a[0] as string) ?? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not a double`),
  "string",
);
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
single(2, decArith(opAdd), "@dec.add");
single(2, decArith(opSub), "@dec.sub");
single(2, decArith(opMul), "@dec.mul");
single(1, (a) => (a[0] instanceof Decimal ? errorf(KindUnsupported, "decimal arithmetic") : opNeg(a)), "@dec.neg");
single(2, decOrdering((c) => c < 0), "@dec.lt");
single(2, decOrdering((c) => c <= 0), "@dec.le");
single(2, decOrdering((c) => c > 0), "@dec.gt");
single(2, decOrdering((c) => c >= 0), "@dec.ge");
metered(
  2,
  (r, a) => {
    const res = decDeepEqual(r, a[0], a[1], 0);
    return res instanceof EvalErr ? res : res === eqTrue;
  },
  "@dec.eq",
);
metered(
  2,
  (r, a) => {
    const res = decDeepEqual(r, a[0], a[1], 0);
    return res instanceof EvalErr ? res : res !== eqTrue;
  },
  "@dec.ne",
);
metered(2, decIn, "@dec.in");

/** overloads lists the overload IDs this runtime implements, sorted. */
export function overloads(): string[] {
  return sortCodePoint([...table.keys()]);
}

/** special lists the functions the interpreter evaluates itself, sorted. */
export function special(): string[] {
  return sortCodePoint([...specialArgs.keys()]);
}

/** CompileError is a node the document cannot hold. */
export class CompileError extends Error {}

export function lookupOverload(id: string): Overload | undefined {
  return table.get(id);
}

export function specialArity(fn: string): number | undefined {
  return specialArgs.get(fn);
}
