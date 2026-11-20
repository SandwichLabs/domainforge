# Project format (phases 2, 4 and 5)

> **Status: the commands are built (slices S2, S3, S5 and S6).** Phase 4 (S5)
> adds state machines, rules and flows; see
> [Machines, rules and flows](#machines-rules-and-flows). Phase 5 (S6)
> generates OpenAPI and JSON Schema; see [Generation](#generation). `internal/model`
> loads a project, resolves its references, validates it and saves it back;
> `init`, `validate`, `export`, `apply` and `fmt` use it (CLI and MCP), and
> so do the edit commands (`context`, `object`, `object field`, `term`,
> `req`, `schema map|unmap|suggest`, `rm`, `rename`; see
> [Edit commands](#edit-commands)). `examples/checkout/` is a project in this layout.
> Decided: identity and references live in a reserved `meta:` section as
> URIs that carry the name (below), `apply` adds and updates, warning about
> elements it would delete, and model files are machine-formatted (see
> [Formatting](#formatting)).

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
  requirements are short, so each kind lives in one file.
- **Directory and file names come from names**, in kebab-case (`OrderLine`
  becomes `order-line.yaml`). Renaming an object renames its file.
- **Contexts and objects are read in directory order** (sorted file names),
  so the order of contexts and of objects within one is alphabetical by
  file, not the order they were written in an `apply` document.
- **`glossary` and `requirements` are reserved.** They are URI path
  segments, so no context may be named either (in any case, after
  kebab-casing): reading or creating one is a `model.reserved_name` error.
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

Every file except `requirements.yaml` ends with a `meta:` section that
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
- **`requirements.yaml` has no `meta:`.** A requirement's `REQ-nnn` ID is
  already its identity, and its URI is derived from it.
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

Only `project:`, `meta:` and `gen:` (the generators' settings; see
[Generation](#generation)) are model data. Other keys are the existing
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
  `description`, `schema`, `requirements`, `fields`, `machines`, `rules`,
  `meta`. Each field: `name`, `type`, `required`, `identity`, `description`,
  `schema`, `custom`, `enum`, `min`, `max`, `min_length`, `max_length`,
  `pattern`, `format`. False booleans and empty values are left out.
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
  and the constraints `min`, `max`, `min_length`, `max_length`, `pattern`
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

Phase 4 models behaviour beside the structure: an aggregate's lifecycle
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

- **Keys:** a machine has `name`, `field`, `description`, `states`,
  `transitions`; a state `name`, `initial`, `terminal`, `description`; a
  transition `from`, `to`, `event`, `command`, `guard`, `actions`,
  `description`.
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
| `number`, `decimal` | `double` |
| `boolean` | `bool` |
| `date`, `datetime` | `google.protobuf.Timestamp` (payloads: RFC 3339, or `2006-01-02`) |
| `duration` | `google.protobuf.Duration` (payloads: `1h30m`) |
| `ref X` | `string` (the identity) |
| an embedded object `X` | the struct type `Context.X`, with `X`'s fields (a map at run time) |
| `list T` | `list(T)` |
| a type that does not resolve | `dyn` |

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

**Kinds.** `rule list` reports every rule with a kind, computed, not
stored:

| Kind | What |
|---|---|
| `field` | a field's constraints, or an expression that reads one field |
| `cross_field` | an expression over several plain fields (`endDate > startDate`) |
| `invariant` | an expression that reaches into a list or an embedded object (a comprehension, `total.amount`); an aggregate's rule that does not type-check |
| `guard` | a transition's guard |

**Enforcement** says how phase 5's generators can enforce a rule:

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
the transitions that name it (`machine.unknown_state`), removing an event
object leaves the transitions and steps that name it
(`machine.unknown_event`, `flow.unknown_object`), and `also` lists them.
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
  `machine.not_an_event`: warning; the edit commands and `apply` refuse
  both, and a name that is not an identifier or `Context.Event`, before
  writing: docs/contract.md, Machines, rules, flows, and apply and export
  above; `validate` reports hand-written files);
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
(`--event Name=PAYLOAD`). For each event every transition from the current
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
converted once, and only its status field changes from step to step.

## glossary.yaml

```yaml
terms:
  - name: Order
    definition: A customer's request to buy one or more products.
    synonyms: [Purchase]
    forbidden: [Basket]       # flagged when used as an object or field name
meta:
  terms:
    Order: df://com.example.checkout/glossary/Order#01JD…
```

## requirements.yaml

```yaml
requirements:
  - id: REQ-001               # human IDs; `req add` takes the next number
    title: Place an order
    status: accepted          # draft | accepted | done | dropped
    body: When a customer checks out, the system shall create an order …
    acceptance:
      - The order total equals the sum of its lines.
```

Requirements use `REQ-nnn` IDs (three or more digits) instead of ULIDs,
because people quote them. The file has no `meta:` section.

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
  rule takes the new ID). A rule's `tests`, a step's `failures` and a
  transition's `actions` are values: a present list replaces the whole
  list (`tests: []` clears it). They are flagged `apply.not_in_document`
  when their parent lists that kind (`machines:`, `states:`,
  `transitions:`, `rules:`, `flows:`, `steps:`) or the document is a whole
  model.
- **Events follow the edit commands' rule, with one difference.** Each
  event the document writes or changes (a new transition or one whose
  event changed, a step's `event:`, a new failure's `event:`), read after
  the document's renames and against every object it defines, is checked
  as `machine transition add` and `flow step add` check theirs: a name that
  is neither an identifier nor `Context.Event` is `machine.bad_event`; a
  context that does not exist or a qualified name that names nothing is
  `machine.unknown_event`; an object that is not an event is
  `machine.not_an_event`. Any of these refuses the whole apply (nothing is
  written; each is reported at its `document:line`; exit 2 when one is
  `machine.bad_event`, else 1). The difference: a bare name that names
  nothing is neither created (as `machine transition add` would) nor
  refused (as `flow step add` would), for transitions and flows alike;
  `validate` reports it (`machine.unknown_event`). `rm` never rewrites
  references, so the edit commands leave such names behind, and an export
  of that project must apply back, into itself or into an empty project.
  A transition with no event, and every reference the document does not
  write or change, are left to `validate` too, so export then apply into
  the same project is always a no-op. One state the edit commands can
  reach does not apply into an empty project: `object edit --kind` on an
  event a transition uses leaves `machine.not_an_event` (a warning), and
  into an empty project every transition is new, so apply refuses it
  there until the reference or the kind is fixed.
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
  `model.schema_unchecked` warning). That is phase 2's exit test, so writes are
  deterministic: fixed key order, lists in file order, `meta:` last, and no
  timestamps in model files. Applying the same document twice is a no-op.
- **`--dry-run`** returns the same data and problems without writing (see
  [Write results](#write-results)). A dry run that would fail fails the
  same way: with errors there is no data, as for every command.

## Commands

| CLI | MCP tool | What it does |
|---|---|---|
| `init <name>` | `project_init` | Create a project in the project directory (`--project`, default the current one) |
| `validate` | `validate` | Check the model; exit 1 on errors |
| `export` | `model_get` | The whole model as one document |
| `apply -f FILE` | `model_apply` | Merge a document into the model |
| `fmt` | `model_fmt` | Rewrite stale names, give elements without an identity one, and write every file in canonical form |
| `rm <ref>` | `model_rm` | Remove any element; needs `--yes` ([Edit commands](#edit-commands)) |
| `rename <ref> <new>` | `model_rename` | Rename any element, or move an object (`Context.Name`) |
| `schema map <target> <term>`, `schema unmap <target>` | `schema_map`, `schema_unmap` | Map an object to a type or a field to a property; unmap |
| `schema suggest <object>` | `schema_suggest` | Rank mappings for an object and its fields |
| `rule test <rule>` | `rule_test` | Run a rule's cases, or evaluate a rule, field constraint, guard or ad-hoc expression on a payload; exit 1 on a failing case |
| `machine simulate <machine>` | `machine_simulate` | Step a lifecycle through events with sample payloads |
| `machine`, `flow`, `rule` … | (CLI only) | Add, list, show, edit, analyse; see [Edit commands](#edit-commands) |
| `context`, `object`, `object field`, `term`, `req` … | (CLI only) | Add, list, show, edit, rename, move and remove one element at a time |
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
- The name may not be empty, contain control characters or line breaks,
  or be longer than 128 bytes (`project.bad_name`); the namespace is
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
validate and write path as `apply` (`internal/core/edit.go`; the contract
is in [contract.md](contract.md#edits): `--dry-run`, `--if-not-exists`,
`--yes`, and problems that are the ones the change introduces).

| Noun | Commands |
|---|---|
| `context` | `add NAME [--description]`, `list`, `show NAME`, `rename OLD NEW`, `rm NAME`, `relate FROM TO --kind K [--role] [--note]`, `unrelate FROM TO` |
| `object` | `add Ctx.Name --kind K [--aggregate] [--description] [--schema]`, `list [--context] [--kind]`, `show REF`, `edit REF [--kind] [--aggregate] [--description] [--schema]`, `rename REF NEW`, `mv REF CONTEXT`, `rm REF` |
| `object field` | `add OBJ NAME TYPE [--required] [--identity] [--description] [--schema] [--custom] [--enum a,b]`, `edit REF …`, `rename REF NEW`, `mv REF --before\|--after FIELD`, `rm REF` |
| `term` | `add NAME [--definition] [--synonym …] [--forbidden …]`, `list`, `show NAME`, `edit NAME …`, `rename OLD NEW`, `rm NAME` |
| `req` | `add --title T [--body] [--status] [--acceptance …]`, `list [--status]`, `show ID`, `edit ID …`, `link ID OBJ`, `unlink ID OBJ`, `rm ID` |
| `schema` | `map TARGET TERM`, `unmap TARGET [--custom]`, `suggest OBJ [--type T] [-n N]` |
| `machine` | `add OBJ[#name] [--field] [--description]`, `list [--context] [--object]`, `show M`, `edit M [--field] [--description]`, `analyze M`, `simulate M [--from S] [--event E[=PAYLOAD]]… [--object PAYLOAD]` |
| `machine state` | `add M NAME [--initial] [--terminal] [--description]`, `edit M/STATE [--initial] [--terminal] [--description]` |
| `machine transition` | `add M FROM TO --event E [--command VERB] [--guard CEL] [--action …] [--description]`, `edit M/FROM:EVENT:TO [--event] [--command] [--guard] [--action …] [--description]` |
| `flow` | `add Ctx.Name [--description] [--requirement …]`, `list [--context]`, `show FLOW` |
| `flow step`, `flow failure` | `step add FLOW COMMAND [--actor] [--aggregate] [--event] [--policy]`, `step edit FLOW/COMMAND [--actor] [--aggregate] [--event] [--policy]`, `failure add FLOW/COMMAND --when T [--event] [--compensation]`, `failure rm FLOW/COMMAND WHEN` (its text or number) |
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

**Mappings.** `schema map` (and `--schema` on `object add|edit` and `object
field add|edit`) checks the term against the installed database through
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

Words split names at case changes, digits and underscores, in lower case
with a plural `s` and a past `-ed` dropped (`orderedItems` is `order
item`); descriptions lose stopwords. `cos` compares the field's text (`placed at: when it was
placed`, embedded as a query) with the property's stored vector, through
the same embedding server and parity check as search; without one, `mode`
is `keyword` and a `search.semantic_disabled` warning says why. The
weights are a first guess, checked against a subset of the real schema.org
30.1 vocabulary (`internal/schemaorg/testdata/checkout-30.1.jsonld`, the
terms the checkout example touches; `TestSchemaSuggest_RealVocabulary`)
keyword-only and with the fake embedder; they are untested with a real
embedding server, and the plan's labelled set should retune them.

## validate

`validate` returns problems in the usual envelope. Errors make it exit 1;
warnings do not. Each problem's location is `file:line (Element.field)`
(`contexts/ordering/objects/order.yaml:10 (Order.customer)`); elements not
yet written have no line. A problem about an element that has an identity
also carries its meta URI in `uri`, so a front end can find the element by
fragment whatever its line is now. The checks (phase 2, and phase 4 for machines, rules and flows):

| Code | Severity | Kind | Check |
|---|---|---|---|
| `model.duplicate_name` | error | structural | two objects, contexts, fields of one object, terms, requirement IDs, machines of one object, states of one machine, transitions of one machine (`From:Event:To`), rules of one object, flows of one context or steps of one flow share a name in one scope, or two names map to the same file (`OrderLine`, `Order_Line`) |
| `model.duplicate_relation` | error | structural | a context has two relations to the same context |
| `model.invalid_name` | error | structural | a context, object, field, machine, state, flow or step (command) name is empty or not an identifier, or a rule has no ID; any name, ID, glossary term or part of a name reference is over 128 bytes. A warning (not structural) for a rule test case named by a number |
| `model.reserved_name` | error | structural | a context is named `glossary` or `requirements`, or an object is named after a primitive, `ref` or `list` |
| `model.invalid` | error | structural | a value outside its vocabulary: object kind, relation kind or role, requirement ID or status, rule ID (`R-nnn`), severity or test expectation; a missing project name; a namespace that is not reverse-DNS style (two or more dot-separated labels of letters, digits and hyphens: `com.example.checkout`); text that is not UTF-8 (a field's pattern and format included); a pattern over 4 KiB or a format over 128 bytes |
| `model.invalid_type` | error | structural | a field type does not parse (`list<`, `ref uuid`, `ref list X`) |
| `model.unknown_type` | error | semantic | a field type is neither a primitive nor a known object |
| `model.unknown_context` | error | semantic | a relation or a qualified reference names a missing context |
| `model.schema_unknown` | error | semantic | a `schema:` mapping is not in the pinned schema.org database (a warning when the installed database is another release; see below) |
| `req.unknown` | error | semantic | an object links a requirement that does not exist |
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
| `model.unknown_payload_key` | warning | | a rule case's payload sets a key its object does not declare |
| `rule.type_error` | error | semantic | a rule or guard does not parse, type-check, or give a bool |
| `rule.test_failed` | error | semantic | a rule's test case is not what it expects, or cannot be evaluated |
| `rule.duplicate_id` | error | semantic | two objects have a rule with one ID (a copied file) |
| `rule.bad_constraint` | error (warning for an unknown format, or an enum value not of the field's type) | semantic | a field constraint does not suit the field's type, or min > max, or a pattern does not compile |
| `rule.unchecked` | warning | | expressions were not checked (no checker: library callers), or N rule cases were not run because the validation's 30-second budget ran out (or it was cancelled); reported once, and an edit reports the count only when the budget ran out after the change and not before |
| `flow.unknown_object` | error | semantic | a step's aggregate or event, or a failure's event, is not an object |
| `flow.wrong_kind` | warning | | a step's aggregate is not an aggregate or entity, or an event not an `event` |
| `apply.not_in_document` | warning | | `apply`: an element the document leaves out (see [apply and export](#apply-and-export)) |
| `apply.id_in_use` | warning | | `apply`: a document element's fragment is another element's identity; it is matched by name instead |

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

Phase 5 (S6) generates **OpenAPI 3.1** and **JSON Schema 2020-12** from the
model (`internal/gen`, plain Go, also in the browser build). AsyncAPI and
documentation targets are later; a target is one entry in `gen.Targets()`
(a name, a default output, its settings and a function from the model to
files), so adding one changes nothing else.

| CLI | MCP tool | What it does |
|---|---|---|
| `gen openapi`, `gen jsonschema` | (CLI only) | Generate one target; `--dry-run` shows each file's diff, `--output` and `--set KEY=VALUE` (repeat) override `domainforge.yaml` for this run |
| `gen all` | (CLI only) | Generate every enabled target |
| `gen diff [--target T,…]` | `generate` | What generating would change, as diffs: a dry run unless `--dry-run=false` (`dry_run: false`), which writes |
| `gen trace FILE[:LINE\|#POINTER]` | `trace` | The model element a generated line or JSON pointer comes from |
| `gen targets` | (CLI only) | Every target: enabled, output, settings with their source, files, and state |
| `gen settings` | (CLI only) | Every target's keys as `domainforge.yaml` sets them (else the default), each with its problem; works when `gen:` does not resolve |
| `gen set`, `gen unset`, `gen enable`, `gen disable` | (CLI only) | Change `gen:` in `domainforge.yaml` (below) |

### Output and settings

```
gen/
  openapi.yaml               the openapi target (.json for JSON)
  schemas/<Object>.json      the jsonschema target: one file per object
  .manifest                  every file the generators wrote, with its SHA-256
```

`domainforge.yaml` may configure each target under `gen:`, keyed by its
name. It is model data, read strictly (an unknown key or a value of the
wrong shape is a `model.parse_error`), and DomainForge writes it only
through four commands: `gen enable <target>` and `gen disable <target>`
set `enabled`; `gen set <target> <key> <value>` sets `output` (key
`output`) or one of the target's `settings` (`gen targets` lists them), and
`gen unset <target> <key>` removes it, back to its default. The file is
edited in place, only the keys that change (see
[domainforge.yaml](#domainforgeyaml)). `gen set` checks the value as a
run does, and more strictly: a choice from its list; `true` or `false`
for a yes/no, written as a YAML boolean (only a yes/no is: text that
reads `true` is written as a string); an http(s) URL with no spaces for
`server` and `base_uri`; text as the setting says; at most 1 KiB, never
empty, no control characters or Unicode format characters (Cf: a byte
order mark, bidirectional controls, zero-width characters, the soft
hyphen). Messages repeat at most 64 bytes of a value. A target's
`settings:` may hold at most 64 keys: more is one `gen.bad_config`
problem, and `gen settings` lists the first 64 keys the target does not
have, naming its own settings once, in the target's `problem`. An output is a path inside the
project: at most 1 KiB (768 bytes for a directory, so a file in it fits
1 KiB too), each name at most 255 bytes and none starting or
ending with a space, not a model file, nor inside one
(`glossary.yaml/x.yaml`), and, against the files, no symbolic link on its
way or at it, no file where a directory must be, and a directory for
`jsonschema` or a file for `openapi` if something is already there. It
refuses a change after which `gen:` would not resolve (two outputs
overlapping) or `gen targets` would fail (every target generates and
plans against the files); problems a hand edit left are not its to
refuse, so `gen set` and `gen unset` can repair them. `enabled` is not a
key of `gen set`. A hand-written setting the target does not declare
still loads (`gen` and `gen targets` refuse it, `gen.bad_config`); `gen
unset <target> <key>` removes it (it takes any key the file sets under
the target's `settings:`), and `gen unset <target> settings.<key>` removes
the key of `settings:` exactly as written, for one named like a target
key (`enabled:` or `output:` indented a level too deep, where `output`
alone means the output) or with spaces at its edges. `gen settings` lists every target's keys as the
file sets them, each with its problem, even when `gen:` does not resolve
(the TUI's Generate › Settings tab is drawn from it, so a broken section
can be repaired there). What `gen set` and `gen unset` cannot reach is
repaired by hand: an entry for a target that does not exist
(`gen.unknown_target`), and an unknown key directly under a target or a
value of the wrong shape, which are `model.parse_error` (the project does
not load). A set or unset that leaves `gen:` as it was but writes the
project's pending normalisation (a hand rename moves a file) reports
`updated` and lists the files. It is not part of the `export` document. There is no
post-generate hook setting yet: running a code generator after `gen` is up
to you.

```yaml
gen:
  openapi:
    enabled: true                 # gen all runs it (default true)
    output: gen/openapi.yaml      # default
    settings:
      pagination: offset
  jsonschema:
    output: gen/schemas
```

| Target | Setting | Values (default first) | What it does |
|---|---|---|---|
| openapi | `version` | `3.1.0`, `3.1.1` | the `openapi:` version |
| openapi | `api_version` | `0.1.0`, any text | `info.version` |
| openapi | `server` | `https://` + the namespace reversed (`checkout.example.com`) | `servers[0].url` |
| openapi | `path_style` | `kebab`, `snake` | `/order-lines` or `/order_lines` |
| openapi | `errors` | `problem` | RFC 9457 problem details as `application/problem+json` (the only format today; the setting is the extension point) |
| openapi | `pagination` | `cursor`, `offset` | list operations take `cursor` and `limit` and return `next_cursor`, or `offset` and `limit` and return `total` |
| openapi | `transitions` | `actions`, `patch` | lifecycle transitions as event operations (`POST /orders/{id}/cancelled`), or a PATCH of the status field that lists the allowed transitions |
| both | `ids` | `model`, `uuid`, `ulid`, `opaque` | identity schemas (identity fields, `ref` fields, `{id}`): the identity field's own type, or `format: uuid`, a ULID pattern, or a plain string |
| both | `decimal` | `string`, `number` | `decimal` fields: `type: string` with a pattern and `x-domainforge-decimal: true`, no `format` (openapi-generator turns `format: decimal` into a float even on a string) (exact: `"10.50"`; `min` and `max` then cannot be keywords: `gen.constraint_dropped`), or `type: number, format: decimal`. The default is a string because code generators read a JSON number as a binary float (`float64`, `double`), which cannot hold `0.1` and loses money |
| openapi | `strict_responses` | `false`, `true` | read schemas, the roots' and the objects they embed (`OrderLine`, `Money`), open (a server may add members, such as links) or `additionalProperties: false`; request schemas (`…Input`, `…Patch`, event bodies) are always closed, though an input's embedded objects refer to the read schemas |
| jsonschema | `base_uri` | `https://` + the namespace reversed + `/schemas/` | each schema's `$id` is this and its file name |

Settings resolve flag (this run), then `gen:` in `domainforge.yaml`, then
the default; `gen targets` shows each value's source. Output paths are
checked because `domainforge.yaml` comes with whatever repository was
cloned: relative, clean, inside the project, not a model file, not
`contexts/`, nothing hidden on the way (`.github/…`), `.yaml`, `.yml` or
`.json` for a file, and no two targets overlapping (the same output,
or one under the other's, a file's path included: `gen/openapi.yaml/s`). An unknown target or setting, a value outside its
vocabulary or a bad path is `gen.bad_config` or `gen.unknown_target`
(exit 2), located at the target's line in `domainforge.yaml`.

**Deterministic.** Keys are written in a fixed order, lists in model
order, two-space indentation, no timestamps, no identities (ULIDs) and no
build information, so the same model always gives the same bytes and a
second run is all `unchanged`. Each file carries one note that it is
generated, from which model (by namespace), and how to regenerate it: a
`#` comment first in YAML, `$comment` in a JSON Schema, `x-generated-by` in
an OpenAPI document written as JSON. `examples/checkout/gen/` is committed;
a test fails when it is not what the model generates.

### Errors block writing

A run validates the model first, as `validate` does. With any error, a run
that writes refuses (exit 1, `gen.blocked`: "the model has 1 error, so
nothing was generated; the first: …", hint `domainforge validate`). Warnings
never block. A dry run still generates and reports, with `gen.blocked` as a
warning.

### Files edited by hand

`gen/` is read-only output. `gen/.manifest` (JSON: path, target and SHA-256
of each file written, sorted, no timestamps; written last) is how a run
knows which files are its own:

- a listed file whose bytes still match its hash is replaced (`changed`) or,
  when the model no longer generates it (an object renamed or removed),
  removed (`removed`);
- a listed file whose bytes do not match was **edited by hand**
  (`gen.overwrites_edit`), and a file at a generated path the manifest does
  not list is **not the generators'** (`gen.not_generated`). Replacing or
  removing either needs `--yes` (`yes`): without it nothing is written and
  the error is `confirm.required` (exit 2) followed by those problems; on a
  terminal the CLI asks. A dry run reports them as warnings, with
  `edited: true` on the file;
- a file the manifest does not list is never removed, and neither is a
  listed file outside where its target writes now (its output file, or a
  `.json` file directly in its output directory): after an output moves
  (`gen set <target> output …`), or a one-off `--output`, the old file
  stays, still listed. After the configured output moves, every run of
  that target lists its old files as `stale` (one `gen.stale_output` info
  per target, naming them): never written or removed; remove them by hand
  when nothing needs them. A one-off `--output` is not a move: its files
  are recorded with `one_off: true` in the manifest, and neither they nor
  the configured output's files are stale or removed because of it;
- a manifest that does not read is `gen.bad_manifest` (warning): nothing
  counts as the generators' until a run writes a new one. The manifest
  comes with whatever repository was cloned, so an entry for an unknown
  target, or a path no target could write (outside the project, a model
  file, `contexts/`, anything hidden), makes the whole manifest unreadable:
  it can never make a run remove a file of the model.

The decision: a manifest rather than a hash in each file's header, so the
header stays the same whatever changes, ownership survives a file being
replaced by someone else's, and `gen targets` can report each target's
last run (`hash`) without reading every file.

Before anything is written, every path the run changes is checked for a
symbolic-link directory on the way, so a refused run writes nothing. Each
file a run touches is written to a new temporary file beside it,
with a random name, created exclusively (`Files.WriteNew`: a file or a
symbolic link already there, planted to redirect the write, is never
written through), then renamed over it; a link at the file's own path is
replaced, not followed, and a directory on the way that is a symbolic link
is refused. Removals follow, then the manifest. A manifest entry whose
file is gone is dropped. Commit `gen/` with LF line endings (this
repository's `.gitattributes` has `gen/** text eol=lf`): a CRLF checkout
would not match the manifest's hashes and would read as edited. Because the operation removes files
(and, with yes, replaces hand edits), it is `Destructive`: `generate`
carries `destructiveHint`.

### Results

`gen` returns `targets` (each with its `output` and resolved `settings`),
`files` in path order with the manifest last, and `totals`:

```json
{"path": "gen/schemas/Order.json", "target": "jsonschema", "status": "changed",
 "edited": false, "added": 3, "removed": 1, "diff": "--- a/gen/schemas/Order.json\n…"}
```

`status` is `new` (+), `changed` (~), `unchanged` (=), `removed` (−) or
`stale` (!: a file the target generated before, outside where it writes
now; left alone, counted in `totals.stale`, not in `gen targets`'
`files` or `changes`);
`diff` is present on dry runs, a unified diff as for model writes, except
for a new file (`added` counts its lines), and at most 8 KiB per file, cut
at a line with `truncated: true`, so `generate`'s first run on a large
model stays small for an agent; the CLI's text output shows whole diffs.
The problems come in this order: `gen.disabled` (info) for a target `gen
all` skipped, `gen.blocked` (a warning on a dry run), the comparison's
`gen.bad_manifest`, `gen.overwrites_edit`, `gen.not_generated` and
`gen.stale_output`, then
the generator's findings (below).

`gen targets` reports each target's `state`: `up_to_date` (generating
changes nothing), `stale` (it would create, change or remove files),
`edited` (a generated file was edited by hand) or `never` (nothing
generated yet), with `files`, `changes` and `hash` (a fingerprint of what
the manifest records for it).

### The JSON Schema mapping

Every object but services gets a schema (`gen/schemas/<Object>.json`, and
the same schema under `components.schemas` in OpenAPI: one mapping, written
twice). A name two contexts share is qualified with its context
(`PaymentsMoney`), in file names, schema names and operation IDs.

| Model | JSON Schema |
|---|---|
| object | `title` (its name), `description`, `type: object`, `properties`, `required` (its required fields; an aggregate root's identity and lifecycle fields too), `additionalProperties: false` |
| `string`, `text` | `type: string` |
| `integer` | `type: integer` |
| `number` | `type: number` |
| `decimal` | `type: string`, `x-domainforge-decimal: true`, `pattern` `^-?(0\|[1-9][0-9]*)(\.[0-9]+)?$` (setting `decimal: number`: `type: number, format: decimal`) |
| `boolean` | `type: boolean` |
| `date`, `datetime`, `duration` | `type: string`, `format: date`, `date-time`, `duration` (ISO 8601 on the wire: `PT1H30M`) |
| `uuid`, `uri`, `email` | `type: string`, `format: uuid`, `uri`, `email` |
| an embedded object `X` | `$ref: X.json` (OpenAPI: `#/components/schemas/X`) |
| `ref X` | X's identity schema inline (by the `ids` setting; `model`: X's identity field's type), with `x-domainforge-ref: Context.X` |
| `list T` | `type: array`, `items`: T's schema |
| `required` | the field is in its object's `required` |
| `description` | `description` |
| `enum` | `enum`, in the field's spellings |
| a machine's status field without an `enum` | `enum`: the machine's state names |
| `format` | `format` (over the type's own) |
| `schema:` (object or field) | `x-schema-org`: the schema.org IRI (`https://schema.org/Order`) |
| the document | `$schema` (2020-12), `$id` (`base_uri` + the file name), `$comment` (the generated note) |

**Rules** follow their enforcement (see [Rules](#rules)):

| Enforcement | Generated as |
|---|---|
| `native`: field constraints | keywords on the field: `min`/`max` are `minimum`/`maximum`, `min_length`/`max_length` are `minLength`/`maxLength` on text and `minItems`/`maxItems` on a list (whose items take the other constraints), `pattern` is `pattern`, `format` is `format` |
| `extension`: a rule with an expression | the object's `x-domainforge-rules`: `id`, `severity`, `expression` (CEL), `message`, `requirements`; finding `gen.rule_extension` (info) |
| `extension`: a guard | in `x-domainforge-lifecycle` (below), and in OpenAPI's `x-domainforge-transitions`; finding `gen.rule_extension` (info) |
| `docs`: a rule without an expression | appended to the object's `description` ("Rules (documentation only): R-003: …"); finding `gen.rule_docs` (info) |

A test checks that native enforcement is real: for every constrained
field of the checkout example (with more constraints added, so every
keyword is exercised), a JSON Schema validator and DomainForge's own check
(what `rule test` runs on a field) agree on values at and around each
bound. Patterns are RE2 in the model and ECMA-262 in JSON Schema; one that
uses RE2-only syntax (`(?i)`, `\A`, `\z`, `\Q`, `[[:alpha:]]`) is
`gen.pattern_dialect` (warning).

**Lifecycles.** An object's machines are `x-domainforge-lifecycle`, a list:
each machine's `name`, `field`, `description`, `states` (`name`, the
status field's `value` for it, `initial`, `terminal`) and `transitions`
(`from` and `to` as status values, `event`, `guard`). A machine bound to no
field of its object is `gen.lifecycle_unbound` (warning).

**Trace of `required`.** Each entry of an object's `required` list traces
to its field.

**Totality.** A model with errors still generates on a dry run: a type that
names no object accepts any value (`gen.unresolved_type`), an object held by
`ref` or exposed by path without an identity field has a plain string
identity (`gen.no_identity`), and a transition whose event is no object gets
no operation (`gen.unknown_event`), each a warning.

### The OpenAPI mapping

- **`info`**: `title` is the project's name, `version` the `api_version`
  setting, `description` names the model by namespace; **`servers`**: the
  `server` setting; **`tags`**: one per bounded context with an aggregate
  root, with its description.
- **Paths, per aggregate root** (not entities, value objects or events),
  tagged with its context. The collection is the name's regular English
  plural (`Order` is `orders`, `Category` `categories`, `Address`
  `addresses`; irregular plurals are not known) in the path style
  (`/orders`, `/order-lines`); when two contexts would share one, both get
  their context first (`/ordering/orders`).
- **Three schemas per root.** `Order` is the read shape (responses): every
  field, with the identity and lifecycle fields required (a stored order
  has them), and open (no `additionalProperties`) so a server may add
  members such as links, unless `strict_responses: true` (so are the read
  schemas of the objects it embeds). `OrderInput` is
  the write shape (create and replace): no identity field (the server
  assigns it), no lifecycle field with `transitions: actions` (its
  operations change it), and closed. `OrderPatch` is a JSON merge patch
  (RFC 7396) of the input: nothing required, an optional field may be
  `null` (`type: [string, "null"]`, or `anyOf` with `null` around a `$ref`)
  to remove it, a required one may not, an embedded object is its own
  patch schema (`MoneyPatch`), and a list is replaced whole. The JSON
  Schema files (`gen/schemas/Order.json`) are the read shape, closed: the
  domain object; the write and patch shapes are OpenAPI's only.

| Path | Operation | `operationId` | Body | Responses |
|---|---|---|---|---|
| `/orders` | GET | `listOrders` | | 200 `OrderPage`, 400 |
| `/orders` | POST | `createOrder` | `OrderInput` | 201 `Order` with a `Location` header (`uri-reference`), 400, 409 |
| `/orders/{id}` | GET | `getOrder` | | 200 `Order`, 404 |
| `/orders/{id}` | PUT | `replaceOrder` | `OrderInput` | 200 `Order`, 400, 404 |
| `/orders/{id}` | PATCH | `updateOrder` | `OrderPatch` as `application/merge-patch+json` | 200 `Order`, 400, 404 (and 409 with `transitions: patch`) |
| `/orders/{id}` | DELETE | `deleteOrder` | | 204, 404, and 409 when it has a lifecycle (its state may not allow it) |
| `/orders/{id}/<command>` | POST | `<command>Order` | the event's schema, less its reference to the order (required when a required field is left) | 200 `Order`, 400, 404, 409 |

  Every operation also has a `default` response: problem details.
- **`{id}`** is the root's identity schema (the `ids` setting). It names
  the aggregate: an event operation's body leaves out the event's fields
  that hold a `ref` to that aggregate (`PaymentReceived.orderId`), as an
  `<Event>Request` schema, so the body cannot disagree with the path.
- **Transitions** (`transitions: actions`, the default): one operation per
  action, named by the transitions' `command` (a verb: `cancel` is
  `POST /orders/{id}/cancel`, `cancelOrder`); transitions with one command
  are one operation (Draft → Cancelled and Placed → Cancelled). A
  transition without a command is grouped by its event and named by it,
  less the object's own name when it starts with it (`OrderCancelled` on
  `Order` is `/orders/{id}/cancelled`, `orderCancelled`). Its description
  lists the transitions it fires and their guards, and
  `x-domainforge-transitions` carries them (`machine`, `field`, `from`,
  `to`, `event`, `command`, `guard`); from any other state, or when no
  guard holds, it is a 409. PUT and PATCH say the lifecycle field is not in
  their body. With `transitions: patch` there are no event operations:
  PATCH may change the status field, its description lists the allowed
  transitions, and it carries `x-domainforge-transitions` and a 409. A
  PATCH has no event payload, so each guarded transition and each event
  with a required field is a `gen.patch_transition` warning: prefer
  `actions`.
- **Names are allocated once per document.** Schema names (and JSON Schema
  file names) ignore case when they are compared: a name two contexts share
  takes its context (`PaymentsMoney`), then a number if an object already
  has that (`PaymentsMoney2`); helper schemas (`Page`, `Input`, `Patch`,
  `Request`, `Problem`) give way the same way. An operationId or path that
  another already has takes the whole event name, then a number, with a
  `gen.renamed_operation` warning. Two values under one key, or two files
  at one path, are a bug (exit 70), never a silent overwrite.
- **Events are not paths** (that is AsyncAPI, later). Every event has its
  JSON Schema file; under `components.schemas` an event is only when an
  operation takes it as it is, so the document has no unused components
  (with `transitions: patch` it has no events). An event with no fields is
  `type: object, properties: {}, additionalProperties: false`: an empty
  object.
- **Components**: `schemas` (objects in model order, as read schemas, then
  each root's `<Name>Page`, `<Name>Input` and `<Name>Patch`, then the
  nested patch and event request schemas they need, then `Problem`),
  `parameters` (`Cursor` or `Offset`, and `Limit`: 1 to 100, default 20)
  and `responses` (`BadRequest`, `NotFound`, `Conflict` and `Error`, each
  `application/problem+json` with the `Problem` schema: RFC 9457's `type`,
  `title`, `status`, `detail` and `instance`, open to more members). A page
  is `items` and `nextCursor` (cursor), or `items`, `total`, `offset` and
  `limit` (offset): camelCase, like the model's field names.
- **Lint.** The checkout example's `gen/openapi.yaml`, and the same
  model generated with each other setting (`path_style: snake`,
  `pagination: offset`, `transitions: patch`, `ids: ulid`, `decimal:
  number`, `strict_responses: true` with `version: 3.1.1`), pass Redocly
  CLI's `recommended` ruleset (`scripts/lint-openapi.sh`, `task
  lint:openapi`, pinned, a CI job) with one rule off, `security-defined`:
  authentication is not in the model, so no operation declares security
  (see `scripts/redocly.yaml`). The warnings left are expected: no
  `info.license`, and a server on `example.com` (the namespace's).
- **Other validators.** The documents use `x-` keywords (`x-schema-org`,
  `x-domainforge-rules`, …) and `format: decimal`, which JSON Schema allows
  as annotations; a validator in a strict mode refuses unknown keywords, so
  run Ajv with `strict: false` (or register the keywords).

### Trace

Every line of a generated file maps back to the model element it comes
from. The emitters (`internal/gen/node.go`) write each document from a tree
whose values carry their source element, and record, for every line they
write, the most specific value on it and its JSON pointer: a field's
lines map to the field, a rule's entry to the rule, an event operation to
its machine and each transition it lists to that transition, structural
lines (`}`, `properties:`) to their enclosing element, and the header to
the project. Generation is deterministic, so the trace is not stored: `gen
trace` generates again in memory.

```
$ domainforge gen trace gen/schemas/Order.json:20
gen/schemas/Order.json:20  "lines": {
  field Ordering.Order.lines  contexts/ordering/objects/order.yaml:14
    object Ordering.Order  contexts/ordering/objects/order.yaml:1
      context Ordering  contexts/ordering/context.yaml:1
        project Checkout  domainforge.yaml:2
```

- `FILE:LINE` traces a line, `FILE#POINTER` a JSON pointer
  (`gen/schemas/Order.json#/properties/total`), and `FILE` alone lists
  every run of lines with its element (`ranges`).
- The result has `sources`: the element, then each enclosing one out to the
  project, each with `kind`, `label`, `uri` (its fragment finds it), and
  the project `file` and `line` that hold it; `text` is the line, `pointer`
  its JSON pointer.
- `gen trace` and `gen targets` use the settings in `domainforge.yaml`,
  not a run's `--set` or `--output`: a file generated with those traces as
  stale, or as `gen.not_found` when no configured target writes it.
- A file on disk that is not what the model generates now (missing, stale
  or edited) is traced anyway, with `stale: true` and `gen.trace_stale`
  (warning): its lines may not be the ones traced. A file no target
  generates is `gen.not_found` (exit 3); a line past the end or a pointer
  with no value, `gen.bad_location` (exit 2).
- A test checks that every non-blank line of every generated file of the
  checkout example resolves to an element.

## The checkout example

`examples/checkout/` is the reference project, in this layout with its
`meta:` sections: the phase 2 exit script, `scripts/checkout.sh` (`task
example`; `TestCheckoutScript_BuildsTheExample` runs the same commands
in-process), builds it end to end from an empty directory with the edit
commands only and checks that validate finds no errors, that applying
`model.yaml` would change nothing, and that `export | apply` is a no-op. The
playground will bundle it. A test loads it, validates it
with no errors, and saves it into a fresh directory byte for byte.
Phase 4 (S5) adds the Order lifecycle (Draft → Placed → Paid → Shipped →
Delivered, Cancelled from Draft or Placed, Refunded from Paid, with the
guard `event.amount == total` on Placed → Paid, an event object per
transition and the commands place, pay, ship, deliver, cancel and refund), the rules R-001 (the total is the sum of the lines; an
invariant) and R-002 (one currency) with passing and failing cases, the
constraint `OrderLine.quantity` 1–99, and the `PlaceOrder` flow; the script
builds those with `machine`, `rule` and `flow` commands too, and validate
finds no unreachable state, dead end or failing case in them.
Phase 5 (S6) commits its generated output, `examples/checkout/gen/`: the
script ends with `gen all`, checks the result is that directory byte for
byte and that a second run changes nothing, and a Go test regenerates it in
memory (`go test ./internal/gen -update` rewrites it).
`examples/checkout/model.yaml` is the same model as one `apply` document,
without `meta:`; the loader ignores it. A CLI test runs `init Checkout`
then `apply -f examples/checkout/model.yaml` and gets the example's model
(identities aside), validating clean.
