// The lists part (parts.ts): cel-go's lists extension (ext/lists.go) and
// DomainForge's sum, as evalrt's ext.go ports them, with sort's copy of
// Go's sort.Slice (evalrt's sort.go: pdqsort_func of Go 1.27), so ties come
// out in Go's order and each comparison is charged alike. A bundle that
// calls none of it has no use for it.

import { guardedMetered, metereds, opAdd, type Args, type Overload } from "./expr.ts";
import type { Part } from "./parts.ts";
import { celEqual, comparable, compare, costly, eqTrue, errorf, isErr, KindIndex, KindNoOverload, KindRange, noOverload, scanPair, typeName, valEqual, type Meter, type Value } from "./value.ts";

// The copy of sort.Slice.

type LessSwap = { less(i: number, j: number): boolean; swap(i: number, j: number): void };

function bitsLen(n: number): number {
  let l = 0;
  while (n > 0) {
    l++;
    n = Math.floor(n / 2);
  }
  return l;
}

/** pdqSlice sorts n elements as sort.Slice does. */
export function pdqSlice(n: number, data: LessSwap): void {
  pdqsort(data, 0, n, bitsLen(n));
}

function insertionSort(data: LessSwap, a: number, b: number): void {
  for (let i = a + 1; i < b; i++) for (let j = i; j > a && data.less(j, j - 1); j--) data.swap(j, j - 1);
}

function siftDown(data: LessSwap, lo: number, hi: number, first: number): void {
  let root = lo;
  for (;;) {
    let child = 2 * root + 1;
    if (child >= hi) break;
    if (child + 1 < hi && data.less(first + child, first + child + 1)) child++;
    if (!data.less(first + root, first + child)) return;
    data.swap(first + root, first + child);
    root = child;
  }
}

function heapSort(data: LessSwap, a: number, b: number): void {
  const first = a;
  const lo = 0;
  const hi = b - a;
  for (let i = Math.floor((hi - 1) / 2); i >= 0; i--) siftDown(data, i, hi, first);
  for (let i = hi - 1; i >= 0; i--) {
    data.swap(first, first + i);
    siftDown(data, lo, i, first);
  }
}

const unknownHint = 0;
const increasingHint = 1;
const decreasingHint = 2;

function pdqsort(data: LessSwap, a: number, b: number, limit: number): void {
  const maxInsertion = 12;
  let wasBalanced = true;
  let wasPartitioned = true;
  for (;;) {
    const length = b - a;
    if (length <= maxInsertion) {
      insertionSort(data, a, b);
      return;
    }
    if (limit === 0) {
      heapSort(data, a, b);
      return;
    }
    if (!wasBalanced) {
      breakPatterns(data, a, b);
      limit--;
    }
    let [pivot, hint] = choosePivot(data, a, b);
    if (hint === decreasingHint) {
      reverseRange(data, a, b);
      pivot = b - 1 - (pivot - a);
      hint = increasingHint;
    }
    if (wasBalanced && wasPartitioned && hint === increasingHint) {
      if (partialInsertionSort(data, a, b)) return;
    }
    if (a > 0 && !data.less(a - 1, pivot)) {
      a = partitionEqual(data, a, b, pivot);
      continue;
    }
    const [mid, alreadyPartitioned] = partition(data, a, b, pivot);
    wasPartitioned = alreadyPartitioned;
    const leftLen = mid - a;
    const rightLen = b - mid;
    const balanceThreshold = Math.floor(length / 8);
    if (leftLen < rightLen) {
      wasBalanced = leftLen >= balanceThreshold;
      pdqsort(data, a, mid, limit);
      a = mid + 1;
    } else {
      wasBalanced = rightLen >= balanceThreshold;
      pdqsort(data, mid + 1, b, limit);
      b = mid;
    }
  }
}

function partition(data: LessSwap, a: number, b: number, pivot: number): [number, boolean] {
  data.swap(a, pivot);
  let i = a + 1;
  let j = b - 1;
  while (i <= j && data.less(i, a)) i++;
  while (i <= j && !data.less(j, a)) j--;
  if (i > j) {
    data.swap(j, a);
    return [j, true];
  }
  data.swap(i, j);
  i++;
  j--;
  for (;;) {
    while (i <= j && data.less(i, a)) i++;
    while (i <= j && !data.less(j, a)) j--;
    if (i > j) break;
    data.swap(i, j);
    i++;
    j--;
  }
  data.swap(j, a);
  return [j, false];
}

function partitionEqual(data: LessSwap, a: number, b: number, pivot: number): number {
  data.swap(a, pivot);
  let i = a + 1;
  let j = b - 1;
  for (;;) {
    while (i <= j && !data.less(a, i)) i++;
    while (i <= j && data.less(a, j)) j--;
    if (i > j) break;
    data.swap(i, j);
    i++;
    j--;
  }
  return i;
}

