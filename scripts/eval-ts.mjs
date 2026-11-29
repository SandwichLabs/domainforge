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
// Run under node 22.18 or later (from 22.6 with --experimental-strip-types);
// the Go test TestEvalTS_RuntimeAgreesWithGo writes the corpus and runs
// this (task eval:ts).

import { existsSync, readFileSync, readdirSync } from "node:fs";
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
// The documents, the parsers and the tables run through the runtime of
// the bundle "full", which has every optional part (parts.ts); every
// bundle's own calls run through its own module, whose runtime has only
// the parts its bundle uses.
const partFiles = {
  time: "time.ts",
  decimal: "decfield.ts",
  float: "strconv.ts",
  machine: "machine.ts",
  flow: "flow.ts",
  strings: "strings.ts",
  math: "math.ts",
  lists: "lists.ts",
  regex: "regex.ts",
};
const rt = join(dir, "b", "full", "ts", "runtime");
for (const f of Object.values(partFiles)) {
  if (!existsSync(join(rt, f))) {
    console.log(`DIFF the bundle full's runtime has no ${f}`);
    process.exitCode = 1;
  }
}
const { load: loadWith, EvaluationError } = await mod(join(rt, "object.ts"));
const { decimal, Decimal } = await mod(join(rt, "decimal.ts"));
const text = await mod(join(rt, "text.ts"));
const time = await mod(join(rt, "time.ts"));
const decfield = await mod(join(rt, "decfield.ts"));
const strconv = await mod(join(rt, "strconv.ts"));
const expr = await mod(join(rt, "expr.ts"));
const doc = await mod(join(rt, "document.ts"));
const objectMod = await mod(join(rt, "object.ts"));
const payloadMod = await mod(join(rt, "payload.ts"));
const { mergeParts } = await mod(join(rt, "parts.ts"));
const machineMod = await mod(join(rt, "machine.ts"));
const flowMod = await mod(join(rt, "flow.ts"));
const stringsMod = await mod(join(rt, "strings.ts"));
const mathMod = await mod(join(rt, "math.ts"));
const listsMod = await mod(join(rt, "lists.ts"));
const regexMod = await mod(join(rt, "regex.ts"));
const allParts = [
  time.timePart,
  decfield.decimalPart,
  strconv.floatPart,
  machineMod.machinePart,
  flowMod.flowPart,
  stringsMod.stringsPart,
  mathMod.mathPart,
  listsMod.listsPart,
  regexMod.regexPart,
];
const load = (text) => loadWith(text, allParts);
const decFromFloat = decfield.decFromFloat;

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
    const f = strconv.parseFloat64(s);
    return f === undefined ? undefined : Number.isNaN(f) ? "NaN" : bitsOf(f);
  }),
  int: (s) => orNull(() => text.parseInt64(s)?.toString()),
  uint: (s) => orNull(() => text.parseUint64(s)?.toString()),
  bool: (s) => orNull(() => text.parseBool(s)),
  datetime: (s) => orNull(() => time.parseDateTime(s)?.ns.toString()),
  duration: (s) => orNull(() => time.parseDuration(s)?.ns.toString()),
  g: (h) => text.formatG(fromBits(h)),
  decfloat: (h) => orNull(() => decFromFloat(fromBits(h)).toString()),
  len: (s) => ({ bytes: text.utf8Len(s), runes: text.runeCount(s) }),
  cmp: (s) => {
    const i = s.indexOf("\u0000");
    return text.cmpCodePoint(s.slice(0, i), s.slice(i + 1));
  },
};

