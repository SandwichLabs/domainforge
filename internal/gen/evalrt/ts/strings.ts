// The strings part (parts.ts): cel-go's strings extension (ext/strings.go),
// as evalrt's ext.go ports it, over code points, with its charges: the
// receiver's scan (bytes ÷ 16) before the call and, with more than one
// argument, what it returns. A bundle that calls none of it has no use
// for it.

import { guardedMetered, type Args, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { utf8Len } from "./text.ts";
import { costly, errorf, KindIndex, scanText, type EvalErr, type Meter, type Value } from "./value.ts";

const outOfRange = (i: bigint | number) => errorf(KindIndex, `index out of range: ${i}`);

function ext(id: string, fn: (a: Args) => Value, ...kinds: string[]): Overload {
  return guardedMetered(
    id,
    (r: Meter, a: Args) => {
      if (scanText(r, a[0] as string)) return costly();
      const v = fn(a);
      if (a.length > 1) {
        const n = typeof v === "string" ? utf8Len(v) : Array.isArray(v) ? v.length : 0;
        if (r.charge(n)) return costly();
      }
      return v;
    },
    ...kinds,
  );
}

function search(id: string, fn: (a: Args) => Value, ...kinds: string[]): Overload {
  return guardedMetered(
    id,
    (r: Meter, a: Args) => {
      const s = a[0] as string;
      const t = a[1] as string;
      if (r.charge(Math.floor((utf8Len(s) * Math.max(1, utf8Len(t))) / 16))) return costly();
      return fn(a);
    },
    ...kinds,
  );
}

const runes = (s: string): string[] => Array.from(s);

/** int is a Go int's value of an int64 (64-bit Go: the same). */
const int = (b: bigint): number => (b > BigInt(Number.MAX_SAFE_INTEGER) ? Infinity : b < BigInt(Number.MIN_SAFE_INTEGER) ? -Infinity : Number(b));

function charAt(str: string, ind: bigint): Value {
  const i = int(ind);
  const rs = runes(str);
  if (i < 0 || i > rs.length) return outOfRange(ind);
  if (i === rs.length) return "";
  return rs[i] as string;
}

function matchAt(rs: string[], sub: string[], i: number): boolean {
  for (let j = 0; j < sub.length; j++) if (rs[i + j] !== sub[j]) return false;
  return true;
}

function indexOfOffset(str: string, substr: string, offset: bigint): Value {
  const off = int(offset);
  if (off < 0) return outOfRange(offset);
  const rs = runes(str);
  if (substr === "") return off > rs.length ? BigInt(rs.length) : offset;
  const sub = runes(substr);
  if (off >= rs.length) return -1n;
  for (let i = off; i < rs.length - (sub.length - 1); i++) if (matchAt(rs, sub, i)) return BigInt(i);
  return -1n;
}

function lastIndexOf(str: string, substr: string): Value {
  const rs = runes(str);
  if (substr === "") return BigInt(rs.length);
  if (utf8Len(str) < utf8Len(substr)) return -1n;
  return lastIndexOfOffset(str, substr, BigInt(rs.length - 1));
}

function lastIndexOfOffset(str: string, substr: string, offset: bigint): Value {
  let off = int(offset);
  if (off < 0) return outOfRange(offset);
  const rs = runes(str);
  if (substr === "") return off > rs.length ? BigInt(rs.length) : offset;
  const sub = runes(substr);
  if (off >= rs.length) return -1n;
  if (off > rs.length - sub.length) off = rs.length - sub.length;
  for (let i = off; i >= 0; i--) if (matchAt(rs, sub, i)) return BigInt(i);
  return -1n;
}

function mapASCII(str: string, lower: boolean): string {
  let out = "";
  for (const c of str) {
    const r = c.codePointAt(0) as number;
    if (lower && r >= 0x41 && r <= 0x5a) out += String.fromCharCode(r + 32);
    else if (!lower && r >= 0x61 && r <= 0x7a) out += String.fromCharCode(r - 32);
    else out += c;
  }
  return out;
}

/** split is Go's strings.SplitN (n < 0: every part). */
function split(s: string, sep: string, n: number): string[] {
  if (n === 0) return [];
  if (sep === "") {
    const rs = runes(s);
    if (n < 0 || n > rs.length) n = rs.length;
    const out = rs.slice(0, Math.max(0, n - 1));
    if (n > 0) out.push(rs.slice(n - 1).join(""));
    return out;
  }
  const out: string[] = [];
  while (n < 0 || out.length < n - 1) {
    const m = s.indexOf(sep);
    if (m < 0) break;
    out.push(s.slice(0, m));
    s = s.slice(m + sep.length);
  }
  out.push(s);
  return out;
}

function substr(str: string, start: bigint): Value {
  const rs = runes(str);
  const i = int(start);
  if (i < 0 || i > rs.length) return outOfRange(start);
  return rs.slice(i).join("");
}

function substrRange(str: string, start: bigint, end: bigint): Value {
  const rs = runes(str);
  if (start > end) return errorf(KindIndex, `invalid substring range. start: ${start}, end: ${end}`);
  const i = int(start);
  const j = int(end);
  if (i < 0 || i > rs.length) return outOfRange(start);
  if (j < 0 || j > rs.length) return outOfRange(end);
  return rs.slice(i, j).join("");
}

/** isSpace is Go's unicode.IsSpace. */
function isSpace(r: number): boolean {
  return (
    (r >= 0x09 && r <= 0x0d) ||
    r === 0x20 ||
    r === 0x85 ||
    r === 0xa0 ||
    r === 0x1680 ||
    (r >= 0x2000 && r <= 0x200a) ||
    r === 0x2028 ||
    r === 0x2029 ||
    r === 0x202f ||
    r === 0x205f ||
    r === 0x3000
  );
}

function trimSpace(s: string): string {
  const rs = runes(s);
  let i = 0;
  let j = rs.length;
  while (i < j && isSpace((rs[i] as string).codePointAt(0) as number)) i++;
  while (j > i && isSpace((rs[j - 1] as string).codePointAt(0) as number)) j--;
  return rs.slice(i, j).join("");
}

const quoteEscapes = new Map<string, string>([
  ["\u0007", "\\a"],
  ["\b", "\\b"],
  ["\f", "\\f"],
  ["\n", "\\n"],
  ["\r", "\\r"],
  ["\t", "\\t"],
  ["\v", "\\v"],
  ["\\", "\\\\"],
  ['"', '\\"'],
]);

function quote(s: string): string {
  let out = '"';
  for (const c of s) out += quoteEscapes.get(c) ?? c;
  return out + '"';
}

const str = (a: Args, i: number) => a[i] as string;
const num = (a: Args, i: number) => a[i] as bigint;
const list = (xs: string[]): Value => xs;
const res = (v: Value | EvalErr): Value => v;

const overloads: Overload[] = [
  ext("string_char_at_int", (a) => charAt(str(a, 0), num(a, 1)), "string", "int"),
  search("string_index_of_string", (a) => indexOfOffset(str(a, 0), str(a, 1), 0n), "string", "string"),
  search("string_index_of_string_int", (a) => indexOfOffset(str(a, 0), str(a, 1), num(a, 2)), "string", "string", "int"),
  search("string_last_index_of_string", (a) => lastIndexOf(str(a, 0), str(a, 1)), "string", "string"),
  search("string_last_index_of_string_int", (a) => lastIndexOfOffset(str(a, 0), str(a, 1), num(a, 2)), "string", "string", "int"),
  ext("string_lower_ascii", (a) => mapASCII(str(a, 0), true), "string"),
  ext("string_upper_ascii", (a) => mapASCII(str(a, 0), false), "string"),
  ext("string_split_string", (a) => list(split(str(a, 0), str(a, 1), -1)), "string", "string"),
  ext("string_split_string_int", (a) => list(split(str(a, 0), str(a, 1), int(num(a, 2)))), "string", "string", "int"),
  ext("string_substring_int", (a) => res(substr(str(a, 0), num(a, 1))), "string", "int"),
  ext("string_substring_int_int", (a) => res(substrRange(str(a, 0), num(a, 1), num(a, 2))), "string", "int", "int"),
  ext("string_trim", (a) => trimSpace(str(a, 0)), "string"),
  ext("string_reverse", (a) => runes(str(a, 0)).reverse().join(""), "string"),
  ext("strings_quote", (a) => quote(str(a, 0)), "string"),
];

/** stringsPart is the strings part, for load. */
export const stringsPart: Part = { name: "strings", overloads };
