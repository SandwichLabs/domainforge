// The brand each of the runtime's value classes carries: a property keyed
// by one registered symbol, so a value made by another emitted module (or
// another copy of this one) is recognised by what it says it is, then
// read and checked as any input is, never trusted.

/** BRAND is the key of a value class's brand: Symbol.for, the same in every module and realm. */
export const BRAND: unique symbol = Symbol.for("domainforge.eval.brand");

/** Brand names a value class: Decimal, Double, JsonNumber, Timestamp or Duration. */
export type Brand = "Decimal" | "Double" | "JsonNumber" | "Timestamp" | "Duration";

/** brandOf is the brand an object carries, or undefined (reading it may throw, as any property of a caller's object may). */
export function brandOf(v: object): string | undefined {
  const b: unknown = (v as { [BRAND]?: unknown })[BRAND];
  return typeof b === "string" ? b : undefined;
}

/** TimestampValue is a timestamp as the core sees it: the time part's Timestamp (time.ts), never imported by the core. */
export interface TimestampValue {
  readonly [BRAND]: "Timestamp";
  /** ns is the instant: nanoseconds since the Unix epoch. */
  readonly ns: bigint;
  /** off is the fixed offset it was read with, in seconds east of UTC. */
  readonly off: number;
  /** toString is the wire form: UTC, RFC 3339 with nanoseconds as needed. */
  toString(): string;
  /** plus and minus are CEL's + and - with this timestamp on the left (an error value when they do not apply). */
  plus(y: unknown): unknown;
  minus(y: unknown): unknown;
}

/** DurationValue is a duration as the core sees it: the time part's Duration. */
export interface DurationValue {
  readonly [BRAND]: "Duration";
  readonly ns: bigint;
  toString(): string;
  plus(y: unknown): unknown;
  minus(y: unknown): unknown;
  negate(): unknown;
}

/** isTimestamp reports a Timestamp (the core never imports the time part, so it asks the brand). */
export function isTimestamp(v: unknown): v is TimestampValue {
  return typeof v === "object" && v !== null && brandOf(v) === "Timestamp";
}

/** isDuration reports a Duration. */
export function isDuration(v: unknown): v is DurationValue {
  return typeof v === "object" && v !== null && brandOf(v) === "Duration";
}

/**
 * EvaluationError is a call or a value refused, with its kind: a state
 * over the payload limits or one that is no mapping (checkObject), or a
 * value class given what it cannot hold (new Decimal, new Double, new
 * JsonNumber, decimal: bad_value).
 */
export class EvaluationError extends Error {
  readonly kind: string;
  constructor(e: { readonly kind: string; readonly message: string }) {
    super(e.message);
    this.kind = e.kind;
  }
}

/** badValue is an EvaluationError of kind bad_value. */
export function badValue(message: string): EvaluationError {
  return new EvaluationError({ kind: "bad_value", message });
}
