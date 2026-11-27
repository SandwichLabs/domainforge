// Payloads: reading a caller's values, the payload limits, and converting
// each declared field to its type, as DomainForge's model.Check.Bind does
// (evalrt's payload.go; docs/project-behaviour.md, Payload values).

import { BRAND, badValue, brandOf, isDuration, isTimestamp, type DurationValue, type TimestampValue } from "./brand.ts";
import { Decimal, decFromInt, parseDecimal } from "./decimal.ts";
import type { Parts } from "./parts.ts";
import { MAX_INT64, MIN_INT64, clipText, cmpCodePoint, sortCodePoint, utf8Len, wellFormed } from "./text.ts";
import { CelMap, EvalErr, KindBadValue, KindTooLarge, KindUnsupported, errorf, type Value } from "./value.ts";

export const MAX_PAYLOAD_BYTES = 64 << 10;
export const MAX_PAYLOAD_ITEMS = 1024;
export const MAX_PAYLOAD_DEPTH = 32;

/** Double marks a number as a double even when it is whole (a plain number that is a safe integer is an int); it throws an EvaluationError (bad_value) when given no number. */
export class Double {
  readonly value: number;
  constructor(value: number) {
    if (typeof value !== "number") throw badValue("a Double holds a number");
    this.value = value;
  }
  get [BRAND](): "Double" {
    return "Double";
  }
  toJSON(): number {
    return this.value;
  }
}

/** double is x as a double input value, even when it is whole. */
export function double(x: number): Double {
  return new Double(x);
}

/** JsonNumber is a JSON number's text, read as Go reads a json.Number: an int when it is whole and fits int64, else an exact decimal (text that is no number is bad_value when it is read); it throws an EvaluationError (bad_value) when given no string. */
export class JsonNumber {
  readonly text: string;
  constructor(text: string) {
    if (typeof text !== "string") throw badValue("a JsonNumber holds a number's text (a string)");
    this.text = text;
  }
  get [BRAND](): "JsonNumber" {
    return "JsonNumber";
  }
  toJSON(): string {
    return this.text;
  }
  /** toString is its text, so String(x) and a template give the digits. */
  toString(): string {
    return this.text;
  }
}

/** P is a payload value: null, a boolean, a string, an int (bigint), a double (number), a Decimal, a Timestamp, a Duration, a list or a mapping. */
export type P = null | boolean | string | bigint | number | Decimal | TimestampValue | DurationValue | P[] | PMap;
export type PMap = Map<string, P>;

const DEC_INT_LIMIT = 10n ** 38n;

