package gen

// The eval target's TypeScript module (gen/eval/ts): bundle.ts (the same
// document text as bundle.json), index.ts (the typed API), the runtime
// (internal/gen/evalrt/ts, written out with a header) and eval.test.ts
// (every rule case through testRule, under node:test).

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalTSRuntime is the TypeScript runtime's source.
//
//go:embed evalrt/ts/*.ts
var evalTSRuntime embed.FS

// evalTSParts are the runtime's optional parts (evalrt/ts/parts.ts), each
// a file written only when the bundle uses it: its name, its file and
// what index.ts imports from it.
var evalTSParts = []struct{ name, file, export string }{
	{"time", "time.ts", "timePart"},
	{"decimal", "decfield.ts", "decimalPart"},
	{"float", "strconv.ts", "floatPart"},
	{"machine", "machine.ts", "machinePart"},
	{"flow", "flow.ts", "flowPart"},
	{"strings", "strings.ts", "stringsPart"},
	{"math", "math.ts", "mathPart"},
	{"lists", "lists.ts", "listsPart"},
	{"regex", "regex.ts", "regexPart"},
}

// evalTSPartNeeds are the parts a part runs on (its file imports
// theirs): wherever it is written, they are too.
var evalTSPartNeeds = map[string][]string{"flow": {"machine"}}

// evalTSPartFile reports whether a runtime file is an optional part's.
func evalTSPartFile(name string) bool {
	for _, p := range evalTSParts {
		if p.file == name {
			return true
		}
	}
	return false
}

// evalTSUses is the optional parts the bundle's objects use: time for a
// timestamp or duration type or value, decimal for a decimal type or an
// @dec overload, float for string_to_double. It over-approximates (a
// part written and unused costs only its bytes; one missing makes the
// module refuse its own bundle, which T2 would catch).
func evalTSUses(objs []*evalObject) map[string]bool {
	use := map[string]bool{}
	var typ func(t *model.ExprType)
	typ = func(t *model.ExprType) {
		if t == nil {
			return
		}
		switch t.Kind {
		case model.ExprTimestamp, model.ExprDuration:
			use["time"] = true
		case model.ExprDecimal:
			use["decimal"] = true
		}
		typ(t.Elem)
	}
	lit := func(t string) {
		switch t {
		case "timestamp", "duration":
			use["time"] = true
		case "decimal":
			use["decimal"] = true
		}
	}
	ex := func(e *evalExpr) {
		if e != nil {
			evalTSNodeUses(e.Node, use)
		}
	}
	for _, o := range objs {
		for _, f := range o.Fields {
			typ(&f.Type)
			for _, l := range f.EnumValues {
				lit(l.T)
			}
			for _, c := range f.Constraints {
				ex(&c.Expr)
			}
		}
		for _, r := range o.Rules {
			ex(r.Expr)
		}
		for _, m := range o.Machines {
			use["machine"] = true
			for _, t := range m.Transitions {
				ex(t.Guard)
				for i := range t.Effects {
					ex(&t.Effects[i].Expr)
				}
			}
		}
	}
	return use
}

// evalTSNodeUses adds the parts an expression's node uses to use.
func evalTSNodeUses(n *evalrt.Node, use map[string]bool) {
	if n == nil {
		return
	}
	switch n.T {
	case "timestamp", "duration":
		use["time"] = true
	case "decimal":
		use["decimal"] = true
	}
	if strings.HasPrefix(n.Fn, "@dec.") {
		use["decimal"] = true
	}
	for _, id := range n.Ov {
		if p := evalTSOverloadPart(id); p != "" {
			use[p] = true
		}
	}
	if n.Re != nil {
		use["regex"] = true
	}
	for _, c := range []*evalrt.Node{n.X, n.Range, n.Init, n.Cond, n.Step, n.Result} {
		evalTSNodeUses(c, use)
	}
	for _, a := range n.Args {
		evalTSNodeUses(a, use)
	}
	for _, k := range n.Keys {
		evalTSNodeUses(k, use)
	}
}

