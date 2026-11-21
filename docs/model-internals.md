# The project model and the edit pipeline: internals

How `internal/model` and the write path in `internal/core` (`edit.go`,
`load.go`, the op files) work. Read this before changing either. The file
format, the commands and what an edit does as a user sees it are the spec,
[project-format.md](project-format.md).

## Model basics

- `docs/project-format.md` is the spec; `internal/model` implements it and `examples/checkout/` is a project in the layout. Tests load, validate and byte-compare it.
- `model` must not import `core` (core will import it): it reads `fs.FS` and writes `model.FS`, the same shape as `core.Files`.
- Writes are deterministic and skip unchanged files. Model files are machine-formatted (comments are not kept); `domainforge.yaml` is edited in place, `project:`, `meta:` and `gen.<target>.enabled|output|settings` only (`model.renderProjectFile`; `sameModel` cannot see `gen:`, so `gen enable|disable|set|unset` set the action themselves).
- `Plan` is pure (works on a `Clone`, mints nothing) and checks every write against the load baseline: it never removes a file `Load` did not read and conflicts (`model.conflict`, exit 5) rather than overwrite one changed since. `Commit(p, fsys, plan)` applies a plan and updates `p` (also after a partial failure, so a retry works); `Save` is AssignIDs + Plan + Commit. Writes are temp file + `Rename`, all before removes. A project written elsewhere needs `Detach()` first.
- Identity is the URI fragment (ULID; `REQ-nnn` for requirements). `AssignIDs` mints them from a `model.IDs` (`Save` calls it); tests use a fixed clock and a seeded ChaCha8.
- Renames go through `RenameObject`/`RenameContext`/`RenameField`/`RenameTerm`, which resolve first; `RewriteStaleNames` is only for hand renames already recorded in `meta.refs`.
- Editing the example by hand: write it without `meta:` changes, then load and save it once (`model.Load` + `model.Save` with `model.SystemULIDs()`, or `domainforge fmt --project examples/checkout`) so `meta:` stays canonical.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.

## Where the operations live

- The project commands (`init`, `validate`, `export`, `apply`, `fmt`) live in `internal/core/project_ops.go` (`project restore` in `restore_ops.go`; `project list|show|open|archive|unarchive|forget` in `project_registry_ops.go`, `project edit` in `project_edit_ops.go`, `project duplicate` in `project_duplicate.go`, `project delete` in `project_delete.go`; `gen enable|disable|set|unset|locate` in `gen_target_ops.go`); the edit commands in `context_ops.go`, `object_ops.go`, `field_ops.go`, `glossary_ops.go`, `req_ops.go`, `schema_map.go`, `schema_suggest.go`, `machine_ops.go`, `flow_ops.go`, `rule_ops.go` (`rule link|unlink` too; `rule check` in `rule_check.go`, `rule report` in `rule_report.go`, `rule scaffold` in `rule_scaffold.go`) and `element_ops.go` (`rm`, `rename`).

- References on the command line resolve in `internal/core/refs.go` (`resolve`): `Ctx.Obj`, bare
  `Obj` if unique, `Ctx.Obj.field`, terms, `REQ-nnn`, `From -> To`,
  `Ctx.Obj#machine[/State|/From:Event:To]`, `R-nnn`/`rule:R-nnn`, `Ctx.Flow[/Command]`/`flow:…`,
  meta URIs (whose paths mark `machine:`, `rule:`, `flow:`). Not found is exit 3, ambiguous exit 2
  listing candidates. Model-side edit helpers (`MoveObject`, `Remove*`, `ReferencesTo`…) are in
  `internal/model/edit.go`; removal never rewrites references, it leaves them for validation to
  report.

## Every write goes through edit

