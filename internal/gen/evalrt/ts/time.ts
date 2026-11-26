// The time part (parts.ts): timestamps and durations as Go's time package
// reads them: time.Parse with the layouts a payload's date-time takes, and
// time.ParseDuration, each written from the Go source (time/format.go).
// A bundle with no timestamp or duration field has no use for it.

import { BRAND, type DurationValue, type TimestampValue } from "./brand.ts";
import type { Part } from "./parts.ts";

/** Timestamp is an instant: nanoseconds since the Unix epoch. */
export class Timestamp implements TimestampValue {
  readonly ns: bigint;
  constructor(ns: bigint) {
    this.ns = ns;
  }
  get [BRAND](): "Timestamp" {
    return "Timestamp";
  }
  /** toString is the instant in UTC, RFC 3339 with nanoseconds as needed (time.RFC3339Nano). */
  toString(): string {
    const day = 86400n * 1000000000n;
    let days = this.ns / day;
    let rem = this.ns % day;
    if (rem < 0n) {
      rem += day;
      days--;
    }
    const [y, m, d] = civilFromDays(Number(days));
    const secs = Number(rem / 1000000000n);
    const nsec = Number(rem % 1000000000n);
    const p = (n: number, w: number) => String(n).padStart(w, "0");
    let frac = "";
    if (nsec !== 0) frac = "." + p(nsec, 9).replace(/0+$/, "");
    return `${p(y, 4)}-${p(m, 2)}-${p(d, 2)}T${p(Math.floor(secs / 3600), 2)}:${p(Math.floor(secs / 60) % 60, 2)}:${p(secs % 60, 2)}${frac}Z`;
  }
  toJSON(): string {
    return this.toString();
  }
}

/** Duration is a span: nanoseconds, an int64. */
export class Duration implements DurationValue {
  readonly ns: bigint;
  constructor(ns: bigint) {
    this.ns = ns;
  }
  get [BRAND](): "Duration" {
    return "Duration";
  }
  toString(): string {
    return this.ns.toString() + "ns";
  }
  toJSON(): string {
    return this.toString();
  }
}

function daysFromCivil(y0: number, m: number, d: number): number {
  const y = m <= 2 ? y0 - 1 : y0;
  const era = Math.floor(y / 400);
  const yoe = y - era * 400;
  const doy = Math.floor((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5) + d - 1;
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
  return era * 146097 + doe - 719468;
}

function civilFromDays(z0: number): [number, number, number] {
  const z = z0 + 719468;
  const era = Math.floor(z / 146097);
  const doe = z - era * 146097;
  const yoe = Math.floor((doe - Math.floor(doe / 1460) + Math.floor(doe / 36524) - Math.floor(doe / 146096)) / 365);
  const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100));
  const mp = Math.floor((5 * doy + 2) / 153);
  const d = doy - Math.floor((153 * mp + 2) / 5) + 1;
  const m = mp < 10 ? mp + 3 : mp - 9;
  return [m <= 2 ? yoe + era * 400 + 1 : yoe + era * 400, m, d];
}

function daysIn(month: number, year: number): number {
  if (month === 2) return year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0) ? 29 : 28;
  return [31, 0, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1] ?? 0;
}

function isDigit(s: string, i: number): boolean {
  if (s.length <= i) return false;
  const c = s.charCodeAt(i);
  return c >= 48 && c <= 57;
}

/** getnum is time's getnum: one or two digits (two when fixed). */
function getnum(s: string, fixed: boolean): [number, string] | undefined {
  if (!isDigit(s, 0)) return undefined;
  if (!isDigit(s, 1)) {
    if (fixed) return undefined;
    return [s.charCodeAt(0) - 48, s.slice(1)];
  }
  return [(s.charCodeAt(0) - 48) * 10 + s.charCodeAt(1) - 48, s.slice(2)];
}

function commaOrPeriod(c: string | undefined): boolean {
  return c === "." || c === ",";
}

