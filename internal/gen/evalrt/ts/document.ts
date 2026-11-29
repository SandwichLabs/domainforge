// The bundle document (format 1) and its loader (evalrt's document.go):
// the document is data a hand can edit, so it is read as Go's
// encoding/json reads it into evalrt's types, then its structure,
// references and caps are checked, and a malformed one is refused whole.

import { DEC_MAX_PLACES, parseDecimal } from "./decimal.ts";
import { mergeParts, type Part, type Parts } from "./parts.ts";
import { clipText, parseInt64, parseUint64, utf8Len } from "./text.ts";
import { GoSlice, JSONError, decode, isDeep, readValue, zero, type JNode, type Raw, type Shape } from "./json.ts";
import { MAX_ARGS, MAX_DEPTH, MAX_NAME, MAX_NODES, MAX_TEXT, lookupOverload, specialArity, type CallNode, type CompNode, type ENode, type Matcher, type Overload, type Zone } from "./expr.ts";
import { Uint, type Value } from "./value.ts";
import type { DocType, P, PMap } from "./payload.ts";

export const FORMAT = 1;
export const MAX_DOCUMENT = 4 << 20;
const maxTypeDepth = 64;
const maxValueDepth = 34;
const maxConstraints = 8;

/** The caps a document is checked against (evalrt's). */
export const caps = {
  MaxDocument: MAX_DOCUMENT,
  MaxDepth: MAX_DEPTH,
  MaxNodes: MAX_NODES,
  maxArgs: MAX_ARGS,
  maxTypeDepth,
  maxName: MAX_NAME,
  maxText: MAX_TEXT,
  maxValueDepth,
  maxConstraints,
};

/** LoadError is a document refused. */
export class LoadError extends Error {}

const fail = (msg: string): never => {
  throw new LoadError(msg);
};

// The shapes of evalrt's document types, key by key.
const sString: Shape = { k: "string" };
const sBool: Shape = { k: "bool" };
const sInt: Shape = { k: "int" };
const sRaw: Shape = { k: "raw" };
const sStrings: Shape = { k: "slice", of: () => sString };
const sNode: Shape = {
  k: "struct",
  fields: [
    ["k", () => sString],
    ["t", () => sString],
    ["v", () => sRaw],
    ["name", () => sString],
    ["x", () => sNodePtr],
    ["test", () => sBool],
    ["fn", () => sString],
    ["ov", () => sStrings],
    ["member", () => sBool],
    ["args", () => sNodes],
    ["keys", () => sNodes],
    ["why", () => sString],
    ["iter", () => sString],
    ["accu", () => sString],
    ["range", () => sNodePtr],
    ["init", () => sNodePtr],
    ["cond", () => sNodePtr],
    ["step", () => sNodePtr],
    ["result", () => sNodePtr],
    ["re", () => ({ k: "ptr", to: () => sRegex })],
    ["zone", () => ({ k: "ptr", to: () => sZone })],
  ],
};
const sZone: Shape = {
  k: "struct",
  fields: [
    ["off", () => sInt],
    ["err", () => sString],
  ],
};
const sRegex: Shape = {
  k: "struct",
  fields: [
    ["text", () => sString],
    ["err", () => sString],
    ["start", () => sInt],
    ["prog", () => ({ k: "slice", of: () => ({ k: "slice", of: () => sInt }) })],
  ],
};
const sNodePtr: Shape = { k: "ptr", to: () => sNode };
const sNodes: Shape = { k: "slice", of: () => sNodePtr };
const sType: Shape = {
  k: "struct",
  fields: [
    ["kind", () => sString],
    ["elem", () => ({ k: "ptr", to: () => sType })],
    ["object", () => sString],
    ["scale", () => ({ k: "ptr", to: () => sInt })],
    ["date", () => sBool],
  ],
};
const sLit: Shape = { k: "struct", fields: [["t", () => sString], ["v", () => sRaw]] };
const sExpr: Shape = {
  k: "struct",
  fields: [
    ["src", () => sString],
    ["reads", () => sStrings],
    ["deep", () => sBool],
    ["node", () => sNodePtr],
    ["unsupported", () => sString],
    ["type_error", () => sString],
  ],
};
const sField: Shape = {
  k: "struct",
  fields: [
    ["name", () => sString],
    ["type", () => sType],
    ["required", () => sBool],
    ["identity", () => sBool],
    ["enum", () => sStrings],
    ["enum_values", () => ({ k: "slice", of: () => sLit })],
    ["constraints", () => ({ k: "slice", of: () => ({ k: "struct", fields: [["kind", () => sString], ["expr", () => sExpr], ["format", () => sString], ["message", () => sString]] }) })],
  ],
};
const sCase: Shape = { k: "struct", fields: [["name", () => sString], ["expect", () => sString], ["payload", () => sRaw]] };
const sRule: Shape = {
  k: "struct",
  fields: [
    ["id", () => sString],
    ["severity", () => sString],
    ["message", () => sString],
    ["requirements", () => sStrings],
    ["expr", () => ({ k: "ptr", to: () => sExpr })],
    ["cases", () => ({ k: "slice", of: () => sCase })],
  ],
};
const sState: Shape = {
  k: "struct",
  fields: [
    ["name", () => sString],
    ["value", () => sString],
    ["initial", () => sBool],
    ["terminal", () => sBool],
  ],
};
const sTransition: Shape = {
  k: "struct",
  fields: [
    ["from", () => sString],
    ["to", () => sString],
    ["event", () => sString],
    ["target", () => sString],
    ["command", () => sString],
    ["guard", () => ({ k: "ptr", to: () => sExpr })],
    ["effects", () => ({ k: "slice", of: () => ({ k: "struct", fields: [["field", () => sString], ["expr", () => sExpr]] }) })],
  ],
};
const sExample: Shape = {
  k: "struct",
  fields: [
    ["from", () => sString],
    ["event", () => sString],
    ["outcome", () => sString],
    ["to", () => sString],
  ],
};
const sMachine: Shape = {
  k: "struct",
  fields: [
    ["name", () => sString],
    ["field", () => sString],
    ["states", () => ({ k: "slice", of: () => sState })],
    ["transitions", () => ({ k: "slice", of: () => sTransition })],
    ["examples", () => ({ k: "slice", of: () => sExample })],
  ],
};
const sObject: Shape = {
  k: "struct",
  fields: [
    ["name", () => sString],
    ["kind", () => sString],
    ["fields", () => ({ k: "slice", of: () => sField })],
    ["rules", () => ({ k: "slice", of: () => sRule })],
    ["names", () => ({ k: "slice", of: () => ({ k: "struct", fields: [["name", () => sString], ["target", () => sString]] }) })],
    ["machines", () => ({ k: "slice", of: () => sMachine })],
  ],
};
const sFlowEvent: Shape = {
  k: "struct",
  fields: [
    ["when", () => sString],
    ["event", () => sString],
    ["target", () => sString],
    ["targets", () => sStrings],
    ["every", () => sBool],
  ],
};
const sFlow: Shape = {
  k: "struct",
  fields: [
    ["name", () => sString],
    ["unsupported", () => sString],
    [
      "instances",
      () => ({
        k: "slice",
        of: () => ({
          k: "struct",
          fields: [
            ["name", () => sString],
            ["object", () => sString],
            ["implicit", () => sBool],
            ["starts", () => ({ k: "slice", of: () => ({ k: "struct", fields: [["machine", () => sString], ["state", () => sString]] }) })],
            ["with", () => sRaw],
          ],
        }),
      }),
    ],
    [
      "steps",
      () => ({
        k: "slice",
        of: () => ({
          k: "struct",
          fields: [
            ["command", () => sString],
            ["event", () => sString],
            ["target", () => sString],
            ["targets", () => sStrings],
            ["named", () => sStrings],
            ["holds", () => sStrings],
            ["releases", () => sStrings],
            ["failures", () => ({ k: "slice", of: () => sFlowEvent })],
          ],
        }),
      }),
    ],
    ["interruptions", () => ({ k: "slice", of: () => sFlowEvent })],
    ["held", () => sStrings],
    ["examples", () => ({ k: "slice", of: () => ({ k: "struct", fields: [["interrupt", () => sInt], ["status", () => sString], ["at", () => sInt]] }) })],
  ],
};
const sDocument: Shape = {
  k: "struct",
  fields: [
    ["format", () => sInt],
    ["generator", () => sString],
    ["domainforge", () => sString], // an older bundle's build version: read, ignored
    ["model", () => sString],
    ["fingerprint", () => sString],
    ["imported", () => sStrings],
    ["objects", () => ({ k: "slice", of: () => sObject })],
    ["flows", () => ({ k: "slice", of: () => sFlow })],
  ],
};