// evalTSOverloadPart is the part an overload ID is in ("" for the core's).
func evalTSOverloadPart(id string) string {
	switch {
	case strings.HasPrefix(id, "@dec."), strings.Contains(id, "decimal"):
		return "decimal"
	case strings.Contains(id, "timestamp"), strings.Contains(id, "duration"):
		return "time"
	case id == "string_to_double":
		return "float"
	case strings.HasPrefix(id, "math_"):
		return "math"
	case id == "strings_quote", strings.HasPrefix(id, "string_") && !strings.HasPrefix(id, "string_to_") && id != "string_size":
		return "strings"
	case strings.HasPrefix(id, "list_") && id != "list_size":
		return "lists"
	case id == "matches", id == "matches_string":
		return "regex"
	}
	return ""
}

// evalTSPartName is the part a part's file holds.
func evalTSPartName(file string) string {
	for _, p := range evalTSParts {
		if p.file == file {
			return p.name
		}
	}
	return ""
}

// evalTSRuntimeFiles are the TypeScript runtime's files, by name: the
// core and every part.
func evalTSRuntimeFiles() []evalSourceFile {
	var out []evalSourceFile
	entries, _ := fs.ReadDir(evalTSRuntime, "evalrt/ts")
	for _, en := range entries {
		n := en.Name()
		if !strings.HasSuffix(n, ".ts") {
			continue
		}
		data, err := fs.ReadFile(evalTSRuntime, "evalrt/ts/"+n)
		if err != nil {
			panic(fmt.Sprintf("read the eval TypeScript runtime: %v", err)) // embedded: a bug
		}
		out = append(out, evalSourceFile{name: n, src: string(data)})
	}
	return out
}

// tsHeader is the generated-code line a TypeScript file starts with.
func (b *evalBuild) tsHeader() string {
	return "// Code generated by DomainForge from the model " + evalSafe(model.URIScheme+b.g.p.Namespace) +
		" (domainforge gen eval). DO NOT EDIT."
}

// tsString is s as a TypeScript string literal (JSON's, which JavaScript
// reads as the same string).
func tsString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		panic(fmt.Sprintf("encode a string: %v", err)) // a string always encodes
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// tsPackage writes the TypeScript module: bundle.ts, index.ts, the
// runtime (the core, and the parts the bundle uses) and the test.
func (b *evalBuild) tsPackage(data []byte, objs []*evalObject) []*File {
	use := evalTSUses(objs)
	if len(b.flowList) > 0 {
		use["flow"] = true
	}
	for p, needs := range evalTSPartNeeds {
		for _, n := range needs {
			use[n] = use[n] || use[p]
		}
	}
	out := []*File{b.bundleTS(data, objs), b.file("ts/index.ts", b.indexTS(objs, use), objs)}
	for _, rf := range evalTSRuntimeFiles() {
		if evalTSPartFile(rf.name) && !use[evalTSPartName(rf.name)] {
			continue
		}
		out = append(out, b.file("ts/runtime/"+rf.name, []byte(b.tsHeader()+"\n\n"+rf.src), objs))
	}
	if b.cfg.Get("tests") == "true" {
		body := evalTSTestBody + evalTSSchemaTestBody(objs, b.emptyOK)
		if slices.ContainsFunc(objs, func(o *evalObject) bool { return len(o.Machines) > 0 }) {
			body += evalTSMachineTestBody
		}
		if len(b.flowList) > 0 {
			body += evalTSFlowTestBody
		}
		out = append(out, b.file("ts/eval.test.ts", []byte(b.tsHeader()+"\n"+body), objs))
	}
	return out
}

// bundleTS is bundle.ts: the document's lines, each a string literal, so
// the text it exports is bundle.json's, byte for byte (each line traced as
// bundle.json's is).
func (b *evalBuild) bundleTS(data []byte, objs []*evalObject) *File {
	e := newEmitter()
	proj := b.g.src.project
	e.line(proj, "", b.tsHeader())
	e.line(proj, "", "")
	e.line(proj, "", "/** bundle is the model's expression document: the same text as bundle.json. */")
	e.line(proj, "", "export const bundle: string = [")
	lines := strings.SplitAfter(string(data), "\n")
	for i, l := range lines {
		if l == "" {
			continue
		}
		src := proj
		if i < len(b.lineSrc) {
			src = b.lineSrc[i]
		}
		e.line(src, "", "  "+tsString(l)+",")
	}
	e.line(proj, "", `].join("");`)
	return b.g.file(b.cfg.Output+"/ts/bundle.ts", TargetEval, e.done())
}

