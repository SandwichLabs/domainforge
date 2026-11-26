// Text and numbers as Go reads and writes them: strings as Unicode code
// points (Go compares and sizes UTF-8, JavaScript UTF-16), the strconv
// parsers the runtime calls (ParseInt, ParseUint, ParseFloat, ParseBool)
// and the %g formatter, each written from Go's own source so the two
// runtimes read the same text the same way.

/** The int64 and uint64 limits. */
export const MIN_INT64 = -9223372036854775808n;
export const MAX_INT64 = 9223372036854775807n;
export const MAX_UINT64 = 18446744073709551615n;

const loneSurrogate = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;

/** wellFormed is s with each lone surrogate replaced by U+FFFD, as Go reads such text. */
export function wellFormed(s: string): string {
  loneSurrogate.lastIndex = 0;
  if (!loneSurrogate.test(s)) return s;
  loneSurrogate.lastIndex = 0;
  return s.replace(loneSurrogate, "�");
}

/** utf8Len is the length of s in UTF-8 bytes (Go's len). */
export function utf8Len(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) n += 1;
    else if (c < 0x800) n += 2;
    else if (c >= 0xd800 && c < 0xdc00 && i + 1 < s.length) {
      const d = s.charCodeAt(i + 1);
      if (d >= 0xdc00 && d < 0xe000) {
        n += 4;
        i++;
      } else n += 3;
    } else n += 3;
  }
  return n;
}

/** runeCount is the number of code points in s (Go's utf8.RuneCountInString). */
export function runeCount(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 0xd800 && c < 0xdc00 && i + 1 < s.length) {
      const d = s.charCodeAt(i + 1);
      if (d >= 0xdc00 && d < 0xe000) i++;
    }
    n++;
  }
  return n;
}

/** cmpCodePoint compares two strings by code point (Go's byte order on UTF-8): -1, 0 or 1. */
export function cmpCodePoint(a: string, b: string): number {
  if (a === b) return 0;
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) {
    let x = a.charCodeAt(i);
    let y = b.charCodeAt(i);
    if (x === y) continue;
    // A surrogate (an astral code point) sorts after every BMP unit
    // from U+E000.
    if (x >= 0xd800 && y >= 0xd800) {
      x = x >= 0xe000 ? x - 0x800 : x + 0x2000;
      y = y >= 0xe000 ? y - 0x800 : y + 0x2000;
    }
    return x < y ? -1 : 1;
  }
  return a.length < b.length ? -1 : a.length > b.length ? 1 : 0;
}

/** sortCodePoint sorts strings by code point, in place, and returns them. */
export function sortCodePoint(xs: string[]): string[] {
  return xs.sort(cmpCodePoint);
}

/** clipText is the first 40 bytes of s (Go's clip), for messages. */
export function clipText(s: string): string {
  return s.length > 40 ? s.slice(0, 40) + "…" : s;
}

/** isASCIIDigits reports whether s is one or more of 0-9. */
function digitsOnly(s: string): boolean {
  if (s.length === 0) return false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 48 || c > 57) return false;
  }
  return true;
}

/** parseInt64 is strconv.ParseInt(s, 10, 64): undefined when it errs. */
export function parseInt64(s: string): bigint | undefined {
  let body = s;
  let neg = false;
  if (body.startsWith("+")) body = body.slice(1);
  else if (body.startsWith("-")) {
    body = body.slice(1);
    neg = true;
  }
  if (!digitsOnly(body)) return undefined;
  let n = BigInt(body);
  if (neg) n = -n;
  if (n < MIN_INT64 || n > MAX_INT64) return undefined;
  return n;
}

/** parseUint64 is strconv.ParseUint(s, 10, 64): undefined when it errs. */
export function parseUint64(s: string): bigint | undefined {
  if (!digitsOnly(s)) return undefined;
  const n = BigInt(s);
  return n > MAX_UINT64 ? undefined : n;
}

/** parseBool is strconv.ParseBool: undefined when it errs. */
export function parseBool(s: string): boolean | undefined {
  switch (s) {
    case "1":
    case "t":
    case "T":
    case "true":
    case "TRUE":
    case "True":
      return true;
    case "0":
    case "f":
    case "F":
    case "false":
    case "FALSE":
    case "False":
      return false;
  }
  return undefined;
}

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

/** shortest is x's shortest round-trip digits and decimal point (strconv's digs.d, digs.dp). */
function shortest(x: number): [string, number] {
  const e = Math.abs(x).toExponential();
  const at = e.indexOf("e");
  const digits = e.slice(0, at).replace(".", "");
  return [digits, Number(e.slice(at + 1)) + 1];
}

/** formatG is fmt's %g (strconv.FormatFloat(x, 'g', -1, 64), with +Inf): the shortest digits, in exponent form below 1e-4 or from 1e6. */
export function formatG(x: number): string {
  if (Number.isNaN(x)) return "NaN";
  if (x === Infinity) return "+Inf";
  if (x === -Infinity) return "-Inf";
  const neg = x < 0 || Object.is(x, -0);
  if (x === 0) return neg ? "-0" : "0";
  const [d, dp] = shortest(x);
  const nd = d.length;
  const exp = dp - 1;
  let out = neg ? "-" : "";
  if (exp < -4 || exp >= 6) {
    out += d[0];
    if (nd > 1) out += "." + d.slice(1);
    out += "e" + (exp < 0 ? "-" : "+");
    const ae = Math.abs(exp);
    out += ae < 10 ? "0" + ae : String(ae);
    return out;
  }
  out += dp > 0 ? d.slice(0, dp).padEnd(dp, "0") : "0";
  const prec = Math.max(nd - dp, 0);
  if (prec > 0) {
    out += ".";
    for (let i = 1; i <= prec; i++) {
      const j = dp + i - 1;
      out += j >= 0 && j < nd ? d[j] : "0";
    }
  }
  return out;
}

/** formatDouble is fmt's %g of a double: formatG (with +Inf, -Inf and NaN). */
export const formatDouble = formatG;