type GoStruct = Map<string, unknown>;

function str(m: GoStruct, k: string): string {
  return m.get(k) as string;
}

function items(v: unknown): unknown[] {
  return v instanceof GoSlice ? v.items() : [];
}

function strs(v: unknown): string[] | null {
  return v instanceof GoSlice ? (v.items() as string[]) : null;
}

/** Loaded types: what the evaluator runs. */
export type Field = {
  name: string;
  typ: DocType;
  required: boolean;
  identity: boolean;
  enum: string[];
  enumValues: Value[];
  constraints: { kind: string; ex: Expression; message: string }[];
};

export type Expression = { src: string; reads: string[]; deep: boolean; node: ENode | null; unsupported: string; typeError: string };

export type Rule = { id: string; severity: string; message: string; requirements: string[]; obj: Obj; ex: Expression | null };

export type MState = { name: string; value: string; initial: boolean; terminal: boolean };

export type Transition = { key: string; from: string; to: string; event: string; target: string; guard: Expression | null; effects: { field: Field; ex: Expression }[] };

export type Machine = { name: string; field: string; states: MState[]; byName: Map<string, MState>; transitions: Transition[] };

/** MachineExample is one step DomainForge took at generation: from a state on an event, with an empty state and payload. */
export type MachineExample = { object: string; machine: string; from: string; event: string; outcome: string; to: string };

export type Obj = {
  name: string;
  kind: string;
  fields: Field[];
  byName: Map<string, Field>;
  rules: Rule[];
  machines: Machine[];
  /** names are the names the object writes and what each resolves to ("" for nothing). */
  names: Map<string, string>;
};

export type DocCase = { rule: string; name: string; expect: string; payload: PMap };

/** FlowInstance is an instance a flow run drives: a declared one, or the implicit instance of an object (named by it). */
export type FlowInstance = { name: string; o: Obj; implicit: boolean; starts: Map<string, string>; with: PMap | null };

/** FlowEvent is a failure path or an interruption (when names it): its event as the flow writes it, what that resolves to, and its targets. */
export type FlowEvent = { when: string; event: string; target: string; targets: FlowInstance[] };

export type FlowStep = {
  command: string;
  event: string;
  target: string;
  targets: FlowInstance[];
  named: string[];
  holds: string[];
  releases: string[];
  failures: FlowEvent[];
};

export type Flow = {
  name: string;
  unsupported: string;
  instances: FlowInstance[];
  byName: Map<string, FlowInstance>;
  steps: FlowStep[];
  byCommand: Map<string, number>;
  interruptions: FlowEvent[];
  held: Set<string>;
};

/** FlowExample is one run DomainForge made at generation: with no inputs, or with interruption interrupt (1 the first) before the first step. */
export type FlowExample = { flow: string; interrupt?: number; interrupt_at?: string; status: string; at?: number };