function readBig(n: bigint): P | EvalErr {
  if (n >= MIN_INT64 && n <= MAX_INT64) return n;
  // Compared before it is written out: past 38 digits no decimal holds it.
  if (n >= DEC_INT_LIMIT || n <= -DEC_INT_LIMIT) return errorf(KindBadValue, "an integer of more than 38 digits cannot be kept exactly");
  return parseDecimal(n.toString());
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
 * say (by their brand, so another module's are read too, each checked as
 * its text or number is); a string with lone surrogates reads them as
 * U+FFFD; a key whose value is undefined is absent. Anything else is
 * bad_value, and so is a value whose property throws when it is read.
 */
export function readPayload(v: unknown): P | EvalErr {
  return new Reader().read(v);
}

/**
 * countPayload is the payload limits (evalrt's payloadCount): one running
 * count across the whole walk, a string its UTF-8 length, a list 8 plus
 * its items, a mapping 8 plus each key's length and its value, any other
 * value 8; it stops at the first byte over 64 KiB, and errs past 1024
 * items in a list or keys in a mapping or 32 levels of nesting.
 */
export function countPayload(v: unknown): EvalErr | undefined {
  const r = new Reader();
  r.read(v);
  return r.big;
}

function isPlainObject(v: object): boolean {
  const proto: unknown = Object.getPrototypeOf(v);
  return proto === Object.prototype || proto === null;
}

/**
 * Reader is one read of a caller's value: the limits counted (as
 * countPayload) and the value converted in one walk, each property read
 * once. The first value over the limits stops it (too_large); the first
 * bad value is kept while the count goes on, so too_large anywhere wins,
 * as Go counts before it reads.
 */
class Reader {
  total = 0;
  big: EvalErr | undefined;
  bad: EvalErr | undefined;

  read(v: unknown): P | EvalErr {
    let out: P;
    try {
      out = this.value(v, 0);
    } catch {
      // A getter or a proxy that throws: what it hides cannot be read.
      return this.big ?? errorf(KindBadValue, "the payload cannot be read: reading one of its values throws");
    }
    if (this.total > MAX_PAYLOAD_BYTES && this.big === undefined) this.big = tooBig();
    return this.big ?? this.bad ?? out;
  }

  private add(n: number): boolean {
    this.total += n;
    if (this.total > MAX_PAYLOAD_BYTES && this.big === undefined) this.big = tooBig();
    return this.big !== undefined;
  }

  private refuse(msg: string): null {
    if (this.bad === undefined) this.bad = errorf(KindBadValue, msg);
    return null;
  }

  private text(s: string): number {
    // Each UTF-16 unit is at least one UTF-8 byte: a string longer than
    // the limit is over it before it is walked.
    return s.length > MAX_PAYLOAD_BYTES ? MAX_PAYLOAD_BYTES + 1 : utf8Len(s);
  }

  value(v: unknown, depth: number): P {
    if (this.big !== undefined) return null;
    if (depth > MAX_PAYLOAD_DEPTH) {
      this.big = errorf(KindTooLarge, `the payload nests more than ${MAX_PAYLOAD_DEPTH} levels deep`);
      return null;
    }
    if (typeof v === "string") {
      if (this.add(this.text(v))) return null;
      return wellFormed(v);
    }
    if (typeof v !== "object" || v === null) {
      if (this.add(8)) return null;
      switch (typeof v) {
        case "boolean":
          return v;
        case "number":
          return Number.isSafeInteger(v) ? BigInt(v) : v;
        case "bigint": {
          const r = readBig(v);
          return r instanceof EvalErr ? this.refuse(r.message) : r;
        }
      }
      return v === null ? null : this.refuse(`a payload cannot hold a ${typeof v}`);
    }
    if (Array.isArray(v)) {
      const n: number = v.length;
      if (n > MAX_PAYLOAD_ITEMS) {
        this.big = errorf(KindTooLarge, `a list has ${n} items, at most ${MAX_PAYLOAD_ITEMS}`);
        return null;
      }
      if (this.add(8)) return null;
      const out: P[] = [];
      for (let i = 0; i < n; i++) {
        const e: unknown = v[i];
        if (e === undefined) {
          if (this.add(8)) return null;
          this.refuse("a payload cannot hold undefined in a list");
          continue;
        }
        out.push(this.value(e, depth + 1));
        if (this.big !== undefined) return null;
      }
      return out;
    }
    const brand = brandOf(v);
    if (brand !== undefined) {
      if (this.add(8)) return null;
      return this.branded(v, brand);
    }
    let entries: [string, unknown][];
    if (v instanceof Map) {
      if (v.size > MAX_PAYLOAD_ITEMS) {
        this.big = errorf(KindTooLarge, `a mapping has ${v.size} keys, at most ${MAX_PAYLOAD_ITEMS}`);
        return null;
      }
      entries = [];
      for (const [k, e] of v as Map<unknown, unknown>) {
        if (typeof k !== "string") {
          this.refuse("a mapping's keys are strings");
          continue;
        }
        if (e !== undefined) entries.push([k, e]);
      }
    } else if (isPlainObject(v)) {
      const rec = v as Record<string, unknown>;
      entries = [];
      for (const k of Object.keys(rec)) {
        const e = rec[k];
        if (e === undefined) continue;
        // Counted before anything is sorted or read below it.
        if (entries.length === MAX_PAYLOAD_ITEMS) {
          this.big = errorf(KindTooLarge, `a mapping has more than ${MAX_PAYLOAD_ITEMS} keys`);
          return null;
        }
        entries.push([k, e]);
      }
    } else {
      if (this.add(8)) return null;
      return this.refuse("a payload cannot hold an object that is no plain object, Map or list");
    }
    if (this.add(8)) return null;
    entries.sort((x, y) => cmpCodePoint(x[0], y[0]));
    const out: PMap = new Map();
    for (const [k, e] of entries) {
      if (this.add(this.text(k))) return null;
      const r = this.value(e, depth + 1);
      if (this.big !== undefined) return null;
      out.set(wellFormed(k), r);
    }
    return out;
  }

  /** branded reads a value class's instance, this module's or another's: its one field, checked as a caller's text or number is. */
  private branded(v: object, brand: string): P {
    switch (brand) {
      case "Decimal": {
        const s: unknown = (v as { s?: unknown }).s;
        if (typeof s !== "string") return this.refuse("a Decimal that holds no text");
        if (s === "") return decFromInt(0n);
        try {
          return parseDecimal(s);
        } catch {
          return this.refuse(`the Decimal ${JSON.stringify(clipText(s))} is not a decimal`);
        }
      }
      case "Double": {
        const x: unknown = (v as { value?: unknown }).value;
        return typeof x === "number" ? x : this.refuse("a Double that holds no number");
      }
      case "JsonNumber": {
        const t: unknown = (v as { text?: unknown }).text;
        if (typeof t !== "string") return this.refuse("a JsonNumber that holds no text");
        try {
          return wholeDecimal(parseDecimal(t));
        } catch {
          return this.refuse(`the number ${JSON.stringify(clipText(t))} cannot be kept exactly`);
        }
      }
    }
    // A Timestamp or a Duration is no input: a timestamp or duration field
    // takes its text.
    return this.refuse(`a payload cannot hold a ${brand}`);
  }
}

function tooBig(): EvalErr {
  return errorf(KindTooLarge, `the payload is more than ${MAX_PAYLOAD_BYTES} bytes`);
}

/** checkPayload is countPayload of a payload value. */
export function checkPayload(v: P): EvalErr | undefined {
  return countPayload(v);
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

/** Scope is what a conversion reads: the declared fields, and the runtime's parts (a timestamp, duration or decimal field converts by its part). */
export type Scope = { readonly fields: FieldTypes; readonly parts: Parts };

/** partMissing is a conversion whose part this module lacks (its loader refuses a bundle that needs it, so only a caller's own type reaches it). */
function partMissing(path: string, part: string): EvalErr {
  return errorf(KindUnsupported, `${path}: this runtime was generated without its ${part} part`);
}

/** coerce converts a payload value to the declared type t (Scope.Coerce); null stays null. */
export function coerce(scope: Scope, t: DocType, v: P, path: string, depth: number): Value | EvalErr {
  if (v === null || depth > MAX_PAYLOAD_DEPTH) return value(v);
  switch (t.kind) {
    case "list": {
      if (!Array.isArray(v)) return mismatch(path, v, "a list");
      const out: Value[] = [];
      for (let i = 0; i < v.length; i++) {
        const c = coerce(scope, t.elem as DocType, v[i] as P, `${path}[${i}]`, depth + 1);
        if (c instanceof EvalErr) return c;
        out.push(c);
      }
      return out;
    }
    case "object": {
      if (!(v instanceof Map)) return mismatch(path, v, "an object (a mapping)");
      const fs = scope.fields(t.object);
      const out = new CelMap();
      for (const k of sortedKeys(v)) {
        const ft = fs?.get(k);
        const x = v.get(k) as P;
        if (ft === undefined) {
          out.set(k, value(x));
          continue;
        }
        const c = coerce(scope, ft, x, path + "." + k, depth + 1);
        if (c instanceof EvalErr) return c;
        out.set(k, c);
      }
      return out;
    }
    case "decimal":
      return scope.parts.decimal === undefined ? partMissing(path, "decimal") : scope.parts.decimal.coerce(t, v, path);
  }
  const cv = coerceScalar(scope.parts, t.kind, v, path);
  if (cv instanceof EvalErr) return cv;
  if (t.date && isTimestamp(cv) && scope.parts.time !== undefined && !scope.parts.time.isMidnight(cv)) {
    return errorf(KindBadValue, `${path}: ${cv.toString()} is not a date (a UTC midnight)`);
  }
  return cv;
}

const TWO63 = 9223372036854775808;

function coerceScalar(parts: Parts, kind: string, v: P, path: string): Value | EvalErr {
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
      if (isTimestamp(v)) return v;
      if (typeof v === "string") {
        if (parts.time === undefined) return partMissing(path, "time");
        const ts = parts.time.parseDateTime(v);
        if (ts === undefined) return errorf(KindBadValue, `${path}: ${JSON.stringify(clipText(v))} is not a date or an RFC 3339 date-time`);
        return ts;
      }
      return mismatch(path, v, "a date or date-time");
    case "duration":
      if (isDuration(v)) return v;
      if (typeof v === "string") {
        if (parts.time === undefined) return partMissing(path, "time");
        const d = parts.time.parseDuration(v);
        if (d === undefined) return errorf(KindBadValue, `${path}: ${JSON.stringify(clipText(v))} is not a duration like 1h30m`);
        return d;
      }
      return mismatch(path, v, "a duration");
  }
  return value(v);
}

export function mismatch(path: string, v: P, want: string): EvalErr {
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
