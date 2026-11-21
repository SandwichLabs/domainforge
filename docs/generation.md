# Generation

What `internal/gen` generates and how. The first part is the spec (the
commands, `gen:` settings, the mappings and the trace); the last part,
[Internals](#internals), is the rules for changing the code. The commands'
problem codes are in [contract.md](contract.md#problems).

DomainForge generates **OpenAPI 3.1** and **JSON Schema 2020-12** from the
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

## Output and settings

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
[domainforge.yaml](project-format.md#domainforgeyaml)). `gen set` checks the value as a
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
ending with a space, no backslash and not absolute (`model.CleanRelPath`),
a clean path (no empty, `.` or `..` segment, no drive at its start), not a
model file, nor inside one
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

## Errors block writing

A run validates the model first, as `validate` does. With any error, a run
that writes refuses (exit 1, `gen.blocked`: "the model has 1 error, so
nothing was generated; the first: …", hint `domainforge validate`). Warnings
never block. A dry run still generates and reports, with `gen.blocked` as a
warning.

## Files edited by hand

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
is refused. Links are seen through `model.Lstat`/`model.LinkAlong` on every
FS (the listing where it has no `Lstat`), never through `fs.Stat`. Removals follow, then the manifest. A manifest entry whose
file is gone is dropped. Commit `gen/` with LF line endings (this
repository's `.gitattributes` has `gen/** text eol=lf`): a CRLF checkout
would not match the manifest's hashes and would read as edited. Because the operation removes files
(and, with yes, replaces hand edits), it is `Destructive`: `generate`
carries `destructiveHint`.

## Results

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

## The JSON Schema mapping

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

**Rules** follow their enforcement (see [Rules](project-format.md#rules)):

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

## The OpenAPI mapping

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

## Trace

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


## Internals

- `internal/gen` is plain Go (builds for js) and never touches the filesystem: `Resolve` (settings: flag > `gen:` in `domainforge.yaml` > default), `Generate` (files in memory with their trace), `PlanRun` (compare with the files and `gen/.manifest`), `Apply` (write). The ops are in `internal/core/gen_ops.go`; a new target is one entry in `gen.Targets()`.
- One JSON Schema mapping (`schema.go`) serves both targets; they differ in how a schema names another (`refTo`). Documents are `Node` trees emitted by `node.go`, never through map iteration, so output is deterministic, and every line records its source element: that is the trace, recomputed by generating again.
- Generated bytes hold no ULIDs, timestamps or build info: `examples/checkout/gen/` is committed and must regenerate byte for byte (`go test ./internal/gen -update` rewrites it; `scripts/checkout.sh` diffs it).
- A write refuses on any validation error (`gen.blocked`, exit 1), and replacing or removing a file the manifest does not vouch for needs `yes` (`confirm.required`). The manifest is untrusted input (it comes with a clone): entries are checked like outputs, and a run removes only files where its target writes now.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.
- Names (schemas, files, operationIds, paths) are allocated through one used-set per document; `Node.set` panics on a duplicate key (Generate turns it into exit 70): use `replace` to change a value on purpose.
- An aggregate root has three OpenAPI schemas: read (`Order`, responses, open unless `strict_responses`), write (`OrderInput`: no identity, no lifecycle field in actions mode) and merge patch (`OrderPatch`). The JSON Schema files are the read shape, closed.
- `gen:` is read by `model.Load` (strictly) and written only by `gen enable|disable` (`enabled`) and `gen set|unset` (`output`, `settings.<key>`; `gen_target_ops.go`), through `edit`. `renderProjectFile` diffs each `p.Gen` target against the file as decoded (`genEqual`, `syncGen`) and touches only the keys that differ: other keys keep their place and comments, a new key goes last, an emptied `settings:`, target entry or `gen:` goes, and a removed key's comments (and those under it, a trailing end-of-file comment included) move to a neighbour (`removePair`); any change re-encodes the file (indentation normalised, blank lines dropped, CRLF and a BOM normalised). Only a yes/no setting (`GenTarget.BoolKeys`, filled by the ops) is written as a YAML boolean. `verifyProject` reads every target back. `sameModel` cannot see `gen:`, so the ops set `changed` themselves (or when the write moved other files: pending normalisation). `gen set` checks a value with `gen.Target.Check` (what `Resolve` checks, and more: `Setting.Kind()` is bool, enum, string, url or path; 1 KiB, no control characters, BOM or bidi controls (`model.HiddenRune`; `Resolve` checks that only for `api_version`, through `checkText`), not empty; an output's names ≤ 255 bytes with no edge spaces, not inside a model file) and the files (`outputOnDisk`: no link on the way, no file where a directory goes), and refuses a change only for problems it adds: `Resolve`'s (overlapping outputs) and `targetPlans`' (shared with `gen targets`: resolve, generate, plan every target), so an accepted value never breaks `gen targets` and a hand-broken `gen:` can be repaired. `gen unset` takes any key the file sets under the target's `settings:`, and `settings.KEY` for one as written (the TUI's row id for a key named like another row). `gen settings` (`gen.Inspect`) reads every key with its problem without failing, for the TUI's Settings tab. `enabled` is not a `gen set` key. A run lists a manifest file of a target that ran, outside where its configured output writes now, as `stale` (one `gen.stale_output` per target): never written or removed; a one-off `--output` run's files are `one_off` in the manifest and are never stale, nor does such a run make the configured files stale. `gen set|unset` generate only for a real change that resolves (`genChangeProblems`; the "before" plan only when the change's plan fails); tests count generations (`Deps.generations`). A target's `settings:` over 64 keys is one problem; error messages echo at most 64 bytes of a value (`gen.Quoted`). The TUI's `oneLine`/`clean` and the CLI's `printable` escape Cf characters.
- `task lint:openapi` runs Redocly (pinned) on the example's `openapi.yaml`; it needs the network, so it is a CI job, not part of `task check`. Rules turned off are in `scripts/redocly.yaml` with reasons.