export type Loaded = {
  /** parts are the runtime parts the document was loaded with. */
  parts: Parts;
  model: string;
  fingerprint: string;
  objects: Map<string, Obj>;
  order: Obj[];
  rules: Map<string, Rule>;
  cases: DocCase[];
  imported: Set<string>;
  examples: MachineExample[];
  flows: Map<string, Flow>;
  flowOrder: Flow[];
  flowExamples: FlowExample[];
};

/** jsonFloat is strconv.ParseFloat of a JSON number's text (no hex, underscores or infinities: the same correctly rounded double as Number), undefined past the double range. */
function jsonFloat(text: string): number | undefined {
  const f = Number(text);
  return Number.isFinite(f) ? f : undefined;
}

/** needs refuses a document that needs a part the runtime was generated without. */
function needs(parts: Parts, part: "time" | "decimal" | "machine" | "flow" | "regex", what: string): void {
  if (!parts.names.has(part)) {
    fail(`${what} needs the runtime's ${part} part, which this module was generated without (the bundle it was generated for has none): regenerate it from a model that uses it`);
  }
}

/** loadDocument reads and checks a bundle document with the runtime parts parts; it throws a LoadError when it is refused. */
export function loadDocument(data: string, partList: readonly Part[] = []): Loaded {
  const parts = mergeParts(partList);
  if (data.length > MAX_DOCUMENT || utf8Len(data) > MAX_DOCUMENT) fail(`the bundle is more than ${MAX_DOCUMENT} bytes`);
  let doc: GoStruct;
  try {
    let i = 0;
    while (i < data.length && " \t\r\n".includes(data.charAt(i))) i++;
    const [node, end] = readValue(data, i);
    doc = decode(sDocument, node, zero(sDocument), 0) as GoStruct;
    checkRest(data, end);
  } catch (e) {
    if (e instanceof JSONError) fail(`the bundle does not read: ${e.message}`);
    throw e;
  }
  if (doc.get("format") !== FORMAT) fail(`the bundle is format ${String(doc.get("format"))}; this runtime reads format ${FORMAT}`);
  if (str(doc, "generator") !== "domainforge") fail("the bundle was not generated by domainforge");
  const objs = items(doc.get("objects")) as GoStruct[];
  const out: Loaded = {
    parts,
    model: str(doc, "model"),
    fingerprint: str(doc, "fingerprint"),
    objects: new Map(),
    order: [],
    rules: new Map(),
    cases: [],
    imported: new Set(),
    examples: [],
    flows: new Map(),
    flowOrder: [],
    flowExamples: [],
  };
  for (const d of objs) {
    const o = loadObject(out, d);
    out.objects.set(o.name, o);
    out.order.push(o);
  }
  for (const o of out.order) {
    for (const f of o.fields) checkRefs(out, o, f, f.typ);
  }
  loadMachines(out, doc, objs);
  for (const df of items(doc.get("flows")) as GoStruct[]) {
    needs(parts, "flow", "a flow");
    let f: Flow;
    try {
      f = loadFlow(out, df);
    } catch (err) {
      if (err instanceof LoadError) fail(`flow ${clipText(str(df, "name"))}: ${err.message}`);
      throw err;
    }
    if (out.flows.has(f.name)) fail(`flow ${f.name} is in the bundle twice`);
    out.flows.set(f.name, f);
    out.flowOrder.push(f);
  }
  return out;
}

const maxFlowTargets = 64;
/** maxFlowNamed is the held instances a step names: its targets, holds and releases, each at most maxFlowTargets. */
const maxFlowNamed = 3 * maxFlowTargets;

/** localObject is the bundle's local object name names (no import), or undefined. */
function localObject(e: Loaded, name: string): Obj | undefined {
  return name.includes(":") ? undefined : e.objects.get(name);
}