// tsFieldType is a field's input type in index.ts.
func tsFieldType(t *model.ExprType, names map[string]bool) string {
	switch t.Kind {
	case model.ExprString, model.ExprTimestamp, model.ExprDuration:
		return "string"
	case model.ExprInt:
		return "number | bigint | JsonNumber"
	case model.ExprDouble:
		return "number | Double | JsonNumber"
	case model.ExprDecimal:
		return "string | number | bigint | Decimal | JsonNumber"
	case model.ExprBool:
		return "boolean"
	case model.ExprList:
		if t.Elem == nil {
			return "unknown[]"
		}
		return "Array<" + tsFieldType(t.Elem, names) + " | null>"
	case model.ExprObject:
		if names[t.Object] {
			return "States[" + tsString(t.Object) + "]"
		}
	}
	return "unknown"
}

// indexTS is index.ts: the types of the model's states, its object and
// rule names, and the API over the bundle, typed by them.
func (b *evalBuild) indexTS(objs []*evalObject, use map[string]bool) []byte {
	names := map[string]bool{}
	for _, o := range objs {
		names[o.Name] = true
	}
	var sb strings.Builder
	sb.WriteString(b.tsHeader() + "\n\n")
	sb.WriteString(`// The model's evaluator (docs/generation.md, eval): checkObject is
// "object check", testRule is "rule test", cases lists every rule case.

import { bundle } from "./bundle.ts";
import { load as loadWith, type Case, type Evaluator, type ObjectCheck, type RuleResult } from "./runtime/object.ts";
import type { Decimal } from "./runtime/decimal.ts";
import type { Part } from "./runtime/parts.ts";
import type { Double, JsonNumber } from "./runtime/payload.ts";
`)
	if len(objs) > 0 { // a model with no object has no validator to make (noUnusedLocals)
		sb.WriteString(`import { objectSchema, type ObjectSchema } from "./runtime/standard.ts";` + "\n")
	}
	var partNames []string
	for _, p := range evalTSParts {
		if use[p.name] {
			sb.WriteString("import { " + p.export + " } from \"./runtime/" + p.file + "\";\n")
			partNames = append(partNames, p.export)
		}
	}
	sb.WriteString(`
export { Evaluator, EvaluationError, type Case, type ErrorInfo, type FieldIssue, type ObjectCheck, type RuleResult } from "./runtime/object.ts";
export { Decimal, decimal } from "./runtime/decimal.ts";
export { Double, JsonNumber, double } from "./runtime/payload.ts";
export { readJSON } from "./runtime/json.ts";
export { bundle } from "./bundle.ts";
export type { Checked, ObjectSchema, ObjectSchemaProps, SchemaIssue, SchemaResult, StandardSchemaV1, StandardTypedV1 } from "./runtime/standard.ts";

/** parts are the runtime's optional parts this module was generated with (the ones its bundle uses). */
const parts: readonly Part[] = [` + strings.Join(partNames, ", ") + `];

/** load reads and checks a bundle document with this module's runtime; it throws when the document is refused (one that needs a part this module lacks included). */
export function load(data: string): Evaluator {
  return loadWith(data, parts);
}

/** Scalar is a value a state's field may hold: a number that is a safe integer is an int, any other a double. */
export type Scalar = string | number | bigint | boolean | Decimal | Double | JsonNumber | null;

/** States are each object's state, by qualified name: every field optional, other keys kept. */
export interface States {
`)
	for _, o := range objs {
		sb.WriteString("  " + tsString(o.Name) + ": {\n")
		seen := map[string]bool{}
		for _, f := range o.Fields {
			if seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			t := f.Type
			sb.WriteString("    " + tsString(f.Name) + "?: " + tsFieldType(&t, names) + " | null;\n")
		}
		sb.WriteString("    [key: string]: unknown;\n  };\n")
	}
	sb.WriteString("}\n\n/** RuleObjects names each rule's object. */\nexport interface RuleObjects {\n")
	var rules []string
	seen := map[string]bool{}
	for _, o := range objs {
		for _, r := range o.Rules {
			if !seen[r.ID] {
				seen[r.ID] = true
				rules = append(rules, r.ID)
				sb.WriteString("  " + tsString(r.ID) + ": " + tsString(o.Name) + ";\n")
			}
		}
	}
	sb.WriteString("}\n\nexport type ObjectName = keyof States;\nexport type RuleId = keyof RuleObjects;\n\n")
	sb.WriteString("/** objectNames are the model's objects, in model order. */\nexport const objectNames: readonly ObjectName[] = [")
	for i, o := range objs {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(tsString(o.Name))
	}
	sb.WriteString("];\n\n/** ruleIds are the model's rules, in model order. */\nexport const ruleIds: readonly RuleId[] = [")
	for i, id := range rules {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(tsString(id))
	}
	sb.WriteString(`];

/** evaluator is the model's bundle, loaded. */
export const evaluator = load(bundle);

/** checkObject checks a state against an object: its fields and its rules ("object check"). */
export function checkObject<K extends ObjectName>(name: K, state: States[K]): ObjectCheck {
  return evaluator.checkObject(name, state);
}

/** testRule evaluates a rule on a payload, as "rule test" does. */
export function testRule<R extends RuleId>(id: R, payload?: States[RuleObjects[R]] | null): RuleResult {
  return evaluator.testRule(id, payload);
}

/** cases lists every rule's test cases, in model order. */
export function cases(): Case[] {
  return evaluator.cases();
}
`)
	b.indexTSSchemas(&sb, objs)
	b.indexTSMachines(&sb, objs)
	b.indexTSFlows(&sb)
	return []byte(sb.String())
}

