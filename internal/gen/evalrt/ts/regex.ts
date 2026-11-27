// The regex part (parts.ts): matches, as a Pike VM over the program
// generation compiled the pattern to with Go's regexp/syntax (evalrt's
// regex.go is the same VM): a thread from the start at every position, the
// end included, all threads stepping together over each code point, never
// backtracking, so linear in the input times the program. Case folding is
// written into the program as rune ranges. A bundle without matches has
// no use for it.

import { guardedOverload, type Matcher, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { MAX_TEXT } from "./expr.ts";
import { utf8Len } from "./text.ts";
import { errorf, KindUnsupported } from "./value.ts";

export const MAX_REGEX_INSTS = 4096;
export const MAX_REGEX_RANGES = 16384;

const reAlt = 0;
const reAltMatch = 1;
const reCapture = 2;
const reEmptyWidth = 3;
const reMatch = 4;
const reFail = 5;
const reNop = 6;
const reRune = 7;
const reRune1 = 8;
const reRuneAny = 9;
const reRuneAnyNotNL = 10;
const maxRune = 0x10ffff;

type Prog = readonly (readonly number[])[];

/** checkProg is evalrt's CheckRegexProg: "" when the program loads, else why not. */
export function checkProg(text: string, err: string, start: number, prog: Prog): string {
  if (utf8Len(text) > MAX_TEXT) return `a pattern longer than ${MAX_TEXT} bytes`;
  if (err !== "") return prog.length > 0 || start !== 0 || utf8Len(err) > MAX_TEXT ? "a pattern with an error and a program" : "";
  const n = prog.length;
  if (n === 0 || n > MAX_REGEX_INSTS) return `a pattern's program has ${n} instructions (1 to ${MAX_REGEX_INSTS})`;
  if (start < 0 || start >= n) return "a pattern's program starts outside it";
  const target = (t: number) => t >= 0 && t < n;
  const rune = (r: number) => r >= 0 && r <= maxRune;
  let ranges = 0;
  for (let i = 0; i < n; i++) {
    const ins = prog[i] as readonly number[];
    if (ins.length < 3) return `instruction ${i} is short`;
    const [op, out, arg] = ins as [number, number, number];
    const runes = ins.slice(3);
    switch (op) {
      case reAlt:
      case reAltMatch:
        if (!target(out) || !target(arg) || runes.length > 0) return `instruction ${i}: a fork outside the program`;
        break;
      case reCapture:
      case reNop:
      case reRuneAny:
      case reRuneAnyNotNL:
        if (!target(out) || runes.length > 0) return `instruction ${i}: a target outside the program`;
        break;
      case reEmptyWidth:
        if (!target(out) || arg < 0 || arg > 63 || runes.length > 0) return `instruction ${i}: an empty-width test out of range`;
        break;
      case reMatch:
      case reFail:
        if (runes.length > 0) return `instruction ${i}: runes on a match or fail`;
        break;
      case reRune1:
        if (!target(out) || runes.length !== 1 || !rune(runes[0] as number)) return `instruction ${i}: a one-rune test without one rune`;
        break;
      case reRune:
        // no ranges at all is an empty class: valid RE2, a rune test that never holds
        if (!target(out) || runes.length % 2 !== 0) return `instruction ${i}: rune ranges that are not pairs`;
        for (let j = 0; j < runes.length; j += 2) {
          const lo = runes[j] as number;
          const hi = runes[j + 1] as number;
          if (!rune(lo) || !rune(hi) || lo > hi || (j > 0 && lo <= (runes[j - 1] as number))) return `instruction ${i}: rune ranges out of order`;
        }
        ranges += runes.length / 2;
        break;
      default:
        return `instruction ${i}: op ${op}`;
    }
  }
  if (ranges > MAX_REGEX_RANGES) return `a pattern's program has more than ${MAX_REGEX_RANGES} rune ranges`;
  return "";
}

const emptyBeginLine = 1;
const emptyEndLine = 2;
const emptyBeginText = 4;
const emptyEndText = 8;
const emptyWordBoundary = 16;
const emptyNoWordBoundary = 32;

function isWordChar(r: number): boolean {
  return (r >= 0x61 && r <= 0x7a) || (r >= 0x41 && r <= 0x5a) || (r >= 0x30 && r <= 0x39) || r === 0x5f;
}

/** emptyContext is syntax.EmptyOpContext: the conditions between r1 and r2 (-1 before and after the text). */
function emptyContext(r1: number, r2: number): number {
  let op = emptyNoWordBoundary;
  if (r1 < 0) op |= emptyBeginText | emptyBeginLine;
  if (r1 === 10) op |= emptyBeginLine;
  if (r2 < 0) op |= emptyEndText | emptyEndLine;
  if (r2 === 10) op |= emptyEndLine;
  if (isWordChar(r1) !== isWordChar(r2)) op ^= emptyWordBoundary | emptyNoWordBoundary;
  return op;
}

function runeMatches(ins: readonly number[], r: number): boolean {
  switch (ins[0]) {
    case reRune1:
      return r === ins[3];
    case reRune: {
      let lo = 0;
      let hi = (ins.length - 3) / 2;
      while (lo < hi) {
        const m = lo + ((hi - lo) >> 1);
        if (r < (ins[3 + 2 * m] as number)) hi = m;
        else if (r > (ins[4 + 2 * m] as number)) lo = m + 1;
        else return true;
      }
      return false;
    }
    case reRuneAny:
      return true;
    case reRuneAnyNotNL:
      return r !== 10;
  }
  return false;
}

/** Queue is a sparse set of instructions, in the order added. */
class Queue {
  readonly sparse: Int32Array;
  readonly dense: Int32Array;
  n = 0;
  constructor(size: number) {
    this.sparse = new Int32Array(size);
    this.dense = new Int32Array(size);
  }
  has(pc: number): boolean {
    const i = this.sparse[pc] as number;
    return i < this.n && this.dense[i] === pc;
  }
  insert(pc: number): void {
    this.sparse[pc] = this.n;
    this.dense[this.n++] = pc;
  }
}

/** Match is matchProgram's result: whether the program matched, and its visits (the threads it added). */
export type Match = { readonly matched: boolean; readonly visits: number };

/**
 * matchProgram reports whether the program matches anywhere in s, counting its visits: the threads it adds (each
 * instruction entered at a position, at most once a position), as evalrt's pikeMatch counts them. Past limit it stops
 * at the end of the position (not matched, and the count so far). Code points are read one at a time, so a match near
 * the start reads no further.
 */
export function matchProgram(start: number, prog: Prog, s: string, limit: number): Match {
  let cur = new Queue(prog.length);
  let next = new Queue(prog.length);
  const stack: number[] = [];
  let visits = 0;
  const add = (q: Queue, pc0: number, flag: number): boolean => {
    stack.length = 0;
    stack.push(pc0);
    while (stack.length > 0) {
      const pc = stack.pop() as number;
      if (q.has(pc)) continue;
      q.insert(pc);
      visits++;
      const ins = prog[pc] as readonly number[];
      switch (ins[0]) {
        case reAlt:
        case reAltMatch:
          stack.push(ins[2] as number, ins[1] as number);
          break;
        case reCapture:
        case reNop:
          stack.push(ins[1] as number);
          break;
        case reEmptyWidth:
          if (((ins[2] as number) & ~flag) === 0) stack.push(ins[1] as number);
          break;
        case reMatch:
          return true;
      }
    }
    return false;
  };
  const at = (i: number): number => (i < s.length ? (s.codePointAt(i) as number) : -1);
  const width = (r: number): number => (r > 0xffff ? 2 : 1);
  let prev = -1;
  let i = 0;
  let r = at(0);
  for (;;) {
    if (add(cur, start, emptyContext(prev, r))) return { matched: true, visits };
    if (r < 0) return { matched: false, visits };
    const j = i + width(r);
    const r2 = at(j);
    const flag = emptyContext(r, r2);
    next.n = 0;
    for (let k = 0; k < cur.n; k++) {
      const ins = prog[cur.dense[k] as number] as readonly number[];
      if (runeMatches(ins, r) && add(next, ins[1] as number, flag)) return { matched: true, visits };
    }
    if (visits > limit) return { matched: false, visits };
    [cur, next] = [next, cur];
    prev = r;
    i = j;
    r = r2;
  }
}

function compile(text: string, err: string, start: number, prog: Prog): Matcher | string {
  const why = checkProg(text, err, start, prog);
  if (why !== "") return why;
  return { err, match: (s: string, limit: number) => matchProgram(start, prog, s, limit) };
}

const notLiteral = () => errorf(KindUnsupported, "matches with a pattern that is not a literal");
const overloads: Overload[] = [guardedOverload("matches", notLiteral, "string", "string"), guardedOverload("matches_string", notLiteral, "string", "string")];

/** regexPart is the regex part, for load. */
export const regexPart: Part = { name: "regex", overloads, regex: { compile } };
