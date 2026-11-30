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
| `gen all` | (CLI only) | Generate every enabled target (`gen run --write`); `--dry-run` shows each file's diff |
| `gen run [--target T,…] [--write] [--yes] [--check] [--stat]` | `generate` | Generate the targets (default every enabled one), as a dry run that shows what would change, as diffs, unless `--write` (`write: true`), which writes. It is the MCP tool's command; `gen all` and `gen TARGET` are the CLI's writing shortcuts for it, writing by default. `up_to_date` says whether a real run would write or remove nothing. `--check` (`check: true`) is the CI gate: exit 1, `gen.out_of_date` per file, when a real run would create, replace or remove any file (the manifest included) or the model has errors ([contract.md](contract.md#checks)). `--stat` (`stat: true`) leaves the diffs out, in the data and the text: what changes and by how many lines, nothing else |
| `gen trace FILE[:LINE\|#POINTER]` | `trace` | The model element a generated line or JSON pointer comes from |
| `gen targets` | (CLI only) | Every target: enabled, output, settings with their source, the files it generates and how many are on disk, and state |
| `gen settings` | (CLI only) | Every target's keys as `domainforge.yaml` sets them (else the default), each with its problem; works when `gen:` does not resolve |
| `gen set`, `gen unset`, `gen enable`, `gen disable` | (CLI only) | Change `gen:` in `domainforge.yaml` (below) |

- [Output and settings](#output-and-settings)
- [Errors block writing](#errors-block-writing)
- [Files edited by hand](#files-edited-by-hand)
- [Results](#results)
- [The JSON Schema mapping](#the-json-schema-mapping)
- [The OpenAPI mapping](#the-openapi-mapping)
- [Sources](#sources)
  - [Which keys](#which-keys)
  - [`x-domainforge-requirements`](#x-domainforge-requirements)
  - [Sources in TLA+](#sources-in-tla)
  - [Comments never cost a check](#comments-never-cost-a-check)
- [The docs target](#the-docs-target)
  - [The docs files](#the-docs-files)
  - [Renderers](#renderers)
  - [An object on a page](#an-object-on-a-page)
  - [A flow on a page](#a-flow-on-a-page)
  - [Empty columns](#empty-columns)
  - [Grouped transitions](#grouped-transitions)
  - [Edge labels](#edge-labels)
  - [Sources on a page](#sources-on-a-page)
  - [Links and anchors](#links-and-anchors)
  - [Escaping](#escaping)
  - [Caps on a page](#caps-on-a-page)
  - [Deterministic pages](#deterministic-pages)
  - [Totality of the docs](#totality-of-the-docs)
  - [Trace of a page](#trace-of-a-page)
  - [Rendered, not only parsed](#rendered-not-only-parsed)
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
`gen unset <target> <key>` removes it, back to its default. A target's
entry that one of the four leaves with nothing but an `enabled` equal to
the target's default (`enabled: false` for `tla`, `docs` and `eval`,
`enabled: true` for the others), no `output` and no `settings`, is
removed, and `gen:` with it when it is left empty: `gen enable tla`,
`gen set tla int_max 5`, `gen unset tla int_max`, `gen disable tla`
leaves no `gen:` behind, where it left `tla: {enabled: false}`. An
`enabled` that differs from the default (`gen disable openapi`) stays,
as does one beside other keys; an entry none of the four writes is never
touched. The file is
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

**A target's settings are its own** (issue #136). `--set` on `gen X`, and a
`gen:` entry for X, change only target X's files: a target's output
depends on the model and on its own settings, never on another target's.
`source_keys` is declared by `openapi`, `jsonschema` and `docs`, three
settings that share a name and nothing else (`gen set docs source_keys …`
leaves the schemas as they were), so a docs-only change leaves every
other target's files, and its `gen run --check`, unchanged. The one
target that embeds another's output, `eval`'s `ts/schemas.json`
(`json_schema: true`), is written with the jsonschema target's **defaults**
(`defaultConfig(TargetJSONSchema)`, `jsonSchemas`), not the project's
settings and not eval's: it is eval's own artefact, so it moves only with
the model and `eval`'s settings, and a changed `jsonschema` or `docs`
setting does not touch it (`gen/jsonschema/` and `schemas.json` then
differ by design). A test pins it through the `gen:` path, not `--set` (`gen X` runs only
X, so a `--set` test proves nothing): each target's `source_keys` is set in
`domainforge.yaml`, every target runs with eval's `json_schema: true`, and
no other target's bytes change (`TestGen_SettingsAreTheTargetsOwn`).

The diff of `gen/.manifest` has two lines of context (`core.ManifestContext`,
applied in `genFile`, so `diff`, `full_diff` and `hunks` agree in the CLI,
MCP, the TUI and the page), not the three of every other file: an entry is
five lines (`{`, path, target, sha256, `},`), so two lines show the changed
entry's own path and target and never its neighbour's, and a docs-only
change no longer shows `gen/eval/bundle.json` beside the docs entry as if
it had moved. The report's `changed` and `unchanged` say which files did.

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
model stays small for an agent; the CLI's text output shows whole diffs
(none with `--stat`), and lists an unchanged file only with `--verbose`
([contract.md, Output](contract.md#output)): `files` lists every file
either way.
The problems come in this order: `gen.disabled` (info) for a target `gen
all` skipped, `gen.blocked` (a warning on a dry run), the comparison's
`gen.bad_manifest`, `gen.overwrites_edit`, `gen.not_generated` and
`gen.stale_output`, then
the generator's findings (below).

`gen targets` reports each target's `state`: `up_to_date` (generating
changes nothing), `stale` (it would create, change or remove files),
`edited` (a generated file was edited by hand), `never` (nothing
generated yet) or `failing` (generating it fails: `eval` under `strict`
with an expression it refuses, [eval](#eval)), with `files` (how many it
generates now: the plan's files less those it would remove), `on_disk`
(how many files of its plan are on disk now, whatever they hold: those it
generates now that are there, plus those the manifest lists for it that
it no longer generates, which a run would remove; both counts leave out
the manifest and a `stale` file). On disk is what the plan reads as
there: a symbolic link inside the project that leads to a file counts,
as generation reads through it; a dangling one does not, `changes` and `hash` (a fingerprint of what
the manifest records for it). A target that is off unless enabled, and
is not, with nothing in the manifest, is not generated: `files` and
`on_disk` are 0. The text's columns are `GENERATES` (`files`) and `ON
DISK` (`on_disk`), so a target enabled and never run reads `12  0
never`; the `FILES` column is gone. `files` keeps its meaning in the
JSON; `on_disk` is new.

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
| `format` | `format` (over the type's own, unless the type's own implies it: a `uuid` with `format: hostname` stays `uuid`, a `uri` with `uri-reference` stays `uri`, as [Formats](project-behaviour.md#formats) checks only the type's) |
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
  `Order` is `/orders/{id}/cancelled`, `orderCancelled`). Its `summary`
  is the command in words, then the object and the event: `Cancel an
  order (OrderCancelled)`; the command's words are its words as
  `model.Kebab` splits it (a command is an identifier: `HandOut`,
  `handOut` and `hand_out` are `hand`, `out`), lower case, the first word's first letter upper case, joined by
  spaces (`Hand out a loan (LoanHandedOut)`, never `HandOut a loan`); an
  acronym is lower-cased as in the object's words (`placeHTTPOrder` is
  `Place http order`). Only the summary changes: the path segment
  (`model.Kebab`: `hand-out`) and the `operationId` (`handOutLoan`) are
  as they were (`TestOpenAPI_CommandSummaryInWords`). An operation with no
  command keeps `Event (object)`. Its description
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
left out, and an element left with none writes nothing. A run that
leaves a source out so (it has keys, none of them chosen: by default a
source with only `path`, `line` or `symbol`) says so once, one
`gen.sources_left_out` info for the run (whatever targets left sources
out), its last problem, after the generators' findings: it counts the
sources of the objects (an object's own, its fields', machines',
transitions' and expression rules', which every target with
`source_keys` writes; a context's, a requirement's, a term's and a
flow's are not counted), a source once however many targets left it
out, and names the
targets, saying they are left out by default (published documents carry
`ref` and `url` only) or, with a `source_keys` the file sets, which keys
it chose. It has no hint: whether to publish paths is the person's call.
A source with only a `note` is never counted. So a person who wrote
`path:` sources finds out why the API shows none. A source written with some of its keys
left out (a `path` beside a `ref`) is the setting doing its job and is
not counted, and a model with no sources says nothing. The runs that
generate report it (`gen all`, `gen TARGET`, `gen run`, `generate`);
`gen targets`, `gen trace`, `gen locate` and `gen check` do not.
TLA+ comments write every key (they stay beside the model). Text goes through the same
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
enable docs`), like `tla`, so no project's outputs (nor its `gen run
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
  one; each transition one edge, labelled as [Edge labels](#edge-labels)
  say), then a table of states (initial, terminal, description) and one of
  transitions (from, to, event, command, guard, effects, actions,
  description: [grouped](#grouped-transitions) when several share all but
  their from-state), whose sources follow it. The tables are the whole
  truth; the diagram is a picture of them.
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

### Empty columns

A table column is left out when its cell is empty on every row of the
table (the header, the separator and every row alike), so a page does not
print a column of blanks. The rule is the same for every table the target
writes, and the first column (what the row is) is never left out:

| Table | Columns (the first stays) | Can drop |
|---|---|---|
| the index's contexts | Context, Objects, Machines, Rules, Flows, Description | Description (the counts are written, `0` too) |
| a context's relations | Context, Kind, Role, Note | Kind, Role, Note |
| a context's objects | Object, Kind, Description | Description |
| fields | Field, Type, Required, Constraints, schema.org, Description | Required, Constraints, schema.org, Description (Type is always written) |
| states | State, Initial, Terminal, Description | Initial, Terminal, Description |
| transitions | From, To, Event, Command, Guard, Effects, Actions, Description | Event, Command, Guard, Effects, Actions, Description |
| rules | Rule, Severity, Enforcement, Expression, Message, Requirements, Cases | Expression, Message, Requirements, Cases (Severity and Enforcement are always written) |
| a flow's instances | Instance, Aggregate, Start, With, Shared | Aggregate, Start, With, Shared |
| a flow's steps | Step, Actor, Handled by, Event, Policy | Actor, Handled by, Event, Policy |
| a flow's interruptions | When, Event, Delivered to, Compensation | Event, Compensation (Delivered to is always written) |
| requirements | ID, Title, Status, External ID | Title, Status, External ID |

A table with no rows drops no column. "Empty" is the escaped cell being `""`: a cell that holds text, `0` or a
`no` is not empty (a flag column such as Required writes `yes` or nothing,
so it drops when no row says `yes`). A table has at least its first
column, so one with every other column empty is a one-column table. The
rule is applied where `docsPage.table` writes the table (one place, so no
table is forgotten and a new one inherits it), and a row's trace, and the
source lists after the table, are unchanged. The tables of a model that
fills every column are the same bytes as before.

### Grouped transitions

Transitions of a machine that differ only in their from-state are one row
of the transitions table: those with the same to-state, event, command,
guard, effects, actions, description **and sources**, compared field by
field and never as a joined string (a source is
written after the table, by transition, so grouping rows whose sources
differ would lose one).

The row's From cell lists the from-states in the
order the machine declares its states (a from-state it lacks, only in an
invalid model, last), joined by `, ` (each escaped), so two groups over
the same states read alike; the row
stands where its first member stands; a later member joins it, so
rows are in the order of their first members, and a group never changes
what a transition means (one transition per from-state, as before: only
the table is shorter). A transition with another to-state is another
row: `Undecided, Allowed, Denied` to `Allowed` is one row, while `Denied`
to `Undecided` with the same guard is a second. The "Transition sources"
list names a group by its row (`Undecided, Allowed, Denied → Allowed`,
each name cut as every label is, [Caps](#caps-on-a-page)). The trace of a
group's row is its first member; the other members have no line of their
own in the table (`gen locate` finds their diagram edges). The
transition caps count transitions, not rows.

The diagram does not group: Mermaid draws an edge from one state to one,
so a group is one edge per from-state, each traced to its transition and
each labelled as below, which is how the guard's repetition is removed
there: the label is chosen per edge by its length, not by the group.

### Edge labels

A transition's edge is labelled with its event (its command when it has no
event), then ` [guard]`, then ` / field = effect, …`, as before, **only
when the whole label is at most 80 bytes** after `oneLineText` (which shows U+00AD as `&shy;`) and before the entity escape. Past that the
label is the event (or command) alone, and the tables hold the guard and
the effects in full; a guarded transition then carries the fixed marker
`[guard]` after the name (`OrderRefunded [guard]`, written
`OrderRefunded #91;guard#93;`), so it does not read as unconditional. An
unguarded transition whose effects made the label long is the bare name.
No guard or effect text is ever cut, so no edge is cut inside a token or an
entity and none carries an ellipsis from a cut guard. What is cut is only
a name: an event or command name that itself passes 160 bytes is cut at a
character by `mmdText` (with its `…`), before the marker, which is added
whole. The same 160-byte cut applies to every other label (a state, a
participant, a message).

No lexing is needed: the choice is the length, so the output does not
depend on `internal/exprlex`. The escaping is unchanged and is not a defect
to remove: `&&` in a label is `#38;#38;` in the diagram's text, which
Mermaid decodes before it parses (so the picture reads `&&`); the earlier
`#38;#38;#8230;` was the cut's `…` (U+2026, `#8230;`) after a cut guard.
The `docs-diagrams` gate (Pele) renders the grouped-transitions fixture
(`withGroupedTransitions`): a guard over 80 bytes (the marker), a short
guard with `&&`, and a group of three from-states (three edges, one table
row).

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
| a Mermaid label (a state, an edge, a participant, a message, a note, an `opt` block) | `mmdText` | an allowlist: letters, digits, space and `_ . , ( ) ' + * / = ! ?` stay; every other character is a Mermaid entity code (`#62;` for `>`, `#35;` for `#`, `#59;` for `;`), so no label can end its line, start a comment (`%%`), an arrow (`-->`, `->>`), a block, a directive or HTML; cut at 160 bytes before escaping (an edge is not cut: [Edge labels](#edge-labels)) |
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
transition's row (a [group](#grouped-transitions)'s: its first member) to the transition, a state's row to the state, a step's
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
(the full tier's `docs-diagrams` gate, `skip (no node)` without node 22
or later) renders every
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

The `eval` target (off unless enabled) has its own page, [eval.md](eval.md):
[Rules for changing the target](eval.md#rules-for-changing-the-target),
its files and settings, its Go and TypeScript APIs, the document, what it
lowers exactly or refuses, how it is tested against DomainForge, its
[Standard Schema](eval.md#standard-schema) validators, and the contract
both runtimes implement, [Evaluating outside
DomainForge](eval.md#evaluating-outside-domainforge).

## Imports

What the targets do with names from a project's imports
([project-federation.md](project-federation.md)). A project
without `imports:` generates exactly the bytes it did before, in every
target (the manifest included).

- **Only this project is generated.** Imported elements appear only where
  this project names them; nothing of the imported project is regenerated
  or written. A real run, `gen run --check` and `gen check` refuse while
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
- The tla target (`tla.go` with `tla_domains.go` and `tla_machine.go`, `tla_flow.go` with `tla_flow_checks.go`, `tla_expr.go` with `tla_arith.go` and `tla_compare.go`, `tla_names.go`) writes modules line by line (`tlaModule`, each line with its `Source`), translating guards and rules from CEL's checked AST (`expr.Checker`, the environment `validate` uses, with macro calls recorded), never from text.
  Every name in a module goes through its used-set (`tlaNames`), seeded with TLA+'s keywords and standard operators and the generator's fixed names; a record domain is built at the end from the fields the translations read.
  A target that is off unless enabled, and is not (`Config.Idle`), is not generated by `gen targets`, `gen locate` or `project delete`, and `gen trace FILE` generates only the target that writes FILE (`Deps.generated` lets tests count it); the target must still stay total (no initial state, unknown states or events, a model with errors) and linear in the model.
  A new construct is translated only with a case in the differential module (`tla_diff_test.go`), which CEL itself decides.
- The eval target (`eval.go`, `eval_lower.go` with `eval_lower_comp.go`, `eval_machines.go`, `eval_flows.go`, `eval_zone.go`, `eval_ts.go`) lowers the model into one document and writes it with the two runtimes (`internal/gen/evalrt` and its `ts/`); its rules are [eval.md, Rules for changing the target](eval.md#rules-for-changing-the-target).
- The docs target (`docs.go`, its sequence diagrams in `docs_sequence.go`, its escapers in `docs_escape.go`) writes pages line by line through the emitter, each line with its `Source`; page names and anchors are planned first (`docs.plan`), so pages link to each other, and every model string goes through one escaper for its position. A new kind of text on a page takes one of those escapers, and `TestDocs_HostileText` sets it.
- One JSON Schema mapping (`schema.go`) serves both targets; they differ in how a schema names another (`refTo`). Documents are `Node` trees emitted by `node.go`, never through map iteration, so output is deterministic, and every line records its source element: that is the trace, recomputed by generating again.
- Generated bytes hold no build version (so `gen run --check` is stable across builds; [eval.md](eval.md#rules-for-changing-the-target) has the eval bundle's note). They hold no ULIDs, timestamps or build info: `examples/checkout/gen/` is committed and must regenerate byte for byte (`go test ./internal/gen -update` rewrites it; `scripts/checkout.sh` diffs it).
- A write refuses on any validation error (`gen.blocked`, exit 1), and replacing or removing a file the manifest does not vouch for needs `yes` (`confirm.required`). The manifest is untrusted input (it comes with a clone): entries are checked like outputs, and a run removes only files where its target writes now.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.
- Names (schemas, files, operationIds, paths) are allocated through one used-set per document; `Node.set` panics on a duplicate key (Generate turns it into exit 70): use `replace` to change a value on purpose.
- An aggregate root has three OpenAPI schemas: read (`Order`, responses, open unless `strict_responses`), write (`OrderInput`: no identity, no lifecycle field in actions mode) and merge patch (`OrderPatch`). The JSON Schema files are the read shape, closed.
- `gen:` is read by `model.Load` (strictly) and written only by `gen enable|disable` (`enabled`) and `gen set|unset` (`output`, `settings.<key>`; `gen_target_ops.go`), through `edit`.
  `renderProjectFile` diffs each `p.Gen` target against the file as decoded (`genEqual`, `syncGen`) and touches only the keys that differ: other keys keep their place and comments, a new key goes last, an emptied `settings:`, target entry or `gen:` goes, and a removed key's comments (and those under it, a trailing end-of-file comment included) move to a neighbour (`removePair`); any change re-encodes the file (indentation normalised, blank lines dropped, CRLF and a BOM normalised).
  Only a yes/no setting (`GenTarget.BoolKeys`, filled by the ops) is written as a YAML boolean.
  `verifyProject` reads every target back.
  `sameModel` cannot see `gen:`, so the ops set `changed` themselves (or when the write moved other files: pending normalisation).
  `gen set` checks a value with `gen.Target.Check` (what `Resolve` checks, and more: `Setting.Kind()` is bool, enum, string, url or path; 1 KiB, no control characters, BOM or bidi controls (`model.HiddenRune`; `Resolve` checks that only for `api_version`, through `checkText`), not empty; an output's names ≤ 255 bytes with no edge spaces, not inside a model file) and the files (`outputOnDisk`: no link on the way, no file where a directory goes), and refuses a change only for problems it adds: `Resolve`'s (overlapping outputs) and `targetPlans`' (shared with `gen targets`: resolve, generate, plan every target), so an accepted value never breaks `gen targets` and a hand-broken `gen:` can be repaired.
  `gen unset` takes any key the file sets under the target's `settings:`, and `settings.KEY` for one as written (the TUI's row id for a key named like another row).
  `gen settings` (`gen.Inspect`) reads every key with its problem without failing, for the TUI's Settings tab.
  `enabled` is not a `gen set` key.
  A run lists a manifest file of a target that ran, outside where its configured output writes now, as `stale` (one `gen.stale_output` per target): never written or removed; a one-off `--output` run's files are `one_off` in the manifest and are never stale, nor does such a run make the configured files stale.
  `gen set|unset` generate only for a real change that resolves (`genChangeProblems`; the "before" plan only when the change's plan fails); tests count generations (`Deps.generations`).
  A target's `settings:` over 64 keys is one problem; error messages echo at most 64 bytes of a value (`textsafe.Echo` with `gen.MaxEcho`).
  The TUI's `oneLine`/`clean` and the CLI's `printable` escape Cf characters.
- `task lint:openapi` runs Redocly (pinned) on the example's `openapi.yaml`; it needs the network, so it is a CI job, not part of `task check`. Rules turned off are in `scripts/redocly.yaml` with reasons.