// indexTSSchemas is index.ts's schemas: a Standard Schema validator per
// object, keyed by its qualified name alone (docs/generation.md, Standard
// Schema): an object's own name could come to name another context's
// object when the first is removed, and no type check would see it.
func (b *evalBuild) indexTSSchemas(sb *strings.Builder, objs []*evalObject) {
	sb.WriteString(`
/** Schemas are a Standard Schema validator for each object, keyed by its qualified name (docs/generation.md, Standard Schema). */
export interface Schemas {
`)
	for _, o := range objs {
		sb.WriteString("  readonly " + tsString(o.Name) + ": ObjectSchema<States[" + tsString(o.Name) + "]>;\n")
	}
	sb.WriteString(`}

/** schemas are each object's validator: validate(value) is { value } (a plain copy of the input as it was checked) when checkObject finds it ok, else { issues }; it never throws. */
export const schemas: Schemas = Object.freeze({
`)
	for _, o := range objs {
		// A qualified name holds a "." (an object literal's "__proto__"
		// would set its prototype; no qualified name is that).
		n := tsString(o.Name)
		sb.WriteString("  " + n + ": objectSchema<States[" + n + "]>(evaluator, " + n + "),\n")
	}
	sb.WriteString("});\n")
}

// indexTSMachines is index.ts's machine API, when an object has machines:
// Machines and Events name each object's machines and the events they
// take (as written and qualified), and step and simulate are typed by
// them.
func (b *evalBuild) indexTSMachines(sb *strings.Builder, objs []*evalObject) {
	var withMachines []*evalObject
	for _, o := range objs {
		if len(o.Machines) > 0 {
			withMachines = append(withMachines, o)
		}
	}
	if len(withMachines) == 0 {
		return
	}
	union := func(names []string) string {
		if len(names) == 0 {
			return "never"
		}
		quoted := make([]string, len(names))
		for i, n := range names {
			quoted[i] = tsString(n)
		}
		return strings.Join(quoted, " | ")
	}
	sb.WriteString(`
import { machineExamples as examplesOf, simulate as simulateOn, step as stepOn, type SimResult, type StepOutput } from "./runtime/machine.ts";
import type { MachineExample } from "./runtime/document.ts";

export { goDuration, simulate as simulateWith, step as stepWith, CALL_BUDGET, MAX_SIM_EVENTS } from "./runtime/machine.ts";
export type { Candidate, Change, MachineStep, Outcome, Reason, RuleChange, RuleNow, SimEvent, SimInput, SimResult, StepOptions, StepOutput, StepResult, Unchecked } from "./runtime/machine.ts";
export type { MachineExample } from "./runtime/document.ts";

/** Machines names each object's machines, by the object's qualified name. */
export interface Machines {
`)
	for _, o := range withMachines {
		var names []string
		for _, m := range o.Machines {
			names = append(names, m.Name)
		}
		sb.WriteString("  " + tsString(o.Name) + ": " + union(names) + ";\n")
	}
	sb.WriteString("}\n\n/** Events names the events each object's machines take, as their transitions write them and qualified. */\nexport interface Events {\n")
	for _, o := range withMachines {
		var names []string
		for _, m := range o.Machines {
			for _, t := range m.Transitions {
				names = append(names, t.Event)
				if t.Target != "" {
					names = append(names, t.Target)
				}
			}
		}
		slices.Sort(names)
		sb.WriteString("  " + tsString(o.Name) + ": " + union(slices.Compact(names)) + ";\n")
	}
	sb.WriteString(`}

export type MachineObject = keyof Machines;

/** EventName is an event an object's machines take, or any other name (unknown or rejected). */
export type EventName<K extends MachineObject> = Events[K] | (string & {});

/** step delivers one event to the object's machines, on a state (never changed): "machine simulate" with one event. */
export function step<K extends MachineObject>(
  object: K,
  state: States[K] | null | undefined,
  event: EventName<K>,
  payload?: Record<string, unknown> | null,
  opts?: { machine?: Machines[K]; states?: Partial<Record<Machines[K], string>> },
): StepOutput {
  return stepOn(evaluator, object, state, event, payload, opts as { machine?: string; states?: Record<string, string> } | undefined);
}

/** simulate steps the object's machines through events, as "machine simulate" does. */
export function simulate<K extends MachineObject>(input: {
  object: K;
  machine?: Machines[K];
  from?: string;
  states?: Partial<Record<Machines[K], string>>;
  state?: States[K] | null;
  events: { name: EventName<K>; payload?: Record<string, unknown> | null }[];
}): SimResult {
  return simulateOn(evaluator, input as Parameters<typeof simulateOn>[1]);
}

/** machineExamples lists every machine's examples: one step DomainForge took at generation, from a state on an event, with an empty state and payload. */
export function machineExamples(): MachineExample[] {
  return examplesOf(evaluator);
}
`)
}

