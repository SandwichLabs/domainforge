// JSON as Go's encoding/json reads it, for the bundle document and for a
// caller's JSON text: a reader that keeps each number's text and each
// value's source, reads a lone surrogate escape as U+FFFD, and nests at
// most 10000 levels (the scanner's limit); and a decoder into a declared
// shape with Go's rules (keys matched exactly, then case-folded; unknown
// keys refused; null into a scalar or a struct leaves it; a repeated key
// decodes into what the first one set).

import { wellFormed } from "./text.ts";
import { JsonNumber } from "./payload.ts";

export type JNode =
  | { t: "obj"; entries: [string, JNode][]; raw: string }
  | { t: "arr"; items: JNode[]; raw: string }
  | { t: "str"; v: string; raw: string }
  | { t: "num"; text: string; raw: string }
  | { t: "bool"; v: boolean; raw: string }
  | { t: "null"; raw: string };

export class JSONError extends Error {}

const maxNesting = 10000;

function isWS(c: number): boolean {
  return c === 32 || c === 9 || c === 10 || c === 13;
}

function hex4(s: string, i: number): number {
  if (i + 4 > s.length) return -1;
  let n = 0;
  for (let k = 0; k < 4; k++) {
    const c = s.charCodeAt(i + k);
    let d: number;
    if (c >= 48 && c <= 57) d = c - 48;
    else if (c >= 97 && c <= 102) d = c - 87;
    else if (c >= 65 && c <= 70) d = c - 55;
    else return -1;
    n = n * 16 + d;
  }
  return n;
}

type Frame = { node: { t: "obj"; entries: [string, JNode][]; raw: string } | { t: "arr"; items: JNode[]; raw: string }; start: number; key: string | undefined };

/**
 * readValue reads one JSON value from s at offset i (whitespace before it
 * skipped): the value and the offset after it. It throws a JSONError on
 * a syntax error or past the nesting limit.
 */
export function readValue(s: string, i0: number): [JNode, number] {
  let i = i0;
  const stack: Frame[] = [];
  const ws = () => {
    while (i < s.length && isWS(s.charCodeAt(i))) i++;
  };
  const fail = (what: string): never => {
    throw new JSONError(`invalid JSON at offset ${i}: ${what}`);
  };
  const str = (): string => {
    // s.charAt(i) is the opening quote.
    i++;
    let out = "";
    let from = i;
    for (;;) {
      if (i >= s.length) fail("unterminated string");
      const c = s.charCodeAt(i);
      if (c === 34) {
        out += s.slice(from, i);
        i++;
        return wellFormed(out);
      }
      if (c < 0x20) fail("a control character in a string");
      if (c !== 92) {
        i++;
        continue;
      }
      out += s.slice(from, i);
      const e = s.charAt(i + 1);
      switch (e) {
        case '"':
        case "\\":
        case "/":
          out += e;
          i += 2;
          break;
        case "b":
          out += "\b";
          i += 2;
          break;
        case "f":
          out += "\f";
          i += 2;
          break;
        case "n":
          out += "\n";
          i += 2;
          break;
        case "r":
          out += "\r";
          i += 2;
          break;
        case "t":
          out += "\t";
          i += 2;
          break;
        case "u": {
          const r = hex4(s, i + 2);
          if (r < 0) fail("a bad \\u escape");
          i += 6;
          if (r >= 0xd800 && r < 0xe000) {
            // A surrogate: a pair with the next escape, else U+FFFD (the
            // next escape read on its own).
            const r2 = s.charAt(i) === "\\" && s.charAt(i + 1) === "u" ? hex4(s, i + 2) : -1;
            if (r < 0xdc00 && r2 >= 0xdc00 && r2 < 0xe000) {
              out += String.fromCharCode(r, r2);
              i += 6;
            } else out += "�";
          } else out += String.fromCharCode(r);
          break;
        }
        default:
          fail("a bad escape");
      }
      from = i;
    }
  };
  const num = (): string => {
    const start = i;
    if (s.charAt(i) === "-") i++;
    if (s.charAt(i) === "0") i++;
    else if (s.charAt(i) >= "1" && s.charAt(i) <= "9") while (s.charAt(i) >= "0" && s.charAt(i) <= "9") i++;
    else fail("a bad number");
    if (s.charAt(i) === ".") {
      i++;
      if (!(s.charAt(i) >= "0" && s.charAt(i) <= "9")) fail("a bad number");
      while (s.charAt(i) >= "0" && s.charAt(i) <= "9") i++;
    }
    if (s.charAt(i) === "e" || s.charAt(i) === "E") {
      i++;
      if (s.charAt(i) === "+" || s.charAt(i) === "-") i++;
      if (!(s.charAt(i) >= "0" && s.charAt(i) <= "9")) fail("a bad number");
      while (s.charAt(i) >= "0" && s.charAt(i) <= "9") i++;
    }
    return s.slice(start, i);
  };
  let result: JNode | undefined;
  const put = (n: JNode) => {
    const top = stack[stack.length - 1];
    if (top === undefined) result = n;
    else if (top.node.t === "arr") top.node.items.push(n);
    else top.node.entries.push([top.key as string, n]);
  };
  for (;;) {
    // A value is expected.
    ws();
    if (i >= s.length) fail("unexpected end of input");
    const top = stack[stack.length - 1];
    if (top !== undefined && top.node.t === "obj") {
      if (s.charAt(i) !== '"') fail("an object key is not a string");
      top.key = str();
      ws();
      if (s.charAt(i) !== ":") fail("no colon after an object key");
      i++;
      ws();
      if (i >= s.length) fail("unexpected end of input");
    }
    const c = s.charAt(i);
    const start = i;
    let opened = false;
    if (c === "{" || c === "[") {
      if (stack.length + 1 > maxNesting) fail("exceeded max depth");
      i++;
      const node: Frame["node"] = c === "{" ? { t: "obj", entries: [], raw: "" } : { t: "arr", items: [], raw: "" };
      put(node);
      stack.push({ node, start, key: undefined });
      ws();
      if (s.charAt(i) === (c === "{" ? "}" : "]")) {
        i++;
        stack.pop();
        node.raw = s.slice(start, i);
      } else opened = true;
    } else if (c === '"') {
      const v = str();
      put({ t: "str", v, raw: s.slice(start, i) });
    } else if (c === "-" || (c >= "0" && c <= "9")) {
      const text = num();
      put({ t: "num", text, raw: text });
    } else if (s.startsWith("true", i)) {
      i += 4;
      put({ t: "bool", v: true, raw: "true" });
    } else if (s.startsWith("false", i)) {
      i += 5;
      put({ t: "bool", v: false, raw: "false" });
    } else if (s.startsWith("null", i)) {
      i += 4;
      put({ t: "null", raw: "null" });
    } else fail("an unexpected character");
    if (opened) continue;
    // After a value: a comma, or closing brackets.
    for (;;) {
      const f = stack[stack.length - 1];
      if (f === undefined) return [result as JNode, i];
      ws();
      if (s.charAt(i) === ",") {
        i++;
        break;
      }
      const close = f.node.t === "obj" ? "}" : "]";
      if (s.charAt(i) !== close) fail("expected , or a closing bracket");
      i++;
      f.node.raw = s.slice(f.start, i);
      stack.pop();
    }
  }
}