// The Standard Schema validators (docs/eval.md, Standard Schema):
// every checkObject line also goes through its object's
// schemas[name]["~standard"].validate, compared with this module's own
// checkObject on the same input: no issues exactly when it is ok (and
// then a plain copy back, not the input, that passes again and copies to
// itself), else each field issue (its message, and its path as segments
// that join to the issue's path), each rule of severity error that
// fails, errs or is unsupported (no path), then the more-issues one when
// checkObject truncated (no path); where
// checkObject throws, one issue with its message and no path, never a
// throw; and a deep-frozen copy of the input gives the same.
function joinPath(segs) {
  let s = "";
  for (const [i, k] of segs.entries()) {
    if (typeof k === "number") s += `[${k}]`;
    else if (typeof k === "string") s += i === 0 ? k : "." + k;
    else return { notASegment: String(typeof k) };
  }
  return s;
}
function wantIssues(r) {
  if (r.ok) return undefined;
  const out = r.fields.map((f) => ({ message: f.message, path: f.path }));
  for (const x of r.rules) {
    if (x.severity !== "error") continue;
    if (x.result === "fail") out.push({ message: x.message !== "" ? x.message : `rule ${x.id} fails` });
    else if (x.result === "error") out.push({ message: `rule ${x.id} could not be evaluated (${x.error.kind}): ${x.error.message}` });
    else if (x.result === "unsupported") out.push({ message: `rule ${x.id} is not supported by this evaluator: ${x.error.message}` });
  }
  if (r.truncated === true) out.push({ message: MORE_ISSUES });
  return out;
}
const MORE_ISSUES = "and more field issues, not listed: checkObject lists at most 1000";
function gotIssues(res, value, validate) {
  if (res === null || typeof res !== "object") return { notAResult: String(res) };
  if (res.issues === undefined) {
    const v = res.value;
    if (v === value || v === null || typeof v !== "object" || Object.getPrototypeOf(v) !== Object.prototype) return { notAPlainCopy: true };
    const again = validate(v);
    return again.issues === undefined && canon(snapshot(again.value)) === canon(snapshot(v)) ? undefined : { copyDoesNotPass: true };
  }
  if (!Array.isArray(res.issues) || res.issues.length === 0 || "value" in res) return { badIssues: true };
  return res.issues.map((i) => (i.path === undefined ? { message: i.message } : { message: i.message, path: joinPath(i.path) }));
}
function standardAgrees(lib, l) {
  compared.standard = (compared.standard ?? 0) + 1;
  const sch = lib.schemas[l.name];
  if (sch === undefined) {
    check(`${l.b}: schemas has every object (${l.name})`, !lib.evaluator.objects().includes(l.name));
    return;
  }
  const validate = sch["~standard"].validate; // a closure: no this
  const one = (value) => {
    let want;
    try {
      want = wantIssues(lib.evaluator.checkObject(l.name, value));
    } catch (e) {
      want = [{ message: e.message }];
    }
    let got;
    try {
      got = gotIssues(validate(value), value, validate);
    } catch (e) {
      got = { threw: String(e) };
    }
    return [want, got];
  };
  const [want, got] = one(input(l.in, lib));
  if (canon(got) !== canon(want)) {
    diffs++;
    if (diffs <= 50) console.log(`DIFF standard ${l.b} ${l.name} ${JSON.stringify(l.in).slice(0, 300)}\n  checkObject: ${canon(want).slice(0, 600)}\n  validate:    ${canon(got).slice(0, 600)}`);
  }
  const [fwant, fgot] = one(deepFreeze(input(l.in, lib)));
  check(`${l.b} ${l.name}: a frozen input gives the same issues`, canon(fwant) === canon(want) && canon(fgot) === canon(got));
}