- **Every model write goes through `edit` (`internal/core/edit.go`)**, except the [writes below](#writes-that-skip-edit): load, normalise in memory (`RefreshURIs`, `AssignIDs`) and validate (the "before"), run a mutation closure, refuse overlong names and patterns at once (`model.Oversized`, exit 1: names ≤ 128 bytes, patterns ≤ 4 KiB), `RefreshURIs`, `AssignIDs`, validate, refuse structural errors, Plan (conflicts surface here).
  - If the "before" plan is content-only (updates in place, each file keeping its element's fragment, no duplicate ids) keep only the files whose outcome differs from it (`model.Narrow`, plus files whose new identities kept files refer to; the rest is `model.pending_fmt`), else (or when the "before" cannot plan: a structural problem this edit may fix) write the whole plan (`model.normalised`).
  - Then the safety net (`checkWrite`: `Changes.Simulate` loads the planned result, resolving paths as Plan does, so a case-insensitive disk's other spelling is the same file; refuse with `model.conflict` if an identity is lost, a removed element remains, or a structural problem appears), refuse a destructive change without `yes` (`confirm.required`, listing what it would break), then Commit (dry runs return diffs from `internal/diff`).
  - Never write another load/plan/commit sequence: give `edit` a closure.
  - It returns the problems the change introduces (code + URI + message; renames blank the old/new names via `editOpts.renamed`), whether the model changed (`action`), and `totals`.
  - `editOpts.all` (apply, fmt) skips normalising and narrowing, returns all problems, and gets the safety net without the removal check. Core messages never name CLI flags (MCP and the TUI show them); hints may be CLI commands.

## Writes that skip edit

This is the complete list; anything else that writes a project goes through `edit`.

- `init` (`runInit`) and `createProject` (`init --template`, `project duplicate`): a new project, built in memory and written as one plan through `write` in `load.go`.
- `project restore` (`restore_ops.go`, `model.PlanRestore`, then `model.Apply`): undo and redo in the TUI and the playground; model files only, each must hold the recorded hash, `Simulate` then the structural check.
- `project delete` (`project_delete.go`, below): it removes the project rather than changing the model.
- `agent init` (`agent_init.go`, `model.Apply`): the marked section of `AGENTS.md` and the skill file, never a model file.
- `gen.Apply` (`gen all`, `gen <target>`, `generate` with `dry_run: false`): generated files and `gen/.manifest`, never a model file.
- `config set` (`Config.WriteUser`): the user config file, not the project.
- `bundle.Write` (the playground's zip import): a new project, every file through `WriteNew`, all or nothing.

- **`project delete` skips `edit`** (`project_delete.go`): it removes the project rather than changing the model. It removes only what `model.Load` read and the generated files: each file under `gen/` the manifest lists (`gen.ReadManifest` vets every entry like an output) whose bytes still match its sha256, each listed file outside `gen/` that also equals what `gen.Generate` gives now at that path (`deleteScan.regenerated`: every target with its `gen:` settings, in memory, generated once and only on the first listed file outside `gen/`), and the manifest; then the empty directories. A listed file outside `gen/` that fails that is left in place and reported (`left_behind`), never refused: the manifest comes with the repository.
  - It refuses on any other file in `contexts/` or `gen/` (`project.foreign_files`), a listed file under `gen/` whose bytes differ (`project.changed_files`), a symbolic link at or along any of those paths (`model.LinkAlong`), files that are not the dry run's (`--expect` digest, `project.changed_since_dry_run`), and requires the name typed (`--confirm-name`).
  - It removes in stages so a failure is retryable with the model whole (`deletePlan.apply`): outputs outside `gen/` first, and if one fails it stops there (nothing else removed); then the files under `gen/`, the manifest only if they all went, each context's objects and flows, its `context.yaml` only if they went, glossary and requirements, `domainforge.yaml` only if everything went; past `gen/` it goes on past a failure; it reports the rest (`project.not_removed`, exit 4) and forgets the entry only when complete. A project that does not load is refused: there is no tolerant load (delete's own order never leaves a context without its `context.yaml` while its objects remain).
  - `domainforge.yaml` with other settings keeps them (`model.StripModelSections`).
- **`project duplicate`**: keeps SRC's namespace unless `--namespace` is given, copies `domainforge.yaml`'s `gen:` section into the same plan (`model.GenSection`, `Project.SeedProjectFile`: Plan renders on the seed when there is no file), refuses DEST inside SRC or SRC inside DEST (`project.nested`, through `Deps.RealPath`), checks everything as a dry run before making DEST, and on a failed write removes the directories `OpenFiles(dir, true)` made (`core.DirMaker`, `cli.madeFiles`).
- **`init --dry-run`** on a missing directory reads it as empty (`noFiles`).
- **`project duplicate` and `init --template`** build the new project in memory (`createProject`: `ApplyDocument` then `AssignIDs`, one plan), so a dry run lists every file; duplicate strips every `*model.DocMeta` from SRC's export first (`stripIdentities`, which never walks into maps: rule payloads).

## Events

- **Events follow one rule in core** (`eventRef`/`CheckEventName` in `machine_ops.go`, for `machine transition add|edit`, `flow step add|edit`, `flow failure add` `rule check --new-event`): a bare identifier names an object of the context (a transition creates it, kind event, when new; a flow never creates), `Context.Event` must exist (never created in another context); anything else is `machine.bad_event` (exit 2), an unknown context or qualified name `machine.unknown_event` and a non-event object `machine.not_an_event` (exit 1, refused, nothing written). Validate keeps reporting hand-written files as before. Apply documents (`runApply`) and `createProject` (`init --template`, `project duplicate`) refuse only `machine.bad_event` (`applyEvents` over `model.ApplyResult.Events`, the names a document writes or changes, after the merge; a name no command can write); an unknown or non-event event is reported with `ok: true` and never created, because the commands write such states (`rm` never rewrites references, `object edit --kind`, `object mv`) and states the commands can write round-trip (`TestApply_StatesTheCommandsWriteRoundTrip`: export → init → apply into an empty project reproduces the files). The TUI and the playground check the create row inline with core's message before sending.

## Machines, rules, flows and expressions

- **Machines and rules live in their object's file** (`machines:`, `rules:`), flows one per file in `contexts/<ctx>/flows/`; field constraints on the field. Transition events and flow steps' objects are object references (in `objectNames`/`flowNames`, so `meta.refs`, renames, moves and `ReferencesTo` cover them). Transitions are keyed `From:Event:To`, steps by command, rules by `R-nnn` in meta (their identity is a ULID). Every new element kind is threaded through `claims`, `Clone`/`adopt`, `AnnotateURIs`, `Locate` and apply's `snapshot`/`ownJSON`; a new kind must be too.
- **Payloads are bounded and converted in `model` (`Scope`, `Check.Bind`), not in the engine**: 64 KiB, 1024 items, depth 32; simulations 1000 events and 10 s. `internal/expr` refuses `replace`, `join`, `format` and `lists.range` at compile time (they grow values before the cost check runs). Keep any new CEL function that can grow its input out, or bound it.
- **Expressions go through `model.Options.Expressions`**, never a direct CEL import in `model`: `edit` validates on-disk state without it (only structural problems matter there), and `validateProject` passes `core.Deps.Expressions` (default `expr.New()`). A rule or guard that does not type-check, and a failing rule case, are semantic errors: writes go ahead. Payload numbers are normalised (a whole number is an int64) so YAML and JSON documents agree; `expr` converts values to the declared types before evaluating.
- Rule cases share one 30 s budget per validation (`model.Options.RuleBudget`; `Deps.RuleBudget` shortens it in tests). Cases it does not reach are one `rule.unchecked` warning, never `rule.test_failed`. `edit` passes one `model.CaseMemo` (keyed on a type-tagged payload: 2 is not 2.0) to its before and after validations: it keeps only cases that ran, so unchanged cases run once and "after" tries only those "before" did not reach. `newProblems` matches the budget warning without its count.

## Identity of copies

- **A copied file gives up its copied identities before anything refreshes URIs**: `edit` calls `model.ReleaseCopiedIDs` right after load, while each copy's meta URI still names its source (`RefreshURIs` would make the copy look like the original, and a copy that sorts first would take the original's identities).
- Which of two elements sharing a fragment is the copy (`losers` in `identity.go`): the one whose meta URI path no longer names it, else the one not in the file that path names (case-insensitive), else the later in directory order. It is a guess, so the `meta.duplicate_id` hint for claimants in different files says how to choose the other. `validate`, `ReleaseCopiedIDs`/`AssignIDs`, `Locate` and `duplicateRuleIDs` all go through `losers`.

## Templates

- **Templates** are apply documents in `internal/core/templates/` (go:embed, builds for js). `commerce.yaml` must stay byte-identical to `examples/checkout/model.yaml` (`TestTemplates_CommerceIsTheCheckoutExample`): change the example, then copy it. Every template must validate with zero errors and generate (`TestTemplates_ValidateAndGenerate`).

## Validation and gating

- Writes refuse only structural errors (`model.BlocksWrite`: parse, names, duplicates, `model.invalid`, `model.invalid_type`); semantic errors (unknown type, context, requirement, schema term) ride along with `ok: true`. `validate` exits 1 on any error. A failed operation's envelope has `data: null`.
- In apply documents null means absent (`decoder.docMapping`); in project files null and absent both read as empty.

## Encoding and parsing limits

- `model.encode` splits a large block mapping into parts (the yaml.v3 encoder keeps every event of a document until `Close`: hundreds of MB for an object with thousands of rule cases). The parts must give the bytes of one encode; `TestEncodeChunked_SameBytesAsOneEncode` checks it, and any surprise falls back to one encode, as does any comment but a line comment on a key whose value is a non-empty block collection (`commentsSplit`).
- YAML aliases of lists or mappings are refused at parse (`decoder.scalarAliasesOnly`): reading expands every use, so nested ones are a memory bomb. Never make `deref` follow a collection alias.

## Links, pruning and names

- **Every link check goes through `model.Lstat` and `model.LinkAlong`** (`links.go`): `writeAtomic` (a model file that is a link is written through, so it stays one), gen's `linkedDir` and `outputOnDisk`, `project delete`'s scan, and the CLI's `madeFiles` wrapper. `Lstat` is the FS's own where it is an `fs.ReadLinkFS` (the native store, `store.Browser`, whose `Lstat` is `Stat`: OPFS has no links), else the entry in its directory's listing (whose type is the entry's own), scanned whole (the order is not relied on): the exact name first; else the one entry matching ignoring case when the FS opens the name (a dangling link included); two such entries are `model.ErrAmbiguousName`. It never falls back to `fs.Stat`, which follows a link. `LinkAlong` walks top down: a missing path ends it with no link; any other failure refuses (gen's write, `project delete` as `model.unreadable`) or is reported (`outputOnDisk`), never taken for "no link".
- **Pruning empty directories is `model.RemoveEmptyDirs`** (with `ParentDirs`): `model.Apply`, `project delete` and a failed import's cleanup (`bundle.removeDirs`). Deepest first; only an empty real directory goes (never a link, even one to an empty directory, nor one it cannot list); it goes on past a failure and returns what it removed (delete's `dirs`) and the first failure (`*PruneError`), which `Apply` reports and the others ignore.
- **Rune classes are model's** (`text.go`): `ControlRune` (C0, DEL, C1), `LineBreakRune` (`\n \v \f \r`, NEL, U+2028, U+2029) and `HiddenRune` (controls, U+2028/2029, format characters Cf). gen's values and outputs, `gen.checkText`, core's `shownName` and the CLI's text escaping use `HiddenRune`; a project name refuses `ControlRune` and `LineBreakRune` (format characters stay allowed: ZWJ and ZWNJ are part of real names); the YAML encoder double-quotes C0 and DEL but newline, line breaks and the BOM (`quotedRune`, the set it always had: other runes read back in any style).
- **`model.CleanRelPath` is the rules every project-relative path shares** (empty, over `model.MaxPath`, not UTF-8, a backslash, absolute, a control character; an empty, `.`, `..` or drive letter segment), as `PathFaults`: every whole-path fault and the first bad segment's, so each caller reports in its own order and keeps its messages. `bundle.badName` (import entries; a directory's trailing `/` allowed) and `bundle.ProjectName` (export and import, so every export imports) report the first; `gen.checkOutput` takes the backslash and leading `/` from it and keeps its own clean-path and drive rules, so its accepted set is unchanged (refusing more there would drop the whole manifest of a project that generated before). Each package's `names_test.go` keeps the checks as they were before the merge and compares them over `modeltest.HostileNames()`: a difference must be one listed there.

