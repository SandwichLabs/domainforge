// eval-ts.mjs DIR: the eval target's TypeScript runtime against the Go
// one (T2, docs/generation.md, eval). DIR holds corpus.jsonl (one call a
// line: its bundle, input and the Go runtime's result) and b/<bundle>/,
// each bundle's emitted gen/eval tree. Each line runs through the emitted
// TypeScript (index.ts's evaluator; the runtime's own modules for the
// parsers, the loader and the tables) and is compared with Go's result:
// results, error kinds, missing fields, issue paths, kinds and
// constraints, ok and truncated, never a message's text. Every difference
// is printed; the last line is a JSON summary, {compared: {call: n},
// diffs}. Exits 1 on any difference or when nothing was compared.
//
// Run under node 22.18 or later (type stripping); the Go test
// TestEvalTS_RuntimeAgreesWithGo writes the corpus and runs this.

import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const dir = process.argv[2];
if (!dir) {
  console.error("usage: eval-ts.mjs DIR");
  process.exit(2);
}
const mod = (p) => import(pathToFileURL(p).href);

const ids = readdirSync(join(dir, "b"));
const bundles = new Map();
for (const id of ids) {
  const ts = join(dir, "b", id, "ts");
  const index = await mod(join(ts, "index.ts"));
  const text = readFileSync(join(dir, "b", id, "bundle.json"), "utf8");
  if (index.bundle !== text) {
    console.log(`DIFF ${id}: bundle.ts does not export bundle.json's text`);
    process.exitCode = 1;
  }
  bundles.set(id, index);
}
const rt = join(dir, "b", ids[0], "ts", "runtime");
const { load, EvaluationError } = await mod(join(rt, "object.ts"));
const { decimal, decFromFloat } = await mod(join(rt, "decimal.ts"));
const text = await mod(join(rt, "text.ts"));
const time = await mod(join(rt, "time.ts"));
const expr = await mod(join(rt, "expr.ts"));
const doc = await mod(join(rt, "document.ts"));
const objectMod = await mod(join(rt, "object.ts"));
const payloadMod = await mod(join(rt, "payload.ts"));

// input builds the TypeScript value a typed form stands for, as the Go
// test builds its own from the same form, with the classes of the
// bundle's own runtime (lib: its index.ts).
function floatOf(x) {
  if (x === "NaN") return NaN;
  if (x === "+Inf") return Infinity;
  if (x === "-Inf") return -Infinity;
  return x;
}
function input(v, lib) {
  if (v === null || typeof v !== "object") return v;
  if (Array.isArray(v)) return v.map((e) => input(e, lib));
  const [k, e] = Object.entries(v)[0];
  switch (k) {
    case "map": {
      const o = {};
      for (const [mk, mv] of Object.entries(e)) Object.defineProperty(o, mk, { value: input(mv, lib), enumerable: true, writable: true, configurable: true });
      return o;
    }
    case "int":
      return BigInt(e);
    case "jnum":
      return new lib.JsonNumber(e);
    case "dec":
      return lib.decimal(e);
    case "num":
      return floatOf(e);
    case "double":
      return new lib.Double(floatOf(e));
  }
  throw new Error(`a typed form ${JSON.stringify(v)}`);
}

function projRule(r) {
  return {
    id: r.id,
    severity: r.severity,
    message: r.message,
    requirements: r.requirements,
    result: r.result,
    kind: r.error ? r.error.kind : "",
    missing: r.missing ?? [],
  };
}

function projThrow(e) {
  if (e instanceof EvaluationError || e?.constructor?.name === "EvaluationError") return { throw: e.kind };
  if (e instanceof Error) return { throw: "error" };
  throw e;
}

function attempt(fn) {
  try {
    return fn();
  } catch (e) {
    return projThrow(e);
  }
}

const f64 = new DataView(new ArrayBuffer(8));
const bitsOf = (x) => {
  f64.setFloat64(0, x);
  return f64.getBigUint64(0).toString(16).padStart(16, "0");
};
const fromBits = (h) => {
  f64.setBigUint64(0, BigInt("0x" + h));
  return f64.getFloat64(0);
};
const orNull = (fn) => {
  try {
    const v = fn();
    return v === undefined ? null : v;
  } catch {
    return null;
  }
};

