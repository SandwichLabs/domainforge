// Text and numbers as Go reads and writes them: strings as Unicode code
// points (Go compares and sizes UTF-8, JavaScript UTF-16), the strconv
// parsers the runtime calls (ParseInt, ParseUint, ParseBool; ParseFloat
// is the float part's, strconv.ts) and the %g formatter, each written from
// Go's own source so the two runtimes read the same text the same way.

/** The int64 and uint64 limits. */
export const MIN_INT64 = -9223372036854775808n;
export const MAX_INT64 = 9223372036854775807n;
export const MAX_UINT64 = 18446744073709551615n;

// In unicode mode a pair is one code point, so the class matches only a
// lone surrogate (no lookbehind: Safari before 16.4 has none).
const loneSurrogate = /[\uD800-\uDFFF]/gu;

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