/** loadFlow reads and checks one flow (evalrt's flow.go). */
function loadFlow(e: Loaded, d: GoStruct): Flow {
  const name = str(d, "name");
  checkName("a flow's name", name);
  const f: Flow = { name, unsupported: str(d, "unsupported"), instances: [], byName: new Map(), steps: [], byCommand: new Map(), interruptions: [], held: new Set() };
  const dis = items(d.get("instances")) as GoStruct[];
  const dss = items(d.get("steps")) as GoStruct[];
  const dits = items(d.get("interruptions")) as GoStruct[];
  const held = strs(d.get("held")) ?? [];
  const dxs = items(d.get("examples")) as GoStruct[];
  if (f.unsupported !== "") {
    if (dis.length + dss.length + dits.length + held.length + dxs.length > 0) fail("an unsupported flow has nothing else");
    if (utf8Len(f.unsupported) > MAX_TEXT) fail(`its reason is longer than ${MAX_TEXT} bytes`);
    return f;
  }
  for (const di of dis) {
    const iname = str(di, "name");
    checkName("an instance's name", iname);
    if (f.byName.has(iname)) fail(`instance ${clipText(iname)} is listed twice`);
    const o = localObject(e, str(di, "object"));
    if (o === undefined) fail(`instance ${clipText(iname)}: its object ${JSON.stringify(clipText(str(di, "object")))} is no local object of the bundle`);
    const obj = o as Obj;
    const implicit = di.get("implicit") as boolean;
    if (implicit !== (iname === obj.name)) fail(`instance ${clipText(iname)}: an implicit instance is named by its object, and only it`);
    const inst: FlowInstance = { name: iname, o: obj, implicit, starts: new Map(), with: null };
    for (const ds of items(di.get("starts")) as GoStruct[]) {
      const mn = str(ds, "machine");
      const st = str(ds, "state");
      const m = obj.machines.find((x) => x.name === mn);
      if (m === undefined || !m.byName.has(st) || (inst.starts.get(mn) ?? "") !== "") {
        fail(`instance ${clipText(iname)}: a start names no state of its object's machines, or one machine twice`);
      }
      inst.starts.set(mn, st);
    }
    const w = di.get("with") as Raw;
    if (w !== undefined) {
      const v = decodeTyped(w, 0);
      if (!(v instanceof Map)) fail(`instance ${clipText(iname)}: with: is not a mapping`);
      inst.with = v as PMap;
    }
    f.byName.set(iname, inst);
    f.instances.push(inst);
  }
  for (const n of held) {
    const inst = f.byName.get(n);
    if (inst === undefined || inst.implicit || f.held.has(n)) fail(`a held instance ${JSON.stringify(clipText(n))} is no declared instance, or is listed twice`);
    f.held.add(n);
  }
  const targets = (names: string[] | null): FlowInstance[] => {
    const ns = names ?? [];
    if (ns.length > maxFlowTargets) fail(`more than ${maxFlowTargets} targets`);
    const out: FlowInstance[] = [];
    for (const n of ns) {
      const inst = f.byName.get(n);
      if (inst === undefined || out.includes(inst)) fail(`a target ${JSON.stringify(clipText(n))} is no instance, or is named twice`);
      out.push(inst as FlowInstance);
    }
    return out;
  };
  const event = (ev: string, target: string): void => {
    if (utf8Len(ev) > MAX_NAME || (ev === "" && target !== "")) fail(`an event ${JSON.stringify(clipText(ev))} that is too long, or a target with no event`);
    if (target !== "" && localObject(e, target) === undefined) fail(`an event resolves to ${JSON.stringify(clipText(target))}, which is no local object of the bundle`);
  };
  const lockNames = (names: string[], limit: number): void => {
    if (names.length > limit) fail(`more than ${limit} locks`);
    names.forEach((n, i) => {
      if (!f.held.has(n) || names.slice(0, i).includes(n)) fail(`a lock ${JSON.stringify(clipText(n))} of no held instance, or named twice`);
    });
  };
  const flowEv = (df: GoStruct, what: string): FlowEvent => {
    const when = str(df, "when");
    if (utf8Len(when) > MAX_TEXT) fail(`${what}: its when is longer than ${MAX_TEXT} bytes or not UTF-8`);
    try {
      event(str(df, "event"), str(df, "target"));
      return { when, event: str(df, "event"), target: str(df, "target"), targets: targets(strs(df.get("targets"))) };
    } catch (err) {
      if (err instanceof LoadError) fail(`${what}: ${err.message}`);
      throw err;
    }
  };
  dss.forEach((ds, k) => {
    const command = str(ds, "command");
    checkName("a step's command", command);
    if (f.byCommand.has(command)) fail(`step ${clipText(command)} is listed twice`);
    const st: FlowStep = {
      command,
      event: str(ds, "event"),
      target: str(ds, "target"),
      targets: [],
      named: strs(ds.get("named")) ?? [],
      holds: strs(ds.get("holds")) ?? [],
      releases: strs(ds.get("releases")) ?? [],
      failures: [],
    };
    try {
      event(st.event, st.target);
      st.targets = targets(strs(ds.get("targets")));
      lockNames(st.named, maxFlowNamed);
      lockNames(st.holds, maxFlowTargets);
      lockNames(st.releases, maxFlowTargets);
    } catch (err) {
      if (err instanceof LoadError) fail(`step ${clipText(command)}: ${err.message}`);
      throw err;
    }
    (items(ds.get("failures")) as GoStruct[]).forEach((df, j) => {
      const fe = flowEv(df, `step ${clipText(command)} failure ${j + 1}`);
      if (df.get("every") as boolean) fail(`step ${clipText(command)} failure ${j + 1}: every is an interruption's`);
      st.failures.push(fe);
    });
    f.byCommand.set(command, k);
    f.steps.push(st);
  });
  dits.forEach((di, j) => {
    const fe = flowEv(di, `interruption ${j + 1}`);
    if (di.get("every") as boolean) {
      if (fe.targets.length > 0) fail(`interruption ${j + 1} names targets and every instance`);
      fe.targets = f.instances;
    }
    f.interruptions.push(fe);
  });
  for (const dx of dxs) {
    const status = str(dx, "status");
    if (!["done", "failed", "stuck", "interrupted"].includes(status)) fail(`an example's status ${JSON.stringify(clipText(status))}`);
    const it = dx.get("interrupt") as number;
    const at = dx.get("at") as number;
    if (it < 0 || it > f.interruptions.length || (it > 0 && f.steps.length === 0) || at < 0 || at > f.steps.length || (status === "done") !== (at === 0)) {
      fail("an example names no interruption or step of the flow");
    }
    const x: FlowExample = { flow: f.name, status };
    if (it > 0) {
      x.interrupt = it;
      x.interrupt_at = (f.steps[0] as FlowStep).command;
    }
    if (at > 0) x.at = at;
    e.flowExamples.push(x);
  }
  return f;
}

/** loadMachines reads and checks every object's machines and names, and the imported names (evalrt's machine.go). */
function loadMachines(e: Loaded, doc: GoStruct, objs: GoStruct[]): void {
  for (const n of strs(doc.get("imported")) ?? []) {
    checkName("an imported name", n);
    e.imported.add(n);
  }
  for (const d of objs) {
    const o = e.objects.get(str(d, "name")) as Obj;
    for (const dn of items(d.get("names")) as GoStruct[]) {
      const k = str(dn, "name");
      const v = str(dn, "target");
      checkName("a name", k);
      if (o.names.has(k)) fail(`object ${o.name}: the name ${JSON.stringify(clipText(k))} is listed twice`);
      if (v !== "" && !e.objects.has(v) && !e.imported.has(v)) {
        fail(`object ${o.name}: the name ${JSON.stringify(clipText(k))} resolves to ${JSON.stringify(clipText(v))}, which the bundle does not have`);
      }
      o.names.set(k, v);
    }
    const dms = items(d.get("machines")) as GoStruct[];
    if (dms.length > 0) needs(e.parts, "machine", `object ${o.name}'s machines`);
    for (const dm of dms) {
      let m: Machine;
      try {
        m = loadMachine(e, o, dm);
      } catch (err) {
        if (err instanceof LoadError) fail(`object ${o.name}: ${err.message}`);
        throw err;
      }
      if (o.machines.some((x) => x.name === m.name)) fail(`object ${o.name} has machine ${m.name} twice`);
      o.machines.push(m);
    }
  }
}

