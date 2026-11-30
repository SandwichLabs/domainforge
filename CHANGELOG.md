# Changelog

Every change a user, a script or an agent can see: commands, flags, problem codes, the envelope, the project
format and generated output. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
DomainForge has had no release yet, so everything is under Unreleased. Before a release, names change
outright, with no aliases ([contract.md, Renamed codes](docs/contract.md#renamed-codes)).

## [Unreleased]

### Changed

Field formats are checked, on by default with no off switch, so a value that read as valid before can be refused
([project-behaviour.md, Formats](docs/project-behaviour.md#formats)):

- A value of a `uuid`, `uri` or `email` field, of a text field with `format: uuid`, `uri` or `email`, of a
  `list uuid` (each element) and of a `ref X` (X's identity format) must be valid in it: a UUID is 8-4-4-4-12
  hexadecimal digits, an email is the HTML standard's "valid email address" (at most 254 characters), a URI is an
  RFC 3986 `URI` with a scheme (at most 8192). Nothing is trimmed.
- A failure is a new field issue kind, `format` (`object check`, the evaluators, the playground, a flow instance's
  `with:` as `flow.with_value`, a literal effect as `machine.effect_type`); an `enum` value that is not valid in its
  field's format is a `rule.bad_constraint` warning.
- `validate` gives one new info problem, `model.format_unchecked`, per field whose `format` is a JSON Schema format
  not checked yet (`iri`, `json-pointer`, ...).
- Seven more formats are checked the same way, on a text field with that `format:` (never on a `date` or
  `datetime` typed field, which refuses a `format`): `date` (a real calendar day, years 0001 to 9999),
  `date-time` (RFC 3339 with `T` and an offset or `Z`: no space, no lower case, no `:60`, no zoneless time, as the
  `datetime` type's zoned text, at most 64 characters), `time` (`hh:mm:ss` with an offset or `Z`, at most 53),
  `ipv4` (no leading zeros), `ipv6` (RFC 4291, no zone), `hostname` (RFC 1123, no trailing dot, at most 253) and
  `uri-reference` (RFC 3986, at most 8192). The `rule.bad_constraint` warning for a type and a `format` that
  disagree now says "a value must be valid in both", and is not given when the `format` is a wider format than the
  type's (a `uri` field with `format: uri-reference`, a `uuid` with `format: hostname`).
- With `ids: ulid` or `opaque`, the generated schemas accept an id that `object check` now refuses on a `uuid`
  identity; keep `ids: model` for the two to agree.
- `rule test` on a field runs its format check; `validate` warns (`ddd.multiple_identity`) of an object with
  two or more `identity` fields (a `ref` uses the first).
- A model whose payloads, rule cases, `with:` values or fixtures use ids such as `o1` on a `uuid` field must change
  them.

Problem codes renamed outright, so an agent that branches on an old name must change:

| Old | New | Why |
|---|---|---|
| `import.not_zip`, `import.too_large`, `import.bad_name`, `import.bad_entry`, `import.duplicate`, `import.not_project`, `import.write_failed` (zip import) | `bundle.not_zip`, `bundle.too_large`, `bundle.bad_name`, `bundle.bad_entry`, `bundle.duplicate`, `bundle.not_project`, `bundle.write_failed` | `import.*` is federation's; `import.too_large` and `import.duplicate` meant both |
| `export.bad_name` (zip export) | `bundle.unexportable` | the zip's other side, beside `bundle.bad_name` |
| `tla.no_module` (`gen check --module` names none) | `tla.unknown_module` | `no_module` and `module_not_found` read alike |
| `tla.module_not_found` (an EXTENDS the checker cannot resolve) | `tla.extends_not_found` | the same |
| `project.locked` (a playground tab without the project's lock) | `project.read_only` | beside `projects.locked` (the list of projects' lock, which stays) |
| `tla.canceled` | `tla.cancelled` | one spelling |
| `model.invalid_name`, `model.invalid_type`, `meta.invalid_id` | `model.bad_name`, `model.bad_type`, `meta.bad_id` | `bad_` |

Commands, flags and help (the CLI):

- `machine simulate` takes `<machine>`, now required, and only a lifecycle's flags: a flow run is
  `flow simulate`. Its `--instance-object`, `--payload`, `--failure`, `--failure-payload`,
  `--interrupt-at`, `--expect`, `--held` and `--check` are gone from the CLI (they stay on the
  `machine_simulate` tool). `--flow`, `--instance`, `--interrupt` and `--interrupt-payload` stay.
- `-y` is the short of every `--yes`: `gen all`, `gen diff`, `gen <target>`, `project delete` and
  `project restore` gain it.
- Help: commands list their positional arguments (`Arguments:`), the common ones have
  `Examples:`, and booleans read `--dry-run`, not `--dry-run[=true|false]` (a patch boolean reads
  `--required[=false]`).
- A usage error's hint is the failing command's own `--help`, with the verb or flag probably meant
  (`unknown command "shwo" for "domainforge object" (did you mean show?)`, hint `domainforge
  object show --help`), no longer `domainforge --help`.
- A reference that names nothing hints its nearest existing parent (`domainforge context show
  Lending`), no longer `domainforge export`, and names the element of the kind asked probably
  meant (never an object for a flow).
- A flag renamed without an alias is suggested by its new name (`unknown flag: --object (did you
  mean --instance-payload?)`).
- `init` in an existing project hints `domainforge project show`; `object add` into a context that
  does not exist fails on the context first (`model.not_found`, exit 3, hint `domainforge context
  add …`), where it was the missing `--kind` (exit 2).
- "Analyze" is spelled as the command in `machine analyze`'s and the `machine` group's summaries.
- `rule.number_equality`'s hint names the field it compares (`domainforge object field edit
  Ordering.Order.total --type decimal`) where the comparison reads one by name, else
  `<Context.Object.field>`, no longer `CONTEXT.OBJECT.FIELD`.
- The `object add` hint for a missing `--kind` keeps every flag given.

### Added

- `rm` under every noun that lacked one: `machine rm`, `machine state rm`, `machine transition rm`,
  `rule rm`, `flow rm` and `flow step rm`, each the generic `rm` narrowed to its noun (CLI only).
- The MCP server sends `instructions` on initialize: the `model_get` → `model_apply` → `validate`
  → `generate` loop, a compact apply document, the reference grammar and how to read a hint.

### Removed

Renamed, with no alias:

| Old | New |
|---|---|
| `machine_simulate`'s `instance_object` | `instance_payload` |
| `flow simulate --object INSTANCE=PAYLOAD` | `--instance-payload` |
| `machine simulate --instance-object` (CLI) | `flow simulate --instance-payload` |

MCP tool list, slimmed for small models (the tool count stays 22):

- `version`, `db_status`, `db_pull`, `embed_status`, `embed_pull` and `model_fmt` list no output
  schema; their structured content is unchanged.
- Property descriptions no longer name CLI flags or say "repeat the flag", and the old names
  `strict` and `check_unchanged` are not in the input schemas.
- Every output schema is cut below two levels under `data` (a cut part is `{"description": …}`),
  and a test caps the tool list's bytes.

Commands, MCP inputs and output fields renamed outright (cleanup 4, S6), with no aliases: a script
or an agent that uses an old name must change.

| Old | New | Where | Why |
|---|---|---|---|
| `gen diff` (operation `gen.diff`) | `gen run` (`gen.run`); the MCP tool stays `generate` | CLI | a "diff" that wrote; the command and the tool now read as one thing |
| `gen diff --dry-run=false`, `generate`'s `dry_run: false` | `gen run --write`, `generate`'s `write: true` | CLI, MCP | a dry run by default, said as a positive flag; `dry_run` is gone from `generate` |
| `object field mv` (`object.field.mv`) | `object field reorder` (`object.field.reorder`) | CLI | it reorders within an object; `object mv` (to another context) is a move and stays |
| `rule check` (`rule.check`) | `rule typecheck` (`rule.typecheck`), without `--expr` | CLI | `check` names gates ([contract.md, Checks](docs/contract.md#checks)); this one type-checks |
| `rule report [--rule R] [--object O] [--context C] [--check]` | `rule test [R] [--object O] [--context C] --report`; without `--report`, the gate | CLI, MCP (`rule_test` gains `report`, `object`, `context`) | one command runs cases; the flag picks the polarity |
| `rule.unchecked` for rule cases a budget did not reach | `rule.not_run` | problem code | `unchecked` keeps one meaning per place: the result (an absent field), `machine.rule_unchecked`, and `rule.unchecked` for expressions that could not be checked at all |
| `unchecked` (`rule report`'s, its rules', `rule test`'s) | `not_run`; `validate`'s data gains `not_run` | output field | the same |
| `rule.unchecked` (exit 70) when the expression checker does not build in a rule command | `internal` (exit 70) | problem code | a bug, not a finding |

Exit codes follow one polarity rule ([contract.md, Checks](docs/contract.md#checks)): a command whose last word is
`test`, `check` or `validate` is a gate (exit 1 when what it checks fails; `--report` for exit 0),
and every other command that reports a verdict exits 0 unless `--check`. No old name is kept.

- `validate` fails on a stale import pin too (it was a warning unless `--check`); `validate
  --report` exits 0 with `data.errors` and the problems. `--check` and `--strict` are gone.
- `apply --check-unchanged` is gone: `apply --check`.
- `object check` is a gate: exit 1 when the state is not a valid instance. `--report` gives the old
  exit 0; `object check --check` is gone.
- `rule typecheck --check` is new: exit 1 when the expression does not type-check.
- `rule test RULE --payload P` without `--expect` is an evaluation: exit 0 with its result, `error`
  included (it was exit 1 when the payload could not be evaluated).
- A failed `validate` prints its report (`Failed: N files checked, …`) on stdout, as every failed
  gate does, and so does a failed `rule test RULE` (its cases' results, traced or not).
- `object check --report`'s problems are its findings (`object.bad_field`, `object.rule_failed`),
  as the gate's are; they were `[]` beside `data.ok: false`.
- Over MCP, `generate` with `dry_run` and `validate` with `check` (any value) fail with an envelope,
  `model.bad_value` naming `write` and `report`, instead of the SDK's "unexpected additional
  properties" ([contract.md, Gone inputs](docs/contract.md#gone-inputs)); they never act.
- `model_rm`, `model_rename`, `schema_map` and `schema_unmap` advertise no output schema (their
  structured content is unchanged).
- The TUI's and the playground's header count `validate --report`'s problems: a stale import pin
  is a warning there, not the gate's error.

Output:

- A `date` field's value is written `YYYY-MM-DD` (`2026-03-02`), not `2026-03-02T00:00:00Z`, in
  text and JSON: `machine simulate`'s and `flow simulate`'s objects and changes, traces, and the
  `eval` target's Go and TypeScript runtimes (`simulate`, `step`, `runFlow`). A `datetime` stays
  RFC 3339. Input is unchanged: a date is still read in any of the three payload shapes
  ([contract.md, Dates and other values](docs/contract.md#dates-and-other-values)).
- Text mode prints a layout for every command; the YAML dump of `data` is gone from `context show`,
  `object show`, `term show`, `req show`, `machine show`, `flow show`, `rule show`, `object check`,
  `machine analyze`, `rule typecheck`, `rule scaffold`, `rule test --report`, `source list`, `import
  list`, `gen locate`, `gen settings`, `db status`, `db pull`, `embed status` and `embed pull`
  ([contract.md, Text output](docs/contract.md#text-output)). `--json` and `-o yaml` are unchanged.
  With `--verbose` the text drops nothing: descriptions (fields, states, transitions), a
  transition's command and actions, a flow step's instances, holds, releases, policy and failures,
  an import's namespace and fingerprint, a database's path; a test holds every field to it.