// evalTSTestBody is eval.test.ts after its header: every rule case
// through testRule (a case the evaluator does not support is skipped,
// saying why).
const evalTSTestBody = `
// Every rule case of the model through testRule: node --test eval.test.ts
// (or bun test).

import { test } from "node:test";
import assert from "node:assert/strict";
import { cases, testRule, type RuleId } from "./index.ts";

for (const [i, c] of cases().entries()) {
  test(` + "`${i + 1} ${c.rule} ${c.name}`" + `, (t) => {
    const res = testRule(c.rule as RuleId, c.payload as never);
    if (res.result === "unsupported") {
      t.skip(` + "`rule ${c.rule} case ${JSON.stringify(c.name)}: unsupported: ${res.error?.message ?? \"\"}`" + `);
      return;
    }
    assert.equal(res.result, c.expect, ` + "`rule ${c.rule} case ${JSON.stringify(c.name)} expects ${c.expect} but gives ${res.result} (${res.error?.message ?? \"\"})`" + `);
  });
}
`

// evalTSSchemaTestBody follows evalTSTestBody: every object whose empty
// state the Go runtime finds ok (emptyOK) through its validator, given as
// {} and as a Map, which must pass with a plain copy; and every rule
// case's payload through its object's validator, which has issues exactly
// when checkObject is not ok (or throws), and gives a copy equal to the
// input back when it has none.
func evalTSSchemaTestBody(objs []*evalObject, emptyOK []string) string {
	hasRules := slices.ContainsFunc(objs, func(o *evalObject) bool { return len(o.Rules) > 0 })
	if !hasRules && len(emptyOK) == 0 {
		return "" // nothing to put through a validator (and no import unused)
	}
	var sb strings.Builder
	if hasRules {
		sb.WriteString(`
import { checkObject, schemas, type ObjectName } from "./index.ts";
`)
	} else {
		sb.WriteString(`
import { schemas } from "./index.ts";
`)
	}
	if len(emptyOK) > 0 {
		sb.WriteString(`
// The objects whose empty state checkObject finds ok (in Go, at
// generation): each validate passes, giving a plain copy, not the input
// (a Map given comes back a plain object).

for (const name of [`)
		for i, n := range emptyOK {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString(" " + tsString(n))
		}
		sb.WriteString(` ] as const) {
  test(` + "`schema passes ${name}`" + `, () => {
    const input = {};
    const res = schemas[name]["~standard"].validate(input);
    assert.ok(res.issues === undefined, ` + "`${name}: ${JSON.stringify(res.issues)}`" + `);
    assert.ok(res.value !== input);
    assert.deepEqual(res.value, {});
    const fromMap = schemas[name]["~standard"].validate(new Map());
    assert.ok(fromMap.issues === undefined, ` + "`${name} from a Map: ${JSON.stringify(fromMap.issues)}`" + `);
    assert.equal(Object.getPrototypeOf(fromMap.value), Object.prototype);
    assert.deepEqual(fromMap.value, {});
  });
}
`)
	}
	if !hasRules {
		return sb.String()
	}
	sb.WriteString(`
// Every rule case's payload through its object's validator (schemas):
// issues exactly when checkObject finds it not ok, else a copy equal to
// the input back, which passes again.

const objectOf: Record<string, ObjectName> = {`)
	seen := map[string]bool{}
	first := true
	for _, o := range objs {
		for _, r := range o.Rules {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			if !first {
				sb.WriteString(",")
			}
			first = false
			sb.WriteString(" " + tsString(r.ID) + ": " + tsString(o.Name))
		}
	}
	sb.WriteString(` };

for (const [i, c] of cases().entries()) {
  const name = objectOf[c.rule];
  if (name === undefined) continue;
  test(` + "`schema ${i + 1} ${name} ${c.rule} ${c.name}`" + `, () => {
    let ok = false;
    try {
      ok = checkObject(name, c.payload as never).ok;
    } catch {
      ok = false;
    }
    const res = schemas[name]["~standard"].validate(c.payload);
    assert.equal(res.issues === undefined, ok, ` + "`${name}: checkObject's ok is ${ok}, the validator's issues ${JSON.stringify(res.issues)}`" + `);
    if (res.issues === undefined) {
      assert.ok(res.value !== c.payload);
      assert.deepEqual(res.value, c.payload);
      assert.equal(schemas[name]["~standard"].validate(res.value).issues, undefined);
    }
  });
}
`)
	return sb.String()
}