function run(l) {
  switch (l.call) {
    case "testRule": {
      const lib = bundles.get(l.b);
      return attempt(() => projRule(lib.evaluator.testRule(l.name, l.json !== undefined ? lib.readJSON(l.json) : input(l.in, lib))));
    }
    case "checkObject": {
      const lib = bundles.get(l.b);
      standardAgrees(lib, l);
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
      const opts = { machine: l.in.machine || undefined, states: l.in.states ?? undefined };
      const simIn = { object: l.in.object, machine: opts.machine, from: l.in.from || undefined, states: opts.states, state, events };
      // Neither call changes its inputs (Go's TestEval_SimulateLeavesInputs):
      // every input deep-frozen, and the same after the call.
      const before = canon(snapshot(simIn));
      deepFreeze(simIn);
      deepFreeze(opts);
      const got = attempt(() => {
        const r =
          l.call === "simulate"
            ? lib.simulateWith(lib.evaluator, simIn)
            : lib.stepWith(lib.evaluator, l.in.object, state, events[0].name, events[0].payload, opts);
        return stripMessages(JSON.parse(JSON.stringify(r)));
      });
      if (canon(snapshot(simIn)) !== before) return { changedInputs: true, got };
      return got;
    }
    case "runFlow": {
      const lib = bundles.get(l.b);
      const rec = (r) => (r === undefined ? undefined : Object.fromEntries(Object.entries(r).map(([k, v]) => [k, input(v, lib)])));
      const it = l.in.interrupt;
      const fin = {
        flow: l.in.flow,
        objects: rec(l.in.objects),
        payloads: rec(l.in.payloads),
        failures: rec(l.in.failures),
        failurePayloads: rec(l.in.failurePayloads),
        held: l.in.held,
        interrupt:
          it === undefined ? undefined : { when: input(it.when, lib), at: it.at, ...(Object.prototype.hasOwnProperty.call(it, "payload") ? { payload: input(it.payload, lib) } : {}) },
      };
      return attempt(() => stripMessages(JSON.parse(JSON.stringify(lib.runFlowWith(lib.evaluator, fin)))));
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
    case "regex":
      return regexMod.matchProgram(l.prog.start, l.prog.prog, l.in, Number.MAX_SAFE_INTEGER).matched;
    case "sort": {
      // the copy of sort.Slice on keys: the order and the comparisons made
      const keys = l.keys.map((k) => input(k, bundles.get("full")));
      const idx = keys.map((_, i) => i);
      const calls = [];
      listsMod.pdqSlice(idx.length, {
        less: (i, j) => {
          calls.push([idx[i], idx[j]]);
          if (l.always) return true;
          const a = keys[idx[i]];
          const b = keys[idx[j]];
          if (typeof a !== typeof b) return false;
          if (typeof a === "number" && (Number.isNaN(a) || Number.isNaN(b))) return false;
          return a < b;
        },
        swap: (i, j) => {
          const t = idx[i];
          idx[i] = idx[j];
          idx[j] = t;
        },
      });
      return { order: idx, calls };
    }
    case "steps": {
      const r = new expr.Run(new Map());
      const v = r.evaluate(doc.compileNodeText(l.node, allParts));
      let shown;
      if (v !== null && typeof v === "object" && "kind" in v && "message" in v) shown = "error:" + v.kind;
      else if (typeof v === "boolean") shown = String(v);
      else if (typeof v === "bigint") shown = "int:" + v;
      else if (typeof v === "string") shown = "string:" + text.utf8Len(v);
      else if (Array.isArray(v)) shown = "list:" + v.length;
      else if (typeof v === "number") shown = "double:" + text.formatG(v);
      else if (v instanceof Decimal) shown = "decimal:" + v.toString();
      else if (v !== null && typeof v === "object" && typeof v.text === "function" && "off" in v) shown = "timestamp:" + v.text();
      else if (v !== null && typeof v === "object" && "ns" in v) shown = "duration:" + v.ns;
      else shown = String(v);
      return { steps: r.steps, value: shown };
    }
    case "meta":
      return {
        overloads: expr.overloads(mergeParts(allParts)),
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

// deepFreeze freezes v and every object it holds (a Map's entries stay
// settable: snapshot catches a change to one).
function deepFreeze(v) {
  if (v === null || typeof v !== "object" || Object.isFrozen(v)) return v;
  Object.freeze(v);
  if (v instanceof Map) {
    for (const [k, e] of v) {
      deepFreeze(k);
      deepFreeze(e);
    }
  }
  for (const k of Reflect.ownKeys(v)) {
    const d = Object.getOwnPropertyDescriptor(v, k);
    if (d !== undefined && "value" in d) deepFreeze(d.value);
  }
  return v;
}

// snapshot is a value as plain JSON-safe data, bigints and classes
// included, to compare an input before and after a call.
function snapshot(v) {
  if (typeof v === "bigint") return { bigint: v.toString() };
  if (typeof v === "number") return { number: Object.is(v, -0) ? "-0" : String(v) };
  if (v === undefined) return { undefined: true };
  if (v === null || typeof v !== "object") return v;
  if (Array.isArray(v)) return v.map(snapshot);
  if (v instanceof Map) return { map: [...v].map(([k, e]) => [snapshot(k), snapshot(e)]) };
  const o = { class: v.constructor?.name ?? "" };
  for (const k of Reflect.ownKeys(v)) {
    Object.defineProperty(o, "." + String(k), { value: snapshot(v[k]), enumerable: true });
  }
  return o;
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

// An int past 2^53 in an output state is a JsonNumber (its JSON the
// digits' text, as Go's wire form writes it), which an int field takes
// back: state -> step -> state, and into simulate and runFlow.
{
  const lib = bundles.get("eval-machines");
  const big = 2n ** 60n;
  const st = lib.stepWith(lib.evaluator, "Mx.Account", { balance: 1, big }, "Nope");
  const again = lib.stepWith(lib.evaluator, "Mx.Account", st.state, "Nope", undefined, { states: st.states });
  check("an int past 2^53 is a JsonNumber in a state", st.state.big instanceof lib.JsonNumber && JSON.stringify(st.state.big) === JSON.stringify(big.toString()));
  check("String of a JsonNumber is its digits", String(st.state.big) === big.toString() && `${st.state.big}` === big.toString());
  check("a state with an int past 2^53 goes back to step", canon(again.state) === canon(st.state) && again.state.big.text === big.toString());
  const sim = lib.simulateWith(lib.evaluator, { object: "Mx.Account", state: st.state, states: st.states, events: [{ name: "Nope" }] });
  check("and to simulate", sim.state.big.text === big.toString());
  const fl = bundles.get("eval-flows");
  const run = fl.runFlowWith(fl.evaluator, { flow: "Fl.Main", objects: { t: { count: big } } });
  const back = fl.runFlowWith(fl.evaluator, { flow: "Fl.Main", objects: { t: run.final[0].state } });
  const kindOf = (fn) => {
    try {
      fn();
      return "";
    } catch (e) {
      return e.kind ?? "error";
    }
  };
  for (const bad of [null, 5, [], { flow: "Fl.Main", held: "w" }, { flow: "Fl.Main", held: [1] }, { flow: "Fl.Main", objects: [] }, { flow: "Fl.Main", interrupt: 1 }]) {
    check(`runFlow refuses ${JSON.stringify(bad)}`, kindOf(() => fl.runFlowWith(fl.evaluator, bad)) === "bad_value");
  }
  check("and to runFlow", run.final[0].state.count instanceof fl.JsonNumber && back.final[0].state.count.text === big.toString());
}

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
  const same = (what, a, b) => check(what, canon(attempt(a)) === canon(attempt(b)));
  const obj = (o) => () => ev.checkObject("Fz.Thing", o);
  same("another module's Decimal is a decimal", obj({ n: other.decimal("1.5") }), obj({ n: lib.decimal("1.5") }));
  same("another module's Double is a double", obj({ q: new other.Double(2) }), obj({ q: new lib.Double(2) }));
  same("another module's JsonNumber", obj({ q: new other.JsonNumber("7") }), obj({ q: 7 }));
  const big = ev.checkObject("Fz.Thing", { q: 2n ** 70n, n: lib.decimal("1.5"), s: "x" });
  check("a result is JSON-safe", typeof JSON.stringify(big) === "string");

  // The value classes: a constructor checks what it is given, and a
  // value that bears a brand is read as its text or number, never
  // trusted (a forged one, or one built around the constructor).
  const brand = Symbol.for("domainforge.eval.brand");
  // A refused value is an EvaluationError of kind bad_value (the
  // module's own class), never a raw TypeError or RangeError.
  const throws = (fn) => {
    try {
      fn();
      return false;
    } catch (e) {
      return e instanceof lib.EvaluationError && e.kind === "bad_value";
    }
  };
  check("new Decimal of no decimal throws", throws(() => new lib.Decimal("abc")));
  check("new Decimal past 38 digits throws", throws(() => new lib.Decimal("1".repeat(60))));
  check("new Decimal of a number throws", throws(() => new lib.Decimal(5)));
  check("new Decimal is canonical", new lib.Decimal("1.500").toString() === "1.5" && new lib.Decimal("-0").toString() === "0");
  check("new Double of a bigint throws", throws(() => new lib.Double(2n ** 70n)));
  check("new Double of a string throws", throws(() => new lib.Double("\ud800")));
  check("new JsonNumber of a number throws", throws(() => new lib.JsonNumber(5)));
  const forged = (k, f) => Object.assign(Object.create(null), { [brand]: k }, f);
  const viaProto = (cls, f) => Object.assign(Object.create(cls.prototype), f);
  check("a forged Decimal of no decimal", kind(obj({ n: forged("Decimal", { s: "abc" }) })) === "throw:bad_value" || kind(obj({ n: forged("Decimal", { s: "abc" }) })) === "bad_value");
  for (const [what, v] of [
    ["a Decimal of no decimal", viaProto(lib.Decimal, { s: "abc" })],
    ["a Decimal past 38 digits", viaProto(lib.Decimal, { s: "1".repeat(60) })],
    ["a Decimal of a number", viaProto(lib.Decimal, { s: 5 })],
    ["a Double of a bigint", viaProto(lib.Double, { value: 2n ** 70n })],
    ["a Double of a string", viaProto(lib.Double, { value: "\ud800" })],
    ["a JsonNumber of a number", viaProto(lib.JsonNumber, { text: 5 })],
    ["a forged Double", forged("Double", { value: "1" })],
    ["a forged Timestamp", forged("Timestamp", { ns: 0n })],
  ]) {
    check(`${what} is bad_value`, kind(() => ev.testRule("R-0-0", { q: v })) === "bad_value");
  }
  same("a forged Decimal reads as its text", obj({ n: forged("Decimal", { s: "2.50" }) }), obj({ n: lib.decimal("2.5") }));
  same("a forged zero Decimal", obj({ n: forged("Decimal", { s: "" }) }), obj({ n: lib.decimal("0") }));
  same("a forged Double", obj({ n: forged("Double", { value: 2 }) }), obj({ n: new lib.Double(2) }));
  const names = bundles.get("names").evaluator;
  const scale = (d) => names.checkObject("Ev.Order", { "\ufffd": d }).fields.map((f) => f.kind).join(",");
  check("a Decimal with trailing zeros has no scale issue", scale(viaProto(lib.Decimal, { s: "1.500" })) === "");
  check("a Decimal past its scale has one", scale(viaProto(lib.Decimal, { s: "1.55" })) === "scale");

  // Bombs: refused by the limits before the work they ask for (each
  // would take seconds or exhaust memory read first).
  check("a huge bigint is bad_value, unprinted", kind(() => ev.testRule("R-0-0", { q: 1n << 3000000n })) === "bad_value");
  check("10^38 is past a decimal", kind(() => ev.testRule("R-0-0", { q: 10n ** 38n })) === "bad_value");
  check("10^38-1 is a decimal", kind(() => ev.testRule("R-0-0", { q: 10n ** 38n - 1n })) === kind(() => ev.testRule("R-0-0", { q: lib.decimal("9".repeat(38)) })));
  const wide = {};
  for (let i = 0; i < 200000; i++) wide["k" + i] = i;
  check("200000 keys are too_large", kind(() => ev.testRule("R-0-0", wide)) === "too_large");
  check("200000 keys in a state", kind(obj(wide)) === "throw:too_large");
  let wideReads = 0;
  const counted = {};
  for (let i = 0; i < 100000; i++) Object.defineProperty(counted, "k" + i, { enumerable: true, get() { wideReads++; return 1; } });
  check("too_large", kind(() => ev.testRule("R-0-0", counted)) === "too_large");
  check("a wide mapping is read only to its cap", wideReads <= 1025);
  const toString = BigInt.prototype.toString;
  let printed = 0;
  BigInt.prototype.toString = function (...a) {
    printed++;
    return toString.apply(this, a);
  };
  try {
    check("a huge bigint is refused unprinted", kind(() => ev.testRule("R-0-0", { q: 1n << 300000n })) === "bad_value" && printed === 0);
  } finally {
    BigInt.prototype.toString = toString;
  }
  const holes = {};
  for (let i = 0; i < 5000; i++) holes["k" + i] = undefined;
  check("undefined keys are absent, not counted", kind(() => ev.testRule("R-0-0", holes)) === kind(() => ev.testRule("R-0-0", {})));
  const huge = "x".repeat(64 << 20);
  check("a 64 MiB string is too_large", kind(() => ev.testRule("R-0-0", { s: huge })) === "too_large");
  check("a 64 MiB key is too_large", kind(() => ev.testRule("R-0-0", { [huge]: 1 })) === "too_large");
  check("a 64 MiB JsonNumber is bad_value", kind(() => ev.testRule("R-0-0", { q: new lib.JsonNumber(huge) })) === "bad_value");
  check("a 64 MiB decimal() throws", throws(() => lib.decimal(huge)));
  check("decimal() of no decimal throws", throws(() => lib.decimal("abc")));
  check("a huge list is too_large", kind(() => ev.testRule("R-0-0", { xs: new Array(1e7) })) === "too_large");
  const cyc = {};
  cyc.self = cyc;
  check("a cycle is too_large", kind(() => ev.testRule("R-0-0", { c: cyc })) === "too_large");
  check("too_large wins over a bad value before it", kind(() => ev.testRule("R-0-0", { a: new Date(0), z: huge })) === "too_large");
  check("too_large wins over a bad value after it", kind(() => ev.testRule("R-0-0", { a: huge, z: new Date(0) })) === "too_large");
  check("a bad value within the limits", kind(() => ev.testRule("R-0-0", { a: new Date(0), z: "x" })) === "bad_value");

  // Reading a caller's value: each property once, and a throw is
  // bad_value, never the getter's error.
  let reads = 0;
  const once = { get q() { reads++; return reads === 1 ? 1 : "x".repeat(1 << 20); } };
  const r1 = kind(() => ev.testRule("R-0-0", once));
  check("each property is read once", reads === 1 && r1 !== "too_large");
  const getter = { get q() { throw new RangeError("boom"); } };
  check("a throwing getter is bad_value", kind(() => ev.testRule("R-0-0", getter)) === "bad_value");
  check("a throwing getter in a state", kind(obj(getter)) === "throw:bad_value");
  const proxy = new Proxy({}, { ownKeys() { throw new Error("no keys"); } });
  check("a throwing proxy is bad_value", kind(() => ev.testRule("R-0-0", { p: proxy })) === "bad_value");
  const badKey = { toString() { throw new Error("no text"); } };
  check("a Map key that is no string", kind(obj(new Map([[badKey, 1]]))) === "throw:bad_value");
  check("a deep getter recursion is bad_value", kind(() => ev.testRule("R-0-0", { get q() { const f = () => f(); return f(); } })) === "bad_value");

  // The Standard Schema validator never throws: each input checkObject
  // refuses whole is one issue, with no path and checkObject's message.
  const { validate } = lib.schemas["Fz.Thing"]["~standard"];
  let deep = {};
  for (let i = 0; i < 100000; i++) deep = { q: deep };
  let deepList = [];
  for (let i = 0; i < 100000; i++) deepList = [deepList];
  const refused = (what, v, kindWant) => {
    let res;
    try {
      res = validate(v);
    } catch (e) {
      check(`validate(${what}) does not throw: ${e}`, false);
      return;
    }
    const k = kind(() => ev.checkObject("Fz.Thing", v));
    check(
      `validate(${what}) is one issue, as checkObject refuses it (${k})`,
      k === "throw:" + kindWant && Array.isArray(res.issues) && res.issues.length === 1 && res.issues[0].path === undefined && typeof res.issues[0].message === "string" && res.issues[0].message !== "" && !("value" in res),
    );
  };
  refused("deep nesting", deep, "too_large");
  refused("a deep list", { xs: deepList }, "too_large");
  refused("a 64 MiB string", { s: huge }, "too_large");
  refused("a 64 MiB key", { [huge]: 1 }, "too_large");
  refused("a huge list", { xs: new Array(1e7) }, "too_large");
  refused("a cycle", { c: cyc }, "too_large");
  refused("null", null, "bad_value");
  refused("undefined", undefined, "bad_value");
  refused("a number", 5, "bad_value");
  refused("a string", "x", "bad_value");
  refused("a list", [1], "bad_value");
  refused("a function", () => 1, "bad_value");
  refused("a Date", new Date(0), "bad_value");
  refused("a throwing getter", getter, "bad_value");
  refused("a throwing proxy", proxy, "bad_value");
  refused("a proxy whose every trap throws", new Proxy({}, { get() { throw new Error("x"); }, ownKeys() { throw new Error("x"); }, getPrototypeOf() { throw new Error("x"); }, has() { throw new Error("x"); } }), "bad_value");
  refused("a deep getter recursion", { get q() { const f = () => f(); return f(); } }, "bad_value");
  refused("a Map key that is no string", new Map([[badKey, 1]]), "bad_value");
  // The value is a copy of the input as it was checked: each property
  // read once, so a getter that flips cannot pass one value and hand back
  // another; a Map comes back a plain object; another object is refused.
  // Full.Thing: dur (an enum, 1h30m or 90s) is read by no rule, other
  // keys are kept, and F-2 passes an amount of 1.50.
  const full = bundles.get("full");
  const fv = full.schemas["Full.Thing"]["~standard"].validate;
  const good = { dur: "90s", extra: 1 };
  const okRes = fv(good);
  check("validate passes a good input", full.evaluator.checkObject("Full.Thing", good).ok && okRes.issues === undefined);
  check("validate gives a copy, not the input", okRes.value !== good && canon(snapshot(okRes.value)) === canon(snapshot({ dur: "90s", extra: 1 })));
  let flips = 0;
  const flip = Object.defineProperty({}, "dur", { enumerable: true, get() { flips++; return flips === 1 ? "90s" : 12345; } });
  const fr = fv(flip);
  check("a flip-flopping getter is read once, and the value is what was checked", flips === 1 && fr.issues === undefined && fr.value.dur === "90s");
  check("what the getter gives later fails", Array.isArray(fv({ dur: 12345 }).issues));
  const fromMap = fv(new Map([["dur", "90s"], ["extra", new Map([["k", 1n]])]]));
  check("a Map comes back a plain object, a nested one too",
    fromMap.issues === undefined && Object.getPrototypeOf(fromMap.value) === Object.prototype && Object.getPrototypeOf(fromMap.value.extra) === Object.prototype && fromMap.value.extra.k === 1);
  class Thing { constructor() { this.dur = "90s"; } }
  for (const [what, v] of [["a class instance", new Thing()], ["a nested class instance", { extra: new Thing() }], ["a Date", new Date(0)], ["a nested Date", { extra: new Date(0) }], ["a Set", new Set()]]) {
    const r = fv(v);
    check(`${what} is an issue, as checkObject refuses it`, Array.isArray(r.issues) && r.issues.length === 1 && kind(() => full.evaluator.checkObject("Full.Thing", v)) === "throw:bad_value");
  }
  const proto = JSON.parse('{"__proto__": {"x": 1}, "dur": "90s"}');
  const pr = fv(proto);
  check("a __proto__ key is copied as an own key, the copy's prototype Object's",
    pr.issues === undefined && Object.hasOwn(pr.value, "__proto__") && Object.getPrototypeOf(pr.value) === Object.prototype && pr.value.__proto__.x === 1);
  const norm = fv({ z: 1n, dur: "90s", a: undefined, big: 2n ** 60n, j: new full.JsonNumber("7") });
  check("the copy: keys sorted, undefined left out, ints read as numbers (past 2^53 a JsonNumber)",
    norm.issues === undefined && canon(Object.keys(norm.value)) === canon(["big", "dur", "j", "z"]) && norm.value.z === 1 && norm.value.j === 7 && norm.value.big instanceof full.JsonNumber && norm.value.big.text === String(2n ** 60n));
  const dec = full.decimal("1.50");
  const dr = fv({ amount: dec });
  check(`a Decimal passes (${canon(dr.issues)})`, dr.issues === undefined);
  // Read as the evaluator reads it: the text 1.50 is the value 1.5.
  check(`a Decimal comes back a fresh Decimal of the same value (${String(dr.value?.amount)}, given ${String(dec)})`,
    dr.value?.amount !== dec && dr.value?.amount instanceof full.Decimal && String(dr.value?.amount) === "1.5");
  check("schemas are frozen", Object.isFrozen(lib.schemas) && Object.isFrozen(lib.schemas["Fz.Thing"]) && Object.isFrozen(lib.schemas["Fz.Thing"]["~standard"]));
  check("the interface", lib.schemas["Fz.Thing"]["~standard"].version === 1 && lib.schemas["Fz.Thing"]["~standard"].vendor === "domainforge" && !("types" in lib.schemas["Fz.Thing"]["~standard"]));
  check("validate is synchronous", !(validate({}) instanceof Promise));
}

// The keys: qualified names only (an object's own name is no key).
{
  const co = bundles.get("checkout");
  check("schemas has no short key", co.schemas.Order === undefined && co.schemas["Ordering.Order"] !== undefined);
  check("every object has a validator, and nothing else is a key", canon(Object.keys(co.schemas)) === canon(co.evaluator.objects()));
  const nm = bundles.get("names");
  check("names: every object has a validator, and nothing else is a key", canon(Object.keys(nm.schemas)) === canon(nm.evaluator.objects()));
  check("names: no short keys, and schemas' prototype is Object's",
    !Object.hasOwn(nm.schemas, "Order") && !Object.hasOwn(nm.schemas, "__proto__") && Object.getPrototypeOf(nm.schemas) === Object.prototype && nm.schemas["Ev.__proto__"] !== undefined);
  // Truncation: past MAX_ISSUES field issues, a last issue says so (no path).
  const tr = nm.schemas["Ev.Order"]["~standard"].validate({ "a.b[0]": new Array(1024).fill(null) });
  const trc = nm.evaluator.checkObject("Ev.Order", { "a.b[0]": new Array(1024).fill(null) });
  const last = tr.issues?.[tr.issues.length - 1];
  check("names: a truncated check ends with the more-issues issue", trc.truncated === true && trc.fields.length === 1000 &&
    tr.issues.length === 1001 + trc.rules.filter((x) => x.severity === "error" && ["fail", "error", "unsupported"].includes(x.result)).length &&
    last.message === MORE_ISSUES && last.path === undefined);
  // A key holding "." and "[" is one segment of a path: built as the
  // check walks, never parsed from the path's text.
  const r = nm.schemas["Ev.Order"]["~standard"].validate({ "a.b[0]": [7, 1, "x"] });
  check("names: a path segment holding . and [", canon(r.issues?.map((i) => i.path)) === canon([["a.b[0]", 2]]));
}

// Machines: inputs only TypeScript can give, Go's JSON text of a lone
// surrogate, and a machine named __proto__ (a hand-made bundle).
{
  const lib = bundles.get("eval-machines");
  const ev = lib.evaluator;
  const thrown = (fn) => {
    try {
      fn();
      return "";
    } catch (e) {
      return e instanceof lib.EvaluationError ? e.kind : `not an EvaluationError: ${e}`;
    }
  };
  check("simulate(null) is bad_value", thrown(() => lib.simulateWith(ev, null)) === "bad_value");
  check("simulate(5) is bad_value", thrown(() => lib.simulateWith(ev, 5)) === "bad_value");
  check("events that are a string", thrown(() => lib.simulateWith(ev, { object: "Mx.Account", events: "Tick" })) === "bad_value");
  check("events that are an array-like", thrown(() => lib.simulateWith(ev, { object: "Mx.Account", events: { length: 1, 0: { name: "Tick" } } })) === "bad_value");
  check("events left out is none", thrown(() => lib.simulateWith(ev, { object: "Mx.Account" })) === "");
  check("events null is none", thrown(() => lib.simulateWith(ev, { object: "Mx.Account", events: null })) === "");
  check("a null input before an unknown object", thrown(() => lib.simulateWith(ev, null)) === "bad_value");
  check("NaN in a state", thrown(() => lib.stepWith(ev, "Mx.Account", { x: NaN }, "Tick")) === "bad_value");
  check("Infinity under an undeclared key", thrown(() => lib.stepWith(ev, "Mx.Account", { zz: { k: [Infinity] } }, "Tick")) === "bad_value");
  check("a Double(-Infinity) in a payload", thrown(() => lib.stepWith(ev, "Mx.Account", {}, "Nope", { q: new lib.Double(-Infinity) })) === "bad_value");
  check("NaN in a Map payload", thrown(() => lib.stepWith(ev, "Mx.Account", {}, "Pay", new Map([["amount", 1], ["zz", NaN]]))) === "bad_value");
  // Go's encoding/json writes U+FFFD itself (3 bytes) for what its
  // decoder reads a lone surrogate as, and for invalid UTF-8.
  check("goJSON of a lone surrogate", machineMod.goJSON("a\ud800b") === '"a\ufffdb"' && machineMod.goJSON("\udc00") === '"\ufffd"');
  check("goJSON keeps a pair", machineMod.goJSON("\ud83d\ude00<\u2028") === '"\ud83d\ude00\\u003c\\u2028"');
  const head = '{"format":1,"generator":"domainforge","model":"m","fingerprint":"f","objects":[';
  const proto =
    head +
    '{"name":"C.O","kind":"aggregate","fields":[{"name":"st","type":{"kind":"string"}}],"rules":[],"machines":[{"name":"__proto__","field":"st","states":[{"name":"A","value":"a","initial":true},{"name":"B","value":"b"}],"transitions":[{"from":"A","to":"B","event":"Go"}]}]}]}';
  const pev = load(proto);
  const r = machineMod.step(pev, "C.O", {}, "Go");
  check("a machine named __proto__ is a key of states", JSON.stringify(r.states) === '{"__proto__":"B"}' && Object.getPrototypeOf(r.states) === Object.prototype);
  const again = machineMod.step(pev, "C.O", r.state, "Go", null, { states: r.states });
  check("and its states read back", again.machines[0].from === "B" && again.machines[0].reason === "no_transition");
}

// The parts: a module has only those its bundle uses; one given a
// document that needs a part it lacks refuses it, naming the part, and an
// overload a missing part would add is unsupported, as any other.
{
  const min = bundles.get("minimal");
  const minRt = join(dir, "b", "minimal", "ts", "runtime");
  for (const f of Object.values(partFiles)) check(`the bundle minimal's runtime has no ${f}`, !existsSync(join(minRt, f)));
  const refusal = (lib, text) => {
    try {
      lib.load(text);
      return "";
    } catch (e) {
      return e?.constructor?.name === "LoadError" ? e.message : `not a LoadError: ${e}`;
    }
  };
  const fullText = readFileSync(join(dir, "b", "full", "bundle.json"), "utf8");
  check("the full bundle loads in its own module", refusal(bundles.get("full"), fullText) === "");
  const stamped = fullText.replace('"generator":"domainforge"', '"generator":"domainforge","domainforge":"v1.2.3"');
  check("an older bundle with the version key loads (the key is ignored)", stamped !== fullText && refusal(bundles.get("full"), stamped) === "");
  check("a non-string version key is refused", refusal(bundles.get("full"), stamped.replace('"v1.2.3"', "5")) !== "");
  check("a minimal module refuses a time bundle, naming the part", /time part/.test(refusal(min, fullText)));
  const head = '{"format":1,"generator":"domainforge","model":"m","fingerprint":"f","objects":[';
  const machineDoc =
    head +
    '{"name":"C.O","kind":"aggregate","fields":[{"name":"st","type":{"kind":"string"}}],"rules":[],"machines":[{"name":"m","field":"st","states":[{"name":"A","value":"A","initial":true}],"transitions":[]}]}]}';
  check("a minimal module refuses a machine bundle, naming the part", /machine part/.test(refusal(min, machineDoc)));
  check("the full module loads it", refusal(bundles.get("full"), machineDoc) === "");
  const obj = (fields, node) =>
    head +
    `{"name":"C.O","kind":"aggregate","fields":${fields},"rules":[{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x","node":${node}}}]}]}`;
  const sField = '[{"name":"s","type":{"kind":"string"}}]';
  const eq = (call, lit) => `{"k":"call","fn":"_==_","args":[${call},${lit}]}`;
  const toDouble = '{"k":"call","fn":"double","ov":["string_to_double"],"args":[{"k":"var","name":"s"}]}';
  const dblDoc = obj(sField, eq(toDouble, '{"k":"lit","t":"double","v":1.5}'));
  const decDoc = obj(sField, '{"k":"call","fn":"@dec.eq","ov":["@dec.eq"],"args":[{"k":"var","name":"s"},{"k":"lit","t":"string","v":"x"}]}');
  const result = (lib, text, payload) => {
    try {
      return lib.load(text).testRule("R-1", payload).result;
    } catch (e) {
      return `throw ${e}`;
    }
  };
  check("string_to_double without the float part is unsupported", result(min, dblDoc, { s: "1.5" }) === "unsupported");
  check("string_to_double with it", result(bundles.get("full"), dblDoc, { s: "1.5" }) === "pass");
  check("@dec.eq without the decimal part is unsupported", result(min, decDoc, { s: "x" }) === "unsupported");
  check("a decimal type without the decimal part is refused", /decimal part/.test(refusal(min, obj('[{"name":"d","type":{"kind":"decimal"}}]', '{"k":"lit","t":"bool","v":true}'))));
  check("a duration type without the time part is refused", /time part/.test(refusal(min, obj('[{"name":"d","type":{"kind":"list","elem":{"kind":"duration"}}}]', '{"k":"lit","t":"bool","v":true}'))));
  check("a timestamp value without the time part is refused", /time part/.test(refusal(min, obj('[{"name":"d","type":{"kind":"string"},"enum_values":[{"t":"timestamp","v":"2024-01-01T00:00:00Z"}]}]', '{"k":"lit","t":"bool","v":true}'))));
  for (const [id, lib] of bundles) check(`${id}: its load reads its bundle`, refusal(lib, lib.bundle) === "");
  check("the minimal module's overloads lack the parts'", !expr.overloads().includes("string_to_double") && expr.overloads(mergeParts(allParts)).includes("string_to_double"));
}

// The lone surrogate pattern (no lookbehind): pairs kept, each lone unit
// U+FFFD, in either order.
for (const [s, want] of [
  ["a\ud800b", "a\ufffdb"],
  ["\ud83d\ude00", "\ud83d\ude00"],
  ["\ude00\ud83d", "\ufffd\ufffd"],
  ["\ud800\ud800\udc00", "\ufffd\ud800\udc00"],
  ["x\udc00\udc00", "x\ufffd\ufffd"],
  ["", ""],
]) {
  check(`wellFormed(${JSON.stringify(s)})`, text.wellFormed(s) === want && text.wellFormed(s) === text.wellFormed(s));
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
      const what =
        l.call === "load"
          ? l.doc.slice(0, 300)
          : l.call === "prim"
            ? `${l.fn}(${JSON.stringify(l.in)})`
            : l.call === "steps"
              ? l.node.slice(0, 300)
              : l.call === "sort" || l.call === "regex"
                ? JSON.stringify(l.keys ?? [l.prog?.prog, l.in]).slice(0, 300)
                : `${l.b} ${l.name} ${JSON.stringify(l.in).slice(0, 300)}`;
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