const outcomes = new Set(["fired", "rejected", "blocked", "unknown"]);
const maxEffects = 64;

function loadMachine(e: Loaded, o: Obj, d: GoStruct): Machine {
  const name = str(d, "name");
  checkName("a machine's name", name);
  const field = str(d, "field");
  const m: Machine = { name, field, states: [], byName: new Map(), transitions: [] };
  if (field !== "" && !o.byName.has(field)) fail(`machine ${name}: its field ${JSON.stringify(clipText(field))} is no field of the object`);
  for (const ds of items(d.get("states")) as GoStruct[]) {
    const sn = str(ds, "name");
    try {
      checkName("a state's name", sn);
    } catch (err) {
      if (err instanceof LoadError) fail(`machine ${name}: ${err.message}`);
      throw err;
    }
    if (m.byName.has(sn)) fail(`machine ${name} has state ${sn} twice`);
    const s: MState = { name: sn, value: str(ds, "value"), initial: ds.get("initial") as boolean, terminal: ds.get("terminal") as boolean };
    m.states.push(s);
    m.byName.set(sn, s);
  }
  (items(d.get("transitions")) as GoStruct[]).forEach((dt, k) => {
    const from = str(dt, "from");
    const to = str(dt, "to");
    const event = str(dt, "event");
    const target = str(dt, "target");
    if (!m.byName.has(from) || !m.byName.has(to)) fail(`machine ${name} transition ${k + 1}: a state it names is not the machine's`);
    if (target !== "" && (!e.objects.has(target) || target.includes(":"))) {
      fail(`machine ${name} transition ${k + 1}: its event resolves to ${JSON.stringify(clipText(target))}, which is no local object of the bundle`);
    }
    const des = items(dt.get("effects")) as GoStruct[];
    if (des.length > maxEffects) fail(`machine ${name} transition ${k + 1}: more than ${maxEffects} effects`);
    const t: Transition = { key: `${from}:${event}:${to}`, from, to, event, target, guard: null, effects: [] };
    const dg = dt.get("guard") as GoStruct | null;
    if (dg !== null) {
      try {
        t.guard = loadExpr(dg, e.parts);
      } catch (err) {
        if (err instanceof LoadError) fail(`machine ${name} transition ${t.key} guard: ${err.message}`);
        throw err;
      }
    }
    for (const de of des) {
      const fname = str(de, "field");
      const f = o.byName.get(fname);
      if (f === undefined || t.effects.some((x) => x.field === f)) {
        fail(`machine ${name} transition ${t.key}: an effect on ${JSON.stringify(clipText(fname))}, no field of the object or set twice`);
      }
      try {
        t.effects.push({ field: f as Field, ex: loadExpr(de.get("expr") as GoStruct, e.parts) });
      } catch (err) {
        if (err instanceof LoadError) fail(`machine ${name} transition ${t.key} effect ${fname}: ${err.message}`);
        throw err;
      }
    }
    m.transitions.push(t);
  });
  for (const dx of items(d.get("examples")) as GoStruct[]) {
    const outcome = str(dx, "outcome");
    if (!outcomes.has(outcome)) fail(`machine ${name}: an example's outcome ${JSON.stringify(clipText(outcome))}`);
    const from = str(dx, "from");
    const to = str(dx, "to");
    const event = str(dx, "event");
    if (!m.byName.has(from) || !m.byName.has(to) || event === "") fail(`machine ${name}: an example names a state the machine does not have, or no event`);
    e.examples.push({ object: o.name, machine: name, from, event, outcome, to });
  }
  return m;
}

/** checkRest is what may follow the document: white space only. */
function checkRest(data: string, end: number): void {
  let j = end;
  while (j < data.length && " \t\r\n".includes(data.charAt(j))) j++;
  if (j < data.length) throw new JSONError("text after the document");
}

function checkName(what: string, s: string): void {
  if (s === "" || utf8Len(s) > MAX_NAME) fail(`${what} ${JSON.stringify(clipText(s))} is empty or longer than ${MAX_NAME} bytes`);
}

function loadObject(e: Loaded, d: GoStruct): Obj {
  const name = str(d, "name");
  checkName("an object's name", name);
  if (e.objects.has(name)) fail(`object ${name} is in the bundle twice`);
  const fields = items(d.get("fields")) as GoStruct[];
  const rules = items(d.get("rules")) as GoStruct[];
  const o: Obj = { name, kind: str(d, "kind"), fields: [], byName: new Map(), rules: [], machines: [], names: new Map() };
  for (const df of fields) {
    const f = loadField(name, df, e.parts);
    if (o.byName.has(f.name)) fail(`object ${name} has field ${f.name} twice`);
    o.fields.push(f);
    o.byName.set(f.name, f);
  }
  for (const dr of rules) {
    const [r, cases] = loadRule(o, dr, e.parts);
    e.cases.push(...cases);
    o.rules.push(r);
    if (!e.rules.has(r.id)) e.rules.set(r.id, r);
  }
  return o;
}

const typeKinds = new Set(["string", "int", "double", "decimal", "bool", "timestamp", "duration", "list", "object", "dyn"]);

