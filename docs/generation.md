# Generation

What `internal/gen` generates and how. The first part is the spec (the
commands, `gen:` settings, the mappings and the trace); the last part,
[Internals](#internals), is the rules for changing the code. The commands'
problem codes are in [contract.md](contract.md#problems).

DomainForge generates **OpenAPI 3.1** and **JSON Schema 2020-12** from the
model (`internal/gen`, plain Go, also in the browser build), and, when
enabled, **TLA+** modules for bounded model checking with TLC
([TLA+](#tla)) and **Markdown + Mermaid** documentation
([The docs target](#the-docs-target)). AsyncAPI is later; a target is one entry in `gen.Targets()`
(a name, a default output, its settings and a function from the model to
files), so adding one changes nothing else.

| CLI | MCP tool | What it does |
|---|---|---|
| `gen openapi`, `gen jsonschema`, `gen tla`, `gen docs` | (CLI only) | Generate one target (`gen tla` and `gen docs` run even while disabled); `--dry-run` shows each file's diff, `--output` and `--set KEY=VALUE` (repeat) override `domainforge.yaml` for this run |
| `gen all` | (CLI only) | Generate every enabled target |
| `gen diff [--target T,…] [--check]` | `generate` | What generating would change, as diffs: a dry run unless `--dry-run=false` (`dry_run: false`), which writes. `up_to_date` says whether a real run would write or remove nothing. `--check` (`check: true`) is the CI gate: exit 1, `gen.out_of_date` per file, when a real run would create, replace or remove any file (the manifest included) or the model has errors ([contract.md](contract.md#checks)) |
| `gen trace FILE[:LINE\|#POINTER]` | `trace` | The model element a generated line or JSON pointer comes from |
| `gen targets` | (CLI only) | Every target: enabled, output, settings with their source, files, and state |
| `gen settings` | (CLI only) | Every target's keys as `domainforge.yaml` sets them (else the default), each with its problem; works when `gen:` does not resolve |
| `gen set`, `gen unset`, `gen enable`, `gen disable` | (CLI only) | Change `gen:` in `domainforge.yaml` (below) |

## Output and settings

```
gen/
  openapi.yaml               the openapi target (.json for JSON)
  schemas/<Object>.json      the jsonschema target: one file per object
  tla/<Module>.tla           the tla target (off unless enabled): a module per machine,
  tla/<Module>.cfg           flow and object with rules, each with its TLC configuration
  tla/<Module>.witness.cfg   and its witnesses
  docs/README.md             the docs target (off unless enabled): the index,
  docs/<context>.md          a page per context, glossary.md and requirements.md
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
`jsonschema`, `tla` and `docs` or a file for `openapi` if something is already there. It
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
  tla:
    enabled: true                 # off by default: gen enable tla
    settings:
      decimal_scale: "2"          # gen set tla decimal_scale 2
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
| openapi, jsonschema, docs | `source_keys` | `ref,url`; any of `ref`, `path`, `line`, `symbol`, `url`, `note` | which keys of each source `x-domainforge-sources` and `x-domainforge-requirements` write, and the docs pages ([Sources](#sources)) |
| jsonschema | `base_uri` | `https://` + the namespace reversed + `/schemas/` | each schema's `$id` is this and its file name |
| tla | `int_min`, `int_max` | `-2`, `3`; whole numbers from -1000 to 1000, `int_min` ≤ `int_max` ≤ `int_min` + 64 | the integers a check tries |
| tla | `string_values` | `2`; 1 to 8 | how many symbolic strings (`"s1"`, `"s2"`…) a check tries, beside the string literals the expressions use |
| tla | `list_max` | `2`; 0 to 4 | the longest list a check tries |
| tla | `decimal_scale` | `off`; 0 to 6 | `number` and undeclared `decimal` values as integers in units of 10^-N, and the least module scale (a declared `scale:` can raise it; *Exact decimals and time ticks in TLA+*); `off`: undeclared decimals and numbers are not modelled, and expressions on them are unknown booleans |
| tla | `time_ticks` | `off`, `day`, `hour`, `minute`, `second` | timestamps and durations as integer ticks of the unit since 2000-01-01T00:00:00Z (*Exact decimals and time ticks in TLA+*); `off`: not translated |
| tla | `flows` | `true`, `false` | a module per flow |
| tla | `witnesses` | `true`, `false` | a `.witness.cfg` per module (below) |
| tla | `liveness` | `true`, `false` | `AlwaysTerminates` in a machine's `.cfg` |
| tla | `runs` | `1`; 1 to 3 | how many runs of each flow its module interleaves (instances marked `shared` are one aggregate across them) |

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
  file with one of its extensions directly in its output directory: `.json`
  for `jsonschema`, `.tla` and `.cfg` for `tla`, `.md` for `docs`): after an output moves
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
| `decimal` | `type: string`, `x-domainforge-decimal: true`, `pattern` `^-?(0\|[1-9][0-9]*)(\.[0-9]+)?$`, with `scale: N` `(\.[0-9]{1,N})?` (N = 0: no fraction) (setting `decimal: number`: `type: number, format: decimal`, with `scale: N` `multipleOf: 10^-N`) |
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
| `sources` (object or field) | `x-domainforge-sources`: the element's sources ([Sources](#sources)) |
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
(`from` and `to` as status values, `event`, `guard`, and `effects`: a
mapping of each field the transition sets to its CEL expression, written
only when it has some). A machine bound to no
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
  `to`, `event`, `command`, `guard`, and `effects`, a mapping of each
  field the transition sets to its CEL expression, as in
  `x-domainforge-lifecycle`); from any other state, or when no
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

## Sources

An element's `sources`
([project-format.md](project-format.md#sources-citations-and-code-locations))
are written where the element already is in the output, and nowhere else.
A model without sources (and without external IDs) generates exactly the
bytes it does today in every target (the committed `examples/checkout/gen/`
does not change): nothing is written for an element whose list is empty,
not even an empty list. No generator fetches a URL.

**Which keys.** OpenAPI and JSON Schema write each source's `ref` and
`url` only, by default: a generated API document is published, and the
paths, symbols and notes of a reverse-engineered code base often should
not be. The setting `source_keys` (both targets; `gen set openapi
source_keys ref,url,path,line,symbol,note`) widens it: a comma-separated
list of those keys, each at most once, in any order (written in the
model's order: `ref`, `path`, `line`, `symbol`, `url`, `note`); anything
else is `gen.bad_config`. A source with none of the chosen keys set is
left out, and an element left with none writes nothing. TLA+ comments
write every key (they stay beside the model). Text goes through the same
checks as all model text in generated files (hidden runes escaped).
`path` is written as the model has it, relative to the source base (not
to the generated file). A `url` `validate` would not accept
(`source.bad_url`: only a dry run on a model with errors gets this far) is
left out of its source, so no generated file carries a link of another
scheme. The lines of a source trace to the element that holds it.

| Element | OpenAPI | JSON Schema | TLA+ |
|---|---|---|---|
| context | its tag in `tags` (`x-domainforge-sources`, last); a context without an aggregate root has no tag, so nothing | nothing (no document is a context's) | nothing |
| object | its read schema in `components.schemas` (`x-domainforge-sources`, then `x-domainforge-requirements`, the schema's last keys); not the `…Input`, `…Patch`, `…Page` or `…Request` schemas | its file's root schema (the same keys, last) | its rules module's header |
| field | its property in the read schema (`x-domainforge-sources`, last; beside `$ref` too, which 3.1 allows) | its property (the same) | nothing |
| machine | its entry in `x-domainforge-lifecycle` (`sources`, the entry's last key) | the same | its machine module's header |
| transition | its entry in `x-domainforge-lifecycle` and in `x-domainforge-transitions` (`sources`, last) | its entry in `x-domainforge-lifecycle` | above its action in its machine module |
| rule (with an expression) | its entry in `x-domainforge-rules` (`sources`, after `requirements`) | the same | above its operator in its rules module |
| rule in prose | nothing (its message is appended to the description, which stays as it is) | nothing | nothing |
| flow, step | nothing (flows are not in these documents) | nothing | the flow module's header; above each step's action |
| requirement | in the linking object's `x-domainforge-requirements` (below) | the same | nothing |
| term | nothing (the glossary is not in these documents) | nothing | nothing |

**`x-domainforge-requirements`** on an object's read schema (and its JSON
Schema file) lists the requirements the object links (`requirements:`) and
then those its emitted rules link, each once, in that order, that have an
`external_id` or sources: `id`, `external_id`, `sources` (by
`source_keys`). A requirement with neither is not listed, and an object
with none listed has no key. A link to a requirement that does not exist
is skipped. A rule's `requirements` in `x-domainforge-rules` stay
`REQ-nnn` strings.

Inside an `x-domainforge-*` extension the key is `sources` (the extension
already marks it as DomainForge's); on a schema, a property or a tag it is
`x-domainforge-sources`. OpenAPI's `externalDocs` is not used: it holds
one URL, an element may have 64 sources, and not every source is a URL.

**In TLA+**, sources are comments only: one line per source, right before
the `\* @df <element>` line above the action or operator (so the `@df`
line stays the one right above it; for a module's subject, between its
`---- MODULE` line and its `@df` line), `\* source: ` then the set fields
`ref`, `path` (with `:line`), `symbol`, `<url>` and `note`, separated by `
| `. The text goes through the module's comment rule (`tlaComment`: one
line, each byte outside printable ASCII becomes `?`, so `§` reads `??`;
`(*` and `*)` are broken up; at most 200 bytes, then `...`). In a flow
module only the flow's and its steps' sources are written, not those of
the transitions it inlines (its machine module has them). A module grows
by at most 64 lines per element that carries them: linear in the model.
**Comments never cost a check**: when a module with its source comments
would pass the 4 MiB cap (`gen.tla_too_large`), it is written without
them and `gen.tla_sources_dropped` (warning) says so; only a module over
the cap without them is refused, as before. Comments change no name (the
used-set, `tlaNames`, never sees them), no definition and no check: the
`.cfg`s, the differential module and `scripts/tla-expect.txt` are
unaffected, and a module without sources has its bytes of today.

## The docs target

The `docs` target writes the model as **Markdown with Mermaid diagrams**:
documentation of the domain for people (engineers, support, auditors)
that is as current as the model, because it is generated from it. It
covers what OpenAPI and JSON Schema leave out: the glossary,
requirements with their external IDs and status, flows, and the
behaviour of machines and rules. It is **off unless enabled** (`gen
enable docs`), like `tla`, so no project's outputs (nor its `gen diff
--check`) change until it asks; `gen docs` runs it either way.

**Files** (default output `gen/docs/`; flat, as a directory target owns
only the files directly in its output, extension `.md`):

| File | What it is |
|---|---|
| `README.md` | the index: the project (name, namespace, schema.org version), a table of the contexts (objects, machines, rules, flows, description), links to the glossary and the requirements |
| `<context>.md` | one page per context, named by its kebab name (`ordering.md`): its description, sources and relations, a table of its objects, then each object (below) and each flow |
| `glossary.md` | the terms, when there are any: definition, synonyms, forbidden words (shown as "Avoid"), sources |
| `requirements.md` | the requirements, when there are any: a table (ID, title, status, external ID), then each one with its body, acceptance criteria, sources and the elements that link it ("Linked from": objects, rules, flows, each a link) |

A page is named by its context's slug (below; `context` when it has
none, as `€` does), compared ignoring case (file names on macOS):
`ordering.md`, `注文.md`, `café.md`. A slug that `readme`, `glossary` or
`requirements` already is, or that two contexts share, takes `-` and the
first 8 hex digits of the SHA-256 of the context's name
(`readme-44ff2638.md`), so a page's name does not depend on the order of
the contexts.

**Renderers.** The pages are CommonMark with GitHub Flavored Markdown's
tables (GitHub, GitLab, Gitea and Forgejo, and static sites built on
CommonMark renderers); diagrams are Mermaid code blocks, drawn where the
host renders them (GitHub and GitLab do). Escaping also keeps `{` and `}`
out of reach of template hosts (MDX, VitePress, Jekyll's Liquid), though
those are not targets the pages are checked against.

**An object** is a heading with its kind (and the aggregate an entity
belongs to), its schema.org mapping (a link to `https://schema.org/<Term>`
when it is `schema:<identifier>`, else code), the requirements it links
(links into `requirements.md`), its description and sources, then:

- **Fields**, a table: field (the identity marked), type (an embedded,
  `ref` or `list` object type is a link to that object, on its page),
  required, constraints (`enum`, `min`, `max`, `min_length`, `max_length`,
  `pattern`, `format`: the native rules), schema.org, description. Fields'
  sources follow the table, a list by field.
- **Each machine**: its status field, description and sources, a Mermaid
  `stateDiagram-v2` (`[*]` into the initial state and out of each terminal
  one; each transition one edge labelled with its event, `[guard]` and
  `/ field = effect, …`, cut at 160 bytes), then a table of states
  (initial, terminal, description) and one of transitions (from, to,
  event, command, guard, effects, actions, description), whose sources
  follow it. The tables are the whole truth; the diagram is a picture of
  them.
- **Rules**, a table: ID (an anchor), severity, enforcement (`extension`
  for an expression, `docs` for prose; field constraints are in the
  fields table), the CEL expression, message, requirements, and **cases**:
  how many the rule declares and what they expect (`2: 1 pass, 1 fail`).
  Generation evaluates nothing: no case is run and no check's result is
  written (`rule test` and `gen check` do that), so the pages depend on
  the model alone. Rules' sources follow the table.

**A flow** is a heading with its description, requirements and sources,
a table of its instances (name, aggregate, start, `with` as compact JSON
with keys sorted and `<`, `>`, `&` as they are, or a note when it is not
JSON, shared), a Mermaid `sequenceDiagram`, then a table of steps (step, actor,
handled by: its instances or aggregate, with its locks after them when it
has any, `(holds old; releases old)`, event, policy) and, per step with
failure paths, a list: when, the event and where it goes, the
compensation; then a table of interruptions (when, event, where,
compensation). In the diagram the participants are the actors (in step
order; a step with no actor comes from the flow itself, a participant
named after it) and then the instances (or aggregates); a step is the
command from its actor to each instance it names and its event back; a
failure path is an `opt Failure: <when>` block delivering its event to
its instances, with the compensation as a note; an interruption is an
`opt Interruption (any step): <when>` block after the steps. Steps'
sources follow their table.

**Sources** are written where their element is, as a list: `ref` (a link
when the source has a `url`), `path` (code, with `:line`), `symbol`
(code), `url` (a link), `note`, joined by ` · `. Which keys are written is
the `source_keys` setting (default `ref,url`, as for OpenAPI and JSON
Schema, [Sources](#sources)): a documentation site is published too, and
the paths of a reverse-engineered code base often should not be; `gen
set docs source_keys ref,path,line,symbol,url,note` widens it. A `path`
is text, never a link (it is relative to the source base, not to the
page); a `url` is a link only when `validate` accepts it (`http` or
`https`, `model.SourceURLOK`), else it is left out. A source with none of
the chosen keys is left out; an element with none left writes nothing.
External IDs are written beside their requirement (its table and its
section). No generator fetches a URL.

**Links and anchors.** Each linked element has an explicit anchor, `<a
id="…"></a>` before its heading (rules: in their row), from its kind and
its name, never its ULID (generated bytes hold no identities:
`scripts/checkout.sh` rebuilds the example with new ones and diffs
`gen/`), prefixed `df-` so none is one GitHub derives from a heading:
`df-object-<slug>`, `df-machine-<object>-<machine>`, `df-rule-<id>`,
`df-flow-<slug>` on a context page, `df-term-<slug>` and `df-req-<nnn>` on
theirs. A **slug** is the name's letters and digits, of any script, after
NFC normalisation and lowercased, in words joined by `-` (a word breaks
where `model.Kebab` breaks one, `OrderLine` is `order-line`, and at
anything else), at most 100 bytes. Anchors alike on one page (`Order_Line`
and `OrderLine`) each take `-` and 8 hex digits of the SHA-256 of the
element's full name, whatever the order, so adding an element never moves
another element's anchor onto it (the old anchor of the one it now shares
a slug with goes: a link to it breaks rather than lands elsewhere); only
elements with the very same name (a model with errors) take a number. A
rename moves an anchor (the pages are regenerated together, so links
between them follow; a link from outside to the old name breaks).
Every page links back to `README.md`.

**Escaping.** Model text is untrusted (it comes with a clone) and every
string reaches the page through exactly one escaper for where it goes:

| Where | Escaper | What it does |
|---|---|---|
| a heading, a table cell, a list item, a line of prose | `mdText` | one line (line breaks become spaces; control characters dropped and Unicode format characters shown as `‮`, `textsafe.OneLine`), then a backslash before each of `` \ ` * _ [ ] < > \| # ~ & $ ! { } `` (no HTML, no entity, no Markdown link or image, no emphasis, no math, no template braces, no cell break), an empty `<span></span>` after a `:` that starts `//` or an `:emoji:` shortcode, after an `@` before a letter or digit, and inside a `www.` (no GFM autolink of a URL or an email, no GitHub @mention or emoji: the text shows as written), and before a `+`, `-` or `=` that starts the text, or the `.` or `)` after the digits that start it (no list, no setext heading) |
| a description, a requirement's body | `mdBlock` | each line through `mdText` with its leading space trimmed (no indented code block); blank lines kept as paragraph breaks, runs of them one |
| an expression, a type, a path, a symbol, an enum value | `mdCode` | `<code>` and `mdText`'s escape and `</code>` (a backtick code span would show a backslash before an escaped `\|`, and GFM splits a cell at an unescaped one even inside a span) |
| a link's target | `mdURL` | only a URL `model.SourceURLOK` accepts, or one the generator builds (schema.org, a page and anchor), in `<…>` with `<`, `>`, `\`, space and `\|` percent-encoded |
| a Mermaid label (a state, an edge, a participant, a message, a note, an `opt` block) | `mmdText` | an allowlist: letters, digits, space and `_ . , ( ) ' + * / = ! ?` stay; every other character is a Mermaid entity code (`#62;` for `>`, `#35;` for `#`, `#59;` for `;`), so no label can end its line, start a comment (`%%`), an arrow (`-->`, `->>`), a block, a directive or HTML; cut at 160 bytes before escaping |
| an anchor, a page name | `slug` | letters and digits of any script (NFC, lowercased) in words joined by `-`, at most 100 bytes; alike on one page: and a short hash of the full name (above) |

Mermaid names are never model text: states are `s1`, `s2`… (`state "…"
as s1`), participants `p1`, `p2`… (`participant p1 as …`), so a state
named `end` or `[*]` is a label like any other. The header is an HTML
comment (`<!-- Generated by DomainForge from the model df://… Do not
edit: … -->`), with any `--` in it broken up.

**Caps.** A page grows linearly with its context (each element writes a
bounded number of lines of its own text; a name a label repeats, such as
the field before each of its sources or the object in a requirement's
"Linked from", is cut at 80 bytes with an ellipsis). A diagram stops being
built as soon as it passes a cap, so a flow whose failures and
interruptions reach every instance costs the caps, not their product;
it is left out, with a
note in its place and `gen.docs_diagram_omitted` (info), when it would
pass what Mermaid renders by default: more than 100 states or 200 edges
for a machine, more than 50 participants or 400 messages for a flow, or
40,000 bytes (Mermaid 11's defaults are `maxTextSize` 50,000 characters
and `maxEdges` 500; it decodes `#62;`-style entity codes in a diagram's
text before it parses it, which `mmdText` relies on); the tables are written whatever the size. A page stops being written
when it would pass 4 MiB and is written as a stub instead (its title, cut
at 80 bytes, the index link and a note naming the cap in bytes) with
`gen.docs_too_large` (warning), so the index never links to a missing
page.

**Deterministic.** Pages, sections and rows are in model order (effects
by field name, `with` keys sorted), with no timestamps, ULIDs or build
information, so a second run is all `unchanged`, like every target.
**Totality**: a model with errors still generates on a dry run (a type
naming no object is code, not a link; an unknown event or instance is
written as it is spelled).

**Trace.** Every line traces to its element (`gen trace
gen/docs/ordering.md:42`): a field's row to the field, an edge and a
transition's row to the transition, a state's row to the state, a step's
row and its messages to the step, a term's section to the term, a
requirement's to the requirement, headings and structural lines to the
enclosing element, the header to the project; `gen locate` finds them
(but a requirement's: its URI has no fragment, so `gen locate REQ-nnn`
finds no lines in any target, though `gen trace` of its section names it).
Pages have no JSON pointer (`FILE#POINTER` is `gen.bad_location`).

The checkout example keeps docs off (its committed `gen/` and
`scripts/checkout.sh` are unchanged); its pages are the golden
`internal/gen/testdata/docs/checkout` (`TestDocs_CheckoutGolden`, `go
test ./internal/gen -update`). `spec/` is checked structurally on every
run (`TestDocs_Spec`: it generates with no findings beyond diagram
notes, twice alike, every Mermaid block in the grammar above) but not
committed as a golden: every slice changes a requirement's status, and
a golden would turn each into a regeneration chore.

**Rendered, not only parsed by the test's grammar.** `task docs:diagrams`
(the full gate `pele`, skipped without node 22 or later) renders every
Mermaid diagram of the checkout example's pages, `spec/`'s and the hostile
fixture's (`TestDocs_HostileText`'s model) with
[Pele](https://github.com/obsidianmd/pele) (MIT, no runtime dependencies,
Mermaid 12.1's syntax), pinned in `Taskfile.yml` by version and SHA-256
and fetched from the npm registry into `dist/pele` (never committed);
any parse or render error fails, and a deliberately broken diagram must
(`TestPele_Diagrams`, build tag `pele`, through `scripts/pele-check.mjs`).
GitHub draws diagrams with mermaid.js, not Pele: Pele is a proxy for it,
a second implementation of the same syntax, not the renderer the pages
meet.

## TLA+

The `tla` target writes [TLA+](https://lamport.azurewebsites.net/tla/tla.html)
specifications of the model's behaviour, for TLC, the TLA+ model checker:
which states a machine can reach, whether a flow can get stuck, whether a
rule can hold at all. It is **off unless enabled** (`gen enable tla`), so
a project's outputs do not change until it asks; `gen tla` runs it either
way. A check is **bounded, not a proof**: integers, strings and lists range
over the small sets the settings give, and every generated file says so in
its first lines.

**The rule the translation keeps.** What cannot be translated exactly is
over-approximated, never under-approximated: it becomes an independent
**unknown** (a free boolean the check tries both ways), so the
specification allows at least every behaviour the model has. A result
reads accordingly:

- a **violation** is a trace TLC found; in a module with no unknowns it is
  one the model has, and in a module with unknowns it may need an unknown
  to take a value the model never gives;
- a property that **holds** is trustworthy only in a module with **no
  unknowns**: there it holds for every value within the bounds; with
  unknowns it may hold only because an unknown let a transition fire;
- so **witnesses** (a state reached, a step's event taken, a flow's end, a
  rule satisfied) and **liveness** (`AlwaysTerminates`) in a module with
  unknowns are **optimistic**. Such a module says so in its header, in its
  `.cfg`s, and after each witness's comment ("optimistic: this module has
  unknowns").

**Files** (default output `gen/tla/`), one module per machine, per flow
(`flows: true`) and per object with expression rules, each with a TLC
configuration:

| File | What it is |
|---|---|
| `<Context>_<Object>_<machine>.tla` | the machine: its states, one action per transition, `Next`, `Spec` |
| `<Context>_<Flow>.tla` | the flow, with the machines it drives inlined |
| `<Context>_<Object>_rules.tla` | each rule as an operator over a record of the object's fields |
| `<Module>.cfg` | the bounds, `SPECIFICATION Spec` and the properties that should hold |
| `<Module>.witness.cfg` | (`witnesses: true`) invariants a check should violate: each violation is a trace that reaches a state, takes a step's event, ends a flow or satisfies a rule |

Module names are escaped and allocated through one set per run, compared
ignoring case (file names on macOS); every name inside a module goes
through one set per module: a character outside `[A-Za-z0-9_]` becomes
`_`, a name with no letter takes an `x`, and a TLA+ keyword, an operator of
the standard modules (`Nat`, `Seq`, `Len`, `Print`…), a `WF_`/`SF_` prefix
or a name the generator defines itself (`Init`, `Next`, `vars`,
`TypeOK`…) is prefixed `x_`; two names that escape alike take a number
(`Draft_2`). Record field names have their own set per object. Model text
in a comment is one line of printable ASCII with no `(*` or `*)`; a model
value TLA+ strings cannot hold (anything but printable ASCII) is written
escaped and made distinct (`"caf??~1"`), in one pool per module with
the enum, state and literal values. No ULID, timestamp or build
information is written, so a second run changes nothing, and every line
traces like any other target's. A module over 4 MiB is not written
(`gen.tla_too_large`, warning).

**Semantics** are the model's own: a machine as in
[Machines](project-format.md#machines), a flow as in [What a flow
means](project-format.md#flows). Transitions change the state and the
fields their effects set ([Effects](#effects-in-tla) below), and in a
machine module a field another machine of the object sets may change at
any step; every other field keeps the value it starts with (any value within the bounds, or a
flow instance's `with:` value), and an event's payload is any value each
time it is delivered. Every
transition whose guard holds may fire (TLC explores each; `machine
simulate` fires the first listed, and `validate` warns of two that can
fire together, `machine.overlapping_guards`). A field that is not
`required` (nor an identity) may be absent from a value: reading it is a
CEL error, which blocks a guard and fails a rule (as `machine simulate`
does), so such a read is an unknown. A guard that errs stops the whole
event (no transition after it in declaration order fires): in a flow
module each guard with unknowns has a third outcome, an error boolean
(`u_N` in its step's `\E`), and `Take`/`Fire` of a transition require
that it, and no earlier candidate from the same state, errs, so an event
can be blocked by an error and the step take its failure path. A machine
module leaves that out, which over-approximates (a transition may fire
whenever its guard can hold).

**A machine is modelled by its status field's value**, so the value must
tell its states apart, be text and be the machine's own: a machine bound to
the same field as another (`machine.shared_field`), a machine whose states share one value
(`OnHold` and `On_Hold` against an enum `on_hold`: `machine simulate`
tracks the state's name and tells them apart) or whose status field is
not text gets no module, and no flow driving it does
(`gen.tla_state_collision`, error; `validate` warns first,
`machine.state_mismatch`, `machine.field_type`). Another machine's status
field, read by a guard, is a free field in a machine module (any value of
its type) but that machine's state in a flow module that drives it.

**A machine module** has `VARIABLES status` (the state, as the status
field's value: `"placed"`) and `self` (a record of the fields its guards
read; left out when they read none), `States`, `Terminal`, `Initial`
(with `ASSUME Initial /= {}`), `TypeOK`, `Init`, one action per transition
named `From_Event_To` (`Placed_PaymentReceived_Paid`) with the event's
payload bound by `\E ev \in D_<Context>_<Event>` when the guard reads it,
`Next`, and `Spec == Init /\ [][Next]_vars /\ WF_vars(Next)`. Its `.cfg`
checks:

| Property | Kind | Says |
|---|---|---|
| `TypeOK` | invariant | the variables stay in their domains |
| `NoDeadEnd` | invariant | a state that is not terminal always has a transition that can fire (`ENABLED Next`), for every value of the fields: guard-aware, where `machine.dead_end` only looks at the graph. A transition back to the same state counts |
| `NoTrap` | invariant | a state that is not terminal always has a transition to another state that can fire (`ENABLED (Next /\ status' /= status)`), for every value of the fields: a self loop is not progress. A state whose only transition enabled is a self loop (`Overridden -> Overridden`, its way out guarded by a condition the fields never meet) passes `NoDeadEnd` and violates `NoTrap`; a state with no transition enabled violates both |
| `AlwaysTerminates` | property (`liveness: true`, machines with terminal states) | under weak fairness every run reaches a terminal state: any cycle through two or more states violates it (a transition back to the same state is a stutter, not a step, unless its effects change a field: then it is a step, and a self loop that counts forever is a cycle); optimistic, and marked so, in a module with unknowns |
| `Reachable_<State>` | witness | `~(status = "<value>")`: violated exactly when the state can be reached with the guards as written |

`NoDeadEnd` and `NoTrap` that hold are optimistic in a module with
unknowns, like every property that holds there (an unknown may let a
transition fire that the model never fires); the comment above them says
so ("optimistic: this module has unknowns"). A violation of either is a
trace to the stuck state (read like any violation above). `NoTrap` is a
machine module's check only: a flow module's analogue is `NeverStuck`,
since a flow often ends with its machines part way through their
lifecycles, so a machine that stays put is no fault there.

**A flow module** has `pc` (the step about to run, as its command, then
`"done"`, `"failed"` or `"stuck"`, and `"interrupted"` when the flow has
interruptions; a step named like one of those takes a number), one state
variable per machine of each instance its steps drive (an implicit
instance is named after its object, `Order_lifecycle`; a declared one
after itself, `old_lifecycle`) and one record variable per instance for
the fields their guards read (`Order`, `old`): two instances of one
object are two variables each, never shared. `Init` puts each instance's
machines in their initial states, except the one its `start` names,
which starts there. Every declared instance whose aggregate has a
machine gets its variables, in declaration order before the implicit
ones, even one no step names (an interruption still moves it). Each step is `Step_<Command>`; `Take_…`
and `Fire_…` operators per machine say whether it takes an event and how it
moves, defined once per object and event in the module, whatever steps and
failure paths deliver it. The event's payload and the guards' unknowns are
bound once per step (at most 12 unknowns for all its guards; past that
each machine's guards on the event are one unknown and one error boolean
of its own, so machines still move apart), so the step either fires every listening machine
and moves on, or is blocked and takes one of its failure paths (delivering
each failure's event as compensation: `IF Take THEN Fire ELSE UNCHANGED`,
each machine on its own) to `"failed"`, or, with none, goes to `"stuck"`.
A step with `instances:` binds its payload once for all of them and
fires when every listening machine of every instance takes it (its
blocked condition is the negation of all their `Take`s together); the
12-unknown cap counts every instance's guards (counted apart, taking
nothing from the module), and past it each instance's machines collapse
as above. A collapsed machine with no guard keeps one error boolean
when a transition's effect is not exact (it may still err). A module's
unknowns (its trust, `gen check`'s `unknowns`) are the ones its text
holds: those an expression or a delivery past the cap replaced are not
counted. A failure path's or an
interruption's event goes to its targets (`instance:`, `instances:`),
else to the step's instances or, for an interruption, every instance:
one payload, each target's unknowns in a conjunct of its own.
Each interruption is an action `Interrupt_<when>` (its `when` escaped),
enabled whenever `pc` is not an end state: it binds its event's payload
once (the event happens once, so every instance sees one payload), each
instance's guards' unknowns in a conjunct of its own, moves every machine
that takes it (`IF Take THEN Fire ELSE UNCHANGED`, each on its own) and
sets `pc` to `"interrupted"`; one without an event changes only `pc`. A
flow with no steps is done at once: it has no `"interrupted"` end and no
interruption actions. Its `.cfg`
checks `TypeOK` and `NeverStuck` (`pc /= "stuck"`). Its
witnesses are `StepDelivers_<Step>` for each step whose event some machine
listens to (`~(pc = <the next step>)`: violated when a machine takes it,
so a step whose event can never be taken shows), `Reachable_done`,
with failure paths `Reachable_failed`, and with interruptions
`Reachable_interrupted`. A flow with no instances and no interruptions
gives the module it gave before, byte for byte.

**Several runs** (`runs: N`, 2 or 3; [What a flow
means](project-format.md#flows)): the module interleaves N copies of
the flow. Run 1 keeps the names a one-run module uses; run k's variables
and actions take `_k` (`pc_2`, `old_2_lifecycle`, `Step_MarkOld_2`,
`Interrupt_The_tab_closes_2`, its own `Take_…`/`Fire_…` for its own
instances). A `shared` instance has one set of variables (named as in a
one-run module) that every run's actions read and move; every other
instance, implicit ones included, has one per run. Each action changes
its run's `pc` and leaves the other runs' `UNCHANGED`, so `Next` is any
run's next step or interruption. An interruption of run k is enabled
while run k has not ended, and its default targets are run k's instances
and the shared ones. `NeverStuck` says no run is stuck; `TypeOK`,
`InBounds` cover every run; `DoneMeansTerminal` says each run that ends
`done` leaves its instances terminal. The witnesses are run 1's (the
runs are copies, so another run's witness is run 1's with the runs
renamed), plus `Reachable_all_done`: every run ends `done` together,
which shared instances may make impossible (two tabs deleting one
directory: only one can). The header says how many runs and which
instances are shared. `runs: 1`, the default, is the module above, byte
for byte, `shared` or not. A module is linear in the runs: its size is
about N times a one-run module's, and a flow whose runs × (steps +
failure paths + interruptions) × instances passes 200,000 is not
generated (`gen.tla_too_large`, before anything is built), as a module
over 4 MiB is not written. The state space is another matter: runs
with nothing shared multiply it (two runs about square it), so a flow
whose one run is large passes a check's caps at runs 2 (the checkout
example's `PlaceOrder`, 41,616 states at one run, ends `tla.too_large`
in `gen check` at two): keep runs for small flows, or narrow the bounds. Trace comments name the
instance a step drives (`@df step … (instance old)`) and each
interruption. `DoneMeansTerminal` (a flow that
ends `done` leaves each driven machine with terminal states in one) is
defined but not in the `.cfg`: a use case often ends with its aggregate
part way through its lifecycle; add `INVARIANT DoneMeansTerminal` to check
it. There is no `FailedLeavesCompensated`: a failure path's compensation
is prose, and its event may be one no machine can take from where the
flow stopped, so "compensated" has no meaning the model gives. A flow
module inlines the machines rather than `INSTANCE` them: the flow delivers
events to one machine's transitions at a time and must tell a blocked
event apart, which a machine's `Next` cannot express.

**Locks in several runs** (`holds:`, REQ-044; [the
rules](project-format.md#flows)). At `runs: 1` nothing is generated for a
lock (it is never contended): no variable, no header line, no `(holds x)`
in a trace comment, so that module is the one above, byte for byte,
`holds` or not (`TestTLA_OneRunIgnoresLocks`). At runs 2 and 3 each held
instance `x` (shared, named in some step's `holds`) gets one variable,
named through the module's used set (`x_holder`): `0` when free, else the
number of the run that holds it (`TypeOK`: `x_holder \in 0..N`; `Init`:
`x_holder = 0`); every action that does not change it lists it
`UNCHANGED`. In run k:

- a step that names `x` (target, `holds` or `releases`) conjoins
  `x_holder \in {0, k}` into its fire condition: the step fires when the
  lock test and every `Take` hold, and is blocked (its failure paths, else
  `"stuck"`) on the negation of the whole, so a lock and a guard refuse
  alike. A step that just completes (no event or no machine) has the same
  two branches, the lock test alone deciding. The test is exact state,
  outside every binder: it adds no unknown, is not counted in the
  12-unknown cap, and is never collapsed with the guards;
- on success, `holds` sets `x_holder' = k` and `releases` sets
  `x_holder' = 0` (the lock test has just said it is free or k's); a step
  that leaves the run `"done"` releases every lock, as below;
- a compensation (failure path or interruption) to `x` is `IF x_holder \in
  {0, k} THEN (IF Take THEN Fire ELSE UNCHANGED) ELSE UNCHANGED`;
- every action that ends run k `done`, `failed` or `interrupted` also sets
  `x_holder' = IF x_holder = k THEN 0 ELSE x_holder` for every held `x`;
  `"stuck"` keeps them.

Soundness: the lock is modelled exactly (a holder per instance, the rules
`flow simulate --held` follows), so it adds no approximation; the guards'
unknowns are as before, and a "holds" is still trustworthy only in a module
without unknowns. **The compensation skip removes behaviour**: it is
sound only under the assumption that declaring `holds` makes, that every
writer of a held instance respects its lock. The module's header says so,
lists the held instances with the steps that hold and release them, and
says a run lets go only of its own locks; a step's trace comment adds
`(holds x)` and `(releases x)`. The locks fixture
(internal/gen/testdata/tla/locks.yaml) shows the skip deciding: `Skip`
(Take holds the worker, Idle to Busy; Finish needs it Busy; the tab
closing resets Busy to Idle) holds `NeverStuck`, and `SkipUnheld`, the
same flow without `holds`, is stuck at depth 4 (the other run's
interruption resets the worker). A module with locks also checks
`INVARIANT LockHeldByItsRun`, a self-check of the translation: for each
lock and run, the run's pc is at a step after its `holds` and before its
`releases` exactly when it holds the lock (or it is `"stuck"` there).

**spec/'s `RenameProject` and `DeleteProject` with the lock** (measured;
tla:check runs them at runs 2): `TakeLocks` holds `old` to the run's end
and `StartRemoval` holds `dir`. RenameProject's `NeverStuck` holds over
133 states (174 before: the lock prunes the interleavings where both tabs
pass `TakeLocks`), as do `TypeOK`, `LockHeldByItsRun` and
`Reachable_all_done` (in the model two tabs never both rename one
project); its witnesses keep their depths. DeleteProject's checks hold
over 21 states (28 before: the other tab's `TabClosed` no longer moves the
holder's `Removing` to `Incomplete`), and `Reachable_failed` now takes
depth 3 (the refusal is the other tab's lock, not a payload).

**Effects in TLA+.** The record variable of a machine module (`self`)
and of each flow instance holds every field a guard or an effect of its
machines reads or writes (an effect's target is always in it). A
transition with effects updates it in the same action, from the values
before the step: `self' = [self EXCEPT !.attempts = (self.attempts + 1),
!.lastReason = ev.reason]`; a transition without effects leaves it
`UNCHANGED` (in a flow, every alternative of a machine that writes the
record says `rec' = rec`, and a compensation a machine cannot take leaves
it too). Effects follow the soundness rule:

- an effect expression is translated like a guard's operand (the same
  table, values rather than booleans; an `int` set into a `decimal` field
  is scaled). An effect whose expression, or any part of it, cannot be
  translated exactly makes its field take **any value of its domain**:
  `\E n_1 \in D_f : self' = [self EXCEPT !.f = n_1]`, never a fixed
  guess, with `gen.tla_untranslated` (warning) naming the effect; in a
  flow module the transition also gets an error boolean (an effect that
  cannot be checked may err, which stops the event);
- when two machines of one instance take one event and both have effects
  on it, the fields they set take any value of their domains
  (`gen.tla_untranslated`): the alternatives are chosen per machine, and
  one record update per action is what TLC needs; a transition whose
  effect is not exact still gets its error boolean;
- **a machine module models one machine, but its object's other
  machines may set fields too**: every field of the record that another
  machine of the object sets in an effect gets an action of its own,
  `Havoc_<field> == (\E v \in F_X_f : self' = [self EXCEPT !.f = v]) /\
  UNCHANGED status`, so the guards that read it see any value at any step
  (the header says so). `Next` is then `Move \/ Havoc_…`, where `Move` is
  the machine's own transitions; `NoDeadEnd`, `NoTrap` and the fairness
  of `Spec` (`WF_vars(Move)`) are about `Move`, so a state where a sibling
  machine's effect leaves a guard unable to hold is a dead end, as the
  flow module's `NeverStuck` finds it;
- values an effect computes may leave the field's bounded domain (a
  counter past `int_max`, or its `max`). Exploration is bounded by the
  domains: the module defines `InBounds` (each record within its domain)
  and every `.cfg` of it has `CONSTRAINT InBounds`, so TLC does not
  explore past a state outside it (it still checks that state's
  invariants). **Its `.cfg` also checks `INVARIANT InBounds`, and in such
  a module every result that holds, a property or a witness, is
  trustworthy only if `InBounds` holds too** (no reachable state left the
  bounds); when `InBounds` is violated, a run was cut, and what holds
  may hold only because the states past the cut were not explored (a
  dead end one step beyond, a state reached only through it). Every
  check's and witness's comment in such a module says so ("trustworthy
  only if InBounds holds"), and so do its header and `.cfg`s. `TypeOK`
  checks the fields an effect computes by type, not by bounds (`Int` for
  integers and decimals, `Strings` for text and references, `Seq(…)` of
  the element's set for lists), so a state just past the bounds is no
  `TypeOK` violation. `gen.tla_bounds` (warning) names each exact effect
  that can leave its domain (one whose expression is not a literal and
  whose field is a number, a list, or a text or reference with an `enum`:
  a boolean, a plain text and an embedded object cannot);
- a field an effect sets keeps its other constraints as its domain at
  the start (`min`, `max`, `enum`): a value an effect computes past them
  is a state outside `InBounds` (above), not a `TypeOK` violation;
  `validate` refuses a literal effect outside them
  (`machine.effect_type`), and rules and constraints on computed values
  are `validate`'s and `machine simulate`'s;
- **presence of an optional field an effect sets.** A field that is
  not `required` (nor an identity) may be absent, and a read of it is an
  unknown (`gen.tla_optional_field`). When some effect of the object's
  machines sets it, its record also holds `has_<field>` (named through
  the record's field names), a boolean that says the field is **known
  written**: `FALSE` at the start, `TRUE` when the instance's `with:`
  sets it to a value the module writes exactly (a `with:` value it cannot
  write starts the field as any value, so its flag starts `FALSE`), and
  set `TRUE` by every effect on the field, exact or not (the effect ran); several machines' effects (`anyRecord`) and another
  machine's (`Havoc_…`) leave it as it was. On the boolean spine where
  such a read would become the unknown `u`, the translation is `(IF
  self.has_f THEN <exact> ELSE u)`, and `has(self.f)` is `(IF self.has_f
  THEN TRUE ELSE u)`: once an effect has written the field, a guard that
  reads it is exact; before, it is the unknown it was. In a flow module a
  guard whose unknowns all stand only for such reads errs only when one
  of those fields is not known written (its error boolean is `(e /\
  ~(self.has_f /\ …))`), so a step after the write is never blocked by
  an error it cannot have. The module still has the unknown (for the
  start), so its trust is unchanged; the differential module proves the
  written case exact (`\A u`, every value of the unknown). Fields an
  effect never sets, events' fields and rules modules are as before.
- a flow instance's `with:` values fix those fields of its record in
  `Init` (`(old \in D_X) /\ (old.conflicts = 0)`); a value outside the
  field's domain leaves the module with no initial state (TLC explores
  nothing; `validate` reports a value that breaks the field's
  constraints first, `flow.with_value`). A value the module cannot write
  starts as any value of its domain (`gen.tla_untranslated`, which says
  why): a list or an embedded object, a string TLA+ cannot hold, an
  integer past TLC's, or a decimal off `decimal_scale`'s grid (or with
  decimals not modelled).

There are no witnesses per effect: `Reachable_<State>` and
`StepDelivers_<Step>` already show whether an effect's transition fires,
and a guard that reads what an effect wrote is translated as any other.

**A rules module** has `Object` (the record of the fields the rules read),
`VARIABLE self` ranging over it and never changing, and one operator per
rule, `R001(o, …)`, its parameters `o` and the rule's unknowns. Its `.cfg`
checks `TypeOK`; its witnesses are `Satisfiable_R001` (`~R001(self)`:
violated when some object within the bounds satisfies the rule) and, with
two rules or more, `Satisfiable_All` (every rule at once). A witness that
holds is a finding: the rule (or the rules together, with the field
constraints) cannot be satisfied within the bounds. That is the shape of a
module whose rules all share fields (one *group*); rules that share no
field are checked over separate parts of the state space, and fields
compared only with each other and with constants range over fewer values
(*Rules modules: groups, parts and narrowed integers*, below), with the
same verdict for every rule and for the rules together.

**Domains.** `Ints` (in a rules module, the set it narrows from, below) is `IntMin..IntMax` and `Lits`: every numeric
literal of the module's expressions, with a minus folded in (`-5`), with
its neighbours (±1), and every `enum` value of its `integer`, `number` and
`decimal` fields in every unit it can meet (as an integer and at the
scale: `level` in `[7, 9]` adds 7, 9, 70 and 90 at scale 1, so `double(level)
== d` is explorable). Enum values are the fields' domains, so they are
always in, before anything is computed from them (no empty-domain finding
for a field declared before the enum it meets), and never count toward a
cap.
A literal is recorded in the units of what it meets in these forms only: a
direct comparison or arithmetic with a field (a decimal beside an integer
as the integers on either side, an integer beside a decimal at the scale),
through `int(d)` and `double(i)` (in the units inside), and through a
literal factor (`i * 2 == 100` adds 50). Any other form is bounded like the
rest: `n / 2 == 50`, `-n == 100` or `n + 5 == 100` add 50, 100 or 100 as
written, not the value of `n` they need, so such a comparison may never be
true within the bounds. At most 16 expression literals: past that `gen.tla_literals`
(warning), and the module's header and `.cfg`s list the ones left out. A
literal of a part that became an unknown does not count. `Strings` is
`string_values` symbolic strings, allocated fresh from the module's pool
so none equals a model value (`"s1~2"` when an enum or literal is `s1`),
and **every string the module can compare a string with**: its expressions' literals, every `enum` value of the
fields it models and every state value, all through one pool (a value
TLA+ strings cannot hold is escaped, `"caf??~1"`, and kept apart from an
ASCII literal of that text), so a plain string field can equal an enum
field or a status; an enum value never counts toward the 32 string
literals a module takes. **Every field's `enum` is its domain**, in the
field's units: strings and refs as pooled strings, integers as written,
decimals at the scale (an enum value finer than the scale makes every read
of the field an unknown, `gen.tla_rounding`), booleans as `TRUE`/`FALSE`.
A value past TLC's integers (±2^31−1: a literal, a bound or an enum value,
at the scale) refuses the module (`gen.tla_out_of_range`, error). The domains assume a value obeys its object's `required`,
`enum`, `min`, `max` and length constraints (`machine simulate` and `rule
test` do not enforce them on a payload).
A field ranges over
its type within the bounds and its constraints: text, `uuid`, `uri`,
`email` and `ref X` over `Strings` (the `string_values` symbolic strings
and every string literal the module's expressions use), or its `enum`;
`integer` over `Ints` cut by `min` and `max` (`Within(1, 99)`) or its
`enum`; `decimal` and `number` likewise in units of 10^-`decimal_scale`
(the header states the range: `-0.02 to 0.03` at scale 2), the bounds
taken from their decimal text exactly (`min: 0.1` is 1 at scale 1, never
`ceil(1.0000000000000002)`), or not modelled (`Opaque`, one value) when it
is `off` (decimals are explored on that grid only: `0.005` is never tried
at scale 2, a bound like the others); `boolean` over `BOOLEAN`; `date`, `datetime` and `duration` not
modelled; `list T` over the sequences of at most `list_max` items (cut by
`min_length`, `max_length`); an embedded object over the record of its
fields that are read (`D_Ordering_Money == [amount : Ints, currency :
Strings]`), all of them when it is compared whole. An object that embeds
itself (through any chain) has no finite domain: it is not modelled, and
reading into it is not translated. **No set may be empty**: each field's
set (`ASSUME Within(1, 99) /= {}`, list lengths as `ASSUME Max2(0, lo) <=
Min2(ListMax, hi)`; never the record product, which TLC would build) and
`Initial` are asserted, so TLC refuses to run rather than check nothing
and report every invariant as holding, and the
generator says so first (`gen.tla_empty_domain`, warning: a field whose
constraints leave no value within the bounds, a machine with no initial
state).

**Rules modules: groups, parts and narrowed integers** (issue #59, item 1).
A rules module's state space was the product of every field any rule
reads, over the one `Ints` (a field compared only with `7` also ranged over
another rule's `1499..1501`): an object with a few rules over many fields
passed the checker's caps (`tla.too_large`). A rules module therefore
factors and narrows, under one requirement: **every verdict is the one the
product over `Ints` gives** (each `Satisfiable_Rnnn`, and every rule at
once), unknowns included. Machine and flow modules are unchanged (below).

- **What a rule reads** is what its translated text reads: the `o.f`,
  `o.f.g` and comprehension ranges in its operator's body. A field the
  translation reached only inside a part that became an unknown is not
  read (today such a field can stay in the record: checkout's
  `Money.amount`, read only by R-001, which is all `u_1`); it is in no
  record, no group and no class. Literals already work this way (*A
  literal of a part that became an unknown does not count*). Its set's
  `ASSUME` stays, with `gen.tla_empty_domain`, so a module refused today
  for an empty set is refused still. This is rules modules only: a machine
  or flow module's records keep every field the translation reached, as
  today.
- **Atoms.** A rule's text is a propositional skeleton (`/\`, `\/`, `~`,
  `TRUE`, `FALSE`, the unknowns, and boolean `IF`s, whose conditions are
  skeletons too) over **atoms**: its maximal subformulas of any other
  kind (a comparison, an `\in`, `InSeq`, a boolean field read, a whole
  comprehension, `Cardinality(…) = 1`). An atom is the smallest piece
  whose truth depends on fields jointly.
- **Groups** are the connected components of the rules under "reads a
  common top-level field" (a field of the object itself: `o.lines` and
  `o.total` are two, though both hold `Money`). Every rule that reads no
  field (all unknown, or constant) is in one more part, `Part_None`, which
  has one state and no group witness: its rules share nothing, so each
  rule's own witness is all there is to know.
- **Classes** are the connected components of the module's (object,
  field) pairs under "read in one atom": every field an atom reads, of any
  type and at any depth, joins one class (`o.a <= o.b`, `o.a + o.b > 7`,
  `o.a \in {o.b, 3}`, `\A v \in Range(o.xs) : v < o.n`, `Len(o.xs) > o.n`,
  `(IF o.f THEN o.a ELSE 5) > o.b`). Pairs, not paths, because a nested
  object's domain is one set wherever it occurs (`D_Ordering_Money` serves
  `total` and every `lines[i].price`): two paths to one pair share its set,
  so they share its class, which may then span parts. That only coarsens
  it, which the argument below allows.

**The state space is one part per group.** A module with one part keeps
the shape above (`Object`, one `self`, and `Satisfiable_All` with two rules
or more). With two or more, `Object` gives way to one record set per part,
`Part_<R>`, each the record of that part's top-level fields with the sets
they have today (`Part_None == Opaque` for the rules that read nothing),
and the module has `VARIABLES part, self`:

```
\* @df object TLC.Mix: rules R-030, R-031
Part_R030 == [kind : {"caf??~2", "x"}, tag : Strings]
\* @df object TLC.Mix: rules R-032
Part_R032 == [level : {7, 9}, n : Ints_1]
VARIABLES part, self
TypeOK ==
  \/ (part = "Part_R030" /\ self \in Part_R030)
  \/ (part = "Part_R032" /\ self \in Part_R032)
Init == TypeOK
Next == UNCHANGED vars
```

`part` tags each state with its part, by the part's name (`self` has a
different record shape in each part; every use of `self` is behind `part =
…`, so no two shapes are compared). States: the sum over the parts of each
part's size, where today it was the product over the fields.
`Satisfiable_Rnnn` is `~(part = "<its part>" /\ Rnnn(self))` (`\E` over its
unknowns inside). Each group of two rules or more has
`Satisfiable_Group_<R>` (`~(part = … /\ (R1(self) /\ R2(self) …))`, its
comment naming the group's rules). `R`, in a part's and a group witness's
name, is the operator of the group's **smallest rule ID** (IDs compared by
prefix, then by their trailing number as a number: `R-9` before `R-10`),
so the names do not change when rules are reordered or added to another group (a rule
joining the group with a smaller ID renames it). The module has no
`Satisfiable_All`: its header says that every rule at once is satisfiable
exactly when each part's rules are, and **`gen check` derives it**: a row
`Satisfiable_All` (`derived: true`, `of`: the checks it comes from, each
group's witness and each one-rule part's and `Part_None`'s rules'
`Satisfiable_Rnnn`) that is reached when every one of them is (its trace
their initial states joined, its states their sum), holds when one holds
(that part's rules cannot all hold), and otherwise takes the first other
verdict. With a verdict it is counted in the totals as a witness; without
one (a check it comes from erred or was not run) it is counted nowhere,
neither in the totals' errors nor in `tla.unchecked`'s count, since its
checks already are. Its text row says `(derived)`, and it adds no finding
of its own (the checks it comes from have theirs). The checks are otherwise the generator's (`TypeOK` in the
`.cfg`, the witnesses in the `.witness.cfg`); `gen trace` needs nothing
new (a part's line names its object, a group's witness its object with the
rules in its comment).

*Why the verdicts are today's.* Today's `Object` is `∏_{f ∈ F} S_f`, each
`S_f` non-empty (its `ASSUME`). Rule `Ri` reads `F_i` (above) and its
unknowns are its own operator parameters, unique in the module (named
through its one set), so `Ri(o, u_i)` depends on `o` only through `o|F_i`
and on no other rule's unknowns. The parts partition the rules and their
`F_G = ∪_{i∈G} F_i` are disjoint; every field of `F` is in one. Then `∃ o ∈
∏S, u : ∧_i Ri(o, u_i)` ⟺ `∧_G ∃ o_G ∈ ∏_{F_G} S_f, u_G : ∧_{i∈G} Ri(o_G,
u_i)`: the existentials range over disjoint variables, so they distribute
over the conjunction (in `Part_None`, over its rules one by one). Today's
`Satisfiable_All` holds exactly when some group's conjunction is
unsatisfiable, which is the derived row's rule. Likewise `∃ o ∈ ∏_F S, u_i :
Ri` ⟺ `∃ o ∈ ∏_{F_G} S, u_i : Ri` ⟺ `∃ o ∈ ∏_{F_i} S, u_i : Ri` (the other
sets are not empty), so evaluating `Ri` on its part is its projection.
Trust is per module as before: a module with unknowns is optimistic in
every part.

*Why not a part per rule.* A rule's projection `∏_{F_i}` can be much
smaller than its group's part (a chain `R1(a, b)`, `R2(b, c)`, `R3(c, d)`
is one group over `a..d`), but the group's witness needs the group's part
anyway, every check runs over the module's one state space (a witness that
holds explores all of it), and a part per rule would add `Σ_i |∏_{F_i}|`
states without making any check cheaper. A group whose part is past the
checker's set cap is refused by the checker (`tla.too_large`): every check
of the module is a `tla.check_fail` row in `gen check`, never absent. A
fallback (a part per rule for such a group) waits for the pilot's
measurements (below).

**Narrowed integers.** Each class is **narrowed** or **wide**, decided by
a whitelist over its atoms' text. A class is narrowed when every operator
its atoms apply to a value is one of: the comparisons (`=`, `/=`, `<`,
`<=`, `>`, `>=`), `\in {…}`, `InSeq`, whole-list and whole-record equality,
record selection, list literals, `\o`, a comprehension's range (`\A`,
`\E`, `SelectSeq`, `Cardinality(…) = 1`, a map whose body is itself on the
list), a numeric `IF`, and a count (`Len` of `size()`) that is an operand
of a comparison whose other operand is a literal or another count. Any
other operator makes it **wide**: `+`, `-`, `*`, unary minus on anything
but a literal, `TDiv`, `TMod`, `SumSeq`, and scaling (`* Scale`, which an
integer compared or combined with a decimal, and `double(i)`, are written
with; `TDiv(d, Scale)` for `int(d)`). So does a count anywhere else: a
count that flows to where a field's value flows, through an `IF` branch,
`in`, a list literal, `\o` or an equality with a field (`(b ? size(xs + ys)
: 2) == a`, `size(xs + ys) in [a, 3]`, `[size(xs)] == ys`, `Len(o.xs) >
o.n`), since a count of a concatenation or a list literal can pass
`ListMax` (`size(xs + ys)` reaches `2 * ListMax`) and no fixed set of
constants covers it. A wide class's fields keep today's sets, over
`Ints`. Two units in one atom are no scaling: `(a > 3) == (d > 1.5)`
compares `a` with 3 and `d` with 15 and is narrowed, with both constants.
Its **free positions** are the integer and decimal places of its fields
that have no `enum`, in one record of a part: a field once per path to
it, a list's elements `Min2(ListMax, max_length)` times, multiplied along
nested lists (`lines[i].tags[j]`). `k`, its number of free positions, is
TLA+, a sum of integer coefficients times products of list factors (`1 +
ListMax`, `64`, `2 * Min2(ListMax, 1) * ListMax`), and for a class
spanning parts the largest part's (`Max2(…)`). The count is computed per
object, once (a value object reached along many paths is counted once and
its count multiplied), so it is linear in the model even where the paths
are exponential (an object with two fields of one type at every level of
depth 24 has 2^24 places, one number). Its **constants** `C` are every numeral in its atoms' text
(literals, `IF` branches, list and `in` elements, the integers a decimal
literal becomes at the scale, the 1 of `exists_one`, a divisor), the `enum`
values of its fields in their units, and the `min`/`max` of its free fields
in their units, rounded inward as their sets are.

**Narrowing's caps.** `Narrow` costs about `|Ints|² · |C|` once, and `k`
is written out; past any of these a class stays wide (today's set, so
still exact, only larger) and the generator says so with `gen.tla_wide`
(info, located at the object, naming the class's fields and the cap): more
than 32 constants in the class; an `Ints` that may hold more than 256
values (the bounds' integers, each kept literal with its neighbours, and
the numeric enum values in two units); or free positions past 4,096 for
one product of list factors, or more than 16 distinct products. A class
wide for arithmetic or a count says nothing: that is the rule, not a cap.
The class's set is

```
Narrow(S, a, n) == {x \in S : x \in a \/ (IF \E s \in a : s < x
    THEN Cardinality({i \in S : i < x /\ ~(\E s \in a : i <= s /\ s < x)})
    ELSE Cardinality({i \in S : x < i /\ ~(\E s \in a : x < s /\ s <= i)})) < n}
Ints_1 == Narrow(Ints, {7, 9}, 1)
```

(its bound names are the prelude's own), that is, the values of `Ints`
that are constants, and in each gap between consecutive constants the
`k` lowest values of `Ints` there (in the gap below every constant, the
`k` highest: those nearest it). Which `min(k, |gap|)` values of a gap are
kept does not matter for exactness (the map below works onto any of them);
these are chosen so the values sit next to the constants. A free field of
the class ranges over `Ints_1` cut by its bounds and lists over
`Seqs(Ints_1)`, as today over `Ints` (`WithinOf(Ints_1, 0, 3)`,
`AtLeastOf`, `AtMostOf`, beside the prelude's). `Narrow`, those three and
the header line are written only in a module that narrows a class: one
that narrows none keeps today's prelude and header. `Narrow` is evaluated
once (a constant definition, in TLC and the Go checker), and `k` is TLA+,
so a `.cfg` that substitutes other bounds narrows from its own `Ints`
(*Running TLC*). The classes are `Ints_1`, `Ints_2`… in the order of their
first free field in the parts' records, through the module's names. A
field compared only with `7`, at the default bounds, ranges over `{6, 7,
8}`; with `min: 0`, over `{0, 1, 7, 8}`; `n` in the hostile `Mix`, compared
only with an enum of 7 and 9, over `{3, 7, 9, 70}`.

*Why narrowing keeps every outcome.* `Ints_K ⊆ Ints`, so no new value
appears and an outcome reachable over `Ints_K` is reachable today. The
converse: take any record `x` over today's sets. Atoms of different
classes read disjoint fields, so the rule's truth is a function of each
class's atoms' values, and it suffices to find, per narrowed class `K`,
`x'` over the narrowed sets agreeing with `x` on every field outside `K`
and on every atom of `K`. An atom of `K` depends on its integer values
only through their order relations with each other and with `C` (that is
what the whitelist gives: no operator but comparisons sees a value, and
the numerals it compares with are in `C`; a count is a function of those
relations and of the lists' lengths, and meets only literals and counts;
a fixed field, an enum, is a constant of `C` or not an integer; a length
is kept). So keep every fixed field and every free position whose value
is a constant (it is in `Ints` and in `C`, so in `Ints_K`), and map the
free positions in each gap `(c_i, c_{i+1})` of `C`, order-preservingly,
onto the values `Ints_K` keeps there: at most `k` distinct values lie
there, and `x` itself shows that `Ints` has at least that many there, so
`Ints_K` keeps at least as many. Every relation between positions, and
between a position and a constant, is kept. Each position stays within its
own field's bounds, because the bounds are constants, so no gap crosses
one, and in a gap the sets of all the class's free fields are `Ints` ∩ the
gap or empty. So `x'` satisfies exactly the atoms `x` does.

Why each part of that is needed (each a seed of the fuzzer, below):
**multiplicity** `k`: `o.a < o.b /\ o.b < 7` needs two values below 7, and
`50 < a < b < c < 60` beside an unrelated 55 is satisfiable today and needs
three in one gap; **the bounds as constants**: with `a.min: 55`, `b.max:
56`, `a > 50 /\ b < 60 /\ a < b` beside `d == 55` is satisfiable today (55,
56), but gaps cut only at 50 and 60 keep 51 and 54 there, both below `a`'s
`min`; **subset of `Ints`**: constants ±`k` instead would make `a > 7 /\ b
> a` satisfiable at `IntMax 3` (8, 9), which today is not (no verdict may
change); **arithmetic wide**: `a * 3 == b /\ a > 10` beside `c == 33` is
satisfiable today only through `c`'s literal, and `a * a == 2500` beside
`c == 50` likewise, and no closure of a class's own values under its
arithmetic is finite and exact, so an arithmetic class keeps today's set,
verbatim, and its verdicts are today's trivially. Results of arithmetic
are therefore never added to a pool. **counts wide**: `size(xs + ys) == a
&& size(xs) == 2 && size(ys) == 2` beside `c == 5` (lists of strings) is
satisfiable today (`a` = 4, from `c`'s literal ±1), and constants
`0..ListMax` would keep only 3 above them. Fields only under unknowns:
not read (above), so in no class.

What does not change: `Ints` and `Lits` (the module-wide literals, the
16-literal cap and `gen.tla_literals`, which stays accurate: a narrowed set
is a subset of `Ints`, so it lacks the dropped literals too), `Strings`
(not narrowed), the pools of enum values (a field read only under an
unknown still pools its enum's values), enums as domains, the `ASSUME`s
(a narrowed set is empty only where today's is), `gen.tla_out_of_range`,
the translation's text (the differential module is unchanged), and every
machine and flow module. **Machine and flow modules keep the module-wide
pool**: the argument is about one existential over a static product, and
there fields change (effects, `Havoc_…`, `InBounds`, a payload bound per
step, `with:` values), `NoDeadEnd` and `NoTrap` quantify over every value,
and a step reads values earlier steps computed; narrowing them needs a
simulation argument along traces, another slice.

The effect on the generated fixtures (`scripts/tla-expect.txt`, TLC and
the Go checker agreeing; no verdict changed, counts are distinct states):

| Module | Parts | Narrowed | Change |
|---|---|---|---|
| checkout `Ordering_Order_rules` | `Part_None` {R-001}, {R-002} | none | `Money.amount` leaves the record (only R-001's unknown reads it); `TypeOK` 1884 → 15; `Satisfiable_All` is `gen check`'s, derived (28 checks, 17 reached, as before) |
| hostile `TLC_Bag_rules` | one | none (`xs`, `k` meet `SumSeq`, `TDiv`; `d` through `int()`) | none: byte for byte |
| hostile `TLC_IF_rules` | one | `x_DOMAIN`: `Narrow(Ints, {0, 3}, 1)` | `x_DOMAIN` over {0, 1, 3}: `TypeOK` 32 → 24 |
| hostile `TLC_Mix_rules` | {R-030, R-031}, {R-032} | `n`: {3, 7, 9, 70} | `TypeOK` 200 → 18; `Satisfiable_Group_R030` (violated) |
| hostile `TLC_Vals_rules` | six | none (`level`, `d`, `d2` meet `Scale`) | `TypeOK` 82944 → 108; `Satisfiable_Group_R040` (holds: R-041 never does), `Satisfiable_Group_R045` (violated) |
| condo `Condo_CondominiumProject_rules` (the pilot, new) | {R-001, R-002, R-003}, {R-004}, {R-005} | `unitCount`, `reportChargeCents`, `daysBeforeFirstOffering` | 13,045,760 records (past the checker's set cap) → `TypeOK` 10,262, trustworthy |
| spec `Modelling_Field_rules`, `Tooling_ProjectRename_rules`; effects; differential; every machine and flow module | | | none |

**The pilot** (issue #59; reduced copies in `internal/gen/testdata/tla/`,
`condo.yaml` and `condo-relocation.yaml`, statute text cut to citations).
`CondominiumProject` as the pilot first wrote it, five rules over one
record, now checks in 10,262 states (`TestTLA_CondoPilot`, and
`tla:check`). `RelocationClaim`, three rules over one record, stays past
the cap: R-008 multiplies incomes (`householdIncomeDollars * 100 <=
pmsaMedianIncomeDollars * 120`) and R-010 subtracts rent from the fee, so
the money fields' classes are wide, and its one group (`isQualifiedTenant`
and `grossFeeDollars` join the rules) still ranges over 8.2 × 10^10
records (from 1.5 × 10^12 as one product): every check of it is a
`tla.check_fail` in `gen check`. That is the measurement the over-cap
fallback waits for; the pilot's split into child entities remains the way
to check it today.

*Future work.* **Strings per class**: equality is the only thing a string
meets, so the same argument narrows `Strings` per class (its literals, its
enum values and fresh symbolic strings), with one requirement the integers
do not have: a class needs `Min2(k, string_values)` fresh strings, `k` its
free string positions, so that as many pairwise-distinct non-constant
values exist as today's `string_values` give (Vals' 36-string pool is most
of its 108 states): the next slice. **The literal cap per class**: with
narrowing, the 16-literal cap could become per class, a larger `Ints` and so
new witnesses, all real, but a verdict change: deferred.

**CEL to TLA+.** A guard or rule is type-checked by CEL itself, in the
environment `validate` uses, and its checked AST translated node by node by
CEL's types (`internal/gen/tla_expr.go`); no text is pattern-matched.
Everything is fully parenthesised.

| CEL | TLA+ |
|---|---|
| `true`, `false`, `!a`, `a && b`, `a \|\| b`, `c ? a : b` | `TRUE`, `FALSE`, `(~a)`, `(a /\ b)`, `(a \/ b)`, `(IF c THEN a ELSE b)` |
| integer literals, `+`, `-`, `*`, unary `-` | the same (`(-3)`) |
| `a / n`, `a % n` (n a non-zero integer literal, `-2` too) | `TDiv(a, n)`, `TMod(a, n)`: CEL's truncating division, not TLA+'s floor `\div` |
| `==`, `!=`, `<`, `<=`, `>`, `>=` on numbers | `=`, `/=`, `<`, `<=`, `>`, `>=`; an integer beside a double is scaled |
| `==`, `!=` on booleans, strings, enums, lists and objects of those | `=`, `/=` (an object compared whole reads all its fields, which must all be required) |
| string literals | TLA+ strings (`"EUR"`), added to the module's `Strings` |
| `x.f` on an object, a field, `self.f` (a required field) | `x.f`, `o.f` (rules), `self.f` (machines), the state variable for a machine's status field |
| `event.f` (a required field) | `ev.f`, the payload bound by the action |
| `[a, b]`, `l + m` (lists) | `<<a, b>>`, `(l \o m)` |
| `x in [a, b]`, `x in l` | `(x \in {a, b})`, `InSeq(x, l)` |
| `size(l)`, `l.size()` | `Len(l)` |
| `l.all(v, p)`, `l.exists(v, p)` | `(\A v \in Range(l) : p)`, `(\E v \in Range(l) : p)` |
| `l.exists_one(v, p)` | `Cardinality({i \in DOMAIN l : LET v == l[i] IN p}) = 1` |
| `l.map(v, e)`, `l.map(v, p, e)`, `l.filter(v, p)` | `[i \in DOMAIN l \|-> LET v == l[i] IN e]`, the same over `SelectSeq(l, LAMBDA v : p)`, `SelectSeq(l, LAMBDA v : p)` |
| `l.sum()` (integers) | `SumSeq(l)` |
| `has(x.f)` of a required field, through required links only | `TRUE` (`has(a.b.f)` through an optional `b` is an unknown) |
| at the module scale S (*Exact decimals and time ticks in TLA+*): decimal and double literals, comparisons, `-d`, `int(d)`, `double(i)`, `decimal(i)` | integers in units of 10^-S (`1.5` is `150` at S = 2), the same, `(-d)`, `TDiv(d, Scale)`, `(i * Scale)`, `i` |
| decimals with a declared `scale:`: `+`, `-`, `*`, `sum()`, `?:`, `in`, `decimals.round`, `decimals.divide` | exact integer arithmetic in units of 10^-kS (`RoundHalfUp`, `RoundHalfEven`) |
| doubles (and loose decimals): `+`, `-`, `*` of two whole numbers (`double(i)`, `2.0`) | exact: `((i * 2) * Scale)` |
| with `time_ticks`: timestamps, durations, `t ± d`, `t - t`, the UTC getters | integers of ticks (*Time ticks*) |

Anything else is **not translated**: doubles and undeclared decimals with
`decimal_scale: off`; doubles' sums, differences, products and `sum()`s
that are not of whole numbers (CEL's doubles are binary floating point:
`3.0 * x == 0.3` may be false for `x` 0.1), and arithmetic on, or a finer
value beside, a decimal with no declared `scale:` (explored only on the
grid), which is `gen.tla_rounding` (warning); a timestamp or duration
literal finer than `time_ticks`, `gen.tla_coarse_ticks` (warning); a read of, or `has()` on, a
field that is not required, `gen.tla_optional_field` (warning); string
functions and string ordering (`size(s)`, `startsWith`, `matches`, `+` on
strings, `<` on strings), timestamps and durations with `time_ticks: off`, `dyn`, maps, `null`,
list indexing (`l[0]`: an index out of range is an error TLC would stop
on), unsigned subtraction (an error below zero; uint sums and products
cannot overflow within the bounds), division by anything but a non-zero integer literal, string literals
that are not printable ASCII (or over 64 bytes, or past 32 in a module), a
value of a recursive type, the whole object where its fields are separate
variables (machines and flows), and other macros, `gen.tla_untranslated`
(warning). Each such part is lifted to the nearest boolean around it that
is **outside every comprehension and on the boolean spine** (the root,
an operand of `&&`, `||` or `!`, a branch of a boolean `?:`), which
becomes the unknown: under those, a CEL error is absorbed or passed on as
a free boolean is; anywhere else (a condition, a comparison's or `in`'s
operand, a list item) it is not, so the failure goes up to the nearest
spine position: a fresh
boolean `u_1`, `u_2`… bound by the action (`\E u_1 \in BOOLEAN`) or a
parameter of the rule's operator. One boolean inside a comprehension's
body would stand for every element at once (`xs.filter(v,
string(v).startsWith("1"))` would keep all or none), so there the whole
comprehension is the unknown. An expression with more than 12 unknowns,
or one that does not type-check, is one unknown. Integers are unbounded
in TLA+, so CEL's int64 overflow errors are not modelled.

### Exact decimals and time ticks in TLA+

Issue #59, items 4 and 5, on CEL's exact `decimal`
([project-format.md, Exact decimals](project-format.md#exact-decimals)).
The soundness rule (over-approximate, never under; a "holds" is
trustworthy only in a module with no unknowns) needs nothing new.

**Exact decimals in TLA+** (`internal/gen/tla_decimal.go`).

- **One scale per module**: `Scale` is 10^S, S the largest of
  `decimal_scale` and every declared decimal `scale:` of the model (at
  most 6; a larger declared scale is treated as none). Every decimal and
  number field is an integer in units of 10^-S; a field whose declared
  scale is smaller ranges over the multiples it can hold, IntMin..IntMax of
  its own units within its bounds with the literals that are multiples (`{x \in
  (Ints \cup {x * 10 : x \in IntMin..IntMax}) : x % 10 = 0}` for scale 1 at
  S = 2:
  tenths from -0.2 to 0.3 for Ints -2..3, not only 0). With `decimal_scale: off`, declared
  fields are still modelled exactly; undeclared decimals and numbers are
  not (their reads are unknowns, as before).
- **Units of an expression**: a multiple k of S, fixed by its text: a field
  and a literal on the grid are 1, an int 0, a literal with more places the
  least k that holds them (`0.05` at S = 1 is k = 2: `5`), `+`, `-`, `?:`,
  `in` and list elements the largest (the others rescaled by a literal
  factor, `(o.d * Scale)`), `*` the sum, `sum()` its elements', and
  `decimals.round`/`divide` the least k whose places hold n. Comparisons
  rescale to the larger k. All of it is integer arithmetic, exact:
  checkout's R-001 is `((o.total.amount * Scale) = SumSeq([… |->
  (l.price.amount * (l.quantity * Scale))]))`.
- **Declared or loose.** A decimal with a declared `scale:` holds only its
  grid's values (payloads refuse more places), so every exact translation
  of it is the truth for every value. A decimal without one, and a
  `number`, is **loose**: CEL can hold `0.025` where the module explores
  0.1's grid. So arithmetic on a loose field (`u * 2.0 > 0.5`), and a
  comparison of a loose field with anything finer than its grid (`u ==
  0.25` at S = 1), are unknowns (`gen.tla_rounding`), never a trusted
  verdict; a loose field compared with a value on its grid (`u > 0.5`) is
  exact within the bounds, as an integer past `int_max` is a bound. A
  double operand of decimal arithmetic is exact only when it is a whole
  number (`double(i)`, `2.0`).
  Looseness follows the values: a list of loose decimals is loose, and
  so are a comprehension's variable over it, a map's or filter's result
  over it (`ps.map(l, l.p)`), and `in` or `==` with it: `0.25 in us`,
  `us.exists(a, a == 0.25)` and `us == [0.25]` are unknowns.
- **Lists of decimals** have units too: a list literal's items are
  rescaled to the finest of them (`[d, 0.25]` is `<<(o.d * Scale), 25>>`),
  a map's are its body's, a filter's its range's, and a comprehension's
  variable has its range's; `in`, `==`, `+` and `?:` with lists rescale
  the coarser side element by element (`0.25 in ds` is `InSeq(25, (LET rs
  == o.ds IN [i \in DOMAIN rs |-> (rs[i] * Scale)]))`).
- **Rounding**, by two prelude operators over integers (written only in a
  module that uses them; `internal/decimal.RoundDiv` in Go):

  ```
  RoundHalfUp(a, b) == IF 2 * Abs(TMod(a, b)) >= Abs(b) THEN TDiv(a, b) + (IF (a < 0) = (b < 0) THEN 1 ELSE -1) ELSE TDiv(a, b)
  RoundHalfEven(a, b) == IF 2 * Abs(TMod(a, b)) > Abs(b) \/ (2 * Abs(TMod(a, b)) = Abs(b) /\ TMod(TDiv(a, b), 2) /= 0) THEN … ELSE TDiv(a, b)
  ```

  `decimals.round(d, n)` with d at k is `RoundX(D, 10^(kS-n))` when kS >
  n (else d itself), rescaled to its units. `decimals.divide(a, b, n)` is
  `RoundX(A * 10^e, B)` (or `RoundX(A, B * 10^-e)`), e = n + kb·S - ka·S.
  Ties: `half_up` 2.5 → 3, -2.5 → -3; `half_even` 2.5 → 2, 3.5 → 4, -2.5 →
  -2. A divisor that is not a non-zero literal may be zero, where CEL errs:
  the part is `(IF (B /= 0) THEN <exact> ELSE u)` at its nearest spine
  position outside every binder (as a presence flag is; inside a
  comprehension the comprehension is the unknown), and in a flow module the
  guard's error boolean is `B = 0`. An effect that divides by such a value
  is not exact.
- **Limits.** CEL's 38-digit overflow is not modelled (as int64 overflow
  is not). An expression past 9 places (k·S > 9) is not translated. Every
  exact decimal expression's largest value within the bounds (Ints with
  its literals, products of them, a list's sum `ListMax` times) is checked
  once the module's Ints is known, as is every value rescaled to a finer
  unit (a comparison's, an `in`'s, a list's or a `?:`'s operand: `d -
  30000.0 < 0.0000001`) and a duration's seconds under coarser ticks
  (`ttl.getSeconds()`): one past ±2^31−1 refuses the module
  (`gen.tla_out_of_range`, error), never a TLC overflow.
- **Effects.** An effect at k ≤ 1 is exact (rescaled up); k > 1 (`d * 1.5`
  into a field at S) is not translated: CEL errs past a declared scale,
  and the grid cannot hold the value otherwise. A value off a declared
  field's multiples is outside its domain, so `InBounds` catches it. A
  `with:` decimal past the field's places or the grid starts as any value.
- **Domains** are the integers' (`Ints` in units of 10^-S); a literal that
  meets a field on the grid joins `Lits` with its neighbours; a finer one
  (k > 1) is rescaled, not a value of the domain.
- **Narrowing**: one unit per module means fields of different declared
  scales meet unscaled, so their class stays narrowable; arithmetic,
  `SumSeq`, the rounding operators and rescaling for a finer literal make
  a class wide, as before. *Backlog* (not built): narrowing for linear
  arithmetic (the reviewer's preference for RelocationClaim): a class wide
  only for `*` of two fields.
- **What stays `gen.tla_rounding`**: binary doubles (`number` arithmetic
  that is not of whole numbers), loose decimals in arithmetic or beside a
  finer value, `decimal(x)` of a computed double, `double(d)` finer than
  the grid. Decimal arithmetic on declared fields never is.
- **`decimal_scale`** is the grid of `number` fields and undeclared
  decimals, and the least S (default `off`, 0 to 6).
- **The differential module** has the rows: `+ - *` across places and with
  ints, comparisons with finer literals of both signs (`d * 2.0 == 0.05`,
  `>`, `>=`), `0.1 + 0.2 == 0.3`, `d * d`, `int(d * 10)`, `-d * 2`,
  `decimals.round` and `decimals.divide` at ties of both signs in both
  modes, a divisor that may be zero (`decimals.divide(1, d, 0)`, `\E u`),
  `in`, `?:`, a map's `sum()`, and a loose `u` (unknowns); effects `d +
  0.1`, `d * 2`, `-d`, `decimals.round(d * 1.5, 1)` (exact), `d * 1.5` and
  `decimals.divide(d, n, 1)` (any value). The fuzzer draws decimals with
  `scale: 1` (`decs`) in sums, products, finer literals, rounding and
  division, and a seed of them.

**The over-cap fallback** (`internal/gen/tla_fallback.go`). A group whose
records the generator estimates past the checker's set cap (10,000,000:
the product of its fields' set sizes, a narrowed integer counting its
constants and k values per gap) is checked **rule by rule**: each of its
rules is a part of its own (`Part_R008_Alone`), over only the fields that
rule reads, so each `Satisfiable_Rnnn` is still checked exactly; there is
no group witness, and `gen check` reports the group (`Satisfiable_Group_*`,
derived) and `Satisfiable_All` as **unchecked** with `tla.group_unchecked`
(warning), never a pass; the generator says so with
`gen.tla_group_fallback` (warning) and a header line. The pilot's
`RelocationClaim` (8.2 × 10^10 records as one group) now checks its three
rules alone: `TypeOK` holds and each `Satisfiable_R00n` is reached; the
three rules at once are unchecked.

**Time ticks** (`gen set tla time_ticks day|hour|minute|second`, default
`off`: timestamps and durations untranslated, as before;
`internal/gen/tla_time.go`). CEL is unchanged (nanosecond timestamps,
UTC getters, payloads RFC 3339, `2006-01-02`, `1h30m`; OpenAPI and JSON
Schema keep `format: date`, `date-time`, `duration`). With a unit:

- **Values.** A timestamp is an integer of ticks since the epoch
  2000-01-01T00:00:00Z (UTC; fixed, so a second's ticks reach 1932 to 2068
  within TLC's integers; a literal past that refuses the module,
  `gen.tla_out_of_range`), a duration an integer of ticks. A `date`
  field's values are whole days (a UTC midnight: payloads refuse a time of
  day), `{x \in Ints : x % TicksPerDay = 0}` when a tick is finer than a
  day. Time zones and DST do not arise: CEL timestamps are instants, and a
  getter with a zone is not translated.
- **The grid is a bound.** Values finer than a tick are not explored. A
  literal that is not a whole number of ticks is an unknown,
  `gen.tla_coarse_ticks` (warning: choose a finer unit).
- **Exact**: comparisons of two timestamps or two durations (a `date`
  beside a `datetime` too), `t + d`, `d + t`, `t - d`, `t - t`, `d ± d`,
  `timestamp("…")` and `duration("…")` of string literals; the UTC getters
  of a timestamp, **0 based where CEL's are**: `getFullYear()`,
  `getMonth()` (0 is January), `getDate()` (1 based), `getDayOfMonth()` (0
  based), `getDayOfWeek()` (0 is Sunday), `getHours()`, `getMinutes()`,
  `getSeconds()` (0 on the grid when the unit is coarser: exact for every
  explored value), through prelude operators from civil days (H. Hinnant's
  `civil_from_days`, `\div` and `%` floored, written only when used); a
  duration's `getHours()`, `getMinutes()`, `getSeconds()` (CEL's: the
  whole units, truncated), the ticks multiplied by the unit's seconds.
- **CEL's errors**: a literal that does not parse (`duration('2d')`: CEL
  has no `d` unit) or a timestamp past year 9999 errs in CEL, so it is an
  unknown at the nearest spine position (an error boolean in a flow);
  `t - t` past CEL's duration range and years past 9999 cannot arise
  within TLC's integers.
- **Not translated**: getters with a zone, `getMilliseconds()`,
  `getDayOfYear()`, `int(t)`, `string(t)`, `timestamp(…)` and
  `duration(…)` of anything but a string literal.
- **Domains**: timestamp and duration fields over `Ints` (in ticks),
  each literal with its neighbours (a midnight literal also a day either
  side); in a rules module they join the integer classes (REQ-045):
  compared only with each other and with literals, a class is narrowed
  (a `date` only when a tick is a day: a narrowed gap might keep no
  midnight otherwise); `t + d` and the getters are arithmetic, so their
  class is wide. `InBounds`, `gen.tla_bounds`, presence and `with:` values
  (RFC 3339, `2006-01-02`, `1h30m`, on the grid) work as for integers.
- **Proven** by `TestTLA_TimeTicksDifferential`: each form above, CEL's
  results as ASSUMEs, under `hour`, `second` and `day`, checked by the Go
  checker (a leap day, the turn of a year and of a century, dates before
  the epoch and before 1970).

**What changed in the fixtures** (`scripts/tla-expect.txt`; TLC and the Go
checker agreeing):

- **checkout** (`Money.amount` has `scale: 2`): R-001 is exact, so
  `Money.amount` is back in the rules module's record, R-001 joins R-002's
  group, `Part_None` is gone and the module has no unknowns: `TypeOK`
  holds over 15,996 states (from 15), `Satisfiable_R001`, `_R002` and the
  module's own `Satisfiable_All` are reached at depth 1, trustworthy (`gen
  check`: 28 checks, 17 reached, as before). The machine and flow modules
  are unchanged. With `decimal_scale` off, every checkout guard and rule
  translates now (no `gen.tla_untranslated`).
- **hostile**: R-045 and R-046 read `decimal(level) == d` (equality across
  types no longer type-checks), verdicts and counts unchanged; its
  decimals are undeclared, so the rest is as before (loose).
- **differential**: the new rows above.
- **plain pins**: checkout's plain rules module re-pinned (the
  translation changed); Oracle 2 still compares verdicts.
- **condo, effects, spec/**: unchanged (integers; no decimals; `number`
  fields only). **condo-relocation**: the over-cap fallback (above).

**Rejected, for the record**: per-field places (each field at its own
units) would make every comparison between fields of different scales a
rescaling, hence wide for narrowing; one module scale keeps them
narrowable at the cost of a finer grid for the coarser fields, which their
multiples restore.

**Checking the TLA+: `gen check`.** `domainforge gen check` (CLI only,
below) runs the built-in checker (`internal/tlacheck`) on every check of
every module the tla target generates, with no Java, and is the way to
check a project; TLC still works on the same files (*Running TLC*).

- **What it checks.** What the model generates now, in memory (as `gen
  trace` does): the target must be enabled (`tla.disabled`, exit 2, hint
  `gen enable tla`), and the model must have no errors (`gen.blocked`, exit
  1: what it generates then is not the model's). When `gen/tla` on disk is
  not what the model generates (a file differs or is missing, or a `.tla`
  or `.cfg` there is one the target would not write, named), the result
  says so (`stale: true` and a `tla.stale` warning, hint `gen tla`) and the
  model's modules are what is checked, never the files. It never pulls a database and reads only
  through `Files`.
- **How.** The checks are the generator's (each module's `.cfg` and
  `.witness.cfg`, in their order). A `.cfg`'s invariants run together;
  when the run stops on one, that one has its verdict and the rest run
  again without it. The first state violating any of them is the first
  violating the one named (an earlier one would have stopped the run), so
  each verdict, count, depth and trace is what a run of it alone gives
  (`TestGenCheck_GroupedRunsEqualRunsAlone`); a run that fails runs each of
  the rest alone. A property runs alone.
- **The verdict.** A check in the `.cfg` should hold: violated, it is a
  finding (`tla.violated`, an error naming the check, its depth and its
  actions, located at the `.cfg`, with the element's URI; for
  `AlwaysTerminates` it adds that a cycle may be intended, hint `gen set
  tla liveness false`). A witness (the
  `.witness.cfg`) should be violated: reached is expected and never fails;
  a witness that holds is a `tla.unreached` warning (its state, step, end
  or rule is never reached within the bounds). A check the checker could
  not finish (a cap, an evaluation error) is `tla.check_fail`; the checks
  the time budget left are one `tla.unchecked` naming `--timeout`'s value
  (verdict `unchecked` each); and a module the generator refused
  (`gen.tla_state_collision`, `gen.tla_out_of_range`, `gen.tla_too_large`)
  is `tla.unchecked` naming it and why, `--module` naming it included: all
  errors, since a gate never passes on what it did not check. A canceled
  command is `run.cancelled` (exit 4), as any other: no result for what it
  did not finish (`tla.canceled` is the checker's own code, seen from
  `tools/tlacheck`). A model with no machine, flow or
  rule checks nothing (`tla.nothing`, info) and passes.
- **Gate or report.** It is a gate (docs/contract.md, Checks): exit 1 and
  data null when any finding is an error, the findings first; text output
  prints the result too. `--report` returns the result as data at exit 0
  whatever it found (`passed` says it), as `rule report` is to `rule test`:
  the way to read the traces as JSON.
- **The result.** `passed`, `stale`, `totals` (checks, holds, violated,
  reached and unreached witnesses, errors, and the group verdicts left
  `unchecked` by the over-cap fallback: the text summary ends "…, 2
  unchecked." then, never a bare pass), `limits`, and per module its
  file, element (`source`, `uri`), `trust`, `unknowns`, `inexact`,
  `bounded` and header `notes`, then per check: `name`, `kind`, `config`,
  `expect` (`holds` or `violated`), `verdict` (`holds`, `violated`, `error`
  or `unchecked`), `passed`, `trust`, its element, `states`, `depth`,
  `generated`, the checker's `problem` and `message` for an error, `derived`
  and `of` for a row no `.cfg` names (a rules module's `Satisfiable_All`
  over several parts, *Rules modules*), and the
  `trace`: steps naming the action (empty for the initial state) and its
  line in the module, with the variables the step changed (every one in
  the initial state), each with its `index` in the whole trace; a
  property's trace is a lasso (`loop`, the step its cycle returns to;
  `stutter`, the last state stutters forever). A trace is capped (core's
  `MaxTraceSteps`, `MaxTraceValue`): over 200 states only the first and
  last 100 are kept, a value over 1 KiB is cut on a rune boundary and ends
  in `...`, and `truncated` says so (the CLI's text and the playground show
  the gap).
- **Trust** (the rule of *The rule the translation keeps*, as data): a
  module is `trustworthy` when it has no unknowns and no inexact effects
  and, if its effects may leave the bounds (`bounded`), its `InBounds`
  holds; otherwise `optimistic`, and so is every check of it: what holds
  may not hold for the model, a witness reached may not be reachable
  there, and a violation's behaviour may not be the model's. A check with
  no verdict (`error`, `unchecked`) is `unknown`. `InBounds`
  itself is trustworthy when the module has no unknowns and no inexact
  effects. A violated `InBounds` is a finding like any should-hold check
  (the effects leave the bounds), and makes the module's other results
  optimistic.
- **Options and caps.** `--module NAME` (repeatable or comma-separated;
  an unknown one is `tla.no_module`, exit 3, listing them), `--max-states`
  (per check, default 5,000,000), `--max-memory-mb` (per check, the stored
  states as counted, default 2048), `--timeout` (the whole run, seconds,
  default 300) and `--workers` (default every CPU; results do not depend on
  it). Each is capped by the platform (`core.Deps.CheckCaps`: natively
  50M states, 8 GiB, an hour; in the playground one worker, 128 MiB, a
  million states, a minute, and also a million elements in one set or
  function and evaluation nested 20,000 deep, which are the platform's only); a value given over a cap is clamped, with a
  `tla.clamped` info. A canceled command stops the checker (`tla.canceled`).

**Running TLC.** Each `.cfg` sets the bounds by substitution (`IntMin <-
Default_IntMin`: TLC's configuration files cannot write a negative
number), so a check with other bounds is a copy of the `.cfg` with
`IntMax = 5`, or `gen set tla int_max 5`. With `tla2tools.jar`
(the TLA+ release; Java 11 or later):

```
cd gen/tla
java -cp tla2tools.jar tlc2.TLC -metadir /tmp/tlc -config Ordering_Order_lifecycle.cfg Ordering_Order_lifecycle.tla
java -cp tla2tools.jar tlc2.TLC -metadir /tmp/tlc -continue -config Ordering_Order_lifecycle.witness.cfg Ordering_Order_lifecycle.tla
```

`-metadir` keeps TLC's state files out of `gen/` (they would read as files
the generators did not write). `-continue` goes on past a violation, but
TLC reports one violated invariant per state, so one can hide another:
check a witness alone (a `.cfg` with only its `INVARIANT`) to know it.
`CHECK_DEADLOCK FALSE` is in every `.cfg`: a terminal state has no action,
and `NoDeadEnd` and `NoTrap` are the checks that mean something.

**`task tla:check` and the checker seam.** `scripts/tla-check.sh` runs
every check of every `.cfg` alone and compares the results with
`scripts/tla-expect.txt`, one line a check: the verdict (`holds` or
`violated`; `finishes` for a `.cfg` with no check), TLC's distinct-state
count (`states=N`) and, for a violated invariant, its trace's length
(`depth=D`). The verdict and the numbers must all match, so a checker that
reaches the right verdict over the wrong state space fails. What each
number means (the file's header says it too):

- For a check that holds, a `.cfg` with no check and a violated
  `PROPERTY`, `states` is the number of reachable states (TLC checks
  liveness over the whole state space). It does not depend on the order of
  exploration or the workers. A state that fails a `CONSTRAINT` is not
  counted: TLC generates it and checks the invariant on it, then drops it
  (checked on a one-variable module: `x' = x + 1` under `CONSTRAINT x < 3`
  generates 4 states and finds 3 distinct).
- For a violated invariant, `states` is how many distinct states TLC had
  found when its breadth-first search stopped, on one worker. It depends on
  the order TLC generates successors in, and with several workers it
  changes from run to run. Measured on the 24 violated runs of
  `docs/specs/`: two one-worker runs were identical, while two `-workers
  auto` runs differed in 23 counts and 4 trace lengths, and 5 of their
  traces were longer than the shortest. So every run the file lists as violated
  runs on one worker, and the hand-written specs' holding runs on every
  core. `states=-` is an initial state violating it: TLC prints no count.
- `depth` is the length in states of the shortest counterexample (TLC's,
  on one worker; 1 for an initial state). It depends on no order. A
  property's trace is a lasso and has no depth in the file. TLC's "depth of
  the complete state graph search" is not recorded: it moved between
  `-workers auto` runs.

`TLA_CHECKER` picks the checker (issue #50): `tlc`, the default and the
oracle; `go`, the Go checker alone, needing no Java (`task tla:check:go`);
or `both`, where each run goes through TLC and the Go checker, any
disagreement fails, and TLC's result is compared with the file (`task
tla:check:both`). **What the Go checker must match** (issue #50, exit
criterion 1): every verdict, every whole state space's count (a check that
holds, a `.cfg` with no check, a violated `PROPERTY`) and every violated
invariant's `depth`. A violated invariant's `states=` is how far TLC's BFS
had got when it stopped, which depends on TLC's successor order: it is
recorded in the file and compared for TLC, never for the Go checker (the
script masks it, and `both` reports how many differ). `TLA_SCOPE` picks
the modules: `all` (the default), `G` (the generated ones: checkout,
hostile, condo, effects, differential, spec) or `H` (`docs/specs` alone). CI
runs `both` on G and H. The Go checker runs every run on every core
(`TLA_GO_WORKERS`, default `auto`): its results do not depend on it, a
violated invariant's count included, while TLC's violated runs stay on one
worker. `TLA_ACTUAL=FILE` writes what the runs found to `FILE`, in the
file's format, to update the numbers after a change made on purpose (with
`go`, its own violated invariants' counts).

**Jobs and scopes.** The runs on one worker (every run listed violated, and
every run of the generated modules) go `TLA_JOBS` at a time: the default is
half the cores, capped so that that many JVMs of `TLA_XMX` heap (default
`1g`, plus about 512 MiB each off the heap) fit in the memory available.
Each pooled TLC run gets `-Xmx$TLA_XMX` and still one worker, so its counts
are the serial run's; a pooled Go checker run keeps `TLA_GO_WORKERS`
(every core by default: giving each cores/`TLA_JOBS` workers was slower,
the long runs ending on two workers while the pool sat idle). The hand-written specs' runs that
explore a whole state space on every core run after the pool, one at a
time and with no `-Xmx`, as before. Every run leaves its result in a file
of its own; they are collected in the job list's order and compared with
the file after sorting, so the outcome and what is printed do not depend
on `TLA_JOBS` (`TLA_JOBS=1` is the old serial run; `task scripts:test`
checks it with a stand-in checker answering out of order). Each run gets
a copy of its module's directory (the `.tla` files and its one-check
`.cfg`), since runs of one module now run at once and TLC writes its trace
module (`*_TTrace_<seconds>.tla`) next to the module. TLC's own switches
for that do not do: `-noGenerateSpecTE` changes the count TLC reports at a
violation, and with `-teSpecOutDir` TLC 1.8.0 fails writing the trace. Measured on 32 cores (16 jobs): G under TLC 233 s serial, 24 s
pooled; H under TLC 337 s, 272 s (its all-core holds runs are most of it);
the Go checker 5 s and 2 s on G, 167 s and 164 s on H.

`TLA_SCOPE=auto` is `G`, plus `H` when the change against `TLA_BASE`
(default `origin/main`; the merge base with `HEAD`, diffed against the
working tree, untracked files included) touches a file H depends on: the
specs (`docs/specs/`), the files they model (`web/worker.js`,
`web/opfs.js`, `web/session.js`, `web/app.js`, `web/projects.js`, and the
TUI's session switch: `internal/tui/model.go`, `data.go`, `input.go`,
`projects.go`), the Go checker (`internal/tlacheck/`, `tools/tlacheck/`)
and the script with its expect file and self-test. A base it cannot read
means all. `scripts/tla-check.sh --resolve-scope` prints what auto resolves
to; `scripts/gate.sh full` runs H (gate `tla-h`) only then. The list is
`H_PATHS` in the script: a spec that starts citing another file adds it
there. CI keeps `all`.

The Go checker is `go build ./tools/tlacheck` (a front end to
`internal/tlacheck`, below), or the command in `TLA_GO_CHECKER`, which
takes the same arguments (to try another checker through an adapter). The
script runs it in the module's directory, once per check:

```
tlacheck -config FILE.cfg -workers N FILE.tla
```

- **Input.** `FILE.cfg` names at most one `INVARIANT` or `PROPERTY` (the
  script splits each `.cfg`). `-workers` is `1`, `N` or `auto` (every
  CPU); the results must not depend on it. The Go checker also takes
  `-timeout` (default 30m), `-max-states`, `-max-memory`, `-trace` (the
  counterexample in the JSON), `-cpuprofile` and `-memprofile` (pprof); a
  module it `EXTENDS` is read from the same directory.
- **Output.** One line of JSON on stdout, with these keys:

  ```
  {"result":"holds","check":"TypeOK","distinct_states":864,"depth":null,"generated":2268,"workers":1,"memory_bytes":1066232,"collision_probability":0}
  {"result":"violated","check":"Reachable_Paid","distinct_states":433,"depth":3,...}
  {"result":"error","problem":"tla.unsupported","message":"..."}
  ```

  - `result` is `holds` (the whole state space was explored and the check
    holds there, or a `.cfg` with no check had its `ASSUME`s hold), `violated`
    or `error`.
  - `check` is the name of the check violated, or the one checked (`""` for
    none).
  - `distinct_states` and `depth` are the numbers above. `distinct_states`
    is `null` when an initial state is the violation. `depth` is the
    shortest trace's length for a violated invariant (`null` otherwise), so
    a parallel search must still find a shortest trace.
  - `error` covers anything that checked nothing trustworthy: a parse error,
    a false `ASSUME`, a construct outside the subset (refused by name, never
    checked approximately), and a cap on states, memory or time.
    `problem` is a problem code.
  - The Go checker adds `generated` (successors computed), `workers`,
    `memory_bytes` (the most the stored states took, as counted for
    `-max-memory`) and `collision_probability`, always 0 (*Fingerprints*,
    below). No key's name ends in another's: the script reads them with
    `sed`.
  - Anything else may go to stderr (the Go checker prints a violation's
    trace there, TLC-style).
- **Exit code.** 0 for `holds`, 1 for `violated`, 2 or more for `error`. The
  script fails on a result that does not match its exit code.

Both third-party Go checkers also follow TLC's successor order: tlago
matched every count it was measured on, and tla-go missed 5
([tla-native-feasibility.md](tla-native-feasibility.md#phase-0-third-party-checkers)).
`internal/tlacheck` does not copy it (11 of G's 186 violated invariants
and 21 of H's 24 stop at another count), which the criterion allows.

**The Go checker (`internal/tlacheck`).** Plain Go (`CGO_ENABLED=0`,
builds for `js`, no package-level state), written for the TLA+ the tla
target emits (scope G) and the hand-written `docs/specs` (H), and checked
against TLC on all of it (`TestTLA_GoCheckerAgreesWithTLC` in
`internal/gen` runs every check of every generated module against
`scripts/tla-expect.txt` in `go test`, with no Java;
`TestCheck_SmallHandWrittenSpecsAgreeWithTLC` the small runs of H, the
large ones are `tla-check.sh`'s; `TestTLA_GeneratedModulesStayInTheGoCheckersSubset`
loads every generated one). `Load` parses and resolves a module and the user modules it
`EXTENDS` through a `Reader` (no filesystem of its own), `ParseConfig`
reads a `.cfg`, `Check` runs the search and returns the verdict, the
counts and a trace whose steps are named by action, with the line of the
action's definition.

- **The subset.** Modules: `EXTENDS` of Naturals, Integers, Sequences,
  FiniteSets, TLC (none of TLC's operators may be used) and user modules.
  `CONSTANT(S)`, `VARIABLE(S)`, `ASSUME`, definitions with parameters,
  function definitions `f[x \in S] == e`, `RECURSIVE` (with arguments),
  `LET`, `IF`, `CASE`/`OTHER`, `\A`/`\E` over bounds, `LAMBDA` as
  `SelectSeq`'s test, sets (`{}`, filters, maps, `\cup`, `\cap`, `\`,
  `\subseteq`, `UNION`, `..`, `Int`, `Nat`, `BOOLEAN`, `STRING`, `Seq(S)`,
  `[S -> T]`, `[a : S]`), functions, records, tuples, `EXCEPT` with `@`,
  `DOMAIN`, primes of variables, `UNCHANGED` of variables and tuples of
  them, `ENABLED`, aligned `/\` and `\/` lists. `.cfg`: `CONSTANT(S)` with
  `=` (integers, strings, booleans, model values, sets of them) and `<-`,
  `SPECIFICATION` or `INIT` and `NEXT`, `INVARIANT(S)`, `PROPERTY(IES)`,
  `CONSTRAINT(S)`, `CHECK_DEADLOCK` (on by default, as in TLC). The
  specification is `Init /\ [][Next]_vars /\ WF_vars(A) /\ ...` with
  `vars` every variable; a property is `<>P`, `P` a state predicate.
- **Refused by name** (`tla.unsupported`), never checked approximately:
  `CHOOSE`, `SUBSET`, `INSTANCE`, `LOCAL`, theorems and proofs, `\X`,
  unbounded quantifiers, tuples of bound names, user-defined infix
  operators, operators as parameters, real numbers, `SF_`, `~>`, `\AA`,
  `\EE`, any other temporal formula, a subscript that is not every
  variable, `SYMMETRY`, `VIEW`, `ALIAS`, `ACTION_CONSTRAINT`,
  `POSTCONDITION`, and a definition used before it is defined (as SANY).
  One rule is stricter than SANY's: at the top level a token in column 1
  ends a definition (so a definition never runs into the next), and an
  expression continued in column 1 is a parse error, never another
  parse.
- **Semantics, as TLC's.** Integers are 32 bits (past them is
  `tla.overflow`); `\div` floors and `%` is in `0..b-1`; records and
  sequences are functions, so equal values have one form and one 64-bit
  fingerprint; `=` and `\in` between values of different kinds are an
  error, as in TLC (a model value equals only itself); `EXCEPT` outside
  the domain changes nothing. Lazy sets (`Int`,
  `Seq(S)`, `[S -> T]`, `[a : S]`, constant-level filters, `UNION`) test
  membership without enumerating. Actions: conjuncts left to right, the
  first `x' = e` of an unassigned `x'` assigns and later ones compare,
  `x' \in S` branches, a successor must give every variable a value.
  `CONSTRAINT`: a state it fails is generated and checked against the
  invariants, then dropped (neither counted nor explored). `ENABLED`, and
  the enabledness fairness asks about, count every successor, those the
  constraint drops included.
- **The search** (`store.go`, `bfs.go`). Breadth first and level
  synchronous: a level's states are expanded in rounds; workers
  (`Options.Workers`, each with its own machine, constants, decoder and
  encoder: they share nothing mutable) take chunks of 16 consecutive
  states, generate their successors, drop those already stored (the store
  is read-only while they run), check the rest's invariants, and write
  candidates in the order they were generated; the round's chunks are then
  merged in chunk order, one at a time, which assigns ids exactly as a
  one-worker FIFO search does. So ids, parents, counts (a violated
  invariant's included), the violation found, its trace and `Generated`
  are the same at any number of workers (`TestCheck_ParallelIsDeterministic`,
  and every G check on three workers in `TestTLA_GoCheckerAgreesWithTLC`),
  and a violated invariant's trace is a shortest one. An event (a
  violation, an evaluation error, a deadlock) belongs to a state: the
  earliest state's wins, as on one worker.
- **The memory cap, near it.** A round is a constant 256 chunks of 16
  states (never a function of the workers), and its new successors (each
  64 bytes as counted, plus its encoding) may take what the cap leaves
  beside the states stored when the round starts. The effective cap on
  the stored states is therefore below `--max-memory` (`-max-memory`,
  `--max-memory-mb`) by up to one round's new successors: a level whose
  4096 states have many new successors each stops earlier than its
  store alone would. Workers count into the round's budget as they keep
  candidates; past it the round stops and, on several workers, runs again
  on one against the same budget, so the candidate that crosses it, and
  the error, are the same at any number of workers (the cap cases of
  `TestCheck_ParallelIsDeterministic`; `TestGenCheck_MemoryCapDoesNotDependOnWorkers`).
  Candidate memory is counted by length, never by the buffers' capacity.
- **Storage.** A state is one canonical byte encoding of its values
  (strings and model values by their index in the run's table of every
  string the modules and the `.cfg` spell, records' names before their
  values, sets normalised), kept in a chunked arena (1 MiB chunks: no
  doubling copy) with its parent and action; a level boundary list gives
  depths. Values are decoded only to expand a state, evaluate liveness or
  print a trace, so memory is bytes per state, not a tree of Go values (on
  `OpfsProjects.cfg`, 2.77M states: 1.37 GB counted, 2.7 GB resident).
  A successor reuses the bytes of the variables it leaves as they were,
  record literals share one sorted shape, string literals are boxed once.
- **Fingerprints.** The seen-set is an open-addressing table from a
  64-bit hash of a state's encoding to its id, and every match is
  confirmed by comparing the encodings, so no collision can merge two
  distinct states: the probability TLC prints after a run (on
  `SessionSwitch.cfg TypeOK`, 3.6M states and 9.2M generated, TLC 1.8.0
  says "calculated (optimistic): 1.1E-6, based on the actual
  fingerprints: 2.8E-6": the chance that two distinct states shared a
  fingerprint, so one was never explored) is 0 here, and `tlacheck`
  prints `collision_probability: 0`. Liveness's fairness bookkeeping
  compares encodings too, and its arrays and fairness cache count against
  the memory cap with the store. The price is the arena: TLC keeps 8 bytes a
  state and its queue on disk, the Go checker keeps every state's
  encoding (about 450 bytes a state on `docs/specs`).
- **Liveness, with no tableau.** `<>P` under `WF_vars(A)`: violated when
  a strongly connected component of the `~P` states reachable from an
  initial state through `~P` states (Tarjan; a lone state counts by
  stuttering) has a fair cycle: one of its states has no `A` step that
  changes the variables (counting successors the constraint drops), or
  one of its edges is such a step. Only TLC's graph is searched: states
  and edges in the model.
- **Caps** (`Limits`, each `tla.too_large` unless said): a module's size
  (16 MiB), tokens (4M), a string (64 KiB), nesting (256), modules (64),
  definitions (65536); a `.cfg`'s size (1 MiB); distinct states (50M),
  the states' memory as counted (8 GiB: the arena, the table, the per-state
  arrays, liveness's edges and the round's candidates), one set's or function's size
  (10M elements, computed before it is built), nested operator calls
  (5000), nested evaluation of any kind (100,000: the stack's bound, calls
  times nesting), and the run's time (`tla.timeout`; `-timeout`). A run
  stops on its `Options.Context` (`tla.canceled`), and `Options.Yield`, when
  set, is called about every 50 ms of a run (the playground's sleeps a
  millisecond, so the worker's event loop runs: a cancel, a lock callback
  or a broadcast is handled during a long check). Other codes:
  `tla.parse`, `tla.config`, `tla.module_not_found`, `tla.assume_false`,
  `tla.eval` (an error TLC would stop on), `tla.deadlock`,
  `tla.no_initial_state` (a check would hold vacuously).

**Reading a counterexample.** TLC names each step of a trace by its action
and where it is written (`<Placed_PaymentReceived_Paid line 57, col 3 to
line 59, col 40 of module Ordering_Order_lifecycle>`); every action and
operator has a `\* @df <element>` comment above it, and `gen trace` maps
the line back to the model:

```
$ domainforge gen trace gen/tla/Ordering_Order_lifecycle.tla:57
gen/tla/Ordering_Order_lifecycle.tla:57  (status = "placed") /\
  transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid  contexts/ordering/objects/order.yaml:52
    machine Ordering.Order#lifecycle  contexts/ordering/objects/order.yaml:29
      object Ordering.Order  contexts/ordering/objects/order.yaml:1
        context Ordering  contexts/ordering/context.yaml:1
          project Checkout  domainforge.yaml:2
```

and `gen locate <element>` lists the TLA+ lines of an element (once `tla`
is enabled).

**Cost while off.** `Generate` runs only what is asked: `gen targets`
reports a target that is off unless enabled, and is not, without
generating it (no files, state `never`) unless the manifest lists files
of it: then it is generated and reported as it is (disabled, its files,
and `stale` when they are not what the model generates), `gen trace
FILE` generates only the target that writes `FILE`, and `gen locate`
leaves such a target out.

**The checkout example** leaves `tla` off, so its committed `gen/` and
`domainforge.yaml` are what every other test reads; its TLA+ with `gen
enable tla` and `gen set tla decimal_scale 2` is the reference output,
`internal/gen/testdata/tla/checkout/`, a golden (`go test ./internal/gen
-update` rewrites it). `task tla:check` (`scripts/tla-check.sh`, CI job
`tla`) downloads the pinned `tla2tools.jar` (TLA+ v1.8.0, by SHA-256, into
`data/tla/`) and runs TLC on:

- the example, generated that way (checked to be the golden byte for
  byte);
- a hostile fixture (`internal/gen/testdata/tla/hostile.yaml`: names TLA+
  reserves, values its strings cannot hold, every way a flow ends, each
  translated construct);
- the pilot's wide aggregate (`internal/gen/testdata/tla/condo.yaml`, issue
  #59: a rules module in parts with narrowed integers);
- the effects fixture (`internal/gen/testdata/tla/effects.yaml`: an effect
  that may leave the bounds, one that is not TLA+, a `with:` start and a
  later guard reading what earlier effects wrote, two machines with
  effects on one event);
- `spec/` (DomainForge modelled in DomainForge), generated with `gen tla`
  in a copy, with `gen set tla runs 2` there, so its flows are checked
  as two tabs (its shared instances: one project directory two tabs
  act on): `tla` stays off in spec/ as in the example and its settings
  are the copy's (`gen:` is no part of the export an apply round trip
  compares), and spec/ commits no generated output;
- the hand-written specifications of DomainForge's own protocols,
  `docs/specs/*.tla` ([docs/specs/README.md](specs/README.md));
- the **differential module** (`internal/gen/testdata/tla/differential/`,
  written by `TestTLA_DifferentialGolden`, so Go tests need no Java): each
  translated construct and the reviewed repros, evaluated by real CEL on
  a fixed sample of values, as `ASSUME R(v) = <CEL's result>`, or, with
  unknowns, `ASSUME \E u : R(v, u) = <CEL's result>` (an unknown may only
  over-approximate); each effect that translates exactly, as `ASSUME
  E(v, ev, st) = <CEL's value>`.

**The rules-domain fuzzer** (`internal/gen/tla_rules_fuzz_test.go`; Go
only, no Java) checks *Rules modules: groups, parts and narrowed integers*
on random models, since a domain that loses a value turns a satisfiable
rule into a false "unsatisfiable" that no golden would show.

- **A case** is an object of 1 to 4 fields (integer with or without `min`
  and `max`, integer `enum`, decimal at scale 1, boolean, string with or
  without `enum`, lists of integers, of strings and of an `Item` value
  object with an integer `v` (with or without bounds), some with
  `max_length: 1`, one `Item`, one optional integer), sometimes a `.cfg`
  that substitutes a larger `IntMax`, and 1 to 3
  rules from a grammar of depth at most 3 (comparisons, arithmetic, `/` and
  `%` by a literal, unary minus, `in`, `size()`, `all`, `exists`,
  `exists_one`, `filter(…).size()`, `map(…).sum()`, numeric and boolean
  `?:`, `int()`, `double()`, `has(self.f)`, a string function, which is an
  unknown, `!`, `&&`, `||`), literals from -4..12 and 50, 55, 100, at small
  bounds (`int_min` -1 or -2, `int_max` 1 or 2, `list_max` 1 or 2,
  `string_values` 1 or 2). A case comes from a PCG seed, and under
  `-fuzz` from the fuzzer's two numbers.
- **The original domain** is today's: each field's set over the plain
  module's own `Ints` (`IntMin..IntMax` and its `Lits` line) cut by its
  bounds (rounded inward from their text), or its `enum`; strings over its
  `Default_Strings`; lists up to `list_max` (or `max_length`); decimals
  built from their text; an optional field also absent. A field whose set
  is empty is left out of the records. A case past the record cap (2,000
  in `go test`, 20,000 under `-fuzz`) or whose rules do not type-check is
  skipped and another drawn.
- **Oracle 1, CEL by brute force**: each rule, each group and all the rules
  at once, evaluated by `internal/expr` (an error is false) on every
  record, against `internal/tlacheck` on the module: satisfiable by CEL
  implies the witness is reached, always (unknowns only add); in a module
  with no unknowns, also the converse, and the witness's record (from the
  trace, the fields its part lacks given any value) satisfies the rule by
  CEL.
- **Oracle 2, before and after**: the plain module (`rulesOpts.plain`, a
  test-only switch on the generator, never package state, pinned byte for
  byte to the modules the generator wrote before this change by
  `TestTLA_PlainRulesModulesArePinned`, `testdata/tla/plain`) against the
  new one: every `Satisfiable_Rnnn` equal (errors too), each group's
  witness equal to the same conjunction written over the plain module's
  operators, and the plain `Satisfiable_All` equal to the derived one; and
  the new `TypeOK`'s state count **exactly** the sum of its parts' sizes,
  computed in the test from each field's set (the domain, or `Narrow`'s
  definition applied to it in Go, `goNarrow`, with the module's `C` and
  `k`).
- **Determinism**: every case generated twice, byte for byte.
- **Seeds**, run before the random cases (each must run): the argument's
  cases (`days <= 7` beside 1500 and 2500, `a < b && b < 7`, three in one
  gap, the `min: 55`/`max: 56` gap, `a > 7 && b > a` at `int_max 3`, `a * 3
  == b` beside 33, `a * a == 2500` beside 50, `a + b > 7`), the count-flow
  trio (`(b ? size(xs + ys) : 2) == a`, `size(xs + ys) in [a, 3]`,
  `[size(xs)] == ys`) with `size(xs + ys) == a` and counts meeting counts,
  the documented forms (`n * 2 == 100`, `n / 2 == 50`, `-n == 100`, `n + 5
  == 100`, `a / -2`, `a % 3`), the hostile rules' constructs (`exists`,
  `exists_one`, sums of maps and of a negation, `in` and concatenation,
  numeric `?:` with `/` and `%`, `int(d)` and a literal finer than the
  scale, a string function beside `k == 1`, a string against an enum, an
  integer against an integer enum, a decimal enum and `double(level) ==
  d`), two units in one atom, `min: 0.15` at scale 1, a bound not in
  `Ints`, optional reads, `from != to`, two field-less rules, an empty `C`
  (`a < b && b < c`), chains in the top and bottom open gaps, a list of
  objects with a nested integer, a shared pair whose class takes `k` from
  the larger part, `k` from the largest of three parts along lists (`p:
  Item`, `xs: list Item` of `max_length: 1`, `ys: list Item`: `ys.exists(a,
  ys.exists(b, a.v > 10 && a.v < b.v))` needs two values in one gap, its
  record cap raised to 25,000), two groups sharing one class, more than 16
  literals, and a `.cfg` that substitutes `IntMax`. A seed may raise its
  record cap.
- **The self-test**, `TestTLA_RulesDomainsFuzzerCatchesBrokenNarrowing`,
  breaks narrowing six ways (`rulesOpts.mutate`: `k` always 1, the bounds
  not constants, arithmetic narrowed, counts narrowed, `k` from one part
  instead of the largest, a list's elements counted once) and asserts some
  seed fails under each. The caps and the per-object count have their own
  tests (`TestTLA_NarrowingIsCapped`, `TestTLA_NarrowingIntsCap`,
  `TestTLA_NestedPositionsStayLinear`: module size linear in the depth,
  counted, not timed), as do the names (`TestTLA_PartNamesAreStable`: the
  same under any order of the rules, `R-9` before `R-10`).
- **Budget**, as counts, never time: the seeds and 40 random cases from a
  fixed seed (10 under the race detector, a `race` build tag), each
  check capped at 200,000 states, with a guard that the random cases
  narrowed, split into parts, had witnesses checked by CEL and had
  unknowns. `FuzzTLA_RulesDomains` is the open-ended run: `go test
  ./internal/gen -run '^$' -fuzz FuzzTLA_RulesDomains -fuzztime 10m`; a
  failure it finds stays in `testdata/fuzz` as a regression case.

Each `INVARIANT` and `PROPERTY` of each `.cfg` runs alone (so none hides
another; a run stops at its first violation, and one that reports none
must have explored its whole state space), and every run must finish
over at least one state (a false
`ASSUME`, a parse error or any TLC error but a violation fails). The
result is compared with `scripts/tla-expect.txt`, which lists every check
as `violated` or `holds`: a new violation is a finding to fix or list with
its reason, and a check that holds is listed too, so a vacuous pass
shows. It skips with a message when `java` is missing.

The example's `PlaceOrder` flow: `PlaceOrder` places the order (the
declared instance `order`) when its guard `size(lines) > 0` holds
(`Len(order.lines) > 0`); `CapturePayment` delivers one
`PaymentReceived` to `payment` and `order` together (`instances:`), so
its payload is bound once and the step fires only when the payment is
captured (`event.amount == amount`, `Payment.amount` required) and the
order paid (`event.amount == total`, `Order.total` required) at once;
every guard translates, so the flow's module has no unknowns. The flow
ends `done` (an order with lines and a payment of its amount and the
order's total) or `failed` (at `PlaceOrder`, an order with no lines,
which stays in `Draft`; at `CapturePayment`, an amount that is not both:
its failure path delivers `Payments.PaymentDeclined` to `instances:
[order, payment]`, so the payment is declined and the order cancelled),
`NeverStuck` holds and every step and end witness fires, all trustworthy
within the bounds. The
rules module keeps one unknown: R-001 computes with decimals
(`l.price.amount * double(l.quantity)`, summed), which CEL's binary doubles
may round (`gen.tla_rounding`). R-001 is then all unknown and reads no
field, so it is in `Part_None` beside R-002's part (`lines`, `total`):
no `Satisfiable_All` in the module, `gen check`'s derived one instead. TLC's shortest `failed` trace is the
order with no lines, failing at `PlaceOrder`.

## Imports

What the targets do with names from a project's imports
([project-format.md](project-format.md#federation-imports)). A project
without `imports:` generates exactly the bytes it did before, in every
target (the manifest included).

- **Only this project is generated.** Imported elements appear only where
  this project names them; nothing of the imported project is regenerated
  or written. A real run, `gen diff --check` and `gen check` refuse while
  an import the model names does not load (`import.unavailable`
  included) or is not what its `pin` says (`import.changed`): `gen.blocked`
  with that problem (`genGate` makes both errors for generation). When any
  error blocking it is an `import.*` one, the check reports `gen.blocked`
  alone, naming that problem (even beside a local error), never
  `gen.out_of_date` for files a machine without the import would write. A plain dry run generates, each
  name into an unloaded import an unresolved type (`gen.unresolved_type`).
  A model with an error in what it inlines (`import.broken`,
  `import.transitive`) is blocked like any other, so no accept-anything
  schema is ever published from an import.
- **Inlined, with this project's settings.** Each imported value object
  the project embeds, and those it embeds within its own project
  (`model.EmbeddedImports`, model order), is generated as a local object
  is, by this project's `decimal`, `ids`, `strict_responses` and
  `source_keys`, under its name qualified by its import (`RLTOMoney`),
  allocated after every local name through the document's one used-set
  (ignoring case; then a number). Each carries `x-domainforge-import`
  (`name`, `namespace`, `object`: its `Context.Object` there,
  `fingerprint`) before its sources keys.
  - **JSON Schema**: in each file that embeds it, under `$defs` (its
    closure too, in the order first referenced), referred to as
    `#/$defs/RLTOMoney`; imported objects get no file of their own.
  - **OpenAPI**: in `components.schemas` right after the project's own
    objects' read schemas (`RLTOMoney`), with the patch schema an
    embedding needs (`RLTOMoneyPatch`), as for a local embedded object.
- **`ref` to an imported object**: the imported identity field's own type
  (as `ids: model` gives it, never this project's `uuid`/`ulid`/`opaque`
  format: another project's identities), with `x-domainforge-ref:
  RLTO:Leasing.RentalAgreement`. No identity field: a plain string and
  `gen.no_identity`.
- **Sources of inlined elements** are rebased: a `path` relative to the
  imported project's source base is rewritten relative to this project's
  source base (lexically, from the import's `path` and both bases), and
  left out of its source, with its `line`, when that would need a `..`.
  A `url` is written by `source_keys` like any.
- **Requirements.** An inlined object's links (`requirements:`, its
  rules' `requirements`) are written qualified (`RLTO:REQ-012`), in
  `x-domainforge-rules` and `x-domainforge-requirements` alike, the latter
  with the imported requirement's external ID and sources (rebased). A
  local element's link to an imported requirement is written as it is
  (`RLTO:REQ-012`).
- **TLA+**: a `ref` to an imported object ranges over `Strings`, like any
  `ref`; an embedded imported value object is a record of the fields that
  are read, over the domains its imported fields and constraints give,
  named through the module's used-set with its import (`D_RLTO_Leasing_Money`);
  the checker knows it by its expression type `RLTO:Leasing.Money`, and an
  imported object that embeds itself is not modelled, as a local one.
  Imported rules, machines and flows are never translated or checked here.
- **The docs target**: an imported type, `ref` or requirement is its
  qualified name as text (`mdText`), never a link: the imported project's
  pages are not generated here. Imported terms are not listed in
  `glossary.md`.
- **Trace**: a line from an imported element traces to it, located at its
  import's entry in `domainforge.yaml` (`import RLTO: object
  Leasing.Money`, with its own project's URI): the imported files are not
  this project's.
- **The manifest** lists each import the run read (`imports`: `name`,
  `namespace`, `fingerprint`); a manifest with more than 64 does not read.
  Readers are strict (unknown keys make a manifest unreadable), so a
  DomainForge from before imports would not read one with `imports`; it
  never meets one it could use: the key is written only for a model that
  names an import, and such a model has an error to that DomainForge (a
  qualified type is `model.invalid_type`, which refuses every write; a
  qualified requirement link is `req.unknown`, which blocks generation).
  A manifest without imports is byte for byte what it was.
- **Later**: an opt-in external `$ref` by the imported schema's `$id`,
  which would read and fingerprint the import's `jsonschema` `base_uri`,
  `decimal` and `ids` settings and refuse a mismatch with this project's,
  so two published documents never disagree on one type.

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
  project (the trace's lineage, not the model's `sources:` citations, whose
  lines trace to their element like any other), each with `kind`, `label`, `uri` (its fragment finds it), and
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

- `internal/gen` is plain Go (builds for js) and never touches the filesystem: `Resolve` (settings: flag > `gen:` in `domainforge.yaml` > default), `Generate` (files in memory with their trace), `PlanRun` (compare with the files and `gen/.manifest`), `Apply` (write). The ops are in `internal/core/gen_ops.go`; a new target is one entry in `gen.Targets()` (a `Dir` target lists its file extensions in `Exts`, which the manifest check and removals use; `Off` makes it disabled by default; `relate` checks its settings together, in `Resolve` and `Inspect`).
- The tla target (`tla.go`, `tla_flow.go`, `tla_expr.go`, `tla_names.go`) writes modules line by line (`tlaModule`, each line with its `Source`), translating guards and rules from CEL's checked AST (`expr.Checker`, the environment `validate` uses, with macro calls recorded), never from text. Every name in a module goes through its used-set (`tlaNames`), seeded with TLA+'s keywords and standard operators and the generator's fixed names; a record domain is built at the end from the fields the translations read. A target that is off unless enabled, and is not (`Config.Idle`), is not generated by `gen targets`, `gen locate` or `project delete`, and `gen trace FILE` generates only the target that writes FILE (`Deps.generated` lets tests count it); the target must still stay total (no initial state, unknown states or events, a model with errors) and linear in the model. A new construct is translated only with a case in the differential module (`tla_diff_test.go`), which CEL itself decides.
- The docs target (`docs.go`, its escapers in `docs_escape.go`) writes pages line by line through the emitter, each line with its `Source`; page names and anchors are planned first (`docs.plan`), so pages link to each other, and every model string goes through one escaper for its position. A new kind of text on a page takes one of those escapers, and `TestDocs_HostileText` sets it.
- One JSON Schema mapping (`schema.go`) serves both targets; they differ in how a schema names another (`refTo`). Documents are `Node` trees emitted by `node.go`, never through map iteration, so output is deterministic, and every line records its source element: that is the trace, recomputed by generating again.
- Generated bytes hold no ULIDs, timestamps or build info: `examples/checkout/gen/` is committed and must regenerate byte for byte (`go test ./internal/gen -update` rewrites it; `scripts/checkout.sh` diffs it).
- A write refuses on any validation error (`gen.blocked`, exit 1), and replacing or removing a file the manifest does not vouch for needs `yes` (`confirm.required`). The manifest is untrusted input (it comes with a clone): entries are checked like outputs, and a run removes only files where its target writes now.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.
- Names (schemas, files, operationIds, paths) are allocated through one used-set per document; `Node.set` panics on a duplicate key (Generate turns it into exit 70): use `replace` to change a value on purpose.
- An aggregate root has three OpenAPI schemas: read (`Order`, responses, open unless `strict_responses`), write (`OrderInput`: no identity, no lifecycle field in actions mode) and merge patch (`OrderPatch`). The JSON Schema files are the read shape, closed.
- `gen:` is read by `model.Load` (strictly) and written only by `gen enable|disable` (`enabled`) and `gen set|unset` (`output`, `settings.<key>`; `gen_target_ops.go`), through `edit`. `renderProjectFile` diffs each `p.Gen` target against the file as decoded (`genEqual`, `syncGen`) and touches only the keys that differ: other keys keep their place and comments, a new key goes last, an emptied `settings:`, target entry or `gen:` goes, and a removed key's comments (and those under it, a trailing end-of-file comment included) move to a neighbour (`removePair`); any change re-encodes the file (indentation normalised, blank lines dropped, CRLF and a BOM normalised). Only a yes/no setting (`GenTarget.BoolKeys`, filled by the ops) is written as a YAML boolean. `verifyProject` reads every target back. `sameModel` cannot see `gen:`, so the ops set `changed` themselves (or when the write moved other files: pending normalisation). `gen set` checks a value with `gen.Target.Check` (what `Resolve` checks, and more: `Setting.Kind()` is bool, enum, string, url or path; 1 KiB, no control characters, BOM or bidi controls (`model.HiddenRune`; `Resolve` checks that only for `api_version`, through `checkText`), not empty; an output's names ≤ 255 bytes with no edge spaces, not inside a model file) and the files (`outputOnDisk`: no link on the way, no file where a directory goes), and refuses a change only for problems it adds: `Resolve`'s (overlapping outputs) and `targetPlans`' (shared with `gen targets`: resolve, generate, plan every target), so an accepted value never breaks `gen targets` and a hand-broken `gen:` can be repaired. `gen unset` takes any key the file sets under the target's `settings:`, and `settings.KEY` for one as written (the TUI's row id for a key named like another row). `gen settings` (`gen.Inspect`) reads every key with its problem without failing, for the TUI's Settings tab. `enabled` is not a `gen set` key. A run lists a manifest file of a target that ran, outside where its configured output writes now, as `stale` (one `gen.stale_output` per target): never written or removed; a one-off `--output` run's files are `one_off` in the manifest and are never stale, nor does such a run make the configured files stale. `gen set|unset` generate only for a real change that resolves (`genChangeProblems`; the "before" plan only when the change's plan fails); tests count generations (`Deps.generations`). A target's `settings:` over 64 keys is one problem; error messages echo at most 64 bytes of a value (`gen.Quoted`). The TUI's `oneLine`/`clean` and the CLI's `printable` escape Cf characters.
- `task lint:openapi` runs Redocly (pinned) on the example's `openapi.yaml`; it needs the network, so it is a CI job, not part of `task check`. Rules turned off are in `scripts/redocly.yaml` with reasons.
