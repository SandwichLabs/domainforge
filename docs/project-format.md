# Project format

The spec of a DomainForge project: the files and their sections, identity
and references, machines, rules and flows, `apply` and `export`, the
commands and what every edit guarantees ([Edits](#edits)), and validation.
`internal/model` implements it (its internals:
[model-internals.md](model-internals.md)); generation from it is specified in
[generation.md](generation.md). `examples/checkout/` is a project in this
layout. Identity and references live in a reserved `meta:` section as URIs
that carry the name (below), `apply` adds and updates, warning about
elements it would delete, and model files are machine-formatted (see
[Formatting](#formatting)).

A DomainForge project is a plain directory of YAML files that diffs cleanly in
git. The CLI, MCP server, TUI and browser playground all read and write the
same files through `core.Files`: `os.Root` natively, OPFS in the browser. The
parser is plain Go and builds for `js`.

## Layout

```
spec/                          the project root (any directory)
  domainforge.yaml             project settings, plus optional tool config
  glossary.yaml                ubiquitous language: every term
  requirements.yaml            every requirement
  contexts/
    ordering/
      context.yaml             the bounded context and its relationships
      objects/
        order.yaml             one object per file, with its machines and rules
        order-line.yaml
        money.yaml
      flows/
        place-order.yaml       one flow per file
    payments/
      context.yaml
      objects/…
  gen/                         generated, read-only (see Generation)
    openapi.yaml
    schemas/Order.json …
    .manifest
```

- **One object per file**, so a change to one object is a change to one file.
  An object's state machines and rules are part of it and live in its file;
  a context's flows live one per file under `flows/`. Terms and
  requirements are short, so each kind lives in one file by default
  (`glossary.yaml`, `requirements.yaml`); a large project may declare
  either kind a directory of files instead (`glossary/`, `requirements/`:
  [Sharded glossary and requirements](#sharded-glossary-and-requirements)).
- **Directory and file names come from names**, in kebab-case (`OrderLine`
  becomes `order-line.yaml`). Renaming an object renames its file.
- **Contexts and objects are read in directory order** (sorted file names),
  so the order of contexts and of objects within one is alphabetical by
  file, not the order they were written in an `apply` document.
- **`glossary` and `requirements` are reserved.** They are URI path
  segments, so no context may be named either (in any case, after
  kebab-casing): reading or creating one is a `model.reserved_name` error.
  At the project root, `glossary/` and `requirements/` are reserved too,
  for the directory layout: no `gen:` output may lie in them.
- **Context, object and field names are identifiers**: an ASCII letter,
  then ASCII letters, digits or underscores. They appear in field types,
  become JSON property names and give file names (kebab-case is ASCII-only).
  A write refuses any other name (`model.invalid_name`). Objects may not be
  named after a primitive type, `ref` or `list` (`model.reserved_name`).
  Term names are free text.
- **Names are at most 128 bytes**: every context, object, field, machine,
  state, flow and step name, glossary term, rule and requirement ID, and
  each dot-separated part of a name that refers to one (a transition's
  states, event and command, a relation, an aggregate, a step's aggregate
  and events). Names give file names, kebab-cased (up to 5/3 as
  long) with `.yaml` and a temporary write's suffix, and file systems cap a
  file name at 255 bytes. A longer name is `model.invalid_name`; a write
  refuses it before any other work.
- **What people write is names only.** Types, references, relations and
  aggregates name things (`ref Customer`). Identity is kept out of the way, in
  the reserved `meta:` section at the end of each file (see
  [System metadata](#system-metadata-meta)).

## System metadata (`meta:`)

"The next write" below means a write of the file concerned: `fmt` and
`apply` write every file that needs it; an edit command writes only the
files its own change touches and leaves the rest to `fmt`
(`model.pending_fmt`; see [Edit commands](#edit-commands)).

Every file except the requirements file (`requirements.yaml`, or each
file of `requirements/`) ends with a `meta:` section that
DomainForge writes and people leave alone. It holds a URI for each element in the file and for each element
the file refers to.

```
df://<namespace>/<context>/<Object>[/<field>]#<ULID>
df://com.example.checkout/ordering/Order#01JDZK4N8P6Y0QH3W2V7XRMB5C
df://com.example.checkout/ordering/Order/customer#01JDZK4N8QF2M1C9T6B0S5HJXA
df://com.example.checkout/glossary/Order#01JDZK4NA1…
df://com.example.checkout/requirements/REQ-001
```

- **The context segment is the directory name** (`ordering` for
  `Ordering`); object, field and term segments are names as written,
  percent-escaped where needed (`glossary/Line%20Item`).
- **The fragment is the identity.** It is a ULID, generated by `init`, the
  add commands, and `apply` for anything new. Requirements use their
  `REQ-nnn` ID instead, because people quote them.
- **The path is the name, as last written.** It makes the URI readable in
  diffs and logs, but it is a label: lookups go by the fragment.
- **`refs:` records what each name resolved to** when DomainForge last wrote
  the file. Keys are the names exactly as written (`Ordering.Order`), in the
  order they appear: an entity's `aggregate:`, then field types in field
  order, then `requirements:`. Names that did not resolve have no entry.
- **Object files also key `meta.machines` (each with its `uri`, `states`
  and `transitions`) and `meta.rules` by name**, and flow files `meta.steps`
  (see [Machines, rules and flows](#machines-rules-and-flows)).
- **`meta.fields` and `meta.terms` are keyed by name.** A field or term
  renamed by hand in an editor therefore gets a new ULID; a context or
  object keeps its ULID, because its own `meta.uri` is in its own file.
  Rename fields with `object field rename` to keep their identity.
- **The requirements file has no `meta:`** (nor does any file of
  `requirements/`). A requirement's `REQ-nnn` ID is already its identity,
  and its URI is derived from it.
- **A copied file keeps its source's fragments** until the next write:
  `validate` warns `meta.duplicate_id` on the copy (naming the element
  that keeps the identity, and both files), and the next write gives it
  (and its fields, machines and rules) new ULIDs. The original is the
  element whose own `meta.uri` path still names it (`invoice.yaml` still
  says `…/Order#…`), so it keeps its identity whatever the copy's file is
  called; when neither does (the original was renamed by hand too), it is
  the one still in the file that path names (`order.yaml` for `…/Order`),
  since a copy is a new file. When that does not decide it either, the
  first in directory order keeps it. This is a guess from the files, so
  whenever the two are in different files the warning's hint says how to
  choose the other (remove the `meta:` block from the file that kept it).
  File names match the URI whatever their case (`Order.yaml`). `validate`,
  `fmt` and every edit pick the same one.
- **A fragment that is not a ULID** (edited by hand) counts as no identity:
  `validate` warns `meta.invalid_id` and the next write mints a new one.

```yaml
# contexts/ordering/objects/order.yaml
name: Order
kind: aggregate
fields:
  - name: customer
    type: ref Customer
  - name: lines
    type: list OrderLine
meta:                                   # written by DomainForge; do not edit
  uri: df://com.example.checkout/ordering/Order#01JDZK4N8P…
  fields:
    id: df://com.example.checkout/ordering/Order/id#01JDZK4N8Q…
    customer: df://com.example.checkout/ordering/Order/customer#01JDZK4N8Q…
    lines: df://com.example.checkout/ordering/Order/lines#01JDZK4N8R…
  refs:
    Customer: df://com.example.checkout/ordering/Customer#01JDZK4N9A…
    OrderLine: df://com.example.checkout/ordering/OrderLine#01JDZK4N9B…
```

**Renames.**
- `object rename` and `object field rename` (and `rename`) keep the ULID. They rewrite the name
  everywhere it appears, both in references and in the paths of `meta:`
  URIs.
- A rename made by hand in an editor still resolves. Suppose a person renames
  `Customer` to `Client` in `customer.yaml`. `order.yaml` still says
  `ref Customer`, but its `meta.refs.Customer` fragment is Client's ULID, so
  the reference resolves to Client.
- In that case `validate` warns `meta.stale_name` and offers the fix, and
  `apply` or `fmt` rewrites `ref Customer` to `ref Client`
  (`model.RewriteStaleNames`). A plain save does not rewrite names; it
  refreshes `meta:` and moves a renamed object's file.
- A `meta.refs` fragment that matches no element is `meta.dangling`; the
  name is resolved instead.
- A name with no `meta:` entry, such as a field typed by hand, is resolved by
  name and gets a new ULID on the next write.

**Merges.** Two branches that each add an element produce two different
ULIDs, so their `meta:` lines never collide. A conflict in `meta:` means both
branches changed the same element.

## domainforge.yaml

```yaml
project:
  name: Checkout
  namespace: com.example.checkout     # the URI authority; used by generators
  schemaorg_version: "30.1"           # pins the database used for mapping
meta:
  uri: df://com.example.checkout#01JD…
# Optional tool config (embed.url and so on) can follow, as today.
```

Only `project:`, `meta:`, `gen:` (the generators' settings; see
[Generation](#generation)), `layout:`, `sources:` and `imports:`
([Federation](#federation-imports)) are model data. Other keys are the existing
config layer (`config.Load` already reads this file). Changing
`namespace` rewrites every URI's authority; the fragments stay.

DomainForge edits this file in place, through its YAML node tree. It
changes only the values under `project:` and `meta:` (inserting `meta:`
right after `project:` when it is missing) and a `gen:` target's
`enabled` (`gen enable`, `gen disable`), `output` and `settings` keys
(`gen set`, `gen unset`), adding `gen:`, the target's entry and its
`settings:` when missing and removing a `settings:`, entry or `gen:` that
an unset leaves empty; it keeps every other key and comment, including
comments on the values it changes, and the comments of a key it removes
(above it, on its line, after it, and those that end the file after it)
move to the next key, else to the end of the key before it. When nothing has
changed, the file is not written at all; when one has, the rest of the file
is re-encoded, so blank lines and odd indentation are normalised, CRLF
line endings become LF and a byte order mark is dropped (any write of
this file, `gen enable` and `gen set` included). Unknown
keys under `project:`, `meta:` or a `gen:` target are a
`model.parse_error`; other top-level keys are not the model's business.

## context.yaml

```yaml
name: Ordering
description: Taking and tracking customer orders.
relations:
  - to: Payments                       # a context name
    kind: customer_supplier            # see below
    role: downstream                   # this context's side
    note: Ordering asks Payments to charge an order.
meta:
  uri: df://com.example.checkout/ordering#01JD…
  refs:
    Payments: df://com.example.checkout/payments#01JD…
```

Relationship kinds: `customer_supplier`, `conformist`,
`anticorruption_layer`, `shared_kernel`, `open_host`, `published_language`,
`partnership`, `separate_ways`. `role` is optional, `upstream` or
`downstream`, and is this context's side: in `customer_supplier` the
downstream side is the customer. Symmetric kinds (`shared_kernel`,
`partnership`, `separate_ways`) need none. Declaring the relation on the
other context too is optional; when both do, the kinds must agree and the
roles be complementary (`model.relation_mismatch` otherwise).

## Objects

```yaml
name: Order
kind: aggregate          # aggregate | entity | value_object | event | service
description: A customer's purchase of one or more products.
schema: schema:Order     # optional schema.org mapping
requirements: [REQ-001]
fields:
  - name: id
    type: uuid
    identity: true
  - name: customer
    type: ref Customer             # holds a Customer's identity, not a copy
    schema: schema:customer
  - name: lines
    type: list OrderLine           # entities or value objects it owns
    required: true
  - name: total
    type: Money
    custom: true                   # deliberately unmapped (see Mappings)
  - name: placedAt
    type: datetime
meta:
  uri: df://com.example.checkout/ordering/Order#01JD…
  fields: {id: …, customer: …, lines: …, total: …, placedAt: …}
  refs: {Customer: …, OrderLine: …, Money: …, REQ-001: …}
```

- **Keys, in the order they are written:** `name`, `kind`, `aggregate`,
  `description`, `schema`, `requirements`, `sources`, `fields`, `machines`,
  `rules`, `meta`. Each field: `name`, `type`, `required`, `identity`,
  `description`, `schema`, `custom`, `enum`, `min`, `max`, `scale`,
  `min_length`, `max_length`, `pattern`, `format`, `sources`. False booleans and empty
  values are left out (`sources`: [Sources](#sources-citations-and-code-locations)).
- **Kinds:** `aggregate` (root), `entity` (needs `aggregate: <name>`, the
  aggregate it belongs to, in the same context), `value_object`, `event`
  and `service`.
- **Field types:**
  - primitives: `string`, `text`, `integer`, `number`, `decimal`, `boolean`,
    `date`, `datetime`, `duration`, `uuid`, `uri`, `email`;
  - another object by name, which embeds it (value objects, or the
    aggregate's own entities);
  - `ref X`, which holds X by ID;
  - `list T`, for a list of any of these (`list ref Order` too, but not
    `ref list Order`).
- **Field options:** `required`, `identity`, `description`, `schema` (a
  schema.org property), `custom: true` (deliberately unmapped), `enum: [..]`,
  `scale` (a decimal's places, [Exact decimals](#exact-decimals)), and the
  constraints `min`, `max`, `min_length`, `max_length`, `pattern`
  and `format` (see [Rules](#rules)).
- **Unmapped fields are fine.** `validate` never flags them.

References are written as names and resolved through `meta.refs` (see
[System metadata](#system-metadata-meta)). An unqualified name resolves in
the object's own context only; cross-context references use `Context.Name`
(`ref Payments.Payment`). Because an unqualified name is context-local, a
`meta.refs` fragment that points into another context does not override it:
if the name exists in the object's own context, that element wins (this is
what a copied context looks like) and the next write corrects the entry.
Only when the name does not exist locally does the fragment decide (a hand
rename). An entity's `aggregate:` must name an aggregate in its own context;
anything else is `ddd.entity_without_aggregate`.

## Machines, rules and flows

DomainForge models behaviour beside the structure: an aggregate's lifecycle
(a state machine), business rules, field constraints, and flows (use cases).
All of it is plain YAML in the project files, round-trips through `export`
and `apply` like the rest, and is checked by `validate`.

**Where things live, and why.**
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

### Machines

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

**Effects.** A transition may set fields of its object as it fires:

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
  'currency': 'EUR'}`, checked field by field when it is evaluated); for
  a list, a list whose elements are assignable; `dyn` (checked when it is
  evaluated). A literal that the field cannot hold is a type error too: a
  string outside the field's `enum`, or a value that reads nothing (a
  number or list literal, `7`, `['a', 'b']`) outside its `enum`, `min`,
  `max`, `min_length` or `max_length`. Anything else, and an expression that does not parse or
  type-check, is `machine.effect_type` (error, semantic). There is no
  `null`: setting an optional field makes it present, and nothing
  removes one.
- **Two machines of one object** may both take one event (they move
  together, [What a flow means](#flows)); two of their transitions on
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
  leaves out, a cost overrun, a value that does not fit the field) stops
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

### Rules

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
  and `rule case edit --name` refuse one (`model.invalid_name`, exit 2), and
  `validate` warns of one written by hand (`model.invalid_name`, a warning,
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
  (`high` on an `integer`, `yes` on a `boolean`: generators would write it
  as a string, which no valid instance can be). A pattern over 4 KiB or a format over 128 bytes is
  `model.invalid` (structural: a write refuses it, before compiling it).
  Constraints cannot be cleared through `apply` (a number has no
  empty value); use `object field edit … --min ''`.

**CEL.** Rules and guards are [CEL](https://cel.dev) expressions
(`cel.dev/cel-go`), type-checked against the model:

| Field type | CEL type |
|---|---|
| `string`, `text`, `uuid`, `uri`, `email` | `string` |
| `integer` | `int` |
| `number` | `double` |
| `decimal` | `decimal`, exact ([Exact decimals](#exact-decimals)) |
| `boolean` | `bool` |
| `date`, `datetime` | `google.protobuf.Timestamp` (payloads: RFC 3339, or `2006-01-02`) |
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

### Exact decimals

Issue #59, items 4 and 5: **exact decimals everywhere**. A `decimal` value
means its decimal text, so `rule test`, `machine simulate`, `flow
simulate` and the TLA+ target (generation.md, *Exact decimals and time
ticks in TLA+*) give one answer, and money never rounds unless the
expression says where.

**The type.** A `decimal` field (a `Money`'s `amount` too: a value
object's field is a field like any other) is a CEL value of the type
`decimal` (`internal/decimal`, plain Go on `math/big`, so it builds for
`GOOS=js` and the playground evaluates the same way): an exact number `c ×
10^-s`, at most 38 significant digits and 38 places. Its value is the
number, not the text: `1.50 == 1.5`. `number` stays a CEL `double`
(binary floating point, as JSON Schema's `number` is read by most tools);
`validate` suggests `decimal` where a rule or guard compares a double
with `==` or `!=` (`rule.number_equality`, info: `0.1 + 0.2` is not `0.3`
in doubles).

**`scale:`** (a field option, `decimal` only, 0 to 18; written after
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

**Decision table.** `d`, `e` are decimals, `i` an int, `x` a double (a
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
| `<list(decimal)>.sum()`, `math.abs(d)`, `math.sign(d)` | yes | exact (`math.greatest`/`least` take doubles only) |
| a decimal into a `number` field, a double into a `decimal` field (an effect) | yes | `double(d)`, `decimal(x)` |

**How it is checked.** CEL's operators dispatch on their first operand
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

**Payloads.** A `decimal` field's payload value is a number read from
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

**Results.** `machine simulate` and `flow simulate` write a decimal value
(an object's field, a change's before and after) as a **string** of its
exact text (`"10.5"`, `"20"`), on the CLI and over MCP alike (a JSON
number loses digits in JavaScript); a decimal field accepts that string
back as a payload.

**Migration.** The semantics change is deliberate, with this note; there
is no legacy-double setting.

- **Results that can change**: a rule, guard or effect that computes with
  decimals and compares for equality, or near a threshold, now gets the
  exact answer (`price * 3 == 0.3` with a price of `0.1` becomes true; a
  sum of cents equals its total). A tolerance (`math.abs(a - b) < 0.0001`)
  still works.
- **Expressions that stop type-checking** (`rule.type_error`,
  `machine.guard_type`, `machine.effect_type`: semantic errors, so writes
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
  exact and trustworthy (`check_gen_check`, generation.md, *Predicted
  changes*, as measured); the differential rows `d + 0.1 == 0.3` and `d *
  3.0 == 0.6` (`d` at scale 1, 0.2) flip from false to true in CEL and are
  exact in TLA+, the `double(n) == d` rows are `decimal(n) == d`, and the
  rules-domain fuzzer's corpus and seeds (`decimal(level) == d`) ran
  unchanged otherwise; `TestFieldExprType` (`decimal` is its own kind,
  `date` a midnight); payloads hold `decimal.Decimal`, not `float64`
  (`TestBehaviour_SavesAndLoadsBack`, `TestBehaviour_PayloadsReadStrictly`).

**Dates.** A `date` field holds a UTC midnight only (`2024-02-29`): a
payload value with a time of day is refused, and an effect that would set
one errs. `datetime` is any instant; both are CEL timestamps, as before.

**Kinds.** `rule list` reports every rule with a kind, computed, not
stored:

| Kind | What |
|---|---|
| `field` | a field's constraints, or an expression that reads one field |
| `cross_field` | an expression over several plain fields (`endDate > startDate`) |
| `invariant` | an expression that reaches into a list or an embedded object (a comprehension, `total.amount`); an aggregate's rule that does not type-check |
| `guard` | a transition's guard |

**Enforcement** says how the generators can enforce a rule:

| Enforcement | Which rules | What a generator does |
|---|---|---|
| `native` | field constraints (with `enum` and `required`, which are already field options) | JSON Schema / OpenAPI keywords: `minimum`, `maximum`, `minLength`/`minItems`, `maxLength`/`maxItems`, `pattern`, `format` |
| `extension` | rules and guards with an expression | an `x-domainforge-rules` (or `x-domainforge-lifecycle`) extension carrying the CEL; only aware tools honour it |
| `docs` | rules in prose (no expression) | the message, as documentation; code must implement it |

The classification is a fixed table by what a rule is, not an analysis of
its expression: a CEL rule that happens to say `quantity >= 1` is still an
extension (write it as a field constraint to make it native).

### Flows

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

**Instances and interruptions.** A flow may name the instances its steps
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
  identifier unique in the flow (`model.invalid_name`,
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
  `flow.with_unknown_field`; a value that is not of the field's type
  (converted as payloads are: `25` is fine for a `decimal`), or outside
  its `enum`, `min`/`max` or length constraints, or a `with:` over the payload limits, is `flow.with_value`;
  the status field of one of its machines is `flow.with_status` (`start`
  says where it starts). All three are errors (semantic). The fields it
  leaves out may hold any value of their type, as before. A key inside a
  value that its type does not declare (`{amout: 1}` in a `Money`) is
  `model.unknown_payload_key` (warning), as in a rule case. `machine
  simulate --flow --instance` starts from these values (`--object`
  overrides them key by key, at the top level: a field given there
  replaces the instance's whole value), and the `tla` target's flow
  module starts the instance's record there. Changing an instance's
  aggregate (`flow instance edit --aggregate`) drops the `with:` values
  that are not fields of the new one (or are its status fields), and
  `also_refs` says which (`changed`).
- **`shared`** (optional, `true`; absent is false) says the instance is
  one aggregate for every run of the flow when several runs are checked
  together (the `tla` target's `runs` setting, [What a flow
  means](#flows)): two tabs on one project directory. An unshared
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
  at most as long as any name (more is `model.invalid_name`,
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

**Locks: `holds:` and `releases:` (REQ-044).** A step may take the lock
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
  name (`model.invalid_name`, structural); renaming an instance rewrites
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

**What a flow means.** A flow is one run of a use case over its
instances: each declared instance, and one implicit instance of each
object its steps name as `aggregate` (every step that names `Order` names
the same order). The rules below are what generated specifications (the
`tla` target, [generation.md](generation.md#tla)), `flow simulate` (one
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
- **Several runs** (the `tla` target's `runs` setting, [generation.md](generation.md#tla);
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
- **Locks** (`holds:`, [above](#flows)): each held
  instance's lock is free or one run's. A run's step that names it while
  another run holds it is blocked; a compensation skips it while another
  run holds it; a step that holds takes it when it succeeds; a run's
  `releases`, and its end (`done`, `failed`, `interrupted`, never
  `stuck`), let go of the run's own locks only.

**A failure path no guard can take** (`flow.failure_unreachable`,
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

### Identity, URIs and references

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

**Removal and renames** follow the general rules: removing a state leaves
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

### Analysis and simulation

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

**Every machine of the object takes the event.** As in a flow ([What a
flow means](#flows)), an event is delivered to every machine of the
object, each starting in its initial state (or, with `--flow --instance`,
the instance's `start` for it): each machine with a transition on the
event must take it, and they move together; when one of them cannot (no
transition from its state, no guard passed, an error), none moves and the
step is `blocked`, its note naming that machine. The output follows the
machine asked for; a step's `others` lists what each other machine with a
transition on the event did. Effects of every fired transition are
evaluated on the object before the event and set at once
(`machine.effect_conflict` keeps two machines from setting one field).

**Effects in a simulation.** The candidate that fires has its effects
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

**Rules in a simulation.** The object's rules with an expression are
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

**In a flow** (`--flow FLOW`): the machine starts where that flow starts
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

**Running a flow** (`flow simulate FLOW`; over MCP, `machine_simulate`
with `flow` and no `machine`, its output in `run`): one run of the flow by
[What a flow means](#flows), with concrete payloads, through the
simulator `machine simulate` uses (so an event does the same in both:
the instance's machines take it together, the first transition whose
guard passes fires, a guard or effect that errs stops the event, effects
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
- **A run reports; `--expect` makes it a check.** It exits 0 whatever
  its end, as `machine simulate` does. `--expect END` (`done`, `failed`,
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

## glossary.yaml

```yaml
terms:
  - name: Order
    definition: A customer's request to buy one or more products.
    synonyms: [Purchase]
    forbidden: [Basket]       # flagged when used as an object or field name
    sources:                  # optional: where the term comes from
      - ref: MCC § 13-72-010
        url: https://example.org/mcc/13-72-010
meta:
  terms:
    Order: df://com.example.checkout/glossary/Order#01JD…
```

A term's keys, in order: `name`, `definition`, `synonyms`, `forbidden`,
`sources`. (The URL is illustrative.)

## requirements.yaml

```yaml
requirements:
  - id: REQ-001               # human IDs; `req add` takes the next number
    external_id: MCC-13-72-065-A   # optional: the ID another system quotes
    title: Place an order
    status: accepted          # draft | accepted | done | dropped
    body: When a customer checks out, the system shall create an order …
    acceptance:
      - The order total equals the sum of its lines.
    sources:
      - ref: MCC § 13-72-065(A)
```

Requirements use `REQ-nnn` IDs (three or more digits) instead of ULIDs,
because people quote them. The file has no `meta:` section. A
requirement's keys, in order: `id`, `external_id`, `title`, `status`,
`body`, `acceptance`, `sources`.

**External IDs.** A requirement may carry an `external_id`: the
identifier a tracker, a statute or a standard gives it (`MCC-13-72-065-A`,
`JIRA-1234`, `ISO27001:2022-A.9`), so people and tools that quote that
system find it. It is a label, not the identity:

- **`REQ-nnn` stays mandatory and stays the identity.** The URI
  (`/requirements/REQ-001`), `meta.refs` entries and every link
  (`requirements:` on objects, rules and flows) use the `REQ-nnn` ID; a
  link written as an external ID is `req.unknown`, as any unknown ID is.
  A configurable prefix (`MCC-nnn` instead of `REQ-nnn`) is not offered:
  the ID's shape is what URIs, `req add`'s numbering and reference
  resolution key on, and `external_id` already carries the outside name.
- **Shape.** Optional text, 1 to 128 bytes, one line: no control
  characters, line breaks or Unicode format characters
  (`model.HiddenRune`), no white space at either end, not starting with
  `-` (it would read as a flag). It may not have the shape of a `REQ-nnn`
  ID (any case: `req-012` too), of a rule ID (`R-nnn`, any case), of an
  identifier, a colon and a `REQ-nnn` ID (`RLTO:REQ-012`, an
  imported requirement: [Federation](#federation-imports)),
  or start with `df:`, so a reference never means two things. Other
  colons are fine. Any of these is `model.invalid` (structural: a write
  refuses it; from the commands, `model.bad_value`, exit 2). Absent and
  empty are the same (no external ID).
- **Unique in the project, ignoring case** (across every shard), compared
  by `strings.ToLower` (`model.FoldExternalID`) in validate, the commands
  and the lookup alike: not Unicode case folding, so `ſ1` is not `s1`. `req add --external-id` and `req edit
  --external-id` refuse one another requirement has (`model.exists`,
  exit 5). `apply` checks the model it would write, after every change of
  the document (two requirements may swap their external IDs in one
  document), and refuses only a duplicate the document makes (exit 1,
  `model.exists`): a duplicate the project already has and the document
  leaves as it is is never refused. Two requirements with one external ID
  in the files (a hand edit, a merge) are `req.duplicate_external_id`
  (error, semantic: writes go ahead, so the edit that fixes it can be
  made), on each but the first.
- **On the command line** the requirement commands (`req
  show|edit|link|unlink|rm`, `rule link|unlink`) accept an external ID
  where they take a requirement. A reference is read in this order: the
  `REQ-nnn` shape, then a meta URI (`df://…`), then an external ID
  (ignoring case); the shapes above keep these apart. A command that
  writes a link always writes the `REQ-nnn` ID it resolved. The root `rm`
  and `rename`, which take any kind, do not (a name there could be an
  object, a term and an external ID at once): they take the `REQ-nnn` ID
  or the meta URI.
- **Output.** `req list` and `req show` include `external_id` (left out of
  JSON when empty); `export`, `apply` and `model_get` carry it like
  `title`. Over MCP there is no new tool: `model_apply` sets it and
  `model_get` returns it. `--if-not-exists` on `req add` still matches by
  title.
- **Generated output**: `x-domainforge-requirements`
  ([generation.md](generation.md#sources)) carries it for requirements an
  emitted object or rule links; a rule's `requirements` stay `REQ-nnn`
  strings.

## Sharded glossary and requirements

A project keeps its terms either in `glossary.yaml` (the default, what
`init` writes) or in a `glossary/` directory of files, and its
requirements either in `requirements.yaml` or in `requirements/`. **The
layout is declared, never inferred**, in `domainforge.yaml`:

```yaml
layout:
  glossary: dir            # dir | file (default file)
  requirements: file
```

`layout:` is model data read strictly (an unknown key, or a value other
than `dir` or `file`, is a `model.parse_error`), not a user-only key: a
project file says how its own files are laid out. DomainForge never
writes it; you change it by hand. With `file` only the single file is
read and the directory is never read; with `dir` only the directory is
read and the single file is never read (another tool's `requirements/`
directory beside `requirements.yaml` stays harmless). The two kinds
choose independently. Each file of a directory is a **shard**, with
exactly the shape of the single file (`terms:` and `meta.terms`;
`requirements:`, no `meta:`), so the migration is: move the file into the
directory, then declare `dir`.

```
spec/
  glossary/
    condominiums.yaml          terms:, meta.terms (the shape of glossary.yaml)
    landlord-tenant.yaml
```

- **What is a shard.** A file directly in the directory whose name is
  lower-case ASCII letters, digits and hyphens, starting with a letter or
  digit, at most 64 bytes before `.yaml` (`condominiums.yaml`), and not a
  Windows device name (`con`, `prn`, `aux`, `nul`, `com1`–`com9`,
  `lpt1`–`lpt9`: such a file cannot exist on Windows). Its name
  is that base name (`condominiums`). How files are assigned is the
  project's choice (per context, per chapter, per team): DomainForge gives
  a shard no meaning beyond holding its elements. A file there that ends
  in `.yaml` or `.yml` in any case but is not a shard name (`Condos.yaml`,
  `terms.yml`, `X.YAML`) is `model.layout_bad_name` (error: it is not
  read, so its contents are not in the model; rename it). Any other entry
  (a `README.md`, a subdirectory, a name starting with `.`) is
  `model.layout_ignored` (info) and not read. At most 1024 shards per
  directory: more is `model.too_large` (structural: the project does not
  load), counted from the listing before any is read.
- **Links.** A shard that is a symbolic link, and a shard directory that
  is one, is `model.invalid` (structural: a write refuses it), checked
  through `model.Lstat` and `model.LinkAlong`; DomainForge never writes
  through a link here.
- **Merging.** The kind's elements are the shards' in name order, then
  each shard's in file order: that is the order everywhere (`term list`,
  `export`). Two terms with one name, or two requirements with one ID, in
  one shard or two, are `model.duplicate_name` (structural), located at
  each file; `req add` takes one more than the highest `REQ-nnn` in any
  shard. `meta.terms` is merged across the shards: a term's URI is its own
  shard's entry for its name, else another shard's, so a term moved to
  another shard by hand without its `meta:` line keeps its identity.
- **Where elements are written.** Each element stays in the shard it was
  read from: a save, `fmt` and every edit write it back there, and never
  move an element between shards on their own. A removed element leaves
  its shard, and a shard left with no elements stays, written as `terms:
  []` (or `requirements: []`): only a person removes a file. A new element
  goes to the shard it names (`term add --shard NAME`, `req add --shard
  NAME`, `shard:` on the element in an `apply` document), else the
  document's top-level `shard:` (the default for its new terms and
  requirements), else the first shard by name; with no shard at all it
  goes to `default`, created. Each element placed by that fallback is
  reported once with `model.shard_default` (info), which names the shard
  chosen and lists every shard (empty ones too). A shard named is created
  when missing. In the `file` layout a `--shard` is `model.bad_value`
  (exit 2), and an apply document's `shard:` keys are `apply.shard_ignored`
  (warning, once per kind).
- **Moving between shards** is explicit: `term edit NAME --shard OTHER`,
  `req edit ID --shard OTHER`, or a present `shard:` on a matched element
  in an `apply` document. The element keeps its identity.
- **The write rules hold per file.** Each shard is a model file: written
  only when its bytes change, through a temporary file and a rename, and
  compared with the bytes it was loaded from: a shard changed or deleted
  since load is `model.conflict` (exit 5), and so is a shard a write would
  create that has appeared since (hand-added, copied, a `git pull`).
  Shard names are lower case, so a case-insensitive disk never holds two
  spellings of one.
- **No command splits or joins** for now. To split, move `glossary.yaml`
  to `glossary/<name>.yaml`, declare `layout: {glossary: dir}`, then move
  terms with `term edit --shard` (or one `apply` document with `shard:` on
  each). To join, move every term into one shard, move that file back to
  `glossary.yaml` and declare `file`.
- **Everything that knows the file names follows**: `element_ref.paths`
  and every problem's location name the shard; `project restore` accepts
  shard files only of a kind `domainforge.yaml` declares `dir` (on disk,
  and in the restore's own `domainforge.yaml` when it carries one), and
  never one at or under a symbolic link (`model.invalid`, exit 2); `project delete` removes the shards it loaded and then the
  directory when empty, and refuses (`project.foreign_files`) on any other
  file in a declared shard directory; `init` is unchanged (it writes the
  `file` layout); `project duplicate` copies `layout:` with `gen:`; `gen`
  refuses an output in `glossary/` or `requirements/` (`gen.bad_config`),
  while `gen/.manifest`'s own check is unchanged, so a manifest that lists
  a file there from before still reads (move that output with `gen set`
  before adopting the directory layout). The TUI's and the playground's
  forms get the shard field in part B.
- **`apply` and `export`.** In the `dir` layout `export` writes each term's
  and requirement's `shard: <name>` (after its other keys, before `meta:`)
  and, at the top, `shards: {glossary: [...], requirements: [...]}`: every
  shard name of each `dir` kind, empty ones too (a document's `shards:` is
  informational: `apply` reads and ignores it, but one that is not a
  mapping of `glossary` and `requirements` to lists of shard names is
  `model.bad_value`, exit 2, not a parse error). The `file` layout writes
  neither, so its documents are as before. In a document, `shard` on a new
  element names its shard (the rules above); on a matched element, a
  present `shard` moves it and an absent or null one keeps it; a `shard`
  that is not a shard name, on an element or at the top (even when no
  new element uses it), is `model.bad_value` (exit 2, nothing written). `init` then `apply` of an export reproduces a `dir` project's
  files once `layout:` is declared in the new project (`project duplicate`
  copies it), except shards that hold nothing.

## Sources (citations and code locations)

A model element may say where it comes from: a statute, a standard, a
ticket, a page of documentation, or a place in the code it was
reverse-engineered from. `sources:` is an optional list on:

| Element | Why |
|---|---|
| requirement | the clause or ticket it restates (`MCC § 13-72-065(A)`) |
| glossary term | where the definition comes from (a statute's definitions section) |
| context | the module, package, chapter or service it models |
| object | the class, table or document it models |
| field | the property, column or form field |
| machine | the status enum or workflow it models |
| transition | the handler, endpoint or clause that allows the move; the guard's origin |
| rule | the clause or the validation code it states |
| flow | the use case, runbook or procedure |
| step | the handler or clause behind one step |

Not on states (a state is a name in a machine: cite the machine or the
transitions into it), relations, rule cases, failure paths, instances or
interruptions (values without identity: cite their flow or step), nor the
project itself. Each can be added later without changing these files.

```yaml
rules:
  - id: R-003
    expression: daysAfterVacationPaid <= 7
    message: Relocation fees are paid within seven days of vacating.
    sources:
      - ref: MCC § 13-72-130(B)
        url: https://example.org/mcc/13-72-130
      - path: app/src/relocation/payout.service.ts
        line: 42
        symbol: PayoutService.schedule
        note: the seven-day check is in the scheduler, not the form
```

(The citations, URLs and paths in these examples are illustrative.)

- **Where the key goes** in each element's fixed key order: a context
  `name`, `description`, `sources`, `relations`; an object after
  `requirements`, before `fields`; a field last (after `format`); a
  machine after `description`, before `states`; a transition last (after
  `description`); a rule `id`, `severity`, `expression`, `message`,
  `requirements`, `sources`, `tests`; a flow `name`, `description`,
  `requirements`, `sources`, `instances`, `steps`, `interruptions`; a step
  `command`, `actor`, `aggregate`, `instance`, `instances`, `event`,
  `policy`, `sources`, `failures`; a term last; a requirement last (after
  `acceptance`). An empty list is not written, so a model without sources
  has the files it had.
- **A source** is a block mapping with `ref`, `path`, `line`, `symbol`,
  `url` and `note`, written in that order, empty values left out; at
  least one of `ref`, `path` and `url` (`source.empty`, error, semantic,
  otherwise):
  - `ref`: the citation as people quote it (`RFC 9457 §3.1`,
    `MCC § 13-72-065(A)`, `JIRA-1234`). One line, at most 512 bytes.
  - `path`: a file in a code base, relative to the project's **source
    base** (below), with `/` separators (`app/src/payout.service.ts`): a
    clean relative path (`model.CleanRelPath`: not absolute, no
    backslash, no empty, `.` or `..` segment), at most 1024 bytes;
    anything else is `source.bad_path` (error, semantic). DomainForge never
    opens, resolves or checks it against the disk: it is text that tools
    and `source list` compare.
  - `line`: an integer from 1 to 2^31−1, the line in `path`. Zero, a
    negative number, more, or a `line` without a `path` is
    `source.bad_line` (error, semantic); a value that is not an integer is
    a `model.parse_error`.
  - `symbol`: a name in the code (`PayoutService.schedule`), one line, at
    most 512 bytes; with or without a `path`.
  - `url`: an absolute `https` or `http` URL with a host, at most 2048
    bytes, no user information (`user:pass@`), no white space, control or
    format characters; anything else (`javascript:`, `file:`, `mailto:`,
    a relative URL) is `source.bad_url` (error, semantic). Only the two
    schemes, because sources are rendered as links (the TUI, the
    playground, generated documentation, every tool that reads
    `x-domainforge-sources`), and a link to another scheme can run code
    or open local files there; `http` stays because many official legal
    and government sites still serve it. **A URL is never fetched** by
    DomainForge. A query parameter whose name looks like a credential
    (`token`, `key`, `secret`, `signature`, `sig`, `password`, `auth`,
    `access_token`, `private_token`, ignoring case; read from the raw
    query split on `&` and `;`, so one that does not parse is scanned too)
    is `source.url_token`
    (warning): such a URL would carry the secret into the repository and
    every generated file.
  - `note`: prose, at most 4096 bytes; it may span lines, like a
    description.
  - `ref`, `path`, `symbol` and `url` may hold no control character, line
    break or format character (`model.HiddenRune`), `note` no control
    character but line breaks and tabs, and no field may be longer than
    its limit: either is `model.invalid` (structural: a write refuses it;
    from the commands, `model.too_large` or `model.bad_value`, exit 2), as
    an effect over its limits is. An unknown key in a source is a
    `model.parse_error` (reading is strict); a null value is the key left
    out. A source that is not a mapping (`sources: [MCC 13-72]`) is a
    `model.parse_error`: there is no shorthand.
- **At most 64 sources per element**: more is one `model.invalid`
  (structural) per element, and `model.too_large` (exit 2) from the
  commands.
- **The source base.** `path`s are relative to one directory, declared in
  `domainforge.yaml`:

  ```yaml
  sources:
    base: ..                 # default .: the project directory
  ```

  `base` is relative to the project directory, with `/` separators, made
  of `..` segments followed by names (`..`, `../..`, `../app`), clean
  otherwise, at most 1024 bytes; anything else (absolute, a backslash,
  `..` after a name, an empty or `.` segment) is `model.invalid`
  (structural). Natively, `source list` also refuses a base that leaves
  the git work tree holding the project (the nearest directory above it
  with a `.git`; the project directory itself when there is none):
  `source.bad_base` (exit 2). Nothing is ever read at the base; it says
  how to read the paths. `sources:` is model data read strictly (an
  unknown key is a `model.parse_error`), written only by hand, and copied
  by `project duplicate`.
- **Order and sameness.** A list in the order written, kept as written
  (no sorting). Two sources of one element equal in `ref`, `path`,
  `line`, `symbol` and `url` (compared exactly; `note` aside) are
  `source.duplicate` (warning), on the second; nothing removes either on
  its own.
- **Values, not elements.** Sources have no identity, no `meta:` entry and
  no URI of their own, like a rule's cases: their problems sit at their
  element's URI with `Problem.Field` `sources/<i>` (`sources/<i>/url`,
  `sources/<i>/path`, `sources/<i>/line`). They go with their element:
  renaming or moving it (an object to another context, a term to another
  shard) keeps them, removing it removes them (they are not listed in
  `also`), copying a file copies them. Nothing rewrites them: a `path`
  whose file moved in the code is the person's to change.
- **`apply` and `export`.** `export` writes them as they are in the files;
  an element without sources has no `sources` key. In a document,
  `sources` is a value of its element, like a rule's `tests`: absent or
  null keeps the element's, a present list replaces the whole list,
  `sources: []` clears it. Changing them updates the element. Over the
  limits is `model.invalid` and refuses the apply. A source the document
  writes or changes (on a new element, or a list that differs from the
  element's) that is `source.empty`, `source.bad_url`, `source.bad_path`
  or `source.bad_line` refuses it too (exit 2, nothing written, each at
  its `document:line`), as `machine.bad_event` does for the event names a
  document writes, because no command can write one; a list the document
  gives unchanged is not refused. In a file those codes are semantic:
  `validate` reports them and other writes go ahead. So every state the
  commands can write round-trips; a hand-written bad source exports, and
  applying that export elsewhere is refused until it is fixed.
- **Commands** (CLI only; over MCP there is no new tool: `model_apply`
  sets sources and `model_get` returns them). `REF` is any element that
  carries sources, named as `rm` names it (`Ordering.Order`,
  `Ordering.Order.total`, `R-001`, `REQ-001`, a term, `Ordering.Order#lifecycle`,
  a transition, `Ordering.PlaceOrder`, a step, a context, a meta URI;
  `--kind` narrows as for `rm`); another kind is `model.bad_value` (exit
  2). `SOURCE` is a JSON or YAML mapping (`'{ref: "MCC § 13-72-065(A)",
  url: "https://…"}'`), read as a payload is (64 KiB, depth 32).
  - `source add REF --source SOURCE…` appends (repeatable; at most 64 in
    all on the element); with `--if-not-exists` it skips each source the
    element already has (equal but for its note), and is `unchanged` when
    all are there;
  - `source set REF --source SOURCE…` replaces the whole list;
  - `source clear REF` removes them all (a value change, like
    `--acceptance ''`: no `--yes`);
  - `source list [--path P] [--url PREFIX] [--ref TEXT] [--within REF]`
    (read-only): every source in model order, each with its element's
    `element_ref` and its position. `--path P` takes P as a path on this
    machine (relative to the current directory, or absolute), rebases it
    to the source base, and keeps the sources whose `path` is P or lies
    under it, by whole segments (`src/a` is not `src/ab`), so
    `domainforge source list --path ../app/src/relocation` from the
    project directory finds what cites that directory; a P outside the
    base matches nothing (`source list` says so in a `note`). `--url`
    keeps the sources whose `url` starts with PREFIX, `--ref` those whose
    `ref` contains TEXT (ignoring case), `--within REF` those on the
    element or inside it (a context's objects and flows and theirs, an
    object's fields, machines, transitions and rules, a flow's steps).
    Filters combine with AND.

  A source that is empty, a bad URL, path or line, or over its limits is
  refused before anything is written (`model.bad_value` or
  `model.too_large`, exit 2); a `--source` that does not read or is not a
  mapping is `model.bad_payload` (exit 2).
- **Shown** in each element's `show` (CLI, JSON), and in part B in the
  TUI and the playground, where each `url` is a link and the rest is text.
- **Generated output** carries them as `x-domainforge-sources` and in TLA+
  comments ([generation.md](generation.md#sources)). A model without
  sources generates exactly the bytes it did before, in every target.

## Federation: imports

A large domain (a city's municipal code: hundreds of chapters that cite one
another) is many projects, each reviewable on its own, that share terms,
types and requirements. A project **imports** another, read-only: it can
name the other's terms, value objects, objects held by `ref` and
requirements, qualified by the import's name, and nothing else. Natively
only; the playground and the TUI's display of imported elements come
later (below).

### The entry

```yaml
# domainforge.yaml
project: {name: Condominiums, namespace: gov.chicago.mcc.condominiums}
imports:
  - name: RLTO                       # the qualifier
    path: ../landlord-tenant         # where the project is, from this one
    namespace: gov.chicago.mcc.rlto  # must be the imported project's
    pin: sha256:3f9a…                # optional: the imported model's fingerprint
```

- **`imports:`** is model data, read strictly like `layout:` and
  `sources:` (an unknown key in an entry is a `model.parse_error`), a list
  of at most 64 entries (more: `model.too_large`, structural). Keys, in
  order: `name`, `path`, `namespace`, `pin`. The import commands and
  `apply` write it (right after `meta:` when it is new; removed when the
  last import goes); every other write keeps it as it is.
- **`name`**: an identifier (an ASCII letter, then letters, digits,
  underscores; at most 128 bytes; else `model.invalid_name`), unique among
  the imports ignoring case (`model.duplicate_name`). These are reserved
  in any case (`model.reserved_name`): `df`, `rule`, `flow`, `machine`
  (prefixes of references on the command line), `schema` (a mapping's
  prefix), `term`, `req`, `object`, `context`, `import`, `http`, `https`,
  `urn`, `file`. All structural.
- **`path`**: the imported project's directory, relative to this
  project's, with `/` separators: zero or more `..` segments, then names
  (`../landlord-tenant`, `../../title-5/rlto`, `vendor/rlto`), clean
  otherwise, at most 1024 bytes, not empty and not `.`, and a name every
  disk can hold: no `:` anywhere (a drive or stream on Windows), no
  Windows device name (`con`, `nul`, `com1`, … with any extension), no
  name ending in a dot or a space, no control or format character.
  Anything else is `model.invalid` (structural). A path is relative to
  the project, so it means the same in every clone.
- **`namespace`**: required, a namespace's shape (`model.invalid`
  otherwise). The imported project's `project.namespace` must be it
  (`import.namespace_mismatch`, error), so a path that now points at
  another project fails rather than resolving to the wrong types. It is
  the authority of the imported elements' URIs.
- **`pin`**: optional, `sha256:` and 64 lower-case hex digits
  (`model.invalid` otherwise): the imported model's fingerprint (below).
- **Later**: `project: NAME` instead of `path` (a name in the user's list
  of projects, a locator only, still gated as a path is), and a
  `package:` source (a published, hash-named bundle pinned in an
  `imports.lock`, fetched only as the database is: from a user-only URL,
  verified, never on a check).

### Who allows the read (the trust model)

A project file comes with whatever repository was cloned, so it must not
choose what DomainForge reads on the user's machine (the spirit of
`config.UserOnlyKeys`). **Only the user's `import_roots` allow a read**:
no directory is readable because it is the project's own repository, a
neighbour, or in the user's list of projects.

- **`import_roots`** is a user-only key (in `config.UserOnlyKeys`: flags,
  `DOMAINFORGE_IMPORT_ROOTS`, the user config; a project file that sets
  it is a config error, exit 2). Its value is absolute directories joined
  by the OS's list separator (`:`, `;` on Windows), in every layer
  (`config set import_roots /srv/mcc:/srv/shared`); at most 64, each at
  most 1024 bytes; a relative entry, the home directory and a volume's
  root (`/`, `C:\`) are refused (config error, exit 2: they would allow
  reading everything). Each is canonicalised once (links resolved); one
  that does not resolve, or that resolves to a volume's root or the home
  directory (a link to `/`), allows nothing. CI sets the variable.
- **The check**, in this order, before anything at the import's path is
  touched (`internal/store`'s `Imports.Open`):
  1. The entry's path must have its shape (above).
  2. Join it to the project's canonical directory (links resolved) and
     clean it lexically: since the base has no links, each `..` is the
     real parent.
  3. Compare it, by whole segments and exactly (bytes, no case folding:
     a case variant fails closed), with each root. Under none:
     `import.not_allowed` (error, semantic), and the path is **never
     opened, listed or stat'd**, so the message and the exit are the same
     whether it exists ("import RLTO: import path ../x is outside the
     directories import_roots allows"; hint `domainforge config set
     import_roots <dir>`).
  4. Open the root (an `os.Root`) and walk the rest with
     `model.LinkAlong`: a symbolic link at or along the path, even one
     that stays under the root, is `import.not_allowed` ("passes a
     symbolic link"); a failure to tell (an unreadable directory, two
     names that match ignoring case) refuses the same way, never taken
     for "no link". A missing directory, or one with no `domainforge.yaml`
     and its `project:`, is `import.not_found` (error, semantic).
  5. Open the directory as its own root and read only through it,
     read-only, and only what `model.Load` reads: `domainforge.yaml`'s
     model sections (`project:`, `meta:`, `layout:`, `sources:`; never
     its tool config, its `gen:` or its `imports:`), the glossary and
     requirements (file or shards) and `contexts/`. Each file is opened
     only when neither it nor a directory along it is a link, and only a
     regular file or a directory (a FIFO or a device is refused, never
     opened; the project's own files too); a link, a
     file that does not parse or an imported model with a structural
     problem is `import.unreadable` (error, semantic), naming the import,
     the file and the problem's code, never the file's contents beyond
     the parse error's own words. The imported project's semantic
     problems are its own (`validate` there), but those of what this
     project inlines (below).
  6. Then: this project itself (the same directory by `os.SameFile` on
     the opened roots, or the same namespace) is `import.self`; another
     import's directory or namespace is `import.duplicate` (both errors,
     semantic, the later entry unloaded). A copied project shares its
     source's ULIDs, so this is what keeps lookups unambiguous: an
     imported element is looked up only in the import whose namespace its
     URI carries, never by fragment alone, and never enters this
     project's identity logic (`meta.duplicate_id`, `ReleaseCopiedIDs`).
- **Races.** A directory swapped for a link after the walk can only lead
  somewhere under the same root: `os.Root` never leaves it.
- **The seam.** Core reads imports only through `Deps.Imports` (an
  `ImportOpener`: `Open(projectDir, path)`), natively the store's over the
  resolved `import_roots`; **nil is unavailable** (the browser, tests that
  do not set it): every import is then unloaded with one
  `import.unavailable` warning. So a clone reads, at most, the model files
  of DomainForge projects under a directory the user named.

### What is imported, and where names may stand

An imported project is loaded and resolved on its own (its context-local
names, its own `meta.refs`) into a separate `model.Project` beside this
one (`Import.Project`), never merged into it: no imported element is in
this project's `claims`, `Plan`, `Commit`, `Locate`, `ReferencesTo`,
`project delete`'s scan or `fmt`. Nothing writes an imported project, by
construction, and the commands refuse to try (`import.read_only`).

**Qualified names** take the import's name and a colon:
`RLTO:Leasing.RentalAgreement` (an object, always `Context.Object`: a bare
`RLTO:RentalAgreement` is not an object's name), `RLTO:Leasing` (a
context, on the command line), `RLTO:Tenant` (a term: everything after the
first colon is its name, exactly), `RLTO:REQ-012` (a requirement). The
import's name matches exactly; one that matches only ignoring case is
unknown, with a hint naming the import. A colon cannot appear in an
identifier, a `Context.Name` or a `REQ-nnn`, so `RLTO.RentalAgreement`
keeps meaning a context's object and nothing local reads as an import;
the one overlap is a local term holding a colon (below).

| Where a name is written | A qualified name |
|---|---|
| a field's embedded type (`type: RLTO:Leasing.Money`, `list RLTO:Leasing.Money`) | accepted when the imported object is a `value_object`; another kind is `import.not_importable` (hold it by `ref`) |
| a field's `ref` (`ref RLTO:Leasing.RentalAgreement`, `list ref …`) | accepted, any kind |
| `requirements:` on an object, rule or flow (`RLTO:REQ-012`; `req link RLTO:REQ-012 Units.Unit`) | accepted; `RLTO:Tenant` (no requirement ID) is `import.not_importable` |
| the glossary checks | an imported term or synonym satisfies `glossary.missing_term`, and only that: an imported term's `forbidden` words are not applied here |
| an entity's `aggregate:`, a transition's event, a step's aggregate and events, a failure's or interruption's event, an instance's object, a relation's `to:` | `import.not_importable`: behaviour and aggregates stay in the project that owns them. Every command, `apply` included, refuses to write one anew (`import.not_importable`, exit 2; some refuse it earlier, as `machine.bad_event`); one written by hand is never resolved to the imported element. A context map across projects (relations) is later |
| machines, states, transitions, rules, flows, steps | not importable: nothing can name them |

`import.not_importable` is an error, semantic. A qualifier that names no
declared import is `import.unknown` (error, semantic). A qualified name
into a loaded import that holds no such element is the usual problem
(`model.unknown_type`, `req.unknown`).

**References to an unloaded import** (any of its load problems,
`import.unavailable` included) are not reported one by one: the import's
own problem stands for them, as `model.schema_unchecked` does for schema
mappings, and expressions that read into its types are typed `dyn` (not
checked) until it loads.

**No transitive imports.** An imported project's own `imports:` are never
followed (so A importing B importing A is fine: each reads only the
other's own elements, and there is no loop to detect). What this project
**inlines** (the imported value objects it embeds, and what they embed
within their own project) must resolve there, or its schema would accept
anything: a field there that names one of the import's own imports is
`import.transitive` (an error), and one whose type does not parse or
resolve is `import.broken` (an error), both at the local field that embeds
it. An import whose project declares imports of its own, none of them
needed here, is one `import.transitive` warning. A source whose URL has a
credential-like query parameter is `source.url_token` (warning) here too
when this project's generated files carry it: a source of an inlined
element, or of an imported requirement an inlined object links or a local
object links (`RLTO:REQ-012`).

**Expressions** read an embedded imported value object's fields like a
local one's: rules, guards and effects type-check against them (an
expression type named `RLTO:Leasing.Money`), `rule test` and the
simulations bind payloads to them. Imported rules never run here.

**`meta.refs`** records a qualified name's element by its own URI
(`RLTO:Leasing.Money: df://gov.chicago.mcc.rlto/leasing/Money#01JD…`;
`RLTO:REQ-012: df://gov.chicago.mcc.rlto/requirements/REQ-012`), keyed by
the name as written. Its fragment is looked up only in that import: a
rename there still resolves here and warns `meta.stale_name` (`fmt` and
`apply` rewrite the local reference, as for a hand rename); a fragment
that is not there is `meta.dangling`, and the name resolves by name.
**An entry whose import is declared but not loaded is kept as it is** on
every write, so a write on a machine (or in a browser) that cannot read
the import never strips identities; an entry for an import no longer
declared goes, as for any name that does not resolve.

**Local terms holding a colon.** `term.reserved_colon` is an **error,
semantic**, when the part before the term's first colon is an import's
name, ignoring case (`RLTO:Tenant` in a project that imports `RLTO`), and
a warning otherwise. Semantic, so it never blocks writes, but no command
creates such a term or renames one to it (`term.reserved_colon`, exit 2;
`apply` included). On the command line `RLTO:Tenant` names the local term
when the import does not hold `Tenant` (so a hand-written one can be
renamed away), the imported one when only it does, and is ambiguous
(exit 2) when both do. A write command that has not loaded the import
(nothing in the model names it) takes the local term.

### Read-only, always

- **The read commands** resolve qualified names (`refs.go`'s
  `resolveRead`): `object show`, `term show`, `req show` and `context show`
  show an imported element, marked `import: RLTO` (read from its own
  project; no problems or source: its project's `validate` has them), and
  `export --import RLTO` (`model_get` with `import`) returns the imported
  project's own export, read-only, for an agent to see what it may name.
  A reference into an import that does not load fails with that import's
  problem (exit 3); one into a loaded import that holds nothing of the
  name is `model.not_found` (exit 3); one that is both a local and an
  imported element is `model.ambiguous` (exit 2).
- **Every other command** refuses an imported element: `rm`, `rename`,
  the edit commands, `source add|set|clear`, `schema map|unmap`
  (`import.read_only`, exit 2, before anything is written).
- **Writing a qualified name** as a value (`object field add Units.Unit
  rent RLTO:Leasing.Money`, `req link RLTO:REQ-012 Units.Unit`, an apply
  document) is an ordinary local edit, but never unchecked: a name not
  there before into an import the project does not declare is refused
  (`import.unknown`, exit 3), and one into an import that does not load
  here is refused with its problem (`import.unavailable`, exit 3). A name
  into a loaded import that holds no such element is written, as an
  unknown local type is (validation reports it). `req unlink` of an
  imported link needs no load.
- **Removing or renaming local elements** never touches imports, and a
  local element never shadows an imported one: their names differ by the
  qualifier.
- **The import commands** (CLI only; MCP has no new tool, by the tool
  policy: `model_apply` sets `imports:`, `model_get` reads them and an
  import's project):
  - `import list` (read-only): each import with its path, namespace, pin,
    current fingerprint and state (`loaded`, `changed`, or the code of
    the problem that keeps it from loading); it loads every import.
  - `import add NAME --path P --namespace N [--pin] [--if-not-exists]`
    adds one (a load problem comes back as a problem; the entry is
    written); `--pin` needs it to load.
  - `import rm NAME [--yes]` (destructive): the elements that still name
    the import are listed in `also_refs` as `broken`, and without `--yes`
    it is `confirm.required` (exit 2) when there are any; after it, they
    are `import.unknown`.
  - `import pin NAME|--all` writes the current fingerprints; an import
    that does not load is refused with its problem (exit 3).
  All four write only `domainforge.yaml`'s `imports:`, through `edit`.
- **`apply` and `export`.** `export` writes `imports:` as written, after
  `meta:`, and never imported elements (the document names them by
  qualified name, as the files do). In an apply document `imports:` is
  matched by name: absent or null keeps the project's; a present entry
  adds an import (it needs `path` and `namespace`) or updates that entry
  (a changed path or namespace drops what was loaded); an import the list
  leaves out is kept, with an `apply.not_in_document` warning (removing
  one is `import rm`, which confirms). A structural fault refuses the
  apply. So export → init → apply reproduces the imports, and a second
  apply changes nothing.
- **`project duplicate`** copies `imports:` as written (a relative path
  from the copy's directory may now name another place, which the checks
  report); `init --template` writes none; a zip export carries `imports:`
  as written and none of the imported files. **`project delete`** removes
  `imports:` with the other model sections and never anything of an
  import.

### Loading, fingerprints and caps

- **When.** Every operation that loads the project loads the imports its
  model names (field types, requirement links, `meta.refs` keys), once,
  shared by `edit`'s before and after validation; an edit that writes a
  name into another import loads that one too. The read commands load
  the import a reference names, even one nothing names yet; `import list`
  loads every entry and `import add` the new one, so each can be checked;
  `validate` and the other commands load only the imports the model names
  (an entry's shape is always checked). An import nothing names is not
  read (its terms then do not count for `glossary.missing_term`, and its
  load problem shows in `import list`, not in `validate`). A failure to load one never fails an
  operation: it is that import's problem, and its references stay
  unresolved. Nothing is cached across operations (a long-lived session,
  the TUI or MCP, may later keep an import keyed by its directory and a
  listing stamp).
- **Caps.** All the imports one operation reads together (across its
  loads), each file or directory counted once (listed or opened): at most
  10 000 files and directories and 256 MiB (the playground's caps for one
  project); the import that crosses them is `import.too_large` (error,
  semantic) and stays unloaded. Each file is parsed with the project
  files' limits (no collection aliases, sizes).
- **The fingerprint** (`model.ImportFingerprint`) covers what this project
  reads of the import: SHA-256 over one line per input, sorted by name
  (bytes), `<name>` NUL `<hex SHA-256 of its bytes>` LF, where the inputs
  are each model file read but `domainforge.yaml` (by its slash path:
  `glossary.yaml`, `contexts/leasing/objects/money.yaml`) and one entry
  `domainforge.yaml#model`, whose bytes are the lines `project.name=`,
  `project.namespace=`, `project.schemaorg_version=`, `meta.uri=`,
  `layout.glossary=`, `layout.requirements=`, `sources.base=`, each with
  its value quoted as Go's `%q` writes it, and LF. Its `imports:`, `gen:`
  and tool config are not in it, so two projects that import each other
  can both pin, and the import's generator settings never change it. It
  is not `bundle.Fingerprint` (which hashes every file, `gen/`
  included). Written `sha256:<64 hex>`.
- **Stale pins.** When `pin` is given and the fingerprint differs,
  `validate` and the edits warn `import.changed` with both fingerprints
  (hint `domainforge import pin NAME`) and go on with the files as they
  are; `validate --strict` makes it an error (exit 1), and a real `gen`
  run, `gen diff --check` and `gen check` refuse with `gen.blocked`
  (below). Without `pin` the import follows its files.

### Validate and generation

The codes; a load problem is at the import's entry in `domainforge.yaml`
(its line, `import NAME`), a reference's at the element that writes it:

| Code | Severity | Kind | Check |
|---|---|---|---|
| `import.not_allowed` | error | semantic | the path is outside every `import_roots` directory, passes a symbolic link, or cannot be checked for one |
| `import.not_found` | error | semantic | no directory at the path, or no `domainforge.yaml` with a `project:` in it |
| `import.unreadable` | error | semantic | a model file of the import is a link or does not parse, or the imported model has a structural problem |
| `import.namespace_mismatch` | error | semantic | the imported project's namespace is not the entry's |
| `import.self` | error | semantic | the import is this project (its directory, or its namespace) |
| `import.duplicate` | error | semantic | two imports of one directory or one namespace |
| `import.too_large` | error | semantic | the imports one operation reads are over their caps |
| `import.unknown` | error | semantic | a qualifier names no declared import |
| `import.not_importable` | error | semantic | a qualified name where it may not stand, or an embedded imported object that is not a value object |
| `import.broken` | error | semantic | an imported object this project inlines has a field whose type does not parse or resolve in its project |
| `import.transitive` | error / warning | semantic | an object this project inlines names one of its project's own imports (error); an import whose project has imports of its own, none needed here (warning) |
| `import.changed` | warning | | the import's fingerprint is not its `pin` (an error under `validate --strict`) |
| `import.unavailable` | warning | | imports cannot be read here (no `Deps.Imports`: the browser) |
| `import.read_only` | (command) | | exit 2: a command would change an imported element |

**Generation** ([generation.md](generation.md#imports)) inlines what this
project embeds, in both schema targets, with **this project's settings**
(`decimal`, `ids`, `strict_responses`, `source_keys`): a JSON Schema file
carries each imported value object it embeds (and their closure) under
`$defs` (`"$ref": "#/$defs/RLTOMoney"`); OpenAPI puts them in
`components.schemas` after the project's own (`RLTOMoney`,
`RLTOMoneyPatch`); each is marked `x-domainforge-import` (the import's
name and namespace, the object, the fingerprint). A `ref` to an imported
object is the imported identity field's own type (never this project's
`ids` format) with `x-domainforge-ref: RLTO:Leasing.RentalAgreement`.
TLA+ reads an embedded imported object's fields like a local one's
(`D_RLTO_Leasing_Money`); the docs target names imported elements as text.
Nothing of the imported project is regenerated. A real run, `gen diff
--check` and `gen check` refuse with `gen.blocked` while an import named
here does not load (`import.unavailable` included) or is not its pin
(`import.changed`); when any error blocking it is an `import.*` one, the check reports
`gen.blocked` alone (naming it), never `gen.out_of_date` for output a
machine without the import would give.
`gen/.manifest` records the fingerprint of each import the run read.

**What is published.** Inlining copies the imported value objects'
descriptions, constraints, rules (as `x-domainforge-rules`, their
requirement links qualified), lifecycles and sources (by this project's
`source_keys`, paths rebased to this project's source base or left out)
into this project's generated files. Import only what may be published
with this project's API documents.

**Later**: an opt-in external `$ref` to the imported project's published
schema by its `$id` (it would read and fingerprint the import's
`jsonschema` `base_uri`, `decimal` and `ids` settings and refuse a
mismatch with this project's, so the two documents never disagree on a
type).

**The browser.** The playground has no `Deps.Imports`: every import is
unloaded with `import.unavailable`, references to it are not errors,
`meta.refs` entries are kept, writes of new qualified names are refused
and real generation refuses. Later, an import there may name only a
sibling OPFS project, `path: ../<name>` with one `..` and a valid project
name (all OPFS projects on the origin are the user's own), read
consistently (`consistent` in `worker.js`) without taking its lock, under
the same caps; any other path is `import.not_allowed`.

**The TUI and the playground** (part B, later) will show imported elements
read-only and marked with their import; until then they show qualified
names as the text they are.

## Formatting

Model files are machine-formatted. Every DomainForge write produces the same
bytes for the same model: keys in the fixed orders above, lists in model
order, `meta:` last (its key carries the comment `# written by DomainForge;
do not edit`), two-space indentation, no line wrapping, no timestamps.
Strings that YAML would read as another type (`"30.1"`, `"true"`, and
`yes`, `no`, `on`, `off`, `y`, `n`, which YAML 1.1 readers take as
booleans) are quoted; text with tabs, carriage returns, other control
characters or Unicode line breaks, or multi-line text starting with a space
or tab, is written double-quoted with escapes. Every file is parsed back and
compared with the model before anything is written; a mismatch is
`model.render_mismatch` (exit 70, a bug) and nothing is written.

A write changes only what it must, and never loses work:

- **Only changed files are written**, each to a temporary file in the same
  directory, with a random name created exclusively (`.order.yaml.3f9a….tmp`,
  so a link planted at a temporary name is never written through), that is then renamed over the real one, so a
  crash leaves the old file or the new one. All writes happen before any
  removal The replacement keeps the old file's permissions, and a symbolic link
  (a `domainforge.yaml` shared between projects) is written through in
  place, so it stays a link.
- **A failed write can be retried.** Files written before the failure count
  as loaded, so running the same command again finishes the job.
- **A renamed context or object moves**: its new file is written, then its
  old file is removed, then any directory that leaves empty.
- **Only files the project was loaded from are removed.** A write compares
  each file it would replace or remove with the bytes it was loaded from, and
  stops with `model.conflict` (exit 5, nothing written) when one changed or
  was deleted since, when it would overwrite a file it never loaded, or when
  a context or object file it never loaded has appeared in a context it
  writes to. A model built in memory (`init`) has loaded nothing: it may
  create files but not overwrite them. `domainforge.yaml` is merged into
  rather than overwritten, unless it already holds another `project:`.
- **Case-insensitive disks** (macOS): when `contexts/ordering/…` is found as
  `contexts/Ordering/…`, files there are updated and created in place; the
  directory keeps its case and is never removed and re-created.

- **Comments in model files are not kept.** `context.yaml`, object files,
  `glossary.yaml` and `requirements.yaml` are rewritten from the model, so
  a comment written there by hand disappears on the next DomainForge write.
  Put prose in `description:`, `note:`, `definition:` or `body:`.
  `domainforge.yaml` is the exception (above).
- **Reading is strict.** An unknown key (a typo such as `requried:`), a
  repeated key, a value of the wrong shape, invalid UTF-8, or a second YAML
  document in the file (`---` followed by content; a bare trailing `---`
  is fine) is a `model.parse_error` with a `file:line`
  location, because a write would otherwise drop it silently. Every broken
  file is reported at once, and nothing is written until all of them read.
  A file that exists but cannot be read is `project.unreadable` (exit 4).
- **Only `.yaml` files directly in `objects/` are objects**, and in
  `flows/` flows. A `.yml` file or a directory there is reported as
  `model.ignored_file` (info).
- **Hand edits are welcome otherwise.** Inline (flow) and block styles, any
  key order and missing `meta:` sections all read; the next write
  normalises them.

## apply and export

`export` returns the whole model as one document: the same shapes as above,
nested as `contexts[].objects[]`, plus `glossary` and `requirements`.
`apply -f model.yaml` reads one, YAML or JSON (JSON is read as YAML).

```yaml
project: {name: Checkout, namespace: com.example.checkout, schemaorg_version: "30.1"}
meta:
  uri: df://com.example.checkout#01JD…
glossary:
  - name: Order
    definition: A customer's request to buy one or more products.
    meta:
      uri: df://com.example.checkout/glossary/Order#01JD…
requirements:
  - {id: REQ-001, title: Place an order, status: accepted}
contexts:
  - name: Ordering
    relations: [{to: Payments, kind: customer_supplier, role: downstream}]
    objects:
      - name: Order
        kind: aggregate
        fields:
          - name: customer
            type: ref Customer
            meta:
              uri: df://com.example.checkout/ordering/Order/customer#01JD…
        meta:
          uri: df://com.example.checkout/ordering/Order#01JD…
    meta:
      uri: df://com.example.checkout/ordering#01JD…
```

- **The document carries `meta:` too.** `export` writes each element's URI
  in a `meta:` with one key, `uri:`, beside it and last: the project's at
  the top level next to `project:` (as in `domainforge.yaml`), and one on
  each context, object, field and term. Requirements have none (their ID is
  their identity). `meta.refs` is not exported: it is derived on every
  write. Documents written by hand or by an agent can leave `meta:` out.
- **Getting the document.** In text mode (the default) `domainforge export`
  prints just the document as YAML, in the files' style, so
  `domainforge export > model.yaml` is ready for `apply -f`. With `--json`
  or `-o yaml`, or over MCP (`model_get`), the document is the envelope's
  `data`; that value, re-encoded on its own, is an apply document too
  (key order never matters to `apply`).
- **Giving the document.** The CLI reads `-f FILE`, or `-f -` for stdin;
  MCP (`model_apply`) takes the text in its `document` argument. Core never
  reads files: the generated command reads the file and passes its content.
  A document over 16 MiB is `apply.too_large` (exit 2); the CLI stops
  reading one byte past the limit.
- **YAML or JSON.** A document whose first character is `{` is read as JSON
  (every JSON escape works, surrogate pairs included), or as YAML when it
  is not valid JSON (a flow mapping such as `{contexts: [...]}`); anything
  else as YAML. Both are read as strictly as project files, with
  `document:line` locations. YAML aliases (`*name`) may stand only for a
  plain value: an alias of a list or mapping is a `model.parse_error`, in
  apply documents and project files alike, because expanding nested ones
  can make a few kilobytes enormous.
- **Matching:** an element matches by its `meta` URI fragment when present,
  otherwise by name within its parent; requirements match by ID and
  relations by `to:`. A fragment that belongs to some other element (an
  object of another context, or one the document already used) is warned
  about (`apply.id_in_use`) and ignored; the element then matches by name.
  Matching is within the parent: `apply` does not move an object between
  contexts. The top-level `meta:` gives the project its identity only when
  the project has none yet or is still empty (no contexts, terms or
  requirements: just `init`ed); otherwise the project keeps its own and
  `apply.id_in_use` says so.
- **Renames come first.** A fragment match under a different name is a
  rename, done as `object rename` and friends do it before anything else
  is applied: the element keeps its identity and every reference to it in
  the project follows, whether or not it had a `meta.refs` entry. The
  references the document itself writes (field types, `aggregate:`,
  relation `to:`) are then resolved against the renamed model. A name that
  no longer exists but is the old name of an element the document renames
  (its name in the project, or the name in its meta URI path) means that
  element. So a document that renames `Customer` to `Client` may say
  `ref Client` or still `ref Customer`, and applying it a second time
  changes nothing. A relation to a renamed context is the same relation, not
  a second one. All of a document's renames are made together (through
  temporary names), so swaps (`A` and `B` exchanging names) and chains
  (`A` to `B` while `B` becomes `C`) work in any order; a final name that
  is already taken is `model.duplicate_name`.
- **Unmatched elements are created**, appended after their siblings (on
  disk, contexts and objects are then in file order). A created element
  keeps the document's fragment as its identity when no element has it, so
  an exported document applied to an empty project reproduces its
  identities; otherwise it gets a new ULID.
- **Absent keeps, present sets.** For a matched element, a key the document
  leaves out keeps the project's value; a key that is present sets it, even
  to empty (`description: ""`, `enum: []`, `required: false`). A null
  value (`description:`, `description: null`, `fields: ~`) is the same as
  leaving the key out, everywhere, so it neither clears anything nor counts
  as a list of children. A partial
  document is therefore a patch: listing a context to reach one of its
  objects does not clear the context's description. New fields are
  appended; `apply` does not reorder existing ones.
- **Machines, rules and flows** match like the rest: by meta fragment,
  else a machine, state or flow by name, a transition by `From:Event:To`
  (with the document's state names read after its renames, so an old state
  name still works), a rule by `id` and a step by `command`. A fragment
  match under another name renames (states rewrite their transitions; a
  rule takes the new ID). A rule's `tests`, a step's `failures`, a
  flow's `instances` and `interruptions` and a transition's `actions` are
  values: a present list replaces the whole list (`tests: []` clears
  it); an instance's `start` is read after the document's state renames,
  like a transition's states. A transition's `effects` are a value too: a
  present mapping replaces the whole mapping (`effects: {}` clears it),
  absent or null keeps it, and a null value inside one (`effects:
  {attempts: null}`) is a key left out. An instance's `with` is part of
  its instance, so it goes with the list (an instance written without
  `with` has none; a null value inside it is a key left out). They are flagged `apply.not_in_document`
  when their parent lists that kind (`machines:`, `states:`,
  `transitions:`, `rules:`, `flows:`, `steps:`) or the document is a whole
  model.
- **Sources, external IDs and shards**: an element's
  `sources` is a value like a rule's `tests` (a present list replaces it,
  `[]` clears, absent or null keeps; [Sources](#sources-citations-and-code-locations)),
  a requirement's `external_id` is text like its `title`, and a term's or
  requirement's `shard` places or moves it ([Sharded glossary and
  requirements](#sharded-glossary-and-requirements)).
- **Event names.** Each event name the document writes or changes (a new
  transition or one whose event changed, a step's `event:`, a new
  failure's or interruption's `event:`) must be one a command can write: an identifier or
  `Context.Event`. Anything else is `machine.bad_event` and refuses the
  whole apply (exit 2, nothing written, each at its `document:line`);
  `init --template` and `project duplicate` refuse it the same way. An
  event that names nothing (an unknown context, a qualified or bare name
  that names no object) or an object that is not an event is a dangling
  reference like any other: apply never creates the event (unlike
  `machine transition add`) and never refuses (unlike the edit commands),
  it reports `machine.unknown_event` or `machine.not_an_event` with
  `ok: true`, as `validate` does. The commands write such states (`rm`
  never rewrites references; `object edit --kind` and `object mv` change
  what a name means), and states the commands can write round-trip:
  export then apply reproduces them, into the same project (a no-op) or
  into an empty one.
- **Add and update only.** `apply` never deletes. Elements missing from the
  document are kept, so a partial document is a safe patch.
- **Delete candidates are warnings.** For each element the document leaves
  out, `apply` reports `apply.not_in_document`, a warning that names the
  element's URI with a hint (`domainforge object rm …`). The exit code
  stays 0.
  - Children are flagged only when their parent is in the document and
    lists that kind of child (`objects:`, `fields:`, `relations:`), or the
    document is a whole model. A document that lists the Ordering context
    with two of its five objects flags the other three, but says nothing
    about Payments; one that lists Ordering only to change its
    description flags nothing.
  - Contexts, terms and requirements are flagged only when the document has
    a `project:` section, which marks it as a whole model.
  - Removal stays explicit: the `rm` commands, or a later `--prune` behind
    `--yes`.
- **Validated before writing.** After merging in memory, `apply` validates
  the whole model (with the schema database when one is installed). A
  structural error refuses the write (exit 1, see [validate](#validate));
  semantic errors come back with the result and the write goes ahead. A
  document that cannot be applied at all (unparseable, an element with no
  name, two elements that match the same one, a rename to a taken name) is
  exit 1 and changes nothing.
- **Round trip:** `export` then `apply` of its output changes nothing and
  reports no problems (beyond what `validate` already reports for the
  project: without a schema database, that is one
  `model.schema_unchecked` warning). The checkout example's tests rely on it, so writes are
  deterministic: fixed key order, lists in file order, `meta:` last, and no
  timestamps in model files. Applying the same document twice is a no-op.
- **`--dry-run`** returns the same data and problems without writing (see
  [Write results](#write-results)). A dry run that would fail fails the
  same way: with errors there is no data, as for every command.
- **`--check-unchanged`** (`check_unchanged`) is a dry run that fails
  (exit 1, `apply.would_change` per element it would create or update and
  per file it would write) unless applying the document would change
  nothing: the CI gate "the committed model is what this document says".
  It is one-directional, like the document: elements the document leaves
  out stay `apply.not_in_document` warnings and never fail it
  ([contract.md](contract.md#checks)).

## Commands

| CLI | MCP tool | What it does |
|---|---|---|
| `init <name>` | `project_init` | Create a project in the project directory (`--project`, default the current one) |
| `validate` | `validate` | Check the model; exit 1 on errors (`--strict`: a stale import pin too) |
| `export` | `model_get` | The whole model as one document (`--import NAME`: an import's project, read-only) |
| `apply -f FILE` | `model_apply` | Merge a document into the model; `--check-unchanged`: exit 1 if it would change anything |
| `fmt` | `model_fmt` | Rewrite stale names, give elements without an identity one, and write every file in canonical form |
| `rm <ref>` | `model_rm` | Remove any element; needs `--yes` ([Edit commands](#edit-commands)) |
| `rename <ref> <new>` | `model_rename` | Rename any element, or move an object (`Context.Name`) |
| `schema map <target> <term>`, `schema unmap <target>` | `schema_map`, `schema_unmap` | Map an object to a type (`--field F=P`: and fields of it, one write) or a field to a property; unmap |
| `schema suggest <object>`, `schema suggest --all \| --context C` | `schema_suggest` | Rank mappings for an object and its fields; a batch: every unmapped object and field |
| `rule test [rule]` | `rule_test` | Run a rule's cases, or evaluate a rule, field constraint, guard or ad-hoc expression on a payload; with no rule, every rule's cases; exit 1 on a failing case |
| `machine simulate [machine]` | `machine_simulate` | Step a lifecycle through events with sample payloads; with `--flow` and no machine, run the flow (as `flow simulate`) |
| `flow simulate <flow>` | `machine_simulate` with `flow` and no `machine` | Run a flow's steps end to end ([Running a flow](#analysis-and-simulation)); `--expect END[@STEP]`: exit 1 on another end |
| `machine`, `flow`, `rule` … | (CLI only) | Add, list, show, edit, analyse; see [Edit commands](#edit-commands) |
| `context`, `object`, `object field`, `term`, `req` … | (CLI only) | Add, list, show, edit, rename, move and remove one element at a time |
| `source add\|set\|clear REF`, `source list [--path P] [--url U] [--ref T] [--within REF]` | (CLI only) | Change an element's sources; list every element's sources, filtered: which elements cite a file, a URL or a citation ([Sources](#sources-citations-and-code-locations)) |
| `import list\|add\|rm\|pin` | (CLI only: `model_apply` sets `imports:`, `model_get` with `import` reads an import's project) | Import other projects read-only ([Federation](#federation-imports)) |
| `gen diff`, `gen trace` | `generate`, `trace` | Generate OpenAPI and JSON Schema (a dry run by default over MCP), and trace output to the model; `gen openapi\|jsonschema\|all\|targets` are CLI only ([Generation](#generation)) |

**init** writes `domainforge.yaml` (name, namespace, `schemaorg_version`,
the project's `meta:`), `glossary.yaml` (`terms: []`) and
`requirements.yaml` (`requirements: []`).
- `--namespace` defaults to `com.example.<name in kebab-case>`, with an
  `init.default_namespace` info problem saying so. A name with no ASCII
  letters or digits needs `--namespace`.
- `--schemaorg-version` defaults to the installed database's release, else
  `30.1`.
- `--template` takes `blank` (the default), `crud`, `commerce`, `booking` or
  `event-sourced` ([Templates](#templates)); anything else is
  `init.bad_template` (exit 2) listing them.
- A `domainforge.yaml` that already has `project:` is `project.exists`
  (exit 5). One that holds only tool config gets `project:` and `meta:`
  added, keeping the rest. Any other model file already there is
  `model.conflict` (exit 5).
- The directory must exist. A model file already under `contexts/` is
  `model.conflict` too: init does not adopt files it did not write.
- The name may not be empty, contain control characters or line breaks
  (U+2028 and U+2029 too; format characters such as a zero-width joiner
  are allowed), or be longer than 128 bytes (`project.bad_name`); the namespace is
  reverse-DNS (`project.bad_namespace`); `--schemaorg-version` is digits
  and dots (`project.bad_version`). `project edit` and `project duplicate`
  check the same way with the same codes.

### Templates

A template is an apply document embedded in the binary. `init --template`
applies it to the new project in memory before anything is written, so the
template's files are part of init's one plan (a dry run lists them all)
and its elements get identities like any other. The document has no
`project:` section that counts: the project keeps the name, namespace and
release init was given. Every template validates with no errors and
generates cleanly (`TestTemplates_ValidateAndGenerate`).

| Template | What it starts with |
|---|---|
| `blank` | Nothing: `domainforge.yaml`, an empty glossary and no requirements |
| `crud` | Context `Catalog` with the aggregate `Item` (`id`, `name`, `description`, `createdAt`), its glossary term and requirement `REQ-001` |
| `commerce` | The checkout example (`examples/checkout/model.yaml`, byte for byte: `internal/core/templates/commerce.yaml` must stay a copy, which a test checks) |
| `booking` | Context `Booking`: aggregates `Resource` and `Booking`, a lifecycle `Requested → Confirmed → Cancelled / Completed` whose confirm is guarded (`event.confirmedAt < startsAt`), rule `R-001` (a booking ends after it starts) with test cases, its events and a requirement |
| `event-sourced` | Context `Accounts`: aggregate `Account` with six domain events, a lifecycle (`Open`, `Frozen`, `Closed`) driven by them with a guarded withdrawal, rule `R-001` with test cases, and the flow `WithdrawMoney` |

**validate** returns a summary (`files` checked, and counts of `errors`,
`warnings` and `info`) with the problems. With errors it exits 1, and data
is `null`, as for any failure. Schema mappings are checked against the
installed database. When there is none (or it cannot be opened), one
`model.schema_unchecked` warning says so, with the hint `domainforge db
pull`.

**fmt** reports how many stale names it rewrote (`renamed`) and the files it
wrote.

### Write results

`init`, `apply` and `fmt` report the files a write touches, in path order:

```json
{"op": "update", "path": "contexts/ordering/objects/order.yaml",
 "added": 2, "removed": 2, "diff": "--- a/contexts/…\n+++ b/contexts/…\n@@ -8,7 +8,7 @@\n…"}
```

- `op` is `create`, `update`, `move` (a renamed context or object: `from`
  is removed and `path` written) or `delete`.
- `added` and `removed` count lines exactly, except where two versions of a
  file differ in more than 2000 lines between two lines they share
  uniquely; that part is then counted as replaced whole.
- `diff` is present on dry runs only. It is a unified diff with three lines
  of context: `a/` is the old file and `b/` the new one, `/dev/null` stands
  for none, and `\ No newline at end of file` is marked. `git apply` and
  `patch -p1` read the diffs of creates, updates and deletes; a move's diff
  compares the old file with the new one but carries no rename header.
- Identities minted on a dry run are placeholders: the real run mints its
  own.

`apply` also lists the document's elements it `created` and `updated`
(`object Ordering.Order`, `field Ordering.Order.total`, `term Order`,
`requirement REQ-001`, `project`; a relation change counts as its
context's). A repeated apply reports both empty and no files.

## Edit commands

The edit commands change one element at a time, through the same load,
validate and write path as `apply` (`internal/core/edit.go`; see
[Edits](#edits) below: `--dry-run`, `--if-not-exists`, `--yes`, and
problems that are the ones the change introduces).

| Noun | Commands |
|---|---|
| `context` | `add NAME [--description]`, `list`, `show NAME`, `rename OLD NEW`, `rm NAME`, `relate FROM TO --kind K [--role] [--note]`, `unrelate FROM TO` |
| `object` | `add Ctx.Name --kind K [--aggregate] [--description] [--schema]`, `list [--context] [--kind]`, `show REF`, `edit REF [--kind] [--aggregate] [--description] [--schema]`, `rename REF NEW`, `mv REF CONTEXT`, `rm REF` |
| `object field` | `add OBJ NAME TYPE [--required] [--identity] [--description] [--schema] [--custom] [--enum a,b]`, `edit REF …`, `rename REF NEW`, `mv REF --before\|--after FIELD`, `rm REF` |
| `term` | `add NAME [--definition] [--synonym …] [--forbidden …] [--shard S]`, `list`, `show NAME`, `edit NAME …`, `rename OLD NEW`, `rm NAME` |
| `req` | `add --title T [--body] [--status] [--acceptance …] [--external-id X] [--shard S]`, `list [--status]`, `show ID`, `edit ID …`, `link ID OBJ`, `unlink ID OBJ`, `rm ID` |
| `schema` | `map TARGET TERM`, `unmap TARGET [--custom]`, `suggest OBJ [--type T] [-n N]`, `suggest --all\|--context C [-n N]` |
| `machine` | `add OBJ[#name] [--field] [--description]`, `list [--context] [--object]`, `show M`, `edit M [--field] [--description]`, `analyze M`, `simulate M [--from S] [--event E[=PAYLOAD]]… [--object PAYLOAD] [--flow FLOW [--instance NAME] [--interrupt WHEN]]` |
| `machine state` | `add M NAME [--initial] [--terminal] [--description]`, `edit M/STATE [--initial] [--terminal] [--description]` |
| `machine transition` | `add M FROM TO --event E [--command VERB] [--guard CEL] [--effect FIELD=CEL …] [--action …] [--description]`, `edit M/FROM:EVENT:TO [--event] [--command] [--guard] [--effect FIELD=CEL …] [--effects-clear] [--action …] [--description]` (`--effect` repeats and splits at the first `=`; `FIELD=` with nothing after removes that effect; `--effects-clear` removes them all first, so `--effects-clear --effect a=1` replaces them) |
| `flow` | `add Ctx.Name [--description] [--requirement …]`, `list [--context]`, `show FLOW` |
| `flow step`, `flow failure` | `step add FLOW COMMAND [--actor] [--aggregate \| --instance \| --instances A,B] [--event] [--policy]`, `step edit FLOW/COMMAND [--actor] [--aggregate] [--instance] [--instances A,B] [--event] [--policy]` (setting one of `--aggregate`, `--instance` and `--instances` to a value clears the others; `--instances` with one name writes `instance:`), `failure add FLOW/COMMAND --when T [--event] [--instance \| --instances A,B] [--compensation]`, `failure edit FLOW/COMMAND WHEN [--when] [--event] [--instance] [--instances A,B] [--compensation]` (an empty value clears; setting `--instance` or `--instances` clears the other), `failure rm FLOW/COMMAND WHEN` (its text or number) |
| `flow instance` | `add FLOW NAME --aggregate OBJ [--start STATE] [--with FIELD=VALUE …] [--shared]`, `edit FLOW NAME [--name NEW] [--aggregate] [--start] [--with FIELD=VALUE …] [--with-clear] [--shared=true\|false]` (`--name` renames it: every step's, failure path's and interruption's `instance:`/`instances:` that names it follows, listed as rewritten) (`--start ''` clears; `--with` repeats, splits at the first `=`, reads VALUE as a YAML or JSON value, `FIELD=` removes it; `--with-clear` removes them all first), `rm FLOW NAME` (lists the steps, failure paths and interruptions that name it, which become `flow.unknown_instance`) |
| `flow interruption` | `add FLOW --when T [--event] [--instance \| --instances A,B] [--compensation]`, `edit FLOW WHEN [--when] [--event] [--instance] [--instances A,B] [--compensation]` (as `failure edit`), `rm FLOW WHEN` (its text or number) |
| `rule` | `add OBJ [--expression CEL] [--message] [--severity] [--requirement …] [--id]`, `list [--context] [--object] [--kind] [--enforcement]`, `show R`, `edit R …`, `test R [--payload] [--expect] [--expression]` |
| `rule case` | `add R [--payload P] --expect pass\|fail [--name]` (no payload: `{}`), `edit R CASE [--payload] [--expect] [--name]`, `rm R CASE` (CASE: its name or number) |
| `object field` (constraints) | `add`/`edit … [--min N] [--max N] [--min-length N] [--max-length N] [--pattern RE] [--format F]` (on edit, `''` clears) |
| (root) | `rm REF [--kind K]`, `rename REF NEW [--kind K]` |

**References.** Objects are `Context.Object`; a bare `Object` works when
only one context has it, else it is `model.ambiguous` (exit 2) listing the
candidates. Fields are `Context.Object.field` (or `Object.field`), terms
their full name, requirements `REQ-nnn`, relations `From -> To`, and machines, states,
transitions, rules, flows and steps as in
[Identity, URIs and references](#identity-uris-and-references). Any
element can also be named by its meta URI (the `uri` problems carry): the
fragment finds it, and the URI must carry the project's namespace and the
path shape of its kind. A term whose name holds `->` is read as a relation
unless `--kind term` says otherwise. `object field mv`'s `--before` and
`--after` take a bare field name or a qualified one of the same object. `rm` and `rename` take any kind, and `--kind` narrows a
name that is, say, both a term and an object (`Order`).

(`--shard` on `term add|edit` and `req add|edit`, `--external-id` on `req
add|edit`; requirement references accept an external ID; `source
add|set|clear|list`. See [Sources](#sources-citations-and-code-locations),
[External IDs](#requirementsyaml) and [Sharded glossary and
requirements](#sharded-glossary-and-requirements).)

**Edit options are patches.** `edit` applies only the options given; an
empty value clears (`--description ''`, `--enum ''`), and booleans take
`--required=false`. `--synonym`, `--forbidden` and `--acceptance` repeat and
are never split, so text may hold commas; on `edit` they replace the whole
list. `--enum` is comma-separated.

**Removal** (`rm` and the per-noun `rm`) removes the element and what it
contains: a context with its objects, an object with its fields. References
to it are not rewritten or removed; they stay as written and validation
reports them (`model.unknown_type`, `model.unknown_context`,
`ddd.entity_without_aggregate`), so nothing a person wrote disappears
silently. Without `--yes` those are exactly the problems listed. The
`meta.refs` entries that pointed at the removed elements are dropped, so the
names report as unknown rather than `meta.dangling`. A requirement is the
exception: its links (`requirements:` on objects) go with it and are listed
in `also`. Removing a relation (`context unrelate`, or `rm 'A -> B'`) or a
link (`req unlink`) breaks nothing and needs no `--yes`. `also` also lists
the references a removal breaks, and those a rename or move rewrites.

**Renames and moves** keep identity (see [Renames](#system-metadata-meta)).
A rename or move onto a taken name is `model.duplicate_name`, exit 5 here
(a conflict with the project) and exit 1 from `apply` (a bad document).
`object mv Ctx.Obj Other` (or `rename Ctx.Obj Other.Name`) moves the file
and rewrites every reference to the object and every reference it makes in
the form its new place needs: bare within a context, `Context.Name` across
contexts. An entity moved away from its aggregate keeps its `aggregate:`,
now qualified, and validation warns (`ddd.entity_without_aggregate`).

**Requirements.** `req add` takes one more than the highest `REQ-nnn` in
use (at least three digits); removing the highest frees its number.
`--if-not-exists` matches by title. `--status` defaults to `draft`.

**Glossary terms are linked by name.** The format has no link from a term
to an object, and none is added: an object or field named like a term or
one of its synonyms (ignoring case, spaces and underscores) is that term
(`term show` lists them as `used_by`, and forbidden words as
`forbidden_uses`). So the plan's `term link` is not a command; renaming the
object or the term is how the two are kept together.

**Mappings.** `schema map OBJ TYPE --field FIELD=PROPERTY …` maps the
object and the named fields of it in one write, all or none (a field
that is not there, `model.not_found`, exit 3, or a term that does not
check writes nothing; a mapped field is no longer custom; with no database one `model.schema_unchecked` warning names every term not checked); the
playground's Map N to Object is that one write. `schema map` (and
`--schema` on `object add|edit` and `object field add|edit`) checks the term against the installed database through
the same lookup as validation, which never downloads one:
- an object maps to a type or enumeration, a field to a property
  (`schema.wrong_kind`, exit 2, otherwise);
- a term the database does not have is `schema.not_found` (exit 3), unless
  the database is another release than the project pins: then it is
  allowed and validation warns;
- with no database the mapping is written with a `model.schema_unchecked`
  warning;
- a field mapped to a property that is not defined on its object's mapped
  type or any of its supertypes is a `schema.out_of_domain` warning (from
  `validate` too). The checkout example therefore leaves `Order.total`,
  `OrderLine.sku` and `Payment.method` unmapped (`custom: true`): schema.org
  defines `totalPaymentDue` on `Invoice`, `sku` on `Product` and `Offer`, and
  `paymentMethod` on `Order` and `Invoice`, not on `PayAction`.

A field is mapped or custom, not both: mapping a field clears `custom`,
`--custom` (on `field edit` or `schema unmap --custom`) clears its mapping.

### Edits

The edit commands share one write path (`internal/core/edit.go`), so they
behave alike:

- **`--dry-run`** (`dry_run`) returns the same data, with unified diffs,
  and writes nothing.
- **An edit writes only the files its own change touches** when what else
  is pending is content only. The project is first normalised in memory
  (identities for elements without one, meta URIs refreshed) and planned.
  If that plan only updates files in place, each file keeping its element
  (a comment written by hand, a field with no identity yet, a reference to
  an element renamed by hand whose file was renamed too), only files whose outcome differs between it
  and the plan after the change are written (and any file that newly
  writes an identity a written file refers to); the rest is left for `fmt`
  and reported once as `model.pending_fmt` (info, hint `domainforge fmt`).
  If it creates, deletes or moves a file, or moves an identity between
  files (a rename or swap by hand, a copied or added file), the edit writes
  the whole normalisation with its change, as `fmt` would, and reports
  `model.normalised` (info) listing the extra files. If the project has a
  structural problem (a reserved or invalid name, two files for one name),
  the edit that fixes it writes the whole changed model, gated as usual on
  the result; an unrelated edit is refused until it is fixed.
  Stale names in references are left for `fmt` either way.
- **Safety net.** Before writing, an edit loads its planned result in
  memory. It is refused with `model.conflict` (exit 5, hint `domainforge
  fmt`) and nothing is written if an element the files held would be lost
  though the change kept it, an element the change removed would remain, or
  the files would gain a structural problem (a duplicate name or identity,
  a file that does not read) they do not have now. `apply` and `fmt` get
  the same check without the removal case: no element on disk may
  disappear and no structural problem may appear.
- **`action`** says whether the change altered the model: `unchanged` when
  it did not (an add with `--if-not-exists` of an existing element, an edit
  to the current values), whatever else is pending.
- **Gating.** A change that would leave a structural error is refused
  (exit 1, every problem listed); semantic problems (an unknown type, say)
  come back with `ok: true`, as for `apply`. A conflict with the disk
  (`model.conflict`, exit 5) is found before any confirmation.
- **Problems are what the change introduces**: those validation finds after
  it, on the normalised project, that it did not find before, matched by
  code, element URI and message. For a rename or move, the renamed
  element's old and new names are blanked out of messages before matching,
  so a problem that only changes its wording is not new; problems about
  its name itself (`glossary.*`, `model.invalid_name`) are always reported.
  `validate` reports everything; `totals` counts it (below). `apply` and
  `fmt` go through the same path without normalising first, write every
  file that differs and report every problem, as before.
- **Confirmation.** Removals (`rm`, `context rm`, `object rm`, `object
  field rm`, `term rm`, `req rm`) need `yes` (`--yes`). Without it nothing
  is written, and the error (exit 2) is a `confirm.required` problem
  followed by every problem the removal would leave, so an agent can see
  what breaks before confirming; its hint is the command with `--yes`. A
  dry run needs no `yes`, nor does removing a relation (`rm 'A -> B'`,
  `context unrelate`) or a link (`req unlink`): nothing refers to those. On
  a terminal (stdin and stderr), without `--no-input` and in text mode, the
  CLI asks instead: what needs confirming in a few words, what it would
  break, then `Go ahead? [y/N]`. `project delete` is never asked: it needs
  the name typed too (`--confirm-name`). Messages name no CLI flags; the
  text renderer appends the flags that confirm to a `confirm.required`
  message, keyed on the code and the command's input: `(--yes)`, or
  `(--yes --confirm-name NAME)` for `project delete`.
- **Idempotency.** Adds fail with `model.exists` (exit 5) unless
  `--if-not-exists`, which then changes nothing (`action: unchanged`). A
  context or object whose name differs only in case or underscores
  (`Order_Line`, `orderline`) counts as the same. Linking, relating,
  mapping and editing to the current values change nothing too.
- **The result** (`EditOut`) has the `action` (`created`, `updated`,
  `renamed`, `moved`, `removed`, `unchanged`), the `element` as it is named
  now and its `uri`, with `element_ref` (`kind`, `label`, `uri`, `paths`:
  the files that hold it) for programs; `also` and `also_refs`: elements
  removed with it (a context's objects and flows, a machine's states and
  transitions, a flow's steps, a requirement's links) and
  references it broke (`rm`) or rewrote (`rename`, `object mv`); each
  `also_refs` entry says which in `relation`: `removed`, `broken` (kept,
  now pointing at a missing element), `rewritten`, `created` (a
  transition's new event), `changed` (another state no longer initial),
  `linked` or `unlinked` (`req link`, `req unlink`, `rule link`, `rule
  unlink`); text output prints it
  after the element, `also object Payments.Payment (removed)`; `files`;
  and `totals` (`errors`, `warnings`, `info`): every problem in the model
  after the write, so a front end can update its summary without
  validating again. They count the model as written plus the pending
  normalisation (identities, refreshed URIs); when `model.pending_fmt` is
  reported, `validate` on the files may differ by the `meta.*` warnings
  that normalisation would clear.
- **Reads and downloads.** Edits, `schema map` and `validate` never
  download the schema database: they check through the installed one or
  report `model.schema_unchecked`. `schema search` and `schema suggest`
  may install it first when `db.auto_pull` and `db.url` are set, as the
  first search always could.
- **`context edit`** changes a context's description (`--description`;
  empty clears). **`object show --source`** (`source`) also returns the
  object's file as it is on disk, for front ends that show it (an
  unreadable file is `file.unreadable`, exit 4). **`term list --usage`**
  adds `usage`: per term, in glossary order, the objects and fields named
  like it or a synonym (`used_by`) and like a forbidden word
  (`forbidden_uses`), in one read (`term show` per term gives the same).
- **References** by meta URI must carry the project's namespace and the
  path shape of the element's kind (`df://ns/ctx`, `/ctx/Object`,
  `/ctx/Object/field`, `/glossary/Term`, `/requirements/REQ-nnn`); others
  are `model.not_found`.

### schema suggest

`schema suggest Ctx.Obj` is the mapping view. It reads the project and the
database and writes nothing.

- **Without `--type`, for an unmapped object**, it ranks schema.org types:
  a hybrid search for the object's name (split into words), description and
  field names, keeping types and enumerations (`types`, default 10).
- **With `--type`, or for a mapped object** (its mapping is the type), it
  scores every property of the type, its own and inherited, against each
  field (`fields[].candidates`, default 3 per field, best first). Each
  candidate has `score`, its `name` part, its `semantic` part, `from` (the
  type that defines it) and `range`; each field shows its current `schema`
  and `custom`.

For a field f and a property p:

```
name     = max(cover, levsim)
cover    = (shared words / f's words) · (shared words / p's label words)
levsim   = 1 - editdistance / longer length when above 0.7, else 0
desc     = share of f's words (its name and description, and the name and
           mapped type of the object it holds) found in p's label or description
lexical  = 0.85·name + 0.15·desc
semantic = clamp((cos(f, p) - 0.25) / 0.5, 0, 1)
score    = 0.5·lexical + 0.5·semantic      (lexical alone without embeddings)
         + 0.3 if p's range holds the mapped type of the object f holds
         + 0.1 if p's range holds f's primitive as a schema.org data type
           (datetime is DateTime, string Text, integer Integer, ...)
           (a range bonus only when lexical or semantic is above 0)
score    capped at 1, rounded to 3 places; candidates under 0.2 are left out
```

`cover` makes one shared word weak when either side has more (`id` in
`paymentMethodId` is a third of the label). An identity field gets only
identifier properties, with a name part of at least 0.6: `identifier`,
`sku`, or a label ending in `id`, `number` or `code` whose other words name
the object or its type (`orderNumber` for an `Order`), never another
thing's ID (`taxID`, `paymentMethodId`). `next` proposes mapping a field
only when its best candidate scores 0.6 or more, and never an identity
field (often an internal key: its candidates are listed, the choice is
left to you).

**A batch** (`schema suggest --all`, or `--context C` for one context's
objects; MCP `all: true` or `context`) gives one row per target in one
envelope, `data.targets` (a flat list, model order; `data.batch` is true,
`types` and `fields` empty, `for` the context or empty): each unmapped
object (`kind: object`, its `types` ranked as above) and each unmapped,
non-custom field of a mapped object (`kind: field`, its `candidates`
against the object's mapping, `type`). An unmapped object's fields are not
rows: there is no type to score them against until it is mapped. Each row
is exactly what single suggest gives that object or field (`-n` applies per
row), with its own `mode`; the batch's `mode` is `hybrid` only when every
row's is. A batch takes no `--type`, and an object with a batch flag is a
usage error (`model.bad_value`), as is no object and no batch flag.

- The rows are counted before the database is read: more than 200 is
  `schema.suggest.too_large` (exit 2, nothing read; narrow it to a context
  or one object).
- Mapped objects of one type share one property match (one embedding
  call; 200 rows stay under the hosted API's 1024 texts); each unmapped
  object is one type search (the seam has no batch search, so a batch
  makes at most 200). A search that fails (no database, a cancel) fails
  the batch, as it does single suggest.
- A 30-second budget bounds the calls, as a deadline on their context
  (so one slow call cannot overrun it) and between them: past it the rows
  not reached are left out and one `schema.suggest.unfinished` warning
  counts them (exit 0). The caller's cancel still fails the batch.
- A mapping the database does not have, or that is not a type, is a
  warning on each object mapped to it (its code, `schema.not_found` or
  `schema.wrong_kind`), and its fields get no rows; the other rows still
  come. Any other error (a failed auto-pull, the hosted API's
  `api.too_large` or `api.bad_request`, a mapping that is not a schema.org
  id) fails the batch with single suggest's exit, at the first call.
  `search.semantic_disabled` is said once.
- `next` proposes up to 10 mappings in row order: an object's best type,
  a field's best candidate under the same rule as single suggest.

Words split names at case changes, digits and underscores, in lower case
with a plural `s` and a past `-ed` dropped (`orderedItems` is `order
item`); descriptions lose stopwords. `cos` compares the field's text (`placed at: when it was
placed`, embedded as a query) with the property's stored vector, through
the same embedding server and parity check as search; without one, `mode`
is `keyword` and a `search.semantic_disabled` warning says why. The
weights are a first guess, checked against a subset of the real schema.org
30.1 vocabulary (`internal/schemadb/schemadbtest/testdata/checkout-30.1.jsonld`, the
terms the checkout example touches; `TestSchemaSuggest_RealVocabulary`)
keyword-only and with the fake embedder; they are untested with a real
embedding server, and the plan's labelled set should retune them.

## validate

`validate` returns problems in the usual envelope. Errors make it exit 1;
warnings do not. Each problem's location is `file:line (Element.field)`
(`contexts/ordering/objects/order.yaml:10 (Order.customer)`); elements not
yet written have no line. A problem about an element that has an identity
also carries its meta URI in `uri`, so a front end can find the element by
fragment whatever its line is now. The checks:

| Code | Severity | Kind | Check |
|---|---|---|---|
| `model.duplicate_name` | error | structural | two objects, contexts, fields of one object, terms, requirement IDs, machines of one object, states of one machine, transitions of one machine (`From:Event:To`), rules of one object, flows of one context, steps of one flow or instances of one flow share a name in one scope (terms and requirement IDs across shards too), or two names map to the same file (`OrderLine`, `Order_Line`) |
| `model.duplicate_relation` | error | structural | a context has two relations to the same context |
| `model.invalid_name` | error | structural | a context, object, field, machine, state, flow, step (command) or flow instance name is empty or not an identifier, or a rule has no ID; any name, ID, glossary term or part of a name reference is over 128 bytes A warning (not structural) for a rule test case named by a number |
| `model.reserved_name` | error | structural | a context is named `glossary` or `requirements`, or an object is named after a primitive, `ref` or `list` |
| `model.invalid` | error | structural | more than 64 effects on one transition, or an effect key that is not an identifier; a value outside its vocabulary: object kind, relation kind or role, requirement ID or status, rule ID (`R-nnn`), severity or test expectation; a missing project name; a namespace that is not reverse-DNS style (two or more dot-separated labels of letters, digits and hyphens: `com.example.checkout`); text that is not UTF-8 (a field's pattern and format included); a pattern over 4 KiB or a format over 128 bytes. More than 64 sources on an element, a source field over its limit or holding a hidden rune or line break ([Sources](#sources-citations-and-code-locations)); an `external_id` over 128 bytes, not one line, with space at an end, starting with `-`, or shaped like `REQ-nnn`, `R-nnn`, `Name:REQ-nnn` or `df:`; a shard or shard directory that is a symbolic link; a `sources.base` that is not `..` segments then a clean path |
| `model.invalid_type` | error | structural | a field type does not parse (`list<`, `ref uuid`, `ref list X`) |
| `model.unknown_type` | error | semantic | a field type is neither a primitive nor a known object |
| `model.unknown_context` | error | semantic | a relation or a qualified reference names a missing context |
| `model.schema_unknown` | error | semantic | a `schema:` mapping is not in the pinned schema.org database (a warning when the installed database is another release; see below) |
| `req.unknown` | error | semantic | an object links a requirement that does not exist |
| `req.duplicate_external_id` | error | semantic | two requirements have one `external_id` (ignoring case) |
| `model.too_large` | error | structural | more than 1024 shards in a shard directory |
| `model.layout_bad_name` | error | semantic | a file in a shard directory ends in `.yaml` or `.yml` (any case) but is not a shard name; it is not read |
| `model.layout_ignored` | info | | another entry in a shard directory (a subdirectory, a dot file, another extension) is not read |
| `model.shard_default` | info | | a new term or requirement went to the fallback shard; lists every shard |
| `term.reserved_colon` | warning / error | semantic | a term's name holds `:`, which imports use as their qualifier (`RLTO:Tenant`): an error when the part before the first colon is an import's name ([Federation](#federation-imports)), a warning otherwise |
| `import.*` | | | the imports' checks: their load problems, qualified names, the inlined closure and stale pins ([Validate and generation](#validate-and-generation)) |
| `source.empty` | error | semantic | a source with none of `ref`, `path` and `url` |
| `source.bad_url` | error | semantic | a source's `url` is not an absolute `http` or `https` URL with a host, or carries user information or white space |
| `source.bad_path` | error | semantic | a source's `path` is not a clean relative path |
| `source.bad_line` | error | semantic | a source's `line` is not 1 to 2^31−1, or it has a `line` without a `path` |
| `source.url_token` | warning | | a source's `url` has a query parameter named like a credential (`token`, `key`, `secret`, …) |
| `source.duplicate` | warning | | two sources of one element are equal but for `note` |
| `schema.out_of_domain` | warning | | a field is mapped to a property schema.org does not define on its object's mapped type or any supertype (`totalPaymentDue` on an `Order`); checked only with a database of the pinned release |
| `model.schema_unchecked` | warning | | the mappings could not be checked (no database installed, or it failed); reported once |
| `model.schema_version_mismatch` | warning | | the installed database is not the release `schemaorg_version` pins |
| `ddd.entity_without_aggregate` | warning | | an entity with no owning aggregate, or whose `aggregate:` names a missing object, an object in another context, or one that is not an aggregate |
| `model.relation_mismatch` | warning | | both contexts declare their relation, with different kinds, or both on the same side (two upstreams or two downstreams) of a kind with sides; declaring the other side is optional |
| `ddd.aggregate_by_value` | warning | | an aggregate embeds another aggregate instead of `ref` (other kinds may embed one) |
| `ddd.value_object_identity` | warning | | a value object has an `identity` field |
| `glossary.forbidden_synonym` | warning | | an object or field name is a forbidden synonym |
| `glossary.missing_term` | info | | an aggregate's name is not in the glossary |
| `meta.stale_name` | warning | | a name in a reference or URI path no longer matches the element its fragment points to (a hand rename); the fix rewrites the name |
| `meta.dangling` | warning | | a `meta` fragment points to an element that no longer exists; the name is resolved instead |
| `meta.duplicate_id` | warning | | two elements carry the same fragment (a copied file); the copy gets a new ULID on the next write |
| `meta.invalid_id` | warning | | a `meta` fragment is not a ULID; the element gets a new one on the next write |
| `model.ignored_file` | info | | a `.yml` file or a directory in `objects/` is not read |
| `machine.no_initial`, `machine.multiple_initial` | error | semantic | a machine has no initial state, or more than one |
| `machine.unknown_state` | error | semantic | a transition names a state its machine does not have (or none) |
| `machine.unknown_event` | error | semantic | a transition has no event, or names an object that does not exist |
| `machine.bad_command` | error | semantic | a transition's command is not an identifier, or one command names two events in a machine |
| `machine.unknown_field` | error | semantic | a machine is bound to no field, or to one its object does not have |
| `machine.not_an_event` | warning | | a transition's event is not an `event` object |
| `machine.state_mismatch` | warning | | the status field's enum and the machine's states differ |
| `machine.unreachable_state` | warning | | no chain of transitions reaches a state from the initial one |
| `machine.dead_end` | warning | | a state that is not terminal has no way out |
| `machine.terminal_exit` | warning | | a terminal state has a transition out |
| `machine.overlapping_guards` | warning | | two transitions from one state on one event can both fire (one unguarded, or the same guard) |
| `machine.wrong_kind` | warning | | a machine on an object that is not an aggregate or entity |
| `machine.field_type` | warning | | a machine's status field is not text |
| `machine.shared_field` | warning | | two machines of one object are bound to one field |
| `machine.effect_unknown_field` | error | semantic | a transition's effect sets a field its object does not have |
| `machine.effect_status` | error | semantic | an effect sets the status field of one of its object's machines |
| `machine.effect_identity` | error | semantic | an effect sets an identity field |
| `machine.effect_type` | error | semantic | an effect's expression does not parse or type-check, or its type is not assignable to the field's (a string literal outside the field's enum included) |
| `machine.effect_conflict` | error | semantic | two machines of one object set the same field on transitions of one event |
| `model.unknown_payload_key` | warning | | a rule case's payload sets a key its object does not declare |
| `rule.type_error` | error | semantic | a rule or guard does not parse, type-check, or give a bool |
| `rule.test_failed` | error | semantic | a rule's test case is not what it expects, or cannot be evaluated |
| `rule.duplicate_id` | error | semantic | two objects have a rule with one ID (a copied file) |
| `rule.bad_constraint` | error (warning for an unknown format, or an enum value not of the field's type) | semantic | a field constraint does not suit the field's type, or min > max, or a pattern does not compile |
| `rule.number_equality` | info | | a rule or guard compares a `number` (a binary double) with `==` or `!=`: `0.1 + 0.2` is not `0.3` in doubles; a `decimal` field compares exactly ([Exact decimals](#exact-decimals)) |
| `rule.unchecked` | warning | | expressions were not checked (no checker: library callers), or N rule cases were not run because the validation's 30-second budget ran out (or it was cancelled); reported once, and an edit reports the count only when the budget ran out after the change and not before |
| `flow.unknown_object` | error | semantic | a step's or an instance's aggregate, a step's event, or a failure's or interruption's event, is not an object |
| `flow.wrong_kind` | warning | | a step's or instance's aggregate is not an aggregate or entity, or an event not an `event` |
| `flow.unknown_instance` | error | semantic | a step's, failure path's or interruption's `instance:` or `instances:` (or a step's `holds` or `releases`) names no instance of its flow |
| `flow.unknown_state` | error | semantic | an instance's `start` is not a state of its aggregate's machine (or, with several machines, not `Machine/State`) |
| `flow.bad_step` | error (warning when it names neither, or names by `aggregate:` an object the flow declares instances of) | semantic | a step names two of `aggregate`, `instance` and `instances`, or repeats a name in `instances` |
| `flow.bad_target` | error | semantic | a failure path or interruption names both `instance` and `instances`, or repeats a name in `instances` |
| `flow.duplicate_failure` | warning | | two failure paths of one step have one `when` (compared trimmed): `flow failure edit\|rm` refuse that text as ambiguous (exit 2, listing their numbers) and take the number; the TUI and the playground send the number then |
| `flow.failure_unreachable` | warning | | a step has failure paths but its delivery can never be blocked ([the definition](#flows)) |
| `flow.bad_lock` | error | semantic | a step repeats a name in `holds` or in `releases` |
| `flow.lock_unshared` | warning | | a step `holds` an instance that is not `shared`: each run has its own, so no other run can contend and no lock is made |
| `flow.lock_not_held` | warning | | a step `releases` an instance its run does not hold there (no earlier step holds it since the last release, in declared order): nothing is released |
| `flow.lock_redundant` | warning | | a step `holds` an instance its run already holds there, or holds and releases one of its own targets (it keeps nothing, and naming it as a target already refuses another run's lock); holding and releasing an instance it does not target is how a step says it needs it free, and is not warned of |
| `flow.with_unknown_field` | error | semantic | an instance's `with:` sets a field its aggregate does not have |
| `flow.with_value` | error | semantic | an instance's `with:` value is not of the field's type, or breaks its `enum`, `min`/`max` or length constraints |
| `flow.with_status` | error | semantic | an instance's `with:` sets the status field of one of its aggregate's machines |
| `rule.case_space` | warning | | a rule case's name has white space around it (`unicode.IsSpace`): `rule case edit` and `rm` name a case by its name (exact first, then trimmed, then its number) |
| `flow.failure_space` | warning | | a failure's or interruption's `when` has white space around it (`unicode.IsSpace`, U+0085 included): `flow failure rm` and `flow interruption rm` name one by that text |
| `apply.not_in_document` | warning | | `apply`: an element the document leaves out (see [apply and export](#apply-and-export)) |
| `apply.id_in_use` | warning | | `apply`: a document element's fragment is another element's identity; it is matched by name instead |
| `apply.shard_ignored` | warning | | `apply`: the document's `shard:` keys are ignored, because the project keeps that kind in one file (`layout:`) |

**Structural and semantic errors.** A structural error (and
`model.parse_error`) leaves the model unsavable or ambiguous: files that
would collide or not read back, names that are not names, values outside
their vocabulary. Every write (`apply`, `fmt` and the edit commands)
refuses a model with one: exit 1, nothing written. A semantic error says the
model is incomplete or inconsistent (a field typed `ref Invoice` before
`Invoice` exists). Writes report semantic errors with their result but go
ahead (`ok: true`, exit 0), so a model can be built up one step at a time;
`validate` still exits 1 on any error.

**Schema checks never download.** `validate` and `apply` look up every
mapping in one query against the installed database. With none installed
they report `model.schema_unchecked` (hint `domainforge db pull`), even when
`db.auto_pull` would install one for `schema search`. When the installed
database is another release than `schemaorg_version` pins, unknown terms
are warnings and `model.schema_version_mismatch` says why (hint `domainforge
db pull --version <pinned>`).

Reading a project can fail before validation with `model.parse_error`
(exit 1, above; at most 100 are listed, then one "and N more"),
`model.reserved_name`, `project.unreadable` (exit 4), or `project.not_found`
(exit 3: no `domainforge.yaml`, or one without `project:`). Writes can also
fail with `model.conflict` (exit 5, above), `project.write_failed` (exit 4),
and, for library callers, `model.missing_id` or `model.render_mismatch`
(exit 70).

## Generation

`gen` generates OpenAPI 3.1 and JSON Schema 2020-12 (and, when enabled,
TLA+ for the TLC model checker and Markdown + Mermaid documentation) from the model into `gen/`, recording what it wrote in `gen/.manifest`; `gen trace` maps a
generated line back to its element. The commands, the `gen:` settings in
`domainforge.yaml`, the mappings and the trace are specified in
[generation.md](generation.md).

## The checkout example

`examples/checkout/` is the reference project, in this layout with its
`meta:` sections: the exit script, `scripts/checkout.sh` (`task
example`; `TestCheckoutScript_BuildsTheExample` runs the same commands
in-process), builds it end to end from an empty directory with the edit
commands only and checks that validate finds no errors, that applying
`model.yaml` would change nothing, and that `export | apply` is a no-op. The
playground's New from example and `init --template commerce` start from it. A test loads it, validates it
with no errors, and saves it into a fresh directory byte for byte.
It has the Order lifecycle (Draft → Placed → Paid → Shipped →
Delivered, Cancelled from Draft or Placed, Refunded from Paid, with the
guard `event.amount == total` on Placed → Paid, an event object per
transition and the commands place, pay, ship, deliver, cancel and refund), the rules R-001 (the total is the sum of the lines; an
invariant) and R-002 (one currency) with passing and failing cases, the
constraint `OrderLine.quantity` 1–99, and the `PlaceOrder` flow; the script
builds those with `machine`, `rule` and `flow` commands too, and validate
finds no unreachable state, dead end or failing case in them.
Its generated output is committed, `examples/checkout/gen/`: the
script ends with `gen all`, checks the result is that directory byte for
byte and that a second run changes nothing, and a Go test regenerates it in
memory (`go test ./internal/gen -update` rewrites it).
`examples/checkout/model.yaml` is the same model as one `apply` document,
without `meta:`; the loader ignores it. A CLI test runs `init Checkout`
then `apply -f examples/checkout/model.yaml` and gets the example's model
(identities aside), validating clean.
