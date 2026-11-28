# The eval target

The `eval` target (REQ-054; off unless enabled) writes an **evaluator**: a
state is checked against the model's field constraints and rules with no
CEL, no DomainForge and no wasm, and the answer is DomainForge's own
([Evaluating outside
DomainForge](#evaluating-outside-domainforge), below, is the
contract). Generation lowers each rule and constraint, type-checked by CEL
(`expr.Checker`, validate's environment), into one JSON document; a
runtime written by hand interprets it.

This page has two parts: the target (what it writes, its API and how it is
tested, from [Rules for changing the target](#rules-for-changing-the-target) to
[Standard Schema](#standard-schema)) and the contract both runtimes implement
([Evaluating outside DomainForge](#evaluating-outside-domainforge)). The
target's commands and settings are generation's ([generation.md](generation.md)).

- [Rules for changing the target](#rules-for-changing-the-target)
- [Files and settings](#files-and-settings)
- [The Go API](#the-go-api)
- [The TypeScript API](#the-typescript-api)
- [Porting from the CLI's JSON](#porting-from-the-clis-json)
- [Optional parts](#optional-parts)
- [The document](#the-document)
- [Exact or refused](#exact-or-refused)
- [Tested against DomainForge](#tested-against-domainforge)
- [Standard Schema](#standard-schema)
  - [Recipes](#recipes)
  - [Tested in TypeScript](#tested-in-typescript)
- [Evaluating outside DomainForge](#evaluating-outside-domainforge)
  - [Payload values](#payload-values)
  - [Expressions](#expressions)
  - [Effects outside DomainForge](#effects-outside-domainforge)
  - [Machines outside DomainForge](#machines-outside-domainforge)
  - [Flows outside DomainForge](#flows-outside-domainforge)
  - [Limits and errors](#limits-and-errors)
  - [What the evaluator's results add](#what-the-evaluators-results-add)

## Rules for changing the target

The rules every change to the target keeps:

- **DomainForge is the oracle.** Each call's result is a projection of
  what DomainForge itself says for the same input (the table under
  [Evaluating outside DomainForge](#evaluating-outside-domainforge)). A
  change of meaning lands in DomainForge and its doc first
  ([project-behaviour.md](project-behaviour.md),
  [project-format.md](project-format.md)), then in the contract here, then
  in both runtimes; the tests compare with DomainForge, never with a
  runtime's own idea of the answer.
- **Both runtimes in one change.** The Go runtime (`internal/gen/evalrt`)
  and the TypeScript one (`internal/gen/evalrt/ts`) read the same document
  and implement the same contract. A change to one is a change to the
  other: both give `TestSteps_ExactCounts`' step vectors, and `task
  eval:ts` runs the T2 corpus through both (`scripts/eval-ts.mjs`), each
  emitted `eval.test.ts` under `node --test` and the pinned `tsc` on every
  emitted module (node 22.6 or later; the gate and CI job eval-ts).
- **Exact or refused, never a guess.** A construct is lowered only when
  both runtimes evaluate it as cel-go evaluates the checked expression; any
  other is refused by name: a rule is `unsupported`, a guard or effect
  blocks its event, and with `strict` it is `gen.eval_unsupported`
  ([Exact or refused](#exact-or-refused)). A new overload goes into
  `evalrt.Overloads` and its TypeScript twin, the fixture that calls every
  overload (`testdata/eval/fixture.yaml`), the expression fuzz and the step
  vectors ([Tested against DomainForge](#tested-against-domainforge)).
- **Caps.** The document's, the payloads' and the step budget's limits
  ([Limits and errors](#limits-and-errors)) are DomainForge's, written in
  each runtime: change them in both, with the test that pins them.
- **Off and total.** The target is off unless enabled (`Target.Off`); a
  model holding constructs it refuses still generates, each refused one
  `unsupported`, unless `strict` is set.
- **Optional parts.** A TypeScript file a bundle may not need is a part
  (`evalTSParts`, `internal/gen/eval_ts.go`), written only when the bundle
  uses it and imported by `index.ts` alone ([Optional
  parts](#optional-parts)).

Where the code is: `internal/gen/eval.go` (the target, its files and
settings, the emitted Go tests), `eval_lower.go` (CEL's checked AST to the
document's nodes), `eval_lower_comp.go` (comprehensions and `matches`'
literal patterns), `eval_machines.go` and `eval_flows.go` (what `step`,
`simulate` and `runFlow` read), `eval_zone.go` (a timestamp getter's zone,
read at generation) and `eval_ts.go` (`bundle.ts`, `index.ts`, the
runtime's files with their headers, `eval.test.ts`, the parts).

The TypeScript runtime is a port of the Go one, split by optional part
rather than file for file. Which Go file each TypeScript file ports:

| TypeScript (`evalrt/ts`) | Go (`evalrt`) |
|---|---|
| `brand.ts` | `eval.go`'s `Error` (as `EvaluationError`); the value classes' brands are TypeScript's alone |
| `decimal.ts` | `decimal.go` |
| `decfield.ts` | `decops.go`, and `payload.go`'s decimal field conversion |
| `document.ts` | `document.go` |
| `expr.ts` | `expr.go` and `comp.go` |
| `flow.ts` | `flow.go` |
| `json.ts` | none: Go's `encoding/json` |
| `lists.ts` | `ext.go` (lists, `sum`) and `sort.go` |
| `machine.ts` | `machine.go` |
| `math.ts` | `ext.go` (math) |
| `object.ts` | `object.go` |
| `parts.ts` | none: the Go runtime has no parts |
| `payload.ts` | `payload.go` |
| `regex.ts` | `regex.go` |
| `standard.ts` | none: Standard Schema is TypeScript's alone |
| `strconv.ts` | none: Go's `strconv.ParseFloat` |
| `strings.ts` | `ext.go` (strings) |
| `text.ts` | none: Go's `strconv`, `unicode/utf8` and `%g` |
| `time.ts` | `time.go` |
| `value.ts` | `value.go` |

## Files and settings

```
gen/eval/
  bundle.json        the document (format 1)
  go/bundle.json     the same bytes, embedded by bundle.go
  go/bundle.go       //go:embed bundle.json, New(), a constant per object, flow and rule
  go/eval.go …       the runtime: internal/gen/evalrt's files, the package clause replaced
  go/eval_test.go    every rule case through TestRule, every machine example through
                     Simulate, every flow example through RunFlow (tests: true)
  ts/bundle.ts       export const bundle: the same text as bundle.json, one string a line
  ts/index.ts        the typed API: States (each object's state type), ObjectName, RuleId,
                     checkObject, testRule, cases, schemas (a Standard Schema validator per
                     object), over the bundle loaded at import; with
                     machines, Machines, Events, step, simulate, machineExamples; with flows,
                     Flows, FlowName, flowNames, runFlow, flowExamples
  ts/runtime/*.ts    the runtime: internal/gen/evalrt/ts's files, each under a header (the core,
                     and the optional parts the bundle uses: time.ts, decfield.ts, strconv.ts,
                     machine.ts, flow.ts, which runs on machine.ts and brings it; standard.ts,
                     the Standard Schema types and validator, imported by index.ts alone)
  ts/schemas.json    every object's JSON Schema 2020-12 under $defs (json_schema: true)
  ts/eval.test.ts    every rule case through testRule, machine example through
                     simulate and flow example through runFlow, under node:test (tests: true)
```

Its settings go under `settings:` ([Output and
settings](generation.md#output-and-settings)), as `gen set eval languages ts` writes
them:

```yaml
gen:
  eval:
    enabled: true
    settings:
      languages: ts               # not gen.eval.languages: an unknown key
```

| Setting | Default | |
|---|---|---|
| `languages` | `ts,go` | the runtimes, comma-separated: `ts` writes `ts/`, `go` writes `go/` (`bundle.json` is always written); dropping one removes its files and the directories they leave empty (`dirs`) |
| `go_package` | `domaineval` | the Go package's name, an ASCII Go identifier, not a keyword |
| `tests` | `true` | write `go/eval_test.go` and `ts/eval.test.ts` |
| `json_schema` | `false` | write `ts/schemas.json`, each object's JSON Schema as the jsonschema target writes it (below, [Standard Schema](#standard-schema)); only with `ts` among the `languages` |
| `strict` | `false` | a gate: an expression the evaluator refuses is an error (`gen.eval_unsupported`, one each), the target writes nothing and removes the files it wrote, and the run fails: `gen eval`, `gen all` and `gen diff --dry-run=false` exit 1 (the other targets written first), `gen diff --check` fails (exit 1) even with nothing left to remove, a dry run reports `up_to_date: false` with the errors (exit 0, as a dry run of a model with errors does), and `gen targets` shows the target `failing` |

## The Go API

The Go API (`internal/gen/evalrt`, standard library only):
`New()`/`Load(data)` reads and checks the document (format, caps, that
every object type resolves; a malformed one is refused whole);
`CheckObject(name, state)` is `object check` (`model.CheckInstance` for
the fields, the simulator's baseline for the rules); `TestRule(id,
payload)` is `rule test ID --payload` (`model.Evaluate`); `Cases()` lists
every rule case. States are `map[string]any` of Go values or JSON read
with `UseNumber`. A rule's result is `pass`, `fail`, `error` (with an
`{kind, message}`), `unchecked` (with `missing`), `prose` or
`unsupported`; a field issue's kinds are `object check`'s, plus
`unsupported` for a constraint the evaluator refuses. `ok` is false on
any issue, and on a rule of severity error that fails, errs or is
unsupported. `Simulate(SimInput{Object, Machine, From, States, State,
Events})` and `Step(object, state, event, payload, StepOptions{Machine,
States})` are `machine simulate` ([Machines outside
DomainForge](#machines-outside-domainforge) is their
contract): each step's `outcome` (the followed machine's), `taken`, every
taking machine's part (`from`, `to`, `outcome`, `fired`, the candidates
with their results, a `reason` code), the `changes` (full values and
DomainForge's clipped text past 256 bytes) and the rules whose result
changed; a simulation's `start_rules`, `unchecked`, `final`, `terminal`,
`completed`, the `state` at the end (the wire form) and `states`. A call
that cannot run is an `*Error` (`too_large`, `bad_value`, `scale`,
`unsupported`, `too_costly` past 10,000,000 steps in all), an unknown
object a plain error; neither changes its inputs. `MachineExamples()`
lists the examples generation recorded: for each transition's state and
event, the step `model.Simulate` takes on an empty state and payload
(left out when DomainForge decided it past its cost or time limit, in a
candidate of the machine's or of another machine taking part in the
event).
`RunFlow(FlowInput{Flow, Objects, Payloads, Failures, FailurePayloads,
Interrupt, Held})` is `flow simulate` ([project-behaviour.md, Flows
outside DomainForge](#flows-outside-domainforge) is
its contract): every name exact, a failure path or an interruption by
its `when` or its number; the run's `status`, `at` and `at_step`, each
instance's start, each step's `outcome` and `reason` code with its
`note`, machines, changes and rules (and its `instances`' parts, its
`failure` path's `deliveries`, `locked` and `holding`), the
`interruption`, and each instance's `final` machines, `states`, `state`
and unchecked rules. `Flows()` lists the flows and `FlowExamples()` the
runs generation recorded: each flow with no inputs, and with each
interruption before its first step.

## The TypeScript API

The TypeScript API (`internal/gen/evalrt/ts`, a port of the Go
runtime, reading the same document): ES modules, erasable
syntax only (no enums, namespaces or parameter properties; the one
namespace is `standard.ts`'s `declare namespace` of the Standard Schema
types, ambient and erased), no
dependencies and no `package.json`; every import names its `.ts` file.
`index.ts` loads the bundle when it is imported (a malformed one throws)
and exports `checkObject(name, state)`, `testRule(id, payload)`,
`cases()` and `schemas` ([Standard Schema](#standard-schema)), typed by the model: `ObjectName` and `RuleId` are unions of
its names, `States[name]` an object's state (every field optional, of its
input type, other keys allowed); `load(text)` and `Evaluator` take any
bundle the module's runtime has the parts for (below). `checkObject` throws an `Error` for an unknown object and an
`EvaluationError` (with `kind`: `too_large`, `bad_value`) for a state over
the payload limits or one that is no mapping (`null` included);
`testRule` throws for an unknown rule. With machines, `index.ts` also
exports `step(object, state, event, payload?, {machine?, states?})`,
`simulate({object, machine?, from?, states?, state?, events})` and
`machineExamples()`, typed by `Machines` (each object's machine names)
and `Events` (the events its machines take, as written and qualified; any
other name is accepted, and is `unknown` or `rejected`); they throw an
`EvaluationError` where Go returns an `*Error` (and, `bad_value`, for an
input that is no object or `events` that is no list); a machine's
`reason` is the literal union `Reason` and a rule change's `result`
`RuleNow`; `simulateWith(ev, input)`
and `stepWith(ev, …)` take any `Evaluator`. With flows, `runFlow({flow,
objects?, payloads?, failures?, failurePayloads?, interrupt?, held?})`
and `flowExamples()`, typed by `Flows` (each flow's instances with their
objects, so an instance's object is its `States` type, its steps, the
steps with an event, the failure paths' whens by step, its
interruptions' whens and its held instances); `runFlowWith(ev, input)`
takes any `Evaluator`. Inputs ([project-behaviour.md,
Limits and errors](#limits-and-errors), the wire
form): a `number` that is a safe integer is an int, any other a double;
a `bigint` is an int (past int64 an exact decimal); `decimal("1.50")` is
an exact decimal, `double(2)` a double even when whole, and `readJSON(text)`
reads JSON as Go reads it with `UseNumber` (each number a `JsonNumber`:
an int when whole and within int64, else an exact decimal); a string's
lone surrogates read as U+FFFD; a key whose value is `undefined` is
absent; a plain object (or a `Map` with string keys) is a mapping; any
other value (a `Date`, a function, `undefined` in a list) is `bad_value`.
Results are plain JSON-safe objects (`JSON.stringify` never throws): in
a `step`, `simulate` or `runFlow` result (its `state`, a final state, a
change's `before` and `after`) an int past 2^53 is a `JsonNumber`, no
longer the string of its digits. Read it with `x.text` or `String(x)`
(the digits), `BigInt(x.text)` for the int; `JSON.stringify` writes it
as the digits' string, as before, and an int field takes the
`JsonNumber` itself back. Go's results give it as a `JSONNumber` (a
string type, written by `encoding/json` as the same string), which the
Go runtime takes back the same way. And
so is a case's payload, an input that reads back as itself (a decimal a
`Decimal`, an int past 2^53 a `JsonNumber`, each written as its text; a
whole double a `Double`). The value classes check what they are given: `new
Decimal(text)` is `decimal(text)` (canonical, and it throws an
`EvaluationError` of kind `bad_value` on text that is no decimal or past
38 digits or places), and `new Double(x)` and `new JsonNumber(text)`
throw one given no number or no string. Each
carries a brand (a property keyed by `Symbol.for`), so a `Decimal`,
`Double` or `JsonNumber` of another emitted module, or of another copy of
this one, is read too; whatever its class, a branded value is read by its
one field (a `Decimal`'s text, re-read as `decimal` reads it; a `Double`'s
number; a `JsonNumber`'s text), never trusted, so a forged or stale one
is `bad_value`, as is a `Timestamp` or `Duration` (a timestamp or
duration field takes text). A value is read once, property by property,
in one walk that counts the limits as it goes: `too_large` anywhere wins
over a `bad_value` (as Go counts before it reads), a bigint, a string, a
list or a mapping is held to the limits before it is printed, walked,
copied or sorted, a key whose value is `undefined` is read and dropped,
and a getter or a proxy that throws makes the value `bad_value` (never
the getter's own error). Ints are `bigint` inside, strings compare
and size by code point, and the step budget counts as Go's does (UTF-8
bytes for what a string builds), so `too_costly` agrees.

## Porting from the CLI's JSON

Code written against `rule test`,
`machine simulate` and `flow simulate --json` reads the evaluator's
results with these changes (checked against the checkout example; the Go
runtime's JSON names are the same):

| The evaluator | The CLI's `--json` |
|---|---|
| `testRule(id, payload)` returns one result: `result` (`pass`, `fail`, `error`, `prose`…), with the rule's `id`, `severity`, `message` and `requirements` | `rule test ID --payload P`: `data.results[0].result`, the rule at `data.rule`, beside `ok` (against `--expect`), `passed` and `failed` |
| a rule that cannot be evaluated (a value it reads absent, one of the wrong type) is `result: "error"` with `error: {kind, message}` (`absent`, `bad_value`…) | the whole command fails: exit 1, `data` null, one `rule.test_failed` problem with the message |
| `runFlow`'s `status` (`done`, `failed`, `stuck`, `interrupted`); `at` and `at_step` the same | `flow simulate`'s `data.end` |
| a machine is named within its object: `lifecycle` (`machines[].machine`, `simulate`'s `machine`, the `states` maps' keys) | qualified: `Ordering.Order#lifecycle` |
| an instance's `object`: the object's qualified name (`Ordering.Order`) | `aggregate`, as the flow spells it (`Order`, `Payments.Payment`) |
| the object at the end: `state` (`simulate`, and each of `runFlow`'s `final[]`), with `states`, each machine's state | `object` (`data.object`, `final[].object`) |
| an unchecked rule: `{id, missing}` | `{rule, missing}` |
| `simulate`'s step: `outcome` and `taken`, each taking machine's `from`, `to`, `fired` and `candidates` in `machines[]`, with a `reason` code | the followed machine's `from`, `to`, `fired` and `candidates` on the step itself |
| a candidate's error: `{kind, message}` | a string, worded otherwise |
| a `note` that is short, beside a `reason` code (`guard_error`) | a `note` in prose, no `reason` |
| not in the result: display-only text, such as a candidate's `guard` source and a failure path's `compensation` | `guard`, `compensation` |
| also `terminal` per machine, `implicit` and `start_rules` per instance, `changes`, `rules` and a failure's `deliveries` per step, empty lists included | left out when empty or not given |

## Optional parts

The runtime's core is always written; these parts
are written only when the bundle uses them, so a model that needs none
ships none of their code: `strings.ts`, `math.ts` and `lists.ts` (the
extensions; `lists.ts` with the copy of Go's `sort.Slice` that `sort` and
`sortBy` run, so ties come out in Go's order) and `regex.ts` (the Pike
VM) for a call of theirs, `time.ts` (Go's `time.Parse` and
`time.ParseDuration`, the `Timestamp` and `Duration` classes, and every
timestamp and duration operator, conversion and getter) for a timestamp
or duration type, value or overload, `decfield.ts` (a decimal field's
conversion and scale, the `@dec.*` operators, decimal arithmetic, its
conversions, `decimals.round` and `decimals.divide`, `math.abs` and
`math.sign` of a decimal and the decimal `sum`) for a decimal type,
literal or overload, and `strconv.ts` (Go's `ParseFloat`: hexadecimal mantissas,
underscores, infinities) for `string_to_double`. The exact decimal itself
is the core's, in every module: a JSON number with a fraction, or an int
past int64, is an exact decimal in any payload (as in Go). `index.ts`
imports the parts it wrote and hands them to `load` (no file but
`index.ts` imports a part, `TestEvalTS_PartsByUse`). A module given a
document that needs a part it was generated without refuses it (a
`LoadError` naming the part; the Go runtime has no parts and loads it),
and an overload a missing part would add is one this runtime does not
implement (`unsupported`), as any other: regenerate from the model to
evaluate such a hand-edited bundle. For checkout, minified with esbuild
and gzipped, the module was about 19 KB before comprehensions moved into the core; a model of rules over strings and
numbers alone, about 16 KB.

From a browser, a bundler that understands TypeScript takes `ts/` as
it is: `import { checkObject } from "./gen/eval/ts/index.ts"` (esbuild
and Vite need no settings). With `tsc`, set `moduleResolution: "bundler"`
(or `nodenext`, in a package of `"type": "module"`) and either `allowImportingTsExtensions` with `noEmit`
(tsc only checks; TS5096 refuses it otherwise), for a project a bundler
builds, or `rewriteRelativeImportExtensions` (TypeScript 5.7 or later),
for one tsc emits, which rewrites each `./x.ts` import to `./x.js`. The
runtime type-checks under `strict` with `noUncheckedIndexedAccess`,
`exactOptionalPropertyTypes`, `noPropertyAccessFromIndexSignature`,
`isolatedModules`, `verbatimModuleSyntax` and `erasableSyntaxOnly` (the
eval-ts gate's settings). Node 22.18 or later runs it directly (`node
--test gen/eval/ts/eval.test.ts`; from 22.6, with
`--experimental-strip-types`; before 22.6, not at all). Vitest's default
include (`**/*.{test,spec}.?(c|m)[jt]s?(x)`) picks up `eval.test.ts`,
which imports `node:test`: exclude it (`test: { exclude:
[...configDefaults.exclude, "**/gen/eval/**"] }`) or set `tests: false`.
Bun and Deno should run the module (`bun test` the test too), but neither
is checked by the gate. The gate and CI run one node, the one `.node-version` pins
(22.19.0), and one TypeScript, Taskfile.yml's `TYPESCRIPT_VERSION`
(5.9.3): the other versions named here are where node and TypeScript
added each feature, not versions the gate checks.

## The document

One header line (`format`, `generator`, `domainforge`:
the version, `model`, `fingerprint`: `ImportFingerprint`), then one object
a line: its qualified name, kind, fields (the expression type, required,
identity, enum as written and as typed values read by `CheckInstance`'s
parsers, the constraints) and rules (severity, message, requirements, the
expression, the cases), and, for an object with machines, `names` (each
name it writes, `{name, target}`: what `Resolution.Object` resolves it
to) and `machines` (name, field, states with the value `StateValue`
gives each, initial and terminal, transitions with `from`, `to`, the
event as written and its `target`, command, guard and effects in field
order, lowered as `CompileValue` checks them with the field's type, and
the examples). The header then holds `imported`, every object of a
loaded import as `Import:Context.Name`. An expression is `{src, reads, node}`, or
`{src, unsupported}` with why, or `{src, type_error}`; `reads` are the
declared fields it reads (`Check.Fields`): which rules a step evaluates
again, and (in `checkObject` only) which rules a field dropped for a
`type` or `scale` issue makes `unchecked` without evaluating them; a rule
is otherwise `unchecked` only by its evaluation ([Rule
results](#rule-results)). `deep` (`Check.Deep`) says whether it
reaches below its fields (a rule `deep` with no `reads` is evaluated
again after every taken event). A guard or effect of an object with a
field named `self` or `event` is refused, as its rules are. Load also
checks the machines (states, transitions' states and targets, effects'
fields, at most 64 a transition, names listed once and resolving into
the bundle). After the objects, `flows`, one a line, hold only what
`model.RunFlow` reads, every name worked out at generation: the flow's
qualified name; its `instances` (`model.FlowRunInstances`: name, local
object, `implicit`, the `starts` `InstanceStarts` gives, `with:` as a
typed payload); its `steps` (command, the event as written and its
`target` resolved in the flow, the `targets` `RunTargetsOf` gives, and
`named`, `holds`, `releases` cut to the held instances), each with its
`failures` (`when`, event, target, the `targets` it names or else the
step's); its `interruptions` (the same, or `every` for one that names no
instance: never listed out, so a bundle grows with instances plus
interruptions); `held` (`HeldNames`) and the `examples` (a run with no
inputs, and with each of at most 8 interruptions before the first step).
A flow generation cannot run exactly (an instance whose object does not
resolve or is imported, a `start` naming no state, two steps with one
command: validate's errors, so never in a written bundle) is
`{name, unsupported}`, one `gen.eval_unsupported` each, an error under
`strict`. Load checks a flow's names (instances, targets, locks of held
instances, steps once each, local objects only). A node is `lit` (int and uint as decimal
strings, a double as its shortest JSON number or `"NaN"`, `"+Inf"`,
`"-Inf"`), `var`, `sel` (`test` for `has()`), `call` (the function, its
overload IDs, its arguments, a member call's target first; a `matches`
call's `re`: `text`, and `start` and `prog`, each instruction `[op, out,
arg, runes…]`, or `err`), `list`, `map`, `comp` (`iter`, `accu`,
`range`, `init`, `cond`, `step`, `result`: a comprehension as cel-go
expands it). Nothing exact is a bare JSON number: a case's payload tags its
numbers (`{"int": "…"}`, `{"dec": "…"}`, `{"double": …}`) and a mapping
(`{"map": {…}}`). One expression is at most 512 levels and 8192 nodes:
twice the deepest validate accepts with its comprehensions expanded
(`TestEval_CapsFitTheWorstCase`: 63 nested three-argument `map`s, four
levels each, are 254 levels, the deepest of the shapes where CEL's
recursion limit stops, one more nesting refused; 60 of them in a
`sortBy` 249, 63 `map`s 191, 31 `sortBy`s 188), and the nodes twice
the largest; the deepest load and run in both runtimes; a hand-edited deeper one is refused by name,
and the document at most 4 MiB (past it, `gen.eval_too_large`, nothing is
written). The document's size is the only cap on how many objects,
fields, rules, cases, enum values and requirements it holds and on how
long a message or enum value is, since the model caps none of them; what
the model does cap the runtime caps with room (names 1024 bytes, an
expression's text 64 KiB, 8 constraints a field). Generation loads the
document it would write with the runtime's own `Load`, and writes nothing
if that refuses it (`gen.eval_unloadable`, a warning saying why), so every
bundle written loads.

## Exact or refused

A call lowers by its overload IDs, which the
runtime's table (`evalrt.Overloads`) must implement; operators behave as
cel-go's (one implementation dispatching on the values, the left one's
type first), conversions by the first overload whose argument types the
values have. What does not lower exactly makes the whole expression
`unsupported` with a reason, one `gen.eval_unsupported` warning each. The
evaluator supports literals (decimals among them, as their canonical text), the variables and
`self`, field selection and `has()`, list and map literals (keys of one
type: string, int, uint or bool), indexing a list by an int and a map by
its key type, `in`, `size`, `&&`, `||`, `?:`, `!`, arithmetic and
comparisons over int, uint, double, decimal, string, bool, timestamp,
duration, lists and maps (mixed numbers too), CEL's heterogeneous equality
and DomainForge's private operators (`@dec.*`, exact on decimals and CEL's
own operator otherwise), `contains`, `startsWith`, `endsWith`, the
conversions `int`, `uint`, `double`, `string`, `bool`, `decimal`,
`timestamp`, `duration` and `dyn`; `decimals.round` and `decimals.divide`
(their literal places and modes), `math.abs` and `math.sign` of a
decimal and the decimal `sum`; timestamp and duration arithmetic with
cel-go's range errors, and the getters (`getFullYear` …
`getMilliseconds`) in UTC or in a literal zone generation reads as cel-go
does (an offset such as `'+05:30'`, or `'UTC'` and `''`; a call carries
`zone`: its offset in seconds, or the error cel-go gives for the
literal); the comprehensions in cel-go's own expanded
form (`all`, `exists`, `exists_one`, `map` with and without a filter,
`filter`, `sortBy`; a node `comp`), over lists and, for the first three,
mappings; the strings extension (`charAt`, `indexOf`, `lastIndexOf`,
`lowerAscii`, `upperAscii`, `split`, `substring`, `trim`, `reverse`,
`strings.quote`), the math extension (`math.least`, `math.greatest`,
`ceil`, `floor`, `round`, `trunc`, `abs`, `sign`, `sqrt`, `isInf`,
`isNaN`, `isFinite`, the `bit*` functions), the lists extension
(`distinct`, `flatten`, `hasAll`, `hasAny`, `hasOnly`, `hasExactly`,
`reverse`, `slice`, `sort`, `sortBy`, of timestamps and durations too) and `sum`; and
`matches` with a literal pattern, so the `pattern` constraint (the call
carries `re`: the pattern's text and the program Go's `regexp/syntax`
compiles it to, case folding written out as rune ranges, which both
runtimes run in one Pike VM; or the error of a pattern that is not RE2).
The generator compiles and checks each pattern with `evalrt`'s exports
for it, which the emitted package carries too: `Regex` (the pattern as
the bundle holds it), `CheckRegexProg` (load's check of its program) and
`MaxRegexInsts` and `MaxRegexRanges` (the caps, 4096 and 16384).
The final list of what is refused, by name (`TestEval_RefusalListsMatchTheCode`
holds it, and the one in [project-behaviour.md](project-behaviour.md), to
the reasons the code gives): a timestamp getter whose zone is not a string
literal, or is a literal without a `:` other than `'UTC'` and `''` (an
IANA name such as `'America/Chicago'`, `'Local'`, `'Z'`, `'+0530'`: the
answer depends on the host's tz database or zone), or whose zone is chosen
at run time; `map` or `filter` over a range that is not a list by type (a
mapping or a `dyn`: its order would be Go's random map order); `matches`
with a pattern that is not a literal, or whose program is over 4096
instructions or 16384 rune ranges; bytes (so their `sort`); `type()` and
type values; optional values (list elements and map entries); building an
object; a map literal whose keys are not all strings, ints, uints or bools
(`{dyn(d): 1}`, and so of a timestamp or a duration); an index of a
dynamic or unknown type (the index must be of the list's int or the map's
own key type: cel-go converts the others); a read of a variable or field
whose type does not resolve (`dyn`, a comprehension's variable over a list
of mixed types too); a call on a `dyn` argument that could dispatch to an
overload the evaluator lacks, and any other overload the evaluator lacks;
two-variable comprehensions (not enabled in DomainForge, so none occur);
and every rule, guard and effect of an object with a field named
`self` or `event` (it shadows the variable). The code's remaining reasons are guards: a
constant, a qualified identifier, an expression of an unknown kind or of
no known type, an index with other than two arguments, a call naming no
overload, values of any other type, nesting past 512 levels (of the
expression or its type), and no expression checker. `replace`, `join`,
`format` and `lists.range` do not type-check in DomainForge, so no bundle
has them. At run time a call is `unsupported`
only when its overload is one the runtime lacks (a hand-edited bundle,
or a TypeScript module without the part); `&&` and `||` give
`unsupported` only when no term settles them. Nothing in the checkout
example, `spec/` or the condo-style fixture is refused.

## Tested against DomainForge

Tested against DomainForge (`internal/gen/eval*_test.go`): every rule
case of the checkout example, `spec/`, the tla fixtures and
`testdata/eval/fixture.yaml` (which calls every overload the table has)
through `TestRule` and `model.RunTest`; `CheckObject` against
`CheckInstance` and `InstanceRules` on every case and mutations of it; a
fuzz of random typed expressions over random payloads with nulls, absent
fields and wrong types, compared on the result or that it erred
(`too costly` and `took too long` are skipped), and through `evalRule`
(`CheckObject`'s rules against `InstanceRules`) on whether it is
`unchecked` and its `missing`, so an absent-field error and any other
error are told apart identically (an `unsupported` result aside); and a
table of the edges the semantics doc names (each row of
[project-behaviour.md, A rule on an
object](project-behaviour.md#a-rule-on-an-object-evalrule)'s table among
them, through `CheckObject` and `Simulate`). `Simulate` against `model.Simulate` (after the
op's payload checks, the states given as `From` and `Starts`) on every
machine of every fixture, `testdata/eval/machines.yaml` among them
(several machines on one event, erring guards and effects, a swap, a
NaN, an overflow, growth past the payload limits, the clip, status values
by `StateValue`, a condo-style multi-guard machine, a shared status
field), over random states, start states and event sequences with random
payloads (`TestEval_SimulateAgreesWithModel`: 120 runs a machine, 1500
under `DF_PROPERTY=full`, `task test:eval:full`), and the edges one
by one. `RunFlow` against `model.RunFlow` (after the op's payload
conversions) on every flow of every fixture, `testdata/eval/flows.yaml`
(declared and implicit instances, `with:` and starts, a step on several
instances across contexts, an object with no machine, a step with
neither target nor event, failure paths with named targets and two with
one when, a compensation a machine cannot take, a held lock,
interruptions with and without an event and named targets) and the lock
fixtures among them, over random objects and payloads that are well
typed (built from the fixture's own values by field type, each kept only
when DomainForge's conversion takes it, and in a coherent call one value
a type, so an event's amount can equal an object's total) with one input
in about one call in seven a raw mutation, failure choices (by when and
by number), interruptions at every step and held locks, plus each flow's
directed runs (plain, with one input that does not convert, with each
held lock held, with each interruption)
(`TestEval_RunFlowAgreesWithModel`: 10 random runs a flow in `task
check`, 1500 under `DF_PROPERTY=full`): the same whole-call failures
with the same kind (DomainForge's limit errors `too_large`, a scale
error `scale`, any other conversion `bad_value`), under 20% of a
fixture's calls failing whole, and each fixture reaching the ends its
flows allow (checkout `done` and `failed`), locked steps or deliveries
where it has a lock and refused steps where a step has several
instances; the checkout runs `scripts/checkout.sh` makes, and the
refusals one by one. The emitted package builds and its tests pass in a module of its
own; output is deterministic. The TypeScript runtime is compared with the
Go one on the same corpus (`task eval:ts`), `simulate`, `step` and `runFlow` lines
included, exact but for error messages (a flow run's notes are compared too).
The macros, the extensions, `sum` and literal patterns are in the expression fuzz (every macro, the
extensions, `sum`, literal patterns), the edges table, the fixture's rules
and the step vectors (each macro and extension charge, matches' threads
on patterns whose live threads differ); the Pike VM is
held to `regexp.MatchString` through the evaluator (`TestEval_RegexVMIsRegexp`, invalid UTF-8
too, empty classes; each pattern refused is checked to be past a cap by
its program's own size) and the TypeScript VM to `regexp` on the corpus, its load on a bundle of the same patterns; the copy of
`sort.Slice` is held to it on order and comparisons
(`TestSort_CopyIsSortSlice`, the corpus's `sort` lines); the
comprehension and string bombs are `too_costly`, and at the budget's edge
both runtimes turn `too_costly` on the same input (`budgetExt`). The
decimals, timestamps and durations are in their own fuzz
(`TestEval_DecimalTimeFuzzAgreesWithCEL`, over an object with every such
field and payloads at the limits and past the strict shapes: 3 rounds in
`task check`, 12 under `DF_PROPERTY=full`, `task test:eval:full`),
their edges table (`TestEval_DecimalTimeEdgesAgreeWithCEL`, every
example the semantics doc gives), the fixture's rules R-132 to R-139 and
the step vectors (the string conversions' scans, the decimal and time
operations, `string()` of each, the decimal sum and the time sorts), all
replayed by the TypeScript runtime; `CheckObject` against `CheckInstance`
on the decimal and time fuzz's object (`TestEval_CheckObjectDecimalTimeAgrees`) and the
fixture's decimal `min`/`max` and datetime `enum` (an offset value, and
values past the strict shapes and years); decimal and time effects
through `Simulate` (`machines.yaml`'s Clock, `TestEval_SimulateDecimalTime`:
a value past the scale, a decimal and a number swapped, a date moved off
midnight, an overflow, an offset timestamp read back by the next event's
guard through `string()`), in the corpus too; the conversion and decimal
`sum` bombs are `too_costly` and both runtimes turn on the same input
(`budgetDecTime`); the checkout example lowers whole
(`TestEval_CheckoutLowersWhole`: R-001 too, and a complete order is
`ok`); and DomainForge itself never uses the host's zone
(`TestTimestamps_HostZoneIsNeverUsed`, under `TZ=America/Chicago`).

## Standard Schema

`index.ts` exports `schemas`: a [Standard Schema](https://standardschema.dev)
validator (`StandardSchemaV1`, the `~standard` interface Zod, Valibot and
ArkType implement and tRPC, TanStack Form, Hono's validators and others
consume) for each object, so a codebase that takes any Standard Schema
can use the model's exact checks with no dependency added. The
interface's types are copied into `runtime/standard.ts`, as the spec asks
of a library that implements it (the source is credited there); it is
TypeScript only, and the Go runtime is unchanged. `standard.ts` is not an
optional part ([Optional parts](generation.md#eval)): every module has objects to
validate, so it is written with the core, and no runtime file but
`index.ts` imports it (the core's only addition for it is
`Evaluator.checkObjectPaths`, `checkObject` with each issue's path as
segments and a copy of the state as it was read).

- **The keys.** `schemas` has one validator for each `ObjectName` (every
  object of the bundle: services and the imported objects it embeds too),
  keyed by it and only by it (`schemas["Ordering.Order"]`; an imported
  object `Import:Context.Name`). An object's own name is no key: `Order`
  could come to name another context's `Order` when the first is removed,
  and no type check would see the change. `Schemas` is the object's type,
  and `ObjectSchema<States[K]>` each validator's.
- **The interface.** `schemas[K]["~standard"]` is `{version: 1, vendor:
  "domainforge", validate}` (no `types` at run time; the type declares
  them: `StandardSchemaV1.InferInput` of a validator is `States[K]`, and
  `InferOutput` is `Checked<States[K]>`, the same type with `null` taken
  out of every declared field and list item, at every level, since a
  value with a `null` there has an issue; another key stays `unknown`).
  `validate(value)` is synchronous: it returns the result, never a
  promise, so a caller needs no `await` (the type says so:
  `ObjectSchema`'s `validate` returns `SchemaResult<Checked<T>>`, `{ value }`
  or `{ issues }` with each path's segments a string or a number, which is
  assignable to the spec's `Result`). It is a closure, so `const { validate } =
  schemas["Ordering.Order"]["~standard"]` works. Its options are ignored.
- **The verdict is `checkObject`'s `ok`.** `validate(value)` runs
  `checkObject(K, value)`. When `ok` is true the result is `{ value }`,
  a copy of the input as it was checked, never the input itself (as Zod
  and Valibot return their parsed copy): `checkObject` reads each
  property of the input once, before any check, and the copy is made from
  that reading, so a getter or proxy that gives one value to the check
  and another afterwards cannot hand the caller a value that was not
  checked. The copy is a plain object (prototype `Object.prototype`, each
  key an own property, `__proto__` too) holding the payload values as the
  evaluator read them, written back as input values (what `cases()`
  gives): keys in code-point order, a key whose value is `undefined` left
  out, a `Map` (at any level) a plain object, an integer a `number` (past
  2^53 a `JsonNumber` of its digits, a whole double a `Double`), a
  `Decimal` or `JsonNumber` read as its value (a fresh `Decimal`, `1.50`
  read as `1.5`; a whole `JsonNumber` a `number`), a string with lone
  surrogates with U+FFFD in their place, and every other value as given
  (a decimal given as a number stays a number). An object that is no
  plain object, `Map` or list (a class instance, a `Date`, a `Set`) is
  not copied: `checkObject` refuses it (`bad_value`), so it is one issue.
  Otherwise the result is `{ issues }`, in this order:
  - each field issue, `{message, path}`: the issue's message, and its path
    as segments, an object key a string and a list index a number
    (`lines[0].price.amount` is `["lines", 0, "price", "amount"]`; a key
    with a `.` or `[` in it is one segment, since the path is built as the
    check walks the state, never parsed from its text);
  - then each rule of severity `error` whose result is `fail`, `error` or
    `unsupported`, in the object's rule order, with no `path`
    (`checkObject` names no field for a rule): a failure's message is the
    rule's `message` (or `rule R-1 fails` when it has none), an error's
    `rule R-1 could not be evaluated (KIND): …`, and an unsupported rule's
    `rule R-1 is not supported by this evaluator: …`. A rule that cannot be
    evaluated is an issue: the check fails closed.
  - then, when `checkObject` listed only its first 1,000 field issues
    (`truncated: true`), a last issue with no `path`: `and more field
    issues, not listed: checkObject lists at most 1000` (`MORE_ISSUES`
    in `standard.ts`), so a cut list is never read as whole.
  - Not issues, as `ok` counts them: a rule of severity `warning` (or any
    other but `error`) whatever its result, a rule that is `unchecked`
    (evaluating it needed a field the state leaves out, or it reads one
    that did not convert: only that field's own issue, `required`,
    `type` or `scale`, can make it an issue) and a rule that is `prose`. To see them, call
    `checkObject(K, value)` and read its `rules`.
  - **Never a throw.** A value that `checkObject` refuses whole (one over
    the payload limits, `too_large`; one that is no mapping, `null` or
    `undefined` included, or holds a value no payload can, or a getter or
    proxy that throws, `bad_value`) is one issue with the error's message
    and no path, and so is anything else `checkObject` throws (an
    `Error`'s message, else a fixed text): `validate` does not throw for any
    input.
- **Zod.** Zod's own schemas do not run CEL rules, so the checks join a
  Zod schema through `.superRefine`: see the recipes below,
  with the JSON Schema of `json_schema: true` as the shape.

`json_schema: true` (with `ts` among the `languages`) writes
`ts/schemas.json`: one JSON Schema 2020-12 document, `$schema` and
`$comment` (the generated note), whose `$defs` hold every object the
jsonschema target gives a schema (services have none), and the imported
objects they embed, each keyed by its `ObjectName` (`"Ordering.Order"`),
in model order, imported ones after. Each is the jsonschema target's own
schema of the object ([The JSON Schema mapping](generation.md#the-json-schema-mapping),
the same code), with that target's default settings whatever
`gen.jsonschema` sets (`ids: model`, `decimal: string`, `source_keys:
ref,url`), so its shape is what `gen/schemas/<Object>.json` holds by
default; only a reference to another object differs: `#/$defs/<ObjectName>`,
not a file name, so the document is whole and a library that resolves only
local references (Zod's `fromJSONSchema` does) reads it. To validate one
object, give the document with a `$ref` at its root: `{ ...doc, $ref:
"#/$defs/Ordering.Order" }`. One document rather than a file per object:
its size is linear in the model (a file per object would repeat each
object's closure). It is capped at 4 MiB as every eval file is, but
alone: past it, `schemas.json` is not written (a run removes the one it
wrote before), with one `gen.eval_too_large` warning naming it, and the
bundle and the runtimes are written as ever (as the docs target stubs
only its oversized page). It is total as the jsonschema target is (a
model with errors still gets one), and the jsonschema target's findings
are its own: `schemas.json` adds none (that cap's warning aside), not
even for what its default settings drop that the project's
`gen.jsonschema` keeps (a decimal's `min` under `decimal: string`,
below). Without
the setting, or after it is turned off, there is no `schemas.json` (a run
removes the one it wrote). Read it with an import attribute (`import doc
from "./gen/eval/ts/schemas.json" with { type: "json" }`; with tsc,
`resolveJsonModule`) or `JSON.parse`.

The JSON Schema is not the evaluator's check, and a value can pass one and
not the other: it is the read shape of the jsonschema target, closed
(`additionalProperties: false`, where `checkObject` allows other keys),
requiring only an aggregate root's identity and status fields and the
`required` ones (where `checkObject` requires identity fields at every
level), giving a status field with no `enum` its states' names as one
(where `checkObject` has no enum check for it), and taking a decimal as a
string only (where `checkObject` takes a number, a `bigint` or a
`Decimal` too, and so with no `minimum` or `maximum` for a decimal's
`min` and `max`, which `decimal: string` cannot express); rules are in it
only as `x-domainforge-rules` text. Its
`pattern`s are ECMA-262 for RE2 ones (`gen.pattern_dialect` when they may
differ). Use it for the shape a library wants (a form's fields, a Zod
type), and `schemas` for the verdict.

### Recipes

A consumer of Standard Schema takes a validator as it is.
These three are written from each library's documented Standard Schema
support and were not run (the gate checks the interface, not the
libraries; the Zod recipe below was run):

```ts
import { schemas } from "./gen/eval/ts/index.ts";

const Order = schemas["Ordering.Order"];

// tRPC (v11): the input is checked, and typed Checked<States["Ordering.Order"]>.
const place = publicProcedure.input(Order).mutation(({ input }) => save(input));

// TanStack Form: a form-level validator.
const form = useForm({ defaultValues: {}, validators: { onChange: Order } });

// Hono, with @hono/standard-validator.
app.post("/orders", sValidator("json", Order), (c) => c.json(c.req.valid("json")));

// Any other caller.
const r = Order["~standard"].validate(value);
if (r.issues) for (const i of r.issues) console.log(i.path?.join("."), i.message);
```

Zod 4 (checked by hand with zod 4.6.7 against the checkout example's
output, not by a gate; `fromJSONSchema` is "semi-experimental" in Zod):
the shape from `schemas.json` through `z.fromJSONSchema`, the verdict
through `.superRefine`:

```ts
import { z } from "zod";
import doc from "./gen/eval/ts/schemas.json" with { type: "json" };
import { schemas } from "./gen/eval/ts/index.ts";

const { validate } = schemas["Ordering.Order"]["~standard"];
export const Order = z.fromJSONSchema({ ...doc, $ref: "#/$defs/Ordering.Order" }).superRefine((value, ctx) => {
  const r = validate(value);
  for (const issue of r.issues ?? []) ctx.addIssue({ code: "custom", message: issue.message, path: [...(issue.path ?? [])] });
});
```

What that check found: `fromJSONSchema` reads every `$defs` entry of the
checkout example's document (the `#/$defs/…` references, the decimal
string `pattern`, `format` `uuid`, `email`, `date-time`, the status
`enum`, `additionalProperties: false`, and the `x-schema-org` and
`x-domainforge-*` keys, which it ignores); it refuses a file of the
jsonschema target itself (`$ref: "Money.json"`: "External $ref is not
supported"), which is why `schemas.json` exists. A complete order
parses; a wrong total is one issue, the rule's message, with no path;
a quantity of 0 is two at `["lines", 0, "quantity"]` (Zod's `too_small`
and the evaluator's `min`). And the differences above show:
- Zod runs `.superRefine` only when its own check leaves the value
  whole: after a missing required key, a value of the wrong type or a
  status outside the enum it reports its issue alone (a bad `uuid` or
  `date-time` format still lets the refinement run). Call `validate`
  yourself where every issue is wanted.
- A decimal given as a number (`10`) fails Zod's `type: string`, which
  `schemas` takes; give decimals as text.
- An entity's identity inside an aggregate (`lines[0].id`) is required
  by `schemas`, not by the JSON Schema: Zod passes a line without one
  and the refinement reports it.
- A `duration` is Go's `time.ParseDuration` text (`1h30m`) in both: the
  JSON Schema's `pattern` ([The JSON Schema mapping](generation.md#the-json-schema-mapping))
  is that syntax, and takes a total past about 292 years that the
  evaluator refuses.
- A `date` or `datetime` the evaluator takes without an offset
  (`2024-01-01T10:00:00`) fails Zod's `date-time`; give RFC 3339 with an
  offset.

Valibot and ArkType read no JSON Schema in their core packages, so they
have no recipe as short as Zod's; where they take a Standard Schema (as
their ecosystems' consumers do), `schemas["Context.X"]` is one already.

### Tested in TypeScript

Tested (`scripts/eval-ts.mjs`, `task eval:ts`): every `checkObject`
line of the T2 corpus also goes through its object's
`schemas[name]["~standard"].validate`, compared with that call's own
`checkObject` result: issues exactly when `ok` is false, the messages and
paths the rules above give (each path's text, joined as `checkObject`
writes it, is the issue's `path`, and the more-issues issue last when it
is `truncated`), a plain copy as the value, never the input, that passes
again and copies to itself, a deep-frozen input unchanged, and one issue,
never a throw, where `checkObject` throws; the hostile inputs (deep
nesting, a 64 MiB string, non-objects, `null`, `undefined`, a throwing
getter and proxy, a cycle, a class instance, a `Date`, a `Set`) each give
one issue; a getter that gives `90s` once and `12345` after is read once
and the copy holds `90s`; a `Map` (nested too) comes back a plain object,
a `__proto__` key an own key, and the copy's keys, ints, `JsonNumber`s
and `Decimal`s are as above; 1,024 `null`s in a list end with the
more-issues issue; the keys are the qualified names alone. Each emitted
`eval.test.ts` puts every rule case through it too (issues exactly when
`checkObject` is not `ok`, else a copy equal to the payload that passes
again), and `{}` and an empty `Map` through each object whose empty state
the Go runtime finds ok at generation (they pass, giving a plain copy), so
a passing validate is tested in every module with such an object
(checkout's events). tsc checks that `StandardSchemaV1.InferInput<typeof
schemas["Ordering.Order"]>` is `States["Ordering.Order"]` and `InferOutput`
`Checked<States["Ordering.Order"]>` (`id` `string | undefined`, a nested
`Money` checked too, another key `unknown`), that a validator is
assignable to the spec's `StandardSchemaV1` and a checked value to the
input type (`evalTSRoundTrip`); `index.ts`'s golden holds the export
(`TestEval_CheckoutGolden`); `TestEvalTS_PartsByUse` that no runtime file
but `index.ts` imports `standard.ts`; `TestEval_JSONSchemaSetting` that
`schemas.json` is the jsonschema target's schemas with local references,
deterministic, its defaults whatever `gen.jsonschema` sets, only with the
setting and `ts`, and removed when it is turned off;
`TestEval_JSONSchemaRefsResolve` that every fixture's references (imports
among them) name a `$defs` key; `TestEval_JSONSchemaAddsNoFinding` that it
adds no finding; `TestEval_JSONSchemaCapped` that past the cap only it is
left out, with one finding, the rest written, the same on a second run;
`TestDurationPattern_IsParseDuration` and
`TestDurationSchema_PatternNotFormat` the duration pattern; and
`TestEval_JSONSchemaTotal` a model with errors, a recursive object and a
name two contexts share.


## Evaluating outside DomainForge

The `eval` generation target (REQ-054; [generation.md,
eval](generation.md#eval)) writes an evaluator, in TypeScript and in Go, that checks a
state against the model with no CEL, DomainForge or wasm. Its results are
defined as projections of what DomainForge itself says for the same input,
so DomainForge is the oracle its tests compare with. This section is the
contract both runtimes implement: what is here is what DomainForge does
today (the sections it links to own each rule), written out where a second
implementation needs it exactly. Where an expression uses a construct an
evaluator does not implement, the evaluator says `unsupported` (a rule) or
blocks the event (a guard or effect), never a guess.

The calls and their oracles:

| Evaluator call | DomainForge's own result |
|---|---|
| `testRule(rule, payload)` | `rule test RULE --payload P`: `model.Evaluate` on the bound payload |
| `checkObject(object, state)`'s `rules` | the simulator's rule baseline (`evalRule`): [A rule on an object](project-behaviour.md#a-rule-on-an-object-evalrule) |
| `checkObject(object, state)`'s `fields` | `model.CheckInstance`, and `object check OBJECT --payload P` ([Checking an instance](project-behaviour.md#checking-an-instance)) |
| `schemas[object]["~standard"].validate(state)` (TypeScript only) | `checkObject`'s, projected: no issues exactly when it is `ok`, each field issue and each failing, erring or unsupported rule of severity error an issue ([Standard Schema](#standard-schema)) |
| `step`, `simulate` | `model.Simulate` ([Analysis and simulation](project-behaviour.md#analysis-and-simulation)) |
| `runFlow` | `model.RunFlow` ([Running a flow](project-behaviour.md#running-a-flow); [Flows outside DomainForge](#flows-outside-domainforge)) |

What is compared with DomainForge is a value, or the fact that the call
erred; never an error's text. Error kinds (below) are compared between the
two runtimes only.

### Payload values

A payload (a state, an event's payload, a rule case) is converted as
`model.Check.Bind` converts it ([CEL](project-behaviour.md#cel), *Payload values are
converted in the model*):

1. **Read.** JSON or YAML decodes to strings, booleans, null, lists,
   mappings (keys are strings) and numbers. A whole number that fits int64
   is an int however written (`25.0` is `25`); any other number is an
   exact decimal from its text (`0.1` is 0.1; a whole number past int64 is
   a decimal); one past 38 digits or places is refused where it is read
   ([Decimal payloads](project-behaviour.md#decimal-payloads)). A lone surrogate in a JSON
   string reads as U+FFFD, as Go's decoder reads it, as does each byte of
   JSON text that is not UTF-8. A Go string given to the Go runtime that
   is not UTF-8 is kept as it is, as `model.Check.Bind` keeps it: `size`
   counts each invalid byte as one code point and orderings compare bytes
   (`TestEval_InvalidUTF8AgreesWithBind`); JavaScript strings cannot hold
   one. What a JavaScript string can hold that is not Unicode text is a
   lone surrogate: the TypeScript runtime reads each as U+FFFD (in a
   value and in a key, before the limits count it: 3 bytes, as U+FFFD is),
   the same result as Go's for the JSON escape of one, so the text a
   TypeScript caller gives never meets the invalid-UTF-8 case.
2. **Bound.** The whole payload (`self`) is checked against the payload
   limits before anything converts: at most 64 KiB (each string and key
   counted in UTF-8 bytes, 8 bytes per list, mapping and other value), at
   most 1024 items in one list or keys in one mapping, and at most 32
   levels of nesting (the payload itself is level 0). Over any of them is
   `model.too_large`. An evaluator counts the value it is given before it
   reads or copies any of it, as `model.CheckPayload` counts: a string is
   its length, a list 8 plus its items, a mapping 8 plus each key's length
   and its value, anything else 8; a value that appears in several places
   (a Go slice shared by many items) counts at each, and one running count
   is kept across the whole walk (in UTF-8 byte order of each mapping's
   keys), which stops at the first byte over, so a payload built to be
   large without its text being large is refused at once. The limits are
   checked before any value converts or is refused as `bad_value` (the
   TypeScript runtime counts and reads in one walk, each of a caller's
   properties read once, and keeps the first bad value until the walk
   ends, so `too_large` anywhere still wins). The whole payload is bounded, even when it has a key `self` (as
   `model.ParsePayload` bounds what `rule test --payload` reads;
   `Check.Bind` alone bounds only `self`).
3. **Convert.** Each declared field converts to its type, recursively
   through embedded objects and lists:

   | Declared | Accepts | Refuses |
   |---|---|---|
   | text (`string`, `text`, `uuid`, `uri`, `email`), `ref X` | a string | anything else (a number is not text) |
   | `boolean` | `true`, `false` | anything else (`"true"` too) |
   | `integer` | an int; a decimal or double that is whole and fits int64 (a double when −2^63 ≤ x < 2^63, checked before converting) | a fraction, a whole number past int64, a string |
   | `number` | an int or a double; a decimal as its nearest double | a string |
   | `decimal` | an int; a decimal; a double by its shortest text; a string of decimal text (`"10.50"`) | more places than the field's `scale` (never rounded); text that is no decimal |
   | `datetime` | a string in RFC 3339 (with fractions), or `2006-01-02T15:04:05` (read as UTC), or `2006-01-02` (UTC midnight); the value keeps the offset its text gives, as a fixed offset ([Timestamps and durations](#expressions)) | any other string or value |
   | `date` | the same, when it is a UTC midnight | a time of day |
   | `duration` | a string in Go's `time.ParseDuration` syntax (`1h30m`, `-2.5s`, `300ms`) | any other |

   The text grammars are Go's, exactly:

   - **datetime**: the text must first have one of three fixed shapes,
     every field its full width: cel-go's strict RFC 3339
     (`isStrictRFC3339`, the shape `timestamp(s)` takes: [Timestamps and
     durations](#expressions)), that shape without its zone
     (`2006-01-02T15:04:05`, an optional `.` and fraction digits), or
     `2006-01-02`; then Go's `time.Parse` reads it, with
     `time.RFC3339Nano`, the zoneless layout (UTC) or `time.DateOnly`
     (UTC midnight) by its shape. So it accepts more than 9 fraction
     digits (truncated to nanoseconds), a fraction on the zoneless
     layout, and the offset `-00:00`; refuses a fraction after `,`, a
     one-digit field (`2024-01-01T1:00:00Z`), an offset past ±23:59
     (`+24:00`) or without its colon (`+0530`), a lowercase `t` or `z`,
     second `60`, hour `24`, a day its month lacks and a time without
     seconds; and an instant outside years 1 to 9999 (its whole seconds
     outside −62,135,596,800 … 253,402,300,799: `0000-01-01`,
     `0001-01-01T00:00:00+00:01`, `9999-12-31T23:59:59-00:01`) is
     refused too (`bad_value`). The value's location is UTC for offset 0
     and a fixed zone of its offset otherwise, never the host's zone.
   - **decimal** (`decimal.Parse`): an optional sign (`+1`, `-1`), digits
     with an optional point and optional digits on either side (`.5`, `5.`),
     an optional exponent (`1e-2`, `1E+5`: `e` or `E`, then at most 5
     characters read by Go's `strconv.Atoi`, so `1e00005` reads and
     `1e000005` and `1e+-5` do not); no spaces, no `_`, at most 256
     bytes, at most 38 significant digits and 38 places; and text whose
     written places (the fraction's digits less the exponent) are below
     −76 or above 152 is refused before anything is normalised, a zero
     included (`0e-200`, `0e200`). In a payload every refusal is
     `bad_value`; `decimal(s)` in an expression tells them apart: text
     past 256 bytes or not of this shape is `bad_value`, a value past
     the digits or places (or those written places) `scale`. The value is normalised (trailing
     zeros dropped) before its places are counted against `scale`, so
     `"10.500"` fits scale 2.
   - **duration** (`time.ParseDuration`): `0`, an optional sign (`+1h`),
     fractions (`.5s`), the units `ns`, `us`, `µs`, `ms`, `s`, `m`, `h`;
     a value past int64 nanoseconds is refused.
   | an embedded object | a mapping: each key the object declares converts by its field's type; other keys are kept as they are | anything else |
   | `list T` | a list: each element converts as `T` | anything else |
   | a type that does not resolve (`dyn`) | anything, unconverted | |

   A value that does not convert fails the whole call: `model.bad_value`
   (exit 2) for a simulated object or an event payload, the result `error`
   for a rule case or `rule test`; except in `checkObject` and `object
   check`, where it is an issue at its path and the rules that read its
   field are `unchecked` ([Checking an instance](project-behaviour.md#checking-an-instance)). **Top-level keys the object does not
   declare are dropped** before evaluation (a rule cannot read them, except
   through `self`, which keeps them); keys inside an embedded object, and
   `self`'s, are kept unconverted. Neither is an error
   (`model.unknown_payload_key` is a warning).
4. **Null.** A null converts to null, at any depth and whatever the
   declared type. It is a value that is present: `has(self.f)` is true
   for `f: null`, and a rule reading `f` is evaluated (not `unchecked`).
   What CEL then does with it (`s` a string, `q` an int, `b` a bool, `d`
   a decimal, `tags` a list, each null):
   - **gives a result**: `s in ['a']` is `false`; `[s].size()` is 1;
     `q == q` is `true` (null equals only null); `d == decimal('1')` is
     `false`; `dyn(q) == null` is `true`; `has(self.total.amount)` with
     `total: null` is `false`;
   - **errs**: `!b`; `b ? x : y`; arithmetic (`q + 1`); an ordering
     (`q > 0`, "no such overload"); `size(s)`; every conversion
     (`string(s)`, `int(q)`); a comprehension over it (`tags.all(…)`);
     indexing it (`tags[0]`, "no such key: 0"); null as an index
     (`xs[q]`); selecting a field of it (`total.amount`, as an absent
     field errs).

   (`f == null` on a typed field does not type-check.) A null is never a
   field's value for an instance check ([Checking an
   instance](project-behaviour.md#checking-an-instance)) nor an effect's result.

### Expressions

Rules, guards and effects are CEL, checked as [CEL](project-behaviour.md#cel) and
[Exact decimals](project-behaviour.md#exact-decimals) say; at run time:

#### Variables

A rule reads its object's fields by name and the bound
payload as `self`; a guard and an effect read `event` too ([CEL](project-behaviour.md#cel)).
A field called `self` or `event` shadows the variable (the field wins;
the `eval` target refuses such a model, from E0b). An absent top-level
field is no variable: reading it errs ("no such attribute"). `self.f`
with `f` absent errs ("no such key"), as does a missing key of any
mapping and a field of an embedded object the payload leaves out.
`has(x.f)` tests a key's presence: `false` on a mapping without it or
on a null, and an error when `x` itself is absent.

#### Errors are values

Errors are values until something decides the result:
- `a && b && …` evaluates its terms left to right and is `false` at the
  first `false`, without evaluating the rest; else the first term that
  erred (or was not a bool, which is "no such overload") is the result;
  else `true`. So `false && err` and `err && false` are both `false`,
  and `err1 && err2` is `err1`. `||` is the same with `true`.
- `c ? a : b` evaluates `c` and then only the branch it takes; an
  erring or non-bool `c` is the result (an error).
- `@not_strictly_false(x)` (what the comprehension macros' loop
  conditions call) is `x` when `x` is a bool, else `true`: an error
  never stops a loop by itself.
- The comprehensions are cel-go's own expansion of each macro (below):
  an empty range gives the result of the start without a step, and
  `all` is `false` at the first element that is `false` and stops;
  else the first error, if one erred; else `true`.
- Every other call evaluates its arguments left to right and the first
  error is its result.

#### Comprehensions

`all`, `exists`, `exists_one`, `map` (both forms),
`filter` and the lists extension's `sortBy` are macros: the checked
expression holds cel-go's own expansion of each (cel-go v0.33.2,
`parser/macro.go` and `ext/lists.go`), and the evaluator runs that
expansion, never a macro of its own. A comprehension has an iteration
variable, a range, an accumulator variable and its start (`init`), a
loop condition, a step and a result. The accumulator is `@result`,
which no expression can name (cel-go's hidden accumulator, its default;
`__result__` is an ordinary, undeclared identifier):

| Macro | Range | `init` | Condition | Step | Result |
|---|---|---|---|---|---|
| `r.all(x, p)` | `r` | `true` | `@not_strictly_false(@result)` | `@result && p` | `@result` |
| `r.exists(x, p)` | `r` | `false` | `@not_strictly_false(!@result)` | `@result \|\| p` | `@result` |
| `r.exists_one(x, p)` | `r` | `0` | `true` | `p ? @result + 1 : @result` | `@result == 1` |
| `r.map(x, f)` | `r` | `[]` | `true` | `@result + [f]` | `@result` |
| `r.map(x, p, f)` | `r` | `[]` | `true` | `p ? @result + [f] : @result` | `@result` |
| `r.filter(x, p)` | `r` | `[]` | `true` | `p ? @result + [x] : @result` | `@result` |
| `r.sortBy(x, k)` | `[]` | `r`, in the accumulator `@__sortBy_input__` | `false` | `@__sortBy_input__` | `@__sortBy_input__.@sortByAssociatedKeys(@__sortBy_input__.map(x, k))` |

(`sortBy` is a binding: an empty range, so its result is evaluated
once with the target in the accumulator.) A comprehension evaluates as
cel-go's `evalFold`:
1. **The range.** An error is the result. A list iterates its
   elements in order; a mapping its keys, in the map's order (below); a
   null errs (`absent`, "expected iterable type"), as does any other
   value (`no_overload`; only `dyn(…)` can make one reach a range).
2. **The start.** `init` is evaluated in the enclosing scope (it sees
   neither of the comprehension's variables). cel-go evaluates it when
   the accumulator is first read. Every macro's `init` but `sortBy`'s
   is a literal (nothing to err, nothing observable), and `sortBy`'s
   range is empty, so its result reads it first: evaluating `init` right
   after a range that did not err is the same. It is a fresh value in
   each evaluation, never a constant shared between evaluations (so the
   in-place append, Limits and errors, never touches another's list).
3. **Each element**, bound to the iteration variable: the condition is
   evaluated first. `true` goes on: the step is evaluated and its value
   is the new accumulator. `false` stops the loop. An error stops it
   too and the comprehension errs (cel-go's interrupted fold; no macro's
   condition can give one, as `@not_strictly_false` and `true` never
   err). A run-time `unsupported` goes on, as the error it stands for
   would have been made `true` by `@not_strictly_false`: a later
   `false` still settles `all` (`unsupported && false` is `false`), and
   a loop that ends with it gives `unsupported`.
4. **The result** is evaluated with the accumulator; the iteration
   variable is no longer bound (cel-go's `computeResult`), so a name it
   shadowed is the outer one again.

A comprehension's variables shadow the variables around it (a field `x`
is hidden inside `xs.all(x, …)`, an outer comprehension's `x` inside an
inner one's), and each nested comprehension has its own accumulator. So
`exists` is `true` at the first `true` and stops, else the first error,
else `false`; `exists_one` evaluates every element, and errs if any
erred (`[1, 2].exists_one(x, x / (x - 1) > 0)` errs although 2 holds);
`map` and `filter` evaluate every element too (their condition is
`true`) and err if any `p` or `f` erred. Which error is the steps'
own (`err + [f]` is `err`, but a later `p` that errs is the value of
its `?:`), so it is the one the expansion gives, the same in both
runtimes: error kinds are compared between them, never with
DomainForge's.

#### Ranges that are mappings

`all`, `exists` and `exists_one` over a
mapping give the same value, or err, in any order of its keys (only
which error, its kind, and the steps it took can differ), so the
evaluator iterates in the map's order, the same in both runtimes. A
comprehension that builds a list (`map`, `filter`) gives its elements in
the range's order, which for a mapping is Go's random map order in
cel-go: a `map` or `filter` whose range is not a list by its checked
type (a mapping, or a `dyn`, which can hold one) is refused
(`unsupported`), never given an order. `sortBy`'s inner `map` is over
its target: a target that is not a list by type (a `dyn`) is refused by
the same rule.

#### Integers

Integers (`int`, int64; `uint`, uint64): `+`, `-`, `*`, unary `-`
and the conversions err on overflow (`-(-9223372036854775808)` too, and
`uint` below zero); `/` and `%` by zero err, `/` truncates toward zero,
and `%` takes the dividend's sign. `int(x)` of a double truncates toward
zero and errs unless −2^63 < x < 2^63 (so exactly −2^63 errs, as do NaN
and ±Inf); `uint(x)` of a double errs for any x < 0 (−0.5 too) and from
2^64; `int(s)` of a string reads base 10 with an optional sign and no
spaces.

#### Doubles

Doubles are IEEE 754 binary64: `/` by zero is ±Inf or NaN (no
error), and NaN equals nothing (itself included). An ordering (`<`,
`<=`, `>`, `>=`) with a NaN operand is `false`, except through the
decimal operators (under `dyn`, below), where it errs ("NaN values
cannot be ordered").
`string(x)` of a double is Go's `%g` (`fmt.Sprintf("%g", x)`, cel-go's
`double.go`), the shortest digits that read back: in exponent form when
the decimal exponent is below −4 or at least 6 (whatever the number of
digits), with a sign and at least two exponent digits; else plain. With
`x` a `number` field: 100000 gives `"100000"`, 1e6 `"1e+06"`, 1234567
`"1.234567e+06"`, 0.0001 `"0.0001"`, 1e-5 `"1e-05"`. (A literal such as
`string(1000000.0)` that meets no double is a decimal: `"1000000"`.)

#### Mixed numbers

Mixed numbers (CEL's cross-type numeric comparisons, cel-go's
`compareDoubleInt` and its kin). An int and a uint compare exactly. An
int or a uint beside a double: a double below the int's range (or below
0 for a uint) is less, one above it is greater, and otherwise **the int
converts to the nearest double** and the doubles compare. So with `x` a
double holding 2^53, `9007199254740993 > x` is `false`. (A literal such
as `9007199254740992.0` that meets no double is a decimal, and exact:
[Decision table](project-behaviour.md#decision-table).) `==` across them (under `dyn`,
where the checker lets it through) is the same comparison being 0, and
`false` beside NaN.

#### Equality

Equality comes in two kinds, chosen when the expression is checked:
- **CEL's own**, wherever no decimal and no `dyn` reaches the operator:
  values of one type compare by value; lists compare by size then
  element by element; mappings by size then key by key (a key missing
  on the other side is `false`); `null` equals only `null`; NaN equals
  nothing.
- **DomainForge's decimal equality** (`@dec.eq`, `@dec.ne`), wherever
  a decimal or a `dyn` value reaches `==`, `!=` or `in` ([How decimals
  are checked](project-behaviour.md#how-decimals-are-checked)): a decimal equals a decimal
  of the same value (`1.50 == 1.5`) and an int or a uint of the same
  value exactly, and **errs** beside a double ("a decimal compares only
  with a decimal"), on either side; beside any other value it is
  `false`. Lists and mappings compare by size first (a different size
  is `false`, whatever the elements), then element by element, where an
  element that errs is the result and a `false` does **not** stop the
  walk (so a later error still wins); else `false` if any element was,
  else `true`. `x in list` walks the list in order and returns at the
  first element that is equal (`true`) or errs (that error); else
  `false`. `x in map` tests the keys (a decimal `x` is in a map with an
  int key of its value).
- The other decimal operators (`@dec.add`, `@dec.sub`, `@dec.mul`,
  `@dec.neg`, `@dec.lt`, `@dec.le`, `@dec.gt`, `@dec.ge`) are exact when
  either operand is a decimal: the other converts exactly (an int, a
  uint) or by its shortest text (a double; one outside the decimal's
  range errs), an error operand is the result, and any other type errs
  ("no such overload"). With no decimal operand they are CEL's own
  operator on the values. Results past 38 digits or places err; nothing
  rounds but `decimals.round` and `decimals.divide` ([Decision
  table](project-behaviour.md#decision-table)).

#### Decimals

Decimals (`internal/decimal`, written again in each runtime, on
Go's `math/big` and TypeScript's `bigint`): a decimal is an exact
`c × 10^-p`, kept canonical (no exponent, no trailing zeros, no `-0`),
of at most 38 significant digits and 38 places. Every result is
normalised first and then held to those limits: past either it errs
(`scale`), never rounded (`0.5 * 0.2` is `0.1`, one place;
`decimal('99999999999999999999999999999999999999') + 1` errs).
- **Literals.** Which fractional literals are decimals is the checker's
  decision ([Decision table](project-behaviour.md#decision-table)), never the
  evaluator's: generation lowers the expression DomainForge checked (a
  rule or a constraint as `validate` checks it, an effect through
  `Checker.CheckValue` with its field's type, so `rootWant` types a
  literal effect as its field), where each decimal literal is a folded
  constant, written into the bundle as a literal of type `decimal`
  with its canonical text (`1.50` is `"1.5"`, `-0.0` is `"0"`). So `q >
  0.5` with `q` an int is `@dec.gt(q, 0.5)` and exact, and `n > 0.5`
  with `n` a `number` compares doubles.
- **Operands** of the arithmetic and ordering `@dec.*` (`@dec.add`,
  `@dec.sub`, `@dec.mul`, `@dec.neg`, `@dec.lt`, `@dec.le`, `@dec.gt`,
  `@dec.ge`), of `decimals.*` and of the decimal `sum` convert as
  `toDec` does (`@dec.eq`, `@dec.ne` and `@dec.in` never convert a
  double: a decimal beside one errs, `no_overload`, as Equality says): a decimal is itself, an int and a uint
  exactly, a double by its shortest text (Go's
  `strconv.FormatFloat(x, 'g', -1, 64)`, the digits JavaScript's
  `Number.prototype.toString` gives, read as decimal text: `0.1` is
  0.1, `1e22` is 10^22); a NaN or an infinity errs (`bad_value`), a
  finite double past the limits errs (`scale`: `1e38`, which has 39
  digits, `5e-324`); an error is the result (the left operand's
  first); any other value, a null included, errs (`no_overload`,
  `dyn(d) + dyn(s)` and `dyn(s) + dyn(d)` alike). `d + e` and `d - e`
  align the places, `d * e` multiplies the coefficients and adds the
  places, `-d` never errs, an ordering compares the exact values.
- **Conversions.** `decimal(d)` is `d`; `decimal(i)` is exact;
  `decimal(x)` of a double converts as an operand; `decimal(s)` reads
  the decimal grammar ([Payload values](#payload-values)): text that
  is no decimal errs `bad_value` (`decimal(' 1')`, `decimal('1_0')`;
  `'+.5'` and `'5.'` read), a value past the limits `scale`
  (`decimal('1e38')`, `decimal('1e-39')`). `double(d)` is the double
  nearest the exact value, ties to even (Go's `strconv.ParseFloat` of
  its text; never an error). `int(d)` truncates toward zero and errs
  past int64 (`overflow`; `int(decimal('-9223372036854775808.9'))` is
  −2^63). `string(d)` is the canonical text (`"1.5"`, `"20"`,
  `"-0.05"`, `"0"`). There is no `uint(d)` nor `decimal(u)` (neither
  type-checks).
- **`decimals.round(x, n[, mode])` and `decimals.divide(a, b, n[,
  mode])`**: `x`, `a` and `b` are decimals or ints (an int exactly);
  `n` is an int literal from 0 to 18 and `mode` a string literal,
  `half_up` (the default: half away from zero) or `half_even` (both
  checked by DomainForge, so a bundle holds them as literals and never
  meets another). Both round an exact quotient `N / Q` to an integer
  as `decimal.RoundDiv` does: the quotient truncated toward zero and
  its remainder `r`; when `r ≠ 0` and `2|r| > |Q|`, or `2|r| = |Q|`
  and the mode is `half_up` or the truncated quotient is odd, it moves
  one away from zero (toward the sign of `N / Q`). `round` gives `x`
  itself when it has at most `n` places, else its coefficient over
  `10^(p−n)` so rounded, at `n` places. `divide` errs when `b` is zero
  (`divide_by_zero`), else gives `a / b` so rounded at `n` places (`a`'s
  coefficient times `10^(n + p_b − p_a)` over `b`'s, or `b`'s scaled
  when that power is negative), and errs past the limits (`scale`:
  `decimals.divide(decimal('1e37'), decimal('0.001'), 2)`).
  `decimals.round(2.345, 2)` is `2.35` (`half_even`: `2.34`),
  `decimals.round(-2.5, 0)` `-3` (`half_even`: `-2`),
  `decimals.divide(-1, 8, 2)` `-0.13` (`half_even`: `-0.12`).
- `math.abs(d)` is exact and `math.sign(d)` the decimal −1, 0 or 1.
  `<list>.sum()` of decimals (`list_decimal_sum`) starts from the
  decimal 0 and adds each element converted as an operand (so an int
  or a double element is exact: `[d, n].sum()` with `n` a `number` is
  a decimal; a null or a string errs, `no_overload`), and errs past the
  limits (`scale`). It is chosen by the list's first element as any
  run-time overload is (below): `dyn([2.5, 1]).sum()` is `3.5`,
  `dyn([1, 2.5]).sum()` is `list_int_sum` and errs at 2.5.
- A decimal has no CEL ordering (cel-go's `Compare`): `sort` and
  `sortBy` of decimals and `math.least` and `math.greatest` of them do
  not type-check, and a decimal that reaches one through `dyn` errs
  (`no_overload`: `math.least(dyn([2.5, 1]))`, where 2.5 is a decimal).
- **In CEL's own equality** (the lists extension's `distinct`,
  `hasAll`, `hasAny`, `hasOnly` and `hasExactly`, which DomainForge
  does not rewrite), a decimal reaches `==` only through `dyn`, and the
  left value's `Equal` decides, as cel-go's does, and only `true`
  counts: a decimal on the left equals a decimal, an int or a uint of
  its value and nothing else (beside a double DomainForge's
  `decVal.Equal` errs, and the extension takes that as not equal); any
  other value on the left is not equal to a decimal. The left value is
  the element looked for (`hasAll`'s argument's element, `distinct`'s
  later element, compared with each one kept):
  `[dyn(3), dyn(decimal(3))].distinct()` is `[3]`,
  `[dyn(decimal(3)), dyn(3)].distinct()` keeps both, and `hasExactly`
  with a decimal on one side only is `false` in either order (it looks
  each way, and one way finds nothing).

#### Timestamps and durations

Timestamps and durations (cel-go v0.33.2's
`common/types/timestamp.go`, `duration.go` and `overflow.go`, and
`common/stdlib/standard.go`):
- **Values.** A duration is an int64 count of nanoseconds. A
  timestamp is an instant (whole seconds since the Unix epoch,
  floored, and nanoseconds from 0 to 999,999,999) with the fixed
  offset it was read with: a payload's `datetime` the offset its text
  gives (`Z`, `-00:00`, the zoneless form and a date are offset 0),
  `timestamp(s)` the offset in `s`, `timestamp(i)` offset 0, and `t ±
  d` keeps `t`'s. Only `string(t)` shows the offset: comparisons,
  equality, `t1 - t2`, `int(t)` and the getters are of the instant,
  the getters in UTC unless given a zone, and the wire form is UTC
  (`model.PayloadValue`).
- **The host's zone** is never used: DomainForge fixes the location
  of every timestamp it reads (a payload's, and `timestamp(s)`'s, whose
  cel-go conversion `internal/expr` redeclares), so
  `string(timestamp('2024-03-09T12:00:00-06:00') + duration('24h'))`
  is `"2024-03-10T12:00:00-06:00"` on any host
  (`TestTimestamps_HostZoneIsNeverUsed` runs it under
  `TZ=America/Chicago`).
- **Comparisons.** `<`, `<=`, `>`, `>=`, `==` and `!=` of two
  timestamps compare the instants (`timestamp('2024-03-09T12:00:00+05:30')
  == timestamp('2024-03-09T06:30:00Z')`), of two durations the
  nanoseconds. A timestamp beside a duration (through `dyn`): an
  ordering errs (`no_overload`), `==` is `false`.
- **Arithmetic** (`add_timestamp_duration`, `add_duration_timestamp`,
  `add_duration_duration`, `subtract_timestamp_timestamp`,
  `subtract_timestamp_duration`, `subtract_duration_duration`, and
  the same through `@dec.add`, `@dec.sub` and `@dec.neg` by the left
  operand's type):
  - `d1 + d2`, `d1 - d2`: in int64 nanoseconds; past it errs (`range`).
    `-d` exists only through `@dec.neg` (`-dyn(d)`; CEL declares no
    `-` of a duration) and errs for −2^63 ns (`range`).
  - `t + d` and `d + t`: `s = s_t + d / 10^9` and `ns = ns_t + d %
    10^9` (Go's truncated `/` and `%`), then `ns` carried into `s` until
    it is in 0 … 999,999,999, each addition checked in int64; then `s`
    must lie in −62,135,596,800 … 253,402,300,799 (from
    `0001-01-01T00:00:00Z` to `9999-12-31T23:59:59.999999999Z`), else
    it errs (`range`); the offset is `t`'s. `t - d` is `t + (-d)`, and
    `-d` errs first for −2^63 ns (`range`).
  - `t1 - t2`: `(s1 − s2) × 10^9 + (ns1 − ns2)`, each step checked in
    int64, a duration; past int64 it errs (`range`: instants more than
    about 292 years apart, `timestamp('9999-12-31T23:59:59Z') -
    timestamp('0001-01-01T00:00:00Z')`).
  - Anything else through `dyn` errs (`no_overload`): `d * 2`, `1 +
    t`, `t + t`, `d - t`, `-t`.
- **Range.** Every timestamp is held to years 1 to 9999 (its whole
  seconds, as above): a payload's ([Payload values](#payload-values)),
  an enum value's, a conversion's and an arithmetic result's, so every
  instant's text has a four-digit year and reads back.
- **Conversions.**
  - `timestamp(s)`: `s` must have cel-go's strict RFC 3339 shape
    (`isStrictRFC3339`: a 4-digit year 0000 to 9999, `-`, month 01 to
    12, `-`, day 01 to 31, `T` or `t`, hour 00 to 23, `:`, minute 00 to
    59, `:`, second 00 to 60, optionally `.` and one or more digits,
    then `Z`, `z` or `+hh:mm` or `-hh:mm` with hh 00 to 23 and mm 00
    to 59, and nothing else: no space, no `,`), and then be read by
    Go's `time.Parse(time.RFC3339, s)`, which refuses a lowercase `t`
    or `z`, second 60 and a day its month lacks, and truncates
    fraction digits past nine. Either failing errs (`bad_value`:
    `timestamp('2024-01-01T24:00:00Z')`, `timestamp(' 2024-01-01T00:00:00Z')`,
    `timestamp('1700000000')`); an instant outside the range errs
    (`range`: `timestamp('0000-01-01T00:00:00Z')`).
  - `timestamp(i)` of an int: `i` seconds after the epoch, offset 0,
    when `i` is in the range's seconds, else `range`.
  - `timestamp(t)` and `duration(d)` are themselves; `duration(s)` is
    `time.ParseDuration` ([Payload values](#payload-values); any
    failure `bad_value`).
  - `int(t)`: the whole seconds since the epoch, floored
    (`int(timestamp('1969-12-31T23:59:59.5Z'))` is −1). `int(d)`: the
    nanoseconds.
  - `string(t)`: Go's `Format(time.RFC3339Nano)` in its offset: the
    fraction without its trailing zeros (none when zero), then `Z` for
    offset 0 or `±hh:mm`. `string(d)`: `strconv.FormatFloat(x, 'f',
    -1, 64)` then `s`, where `x` is Go's `Duration.Seconds()`,
    `float64(d / 10^9) + float64(d % 10^9) / 1e9` in doubles: `"5400s"`
    for 1h30m, `"-1.5s"`, `"0.000000001s"`, and `"9223372036.854776s"`
    for 2^63 − 1 ns, where the double rounds. (Not
    `Duration.String`, which is the wire form, `1h30m0s`.)
- **Getters**, member calls of a timestamp: `getFullYear()`,
  `getMonth()` (0 to 11), `getDayOfYear()` (0 to 365),
  `getDayOfMonth()` (0 to 30), `getDate()` (1 to 31), `getDayOfWeek()`
  (0, Sunday, to 6), `getHours()`, `getMinutes()`, `getSeconds()` and
  `getMilliseconds()` (the nanoseconds over 10^6, rounded down), of the
  instant's civil time in the proleptic Gregorian calendar (year 0 is
  a year), in UTC. With a zone argument `z`, of the instant shifted by
  `z`'s offset. `z` must be a string literal: any other is refused
  (`unsupported`: at run time it could name any zone). Generation
  reads it as cel-go's `inTimeZone` does and writes the result into the
  call:
  - **with a `:`**, an offset: `h` is Go's `strconv.Atoi` of the text
    before the first `:` and `m` of the text after it (an optional
    sign, decimal digits, leading zeros allowed, no spaces, within
    int64); `h` must be in −23 … 23 and `m` in 0 … 59; the offset is
    `h × 60 − m` minutes when `z` starts with `-`, else `h × 60 + m`.
    So `'+05:30'` and `'5:30'` are +5h30, `'+5:3'` +5h03, `'-00:30'`
    −30 minutes, `'+05:+30'` +5h30. A literal that fails any step
    (`'+24:00'`, `'+23:60'`, `'+05:30:00'`,
    `'99999999999999999999:30'`) errs at each evaluation, after its
    receiver is evaluated (`bad_value`), as DomainForge's does;
  - **without one**, a zone name: `'UTC'` and `''` are UTC (Go's
    `time.LoadLocation`), and every other is refused by name, whatever
    this host's tz database holds: an IANA name (`'America/Chicago'`),
    `'Local'` (the host's zone), and text no database names (`'Z'`,
    `'+0530'`, `'EST'`, where DomainForge errs or not by its host).
  The duration getters (`getHours()`, `getMinutes()`, `getSeconds()`,
  `getMilliseconds()`): `getMilliseconds()` is `d / 10^6` truncated
  toward zero; the other three are Go's `Duration.Hours()`,
  `Minutes()` and `Seconds()` converted to an int, truncating toward
  zero: `float64(d / u) + float64(d % u) / float64(u)` in doubles, `u`
  an hour, a minute or a second in nanoseconds, so the rounding of that
  sum counts (`(duration('2000001h') - duration('1ns')).getHours()` is
  2000001, not 2000000).
- **Lists.** `sort` and `sortBy` of timestamps (by instant: two of
  one instant and different offsets are a tie, left where the shared
  copy of `sort.Slice` leaves them) or of durations; `in`, `==`,
  `distinct` and the `has*` functions by CEL's equality (the instant).
  No timestamp or duration is ever a map key.
- **Dates.** A `date` field holds a UTC midnight instant, in any
  offset (`2024-01-01T05:30:00+05:30` is one); a payload's or an
  effect's other value is refused ([Dates](project-behaviour.md#dates)).
  Read in any of the three payload shapes, it is written as its UTC day
  (`2024-01-01`) wherever a result holds it ([The wire form](#the-wire-form)),
  and so in the `PayloadValue` form that a change's comparison, its
  256-byte cut and the payload limits on the object after an event
  measure. Each runtime reads the declared type from the document's
  objects, as its payload conversion does.
  In an expression it is a timestamp like any other: `string(d)` is
  still `2024-01-01T00:00:00Z`.

#### Strings

Strings are sequences of Unicode code points: `<` and the other
orderings compare by code point (Go's byte order on UTF-8 is the same;
JavaScript's `<` on UTF-16 units is not), and `size`, `charAt`,
`indexOf`, `lastIndexOf`, `substring` and `reverse` count code points.
`contains`, `startsWith` and `endsWith` are Go's `strings.Contains`,
`HasPrefix` and `HasSuffix`. The strings extension is cel-go v0.33.2's
`ext/strings.go`, ported statement by statement over the string's code
points (`n` of them), errors included (kind `index`):
- `s.charAt(i)`: the code point at `i` as a string; `""` when `i == n`;
  errs when `i < 0` or `i > n`.
- `s.indexOf(t)` is `s.indexOf(t, 0)`. `s.indexOf(t, off)`: errs when
  `off < 0`; an empty `t` gives `off`, or `n` when `off > n`; else
  `off >= n` gives −1; else the first position `≥ off` where `t`'s code
  points occur, or −1.
- `s.lastIndexOf(t)`: an empty `t` gives `n`; else −1 when `s` has
  fewer bytes (UTF-8) than `t`; else `s.lastIndexOf(t, n − 1)`.
  `s.lastIndexOf(t, off)`: errs when `off < 0`; an empty `t` gives
  `off`, or `n` when `off > n`; else `off >= n` gives −1, even where `t`
  occurs (`'hello'.lastIndexOf('l', 9)` is −1); else the last position
  `≤ min(off, n − size(t))` where `t` occurs, or −1.
- `s.lowerAscii()`, `s.upperAscii()`: `A`–`Z` and `a`–`z` change case,
  no other code point (`'ÀB'.lowerAscii()` is `'Àb'`).
- `s.split(sep)` is Go's `strings.Split`, `s.split(sep, k)`
  `strings.SplitN`: `k == 0` gives `[]`, `k < 0` every part, `k > 0` at
  most `k` parts, the last one the rest unsplit; an empty `sep` splits
  into code points (`''.split('')` is `[]`); an empty `s` with a
  non-empty `sep` is `['']`.
- `s.substring(i)`: errs when `i < 0` or `i > n`. `s.substring(i, j)`:
  errs when `i > j` (first), then when `i` or `j` is outside `0..n`.
- `s.trim()` is Go's `strings.TrimSpace`: it removes, at both ends, the
  code points `unicode.IsSpace` reports, which are exactly U+0009 to
  U+000D, U+0020, U+0085, U+00A0, U+1680, U+2000 to U+200A, U+2028,
  U+2029, U+202F, U+205F and U+3000 (not U+200B nor U+FEFF).
- `s.reverse()`: the code points in reverse order.
- `strings.quote(s)`: `"`, then `s` with `\a`, `\b`, `\f`, `\n`, `\r`,
  `\t`, `\v`, `\\` and `"` written as those escapes and every other
  code point as it is (other control characters too), then `"`.
- A Go string that is not UTF-8, which only a Go caller can give, is
  read as cel-go reads it, since the Go runtime runs its statements:
  each invalid byte is U+FFFD where cel-go converts to code points
  (`charAt`, `indexOf`, `lastIndexOf`, `substring`, `reverse`,
  `lowerAscii`, `upperAscii`, `strings.quote`) and a byte where it does
  not (`split`, `trim`, the byte count in `lastIndexOf`).
- `replace`, `join` and `format` do not type-check in DomainForge
  ([CEL](project-behaviour.md#cel), Limits), so no bundle has them.

#### Regular expressions

`s.matches(p)` and `matches(s, p)` are Go's
`regexp.MatchString` (RE2 syntax with Go's Perl flags; true when `p`
matches anywhere in `s`: `"abc".matches("b")` is true; `^` and `$` are
the text's ends unless `(?m)`). DomainForge compiles the pattern at
each evaluation (`program` sets no `OptOptimize`, so no regex is
compiled ahead), so a pattern that is not RE2 is an error at run time,
not a type error: the evaluator gives `bad_value` there. Only a
literal pattern lowers; any other is refused. Generation compiles the
pattern as `regexp.Compile` does (`syntax.Parse` with `syntax.Perl`,
`Simplify`, `syntax.Compile`) and writes its program into the bundle
beside the text:
- Both runtimes run the program in the same Pike VM (`evalrt`'s
  `regex.go` and `regex.ts`), never their platform's regular
  expressions, so they agree by construction, and
  `TestEval_RegexVMIsRegexp` holds the VM to `regexp.MatchString` on
  patterns times texts (Unicode classes, case folding, anchors, empty
  matches, invalid UTF-8). The VM: a thread starts
  at the program's start at every position, the end of the text
  included (the match is unanchored: `"".matches("")` and
  `"a".matches("$")` are true), threads step together over each code
  point, and `true` is the first thread to reach `InstMatch`; never
  backtracking, so linear in the input times the program (and charged
  the threads it adds: [Limits and errors](#limits-and-errors)). `InstFail`
  ends its thread (instruction 0 always is one), `InstAlt` and
  `InstAltMatch` fork,
  `InstCapture` and `InstNop` pass on, `InstEmptyWidth` holds by Go's
  `EmptyOpContext` with −1 before the first and after the last code
  point (start and end of text and of line, and the ASCII
  word boundary of `\b` and `\B`), the rune instructions match as
  `syntax.Inst.MatchRunePos` does (an `InstRune` with no ranges, an
  empty class such as `[^\x00-\x{10FFFF}]` or `a[^\s\S]`, is valid
  RE2 and never matches), with case folding written out at
  generation: a folding single-rune instruction is written as the
  sorted ranges of its rune's `unicode.SimpleFold` orbit (`(?i)k`
  matches U+212A KELVIN SIGN), so no fold table ships. Each invalid
  UTF-8 byte of a Go string reads as U+FFFD, as `regexp` reads it (a
  JavaScript string has none: its lone surrogates were U+FFFD on the
  way in).
- A program of more than 4096 instructions, or of more than 16384
  rune-range pairs in all (`\pL` is one instruction of hundreds of
  ranges), is refused. Load checks a program (each instruction's op
  known, its `out` and `arg` within the program, rune ranges in order
  and within Unicode, none at all allowed, its start an instruction, both counts within their
  caps). A literal pattern that is not RE2 is written with its
  error and no program, and errs at each evaluation, after its
  arguments, as DomainForge's does.
- Unicode classes (`\pL`, `(?i)`) are the generating DomainForge's
  Unicode version in both runtimes (written into the program), whatever
  Go or JavaScript runs them: DomainForge's own build is the oracle.

#### The math extension

The math extension (`ext/math.go`):
- `math.least(…)` and `math.greatest(…)` are macros that become calls
  of `math.@min` and `math.@max`: one argument (a number, or a list) as
  it is, two as the pair, three or more as a list literal of them. A
  pair compares by CEL's `Compare`, across types as [Mixed
  numbers](#expressions) say (an int beside a double converts to the
  nearest double, after the range checks) and keeps the first on a tie (`math.least(1, 1.0)` is the
  int 1, `math.least(1.0, 1)` the double 1.0); a NaN in a pair errs
  (`no_overload`, "NaN values cannot be ordered"); a pair of two types
  is `dyn`. A list folds its pairs from its first element: an empty
  list errs (`range`), one element is itself (a NaN too), a NaN
  anywhere in a longer list errs. A single number is itself.
- `math.ceil`, `math.floor`, `math.trunc`: Go's `math` (−0.0 kept,
  `math.ceil(-0.5)` is −0.0). `math.round`: Go's `math.Round`, half away
  from zero (−2.5 is −3.0, 0.49999999999999994 is 0.0; JavaScript's
  `Math.round` is neither).
- `math.abs`: of an int, errs for −2^63 (`overflow`); of a uint, itself;
  of a double, without its sign. `math.sign`: an int's and a uint's
  −1, 0 or 1 of their type; a double's −1.0 or 1.0, NaN for NaN and
  +0.0 for −0.0 and +0.0.
- `math.sqrt` of an int, a uint or a double: the double square root
  (NaN below zero). `math.isInf`, `math.isNaN`, `math.isFinite` of a
  double.
- `math.bitAnd`, `math.bitOr`, `math.bitXor`, `math.bitNot` of ints (two's
  complement) or uints. `math.bitShiftLeft(x, k)` and
  `math.bitShiftRight(x, k)`, `x` an int or a uint, `k` an int: `k < 0`
  errs (`range`); `k ≥ 64` gives 0; a left shift drops the bits past 64
  and never errs (`math.bitShiftLeft(1, 63)` is −2^63); an int's right
  shift is logical (`math.bitShiftRight(-1, 1)` is 2^63 − 1).

#### The lists extension

The lists extension (`ext/lists.go`; `lists.range` does not
type-check in DomainForge):
- `l.slice(i, j)`: errs (`index`) when `i < 0` or `j < 0`, then when
  `i > j`, then when `j > size(l)`.
- `l.reverse()`. `l.distinct()`: each element not equal (CEL's
  equality) to one already kept, in order (`[1.0, 1].distinct()` is
  `[1.0]`; NaN equals nothing, so every NaN stays; −0.0 and 0.0 are
  equal).
- `l.flatten()` is `l.flatten(1)`. `l.flatten(k)`: `k < 0` errs
  (`range`); `k == 0` keeps the list as it is; `k > 0` replaces each
  element that is a list at run time by its elements, flattened `k − 1`
  levels further, and keeps every other element.
- `a.hasAll(b)`: every element of `b` is in `a` (`in`'s CEL equality);
  `a.hasAny(b)`: some element of `a` is in `b`; `a.hasOnly(b)`: every
  element of `a` is in `b`; `a.hasExactly(b)`: `a.hasAll(b)` and
  `b.hasAll(a)`, sizes not compared (`[1].hasExactly([1, 1])` is true).
- `l.sort()` of ints, uints, doubles, bools or strings (`false <
  true`), timestamps or durations ([Timestamps and
  durations](#expressions); bytes are refused), and
  `l.sortBy(x, k)` (its expansion above: `@sortByAssociatedKeys`, the
  target sorted by the list of its keys), order by Go's `sort.Slice`
  with "less" being `Compare(a, b) == −1`. That sort is not stable:
  elements whose keys tie come out in the order its algorithm (pdqsort)
  leaves them, which for more than 12 elements is not their input
  order (`[0, 1, …, 19].sortBy(x, x % 2)` is `[10, 18, 2, 16, 4, 0, …]`),
  and a NaN key, neither less nor greater than anything, leaves the list
  unsorted around it (`[1.0, NaN, 0.5].sort()` is unchanged). Both
  runtimes carry a copy of the algorithm (`sort.Slice`'s
  `pdqsort_func` of Go 1.27, its insertion sort, heap sort fallback,
  pattern breaking and pivot choice), never their platform's sort, so
  they give the same order and the same comparisons; a test holds the
  copy to `sort.Slice`, comparing the output and the sequence of
  comparisons (the budget charges each), with cel-go's comparator
  exactly (a type mismatch records the error, answers false and the
  sort goes on), on sorted, reversed, sawtooth, all-equal and NaN-heavy
  lists of 0 to 2000 elements, so the insertion sort, the ninther
  pivot, `partialInsertionSort` and the heap sort fallback all run. A first key that is not comparable at run time (a null) errs
  before anything is compared, and keys of two types (a null among
  ints) err once the sort ends (`no_overload`, as cel-go's do: every
  key meets another in some comparison); an empty list is itself.

#### Overloads over lists, by their first element

Where a call's
overload is chosen at run time (several candidates under `dyn`, or a
guarded overload checking its argument), a value matches a `list(T)`
parameter when it is a list whose **first** element is a `T` (cel-go's
`IsAssignableRuntimeType`), or an empty list; the other elements are
not looked at, and a `map(K, V)` parameter likewise by its first key
and value. The candidates are tried in the checker's order, the first
that matches is called: `dyn([1, 2.5]).sum()` is `list_int_sum`, which
then errs adding 2.5 (a decimal there: `no_overload`), `dyn([2.5,
1]).sum()` is `list_decimal_sum` and gives 3.5,
`dyn([]).sum()` is the int 0, and a `list(int)` field holding `[null,
1]` matches no `sum` (`no_overload`) while `[1, null]` matches and errs
at the null. `math.@min` and `math.@max` of a list are chosen so too, and then compare
across types as pairs do (`math.least(dyn([n, 1]))`, `n` a `number`
field holding 0.5, is 0.5; `math.least(dyn([2.5, 1]))` errs, 2.5 being
a decimal).
`sort` and `@sortByAssociatedKeys` are one implementation for every
overload (cel-go's singleton binding), which takes any list and checks
the keys itself (above).

#### Lists

Lists: an index out of range, or negative, errs; `+` concatenates.
**Mappings**: a missing key errs; `in` tests keys. The order a mapping
iterates in is not defined in cel-go: an expression whose result could
depend on it (`map` or `filter` over a mapping, the only ways CEL here
has to build a list from its keys) is refused by the evaluator
(`unsupported`), never given a second order ([Ranges that are
mappings](#expressions), above).

#### `<list>.sum()`

`<list>.sum()` of ints or doubles starts from `0` (or `0.0`) and
adds each element in order with the type's `+`: an int sum errs on
overflow, an empty list is `0` or `0.0` by its element type,
`[-0.0].sum()` is +0.0 (`0.0 + -0.0`), and a null element errs
(`no_overload`). The decimal sum (`list_decimal_sum`) is in
[Decimals](#expressions).

#### Rule results

A rule's expression is `pass` when it gives `true`,
`fail` when `false`, and `error` when it errs or gives anything else.
Through `rule test` and `testRule` that is all: a rule that reads an
absent field errs (unless its own `has()` or a short circuit keeps it
from reading it). Through the simulator and `checkObject` a rule's
result is `evalRule`'s ([project-behaviour.md, A rule on an
object](project-behaviour.md#a-rule-on-an-object-evalrule) is the
definition): the rule is **evaluated**, and is `unchecked` only when the
error its evaluation ended in is an **absent-field error**, with
`missing` that one field. Both runtimes decide it so, in this order:

1. no expression: `prose`; does not type-check: `error` (kind
   `type_error`);
2. `checkObject` only: it reads (`reads`) a top-level field dropped for
   a `type` or `scale` issue: `unchecked`, `missing` those fields
   (sorted), not evaluated;
3. refused at generation (`{src, unsupported}`): `unsupported`;
4. evaluated: `true` is `pass`, `false` `fail`; an error of kind
   `unsupported` is `unsupported`, `too_costly` is `error`; an
   absent-field error is `unchecked` with `missing: [f]`; any other
   error is `error`; a non-bool is `error` (`no_overload`).

**An absent-field error** is created at exactly two places, and is
recorded on the error value itself (an unexported field in Go, a
property of `EvalErr` in TypeScript; not on the wire), so it survives
being passed up unchanged: a variable read (`nVar`) that is not a
comprehension's local and has no binding (a top-level field the state
leaves out: "no such attribute"); and a field selection (`nSel`) that is
**not** a presence test, whose operand is the variable `self` (not a
local) and whose bound object has no such key ("no such key"). A presence
test (`has(self.f)`, `nSel` with `test`) on an absent `f` is `false` and
creates no error; the selection `self.f` that is the operand of
`has(self.f.g)` is not a presence test, so with `f` absent it creates
the absent-field error on `f`. The error kind alone does
not decide: `absent` is also a select on a null, and `no_such_key` also
a missing key of an embedded object or a map, both still `error`. An
absent-field error reaches the result only as cel-go's would:
`&&`/`||` give it only when no term settles them and no term is
`unsupported` or `too_costly` (those win, as in `logic`), and otherwise
the error is the one cel-go's evaluation gives ([Errors are
values](#errors-are-values), [Comprehensions](#comprehensions)): the
first in `&&`, `||` and a call's arguments, but in `filter`,
`exists_one` and the three-argument `map` (whose step is `p ? … :
@result`) a later element's error replaces the accumulator, so the last
wins. So `x > 0 && y > 0` with both absent is
`unchecked`, `missing: ["x"]`; `x > 0 && f()` with `f` an overload the
runtime lacks is `unsupported` (what it would give is not known), where
DomainForge may say `unchecked`: a refusal, allowed as any other. In
DomainForge the same is decided from cel-go's error, by its node: the
error's expression ID maps (from the checked AST) to an identifier or a
chain of selections and indexes (cel-go fuses one into an attribute
labelled at its outermost node, with the same message whether its root
or a deeper key is missing) whose root is a declared field's variable
(not shadowed by an enclosing comprehension's variable), or `self` with
its first selection a declared field, and that field is absent from the
bound variables, and cel-go's message names that field as missing ("no
such attribute(s): f", or "no such key: f" for `self.f`; a fused
conditional `c ? a : b`, labelled at the `?:` whichever part erred,
holds its condition's roots and the roots of the branch the condition
took, read from a state-tracking run of the same program made only for
such an error): the root
decides, so `xs[0]` with `xs` absent is an absent-field error and with
`xs: []` an index error. The runtimes reach
the same by where the error is created: an index or a deeper selection
on a present value is never one; `internal/expr` returns it through the
`model.Expressions` seam as a typed error naming the field (as the cost
limit is `model.ErrEvalLimit`), and `evalRule` reads it with
`errors.As`. `has(self.f)` on an absent `f` is `false`; `has(self.f.g)`
with `f` absent is an absent-field error on `f`.

What a rule reads is `Fields()` (`internal/expr`'s `analyse`),
syntactic: every identifier that names a declared field and every
`self.f`, `has(self.f)` included; an identifier is counted by name even
when it is a comprehension's variable (`qs.all(q, q > 0)` reads `q` and
`qs` when the object declares both); `self` as a whole (`self == self`)
reads nothing. It decides only which rules a step evaluates again and
step 2's dropped fields, never `unchecked` on its own.

### Effects outside DomainForge

An effect ([Effects](project-behaviour.md#effects)) is evaluated, when its transition fires,
on the variables bound as for its guard, on the object **before** the
event. Its value then goes through `Effect.Eval`'s tail, in this order:

1. **To plain values.** A string, int, double, decimal, bool, timestamp,
   duration, list or mapping is kept; a `uint` becomes an int, and one past
   int64 errs; a null is null; a mapping key that is not a string errs; a
   value nested more than 64 levels deep errs; any other value (a type, a
   bytes value) errs ("cannot be stored in a field"). A double that is NaN
   or ±Inf, as the whole value or anywhere inside a list or mapping, errs
   too (`bad_value`): a payload cannot carry one (`.nan` is "not a finite
   number"), so neither can an object, and what a simulation returns is
   always JSON.
2. **To the field's type**, as a payload value converts (the table in
   [Payload values](#payload-values)): an int into a `number` field is a
   double, a decimal into a `number` its nearest double, a double into a
   `decimal` its shortest text (past the field's `scale` it errs), a
   `date` that is not a UTC midnight errs, a string under `dyn` into a
   `datetime` field is parsed as a payload's would be, an embedded object's
   mapping converts field by field (undeclared keys kept).
3. **Null** as the whole value errs ("it gave null; an effect sets a
   value"); a null inside a list or mapping is kept.
4. **The object after the event**: every fired transition's values are set
   at once, then each moved machine's status field (`StateValue`: the
   enum value naming the state, else its name), and the result (in its
   `PayloadValue` form: a `date` field's value its UTC day
   (`time.DateOnly`), any other timestamp UTC RFC 3339 with nanoseconds as
   needed, `time.RFC3339Nano`; durations Go's `Duration.String`,
   `1h30m0s`; decimals their text) is checked against the payload limits;
   over them, the event is blocked.

An effect that errs at any step blocks the event, as [Effects in a
simulation](project-behaviour.md#effects-in-a-simulation) says. A field counts as changed when
its value's JSON text (of its `PayloadValue` form, as Go's
`encoding/json` writes it) differs: an int `1` set to a double `1.0` is no
change. The rest of a step is the next section's.

### Machines outside DomainForge

`step` and `simulate` are `machine simulate`: `model.Simulate`
([Analysis and simulation](project-behaviour.md#analysis-and-simulation), [Every machine of
the object takes the event](project-behaviour.md#every-machine-of-the-object-takes-the-event),
[Effects in a simulation](project-behaviour.md#effects-in-a-simulation), [Rules in a
simulation](project-behaviour.md#rules-in-a-simulation)) after the op's payload checks,
without a flow, written out here.

```
step(object, state, event, payload, {machine?, states?})
simulate({object, machine?, from?, states?, state, events: [{name, payload}]})
```

#### Machine inputs

`object` is the object's qualified name; `state` its payload
(the instance; `{}` when left out or null, as `machine simulate --object
null` reads it, unlike `checkObject`; any other non-mapping is
`bad_value`); `machine` the machine the result follows, by its name in
the object (default the object's first machine; an unknown machine is
`bad_value`, and an object with no machine is `unsupported`: there is
nothing to step); `event` and each `events[i].name` an event's name,
exact (not trimmed, as `machine simulate --event` trims it; an empty
name is `bad_value`); `payload` its payload (`{}` when left out or null;
any other non-mapping is `bad_value`). `from: ""` is `from` left out.

- **Each machine's state** before the first event: for the machine
  followed, `from` (simulate) or else `states[machine]`; for another,
  `states[name]`; else, when the machine has a status field and `state`
  sets it, the state that value names; else its initial state. A state
  given by name must be one of the machine's, exactly (`StateNamed`), else
  `bad_value`, as `model.Simulate` refuses one. A status value names the
  state whose `StateValue` it is, exactly (the enum value `placed` names
  `Placed` when the enum has it; with no enum value for a state, its
  name). (`machine simulate` never reads the status field: it starts in
  `--from` or the initial state. The evaluator's call with a status value
  is `model.Simulate` with that state as `From` or in `Starts`.) Then
  every status field is set to its machine's state as `StateValue` writes
  it (the enum value that names it, else the state's name: a string,
  whatever the field's type), replacing the value given.
- **The evaluator's own refusals** (each `bad_value`), where
  `model.Simulate` has nothing to refuse, since it ignores an unknown
  `Starts` key and never reads a status value: a name in `states` that
  is no machine of the object; a status value that is not a string; one
  that is the `StateValue` of no state, or of several (two states one
  value, `machine.state_mismatch`: tell them apart with `states`); a NaN
  or an infinity anywhere in `state` or an event's payload, under any key
  (declared or not) and at any depth (no JSON holds one, so no state or
  payload DomainForge reads does, and a result holding one could not be
  written as JSON; `checkObject` and `testRule`, whose results hold no
  payload value, take one as `model.Check.Bind` does).
- **Two machines bound to one status field** (`machine.shared_field`, a
  warning) are refused: `step` and `simulate` on such an object fail
  `unsupported`, since the value DomainForge writes when both move
  depends on map order.
- **Checks before anything runs**, each failing the whole call, in this
  order, the first that fails deciding the error (both runtimes; DomainForge's
  order differs, and error kinds are compared between the two runtimes
  only):
  1. (TypeScript only, what a JSON caller cannot give) an input that is
     not an object, or `events` that is neither a list nor left out or
     null (`bad_value`);
  2. an unknown object (a plain error, not an evaluation error);
  3. an object with no machine, then two machines bound to one status
     field (`unsupported`);
  4. more than 1000 events (`too_large`);
  5. the state read: over the payload limits (`too_large`), a value no
     payload holds (`bad_value`), not a mapping (`bad_value`), then a NaN
     or an infinity in it (`bad_value`);
  6. each event in order: an empty name (`bad_value`), then its payload
     read as the state is in 5 (so event 1's empty name is refused before
     event 2's payload over the limits, and event 1's payload over them
     before event 2's empty name);
  7. the machine followed (`bad_value`), the names in `states`, then each
     machine's state in declaration order, as above (`bad_value`);
  8. each event's payload converted to the fields of the object its name
     resolves to, in order (`bad_value`, `scale`; a name that resolves to
     nothing, or to an imported object, converts nothing);
  9. the state converted to the object's fields (`bad_value`, `scale`).

  Keys a payload does not declare are kept (DomainForge warns of them;
  the evaluator does not).

#### Event names

A name resolves as the object resolves it
(`Resolution.Object`): a name the object writes (a transition's event, a
field's type, its aggregate) to what it refers to (through `meta.refs`,
so after a rename too); else `Import:Context.Name` in a loaded import,
`Context.Name`, or a bare name in the object's context; else to
nothing. A transition is **on** the event when its event as written is
the name, or resolves to the object the name resolves to. The bundle
lists each object's written names with what they resolve to, and the
name of every object a name can resolve to (imported ones as
`Import:Context.Name`). (Transitions never resolve to an imported
object, [project-federation.md](project-federation.md); a name that does
converts nothing and no transition is on it, unless one writes it.)

A bundle is never written for a model with errors ([generation.md,
Errors block writing](generation.md#errors-block-writing): a dry run
generates, and writes nothing), so effect conflicts, unknown states and
events, guards or effects that do not type-check, and a machine without
a field, with no initial state or with several
(`behaviour_validate.go`'s errors) do not occur in one. What warnings
allow (`machine.not_an_event`, `machine.state_mismatch`,
`machine.overlapping_guards`, `machine.field_type`) is covered above, and
`machine.shared_field` is refused.

#### One event

One event (a `step`, and each event of `simulate` in turn, on the
object and states the one before left):

1. **Each machine's part**, on the object before the event: the machine
   followed first, then each other machine with a transition on the
   event from any state, in declaration order (the rest take no part).
   Its **candidates** are its transitions from its current state on the
   event, in declaration order. Each one's guard is evaluated (no guard:
   `pass`) to `pass`, `fail` or `error` (it errs, gives a non-bool, does
   not type-check, or is `unsupported`). The first that passes
   **fires**, and then its effects (only the first's) are evaluated: one
   that errs makes that candidate `error`. Candidates after the one that
   fires are still evaluated, guards only, and listed (an error there
   stops nothing). A candidate that is `error` before any fired stops the
   machine: it is the last listed. The machine's outcome is `fired`; else
   `blocked` when a candidate erred; else `unknown` when the name
   resolves to nothing and the machine has no transition on it; else
   `rejected` when it had no candidate; else `blocked` (no guard passed).
2. **Together or not at all.** The event is **taken** when some machine
   fired and every machine with a transition on it fired. When some fired
   and one did not, none moves: each that fired becomes `blocked`, naming
   the first that did not. (So the machine followed may be `rejected`, as
   it has no transition on the event, while others take it.)
3. **Applied at once.** When taken, the object after the event is the
   one before with every fired machine's effect values set ([Effects
   outside DomainForge](#effects-outside-domainforge)), then each moved
   machine's status field. That object, in its `PayloadValue` form, is
   checked against the payload limits: over them, the event is not
   taken, every machine that fired becomes `blocked` (reason
   `too_large`) and nothing changes. Else the object and states are the
   new ones.
4. **Changes**, of a taken event: the fields the fired effects set, in
   the object's field order. Each field's value before (null when
   absent) and after compare in their `PayloadValue` form: two mappings
   key by key (both sides' keys, sorted by byte order, at the path
   `field.key`, recursively); anything else (a list, a scalar, a mapping
   beside a non-mapping) as one value, changed when its JSON text differs.
   That text is Go's `encoding/json` of the `PayloadValue` form, not of
   the wire form: an int is a JSON number of any size, a decimal, a
   timestamp and a duration their strings. Exactly: mapping keys sorted
   by byte order; in strings `"` and `\` escaped as `\"` and `\\`,
   `\n`, `\r`, `\t`, `\b` and `\f` as themselves, any other control
   character below U+0020 and `<`, `>`, `&`, U+2028 and U+2029 as `\u`
   and four lowercase hex digits (`<`, `>`, `&`,
   ` `, ` `, `\u0001`), invalid UTF-8 as `�`, everything
   else as itself; a double in the shortest digits that read back, as
   `strconv.FormatFloat` format `'f'` when 1e-6 ≤ |x| < 1e21 (or x is
   0), else format `'e'` with the exponent's leading zero dropped (Go's
   `1e-07` is written `1e-7`; `1e+21`, `1.5e-10`), and −0 as `-0` (where
   JavaScript writes `0`); `true`, `false`, `null`. A change is
   `{path, before, after}` with full values. When a side's JSON text is
   over 256 bytes DomainForge shows it cut, and marks the change
   `truncated`: the text's first 256 bytes, less the whole multi-byte
   UTF-8 sequence the 256th byte belongs to (complete or not), then
   `… (truncated: N bytes)`, N the whole text's length. The evaluator
   gives that text too (`clipped.before`, `clipped.after`) beside the
   full values.
5. **Rules**, after a taken event: a rule with an expression is
   evaluated again when a field it reads (`reads`) is one of the object's
   keys whose JSON text changed (status fields and undeclared keys
   included), or when it reaches below its fields and reads none by name
   (`deep` with no `reads`: `[self][0].q > 0`, as `self['q']` does not
   type-check on a typed `self`), or when it does not
   type-check. Its result is `evalRule`'s ([Expressions](#expressions),
   *Rule results*: `pass`, `fail`, `error`, `unsupported` or
   `unchecked`). The step's `rules` are the rules evaluated again whose
   result differs from their last one, `unchecked` included (with
   `missing`: a rule that passed can come to need a field a step's new
   status makes it read), with `was`: that last result, `unchecked` when
   its last evaluation was unchecked (the start included), as `machine
   simulate` gives it. In the object's rule order.

#### Machine results

A step is `{event, outcome, taken, machines, changes,
rules}`: `outcome` is the followed machine's; each of `machines` is
`{machine, from, to, outcome, fired?, candidates, reason}` (`to` is
`from` unless the event was taken and the machine fired), a candidate
`{transition (From:Event:To), to, result, error?}`, and `reason` a
stable code where DomainForge writes a note: `fired`, `no_transition`
(rejected), `unknown_event` (unknown), `no_guard_passed`, `guard_error`,
`effect_error`, `unsupported` (the error that stopped it is
`unsupported`), `machine_refused` (another machine did not take the
event; `refused_by` names it) or `too_large`. `step` adds `state` (the
object after the event, or as it was), `states` (every machine's state)
and `unchecked`. `simulate` is `{machine, start, final, terminal,
completed, start_rules, unchecked, steps, state, states}`, as
`model.SimOutput`: `start_rules` the rules that `fail`, `error` or are
`unsupported` on the starting object (status fields set), in rule order;
`completed` when every step's `outcome` (the followed machine's) is
`fired`: true with no events, false when the followed machine is
`rejected` though others take the event; `terminal` when the final state
is; `unchecked` each rule whose last evaluation was `unchecked`, with its
`missing`. `state` is the object at the end in
`PayloadValue` form, written in the wire form ([Limits and
errors](#limits-and-errors)), so it can be given back as a state. Neither
call changes its inputs.

#### Budget

Each guard, effect and rule is one evaluation of at most
1,000,000 steps ([Limits and errors](#limits-and-errors)). A call also
has a budget across its evaluations, in place of DomainForge's ten
seconds: once the steps of the evaluations it has run pass 10,000,000
(checked after each evaluation), the whole call fails `too_costly`, as
`machine simulate` fails past its time limit. As one evaluation takes at
most 1,000,000 steps, a call runs fewer than 11,000,000 in all. Neither
is an authoritative answer. Every rule `evalRule` evaluates spends its
steps, an `unchecked` one included (only `checkObject`'s dropped-field
rules, never evaluated, spend none), so the call budget and the step
vectors count them.

#### What the machine tests compare

What the tests compare with DomainForge: each machine's outcome,
from, to, fired and candidates (transition, to, result), the machines
other than the one followed through a simulation that follows each;
changes (path, before and after as DomainForge shows them, the clipped
text where there is one, and `truncated`); rules (`id`, `result`, `was`,
`missing`, whether there is an error); `start_rules`, `unchecked` (with
`missing`), the final object,
start, final, terminal and completed; and which inputs fail the whole
call (the evaluator's own refusals above aside: the tests give
`model.Simulate` the states as `From` and `Starts` directly). Not
compared: notes and error messages (the evaluator's are reason
codes and its own words), `others` (DomainForge's summary of the other
machines' parts), `changes_cut` and the 64 KiB cut of a run's changes
(the evaluator never cuts; the tests stay below it), and anything past a
`too_costly` or DomainForge's time limit.

### Flows outside DomainForge

`runFlow` is `flow simulate`: `model.RunFlow` ([What a flow
means](project-behaviour.md#what-a-flow-means), [Running a flow](project-behaviour.md#running-a-flow), [Locks:
`holds:` and `releases:`](project-behaviour.md#locks-holds-and-releases)) after the op's
input checks, each instance's event taken by the machinery of [Machines
outside DomainForge](#machines-outside-domainforge), written out here.

```
runFlow({flow, objects?, payloads?, failures?, failurePayloads?, interrupt?: {when, at, payload?}, held?})
```

#### Flow inputs

Every name is exact (the typed names make that easy): the
CLI's trimming, its step numbers and its object spellings stay in the
CLI. A failure path and an interruption may also be picked by number,
since two may share one `when` (a warning for failure paths, nothing
for interruptions).

- `flow` is the flow's qualified name (`Ordering.PlaceOrder`); one the
  bundle lacks is a plain error, as an unknown object is to `step`.
- `objects` maps an instance's name to its starting object: a declared
  instance's name, or for an implicit instance its object's qualified
  name (`Ordering.Order`, the name the run reports it by; how a step
  spells the aggregate is not accepted). `payloads` maps a step's command
  to its event's payload; `failures` a step's command to the failure
  path it takes when blocked (default its first): a string is its
  `when`, matched exactly, an integer (a JSON number, never a numeric
  string) its position, 1 the first; `failurePayloads` a step's command
  to the payload of that failure path's event. `interrupt` is the
  interruption `when` names (a string or a number, as for a failure
  path), in place of the step whose command `at` names (the first step's: before
  any step), with its event's `payload`. `held` lists held instances
  whose lock another run holds throughout (`--held`).
- A payload or object that is null or left out is `{}`; any other
  non-mapping, and one that holds a NaN or an infinity, is `bad_value`
  (as for `step`). In TypeScript an input that is no object, an
  `objects`, `payloads`, `failures`, `failurePayloads` or `interrupt` that
  is no mapping, or a `held` that is no list of strings, is `bad_value`
  first (Go's input is a struct). A key present, null included, is a
  payload given (in Go a nil value under a key, or `Null{}` for the
  interruption's `payload`, which `FlowInterrupt`'s JSON decoding sets
  for a `"payload": null`; it reads `when` and `payload` as `UseNumber`
  does, since a decoder's setting does not reach it). Go's `FlowInput`
  takes the same JSON keys (`failurePayloads`, not snake case), and a
  number given as any Go integer, a whole `float64` (JSON decoded
  without `UseNumber`), a `json.Number` or a `JSONNumber` picks a failure
  path or an interruption as a TypeScript `number`, `bigint` or
  `JsonNumber` does. Each is `bad_value` (the whole call): a key of `objects` that
  names no instance of the run; a key of `payloads`, `failures` or
  `failurePayloads` that names no step; a payload given for a step with
  no event; a `when` string that names none of the step's failure paths,
  or several (the message says to give its number), or a number that is
  not a whole number from 1 to their count, or any other value; a failure
  payload given for a step whose failure path (the one `failures` picks,
  else its first) has no event, or that has none; an interruption's
  `when` that names none of the flow's, or several, by the same rules;
  an `interrupt` without `at`, or whose `at` names no step; a `payload`
  given (null included) for an interruption with no event; a
  `held` name that is no declared instance, or one without a lock (no
  step holds it, or it is not `shared`), or a name given twice.
- **Checks before anything runs**, each failing the whole call, in this
  order (the evaluator's own; DomainForge checks the payloads in the op
  and some limits only when the run reaches them, but a payload that
  does not fit fails the call in both):
  1. a flow of more than 1000 steps or 1000 declared instances, or more
     than 1000 entries in any of `objects`, `payloads`, `failures`,
     `failurePayloads` and `held` (`too_large`);
  2. a flow the bundle marks unsupported (below), or with an instance
     whose object's machines share a status field (`unsupported`, as for
     `step`: `machine.shared_field` is a warning, so a bundle can hold
     one);
  3. the names above (`bad_value`);
  4. each input read as `step` reads a payload (`too_large` over the
     payload limits, `bad_value` for a non-mapping or a value no payload
     holds), in flow order, never a mapping's key order: the steps'
     payloads by step, the failure payloads by step, the interruption's
     payload, the objects by instance in run order; then each
     instance's starting object (its `with:` values under the object
     given) over the payload limits (`too_large`), in run order;
  5. in the same order, each payload converted to the fields of the
     event the flow names for it (the step's, the failure path's, the
     interruption's, resolved in the flow; an event that resolves to
     nothing converts nothing), then each instance's starting object to
     its object's fields (`bad_value`, `scale`).

#### Instances

The declared ones in order, then one implicit instance
per object a step names as `aggregate`, in the order of the first step
that names each (`model.FlowRunInstances`; the bundle lists them with
each step's targets, a failure path's and an interruption's worked out
at generation, so a runtime never resolves a flow's names). Each starts:

- each machine in the state the instance's `start` names for it, else
  its initial state; a machine with no initial state takes no part in
  the run (it is never listed, and never moves);
- with its object: the `with:` values, the object given over them key
  by key at the top level (a key given as null replaces the `with:`
  value with null; it is not left out), converted to the object's
  fields; then each status field set to its machine's state as
  `StateValue` writes it. A status value given is converted like any
  field (`bad_value` when it is not a string), never checked against the
  states, then replaced: an instance starts where the flow starts it
  (unlike `step`);
- with its rules evaluated on that object: `start_rules`, as
  `simulate`'s.

A bundle holds no model with errors, so a flow in one names no
imported object (`import.not_importable`), no instance whose object does
not resolve (`flow.unknown_object`) or that it does not declare, no
`start` that names no state (`flow.unknown_state`) and no two steps with
one command (`model.duplicate_name`). Generation still never writes a
flow it could not run exactly: one with any of these (a model with errors
written by a test) is marked unsupported with the reason, and `runFlow`
on it fails `unsupported`. So every instance's object, and every event a
flow names, is a local object of the bundle or nothing; the loader
refuses any other.

#### Steps

Steps, in order, each on the objects and states the one before
left. Before step *i*, the interruption whose `at` names it happens
instead (below). Otherwise:

1. **The lock test.** When a held instance the step names (as a target,
   in `holds` or in `releases`, in that order) is in `held`, the step is
   `blocked`, reason `locked`, `locked` naming the first such instance;
   nothing is delivered (its `instance` is still its first target's).
2. **What it drives.** A step with no target `completed`s (reason
   `no_target`). Each target **drives nothing** when its object has no
   machine (`no_machine`), the step has no event (`no_event`) or the
   step's event resolves to nothing (`unknown_event`). A step whose one
   target, or every one of whose targets, drives nothing `completed`s
   with that reason (the first target's).
3. **One target.** The step's event, spelt as the instance's object
   names it (`Ordering.PaymentReceived` to `Payments.Payment`: the bare
   name in the object's own context, else `Context.Name`), resolves from
   that object exactly as [Event names](#machines-outside-domainforge)
   says (a name the object writes first): a transition is on it when its
   event's text is that name or resolves to the same object. DomainForge
   binds the payload to each transition's own event type; on a
   transition that is on the event, that type is the object the name
   resolves to, so the evaluator binds the payload to that object's
   fields once (a value that does not convert there, though it converted
   to the flow's event, makes each guard and effect evaluated on it err
   with that error, as DomainForge's binding does). It goes to the
   instance's machines with a transition on it (from any state), in
   model order: there is no followed machine, so a machine with no
   transition on it takes no part. Each machine's part, together or not
   at all, applied at once, the payload limits after the effects, the
   changes and the rules are steps 1 to 5 of [Machines outside
   DomainForge](#machines-outside-domainforge). Taken: `fired` (reason
   `fired`). Not taken: `blocked`, reason `no_listener` when no machine
   of the instance has a transition on the event, else the reason of the
   first machine listed that did not fire (`no_transition`,
   `no_guard_passed`, `guard_error`, `effect_error`, `unsupported`,
   `machine_refused`, `too_large`).
4. **Several targets** (`instances:`): one payload, each instance's part
   worked out by 3 on the objects before the step, applying nothing; a
   target that drives nothing is left out. When every one driven takes
   it (within its payload limits), all are applied: `fired`. Otherwise
   none moves: `blocked`, reason `instance_refused`, `refused_by` naming
   the first instance that did not take it; each other driven instance
   whose machines would have fired has them `blocked` with reason
   `instance_refused` and `refused_by` that instance. The step's
   `instances` lists each target's part `{instance, event?, reason, note,
   machines, changes, rules}` in the step's order (`event` spelt for that
   instance, absent for a part that drives nothing; `reason` is 2's or
   3's for the instance, or `instance_refused` for one that would have
   taken it). A later driven instance that did not take the event keeps
   its own reason and note here, where DomainForge's note for it is the
   refusal's. The step's own `instance`, `machines`, `changes` and `rules` are
   the first target's. A step with one target has no `instances`.
5. **Locks.** After a step that is not blocked (`fired` or `completed`),
   its `holds` take each held instance the run does not hold yet (in
   that order), then its `releases` let go; `holding` lists what the run
   holds after it, when it holds any. A blocked step takes and lets go
   of nothing and has no `holding`.
6. **Blocked.** The step takes its failure path and the run ends
   `failed`, or with none it ends `stuck`, at that step. A failure path
   with an event delivers it as **compensation** to each of its targets
   in order (the instances it names, else the step's targets), with the
   failure payload (`{}` when none is given), each delivery `{instance,
   event (spelt for that instance, as in 3), reason, note, machines, changes, rules, skipped?}`: an instance
   in `held` is skipped (reason `locked`, `skipped: "locked"`, no
   machines); otherwise each machine of the instance with a transition
   on the event takes it **on its own** (one that cannot stays where it
   is; a machine's part as in 3, no "together"), and those that fire
   apply at once, within the payload limits (past them none moves: each
   that fired is `blocked`, reason `too_large`, the delivery's reason
   `too_large`). The delivery's reason is `taken` (some machine moved),
   `no_listener` or `not_taken` (none could take it). An instance
   whose object has no machine is listed too (`no_listener`), as
   DomainForge lists it. An event that resolves to nothing delivers
   nothing.

#### The interruption

The interruption in place of step *i* (before anything of that
step, the lock test included): with no event it delivers nothing;
otherwise its event goes as compensation (6) to its targets (the
instances it names, else every instance of the run, in run order), with
its payload, but a delivery is listed only when some machine of the
instance (with a state) has a transition on the event, a skipped one
included. For a skipped instance that is all the evaluator tests: no
guard is evaluated and no budget spent (DomainForge works out the
instance's whole part, then discards it). The run ends `interrupted` at step *i*. A run that ends
`failed` or `stuck` before step *i* never reaches it, and says so
(reason `interruption_not_reached`); one that ends `done` never has an
interruption (`at` names a step, never the end).

#### Flow results

`runFlow` returns `{flow, status, at?, at_step?, reason?,
note?, instances, steps, interruption?, final}`:

- `status` is `done`, `failed`, `stuck` or `interrupted` (DomainForge's
  `end`); `at` the step it ended at, 1 the first, and `at_step` its
  command (both absent when `done`);
- `instances`: each `{instance, object, implicit, reason?, machines:
  [{machine, state, terminal}], start_rules}` as it starts, `reason`
  `no_machine` for an object with none;
- `steps`: each step run, `{step, command, instance?, event?, outcome,
  reason, note, machines, changes, rules, locked?, holding?, refused_by?,
  instances?, failure?}`, `outcome` `fired`, `completed` or `blocked`,
  `event` as the flow writes it, `machines` each `{machine, from, to,
  outcome, fired?, candidates, reason, refused_by?}` as `step`'s;
  `failure` is `{when, number, event?, deliveries}`;
- `interruption`: `{when, number, event?, deliveries}`;
- `final`: each instance at the end, `{instance, machines, states,
  state, unchecked}`: its machines' states (as a list and by name), its
  object in the wire form (status fields set) and its rules not checked,
  so a final `state` and `states` can be given back to `step`.

A `reason` is a stable code; a `note` is the same in words, by the
table below: the evaluator's, the same in both runtimes (the T2 corpus
compares them between Go and TS), never DomainForge's (notes are not
compared with DomainForge). `fired` and `taken` have no note.

| Reason | Where | Note |
|---|---|---|
| `fired` | step, instance part | (none) |
| `no_target` | step | `the step drives no instance` |
| `no_machine` | step, instance part, instance | `{object} has no machine` |
| `no_event` | step, instance part | `the step has no event` |
| `unknown_event` | step, instance part | `the event {event} resolves to nothing` (as the flow writes it) |
| `locked` | step, delivery | `another run holds the lock of {instance}` |
| `no_listener` | step, instance part, delivery | `no machine of {object} has a transition on {event}` (spelt) |
| a machine's reason (`no_transition`, `no_guard_passed`, `guard_error`, `effect_error`, `unsupported`, `machine_refused`, `too_large`) | step, instance part | `machine {machine} is {outcome}: {reason}` (the first machine listed that did not fire) |
| `instance_refused` | step, instance part | `the instance {refused_by} does not take {event}, so none moves` (as the flow writes it) |
| `taken` | delivery | (none) |
| `not_taken` | delivery | `no machine of {object} can take {event} now` |
| `too_large` | delivery | `the effects of {event} would pass the payload limits, so nothing moves` |
| `interruption_not_reached` | the run (its only reason) | `the run ended {status} at step {at}, before the interruption at step {n}` |

`{object}` is the instance's object's qualified name; `{event}` is spelt
for the instance unless the table says otherwise. Neither call changes
its inputs. **Budget**: one call, one budget: the
10,000,000 steps of [Machines outside
DomainForge](#machines-outside-domainforge) across every instance's
guards, effects and rules, compensations included (`too_costly`, the
whole call). `simulate`'s cap of 1000 events does not apply: a run
delivers at most one event per step target and one compensation per
instance, and its 1000 steps (each naming at most 64 instances) bound
that.

#### What the flow tests compare

What the tests compare with DomainForge (the run given the same
inputs as `model.FlowRunInput`, after the op's payload conversions):
which inputs fail the whole call (the evaluator's name checks aside,
which DomainForge's op makes in its own way); `status`, `at`, `at_step`;
each instance's start states and `start_rules`; each step's command,
instance, event, outcome, `locked`, `holding`, its machines and changes
and rules (as for `simulate`), its `instances`' parts, its failure
path's `when`, number, event and deliveries (DomainForge's `delivery`
and `deliveries` are one list here: instance, event, machines, changes,
rules, `skipped`); the interruption's `when`, number, event and
deliveries; and each instance's final states, object and unchecked
rules. Not compared: notes, reasons and error messages (DomainForge's
notes are prose), the instances' `aggregate` as the flow spells it (the
evaluator gives the object's qualified name), compensation prose,
`changes_cut`, the 64 KiB cuts of a run's changes and of its final
objects (the evaluator never cuts; the tests stay below them), and
anything past a `too_costly` or DomainForge's time limit.

### Limits and errors

#### Step budget, not CEL cost

DomainForge stops an evaluation past a
CEL cost of 1,000,000 or two seconds ([CEL](project-behaviour.md#cel), Limits). The
evaluators do not reproduce cel-go's cost model: each counts evaluation
steps, at most 1,000,000 per evaluation, and past it the evaluation errs
`too_costly` (once past, nothing more is counted and the result is
`too_costly` whatever the terms around it give). That is what bounds
time in both (JavaScript cannot be interrupted). The steps, exactly
(`evalrt`'s `TestSteps_ExactCounts` holds vectors both runtimes must
give):
- one per expression node evaluated (a node not evaluated, the other
  branch of `?:` or a term after `&&` settles, costs nothing), and one
  per element a comprehension takes from its range, charged before
  its condition (so `[1, 0, 2].all(x, x > 0)` charges three: the third
  element's condition stops the loop); a comprehension's `init` is
  charged once, its condition and step each time they are evaluated,
  and its result once;
- the length of every list or map a literal builds (its entries, after
  duplicate keys merge), and of every string or list `+` builds (the two
  operands' lengths, in bytes for a string, charged before it is built)
  or a one-argument call returns (a string, in bytes);
- **except a comprehension's append to its own accumulator**: a step
  that is `_+_` of the comprehension's accumulator variable and a list
  literal that does not read that accumulator, or a `?:` step with such
  an `_+_` as a branch (what `map` and `filter` expand to), appends in
  place and charges the appended list's length (1 for `map` and
  `filter`), not the two operands', so building a list of n elements
  is linear in n (cel-go's mutable accumulator; both runtimes recognise
  the shape when they load the expression, and any other `+` copies and
  charges both lengths);
- the extensions' work, after the call's own node:
  - a strings-extension call (`charAt` … `strings.quote`): the bytes
    (UTF-8) of the string it scans (the receiver; `strings.quote`'s
    argument) divided by 16, rounded down, plus what it returns: a
    string's bytes, or a list's elements (`split`); except `indexOf` and
    `lastIndexOf`, whose port is a nested loop as cel-go's is (cel-go
    charges their scan as the product too):
    ⌊bytes(s) × max(1, bytes(t)) ÷ 16⌋ plus nothing more (the result is
    an int), whatever search an implementation uses (the result does
    not depend on it);
  - `matches`: one per thread the Pike VM adds, counted as it runs
    (each instruction a thread enters at a position, at most once a
    position and queue, so at most 2 × (code points + 1) × the
    program's instructions; a match ends the count); once its count
    is past what remains of the budget it stops at the end of that
    position and the evaluation errs `too_costly`. Both runtimes run
    the one VM, so they count the same (`[a-z]{0,1000}[a-z]{0,900}z`
    keeps about 1900 threads live a position: 7600 letters are
    `too_costly`);
  - `sort` and `@sortByAssociatedKeys`: one per comparison the shared
    copy of `sort.Slice` makes, and for two string keys their scan as
    an ordering charges it (the shorter one's bytes ÷ 16, after the
    comparison's step and before it is made), plus the length of the
    list returned;
  - `distinct`: each equality it evaluates, as `==` charges (one per
    pair, its elements' pairs more), plus the length returned;
    `hasAll`, `hasAny`, `hasOnly`, `hasExactly`: each element looked up
    as `in` charges it;
  - `flatten`: one per element it visits, at every level it descends;
    `slice` and `reverse`: the length returned;
  - `sum`, and `math.@min` and `math.@max` of a list: one per element;
    the other math functions nothing more;
- **an equality is charged per pair of values it compares**, the pair
  it starts from included: comparing two lists, or two maps, of the
  same size compares their elements pair by pair (a list in order, a map
  in the left one's key order, each key looked up in the right one; a
  key the right one lacks is no pair and no step), each pair one step
  and its own elements' pairs more. `==` and `!=` stop at the first
  unequal pair or missing key (an erring pair does not stop them);
  `@dec.eq` and `@dec.ne` walk every pair until one errs. Values of different types
  or sizes, a null, and two scalars are one step. `in` on a list is a
  step per element compared, from the first until one equals, plus its
  elements' pairs (`@dec.in` the same, by `@dec.eq`; on a map with a
  decimal operand, per key);
- a map lookup (an index, `in` on a map, the right map's lookup of
  each key when two maps are compared, by `==` or `@dec.eq`) and each
  entry a map literal sets hash their key: a string key is charged its
  bytes ÷ 16, rounded down, before the hash (another key type
  nothing); a field selected or tested (`m.f`, `has(m.f)`) is the
  expression's own name and costs nothing beyond its node; strings are charged for
  their scans, by bytes ÷ 16 rounded down, beyond the node or pair: each
  pair of two strings an ordering or an equality compares (at any depth
  of a list or map), by the shorter one's bytes; `size` of a string, by
  its bytes; `contains`, `startsWith` and `endsWith`, by the receiver's
  bytes; `int(s)`, `uint(s)`, `double(s)`, `timestamp(s)`,
  `duration(s)` and `decimal(s)`, by the bytes of `s` (they may scan it
  whole; `decimal(s)` refuses text past 256 bytes without scanning it,
  and is charged its bytes anyway); `bool(s)` its node only;
- a decimal operation (`@dec.*` on a decimal, `decimals.round`,
  `decimals.divide`, `math.abs`, `math.sign`, a conversion), a
  timestamp or duration operation, a conversion and a getter cost their
  node only (a decimal is at most 38 digits, so each is bounded work),
  and `string()` of a decimal, a timestamp or a duration the bytes it
  returns, as every one-argument call returning a string; the
  decimal `sum` one per element, as the others;
- a map's keys iterate in the order they were first set: a payload's
  mapping in its keys' code-point order (byte order of UTF-8, not
  JavaScript's UTF-16 order), a literal's in the order written;
- the vectors: `TestSteps_ExactCounts` and `testdata/steps.golden`
  hold a vector for each comprehension macro (stopping early, running
  out, erring, over a mapping, nested), the append, and the
  extensions' charges (sort, the list functions, sum, the string scans
  and searches, sorts by long strings, long map keys, matches on
  patterns whose live threads differ), and the decimal and time
  charges (the string conversions' scans, decimal and time operations,
  `string()` of a decimal, a timestamp and a duration, the decimal sum,
  the sorts of timestamps and durations), which the TypeScript runtime
  replays (the vectors from before keep their counts).

The two limits are not the same limit: results are defined to agree
only for evaluations well below both, and a `too_costly` (or DomainForge's "too costly" and "took too
long") is never an authoritative answer; an input near a limit may err
in one and not the other. The differential tests stay below them.

#### Error kinds

Error kinds (an evaluator's error is `{kind, message}`, the message
in its own words; DomainForge's texts are cel-go's and ours, part of no
contract):

| Kind | When |
|---|---|
| `absent` | a variable, key or field the payload does not set; a field selected, a key indexed or a range iterated on a null (`tags[0]` on a null is "no such key: 0"). Whether a rule is `unchecked` is not this kind: it is where the error arose ([Rule results](#rule-results)) |
| `no_overload` | an operator or function given a value of a type it does not take at run time (a null, a decimal beside a double in `==`, `!=` or `in` (`@dec.eq`, `@dec.ne`, `@dec.in`), a non-bool in `&&`, a decimal reaching `sort`, `sortBy`, `math.least` or `math.greatest` through `dyn`, a timestamp beside a duration in an ordering); a comprehension's range that is neither a list, a mapping nor a null; a NaN `math.least` or `math.greatest` compares; sort keys that are not comparable or of two types |
| `overflow` | int or uint arithmetic or conversion out of range; `int(d)` of a decimal past int64 |
| `divide_by_zero` | int or uint `/` or `%` by zero; `decimals.divide` by zero |
| `index` | a list index out of range; a position or offset out of range in `charAt`, `indexOf`, `lastIndexOf`, `substring` and `slice` (and their reversed ranges) |
| `no_such_key` | a mapping read with a key it lacks, inside an expression (not a payload's field) |
| `bad_value` | a payload value that does not convert (the whole call; a `datetime` outside years 1 to 9999 too), a conversion function given text it cannot read (`int("x")`, `decimal("x")`, `timestamp("x")`, `duration("x")`); a NaN or an infinity meeting a decimal (`decimal(x)`, an operand of `@dec.*` or of the decimal `sum`); a zone literal that is not an offset cel-go reads (`getHours('+24:00')`); a literal `matches` pattern that is not RE2; an effect's value that does not fit its field (a type, a bytes value, a non-string map key, a `uint` past int64, a `date` with a time of day), is null, or is or holds a NaN or an infinity; a NaN or an infinity in a `step` or `simulate` state or payload (the whole call); a status value or state name that names no state, a machine `states` names that the object lacks; a NaN or an infinity in a `runFlow` object or payload; a name `runFlow` is given that names no instance, step, failure path, interruption or lock of the flow, and its other input refusals ([Flows outside DomainForge](#flows-outside-domainforge)) |
| `too_large` | a payload over the payload limits (the whole call, before anything runs); an effect's value nested past 64 levels; the object after an event's effects over the payload limits (the event is blocked); more than 1000 events in a call; a flow of more than 1000 steps or declared instances, or more than 1000 entries in one of `runFlow`'s inputs |
| `range` | a timestamp out of years 1 to 9999 from `timestamp(…)` or from adding or subtracting a duration; a duration past int64 nanoseconds from `+`, `-`, `-d` or `t1 - t2` (cel-go says "integer overflow"; `range` is the evaluator's kind for it); a negative `flatten` depth or bit shift; `math.least` or `math.greatest` of an empty list |
| `scale` | a decimal past 38 digits or places (a result, `decimal(s)`, a finite double meeting a decimal), or past a field's `scale` |
| `too_costly` | the step budget of one evaluation; a call's 10,000,000 steps across its evaluations (the whole call) |
| `unsupported` | a construct the evaluator refuses (below); `step` and `simulate` on an object whose machines share a status field, and `runFlow` on a flow with an instance of one (the whole call) |
| `type_error` | an expression that does not type-check in the model (`rule.type_error`, `machine.effect_type`) |

#### The wire form

Inputs take an int as a JSON number when it is a safe
integer (|n| ≤ 2^53 − 1), or a `bigint` (TypeScript), never a string
(an `integer` field refuses one, in `rule test` too, so the same JSON
gives the same result through both); in Go, a Go integer or a
`json.Number` or `JSONNumber` (JSON read with `UseNumber`, a whole
number that fits int64 an int, any other an exact decimal, as a payload
number reads); a
double as a number; a decimal as a string of decimal
text, or a number where a decimal is declared. In TypeScript, one
`number` is both: a `number` that is a safe integer (`-0` and `2.0`
too) is an int, any other (a fraction, NaN, ±Infinity, a whole number
past 2^53) a double, as Go's `int64` and `float64` are; `double(x)`
marks a double even when it is whole, `decimal(text)` is an exact
decimal (Go's `Decimal`), a `bigint` past int64 is an exact decimal
(refused past 38 digits, as a `json.Number` is), and `readJSON(text)`
reads JSON as Go's `UseNumber` does (each number a `JsonNumber`, read as
a `json.Number`). A key whose value is `undefined` is absent; a plain
object or a `Map` with string keys is a mapping; `undefined` in a list,
a `Date`, a function or any other object is `bad_value`, as a Go value
no payload holds is. Outputs are JSON-safe:
every decimal is its text, an int outside the safe range is a
`JsonNumber` of its digits (Go's `JSONNumber`, a string type; in
TypeScript a class whose `text` is the digits and whose `toJSON` and
`toString` give them), so `JSON.stringify` and `encoding/json` both
write it as the string of its digits (`"9007199254740994"`), and an
int field takes the value back: a state `step`, `simulate` or `runFlow`
returns can be given to any of them again, in either language. That
holds for the value itself, not its JSON: after a JSON round trip it is
a plain string, which an int field refuses (read the digits with
`BigInt(x.text)` or `String(x)` in TypeScript, `string(x)` in Go, or
give it back as a `JsonNumber`). A timestamp is written by the type its
field declares, as DomainForge writes it ([contract.md, Dates and other
values](contract.md#dates-and-other-values)): a `date` field's value (an
element of a `list date`, an embedded object's `date` field) its UTC day,
`2026-03-02` (`time.DateOnly`); any other timestamp (a `datetime`, a
`dyn` field's, an undeclared key never converted keeps its text) UTC RFC
3339 (`time.RFC3339Nano`); a duration Go's `Duration.String`
(`1h30m0s`). (Core's `PayloadValue` writes decimals, timestamps and
durations so; it writes large ints as JSON numbers, which Go reads
exactly. The text form of a large int is the evaluator's, so
`JSON.stringify` never throws.)

#### Refused by name

Refused by name (`unsupported`, at generation a `gen.eval_unsupported`
warning, or an error under `strict`; the list in [generation.md,
eval](generation.md#eval) is the same, and both are held to the code's
reasons): timestamp getters whose zone is not a string literal, or is a
literal without a `:` other than `'UTC'` and `''` (an IANA name,
`getHours('America/Chicago')`, or `'Local'`: the answer depends on the
host's tz database or zone; an offset such as `'+05:30'` is supported,
and one cel-go cannot read errs at run time), or whose zone is chosen at
run time; `matches` with a pattern that is not a literal, or whose
program has more than 4096 instructions or 16384 rune ranges; iteration
over a mapping whose order the result could observe (`map` or `filter`
over a range that is not a list by type); `type()` and type values;
bytes values (so `sort` of bytes); optional values (list elements and
map entries); building an object; a map literal whose keys are not all
strings, ints, uints or bools (`{dyn(d): 1}`); an index of a dynamic or
unknown type (a double or uint index cel-go would convert); an
expression that reads a variable whose type does not resolve (a `dyn`
field or event; `dyn(x)` itself is supported); a call on a `dyn`
argument that could dispatch to an overload the evaluator lacks, and any
other overload the evaluator lacks; two-variable comprehensions (not
enabled in DomainForge, so none can occur); and every rule, guard and
effect of an object with a field named `self` or `event`. The rest of the code's
reasons are guards: a constant, a qualified identifier, an expression of
an unknown kind or of no known type, an index with other than two
arguments, a call naming no overload, values of any other type, nesting
past 512 levels, and no expression checker.

### What the evaluator's results add

The evaluator's results are DomainForge's, with these additions (both
runtimes; the bundle's format is [generation.md,
eval](generation.md#eval)):

- **`unsupported`.** A rule whose expression the evaluator refuses (at
  generation, or at run time when a call's overload is one the runtime
  lacks: a hand-edited bundle, or a TypeScript module generated without
  the part it needs) has the result `unsupported`, never
  `pass`, `fail` or `error`, in `testRule` and in `checkObject`. `&&` and
  `||` give `unsupported` only when no term settles them (`false &&
  X` is `false` whatever `X` is). A field constraint the evaluator
  refuses (a `pattern` whose program is past the cap) is a field issue
  of kind `unsupported` at each value it would apply to, never no issue;
  a constraint issue (`min` … `pattern`, `constraint`, `constraint_error`,
  `unsupported`) names its constraint in `constraint`. `unchecked` is
  decided by evaluating the rule ([Rule results](#rule-results)), so a
  rule refused at generation is `unsupported` even where DomainForge says
  `unchecked` (it cannot be evaluated to know); only `checkObject`'s
  dropped fields make a rule `unchecked` without evaluating it, before
  any refusal, as DomainForge does. This moves a refused rule that reads
  an absent field from `unchecked` (before this change) to
  `unsupported`, and so flips Standard Schema's `validate` for it: an
  `unsupported` rule of severity `error` is an issue (`ok` false), where
  the `unchecked` one was not.
- **`ok`** is false on any field issue (an `unsupported` one too), and
  on a rule of severity `error` that fails, errs or is `unsupported`.
- **`testRule`** of a rule with no expression is the result `prose`
  (`rule test` refuses it); of one that does not type-check, `error` with
  kind `type_error` (`rule test` fails with `rule.type_error`). A payload
  that does not bind is the result `error` (kind `bad_value`,
  `too_large`, `scale`), as `rule test` gives.
- **A null state** is refused by `checkObject` (`bad_value`), as `object
  check --payload null` is; `{}` is the empty state. `testRule` takes a
  null payload as `{}`, as a rule case without one is.
- **`too_costly`** is never authoritative, nor `constraint_error`.
- **Machines** ([Machines outside
  DomainForge](#machines-outside-domainforge)): the states a status
  value names; `taken`; a reason code for each machine's part; the
  candidates of every machine, not only the one followed; each change's
  full values beside DomainForge's clipped text; `unsupported` (a guard
  or effect the evaluator refuses is a candidate `error` of kind
  `unsupported` and blocks the event, never passes; a rule is
  `unsupported`, listed in `start_rules` as a failure is); and the
  refusal of an object whose machines share a status field.
- **Flows** ([Flows outside DomainForge](#flows-outside-domainforge)):
  a reason code beside each step's, instance part's and delivery's note;
  `refused_by` on a step whose instances do not take its event together;
  every failure path's deliveries as one list; each instance's final
  `states` by name; and what `step` adds, for every machine of every
  delivery.