// evalTSMachineTestBody follows evalTSTestBody when the model has
// machines: every machine example through simulate.
const evalTSMachineTestBody = `
// Every machine example (one step DomainForge took at generation) through
// simulate: the outcome and state it gave.

import { machineExamples, simulateWith, evaluator } from "./index.ts";

for (const [i, x] of machineExamples().entries()) {
  test(` + "`machine ${i + 1} ${x.object}#${x.machine} ${x.from} ${x.event}`" + `, (t) => {
    let res;
    try {
      res = simulateWith(evaluator, { object: x.object, machine: x.machine, from: x.from, events: [{ name: x.event }] });
    } catch (e) {
      if ((e as { kind?: string }).kind === "unsupported") {
        t.skip(` + "`${x.object}: unsupported`" + `);
        return;
      }
      throw e;
    }
    const st = res.steps[0];
    assert.ok(st !== undefined);
    if (st.machines.some((p) => p.reason === "unsupported")) {
      t.skip(` + "`${x.object}#${x.machine} from ${x.from} on ${x.event}: unsupported`" + `);
      return;
    }
    assert.deepEqual([st.outcome, res.final], [x.outcome, x.to]);
  });
}
`

// indexTSFlows is index.ts's flow API, when the model has flows: Flows
// names each flow's instances (with their objects), steps, failure paths
// by step, interruptions and held instances, and runFlow is typed by
// them.
func (b *evalBuild) indexTSFlows(sb *strings.Builder) {
	if len(b.flowList) == 0 {
		return
	}
	union := func(names []string) string {
		if len(names) == 0 {
			return "never"
		}
		slices.Sort(names)
		names = slices.Compact(names)
		quoted := make([]string, len(names))
		for i, n := range names {
			quoted[i] = tsString(n)
		}
		return strings.Join(quoted, " | ")
	}
	sb.WriteString(`
import { flowExamples as flowExamplesOf, flows as flowsOf, runFlow as runFlowOn, type FlowRun } from "./runtime/flow.ts";
import type { FlowExample } from "./runtime/document.ts";

export { runFlow as runFlowWith } from "./runtime/flow.ts";
export type { DeliveryReason, FlowDelivery, FlowFailure, FlowFinal, FlowInput, FlowInterruption, FlowPart, FlowRun, FlowStart, FlowState, FlowStatus, FlowStepResult, NothingReason, PartReason, StepOutcome, StepReason } from "./runtime/flow.ts";
export type { FlowExample } from "./runtime/document.ts";

/** Flows names each flow's instances (by name, with their objects), steps, steps with an event, failure paths (by step), interruptions and held instances. */
export interface Flows {
`)
	for _, f := range b.flowList {
		sb.WriteString("  " + tsString(f.Name) + ": {\n    instances: {")
		for i, in := range f.Instances {
			if i > 0 {
				sb.WriteString(";")
			}
			sb.WriteString(" " + tsString(in.Name) + ": " + tsString(in.Object))
		}
		sb.WriteString(" };\n")
		var steps, evSteps, its []string
		var fails strings.Builder
		for _, s := range f.Steps {
			steps = append(steps, s.Command)
			if s.Event != "" {
				evSteps = append(evSteps, s.Command)
			}
			if len(s.Failures) > 0 {
				var whens []string
				for _, fp := range s.Failures {
					whens = append(whens, fp.When)
				}
				fails.WriteString(" " + tsString(s.Command) + ": " + union(whens) + ";")
			}
		}
		for _, it := range f.Interruptions {
			its = append(its, it.When)
		}
		sb.WriteString("    steps: " + union(steps) + ";\n    eventSteps: " + union(evSteps) + ";\n")
		sb.WriteString("    failures: {" + fails.String() + " };\n")
		sb.WriteString("    interruptions: " + union(its) + ";\n    held: " + union(slices.Clone(f.Held)) + ";\n  };\n")
	}
	sb.WriteString(`}

export type FlowName = keyof Flows;

/** flowNames are the model's flows, in model order. */
export const flowNames: readonly FlowName[] = flowsOf(evaluator) as FlowName[];

type Payload = Record<string, unknown> | null;

/** runFlow runs a flow with sample inputs, as "flow simulate" does; every name is exact, a failure path or an interruption is its when or its number (1 the first). */
export function runFlow<F extends FlowName>(input: {
  flow: F;
  objects?: { [I in keyof Flows[F]["instances"]]?: (Flows[F]["instances"][I] extends keyof States ? States[Flows[F]["instances"][I]] : never) | null };
  payloads?: Partial<Record<Flows[F]["eventSteps"], Payload>>;
  failures?: { [S in keyof Flows[F]["failures"]]?: Flows[F]["failures"][S] | number };
  failurePayloads?: { [S in keyof Flows[F]["failures"]]?: Payload };
  interrupt?: { when: Flows[F]["interruptions"] | number; at: Flows[F]["steps"]; payload?: Payload };
  held?: Flows[F]["held"][];
}): FlowRun {
  return runFlowOn(evaluator, input as Parameters<typeof runFlowOn>[1]);
}

/** flowExamples lists every flow's examples: a run DomainForge made at generation, with no inputs or with an interruption before the first step. */
export function flowExamples(): FlowExample[] {
  return flowExamplesOf(evaluator);
}
`)
}