/** parseNanoseconds is time's: value[0] is the separator, value[1:nbytes] the digits. */
function parseNanoseconds(value: string, nbytes0: number): number {
  let nbytes = nbytes0;
  if (nbytes > 10) nbytes = 10;
  let ns = Number(value.slice(1, nbytes));
  for (let i = 0; i < 10 - nbytes; i++) ns *= 10;
  return ns;
}

type Chunk = "year" | "month" | "day" | "hour" | "minute" | "second" | "frac" | "tz" | string;

const RFC3339Nano: Chunk[] = ["year", "-", "month", "-", "day", "T", "hour", ":", "minute", ":", "second", "frac", "tz"];
const DateTime: Chunk[] = ["year", "-", "month", "-", "day", "T", "hour", ":", "minute", ":", "second"];
const DateOnly: Chunk[] = ["year", "-", "month", "-", "day"];

// parse is time.Parse(layout, value) for the three layouts: the instant,
// or undefined when the text does not read as the layout.
function parse(layout: Chunk[], value0: string): Timestamp | undefined {
  // Every character a layout matches is ASCII: any other does not read.
  if (/[^\x00-\x7f]/.test(value0)) return undefined;
  let value = value0;
  let year = 0;
  let month = -1;
  let day = -1;
  let hour = 0;
  let min = 0;
  let sec = 0;
  let nsec = 0;
  let offset = 0;
  for (let i = 0; i < layout.length; i++) {
    const c = layout[i] as Chunk;
    switch (c) {
      case "year": {
        if (value.length < 4 || !isDigit(value, 0)) return undefined;
        const p = value.slice(0, 4);
        if (!/^[0-9]{4}$/.test(p)) return undefined;
        year = Number(p);
        value = value.slice(4);
        break;
      }
      case "month": {
        const r = getnum(value, true);
        if (r === undefined) return undefined;
        [month, value] = r;
        if (month <= 0 || 12 < month) return undefined;
        break;
      }
      case "day": {
        const r = getnum(value, true);
        if (r === undefined) return undefined;
        [day, value] = r;
        break;
      }
      case "hour": {
        const r = getnum(value, false);
        if (r === undefined) return undefined;
        [hour, value] = r;
        if (hour < 0 || 24 <= hour) return undefined;
        break;
      }
      case "minute": {
        const r = getnum(value, true);
        if (r === undefined) return undefined;
        [min, value] = r;
        if (min < 0 || 60 <= min) return undefined;
        break;
      }
      case "second": {
        const r = getnum(value, true);
        if (r === undefined) return undefined;
        [sec, value] = r;
        if (sec < 0 || 60 <= sec) return undefined;
        if (value.length >= 2 && commaOrPeriod(value[0]) && isDigit(value, 1)) {
          if (layout[i + 1] === "frac") break; // the layout's fraction reads it
          let n = 2;
          while (n < value.length && isDigit(value, n)) n++;
          nsec = parseNanoseconds(value, n);
          value = value.slice(n);
        }
        break;
      }
      case "frac": {
        if (value.length < 2 || !commaOrPeriod(value[0]) || !isDigit(value, 1)) break; // omitted
        let n = 0;
        while (n + 1 < value.length && isDigit(value, n + 1)) n++;
        nsec = parseNanoseconds(value, 1 + n);
        value = value.slice(1 + n);
        break;
      }
      case "tz": {
        if (value.length >= 1 && value[0] === "Z") {
          value = value.slice(1);
          break;
        }
        if (value.length < 6 || value[3] !== ":") return undefined;
        const sign = value[0];
        const hr = getnum(value.slice(1, 3), true);
        const mm = getnum(value.slice(4, 6), true);
        value = value.slice(6);
        if (hr === undefined || mm === undefined) return undefined;
        if (hr[0] > 24 || mm[0] > 60) return undefined;
        offset = (hr[0] * 60 + mm[0]) * 60;
        if (sign === "-") offset = -offset;
        else if (sign !== "+") return undefined;
        break;
      }
      default:
        if (!value.startsWith(c)) return undefined;
        value = value.slice(c.length);
    }
  }
  if (value.length !== 0) return undefined;
  if (month < 0) month = 1;
  if (day < 0) day = 1;
  if (day < 1 || day > daysIn(month, year)) return undefined;
  const secs = daysFromCivil(year, month, day) * 86400 + hour * 3600 + min * 60 + sec - offset;
  return new Timestamp(BigInt(secs) * 1000000000n + BigInt(nsec));
}

