# Machines, rules and flows

DomainForge models behaviour beside the structure: an aggregate's lifecycle
(a state machine), business rules, field constraints, and flows (use cases).
All of it is plain YAML in the project files, round-trips through `export`
and `apply` like the rest, and is checked by `validate`.

Part of the [project format](project-format.md): the files, identity and
references in general, `apply` and `export`, the commands and validation
are there; how the tla target translates what is here is in
[tla.md](tla.md).

- [Where things live, and why](#where-things-live-and-why)
- [Machines](#machines)
  - [Effects](#effects)
- [Rules](#rules)
  - [CEL](#cel)
- [Exact decimals](#exact-decimals)
  - [The decimal type](#the-decimal-type)
  - [`scale:`](#scale)
  - [Decision table](#decision-table)
  - [How decimals are checked](#how-decimals-are-checked)
  - [Decimal payloads](#decimal-payloads)
  - [Decimal results](#decimal-results)
  - [Migration to exact decimals](#migration-to-exact-decimals)
  - [Dates](#dates)
- [Rule kinds](#rule-kinds)
  - [Enforcement](#enforcement)
- [Flows](#flows)
  - [Instances and interruptions](#instances-and-interruptions)
  - [Locks: `holds:` and `releases:`](#locks-holds-and-releases)
- [What a flow means](#what-a-flow-means)
  - [A failure path no guard can take](#a-failure-path-no-guard-can-take)
- [Identity, URIs and references](#identity-uris-and-references)
  - [Removal and renames](#removal-and-renames)
- [Analysis and simulation](#analysis-and-simulation)
  - [Every machine of the object takes the event](#every-machine-of-the-object-takes-the-event)
  - [Effects in a simulation](#effects-in-a-simulation)
  - [Rules in a simulation](#rules-in-a-simulation)
  - [Simulating in a flow](#simulating-in-a-flow)
  - [Running a flow](#running-a-flow)
- [Evaluating outside DomainForge](#evaluating-outside-domainforge)
  - [Payload values](#payload-values)
  - [Expressions](#expressions)
  - [Effects outside DomainForge](#effects-outside-domainforge)
  - [Machines outside DomainForge](#machines-outside-domainforge)
  - [Limits and errors](#limits-and-errors)
  - [What the evaluator's results add](#what-the-evaluators-results-add)
  - [Checking an instance](#checking-an-instance)

## Where things live, and why

- **Machines and rules are part of their object** and are written in its
  file (`machines:`, `rules:`). A lifecycle is bound to one of the object's
  fields and a rule reads its fields, so they change with it: renaming or
  moving the object moves them with no reference to rewrite, removing it
  removes them, and a diff of the aggregate shows its behaviour beside its
  structure.
- **Flows are a context's, one file each** (`contexts/<ctx>/flows/<flow>.yaml`,
  kebab-case like objects). A flow is large, crosses objects and often
  contexts, and has no single owning object; one per file keeps diffs
  small, and the context directory carries it through a context rename or
  removal.
- **Field constraints are on the field** (`min`, `max`, …): they are the
  rules JSON Schema already expresses.

## Machines

```yaml
# contexts/ordering/objects/order.yaml (after fields:)
machines:
  - name: lifecycle                    # an identifier; lifecycle by default
    field: status                      # the object's field that holds the state
    description: An order from checkout to delivery.
    states:
      - {name: Draft, initial: true}   # exactly one initial state
      - {name: Placed}
      - {name: Paid}
      - {name: Delivered, terminal: true}
    transitions:
      - from: Placed
        to: Paid
        event: PaymentReceived         # an event object: Name, or Context.Name
        guard: event.amount == total   # CEL, optional
        actions: [Mark the order paid] # optional prose
```

- **Keys:** a machine has `name`, `field`, `description`, `sources`,
  `states`, `transitions`; a state `name`, `initial`, `terminal`,
  `description`; a transition `from`, `to`, `event`, `command`, `guard`,
  `effects`, `actions`, `description`, `sources`.
- **`command`** (optional) is the verb that asks for the transition
  (`cancel`, `pay`): an identifier, which names the generated action
  operation (`POST /orders/{id}/cancel`). Transitions with one command must
  fire one event (`Draft → Cancelled` and `Placed → Cancelled` on
  `OrderCancelled` may both be `cancel`); otherwise, or when it is not an
  identifier, it is `machine.bad_command` (error, semantic).
  (`event`, not `on`: YAML 1.1 readers take `on` for a boolean.)
- **A transition is named `From:Event:To`** (`Placed:PaymentReceived:Paid`):
  that is its key in `meta.machines.<name>.transitions` and in references.
  Two transitions with one name are a `model.duplicate_name`; join their
  guards with `||`.
- **Events are object references** of the object file: they resolve and
  follow renames and moves like field types (they are in `meta.refs`). An
  event of the machine's own context is written bare: `machine transition
  add|edit`, `apply` and `fmt` write `Ordering.PaymentReceived` as
  `PaymentReceived` in Ordering, so one transition has one name; two
  transitions with the same states whose events are one object, however
  spelt, are `model.duplicate_name`.
  `machine transition add` creates an unqualified event that does not exist
  yet, as an `event` object in the machine's context.
- **The status field's `enum`, when it has one, names the states**,
  compared ignoring case, `_` and `-` (`placed` is `Placed`);
  `machine.state_mismatch` warns when they differ (its fix keeps the
  enum's spellings) or when two states are one value (`OnHold`,
  `On_Hold`). Without an enum the states define the values. The status
  field should be text (`machine.field_type`, a warning otherwise), and
  two machines of one object should not share it (`machine.shared_field`).
- **Renaming the status field rebinds the machine; renaming a state
  rewrites its machine's transitions.**

### Effects

A transition may set fields of its object as it fires:

```yaml
transitions:
  - from: Submitted
    to: Submitted
    event: AttemptRejected
    guard: attempts < 3
    effects:                           # field: CEL expression
      attempts: attempts + 1
      lastReason: event.reason
```

- **`effects`** maps a field name of the machine's object (a top-level
  field: `total`, never `total.amount`) to a CEL expression over the
  same variables as the transition's guard: the object's fields, `self`
  and `event`. Keys are written sorted; their order means nothing. A key
  must be an identifier (a field name): any other (`a=b`, a space, `a.b`,
  a newline, an empty one) is `model.invalid` (structural), so `apply`
  and every write refuse it; the editors show such a row read-only. A
  null value in a file is a key left out (absent), as null is elsewhere
  in the files.
- **Assignment is simultaneous.** When the transition fires, every
  effect is evaluated against the object as it was **before** the
  transition (the status field still holds `from`), then all the fields
  are set at once, then the status field is set to `to`. So `{a: b, b: a}`
  swaps two fields. Guards and effects of later transitions, later steps
  of a flow and the object's rules read the new values.
- **Targets.** The target must be a field of the object (an error,
  `machine.effect_unknown_field`, otherwise), not the status field of any
  of the object's machines (`machine.effect_status`: the transition sets
  its own; another machine's status moves only by its own transitions),
  and not an identity field (`machine.effect_identity`).
- **Types.** The expression's CEL type must be assignable to the field's
  ([the table below](#rules)): the same type; an `int` where a `double`
  or a `decimal` is declared, a decimal into a `number` and a double into a
  `decimal` (converted, as payloads are; a value past the field's `scale`
  errs when it is evaluated); for an
  embedded object, that object's type or a map (`{'amount': 1,
  'currency': 'EUR'}`, checked field by field when it is evaluated, or
  at validate when it reads nothing, below); for
  a list, a list whose elements are assignable; `dyn` (checked when it is
  evaluated). A literal that the field cannot hold is a type error too: a
  string outside the field's `enum`, or a value that reads nothing (a
  number, list or map literal, `7`, `['a', 'b']`, `{'amount': 1}`) that
  is not a valid value of the field: [Checking an
  instance](#checking-an-instance)'s per-field check, as for a flow
  instance's `with:` value (`enum` by value, `min`, `max`, lengths and
  `pattern`, every level; so a map literal on an embedded `Money` that
  leaves out its required `currency` is refused). Anything else, and an expression that does not parse or
  type-check, is `machine.effect_type` (error, semantic). There is no
  `null`: setting an optional field makes it present, and nothing
  removes one.
- **Two machines of one object** may both take one event (they move
  together, [What a flow means](#what-a-flow-means)); two of their transitions on
  that event must not set the same field (`machine.effect_conflict`,
  error, semantic), so the order they apply in never matters.
- **Limits** are a guard's: each expression at most 4096 bytes
  (`model.too_large` from the commands, `machine.effect_type` in a file),
  the same CEL cost and time limits, and at most 64 effects per
  transition (more is one `model.invalid` per transition in a file or an
  apply document, structural: a write refuses it, and the type checks of
  that transition's effects are skipped; `model.too_large`, exit 2, from
  the commands). After
  the effects of a transition are applied the object is checked against
  the payload limits (64 KiB, 1024 items, depth 32): an object an effect
  would grow past them is an error of that effect.
- **An effect that errs** when evaluated (it reads a field the object
  leaves out, a cost overrun, a value that does not fit the field, a
  value that is or holds a NaN or an infinity, which no payload can
  carry) stops
  the event as an erring guard does: the transition does not fire, nor
  any after it. A rule that the new values break is no error of the
  effect: rules are checked by `validate` on their test cases, and
  `machine simulate` reports the rules that fail after each transition
  (below).
- **Renames and removals.** Renaming a field renames the effect keys that
  target it (on its object's transitions) and the `with:` keys of the
  instances of its object (below); the expressions are text and are not
  rewritten (like a guard: `machine.effect_type` reports them, and `rm`
  and `rename` list the transition among `also`). Removing a field leaves
  its effects, which become `machine.effect_unknown_field`, and lists
  each transition with one (`broken`).

## Rules

```yaml
# contexts/ordering/objects/order.yaml (after machines:)
rules:
  - id: R-001                          # R-nnn, unique in the project
    severity: warning                  # error (the default), warning or info
    expression: total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()
    message: The order total equals the sum of its lines.
    requirements: [REQ-001]
    tests:                             # sample payloads: the object's fields
      - name: lines add up
        expect: pass                   # pass or fail
        payload:
          lines:
            - price: {amount: 10, currency: EUR}
              quantity: 2
          total: {amount: 20, currency: EUR}
```

- **A rule's `id` is how people quote it; its identity is a ULID** in
  `meta.rules` (keyed by ID), like a field's. Rule IDs are project-wide:
  `rule add` takes the next free `R-nnn`, and `rule add --id`, `rename` and
  `apply` refuse an ID another object's rule has (`model.exists`, exit 5
  from `rule add`, exit 1 from `apply`). Two rules of one object with one ID
  are `model.duplicate_name` (structural: the meta key). The same ID on two
  objects can still come from a copied file: that is `rule.duplicate_id`, an
  error that does not block writes. The rule that keeps the ID is the one
  whose own meta URI names it with that ID (the oldest such, as ULIDs sort
  by time); every other gets the error, each with its own next free ID as
  its fix (or `domainforge fmt` first, while a copy still shares the
  original's identity). A bare `R-001` naming two rules is ambiguous, and
  the message names each one's object and meta URI.
- **A rule without an `expression` is prose** (enforcement `docs`).
- **A test case is named by its `name`, else by its number** (1 is the
  first): `rule case edit|rm R-001 2`. A name is matched first, so a name
  that is all digits would hide the case of that number: `rule case add`
  and `rule case edit --name` refuse one (`model.bad_name`, exit 2), and
  `validate` warns of one written by hand (`model.bad_name`, a warning,
  so the project still loads) with the rename as its hint. `rule case add
  --case '{"name": …, "expect": …, "payload": {…}}'` (repeatable, at most
  64) adds several cases in one write: all or none.
  A reference is matched as a name exactly first, then trimmed of white
  space, then against the names trimmed, and only then as a number, so a
  name with space around it (written by hand: `validate` warns,
  `rule.case_space`) is the case it names, never a sibling. `rule case
  add` and `rule case edit --name` refuse a name another case of the rule
  has, or has once trimmed (`core.exists`, exit 5).
- **Payloads are plain YAML values.** Mapping keys are written sorted, small
  mappings of plain values inline, and a whole number is an integer however
  it was written (`25.0` is `25`), so YAML and JSON documents read the same.
  A payload's values are converted to the declared types before evaluation
  (an integer where a decimal is declared), so the notation never matters.
- **Field constraints:** `min` and `max` bound `integer`, `number` and
  `decimal`; `min_length` and `max_length` bound text (`string`, `text`,
  `uuid`, `uri`, `email`) and lists; `pattern` (RE2 syntax) and `format` (a
  JSON Schema format: `email`, `uri`, `date-time`, `uuid`, …) apply to text.
  A constraint on the wrong type, a `min` above `max`, or a pattern that
  does not compile is `rule.bad_constraint` (error); an unknown format is a
  warning, as is an `enum` value that is not a value of the field's type
  (`high` on an `integer`, `yes` on a `boolean`, `2024-03-01T10:00:00Z`
  on a `date`: generators would write it
  as a string, which no valid instance can be). A pattern over 4 KiB or a format over 128 bytes is
  `model.invalid` (structural: a write refuses it, before compiling it).
  Constraints cannot be cleared through `apply` (a number has no
  empty value); use `object field edit … --min ''`.

### CEL

Rules and guards are [CEL](https://cel.dev) expressions
(`cel.dev/cel-go`), type-checked against the model:

| Field type | CEL type |
|---|---|
| `string`, `text`, `uuid`, `uri`, `email` | `string` |
| `integer` | `int` |
| `number` | `double` |
| `decimal` | `decimal`, exact ([Exact decimals](#exact-decimals)) |
| `boolean` | `bool` |
| `date`, `datetime` | `google.protobuf.Timestamp` (payloads: strict RFC 3339, `2006-01-02T15:04:05` or `2006-01-02`, in years 1 to 9999: [Payload values](#payload-values)) |
| `duration` | `google.protobuf.Duration` (payloads: `1h30m`) |
| `ref X` | `string` (the identity) |
| an embedded object `X` | the struct type `Context.X`, with `X`'s fields (a map at run time) |
| `list T` | `list(T)` |
| a type that does not resolve | `dyn` |

(`decimal` is CEL's exact `decimal`, not a double, and fractional literals
are decimals unless they meet a double: [Exact decimals](#exact-decimals).
`number` stays `double`.)

- **Variables:** a rule sees its object's fields by name and the whole
  object as `self`; a guard sees the same, plus `event`, the event's payload
  (typed as the event object). A field called `self` or `event` wins.
- **Functions:** the CEL standard library, the `strings`, `math` and `lists`
  extensions, and `<list>.sum()` for lists of `int` or `double`. Struct
  literals (`Ordering.Money{…}`) cannot be built; use maps.
- **Mixed numbers compare** (`quantity > 1.5`); arithmetic does not mix
  them (`double(quantity)`).
- **Limits.** Memory and time stay bounded whatever an expression or a
  payload says:
  - an expression is at most 4096 characters and 64 levels deep;
  - `replace`, `join`, `format` and `lists.range` cannot be used: they build
    values far larger than their input, and the cost limit is only checked
    after each operation (one call could allocate gigabytes first). Such an
    expression is a `rule.type_error`;
  - one evaluation has a CEL cost limit of 1,000,000 and two seconds; over
    either is an error ("too costly", "took too long"), never a hang;
  - a whole validation's rule cases have 30 seconds. Once that budget is
    spent the cases not yet run are not run (nor the one it cut short), and
    `validate` warns once: `rule.unchecked`, "N rule cases not run: the
    validation time budget ran out". They are not failures, so which
    cases a slow machine reached never shows as a problem. Each distinct
    case (payload with its value types, so `2` is not `2.0`; expression;
    the types it sees) runs once per validation, and an edit's "before"
    and "after" validations share the outcomes of the cases that ran: an
    unchanged case runs once, and "after" runs only the cases "before" did
    not reach, within its own budget. A validation its caller cancels says
    "N rule cases not run: the validation was cancelled";
  - a sample payload (a rule case, `rule test --payload`, a simulated
    object or event) is at most 64 KiB (counting strings and keys, 8 bytes
    per other value), 1024 items per list or mapping and 32 levels deep. A
    stored case over it fails (`rule.test_failed`); a payload given on the
    command line or over MCP is `model.too_large` (exit 2).
- **An expression must be a `bool`.** One that does not parse or type-check
  is `rule.type_error` ("rule R-001 does not type-check (line 1, column 6):
  …", CEL's own words after ours): a semantic error, so the write goes ahead
  (work in progress can be saved) and `validate` exits 1.
- **Payload values are converted in the model, not the engine**
  (`model.Check.Bind`): the payload is bounded, then each value converted
  to its declared type, so any engine behind the seam sees the same
  well-typed values. A case key the object does not declare (a typo, a
  renamed field) is `model.unknown_payload_key` (warning).
- **Every rule's tests run in `validate`.** A test whose result is not its
  `expect`, or that cannot be evaluated (a field the payload lacks, a value
  of the wrong shape), is `rule.test_failed` (error, semantic).
- The checker sits behind `model.Options.Expressions` (`core.Deps.Expressions`,
  default `internal/expr`), so a front end can swap it. Without one,
  `validate` warns once (`rule.unchecked`), as it does when the time
  budget runs out.

### Why a rule failed: traces

`rule test RULE --payload P --trace`, `rule test RULE --trace` (its cases), `rule test --trace` (every rule)
and `rule report --trace` (`rule_test` with `trace: true`; there is no other tool) add a trace to each result:
the expression's sub-expressions, each with the value it had, as a flat list in source order (`id` from 1 in
pre-order, `parent` 0 for the root, `depth` 0 at the root; MCP output schemas cannot nest). Without the flag the
output is byte for byte what it was.

```json
{"name": "small order", "expect": "pass", "result": "fail", "ok": false,
 "trace": {"source": "order.total >= 10.0 && order.items.size() > 0",
  "nodes": [
   {"id": 1, "parent": 0, "depth": 0, "start": 0, "end": 45, "text": "order.total >= 10.0 && order.items.size() > 0", "op": "&&", "state": "value", "value": false, "decided": true},
   {"id": 2, "parent": 1, "depth": 1, "start": 0, "end": 19, "text": "order.total >= 10.0", "op": ">=", "state": "value", "value": false, "decided": true},
   {"id": 3, "parent": 2, "depth": 2, "start": 0, "end": 11, "text": "order.total", "state": "value", "value": "7.5", "decided": true},
   {"id": 4, "parent": 2, "depth": 2, "start": 15, "end": 19, "text": "10.0", "op": "literal", "state": "value", "value": "10", "decided": true},
   {"id": 5, "parent": 1, "depth": 1, "start": 23, "end": 45, "text": "order.items.size() > 0", "op": ">", "state": "skipped", "decided": false}],
  "why": ["order.total >= 10.0 is false (order.total = 7.5)"]}}
```

- **A trace never changes a result.** The result comes from the evaluation every other command runs; the
  trace is a second evaluation by a program of its own (the same checks and options, the same cost limit and
  two seconds, plus recording each value), run after every verdict. A trace whose root gives another class of
  result (pass, fail, error) than the verdict is left out (`omitted`: "the trace's run disagreed with the
  result"): a comprehension over a map can depend on the map's order. The traces have a time budget of their
  own, the rule budget again (30 seconds), so `--trace` can at worst double `rule report`'s wall time (60
  seconds), and never leaves a case unchecked or changes `unchecked`, `--check` or an exit code.
- **Each node** gives its span (`start` and `end`, half-open, in code points of `source`, the unit `rule
  check`'s columns use; built from CEL's token anchors and a CEL token scanner, so strings, comments and
  brackets are read as CEL reads them), its `text` (at most 120 code points: a longer one keeps its first 59
  and last 60 with `…` between, `text_cut`), the operator or function as written (`op`: `&&`, `>=` even where
  an exact decimal runs it, `size`, `math.greatest`, `all`, `has`, `in`, `[]`, `?:`, `list`, `object`,
  `literal`; absent for a field read), its `state` (`value`, `error` with `error`, or `skipped`) and whether
  it `decided` the result. `source` is the expression evaluated: for a field's constraints, the checked text
  `!has(self.f) || (…)`, which differs from the reported `expression`.
- **Short-circuits are kept.** `&&`, `||` and `?:` evaluate as they always do (never exhaustively), so a
  branch that was not needed is `skipped`, listed once with its span and nothing under it, and an error in it
  stays hidden, as it is without the trace. A chain `a && b && c` (the parser balances it) is one node with
  its operands in source order. A read CEL fuses into one step (`order` in `order.total`, `10` in
  `items[10]`) is part of its parent's text, not a node of its own; so is an argument a strict call's error
  left unevaluated.
- **`decided`** follows the values, top down from the root: a false `&&` is decided by its false operands
  (an error beside a false operand is listed, but CEL absorbs it), and by its errors when none is false; a
  true `&&` by all; `||` is the mirror image; `?:` by its condition and the branch taken; a node that erred by
  the operands that erred; anything else by all its operands.
- **A comprehension (`all`, `exists`, `exists_one`, `map`, `filter`, and `sortBy`) is one node**: its result
  and the list or map it ranges over. Its inside is not listed: which element was last evaluated is not well
  defined (a map's order is not fixed). A list a comprehension builds over a map (`m.map(k, k)`) is shown
  sorted, for the same reason. `has(x.f)` is one node.
- **`why`** words what decided the result in at most three one-line clauses of at most 160 code points, in
  source order, walking the decided nodes from the root: a comparison (`==`, `!=`, `<`, `<=`, `>`, `>=`,
  `in`) with none decided under it is `TEXT is VALUE (OPERAND = VALUE, …)`, constants (literals, calls on
  literals) left out, and a `!` over one `!(n == 2) is false (n == 2 is true, n = 2)`; a node whose decided
  children are all reads or constants is worded the same; any other node names the reads that decided it
  (`a || n > 5 is false (a = false)`), then each other decided child gets its own clause (`n > 5 is false (n =
  2)`), so a deciding operand is never dropped for not being a comparison; an error nearest the leaves is `TEXT
  could not be evaluated: ERROR`. Text is put on one line by collapsing whitespace and comments' line breaks
  outside string literals only; inside one nothing is collapsed and a line break reads `\n`, so strings that
  differ only in their spaces never read alike (values are JSON, quoted as written).
- **Values** are written as payloads write them (a decimal or a timestamp as text, a duration as `1h30m0s`,
  map keys sorted). One over 256 bytes of JSON is cut, as text ending `… (truncated: over 256 bytes)`, with
  `truncated: true`; the writer stops at that budget, so a large value is never written whole. A double that
  is not a number is the text `NaN`, `+Inf` or `-Inf`; a value with no payload form (bytes, a type) is
  `<bytes>` or `<type>` with `opaque: true`. A CEL `null` is `"value": null`.
- **Caps:** 256 nodes and 32 KiB (text, values and errors) per trace, the decided nodes kept first (a
  connected tree from the root), then the others in source order (`truncated`: `nodes` or `bytes`; the why
  survives any cut); 256 KiB per output, counting each trace's JSON and the why a failing case's message
  repeats, the results that are not as expected traced first (in model order, then case order), so passing
  cases never spend it before a failure. Past it each result has only the fixed stub `{"omitted": "the
  output's trace budget is spent"}`, so an output's traces and whys are at most 256 KiB plus that stub per
  result. A result past the time budget, or whose payload does not bind, has `trace: {"omitted": "…"}` with
  the reason.
- **Determinism.** Tracing twice gives the same output, except where CEL's own values depend on a map's
  order (an error that depends on which key a comprehension met first).
- **A failing gate** (a case not as expected, or a payload that cannot be evaluated: data is null) ends each
  `rule.test_failed` message with the why: "R-001: case 1 (small order) expects pass but the rule does not
  hold: order.total >= 10.0 is false (order.total = 7.5)". For MCP, which gets no data then, that why is the
  trace; for an error it names the sub-expression that erred. In text mode the CLI also prints the traces on
  stdout, as a check failure's report. `rule report --trace` (exit 0) gives every trace as data.

In text mode each result is followed by its why and its nodes, indented by depth, literals left out (their
text is their value), `*` for a decided node, `-` for a skipped one, `!` for an error, values in one column,
text and values cut to fit 100 columns (the JSON has them whole):

```
R-002: lines.all(l, l.price.currency == total.currency)
  1: fail
    why: lines.all(l, l.price.currency == total.currency) is false (lines = [{"price":{"amount":"5","currency":"USD"},"quantity":1}])
    * lines.all(l, l.price.currency == total.currency)   false
    *   lines                                            [{"price":{"amount":"5","currency":"USD"},…
1 passed, 0 failed.
```

## Exact decimals

Issue #59, items 4 and 5: **exact decimals everywhere**. A `decimal` value
means its decimal text, so `rule test`, `machine simulate`, `flow
simulate` and the TLA+ target (tla.md, *Exact decimals and time
ticks*) give one answer, and money never rounds unless the
expression says where.

### The decimal type

A `decimal` field (a `Money`'s `amount` too: a value
object's field is a field like any other) is a CEL value of the type
`decimal` (`internal/decimal`, plain Go on `math/big`, so it builds for
`GOOS=js` and the playground evaluates the same way): an exact number `c ×
10^-s`, at most 38 significant digits and 38 places. Its value is the
number, not the text: `1.50 == 1.5`. `number` stays a CEL `double`
(binary floating point, as JSON Schema's `number` is read by most tools);
`validate` suggests `decimal` where a rule or guard compares a double
with `==` or `!=` (`rule.number_equality`, info: `0.1 + 0.2` is not `0.3`
in doubles).

### `scale:`

`scale:` (a field option, `decimal` only, 0 to 18; written after
`max`): the most digits after the point the field holds. A payload value
with more places is refused (the mismatch error a value of the wrong
type is), an effect that would set one **errs** (it stops the event, as an
erring guard does), and nothing is ever rounded to fit: `decimals.round`
says where. Without `scale:` a decimal holds any places up to 38, and an
exact result past that errs ("decimal overflow"). `min`, `max` or an
`enum` value with more places than the scale, or a scale on anything but
a decimal or past 18, is `rule.bad_constraint`. `object field add|edit
--scale N` sets it (`--scale ''` clears); `apply` and `export` carry it;
JSON Schema and OpenAPI write it (generation.md: the decimal's pattern
takes at most N places, `multipleOf: 0.01` with `decimal: number`). The
checkout example's `Money.amount` has `scale: 2`, as the `commerce` and
`event-sourced` templates' money fields do.

### Decision table

`d`, `e` are decimals, `i` an int, `x` a double (a
`number` field, `double(…)`, a `math` result), `v` a `dyn` holding a value.

| Expression | Type checks? | Result |
|---|---|---|
| a fractional literal (`1.25`, `-0.5`, `1e3`, `2.0`) | yes | a `decimal`, read from **its source text** (not the parser's double); **except** where it meets a double, where it is the nearest double, as before. "Meets" is expected-type propagation: an operand of an operator whose other operand is a double, an element of a list (or the right of `in`) beside doubles, a branch of `?:` whose other branch is a double, an argument of a function with a double argument or with no decimal overload (`math.sqrt`, `math.greatest(x, 0.5)`). A subexpression of literals only (`2.0 / 3.0`, `0.1 + 0.2`) is typed as a whole: `ratio >= 2.0 / 3.0`, `x == 0.1 + 0.2`, `x in [0.5, 1.5]`, `b ? 0.5 : x` keep their `number` meaning |
| `0.1 + 0.2 == 0.3`, `1.00 == 1.0`, `1.5 in [1.50, 2.0]` | yes | `true` |
| `d + e`, `d - e`, `d * e`, `-d` | yes | exact; past 38 digits or places an error, never a rounding |
| `d + i`, `i * d`, `d < i`, `i >= d` | yes | `i` exactly (`decimal(i)`) |
| `d * x`, `x - d`, `d < x` | yes | `x` becomes `decimal(x)`, its shortest text: so checkout's `l.price.amount * double(l.quantity)` is exact |
| `d == i`, `d == x`, `d in [1, 2]`, `d in xs` (`xs` doubles) | **no** | CEL's `==` takes one type on both sides (`1 == 1.0` is refused too): `d == decimal(i)`, `d == 2.0`, `d in [1.0, 2.0]` |
| `dyn(d) == x`, `dyn(d) == dyn(x)` | **no** | refused where the checker sees a decimal under `dyn` beside a double |
| `v == x`, `v in xs` with `v` a decimal at run time | yes | an **error** ("a decimal compares only with a decimal, not a double"), never a silent `false`; `v == 2` (an int) compares exactly |
| `d / e`, `d % e`, `10.0 / 3.0` | **no** | division rounds, so it says how: the message names `decimals.divide` |
| `decimals.divide(a, b, n[, mode])` | `a`, `b` decimal or int, `n` an int literal 0 to 18, `mode` a string literal | the exact quotient rounded to `n` places; `b` zero errs. `decimals.divide(10.0, 3.0, 4)` is `3.3333`, `decimals.divide(1, 8, 2)` `0.13`, with `'half_even'` `0.12` |
| `decimals.round(d, n[, mode])` | as above | `2.345` → `2.35` (`half_even`: `2.34`), `-2.5` at 0 → `-3` (`half_even`: `-2`) |
| rounding modes | | `half_up` (the default: half away from zero, as `math.round`), `half_even` |
| `int(d)` | yes | truncated toward zero (`int(-2.7)` is `-2`); past int64 errs |
| `double(d)`, `string(d)` | yes | the nearest double; the canonical text (`"1.5"`, `"20"`) |
| `decimal(i)`, `decimal("1.25")`, `decimal(x)` | yes | exact; a bad string errs; `x`'s shortest text (`decimal(0.1)` is `0.1`), NaN and ±Inf err |
| `<list(decimal)>.sum()`, `math.abs(d)`, `math.sign(d)` | yes | exact (`math.greatest`/`least` take no decimal) |
| a decimal into a `number` field, a double into a `decimal` field (an effect) | yes | `double(d)`, `decimal(x)` |

### How decimals are checked

CEL's operators dispatch on their first operand
at run time (`int + decimal` would reach `Int.Add`), and an overload of
`==` across types collides with CEL's own `_==_(A, A)`, so the decimal
overloads of `+`, `-`, `*`, unary `-` and the comparisons (these also take
a `uint`: `uint(n) > 0.5`, exactly) are declarations for the type checker
only. **An expression in which no decimal appears and that reads a
double** (a `number` field, `double(…)`, a `math` result, a comprehension
variable over doubles) is checked as it was before this type, every
literal a double, whatever its shape (`xs.map(a, a * 2.0).sum() == 4.0`,
`math.abs(x - 0.25) == 0.25`, `(b ? 0.5 : x) == 0.5`), so a rule on
numbers keeps its meaning (one that reads a `dyn` value, which may hold a
decimal, does not: `v == 0.5 && x > 0.25` follows the decimal rule); there a literal-only part is a double too (`x >
0.25 && 0.1 + 0.2 == 0.3` is false, as before). Any other is checked in two
passes (`internal/expr`, `checkDecimals`): the first collapses each
literal-only subtree with a fractional literal into a placeholder, checks,
and reads each one's expected type (above), looking through what the
placeholder's `dyn` hides (a `?:` branch, a map's body, a comprehension's
variable, `math.abs`, `sum()`, list `+`); the second rewrites the decimal
ones' literals in place, from their source text (by code points, a folded
minus with any space or comment after it included; text that cannot be
read is an error, never the double's rounding), and checks again. When the
first pass fails, its errors are the expression's own (an undeclared name,
not the literal typing) and are the ones reported. Then every operator call
a decimal or a `dyn` reaches is rewritten into a private bound function
(`@dec.add`, `@dec.eq`, …: names an expression cannot write) that handles
every pair of operand types, and decimal literals are folded into
constants. A decimal operation costs one CEL cost unit, as an int one
does (a value is at most 38 digits, so each is bounded work); `sum()`,
`in` and `==` over lists and maps of them cost one per item they walk, so
the cost limit stops a nested one; the limits are unchanged. Equality of
lists and maps compares element by element, and a decimal element beside
a double is the error a decimal beside a double is, in either order
(`[d] == dyn(xs)`), never a silent `true` or `false`.

### Decimal payloads

A `decimal` field's payload value is a number read from
**its text** exactly (YAML scalars, and JSON, which every payload input
decodes keeping numbers as text: `0.1` is `0.1`, a whole number past
int64 is kept as decimal text), or a string of the wire format (`"10.50"`,
the pattern OpenAPI and JSON Schema write by default). A payload's
fractional numbers are exact decimals in the model too (a `number` field
converts them to the nearest double), so a number the type cannot hold
(more than 38 significant digits or places: `1e-400`, 45 places) is
refused where the payload is read (`model.bad_payload`, exit 2, on the
command line and over MCP; a load problem in a file), never rounded. Files are formatted as before: a
whole number is an integer however written (`25.0` is `25`), any other
written with its digits (`10.50` is `10.5`: the value is the number).
`2` and `2.0` in a decimal field are one rule case, as they are one value.

### Decimal results

`machine simulate` and `flow simulate` write a decimal value
(an object's field, a change's before and after) as a **string** of its
exact text (`"10.5"`, `"20"`), on the CLI and over MCP alike (a JSON
number loses digits in JavaScript); a decimal field accepts that string
back as a payload.

### Migration to exact decimals

The semantics change is deliberate, with this note; there
is no legacy-double setting.

- **Results that can change**: a rule, guard or effect that computes with
  decimals and compares for equality, or near a threshold, now gets the
  exact answer (`price * 3 == 0.3` with a price of `0.1` becomes true; a
  sum of cents equals its total). A tolerance (`math.abs(a - b) < 0.0001`)
  still works.
- **Expressions that stop type-checking** (`rule.type_error` for a rule
  or a guard, `machine.effect_type` for an effect: semantic errors, so writes
  go ahead; the message names the rewrite): equality between a decimal and
  a double or an int (`double(level) == d` becomes `decimal(level) == d`;
  `d in [1, 2]` becomes `d in [1.0, 2.0]`), and `/` or `%` with a decimal
  operand, a literal-only one beside a decimal included (`d > 2.0 / 3.0`:
  `decimals.divide(2, 3, 4)`). Nothing in `spec/`, the checkout example or
  the templates does either (checked by a grep of their expressions);
  hostile's R-045 and R-046 did (`double(level) == d`) and are rewritten.
- **A run-time error where there was a value**: a decimal under `dyn`
  compared with a double (above). A decimal field set past its scale by an
  effect now stops the event.
- **Expectations that changed, with their reason**: the type error message
  says `decimal` where it said `double` (`behaviour_rule_add_type_error`,
  `behaviour_rule_report_type_error`); simulations write decimals as
  strings (`behaviour_flow_simulate*`, `behaviour_machine_simulate*`, core's
  `TestWith_Ops`, `TestFlowSimulate_EffectsAndInstances`); `Money.amount`'s
  `scale: 2` changes the example's schemas (the pattern), its export, its
  file lines and the generation diffs that show them (`project_export*`,
  `project_delete_dry_run`, `project_validate_errors`, `gen_targets`,
  `gen_trace_file`, `check_gen_diff_stale`, `crud_object_mv_dry_run`,
  `crud_object_rm_needs_yes`, `project_edit_namespace_dry_run`, the TUI's
  `generate_blocked` frame); the tla target's checkout rules module is
  exact and trustworthy (`check_gen_check`, tla.md, *What changed in the
  fixtures*, as measured); the differential rows `d + 0.1 == 0.3` and `d *
  3.0 == 0.6` (`d` at scale 1, 0.2) flip from false to true in CEL and are
  exact in TLA+, the `double(n) == d` rows are `decimal(n) == d`, and the
  rules-domain fuzzer's corpus and seeds (`decimal(level) == d`) ran
  unchanged otherwise; `TestFieldExprType` (`decimal` is its own kind,
  `date` a midnight); payloads hold `decimal.Decimal`, not `float64`
  (`TestBehaviour_SavesAndLoadsBack`, `TestBehaviour_PayloadsReadStrictly`).

### Dates

A `date` field holds a UTC midnight only (`2024-02-29`): a
payload value with a time of day is refused, and an effect that would set
one errs. `datetime` is any instant; both are CEL timestamps, as before.

## Rule kinds

`rule list` reports every rule with a kind, computed, not
stored:

| Kind | What |
|---|---|
| `field` | a field's constraints, or an expression that reads one field |
| `cross_field` | an expression over several plain fields (`endDate > startDate`) |
| `invariant` | an expression that reaches into a list or an embedded object (a comprehension, `total.amount`); an aggregate's rule that does not type-check |
| `guard` | a transition's guard |

### Enforcement

Enforcement says how the generators can enforce a rule:

| Enforcement | Which rules | What a generator does |
|---|---|---|
| `native` | field constraints (with `enum` and `required`, which are already field options) | JSON Schema / OpenAPI keywords: `minimum`, `maximum`, `minLength`/`minItems`, `maxLength`/`maxItems`, `pattern`, `format` |
| `extension` | rules and guards with an expression | an `x-domainforge-rules` (or `x-domainforge-lifecycle`) extension carrying the CEL; only aware tools honour it |
| `docs` | rules in prose (no expression) | the message, as documentation; code must implement it |

The classification is a fixed table by what a rule is, not an analysis of
its expression: a CEL rule that happens to say `quantity >= 1` is still an
extension (write it as a field constraint to make it native).

## Flows

```yaml
# contexts/ordering/flows/place-order.yaml
name: PlaceOrder                       # an identifier; it names the file
description: A customer checks out and pays for the order.
requirements: [REQ-001, REQ-002]
steps:
  - command: PlaceOrder                # an identifier; it names the step
    actor: Customer                    # prose
    aggregate: Order                   # an object: Name, or Context.Name
    event: OrderPlaced                 # the event that results
    policy: When an order is placed, request payment for its total.
    failures:
      - when: The card is declined
        event: OrderCancelled          # optional event raised
        compensation: Cancel the order
meta:
  uri: df://com.example.checkout/ordering/flow:PlaceOrder#01JD…
  steps:
    PlaceOrder: df://com.example.checkout/ordering/flow:PlaceOrder/PlaceOrder#01JD…
  refs:
    Order: df://com.example.checkout/ordering/Order#01JD…
```

- **Steps reference real objects**: `aggregate`, `event` and failure
  `event`s resolve like field types (bare in the flow's context, else
  `Context.Name`), through `meta.refs`, and follow renames and moves. One
  that does not resolve is `flow.unknown_object` (error); one of the wrong
  kind (an event that is not an `event`) is `flow.wrong_kind` (warning).
- **A step is named by its command**; two steps with one command are
  `model.duplicate_name`. A step's `failures` are values, not elements.

### Instances and interruptions

A flow may name the instances its steps
drive, and what may cut it short at any step:

```yaml
# contexts/tooling/flows/rename-project.yaml
name: RenameProject
instances:
  - name: old                          # an identifier, unique in the flow
    aggregate: ProjectDirectory        # an object, like a step's aggregate
    start: Complete                    # optional: a state of its machine
    shared: true                       # optional: one aggregate every run drives
  - name: new
    aggregate: ProjectDirectory        # start left out: the initial state
    with: {conflicts: 0}               # optional: field values it starts with
  - name: rename
    aggregate: ProjectRename
steps:
  - command: MarkOld
    instances: [old, rename]           # instead of aggregate: (instance: for one)
    event: OldDirectoryMarked
    failures:
      - when: The old directory changed
        event: RenameAbandoned
        instance: rename               # optional: where its event goes
interruptions:
  - when: The tab closes               # what happens; it names the interruption
    event: TabClosed                   # optional: delivered as compensation
    instances: [old, new, rename]      # optional: where (default every instance)
    compensation: What is left is listed as incomplete
```

- **`instances`** is a list of `{name, aggregate, start, with, shared}`. `name` is an
  identifier unique in the flow (`model.bad_name`,
  `model.duplicate_name`: structural); `aggregate` is an object reference
  resolved like a step's (bare in the flow's context, else
  `Context.Name`, through `meta.refs`, following renames and moves:
  `flow.unknown_object`, `flow.wrong_kind` as for a step); `start`, when
  given, is a state of the aggregate's machine (`flow.unknown_state`,
  error, when it names none). When the aggregate has several machines,
  `start` is `Machine/State` (a bare state name is then
  `flow.unknown_state`); with one machine either form works, and a
  renamed state or machine rewrites it (apply too, for a machine or
  state the document renames by fragment); `machine add` of a second
  machine rewrites each bare `start` to `First/State` first (listed as
  `rewritten`). The other machines of that aggregate start in their
  initial states.
- **`with`** (optional) maps fields of the instance's aggregate to the
  values it starts with: plain YAML values, like a rule case's payload
  (keys written sorted). A key the object does not have is
  `flow.with_unknown_field`; the status field of one of its machines is
  `flow.with_status` (`start` says where it starts); a value that is not
  a valid value of its field, by the per-field check of
  [Checking an instance](#checking-an-instance) on that one key (its type,
  converted as payloads are: `25` is fine for a `decimal`; `scale`; `enum`
  by value, per element on a list; `min`, `max`, `min_length`,
  `max_length` and `pattern` as their CEL, exactly for an integer or a
  decimal; and inside an embedded value or a list element, every level,
  required and identity fields included), or a `with:` over the payload
  limits, is `flow.with_value`, one problem per key naming its first issue
  (and how many more: "N or more" past the 1000 issues one key lists).
  A key is never required: the fields `with:` leaves out start as any
  value of their type. But a value it gives is whole: a `Money` without
  its `currency` is no `Money`. Null is no value at any level. A
  constraint of a field that validate already reports as
  `rule.bad_constraint` (error: `min` on text, a pattern that is not RE2)
  is that problem's, not the value's: its `constraint` and
  `constraint_error` issues are left out. On a field with no such problem
  (an imported object's field, which this project's validate does not
  check), a constraint that does not compile, or that cannot be evaluated
  on the value (past CEL's cost limit), is `flow.with_value`. Without an
  expression checker (a write's structural validation) the constraints
  are not evaluated; the rest is. The constraints of every `with:` value
  in one validation are evaluated within one time budget of 30 s (the
  rule cases' `ValidateTimeout`, on its own clock, started at the first
  `with:` value). It fails closed: a value whose check the budget did not
  finish is a `flow.with_value` error, "its constraints were not checked:
  the validation time budget ran out", so `validate --check` and `gen`
  stop on it as on a value that does not fit. A value checked to the end
  is remembered with the rule cases' outcomes (an edit's before and after
  validations check it once and agree), and the unchecked error of one
  key is a problem of its own, so an edit reports it as new when it is.
  A literal effect is never cut by the budget (CEL's cost limit bounds
  it). A literal effect (one that reads nothing) is
  checked the same way (`machine.effect_type`,
  [Effects](#effects)). All three are errors (semantic). A key inside a
  value that its type does not declare (`{amout: 1}` in a `Money`) is
  `model.unknown_payload_key` (warning), as in a rule case, reported only
  for a key with no other issue. `machine simulate --flow --instance`
  starts from these values (`--object` overrides them key by key, at the
  top level: a field given there replaces the instance's whole value),
  and the `tla` target's flow module starts the instance's record there.
  Changing an instance's aggregate (`flow instance edit --aggregate`)
  drops the `with:` values that are not fields of the new one (or are its
  status fields), and `also_refs` says which (`changed`).
- **`shared`** (optional, `true`; absent is false) says the instance is
  one aggregate for every run of the flow when several runs are checked
  together (the `tla` target's `runs` setting, [What a flow
  means](#what-a-flow-means)): two tabs on one project directory. An unshared
  instance is each run's own. With one run (`flow simulate`, `machine
  simulate`, validate, and `runs: 1`) it changes nothing.
- **A step names its target by `aggregate:`, by `instance:` (one declared
  instance) or by `instances:` (a list of them)**, exactly one: two of
  them is `flow.bad_step` (error); none is `flow.bad_step` (warning: the
  step just completes, as before). A name `instances:` repeats is
  `flow.bad_step` (error); an empty `instances: []` is as if absent. A
  name that is no instance of the flow is `flow.unknown_instance` (error,
  at the field: `instance`, or `instances/<i>`). `instances: [x]` means
  what `instance: x` means; each is written as given (the commands write
  `instance:` for one name and `instances:` for several). A step,
  failure path or interruption names at most 64 instances, each name
  at most as long as any name (more is `model.bad_name`,
  structural: a write refuses it). A step with
  `aggregate:` only drives the **implicit instance** of that object: one
  per object (two steps naming the same aggregate, in any spelling that
  resolves to it, share it), starting in its machines' initial states.
  An implicit instance is never one of the declared ones, even one with
  the same name: a step that writes `aggregate: X` in a flow that declares
  instances of `X` drives a third `X` of its own, which is
  `flow.bad_step` (warning).
- **`interruptions`** is a list of `{when, event, instance, instances,
  compensation}`, the shape of a failure path, named by `when`
  (`flow.failure_space` warns of white space around it, as for a
  failure; `flow interruption add` refuses an empty or repeated one).
  Its `event` resolves like a failure's (`flow.unknown_object`,
  `flow.wrong_kind`).
- **Compensation targets.** A failure path and an interruption may name
  where their event goes: `instance:` (one declared instance) or
  `instances:` (several). Left out, a failure path's event goes to its
  step's instance (each of them, for a step with `instances:`; the
  implicit instance for a step with `aggregate:`) and an interruption's
  to every instance, as before. Both `instance:` and `instances:`, or a
  name repeated, is `flow.bad_target` (error); a name that is no instance
  of the flow is `flow.unknown_instance` (error, at
  `failures/<i>/instance`, `failures/<i>/instances/<j>`, or
  `interruptions/<i>/…` on the flow). Only declared instances can be
  named: to compensate an implicit one, declare it. A target with no
  event delivers nothing.
- **Instances and interruptions are values of the flow**, like a step's
  failures: they have no meta identity, are matched by `name` and `when`,
  and a present list in an apply document replaces the whole list.
  A flow that declares neither is written exactly as before. A step's
  `instances` in an apply document is like its `instance`: absent or
  null keeps it (null is absent, as everywhere in a document), `[]`
  clears it, a list replaces it (the document says
  every target field it means: naming two is `flow.bad_step`). Removing
  an instance (`flow instance rm`) leaves every step, failure path and
  interruption that names it (`flow.unknown_instance`) and lists them.

### Locks: `holds:` and `releases:`

Locks: `holds:` and `releases:` (REQ-044). A step may take the lock
of a `shared` instance for its run, as a tab takes a project's Web Lock:
while one run holds it, no other run's step, failure path or interruption
reaches that instance.

```yaml
# contexts/tooling/flows/rename-project.yaml
steps:
  - command: TakeLocks
    instances: [rename, old]
    holds: [old]                       # this run holds old's lock from here
    event: LocksTaken
    failures:
      - when: Another tab holds the old lock, the name is taken or the project changed
        event: RenameRefused
        instance: rename
  - command: RemoveOld
    instances: [old, rename]
    event: DirectoryRemoved
    # releases: [old] would let it go here; left out, it goes when the run ends
```

- **`holds`** and **`releases`** (optional) are lists of declared
  instances' names on a step, written only when present (`holds: [old]`,
  never a single-name form), after `instances`. A held instance need not
  be one of the step's targets: a step may take a lock and deliver
  elsewhere, or drive nothing at all (no `flow.bad_step` warning for a
  step that only names locks). They are values of the step, like
  `instances`: in an apply document absent or null keeps them, `[]`
  clears, a list replaces; at most 64 names, each at most as long as any
  name (`model.bad_name`, structural); renaming an instance rewrites
  them (the step is listed as rewritten), and `flow instance rm` leaves
  them (`flow.unknown_instance`, the step listed). The commands are `flow
  step add|edit --holds old,new --releases old` (comma-separated; `''`
  clears; a name twice is `flow.bad_lock`, exit 2), CLI only (agents use
  `model_apply`). `flow show` lists them per step; the TUI's and the
  playground's Flows show them read-only on the step's row and card.
- **A held instance** is one some step of the flow `holds` and that is
  `shared`. Only these have a lock; every other instance, and every flow
  without `holds`, means exactly what it meant before.
- **Who is refused.** A run's step that names a held instance (as a
  target, in `holds` or in `releases`) while another run holds its lock
  is **blocked**, whether or not the step itself says `holds`: it takes a
  failure path (any) and ends `failed`, else the run is `stuck`. A step
  that just completes (no event, no machine, no target) is no exception:
  it still tests the lock, and takes what it holds. It never waits (a
  lock asked for `ifAvailable`). The lock test and the machines' taking
  of the event are one, all or none: a step that holds takes its locks
  only when it succeeds, and a blocked one takes nothing. A lock that is
  free or this run's own refuses nothing, so holding and releasing an
  instance the step does not target says "this step needs it free".
- **What reaches a held instance.** A failure path's or an interruption's
  compensation (its named targets or its defaults) is delivered to a held
  instance only when the lock is free or this run's: while another run
  holds it, that target is skipped, as a machine that cannot take the
  event stays where it is. A tab that closes without the lock leaves the
  other tab's directory alone. **This is the one rule that removes
  behaviour**: declaring `holds` asserts that every writer of that
  instance respects the lock. It is an assumption the model makes (the
  worker's OPFS writes all run under the lock), not a fact any check
  proves, and the generated module's header says so.
- **Release.** A step's `releases` lets go after the step succeeds.
  Every lock a run holds goes when the run ends: `done`, `failed` (after
  its compensation is delivered) and `interrupted` (after the
  interruption's compensation is delivered, which reaches what the run
  held). A `stuck` run keeps its locks: a hung tab keeps holding, and
  what that blocks in another run is part of the finding. No run ever
  releases another run's lock.
- **No deadlock.** Two locks taken in opposite orders cannot deadlock:
  nothing waits, so each run that finds a lock held fails (its failure
  path) or is stuck, and either is what the check reports. A waiting hold
  (a queued request, the worker's `wait()`) is not modelled (backlog).
- **One run** (`flow simulate`, `machine simulate --flow`, validate,
  `runs: 1`): a lock is never contended, so `holds` changes no outcome;
  `flow simulate --held INSTANCE` ([below](#analysis-and-simulation))
  stands in for the other run.

spec/'s `RenameProject` and `DeleteProject` use them: `TakeLocks` says
`holds: [old]` (`LocksTaken` lost `oldLockFree`; the rename's guard is
`event.nameFree && event.sameIdent`), and `StartRemoval` says `holds:
[dir]` (`RemovalStarted` lost `lockHeld`). While a tab holds `old`, only
its own `MarkOld` moves it out of `Complete` (the other tab's steps on
it are refused, its `TabClosed` skips it), so the holder's `MarkOld` and
`RemoveOld` find it `Complete` and then `RenamedAway`, and a second tab
is refused at `TakeLocks`, by the lock or, once the first has ended,
because `old` is no longer `Complete`. This is the worker's rename
(web/worker.js `rename`, docs/specs/OpfsProjects.tla `RenameStep`): the
old lock is taken `ifAvailable` (`take`, `takeOld`) and refused without a
write when another tab holds it, held to the `finally` (`adopt`), and a
closing tab lets go of only its own locks (`Crash`). What the model
leaves out: a tab that has the project open writable holds the lock
before the rename starts (the model takes it at `TakeLocks`, a superset
of the orders); the new name's lock (`claim`) stays in `nameFree`, since
`new` is each run's own, so two tabs renaming to the same new name are
out of scope; and the old marker's failed write (`MarkCanFail`, a
warning in the worker, which leaves `old` `Complete` for a second tab)
has no path, so "two tabs never both rename" is the model's, not the
worker's.

## What a flow means

A flow is one run of a use case over its
instances: each declared instance, and one implicit instance of each
object its steps name as `aggregate` (every step that names `Order` names
the same order). The rules below are what generated specifications (the
`tla` target, [tla.md](tla.md)), `flow simulate` (one
run of them with concrete payloads, [below](#analysis-and-simulation)),
`machine simulate --flow` and validate's `flow.failure_unreachable` read;
validate checks nothing else of a flow against machines.

- **Steps run in declared order, one at a time.** Each instance starts
  in its `start` state, or, without one (and always for an implicit
  instance), in its machines' initial state (each one of them, when a
  machine has several: every start is explored).
- **A step's `event` is delivered to the machines of the step's
  instance, and only to those**: no other instance's machine reacts, even
  one of the same object, nor any other object's, even one with a
  transition on that event. When the instance's aggregate has no machine
  or does not resolve, the instance is unknown, or the step has no event
  or one that does not resolve, the step just completes.
- **A step with `instances:` delivers one event, with one payload, to
  each of them at once**: each instance takes it by the rules below from
  the values before the step (an instance's guards and effects read only
  its own fields and the event, so no order among them could matter),
  and the step succeeds only when every one of them takes it, all or
  none, as the machines of one instance do: if any is blocked, none
  moves and the step is blocked. An instance among them whose aggregate
  has no machine or does not resolve, or that is unknown, is left out;
  when every one is, the step just completes.
- **The step succeeds when the aggregate's machine takes the event**: some
  transition of that machine from its current state on that event whose
  guard holds; the machine moves to that transition's `to`. Any such
  transition may fire (generated specifications explore each one; `machine
  simulate` fires the first, and `validate` warns when two can fire
  together, `machine.overlapping_guards`). **A guard that errs** (it reads
  a field the value leaves out, say) stops the whole event, as in `machine
  simulate`: neither its transition nor any after it in declaration order
  fires, so when no earlier one fired the step is blocked. An effect of a
  transition whose guard holds that errs does the same. An aggregate with several
  machines: each machine that has a transition on the event anywhere must
  take it now, and they move together; a machine with no transition on the
  event ignores it. When none of its machines has a transition on the
  event at all, the step is blocked.
- **Otherwise the step is blocked.** With failure paths, the flow takes one
  of them (any: each is explored) and ends `failed`. A failure path that
  names an `event` delivers it, as compensation, to its targets: the
  instances it names (`instance:`, `instances:`), else the step's own
  (every one of a step with `instances:`). One payload goes to all of
  them, and each machine of each target moves on its own, by the rule
  above; a machine that cannot take it stays where it is. With no failure
  path, the flow is `stuck`: a dead end that can be reached.
- **An interruption may happen at any point before the flow ends**
  (before any step, between two, or instead of the next): while the flow
  has not ended `done`, `failed`, `stuck` or `interrupted`, any of its
  interruptions may happen in place of the next step. Its `event`, if
  any, is delivered as compensation to the instances it names, else to
  every instance: one payload, and each machine that can take it moves
  on its own (by the rules above), one that cannot stays where it is.
  The flow then ends `interrupted`. So a tab closing at any step is one
  interruption, not a guard on every event and a failure path on every
  step.
- **The flow ends `done` after its last step succeeds.** A flow without
  steps is `done` at once.
- **Payloads are unconstrained**: an event's fields, and the aggregate's
  own fields that guards and effects read, may hold any value of their
  type (within the bounds a check is run with) when the flow starts,
  except those the instance's `with:` sets. A transition changes its
  machine's state and the fields its `effects` set (per instance: an
  effect on one instance's transition never changes another instance's
  fields), evaluated on the values before it fires; every other field
  keeps its value for the rest of the flow, so a later step's guards read
  what earlier effects wrote. When several machines of the instance take
  the event, each one's fired transition applies its effects, all from
  the values before the event. An effect that errs stops the event like
  an erring guard (below).
- **A field that is not `required` (nor an identity) may be absent** from
  an event's payload or an object. Reading an absent field is an error in
  CEL: a guard that errs stops the event (above), and a rule that errs
  fails, as in `machine simulate` and `rule test`. A check that cannot
  know whether the field is there treats the read as every outcome: true,
  false or an error. Once an effect has set it (or `with:` started it),
  it is there for the rest of the flow (nothing removes a field).
- **Several runs** (the `tla` target's `runs` setting, [tla.md](tla.md);
  one run everywhere else): N runs of the flow at once, interleaved one
  step at a time. Each run has its own place in the steps and its own
  copy of every instance that is not `shared` (declared or implicit,
  starting where the flow starts it); a `shared` instance is one
  aggregate every run's steps, failure paths and interruptions drive (two
  tabs on one directory: what one run's step changes, the other's next
  step reads). At each point any run that has not ended may take its next
  step, or one of its interruptions may happen, by the rules above for
  that run alone; an interruption of a run delivers to that run's
  instances (its own copies and the shared ones, or the ones it names).
  Each run ends on its own (`done`, `failed`, `stuck`, `interrupted`);
  `stuck` in any run is the dead end the check looks for. Runs are copies
  of one another, so whatever one run can do another can.
- **Locks** (`holds:`, [above](#locks-holds-and-releases)): each held
  instance's lock is free or one run's. A run's step that names it while
  another run holds it is blocked; a compensation skips it while another
  run holds it; a step that holds takes it when it succeeds; a run's
  `releases`, and its end (`done`, `failed`, `interrupted`, never
  `stuck`), let go of the run's own locks only.

### A failure path no guard can take

A failure path no guard can take (`flow.failure_unreachable`,
warning, at the step's URI). A step's failure paths are taken only when
its delivery is blocked; validate warns when it provably never is, so a
failure path that is prose, which no generated check ever explores,
shows. It warns only when every part of this holds, and stays silent
whenever any part cannot be settled exactly:

1. the step has failure paths, and its instance (declared or implicit)
   and its aggregate resolve, as does its event when it has one;
2. the step just completes (the aggregate has no machine, or the step no
   event), or:
3. no transition that takes the step's event (from any state of the
   instance's machines) has a guard or effects (an effect can err), and
   at least one of its machines has a transition on the event; and
4. every combination of states the instance's machines can be in when
   the step runs has, for each machine with a transition on the event, a
   transition from its state on the event. The combinations are worked
   out from the instance's start (its `start`, else its machines'
   initial states; a machine with no initial state, or a `start` that
   names no state of it, such as a bare `start` on an object with two
   machines, settles nothing)
   through each earlier step on the same instance, firing only the
   transitions that take that step's event (each one that can, when
   several can: all of them are explored): if any of those has a guard
   or effects,
   or the combinations pass 4096 (checked as each machine's moves are
   added, never after), nothing is settled; a step after which no step
   on the same instance has failure paths moves nothing. A combination an earlier
   step cannot take from is dropped (the flow ends there and never
   reaches this step); when none is left, the step is never reached and
   nothing is said.

A step with `instances:` warns only when each of its instances whose
aggregate has a machine passes 1 to 4 on its own (any one that could be
blocked blocks the step); each instance's combinations follow every
step that names it, alone or in a list. A name that is no instance of
the flow, or a step that names two targets, settles nothing; nor does a
step that names a `shared` instance (another run may move it between
any two steps), nor one that names a held instance in `holds` or
`releases` (another run's lock may block it), even one that just
completes.
Interruptions, compensations and other instances' steps never change an
instance's state before a step in one run (an interruption or a failure
ends the flow), so they play no part; another run can change a shared
instance's, which is why a step on one settles nothing. The warning is about the model as written: a failure that names a
real condition no guard expresses (a declined card the model has no
field for) warns, and the fix is a guard that says when the step is
blocked, or a field the guard can read.

The checkout example's `PlaceOrder` flow, read this way: it declares
two instances, `order` (an `Order`) and `payment` (a
`Payments.Payment`). `PlaceOrder`, on `order`, delivers `OrderPlaced`,
which takes the order from `Draft` to `Placed` only when `size(lines) >
0`, so its failure path ("The order has no lines") is taken when the
guard fails. `CapturePayment`, on `instances: [payment, order]`,
delivers one `PaymentReceived` to both: the payment is captured
(`Pending` to `Captured`) only when `event.amount == amount` and the
order paid (`Placed` to `Paid`) only when `event.amount == total`, all
or none, so one payment is what both see. When either does not hold the
step is blocked and its failure path ("The amount received is not the
payment's amount or the order's total") delivers
`Payments.PaymentDeclined` to `instances: [order, payment]`: the payment
moves to `Declined` and the order to `Cancelled`, and the flow ends
`failed`. Every failure path can be taken, so the example validates
with no `flow.failure_unreachable`.

## Identity, URIs and references

Machines, states, transitions, rules, flows and steps have ULIDs like every
other element. Their URIs mark their kind so no path is mistaken for a
field's or an object's (identifiers cannot hold `:`):

```
df://ns/ordering/Order/machine:lifecycle#ULID                  a machine
df://ns/ordering/Order/machine:lifecycle/Draft#ULID            a state
df://ns/ordering/Order/machine:lifecycle/Draft:OrderPlaced:Placed#ULID
                                                               a transition
df://ns/ordering/Order/rule:R-001#ULID                         a rule
df://ns/ordering/flow:PlaceOrder#ULID                          a flow
df://ns/ordering/flow:PlaceOrder/PlaceOrder#ULID               a step
```

On the command line and over MCP (`rm`, `rename` and the commands below):

| Reference | Names |
|---|---|
| `Ordering.Order#lifecycle`, `machine:Ordering.Order#lifecycle` | a machine; `machine:Ordering.Order` and, in the machine commands, a bare `Ordering.Order` mean `#lifecycle` |
| `Ordering.Order#lifecycle/Draft` | a state |
| `Ordering.Order#lifecycle/Draft:OrderPlaced:Placed` | a transition; `Draft:Placed` or `Draft:OrderPlaced` when that is unique |
| `R-001`, `rule:R-001` | a rule |
| `Ordering.PlaceOrder`, `flow:Ordering.PlaceOrder`, a bare `PlaceOrder` if unique | a flow |
| `Ordering.PlaceOrder/PlaceOrder` | a step |

`#` needs no quoting mid-word in a POSIX shell; `:` none at all.

### Removal and renames

Removal and renames follow the general rules: removing a state leaves
the transitions that name it (`machine.unknown_state`) and the instances
that start in it (`flow.unknown_state`), removing an event or aggregate
object leaves the transitions, steps, instances and interruptions that
name it (`machine.unknown_event`, `flow.unknown_object`), and `also`
lists them. Renaming a state or a machine rewrites the `start` of every
instance of its object that names it.
Renaming or removing a field does not rewrite rule or guard expressions
(CEL text is kept as written): they are reported (`rule.type_error`) and
listed in `also`, wherever they are: the field's own object, objects that
embed it (`Order`'s rules read `total.amount`, a `Money` field), and guards
of transitions its object fires (`event.amount`). Removing a machine's
status field lists the machine too. A transition has no name of its own: change its states or
event instead.

## Analysis and simulation

`machine analyze` (and `validate`) check each machine:

- exactly one initial state (`machine.no_initial`, `machine.multiple_initial`: errors);
- every transition names states of the machine (`machine.unknown_state`:
  error) and an event object (`machine.unknown_event`: error;
  `machine.not_an_event`: warning; the edit commands refuse both, and a
  name that is not an identifier or `Context.Event`, before writing:
  docs/contract.md, Machines, rules, flows; `apply` refuses only the
  malformed name and reports the others: apply and export above);
- the machine is bound to a field the object has (`machine.unknown_field`:
  error) whose enum matches the states (`machine.state_mismatch`: warning);
- every state is reachable from the initial one (`machine.unreachable_state`:
  warning), every non-terminal state has a way out to another state
  (`machine.dead_end`: warning; a transition back to itself is not one) and
  no terminal one does (`machine.terminal_exit`: warning);
- no two transitions from one state on one event can both fire
  (`machine.overlapping_guards`: warning). Only provable overlap is
  reported: one of them has no guard, or both have the same guard (ignoring
  only surrounding space: inside a string literal space matters). Guards
  that might overlap are not, since deciding that is undecidable in
  general;
- a machine on something other than an aggregate or entity is
  `machine.wrong_kind` (warning).

Structural problems that are not errors are warnings because a lifecycle is
built up a state at a time; the errors are what a generator could not emit.

`machine simulate` steps a machine through events: from `--from` (default
the initial state), with the object's payload (`--object`, whose status
field is set to each state as it goes) and each event's payload
(`--event Name=PAYLOAD`): each `--event` carries its own, so the same
event given twice is evaluated on each payload in turn (a short payment
blocked, then the full one taken). Each event's payload, and the
interruption's, converts to its event's fields before anything runs (a
value that does not is `model.bad_value`, exit 2; a key the event does
not declare, `model.unknown_payload_key`, a warning). For each event every transition from the current
state on it is a candidate, in order, with its guard's result (`pass`,
`fail`, or `error` when it cannot be evaluated); the first that passes
fires. A guard that cannot be evaluated stops the event there (`blocked`:
a later transition firing in its place would hide the fault). An event no
transition takes from the state is `rejected`; one that is no event
object and fires no transition at all is `unknown`; one whose guards all
fail is `blocked`. None of these change the state; each is an info problem
(`machine.event_rejected`, `machine.event_unknown`,
`machine.event_blocked`). A simulation takes at most 1000 events and ten
seconds in all (`model.too_large`, exit 2); the object's payload is
converted once, then changes from step to step: its status field is set
to each state, and a fired transition's effects set their fields.

### Every machine of the object takes the event

As in a flow ([What a
flow means](#what-a-flow-means)), an event is delivered to every machine of the
object, each starting in its initial state (or, with `--flow --instance`,
the instance's `start` for it): each machine with a transition on the
event must take it, and they move together; when one of them cannot (no
transition from its state, no guard passed, an error), none moves and the
step is `blocked`, its note naming that machine. The output follows the
machine asked for; a step's `others` lists what each other machine with a
transition on the event did. Effects of every fired transition are
evaluated on the object before the event and set at once
(`machine.effect_conflict` keeps two machines from setting one field).

### Effects in a simulation

The candidate that fires has its effects
evaluated on the object before the event (its guard passed on the same
values), and the step lists what its effects changed, in `changes`: each
value that differs, by path, with its value before and after
(`total.amount: 10 → 15` for an embedded object's field; a list or a
scalar is one change), in field order. Values are written as payloads are
(an RFC 3339 timestamp, a `1h30m` duration), so the final object can be
given back as `--object`. A value whose JSON is over 256 bytes is cut and
shown as text ending `… (truncated: N bytes)`, marked `truncated`; once a
run's changes pass 64 KiB no more are listed and the output says so
(`changes_cut`, `note`), in the CLI and over MCP alike. An effect that
errs makes the candidate's result `error` (`error` says which effect and
why) and the step `blocked`, like a guard that cannot be evaluated:
nothing changes and no later transition is tried; an object the effects
would grow past the payload limits blocks the step too.

### Rules in a simulation

The object's rules with an expression are
evaluated on the starting object first: those that fail or cannot be
evaluated there are `start_rules`, the baseline. After each step that
changes a field a rule reads, it is evaluated again, and the step's
`rules` lists only the rules whose result changed (`was` → `result`: a
rule that now fails, cannot be evaluated, or holds again); each rule that
comes to fail or err is said once as an info problem
(`machine.rule_failed`): a report, never a stop. A rule that reads a field
the object leaves out is not evaluated: it is listed in `unchecked` with
the fields it misses, and one info problem says how many
(`machine.rule_unchecked`, "N rules not checked: the object leaves out
…"). The output's `object` is the object at the end (the status fields
included). In a flow with `--instance`, the instance's `with:` values are
the starting object, under the `--object` payload, which wins key by key
at the top level (a `total` given in `--object` replaces the instance's
whole `total`).

### Simulating in a flow

In a flow (`--flow FLOW`): the machine starts where that flow starts
it, unless `--from` says otherwise: in the `start` of the instance
`--instance NAME` names (it must be an instance of the machine's object;
a `start` naming another machine of it leaves this one in its initial
state), or, without `--instance`, in the initial state (the implicit
instance). `--interrupt WHEN` (it needs `--flow`) then names one of the
flow's interruptions (by its `when`: exact first, then trimmed, then its
number): after the events, its event, if any, is delivered as
compensation by the same rules (output `interruption`: its `when`, its
event and that step; a machine that cannot take it stays), and the run
ends interrupted (`interrupted: true`). An interruption without an event
changes no state, and neither does one that names other instances
(`instance:`, `instances:`; the implicit instance is never one): its
`note` says so, and `--interrupt-payload` is then `model.bad_value`. Without `--flow` the output is as before. The flow
gives only the instance's start and the interruption: the events are the
`--event`s given, never the flow's steps (a run that does not follow the
steps is not refused). `flow simulate` follows them.

### Running a flow

Running a flow (`flow simulate FLOW`; over MCP, `machine_simulate`
with `flow` and no `machine`, its output in `run`): one run of the flow by
[What a flow means](#what-a-flow-means), with concrete payloads, through the
simulator `machine simulate` uses (so an event does the same in both:
the instance's machines take it together, the first transition whose
guard passes fires, a guard or effect that errs stops the event (an effect giving a NaN or an infinity errs, in a step and in a compensation alike), effects
apply at once from the values before, rules are reported as they
change). Read-only.

- **Instances.** The run drives the flow's declared instances, in order,
  then one implicit instance per object its steps name as `aggregate`,
  named by the object's qualified name (`Ordering.Order`, which no
  declared instance can be called). Each starts where the flow starts it
  (its `start`, else its machines' initial states; a machine with no
  initial state never moves) with its `with:` values. `--object
  INSTANCE=PAYLOAD` (repeatable; JSON or YAML) gives an instance's
  starting object, over its `with:` values key by key at the top level
  (as `machine simulate --instance`); `INSTANCE` is a declared instance's
  name, else an object a step names as `aggregate` (as the step spells
  it, or `Context.Name`) for its implicit instance; `Context.Name` always
  means the implicit instance, so a declared instance named like an
  object never hides it (the TUI and the playground use that key). A key
  that names no instance of the run is `model.not_found` (exit 3, listing
  them). Fields
  left out are absent: a guard that reads one errs, which blocks.
- **Steps run in order.** `--payload STEP=PAYLOAD` (repeatable; `STEP` the
  step's command, or its number, 1 the first) is the step's event payload
  (empty when not given). Every payload (a step's, a failure path's, the
  interruption's) is converted to its event's field types before anything
  runs: a value that does not convert is `model.bad_value` (exit 2), and
  a key the event does not declare is `model.unknown_payload_key` (a
  warning), as for an object. A step's event goes to its instance's machines,
  spelt as the instance's object reads it (`PaymentReceived` in Ordering
  is `Ordering.PaymentReceived` to `Payments.Payment`): the step is
  `fired` when they take it, `completed` when it drives nothing (no
  instance, an aggregate with no machine or that does not resolve, no
  event, an event that does not resolve) and `blocked` otherwise
  (no machine of the instance has a transition on the event, a guard
  failed or erred, one machine cannot take it while another could). A
  step with `instances:` delivers its one payload to each of them, from
  the objects before the step, and fires only when every one takes it:
  its `instances` lists each instance's `machines`, `changes`, `rules`
  and `note` in the step's order (a step with one instance has none),
  and its own `instance`, `machines`, `changes` and `rules` are the
  first's; when
  one is blocked none of them moves (each one that could have taken it
  is reported `blocked`, its note naming the instance that could not).
- **A blocked step** takes a failure path and the flow ends `failed`:
  its first, or the one `--failure STEP=WHEN` names (its `when`, exact
  first then trimmed, else its number). Its event, if any, goes as
  compensation to the failure path's targets (`instance:`,
  `instances:`, in the order named), else to the step's instances, with
  the payload `--failure-payload STEP=PAYLOAD` gives (empty when not
  given; a failure path with no event takes none, `model.bad_value`):
  each machine that can take it moves on its own, one that cannot stays
  (a guard that reads a field the payload leaves out errs, so its
  machine stays). With several targets, the failure's `deliveries` list
  what it did to each (`delivery` is the first, as with one). A blocked step with no
  failure path ends the flow `stuck`.
- **Locks.** With one run a lock is never contended: each step reports
  the instances the run holds after it (`holding`, absent when none),
  and the run's end lets go of them. `--held INSTANCE` (repeatable; over
  MCP `held`) says another run holds that lock throughout: a step that
  names it is `blocked` (`locked` names the instance, the note says the
  lock is another run's) and takes a failure path as above, whose
  compensation, like an interruption's, skips that instance (its
  delivery says `skipped: locked`, with no machines; an interruption
  lists it only when a machine of the instance has a transition on the
  event, as it lists an unlocked delivery). A name that is no
  declared instance is `model.not_found` (exit 3, listing them); a
  declared one with no lock (no step holds it, or it is not shared) is
  `model.bad_value` (exit 2). So the refusal a lock causes can be run and
  `--expect`ed (`--held old --expect failed@TakeLocks`).
- **An interruption** (`--interrupt WHEN`, matched as `machine simulate`
  matches it, with `--interrupt-at STEP`, the step whose place it takes:
  its command or number, 1 before the first step; and `--interrupt-payload`
  for its event) happens instead of that step: its event, if any, goes to
  the instances it names, else every instance, as compensation (each
  machine on its own), and the flow ends `interrupted`. A run that ends before that step (failed or stuck)
  never reaches it, and its `note` says so. A flow ends `done` after its
  last step, so no interruption follows it.
- **Output**: `instances` (each with its machines' start states and the
  rules that fail on its starting object), `steps` (each with its
  `outcome`, the `machines` that have a transition on its event with
  their candidates and guards, its `changes` and `rules`, a `note`, and
  for a blocked step the `failure` path taken with what its event did),
  the `interruption`, `end` (`done`, `failed`, `stuck` or
  `interrupted`), `at` and `at_step` (the step it ended at), and `final`:
  each instance's machines' states, object and unchecked rules (an
  instance whose aggregate does not resolve has no `object`; once the
  final objects pass 64 KiB in all, each later one is cut like a change's
  value, marked `truncated`, and `note` says so). Info problems:
  `flow.step_blocked` per blocked step, `machine.rule_failed` once per
  instance and rule, `machine.rule_unchecked` per instance, and
  `flow.input_ignored` per input the run did not use (an object for an
  instance whose aggregate does not resolve, a payload for a step that
  just completes, a failure path or its payload for a step that was not
  blocked).
- **One run.** A run is one run of the flow: `shared` changes nothing
  in it, and runs interleaved together are the `tla` target's (`runs`),
  which explores every interleaving rather than one.
- **A run reports; `--check` or `--expect` makes it a check.** It exits 0 whatever
  its end, as `machine simulate` does. `--check` alone expects `done`; `--expect END` (`done`, `failed`,
  `stuck` or `interrupted`), or `END@STEP` (`failed@2`,
  `stuck@CapturePayment`) for the step it ends at (given but blank is
  `model.bad_value`, never "no check"), fails with
  `flow.unexpected_end` (exit 1) when the run ends otherwise (docs/contract.md,
  Checks): a scenario test for CI, one line per path.
- **Limits** are `machine simulate`'s: each payload and object 64 KiB,
  1024 items, 32 levels (`model.too_large`, exit 2); at most 1000 of each
  repeatable input; a flow of more than 1000 steps or 1000 declared
  instances is not run (`model.too_large`); ten seconds and 64 KiB of listed changes for the
  whole run, across its instances, compensations included (a deadline
  that passes delivering one is `model.too_large` too; a run its caller
  cancels is `run.cancelled`, as any command). A payload or object given twice for
  one step or instance, a payload for a step with no event, or a value
  that does not convert to its field's type is `model.bad_value` (exit
  2).

The checkout example, one run per end (`examples/checkout`; the
`scripts/checkout.sh` gate runs them):

```sh
O='order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}'
P='payment={"amount": {"amount": 10, "currency": "EUR"}}'
TEN='{"amount": {"amount": 10, "currency": "EUR"}}'
NINE='{"amount": {"amount": 9, "currency": "EUR"}}'
domainforge flow simulate PlaceOrder --object "$O" --object "$P" --payload "CapturePayment=$TEN" --expect done
domainforge flow simulate PlaceOrder --object 'order={"lines": []}' --expect failed@PlaceOrder
domainforge flow simulate PlaceOrder --object "$O" --object "$P" --payload "CapturePayment=$NINE" --expect failed@CapturePayment
domainforge flow simulate PlaceOrder --object "$O" --object 'payment={"amount": {"amount": 9, "currency": "EUR"}}' --payload "CapturePayment=$TEN" --expect failed@CapturePayment
```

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
| `checkObject(object, state)`'s `rules` | the simulator's rule baseline (`evalRule`): [Rules in a simulation](#rules-in-a-simulation) |
| `checkObject(object, state)`'s `fields` | `model.CheckInstance`, and `object check OBJECT --payload P` ([Checking an instance](#checking-an-instance)) |
| `schemas[object]["~standard"].validate(state)` (TypeScript only) | `checkObject`'s, projected: no issues exactly when it is `ok`, each field issue and each failing, erring or unsupported rule of severity error an issue ([generation.md, Standard Schema](generation.md#standard-schema)) |
| `step`, `simulate` | `model.Simulate` ([Analysis and simulation](#analysis-and-simulation)) |
| `runFlow` | `model.RunFlow` ([Running a flow](#running-a-flow); [Flows outside DomainForge](#flows-outside-domainforge)) |

What is compared with DomainForge is a value, or the fact that the call
erred; never an error's text. Error kinds (below) are compared between the
two runtimes only.

### Payload values

A payload (a state, an event's payload, a rule case) is converted as
`model.Check.Bind` converts it ([CEL](#cel), *Payload values are
converted in the model*):

1. **Read.** JSON or YAML decodes to strings, booleans, null, lists,
   mappings (keys are strings) and numbers. A whole number that fits int64
   is an int however written (`25.0` is `25`); any other number is an
   exact decimal from its text (`0.1` is 0.1; a whole number past int64 is
   a decimal); one past 38 digits or places is refused where it is read
   ([Decimal payloads](#decimal-payloads)). A lone surrogate in a JSON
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
   field are `unchecked` ([Checking an instance](#checking-an-instance)). **Top-level keys the object does not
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
   instance](#checking-an-instance)) nor an effect's result.

### Expressions

Rules, guards and effects are CEL, checked as [CEL](#cel) and
[Exact decimals](#exact-decimals) say; at run time:

- **Variables.** A rule reads its object's fields by name and the bound
  payload as `self`; a guard and an effect read `event` too ([CEL](#cel)).
  A field called `self` or `event` shadows the variable (the field wins;
  the `eval` target refuses such a model, from E0b). An absent top-level
  field is no variable: reading it errs ("no such attribute"). `self.f`
  with `f` absent errs ("no such key"), as does a missing key of any
  mapping and a field of an embedded object the payload leaves out.
  `has(x.f)` tests a key's presence: `false` on a mapping without it or
  on a null, and an error when `x` itself is absent.
- **Errors are values** until something decides the result:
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
- **Comprehensions.** `all`, `exists`, `exists_one`, `map` (both forms),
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
- **Ranges that are mappings.** `all`, `exists` and `exists_one` over a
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
- **Integers** (`int`, int64; `uint`, uint64): `+`, `-`, `*`, unary `-`
  and the conversions err on overflow (`-(-9223372036854775808)` too, and
  `uint` below zero); `/` and `%` by zero err, `/` truncates toward zero,
  and `%` takes the dividend's sign. `int(x)` of a double truncates toward
  zero and errs unless −2^63 < x < 2^63 (so exactly −2^63 errs, as do NaN
  and ±Inf); `uint(x)` of a double errs for any x < 0 (−0.5 too) and from
  2^64; `int(s)` of a string reads base 10 with an optional sign and no
  spaces.
- **Doubles** are IEEE 754 binary64: `/` by zero is ±Inf or NaN (no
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
- **Mixed numbers** (CEL's cross-type numeric comparisons, cel-go's
  `compareDoubleInt` and its kin). An int and a uint compare exactly. An
  int or a uint beside a double: a double below the int's range (or below
  0 for a uint) is less, one above it is greater, and otherwise **the int
  converts to the nearest double** and the doubles compare. So with `x` a
  double holding 2^53, `9007199254740993 > x` is `false`. (A literal such
  as `9007199254740992.0` that meets no double is a decimal, and exact:
  [Decision table](#decision-table).) `==` across them (under `dyn`,
  where the checker lets it through) is the same comparison being 0, and
  `false` beside NaN.
- **Equality** comes in two kinds, chosen when the expression is checked:
  - **CEL's own**, wherever no decimal and no `dyn` reaches the operator:
    values of one type compare by value; lists compare by size then
    element by element; mappings by size then key by key (a key missing
    on the other side is `false`); `null` equals only `null`; NaN equals
    nothing.
  - **DomainForge's decimal equality** (`@dec.eq`, `@dec.ne`), wherever
    a decimal or a `dyn` value reaches `==`, `!=` or `in` ([How decimals
    are checked](#how-decimals-are-checked)): a decimal equals a decimal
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
    table](#decision-table)).
- **Decimals** (`internal/decimal`, written again in each runtime, on
  Go's `math/big` and TypeScript's `bigint`): a decimal is an exact
  `c × 10^-p`, kept canonical (no exponent, no trailing zeros, no `-0`),
  of at most 38 significant digits and 38 places. Every result is
  normalised first and then held to those limits: past either it errs
  (`scale`), never rounded (`0.5 * 0.2` is `0.1`, one place;
  `decimal('99999999999999999999999999999999999999') + 1` errs).
  - **Literals.** Which fractional literals are decimals is the checker's
    decision ([Decision table](#decision-table)), never the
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
- **Timestamps and durations** (cel-go v0.33.2's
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
    effect's other value is refused ([Dates](#dates)).
- **Strings** are sequences of Unicode code points: `<` and the other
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
    ([CEL](#cel), Limits), so no bundle has them.
- **Regular expressions.** `s.matches(p)` and `matches(s, p)` are Go's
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
- **The math extension** (`ext/math.go`):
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
- **The lists extension** (`ext/lists.go`; `lists.range` does not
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
- **Overloads over lists, by their first element.** Where a call's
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
- **Lists**: an index out of range, or negative, errs; `+` concatenates.
  **Mappings**: a missing key errs; `in` tests keys. The order a mapping
  iterates in is not defined in cel-go: an expression whose result could
  depend on it (`map` or `filter` over a mapping, the only ways CEL here
  has to build a list from its keys) is refused by the evaluator
  (`unsupported`), never given a second order ([Ranges that are
  mappings](#expressions), above).
- **`<list>.sum()`** of ints or doubles starts from `0` (or `0.0`) and
  adds each element in order with the type's `+`: an int sum errs on
  overflow, an empty list is `0` or `0.0` by its element type,
  `[-0.0].sum()` is +0.0 (`0.0 + -0.0`), and a null element errs
  (`no_overload`). The decimal sum (`list_decimal_sum`) is in
  [Decimals](#expressions).
- **Rule results.** A rule's expression is `pass` when it gives `true`,
  `fail` when `false`, and `error` when it errs or gives anything else.
  Through `rule test` and `testRule` that is all: a rule that reads an
  absent field errs (unless its own `has()` or a short circuit keeps it
  from reading it). Through the simulator and `checkObject` a rule is
  first checked for what it reads (`evalRule`): when a **declared**
  top-level field it reads, by name or as `self.f`, is absent from the
  state, the rule is `unchecked`, not evaluated, and lists those fields
  (sorted by name) as `missing`. What a rule reads is `Fields()`
  (`internal/expr`'s `analyse`), syntactic: every identifier that names a
  declared field and every `self.f`, `has(self.f)` included, so
  `!has(self.x) || x > 0` is `unchecked` without `x`; an identifier is
  counted by name even when it is a comprehension's variable (`qs.all(q,
  q > 0)` reads `q` and `qs` when the object declares both); `self` as a
  whole (`self == self`) reads nothing. A rule that does not type-check
  is `error`; a rule with no expression is prose and is never
  evaluated.

### Effects outside DomainForge

An effect ([Effects](#effects)) is evaluated, when its transition fires,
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
   `PayloadValue` form: timestamps in UTC RFC 3339 with nanoseconds as
   needed, `time.RFC3339Nano`; durations Go's `Duration.String`,
   `1h30m0s`; decimals their text) is checked against the payload limits;
   over them, the event is blocked.

An effect that errs at any step blocks the event, as [Effects in a
simulation](#effects-in-a-simulation) says. A field counts as changed when
its value's JSON text (of its `PayloadValue` form, as Go's
`encoding/json` writes it) differs: an int `1` set to a double `1.0` is no
change. The rest of a step is the next section's.

### Machines outside DomainForge

`step` and `simulate` are `machine simulate`: `model.Simulate`
([Analysis and simulation](#analysis-and-simulation), [Every machine of
the object takes the event](#every-machine-of-the-object-takes-the-event),
[Effects in a simulation](#effects-in-a-simulation), [Rules in a
simulation](#rules-in-a-simulation)) after the op's payload checks,
without a flow, written out here.

```
step(object, state, event, payload, {machine?, states?})
simulate({object, machine?, from?, states?, state, events: [{name, payload}]})
```

**Inputs.** `object` is the object's qualified name; `state` its payload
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

**Event names.** A name resolves as the object resolves it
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

**One event** (a `step`, and each event of `simulate` in turn, on the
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
   *Rule results*), in this order: `error` when it does not type-check;
   else `unchecked` when a declared field it reads is absent (before any
   refusal: a rule the evaluator refuses is `unchecked` too then); else
   evaluated, to `pass`, `fail`, `error` or `unsupported`. The step's
   `rules` are the rules evaluated again whose result is not `unchecked`
   and differs from their last one, with `was`: that last result, and
   `unchecked` when its last evaluation was unchecked (the start
   included; `machine simulate` leaves `was` out then). In the object's
   rule order.

**Results.** A step is `{event, outcome, taken, machines, changes,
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
is; `unchecked` each rule whose last evaluation was `unchecked`, with the
fields it missed (sorted). `state` is the object at the end in
`PayloadValue` form, written in the wire form ([Limits and
errors](#limits-and-errors)), so it can be given back as a state. Neither
call changes its inputs.

**Budget.** Each guard, effect and rule is one evaluation of at most
1,000,000 steps ([Limits and errors](#limits-and-errors)). A call also
has a budget across its evaluations, in place of DomainForge's ten
seconds: once the steps of the evaluations it has run pass 10,000,000
(checked after each evaluation), the whole call fails `too_costly`, as
`machine simulate` fails past its time limit. As one evaluation takes at
most 1,000,000 steps, a call runs fewer than 11,000,000 in all. Neither
is an authoritative answer.

**What the tests compare** with DomainForge: each machine's outcome,
from, to, fired and candidates (transition, to, result), the machines
other than the one followed through a simulation that follows each;
changes (path, before and after as DomainForge shows them, the clipped
text where there is one, and `truncated`); rules (`id`, `result`, `was`,
whether there is an error); `start_rules`, `unchecked`, the final object,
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
means](#what-a-flow-means), [Running a flow](#running-a-flow), [Locks:
`holds:` and `releases:`](#locks-holds-and-releases)) after the op's
input checks, each instance's event taken by the machinery of [Machines
outside DomainForge](#machines-outside-domainforge), written out here.

```
runFlow({flow, objects?, payloads?, failures?, failurePayloads?, interrupt?: {when, at, payload?}, held?})
```

**Inputs.** Every name is exact (the typed names make that easy): the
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

**Instances.** The declared ones in order, then one implicit instance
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

**Steps**, in order, each on the objects and states the one before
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

**The interruption** in place of step *i* (before anything of that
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

**Results.** `runFlow` returns `{flow, status, at?, at_step?, reason?,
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

**What the tests compare** with DomainForge (the run given the same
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

- **Step budget, not CEL cost.** DomainForge stops an evaluation past a
  CEL cost of 1,000,000 or two seconds ([CEL](#cel), Limits). The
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
- **Error kinds** (an evaluator's error is `{kind, message}`, the message
  in its own words; DomainForge's texts are cel-go's and ours, part of no
  contract):

  | Kind | When |
  |---|---|
  | `absent` | a variable, key or field the payload does not set; a field selected, a key indexed or a range iterated on a null (`tags[0]` on a null is "no such key: 0") |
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

- **The wire form.** Inputs take an int as a JSON number when it is a safe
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
  give it back as a `JsonNumber`). A timestamp is UTC
  RFC 3339 (`time.RFC3339Nano`), a duration Go's `Duration.String`
  (`1h30m0s`). (Core's `PayloadValue` writes decimals, timestamps and
  durations so; it writes large ints as JSON numbers, which Go reads
  exactly. The text form of a large int is the evaluator's, so
  `JSON.stringify` never throws.)
- **Refused by name** (`unsupported`, at generation a `gen.eval_unsupported`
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
  decided before anything evaluates, so an unsupported rule missing a
  field it reads is `unchecked`, as DomainForge says.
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

### Checking an instance

`model.CheckInstance` (the `fields` half of `checkObject`, and `object
check OBJECT --payload P`) says whether a state is a valid instance of an
object: present where it must be, of its types, within its constraints. It
reports every problem it finds, each as an issue `{path, kind, message}`,
and never stops at the first.

1. **The limits first.** A payload over the payload limits is
   `model.too_large` (exit 2), and one that is not a mapping
   `model.bad_payload` (exit 2), `null` (or YAML's `~`) included: it is no
   state (`{}` is the empty one). No issues are listed.
2. **Each declared field** of the object, in declaration order, then (for
   an embedded value) each embedded object's fields in its own order, and
   a list's elements by index. A path is the field name, `.` and the field
   for an embedded object's field, and `[i]` (0 the first) for an element:
   `lines[0].price.amount`.
   - **`required`**: a field with `required: true` or `identity: true`
     must be present (a key of the mapping), at every level: the
     instance's own fields and those of each embedded object (an embedded
     entity's identity too), in a list too. Absent, it is one issue, kind
     `required`. This is the tla target's rule (`tla_expr.go`, `required`),
     not the JSON Schema read shape's, which requires identity and status
     fields only at an aggregate's root. A status field is required only
     when it says so (the machine sets it). A field that is not required
     may be absent: nothing else is checked for it.
   - **`null`**: a field present with the value null is one issue, kind
     `null` ("null is no value; leave the field out"), required or not; so
     is a null element of a list. Nothing else is checked for it.
   - **`type`**: a value that does not convert to its field's type (the
     table in [Payload values](#payload-values)) is one issue, kind
     `type`, with the conversion's message, except a decimal past its
     `scale`, which is kind `scale`. Nothing else is checked for that
     value; its siblings are. A list or embedded value is checked inside,
     element by element and field by field; its own constraints (a list's
     `min_length` and `max_length`) are checked only when everything inside
     it converts (a null inside converts). So one element that does not
     convert, however deep (a `scale` issue at `lines[1].price.amount`),
     hides a breach of the list's `min_length` or `max_length`: the
     result lists the element's issue and not the length's, and a fixed
     element can uncover a length issue. This holds past the 1000-issue
     cap too: a value that does not convert counts even when its issue is
     not listed.
   - **`enum`**: a value that converts is compared, by value in its
     field's type, with each enum value read as that type, by the parsers
     `EnumValueFits` uses: text exactly (code point for code point, no case
     folding, no trimming); an integer by `strconv.ParseInt(v, 10, 64)`; a
     number by `strconv.ParseFloat(v, 64)`, compared as doubles (a value
     that is no finite number, `NaN` or `+Inf`, does not fit and matches
     nothing, as `EnumValueFits` says); a decimal
     by `ParseFloat` too (so its enum value must also read as a decimal,
     `decimal.Parse`), compared as decimals (`1.50` is the enum value
     `1.5`); a boolean by `strconv.ParseBool` (`"1"`, `"t"`, `"T"`,
     `"TRUE"`, `"true"`, `"True"` are true, and their counterparts false);
     a `date` or `datetime` as an instant (read as a payload string is; a
     `date`'s only at a UTC midnight, as a date payload is), a `duration`
     as a duration. An enum value that does not read as the
     type matches nothing (validate warns of it, `rule.bad_constraint`).
     A value equal to none is one issue, kind `enum`; its message names the
     value by its type (`the decimal 0.05`, `the date 2024-03-01`) and at
     most the enum's first five values, each clipped, then how many more. On a list field the
     enum applies to each element (as the JSON Schema target writes it).
     A status field's enum is compared so too: the ignoring of case, `_`
     and `-` that relates states to enum values is the machine's, not a
     field check. A field with no enum has no enum check, a status field
     included (the JSON Schema target gives such a status field its states'
     names as an enum; CheckInstance does not).
   - **`min`, `max`, `min_length`, `max_length`, `pattern`**: each is
     the CEL that `rule list` shows for the field, one constraint at a
     time, over the variables of the field's own object (the embedded
     value's object for an embedded object's field, each element's for a
     list of objects), evaluated on the present, converted value. `rule
     test` runs the same CEL as `!has(self.f) || (CONSTRAINT)`; the guard
     only makes an absent field hold, and no absent field is evaluated
     here, so CheckInstance compiles the bare constraint (a field named
     `self` would otherwise shadow `self` and break every constraint of
     the object). The constraints: `f >= MIN`, `f <= MAX` (a bound is a float64 in the
     model, written into the CEL by `ConstraintExpression`: an integer
     field's whole bound as an int literal, any other with `formatFloat`'s
     shortest text, which for a decimal field the decimal rules then read
     as an exact decimal; so a decimal bound is the decimal of the
     float64's shortest text, not of what the file says), `size(f) >= MIN_LENGTH`
     and `size(f) <= MAX_LENGTH` (code points for text, elements for a
     list), and `f.matches(PATTERN)` (RE2, unanchored). Each that is
     `false` is one issue of its kind, in that order. An evaluation can
     still err on a value that converted: past the cost limit (a long
     literal `pattern` on a long string is "too costly"). Such a
     constraint is neither held nor broken: it is one issue of kind
     `constraint_error`, with the error, and like `too_costly` it is not
     an authoritative answer (the field may or may not be within it; `ok`
     is false, as for an error-severity rule that errs). A field's
     constraints hold exactly when `rule test` on the field passes, and
     `rule test` errs exactly where there is a `constraint_error`; on an
     object with a field named `self`, `rule test` cannot compile the
     field's check, and CheckInstance is the definition. A constraint
     whose CEL does not compile (`min` on text, `pattern` on a list:
     validate's `rule.bad_constraint` errors; a pattern past its length
     cap, `model.invalid`, can be past CEL's expression size too) is not
     evaluated: it is one issue of kind `constraint` per such constraint,
     on each value it would apply to, naming it, with the compile error
     clipped. A pattern that is not RE2 (also `rule.bad_constraint`)
     compiles as CEL and errs when it runs, since cel-go compiles the
     pattern at each evaluation: one `constraint_error` on each value
     (`TestEval_PatternsNotRE2OrPastTheCaps`). `format` is not checked:
     nothing in DomainForge checks it at run time.
   - A flow instance's `with:` values are checked by this section's
     per-field check, key by key, less the top level's `required` (a
     `with:` is a partial start): every other issue is `flow.with_value`,
     but a `constraint` or `constraint_error` issue on a field validate
     reports as `rule.bad_constraint` is left to that problem
     ([Instances and interruptions](#instances-and-interruptions)). A
     literal effect is checked the same way, as `machine.effect_type`. A
     top-level status field is never a `with:` key (`flow.with_status`),
     though a payload may carry one.
   - Keys the object does not declare are not issues (`object check`
     warns of them, `model.unknown_payload_key`).
3. **At most 1000 issues** are listed; past that the result says
   `truncated` (a payload within the limits holds fewer than 8192 values,
   so the cap bounds the output, not the work). Each message is at most
   1024 bytes, and the model text it quotes (an enum, a pattern, an error)
   is clipped, so the output is bounded too.

`object check` also reports the object's rules, as `checkObject` does:
each rule of the object, in order, with its `id`, `severity`, `message`,
`requirements` and `result`: `pass`, `fail`, `error` (with `error`, why),
`unchecked` (with `missing`), or `prose` for a rule with no expression,
by the `evalRule` semantics above, evaluated on the state as bound for the
simulator, less every top-level field that had a `type` or `scale` issue
anywhere in it (so a rule that reads one is `unchecked`, missing it); a
null field stays in, as it does in a simulation. Only the object's own
rules run, not those of embedded objects. `ok` is true when there is no
issue and no rule of severity `error` is `fail` or `error`; `unchecked`,
`prose` and a warning's or info's failure leave it true. A check reports:
`object check` exits 0 whatever it finds.