function toType(m: GoStruct, depth: number, parts: Parts): DocType {
  if (isDeep(m)) fail(`its type nests more than ${maxTypeDepth} levels`);
  const kind = str(m, "kind");
  const elem = m.get("elem") as GoStruct | null;
  const object = str(m, "object");
  const scale = m.get("scale") as number | null;
  const date = m.get("date") as boolean;
  if (depth > maxTypeDepth) fail(`its type nests more than ${maxTypeDepth} levels`);
  if (!typeKinds.has(kind)) fail(`type kind ${JSON.stringify(clipText(kind))}`);
  if (kind === "list" && elem === null) fail("a list type with no element type");
  if (kind !== "list" && elem !== null) fail(`a ${kind} type with an element type`);
  if ((kind === "object") !== (object !== "")) fail("an object type must name its object, and only it");
  if (scale !== null && (kind !== "decimal" || scale < 0 || scale > DEC_MAX_PLACES)) fail("a scale on a type that is not a decimal, or out of range");
  if (date && kind !== "timestamp") fail("date on a type that is not a timestamp");
  if (kind === "timestamp" || kind === "duration") needs(parts, "time", `a ${kind} type`);
  if (kind === "decimal") needs(parts, "decimal", "a decimal type");
  return { kind, elem: elem === null ? null : toType(elem, depth + 1, parts), object, scale, date };
}

function checkRefs(e: Loaded, o: Obj, f: Field, t: DocType): void {
  if (t.kind === "object" && !e.objects.has(t.object)) {
    fail(`object ${o.name} field ${f.name}: its type names object ${JSON.stringify(clipText(t.object))}, which the bundle does not have`);
  }
  if (t.elem !== null) checkRefs(e, o, f, t.elem);
}

function loadField(obj: string, df: GoStruct, parts: Parts): Field {
  const name = str(df, "name");
  checkName("a field's name", name);
  let typ: DocType;
  try {
    typ = toType(df.get("type") as GoStruct, 0, parts);
  } catch (err) {
    if (err instanceof LoadError) fail(`object ${obj} field ${name}: ${err.message}`);
    throw err;
  }
  const en = strs(df.get("enum"));
  const evs = items(df.get("enum_values")) as GoStruct[];
  const cs = items(df.get("constraints")) as GoStruct[];
  if (cs.length > maxConstraints) fail(`object ${obj} field ${name}: more than ${maxConstraints} constraints`);
  const f: Field = { name, typ, required: df.get("required") as boolean, identity: df.get("identity") as boolean, enum: en ?? [], enumValues: [], constraints: [] };
  for (const l of evs) f.enumValues.push(litValue(str(l, "t"), l.get("v") as Raw, parts));
  for (const dc of cs) {
    const kind = str(dc, "kind");
    const format = str(dc, "format");
    const message = str(dc, "message");
    if (["min", "max", "min_length", "max_length", "pattern"].includes(kind)) {
      if (format !== "" || message !== "") fail(`object ${obj} field ${name}: a ${kind} constraint with a format`);
    } else if (kind === "format") {
      if (format === "" || message === "" || utf8Len(format) > MAX_NAME || utf8Len(message) > 1024) fail(`object ${obj} field ${name}: a format constraint without a format or message, or past their size`);
    } else fail(`object ${obj} field ${name}: constraint kind ${JSON.stringify(clipText(kind))}`);
    f.constraints.push({ kind, ex: loadExpr(dc.get("expr") as GoStruct, parts), message });
  }
  return f;
}

function loadRule(o: Obj, dr: GoStruct, parts: Parts): [Rule, DocCase[]] {
  const id = str(dr, "id");
  checkName("a rule's ID", id);
  const severity = str(dr, "severity");
  if (severity !== "error" && severity !== "warning" && severity !== "info") fail(`rule ${id}: severity ${JSON.stringify(clipText(severity))}`);
  const message = str(dr, "message");
  const reqs = strs(dr.get("requirements"));
  const cases = items(dr.get("cases")) as GoStruct[];
  const r: Rule = { id, severity, message, requirements: reqs ?? [], obj: o, ex: null };
  const de = dr.get("expr") as GoStruct | null;
  if (de !== null) r.ex = loadExpr(de, parts);
  const out: DocCase[] = [];
  cases.forEach((dc, j) => {
    const expect = str(dc, "expect");
    if (expect !== "pass" && expect !== "fail") fail(`rule ${id} case ${j + 1}: expect ${JSON.stringify(clipText(expect))}`);
    const pv = decodeTyped(dc.get("payload") as Raw, 0);
    if (!(pv instanceof Map)) fail(`rule ${id} case ${j + 1}: the payload is not a mapping`);
    out.push({ rule: id, name: str(dc, "name"), expect, payload: pv as PMap });
  });
  return [r, out];
}

function loadExpr(d: GoStruct, parts: Parts): Expression {
  const src = str(d, "src");
  const reads = strs(d.get("reads"));
  if (utf8Len(src) > MAX_TEXT) fail(`its source is longer than ${MAX_TEXT} bytes`);
  const unsupported = str(d, "unsupported");
  const typeError = str(d, "type_error");
  const node = d.get("node") as GoStruct | null;
  const set = (unsupported !== "" ? 1 : 0) + (typeError !== "" ? 1 : 0) + (node !== null ? 1 : 0);
  if (set !== 1) fail("an expression must have exactly one of node, unsupported and type_error");
  const ex: Expression = { src, reads: reads ?? [], deep: d.get("deep") as boolean, node: null, unsupported, typeError };
  if (node !== null) ex.node = compileNode(node, 0, { n: 0 }, parts);
  return ex;
}