/** parseRFC3339Nano is time.Parse(time.RFC3339Nano, s). */
export function parseRFC3339Nano(s: string): Timestamp | undefined {
  return parse(RFC3339Nano, s);
}

/** parseDateTime reads a payload's date-time: RFC 3339, then 2006-01-02T15:04:05 (UTC), then 2006-01-02 (UTC midnight). */
export function parseDateTime(s: string): Timestamp | undefined {
  return parse(RFC3339Nano, s) ?? parse(DateTime, s) ?? parse(DateOnly, s);
}

/** isMidnight reports whether t is a UTC midnight. */
export function isMidnight(t: TimestampValue): boolean {
  return t.ns % (86400n * 1000000000n) === 0n;
}

const units = new Map<string, bigint>([
  ["ns", 1n],
  ["us", 1000n],
  ["µs", 1000n],
  ["μs", 1000n],
  ["ms", 1000000n],
  ["s", 1000000000n],
  ["m", 60000000000n],
  ["h", 3600000000000n],
]);

const TWO63 = 1n << 63n;

/** parseDuration is time.ParseDuration: undefined when it errs. */
export function parseDuration(s0: string): Duration | undefined {
  let s = s0;
  let d = 0n;
  let neg = false;
  if (s !== "" && (s[0] === "-" || s[0] === "+")) {
    neg = s[0] === "-";
    s = s.slice(1);
  }
  if (s === "0") return new Duration(0n);
  if (s === "") return undefined;
  while (s !== "") {
    let v = 0n;
    let f = 0n;
    let scale = 1;
    if (!(s[0] === "." || isDigit(s, 0))) return undefined;
    // leadingInt
    const pl = s.length;
    let i = 0;
    for (; i < s.length && isDigit(s, i); i++) {
      if (v > TWO63 / 10n) return undefined;
      v = v * 10n + BigInt(s.charCodeAt(i) - 48);
      if (v > TWO63) return undefined;
    }
    s = s.slice(i);
    const pre = pl !== s.length;
    let post = false;
    if (s !== "" && s[0] === ".") {
      s = s.slice(1);
      const pl2 = s.length;
      // leadingFraction
      let j = 0;
      let overflow = false;
      for (; j < s.length && isDigit(s, j); j++) {
        if (overflow) continue;
        if (f > (TWO63 - 1n) / 10n) {
          overflow = true;
          continue;
        }
        const y = f * 10n + BigInt(s.charCodeAt(j) - 48);
        if (y > TWO63) {
          overflow = true;
          continue;
        }
        f = y;
        scale *= 10;
      }
      s = s.slice(j);
      post = pl2 !== s.length;
    }
    if (!pre && !post) return undefined;
    let k = 0;
    for (; k < s.length; k++) {
      if (s[k] === "." || isDigit(s, k)) break;
    }
    if (k === 0) return undefined;
    const unit = units.get(s.slice(0, k));
    s = s.slice(k);
    if (unit === undefined) return undefined;
    if (v > TWO63 / unit) return undefined;
    v *= unit;
    if (f > 0n) {
      v += BigInt(Math.trunc(Number(f) * (Number(unit) / scale)));
      if (v > TWO63) return undefined;
    }
    d += v;
    if (d > TWO63) return undefined;
  }
  if (neg) return new Duration(-d);
  if (d > TWO63 - 1n) return undefined;
  return new Duration(d);
}

/** timePart is the time part, for load. */
export const timePart: Part = {
  name: "time",
  overloads: [],
  time: { parseDateTime, parseRFC3339Nano, parseDuration, duration: (ns) => new Duration(ns), isMidnight },
};