/** parseJSON reads s as one JSON value with nothing but whitespace after it. */
export function parseJSON(s: string): JNode {
  let i = 0;
  while (i < s.length && isWS(s.charCodeAt(i))) i++;
  const [n, end] = readValue(s, i);
  let j = end;
  while (j < s.length && isWS(s.charCodeAt(j))) j++;
  if (j !== s.length) throw new JSONError(`invalid JSON at offset ${j}: text after the value`);
  return n;
}

/**
 * readJSON reads JSON text as a payload input the way Go reads it with
 * UseNumber: each number a JsonNumber (an int when whole and within
 * int64, else an exact decimal), a repeated key the last one.
 */
export function readJSON(text: string): unknown {
  return toInput(parseJSON(text), 0);
}

function toInput(n: JNode, depth: number): unknown {
  if (depth > 40) {
    // Deeper than a payload may nest (it is refused as too deep when it
    // is read): what is below is not converted.
    return deepMarker(41);
  }
  switch (n.t) {
    case "null":
      return null;
    case "bool":
      return n.v;
    case "str":
      return n.v;
    case "num":
      return new JsonNumber(n.text);
    case "arr":
      return n.items.map((x) => toInput(x, depth + 1));
    case "obj": {
      const o: Record<string, unknown> = {};
      for (const [k, v] of n.entries) Object.defineProperty(o, k, { value: toInput(v, depth + 1), enumerable: true, writable: true, configurable: true });
      return o;
    }
  }
}

function deepMarker(n: number): unknown {
  let v: unknown = null;
  for (let i = 0; i < n; i++) v = [v];
  return v;
}

/** foldKey is encoding/json's foldName for the bundle's keys: ASCII letters upper-cased, the Kelvin sign as K and the long s as S. */
export function foldKey(k: string): string {
  let out = "";
  for (const ch of k) {
    if (ch === "K") out += "K";
    else if (ch === "ſ") out += "S";
    else {
      const c = ch.charCodeAt(0);
      out += c >= 97 && c <= 122 && ch.length === 1 ? String.fromCharCode(c - 32) : ch;
    }
  }
  return out;
}

// Shapes: what a document's values decode into, with Go's rules.

export type Shape =
  | { k: "string" }
  | { k: "bool" }
  | { k: "int" }
  | { k: "raw" }
  | { k: "ptr"; to: () => Shape }
  | { k: "slice"; of: () => Shape }
  | { k: "struct"; fields: [string, () => Shape][] };

/** GoSlice is a slice as Go decodes into it: its backing array (whose capacity outlives a shorter decode) and its length; null is nil. */
export class GoSlice {
  arr: unknown[];
  len: number;
  constructor(arr: unknown[], len: number) {
    this.arr = arr;
    this.len = len;
  }
  items(): unknown[] {
    return this.arr.slice(0, this.len);
  }
}

