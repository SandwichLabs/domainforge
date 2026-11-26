// Payloads: reading a caller's values, the payload limits, and converting
// each declared field to its type, as DomainForge's model.Check.Bind does
// (evalrt's payload.go; docs/project-behaviour.md, Payload values).

import { Decimal, DecimalError, decFromFloat, decFromInt, parseDecimal } from "./decimal.ts";
import { Duration, Timestamp, isMidnight, parseDateTime, parseDuration } from "./time.ts";
import { MAX_INT64, MIN_INT64, clipText, sortCodePoint, utf8Len, wellFormed } from "./text.ts";
import { CelMap, EvalErr, KindBadValue, KindScale, KindTooLarge, errorf, type Value } from "./value.ts";

export const MAX_PAYLOAD_BYTES = 64 << 10;
export const MAX_PAYLOAD_ITEMS = 1024;
export const MAX_PAYLOAD_DEPTH = 32;

/** Double marks a number as a double even when it is whole (a plain number that is a safe integer is an int). */
export class Double {
  readonly value: number;
  constructor(value: number) {
    this.value = value;
  }
  toJSON(): number {
    return this.value;
  }
}

/** double is x as a double input value, even when it is whole. */
export function double(x: number): Double {
  return new Double(x);
}

/** JsonNumber is a JSON number's text, read as Go reads a json.Number: an int when it is whole and fits int64, else an exact decimal. */
export class JsonNumber {
  readonly text: string;
  constructor(text: string) {
    this.text = text;
  }
  toJSON(): string {
    return this.text;
  }
}

/** P is a payload value: null, a boolean, a string, an int (bigint), a double (number), a Decimal, a Timestamp, a Duration, a list or a mapping. */
export type P = null | boolean | string | bigint | number | Decimal | Timestamp | Duration | P[] | PMap;
export type PMap = Map<string, P>;

function isPlainObject(v: object): boolean {
  const proto = Object.getPrototypeOf(v);
  return proto === Object.prototype || proto === null;
}

function readBig(n: bigint): P | EvalErr {
  if (n >= MIN_INT64 && n <= MAX_INT64) return n;
  try {
    return parseDecimal(n.toString());
  } catch {
    return errorf(KindBadValue, `the number ${clipText(n.toString())} cannot be kept exactly`);
  }
}

function wholeDecimal(d: Decimal): P {
  if (d.isInt()) {
    const n = d.int64();
    if (n !== undefined) return n;
  }
  return d;
}

/**
 * readPayload reads a caller's value as a payload value. A number that is
 * a safe integer is an int, any other a double; a bigint is an int (past
 * int64 an exact decimal); a Decimal, a Double and a JsonNumber as they
 * say; a string with lone surrogates reads them as U+FFFD; a key whose
 * value is undefined is absent. Anything else is bad_value.
 */
export function readPayload(v: unknown): P | EvalErr {
  // Held to the limits first, as given, counted as model.CheckPayload
  // counts: a value over them is too_large before anything is read or
  // copied (a list whose items share one child counts it once per item).
  const n = inputSize(v, 0);
  if (n instanceof EvalErr) return n;
  if (n > MAX_PAYLOAD_BYTES) return errorf(KindTooLarge, `the payload is about ${n} bytes, at most ${MAX_PAYLOAD_BYTES}`);
  return readValue(v, 0);
}

