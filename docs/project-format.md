# Project format (draft for phase 2)

> **Status: draft, not built.** Open choices are marked **Decide**. Nothing in
> `internal/` reads this format yet.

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
        order.yaml             one object per file
        order-line.yaml
        money.yaml
    payments/
      context.yaml
      objects/…
  flows/   rules/              phase 4
  gen/                         phase 5 output; generated, read-only
```

- **One object per file**, so a change to one object is a change to one file.
  Terms and requirements are short, so each kind lives in one file.
- **Directory and file names come from names**, in kebab-case (`OrderLine`
  becomes `order-line.yaml`). Renaming an object renames its file. Names are
  for people; identity is the `id`.
- **Every element has a stable ULID `id`**: contexts, objects, fields, terms
  and requirements. `init` and the add commands generate them, and `apply`
  fills in any that are missing. Renames, moves and git merges keep the
  identity.

## domainforge.yaml

```yaml
project:
  id: 01JD0000000000000000000000
  name: Checkout
  namespace: com.example.checkout     # used by generators
  schemaorg_version: "30.1"           # pins the database used for mapping
# Optional tool config (embed.device and so on) can follow, as today.
```

Only `project:` (and later `gen:`) are model data. Other keys are the
existing config layer (`config.Load` already reads this file).

## context.yaml

```yaml
id: 01JD…
name: Ordering
description: Taking and tracking customer orders.
relations:
  - to: Payments                       # a context name
    kind: customer_supplier            # see below
    role: downstream                   # this context's side
    note: Ordering asks Payments to charge an order.
```

Relationship kinds: `customer_supplier`, `conformist`,
`anticorruption_layer`, `shared_kernel`, `open_host`, `published_language`,
`partnership`, `separate_ways`.

## Objects

```yaml
id: 01JD…
name: Order
kind: aggregate          # aggregate | entity | value_object | event | service
description: A customer's purchase of one or more products.
schema: schema:Order     # optional schema.org mapping
requirements: [REQ-001]
fields:
  - id: 01JD…
    name: id
    type: uuid
    identity: true
  - id: 01JD…
    name: customer
    type: ref Customer             # reference by ID to another aggregate
    schema: schema:customer
  - id: 01JD…
    name: lines
    type: list OrderLine           # entities or value objects it owns
    required: true
  - id: 01JD…
    name: total
    type: Money
    schema: schema:totalPaymentDue
  - id: 01JD…
    name: placedAt
    type: datetime
```

- **Kinds:** `aggregate` (root), `entity` (needs `aggregate: <name>`, the
  aggregate it belongs to), `value_object`, `event` and `service`.
- **Field types:**
  - primitives: `string`, `text`, `integer`, `number`, `decimal`, `boolean`,
    `date`, `datetime`, `duration`, `uuid`, `uri`, `email`;
  - another object by name, which embeds it (value objects, or the
    aggregate's own entities);
  - `ref X`, which holds X by ID;
  - `list T`, for a list of any of these.
- **Field options:** `required`, `identity`, `description`, `schema` (a
  schema.org property), `custom: true` (deliberately unmapped), and `enum: [..]`.
- **Unmapped fields are fine.** `validate` never flags them.

**Decide: how references are stored.** The example uses names (`ref
Customer`, `list OrderLine`). The options:

- **Names (recommended).** Readable in diffs and by hand. `object rename`
  rewrites every reference. A rename done by hand in an editor leaves broken
  references, which `validate` reports with a fix hint.
- **IDs** (`ref 01JD…`). Survives hand renames, as the UX brief intends, but
  the files become hard to read and review.

Cross-context references use `Context.Name` (`ref Payments.Payment`).

## glossary.yaml

```yaml
terms:
  - id: 01JD…
    name: Order
    definition: A customer's request to buy one or more products.
    synonyms: [Purchase]
    forbidden: [Basket]       # flagged when used as an object or field name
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

Requirements use `REQ-nnn` IDs instead of ULIDs, because people quote them.

## apply and export

`export` writes the whole model as one YAML (or JSON) document: the same
shapes as above, nested as `contexts[].objects[]`, plus `glossary` and
`requirements`. `apply -f model.yaml` reads one.

- **Matching:** each element matches by `id` when present, otherwise by name
  within its parent. Matched elements are updated and unmatched ones are
  created.
- **Upsert only (decide).** Elements missing from the document are kept, not
  deleted, so a partial document is a safe patch. The plan leaves patch
  versus whole-model open. A later `--prune` flag could delete what is
  missing, behind `--yes`.
- **Round trip:** `export` then `apply` of its output changes nothing. That
  is phase 2's exit test, so writes are deterministic: fixed key order, lists
  in file order, and no timestamps in model files.
- **`--dry-run`** returns the file-level diff and the problems without
  writing.

## validate

`validate` returns problems in the usual envelope. Errors make it exit 1;
warnings do not. Phase 2 checks:

| Code | Severity | Check |
|---|---|---|
| `model.duplicate_name` | error | two objects, contexts or terms share a name in one scope |
| `model.unknown_type` | error | a field type is neither a primitive nor a known object |
| `model.unknown_context` | error | a relation or a qualified reference names a missing context |
| `model.schema_unknown` | error | a `schema:` mapping is not in the pinned schema.org database (skipped when no database is installed, with a warning) |
| `ddd.entity_without_aggregate` | warning | an entity with no owning aggregate |
| `ddd.aggregate_by_value` | warning | an aggregate embeds another aggregate instead of `ref` |
| `ddd.value_object_identity` | warning | a value object has an `identity` field |
| `glossary.forbidden_synonym` | warning | an object or field name is a forbidden synonym |
| `glossary.missing_term` | info | an aggregate's name is not in the glossary |
| `req.unknown` | error | an object links a requirement that does not exist |

## The checkout example

`examples/checkout/` is the reference project: the phase 2 exit script builds
it end to end with commands, and the playground will bundle it.
