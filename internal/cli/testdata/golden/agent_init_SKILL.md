---
name: domainforge
description: Model a domain in domain-driven design terms with the domainforge CLI (bounded contexts, aggregates, entities, value objects, events, glossary, requirements), ground it in schema.org, and validate it. Use when creating or changing a DomainForge project (a directory with domainforge.yaml), mapping objects to schema.org, or answering questions about the domain model.
---

<!-- domainforge:begin -->
## DomainForge

This repository models its domain with [DomainForge](https://github.com/SandwichLabs/domainforge): bounded contexts, aggregates, entities, value objects and events, a glossary and requirements, kept as YAML under the directory holding `domainforge.yaml`. Objects and fields can be mapped to schema.org terms. Generating OpenAPI and JSON Schema from the model is planned, not built yet. Change the model through `domainforge`, not by editing its YAML by hand.

### Start with these commands

- `domainforge agent describe --json`: every command, its flags, input and output JSON Schemas, and the exit codes (`--op 'object add'` for one).
- `domainforge schema search "<noun>" --json`: schema.org types and properties for a concept.
- `domainforge apply -f model.yaml --dry-run --json`: what a model document would change, as diffs; drop `--dry-run` to write.
- `domainforge validate --json`: every problem in the model; exit 1 on errors.
- `domainforge export --json`: the whole model as one document, with identities.

### The loop

1. `domainforge agent describe --json` once, to learn the commands.
2. `domainforge export` to read the current model (or `domainforge init <Name> --namespace <reverse.dns>` in an empty directory).
3. For each new noun, `domainforge schema search "<noun>"`; map it only where a term genuinely fits, else leave it custom.
4. Write a document with the changes and run `domainforge apply -f <file> --dry-run --json`.
5. Fix every problem it reports (each has a `code`, a `location` and usually a `hint` with the fixing command).
6. `domainforge apply -f <file> --json`, then `domainforge validate --json` until it reports no errors.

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
      - name: OrderLine
        kind: entity
        aggregate: Order
        fields:
          - {name: sku, type: string, required: true}
          - {name: quantity, type: integer}
```

References: `Context`, `Context.Object`, `Context.Object.field`, a glossary term, `REQ-nnn`, `From -> To` for a relation.

### Field types

- A primitive: `string`, `text`, `integer`, `number`, `decimal`, `boolean`, `date`, `datetime`, `duration`, `uuid`, `uri`, `email`.
- An object's name embeds it: a value object, or one of the aggregate's own entities.
- `ref X` holds X's identity, not a copy: use it for another aggregate.
- `list T` is a list of any of these (`list ref Order` too).
- A bare name resolves in the field's own context; `Context.Name` names an object in another context. Cross-context references are allowed (usually `ref Payments.Payment`).
- A type may name an object you have not created yet: the write succeeds, reports `model.unknown_type` with a hint, and the reference resolves once the object exists.

### Context relations

`domainforge context relate From To --kind K --role R`: the role is From's side. In `customer_supplier` the downstream side is the customer. Declaring the other side on To is optional; if both sides declare the relation, the kinds must agree and the roles be one upstream and one downstream (`model.relation_mismatch` otherwise).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | the model has validation errors |
| 2 | usage error: unknown command, bad flag or argument, invalid config value, removal without --yes |
| 3 | not found: project, element or schema term |
| 4 | unavailable: the schema database, the embedding server, or storage |
| 5 | conflict with existing state |
| 70 | internal error: a bug in DomainForge; report it |

### Never block

- Pass `--json` and branch on `ok`, problem `code`s and the exit code, never on message text.
- Pass `--no-input`: nothing prompts (it is the default without a terminal).
- Removals need `--yes`; without it nothing is removed and the error lists what would break.
- Every write except the downloads (`db pull`, `model pull`) takes `--dry-run`, which returns the same result (with unified diffs for model files) and writes nothing.
- Adds take `--if-not-exists`, so retries are safe.
- Over MCP (`domainforge mcp`) the model operations are tools: `model_get`, `model_apply`, `validate`, `schema_search`, `model_rm`, `model_rename` and more.
<!-- domainforge:end -->