/** Raw is a RawMessage: the value's source and its node; undefined when the key was absent. */
export type Raw = { raw: string; node: JNode } | undefined;

export function zero(sh: Shape): unknown {
  switch (sh.k) {
    case "string":
      return "";
    case "bool":
      return false;
    case "int":
      return 0;
    case "raw":
      return undefined;
    case "ptr":
    case "slice":
      return null;
    case "struct": {
      const o = new Map<string, unknown>();
      for (const [name, f] of sh.fields) o.set(name, zero(f()));
      return o;
    }
  }
}

const DEEP = Symbol("deep");

/**
 * decode decodes n into the shape sh over the value existing, as Go's
 * decoder does; it throws a JSONError on a value of the wrong type or an
 * unknown key. Below 600 levels of the same pointer chain a value is
 * only checked, not kept: what reads it (a node past 512 levels, a type
 * past 64) refuses it anyway.
 */
export function decode(sh: Shape, n: JNode, existing: unknown, depth: number): unknown {
  if (depth > 600) {
    checkShape(sh, n);
    return DEEP;
  }
  const wrong = (): never => {
    throw new JSONError(`cannot decode a JSON ${n.t} into a ${sh.k}`);
  };
  switch (sh.k) {
    case "string":
      if (n.t === "null") return existing;
      if (n.t !== "str") wrong();
      return (n as { v: string }).v;
    case "bool":
      if (n.t === "null") return existing;
      if (n.t !== "bool") wrong();
      return (n as { v: boolean }).v;
    case "int": {
      if (n.t === "null") return existing;
      if (n.t !== "num") wrong();
      const text = (n as { text: string }).text;
      if (!/^-?[0-9]+$/.test(text)) wrong();
      const v = BigInt(text);
      if (v < -9223372036854775808n || v > 9223372036854775807n) wrong();
      return Number(v);
    }
    case "raw":
      return { raw: n.raw, node: n };
    case "ptr": {
      if (n.t === "null") return null;
      const to = sh.to();
      const cur = existing === null || existing === undefined || existing === DEEP ? zero(to) : existing;
      return decode(to, n, cur, to.k === "struct" ? depth + 1 : depth);
    }
    case "slice": {
      if (n.t === "null") return null;
      if (n.t !== "arr") wrong();
      const items = (n as { items: JNode[] }).items;
      if (items.length === 0) return new GoSlice([], 0);
      const of = sh.of();
      const s = existing instanceof GoSlice ? existing : new GoSlice([], 0);
      let i = 0;
      for (const it of items) {
        if (i >= s.arr.length) s.arr.push(zero(of));
        if (i >= s.len) s.len = i + 1;
        s.arr[i] = decode(of, it, s.arr[i], depth);
        i++;
      }
      if (i < s.len) s.len = i;
      return s;
    }
    case "struct": {
      if (n.t === "null") return existing;
      if (n.t !== "obj") wrong();
      const o = existing as Map<string, unknown>;
      for (const [key, v] of (n as { entries: [string, JNode][] }).entries) {
        let f = sh.fields.find(([name]) => name === key);
        if (f === undefined) {
          const fk = foldKey(key);
          f = sh.fields.find(([name]) => foldKey(name) === fk);
        }
        if (f === undefined) throw new JSONError(`unknown field ${JSON.stringify(key)}`);
        o.set(f[0], decode(f[1](), v, o.get(f[0]), depth));
      }
      return o;
    }
  }
}

/** checkShape checks that n decodes into sh, without keeping it (iterative: any depth). */
function checkShape(sh0: Shape, n0: JNode): void {
  const work: [Shape, JNode][] = [[sh0, n0]];
  while (work.length > 0) {
    const [sh, n] = work.pop() as [Shape, JNode];
    const wrong = (): never => {
      throw new JSONError(`cannot decode a JSON ${n.t} into a ${sh.k}`);
    };
    if (n.t === "null" || sh.k === "raw") continue;
    switch (sh.k) {
      case "string":
        if (n.t !== "str") wrong();
        break;
      case "bool":
        if (n.t !== "bool") wrong();
        break;
      case "int": {
        if (n.t !== "num" || !/^-?[0-9]+$/.test(n.text)) wrong();
        const v = BigInt((n as { text: string }).text);
        if (v < -9223372036854775808n || v > 9223372036854775807n) wrong();
        break;
      }
      case "ptr":
        work.push([sh.to(), n]);
        break;
      case "slice":
        if (n.t !== "arr") wrong();
        for (const it of (n as { items: JNode[] }).items) work.push([sh.of(), it]);
        break;
      case "struct":
        if (n.t !== "obj") wrong();
        for (const [key, v] of (n as { entries: [string, JNode][] }).entries) {
          let f = sh.fields.find(([name]) => name === key);
          if (f === undefined) {
            const fk = foldKey(key);
            f = sh.fields.find(([name]) => foldKey(name) === fk);
          }
          if (f === undefined) throw new JSONError(`unknown field ${JSON.stringify(key)}`);
          work.push([f[1](), v]);
        }
        break;
    }
  }
}

/** isDeep reports a value decode only checked. */
export function isDeep(v: unknown): boolean {
  return v === DEEP;
}