## Core seams in detail

The seams in `core.Deps` that need more than the line [CLAUDE.md](../CLAUDE.md) gives them:

- `RealPath`: a directory's canonical name (natively `projects.Canon` from `cli.Options.RealPath`; nil is a lexical clean). Duplicate's nesting check and the TUI's `absDir` use it, so an alias of a project is that project.
- `ProjectDir`: the directory `Files` opens, as given (cwd or `--project`); `init` registers it, and the project commands without a directory act on it.
- `OpenFiles(dir, create)`: the files of another directory (project show, duplicate, delete), made first with `create` (`cli.Options.MakeDir`; nil makes none, so a test never makes a directory where it runs: the property harness jails it in the sandbox). Close what it returns (`atDir` does). Nil in the browser.
- `Assets`: installs the database and model natively; nil in the browser. Both come from one `cli.Options.Seams` factory (natively one `assets.Manager` per environment, so a pull through Assets reaches the open Schema seam: an MCP session's `db_pull` is seen by its next search), built only through `(*app).seams(env)` (setup, the TUI, a TUI session, serve), which also returns their close.
- `Projects`: the user's list of projects (List, Find, Touch, Update, Forget); natively `internal/projects` (`projects.json` in `config.DataDir()`: absolute clean canonical paths (`projects.Canon`: links resolved, a missing tail kept), `last_opened` with nanoseconds and sorted as a time, at most 200 (non-archived go first), every change a read-modify-write under `projects.json.lock` (flock, `LOCK_NB` retried for 5 s or until ctx is done, then `projects.locked`, with `Registry.mu` taken only once the file lock is held; any other lock error goes ahead unlocked with a `projects.unlocked` warning on list; where there is no flock, `exclusiveLock`: pid and time inside, taken over past 30 s); entries match by stored path or `Canon(stored)` (`state.find`), so a project moved and linked back keeps its entry; Touch, Update and Forget take a ctx, temp file created exclusively + rename, mode 0600, never through a link; a list that does not read is a `projects.unreadable` warning and empty, a bad entry is skipped with one, and the next write first copies the file aside to a new `.unreadable-<time>` name (never over an earlier one); a newer `version` reads with `projects.newer_version` and is never written; unknown fields are kept (`record.extra`)). Nil in the browser and in tests that do not set `cli.Options.Projects` (the ops then fail `projects.unavailable`; `init` just skips registering). It is user data, never a config key.
