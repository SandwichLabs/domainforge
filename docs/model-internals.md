# The project model and the edit pipeline: internals

How `internal/model` and the write path in `internal/core` (`edit.go`,
`load.go`, the op files) work. Read this before changing either. The file
format, the commands and what an edit does as a user sees it are the spec,
[project-format.md](project-format.md).

## Model basics

- `docs/project-format.md` is the spec; `internal/model` implements it and `examples/checkout/` is a project in the layout. Tests load, validate and byte-compare it.
- `model` must not import `core` (core will import it): it reads `fs.FS` and writes `model.FS`, the same shape as `core.Files`.
- Writes are deterministic and skip unchanged files. Model files are machine-formatted (comments are not kept); `domainforge.yaml` is edited in place, `project:`, `meta:` and `gen.<target>.enabled|output|settings` only (`model.renderProjectFile`; `sameModel` cannot see `gen:`, so `gen enable|disable|set|unset` set the action themselves).
- `Plan` is pure (works on a `Clone`, mints nothing) and checks every write against the load baseline: it never removes a file `Load` did not read and conflicts (`model.conflict`, exit 5) rather than overwrite one changed since. `Commit(p, fsys, plan)` applies a plan and updates `p` (also after a partial failure, so a retry works). Every write goes through core's `edit`, which calls AssignIDs, Plan and Commit itself; `Save` (AssignIDs + Plan + Commit) is only model's test helper (`save_helpers_test.go`), and other packages' tests make the same three calls. Writes are temp file + `Rename`, all before removes. A project written elsewhere needs `Detach()` first.
- Identity is the URI fragment (ULID; `REQ-nnn` for requirements). `AssignIDs` mints them from a `model.IDs` (core's `edit` calls it); tests use a fixed clock and a seeded ChaCha8.
- Renames go through `RenameObject`/`RenameContext`/`RenameField`/`RenameTerm`, which resolve first; `RewriteStaleNames` is only for hand renames already recorded in `meta.refs`.
- Editing the example by hand: write it without `meta:` changes, then load and save it once (`domainforge fmt --project examples/checkout`) so `meta:` stays canonical.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.

## Where the operations live

- The project commands (`init`, `validate`, `export`, `apply`, `fmt`) live in `internal/core/project_ops.go` (`project restore` in `restore_ops.go`; `project list|show|open|archive|unarchive|forget` in `project_registry_ops.go`, `project edit` in `project_edit_ops.go`, `project duplicate` in `project_duplicate.go`, `project delete` in `project_delete.go`; `gen enable|disable|set|unset|locate` in `gen_target_ops.go`);
  the edit commands in `context_ops.go`, `object_ops.go`, `field_ops.go`, `glossary_ops.go`, `req_ops.go`, `schema_map.go`, `schema_suggest.go` (the batch in `schema_suggest_batch.go`), `machine_ops.go` (`machine simulate` in `machine_simulate.go`), `flow_ops.go`, `source_ops.go` (`source add|set|clear|list`), `shard_ops.go` (the term and req commands' `--shard` and `--external-id`), `rule_ops.go` (`rule link|unlink` too; `rule test` in `rule_test_ops.go`; `rule typecheck` in `rule_typecheck.go`, the run of every rule's cases (`runRules`, `rule test` with no rule or `--report`) in `rule_runs.go`, `rule scaffold` in `rule_scaffold.go`) and `element_ops.go` (`rm`, `rename`, and the noun `rm`s built from `remove`).

- References on the command line resolve in `internal/core/refs.go` (`resolve`): `Ctx.Obj`, bare
  `Obj` if unique, `Ctx.Obj.field`, terms, `REQ-nnn`, `From -> To`,
  `Ctx.Obj#machine[/State|/From:Event:To]`, `R-nnn`/`rule:R-nnn`, `Ctx.Flow[/Command]`/`flow:…`,
  meta URIs (whose paths mark `machine:`, `rule:`, `flow:`). Not found is exit 3, ambiguous exit 2
  listing candidates; a not-found hint lists the nearest parent that exists and the message names
  the name probably meant ([project-format.md, Hints](project-format.md#hints)). Model-side edit helpers (`MoveObject`, `Remove*`, `ReferencesTo`…) are in
  `internal/model/edit.go`; removal never rewrites references, it leaves them for validation to
  report.

## Input struct tags

An operation's input struct is the one source of both front ends: `tools/opgen` generates the Cobra command and
the MCP tool from its tags.

- `json` is the MCP argument name; no `omitempty` means required.
- `jsonschema` is the description, the MCP property's and the flag's usage. It is written for neither front
  end ([contract.md, Tool descriptions](contract.md#tool-descriptions)): no flag spelling, no "repeat the
  flag". Another input is named `{{json_name}}`, which opgen renders `--flag-name` (or `<arg>`) for the CLI
  and the MCP server renders `json_name`; `{{mcp: …}}` and `{{cli: …}}` hold text one front end alone shows.
  `Meta.Summary` takes the same markup. Only `{{` opens markup; a `}}` outside it is literal (payload examples
  hold them). `agent init`'s guide has no `{{…}}` placeholders: it is named consts joined in Go.
- `arg` binds a positional argument (strings only). An `arg` field whose json tag has `omitempty` is
  optional (`[dir]` in usage, `cobra.RangeArgs`, `cliform` leaves it out when empty); optional ones come
  last (opgen checks).
- `flag` binds a flag. Short flags are not tagged: opgen gives `-y` to every `yes`, `-n` to every `limit`,
  `-d` to every `depth` and `-f` to every `file`, and none to any other flag.
- `file` (strings only) binds a flag that takes a path: the generated command reads that file, or stdin for
  `-`, into the field (`readFileFlag` in `internal/cli/file.go`), while MCP takes the content itself.
  `apply -f` is the example. Core never reads the OS filesystem or stdin.
- Input pointers (`*string`, `*bool`, `*[]string`) mean "set only if given": opgen sets them when the flag
  `Changed`, so `--description ''` clears. `[]string` flags repeat without splitting (`StringArrayVar`); tag
  `split:","` for comma lists (`--enum a,b`).
- `payload:"value"` or `payload:"keyed"` (a `string` or `[]string` with `flag`) marks a flag that takes a
  payload: the generated command resolves `@PATH`, `@-` and `-` in the whole value (`value`) or in the part
  after the first `=` (`keyed`: `STEP=@F`) into the text, through `readPayloadFlag` in `internal/cli/file.go`
  (the opener `file:` uses, `cli.Options.ReadFile` in the browser; one stdin read and 16 MiB in all per command;
  a blank read refused), and appends "(@FILE or - reads it from a file or stdin)" to the flag's usage, never to
  the `jsonschema` text (MCP sends the payload itself). opgen checks the tag's value and the field's type.
  The rules: [contract.md, Payloads from a file](contract.md#payloads-from-a-file).
- `mcp:"only"` marks an input only the MCP tool takes, and `mcp:"optional"` an `arg` that is optional on MCP
  (its json tag has `omitempty`) but required on the CLI. Either needs `Meta.MCPOnlyVia`, the CLI-only
  operation that offers those inputs on the CLI: opgen checks that it exists, has no tool, and has a field of
  the same JSON name and type for each MCP-only one. `machine.simulate` (via `flow.simulate`) is the one
  user ([contract.md, MCP-only inputs](contract.md#mcp-only-inputs)).
- No tag keeps an old name: a renamed flag, field or command keeps none (the `deprecated` tag is
  removed by slices S5 and S7). Gates and reports take `--report` or `--check` by their polarity
  ([contract.md, Checks](contract.md#checks)).

Every field needs `arg`, `flag` or `file`, or `mcp:"only"`, so the CLI and MCP surfaces cannot drift apart
unnoticed. A `deprecated:"NEW"` field (an old flag name, hidden from help) is left out of the MCP input
schema; S6 removes the three there are.

### What opgen renders

opgen writes each command's help from the operation and its tags; nothing in `internal/cli` is written per
command ([contract.md, Help and usage errors](contract.md#help-and-usage-errors)).

- `Short` is `Meta.Summary`, rendered for the CLI. `Long` is the summary, then an `Arguments:` block, one
  line per `arg` field: its placeholder and its `jsonschema` text, rendered for the CLI.
- `Example` comes from `Meta.Examples`, a list of a command line (after `domainforge`) and a one-line
  comment, for the commonly used operations: `object add`, `object field add` (a primitive, `list T` and
  `ref X`), `machine add`, `machine transition add` (a guard), `machine simulate`, `flow simulate`, `rule
  add`, `rule test`, `apply`, `rm`, `rename`, `schema map` and `gen diff` (`gen run` after S6). Each runs on the checkout example;
  `TestExamples_Run` (`internal/cli`) runs every one on a fresh copy. The catalog carries them.
- A flag's usage is its `jsonschema` text rendered for the CLI, then " (repeat the flag)" for a repeatable
  list, " (comma-separated)" for a `split` one, and the payload note for a payload flag.
- The help template is the CLI's own (`internal/cli`), and so is its flag list: a boolean as `--dry-run`, a
  pointer boolean as `--required[=false]`, aligned as pflag aligns them; a golden of `object field add
  --help` pins it.
- The MCP server builds each tool's input schema from the input type (as the SDK would) and renders its
  descriptions with the same function, in core, for MCP; the catalog's `input_schema` is the same schema.
- `cliform` renders an input as the command that runs it, and refuses one with an MCP-only input set.

## Every write goes through edit

- **Every model write goes through `edit` (`internal/core/edit.go`)**, except the [writes below](#writes-that-skip-edit): load, normalise in memory (`RefreshURIs`, `AssignIDs`) and validate (the "before"), run a mutation closure, refuse overlong names and patterns at once (`model.Oversized`, exit 1: names ≤ 128 bytes, patterns ≤ 4 KiB), `RefreshURIs`, `AssignIDs`, validate, refuse structural errors, Plan (conflicts surface here).
  - If the "before" plan is content-only (updates in place, each file keeping its element's fragment, no duplicate ids) keep only the files whose outcome differs from it (`model.Narrow`, plus files whose new identities kept files refer to; the rest is `model.pending_fmt`), else (or when the "before" cannot plan: a structural problem this edit may fix) write the whole plan (`model.normalised`).
  - Then the safety net (`checkWrite`: `Changes.Simulate` loads the planned result, resolving paths as Plan does, so a case-insensitive disk's other spelling is the same file; refuse with `model.conflict` if an identity is lost, a removed element remains, or a structural problem appears), refuse a destructive change without `yes` (`confirm.required`, listing what it would break), then Commit (dry runs return diffs from `internal/diff`).
  - Never write another load/plan/commit sequence: give `edit` a closure.
  - It returns the problems the change introduces (code + URI + message; renames blank the old/new names via `editOpts.renamed`), whether the model changed (`action`), and `totals`.
  - `editOpts.all` (apply, fmt) skips normalising and narrowing, returns all problems, and gets the safety net without the removal check. Core messages never name CLI flags (MCP and the TUI show them); hints may be CLI commands.

## Imports

- **Imports are loaded beside the project, never into it** (docs/project-federation.md): `Project.Imports` holds each `domainforge.yaml` entry and, once core loaded it, its `model.Project` (`Import.Project`, read-only and shared by `Clone`). `loadProject` loads the imports the model names (`model.ImportsNamed`); `import list`, `import add`, the read commands' qualifier and `export --import` load more (`loadImports` in `internal/core/imports.go`: `Deps.Imports.Open`, a capped read, then the namespace, self and duplicate checks). A failure is the import's `Problem`, never the operation's error.
- **Resolution delegates**: `Resolution` maps every loaded import's objects and contexts to their import (`ImportOf`, `ImportOfContext`); a qualified name (`Import:Context.Object`, `Import:REQ-nnn`) resolves in the import's own `Resolution` (cached on the entry), and an imported object's own names resolve there too. Use `ObjectURIOf`, `RequirementURIOf`, `ExprName` and `QualifiedName` for anything that may be imported, never `ObjectURI(p, …)` with this project. `render` keeps a `meta.refs` entry whose import is declared but not loaded.
- **Writes**: `edit` compares `model.QualifiedNames` before and after the closure (`writtenImportNames`): a new name into an undeclared or unloaded import is refused. `refs.go`'s `resolve` refuses every imported element (`import.read_only`); only `resolveRead` (the show commands, `export --import`) returns one. The import commands (`import_ops.go`) write `imports:` through `edit` (`renderProjectFile`'s `syncImports`; `sameModel` compares `ImportsKey`).
- **Generation** inlines `model.EmbeddedImports` (gen's `g.imported`, named after the local objects); `sources` relocates an imported element's `Source` to its import's entry and rebases its paths (`Source.Rebase`); `genGate` makes `import.unavailable` and `import.changed` errors for generation.

## Writes that skip edit

This is the complete list; anything else that writes a project goes through `edit`.

- `init` (`runInit`) and `createProject` (`init --template`, `project duplicate`): a new project, built in memory and written as one plan through `write` in `load.go`.
- `project restore` (`restore_ops.go`, `model.PlanRestore`, then `model.Apply`): undo and redo in the TUI and the playground; model files only, each must hold the recorded hash, `Simulate` then the structural check.
- `project delete` (`project_delete.go`, below): it removes the project rather than changing the model.
- `agent init` (`agent_init.go`, `model.Apply`): the marked section of `AGENTS.md` and the skill file, never a model file.
- `gen.Apply` (`gen all`, `gen <target>`, `gen run --write`, `generate` with `write: true`): generated files and `gen/.manifest`, never a model file.
- `config set` (`Config.WriteUser`): the user config file, not the project.
- `bundle.Write` (the playground's zip import): a new project, every file through `WriteNew`, all or nothing.

- **`project delete` skips `edit`** (`project_delete.go`): it removes the project rather than changing the model. It removes only what `model.Load` read and the generated files: each file under `gen/` the manifest lists (`gen.ReadManifest` vets every entry like an output) whose bytes still match its sha256, each listed file outside `gen/` that also equals what `gen.Generate` gives now at that path (`deleteScan.regenerated`: every target with its `gen:` settings, in memory, generated once and only on the first listed file outside `gen/`), and the manifest; then the empty directories. A listed file outside `gen/` that fails that is left in place and reported (`left_behind`), never refused: the manifest comes with the repository.
  - It refuses on any other file in `contexts/` or `gen/` (`project.foreign_files`), a listed file under `gen/` whose bytes differ (`project.changed_files`), a symbolic link at or along any of those paths (`model.LinkAlong`), files that are not the dry run's (`--expect` digest, `project.changed_since_dry_run`), and requires the name typed (`--confirm-name`).
  - It removes in stages so a failure is retryable with the model whole (`deletePlan.apply`): outputs outside `gen/` first, and if one fails it stops there (nothing else removed); then the files under `gen/`, the manifest only if they all went, each context's objects and flows, its `context.yaml` only if they went, glossary and requirements, `domainforge.yaml` only if everything went; past `gen/` it goes on past a failure; it reports the rest (`project.not_removed`, exit 4) and forgets the entry only when complete. A project that does not load is refused: there is no tolerant load (delete's own order never leaves a context without its `context.yaml` while its objects remain).
  - `domainforge.yaml` with other settings keeps them (`model.StripModelSections`).
- **`project duplicate`**: keeps SRC's namespace unless `--namespace` is given, copies `domainforge.yaml`'s `gen:` section into the same plan (`model.GenSection`, `Project.SeedProjectFile`: Plan renders on the seed when there is no file), refuses DEST inside SRC or SRC inside DEST (`project.nested`, through `Deps.RealPath`), checks everything as a dry run before making DEST, and on a failed write removes the directories `OpenFiles(dir, true)` made (`core.DirMaker`, `cli.madeFiles`).
  `init` into a directory that does not exist does the same (`initMissingDir`).
  `cli.makeDir` resolves the path once (`resolveDir`: a `..` leaving a link is refused) and refuses a directory whose nearest existing name is a symbolic link, or a dangling link at it (`project.linked_dir`, kept through `atDir`; `linkedMissing` gives every failed open, dry runs included, the same refusal); the one resolved path is made (natively `store.MakeDir`, through an `os.Root` on the nearest existing directory), opened and cleaned up.
  Links further up the path (a system's `/home`, macOS's `/var`) are not checked.
- **`init --dry-run`** on a missing directory reads it as empty (`noFiles`).
- **`project duplicate` and `init --template`** build the new project in memory (`createProject`: `ApplyDocument` then `AssignIDs`, one plan), so a dry run lists every file; duplicate strips every `*model.DocMeta` from SRC's export first (`stripIdentities`, which never walks into maps: rule payloads).

## Events

- **Events follow one rule in core** (`eventRef`/`CheckEventName` in `machine_ops.go`, for `machine transition add|edit`, `flow step add|edit`, `flow failure add` `rule typecheck --new-event`): a bare identifier names an object of the context (a transition creates it, kind event, when new; a flow never creates), `Context.Event` must exist (never created in another context); anything else is `machine.bad_event` (exit 2), an unknown context or qualified name `machine.unknown_event` and a non-event object `machine.not_an_event` (exit 1, refused, nothing written).
  Validate keeps reporting hand-written files as before.
  Apply documents (`runApply`) and `createProject` (`init --template`, `project duplicate`) refuse only `machine.bad_event` (`applyEvents` over `model.ApplyResult.Events`, the names a document writes or changes, after the merge; a name no command can write); an unknown or non-event event is reported with `ok: true` and never created, because the commands write such states (`rm` never rewrites references, `object edit --kind`, `object mv`) and states the commands can write round-trip (`TestApply_StatesTheCommandsWriteRoundTrip`: export → init → apply into an empty project reproduces the files).
  The TUI and the playground check the create row inline with core's message before sending.

## Machines, rules, flows and expressions

- **Machines and rules live in their object's file** (`machines:`, `rules:`), flows one per file in `contexts/<ctx>/flows/`; field constraints on the field. Transition events and flow steps' objects are object references (in `objectNames`/`flowNames`, so `meta.refs`, renames, moves and `ReferencesTo` cover them). Transitions are keyed `From:Event:To`, steps by command, rules by `R-nnn` in meta (their identity is a ULID). Every new element kind is threaded through `claims`, `Clone`/`adopt`, `AnnotateURIs`, `Locate` and apply's `snapshot`/`ownJSON`; a new kind must be too.
- **A flow's instances and interruptions are values, like a step's failures** (`model.Instance`, `model.Interruption`): no identity, so they are not in `claims`, `AnnotateURIs` or `Locate` (their problems sit at the flow's URI with a `Problem.Field` path), and `adopt` has nothing to copy; `Clone` copies them (`cloneValues`), they are part of the flow's `ownJSON` (an apply that changes them updates the flow), and apply replaces a present list (`applier.flowValues`, which records interruption events in `flowEvents` and reads an instance's `start` after the document's state renames).
  Their object names are in `flowNames` after the steps' (so a flow without them keeps its `meta.refs`), so renames, moves, `forgetRefs` and `ReferencesTo` (`flowReferences`) cover them; `RenameState`/`RenameMachine` rewrite `start` (`rewriteStarts`), and `rm`/`rename` of a state or machine list the instances that start there (`model.StartsIn`).
  Which instances a step drives is `model.StepTargets` (its implicit instance, or the declared ones `instance:`/`instances:` name, `Step.Targets`; `ok` false when it names them badly), and where a failure path's or interruption's event goes is `Failure.Targets`/`Interruption.Targets` resolved by `model.DeclaredTargets` (nil: the step's instances, or every instance): the one rule the validator, `flow simulate`, `machine simulate --flow` and the tla target share.
  `flow.failure_unreachable` is one pass over the steps (`checkUnreachableFailures`), combinations capped at 4096, each of a step's instances settled on its own.
  `Instance.Shared` matters only to the tla target's runs (`flowGen.collect`: a shared instance is one `flowInst` every run's map points at).
  `flow instance rm` lists the steps (`StepsOn`) and failure paths and interruptions (`TargetsOn`) that name the instance.
- **A transition's effects and an instance's `with:` are values** (`Transition.Effects map[string]string`, `Instance.With map[string]any`, docs/project-behaviour.md, Effects): like `Actions`, no identity, so not in `claims`, `AnnotateURIs` or `Locate` (their problems sit at the transition's or flow's URI with `Problem.Field` `effects/<field>` or `instances/<i>/with/<field>`); `Clone` copies them deep (`maps.Clone`, `clonePayloadMap`), they are part of `ownJSON`, render sorted (`putStrMap`, `payloadNode`), and an apply document's present `effects:` replaces the map (null and absent keep; a null value is a key left out) while `with` goes with its instance's list.
  `RenameField` renames the effect keys on its object's transitions and the `with:` keys of the instances of its object (`WithUsers`); `ExpressionReaders` lists a transition whose effects read or set the field, so `rm` and `rename` list them (and the flows, `readersOf`).
  Effects compile through the optional `model.ValueCompiler` of the engine's scope (`CompileValue`: assignable to the field's type, the growth functions refused as in a guard; `EvalValue` returns plain Go, which `Effect.Eval` coerces to the field), never a direct CEL import; an engine without it cannot check effects (`machine.effect_type`).
  `machine simulate` evaluates a fired candidate's effects on the bound object before the event and checks the object against the payload limits after (`effectValues`), so a value that grows each event errs instead of exhausting memory; `flow.failure_unreachable` treats a transition with effects like a guarded one (an effect can err).
  The tla target: `tla_effects.go`.
- **Sources are values** (project-format.md, Sources): a `[]Source` on each element that carries them, threaded like `Actions` or `Effects`: no identity, so not in `claims`, `AnnotateURIs` or `Locate` (problems at the element's URI with `Problem.Field` `sources/<i>/…`); `Clone` copies them, they are part of the element's `ownJSON`, a present apply list replaces them. Terms and requirements also carry their `Shard` (the shard they were read from, empty in the `file` layout), which `render` writes them back to and only an explicit move changes; `Project.Layout` and `Project.SourceBase` come from `domainforge.yaml`'s `layout:` and `sources:` (read strictly, never written: `renderProjectFile` keeps them as other keys).
- **One simulator for machines and flows** (`behaviour_sim.go`, `behaviour_flowrun.go`): `machine simulate` (`Simulate`) and `flow simulate` (`RunFlow`) share `simulator`.
  Its `event` delivers an event to an object's machines together (each listening machine takes it or none moves; effects at once) and `compensate` delivers one as compensation (each machine on its own); a `delivery` carries its machine, `m` is the machine simulated (nil in a flow run, every machine alike), and the changes budget (`simBudget`) and deadline are shared by a flow run's instances.
  `RunFlow` makes one simulator per instance (`FlowRunInstances`: declared, then implicit by qualified name; `RunTargetsOf` uses `StepTargets`) and spells each step's, failure's and interruption's event as the instance's object reads it.
  A step with several instances (`stepMany`) has each simulator `decide` and `prepare` the event on its object before the step, and `commit`s them only when every one takes it (all or none); `event` is `decide`, `prepare`, `commit` for one object.
  Change what an event does in `simulator`, never in one of the two callers.
- **Payloads are bounded and converted in `model` (`Scope`, `Check.Bind`), not in the engine**: 64 KiB, 1024 items, depth 32; simulations 1000 events and 10 s. `internal/expr` refuses `replace`, `join`, `format` and `lists.range` at compile time (they grow values before the cost check runs). Keep any new CEL function that can grow its input out, or bound it.
- **Expressions go through `model.Options.Expressions`**, never a direct CEL import in `model`: `edit` validates on-disk state without it (only structural problems matter there), and `validateProject` passes `core.Deps.Expressions` (default `expr.New()`). A rule or guard that does not type-check, and a failing rule case, are semantic errors: writes go ahead. Payload numbers are normalised (a whole number is an int64) so YAML and JSON documents agree; `expr` converts values to the declared types before evaluating.
- Rule cases share one 30 s budget per validation (`model.Options.RuleBudget`; core's unexported `Deps.ruleBudget` shortens it in tests). Cases it does not reach are one `rule.not_run` warning, never `rule.test_failed`. `edit` passes one `model.CaseMemo` (keyed on a type-tagged payload: 2 is not 2.0) to its before and after validations: it keeps only cases that ran, so unchanged cases run once and "after" tries only those "before" did not reach. `newProblems` matches the budget warning by its code alone (`rule.not_run`, one per validation), so a change of its count is not a new problem; nothing reads a problem's message.
- **The clocks one command can start.** Every evaluation has its own 2 s cap (`expr.Timeout`) and CEL's cost
  limit; above that, each clock below is `model.ValidateTimeout` (30 s) and starts on its own, never sharing
  what another left:
  - a validation (`validateProject`: validate, gen, `--check`, and `edit`'s before and after, which share one
    `CaseMemo`): the rule cases' clock (`model.Options.RuleBudget`), and the `with:` values' clock, from the first
    `with:` value (`withCheck`; `model.Options.WithBudget`, set only by tests);
  - `rule test` (no validation; `--report` too): the verdicts' clock (`runRules`, `Deps.rulesBudget`; an
    ad-hoc payload has none, its one evaluation only the 2 s cap), then with `--trace` the traces' clock, from
    the command's context (`traceResults`; tests shorten it apart with `Deps.traceBudget`);
  - a simulation or flow run: `model.SimTimeout` (10 s) for the whole run.

  So a slow model costs at most about 60 s a validation (120 s for an `edit`) and 60 s for `rule test
  --report --trace`. A clock that runs out leaves work undone (`rule.not_run`, a `flow.with_value` error that says
  so, a trace's `omitted`), never a wrong verdict.

## Identity of copies

- **A copied file gives up its copied identities before anything refreshes URIs**: `edit` calls `model.ReleaseCopiedIDs` right after load, while each copy's meta URI still names its source (`RefreshURIs` would make the copy look like the original, and a copy that sorts first would take the original's identities).
- Which of two elements sharing a fragment is the copy (`losers` in `identity.go`): the one whose meta URI path no longer names it, else the one not in the file that path names (case-insensitive), else the later in directory order. It is a guess, so the `meta.duplicate_id` hint for claimants in different files says how to choose the other. `validate`, `ReleaseCopiedIDs`/`AssignIDs`, `Locate` and `duplicateRuleIDs` all go through `losers`.

## Templates

- **Templates** are apply documents in `internal/core/templates/` (go:embed, builds for js). `commerce.yaml` must stay byte-identical to `examples/checkout/model.yaml` (`TestTemplates_CommerceIsTheCheckoutExample`): change the example, then copy it. Every template must validate with zero errors and generate (`TestTemplates_ValidateAndGenerate`).

## Validation and gating

- Writes refuse only structural errors (`model.BlocksWrite`: parse, names, duplicates, `model.invalid`, `model.bad_type`); semantic errors (unknown type, context, requirement, schema term) ride along with `ok: true`. `validate` exits 1 on any error. A failed operation's envelope has `data: null`.
- In apply documents null means absent (`decoder.docMapping`); in project files null and absent both read as empty.

## Encoding and parsing limits

- `model.encode` splits a large block mapping into parts (the yaml.v3 encoder keeps every event of a document until `Close`: hundreds of MB for an object with thousands of rule cases). The parts must give the bytes of one encode; `TestEncodeChunked_SameBytesAsOneEncode` checks it, and any surprise falls back to one encode, as does any comment but a line comment on a key whose value is a non-empty block collection (`commentsSplit`).
- YAML aliases of lists or mappings are refused at parse (`decoder.scalarAliasesOnly`): reading expands every use, so nested ones are a memory bomb. Never make `deref` follow a collection alias.

## Links, pruning and names

- **Every link check goes through `model.Lstat` and `model.LinkAlong`** (`links.go`): `model.writeModelFile` (a model file that is a link is written through, so it stays one; `gen.writeGenerated` replaces one), gen's `linkedDir` and `outputOnDisk`, `project delete`'s scan, and the CLI's `madeFiles` wrapper. `Lstat` is the FS's own where it is an `fs.ReadLinkFS` (the native store, `store.Browser`, whose `Lstat` is `Stat`: OPFS has no links), else the entry in its directory's listing (whose type is the entry's own), scanned whole (the order is not relied on): the exact name first; else the one entry matching ignoring case when the FS opens the name (a dangling link included); two such entries are `model.ErrAmbiguousName`. It never falls back to `fs.Stat`, which follows a link. `LinkAlong` walks top down: a missing path ends it with no link; any other failure refuses (gen's write, `project delete` as `model.unreadable`) or is reported (`outputOnDisk`), never taken for "no link".
- **Pruning empty directories is `model.RemoveEmptyDirs`** (with `ParentDirs`): `model.Apply`, `gen.Apply` (the directories `PlanRun` listed in `Plan.Dirs`, below a target's output), `project delete` and a failed import's cleanup (`bundle.removeDirs`). Deepest first; only an empty real directory goes (never a link, even one to an empty directory, nor one with a link on its way (`LinkAlong`: a parent swapped for a link since the plan), nor one it cannot list); it goes on past a failure and returns what it removed (delete's `dirs`) and the first failure (`*PruneError`), which `model.Apply` reports, `gen.Apply` turns into a `gen.dir_kept` warning per directory kept (after the manifest, never failing the run), and the others ignore.
- **Rune classes are model's** (`text.go`): `ControlRune` (C0, DEL, C1), `LineBreakRune` (`\n \v \f \r`, NEL, U+2028, U+2029) and `HiddenRune` (controls, U+2028/2029, format characters Cf). gen's values and outputs, `gen.checkText`, core's `shownName` and the CLI's text escaping use `HiddenRune`; a project name refuses `ControlRune` and `LineBreakRune` (format characters stay allowed: ZWJ and ZWNJ are part of real names); the YAML encoder double-quotes C0 and DEL but newline, line breaks and the BOM (`quotedRune`, the set it always had: other runes read back in any style).
- **`model.CleanRelPath` is the rules every project-relative path shares** (empty, over `model.MaxPath`, not UTF-8, a backslash, absolute, a control character; an empty, `.`, `..` or drive letter segment), as `PathFaults`: every whole-path fault and the first bad segment's, so each caller reports in its own order and keeps its messages. `bundle.badName` (import entries; a directory's trailing `/` allowed) and `bundle.ProjectName` (export and import, so every export imports) report the first; `gen.checkOutput` takes the backslash and leading `/` from it and keeps its own clean-path and drive rules, so its accepted set is unchanged (refusing more there would drop the whole manifest of a project that generated before). Each package's `names_test.go` keeps the checks as they were before the merge and compares them over `modeltest.HostileNames()`: a difference must be one listed there.

## Core seams in detail

Platform differences come in through seams in `core.Deps`. Its fields come in four groups, in this order: the
build and the log; the platform seams below; the project search's result and checks ([The project
search](#the-project-search)); and, unexported, the running operation and the tests' hooks.

- `Schema`: the local SQLite database natively, the hosted API in the browser. Opened lazily.
- `Assets`: installs the database and model natively; nil in the browser (more below).
- `Files`: `os.Root` natively, OPFS in the browser. Opened lazily, on first use.
- `Config`: the resolved settings with their sources, and the user config file (`config get|set|list|path`);
  nil in the browser. The config commands run even when the configuration does not load, to repair it.
- `Expressions`: checks and evaluates rule and guard expressions (`model.Expressions`); nil is CEL
  (`internal/expr`), natively and in the browser.
- `IDs`: mints ULIDs for new model elements; nil is the system clock and crypto/rand. Tests pass a seeded
  source (`cli.Options.IDs`), shared by every command in one test or two runs mint the same IDs.
- `Imports`: reads an imported project read-only (federation): natively `store.Imports`, only under the
  user-only `import_roots`, never through a link; in the browser `store.HTTPImports` for a disk project
  (serve's `GET /{id}/import`, resolved by serve's `store.Imports`), nil for an OPFS project (every import
  `import.unavailable`).
- `RealPath` (a directory's canonical name), `ProjectDir` (the directory `Files` opens), `OpenFiles`
  (another directory's files; nil in the browser) and `Projects` (the user's list of projects, user data,
  never a config key; nil in the browser and in tests that do not set `cli.Options.Projects`).
- `CheckCaps`: the most `gen check` may take whatever its options say; nil is `core.DefaultCheckCaps`
  (native); the playground's bridge sets a browser's.

More on some of them:

- `RealPath`: a directory's canonical name (natively `projects.Canon` from `cli.Options.RealPath`; nil is a lexical clean). Duplicate's nesting check and the TUI's `absDir` use it, so an alias of a project is that project.
- `ProjectDir`: the directory `Files` opens, as given (cwd or `--project`), or as found by the project search; `init` registers it, and the project commands without a directory act on it.
- `OpenFiles(dir, create)`: the files of another directory (project show, duplicate, delete), made first with `create` (`cli.Options.MakeDir`; nil makes none, so a test never makes a directory where it runs: the property harness jails it in the sandbox). Close what it returns (`atDir` does). Nil in the browser.
- `Assets`: installs the database and model natively; nil in the browser. Both come from one `cli.Options.Seams` factory (natively one `assets.Manager` per environment, so a pull through Assets reaches the open Schema seam: an MCP session's `db_pull` is seen by its next search), built only through `(*app).seams(env)` (setup, the TUI, a TUI session, serve), which also returns their close.
- `Imports`: `Open(projectDir, path)` of an import, natively `store.Imports` over the canonical `import_roots` (the check order is the spec's: shape, lexical join on the canonical project directory, whole-segment containment, `LinkAlong` from the root, `OpenRoot`, files through a no-link FS; `store.OSFiles` opens only regular files and directories, so a FIFO never blocks a load). Nil in the browser and in tests that do not set `cli.Options.Imports`.
- `Projects`: the user's list of projects (List, Find, Touch, Update, Forget). It is user data, never a config
  key. Nil in the browser and in tests that do not set `cli.Options.Projects` (the ops then fail
  `projects.unavailable`; `init` just skips registering). Natively it is `internal/projects`, `projects.json`
  in `config.DataDir()`:
  - *Entries*: absolute clean canonical paths (`projects.Canon`: links resolved, a missing tail kept),
    `last_opened` with nanoseconds and sorted as a time, at most 200 (non-archived go first). Entries match by
    stored path or `Canon(stored)` (`state.find`), so a project moved and linked back keeps its entry.
  - *Locking*: every change is a read-modify-write under `projects.json.lock` (flock, `LOCK_NB` retried for
    5 s or until ctx is done, then `projects.locked`, with `Registry.mu` taken only once the file lock is
    held). Any other lock error goes ahead unlocked with a `projects.unlocked` warning on list; where there is
    no flock, `exclusiveLock`: pid and time inside, taken over past 30 s.
  - *Writes*: Touch, Update and Forget take a ctx; the temp file is created exclusively, then renamed; mode
    0600, never through a link.
  - *Bad files*: a list that does not read is a `projects.unreadable` warning and empty, a bad entry is
    skipped with one, and the next write first copies the file aside to a new `.unreadable-<time>` name
    (never over an earlier one). A newer `version` reads with `projects.newer_version` and is never written;
    unknown fields are kept (`record.extra`).

### The project search

The rules are [project-format.md, Finding the project](project-format.md#finding-the-project); the code is
`internal/core/project_find.go`. The search decides `ProjectDir` before `Deps` exist (and before the config,
which reads that directory's `domainforge.yaml`), so it is not a platform seam: it runs in `cli.app.setup`,
before `config.Load`, and its result and its checks reach core afterwards through `Deps`' search fields.

- **One `core.SearchFS` is its input**, wired once in `cmd/domainforge/main.go` by `cli.Options.SetSearch`:
  `Home`, `Open` (`store.Open`), `RealPath` (`projects.Canon`), `SameDir` (`store.SameDir`, `os.SameFile`;
  nil compares names, for the home stop on a disk that folds case) and two factories built per start
  directory, `Trusted` (`store.Trust`) and `Read` (`store.ReadTrusted`). `SearchFS.In(start)` binds them into
  a `FindIn`, field for field, and `core.FindProject(FindIn) ProjectSearch` is plain Go over what it is
  handed, so tests never reach `os.Getwd` or `$HOME`. `cli.Options` keeps the same fields one by one
  (`FindProject`, which is `SearchFS.Find`, then `Home`, `Trust`, `ReadTrusted` and `SameDir`), so a test can
  set or wrap one.
- **Trust.** `store.Trust(start)` accepts an entry whose `Lstat` owner is the current user, root or the
  start directory's `Stat` owner. It is nil where files have no owners (Windows): everything is trusted.
- **The checked read.** `store.ReadTrusted(start)` makes one `O_NOFOLLOW|O_NONBLOCK` open, checks the owner
  and that it is a regular file by `fstat` on that handle, and reads at most 1 MiB (`config.MaxProjectFile`).
  Its refusals are `core.ErrUntrusted` and `core.ErrNotRegular`. Where files have no owners, the handle is
  checked against the `Lstat` before it (`os.SameFile`). A nil `FindIn.Read` reads through `Open`'s `Files`
  after `Trusted` and an `Lstat` (tests, the browser).
- **The parser** is model's decoder (`decoder` in `yaml.go`: a yaml.v3 node tree of one document, a list or
  mapping alias refused by `scalarAliasesOnly`, never expanded). Only the top-level keys are looked at
  (`model.TopKeys`), and the user-only key and value checks are `config.ProjectFault`. `plan.go`'s
  `hasProjectKey` (`yaml.Unmarshal` into `any`, which expands aliases) must not be reused. A test reads a
  1 MiB alias bomb in bounded time and memory.
- **What it found** is a `ProjectSearch`: the start, the directory found, whether it is above, the work
  tree's root, why the search stopped, and `Data`, the found parent's `domainforge.yaml` as it was judged.
  A project found at the start keeps the start as `os.Getwd` gave it: the TUI's `flagFor` compares
  lexically, and a real path there would log a spurious `--project`.
- **The bytes judged are the bytes read.** `cli.app.readProject` hands `Data` to config, and `cli.app.pin`
  hands it to the model's first load (`store.OSFiles.Pin`, an optional interface the CLI asserts, so the
  native `Files` keeps its `ReadLinkFS`). Every later read of that file goes through `foundAbove`, that is
  `cli.Options.ReadTrusted` bound to the search's start, never a path open.
- **Config's read.** `config.Sources.ReadProject` (`cli.app.readProject`, set on every `Sources` the CLI
  builds: setup, the TUI's session factory, `configStore`) reads `domainforge.yaml` through the project's
  `Files` (`config.ReadProjectFS`: a regular file, 1 MiB), for `config.Load` and for `config.Explain` and
  `config.FindPaths` (`config list`, `get` and `path`) alike. It replaces `os.Stat` and viper's own read
  (`mergeProjectFile` and `readLayer`), which follow a link, have no cap and block on a FIFO. A nil
  `ReadProject` (library callers, tests) reads the path with the same checks through the OS.
- **The walk to a work tree's root** is `workTreeRoot`: a trusted `.git` by `model.Lstat`, 64 levels, home
  and volume roots never looked at. `agent init` and `sources.base`'s `checkBaseInTree` share it through
  `treeOf(d)`, which passes `Deps.Trusted`, `Deps.Home` and `Deps.SameDir`, so an untrusted `/tmp/.git`
  widens neither.
- **On and off.** `cli.Options.FindProject` switches the search on. Native main sets it; it is nil in the
  browser, where `WorkDir` is the open project, and in every test that does not set it, so no golden moves.
  `--project` and an operation's `Meta.NoDiscover` (`init` and `version`: the `no_discover` annotation opgen
  writes; `serve` sets it by hand) switch it off.
- **In `PersistentPreRunE`.** Setup is the root command's `PersistentPreRunE`, and the search does not load
  the project there: it looks at one file per directory (an `Lstat`, and the checked read of at most 1 MiB
  only to see `project:`), never fails, and is skipped for `version`. So `version` still works outside any
  project and with a broken file above it.

`Deps`' search fields carry the result and the checks into core, each bound as the table says. They serve
`init` (its outer project: `initInside`), `agent init` (its root: `agentRoot`) and the not-found message;
init and agent init do nothing where `Deps.FindProject` is nil. For another project the TUI's
`sessionDeps` clears `Search` and binds `Trusted` again, to that project (`app.searchSeams`, which setup
uses too); `ReadTrusted` stays on the start, since only the not-found look reads it and that needs
`Search`. `atDir` (project show, duplicate, delete) clears `Search` and keeps `Trusted`: nothing it runs
walks to a work tree's root.

| Field | Set from | Bound to |
|---|---|---|
| `Search` | the `ProjectSearch` setup made (nil when no search ran) | |
| `FindProject` | `cli.Options.FindProject` | each call's start |
| `Home`, `SameDir` | `cli.Options.Home`, `cli.Options.SameDir` | |
| `Trusted` | `cli.Options.Trust` | the project's directory (`ProjectDir`) |
| `ReadTrusted` | `cli.Options.ReadTrusted` | the search's start |
| `CommandLine` | `cliform.Args` (cliform imports core, so the CLI sets it) | |

- **The not-found message** is `notFoundHere`, and only `loadProject`'s `project.not_found` reads
  `Deps.Search`. It says where the search stopped, lists the projects one level down from `nearbyProjects`
  (256 entries, no links, no dot directories, 16 files and 4 MiB read at most, each file through
  `Deps.ReadTrusted`, and `Deps.Projects`' entries inside the start), and repeats the command that ran.
  `Op.Envelope` puts the operation's path, name and input in `Deps`' unexported `running` fields, and
  `commandThatRan` renders the input through `Deps.CommandLine` (nil: the path alone). The MCP server runs
  on the CLI's `Deps`, so it has the same `CommandLine`, and the CLI and MCP get one envelope (a parity
  case, `TestDiscover_NotFoundHintIsTheSameOverMCP`: `rename … --kind object` over both).
- **The stderr note** is `app.noteFound`, on the first open of `Deps.Files`, through `Env.Progress` (a no-op
  in the TUI: `openTUI`).
- **Tests and runners are pinned.** `cli.Options.FindProject` is nil in every test but the search's own, so
  a leftover `/tmp/domainforge.yaml` cannot reach a golden. The search's tests plant parents in
  `t.TempDir()` and assert what is found (`internal/core/project_find_test.go`,
  `internal/cli/discover_test.go`): a project two levels up; in a parent a link, a FIFO, an oversized file, a
  user-only key, a config-only file, and an untrusted owner through a fake `FindIn.Trusted`; a planted `.git`
  with a planted file above it; a dotfiles `.git` at the fake home; home spelled in another case through a
  fake `SameDir`; a case-folded name; a nested project inside `contexts/` for init.
- **Swaps are tested on both sides of the read.** The file swapped for new content, a link or a FIFO after
  the search (`TestDiscover_SwapAfterTheSearch`) and after the checked open (`TestReadTrusted_OneOpen`), and a
  start through a link owned by someone else through fake stats (`TestTrust_StartOwnerThroughALink`).
  `TestOptions_SearchIsTheOldWiring` pins main's wiring.
- **Runners pin the stop.** `scripts/tutorials.sh` and the TUI smoke (`task tui:smoke`) run the real binary
  below one shared scratch parent that holds an empty `.git` directory: a trusted entry, so the search stops
  there, and git ignores an empty one, so nothing becomes a work tree. The smoke's `HOME` and its per-run
  directories are inside that parent (`smokeEnv.runDir`, not separate `t.TempDir()`s). `tutorials.sh` keeps
  the real `HOME` (tutorial 3 runs `go`), and a tutorial's own `git init` below the parent is nearer and
  wins. The other scripts that run the binary (`checkout.sh`, the gates) pass `--project` or run inside this
  repository, whose `.git` is the stop.
