# Generation

What `internal/gen` generates and how. The first part is the spec (the
commands, `gen:` settings, the mappings and the trace); the last part,
[Internals](#internals), is the rules for changing the code. The commands'
problem codes are in [contract.md](contract.md#problems).

DomainForge generates **OpenAPI 3.1** and **JSON Schema 2020-12** from the
model (`internal/gen`, plain Go, also in the browser build), and, when
enabled, **TLA+** modules for bounded model checking with TLC
([TLA+](#tla)), **Markdown + Mermaid** documentation
([The docs target](#the-docs-target)) and an **evaluator** of the rules
and field constraints that runs without DomainForge ([eval](#eval)). AsyncAPI is later; a target is one entry in `gen.Targets()`
(a name, a default output, its settings and a function from the model to
files), so adding one changes nothing else.

| CLI | MCP tool | What it does |
|---|---|---|
| `gen openapi`, `gen jsonschema`, `gen tla`, `gen docs`, `gen eval` | (CLI only) | Generate one target (`gen tla`, `gen docs` and `gen eval` run even while disabled); `--dry-run` shows each file's diff, `--output` and `--set KEY=VALUE` (repeat) override `domainforge.yaml` for this run |
| `gen all` | (CLI only) | Generate every enabled target |
| `gen diff [--target T,…] [--check]` | `generate` | What generating would change, as diffs: a dry run unless `--dry-run=false` (`dry_run: false`), which writes. `up_to_date` says whether a real run would write or remove nothing. `--check` (`check: true`) is the CI gate: exit 1, `gen.out_of_date` per file, when a real run would create, replace or remove any file (the manifest included) or the model has errors ([contract.md](contract.md#checks)) |
| `gen trace FILE[:LINE\|#POINTER]` | `trace` | The model element a generated line or JSON pointer comes from |
| `gen targets` | (CLI only) | Every target: enabled, output, settings with their source, files, and state |
| `gen settings` | (CLI only) | Every target's keys as `domainforge.yaml` sets them (else the default), each with its problem; works when `gen:` does not resolve |
| `gen set`, `gen unset`, `gen enable`, `gen disable` | (CLI only) | Change `gen:` in `domainforge.yaml` (below) |

- [Output and settings](#output-and-settings)
- [Errors block writing](#errors-block-writing)
- [Files edited by hand](#files-edited-by-hand)
- [Results](#results)
- [The JSON Schema mapping](#the-json-schema-mapping)
- [The OpenAPI mapping](#the-openapi-mapping)
- [Sources](#sources)
- [The docs target](#the-docs-target)
- [TLA+](#tla)
- [eval](#eval)
- [Imports](#imports)
- [Trace](#trace)
- [Internals](#internals)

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
  eval/bundle.json           the eval target (off unless enabled): the expression document,
  eval/go/*.go               and the Go package that evaluates it (bundle.json again, embedded)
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
`jsonschema`, `tla`, `docs` and `eval` or a file for `openapi` if something is already there. It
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

Every setting, in this table and in [eval's](#eval), is a key of the
target's `settings:`, never of the target itself: `gen.<target>.settings.<key>`
(`gen set` writes it there), so `languages` directly under `gen.eval` is a
`model.parse_error` ("gen.eval has an unknown key "languages" (expected one
of enabled, output, settings)") and the project does not load.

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
FS (the listing where it has no `Lstat`), never through `fs.Stat`. Removals follow, then
the manifest, then the directories the removals left empty. A directory goes only
when the run's own removals emptied it, and only below the output of the
target whose file it held (never the output itself, nor anything above it:
`gen/eval/go/` after `languages: ts`, `ts/runtime/` then `ts/` after
`languages: go`): a real directory (no link at it or on its way), holding
nothing once the run is done but the files it removes and the directories
it removes, deepest first. A hand-added file, a link or a directory made by
hand inside keeps it, and so does a name the listing spells otherwise than
the manifest (a case-insensitive disk); a directory emptied before (by hand,
or by a version that left it) is not the run's to remove. The plan decides
them from the files as they are, so a dry run lists what the real run
removes (`dirs`); the real run removes each through `model.RemoveEmptyDirs`,
only if it is still an empty real directory then with no link on its way,
with the FS's `Remove` of an empty directory (native `os.Root`, OPFS's
`removeEntry`, a disk project's `remove {dir: true}`). Pruning is
best-effort, after the manifest: a directory that cannot go (another writer
added a file, a read-only parent, a link put on its way) stays, a
`gen.dir_kept` warning names it, the run succeeds and its `dirs` lists only
the directories removed. A manifest entry whose
file is gone is dropped. Commit `gen/` with LF line endings (this
repository's `.gitattributes` has `gen/** text eol=lf`): a CRLF checkout
would not match the manifest's hashes and would read as edited. Because the operation removes files
(and, with yes, replaces hand edits), it is `Destructive`: `generate`
carries `destructiveHint`.

## Results

`gen` returns `targets` (each with its `output` and resolved `settings`),
`files` in path order with the manifest last, `totals`, and `dirs`: the
directories the run removes (or a dry run would) because its removals
left them empty, deepest first, each `{path, target}` (`[]` when none;
the CLI's text lists each as `- gen/eval/go/  empty directory`; [Files
edited by hand](#files-edited-by-hand)):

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
`edited` (a generated file was edited by hand), `never` (nothing
generated yet) or `failing` (generating it fails: `eval` under `strict`
with an expression it refuses, [eval](#eval)), with `files`, `changes` and
`hash` (a fingerprint of what the manifest records for it).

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
| `date`, `datetime` | `type: string`, `format: date`, `date-time` |
| `duration` | `type: string`, `pattern` `^[-+]?(0\|(([0-9]+(\.[0-9]*)?\|\.[0-9]+)(ns\|us\|µs\|μs\|ms\|s\|m\|h))+)$` (`DurationPattern`), no `format`: the text Go's `time.ParseDuration` reads (`1h30m`, `-2.5s`, `300ms`, `0`), which every payload reader takes ([Payload values](project-behaviour.md)), and no other but a total past int64 nanoseconds (about 292 years), which `ParseDuration` refuses and no pattern can see. JSON Schema's `format: duration` is ISO 8601 (`PT1H30M`), which no reader takes. ECMA-262 and RE2 alike; a field's own `pattern` replaces it |
| `uuid`, `uri`, `email` | `type: string`, `format: uuid`, `uri`, `email` |
| an embedded object `X` | `$ref: X.json` (OpenAPI: `#/components/schemas/X`) |
| `ref X` | X's identity schema inline (by the `ids` setting; `model`: X's identity field's type), with `x-domainforge-ref: Context.X` |
| `list T` | `type: array`, `items`: T's schema |
| `required` | the field is in its object's `required` |
| `description` | `description` |
| `enum` | `enum`, in the field's spellings (a number's or decimal's value that is no finite number, `NaN` or `+Inf`, as its text: JSON has no such number, and it matches nothing) |
| a machine's status field without an `enum` | `enum`: the machine's state names |
| `format` | `format` (over the type's own) |
| `schema:` (object or field) | `x-schema-org`: the schema.org IRI (`https://schema.org/Order`) |
| `sources` (object or field) | `x-domainforge-sources`: the element's sources ([Sources](#sources)) |
| the document | `$schema` (2020-12), `$id` (`base_uri` + the file name), `$comment` (the generated note) |

**Rules** follow their enforcement (see [Rules](project-behaviour.md#rules)):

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

### Which keys

OpenAPI and JSON Schema write each source's `ref` and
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

### `x-domainforge-requirements`

`x-domainforge-requirements` on an object's read schema (and its JSON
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

### Sources in TLA+

In TLA+, sources are comments only: one line per source, right before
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
### Comments never cost a check

Comments never cost a check: when a module with its source comments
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

### The docs files

Files (default output `gen/docs/`; flat, as a directory target owns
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

### Renderers

The pages are CommonMark with GitHub Flavored Markdown's
tables (GitHub, GitLab, Gitea and Forgejo, and static sites built on
CommonMark renderers); diagrams are Mermaid code blocks, drawn where the
host renders them (GitHub and GitLab do). Escaping also keeps `{` and `}`
out of reach of template hosts (MDX, VitePress, Jekyll's Liquid), though
those are not targets the pages are checked against.

### An object on a page

An object is a heading with its kind (and the aggregate an entity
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

### A flow on a page

A flow is a heading with its description, requirements and sources,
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

### Sources on a page

Sources are written where their element is, as a list: `ref` (a link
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

### Links and anchors

Each linked element has an explicit anchor, `<a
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

### Escaping

Model text is untrusted (it comes with a clone) and every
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

### Caps on a page

A page grows linearly with its context (each element writes a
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

### Deterministic pages

Pages, sections and rows are in model order (effects
by field name, `with` keys sorted), with no timestamps, ULIDs or build
information, so a second run is all `unchanged`, like every target.
### Totality of the docs

A model with errors still generates on a dry run (a type
naming no object is code, not a link; an unknown event or instance is
written as it is spelled).

### Trace of a page

Every line traces to its element (`gen trace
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

### Rendered, not only parsed

Rendered, not only parsed by the test's grammar. `task docs:diagrams`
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

The `tla` target (off unless enabled) has its own two pages:

- [tla.md](tla.md): what the modules contain. [Rules for changing the
  target](tla.md#rules-for-changing-the-target), [Files](tla.md#files),
  [Semantics](tla.md#semantics), machine and [flow
  modules](tla.md#a-flow-module) ([Several runs](tla.md#several-runs),
  [Locks in several runs](tla.md#locks-in-several-runs)),
  [Effects in TLA+](tla.md#effects-in-tla), [rules
  modules](tla.md#a-rules-module) ([Rules modules: groups, parts and
  narrowed integers](tla.md#rules-modules-groups-parts-and-narrowed-integers)),
  [CEL to TLA+](tla.md#cel-to-tla), [Exact decimals and time
  ticks](tla.md#exact-decimals-and-time-ticks) ([Time
  ticks](tla.md#time-ticks)).
- [tla-checking.md](tla-checking.md): how they are checked. [Checking the
  TLA+: `gen check`](tla-checking.md#checking-the-tla-gen-check),
  [Running TLC](tla-checking.md#running-tlc), [`task tla:check` and the
  checker seam](tla-checking.md#task-tlacheck-and-the-checker-seam),
  [The Go checker](tla-checking.md#the-go-checker-internaltlacheck),
  [Reading a counterexample](tla-checking.md#reading-a-counterexample),
  [Cost while off](tla-checking.md#cost-while-off), [The checkout
  example](tla-checking.md#the-checkout-example), [The rules-domain
  fuzzer](tla-checking.md#the-rules-domain-fuzzer).

Its settings are in the table above.

## eval

The `eval` target (REQ-054; off unless enabled) writes an **evaluator**: a
state is checked against the model's field constraints and rules with no
CEL, no DomainForge and no wasm, and the answer is DomainForge's own
([project-behaviour.md, Evaluating outside
DomainForge](project-behaviour.md#evaluating-outside-domainforge) is the
contract). Generation lowers each rule and constraint, type-checked by CEL
(`expr.Checker`, validate's environment), into one JSON document; a
runtime written by hand interprets it.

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
settings](#output-and-settings)), as `gen set eval languages ts` writes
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

**The Go API** (`internal/gen/evalrt`, standard library only):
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
States})` are `machine simulate` ([project-behaviour.md, Machines outside
DomainForge](project-behaviour.md#machines-outside-domainforge) is their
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
outside DomainForge](project-behaviour.md#flows-outside-domainforge) is
its contract): every name exact, a failure path or an interruption by
its `when` or its number; the run's `status`, `at` and `at_step`, each
instance's start, each step's `outcome` and `reason` code with its
`note`, machines, changes and rules (and its `instances`' parts, its
`failure` path's `deliveries`, `locked` and `holding`), the
`interruption`, and each instance's `final` machines, `states`, `state`
and unchecked rules. `Flows()` lists the flows and `FlowExamples()` the
runs generation recorded: each flow with no inputs, and with each
interruption before its first step.

**The TypeScript API** (`internal/gen/evalrt/ts`, a port of the Go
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
Limits and errors](project-behaviour.md#limits-and-errors), the wire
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

**Porting from the CLI's JSON.** Code written against `rule test`,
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

**Optional parts.** The runtime's core is always written; these parts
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
and gzipped, the module was about 19 KB before E3 (comprehensions are now in the core); a model of rules over strings and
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
is checked by the gate.

**The document.** One header line (`format`, `generator`, `domainforge`:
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
declared fields it reads (`Check.Fields`), so a rule is `unchecked`
before anything evaluates, and `deep` (`Check.Deep`) says whether it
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

**Exact or refused.** A call lowers by its overload IDs, which the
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

**Tested against DomainForge** (`internal/gen/eval*_test.go`): every rule
case of the checkout example, `spec/`, the tla fixtures and
`testdata/eval/fixture.yaml` (which calls every overload the table has)
through `TestRule` and `model.RunTest`; `CheckObject` against
`CheckInstance` and `InstanceRules` on every case and mutations of it; a
fuzz of random typed expressions over random payloads with nulls, absent
fields and wrong types, compared on the result or that it erred
(`too costly` and `took too long` are skipped); and a table of the edges
the semantics doc names. `Simulate` against `model.Simulate` (after the
op's payload checks, the states given as `From` and `Starts`) on every
machine of every fixture, `testdata/eval/machines.yaml` among them
(several machines on one event, erring guards and effects, a swap, a
NaN, an overflow, growth past the payload limits, the clip, status values
by `StateValue`, a condo-style multi-guard machine, a shared status
field), over random states, start states and event sequences with random
payloads (`TestEval_SimulateAgreesWithModel`: 120 runs a machine, 1500
under `DOMAINFORGE_EVAL_TS=1` or `DF_PROPERTY=full`), and the edges one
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
E3's constructs are in the expression fuzz (every macro, the
extensions, `sum`, literal patterns), the edges table, the fixture's rules
and the step vectors (each macro and extension charge, matches' threads
on patterns whose live threads differ); the Pike VM is
held to `regexp.MatchString` through the evaluator (`TestEval_RegexVMIsRegexp`, invalid UTF-8
too, empty classes; each pattern refused is checked to be past a cap by
its program's own size) and the TypeScript VM to `regexp` on the corpus, its load on a bundle of the same patterns; the copy of
`sort.Slice` is held to it on order and comparisons
(`TestSort_CopyIsSortSlice`, the corpus's `sort` lines); the
comprehension and string bombs are `too_costly`, and at the budget's edge
both runtimes turn `too_costly` on the same input (`budgetE3`). E4's
decimals, timestamps and durations are in their own fuzz
(`TestEval_DecimalTimeFuzzAgreesWithCEL`, over an object with every such
field and payloads at the limits and past the strict shapes: 3 rounds in
`task check`, 12 under `DOMAINFORGE_EVAL_TS=1` or `DF_PROPERTY=full`),
their edges table (`TestEval_DecimalTimeEdgesAgreeWithCEL`, every
example the semantics doc gives), the fixture's rules R-132 to R-139 and
the step vectors (the string conversions' scans, the decimal and time
operations, `string()` of each, the decimal sum and the time sorts), all
replayed by the TypeScript runtime; `CheckObject` against `CheckInstance`
on E4's object (`TestEval_CheckObjectDecimalTimeAgrees`) and the
fixture's decimal `min`/`max` and datetime `enum` (an offset value, and
values past the strict shapes and years); decimal and time effects
through `Simulate` (`machines.yaml`'s Clock, `TestEval_SimulateDecimalTime`:
a value past the scale, a decimal and a number swapped, a date moved off
midnight, an overflow, an offset timestamp read back by the next event's
guard through `string()`), in the corpus too; the conversion and decimal
`sum` bombs are `too_costly` and both runtimes turn on the same input
(`budgetE4`); the checkout example lowers whole
(`TestEval_CheckoutLowersWhole`: R-001 too, and a complete order is
`ok`); and DomainForge itself never uses the host's zone
(`TestTimestamps_HostZoneIsNeverUsed`, under `TZ=America/Chicago`).

### Standard Schema

`index.ts` exports `schemas`: a [Standard Schema](https://standardschema.dev)
validator (`StandardSchemaV1`, the `~standard` interface Zod, Valibot and
ArkType implement and tRPC, TanStack Form, Hono's validators and others
consume) for each object, so a codebase that takes any Standard Schema
can use the model's exact checks with no dependency added. The
interface's types are copied into `runtime/standard.ts`, as the spec asks
of a library that implements it (the source is credited there); it is
TypeScript only, and the Go runtime is unchanged. `standard.ts` is not an
optional part ([Optional parts](#eval)): every module has objects to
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
    other but `error`) whatever its result, a rule that is `unchecked` (a
    field it reads is absent, which only a `required` field issue can
    make an issue) and a rule that is `prose`. To see them, call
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
schema of the object ([The JSON Schema mapping](#the-json-schema-mapping),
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

**Recipes.** A consumer of Standard Schema takes a validator as it is.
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
  JSON Schema's `pattern` ([The JSON Schema mapping](#the-json-schema-mapping))
  is that syntax, and takes a total past about 292 years that the
  evaluator refuses.
- A `date` or `datetime` the evaluator takes without an offset
  (`2024-01-01T10:00:00`) fails Zod's `date-time`; give RFC 3339 with an
  offset.

Valibot and ArkType read no JSON Schema in their core packages, so they
have no recipe as short as Zod's; where they take a Standard Schema (as
their ecosystems' consumers do), `schemas["Context.X"]` is one already.

**Tested** (`scripts/eval-ts.mjs`, `task eval:ts`): every `checkObject`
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

## Imports

What the targets do with names from a project's imports
([project-federation.md](project-federation.md)). A project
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
  qualified type is `model.bad_type`, which refuses every write; a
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

- `internal/gen` is plain Go (builds for js) and never touches the filesystem: `Resolve` (settings: flag > `gen:` in `domainforge.yaml` > default), `Generate` (files in memory with their trace), `PlanRun` (compare with the files and `gen/.manifest`; `Plan.Dirs`, the directories its removals leave empty, `emptied`), `Apply` (write, then remove those directories). The ops are in `internal/core/gen_ops.go`; a new target is one entry in `gen.Targets()` (a `Dir` target lists its file extensions in `Exts`, which the manifest check and removals use; `Off` makes it disabled by default; `relate` checks its settings together, in `Resolve` and `Inspect`).
- The tla target (`tla.go` with `tla_domains.go` and `tla_machine.go`, `tla_flow.go` with `tla_flow_checks.go`, `tla_expr.go` with `tla_arith.go` and `tla_compare.go`, `tla_names.go`) writes modules line by line (`tlaModule`, each line with its `Source`), translating guards and rules from CEL's checked AST (`expr.Checker`, the environment `validate` uses, with macro calls recorded), never from text. Every name in a module goes through its used-set (`tlaNames`), seeded with TLA+'s keywords and standard operators and the generator's fixed names; a record domain is built at the end from the fields the translations read. A target that is off unless enabled, and is not (`Config.Idle`), is not generated by `gen targets`, `gen locate` or `project delete`, and `gen trace FILE` generates only the target that writes FILE (`Deps.generated` lets tests count it); the target must still stay total (no initial state, unknown states or events, a model with errors) and linear in the model. A new construct is translated only with a case in the differential module (`tla_diff_test.go`), which CEL itself decides.
- The docs target (`docs.go`, its sequence diagrams in `docs_sequence.go`, its escapers in `docs_escape.go`) writes pages line by line through the emitter, each line with its `Source`; page names and anchors are planned first (`docs.plan`), so pages link to each other, and every model string goes through one escaper for its position. A new kind of text on a page takes one of those escapers, and `TestDocs_HostileText` sets it.
- One JSON Schema mapping (`schema.go`) serves both targets; they differ in how a schema names another (`refTo`). Documents are `Node` trees emitted by `node.go`, never through map iteration, so output is deterministic, and every line records its source element: that is the trace, recomputed by generating again.
- Generated bytes hold no ULIDs, timestamps or build info: `examples/checkout/gen/` is committed and must regenerate byte for byte (`go test ./internal/gen -update` rewrites it; `scripts/checkout.sh` diffs it).
- A write refuses on any validation error (`gen.blocked`, exit 1), and replacing or removing a file the manifest does not vouch for needs `yes` (`confirm.required`). The manifest is untrusted input (it comes with a clone): entries are checked like outputs, and a run removes only files where its target writes now.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.
- Names (schemas, files, operationIds, paths) are allocated through one used-set per document; `Node.set` panics on a duplicate key (Generate turns it into exit 70): use `replace` to change a value on purpose.
- An aggregate root has three OpenAPI schemas: read (`Order`, responses, open unless `strict_responses`), write (`OrderInput`: no identity, no lifecycle field in actions mode) and merge patch (`OrderPatch`). The JSON Schema files are the read shape, closed.
- `gen:` is read by `model.Load` (strictly) and written only by `gen enable|disable` (`enabled`) and `gen set|unset` (`output`, `settings.<key>`; `gen_target_ops.go`), through `edit`. `renderProjectFile` diffs each `p.Gen` target against the file as decoded (`genEqual`, `syncGen`) and touches only the keys that differ: other keys keep their place and comments, a new key goes last, an emptied `settings:`, target entry or `gen:` goes, and a removed key's comments (and those under it, a trailing end-of-file comment included) move to a neighbour (`removePair`); any change re-encodes the file (indentation normalised, blank lines dropped, CRLF and a BOM normalised). Only a yes/no setting (`GenTarget.BoolKeys`, filled by the ops) is written as a YAML boolean. `verifyProject` reads every target back. `sameModel` cannot see `gen:`, so the ops set `changed` themselves (or when the write moved other files: pending normalisation). `gen set` checks a value with `gen.Target.Check` (what `Resolve` checks, and more: `Setting.Kind()` is bool, enum, string, url or path; 1 KiB, no control characters, BOM or bidi controls (`model.HiddenRune`; `Resolve` checks that only for `api_version`, through `checkText`), not empty; an output's names ≤ 255 bytes with no edge spaces, not inside a model file) and the files (`outputOnDisk`: no link on the way, no file where a directory goes), and refuses a change only for problems it adds: `Resolve`'s (overlapping outputs) and `targetPlans`' (shared with `gen targets`: resolve, generate, plan every target), so an accepted value never breaks `gen targets` and a hand-broken `gen:` can be repaired. `gen unset` takes any key the file sets under the target's `settings:`, and `settings.KEY` for one as written (the TUI's row id for a key named like another row). `gen settings` (`gen.Inspect`) reads every key with its problem without failing, for the TUI's Settings tab. `enabled` is not a `gen set` key. A run lists a manifest file of a target that ran, outside where its configured output writes now, as `stale` (one `gen.stale_output` per target): never written or removed; a one-off `--output` run's files are `one_off` in the manifest and are never stale, nor does such a run make the configured files stale. `gen set|unset` generate only for a real change that resolves (`genChangeProblems`; the "before" plan only when the change's plan fails); tests count generations (`Deps.generations`). A target's `settings:` over 64 keys is one problem; error messages echo at most 64 bytes of a value (`gen.Quoted`). The TUI's `oneLine`/`clean` and the CLI's `printable` escape Cf characters.
- `task lint:openapi` runs Redocly (pinned) on the example's `openapi.yaml`; it needs the network, so it is a CI job, not part of `task check`. Rules turned off are in `scripts/redocly.yaml` with reasons.
