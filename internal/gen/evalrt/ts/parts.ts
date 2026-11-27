// The runtime's optional parts: what a bundle needs only when it uses
// timestamps or durations (time.ts), decimal fields (decfield.ts),
// string-to-double conversion (strconv.ts), the strings, math or lists
// extensions (strings.ts, math.ts, lists.ts) or matches (regex.ts), or has
// machines (machine.ts: step and simulate, imported by index.ts only). The generator writes a part
// only when the bundle uses it, and index.ts hands the parts it wrote to
// load; the core never imports a part, so a module without one has none
// of its code. A document that needs a part the module lacks is refused
// when it loads (a LoadError naming the part), and an overload a part
// would add is, without it, one this runtime does not implement
// (unsupported), as any other.

import type { DurationValue, TimestampValue } from "./brand.ts";
import type { Matcher, Overload } from "./expr.ts";
import type { DocType, P } from "./payload.ts";
import type { EvalErr, Value } from "./value.ts";

/** TimeHooks are the time part's parsers (Go's time.Parse and time.ParseDuration). */
export type TimeHooks = {
  parseDateTime(s: string): TimestampValue | undefined;
  parseRFC3339Nano(s: string): TimestampValue | undefined;
  parseDuration(s: string): DurationValue | undefined;
  duration(ns: bigint): DurationValue;
  isMidnight(t: TimestampValue): boolean;
};

/** DecimalHooks are the decimal part's conversion of a payload value to a decimal field (Scope.Coerce's). */
export type DecimalHooks = {
  coerce(t: DocType, v: P, path: string): Value | EvalErr;
};

/** RegexHooks are the regex part's: a matches call's pattern compiled (its program checked), or why it is refused. */
export type RegexHooks = {
  compile(text: string, err: string, start: number, prog: readonly (readonly number[])[]): Matcher | string;
};

/** Part is one optional part: its name, the overloads it adds, its hooks. */
export type Part = {
  readonly name: "time" | "decimal" | "float" | "machine" | "flow" | "strings" | "math" | "lists" | "regex";
  readonly overloads: readonly Overload[];
  readonly time?: TimeHooks;
  readonly decimal?: DecimalHooks;
  readonly regex?: RegexHooks;
};

/** Parts are the parts a load was given, merged. */
export type Parts = {
  readonly names: ReadonlySet<string>;
  readonly overloads: ReadonlyMap<string, Overload>;
  readonly time: TimeHooks | undefined;
  readonly decimal: DecimalHooks | undefined;
  readonly regex: RegexHooks | undefined;
};

/** mergeParts merges parts; a later part's overload of an ID replaces an earlier one. */
export function mergeParts(parts: readonly Part[]): Parts {
  const names = new Set<string>();
  const overloads = new Map<string, Overload>();
  let time: TimeHooks | undefined;
  let decimal: DecimalHooks | undefined;
  let regex: RegexHooks | undefined;
  for (const p of parts) {
    names.add(p.name);
    for (const o of p.overloads) overloads.set(o.id, o);
    if (p.time !== undefined) time = p.time;
    if (p.decimal !== undefined) decimal = p.decimal;
    if (p.regex !== undefined) regex = p.regex;
  }
  return { names, overloads, time, decimal, regex };
}
