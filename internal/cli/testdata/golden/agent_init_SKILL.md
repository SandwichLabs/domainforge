---
name: domainforge
description: Model a domain in domain-driven design terms with the domainforge CLI (bounded contexts, aggregates, entities, value objects, events, lifecycles, rules, flows, glossary, requirements), ground it in schema.org, and validate it. Use when creating or changing a DomainForge project (a directory with domainforge.yaml), mapping objects to schema.org, or answering questions about the domain model.
---

<!-- domainforge:begin -->
## DomainForge

This repository models its domain with [DomainForge](https://github.com/SandwichLabs/domainforge): bounded contexts, aggregates, entities, value objects and events, a glossary and requirements, state machines (an aggregate's lifecycle), business rules in CEL with sample payloads, and flows (use cases as steps), kept as YAML under the directory holding `domainforge.yaml`. Objects and fields can be mapped to schema.org terms, and OpenAPI 3.1 and JSON Schema 2020-12 are generated from the model into `gen/`. Change the model through `domainforge`, not by editing its YAML by hand.

### Start with these commands

- `domainforge agent describe --json`: every command, its flags, input and output JSON Schemas, and the exit codes (`--op 'object add'` for one).
- `domainforge schema search "<noun>" --json`: schema.org types and properties for a concept.
- `domainforge apply -f model.yaml --dry-run --json`: what a model document would change, as diffs; drop `--dry-run` to write.
- `domainforge validate --json`: every problem in the model; exit 1 on errors.
- `domainforge export --json`: the whole model as one document, with identities.

### The loop

1. `domainforge agent describe --json` once, to learn the commands.
2. `domainforge export` to read the current model (or `domainforge init <Name> --namespace <reverse.dns>` in an empty directory).
3. For each new object, find its schema.org type and its fields' properties (below); map only where a term genuinely fits, else mark the field custom.
4. Write a document with the changes and run `domainforge apply -f <file> --dry-run --json`.
5. Fix every problem it reports (each has a `code`, a `location` and usually a `hint` with the fixing command).
6. `domainforge apply -f <file> --json`, then `domainforge validate --json` until it reports no errors.

### Grounding in schema.org

Mapping needs the schema.org database (`domainforge db status`); semantic ranking also needs an embedding server (`domainforge embed status`), else results are keyword only and weaker. One object at a time:

1. `domainforge schema suggest Ctx.Object --json` (MCP: `schema_suggest` with `object`) ranks types for an unmapped object. The scores are a ranking, not an answer: read the candidates' labels, and `domainforge schema show <type>` (MCP: `schema_show`) for the one you pick. `domainforge schema suggest --all --json` (MCP: `schema_suggest` with `all: true`) lists every unmapped object, and every unmapped field of an object already mapped, at once: an unmapped object's fields are not listed until the object is mapped.
2. `domainforge schema suggest Ctx.Object --type <type> --json` (MCP: `schema_suggest` with `type`) scores each field against that type's properties, its own and inherited. Map the objects it holds first: a field that holds another object scores better once that object is mapped.
3. Write the type and the fields in one call: `domainforge schema map Ctx.Object <type> --field f=<property> --field g=<property> --dry-run --json` (MCP: `schema_map` with `field: ["f=<property>", ...]` and `dry_run: true`; a call without `dry_run: true` writes). Read the diff, then run it again without the dry run.
4. A field nothing fits (an internal code, a count the type has no property for) is custom: `domainforge schema unmap Ctx.Object.field --custom` (MCP: `schema_unmap` with `custom: true`). An identity field is often an internal key: map it only to an identifier property that means the same thing.
5. `domainforge validate --json`: `schema.out_of_domain` means a property is not defined on the object's type or its supertypes; `model.schema_unknown` a term the database does not have.

Check each pick against what the field means, not only its score: a property's range should hold what the field holds, properties every Thing has (`subjectOf`, `disambiguatingDescription`) often score well without meaning the field, and `next` proposes the best score, not a reviewed choice. A new object can carry its mappings in the apply document that adds it (`schema:` on the object and on each field, `custom: true` on a field). `schema suggest` scores only objects already in the model (`model.not_found` otherwise): for a new one, find the type with `domainforge schema search "<what it is>" --scope type` (MCP: `schema_search` with `scope`) and its properties with `schema show`, or add it unmapped first and suggest after.

### The apply document

A partial document is a patch: elements are matched by identity (the `meta:` URIs `export` writes), else by name. `apply` adds and updates, and never deletes; elements the document leaves out are reported, not removed. Remove and rename with `domainforge rm <ref>` and `domainforge rename <ref> <new>`.

```yaml
glossary:
  - {name: Order, definition: A customer's request to buy products., forbidden: [Basket]}
requirements:
  - {id: REQ-001, title: Place an order, status: accepted}
contexts:
  - name: Ordering
    description: Taking and tracking customer orders.
    objects:
      - name: Order
        kind: aggregate          # aggregate | entity | value_object | event | service
        schema: schema:Order
        requirements: [REQ-001]
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: placedAt, type: datetime, schema: schema:orderDate}
          - {name: lines, type: list OrderLine, required: true}
          - {name: status, type: string, enum: [placed, paid]}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Placed, initial: true}, {name: Paid, terminal: true}]
            transitions:
              - {from: Placed, to: Paid, event: OrderPaid}
        rules:
          - id: R-001
            expression: size(lines) > 0
            message: An order has at least one line.
            tests: [{expect: fail, payload: {lines: []}}]
      - name: OrderLine
        kind: entity
        aggregate: Order
        fields:
          - {name: sku, type: string, required: true}
          - {name: quantity, type: integer, min: 1, max: 99}
      - {name: OrderPaid, kind: event}
```

References: `Context`, `Context.Object`, `Context.Object.field`, a glossary term, `REQ-nnn`, `From -> To` for a relation, `Context.Object#lifecycle` for a state machine (`/State`, or `/From:Event:To` for a transition), `R-nnn` for a rule, `Context.Flow` for a flow (`/Command` for a step).

### Field types

- A primitive: `string`, `text`, `integer`, `number`, `decimal`, `boolean`, `date`, `datetime`, `duration`, `uuid`, `uri`, `email`.
- An object's name embeds it: a value object, or one of the aggregate's own entities.
- `ref X` holds X's identity, not a copy: use it for another aggregate.
- `list T` is a list of any of these (`list ref Order` too).
- A bare name resolves in the field's own context; `Context.Name` names an object in another context. Cross-context references are allowed (usually `ref Payments.Payment`).
- A type may name an object you have not created yet: the write succeeds, reports `model.unknown_type` with a hint, and the reference resolves once the object exists.

### Lifecycles, rules and flows

- A machine lives in its object (`machines:`), bound to a status field; one state is `initial`, end states are `terminal`. Each transition is `from`, `to` and the `event` object that fires it, with an optional `guard` and `command` (the verb that asks for it, `cancel`: it names the generated `POST /orders/{id}/cancel`), and `effects`: fields it sets as it fires (`effects: {attempts: attempts + 1}`), CEL over the guard's variables, all evaluated on the object before the transition; never a status or identity field.
- Rules live in their object (`rules:`): an `id` (R-nnn), a CEL `expression` over the object's fields by name (and `self`), a `message`, and `tests`: sample payloads that should `pass` or `fail`. A guard also sees `event`, the event's payload.
- Field constraints (`min`, `max`, `min_length`, `max_length`, `pattern`, `format`) sit on the field.
- `domainforge rule test R-001 --json` runs a rule's cases (MCP: `rule_test`); `domainforge machine simulate Ctx.Object --event Name --event 'Name={…}' --json` steps a lifecycle (MCP: `machine_simulate`): each step lists what its effects changed and the rules that fail after it. `validate` reports unreachable states, dead ends, ill-typed expressions and failing cases.
- Flows are a context's use cases (`flows:`): steps with `command`, `actor`, `aggregate`, `event` and `policy`, and `failures` per step; `instances` name the aggregates a flow drives, each with a `start` state and `with:` field values it starts with.

### Generated output

- `gen/` is generated and read-only: `domainforge gen all` writes `gen/openapi.yaml` and `gen/schemas/<Object>.json`; never edit them, change the model and generate again.
- `domainforge gen run --json` shows what generating would change (MCP: `generate`, a dry run unless `write` is true). A model with validation errors is not generated (`gen.blocked`, exit 1); a file edited by hand is replaced only with `--yes`.
- Problems `gen.rule_extension` and `gen.rule_docs` name rules the schemas cannot enforce: write a rule as a field constraint to make it a JSON Schema keyword.
- `domainforge gen trace gen/openapi.yaml:<n> --json` names the model element a generated line comes from, with its file and line (MCP: `trace`).

### Context relations

`domainforge context relate From To --kind K --role R`: the role is From's side. In `customer_supplier` the downstream side is the customer. Declaring the other side on To is optional; if both sides declare the relation, the kinds must agree and the roles be one upstream and one downstream (`model.relation_mismatch` otherwise).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | a gate did not pass: the model has errors (validate), a rule case (rule test), an invalid state (object check), a TLA+ check (gen check), or with --check gen run, apply, rule typecheck, machine analyze, flow simulate |
| 2 | usage error: unknown command, bad flag or argument, invalid config value, removal without --yes |
| 3 | not found: project, element or schema term |
| 4 | unavailable: the schema database, the embedding server, or storage |
| 5 | conflict with existing state |
| 70 | internal error: a bug in DomainForge; report it |

### Never block

- Pass `--json` and branch on `ok`, problem `code`s and the exit code, never on message text.
- Pass `--no-input`: nothing prompts (it is the default without a terminal).
- Removals need `--yes`; without it nothing is removed and the error lists what would break.
- Every write except the downloads (`db pull`, `embed pull`) takes `--dry-run`, which returns the same result (with unified diffs for model files) and writes nothing; `gen run` is a dry run unless `--write`.
- Adds take `--if-not-exists`, so retries are safe.
- Over MCP (`domainforge mcp`) the model operations are tools: `model_get`, `model_apply`, `validate`, `schema_search`, `schema_suggest`, `schema_map`, `schema_unmap`, `model_rm`, `model_rename`, `rule_test`, `machine_simulate`, `generate`, `trace` and more.
<!-- domainforge:end -->
