# CLI and MCP contract

This is the stable contract agents and scripts depend on. `internal/contract`
implements it; change the two together, and treat any change here as a
breaking change unless it only adds fields.

## Output

`--json` (an alias for `-o json`), `-o yaml`, or `DOMAINFORGE_OUTPUT=json`
selects machine output. Every command then writes exactly one envelope to
stdout. Logs and progress always go to stderr.

```json
{
  "ok": true,
  "data": { "version": "v0.1.0", "commit": "abcdef123456", "date": "…", "go_version": "go1.27.4", "platform": "linux/amd64" },
  "problems": [],
  "next": []
}
```

| Field | Type | Rule |
|---|---|---|
| `ok` | bool | `true` when the operation succeeded |
| `data` | object or `null` | The operation's result. `null` exactly when `ok` is `false` |
| `problems` | array, never `null` | Errors when `ok` is false; warnings may accompany a success. A write (`apply`, `fmt`) that succeeds may also carry semantic model errors: see [project-format.md](project-format.md#validate) |
| `next` | array of strings, never `null` | Likely follow-up commands, e.g. `domainforge schema show schema:Order` |

Errors that happen before an operation runs (an unknown command, a bad flag)
still produce an envelope when machine output was requested on the command
line or in the environment.

In text mode (the default) `data` is printed for humans on stdout and
problems on stderr; `--quiet` hides warnings but never errors.

## Problems

```json
{ "code": "db.unavailable", "severity": "error",
  "message": "the schema.org database is not installed",
  "location": "contexts/ordering/objects/order.yaml",
  "hint": "domainforge db pull" }
```

| Field | Rule |
|---|---|
| `code` | Stable, dot-separated, lower snake case. Agents branch on this, never on `message` |
| `severity` | `error`, `warning` or `info` |
| `message` | Human-readable; may change between releases |
| `location` | Optional: a project file path, with `:line` when known, then the element in parentheses: `contexts/ordering/objects/order.yaml:10 (Order.customer)` |
| `hint` | Optional: the exact command that fixes the problem |
| `uri` | Optional: the meta URI of the model element the problem is about (`df://com.example.checkout/ordering/Order#01JD…`); its fragment finds the element whatever its file and line are now |
| `field` | Optional: which part of the element the problem is about, as a `/`-separated path within it, where one element can have the problem in more than one place. Today only a flow step's object references set it: `aggregate`, `event`, or `failures/<i>/event` (the failure's 0-based position in the step) on `flow.unknown_object` and `flow.wrong_kind` |

Codes in use:

