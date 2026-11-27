// The float part (parts.ts): strconv.ParseFloat(s, 64) as Go reads text,
// written from Go's own source (decimal and hexadecimal mantissas,
// underscores, infinities and NaN), and the string-to-double conversion
// (double("…")) that needs it. A bundle that never converts a string to a
// double has no use for it (the document's own doubles are JSON numbers,
// which the loader reads itself).

import { costly, errorf, KindBadValue, scanText, type Meter, type Value } from "./value.ts";
import { guardedMetered, type Args } from "./expr.ts";
import type { Part } from "./parts.ts";
import { clipText } from "./text.ts";

function lower(c: number): number {
  return c | 0x20;
}

function commonPrefixLenIgnoreCase(s: string, prefix: string): number {
  const n = Math.min(prefix.length, s.length);
  for (let i = 0; i < n; i++) {
    let c = s.charCodeAt(i);
    if (c >= 65 && c <= 90) c += 32;
    if (c !== prefix.charCodeAt(i)) return i;
  }
  return n;
}

/** special is strconv's special: an infinity or a NaN, and the length read. */
function special(s: string): [number, number] | undefined {
  if (s.length === 0) return undefined;
  let sign = 1;
  let nsign = 0;
  let rest = s;
  const c = s[0];
  if (c === "+" || c === "-") {
    if (c === "-") sign = -1;
    nsign = 1;
    rest = s.slice(1);
  }
  if (c === "+" || c === "-" || c === "i" || c === "I") {
    let n = commonPrefixLenIgnoreCase(rest, "infinity");
    if (3 < n && n < 8) n = 3;
    if (n === 3 || n === 8) return [sign * Infinity, nsign + n];
    return undefined;
  }
  if (c === "n" || c === "N") {
    if (commonPrefixLenIgnoreCase(s, "nan") === 3) return [NaN, 3];
  }
  return undefined;
}

/** underscoreOK is strconv's: underscores only between digits (or after a base prefix). */
function underscoreOK(s0: string): boolean {
  let s = s0;
  let saw = "^";
  let i = 0;
  if (s.length >= 1 && (s[0] === "-" || s[0] === "+")) s = s.slice(1);
  let hex = false;
  if (s.length >= 2 && s[0] === "0") {
    const l = lower(s.charCodeAt(1));
    if (l === 98 || l === 111 || l === 120) {
      i = 2;
      saw = "0";
      hex = l === 120;
    }
  }
  for (; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if ((c >= 48 && c <= 57) || (hex && lower(c) >= 97 && lower(c) <= 102)) {
      saw = "0";
      continue;
    }
    if (c === 95) {
      if (saw !== "0") return false;
      saw = "_";
      continue;
    }
    if (saw === "_") return false;
    saw = "!";
  }
  return saw !== "_";
}

type ReadFloat = {
  ok: boolean;
  n: number;
  neg: boolean;
  hex: boolean;
  digits: string; // significant digits, leading zeros dropped
  dp: number; // the decimal (or, for hex, binary) point, as strconv's dp
  mantissa: bigint; // hex: the first 16 digits
  ndMant: number;
  trunc: boolean;
};

/** readFloat is strconv's readFloat: the syntax, and the digits and exponent it reads. */
function readFloat(s: string): ReadFloat {
  const out: ReadFloat = { ok: false, n: 0, neg: false, hex: false, digits: "", dp: 0, mantissa: 0n, ndMant: 0, trunc: false };
  let underscores = false;
  let i = 0;
  if (i >= s.length) return out;
  if (s[i] === "+") i++;
  else if (s[i] === "-") {
    i++;
    out.neg = true;
  }
  let base = 10;
  let maxMantDigits = 19;
  let expChar = 101; // e
  if (i + 2 < s.length && s[i] === "0" && lower(s.charCodeAt(i + 1)) === 120) {
    base = 16;
    maxMantDigits = 16;
    i += 2;
    expChar = 112; // p
    out.hex = true;
  }
  let sawdot = false;
  let sawdigits = false;
  let nd = 0;
  let ndMant = 0;
  let dp = 0;
  let mantissa = 0n;
  let digits = "";
  for (; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c === 95) {
      underscores = true;
      continue;
    }
    if (c === 46) {
      if (sawdot) break;
      sawdot = true;
      dp = nd;
      continue;
    }
    if (c >= 48 && c <= 57) {
      sawdigits = true;
      if (c === 48 && nd === 0) {
        dp--;
        continue;
      }
      nd++;
      digits += s[i];
      if (ndMant < maxMantDigits) {
        mantissa = mantissa * BigInt(base) + BigInt(c - 48);
        ndMant++;
      } else if (c !== 48) out.trunc = true;
      continue;
    }
    if (base === 16 && lower(c) >= 97 && lower(c) <= 102) {
      sawdigits = true;
      nd++;
      if (ndMant < maxMantDigits) {
        mantissa = mantissa * 16n + BigInt(lower(c) - 97 + 10);
        ndMant++;
      } else out.trunc = true;
      continue;
    }
    break;
  }
  if (!sawdigits) {
    out.n = i;
    return out;
  }
  if (!sawdot) dp = nd;
  if (base === 16) {
    dp *= 4;
    ndMant *= 4;
  }
  if (i < s.length && lower(s.charCodeAt(i)) === expChar) {
    i++;
    if (i >= s.length) {
      out.n = i;
      return out;
    }
    let esign = 1;
    if (s[i] === "+") i++;
    else if (s[i] === "-") {
      i++;
      esign = -1;
    }
    if (i >= s.length || s.charCodeAt(i) < 48 || s.charCodeAt(i) > 57) {
      out.n = i;
      return out;
    }
    let e = 0;
    for (; i < s.length && ((s.charCodeAt(i) >= 48 && s.charCodeAt(i) <= 57) || s[i] === "_"); i++) {
      if (s[i] === "_") {
        underscores = true;
        continue;
      }
      if (e < 10000) e = e * 10 + s.charCodeAt(i) - 48;
    }
    dp += e * esign;
  } else if (base === 16) {
    out.n = i;
    return out;
  }
  out.n = i;
  if (underscores && !underscoreOK(s.slice(0, i))) return out;
  out.digits = digits;
  out.dp = dp;
  out.mantissa = mantissa;
  out.ndMant = ndMant;
  out.ok = true;
  return out;
}

