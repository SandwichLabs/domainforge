# Changelog

Every change a user, a script or an agent can see: commands, flags, problem codes, the envelope, the project
format and generated output. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
DomainForge has had no release yet, so everything is under Unreleased. Before a release, names change
outright, with no aliases ([contract.md, Renamed codes](docs/contract.md#renamed-codes)).

## [Unreleased]

### Changed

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