/** inputSize is payloadSize of a caller's value: a string its UTF-8 length, a list 8 plus its items, a mapping 8 plus each key's length and value (a key whose value is undefined is absent), any other value 8; it stops once past 64 KiB. */
function inputSize(v: unknown, depth: number): number | EvalErr {
  if (depth > MAX_PAYLOAD_DEPTH) return errorf(KindTooLarge, `the payload nests more than ${MAX_PAYLOAD_DEPTH} levels deep`);
  if (typeof v === "string") return utf8Len(v);
  if (typeof v !== "object" || v === null) return 8;
  if (Array.isArray(v)) {
    if (v.length > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a list has ${v.length} items, at most ${MAX_PAYLOAD_ITEMS}`);
    let total = 8;
    for (let i = 0; i < v.length; i++) {
      const n = inputSize(v[i], depth + 1);
      if (n instanceof EvalErr) return n;
      total += n;
      if (total > MAX_PAYLOAD_BYTES) return total;
    }
    return total;
  }
  let entries: [string, unknown][];
  if (v instanceof Map) {
    entries = [];
    for (const [k, e] of v) if (e !== undefined) entries.push([String(k), e]);
  } else if (isPlainObject(v)) {
    const rec = v as Record<string, unknown>;
    entries = [];
    for (const k of Object.keys(rec)) if (rec[k] !== undefined) entries.push([k, rec[k]]);
  } else return 8;
  if (entries.length > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a mapping has ${entries.length} keys, at most ${MAX_PAYLOAD_ITEMS}`);
  let total = 8;
  for (const [k, e] of entries) {
    const n = inputSize(e, depth + 1);
    if (n instanceof EvalErr) return n;
    total += utf8Len(k) + n;
    if (total > MAX_PAYLOAD_BYTES) return total;
  }
  return total;
}

/** readValue is readPayload of a value within the limits. */
function readValue(v: unknown, depth: number): P | EvalErr {
  if (v === null) return null;
  switch (typeof v) {
    case "boolean":
      return v;
    case "string":
      return wellFormed(v);
    case "number":
      return Number.isSafeInteger(v) ? BigInt(v) : v;
    case "bigint":
      return readBig(v);
    case "object":
      break;
    default:
      return errorf(KindBadValue, `a payload cannot hold a ${typeof v}`);
  }
  if (v instanceof Decimal) return v;
  if (v instanceof Double) return v.value;
  if (v instanceof JsonNumber) {
    try {
      return wholeDecimal(parseDecimal(v.text));
    } catch {
      return errorf(KindBadValue, `the number ${clipText(v.text)} cannot be kept exactly`);
    }
  }
  if (v instanceof Timestamp || v instanceof Duration) return v;
  if (Array.isArray(v)) {
    if (v.length > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a list has ${v.length} items, at most ${MAX_PAYLOAD_ITEMS}`);
    const out: P[] = [];
    for (let i = 0; i < v.length; i++) {
      const e: unknown = v[i];
      if (e === undefined) return errorf(KindBadValue, "a payload cannot hold undefined in a list");
      const r = readValue(e, depth + 1);
      if (r instanceof EvalErr) return r;
      out.push(r);
    }
    return out;
  }
  if (v instanceof Map) return readEntries(v, depth);
  if (!isPlainObject(v)) return errorf(KindBadValue, `a payload cannot hold a ${Object.prototype.toString.call(v)}`);
  const rec = v as Record<string, unknown>;
  const keys = Object.keys(rec);
  if (keys.length > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a mapping has ${keys.length} keys, at most ${MAX_PAYLOAD_ITEMS}`);
  const out: PMap = new Map();
  for (const k of keys) {
    const e = rec[k];
    if (e === undefined) continue;
    const r = readValue(e, depth + 1);
    if (r instanceof EvalErr) return r;
    out.set(wellFormed(k), r);
  }
  return out;
}

function readEntries(m: Map<unknown, unknown>, depth: number): P | EvalErr {
  if (m.size > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a mapping has ${m.size} keys, at most ${MAX_PAYLOAD_ITEMS}`);
  const out: PMap = new Map();
  for (const [k, e] of m) {
    if (typeof k !== "string") return errorf(KindBadValue, "a mapping's keys are strings");
    if (e === undefined) continue;
    const r = readValue(e, depth + 1);
    if (r instanceof EvalErr) return r;
    out.set(wellFormed(k), r);
  }
  return out;
}

/** checkPayload is the payload limits: at most 64 KiB (strings and keys in UTF-8 bytes, 8 bytes per other value), 1024 items in a list or keys in a mapping, and 32 levels of nesting. */
export function checkPayload(v: P): EvalErr | undefined {
  const n = payloadSize(v, 0);
  if (n instanceof EvalErr) return n;
  if (n > MAX_PAYLOAD_BYTES) return errorf(KindTooLarge, `the payload is about ${n} bytes, at most ${MAX_PAYLOAD_BYTES}`);
  return undefined;
}

function payloadSize(v: P, depth: number): number | EvalErr {
  if (depth > MAX_PAYLOAD_DEPTH) return errorf(KindTooLarge, `the payload nests more than ${MAX_PAYLOAD_DEPTH} levels deep`);
  if (typeof v === "string") return utf8Len(v);
  if (Array.isArray(v)) {
    if (v.length > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a list has ${v.length} items, at most ${MAX_PAYLOAD_ITEMS}`);
    let total = 8;
    for (const e of v) {
      const n = payloadSize(e, depth + 1);
      if (n instanceof EvalErr) return n;
      total += n;
      if (total > MAX_PAYLOAD_BYTES) return total;
    }
    return total;
  }
  if (v instanceof Map) {
    if (v.size > MAX_PAYLOAD_ITEMS) return errorf(KindTooLarge, `a mapping has ${v.size} keys, at most ${MAX_PAYLOAD_ITEMS}`);
    let total = 8;
    for (const k of sortedKeys(v)) {
      const n = payloadSize(v.get(k) as P, depth + 1);
      if (n instanceof EvalErr) return n;
      total += utf8Len(k) + n;
      if (total > MAX_PAYLOAD_BYTES) return total;
    }
    return total;
  }
  return 8;
}

export function sortedKeys(m: PMap): string[] {
  return sortCodePoint([...m.keys()]);
}

/** value is a payload value as a run-time value, unconverted. */
export function value(v: P): Value {
  if (v === null) return null;
  if (Array.isArray(v)) return v.map(value);
  if (v instanceof Map) {
    const m = new CelMap();
    for (const k of sortedKeys(v)) m.set(k, value(v.get(k) as P));
    return m;
  }
  return v;
}

/** DocType is a field's expression type (the bundle's type tree). */
export type DocType = {
  kind: string;
  elem: DocType | null;
  object: string;
  scale: number | null;
  date: boolean;
};

/** Fields resolves an object type's declared fields by name. */
export type FieldTypes = (object: string) => Map<string, DocType> | undefined;

/** coerce converts a payload value to the declared type t (Scope.Coerce); null stays null. */
export function coerce(fields: FieldTypes, t: DocType, v: P, path: string, depth: number): Value | EvalErr {
  if (v === null || depth > MAX_PAYLOAD_DEPTH) return value(v);
  switch (t.kind) {
    case "list": {
      if (!Array.isArray(v)) return mismatch(path, v, "a list");
      const out: Value[] = [];
      for (let i = 0; i < v.length; i++) {
        const c = coerce(fields, t.elem as DocType, v[i], `${path}[${i}]`, depth + 1);
        if (c instanceof EvalErr) return c;
        out.push(c);
      }
      return out;
    }
    case "object": {
      if (!(v instanceof Map)) return mismatch(path, v, "an object (a mapping)");
      const fs = fields(t.object);
      const out = new CelMap();
      for (const k of sortedKeys(v)) {
        const ft = fs?.get(k);
        const x = v.get(k) as P;
        if (ft === undefined) {
          out.set(k, value(x));
          continue;
        }
        const c = coerce(fields, ft, x, path + "." + k, depth + 1);
        if (c instanceof EvalErr) return c;
        out.set(k, c);
      }
      return out;
    }
    case "decimal":
      return coerceDecimal(t, v, path);
  }
  const cv = coerceScalar(t.kind, v, path);
  if (cv instanceof EvalErr) return cv;
  if (t.date && cv instanceof Timestamp && !isMidnight(cv)) {
    return errorf(KindBadValue, `${path}: ${cv.toString()} is not a date (a UTC midnight)`);
  }
  return cv;
}

function coerceDecimal(t: DocType, v: P, path: string): Value | EvalErr {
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

const TWO63 = 9223372036854775808;

function coerceScalar(kind: string, v: P, path: string): Value | EvalErr {
  switch (kind) {
    case "string":
      if (typeof v !== "string") return mismatch(path, v, "a string");
      break;
    case "bool":
      if (typeof v !== "boolean") return mismatch(path, v, "true or false");
      break;
    case "double":
      if (typeof v === "bigint") return Number(v);
      if (v instanceof Decimal) return v.float64();
      if (typeof v !== "number") return mismatch(path, v, "a number");
      break;
    case "int":
      if (v instanceof Decimal) {
        if (!v.isInt()) return errorf(KindBadValue, `${path}: ${v.toString()} is not a whole number`);
        const n = v.int64();
        if (n === undefined) return errorf(KindBadValue, `${path}: ${v.toString()} is too large for an integer`);
        return n;
      }
      if (typeof v === "number") {
        if (v !== Math.trunc(v)) return errorf(KindBadValue, `${path}: ${v} is not a whole number`);
        if (v < -TWO63 || v >= TWO63) return errorf(KindBadValue, `${path}: ${v} is past the integer range`);
        return BigInt(v);
      }
      if (typeof v !== "bigint") return mismatch(path, v, "a whole number");
      break;
    case "timestamp":
      if (v instanceof Timestamp) return v;
      if (typeof v === "string") {
        const ts = parseDateTime(v);
        if (ts === undefined) return errorf(KindBadValue, `${path}: ${JSON.stringify(clipText(v))} is not a date or an RFC 3339 date-time`);
        return ts;
      }
      return mismatch(path, v, "a date or date-time");
    case "duration":
      if (v instanceof Duration) return v;
      if (typeof v === "string") {
        const d = parseDuration(v);
        if (d === undefined) return errorf(KindBadValue, `${path}: ${JSON.stringify(clipText(v))} is not a duration like 1h30m`);
        return d;
      }
      return mismatch(path, v, "a duration");
  }
  return value(v);
}

function mismatch(path: string, v: P, want: string): EvalErr {
  return errorf(KindBadValue, `${path}: the payload gives ${describe(v)}, where ${want} is declared`);
}

export function describe(v: P): string {
  if (typeof v === "string") return `the string ${JSON.stringify(clipText(v))}`;
  if (typeof v === "bigint" || typeof v === "number" || v instanceof Decimal) return `the number ${String(v)}`;
  if (Array.isArray(v)) return "a list";
  if (v instanceof Map) return "a mapping";
  if (v === null) return "null";
  return String(v);
}
