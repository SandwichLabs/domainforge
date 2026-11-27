// The time part (parts.ts): timestamps and durations as Go's time package
// reads them: time.Parse with the layouts a payload's date-time takes, and
// time.ParseDuration, each written from the Go source (time/format.go);
// and cel-go's timestamp and duration operators, conversions and getters
// (common/types/timestamp.go, duration.go, overflow.go and
// common/stdlib/standard.go). A bundle with no timestamp or duration field
// has no use for it.

import { BRAND, isDuration, isTimestamp, type DurationValue, type TimestampValue } from "./brand.ts";
import { guardedMetered, guardedOverload, ordering, singles, opAdd, opSub, type Args, type Overload, type Zone } from "./expr.ts";
import type { Part } from "./parts.ts";
import { MAX_INT64, MIN_INT64, clipText } from "./text.ts";
import { costly, errorf, KindBadValue, KindRange, KindUnsupported, noOverload, scanText, type Meter, type Value } from "./value.ts";

const SEC = 1000000000n;
const DAY = 86400n * SEC;

/** The range of a timestamp's whole seconds: years 1 to 9999. */
const MIN_UNIX = -62135596800n;
const MAX_UNIX = 253402300799n;

function floorDiv(a: bigint, b: bigint): bigint {
  const q = a / b;
  return a % b !== 0n && (a < 0n) !== (b < 0n) ? q - 1n : q;
}

/** pad is Go's appendInt(b, x, width): a minus, then the digits zero-padded to width. */
function pad(x: number, w: number): string {
  return x < 0 ? "-" + String(-x).padStart(w, "0") : String(x).padStart(w, "0");
}

/** civil is the instant ns shifted by off seconds as a civil date and time. */
function civil(ns: bigint, off: number): { y: number; m: number; d: number; secs: number; nsec: number; days: number } {
  const local = ns + BigInt(off) * SEC;
  const days = floorDiv(local, DAY);
  const rem = local - days * DAY;
  const [y, m, d] = civilFromDays(Number(days));
  return { y, m, d, secs: Number(rem / SEC), nsec: Number(rem % SEC), days: Number(days) };
}

/** format is Go's Format(time.RFC3339Nano) of the instant in a fixed zone of off seconds. */
function format(ns: bigint, off: number): string {
  const c = civil(ns, off);
  let frac = "";
  if (c.nsec !== 0) frac = "." + pad(c.nsec, 9).replace(/0+$/, "");
  let zone = "Z";
  if (off !== 0) {
    const a = Math.abs(off);
    zone = (off < 0 ? "-" : "+") + pad(Math.floor(a / 3600), 2) + ":" + pad(Math.floor(a / 60) % 60, 2);
  }
  return `${pad(c.y, 4)}-${pad(c.m, 2)}-${pad(c.d, 2)}T${pad(Math.floor(c.secs / 3600), 2)}:${pad(Math.floor(c.secs / 60) % 60, 2)}:${pad(c.secs % 60, 2)}${frac}${zone}`;
}

const rangeErr = (what: string) => errorf(KindRange, what);