function partialInsertionSort(data: LessSwap, a: number, b: number): boolean {
  const maxSteps = 5;
  const shortestShifting = 50;
  let i = a + 1;
  for (let step = 0; step < maxSteps; step++) {
    while (i < b && !data.less(i, i - 1)) i++;
    if (i === b) return true;
    if (b - a < shortestShifting) return false;
    data.swap(i, i - 1);
    if (i - a >= 2) {
      for (let j = i - 1; j >= 1; j--) {
        if (!data.less(j, j - 1)) break;
        data.swap(j, j - 1);
      }
    }
    if (b - i >= 2) {
      for (let j = i + 1; j < b; j++) {
        if (!data.less(j, j - 1)) break;
        data.swap(j, j - 1);
      }
    }
  }
  return false;
}

const mask64 = (1n << 64n) - 1n;

function breakPatterns(data: LessSwap, a: number, b: number): void {
  const length = b - a;
  if (length >= 8) {
    let random = BigInt(length);
    const modulus = 2 ** bitsLen(length);
    const half = Math.floor(length / 4) * 2;
    for (let idx = a + half - 1; idx <= a + half + 1; idx++) {
      random ^= (random << 13n) & mask64;
      random ^= random >> 7n;
      random ^= (random << 17n) & mask64;
      let other = Number(random & BigInt(modulus - 1));
      if (other >= length) other -= length;
      data.swap(idx, a + other);
    }
  }
}

function choosePivot(data: LessSwap, a: number, b: number): [number, number] {
  const shortestNinther = 50;
  const maxSwaps = 4 * 3;
  const l = b - a;
  const swaps = { n: 0 };
  const q = Math.floor(l / 4);
  let i = a + q;
  let j = a + q * 2;
  let k = a + q * 3;
  if (l >= 8) {
    if (l >= shortestNinther) {
      i = medianAdjacent(data, i, swaps);
      j = medianAdjacent(data, j, swaps);
      k = medianAdjacent(data, k, swaps);
    }
    j = median(data, i, j, k, swaps);
  }
  if (swaps.n === 0) return [j, increasingHint];
  if (swaps.n === maxSwaps) return [j, decreasingHint];
  return [j, unknownHint];
}

function order2(data: LessSwap, a: number, b: number, swaps: { n: number }): [number, number] {
  if (data.less(b, a)) {
    swaps.n++;
    return [b, a];
  }
  return [a, b];
}

function median(data: LessSwap, a: number, b: number, c: number, swaps: { n: number }): number {
  [a, b] = order2(data, a, b, swaps);
  [b, c] = order2(data, b, c, swaps);
  [a, b] = order2(data, a, b, swaps);
  return b;
}

function medianAdjacent(data: LessSwap, a: number, swaps: { n: number }): number {
  return median(data, a - 1, a, a + 1, swaps);
}

function reverseRange(data: LessSwap, a: number, b: number): void {
  let i = a;
  let j = b - 1;
  while (i < j) {
    data.swap(i, j);
    i++;
    j--;
  }
}

// The lists extension.

/** sortByKeys is ext/lists' sortListByAssociatedKeys over the copy of sort.Slice, each comparison charged (two strings' scan too, as an ordering charges it). */
function sortByKeys(r: Meter, l: readonly Value[], keys: readonly Value[]): Value {
  if (l.length !== keys.length) return errorf(KindNoOverload, `@sortByAssociatedKeys() expected a list of the same size as the associated keys list, but got ${l.length} and ${keys.length} elements respectively`);
  if (l.length === 0) return l as Value[];
  const elem = typeName(keys[0] as Value);
  if (!comparable(keys[0] as Value)) return errorf(KindNoOverload, "list elements must be comparable");
  const idx = l.map((_, i) => i);
  let mixed = false;
  pdqSlice(idx.length, {
    less: (i, j) => {
      if (r.charge(1)) return false;
      const ik = keys[idx[i] as number] as Value;
      const jk = keys[idx[j] as number] as Value;
      if (typeName(ik) !== elem || typeName(jk) !== elem) {
        mixed = true;
        return false;
      }
      if (typeof ik === "string" && scanPair(r, ik, jk as string)) return false; // two strings: their scan, as an ordering charges it
      return compare(ik, jk) === -1;
    },
    swap: (i, j) => {
      const t = idx[i] as number;
      idx[i] = idx[j] as number;
      idx[j] = t;
    },
  });
  if (r.over) return costly();
  if (mixed) return errorf(KindNoOverload, "list elements must have the same type");
  if (r.charge(l.length)) return costly();
  return idx.map((k) => l[k] as Value);
}

/** flattenInto is ext/lists' flattenInto, charging each element it visits: false past the budget. */
function flattenInto(r: Meter, dst: Value[], l: readonly Value[], depth: bigint): boolean {
  if (r.charge(l.length)) return false;
  for (const v of l) {
    if (depth === 0n) dst.push(v);
    else if (Array.isArray(v)) {
      if (!flattenInto(r, dst, v, depth - 1n)) return false;
    } else dst.push(v);
  }
  return true;
}