function compileNode(n: GoStruct | null, depth: number, count: { n: number }, parts: Parts): ENode {
  if (n === null) fail("a node is missing");
  if (depth > MAX_DEPTH || isDeep(n)) fail(`the expression nests more than ${MAX_DEPTH} levels`);
  const m = n as GoStruct;
  if (++count.n > MAX_NODES) fail(`the expression has more than ${MAX_NODES} nodes`);
  const kids = (v: unknown): ENode[] => (items(v) as (GoStruct | null)[]).map((c) => compileNode(c, depth + 1, count, parts));
  const k = str(m, "k");
  switch (k) {
    case "lit":
      return { k: "lit", lit: litValue(str(m, "t"), m.get("v") as Raw, undefined) };
    case "var": {
      const name = str(m, "name");
      checkName("a variable", name);
      return { k: "var", name };
    }
    case "sel": {
      const name = str(m, "name");
      checkName("a field", name);
      const x = compileNode(m.get("x") as GoStruct | null, depth + 1, count, parts);
      return { k: "sel", name, x, test: m.get("test") as boolean };
    }
    case "call": {
      const fn = str(m, "fn");
      checkName("a function", fn);
      const argNodes = items(m.get("args"));
      const ov = strs(m.get("ov")) ?? [];
      if (argNodes.length > MAX_ARGS || ov.length > MAX_ARGS) fail(`a call has more than ${MAX_ARGS} arguments or overloads`);
      const args = kids(m.get("args"));
      let re: Matcher | undefined;
      const dre = m.get("re") as GoStruct | null;
      if (dre !== null) {
        if (fn !== "matches" || args.length !== 2) fail(`a pattern on a call of ${clipText(fn)}`);
        needs(parts, "regex", "a regular expression");
        const prog = items(dre.get("prog")).map((ins) => items(ins) as number[]);
        const c = (parts.regex as NonNullable<Parts["regex"]>).compile(str(dre, "text"), str(dre, "err"), dre.get("start") as number, prog);
        if (typeof c === "string") fail(c);
        re = c as Matcher;
      }
      let zone: Zone | undefined;
      const dz = m.get("zone") as GoStruct | null;
      if (dz !== null) {
        needs(parts, "time", "a timestamp getter's zone");
        if (specialArity(fn) !== undefined || ov.length !== 1 || lookupOverload(ov[0] ?? "", parts)?.zoned === undefined || args.length !== 2) {
          fail(`a zone on a call of ${clipText(fn)}`);
        }
        const err = str(dz, "err");
        const off = dz.get("off") as number;
        if (utf8Len(err) > MAX_TEXT) fail("a zone's error is too long");
        if (off < -86400 || off > 86400) fail("a zone's offset is out of range");
        zone = { off, err };
      }
      const want = specialArity(fn);
      if (want !== undefined) {
        if (args.length !== want) fail(`${fn} takes ${want} arguments, not ${args.length}`);
        return re === undefined ? { k: "call", fn, ovs: [], missing: "", args } : { k: "call", fn, ovs: [], missing: "", args, re };
      }
      if (ov.length === 0) fail(`a call of ${clipText(fn)} names no overload`);
      let missing = "";
      const ovs: Overload[] = [];
      for (const id of ov) {
        const o = lookupOverload(id, parts);
        if (o === undefined) {
          if (missing === "") missing = id;
          continue;
        }
        ovs.push(o);
      }
      const call: CallNode = { k: "call", fn, ovs, missing, args };
      if (re !== undefined) call.re = re;
      if (zone !== undefined) call.zone = zone;
      return call;
    }
    case "list":
      return { k: "list", args: kids(m.get("args")) };
    case "map": {
      if (items(m.get("keys")).length !== items(m.get("args")).length) fail("a map whose keys and values differ in number");
      const keys = kids(m.get("keys"));
      const vals = kids(m.get("args"));
      return { k: "map", keys, args: vals };
    }
    case "comp": {
      const iter = str(m, "iter");
      const accu = str(m, "accu");
      checkName("an iteration variable", iter);
      checkName("an accumulator", accu);
      if (iter === accu) fail("a comprehension whose iteration variable is its accumulator");
      const part = (key: string) => compileNode(m.get(key) as GoStruct | null, depth + 1, count, parts);
      const c: CompNode = { k: "comp", iter, accu, rng: part("range"), init: part("init"), cond: part("cond"), step: part("step"), result: part("result") };
      markAppend(c);
      return c;
    }
    case "unsupported": {
      const why = str(m, "why");
      if (why === "" || utf8Len(why) > MAX_TEXT) fail("an unsupported node must say why");
      return { k: "unsupported", why };
    }
  }
  return fail(`node kind ${JSON.stringify(clipText(k))}`);
}

// markAppend marks the step's append to the comprehension's own
// accumulator (evalrt's markAppend): when the start is an empty list
// literal and the step is that append, or a ?: with it as one branch and
// the accumulator as the other.
function markAppend(c: CompNode): void {
  if (c.init.k !== "list" || c.init.args.length !== 0) return;
  const isAccu = (x: ENode) => x.k === "var" && x.name === c.accu;
  const isAppend = (x: ENode): boolean =>
    x.k === "call" &&
    x.fn === "_+_" &&
    x.args.length === 2 &&
    isAccu(x.args[0] as ENode) &&
    (x.args[1] as ENode).k === "list" &&
    !readsVar(x.args[1] as ENode, c.accu) &&
    x.re === undefined &&
    x.ovs.length === 1 &&
    (x.ovs[0] as Overload).id === "add_list";
  if (isAppend(c.step)) {
    (c.step as CallNode).app = true;
    return;
  }
  if (c.step.k === "call" && c.step.fn === "_?_:_" && !readsVar(c.step.args[0] as ENode, c.accu)) {
    const a = c.step.args[1] as ENode;
    const b = c.step.args[2] as ENode;
    if (isAppend(a) && isAccu(b)) (a as CallNode).app = true;
    else if (isAppend(b) && isAccu(a)) (b as CallNode).app = true;
  }
}