| Area | Codes |
|---|---|
| General | `usage`, `internal`, `config.invalid` (exit 2; hint `domainforge config path`), `project.not_found`, `project.unavailable` (no project storage on this platform), `offline`, `file.not_found` (exit 3), `file.unreadable` (exit 4): a file named by `-f` |
| Schema | `schema.bad_id`, `schema.not_found`, `schema.search.empty_query`, `schema.search.bad_limit`, `schema.search.bad_mode`, `schema.search.bad_scope`, `schema.search.conflict` (a query prefix and an option disagree), `schema.tree.bad_depth` |
| Search warnings | `search.semantic_disabled`: hybrid search fell back to keyword; `hint` says how to fix it. `search.pending_hidden` (info): pending terms were left out that would rank in the top results (or whose label is the query); the message gives the count (and the ids, up to three), `hint` adds `--pending` |
| Database | `db.unavailable`, `db.no_source`, `db.invalid`, `db.bad_manifest`, `db.version_not_found` |
| Embedding | `embed.unavailable` (no server, or it failed), `embed.model_mismatch` (its vectors fail the parity check), `embed.bad_url` (embed.url is not an http(s) URL, or a key would go over plain http to another host) |
| Downloads | `download.failed`, `download.checksum` |
| Project model | `model.*`, `ddd.*`, `glossary.*`, `req.*`, `meta.*`, `machine.*`, `rule.*`, `flow.*` and `apply.*`, plus `project.unreadable` and `project.write_failed`: listed in [project-format.md](project-format.md#validate) |
| Machines, rules, flows | `model.bad_payload` (exit 2: a `--payload`, `--object` or `--event Name=…` payload that does not read, or is not a mapping), `model.too_large` (exit 2: a payload over 64 KiB, 1024 items in a list or mapping, or 32 levels; a simulation of more than 1000 events or ten seconds), `model.unknown_payload_key` (a warning: a payload key the object does not declare), `model.exists` (exit 5 from `rule add`, exit 1 from `apply`: a rule ID another object has), `rule.type_error` and `rule.test_failed` (exit 1 from `rule test`: the expression does not type-check or uses `replace`, `join`, `format` or `lists.range`; or a case is not what it expects, or a payload cannot be evaluated; data is null, the problems say which), `rule.type_error` from `rule check` (exit 0: a check reports, it does not fail; `data.valid` is false and `data.issues` lists each problem with its 1-based line and column, one error problem per issue; an expression over 4 KiB is `model.too_large`, exit 2, as is a guard over 4 KiB given to `machine transition add` or `edit`), `rule.test_failed`, `rule.type_error` and `rule.unchecked` from `rule report` (exit 0: it reports every case's result as data, `data.rules[].results` per case with its CEL error, one error problem per failing case and per type issue, a warning counting the cases its 30-second budget did not reach; a rule in prose only is `model.bad_value`, exit 2), `rule scaffold` (read-only; integer samples stay within ±2^53, with a note when bounds lie beyond it, and notes for a min above the max, a min_length over 4096 and an enum with no value of the field's type: `data.valid` and `data.invalid` samples, each with `result` pass, fail or error from the rule as it stands, `violates` naming the one constraint or required field the invalid one breaks; `invalid` is absent and `notes` says why when nothing is required or constrained; a rule that does not type-check is `rule.type_error`, exit 1; a sample over the payload limits `model.too_large`, exit 2), `rule link` and `rule unlink` (add or remove one requirement link of a rule; `model.not_found`, exit 3, for an unknown requirement or a link that is not there; `rule unlink` removes a link as written without resolving it, so a link to a requirement that is gone can be removed), `rule report` with more than one of `--rule`, `--object` and `--context` (`model.bad_value`, exit 2), `rule case add` and `rule case edit --name` with a name that is all digits (`model.invalid_name`, exit 2: a number names a case by its position), `rule case add --case` (several cases in one write, all or none; at most 64, `model.too_large`, exit 2), the event a transition or a flow step names (`machine transition add|edit --event`, `flow step add|edit --event`, `flow failure add --event`, `rule check --event … --new-event`): `machine.bad_event` (exit 2: neither an identifier nor `Context.Event`), `machine.unknown_event` (exit 1: a context that does not exist, a qualified name that names nothing, or for a flow any name that names nothing; a transition creates a new bare name as an event object) and `machine.not_an_event` (exit 1: an object that is not an event); these refuse the write (nothing is written), while `validate` keeps reporting hand-written files as before; an `apply` document, `init --template` and `project duplicate` refuse only `machine.bad_event` (at its `document:line`) and report the other two with `ok: true`, never creating an event (project-format.md, apply and export), `machine.event_rejected`, `machine.event_unknown` and `machine.event_blocked` (info from `machine simulate`: an event no transition takes from the state; one that is no event object and fires nothing; one whose guards all fail or one of which cannot be evaluated). From `validate`: `machine.*`, `rule.*` and `flow.*`, listed in [project-format.md](project-format.md#validate); `rule.unchecked` (a warning) also counts the rule cases a validation did not run because its 30-second budget ran out, instead of failing them |
| init | `project.exists` (exit 5), `project.bad_name`, `init.bad_template` (the message lists the templates), `project.bad_namespace`, `project.bad_version` (exit 2; the same codes and checks as `project edit` and `duplicate`: a name that is empty, has control characters or line breaks, or is over 128 bytes), `init.default_namespace` (info), `projects.unreadable` (warning: the project was written but not added to the list of projects) |
| Projects (CLI only) | `projects.unavailable` (exit 4: no list of projects here, the browser), `projects.unreadable` (warning on `project list`: the list file does not read, so it reads as empty; an error, exit 4 or 5, when it cannot be written or is a symbolic link), `projects.not_registered` (exit 3: `archive`/`unarchive` of a directory not in the list), `project.not_found` (exit 3: the directory does not open), `project.bad_dir` (exit 2), `project.exists` (exit 5: `duplicate` into a directory with a project), `project.bad_name`, `project.bad_namespace`, `project.bad_version` (exit 2, as for init), `model.nothing_to_change` (exit 2: `edit` with nothing given), `confirm.required` and `project.confirm_name` (exit 2: `delete` without `--yes`, or with a `--confirm-name` that is not the project's name), `project.foreign_files` and `project.linked_files` (exit 5: `delete` found files DomainForge did not write in `contexts/` or `gen/`, or a symbolic link among the project's paths; each is listed and nothing is removed), `project.changed_files` (exit 5: `delete` found a generated file edited since), `project.changed_since_dry_run` (exit 5: `delete --expect` with files that changed since the dry run), `project.not_removed` (exit 4: `delete` could not remove a file; run it again), `project.nested` (exit 2: `duplicate` into or around its source), `projects.newer_version` (warning on `list`; exit 5 on a change: the list was written by a newer DomainForge), `projects.locked` (exit 4: another process held the list's lock) |
| apply | `apply.no_document`, `apply.too_large` (exit 2), `apply.not_in_document` and `apply.id_in_use` (warnings) |
| project restore | `project.bad_restore` (exit 2: the document does not read), `model.invalid` (exit 2: a path that is not a model file, or one named twice), `model.conflict` (exit 5: a file does not hold the bytes the document says it holds now, or the restored files would not load or would gain a structural problem; nothing is written), `confirm.required` (exit 2: without `--yes`) |
| Edits (CRUD) | `model.not_found` (exit 3: a reference names nothing), `model.ambiguous` (exit 2: it names several; the message lists them, the hint says how to narrow it), `model.exists` (exit 5: an add of an element that is there; `--if-not-exists` accepts it), `model.duplicate_name` (exit 5 from a rename or move onto a taken name; exit 1 from `apply`), `confirm.required` (exit 2: a removal without `yes`; see below), `model.bad_reference`, `model.bad_value`, `model.nothing_to_change`, `model.invalid_type` (exit 2: bad arguments) |
| Mappings | `schema.wrong_kind` (exit 2: a property for an object, a type for a field), `schema.not_found` (exit 3), `model.schema_unchecked` (a warning: mapped with no database to check against), `schema.out_of_domain` (a warning, also from `validate`: a field's property is not defined on its object's type or any supertype) |
| Config | `config.unknown_key`, `config.invalid` (exit 2: `config set` refuses a value `config.Load` would, an `embed.url` that is not an http(s) URL with a host, an `embed.api_key_env` that is not a variable name, and a file it cannot edit safely), `config.unsupported_file` (exit 2: the user file is not `.yaml`/`.yml`), `config.unavailable` (exit 4: no config files on this platform, the browser), `config.unreadable`, `config.write_failed` (exit 4), `config.overridden` (a warning from `config set`: an environment variable or the project file outranks the user file for that key) |
| Agents | `agent.unknown_operation` (exit 3: `agent describe --op` names nothing), `agent.bad_markers` (exit 5: a file has the `domainforge:begin`/`end` marker lines other than once each, in order), `agent.not_text` (exit 5: the file is not UTF-8 text, e.g. UTF-16) |
| Generation | `gen.blocked` (exit 1: the model has errors, so a run that writes generates nothing; a warning on a dry run), `gen.bad_config`, `gen.unknown_target` (exit 2: a `gen:` entry in `domainforge.yaml`, `--set` or `--output` that is not valid, located at the target's line), `gen.overwrites_edit` and `gen.not_generated` (warnings: a generated file edited by hand, or a file at a generated path the generators did not write; replacing or removing either needs `yes`, else `confirm.required`, exit 2), `gen.bad_manifest` (warning: `gen/.manifest` does not read), `gen.stale_output` (info: a file the manifest lists for a target that ran, outside where it writes now, as after its output moved: status `stale`, never written or removed; remove it by hand), `gen.disabled` (info: `gen all` skipped a disabled target), `gen.not_found` (exit 3: `gen trace` of a file no target generates), `gen.bad_location` (exit 2: not `FILE[:LINE\|#POINTER]`, or past the end), `gen.trace_stale` (warning: the file on disk is not what the model generates now). `gen enable` and `gen disable` (CLI only) set `gen.<target>.enabled` in `domainforge.yaml` through the edit path, so they report `action` (`unchanged` when the target already is so) and dry-run like any edit; `gen set TARGET KEY VALUE` and `gen unset TARGET KEY` (CLI only, the same way; `element_ref.kind` is `setting`, its label `setting TARGET.KEY`) set or remove `gen.<target>.output` (key `output`) or `gen.<target>.settings.<key>`: an unknown target is `gen.unknown_target`, a key the target does not declare (`gen unset` also takes any key the file sets under the target's `settings`, to remove it, and `settings.KEY` for that key as written, whatever it is), `enabled` (hint: `gen enable\|disable`), an empty value (hint: `gen unset`), control characters, Unicode format characters (Cf: a byte order mark, bidirectional controls, zero-width characters) or invalid UTF-8, a value not in the setting's list, not `true`/`false` for a yes/no, a URL with spaces, an output outside the project, over or inside a model file, with a name over 255 bytes or starting or ending with a space, through a symbolic link, inside a file, or a file where a directory goes (or the reverse), or a change after which `gen:` would not resolve (overlapping outputs) or `gen targets` would fail is `gen.bad_config`, a value over 1 KiB `model.too_large` (all exit 2); problems the `gen:` section already had are not refused, so a hand edit can be repaired; a set or unset that leaves `gen:` as it was but writes the project's pending normalisation (a hand rename) reports `updated` with the files (the text output's headline: "Normalised N files; setting T.K unchanged."). Text output and the TUI show Cf characters from hand-written files escaped (`\u202e`). `gen targets` also lists `generated`: every file `gen/.manifest` lists, and the manifest. `gen settings` (CLI only, read-only) lists each target's keys as the file sets them (the default otherwise) with `kind`, `values`, `doc`, `declared` (false for a key the target does not have) and each key's `problem`, and the problems `gen targets` would fail with as data (exit 0), so a `gen:` section that does not resolve can be shown and repaired. `gen locate ELEMENT` (CLI only, read-only) is `gen trace` the other way round: every run of generated lines whose source is the element or an element inside it (`direct: false`, a field of the object), by file then line. Findings, what a target cannot express natively: `gen.rule_extension`, `gen.rule_docs` (info), `gen.unresolved_type`, `gen.no_identity`, `gen.constraint_dropped`, `gen.pattern_dialect`, `gen.lifecycle_unbound`, `gen.unknown_event`, `gen.renamed_operation` (an operationId or path another operation has; this one gets a longer name), `gen.patch_transition` (with `transitions: patch`, a guard or an event payload a PATCH cannot carry) (warnings). `generate`'s diffs are capped: none for a new file, at most 8 KiB per file (`truncated: true`). See [project-format.md](project-format.md#generation) |
| Edit info | `model.pending_fmt` (info: other files await `fmt`; the edit left them alone), `model.normalised` (info: the edit also wrote pending layout changes, listed) |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | The model has validation errors |
| 2 | Usage error: unknown command, bad flag or argument, invalid config value |
| 3 | Not found: project, object or schema term |
| 4 | The schema database or the embedding model is unavailable |
| 5 | Conflict with existing state |
| 70 | Internal error: a bug in DomainForge. Outside the 0–5 domain codes; report it |

## MCP

`domainforge mcp` serves the same operations over stdio. Each tool's structured
content is the same envelope the CLI prints with `--json`, and the tool result
has `isError: true` exactly when `ok` is false. A parity test
(`internal/cli/parity_test.go`) runs every case through both and compares the
JSON.

One gap: when the MCP SDK rejects arguments before DomainForge sees them (a
missing required argument, an unknown property), the tool result is a
plain-text error with no envelope.

Each tool's annotations carry `readOnlyHint`. `destructiveHint` is set
(true) only on removals: `model_rm`, and `generate`, whose writes remove
the generated files the model no longer makes and, with `yes`, replace
files edited by hand. Other writes leave it unset, since `apply`, `rename`,
`fmt` and the rest change what is there and are not promised to be
additive.

Tools today (22; the plan keeps the list to about 20, and phase 5 adds its
two): `version`,
`schema_search`, `schema_show`, `schema_tree`, `db_status`, `db_pull`,
`embed_status`, `embed_pull`, `project_init`, `validate`, `model_get` (CLI
`export`), `model_apply` (CLI `apply`), `model_fmt` (CLI `fmt`), `model_rm`
(CLI `rm`), `model_rename` (CLI `rename`), `schema_map`, `schema_unmap`,
`schema_suggest`, `rule_test` (CLI `rule test`) and `machine_simulate` (CLI
`machine simulate`), `generate` (CLI `gen diff`) and `trace` (CLI `gen
trace`). `rule_test` and `machine_simulate` are read-only and exist because
an agent cannot run a rule's cases on a payload of its choosing, or step a
lifecycle through events, with the others; machines, rules and flows
themselves are added and changed through `model_apply`. `generate` is a
dry run (every file's diff) unless `dry_run` is `false`, and takes the
`targets` to run (default every enabled one); `trace` takes a `location`
(`gen/openapi.yaml:42`, `gen/schemas/Order.json#/properties/total`) and
returns the model element it comes from, then each enclosing one, with the
project file and line that hold each. The CLI's `gen openapi`, `gen
jsonschema`, `gen all` (which write by default) and `gen targets` are CLI
only.

The fine-grained edit commands (`context …`, `object …`, `object field …`,
`term …`, `req …`, `machine …`, `flow …`, `rule …` but `rule test` and
`machine simulate`) are CLI only. Agents add and change elements with
`model_apply` (a partial document is a patch), read with `model_get`, and
use `model_rm` and `model_rename` for what `apply` cannot do: both take any
element by reference (`Context`, `Context.Object`, `Context.Object.field`, a
term, `REQ-nnn`, `From -> To` for a relation, `Context.Object#machine`,
`…#machine/State`, `…#machine/From:Event:To`, `R-nnn`, `Context.Flow`,
`Context.Flow/Command`, or a meta URI as problems carry it in `uri`; see
[project-format.md](project-format.md#identity-uris-and-references)), with an optional `kind`
to narrow an ambiguous one.
`model_rename` to `Context.Name` moves an object to another context.

An input the CLI reads from a file is a string argument over MCP: `apply
-f FILE` (or `-f -` for stdin) is `model_apply` with the file's text in
`document`. Paths are the CLI's business; MCP clients never pass one.

## Agents

`agent describe` (CLI only) returns the catalog of every operation, generated
by `tools/opgen` from `core.Operations()` into
`internal/core/zz_catalog_gen.json`, so it cannot drift from the commands:

| Field | Meaning |
|---|---|
| `operations[]` | `name`, `command` (CLI path), `usage`, `tool` (MCP tool name, `null` when CLI only), `summary`, `read_only`, `destructive` (needs `--yes`), `args` and `flags` (each with the input `property` it sets; `file` flags take a path or `-`, while MCP takes the content), `input_schema` (the JSON Schema MCP serves), `output_type` |
| `schemas` | each output type's JSON Schema, of the envelope's `data`, keyed by `output_type` |
| `global_flags`, `exit_codes`, `envelope` | the flags every command takes, the exit-code table below, and the envelope rules |

`--op` narrows it to one operation, given by dotted name (`object.add`),
command path (`object add` or `domainforge object add`) or tool
(`model_apply`). A test compares every input and
output schema with what the MCP server lists.

`agent init` writes guidance for coding agents into `AGENTS.md` in the
project directory, between `<!-- domainforge:begin -->` and `<!--
domainforge:end -->`: it creates the file, appends the section to a file
without markers, or replaces only the marked section, keeping every other
byte (CRLF files get CRLF). A marker counts only on a line of its own,
outside fenced code blocks. Files that are not UTF-8 text are refused.
`--skill` also writes `.claude/skills/domainforge/SKILL.md` the same way,
adding the skill frontmatter to an existing file that lacks it. The content has no
version or date, so a second run is `action: unchanged`. `data.mcp` holds
MCP client snippets (`claude mcp add domainforge -- domainforge mcp`, an
`mcpServers` block, VS Code, Codex); they are not written anywhere.
`--dry-run` shows the diff.

## Configuration commands

`config get KEY`, `config list`, `config set KEY VALUE` and `config path`
(CLI only) work on the user config file: `--config`, else
`$DOMAINFORGE_CONFIG`, else `~/.config/domainforge/config.yaml`.

- `get` and `list` give each key's resolved `value` and its `source`:
  `flag`, `env`, `project`, `user` or `default`, resolved the way every
  command resolves them (values decoded as loading decodes them: `1` is
  `true`). `embed.url` shows only its scheme and host, `db.url` drops user
  info and query, here and in download messages. A value loading would
  refuse is a `config.invalid` warning located at its file, variable or
  flag.
- `set` validates the value as loading would (unknown keys and bad values
  are exit 2), then writes the user file, creating it (mode 0600) and its
  default directory if missing (the directory of a `--config` or
  `DOMAINFORGE_CONFIG` path must exist). Other keys, comments, a byte-order
  mark and CRLF line endings are kept; the file is re-encoded with
  two-space indentation, and a flat dotted key (`embed.url:` at the top) is
  set where it is. It edits YAML only, and refuses a file with several
  documents or duplicate keys, or one where the new value would not take
  effect. Setting the current value writes
  nothing (`action: unchanged`); `--dry-run` writes nothing. There are no
  secret keys: API keys stay in the variable `embed.api_key_env` names.
- `path` gives the user file (and how it was chosen), the project's
  `domainforge.yaml`, and whether each exists.

A config file that does not load stops every other command with
`config.invalid`, whose hint is `domainforge config path`; the config
commands (all four) still run and report the error as a warning, so `config
set` can repair it. A bad flag or environment variable is still a usage
error (exit 2) for them too.

## Edits

The edit commands share one write path (`internal/core/edit.go`), so they
behave alike:

- **`--dry-run`** (`dry_run`) returns the same data, with unified diffs,
  and writes nothing.
- **An edit writes only the files its own change touches** when what else
  is pending is content only. The project is first normalised in memory
  (identities for elements without one, meta URIs refreshed) and planned.
  If that plan only updates files in place, each file keeping its element
  (a comment written by hand, a field with no identity yet, a reference to
  an element renamed by hand whose file was renamed too), only files whose outcome differs between it
  and the plan after the change are written (and any file that newly
  writes an identity a written file refers to); the rest is left for `fmt`
  and reported once as `model.pending_fmt` (info, hint `domainforge fmt`).
  If it creates, deletes or moves a file, or moves an identity between
  files (a rename or swap by hand, a copied or added file), the edit writes
  the whole normalisation with its change, as `fmt` would, and reports
  `model.normalised` (info) listing the extra files. If the project has a
  structural problem (a reserved or invalid name, two files for one name),
  the edit that fixes it writes the whole changed model, gated as usual on
  the result; an unrelated edit is refused until it is fixed.
  Stale names in references are left for `fmt` either way.
- **Safety net.** Before writing, an edit loads its planned result in
  memory. It is refused with `model.conflict` (exit 5, hint `domainforge
  fmt`) and nothing is written if an element the files held would be lost
  though the change kept it, an element the change removed would remain, or
  the files would gain a structural problem (a duplicate name or identity,
  a file that does not read) they do not have now. `apply` and `fmt` get
  the same check without the removal case: no element on disk may
  disappear and no structural problem may appear.
- **`action`** says whether the change altered the model: `unchanged` when
  it did not (an add with `--if-not-exists` of an existing element, an edit
  to the current values), whatever else is pending.
- **Gating.** A change that would leave a structural error is refused
  (exit 1, every problem listed); semantic problems (an unknown type, say)
  come back with `ok: true`, as for `apply`. A conflict with the disk
  (`model.conflict`, exit 5) is found before any confirmation.
- **Problems are what the change introduces**: those validation finds after
  it, on the normalised project, that it did not find before, matched by
  code, element URI and message. For a rename or move, the renamed
  element's old and new names are blanked out of messages before matching,
  so a problem that only changes its wording is not new; problems about
  its name itself (`glossary.*`, `model.invalid_name`) are always reported.
  `validate` reports everything; `totals` counts it (below). `apply` and
  `fmt` go through the same path without normalising first, write every
  file that differs and report every problem, as before.
- **Confirmation.** Removals (`rm`, `context rm`, `object rm`, `object
  field rm`, `term rm`, `req rm`) need `yes` (`--yes`). Without it nothing
  is written, and the error (exit 2) is a `confirm.required` problem
  followed by every problem the removal would leave, so an agent can see
  what breaks before confirming; its hint is the command with `--yes`. A
  dry run needs no `yes`, nor does removing a relation (`rm 'A -> B'`,
  `context unrelate`) or a link (`req unlink`): nothing refers to those. On
  a terminal (stdin and stderr), without `--no-input` and in text mode, the
  CLI asks instead: what needs confirming in a few words, what it would
  break, then `Go ahead? [y/N]`. `project delete` is never asked: it needs
  the name typed too (`--confirm-name`). Messages name no CLI flags; the
  text renderer appends the flags that confirm to a `confirm.required`
  message, keyed on the code and the command's input: `(--yes)`, or
  `(--yes --confirm-name NAME)` for `project delete`.
- **Idempotency.** Adds fail with `model.exists` (exit 5) unless
  `--if-not-exists`, which then changes nothing (`action: unchanged`). A
  context or object whose name differs only in case or underscores
  (`Order_Line`, `orderline`) counts as the same. Linking, relating,
  mapping and editing to the current values change nothing too.
- **The result** (`EditOut`) has the `action` (`created`, `updated`,
  `renamed`, `moved`, `removed`, `unchanged`), the `element` as it is named
  now and its `uri`, with `element_ref` (`kind`, `label`, `uri`, `paths`:
  the files that hold it) for programs; `also` and `also_refs`: elements
  removed with it (a context's objects and flows, a machine's states and
  transitions, a flow's steps, a requirement's links) and
  references it broke (`rm`) or rewrote (`rename`, `object mv`); each
  `also_refs` entry says which in `relation`: `removed`, `broken` (kept,
  now pointing at a missing element), `rewritten`, `created` (a
  transition's new event), `changed` (another state no longer initial),
  `linked` or `unlinked` (`req link`, `req unlink`, `rule link`, `rule
  unlink`); text output prints it
  after the element, `also object Payments.Payment (removed)`; `files`;
  and `totals` (`errors`, `warnings`, `info`): every problem in the model
  after the write, so a front end can update its summary without
  validating again. They count the model as written plus the pending
  normalisation (identities, refreshed URIs); when `model.pending_fmt` is
  reported, `validate` on the files may differ by the `meta.*` warnings
  that normalisation would clear.
- **Reads and downloads.** Edits, `schema map` and `validate` never
  download the schema database: they check through the installed one or
  report `model.schema_unchecked`. `schema search` and `schema suggest`
  may install it first when `db.auto_pull` and `db.url` are set, as the
  first search always could.
- **`context edit`** changes a context's description (`--description`;
  empty clears). **`object show --source`** (`source`) also returns the
  object's file as it is on disk, for front ends that show it (an
  unreadable file is `file.unreadable`, exit 4). **`term list --usage`**
  adds `usage`: per term, in glossary order, the objects and fields named
  like it or a synonym (`used_by`) and like a forbidden word
  (`forbidden_uses`), in one read (`term show` per term gives the same).
- **References** by meta URI must carry the project's namespace and the
  path shape of the element's kind (`df://ns/ctx`, `/ctx/Object`,
  `/ctx/Object/field`, `/glossary/Term`, `/requirements/REQ-nnn`); others
  are `model.not_found`.

## TUI

The TUI (`domainforge tui`, native only) is a front end like the CLI: it
runs the operations in process with the same `Deps`, so it reports the
same problems and writes through the same edit path. It has no output of
its own. Its command log shows each change as the command line that does
the same, rendered from the operation's input by `internal/cliform`
(generated by `tools/opgen`); a test parses every operation's rendering
with the real command tree and checks it yields the same input. Without a
terminal (stdin and stdout) `tui` fails with `tui.no_terminal` (exit 2). The
command log adds `--project <dir>` when the TUI was opened on a directory
other than the current one. Quitting (q, ctrl+c, SIGINT, SIGTERM, SIGHUP)
waits for a write in flight; a second request does not. Reads it starts
for you are logged too: a search (refined as you type, it replaces the
previous search line), and `schema suggest` when the mapping view opens.
Its searches never pass `--for`, so they read the database only and a
write never waits for one.
The Schema workspace runs `db status` before any search, show, tree or
suggest and, with no database installed, shows `domainforge db pull`
instead of searching: it never downloads one (even with `db.auto_pull`).
The Generate workspace runs `gen all --dry-run` (a read: it never holds
input) when shown and again after any change; writing is `gen all` or `gen
<target>`, `--yes` only after a confirm that lists the hand-edited files;
committing is `git add -- FILES && git commit -m MSG -- FILES` of exactly
the generated files git reports changed (the manifest's files, the
manifest, and anything a write removed), with `--literal-pathspecs`; the
commit gets the terminal (hooks, a signing pinentry), and is never pushed.
Outside a repository it is off. A write refuses when the model or the
generated files changed since the dry run shown, and the dry run runs
again for review.
The Flows workspace reads state machines and flows from the snapshot
(`export`); its Analysis tab runs `machine analyze`, its Source tab
`object show --source`, and its simulator `machine simulate` with the
whole history each step (one log line per simulation, replaced as it
grows); none of them writes. Its guard editor type-checks the expression
on each pause in typing with `rule check --object Context.Object --expr
EXPR [--event Event] [--new-event]` (CLI only, read-only, not logged),
the guard's variables as validate has them: the object's fields, `self`
and, with an event, its payload as `event`. An event that names nothing
reads as `dyn`, except with `--new-event` (the new-transition form passes
it): then it is the event `machine transition add` would create, with no
fields, so the check agrees with `validate` after the add.
The Rules workspace reads every rule, field constraint and guard from the
snapshot; its reads run only when asked: `rule report [--rule R-nnn]`
(`t`, `T`), `rule scaffold R-nnn` (`S`) and `gen locate <rule>` (the
Output tab, once per rule and snapshot). Its expression editor checks with
`rule check` as the guard editor does. Removing a case named by its number
(it has no name) is refused with `tui.changed_since_shown` (exit 5) when
the project changed since the case was shown, and refused outright when a
sibling is named that number (written by hand). Accepting scaffolded cases
is one `rule case add --case … --case …` (one write, one undo step).
Unlinking a requirement asks first.
Undo and redo (`u`, `ctrl+r`) restore the bytes a model write replaced
through `project restore`, logged as `(undo: restore N files: …)`; they
cover model files only, not generated ones.
The Projects workspace lists the list of projects (`project list`) with a
problem badge per visible row (`project show DIR`, one at a time, never
logged) and, for the selected project, its git state and log; templates
come from the binary. Its changes are the project commands, logged: `n`
is `init … --project DIR` then `project open DIR`, `D` `project
duplicate`, `r` and Settings' `e` `project edit` (with `--project DIR` for
a project other than the open one; such a write is never on the undo
stack), `a` `project archive|unarchive`, `d` `project forget` or a dry run
of `project delete` then `project delete DIR --confirm-name NAME --yes`,
`x` `project forget`. Opening a project switches the whole session to it
(its files, git, a fresh undo history) and records it with `project open`.
An archived project opens read-only: every write to it is refused in the
TUI (`tui.read_only`), as are `$EDITOR` and the commit.

### Projects

The project commands (CLI only; `project restore` above is the TUI's undo)
manage projects as a whole. The **list of projects** is user data, not
config: `projects.json` in the data directory (`$XDG_DATA_HOME/domainforge`,
`~/Library/Application Support/domainforge` on macOS), each entry an
absolute, clean and canonical `path` (symbolic links resolved, so an alias
of a listed project is that project), the `name` last seen, `last_opened`
(RFC 3339 in UTC with nanoseconds, ordered as a time) and `archived`. At
most 200 entries are kept: past it the least recently opened that are not
archived go first, archived ones only when nothing else is left. Every
change is a read-modify-write under a lock, `projects.json.lock` beside it
(flock where the platform has it; elsewhere an exclusive lock file holding
the holder's pid and time, taken over when older than 30 s), so two
processes never lose each other's update; a lock held past 5 s, or past the
caller's cancellation, fails with `projects.locked` (exit 4). A lock that
cannot be taken for another reason (no locks on the file system) does not
refuse the change: it goes ahead, and `project list` warns
(`projects.unlocked`). An entry is found by its stored path or by what that
path resolves to now, so a project moved and linked back from its old name
is still its entry. The write is a temporary file (created
exclusively, mode 0600) renamed over the list, never through a symbolic
link. A list that does not read at all (corrupt, over 1 MiB, a link) is a
`projects.unreadable` warning and reads as empty; an entry that does not
read (malformed, repeated) is skipped with a `projects.unreadable` warning
and the rest kept. Either way the file is left alone until the list next
changes, which first copies it aside as `projects.json.unreadable-<time>`
(created exclusively, never over an earlier copy). A list whose `version`
is newer than this DomainForge writes is read for what parses, with a
`projects.newer_version` warning, and never written (`projects.newer_version`,
exit 5). Fields this version does not know, in the file or an entry, are
kept when it is rewritten.

- `project list` lists the entries, newest first, each with `exists`
  (the directory still holds a `domainforge.yaml`: a stat, never a load).
- `project show [DIR]` (the project here by default) summarises one
  project: name, namespace, pinned release, element `counts`, validate's
  `problems` by severity, the last `generation` (`gen/.manifest`'s files and
  its modification time; null when there is none), the `generators` and
  whether `gen all` runs them, and its entry in the list.
- `project open DIR` adds it to the list as opened now (what `init` and
  the TUI do); `project archive|unarchive DIR` set `archived` (the TUI opens
  an archived project read-only); `project forget DIR` removes the entry,
  never the files. Each takes `--dry-run` and reports `registered`,
  `archived` and whether the list `changed`.
- `project edit [--name] [--namespace] [--schemaorg-version] [--dry-run]`
  changes the project's settings through the edit path (an edit result);
  a new namespace rewrites every meta URI's authority and keeps every
  identity.
- `project duplicate SRC DEST [--name NAME] [--namespace NS] [--dry-run]`
  copies SRC's model into a new project in DEST (made if missing; it must
  hold no project, and neither may be inside the other: `project.nested`,
  exit 2), named NAME (default: SRC's name and Copy) with SRC's namespace
  unless NS is given, SRC's pinned release and SRC's `gen:` settings
  (`domainforge.yaml`'s section, as written), as one write: `export`,
  every identity stripped, `init` and `apply` in memory. The copy gets new
  identities (rule IDs and requirement IDs stay); generated files are
  never copied. Everything is checked before DEST is made; a write that
  fails after removes the directories it made (only while empty). DEST is
  added to the list.
- `project delete DIR --yes --confirm-name NAME [--expect DIGEST] [--dry-run]`
  removes only DomainForge's own files: those `validate` reads
  (`domainforge.yaml`, the glossary, the requirements, `contexts/**`), and
  the generated files: each file under `gen/` that `gen/.manifest` lists
  (vetted like a generator's output: inside the project, not hidden, never
  a model file) while its bytes still hash to what the manifest records,
  each listed file outside `gen/` that also holds exactly the bytes
  generating the project now gives at that path (every target, with its
  `gen:` settings; the manifest comes with the repository, so its hash
  alone proves nothing there), and the manifest itself; then the
  directories left empty. A listed file outside `gen/` that is not that
  (edited, a link, never generated here, or the model does not load whole)
  is left where it is and listed in `left_behind`, never a refusal.
  `domainforge.yaml` that holds other settings keeps them (only `project:`,
  `meta:` and `gen:` go). Anything else in `contexts/` or `gen/` refuses it
  (`project.foreign_files`), as does a listed file edited since it was
  generated under `gen/` (`project.changed_files`, exit 5; hint: `gen all`,
  or remove it by hand), a symbolic link at or along any of those paths
  (`project.linked_files`) and a project that does not load. The name must
  be the project's (`project.confirm_name`). The dry run lists every file
  and directory it would remove and a `digest` of the files and their
  contents; `--expect DIGEST` refuses (`project.changed_since_dry_run`,
  exit 5, nothing removed) when the files are no longer those. It removes
  in an order that keeps a failure retryable, the project loading whole
  at every step: first the outputs outside `gen/` (their ownership needs
  the whole model), and if one of those cannot be removed nothing else is;
  then the files under `gen/`, the manifest (once they all went), each
  context's objects and flows, then its `context.yaml` (once they went),
  the glossary and requirements, and `domainforge.yaml` last, only when
  everything else went. Past `gen/` a failure does not stop it. Either way
  what remains is reported (`project.not_removed`, exit 4) and running it
  again finishes. A project that does not load is refused, whatever its
  shape. Only a complete delete removes the entry from the list
  (`forgotten`).
- `init --dry-run` in a directory that does not exist lists the files it
  would write, like `duplicate --dry-run`, and makes nothing.

`init --template NAME` starts a project from an embedded template: `blank`
(the default), `crud`, `commerce` (the checkout example), `booking` and
`event-sourced` ([project-format.md](project-format.md#templates)).

### project restore

`domainforge project restore --file restore.json --yes` (CLI only) puts
model files back to recorded bytes. It is the TUI's undo and redo, and the
one write besides `init` that does not render the model: what it writes is
the record.

```json
{"files": [
  {"path": "glossary.yaml", "sha256": "<hex SHA-256 of what it holds now>", "content": "<what it gets>"},
  {"path": "contexts/ordering/objects/amount.yaml", "sha256": "<…>", "content": null},
  {"path": "contexts/ordering/objects/money.yaml", "sha256": "", "content": "<…>"}
]}
```

`sha256` empty means the file must not exist; `content` null removes it.
Every path must be a model file (`domainforge.yaml`, the glossary, the
requirements, a context, object or flow file), named once. Each file must
hold what `sha256` says, else `model.conflict` and nothing is written. The
result is loaded in memory first and refused (`model.conflict`) if it would
not load or would gain a structural problem the files do not have now;
then the files are written as every edit writes them (a temporary file
renamed over each, writes before removals, empty directories removed).
`--dry-run` shows the diffs. A document over 16 MiB is
`project.bad_restore`. The result is an edit result (`files`, `totals`).
Content is written byte for byte, never normalised.

## Schema search

`schema search` fuses two ranked lists with weighted reciprocal rank fusion
(k = 60; semantic weight 1, keyword 0.1):

- **keyword:** FTS5 over labels (also split into words), and descriptions;
- **semantic:** the query embedded locally and compared with every term's
  stored vector.

A term whose label equals the query, ignoring case and spaces ("postal
address" is `schema:PostalAddress`), is placed first with score 1 and signal
`exact`, in every mode.

`score` is scaled to (0, 1]: 1 means ranked first by every search that ran.
`signals` lists why the term matched: `exact`, `keyword`, `semantic`. `mode` is the mode actually
used: hybrid falls back to `keyword` with a `search.semantic_disabled`
warning when the model is missing or does not match the database. Asking
for `--mode semantic` then fails with exit 4 instead.

Only current core and extension terms are searched by default: superseded
terms never, pending ones (proposals not yet in schema.org's core) with
`--pending`. `--scope type` keeps types, enumerations and data types,
`--scope property` properties; `--sub schema:Intangible` keeps that type,
its subtypes (and an enumeration's members) and the properties defined on
any of them (`schema.not_found` when the type is not in the database).
Every filter applies inside both searches, before the pool and the limit.

The query text takes the same as prefixes, only at its start: its leading
words, each a prefix or the start of one: `k:` (keyword), `s:` (semantic),
`type:`, `prop:`, `sub:Type` (or `sub: Type`) and `p:` (pending). The first
word that is not a prefix starts the text, so `k: sub:Order prop:date` is
`date --mode keyword --scope property --sub schema:Order`, while `contact
type: phone` searches those three words. A prefix and an
option that disagree are `schema.search.conflict` (exit 2). The TUI's
query line parses prefixes into options (`core.ParseSearchQuery`), so its
command log shows the options.

Each result carries, besides `id`, `kind`, `label`, `score` and `signals`:

| Field | Meaning |
|---|---|
| `parent` | label of the first supertype (types) or of the first type the property is defined on; empty for `schema:Thing` |
| `section` | `core`, `pending` or the extension's name |
| `keyword_rank`, `semantic_rank` | the term's rank in each search, from 1; 0 when that search did not find it or did not run (the TUI's `K` and `S`) |
| `matched_terms` | the words of the label and description the keyword query matched, as FTS5 stemmed them (`items` matches `item`), lower case, in order; `[]` exactly when `keyword_rank` is 0 (an `exact` hit has a keyword rank unless the mode is semantic) |
| `closest_sentence` | the description sentence closest to the query: with `--why`, the one whose embedding is nearest the query's (one more embedding call; falls back silently); otherwise the one with the most matched words, or the first |

The output also has `schemaorg_version` (the database's release) and
`total`: the distinct terms the searches found before the limit (each
search reads a pool of `max(3 × limit, 50)`, so `total` is bounded by it).

`--for Context.Object` (or `Context.Object.field`) names what the search is
for: the target must exist (`model.not_found`, exit 3), it is recorded in
the result (`for`), and `next` gets a `schema map` step for the first hit
of the kind the target maps to (a type or enumeration for an object, never
a data type; a property for a field).

The weights come from ten queries in `internal/schemadb/eval_test.go` (run
it against a real database and model). Top-3 accuracy: hybrid 9/10,
semantic 9/10, keyword 6/10; an even fusion scored 6/10. Ten queries is a
smoke test, not a tuning set; the plan's labelled set replaces it.

## Browser playground

The playground (`domainforge serve`, `web/`) runs the same CLI in a Web
Worker. Two contracts sit around it; both keep the CLI's envelope and
field names, so a page or a hosted deployment later reads the same JSON.

### Playground worker protocol

The page posts `{id, type, ...}` to the worker (`web/worker.js`) and gets
exactly one reply `{id, ...}` per request, in the order sent: the worker
handles one request at a time, except `exprLex` (the expression editor's
lexer, pure and quick, answered at once so highlighting never waits behind
a run) and `cancel` `{target}`, which is
answered at once (`{ok, cancelled}`): a target run in flight has its
context cancelled, a target still queued is answered at once (out of
order) with exit 4 and `run.cancelled` and never runs, and any other target
is a no-op (`cancelled: false`). A run cancelled while it ran ends
`run.cancelled` (exit 4, message `cancelled`), never 70.
Messages without an `id` are status pushes `{type: "status", project,
writable, engine?, load_ms?, limits?: {files, bytes, archive, expr}, templates?: [{name,
title, summary, contains}], error?, fatal?,
changed?, files?: "changed", removed?, notice?}`: `changed` when the lock
came to this tab, `files: "changed"` when the tab holding the project's
lock wrote (a `BroadcastChannel` per project), `removed` (with `notice`)
when the project this tab waited on was removed in another tab (the tab
closes it rather than take its lock), `fatal` when the engine is gone:
every request in flight and after is answered `{ok: false, fatal: true,
error}` and the page offers a reload.

| type | request | reply |
|---|---|---|
| `run` | `argv: [..]` or `line: "..."` (split by `cliform.Split`, one leading `domainforge` dropped); `files?: {path: content}`; `stdin?`; `inproc?`; `stamp?`; `guard?`; `expect?` | `{argv, line, exit, stdout, stderr, wrote, inproc?, stamp?}`: `line` is the command as the CLI prints it (`cliform.Line`), `wrote` whether it changed the project's files, `stamp` (with `stamp: true`) the fingerprint of the project's files as the command loaded them |
| `cancel` | `target`: a run's id | `{ok, cancelled}` at once |
| `exprLex` | `text`, `cursor` (UTF-16 units) | `{ok, roles, in_string, token_start, token}` at once (`internal/exprlex`, the TUI's lexer): `roles` has one digit per UTF-16 unit (0 plain, 1 identifier, 2 function, 3 operator, 4 string, 5 number); `in_string` and `token_start`/`token` (the field path before the cursor) are for completion; text over `core.MaxCheckExpr` units is `{ok, error: "too_large"}` |
| `attach` | `files: {path: content}` | `{ok, files: n}`: the files every later run's file flags read (a run's own `files` replace them) |
| `list` | | `{ok, projects: [names], project, writable}`: only finished projects (a `domainforge.yaml`, no import marker); imports that never finished are removed here by a tab that can take their lock |
| `create` | `project` | `{ok, project, writable}`: made in OPFS and opened (an empty directory of that name is reused) |
| `open` | `project` | `{ok, project, writable}`; refused for a directory without `domainforge.yaml` or with the import marker |
| `close` | | `{ok, ...}` |
| `remove` | `project` | `{ok, ...}`; refused while another tab holds the project |
| `files` | | `{ok, files: {path: text}}`: the open project's files, without `model.WriteTemp`'s temp files |
| `status` | | `{ok, project, writable}` |
| `export` | `specsOnly?`; `expect?` | `{ok, data: Uint8Array, files: [paths], name}`: the open project as a zip (read-only tabs too) |
| `import` | `project`, `kind: "zip"` with `data` (the archive's bytes), or `kind: "document"` with `data` (text) and `filename` | `{ok, files: n, skipped: [{path, why}], wrapper, runs: [{argv, line, exit, stdout, stderr}], project, writable}`; a refusal is `{ok: false, code, error, runs}` |

A failed non-`run` request is `{id, ok: false, error}`.

`expect` is the project the page believes is open (the page's bridge adds
it to every `run` and `export`). When it is not the worker's open project
(a switch landed in between: an import, an example, the picker), nothing
runs: a run is `project.switched` (exit 5, `this request was for project
A, but project B is open now, so nothing ran; try again`, the envelope
with `--json`), an export `{ok: false, code: "project.switched"}`. The
page also treats a switch in flight as busy (writes, workspace keys and
the command bar refuse; the import dialog stays open, Esc and Cancel off,
until the reply), so this is the safety net.

`stamp` and `guard` keep a write to what the page showed (Generate's `w`
after its dry run): a run with `stamp: true` replies with the fingerprint
of the project's files at its first load (`bundle.Fingerprint`: every file
but `model.WriteTemp`'s temp files, path, size and bytes, in path order),
and a run with `guard: STAMP` is refused before it does anything when the
files' fingerprint at its first load differs: `gen.changed_since_dry_run`
(exit 5, `the model or the generated files changed since the dry run
shown; nothing was written: review the new dry run, then write`), in the
envelope with `--json`. The fingerprint is taken in the same run as the
write (the worker runs one request at a time), so nothing of this tab's
can slip between the check and the write. A `guard` that is not a stamp
(not a string, empty, over 128 characters) is refused with the bridge's
usage error (exit 2, `guard is not a stamp`), never dropped.

`export` zips the open project (`internal/bundle`): `domainforge.yaml`, the
glossary, the requirements, everything under `contexts/` and `gen/`, and
the generated files `gen/.manifest` lists anywhere else; never a temp file.
`specsOnly` keeps the files the manifest lists and the manifest. The zip is
deterministic: entries in path order at the top (no wrapper folder, no
directory entries), deflated, mode 0644, modified 1980-01-01 00:00 UTC, so
the same files give the same bytes, and export, import, export gives them
back. A file an import would refuse (its name fails the import's name
rules, or two spellings of one directory) fails the export instead:
`export.bad_name` (exit 2), so every export imports.

`import` makes a new project (never an existing one: `exists already`).
A zip is checked whole before anything is written, and refused (exit 2
codes, `{ok: false, code, error}`, nothing created):

| code | when |
|---|---|
| `import.not_zip` | not a zip, a corrupt entry, or a central directory whose headers do not fill exactly the count and size its end record states |
| `import.too_large` | the archive over 272 MiB; over 10 000 entries (counted from the central directory before it is parsed, found exactly as `archive/zip`'s `readDirectoryEnd` finds it: the end record in the last 1 KiB then 65 KiB, the zip64 locator only when the end record has a sentinel and the locator names disk 0 of 1, the same base offset, each header whole); an entry over 16 MiB declared or read (each read through a LimitReader); all entries over 256 MiB; a path over 32 directories deep; the project over 10 000 files and directories |
| `import.bad_name` | any entry: a name that is empty, over 1 024 bytes, not UTF-8, with a control character (C0, DEL, C1, NUL), a backslash, a leading `/`, a drive letter, or an empty, `.` or `..` segment; an imported path also: anything but printable ASCII, a segment over 255 bytes, a `:`, a segment ending in a dot or a space, a Windows device name (CON, PRN, AUX, NUL, COM1–9, LPT1–9, any extension, any case) |
| `import.bad_entry` | a symbolic link, device, pipe or other non-regular entry, an encrypted entry, a method other than stored or deflated, a directory entry with content, an entry holding other than it declares |
| `import.duplicate` | two entries naming one path ignoring case, a file that is also a directory, or two spellings of one imported directory ignoring case |
| `import.not_project` | no `domainforge.yaml` at the top, or in the one folder at the top |
| `import.write_failed` | a write failed (exit 4); every file the import created is removed |

Skipped, and listed in `skipped` (not refusals): macOS metadata
(`__MACOSX/`, `.DS_Store`), temp files, anything outside the layout
(`domainforge.yaml`, `glossary.yaml`, `requirements.yaml`, `contexts/**`,
`gen/**`; and a generated file elsewhere that the archive's own
`gen/.manifest` lists, vetted as gen vets a manifest, with the bytes it
hashes: so a project whose outputs live outside `gen/` round-trips), and
directory entries no imported file is under (a directory is
never made on its own). A single folder at the top that holds
`domainforge.yaml` is a wrapper and is stripped (`wrapper`). Files are
written with exclusive creates, as they are (no load and save: copied
identities are left for the identity rules, like a copied file on disk).
The worker takes the new project's lock before it looks for the name,
writes an import marker (`.domainforge-import`) first and removes it last,
with `domainforge.yaml` the last project file written; the open project
stays open until the import succeeded. Any failure removes the new
project (then lets go of its lock); a tab closed mid-import leaves the
marker, so the picker hides that directory and the next tab that lists
projects and can take its lock removes it. A `document`
is `init PROJECT` then `apply -f FILENAME` with it (the runs are in
`runs`); a run that fails removes the project too. `stdout` and
`stderr` are byte for byte the terminal's; with `--json` stdout is the
envelope. A file flag (`apply -f NAME`) reads `files[NAME]` and `-f -`
reads `stdin`; a missing name is `file.not_found` (exit 3), content over
16 MiB is `apply.too_large`, at most 16 files. `inproc: true` adds `inproc`:
the operation's data as JSON with its in-process fields (`FileChange.old`
and `new`, `GenFile.hunks`, `data`, `full_diff`; bytes base64); stdout is
unchanged. In a tab that does not hold the project's lock every operation
that is not read-only (dry runs included) fails `project.locked` (exit 5).
Project names are `[a-z0-9][a-z0-9._-]{0,63}`; the project directory is
`/projects/<name>` and `--project` naming another is `project.not_found`.
Loading the project: a directory that is not there is `project.not_found`
(exit 3), one over 10 000 files and directories, 32 deep or 256 MiB is
`project.too_large` (exit 2), and storage that fails to read is
`project.unreadable` (exit 4). A panic is the internal error (exit 70,
the envelope with `--json`), never a stack.

### Schema API

`domainforge serve` answers under `/api/schema` with a contract envelope
(`ok`, `data`, `problems`, `next`) and the exit code in the
`X-Domainforge-Exit` header; HTTP statuses follow the exit code (0 → 200,
2 → 400, 403 or 413, 3 → 404, 4 → 503). No CORS headers: same origin only,
and a request a browser marks as another site's (`Sec-Fetch-Site` other
than `same-origin` or `none`, or an `Origin` whose host and port are not
the request's `Host`, `null` included; the scheme is not compared, so a
TLS-terminating proxy works) is `api.forbidden` (403). A failure on the server that is
not an operation's own (a bug) is `db.unavailable` (exit 4) with a generic
message; the API never answers exit 70, and the client maps one to 4. The
client gives a call `RequestTimeout` + 5 s (25 s), and a chunked lookup
the same one deadline for all its requests, then `db.unavailable`; a
cancelled caller gets `run.cancelled` (exit 4);
it treats an id over 200 bytes as not found without asking and splits a
lookup over the caps into several requests.

| request | data |
|---|---|
| `GET /search?q=&limit=&mode=&scope=&sub=&pending=&why=` | `schema search --json`'s data (`mode`, `schemaorg_version`, `total`, `results`). `q` is the query text after its prefixes were read (it is not parsed again: `q=k:foo` searches `k:foo`); `limit` 1 to 100 and `mode` are required, `sub` is a CURIE |
| `GET /show?id=` | `schema show --json`'s data |
| `GET /tree?id=&depth=` | `schema tree --json`'s data |
| `GET /status` | `db status --json`'s data, with `dir` and each `path` empty |
| `POST /lookup` `{"ids": [..]}` | `{schemaorg_version, found: {id: true}, kinds, domains, ancestors}` (a map is `null` when the database does not report it) |
| `POST /match` `{"type": "schema:Order", "texts": [..]}` | `{type: {id, kind, label}, properties: [{id, label, description, range, from}], similarity: [[..]] or null}`; problems say why similarity is null |

Caps: `q` and every id at most 200 bytes, bodies 1 MiB (`application/json`,
any parameters such as `charset`), 10 000 ids, 1 024 texts of at most 16 KiB; over one is
`api.too_large` (413), a malformed parameter or body `api.bad_request`
(400). 16 requests run at once; more is `api.busy` (503). A request never
downloads a database, and nothing returns `embed.url` or a key.