const prims = {
  dec: (s) => orNull(() => decimal(s).toString()),
  float: (s) => orNull(() => {
    const f = text.parseFloat64(s);
    return f === undefined ? undefined : Number.isNaN(f) ? "NaN" : bitsOf(f);
  }),
  int: (s) => orNull(() => text.parseInt64(s)?.toString()),
  uint: (s) => orNull(() => text.parseUint64(s)?.toString()),
  bool: (s) => orNull(() => text.parseBool(s)),
  datetime: (s) => orNull(() => time.parseDateTime(s)?.ns.toString()),
  rfc3339: (s) => orNull(() => time.parseRFC3339Nano(s)?.ns.toString()),
  duration: (s) => orNull(() => time.parseDuration(s)?.ns.toString()),
  g: (h) => text.formatG(fromBits(h)),
  decfloat: (h) => orNull(() => decFromFloat(fromBits(h)).toString()),
};

function run(l) {
  switch (l.call) {
    case "testRule": {
      const lib = bundles.get(l.b);
      return attempt(() => projRule(lib.evaluator.testRule(l.name, input(l.in, lib))));
    }
    case "checkObject": {
      const lib = bundles.get(l.b);
      return attempt(() => {
        const r = lib.evaluator.checkObject(l.name, input(l.in, lib));
        return {
          ok: r.ok,
          truncated: r.truncated === true,
          fields: r.fields.map((f) => [f.path, f.kind, f.constraint ?? ""]),
          rules: r.rules.map(projRule),
        };
      });
    }
    case "load": {
      try {
        const ev = load(l.doc);
        return { ok: true, objects: ev.objects(), cases: ev.cases().length };
      } catch (e) {
        if (e instanceof doc.LoadError) return { ok: false };
        throw e;
      }
    }
    case "prim":
      return prims[l.fn](l.in);
    case "meta":
      return {
        overloads: expr.overloads(),
        special: expr.special(),
        caps: {
          MaxDocument: doc.caps.MaxDocument,
          MaxDepth: doc.caps.MaxDepth,
          MaxNodes: doc.caps.MaxNodes,
          StepBudget: expr.STEP_BUDGET,
          MaxPayloadBytes: payloadMod.MAX_PAYLOAD_BYTES,
          MaxPayloadItems: payloadMod.MAX_PAYLOAD_ITEMS,
          MaxIssues: objectMod.MAX_ISSUES,
          Format: doc.FORMAT,
        },
      };
  }
  throw new Error(`a call ${l.call}`);
}

// canon is a value's JSON with sorted keys (the Go side's maps marshal
// sorted).
function canon(v) {
  if (Array.isArray(v)) return "[" + v.map(canon).join(",") + "]";
  if (v !== null && typeof v === "object") {
    return "{" + Object.keys(v).sort().map((k) => JSON.stringify(k) + ":" + canon(v[k])).join(",") + "}";
  }
  return JSON.stringify(v);
}

const compared = {};
let diffs = 0;
const lines = readFileSync(join(dir, "corpus.jsonl"), "utf8").split("\n").filter((l) => l !== "");
for (const raw of lines) {
  const l = JSON.parse(raw);
  let got;
  try {
    got = run(l);
  } catch (e) {
    got = { crash: String(e && e.stack ? e.stack : e) };
  }
  compared[l.call] = (compared[l.call] ?? 0) + 1;
  if (canon(got) !== canon(l.want)) {
    diffs++;
    if (diffs <= 50) {
      const what = l.call === "load" ? l.doc.slice(0, 300) : l.call === "prim" ? `${l.fn}(${JSON.stringify(l.in)})` : `${l.b} ${l.name} ${JSON.stringify(l.in).slice(0, 300)}`;
      console.log(`DIFF ${l.call} ${what}\n  go: ${canon(l.want).slice(0, 600)}\n  ts: ${canon(got).slice(0, 600)}`);
    }
  }
}
if (lines.length === 0) {
  console.log("nothing compared");
  process.exitCode = 1;
}
if (diffs > 0) process.exitCode = 1;
console.log(JSON.stringify({ compared, diffs }));
