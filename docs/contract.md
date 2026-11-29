# CLI and MCP contract

This is the stable contract agents and scripts depend on. `internal/contract`
implements it; change the two together, and treat any change here as a
breaking change unless it only adds fields.

- [Output](#output)
  - [Text output](#text-output)
  - [Payloads from a file](#payloads-from-a-file)
  - [Dates and other values](#dates-and-other-values)
- [Problems](#problems)
  - [General](#general)
  - [Schema](#schema)
  - [Search warnings](#search-warnings)
  - [Database](#database)
  - [Embedding](#embedding)
  - [Downloads](#downloads)
  - [Project model](#project-model)
  - [Machines, rules, flows: payloads and rule IDs](#machines-rules-flows-payloads-and-rule-ids)
  - [Machines, rules, flows: rule commands](#machines-rules-flows-rule-commands)
  - [Machines, rules, flows: machine analyze](#machines-rules-flows-machine-analyze)
  - [Machines, rules, flows: event names](#machines-rules-flows-event-names)
  - [Machines, rules, flows: machine simulate](#machines-rules-flows-machine-simulate)
  - [Machines, rules, flows: flow simulate](#machines-rules-flows-flow-simulate)
  - [Machines, rules, flows: effects and `with:`](#machines-rules-flows-effects-and-with)
  - [Objects: object check](#objects-object-check)
  - [Machines, rules, flows: validate, rule test](#machines-rules-flows-validate-rule-test)
  - [init](#init)
  - [Projects (CLI only)](#projects-cli-only)
  - [serve (CLI only)](#serve-cli-only)
  - [Disk projects (REQ-053)](#disk-projects-req-053)
  - [TUI (native only)](#tui-native-only)
  - [apply](#apply)
  - [project restore's codes](#project-restores-codes)
  - [Edits (CRUD)](#edits-crud)
  - [Mappings](#mappings)
  - [Config](#config)
  - [Agent commands](#agent-commands)
  - [Generation](#generation)
  - [TLA+ checker](#tla-checker)
  - [Edit info](#edit-info)
  - [Renamed codes](#renamed-codes)
- [Help and usage errors](#help-and-usage-errors)
- [Exit codes](#exit-codes)
- [Checks](#checks)
- [Using DomainForge in CI](#using-domainforge-in-ci)
- [MCP](#mcp)
  - [Server instructions](#server-instructions)
  - [Tool descriptions](#tool-descriptions)
  - [Gone inputs](#gone-inputs)
  - [MCP-only inputs](#mcp-only-inputs)
  - [Output schemas and the size of the tool list](#output-schemas-and-the-size-of-the-tool-list)
- [Agents](#agents)
- [Configuration commands](#configuration-commands)
- [Edits](#edits)
- [TUI](#tui)
- [Projects](#projects)
- [project restore](#project-restore)
- [Schema search](#schema-search)
- [Browser playground](#browser-playground)
  - [Playground worker protocol](#playground-worker-protocol)
  - [Schema API](#schema-api)
  - [Files API](#files-api)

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
| `problems` | array, never `null` | Errors when `ok` is false; warnings may accompany a success. A write (`apply`, `fmt`) that succeeds may also carry semantic model errors ([project-format.md](project-format.md#validate)), and a report (`validate --report`, `rule test --report`: [Checks](#checks)) carries its findings, errors included |
| `next` | array of strings, never `null` | Likely follow-up commands, e.g. `domainforge schema show schema:Order` |

Errors that happen before an operation runs (an unknown command, a bad flag)
still produce an envelope when machine output was requested on the command
line or in the environment.

In text mode (the default) `data` is printed for humans on stdout and
problems on stderr; `--quiet` hides warnings but never errors.

Text mode is short by default, and `--verbose` (`-v`, help: "write debug
logs to stderr and list everything in text output") prints it in full; it
also writes the debug logs to stderr, as before. Short means two
things, both text mode only: the envelope (`--json`, `-o yaml`, MCP) is
the same with or without `--verbose`, every file and every problem in it.

- **Advisory info problems that share a code fold.** The advisory codes
  are the notes a run repeats whatever was asked: `gen.rule_extension`,
  `gen.rule_docs` and `glossary.missing_term` (a list in the CLI, beside
  the renderer; a code joins it here first). When a command's problems
  hold more than one info problem with one of those codes, the first prints as
  always (its message, `at:` and `fix:`), where it falls in the order,
  and the rest of that code print as one line after it:
  `  … and 4 more gen.rule_extension (--verbose lists them)`. Errors and
  warnings never fold, nor does any other info: a simulation's
  (`machine.event_rejected`, `flow.step_blocked`, `machine.rule_failed`,
  …) are its findings, one per step. One info of a code prints as today. So a run's
  `gen.rule_extension` notes (a rule or guard per line today) and
  `glossary.missing_term` (an aggregate per line) are two lines each: the
  first note and the count. The TUI and the playground's workspaces list problems from the
  envelope and do not fold; the playground's command bar runs the CLI, so
  its text output folds.
- **A generation lists what it changes.** `gen all`, `gen TARGET` and `gen
  run` (with or without `--check`, whose failing report is the same
  text) print the headline (`Generated: 0 new, 0 changed, 14 unchanged, 0
  removed.`, which already counts the unchanged files) and a line per file
  whose status is not `unchanged` (`+`, `~`, `-`, `!`), then the emptied
  directories and, on a dry run, the diffs. The `=` lines of unchanged
  files print only with `--verbose`. With nothing to list the headline is
  the whole output.

### Text output

Every operation's data has a text form written for a person. Text mode
never prints a YAML dump of `data`: the one YAML output is `export`'s,
whose data is the apply document, YAML by design. `-o yaml` and `--json`
are the envelope, every field of it, whatever text mode leaves out.

A test fails when an operation's output type has no text form
(`TestText_NoYAMLFallback`, in `internal/cli`): for each operation in
`core.Operations()` it renders a populated value of its output type (every
list with an item, every flag set, every optional part present, each
mode's variant: a traced run, a flow run, a check) and fails when the
renderer reaches the YAML encoder. `model.Document` is its one exemption.

The conventions, for the outputs that had no text form (`context show`,
`object show`, `term show`, `req show`, `machine show`, `flow show`,
`rule show`, `object check`, `machine analyze`, `rule typecheck`, `rule
scaffold`, `rule test --report`, `source list`, `import list`, `gen
locate`, `gen settings`, `db status`, `db pull`, `embed status` and
`embed pull`):

- **A headline, then rows.** The first line names what is shown: its kind
  and qualified name, then what qualifies it in parentheses (`object
  Lending.Member (aggregate root, schema:Person)`). Then `key  value` rows,
  the keys aligned, in the order the struct declares them (never sorted).
- **Sections for lists.** Each list is a heading (`Fields:`), then a table
  indented two spaces, with the upper-case column headers the list commands
  use (`NAME  TYPE  REQUIRED`), or one line per item where an item is a
  sentence (a requirement's acceptance criteria).
- **Left out:** an empty string, a false flag, an empty list and its
  heading, a zero that means none, and a table's optional column when no
  row has a value in it (DESCRIPTION, COMMAND, ACTIONS, …: the layouts
  below mark them *opt*). Meta URIs (the element's and its parts', a URI
  column last) and the columns marked *-v* print only with `--verbose`;
  the `file` row always prints.
- **Nothing dropped.** With `--verbose`, every string and number of
  `data` is in the text, but for the few a layout shows another way (the
  context shown is the headline, a transition's name is its FROM, EVENT
  and TO): `TestText_EveryFieldShown` (in `internal/cli`) gives each
  field of each output above a distinct value and fails on one the text
  leaves out that its list of those (`shownElsewhere`, each with why) does
  not name.
- **The verdict first.** A report with a verdict starts with it, never
  with `ok: false`: `Lending.Member: 3 issues` or `Lending.Member: valid`
  (`object check`), `Ordering.Order#lifecycle: 1 error, 2 warnings`
  (`machine analyze`), `Lending.Loan: valid` or `Lending.Loan: 2 issues`
  (`rule typecheck`, naming what it checked against), then the details.
  The report is the same text whether it is a report's output or a failed
  gate's (`object check`'s Field issues and Rules tables print in both, as
  `rule test`'s runs do). Findings that exist only as problems
  (`machine analyze`'s) are not repeated on stdout: they go to stderr as
  every problem does.
- **An empty list is one line**: `No imports.`, `No generated lines come from requirement REQ-002.`,
  or, under its heading, `No sources.`
- User text goes through `printable` as everywhere (control and format
  characters escaped). `--quiet` hides no part of it (it is the result).

Each one's layout:

| Output (command) | Headline | Rows | Sections |
|---|---|---|---|
| `ContextShowOut` (`context show`) | `context NAME` (`import I` when an import's) | description, file | Relations (`→ TO  KIND  ROLE`), Related by (`FROM →`), Objects (`NAME  KIND  FIELDS`, SCHEMA *opt*) |
| `ObjectShowOut` (`object show`) | `KIND Context.Name` (aggregate root or its aggregate, schema) | description, requirements, machines, rules, source, file | Fields (`NAME  TYPE  REQUIRED  SCHEMA  CONSTRAINTS`: `identity` and `custom` in REQUIRED's place when set; constraints as `min 1, max_length 40, enum a\|b`; DESCRIPTION *opt*), References, Referenced by (each reference's URI after it with `--verbose`) |
| `TermShowOut` (`term show`) | `term NAME` | definition, synonyms, forbidden, shard, file | Used by, Forbidden uses, Sources |
| `ReqShowOut` (`req show`) | `REQ-nnn TITLE (STATUS)` | external id, shard | Body (as written), Acceptance (one line each), Linked by, Sources |
| `MachineShowOut` (`machine show`) | `machine Context.Object#name (field F)` | description, file | States (`STATE  INITIAL  TERMINAL  REACHABLE`, each mark `yes` or `no`; DESCRIPTION *opt*), Transitions (`FROM  EVENT  TO  GUARD  EFFECTS`; COMMAND after TO, ACTIONS and DESCRIPTION last, each *opt*) |
| `FlowShowOut` (`flow show`) | `flow Context.Name` | description, requirements, file | Instances (`NAME  AGGREGATE  START  WITH`), Steps (`#  COMMAND  ACTOR  EVENT`; AGGREGATE, INSTANCE (its instance or instances), HOLDS, RELEASES and POLICY *opt*), Failures (every step's, `STEP  WHEN`; EVENT, INSTANCES and COMPENSATION *opt*), Interruptions |
| `RuleShowOut` (`rule show`) | `R-nnn KIND on TARGET (SEVERITY, ENFORCEMENT)` | expression, message, requirements, file | Cases (`#  NAME  EXPECT  PAYLOAD`, the payload as one line of JSON, clipped at 80 columns) |
| `ObjectCheckOut` (`object check`) | the verdict | | Field issues (`PATH  KIND  MESSAGE`, the message without the path it starts with; `… and N more` when truncated), Rules (`ID  SEVERITY  RESULT  MESSAGE`, `missing` after an unchecked one, an error after the message in parentheses; REQUIREMENTS *-v*) |
| `MachineAnalyzeOut` (`machine analyze`) | the verdict | | States (`STATE  REACHABLE  DEAD END`, each `yes` or `no`); the findings are its problems |
| `RuleCheckOut` (`rule typecheck`) | the verdict | expression, event, field | Issues (`LINE:COL  MESSAGE`), Reads |
| `RuleScaffoldOut` (`rule scaffold`) | `R-nnn on Context.Object` | expression | Valid sample, Invalid sample (each headed with its case name: its result, what it violates, the payload as indented JSON), Notes |
| `RuleTestOut` with `--report` (`rule test --report`) | `N passed, N failed, N not run, N rules broken` | | per rule as `rule test` prints a traced run today (`renderRuleRuns`), traced or not |
| `SourceListOut` (`source list`) | `base DIR` | note | Sources (`ELEMENT  #  SOURCE`) |
| `ImportListOut` (`import list`) | | | Imports (`NAME  PATH  NAMESPACE  PIN  STATE  USES`; TERMS *opt*, FINGERPRINT *-v*), then each message that is not empty under its import's name; with `--verbose`, per import its uses (`NAME  AS  BY`) and terms (`TERM  SYNONYMS  DEFINITION`) |
| `GenLocateOut` (`gen locate`) | `KIND LABEL` (the element's label, which starts with its kind) | files | Locations (`AT  TARGET  LABEL`, `AT` the file and its lines, `FILE:FROM-TO`; `(inside)` after a label that is not the element itself; `KIND`, `POINTER` and `TEXT` with `--verbose`) |
| `GenSettingsOut` (`gen settings`) | | | per target, `TARGET (enabled\|disabled): SUMMARY`, then `KEY  VALUE  KIND` rows (with `--verbose` the kind's values, `SOURCE` and `DOC`) and the key's problem under it |
| `DBInfo` (`db status`, `db pull`) | `active VERSION` or `no database installed` | dir | Installed (`VERSION  BYTES  MODEL  DIMS  BUILT`; PATH *-v*) |
| `ModelInfo` (`embed status`, `embed pull`) | `PROVIDER ID (DIMS dims)` | server, check, similarity, path, installed, bytes | |

Each layout is pinned by a golden file (`text_<op>.txt` under
`internal/cli/testdata/golden`).

### Payloads from a file

A flag that takes a payload (a JSON or YAML mapping) also takes `@PATH`,
the payload read from the file PATH, and `-` (or `@-`), read from stdin:
`object check Ordering.Order --payload @fixtures/order.json`, `machine
simulate … --event 'PaymentReceived=@pay.yaml'`. The command line reads
the file and hands core its text, the same string an MCP client sends:
core never reads a file or stdin (as for `apply -f`).

- **Which flags.** The whole value: `object check --payload`, `rule test
  --payload`, `rule case add --payload` and `--case` (each case, a JSON
  object), `rule case edit --payload`, `machine simulate --object` and
  `--interrupt-payload`, `flow simulate --interrupt-payload`. The value
  after the first `=` of a `NAME=PAYLOAD` flag: `machine simulate --event`
  (`Name=@F`; a bare `Name` has no payload), and `flow simulate --instance-payload`,
  `--payload` and `--failure-payload` (over MCP, `machine_simulate`'s `instance_payload`, `payload`
  and `failure_payload`). A `NAME=…` value with no `=` is
  passed on untouched, for core to refuse as today. Not these (their
  values are not payloads, and stay inline): `source add|set --source`,
  `flow instance add|edit --with`, `--effect`, `gen --set`.
- **What is a reference.** A value whose first byte is `@` is one (`@`
  alone, with no path, is `model.bad_value`, exit 2); a file or stdin
  that reads blank (empty, or white space only) is `model.bad_value`
  (exit 2, "--payload @F: the file is empty"), never an omitted
  payload, so `rule test R --payload @empty.json` does not run the
  rule's cases instead and `rule case add --payload -` with nothing on
  stdin writes no `{}` case; a value that is
  exactly `-` or `@-` is stdin. Neither changes the meaning of a payload
  that works today: JSON cannot start with `@`, YAML reserves `@` (no
  plain scalar starts with it), and `-` alone is a YAML list, never a
  mapping: each is `model.bad_payload` today. A file literally named `-`
  is `@./-`. A value with space before its `@` is not a reference, and is
  refused as below.
- **Paths** are relative to the working directory, not to `--project`
  (as `apply -f`'s), and read through the same opener: natively the OS
  (a symbolic link is followed, as for any file a command is told to
  read: it is a read the person named, never a write), in the playground
  the files the run was given (`files`, `stdin`; [Playground worker
  protocol](#playground-worker-protocol)). A missing file is
  `file.not_found` (exit 3) and one that does not read (no permission)
  `file.unreadable` (exit 4), each naming the flag and the path, before
  the operation runs. `@PATH` reads only a regular file (after the link
  is followed): a directory, a FIFO (`@<(jq …)`), a device or a socket is
  `file.unreadable` ("--payload: x is not a regular file; pipe it to - instead"),
  checked before anything is read on the handle opened (opened
  non-blocking, so a FIFO with no writer, even one swapped in for the path,
  never blocks the command, and what is checked is what is read). A file
  flag (`-f PATH`) reads only a regular file the same way, with the same
  refusal ("--file: x is not a regular file; pipe it to - instead"). Stdin
  (`-`) may be a pipe.
- **Caps.** Each value read is at most 256 KiB of text, the payload text
  cap (`model.ParsePayload`: four times `MaxPayloadBytes`), and is read
  one byte past it, so an oversized file is refused (`model.too_large`,
  exit 2, "--payload @F is too large: more than 262144 bytes of text",
  whatever the text is, blank included) without being read whole; the
  parsed payload then has the payload limits (64 KiB, 1024 items, 32
  levels). One command reads at most 16 MiB in all through `@` and `-`
  (`MaxDocumentBytes`; a read that would take the total past it is
  `model.too_large`, exit 2, so the total never passes it), whatever the counts allow (1000 payloads). A file flag's
  read (`-f`) has its own 16 MiB cap and does not count toward it (no
  command has both today). Stdin is read at
  most once per command: a second `-` (or `@-`, or `-f -` beside one) is
  `model.bad_value` (exit 2).
- **The text is the file's**, unchanged (a byte order mark is skipped as
  for an inline value): its problems name the payload as an inline
  value's do (`payload:3`), the line being the file's line.
- **MCP and the TUI never read files.** Their payloads are inline. Core
  refuses a payload whose first character that is not white space is `@`
  with `model.bad_payload` (exit 2), saying that `@FILE` is read by the
  command line and the payload's JSON or YAML is wanted, so an agent
  that passes `@x.json` learns why.
- **The log line.** The TUI's log (`cliform.Line` of the operation's
  input) shows the payload inline: the TUI never reads a file, and core
  refuses `@`. The playground's "Last:" shows the argv as typed
  (`bridge.Line`), `--payload @x` included, as it shows `-f NAME`; its
  Run again is withheld when the run read stdin (`app.js`'s `e.stdin`), as
  for `-f -`.
- **The playground's forms** (Rules, Flows) build a `run`'s argv, so the
  CLI reads their values: a payload typed as `@x` or `-` is a reference
  there too, and with no attached file or stdin is `file.not_found`
  (exit 3) or the blank refusal above; nothing else changes for them.
- **Where it is said.** The flag's usage line (`--help`) adds "(@FILE
  or - reads it from a file or stdin)"; the input field's `jsonschema`
  text, which is also the MCP tool's description, does not mention it
  (an MCP client sends the payload): [model-internals.md, Input struct
  tags](model-internals.md#input-struct-tags).

`--quiet` (`-q`), precisely:

- It hides warning and info problems, progress lines (downloads, the
  [found project](project-format.md#finding-the-project) note) and, for a
  failed check, the report text mode would print after its problems
  ([Checks](#checks)).
- It never hides an error problem, whether the command failed or
  succeeded (a write that goes ahead with semantic errors to resolve),
  nor the result on stdout: what a write did (`Created …`, the files
  written, a dry run's diffs), a report, a listing. It changes nothing in
  `--json` or `-o yaml` output.
- A write that succeeds with errors says so without pointing anywhere,
  since stderr and stdout interleave in no fixed order: `Created field
  Lending.Loan.title; 1 error to resolve.` (not "(shown above)").

### Dates and other values

A value DomainForge writes (a simulated object, a change's before and
after, a flow run's final objects, a trace's values) is written by the
type its field declares, the same in text and JSON, over the CLI and MCP,
and in both generated evaluators:

| Declared | Written | Example |
|---|---|---|
| `date` | its UTC calendar day, `YYYY-MM-DD` (`time.DateOnly`) | `"2026-03-02"` |
| `datetime` | UTC RFC 3339 with nanoseconds as needed (`time.RFC3339Nano`) | `"2026-03-02T09:30:00Z"` |
| `decimal` | its exact text, a string | `"10.5"` |
| `duration` | Go's `Duration.String` | `"1h30m0s"` |
| anything else | as JSON writes it | |

The rules ([project-behaviour.md, Dates](project-behaviour.md#dates) holds
them for the model):

- **By the declared type, at any depth.** A `list date`'s elements are
  dates; an embedded object's fields are written by their own types.
- **A timestamp with no declared type is a `datetime`**: a key the object
  does not declare (kept as it was given, so it is the text it was), a
  `dyn` field, an intermediate value in a trace (`borrowedOn +
  duration('504h')`, `timestamp('…')`). A trace node that reads a `date`
  field is a date: `borrowedOn`, `self.borrowedOn`, an embedded object's
  `total.dueOn`, a guard's `event.returnedOn` (a field of the event's
  object), an element of a `list date` (`dates[0]`, and the variable of a
  comprehension over one, `d` in `dates.all(d, d > borrowedOn)`). Any
  other node is a `datetime` even when its operands are dates: a
  conditional (`c ? dueOn : returnedOn`), a `map` (`dates.map(d, d)`), a
  list or map literal holding dates, a function's result. Only a read of
  a declared `date` is written as a day.
- **Text kept as written is not rewritten**: a rule case's payload
  (`rule show`, `export`), a flow instance's `with:` values (`flow show`)
  and `rule scaffold`'s samples (already `2026-01-01`) are the model's or
  the sample's text, not values DomainForge converted.
- **Input is unchanged.** A `date` field still takes any of the three
  shapes a payload takes (`2026-03-02`, `2026-03-02T00:00:00Z`,
  `2026-03-02T00:00:00`) when it is a UTC midnight, so output given back
  as input reads as before, and the date form is the one the generated
  JSON Schema's `format: date` asks for.
- **What counts a value's text counts the written form**: the 256-byte cut
  of a change's value, the 64 KiB check of the object after the effects,
  and whether a field changed (compared by that text: the same instant
  writes the same text either way, so no change appears or disappears).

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
| `hint` | Optional: the exact command that fixes the problem; never one that undoes what the command just did, and never only a removal of what a write may have meant (a removal is offered after the fix that keeps it: `object field edit … --type <type>, or … object field rm …`; the rules for the hints that need them: [project-format.md, Hints](project-format.md#hints)) |
| `uri` | Optional: the meta URI of the model element the problem is about (`df://com.example.checkout/ordering/Order#01JD…`); its fragment finds the element whatever its file and line are now |
| `field` | Optional: which part of the element the problem is about, as a `/`-separated path within it, where one element can have the problem in more than one place. Flows set it, and sources: `sources/<i>`, `sources/<i>/url`, `sources/<i>/path`, `sources/<i>/line` on any element that carries them. On a step: `aggregate`, `event`, or `failures/<i>/event` (the failure's 0-based position in the step) on `flow.unknown_object` and `flow.wrong_kind`, `failures/<i>/when` on `flow.failure_space` and `flow.duplicate_failure` (the later one), `instance` or `instances/<j>` (the name's 0-based position) on `flow.unknown_instance`, `instance` or `instances` on `flow.bad_step` (`instances/<j>` for a name repeated; `aggregate` on a `flow.bad_step` warning), `failures/<i>/instance`, `failures/<i>/instances/<j>` on `flow.unknown_instance` and `failures/<i>/instances[/<j>]` on `flow.bad_target`, `failures` on `flow.failure_unreachable`, and `holds/<j>` or `releases/<j>` on `flow.unknown_instance`, `flow.bad_lock`, `flow.lock_unshared`, `flow.lock_not_held` and `flow.lock_redundant` (REQ-044). On a flow (its declared instances and interruptions are values with no URI of their own): `instances/<i>/aggregate` on `flow.unknown_object` and `flow.wrong_kind`, `instances/<i>/start` on `flow.unknown_state`, `interruptions/<i>/event` on `flow.unknown_object` and `flow.wrong_kind`, `interruptions/<i>/instance` and `interruptions/<i>/instances/<j>` on `flow.unknown_instance`, `interruptions/<i>/instances[/<j>]` on `flow.bad_target`, and `interruptions/<i>/when` on `flow.failure_space` |

Code names follow three conventions (`TestCodes_Conventions` pins `bad_`, `cancelled` and the zip export's `bundle.*`):

- `<area>.bad_<what>` is an input or value that is malformed (`model.bad_name`, `schema.bad_id`,
  `gen.bad_config`); never `invalid_<what>`. A bare `<area>.invalid` is a whole artifact that does
  not load or check (`config.invalid`, `db.invalid`, `model.invalid`).
- Cancel is spelled `cancelled` (`run.cancelled`, `tla.cancelled`).
- One meaning per code, and look-alikes say how they differ: the playground's zip import and export
  are `bundle.*`, federation (a project's `imports:`) is `import.*`.

Where a code's Go constant goes: a code has at most one constant (`CodeX = "area.name"`), in the
package nearest to every package that emits or reads it: the emitter itself when only one package
does, else the closest package they all import (`schemadb.CodeEmbedUnavailable`, which assets also
emits; `core.CodeFileNotFound`, which assets and the CLI emit). Every other package uses that
constant, never a copy or a re-export (`CodeX = model.CodeX`); a code only one package emits may stay
a literal there. A handler's pre-rendered last-resort envelope (a JSON byte literal) spells its code
in the literal. `contract.Codes` stays the registry of every code; `TestCodes_OneConstant` fails on a
code defined twice or re-exported.

Codes in use (the registry is `contract.Codes` in `internal/contract/codes.go`, each code with its area, severities and the section of docs/ that documents it; `TestCodes_Registry` fails when the Go source emits a code it does not list or it lists one nothing emits, and `TestCodes_Documented` when a code is not in this file, by name or under its area's wildcard, or not in its section):

### General

- `usage`, `internal`, `config.invalid` (exit 2; hint `domainforge config path`)
- `project.not_found`, `project.unavailable` (no project storage on this platform). Without
  `--project`, core's `project.not_found` message says where it looked, why it stopped and what is
  nearby, and its hint is the command that ran with `--project` (from `Meta.Path`), the same over the
  CLI and MCP ([Finding the project](project-format.md#finding-the-project))
- `offline`, `file.not_found` (exit 3)
- `file.unreadable` (exit 4): a file named by `-f` that does not read, or is not a regular file

### Schema

- `schema.bad_id`, `schema.not_found`, `schema.search.empty_query`, `schema.search.bad_limit`, `schema.search.bad_mode`, `schema.search.bad_scope`, `schema.search.bad_sub` (a `sub` filter that is not a CURIE such as `schema:Thing`; exit 2)
- `schema.search.conflict` (a query prefix and an option disagree)
- `schema.tree.bad_depth`, `schema.suggest.too_large` (exit 2: a batch suggest of more than 200 rows, refused before the database is read)
- `schema.suggest.unfinished` (warning: a batch suggest's 30-second budget, a deadline on its calls too, ran out; it counts the rows left out)

### Search warnings

- `search.semantic_disabled`: hybrid search fell back to keyword; `hint` says how to fix it. `search.pending_hidden` (info): pending terms were left out that would rank in the top results (or whose label is the query); the message gives the count (and the ids, up to three)
- `hint` adds `--pending`

### Database

- `db.unavailable`, `db.no_source`, `db.invalid`, `db.bad_manifest`, `db.version_not_found`, `assets.unavailable` (exit 4: databases and models cannot be installed here, the browser)

### Embedding

- `embed.unavailable` (no server, or it failed)
- `embed.model_mismatch` (its vectors fail the parity check)
- `embed.bad_url` (embed.url is not an http(s) URL, or a key would go over plain http to another host)

### Downloads

- `db.unauthorized` (exit 4: a `github://` source answered 401, 403 or 404: no token, or one that cannot read the repository or its `db-v1` release; [schema-db.md](schema-db.md#from-a-github-release))
- `download.failed`, `download.checksum`

### Project model

- `model.*`, `ddd.*`, `glossary.*`, `req.*`, `meta.*`, `machine.*`, `rule.*`, `flow.*`, `source.*` and `apply.*`, plus `project.unreadable` and `project.write_failed`: listed in [project-format.md](project-format.md#validate). Sources, shards and external IDs ([project-format.md](project-format.md#sources-citations-and-code-locations)): `source.empty`, `source.bad_url`, `source.bad_path`, `source.bad_line` (errors, semantic; an `apply` document that writes or changes such a source is refused, exit 2, as for `machine.bad_event`)
- `source.url_token` and `source.duplicate` (warnings)
- `source.bad_base` (exit 2 from `source list`: the source base leaves the git work tree). When the project is in no git work tree (no `.git` in it or above it), the message says so and what to do: "sources.base ../app leaves /p/proj: the project is in no git work tree, so the base must be inside the project directory; set sources.base to a directory inside it, or put the project in a git work tree that also holds ../app". Inside a work tree the message (naming the work tree) stays as today. The hint is empty either way: hints are exact commands, and `sources:` is written by hand
- `req.duplicate_external_id` (error, semantic)
- `model.layout_bad_name` (error)
- `model.layout_ignored`, `model.shard_default` (info)
- `apply.shard_ignored` (warning)
- `term.reserved_colon` (warning; an error, semantic, when the part before its first colon is an import's name)
- from the commands, a `--source` that does not read or is not a mapping is `model.bad_payload`, one over its limits or more than 64 `model.too_large`, an empty source, a bad URL, path or line, an element kind that carries no sources, an `--external-id` of the wrong shape, a `--shard` that is not a shard name or is given in the `file` layout `model.bad_value` (all exit 2)
- and an `--external-id` another requirement has `model.exists` (exit 5). Imports ([project-federation.md](project-federation.md)): `import.not_allowed`, `import.not_found`, `import.unreadable`, `import.namespace_mismatch`, `import.self`, `import.duplicate`, `import.too_large`, `import.unknown`, `import.not_importable`, `import.broken`, `import.transitive` (errors, semantic; `import.transitive` a warning when nothing here needs what it names)
- `import.changed` (warning; an error under `validate` without `--report`, and a real `gen` run or `gen run --check` refuses with `gen.blocked`)
- `import.unavailable` (warning: imports cannot be read here; gen refuses as for `import.changed`)
- from the commands, `import.read_only` (exit 2: a command would change an imported element)
- `import.unknown` and `import.unavailable` (exit 3: a command would write a name into an import the project does not declare, or that does not load here; a read of an element of an import that does not load fails with the import's problem, exit 3)

### Machines, rules, flows: payloads and rule IDs

- `model.bad_payload` (exit 2: a `--payload`, `--object` or `--event Name=…` payload that does not read, or is not a mapping; one whose first character that is not white space is `@`, a file reference only a payload flag reads ("… starts with @: a payload flag reads @FILE; give the payload's JSON or YAML itself", also for `--with`'s values and for a value with space before its `@`, which no flag reads): [Payloads from a file](#payloads-from-a-file))
- from the command line's `@PATH` and `-` ([Payloads from a file](#payloads-from-a-file)): `file.not_found` (exit 3), `file.unreadable` (exit 4), `model.bad_value` (exit 2: `@` with no path, stdin read twice), `model.too_large` (exit 2: more than 16 MiB read in all; one file over the payload text cap is refused as its text would be)
- `model.too_large` (exit 2: a payload over 64 KiB, 1024 items in a list or mapping, or 32 levels; a simulation of more than 1000 events or ten seconds)
- `model.unknown_payload_key` (a warning: a payload key the object does not declare)
- `model.exists` (exit 5 from `rule add`, exit 1 from `apply`: a rule ID another object has)

### Machines, rules, flows: rule commands

- `rule.type_error` and `rule.test_failed` (exit 1 from `rule test`, a gate: the expression does not type-check or uses `replace`, `join`, `format` or `lists.range`; or a case is not what it expects, or a payload cannot be evaluated; data is null, the problems say which)
- `rule.type_error` from `rule typecheck` (exit 0: a report; `data.valid` is false and `data.issues` lists each problem with its 1-based line and column, one error problem per issue; with `--check` a gate, exit 1, the same problems; an expression over 4 KiB is `model.too_large`, exit 2, as is a guard over 4 KiB given to `machine transition add` or `edit`)
- `rule.test_failed`, `rule.type_error` and `rule.not_run` from `rule test --report` (`rule_test` with `report`; exit 0: it reports every case's result as data, `data.rules[].results` per case with its CEL error, one error problem per failing case and per type issue, and a `rule.not_run` warning counting the cases its 30-second budget did not reach, the count also in `data.not_run` and each rule's `not_run`; a rule in prose only is `model.bad_value`, exit 2)
- `--trace` on `rule test` (`rule_test`'s `trace`) adds `results[].trace` ([project-behaviour.md, Why a rule failed: traces](project-behaviour.md#why-a-rule-failed-traces)), and with `--report` `rules[].results[].trace`: a flat list of nodes with `parent` and `depth`, or `omitted` with the reason when none was made;
  with it a failing `rule test` gate's `rule.test_failed` messages end with the why (no hint is added), and text mode prints the traces;
  without `--trace` the output is as it was, `rule scaffold` (read-only; integer samples stay within ±2^53, with a note when bounds lie beyond it, and notes for a min above the max, a min_length over 4096 and an enum with no value of the field's type: `data.valid` and `data.invalid` samples, each with `result` pass, fail or error from the rule as it stands, `violates` naming the one constraint or required field the invalid one breaks; `invalid` is absent and `notes` says why when nothing is required or constrained; a rule that does not type-check is `rule.type_error`, exit 1, since it cannot make its report; a sample over the payload limits `model.too_large`, exit 2)
- `rule link` and `rule unlink` (add or remove one requirement link of a rule; `model.not_found`, exit 3, for an unknown requirement or a link that is not there; `rule unlink` removes a link as written without resolving it, so a link to a requirement that is gone can be removed)
- `rule test` with a rule and `--object` or `--context`, or with both of those (`model.bad_value`, exit 2: `--object` and `--context` narrow the run of every rule's cases); `rule test --payload P --report` (`model.bad_value`: `--report` runs cases; a payload without `--expect` already reports)
- `rule case add` and `rule case edit --name` with a name that is all digits (`model.bad_name`, exit 2: a number names a case by its position)
- `rule case add --case` (several cases in one write, all or none; at most 64, `model.too_large`, exit 2)

### Machines, rules, flows: machine analyze

- `machine analyze MACHINE` reports its findings (project-behaviour.md, Analysis and simulation) as problems and exits 0; `data.errors` and `data.warnings` count them
- `machine analyze --check` (the gate, [Checks](#checks)): exit 1 when `data.errors` is not 0, with each error finding as `machine analyze` reports it (`machine.no_initial`, `machine.unknown_state`, a guard that does not type-check, …), then its warnings; warnings alone pass

### Machines, rules, flows: event names

- the event a transition or a flow step names (`machine transition add|edit --event`, `flow step add|edit --event`, `flow failure add --event`, `rule typecheck --event … --new-event`): `machine.bad_event` (exit 2: neither an identifier nor `Context.Event`)
- `machine.unknown_event` (exit 1: a context that does not exist, a qualified name that names nothing, or for a flow any name that names nothing; a transition creates a new bare name as an event object) and `machine.not_an_event` (exit 1: an object that is not an event); these refuse the write (nothing is written), while `validate` keeps reporting hand-written files as before; an `apply` document, `init --template` and `project duplicate` refuse only `machine.bad_event` (at its `document:line`) and report the other two with `ok: true`, never creating an event (project-format.md, apply and export)

### Machines, rules, flows: machine simulate

- `machine.event_rejected`, `machine.event_unknown` and `machine.event_blocked` (info from `machine simulate`: an event no transition takes from the state; one that is no event object and fires nothing; one whose guards all fail or one of which, or an effect of the transition that would fire, cannot be evaluated)
- `machine.rule_failed` (info from `machine simulate`: a rule of the object that comes to fail, or not to be evaluable, with a step, said once per rule; a report, never a stop)
- `machine.rule_unchecked` (info from `machine simulate`, at most one: the rules not checked because evaluating them needed a field the object leaves out: [project-behaviour.md, A rule on an object](project-behaviour.md#a-rule-on-an-object-evalrule))

### Machines, rules, flows: flow simulate

- `flow simulate` (project-behaviour.md, Running a flow; `machine_simulate` with `flow` and no `machine`): `flow.step_blocked` (info: a step its instance's machines did not take, and the failure path it took or that the flow is stuck)
- `flow.input_ignored` (info: an input the run did not use: an object for an instance whose aggregate does not resolve, a payload for a step that just completes, a failure path or its payload for a step that was not blocked)
- `model.unknown_payload_key` (a warning: a step's, failure path's or interruption's payload key its event does not declare, as for an object)
- `machine.rule_failed` (info, once per instance and rule) and `machine.rule_unchecked` (info, one per instance)
- `flow.unexpected_end` (exit 1 with `--check` or `--expect`: the run ended otherwise; see [Checks](#checks))
- `model.not_found` (exit 3: an `--object` instance the run does not drive, listing those it does; a `--payload`, `--failure`, `--interrupt-at` or `--expect` step, a failure or an interruption the flow does not have)
- `model.bad_value` (exit 2: an argument without `=`, two payloads for one step or two objects for one instance, a payload for a step, failure path or interruption with no event, a payload whose values do not convert to its event's fields (machine simulate's `--event` and interruption payloads too), a given but blank `--expect`, `--interrupt` without `--interrupt-at` or the reverse, an `--expect` that is not `done`, `failed`, `stuck` or `interrupted` with an optional `@STEP` (`done@…` too), a value that does not convert to its field's type; and over MCP `machine_simulate` with no `machine` and no `flow`, or a flow run given `from`, `event`, `object` or `instance`, or a machine's run given a flow run's inputs)
- `model.too_large` (exit 2: more than 1000 objects, payloads, failure choices or failure payloads, a flow of more than 1000 steps or instances, a payload or object over the payload limits, or ten seconds passed, a compensation's delivery included)
- `run.cancelled` (exit 4: the caller cancelled, as any command)

### Machines, rules, flows: effects and `with:`

- effects and `with:` values on the command line (`machine transition add|edit --effect FIELD=EXPR`, `--effects-clear`, `flow instance add|edit --with FIELD=VALUE`, `--with-clear`): a malformed `FIELD=…` or a `with:` value that does not read or is null is `model.bad_value` or `model.bad_payload` (exit 2), more than 64 effects, an effect over 4 KiB or `with:` values over the payload limits `model.too_large` (exit 2), a target an effect may not have `machine.effect_unknown_field`, `machine.effect_status` or `machine.effect_identity`, and a `with:` field that is none of the aggregate's or a status field `flow.with_unknown_field` or `flow.with_status` (exit 1, refused, nothing written);
  an effect whose type does not fit (`machine.effect_type`) or a `with:` value that does not (`flow.with_value`) is semantic and written, `rule typecheck --field F` (the expression checked as a value of field F, with `--event` as the transition's effect: `data.valid`, `data.issues` as for a condition, the problems `machine.effect_type` or the target's code, exit 0).

### Objects: object check

- `object check OBJECT --payload P` (CLI only, read-only; [project-behaviour.md, Checking an instance](project-behaviour.md#checking-an-instance)): a gate ([Checks](#checks)); with `--report` it exits 0 whatever it finds (`data.ok` false on a field issue or an error-severity rule that fails or errs)
- `data.fields` lists each issue (`path`, `kind`: `required`, `null`, `type`, `scale`, `enum`, `min`, `max`, `min_length`, `max_length`, `pattern`, `format` (not a valid `uuid`, `email` or `uri`: [Formats](project-behaviour.md#formats)), `constraint` (does not type-check) or `constraint_error` (its evaluation erred: not authoritative); at most 1000, then `truncated`)
- `data.rules` each of the object's rules (`pass`, `fail`, `error`, `unchecked` with `missing`, `prose`)
- `model.unknown_payload_key` (warning), a blank payload `model.bad_value`, one that does not read or is not a mapping (`null` too) `model.bad_payload`, one over the payload limits `model.too_large` (all exit 2), an unknown object `model.not_found` (exit 3)
- `object check` without `--report` (the gate, [Checks](#checks)): exit 1 when `ok` is false, with `object.bad_field` (error) per field issue, in `fields`' order (the issue's message, which names the payload path, `lines[0].price.amount: …`, prefixed with the path when it does not; `Problem.Field` the top-level field's name, a path in the object's definition as everywhere else, `Location` that field's line in the object's file and `URI` its meta URI), one more `object.bad_field` when the issues were `truncated` ("more than 1000 issues: the rest are left out"), then `object.rule_failed` (error) per rule of severity error whose result is `fail` or `error` ("rule R-001 fails on the state", or "… cannot be evaluated on the state: WHY", located at the rule), then the run's warnings (`model.unknown_payload_key`). A rule that is `unchecked` or `prose`, and a warning's or info's failing rule, are not findings: they leave `ok` true

### Machines, rules, flows: validate, rule test

- From `validate`: `machine.*`, `rule.*` and `flow.*`, listed in [project-format.md](project-format.md#validate) (`rule.number_equality`, info: a rule or guard compares a `number`, a binary double, with `==` or `!=`; a `decimal` field compares exactly)
- `rule.not_run` (a warning: the rule cases a validation did not run because its 30-second budget ran out, instead of failing them, or because the caller cancelled it; one per run, its count also `data.not_run`). A flow instance's `with:` value whose constraints its own 30-second budget did not finish is instead a `flow.with_value` error ("its constraints were not checked"), so `validate` fails closed on it. `rule test` with no rule runs every rule's cases (every rule with an expression and cases, in model order)
- `rule.unchecked` (a warning, at most one: no rule or guard expression was type-checked or run, because no expression checker was given or it could not be built; its message says which). A checker that fails to build for a rule command is the internal error, code `internal`, exit 70: a bug
- `rule.test_failed`, `rule.type_error` and `rule.not_run` (exit 1 from `rule test` with no rule: a case that fails or errs, a rule that does not type-check, cases the 30-second budget did not reach, `rule.not_run` then an error; a gate never passes on cases that did not run)

### init

- `project.exists` (exit 5)
- `project.bad_name`, `init.bad_template` (the message lists the templates)
- `project.bad_namespace`, `project.bad_version` (exit 2; the same codes and checks as `project edit` and `duplicate`: a name that is empty, not UTF-8, has control characters or line breaks (U+2028 and U+2029 included; format characters such as ZWJ are allowed), or is over 128 bytes)
- `init.default_namespace` (info)
- `init.inside_project` (warning: the new project is below another one, which the message names
  relative to it; commands run inside the new one use it, as the nearest
  ([Finding the project](project-format.md#finding-the-project)))
- `project.nested`: see [Projects](#projects-cli-only); init refuses with it too
- `projects.unreadable` (warning: the project was written but not added to the list of projects)
- `project.linked_dir` (exit 5: making or opening the project directory would go through a symbolic link: the nearest existing part of a missing path is one, the directory is a dangling one, or a `..` leaves one; init, `project duplicate` and their dry runs refuse, nothing is made)

### Projects (CLI only)

- `projects.unavailable` (exit 4: no list of projects here, the browser)
- `projects.unreadable` (warning on `project list`: the list file does not read, so it reads as empty; an error, exit 4 or 5, when it cannot be written or is a symbolic link)
- `projects.not_registered` (exit 3: `archive`/`unarchive` of a directory not in the list)
- `project.not_found` (exit 3: the directory does not open)
- `project.bad_dir` (exit 2)
- `project.exists` (exit 5: `duplicate` into a directory with a project)
- `project.bad_name`, `project.bad_namespace`, `project.bad_version` (exit 2, as for init)
- `model.nothing_to_change` (exit 2: `edit` with nothing given)
- `confirm.required` and `project.confirm_name` (exit 2: `delete` without `--yes`, or with a `--confirm-name` that is not the project's name)
- `project.foreign_files` and `project.linked_files` (exit 5: `delete` found files DomainForge did not write in `contexts/` or `gen/`, or a symbolic link among the project's paths; each is listed and nothing is removed)
- `project.changed_files` (exit 5: `delete` found a generated file edited since)
- `project.changed_since_dry_run` (exit 5: `delete --expect` with files that changed since the dry run)
- `project.not_removed` (exit 4: `delete` could not remove a file; run it again)
- `project.nested` (exit 2, nothing made, dry runs too: `duplicate` into or around its source; `init` into, or below, another project's `contexts/`, `gen/`, a target's output or a directory holding a file its `gen/.manifest` lists ([Finding the project](project-format.md#finding-the-project), Nesting))
- `projects.newer_version` (warning on `list`; exit 5 on a change: the list was written by a newer DomainForge)
- `projects.locked` (exit 4: another process held the list's lock)

### serve (CLI only)

- `serve.bad_addr` (exit 2: `--addr` is not `host:port`)
- `serve.not_loopback` (exit 2: without `--allow-remote`, an `--addr` reachable from other machines, or one whose name bound an address that is not loopback)
- `serve.listen` (exit 4: the address cannot be listened on)
- `serve.bad_project` (exit 2: a `--project` that is not a directory, named twice (compared by `os.SameFile`, so two spellings of one directory on a disk that folds case are one), inside another, `/`, the home directory or one that holds it; or two with one id)
- `serve.remote_files` (exit 2: `--project` with `--allow-remote`)

### Disk projects (REQ-053)

- The [Files API](#files-api)'s codes: `files.unauthorized` (exit 2, HTTP 401: no token, or not this launch's)
- `files.not_found` (exit 3: no served project has that id; a `-f` file is `file.not_found`)
- `files.bad_path` (exit 2: a path that is not a clean relative slash path, a write that is not a temp file's name, a path through a dot directory or `node_modules` or a dot file but `gen/.manifest`, or a rename whose source is not a temp file this lease wrote)
- `files.too_large` (exit 2, HTTP 413: a request body, or a written file, over its cap, or a lease's writes over 10 000 files and directories or 64 MiB; a tree over the project caps is `project.too_large`, a schema API body `api.too_large`)
- `files.link` (exit 5: a write at, or a path through, a symbolic link)
- `files.changed` (exit 5: a precondition failed: the file, or the tree at `begin`, is not what the command read)
- `files.busy` (exit 5: another command holds the project's write lease)
- `files.lease_lost` (exit 5: a call's lease is not the project's live one)
- `files.unavailable` (exit 4: serve did not answer, or not with an envelope, in time; or serve's generic answer to a bug of its own)

### TUI (native only)

- `tui.no_terminal` (exit 2: stdin or stdout is not a terminal)
- `tui.bad_workspace` (exit 2: `--workspace` names none of the TUI's workspaces)
- `tui.failed` (the TUI stopped with an error; an internal failure, exit 70). In the TUI's problems panel only, never in an envelope: `tui.read_only` (a write to an archived project, refused)
- `editor.failed` (`$EDITOR` did not start, failed, or its file did not read back)
- `open.failed` (the browser did not open a link)
- `git.commit_failed` (Generate's commit: `git commit` failed; the message ends with its last lines of output)

### apply

- `apply.no_document`, `apply.too_large` (exit 2)
- `apply.not_in_document` (info: an element the document leaves out, kept; no hint) and `apply.id_in_use` (warning)
- `apply.would_change` (exit 1 from `apply --check`: one per element the document would create or update, then one per file it would write, located at the file; see [Checks](#checks))

### project restore's codes

- `project.bad_restore` (exit 2: the document does not read)
- `model.invalid` (exit 2: a path that is not a model file, or one named twice)
- `model.conflict` (exit 5: a file does not hold the bytes the document says it holds now, or the restored files would not load or would gain a structural problem; nothing is written)
- `confirm.required` (exit 2: without `--yes`)

### Edits (CRUD)

- `model.not_found` (exit 3: a reference names nothing)
- `model.ambiguous` (exit 2: it names several; the message lists them, the hint says how to narrow it)
- `model.exists` (exit 5: an add of an element that is there; `--if-not-exists` accepts it)
- `model.duplicate_name` (exit 5 from a rename or move onto a taken name; exit 1 from `apply`)
- `confirm.required` (exit 2: a removal without `yes`; see below)
- `model.bad_reference`, `model.bad_value`, `model.nothing_to_change`, `model.bad_type` (exit 2: bad arguments)
- `model.bad_value` read from a model file or an `apply` document (an `enum` item that is `null`, a bool or tagged `!!bool`, project-format.md, Enum items are strings): exit 1, like every other problem found in a document (`model.parse_error`, and `model.bad_value` for a bad `shard` in an `apply` document); exit 2 is for a bad argument

### Mappings

- `schema.wrong_kind` (exit 2: a property for an object, a type for a field)
- `schema.map.bad_field` (exit 2: a `--field` that is not `FIELD=PROPERTY`, names a field twice, or with a field target)
- `schema.map.too_large` (exit 2: more than 256 `--field` pairs)
- `schema.not_found` (exit 3)
- `model.schema_unchecked` (a warning: mapped with no database to check against)
- `model.format_unchecked` (an info: a field names a JSON Schema format DomainForge does not check, such as `date-time`; one per field, however many values it holds: [Formats](project-behaviour.md#formats))
- `schema.out_of_domain` (a warning, also from `validate`: a field's property is not defined on its object's type or any supertype)

### Config

- `config.unknown_key`, `config.invalid` (exit 2: `config set` refuses a value `config.Load` would, an `embed.url` that is not an http(s) URL with a host, an `embed.api_key_env` that is not a variable name, and a file it cannot edit safely)
- `config.unsupported_file` (exit 2: the user file is not `.yaml`/`.yml`)
- `config.unavailable` (exit 4: no config files on this platform, the browser)
- `config.unreadable`, `config.write_failed` (exit 4)
- `config.overridden` (a warning from `config set`: an environment variable or the project file outranks the user file for that key)

### Agent commands

- `agent.unknown_operation` (exit 3: `agent describe --op` names nothing)
- `agent.bad_markers` (exit 5: a file has the `domainforge:begin`/`end` marker lines other than once each, in order)
- `agent.not_text` (exit 5: the file is not UTF-8 text, e.g. UTF-16)
- `agent.bad_dir` (exit 2: the project's path from the work tree's root, which the guidance and the
  MCP snippets carry, has a control character, a line break or a backtick, or fails
  `model.CleanRelPath`)
- `agent.old_section` (info: the project directory, not the root, holds an `AGENTS.md` or skill file
  with a marked section from an earlier `agent init`; it is left as it is, remove it by hand)

### Generation

- `gen.blocked` (exit 1: the model has errors, so a run that writes generates nothing; a warning on a dry run)
- `gen.bad_config`, `gen.unknown_target` (exit 2: a `gen:` entry in `domainforge.yaml`, `--set` or `--output` that is not valid, located at the target's line)
- `gen.overwrites_edit` and `gen.not_generated` (warnings: a generated file edited by hand, or a file at a generated path the generators did not write; replacing or removing either needs `yes`, else `confirm.required`, exit 2)
- `gen.bad_manifest` (warning: `gen/.manifest` does not read)
- `gen.stale_output` (info: a file the manifest lists for a target that ran, outside where it writes now, as after its output moved: status `stale`, never written or removed; remove it by hand)
- `gen.dir_kept` (warning: a directory the run's removals left empty that it could not remove, another writer's file in it, a read-only parent or a link on its way; the run still succeeds, the files and manifest written)
- `gen.disabled` (info: `gen all` skipped a disabled target)
- `gen.sources_left_out` (info, at most one per run, the run's last problem, after the generators' findings, located at `domainforge.yaml`: sources that none of their target's `source_keys` reach are left out of the output: "3 sources are left out of openapi and jsonschema by default (published documents carry ref and url only)", or with a `source_keys` the file (or the run) sets, "2 sources are left out of jsonschema: they have none of the keys source_keys chooses (jsonschema: ref)"; each source counted once; no hint (whether to publish paths, lines or symbols is the person's call); a source with only a `note` is never counted (a note alone is a remark, not a citation); [generation.md, Which keys](generation.md#which-keys)). Reported by the runs that generate (`gen all`, `gen TARGET`, `gen run`, `generate`), not by `gen targets`, `gen trace`, `gen locate` or `gen check`; not for a model with no sources, nor for a source written with some of its keys left out. Distinct from `gen.tla_sources_dropped`
- `gen run --stat` (`generate` with `stat`): the same run with no diffs in `data` (each file's `diff` empty and `truncated` false; `added` and `removed` stay) and none printed: the headline and the file lines only. A gate with it (`--check --stat`) is the same gate
- `gen.out_of_date` (exit 1 from `gen run --check`: one per file a real run would create, replace or remove, the manifest included, located at the file; see [Checks](#checks))
- `gen.not_found` (exit 3: `gen trace` of a file no target generates)
- `gen.bad_location` (exit 2: not `FILE[:LINE|#POINTER]`, or past the end)
- `gen.trace_stale` (warning: the file on disk is not what the model generates now). `gen enable` and `gen disable` (CLI only) set `gen.<target>.enabled` in `domainforge.yaml` through the edit path, so they report `action` (`unchanged` when the target already is so) and dry-run like any edit; `gen set TARGET KEY VALUE` and `gen unset TARGET KEY` (CLI only, the same way; `element_ref.kind` is `setting`, its label `setting TARGET.KEY`) set or remove `gen.<target>.output` (key `output`) or `gen.<target>.settings.<key>`: an unknown target is `gen.unknown_target`, a key the target does not declare (`gen unset` also takes any key the file sets under the target's `settings`, to remove it, and `settings.KEY` for that key as written, whatever it is)
- `enabled` (hint: `gen enable|disable`), an empty value (hint: `gen unset`), control characters, Unicode format characters (Cf: a byte order mark, bidirectional controls, zero-width characters) or invalid UTF-8, a value not in the setting's list, not `true`/`false` for a yes/no, a URL with spaces, an output outside the project, over or inside a model file, with a name over 255 bytes or starting or ending with a space, through a symbolic link, inside a file, or a file where a directory goes (or the reverse), or a change after which `gen:` would not resolve (overlapping outputs) or `gen targets` would fail is `gen.bad_config`, a value over 1 KiB `model.too_large` (all exit 2); problems the `gen:` section already had are not refused, so a hand edit can be repaired; a set or unset that leaves `gen:` as it was but writes the project's pending normalisation (a hand rename) reports `updated` with the files (the text output's headline: "Normalised N files; setting T.K unchanged.").
  Text output and the TUI show Cf characters from hand-written files escaped (`\u202e`).
  `gen targets` also lists `generated`: every file `gen/.manifest` lists, and the manifest.
  `gen settings` (CLI only, read-only) lists each target's keys as the file sets them (the default otherwise) with `kind`, `values`, `doc`, `declared` (false for a key the target does not have) and each key's `problem`, and the problems `gen targets` would fail with as data (exit 0), so a `gen:` section that does not resolve can be shown and repaired.
  `gen locate ELEMENT` (CLI only, read-only) is `gen trace` the other way round: every run of generated lines whose source is the element or an element inside it (`direct: false`, a field of the object), by file then line.
  Findings, what a target cannot express natively: `gen.rule_extension`, `gen.rule_docs` (info)
- `gen.unresolved_type`, `gen.no_identity`, `gen.constraint_dropped`, `gen.pattern_dialect`, `gen.lifecycle_unbound`, `gen.unknown_event`, `gen.renamed_operation` (an operationId or path another operation has; this one gets a longer name)
- `gen.patch_transition` (with `transitions: patch`, a guard or an event payload a PATCH cannot carry) (warnings). The `tla` target adds, each a warning unless said: `gen.tla_untranslated` (part of a guard or rule is not TLA+, so it is an unknown boolean; also a delivery past 12 unknowns)
- `gen.tla_optional_field` (a read of, or `has()` on, a field that is not required: an unknown)
- `gen.tla_rounding` (double arithmetic CEL may round, or arithmetic on, or a finer value beside, a decimal with no declared `scale:`: an unknown)
- `gen.tla_coarse_ticks` (a timestamp or duration literal that is not a whole number of `time_ticks`: an unknown)
- `gen.tla_group_fallback` (a rules module's group past the checker's record cap is checked rule by rule: `gen check` reports it unchecked)
- `gen.tla_empty_domain` (a field's or machine's set is empty within the bounds: the module's `ASSUME` fails)
- `gen.tla_too_large` (a module over 4 MiB is not written)
- `gen.tla_bounds` (warning: an exact effect whose value can leave its field's domain within the bounds; [tla.md](tla.md))
- `gen.tla_sources_dropped` (a module that would pass 4 MiB with its source comments is written without them)
- `gen.tla_state_collision` (error: a machine whose states share a status value, whose status field is not text, or which shares its field with another machine, gets no module, nor does a flow driving it)
- `gen.tla_out_of_range` (error: a value past TLC's integers, ±2^31−1, refuses the module) and `gen.tla_literals` (numeric literals past 16 are not added to `Ints`; the header lists them)
- `gen.tla_wide` (info: a rules module's class of integer fields is not narrowed because a cap of narrowing is passed: it keeps `Ints`, exact but larger); its `int_min` above `int_max`, or more than 64 apart, is `gen.bad_config`. The `docs` target adds `gen.docs_diagram_omitted` (info: a machine's or flow's Mermaid diagram past the size caps is left out, its tables written) and `gen.docs_too_large` (warning: a page over 4 MiB is written as a stub). The `eval` target adds `gen.eval_unsupported` (warning: a rule or field constraint the evaluator cannot evaluate exactly, named with why; it evaluates as `unsupported`. An error under its `strict` setting, which then writes nothing, removes the target's files and fails the run, exit 1, a real run after writing the other targets; `gen run --check` fails, and `gen targets` shows the target's state `failing`)
- `gen.eval_too_large` (warning: the bundle or an evaluator file over 4 MiB, nothing is written; `json_schema`'s `ts/schemas.json` over it, only that file is left out) and `gen.eval_unloadable` (warning: the bundle does not load in the evaluator's runtime, a model past one of its caps; nothing is written); [generation.md, eval](generation.md#eval). `generate`'s diffs are capped: none for a new file, at most 8 KiB per file (`truncated: true`). See [generation.md](generation.md)

### TLA+ checker

- `gen check` (CLI only; [tla-checking.md](tla-checking.md#checking-the-tla-gen-check)): `tla.disabled` (exit 2: the tla target is not enabled; hint `domainforge gen enable tla`)
- `tla.unknown_module` (exit 3: `--module` names no module the target generates; the message lists them)
- `gen.blocked` (exit 1: the model has errors)
- `tla.violated` (a check of a `.cfg` that should hold is violated: the check, its depth and its actions, located at the `.cfg`, with the element's URI)
- `tla.check_fail` (the checker could not finish a check: a cap, an evaluation error; its code in the message)
- `tla.unchecked` (a module the generator refused, named with why, `--module` naming it included; or one problem for the checks the time budget left, naming `--timeout`'s value), all errors and the gate's failures (exit 1); a canceled `gen check` is `run.cancelled` (exit 4), as any canceled command, queued or in flight; `tla.unreached` (warning: a witness holds, so what it shows is never reached within the bounds)
- `tla.group_unchecked` (warning: a group of rules past the record cap was checked rule by rule, so the group's and every rule at once's verdict is `unchecked`, never a pass)
- `tla.stale` (warning: `gen/tla` on disk is not what the model generates now; what it generates was checked)
- `tla.clamped` (info: an option over the platform's cap, which was used)
- `tla.nothing` (info: nothing to check). A run's verdicts are data (`--report`, exit 0), each check with the checker's code when it could not finish. `tools/tlacheck` (the same checker for `tla-check.sh`) reports one of these as `problem` in its JSON line, exit 2: `tla.parse` (a module or `.cfg` that does not lex, parse or resolve: an unknown name, one defined twice or used before it is defined)
- `tla.unsupported` (a construct outside the subset, refused by name: [tla.md](tla.md))
- `tla.config` (a `.cfg` naming what the module does not declare, or a constant left without a value)
- `tla.extends_not_found`, `tla.assume_false`, `tla.eval` (an error TLC would stop on: values of different kinds compared, an argument outside a function's domain, a successor that does not give every variable a value, an infinite set enumerated)
- `tla.overflow` (an integer past 32 bits)
- `tla.too_large` (a cap on the input or the run: size, tokens, nesting, modules, states, memory, a set's size, nested calls)
- `tla.timeout`, `tla.cancelled` (its run's context was canceled; `gen check` reports a cancel as `run.cancelled`)
- `tla.deadlock` (with `CHECK_DEADLOCK` on)
- `tla.no_initial_state`

### Edit info

- `model.pending_fmt` (info: other files await `fmt`; the edit left them alone)
- `model.normalised` (info: the edit also wrote pending layout changes, listed)

### Renamed codes

Codes are renamed outright, with no aliases: an agent that branches on an old name must change.
Before a release so are commands, MCP tools' inputs and output fields: `gen diff` is `gen run`,
`object field mv` is `object field reorder`, `rule check` is `rule typecheck`, `rule report` is
`rule test --report`, `generate`'s `dry_run`
is `write` (inverted), and the rule cases a budget did not reach are `rule.not_run`, counted in
`not_run` (was `unchecked`). Not renamed: a generation's `dry_run` in its data (`GenOut`: whether
the run wrote), and `unchecked` wherever it means a rule whose evaluation needed an absent field
(`machine_simulate`'s and a flow run's `unchecked` list, a result `unchecked`,
`machine.rule_unchecked`). [CHANGELOG.md](../CHANGELOG.md) records every rename.

## Help and usage errors

`--help` and the usage errors are generated with the commands (`tools/opgen`, [model-internals.md,
What opgen renders](model-internals.md#what-opgen-renders)), so they cannot drift from what a
command takes. They are the CLI's business: MCP clients get the input schema instead, and the
SDK's own refusal (see [MCP](#mcp)).

- **Arguments.** A command's help shows, after its one-line summary, an `Arguments:` block: each
  positional argument as in the synopsis (`<object>`, `[dir]`) with its description, the same
  text as the tool's property. So `object field add --help` states the type grammar (`a
  primitive …; an object's name …; ref X …; list T`) and `rm --help` the reference grammar.
- **Examples.** The commonly used commands also show `Examples:`, each a command line that runs on
  the checkout example (`examples/checkout`) as written, with one comment line saying what it
  shows. A test runs every example on a copy of the checkout example and fails on a non-zero
  exit, so an example cannot rot. The `agent describe` catalog carries them (`examples`).
- **Booleans.** A boolean flag is listed as `--dry-run`, never `--dry-run[=true|false]`; an edit's
  patch boolean (a pointer field, set only if given) as `--required[=false]`, since `=false`
  is how it is cleared. The CLI renders the flag lists itself in its help template; pflag is not
  pinned.
- **Repeatable flags.** A list flag that repeats says `(repeat the flag)` after its description;
  one that splits says `(comma-separated)`. The tag's text never says either (MCP sends an array).

A usage error (`usage`, exit 2) names the command that failed, and its hint is that command's own
help, never the root's:

| What was typed | Message | Hint |
|---|---|---|
| an unknown verb under a group (`object shwo X`) | `unknown command "shwo" for "domainforge object" (did you mean show?)` | `domainforge object show --help` |
| the same with nothing near | `unknown command "frob" for "domainforge object"` | `domainforge object --help` |
| an unknown top-level command (`objects list`) | `unknown command "objects" for "domainforge" (did you mean object?)` | `domainforge object --help` |
| an unknown flag (`rule case add R-001 --exp pass`) | `unknown flag: --exp (did you mean --expect?)` | `domainforge rule case add --help` |
| a flag renamed without an alias (`flow simulate PlaceOrder --object …`) | `unknown flag: --object (did you mean --instance-payload?)` | `domainforge flow simulate --help` |
| too few or too many arguments (`object show`) | `object show takes <object>: got none` | `domainforge object show --help` |

- The verb suggestion is cobra's (`SuggestionsFor`: distance 2, or a prefix), the first one; the
  flag suggestion is the one flag the typed name begins (`--exp` for `--expect`), else
  `model.Nearest` over the command's flags, local and global, by long name
  ([project-format.md, Hints](project-format.md#hints) has its distances). The suggestion goes in
  the message, in the `(did you mean X?)` form other hints use, and the hint stays a command that
  runs: `--help` of the suggested command, which needs no arguments.
- A flag renamed or moved with no alias ([CHANGELOG.md](../CHANGELOG.md), Removed) is suggested
  by name from `renamedFlags` (`internal/cli/help.go`), before the nearest: `flow simulate
  --object` is `--instance-payload`, and `machine simulate`'s flow-run flags are `flow simulate
  --expect` and the rest. It is a suggestion only: the old flag still fails.
- The message is one line (cobra's multi-line "Did you mean this?" is not kept).
- Other usage errors (a bad flag value, a config value) keep their message and get the failing
  command's `--help` as hint, unless core gave one of its own.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | A gate did not pass ([Checks](#checks)): the model's errors (`validate`), a rule case (`rule test`), a state that is not a valid instance (`object check`), a TLA+ check that should hold violated or not finished (`gen check`), and with `--check` generated files out of date (`gen run --check`), a document that would change the project (`apply --check`), an expression that does not type-check (`rule typecheck --check`), a machine with error findings (`machine analyze --check`), a flow run that does not end as it expects (`flow simulate --check` or `--expect`); or a write the model's errors refuse (`gen.blocked`, a structural error) |
| 2 | Usage error: unknown command, bad flag or argument, invalid config value |
| 3 | Not found: project, object or schema term |
| 4 | The schema database or the embedding model is unavailable |
| 5 | Conflict with existing state |
| 70 | Internal error: a bug in DomainForge. Outside the 0–5 domain codes; report it |

## Checks

A gate is a command that exits 0 when what it checks passes and 1 when it does not, so CI needs no
`jq`. A report is a command that says what it found and exits 0 whatever that is. One rule decides
which a command is by default, its **polarity**:

- **A command whose last word is `test`, `check` or `validate` is a gate**: `rule test`, `object
  check`, `gen check`, `validate`. `--report` (`report: true` over MCP) makes it a report: the same
  run, every finding as data, exit 0.
- **Every other command that reports a verdict is a report**: `machine analyze`, `flow simulate`,
  `rule typecheck`, `gen run`, and `apply`'s comparison with the model. `--check`
  (`check: true`) makes it a gate. A gate takes no `--check` and a report no `--report`.
- **A command with no verdict takes neither**: `machine simulate` (a simulation reports, it does
  not judge), `rule scaffold`, `gen trace`, `gen locate`, `gen targets`, `gen settings`, `project
  show`, `source list`, `import list`, `schema suggest`, `db status`, `embed status`, the `list` and
  `show` commands.
- **The flags change the exit code and the envelope, never the run.** Neither changes what is run or
  the report's shape: a gate's data when it passes, and the report its failure prints, are the
  `--report` run's data, field for field (but `validate`'s counts: the gate counts a stale import pin as an error, the report as a warning). A command that cannot make its report (a bad argument, a model that does
  not load, `rule scaffold` of a rule that does not type-check, a write `gen.blocked` refuses) fails
  as it always has, with its own code and exit, gate or report.

A check that does not pass is a failure like any other (`ok: false`, `data` null, exit 1), and its
problems say what failed, the verdict first: one error problem per finding, located at its file
where it has one. In text mode the CLI also prints the report the check made on stdout, unless
`--quiet`; the problems go to stderr as always. A check that passes is the report's success
envelope. A report is a success (`ok: true`, exit 0) whose `data` carries the verdict and whose
problems are its findings at their severities, errors included.

Every command that reports, before and after S6 (cleanup 4):

| Command (MCP) | Before | Now |
|---|---|---|
| `validate` (`validate`) | exit 1 on any error; `--check` (`--strict`) also fails on stale pins | a gate: exit 1 on any error, a stale import pin included; `--report` the report (exit 0, `data.errors`, the problems, stale pins as warnings); no `--check` or `--strict` |
| `object check OBJECT --payload P` (CLI only) | a report; `--check` the gate | a gate; `--report` the report |
| `rule test RULE` (`rule_test`) | a gate (a case not as it expects) | a gate; `--report` the report (was `rule report --rule RULE`) |
| `rule test RULE --payload P` | evaluated and reported (exit 0) unless it cannot be evaluated (exit 1); `--expect` a gate on the result | without `--expect` an evaluation, not a gate: exit 0 with the result, `error` included; with `--expect` a gate on the result; `--report` with a payload is `model.bad_value` |
| `rule test` with no rule (`rule_test` without `rule`) | a gate | a gate, narrowed by `--object` or `--context`; `--report` the report (was `rule report`) |
| `rule report [--rule\|--object\|--context] [--check]` | a report; `--check` the gate | gone: `rule test [RULE] [--object O\|--context C] [--report]` |
| `rule check` | a report (`data.valid`) | gone: `rule typecheck`, a report; `--check` the gate (new) |
| `machine analyze MACHINE` | a report; `--check` the gate | unchanged |
| `flow simulate FLOW` (`machine_simulate` with `flow`) | a report; `--check` or `--expect` the gate | unchanged |
| `machine simulate` (`machine_simulate`) | a report, no gate (`check` with a machine is `model.bad_value`) | unchanged |
| `gen diff` (`generate`) | a dry run, a report (`data.up_to_date`); `--check` the gate | `gen run`, the same |
| `gen check` (CLI only) | a gate; `--report` the report | unchanged |
| `apply -f FILE` (`model_apply`) | a write; `--check` (`--check-unchanged`) the gate (a dry run) | `--check` the gate; no `--check-unchanged` |
| `rule scaffold` | a report; exit 1 when the rule does not type-check | unchanged (no report can be made) |

Each gate:

| Gate | Flag (MCP) | Passes when | Fails (exit 1) with |
|---|---|---|---|
| `validate` | always (`validate`; `--report`, `report`, the same run as data at exit 0) | the model has no errors, stale import pins counted as errors | each error problem, as `validate` reports it; the report is the counts (files, errors, warnings, info, not run) |
| `gen run [--target T,…]` | `--check` (`generate` with `check`) | a real run would write or remove nothing: every file of the targets, and `gen/.manifest`, is `unchanged` (or `stale`, which no run touches), and the model has no errors | `gen.out_of_date` per file a real run would create (`new`: missing), replace (`changed`: out of date, or edited by hand) or remove (`removed`: listed in the manifest, no longer generated), hint `domainforge gen all`; `gen.blocked` (an error here) first when the model has errors. Files under `gen/` that the manifest does not list and no target writes are not looked at |
| `apply -f FILE` | `--check` (`model_apply` with `check`) | applying the document would create, update and write nothing | `apply.would_change` per element it would create or update (`the document would update object Ordering.Order`), then per file it would write (`… would change (+2 -1)`); a project awaiting `fmt` fails on its files alone, hint `domainforge fmt` |
| `rule test` | always (`rule_test`; `--report`, `report`, the same run as data at exit 0) | a rule named: each of its cases is what it expects (or the payload's result is `--expect`'s); none named: every case of every rule it runs (with an expression and cases; `--object` and `--context` narrow it) passes, every rule type-checks and every case ran | `rule.test_failed` per case that fails or cannot be evaluated, `rule.type_error` per issue of a rule that does not type-check, `rule.not_run` (an error here) when the 30-second budget left cases unrun; with no rule named, the report is `rule test --report`'s |
| `rule typecheck` | `--check` (CLI only) | the expression type-checks (`data.valid`) | `rule.type_error` per issue (or the target's code, for `--field`); the report is `rule typecheck`'s |
| `flow simulate FLOW` | `--check`, `--expect END[@STEP]` (`machine_simulate` with `flow`, no `machine`, and `check` or `expect`) | the run ends `END` (`done`, `failed`, `stuck` or `interrupted`), at step `STEP` (its command or number) when given; `--check` without `--expect` expects `done` | `flow.unexpected_end` ("flow Ordering.PlaceOrder ended failed at step 2 (CapturePayment), not done"), located at the flow's file, then the run's info problems; the report is the run (project-behaviour.md, Running a flow) |
| `object check OBJECT --payload P` | always (CLI only; `--report` the same run as data at exit 0) | `ok` is true: no field issue, and no rule of severity error is `fail` or `error` (`unchecked` and `prose` rules pass) | `object.bad_field` per field issue (and one for a truncated list), `object.rule_failed` per failing or erring error-severity rule, then the warnings; the report is `object check --report`'s |
| `machine analyze MACHINE` | `--check` (CLI only) | the machine has no error finding (`data.errors` is 0); warnings pass | each error finding, as `machine analyze` reports it, then its warnings; the report is the analysis |
| `gen check` | always (CLI only; `--report` is the same run as data at exit 0) | every check of every module the tla target generates finished, and each that should hold (a `.cfg`'s) holds; witnesses (a `.witness.cfg`'s) may be violated, as they should | `tla.violated` per check that should hold and is violated, `tla.check_fail` per check not finished (a cap, an evaluation error), `tla.unchecked` per module the generator refused and per check the time budget left unrun; `gen.blocked` when the model has errors; a witness that holds is a `tla.unreached` warning, never a failure |

No old name is kept, flag or command: `--strict` (validate's), `--check-unchanged` (apply's) and
`--expr` (rule check's) are gone, and the `deprecated` tag that kept them goes with them (slices S5
and S7 remove the mechanism). `gen diff`,
`rule report`, `rule check`, `object field mv` and `rule.unchecked`'s budget
meaning are gone ([CHANGELOG.md](../CHANGELOG.md)).

- `gen run` is a dry run unless `--write` (`write: true`), which writes what it showed;
  `--check` is a dry run, so `--check --write` is `model.bad_value` (exit 2).
  `--yes` without `--write` changes nothing. The command a hint gives to
  write (`gen.out_of_date`'s, `confirm.required`'s with ` --yes`) is
  `domainforge gen all`, or `domainforge gen run --target T,… --write`
  for a run of named targets.
  `apply --check` is a dry run whatever `--dry-run` says.
- `gen run`'s data carries `up_to_date` (true when the run wrote, or a
  real run would write, or remove nothing) with or without `--check`, so
  an agent reads the verdict from a plain dry run at exit 0.
- `apply --check` is one-directional: elements the document
  leaves out are `apply.not_in_document` info, as for any partial
  document, and never fail it. Semantic errors the model already has do
  not fail it either (`validate` is that gate); structural ones refuse the
  document as they do for `apply` (exit 1). Export, then apply with the
  check, passes on any project that is formatted.
- `rule test`'s data has one shape, gate or report; what it holds
  follows whether a rule is named, never `--report`. A rule named: `rule`,
  `expression`, `results` (one per case, or the payload's), `passed`,
  `failed`, `evaluated`, and `issues` (why it does not type-check; then
  `broken` is 1 and no case ran), `rules` empty. No rule named: `rules`
  (each rule's run: `rule`, `object`, `uri`, `expression`, `results`,
  `passed`, `failed`, `not_run`, `issues`) and the totals `passed`,
  `failed`, `not_run` and `broken`, with `rule`, `expression` and
  `results` empty. The run is the same too: a named rule's cases run
  without the 30-second budget, as `rule test R` always has (`not_run` is
  0), every rule's within it. `payload`, `expect` and `expression` need a
  rule (`model.bad_value`, exit 2). `trace` changes no verdict and no exit
  code.
- `object check --report`'s problems are the gate's findings
  (`object.bad_field`, `object.rule_failed`, errors), then its warnings, as
  `validate --report`'s are its errors.
- `validate` fails on any error, a stale import pin (`import.changed`)
  counted as one; `validate --report` reports at exit 0 (`data.errors`
  counts the errors, the problems list them, a stale pin as a warning).
  `object check --report` and `machine analyze`
  report at exit 0 (`ok: false`, `errors: 2`); the gate changes no field of
  their report, only the exit code and envelope. Both are CLI only, as
  `rule typecheck` is: none is an MCP tool (an agent has
  `model_get`, `validate`, `rule_test` and `machine_simulate`; the tool count is
  capped), so they have no parity case, and the `agent describe`
  catalog lists `check` and `report` with their other inputs. `machine simulate` reports a rejected,
  unknown or blocked event and a failing rule as info at exit 0, so it
  is not a gate (`check` with a machine is `model.bad_value`, exit 2),
  nor is `flow simulate` without `--check` or `--expect` (any end exits 0).
  `gen check` is CLI only
  under the MCP tool policy for now: an agent with a shell runs `domainforge
  gen check --report --json` (the same envelope); its result is flat (no
  recursive type), so it can fold into `generate` later if MCP-only agents
  need it.

## Using DomainForge in CI

A job that fails when the model is invalid, a rule's cases fail, the
committed `gen/` is not what the model generates, or applying a
committed document (an export, or what an agent or a code extractor
wrote) would change the model. The last check is one-directional, as
`apply` is: an element the model has and the document leaves out is a
warning, not a failure. The schema.org
database is not needed: without one, mappings are not checked against it
(`model.schema_unchecked` warnings). Pin the actions to commit SHAs as
this repository does (the SHAs below are this repository's at the time
of writing; check them against the actions' releases) and pin the
DomainForge version you build with.

```yaml
jobs:
  model:
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version: stable
      - name: install domainforge
        run: go install github.com/SandwichLabs/domainforge/cmd/domainforge@VERSION # pin a release tag or commit
      - name: the model is valid
        run: domainforge validate --offline
      - name: every rule's cases pass
        run: domainforge rule test --offline
      - name: gen/ is up to date
        run: domainforge gen run --check --offline
      - name: the model already holds what model.yaml says
        run: domainforge apply -f model.yaml --check --offline
```

Scenario tests of a flow are `flow simulate FLOW … --check` (it must end done) or `--expect END[@STEP]`
steps, one per path (project-behaviour.md, Running a flow, shows the
checkout example's). Run them from the project directory, or add `--project DIR`. Add
`--json` to any step for the envelope; the exit code is the same.

## MCP

`domainforge mcp` serves the same operations over stdio, on the project
`--project` names, else the one [found](project-format.md#finding-the-project)
from the directory it starts in (once, at start). Each tool's structured
content is the same envelope the CLI prints with `--json`, and the tool result
has `isError: true` exactly when `ok` is false. A parity test
(`internal/cli/parity_test.go`) runs every case through both and compares the
JSON. MCP output schemas cannot be recursive, so tree output (`schema tree`) is a flat list with `parent` and `depth`.

One gap: when the MCP SDK rejects arguments before DomainForge sees them (a
missing required argument, an unknown property, a value of the wrong type),
the tool result is a plain-text error with no envelope. The inputs S6
replaced that agents still send are the exception ([Gone
inputs](#gone-inputs)): they get an envelope.

Each tool's annotations carry `readOnlyHint`. `destructiveHint` is set
(true) only on removals: `model_rm`, and `generate`, whose writes remove
the generated files the model no longer makes and, with `yes`, replace
files edited by hand. Other writes leave it unset, since `apply`, `rename`,
`fmt` and the rest change what is there and are not promised to be
additive.

Tools today (22; `TestMCP_ToolCount` caps the list, so a new tool needs a
reason), each with the operation behind it and its CLI command (the
`agent describe` catalog's `name`, `command` and `tool`; a docs test
compares this table with the catalog):

| Tool | Operation | CLI |
|---|---|---|
| `version` | `version` | `version` |
| `schema_search`, `schema_show`, `schema_tree` | `schema.search`, `schema.show`, `schema.tree` | `schema search`, `schema show`, `schema tree` |
| `db_status`, `db_pull` | `db.status`, `db.pull` | `db status`, `db pull` |
| `embed_status`, `embed_pull` | `embed.status`, `embed.pull` | `embed status`, `embed pull` |
| `project_init` | `init` | `init` |
| `validate` | `validate` | `validate` |
| `model_get` | `export` | `export` |
| `model_apply` | `apply` | `apply` |
| `model_fmt` | `fmt` | `fmt` |
| `model_rm` | `rm` | `rm` |
| `model_rename` | `rename` | `rename` |
| `schema_map`, `schema_unmap`, `schema_suggest` | `schema.map`, `schema.unmap`, `schema.suggest` | `schema map`, `schema unmap`, `schema suggest` |
| `rule_test` | `rule.test` | `rule test` |
| `machine_simulate` | `machine.simulate` | `machine simulate` (a flow run: `flow simulate`) |
| `generate` | `gen.run` | `gen run` |
| `trace` | `gen.trace` | `gen trace` |

A tool's name is the command's path joined by `_` unless the table says
otherwise; the `model_*` tools act on the whole model, and `generate` and
`trace` keep the names agents know.

- `rule_test` and `machine_simulate` are read-only and exist because an agent cannot run a rule's
  cases on a payload of its choosing, or step a lifecycle through events, with the others;
  machines, rules and flows themselves are added and changed through `model_apply`.
- `generate` is a dry run (every file's diff) unless `write` is true, and takes the `targets` to
  run (default every enabled one), `yes`, `stat` and `check` (the gate of [Checks](#checks));
  `model_apply` takes `check`, `validate` takes `report`, and `rule_test` runs every rule's cases
  when `rule` is left out (the same gate; `object` or `context` narrows it, and `report` makes any
  run of cases a report).
- `machine_simulate` with `flow` and no `machine` runs the flow's steps end to end (its output is
  `data.run`, the other fields then empty), taking the [flow-run inputs](#mcp-only-inputs). A
  flow run is that tool's mode rather than a tool of its own because it is a simulation over the
  same simulator, read-only, and an agent that steps a lifecycle reaches for that tool first.
- `trace` takes a `location` (`gen/openapi.yaml:42`, `gen/schemas/Order.json#/properties/total`)
  and returns the model element it comes from, then each enclosing one, with the project file
  and line that hold each.
- The CLI's `gen openapi`, `gen jsonschema`, `gen tla`, `gen docs`, `gen eval` and `gen all`
  (which write by default: `gen all` is `gen run --write`, and `gen TARGET` is `gen run --target
  TARGET --write` with `--output` and `--set` for the run) and `gen targets` are CLI only.

The fine-grained edit commands (`context …`, `object …`, `object field …`,
`term …`, `req …`, `machine …`, `flow …`, `rule …` but `rule test` and
`machine simulate`) are CLI only. Agents add and change elements with
`model_apply` (a partial document is a patch), read with `model_get`, and
use `model_rm` and `model_rename` for what `apply` cannot do: both take any
element by reference (`Context`, `Context.Object`, `Context.Object.field`, a
term, `REQ-nnn`, `From -> To` for a relation, `Context.Object#machine`,
`…#machine/State`, `…#machine/From:Event:To`, `R-nnn`, `Context.Flow`,
`Context.Flow/Command`, or a meta URI as problems carry it in `uri`; see
[project-behaviour.md](project-behaviour.md#identity-uris-and-references)), with an optional `kind`
to narrow an ambiguous one.
`model_rename` to `Context.Name` moves an object to another context.

An input the CLI reads from a file is a string argument over MCP: `apply
-f FILE` (or `-f -` for stdin) is `model_apply` with the file's text in
`document`. Paths are the CLI's business; MCP clients never pass one.

### Server instructions

The initialize result carries `instructions`: what an agent needs to find the loop from the tool
list alone. They are generated in core from the pieces `agent init`'s guidance is built from (the
reference grammar, the field types, the grounding loop), spelled for MCP, so the two cannot
disagree: `agentGuide`, one string literal today, becomes named consts that both join. In order:

1. The loop: `model_get` to read the model; write a document with only what changes;
   `model_apply` with `dry_run: true`, then without; `validate`; `generate` (a dry run unless
   `write` is true; with `write: true` it writes, as `gen all` does), and one sentence that
   `generate` takes no `dry_run` and `validate` no `check` ([Gone inputs](#gone-inputs)). `model_rm` (with
   `yes: true`) and `model_rename` remove, rename and move, which `model_apply` never does.
2. The apply document: a compact example (an object with two fields and a rule with one case,
   under ten lines of YAML) and one sentence on its shape: the document `model_get` returns,
   `contexts[].objects[].fields[]`, matched by `meta:` identity, else by name.
3. The reference grammar and the field types, as `agent init` writes them.
4. Reading results: branch on `ok` and problem `code`s (`isError` is `ok` false), never on
   `message`. A `hint` or a `next` entry is a CLI command. The instructions carry, generated from
   `Meta.Tool`, the commands that have a tool (`validate` → `validate`, `schema map` →
   `schema_map`, `gen run` → `generate`, …), and one sentence for the rest: an `add` or `edit`
   command (and `object field reorder`) is `model_apply` with the same change as a
   document, an `rm` is `model_rm`, an `object mv` or `rename` is `model_rename`, and a read
   (`object show`, `… list`) is `model_get`. Hints stay CLI commands.
5. Grounding in schema.org, as tutorial 05 §13 found a small model needs it: one object per
   request, the objects other objects hold first; `schema_suggest` with `object`, then with
   `type` for its fields; `schema_map` with `target`, `term`, `field` and `dry_run: true`, then
   without; `schema_unmap` with `target` and `custom: true` where nothing fits; `validate`.
6. Simulation: `rule_test` for a rule's cases or an expression on a payload, `machine_simulate`
   for a lifecycle, and, with `flow` and no `machine`, for a flow run.

They are at most 4 KiB (a test), and a test applies the example to a new project, as it does
`agent init`'s. Another holds every argument they name to the tool named before it, and each
call (`schema_map with …`) to its tool's required inputs. The command list adds `gen all` →
`generate` (`write: true`), which has no tool of its own. They name `domainforge agent describe --json` (CLI) for the full output schemas.

### Tool descriptions

A tool's description is its operation's summary, and each input property's description its
field's `jsonschema` text, both written for neither front end: no flag (`--dry-run`), no "repeat
the flag", no `@FILE`. A `NAME=PAYLOAD` string stays the MCP form of the repeatable inputs (an
event's, a step's): the `{name, payload}` objects MCP-03 suggests are deferred, since they change
the parity cases' inputs.

- A reference to another input is written `{{dry_run}}` in the tag or the summary and rendered
  per front end: `dry_run` on MCP and in the input schema, `--dry-run` (or `<machine>` for a
  positional) in `--help`.
- Text only one front end shows is written `{{mcp: …}}` or `{{cli: …}}`: the other drops it. A
  command or tool name is the common case (`{{cli:export}}{{mcp:model_get}}`), and
  `machine.simulate`'s flow runs the other: its summary and its `flow` and `interrupt`
  descriptions say what they do with no machine inside `{{mcp: …}}`, so `machine simulate --help`
  never describes a mode the command does not have.
- Only `{{` opens markup, up to the next `}}`; a `}}` outside markup is literal (payload
  examples end in them). opgen fails on a `{{name}}` the operation has no input for, on one naming
  an [MCP-only input](#mcp-only-inputs) outside `{{mcp: …}}`, and on a `{{` it cannot read.
- The MCP server builds each input schema itself and renders the descriptions with the same
  function, in core, that opgen uses for `--help` and the catalog's `input_schema`.

`model_apply`'s `document` says what it holds, since a client may not forward the
[instructions](#server-instructions): "the YAML or JSON document to apply: the shape
{{cli:export}}{{mcp:model_get}} returns (contexts[].objects[].fields[], glossary, requirements),
holding only what changes; elements match by meta: identity, else by name; e.g. {contexts: [{name:
Ordering, objects: [{name: Order, fields: [{name: notes, type: text}]}]}]}". On the CLI that is
the `-f` flag's usage, after "read". A test applies the inline example to the checkout example.

There are no deprecated inputs on MCP, and no aliases: `validate`'s `strict` and `model_apply`'s
`check_unchanged` are not in the input schemas, so the SDK refuses them as unknown properties. S6
removed the old names from the CLI too.

### Gone inputs

Two inputs S6 replaced are ones a small model sends anyway, having learnt `dry_run` from every
other write: `generate`'s `dry_run` (now `write`: a dry run unless `write: true`) and `validate`'s
`check` (now `report`: validate is a gate unless `report: true`). Each stays in its tool's input
schema as a property of any type, described `gone: use write (…); a call with dry_run is refused`,
only so that a call sending it, whatever its value (`dry_run: false` too), is refused with an
envelope rather than the SDK's bare "unexpected additional properties": `ok: false`, one
`model.bad_value` per gone input (`generate takes no dry_run: use write (generate is a dry run
unless write: true)`, hint the CLI command), exit 2, and nothing run. They are never aliases. The
table is `core.GoneInputs` (MCP only: the CLI never had them as these names, and `agent describe`
lists what a tool takes, so the catalog test sets them aside); the server instructions say so in
one sentence; `TestMCP_GoneInputsRefused` sends each, both values, and checks the envelope and
that the project is untouched.

### MCP-only inputs

`machine_simulate` stands for two commands, `machine simulate` (a lifecycle) and `flow simulate`
(a flow run), so the tool count stays 22. On the CLI each command shows only its own inputs; the
tool takes both:

| Input (MCP) | `machine simulate` | `flow simulate` |
|---|---|---|
| `machine` | `<machine>`, required | (none: no machine is a flow run) |
| `from`, `event`, `object` | `--from`, `--event`, `--object` | |
| `flow` | `--flow` (simulate in this flow) | `<flow>` |
| `instance` | `--instance` | |
| `interrupt`, `interrupt_payload` | `--interrupt`, `--interrupt-payload` | `--interrupt`, `--interrupt-payload` |
| `instance_payload` (an instance's starting object, `INSTANCE=PAYLOAD`; was `instance_object`) | | `--instance-payload` (was `--object`) |
| `payload`, `failure`, `failure_payload`, `interrupt_at`, `expect`, `held`, `check` | | `--payload`, `--failure`, `--failure-payload`, `--interrupt-at`, `--expect`, `--held`, `--check` |

- The flow-run fields are tagged MCP-only on `machine.simulate`'s input, and `machine` optional on
  MCP only (required on the CLI). The operation names `flow.simulate` as the command that offers
  them on the CLI, and opgen checks that each MCP-only field has a field of the same JSON name
  and type there, so the two cannot drift.
- Core is unchanged: with no machine, `machine.simulate` runs the flow, and a flow-run input given
  with a machine is still `model.bad_value`.
- The parity test runs a flow run as `flow simulate … --json` on the CLI and as `machine_simulate`
  with `flow` and no `machine` on MCP. It compares the CLI's `data` with the tool's `data.run`
  (the tool's other data fields empty), and `ok`, `problems` and `next` as they are.
- `cliform` (the TUI's command log) refuses a `machine.simulate` input only MCP can send, naming
  `flow simulate`; no front end in process sends one.

### Output schemas and the size of the tool list

A small model reads the whole tool list before the user speaks, so the list has a byte budget.
At 85cd6a6 the `tools/list` result was 149,457 bytes of compact JSON: input schemas 12.5 KB,
output schemas 132 KB (`machine_simulate`'s 36.6 KB, `model_get`'s 13 KB, `rule_test`'s 9.6
KB), and even `version`'s was 1.8 KB, mostly the envelope and its problem definition repeated.

- **No output schema** for `version`, `db_status`, `db_pull`, `embed_status`, `embed_pull`,
  `model_fmt`, `model_rm`, `model_rename`, `schema_map` and `schema_unmap`: an agent reads their
  data and does not branch on its fields (the last four return one edit result, 5,510 bytes of
  schema each, read for its diffs and problems). Their structured
  content is unchanged (the same envelope): their handler's output type is `any` (where the
  others' is `contract.Envelope[Out]`), so the SDK neither advertises nor checks a schema.
- **Every other output schema is cut below two levels under `data`**: `data`'s properties keep
  their schemas, but their own properties (or their items' properties) are only
  `{"description": "…"}`, the description kept (`core.CutSchema`). The SDK checks a tool's output against the schema
  it advertises, and a cut part accepts any value, `null` (a nil pointer or slice) included, so
  the check can never fail on it. The envelope's `ok`, `problems` and `next` are kept whole.
- **The budget**: `TestMCP_ToolListBytes`, beside `TestMCP_ToolCount`, measures the compact JSON
  of the `tools/list` result plus the server instructions, and fails above its cap. The cap is
  set when it lands, at the measured size rounded up to the next KiB: 85 KiB, for 86,010 bytes,
  and raising it needs a reason, as a new tool does. S6's descriptions grew it to 2 bytes under;
  leaving out the four edit tools' output schemas brought it to 65,701 bytes (21,339
  under the cap), and the descriptions keep their meaning rather than being cut to fit.
- `agent describe` keeps the full schemas. The catalog test compares each tool's input schema with
  the catalog's as it is (the [gone inputs](#gone-inputs) set aside), and its output schema with
  the catalog's after the same cut; for the ten tools above it checks that none is listed.

## Agents

`agent describe` (CLI only) returns the catalog of every operation, generated
by `tools/opgen` from `core.Operations()` into
`internal/core/zz_catalog_gen.json`, so it cannot drift from the commands:

| Field | Meaning |
|---|---|
| `operations[]` | `name`, `command` (CLI path), `usage`, `tool` (MCP tool name, `null` when CLI only), `summary`, `read_only`, `destructive` (needs `--yes`), `args` and `flags` (each with the input `property` it sets; `file` flags take a path or `-`, while MCP takes the content), `input_schema` (the JSON Schema MCP serves; an [MCP-only input](#mcp-only-inputs) is in it and in no flag), `output_type`, `examples` (the command lines `--help` shows, each with its comment) |
| `schemas` | each output type's JSON Schema, of the envelope's `data`, keyed by `output_type` |
| `global_flags`, `exit_codes`, `envelope` | the flags every command takes, the exit-code table below, and the envelope rules |

`--op` narrows it to one operation, given by dotted name (`object.add`),
command path (`object add` or `domainforge object add`) or tool
(`model_apply`). A test compares every input and
output schema with what the MCP server lists (the output schemas after the server's collapsing:
[Output schemas](#output-schemas-and-the-size-of-the-tool-list)); the catalog's are the full ones.

`agent init` writes guidance for coding agents into `AGENTS.md` at the
root of the git work tree holding the project (where agents start), or
in the project directory when it is in none (see below), between `<!-- domainforge:begin -->` and `<!--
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

Where it writes:

- **The root.** The nearest directory, the project's (real) directory
  included, that has a trusted `.git` entry (a directory, or a file: a
  linked worktree, a submodule; trusted as the project search defines it,
  [project-format.md](project-format.md#finding-the-project)), at most 64
  levels up: the walk `sources.base` already makes (`checkBaseInTree`),
  one shared helper, `workTreeRoot`. It stops at the home directory as
  the search does (compared as directories, `Deps.SameDir`): home is never looked at, so
  a dotfiles `~/.git` is never the root and the walk ends with none.
  With none, the root is the project directory, as today; `agent init`
  never writes `~/AGENTS.md` unless the project is home itself. In the browser (no
  `OpenFiles`) it is the project directory. The root's files are opened
  through `Deps.OpenFiles(root, false)`, so they are written as the
  project's are: never through a symbolic link, temporary files by
  `model.WriteTemp`.
- **The project's path from the root**, `REL`: slash-separated, relative,
  `.` when the root is the project directory. A `REL` that fails
  `model.CleanRelPath`, or has a control character, line break or
  backtick, is refused (`agent.bad_dir`) before anything is read: it
  would break the Markdown and the snippets.
- **With `REL` `.` the output is byte for byte today's**: the same
  section, snippets and paths.
- **Otherwise** the section gains one paragraph after its first: ``The
  DomainForge project is in `domain/`: run `domainforge` from there, or
  pass `--project domain` from here (the commands below leave it out).
  Start the MCP server with `--project domain` too.`` (a `REL` that needs
  quoting for a shell is quoted with `textsafe.ShellQuote` wherever it is a
  command's argument). Every snippet carries it after `mcp`: `claude mcp
  add domainforge -- domainforge mcp --project domain`, `"args": ["mcp",
  "--project", "domain"]` (JSON- and TOML-escaped as each format needs).
  The path is relative to the root, which is the directory Claude Code
  and VS Code start a workspace's server in; a client that starts it
  elsewhere (Claude Desktop) needs an absolute path, which the snippet's
  `file` note says. Codex's snippet goes in `~/.codex/config.toml`, which
  is global, so its `--project` is the project's absolute real path
  (`"args": ["mcp", "--project", "/home/you/helpdesk/domain"]`), and its
  `file` note says so. The section still has no version or date, so a second
  run is `action: unchanged`.
- **Paths in the result** (`files[].path`, the diffs' `a/` and `b/`) are
  relative to the root; `data.root` (new) is the root relative to the
  project directory (`.`, `..`, `../..`, …).
- **No project in the directory** (`agent init` at a repository root
  before `--project` or any project: tutorial 4 runs it so today) is
  unchanged: the root is the work tree's, `REL` is the path from it to
  the current directory (`.` at the root), and the guidance names no
  `--project`.
- **One section per file; the last run wins.** A repository with
  several projects has one marked section: `agent init` for a second
  project at the same root replaces it (its `REL` wins), and a line of
  the user's own outside the markers can name the others.
- **An earlier run's files in the project directory** (`domain/AGENTS.md`
  or its skill file holding the markers) are left alone, with an
  `agent.old_section` info problem naming each.
- The marked-section rules above are unchanged.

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
- `embed.url`, `embed.api_key_env`, `db.url`, `db.auto_pull` and
  `import_roots` are user-only: they come from flags, the environment or
  the user file, and a project's `domainforge.yaml` that sets one fails
  every command with `config.invalid` (the config commands report it as a
  warning, hint `domainforge config set KEY VALUE`). `import_roots` is the
  directories a project's imports may be read from
  ([project-federation.md](project-federation.md)): absolute
  paths joined by the OS's list separator (`DOMAINFORGE_IMPORT_ROOTS`), at
  most 64, each at most 1 024 bytes, never the home directory or a
  volume's root; empty (the default) allows no import.

A config file that does not load stops every other command with
`config.invalid`, whose hint is `domainforge config path`; the config
commands (all four) still run and report the error as a warning, so `config
set` can repair it. A bad flag or environment variable is still a usage
error (exit 2) for them too.

## Edits

The edit commands share one write path, and what it guarantees (dry runs,
narrowed writes, the safety net, gating, the problems a change introduces,
confirmation, idempotency and the `EditOut` result) is specified once, in
[project-format.md](project-format.md#edits).

## TUI

The TUI (`domainforge tui`, native only) runs the same operations in
process; what it runs and logs for each workspace is in
[tui.md](tui.md#what-it-runs). `project restore` (below) is its undo.

## Projects

The project commands (CLI only; `project restore` below is the TUI's undo)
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
  would write, like `duplicate --dry-run`, and makes nothing. Without
  `--dry-run`, init makes the directory and its missing parents, as
  `duplicate` does: everything is checked first with nothing made, a
  write that fails removes the directories it made (while empty), and it
  never makes one through a symbolic link. `project.linked_dir` (exit 5),
  for every command that opens the directory, dry runs of init and
  duplicate included, so they refuse as the write would: a project
  directory that does not exist and whose nearest existing name is a
  link; a dangling link at the directory itself; and a `..` that would
  leave a link (`sl/../x` is the link target's parent's `x` to the OS,
  `./x` to a lexical clean), whether or not the directory exists. The
  path is resolved once, and that one path is made, opened and cleaned
  up; natively it is made through an `os.Root` on the nearest existing
  directory (`store.MakeDir`). Only that nearest name is checked:
  `link/existing/new` is made, as are paths under a system link such as
  `/home`.

`init --template NAME` starts a project from an embedded template: `blank`
(the default), `crud`, `commerce` (the checkout example), `booking` and
`event-sourced` ([project-format.md](project-format.md#templates)).

## project restore

`domainforge project restore --file restore.json --yes` (CLI only) puts
model files back to recorded bytes. It is the undo and redo of the TUI and
the playground, and one of the writes that skip the edit path
([model-internals.md](model-internals.md#writes-that-skip-edit)): it does not
render the model; what it writes is the record.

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
smoke test, not a tuning set; a labelled set is to replace it.

## Browser playground

The playground (`domainforge serve`, `web/`) runs the same CLI in a Web
Worker. Two contracts sit around it; both keep the CLI's envelope and
field names, so a page or a hosted deployment later reads the same JSON.

### Playground worker protocol

The page posts `{id, type, ...}` to the worker (`web/worker.js`) and gets
exactly one reply `{id, ...}` per request, in the order sent: the worker
handles one request at a time, except `exprLex` (the expression editor's
lexer, pure and quick, answered at once so highlighting never waits behind
a run), `diagram` (the Flows Diagram's layout, pure, answered at once), `complete` (the command sheet's completion, pure, answered at once), `disk` and `stamp` (disk projects, below: a token kept, a fetch) and `cancel` `{target}`, which is
answered at once (`{ok, cancelled}`): a target run in flight has its
context cancelled, a target still queued is answered at once (out of
order) with exit 4 and `run.cancelled` and never runs, and any other target
is a no-op (`cancelled: false`). A run cancelled while it ran ends
`run.cancelled` (exit 4, message `cancelled`), never 70.
Messages without an `id` are status pushes `{type: "status", project,
label, writable, engine?, load_ms?, limits?: {files, bytes, archive, expr, argBytes, payload,
simEvents, sources, effects, suggestTargets, severities, expectations} (`bridge.Limits`), templates?: [{name,
title, summary, contains}], error?, fatal?,
changed?, files?: "changed", projects?: "changed", removed?, notice?}`: `changed` when the lock
came to this tab, `files: "changed"` when the tab holding the project's
lock wrote (a `BroadcastChannel` per project), `projects: "changed"` when
another tab created (its `init` wrote), imported, duplicated, renamed or
removed a project (the `BroadcastChannel` `domainforge:projects`; the page
reloads its list), `removed` (with `notice`) when the project this tab
waited on was removed in another tab (the tab closes it rather than take
its lock; `was renamed to NEW in another tab` when a rename removed it),
`fatal` when the engine is gone. `project` is the open project's key: its OPFS name, or `disk:<id>` for a disk project (no OPFS name has a colon; [playground.md, Disk projects](playground.md#disk-projects)), and `label` what messages call it (the disk project's name; never its id or a path):
every request in flight and after is answered `{ok: false, fatal: true,
error}` and the page offers a reload.

| type | request | reply |
|---|---|---|
| `run` | `argv: [..]` or `line: "..."` (split by `cliform.Split`, one leading `domainforge` dropped); `files?: {path: content}`; `stdin?`; `inproc?`; `stamp?`; `guard?`; `guardShown?`; `expect?` | `{argv, line, exit, stdout, stderr, wrote, inproc?, stamp?, diskStamp?}`: `line` is the command as the CLI prints it (`cliform.Line`), `wrote` whether it changed the project's files, `stamp` (with `stamp: true`) the fingerprint of the project's files as the command loaded them, and for a disk project `diskStamp` the files API's stamp of the tree it loaded (what `stamp` below is compared with) |
| `cancel` | `target`: a run's id | `{ok, cancelled}` at once |
| `exprLex` | `text`, `cursor` (UTF-16 units) | `{ok, roles, in_string, token_start, token}` at once (`internal/exprlex`, the TUI's lexer): `roles` has one digit per UTF-16 unit (0 plain, 1 identifier, 2 function, 3 operator, 4 string, 5 number); `in_string` (the cursor is inside a string literal or a `//` comment) and `token_start`/`token` (the field path before the cursor) are for completion; text over `core.MaxCheckExpr` units is `{ok, error: "too_large"}` |
| `diagram` | `machine` (a machine as `export` has it, JSON) | `{ok, layout}` at once (`internal/diagram`, the TUI's layout, no focus): `layout` is JSON `{rows, roles, boxes: [{name, x, y, w, h}], edges: [{key, row, x, cells}], other: [{key, kind}], width, height, heavy}`; a row is one code point per cell (a wide rune's tail is U+0000), its roles one digit per cell (`internal/diagram`'s roles), `heavy` the light-to-heavy glyph pairs the focus is drawn with; JSON over 1 MiB (checked on the length first), over 300 states or 1 000 transitions or a canvas over 4 Mi cells is `{ok, error: "too_large"}`, anything else that is no machine `{ok, error}` |
| `complete` | `line`, `cursor` (UTF-16 units) | `{ok, start, end, items: [{text, kind, usage}], command, usage, summary, read_only, dry_run, preview?}` at once (`internal/bridge`'s `Complete` over the generated catalog): `items` (at most 50, `kind` `command` or `flag`) replace `start`..`end`, the word the cursor ends: the next word of a command's path while the line names none, else the command's flags and the global ones not given already (a repeatable one again); none in a word with a quote or a backslash, inside an open quote, after `--` or for a flag's value. `command`, `usage`, `summary`, `read_only` and `dry_run` (the command has `--dry-run`) describe the command the line names (`""` and false for none); `preview` is the whole line's argv with `--json --dry-run` after the command's path and the line's output flags (`--json`, `--output`, `-o`, with their values) left out, only when it splits into at most 4096 words of at most 64 KiB in all and names a command with `--dry-run` that gives neither `--dry-run` nor `--help` and does not end on a flag waiting for its value. A line over `cliform.MaxLine` is `{ok, error: "too_large"}` |
| `attach` | `files: {path: content}` | `{ok, files: n}`: the files every later run's file flags read (a run's own `files` replace them) |
| `disk` | `token`, `filesApi` | `{ok, token: bool}` at once: the files token the page read from the URL's `#t=` (workers have no `sessionStorage`) and the files API's base; without a token no files API call is ever made |
| `stamp` | `project` (a disk project's key) | `{ok, project, stamp}` at once (a fetch of `GET /api/files/{id}/stamp`, outside the queue, never behind a run); `{ok: false, stale: true}` for a project that is not the open one (nothing sent); a failure `{ok: false, code, error}` |
| `copy` | `project` (a disk project's key), `dest` | `import`'s reply (`kind: "zip"`, the disk project's export as the archive): a new OPFS project `dest`, opened; the disk project is not changed |
| `list` | | `{ok, projects: [names], incomplete: [names], disk: [{key, id, name, status, files, bytes, held}], diskError, diskToken, project, writable}`: `disk` is `GET /api/files/`'s list (none, and nothing sent, without a token: `diskToken` false; `diskError` why it could not be read), `held` whether another tab of this browser holds its Web Lock (`domainforge:disk:<id>`); only finished projects (a `domainforge.yaml`, no import marker); imports, duplicates and renames that never finished (the marker) are removed here by a tab that can take their lock; `incomplete` names the other directories no tab holds (no `domainforge.yaml`, empty, or a marker that would not go) |
| `create` | `project` | `{ok, project, writable}`: the name's lock taken first, then made in OPFS and opened under it (an empty directory of that name is reused; an incomplete one refuses) |
| `open` | `project` | `{ok, project, writable}`; refused for a directory without `domainforge.yaml` or with the import marker; a disk project (`disk:<id>`) only while serve lists it `ok`, with its Web Lock `domainforge:disk:<id>` taken `ifAvailable`, else read-only, waiting for it (writable when it comes, only if still `ok`; else closed with `removed` and a notice) |
| `close` | | `{ok, ...}` |
| `remove` | `project`, `ident?` | `{ok, ...}`; refused for a disk project (CLI only; so are `rename` and `duplicate`), while another tab holds the project, for a name that is not there, and when `ident` is given and the project's is another now |
| `ident` | `project` | `{ok, project, ident}`: the SHA-256 of its `domainforge.yaml` (empty when it has none) and its file count, as `HASH:COUNT`, for a delete or rename form to send back |
| `files` | `sizes?`, `project?` | `{ok, files: {path: text}}`: the open project's files, without `model.WriteTemp`'s temp files; with `sizes: true`, `{ok, project, files: [{path, size}]}` for `project` (default the open one): a listing in path order, no lock taken, temp files and the import marker left out; a disk project's from its `sizes` (`GET /{id}/sizes`, no file's bytes), the open one's text from its `tree` |
| `info` | `project` | `{ok, project, files, bytes, yaml, held, mine}`: a walk of a finished project's directory (file count, total size, whether it has `domainforge.yaml`) and whether another tab holds its lock now (`navigator.locks.query`, which takes nothing); never its lock, never a load; a disk project's is serve's list entry: `{ok, project, disk: true, name, status, files, bytes, yaml, held, mine}` |
| `duplicate` | `source`, `dest`, `name?` | `{ok, run: {argv, line, exit, stdout, stderr}, project, writable}`: core's `project duplicate /projects/SOURCE /projects/DEST [--name NAME] --json`, the source opened read-only and read consistently (below), the destination made under its own lock with the import marker first and removed again on any failure; the open project stays open. Only this request gives the bridge directories besides the open project (`others`) |
| `rename` | `project`, `to`, `ident?` | `{ok, from, to, warning, project, writable}`: the project's directory copied to `to` (bytes; OPFS directories have no `move()`) under both names' locks with the import marker on the copy, the marker removed (the commit), then the old directory marked and removed (a failure after the commit is `ok` with `warning`); refused while another tab holds the project, when `to` exists or is incomplete, when `ident` is given and differs, and in a tab that has the project read-only. The open project reopens as `to`, keeping its lock throughout |
| `status` | | `{ok, project, writable}` |
| `export` | `specsOnly?`; `project?`; `expect?` | `{ok, data: Uint8Array, files: [paths], name}`: the open project as a zip (read-only tabs too), or `project`, another finished project; a disk project's (`ok` only) from one `tree` through the bridge, skipped entries left out, `name` its name as a file name |
| `import` | `project`, `kind: "zip"` with `data` (the archive's bytes), or `kind: "document"` with `data` (text) and `filename` | `{ok, files: n, skipped: [{path, why}], wrapper, runs: [{argv, line, exit, stdout, stderr}], project, writable}`; a refusal is `{ok: false, code, error, runs}` |

A failed non-`run` request is `{id, ok: false, error}`.

A read of a project another tab may be writing (`export` of another
project, or a read-only tab's of its own, and `duplicate`'s source) is
consistent: under this tab's own lock, else under the lock taken
`ifAvailable`, else between two equal signatures of the directory (each
entry's path, size and last-modified time), tried up to five times, then
refused `{ok: false, error: "X is being written in another tab; try
again"}`. A rename's broadcast is `{changed, renamed: [old, new], names}`;
create, import, duplicate and open broadcast `names` (the names that are
projects now).

Under the worker, the wasm build's `domainforge` object (`internal/bridge`)
answers one reply shape, which the worker maps onto the rows above:
`run(argv, opts)` (`opts.others`: at most two `/projects/<name>` directories, each `true` writable or `false` read-only, that the command may open besides the open project; anything else refuses the request; `opts.filesApi` and `opts.token`: the files API's base and the launch's token, for a `/disk/<id>` project, on which `init`, `project delete` and `project duplicate` are `project.unavailable`) resolves `{exit, stdout, stderr, wrote, inproc?, stamp?}`
always, a request it refuses included (exit 2, `stderr` `error: …`,
`wrote: false`); `exportZip`, `checkZip` and `importZip` resolve `{ok:
true, ...}` or `{ok: false, code, error}`, where `code` is the first
problem's code, `""` when the failure carries none (a malformed call) and
`internal` for a panic; `split` is `{argv}` or `{error}`, `exprLex`, `diagram` and `complete` the row's
fields or `{error}`, `line` a string (`""` for anything but an argv).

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
usage error (exit 2, `guard is not a stamp`), never dropped. With `guardShown: true` the
guard is the stamp of what the page showed rather than of a dry run (the
snapshot's, taken with its `export`: Rules' removal or edit of a case named
by its number), and the refusal is `page.changed_since_shown` (exit 5, `the
project changed since this was shown; nothing was written: look again, then
retry`), the TUI's `tui.changed_since_shown`.

`export` zips the open project (`internal/bundle`): `domainforge.yaml`, the
glossary, the requirements, everything under `contexts/` and `gen/`, and
the generated files `gen/.manifest` lists anywhere else; never a temp file, and never an entry a disk project skips (a dot file or directory, `node_modules`: [Files API](#files-api)).
`specsOnly` keeps the files the manifest lists and the manifest. The zip is
deterministic: entries in path order at the top (no wrapper folder, no
directory entries), deflated, mode 0644, modified 1980-01-01 00:00 UTC, so
the same files give the same bytes, and export, import, export gives them
back. A file an import would refuse (its name fails the import's name
rules, or two spellings of one directory) fails the export instead:
`bundle.unexportable` (exit 2), so every export imports.

`import` makes a new project (never an existing one: `exists already`).
A zip is checked whole before anything is written, and refused (exit 2
codes, `{ok: false, code, error}`, nothing created):

| code | when |
|---|---|
| `bundle.not_zip` | not a zip, a corrupt entry, or a central directory whose headers do not fill exactly the count and size its end record states |
| `bundle.too_large` | the archive over 272 MiB; over 10 000 entries (counted from the central directory before it is parsed, found exactly as `archive/zip`'s `readDirectoryEnd` finds it: the end record in the last 1 KiB then 65 KiB, the zip64 locator only when the end record has a sentinel and the locator names disk 0 of 1, the same base offset, each header whole); an entry over 16 MiB declared or read (each read through a LimitReader); all entries over 256 MiB; a path over 32 directories deep; the project over 10 000 files and directories |
| `bundle.bad_name` | any entry: a name that is empty, over 1 024 bytes, not UTF-8, with a control character (C0, DEL, C1, NUL), a backslash, a leading `/`, a drive letter, or an empty, `.` or `..` segment; an imported path also: anything but printable ASCII, a segment over 255 bytes, a `:`, a segment ending in a dot or a space, a Windows device name (CON, PRN, AUX, NUL, COM1–9, LPT1–9, any extension, any case) |
| `bundle.bad_entry` | a symbolic link, device, pipe or other non-regular entry, an encrypted entry, a method other than stored or deflated, a directory entry with content, an entry holding other than it declares |
| `bundle.duplicate` | two entries naming one path ignoring case, a file that is also a directory, or two spellings of one imported directory ignoring case |
| `bundle.not_project` | no `domainforge.yaml` at the top, or in the one folder at the top |
| `bundle.write_failed` | a write failed (exit 4); every file the import created is removed |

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
envelope. A file flag (`apply -f NAME`) and a payload's `@NAME` ([Payloads from a
file](#payloads-from-a-file)) read `files[NAME]`, and `-f -` or a payload's `-`
reads `stdin` (once per run); a missing name is `file.not_found` (exit 3), content over
16 MiB is `apply.too_large`, at most 16 files. `inproc: true` adds `inproc`:
the operation's data as JSON with its in-process fields (`FileChange.old`
and `new`, `GenFile.hunks`, `data`, `full_diff`, a trace node's `shown` and
`text_line`; bytes base64); stdout is
unchanged. In a tab that does not hold the project's lock every operation
that is not read-only (dry runs included) fails `project.read_only` (exit 5).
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


### Files API

REQ-053; [playground.md, Disk projects](playground.md#disk-projects)
holds the rules: the reads and the conditional tree, the writes and the
lease, a disk project's imports. `domainforge serve
--project DIR` (repeatable) answers under `/api/files` for those
directories only; without `--project` nothing is mounted there. Envelopes
as the Schema API's, with the exit code in `X-Domainforge-Exit`; HTTP
statuses follow it (0 → 200, 2 → 400, with 401 for `files.unauthorized`,
403 for `api.forbidden` and 413 for `files.too_large`, 3 → 404, 4 → 503,
5 → 409), and a conditional `tree` that is unchanged is 304 with no body.
The schema API's guards apply (loopback `Host`: with `--project` the
playground's check answers a bad one with a plain-text 421 first, the
files API's own 403 `api.forbidden` behind it; same origin, JSON POSTs
only, 16 requests in flight, else `api.busy`), and every request carries
the launch's token as `X-Domainforge-Token` (the URL serve prints has it
in its fragment, `#t=<base64url>`, 32 bytes); missing or wrong is
`files.unauthorized`, before a slot is taken. Paths are slash paths
relative to the project (`fs.ValidPath`, not `.`); data is base64; a hash
is the lowercase hex SHA-256 of a file's bytes; a stamp is an opaque string
of at most 128 bytes; an id is 16 lowercase hex digits (the SHA-256 of the
directory's real path); no response names a server path.

| request | data |
|---|---|
| `GET /` | `{projects: [{id, name, status, files, bytes}]}`: `status` `ok`, `incomplete` (no `domainforge.yaml`: it does not open) or `missing` (the directory no longer opens); `name` the project's, else the directory's base name |
| `GET /{id}/tree` | `{name, files: [{path, size, sha256, data, mtime_ns}], dirs: [path], links: [{path, target}], skipped: [{path, kind, size, why}], case_insensitive, stamp}`: one walk that follows no link, `.git` and temp files left out entirely, dot entries and `node_modules` listed in `skipped` and never read (but `gen/.manifest`); `kind` is `file`, `dir` or `other`; `ETag: "<stamp>"`, and `If-None-Match: "<stamp>"` answers 304 when the stamp is unchanged |
| `GET /{id}/stamp` | `{stamp}` (B's change notice) |
| `GET /{id}/sizes` | `{files: [{path, size}]}`: the files a `tree` would read, in path order, from a walk that reads nothing (the list's: no data, no hash; skipped entries left out); it does not wait for a lease (a listing); the tree's caps (`project.too_large`). The Projects workspace's file list, never a whole `tree` for that |
| `POST /{id}/begin` `{stamp}` | `{lease, ttl_ms}`: `files.changed` when the tree's stamp is not `stamp`, `files.busy` while another lease is live |
| `POST /{id}/write` `{path, data, lease}` | `{sha256}`: an exclusive create of a temp file's name (`.<base>.<16 hex>.tmp`, else `files.bad_path`), parents made, never through a link |
| `POST /{id}/rename` `{from, to, if_match, to_if_match \| to_if_absent, lease}` | `{path}`: `from` a temp file this lease wrote (in `to`'s directory), replacing `to`, whose mode it keeps; `path` is `to` as the disk spells it after the rename (a disk that folds case may leave another spelling) |
| `POST /{id}/remove` `{path, if_match \| dir, lease}` | `{}`: a file holding `if_match`, or an empty directory |
| `POST /{id}/end` `{lease}` | `{}`: lets the lease go, removing its temp files that still hold its bytes and the directories it made left empty (as expiry does); a lease already gone is no error |
| `GET /{id}/import?path=P` | a `tree`'s data for the import whose path is `P`, which must equal, exactly as written, the path of an `imports:` entry of the served project's `domainforge.yaml` as it is on disk at the call; resolved by serve from the served directory with the native opener under the serving user's `import_roots`, and holding a regular `domainforge.yaml`: only what `model.Load` reads (`model.LoadReads`: `domainforge.yaml`, `glossary.yaml` or `glossary/<shard>.yaml`, the same for requirements, `contexts/*/context.yaml` and the `.yaml` files of `contexts/*/objects/` and `flows/`) is walked, under the tree's rules and caps; `name` is `P`; `stamp` is the import's metadata stamp (below). Never under or waiting for a lease, never conditional. Refusals: `import.not_allowed` (exit 2: a path no entry names, or one no entry could hold, neither echoed; outside `import_roots`; through a link), `import.not_found` (exit 3: not there, or no `domainforge.yaml` in it), `import.too_large` (exit 2: over the tree's caps), `import.unreadable` (exit 4: a file that does not read, or a `domainforge.yaml` that is not a regular file), `config.invalid` (exit 2: the served project's `domainforge.yaml` sets a user-only key, in any case, as `config.Load` checks it), `api.bad_request` (not exactly one `path`) |
| `GET /{id}/import/stamp?path=P` | `{stamp}`: the same checks and walk, stamping each file by its metadata (size, modification and change time, inode; opened, never read), so no file's bytes are read or hashed (the page's change check) |

`tree` and `stamp` wait while another command holds the project's lease
(up to 10 s, then `files.busy`); one `tree` at a time is walked and
encoded, another waiting under its deadline, then `api.busy`. Caps: 10 000
entries, 32 directories deep, 64 MiB a tree and 8 MiB of names (paths and
link targets as encoded) (over one is `project.too_large`, exit 2, the
code an OPFS load gives), 16 MiB a file (a file over it is not a
refusal: it is listed in `skipped` with its size and not read), a `write` body 24 MiB and any other body 64 KiB
(`files.too_large`); deadlines 30 s for `tree`, `stamp` and `begin`, 10 s
for the rest.

The worker's own calls (`web/disk.js`: the list, `sizes`, a `tree` for text, the stamp) run under one deadline from the request to the body's last byte (35 s; `files.unavailable`, "did not answer within"), with `redirect: "error"`, and read the body through a stream capped at 96 MiB (`filesapi.MaxResponse`; over it `files.unavailable`); a `tree` reply over 10 000 files is `project.too_large`. The caps are `disk.js`'s `MAX_RESPONSE` and `MAX_ENTRIES`, pinned to Go's by `web/limits_test.go`.

The engine (`store.HTTPBackend`) turns the wire's failures into the
envelope a command prints:

| on the wire | in the command's envelope |
|---|---|
| `project.too_large` on a Load; `files.unauthorized` (hint: open the URL serve printed) and `api.busy` on a Load or a write | the same (a write passes them through: the command did not fail because of a file) |
| `files.busy` on a Load (another command's lease outlived the 10 s wait) | the same (exit 5): another command (another tab or browser) is writing this project; run it again |
| a Load's `files.not_found` | `project.not_found` (exit 3) |
| a tree the engine refuses to load (two spellings of one name on a disk that folds case) | `project.unreadable` (exit 4), naming the project |
| a tree reply that is not one (a bad path, a path named twice, a size or hash that does not match) | `files.unavailable` (exit 4) |
| `files.changed` on a write or `begin` | `model.conflict` (exit 5), naming the file: it changed on disk since the command read it; run it again |
| `files.busy` at `begin` | `model.conflict` (exit 5): another command (another tab or browser) is writing this project; run it again |
| `files.lease_lost` on a write | `model.conflict` (exit 5): this command's write lease expired before it finished (a pause over 30 s); what it already wrote stays; run it again |
| `files.link`, `files.bad_path`, `files.too_large` on a write | `project.write_failed` (exit 4) with the wire's message |
| no answer, not an envelope, a response over 96 MiB, an exit 70, a call past its deadline | `files.unavailable` (exit 4), never 70; the caller's own cancellation stays `run.cancelled` |
| any failure of `import` (`store.HTTPImports`) | the import's problem (at its entry; never the command's failure): the wire's code, message and hint as they are (`files.not_found` included), a transport failure `files.unavailable`; an import tree the engine refuses (two spellings of one name) `import.unreadable` |

A failure on the server that is not a call's own (a bug) is logged and
answered `files.unavailable` with a generic message, never 70. A tab
without the project's lock refuses every write before it is sent,
`project.read_only` (exit 5). The lease's own command sends it as
`X-Domainforge-Lease` on a `tree` or `stamp` and does not wait for it.