const f64buf = new DataView(new ArrayBuffer(8));

function fromBits(bits: bigint): number {
  f64buf.setBigUint64(0, bits);
  return f64buf.getFloat64(0);
}

/** atofHex is strconv's atofHex for float64: [value, overflowed]. */
function atofHex(mant0: bigint, exp0: number, neg: boolean, trunc: boolean): [number, boolean] {
  const mantbits = 52n;
  const bias = -1023;
  const maxExp = (1 << 11) + bias - 2;
  const minExp = bias + 1;
  let mantissa = mant0;
  let exp = exp0 + 52;
  while (mantissa !== 0n && mantissa >> (mantbits + 2n) === 0n) {
    mantissa <<= 1n;
    exp--;
  }
  if (trunc) mantissa |= 1n;
  while (mantissa >> (1n + mantbits + 2n) !== 0n) {
    mantissa = (mantissa >> 1n) | (mantissa & 1n);
    exp++;
  }
  while (mantissa > 1n && exp < minExp - 2) {
    mantissa = (mantissa >> 1n) | (mantissa & 1n);
    exp++;
  }
  let round = mantissa & 3n;
  mantissa >>= 2n;
  round |= mantissa & 1n;
  exp += 2;
  if (round === 3n) {
    mantissa++;
    if (mantissa === 1n << (1n + mantbits)) {
      mantissa >>= 1n;
      exp++;
    }
  }
  if (mantissa >> mantbits === 0n) exp = bias;
  let over = false;
  if (exp > maxExp) {
    mantissa = 1n << mantbits;
    exp = maxExp + 1;
    over = true;
  }
  let bits = mantissa & ((1n << mantbits) - 1n);
  bits |= BigInt((exp - bias) & ((1 << 11) - 1)) << mantbits;
  if (neg) bits |= 1n << 63n;
  return [fromBits(bits), over];
}

/** parseFloat64 is strconv.ParseFloat(s, 64): undefined when it errs (syntax, or out of range). */
export function parseFloat64(s: string): number | undefined {
  const sp = special(s);
  if (sp !== undefined) return sp[1] === s.length ? sp[0] : undefined;
  const r = readFloat(s);
  if (!r.ok || r.n !== s.length) return undefined;
  if (r.hex) {
    const exp = r.mantissa !== 0n ? r.dp - r.ndMant : 0;
    const [f, over] = atofHex(r.mantissa, exp, r.neg, r.trunc);
    return over ? undefined : f;
  }
  if (r.digits === "") return r.neg ? -0 : 0;
  // The exact decimal with strconv's exponent, correctly rounded (as
  // strconv rounds it).
  const f = Number((r.neg ? "-" : "") + "0." + r.digits + "e" + r.dp);
  return Number.isFinite(f) ? f : undefined;
}


/** floatPart is the float part, for load. */
export const floatPart: Part = {
  name: "float",
  overloads: [
    guardedMetered(
      "string_to_double",
      (r: Meter, a: Args): Value =>
        scanText(r, a[0] as string) ? costly() : (parseFloat64(a[0] as string) ?? errorf(KindBadValue, `${JSON.stringify(clipText(a[0] as string))} is not a double`)),
      "string",
    ),
  ],
};
