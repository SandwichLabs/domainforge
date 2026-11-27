// The exact decimal of a decimal field (evalrt's decimal.go): what a
// payload's decimal converts to and what an instance check compares.

import { BRAND, badValue } from "./brand.ts";
import { MAX_INT64, MIN_INT64, utf8Len } from "./text.ts";

export const DEC_MAX_DIGITS = 38;
export const DEC_MAX_PLACES = 38;
const DEC_MAX_TEXT = 256;

/**
 * Decimal is an exact decimal in canonical text: no exponent, no trailing
 * zeros, no "-0"; "" is 0. new Decimal(text) is decimal(text): it reads
 * the text and throws an EvaluationError (bad_value) when it is no
 * decimal (or past 38 digits or places), so every Decimal holds a valid
 * one.
 */
export class Decimal {
  readonly s: string;
  constructor(text: string) {
    this.s = decimal(text).s;
  }
  get [BRAND](): "Decimal" {
    return "Decimal";
  }
  toString(): string {
    return this.s === "" ? "0" : String(this.s);
  }
  /** toJSON is the decimal's text, so JSON.stringify never throws. */
  toJSON(): string {
    return this.toString();
  }
  places(): number {
    const i = this.s.indexOf(".");
    return i >= 0 ? this.s.length - i - 1 : 0;
  }
  isInt(): boolean {
    return this.places() === 0;
  }
  parts(): [bigint, number] {
    if (this.s === "") return [0n, 0];
    const i = this.s.indexOf(".");
    if (i < 0) return [BigInt(this.s), 0];
    return [BigInt(this.s.slice(0, i) + this.s.slice(i + 1)), this.s.length - i - 1];
  }
  cmp(e: Decimal): number {
    if (this.s === e.s) return 0;
    const [a, pa] = this.parts();
    const [b, pb] = e.parts();
    const p = Math.max(pa, pb);
    const x = a * 10n ** BigInt(p - pa);
    const y = b * 10n ** BigInt(p - pb);
    return x < y ? -1 : x > y ? 1 : 0;
  }
  /** int64 is the decimal truncated toward zero, or undefined past int64. */
  int64(): bigint | undefined {
    const [c, p] = this.parts();
    const q = c / 10n ** BigInt(p);
    return q < MIN_INT64 || q > MAX_INT64 ? undefined : q;
  }
  /** float64 is the double nearest the decimal. */
  float64(): number {
    return Number(this.toString());
  }
}

/** DecimalError is a decimal that does not read, or past its limits. */
export class DecimalError extends Error {
  /** overflow marks a value past 38 digits or places (scale), not text that is no decimal. */
  readonly overflow: boolean;
  constructor(message: string, overflow = false) {
    super(message);
    this.overflow = overflow;
  }
}

/** canonical is the Decimal of canonical text, unchecked (the runtime's own results). */
function canonical(s: string): Decimal {
  const d = Object.create(Decimal.prototype) as { s: string };
  d.s = s;
  return d as Decimal;
}

function digitsOnly(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 48 || c > 57) return false;
  }
  return true;
}

function atoi(s: string): number | undefined {
  let body = s;
  if (body.startsWith("+") || body.startsWith("-")) body = body.slice(1);
  if (body === "" || !digitsOnly(body)) return undefined;
  return Number(s);
}

/** fromParts is c × 10^-places, canonical; it throws past 38 digits or places. */
export function decFromParts(c0: bigint, places0: number): Decimal {
  let c = c0;
  let places = places0;
  if (c === 0n) return canonical("");
  if (places < 0) {
    c *= 10n ** BigInt(-places);
    places = 0;
  }
  while (places > 0 && c % 10n === 0n) {
    c /= 10n;
    places--;
  }
  const neg = c < 0n;
  let abs = (neg ? -c : c).toString();
  if (abs.length > DEC_MAX_DIGITS || places > DEC_MAX_PLACES) {
    throw new DecimalError("decimal overflow: the exact result needs more than 38 digits", true);
  }
  const sign = neg ? "-" : "";
  if (places === 0) return canonical(sign + abs);
  if (abs.length <= places) abs = "0".repeat(places - abs.length + 1) + abs;
  return canonical(sign + abs.slice(0, abs.length - places) + "." + abs.slice(abs.length - places));
}

/** parseDecimal is evalrt's ParseDecimal: it throws a DecimalError when the text is no decimal. */
export function parseDecimal(text: string): Decimal {
  // Its UTF-16 length bounds its UTF-8 length from below: a long text is
  // refused before it is walked.
  if (text.length > DEC_MAX_TEXT || utf8Len(text) > DEC_MAX_TEXT) throw new DecimalError("not a decimal: it is too long");
  let s = text;
  let neg = false;
  if (s.startsWith("-")) {
    neg = true;
    s = s.slice(1);
  } else if (s.startsWith("+")) s = s.slice(1);
  let mant = s;
  let exp = 0;
  const ei = s.search(/[eE]/);
  if (ei >= 0) {
    mant = s.slice(0, ei);
    const es = s.slice(ei + 1);
    const e = atoi(es);
    if (e === undefined || es.length > 5 || es.startsWith("+-")) throw new DecimalError(`${JSON.stringify(text)} is not a decimal`);
    exp = e;
  }
  let intPart = mant;
  let frac = "";
  const di = mant.indexOf(".");
  if (di >= 0) {
    intPart = mant.slice(0, di);
    frac = mant.slice(di + 1);
  }
  if ((intPart === "" && frac === "") || !digitsOnly(intPart) || !digitsOnly(frac)) {
    throw new DecimalError(`${JSON.stringify(text)} is not a decimal`);
  }
  let c = BigInt("0" + intPart + frac);
  if (neg) c = -c;
  const places = frac.length - exp;
  if (places < -2 * DEC_MAX_DIGITS || places > 4 * DEC_MAX_PLACES) {
    throw new DecimalError("decimal overflow: the exact result needs more than 38 digits", true);
  }
  return decFromParts(c, places);
}

export function decFromInt(i: bigint): Decimal {
  return decFromParts(i, 0);
}

/** decimal reads decimal text as an exact decimal input value (a payload's decimal); it throws an EvaluationError (bad_value) when the text is no decimal. */
export function decimal(text: string): Decimal {
  if (typeof text !== "string") throw badValue("a Decimal is made from its text (a string)");
  try {
    return parseDecimal(text);
  } catch (e) {
    if (e instanceof DecimalError) throw badValue(e.message);
    throw e;
  }
}