/** Timestamp is an instant (nanoseconds since the Unix epoch) with the fixed offset it was read with. */
export class Timestamp implements TimestampValue {
  readonly ns: bigint;
  readonly off: number;
  constructor(ns: bigint, off = 0) {
    this.ns = ns;
    this.off = off;
  }
  get [BRAND](): "Timestamp" {
    return "Timestamp";
  }
  /** toString is the instant in UTC, RFC 3339 with nanoseconds as needed (time.RFC3339Nano): the wire form. */
  toString(): string {
    return format(this.ns, 0);
  }
  /** text is string(t): RFC 3339 in its own offset. */
  text(): string {
    return format(this.ns, this.off);
  }
  toJSON(): string {
    return this.toString();
  }
  plus(y: unknown): unknown {
    return isDuration(y) ? addTimeDuration(this, y.ns) : noOverload("_+_", this, y as Value);
  }
  minus(y: unknown): unknown {
    if (isDuration(y)) {
      if (y.ns === MIN_INT64) return rangeErr("duration overflow");
      return addTimeDuration(this, -y.ns);
    }
    if (isTimestamp(y)) return subTimes(this, y);
    return noOverload("_-_", this, y as Value);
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
  plus(y: unknown): unknown {
    if (isDuration(y)) return durationOf(this.ns + y.ns);
    if (isTimestamp(y)) return addTimeDuration(y, this.ns);
    return noOverload("_+_", this, y as Value);
  }
  minus(y: unknown): unknown {
    return isDuration(y) ? durationOf(this.ns - y.ns) : noOverload("_-_", this, y as Value);
  }
  negate(): unknown {
    return durationOf(-this.ns);
  }
}

function durationOf(ns: bigint): Value {
  return ns < MIN_INT64 || ns > MAX_INT64 ? rangeErr("duration overflow") : new Duration(ns);
}

/** addTimeDuration is cel-go's addTimeDurationChecked (its int64 steps cannot overflow within the range). */
function addTimeDuration(t: TimestampValue, d: bigint): Value {
  const sec1 = floorDiv(t.ns, SEC);
  const nsec1 = t.ns - sec1 * SEC;
  let sec = sec1 + d / SEC;
  let nsec = nsec1 + (d % SEC);
  if (nsec < 0n || nsec >= SEC) {
    sec += nsec / SEC;
    nsec -= (nsec / SEC) * SEC;
    if (nsec < 0n) {
      sec -= 1n;
      nsec += SEC;
    }
  }
  if (sec < MIN_UNIX || sec > MAX_UNIX) return rangeErr("timestamp overflow");
  return new Timestamp(sec * SEC + nsec, t.off);
}

/** subTimes is cel-go's subtractTimeChecked. */
function subTimes(x: TimestampValue, y: TimestampValue): Value {
  const s1 = floorDiv(x.ns, SEC);
  const s2 = floorDiv(y.ns, SEC);
  const sec = s1 - s2;
  const tsec = sec * SEC;
  if (tsec < MIN_INT64 || tsec > MAX_INT64) return rangeErr("duration overflow");
  return durationOf(tsec + (x.ns - s1 * SEC) - (y.ns - s2 * SEC));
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
  return new Timestamp(BigInt(secs) * 1000000000n + BigInt(nsec), offset);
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

/** inRange reports a timestamp within years 1 to 9999 (by its whole seconds). */
function inRange(t: Timestamp): boolean {
  const s = floorDiv(t.ns, SEC);
  return s >= MIN_UNIX && s <= MAX_UNIX;
}

function ranged(t: Timestamp | undefined): Timestamp | undefined {
  return t !== undefined && inRange(t) ? t : undefined;
}

function digitsIn(s: string, lo: number, hi: number): boolean {
  if (s === "" || !/^[0-9]+$/.test(s)) return false;
  const n = Number(s);
  return n >= lo && n <= hi;
}

function strictDate(s: string): boolean {
  return s.length >= 10 && digitsIn(s.slice(0, 4), 0, 9999) && s[4] === "-" && digitsIn(s.slice(5, 7), 1, 12) && s[7] === "-" && digitsIn(s.slice(8, 10), 1, 31);
}

/** strictRFC3339 is cel-go's isStrictRFC3339 when zoned; unzoned, the same shape with nothing after the fraction. */
function strictRFC3339(s: string, zoned: boolean): boolean {
  if (s.length < 19 || !strictDate(s) || (s[10] !== "T" && s[10] !== "t")) return false;
  if (!digitsIn(s.slice(11, 13), 0, 23) || s[13] !== ":" || !digitsIn(s.slice(14, 16), 0, 59) || s[16] !== ":" || !digitsIn(s.slice(17, 19), 0, 60)) return false;
  let rest = s.slice(19);
  if (rest[0] === ".") {
    rest = rest.slice(1);
    let n = 0;
    while (n < rest.length && isDigit(rest, n)) n++;
    if (n === 0) return false;
    rest = rest.slice(n);
  }
  if (!zoned) return rest === "";
  if (rest.length === 1) return rest === "Z" || rest === "z";
  return rest.length === 6 && (rest[0] === "+" || rest[0] === "-") && digitsIn(rest.slice(1, 3), 0, 23) && rest[3] === ":" && digitsIn(rest.slice(4, 6), 0, 59);
}

/** parseRFC3339Nano is time.Parse(time.RFC3339Nano, s) within years 1 to 9999 (an enum value's). */
export function parseRFC3339Nano(s: string): Timestamp | undefined {
  return ranged(parse(RFC3339Nano, s));
}

/** parseDateTime reads a payload's date-time (model.ParseTime): a strict shape, then time.Parse, within years 1 to 9999. */
export function parseDateTime(s: string): Timestamp | undefined {
  if (strictRFC3339(s, true)) return ranged(parse(RFC3339Nano, s));
  if (strictRFC3339(s, false)) return ranged(parse(DateTime, s));
  if (s.length === 10 && strictDate(s)) return ranged(parse(DateOnly, s));
  return undefined;
}

/** celTimestamp is cel-go's timestamp(s): the strict shape, time.Parse, then the range. */
function celTimestamp(s: string): Value {
  if (!strictRFC3339(s, true)) return errorf(KindBadValue, `invalid RFC 3339 timestamp ${JSON.stringify(clipText(s))}`);
  const t = parse(RFC3339Nano, s);
  if (t === undefined) return errorf(KindBadValue, `${JSON.stringify(clipText(s))} is not a timestamp`);
  return inRange(t) ? t : rangeErr("timestamp overflow");
}

/** fixed is a number in 'f' format with the shortest digits that read back (strconv.FormatFloat(x, 'f', -1, 64)). */
function fixed(x: number): string {
  const s = String(x);
  const e = s.indexOf("e");
  if (e < 0) return s;
  const neg = s.startsWith("-");
  const mant = s.slice(neg ? 1 : 0, e).replace(".", "");
  const exp = Number(s.slice(e + 1));
  const dot = 1 + exp; // the point's place after the first digit
  let out: string;
  if (dot <= 0) out = "0." + "0".repeat(-dot) + mant;
  else if (dot >= mant.length) out = mant + "0".repeat(dot - mant.length);
  else out = mant.slice(0, dot) + "." + mant.slice(dot);
  return (neg ? "-" : "") + out;
}

/** durationText is cel-go's string(duration): Go's Duration.Seconds() in 'f', then "s". */
function durationText(ns: bigint): string {
  return fixed(Number(ns / SEC) + Number(ns % SEC) / 1e9) + "s";
}

/** durationIn is int(float64(d / u) + float64(d % u) / float64(u)): Go's Hours, Minutes or Seconds, truncated. */
function durationIn(ns: bigint, u: bigint): bigint {
  return BigInt(Math.trunc(Number(ns / u) + Number(ns % u) / Number(u)));
}

const getters: readonly [string, (c: ReturnType<typeof civil>) => number][] = [
  ["timestamp_to_year", (c) => c.y],
  ["timestamp_to_month", (c) => c.m - 1],
  ["timestamp_to_day_of_year", (c) => c.days - daysFromCivil(c.y, 1, 1)],
  ["timestamp_to_day_of_month", (c) => c.d - 1],
  ["timestamp_to_day_of_month_1_based", (c) => c.d],
  ["timestamp_to_day_of_week", (c) => (((c.days + 4) % 7) + 7) % 7],
  ["timestamp_to_hours", (c) => Math.floor(c.secs / 3600)],
  ["timestamp_to_minutes", (c) => Math.floor(c.secs / 60) % 60],
  ["timestamp_to_seconds", (c) => c.secs % 60],
  ["timestamp_to_milliseconds", (c) => Math.floor(c.nsec / 1000000)],
];

const zonedIDs: ReadonlyMap<string, string> = new Map([
  ["timestamp_to_year", "timestamp_to_year_with_tz"],
  ["timestamp_to_month", "timestamp_to_month_with_tz"],
  ["timestamp_to_day_of_year", "timestamp_to_day_of_year_with_tz"],
  ["timestamp_to_day_of_month", "timestamp_to_day_of_month_with_tz"],
  ["timestamp_to_day_of_month_1_based", "timestamp_to_day_of_month_1_based_with_tz"],
  ["timestamp_to_day_of_week", "timestamp_to_day_of_week_with_tz"],
  ["timestamp_to_hours", "timestamp_to_hours_with_tz"],
  ["timestamp_to_minutes", "timestamp_to_minutes_with_tz"],
  ["timestamp_to_seconds", "timestamp_to_seconds_tz"],
  ["timestamp_to_milliseconds", "timestamp_to_milliseconds_with_tz"],
]);

const ts = (v: Value) => v as unknown as TimestampValue;
const dur = (v: Value) => v as unknown as DurationValue;
const ident = (a: Args) => a[0];

function timeOverloads(): Overload[] {
  const out: Overload[] = [];
  out.push(...singles(2, opAdd, "add_timestamp_duration", "add_duration_timestamp", "add_duration_duration"));
  out.push(...singles(2, opSub, "subtract_timestamp_timestamp", "subtract_timestamp_duration", "subtract_duration_duration"));
  const cmp: [string, (c: number) => boolean][] = [
    ["less", (c) => c < 0],
    ["less_equals", (c) => c <= 0],
    ["greater", (c) => c > 0],
    ["greater_equals", (c) => c >= 0],
  ];
  for (const [op, holds] of cmp) {
    for (const k of ["timestamp", "duration"]) out.push({ id: `${op}_${k}`, arity: 2, args: null, fn: () => null, metered: ordering(holds) });
  }
  for (const [id, get] of getters) {
    out.push(guardedOverload(id, (a) => BigInt(get(civil(ts(a[0]).ns, 0))), "timestamp"));
    const zoned = (a: Args, z: Zone): Value => {
      if (!isTimestamp(a[0]) || typeof a[1] !== "string") return noOverload(id, a[0], a[1]);
      if (z.err !== "") return errorf(KindBadValue, z.err);
      return BigInt(get(civil(a[0].ns, z.off)));
    };
    const zid = zonedIDs.get(id) as string;
    out.push({ ...guardedOverload(zid, () => errorf(KindUnsupported, `${zid} without its zone`), "timestamp", "string"), zoned });
  }
  out.push(guardedOverload("duration_to_hours", (a) => durationIn(dur(a[0]).ns, 3600n * SEC), "duration"));
  out.push(guardedOverload("duration_to_minutes", (a) => durationIn(dur(a[0]).ns, 60n * SEC), "duration"));
  out.push(guardedOverload("duration_to_seconds", (a) => durationIn(dur(a[0]).ns, SEC), "duration"));
  out.push(guardedOverload("duration_to_milliseconds", (a) => dur(a[0]).ns / 1000000n, "duration"));
  out.push(guardedOverload("timestamp_to_timestamp", ident, "timestamp"));
  out.push(guardedOverload("duration_to_duration", ident, "duration"));
  out.push(
    guardedOverload(
      "int64_to_timestamp",
      (a) => {
        const i = a[0] as bigint;
        return i < MIN_UNIX || i > MAX_UNIX ? rangeErr("timestamp overflow") : new Timestamp(i * SEC, 0);
      },
      "int",
    ),
  );
  out.push(guardedMetered("string_to_timestamp", (r: Meter, a) => (scanText(r, a[0] as string) ? costly() : celTimestamp(a[0] as string)), "string"));
  out.push(
    guardedMetered(
      "string_to_duration",
      (r: Meter, a) => {
        const s = a[0] as string;
        if (scanText(r, s)) return costly();
        return parseDuration(s) ?? errorf(KindBadValue, `${JSON.stringify(clipText(s))} is not a duration`);
      },
      "string",
    ),
  );
  out.push(guardedOverload("timestamp_to_int64", (a) => floorDiv(ts(a[0]).ns, SEC), "timestamp"));
  out.push(guardedOverload("duration_to_int64", (a) => dur(a[0]).ns, "duration"));
  out.push(guardedOverload("timestamp_to_string", (a) => format(ts(a[0]).ns, ts(a[0]).off), "timestamp"));
  out.push(guardedOverload("duration_to_string", (a) => durationText(dur(a[0]).ns), "duration"));
  return out;
}

/** timePart is the time part, for load. */
export const timePart: Part = {
  name: "time",
  overloads: timeOverloads(),
  time: { parseDateTime, parseRFC3339Nano, parseDuration, duration: (ns) => new Duration(ns), isMidnight },
};