// evalTSFlowTestBody follows the others when the model has flows: every
// flow example through runFlow.
const evalTSFlowTestBody = `
// Every flow example (a run DomainForge made at generation) through
// runFlow: the end it gave.

import { evaluator as flowEvaluator, flowExamples, runFlowWith } from "./index.ts";

for (const [i, x] of flowExamples().entries()) {
  test(` + "`flow ${i + 1} ${x.flow}`" + `, (t) => {
    let res;
    try {
      res = runFlowWith(flowEvaluator, { flow: x.flow, ...(x.interrupt !== undefined ? { interrupt: { when: x.interrupt, at: x.interrupt_at ?? "" } } : {}) });
    } catch (e) {
      if ((e as { kind?: string }).kind === "unsupported") {
        t.skip(` + "`${x.flow}: unsupported`" + `);
        return;
      }
      throw e;
    }
    const all = [...res.steps.flatMap((s) => [...s.machines, ...(s.instances ?? []).flatMap((p) => p.machines), ...(s.failure?.deliveries ?? []).flatMap((d) => d.machines)]), ...(res.interruption?.deliveries ?? []).flatMap((d) => d.machines)];
    if (all.some((m) => m.reason === "unsupported")) {
      t.skip(` + "`${x.flow}: a guard or effect is unsupported`" + `);
      return;
    }
    assert.deepEqual([res.status, res.at ?? 0], [x.status, x.at ?? 0]);
  });
}
`
