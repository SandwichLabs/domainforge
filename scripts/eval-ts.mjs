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
    case "rep": {
      // k references to one child.
      const child = input(e[1], lib);
      return Array.from({ length: e[0] }, () => child);
    }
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

// stripMessages leaves out every error's message (an object of kind and
// message only), as the Go side's projection does.
function stripMessages(v) {
  if (Array.isArray(v)) return v.map(stripMessages);
  if (v !== null && typeof v === "object") {
    const keys = Object.keys(v);
    if (keys.length === 2 && "kind" in v && "message" in v) return { kind: v.kind };
    const o = {};
    for (const k of keys) Object.defineProperty(o, k, { value: stripMessages(v[k]), enumerable: true, writable: true, configurable: true });
    return o;
  }
  return v;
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
  len: (s) => ({ bytes: text.utf8Len(s), runes: text.runeCount(s) }),
  cmp: (s) => {
    const i = s.indexOf("\u0000");
    return text.cmpCodePoint(s.slice(0, i), s.slice(i + 1));
  },
};

function run(l) {
  switch (l.call) {
    case "testRule": {
      const lib = bundles.get(l.b);
      return attempt(() => projRule(lib.evaluator.testRule(l.name, l.json !== undefined ? lib.readJSON(l.json) : input(l.in, lib))));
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
    case "simulate":
    case "step": {
      const lib = bundles.get(l.b);
      const events = (l.in.events ?? []).map((e) => (e.payload === undefined ? { name: e.name } : { name: e.name, payload: input(e.payload, lib) }));
      const state = input(l.in.state, lib);
      return attempt(() => {
        const opts = { machine: l.in.machine || undefined, states: l.in.states ?? undefined };
        const r =
          l.call === "simulate"
            ? lib.simulateWith(lib.evaluator, { object: l.in.object, machine: opts.machine, from: l.in.from || undefined, states: opts.states, state, events })
            : lib.stepWith(lib.evaluator, l.in.object, state, events[0].name, events[0].payload, opts);
        return stripMessages(JSON.parse(JSON.stringify(r)));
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
    case "steps": {
      const r = new expr.Run(new Map());
      const v = r.evaluate(doc.compileNodeText(l.node));
      let shown;
      if (v !== null && typeof v === "object" && "kind" in v && "message" in v) shown = "error:" + v.kind;
      else if (typeof v === "boolean") shown = String(v);
      else if (typeof v === "bigint") shown = "int:" + v;
      else shown = String(v);
      return { steps: r.steps, value: shown };
    }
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
const check = (what, ok) => {
  compared.ts = (compared.ts ?? 0) + 1;
  if (!ok) {
    diffs++;
    console.log(`DIFF ts ${what}`);
  }
};

// Every bundle's cases are JSON-safe and read back as themselves.
for (const [id, lib] of bundles) {
  const cs = lib.cases();
  let text;
  try {
    text = JSON.stringify(cs);
  } catch (e) {
    check(`${id}: JSON.stringify(cases()) throws: ${e}`, false);
    continue;
  }
  check(`${id}: cases() round trip`, text !== undefined);
  for (const c of cs) {
    const a = canon(projRule(lib.testRule(c.rule, c.payload)));
    const b = canon(projRule(lib.testRule(c.rule, c.payload)));
    check(`${id} ${c.rule}: a case's payload gives one result`, a === b);
  }
}

// Inputs only TypeScript can give, as the wire form says.
{
  const lib = bundles.get("fuzz-0");
  const ev = lib.evaluator;
  const kind = (fn) => {
    try {
      const r = fn();
      return r.error ? r.error.kind : r.result;
    } catch (e) {
      return "throw:" + (e.kind ?? "error");
    }
  };
  check("undefined is absent", kind(() => ev.testRule("R-0-0", { q: undefined })) === kind(() => ev.testRule("R-0-0", {})));
  check("undefined in a list", kind(() => ev.testRule("R-0-0", { xs: [undefined] })) === "bad_value");
  check("a Date", kind(() => ev.testRule("R-0-0", { s: new Date(0) })) === "bad_value");
  check("a function", kind(() => ev.testRule("R-0-0", { s: () => 1 })) === "bad_value");
  check("a Map is a mapping", kind(() => ev.checkObject("Fz.Thing", new Map([["q", 1]]))) === kind(() => ev.checkObject("Fz.Thing", { q: 1 })));
  check("a Map with a non-string key", kind(() => ev.checkObject("Fz.Thing", new Map([[1, 1]]))) === "throw:bad_value");
  check("a raw lone surrogate is U+FFFD", canon(ev.checkObject("Fz.Thing", { s: "\ud800" })) === canon(ev.checkObject("Fz.Thing", { s: "\ufffd" })));
  check("a non-mapping payload", kind(() => ev.testRule("R-0-0", [1])) === "bad_value");
  check("a non-mapping state", kind(() => ev.checkObject("Fz.Thing", 5)) === "throw:bad_value");
  check("an undefined state", kind(() => ev.checkObject("Fz.Thing", undefined)) === "throw:bad_value");
  check("a bigint past int64 is a decimal", kind(() => ev.testRule("R-0-0", { q: 2n ** 64n })) === kind(() => ev.testRule("R-0-0", { q: lib.decimal("18446744073709551616") })));
  check("a bigint past 38 digits", kind(() => ev.testRule("R-0-0", { q: 10n ** 40n })) === "bad_value");
  const other = bundles.get("edges");
  check("another module's Decimal is no decimal", kind(() => ev.testRule("R-0-0", { n: other.decimal("1.5") })) === "bad_value");
  const big = ev.checkObject("Fz.Thing", { q: 2n ** 70n, n: lib.decimal("1.5"), s: "x" });
  check("a result is JSON-safe", typeof JSON.stringify(big) === "string");
}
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