function flat(r: Meter, l: readonly Value[], depth: bigint): Value {
  if (depth < 0n) return errorf(KindRange, "level must be non-negative");
  const out: Value[] = [];
  return flattenInto(r, out, l, depth) ? out : costly();
}

/** listContains is cel-go's Lister.Contains: x's Equal with each element in order, each charged as in. */
function listContains(r: Meter, l: readonly Value[], x: Value): boolean {
  for (const e of l) {
    if (r.charge(1)) return false;
    if (valEqual(r, x, e) === eqTrue) return true;
    if (r.over) return false;
  }
  return false;
}

function setsContains(r: Meter, l: readonly Value[], sub: readonly Value[]): Value {
  for (const x of sub) {
    const v = listContains(r, l, x);
    if (r.over) return costly();
    if (!v) return false;
  }
  return true;
}

const lst = (a: Args, i: number) => a[i] as Value[];
const set = (id: string, f: (r: Meter, a: Value[], b: Value[]) => Value) => guardedMetered(id, (r, a) => f(r, lst(a, 0), lst(a, 1)), "list", "list");
const sortKinds = ["int", "uint", "double", "bool", "string", "google.protobuf.Timestamp", "google.protobuf.Duration"];

function sum(zero: Value): (r: Meter, a: Args) => Value {
  return (r, a) => {
    const l = lst(a, 0);
    if (r.charge(l.length)) return costly();
    let acc = zero;
    for (const x of l) {
      acc = opAdd([acc, x] as unknown as Args);
      if (isErr(acc)) return acc;
    }
    return acc;
  };
}

const overloads: Overload[] = [
  guardedMetered(
    "list_slice",
    (r, a) => {
      const l = lst(a, 0);
      const start = a[1] as bigint;
      const end = a[2] as bigint;
      if (start < 0n || end < 0n) return errorf(KindIndex, `cannot slice(${start}, ${end}), negative indexes not supported`);
      if (start > end) return errorf(KindIndex, `cannot slice(${start}, ${end}), start index must be less than or equal to end index`);
      if (BigInt(l.length) < end) return errorf(KindIndex, `cannot slice(${start}, ${end}), list is length ${l.length}`);
      if (r.charge(Number(end - start))) return costly();
      return l.slice(Number(start), Number(end));
    },
    "list",
    "int",
    "int",
  ),
  guardedMetered("list_flatten", (r, a) => flat(r, lst(a, 0), 1n), "list"),
  guardedMetered("list_flatten_int", (r, a) => flat(r, lst(a, 0), a[1] as bigint), "list", "int"),
  guardedMetered(
    "list_reverse",
    (r, a) => {
      const l = lst(a, 0);
      if (r.charge(l.length)) return costly();
      return [...l].reverse();
    },
    "list",
  ),
  guardedMetered(
    "list_distinct",
    (r, a) => {
      const l = lst(a, 0);
      if (l.length === 0) return l;
      const uniq: Value[] = [];
      for (const v of l) {
        let seen = false;
        for (const o of uniq) {
          if (celEqual(r, v, o) === eqTrue) {
            seen = true;
            break;
          }
          if (r.over) return costly();
        }
        if (!seen) uniq.push(v);
      }
      if (r.charge(uniq.length)) return costly();
      return uniq;
    },
    "list",
  ),
  set("list_hasAll_list", (r, a, b) => setsContains(r, a, b)),
  set("list_hasOnly_list", (r, a, b) => setsContains(r, b, a)),
  set("list_hasAny_list", (r, a, b) => {
    for (const x of a) {
      const v = listContains(r, b, x);
      if (r.over) return costly();
      if (v) return true;
    }
    return false;
  }),
  set("list_hasExactly_list", (r, a, b) => {
    const v = setsContains(r, a, b);
    if (v !== true) return v;
    return setsContains(r, b, a);
  }),
  ...metereds(1, (r, a) => (Array.isArray(a[0]) ? sortByKeys(r, a[0], a[0]) : noOverload("sort", ...a)), ...sortKinds.map((k) => `list_${k}_sort`)),
  ...metereds(
    2,
    (r, a) => (Array.isArray(a[0]) && Array.isArray(a[1]) ? sortByKeys(r, a[0], a[1]) : noOverload("@sortByAssociatedKeys", ...a)),
    ...sortKinds.map((k) => `list_${k}_sortByAssociatedKeys`),
  ),
  guardedMetered("list_int_sum", sum(0n), "list(int)"),
  guardedMetered("list_double_sum", sum(0), "list(double)"),
];

/** listsPart is the lists part, for load. */
export const listsPart: Part = { name: "lists", overloads };