/** readsVar reports whether x reads the variable name where no comprehension of x's shadows it. */
function readsVar(x: ENode, name: string): boolean {
  switch (x.k) {
    case "var":
      return x.name === name;
    case "sel":
      return readsVar(x.x, name);
    case "comp":
      if (readsVar(x.rng, name) || readsVar(x.init, name)) return true;
      if (x.accu === name) return false;
      if (readsVar(x.result, name)) return true;
      if (x.iter === name) return false;
      return readsVar(x.cond, name) || readsVar(x.step, name);
    case "call":
    case "list":
      return x.args.some((a) => readsVar(a, name));
    case "map":
      return x.args.some((a) => readsVar(a, name)) || x.keys.some((k) => readsVar(k, name));
  }
  return false;
}

// unmarshal* are json.Unmarshal of a raw value into a Go string, a bool
// or a json.Number: undefined when Go's would err.

function unmarshalString(r: Raw): string | undefined {
  if (r === undefined) return undefined;
  if (r.node.t === "null") return "";
  return r.node.t === "str" ? r.node.v : undefined;
}

/** litValue is evalrt's lit.value: a typed literal; enum (the runtime's parts, for an enum's value) allows the enum-only types. */
function litValue(t: string, v: Raw, enum_: Parts | undefined): Value {
  const s = (): string => {
    const x = unmarshalString(v);
    if (x === undefined) fail(`a ${t} literal's value is not a string`);
    return x as string;
  };
  switch (t) {
    case "null":
      if (v !== undefined && v.raw !== "null") fail("a null literal with a value");
      return null;
    case "bool":
      if (v?.raw === "true") return true;
      if (v?.raw === "false") return false;
      return fail("a bool literal that is not true or false");
    case "string":
      return s();
    case "int": {
      const n = parseInt64(s());
      return n === undefined ? fail("an int literal") : n;
    }
    case "uint": {
      const n = parseUint64(s());
      return n === undefined ? fail("a uint literal") : new Uint(n);
    }
    case "double": {
      const x = unmarshalString(v);
      if (x !== undefined) {
        if (x === "NaN") return NaN;
        if (x === "+Inf") return Infinity;
        if (x === "-Inf") return -Infinity;
        return fail(`a double literal ${JSON.stringify(clipText(x))}`);
      }
      if (v === undefined || v.node.t !== "num") return fail("a double literal that is not a number");
      const f = jsonFloat(v.node.text);
      return f === undefined ? fail("a double literal out of range") : f;
    }
  }
  if (enum_ === undefined && t !== "decimal") return fail(`literal type ${JSON.stringify(clipText(t))}`);
  switch (t) {
    case "decimal":
      try {
        return parseDecimal(s());
      } catch (e) {
        if (e instanceof LoadError) throw e;
        return fail("a decimal literal");
      }
    case "timestamp": {
      if (enum_ === undefined) return fail("literal type timestamp");
      needs(enum_, "time", "a timestamp value");
      const ts = (enum_.time as NonNullable<Parts["time"]>).parseDateTime(s());
      return ts === undefined ? fail("a timestamp literal") : ts;
    }
    case "duration": {
      if (enum_ === undefined) return fail("literal type duration");
      needs(enum_, "time", "a duration value");
      const n = parseInt64(s());
      return n === undefined ? fail("a duration literal") : (enum_.time as NonNullable<Parts["time"]>).duration(n);
    }
  }
  return fail(`literal type ${JSON.stringify(clipText(t))}`);
}

/** decodeTyped reads a typed payload value (a rule case's): null, a bool, a string, a list, {"int": …}, {"dec": …}, {"double": …} or {"map": {…}}. */
function decodeTyped(r: Raw, depth: number): P {
  if (depth > maxValueDepth) fail(`the payload nests more than ${maxValueDepth} levels`);
  if (r === undefined) return fail("an empty value");
  const n = r.node;
  switch (n.t) {
    case "null":
      return null;
    case "bool":
      return n.v;
    case "str":
      return n.v;
    case "arr":
      return n.items.map((it) => decodeTyped({ raw: it.raw, node: it }, depth + 1));
    case "obj":
      return decodeTagged(n, depth);
  }
  return fail("a value that does not read");
}

function lastWins(entries: [string, JNode][]): Map<string, JNode> {
  const m = new Map<string, JNode>();
  for (const [k, v] of entries) m.set(k, v);
  return m;
}

function decodeTagged(n: { entries: [string, JNode][] }, depth: number): P {
  const tag = lastWins(n.entries);
  if (tag.size !== 1) fail("a tagged value must have exactly one key");
  const [k, v] = [...tag][0] as [string, JNode];
  const raw: Raw = { raw: v.raw, node: v };
  switch (k) {
    case "int": {
      const s = unmarshalString(raw);
      if (s === undefined) fail("an int value that is not a string");
      const x = parseInt64(s as string);
      return x === undefined ? fail("an int value") : x;
    }
    case "dec": {
      const s = unmarshalString(raw);
      if (s === undefined) fail("a decimal value that is not a string");
      try {
        return parseDecimal(s as string);
      } catch {
        return fail("a decimal value");
      }
    }
    case "double":
      return litValue("double", raw, undefined) as number;
    case "map": {
      if (v.t === "null") return new Map();
      if (v.t !== "obj") return fail("a map that does not read");
      const out: PMap = new Map();
      for (const [mk, mv] of lastWins(v.entries)) out.set(mk, decodeTyped({ raw: mv.raw, node: mv }, depth + 1));
      return out;
    }
  }
  return fail(`a tagged value ${JSON.stringify(clipText(k))}`);
}


/** compileNodeText reads and compiles one node's JSON, as a document's expression is (the step vectors' hook); it throws a LoadError when it is refused. */
export function compileNodeText(text: string, partList: readonly Part[] = []): ENode {
  let n: unknown;
  try {
    const [node] = readValue(text, 0);
    n = decode(sNodePtr, node, null, 0);
  } catch (e) {
    if (e instanceof JSONError) fail(`the node does not read: ${e.message}`);
    throw e;
  }
  return compileNode(n as GoStruct | null, 0, { n: 0 }, mergeParts(partList));
}
