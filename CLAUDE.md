# DomainForge

A Go CLI, MCP server, TUI and browser playground for modelling a domain
in DDD terms and generating OpenAPI and JSON Schema from it. The product was
called SpecForge in the planning docs (the "SpecForge — Project Plan" and
"SpecForge TUI — UX Brief" docs); every name in code is `domainforge`.

## Build commands

Automation is Taskfile.yml, not a Makefile.

```sh
task build        # dist/domainforge, CGO_ENABLED=0
task gen          # regenerate CLI commands, MCP tools, the catalog and cliform from core.Operations
task test         # go test -race ./...
task test:update  # rewrite CLI golden files
task wasm:smoke   # build GOOS=js and run `version --json` with no filesystem
task tui:smoke    # the TUI journey in a pseudo-terminal (phase 6 exit test; CI job tui-smoke)
task check        # blobs, fmt, tidy, gen:check, vet (native + js), lint, build, wasm, test
task lint:openapi # Redocly on examples/checkout/gen/openapi.yaml (network; CI job)
task hooks        # use .githooks (pre-commit runs the blob check)
```

## Architecture

```
cmd/domainforge/      main.go (native, !js) and main_js.go (browser): wiring only
internal/
  contract/           envelope, problems, exit codes: the wire contract (docs/contract.md)
  core/               the service layer and the operation table; plain Go, builds for js
  config/             Viper resolution: flag > env > domainforge.yaml > user config > default
  cli/                Cobra front end; zz_ops_gen.go is generated; tui.go opens the TUI (!js)
  cliform/            an op's input rendered back as its command line; zz_cliform_gen.go is generated; plain Go
  mcp/                MCP server (!js); zz_tools_gen.go is generated
  tui/                Bubble Tea v2 TUI (!js): frame, theme/glyphs, Domain (Lifecycle and Rules tabs editable), Schema and Generate workspaces, palette, problems, undo, mouse; calls core ops in process
  buildinfo/          version, commit and date from ldflags
  schemaorg/          parse a schema.org JSON-LD release into terms; plain Go
  schemadb/           build, open and search the SQLite database (!js), MatchProperties (schema suggest), manifest format, Unavailable
  embed/              Embedder seam, prompt formats, Fake for tests
  embed/openai/       OpenAI-compatible /embeddings client (llama-server, Ollama, Workers AI); plain Go
  assets/             native core.Assets: download, verify, install db/model; lazy SchemaDB (!js)
  model/              project model: types, ULIDs, meta URIs, load/save of the YAML project, resolve, validate,
                      the apply/export document (document.go); machines, rules, flows (behaviour*.go), the
                      expression seam (expr.go), payloads; plain Go
  expr/               CEL (cel.dev/cel-go) behind model.Expressions: rule and guard type checks, evaluation with
                      cost limits; plain Go, builds for js
  diff/               line-based unified diffs (Myers) plus the structured hunks; plain Go
  gen/                OpenAPI 3.1 and JSON Schema 2020-12 generators, their trace, gen/.manifest; plain Go
  store/              native core.Files: os.Root; WriteFile creates parent dirs, Rename replaces (!js)
tools/opgen/          generator: core.Operations to Cobra commands, MCP tools, the agent describe catalog and cliform
tools/dbbuild/        builds dist/db/v1/{schemaorg-<v>-<sha12>.db.zst, manifest.json}
deploy/data/          Worker serving the R2 bucket at domainforge.sandwichlabs.dev/data/
spec/                 DomainForge modelled as a DomainForge project (dogfood); must stay valid
spikes/kronk/         separate module: the phase 0 in-process embedding spike (retired)
scripts/              wasm-smoke.mjs, checkout.sh (phase 2 exit: the example from CRUD commands)
```

**Rules that keep the front ends honest**

- `internal/core` never prints, prompts, or reads flags or environment variables. It takes typed input and returns `Result[Out]` or a `*contract.Error`.
- Every operation is a constructor func in core (`func SchemaSearch() Op[In, Out]`) listed in `core.Operations()`. Commands, tools and the `agent describe` catalog (`internal/core/zz_catalog_gen.json`) are generated from that list, never hand-written. Add an operation, then run `task gen`. `tools/opgen`'s test fails if the generated files are stale.
- `Meta.Destructive` marks removals; an input with a `Yes` field must set it (opgen checks). MCP tools carry it as `destructiveHint`.
- Input struct tags drive both front ends:
  - `json` is the MCP argument name; no `omitempty` means required.
  - `jsonschema` is the description, reused as the CLI flag usage.
  - `arg` binds a positional argument (strings only).
  - `flag` and `short` bind a flag.
  - `file` (strings only) binds a flag that takes a path: the generated command reads that file, or stdin for `-`, into the field (`readFileFlag` in `internal/cli/file.go`), while MCP takes the content itself. `apply -f` is the example. Core never reads the OS filesystem or stdin.

  Every field needs `arg`, `flag` or `file`, so the CLI and MCP surfaces cannot drift apart.
- Defaults and validation live in core, not in tags, so the CLI and MCP agree. Zero means unset; a field whose zero value is meaningful must be a pointer.
- Platform differences come in through seams in `core.Deps`:
  - `Schema`: the local SQLite database natively, the hosted API in the browser. Opened lazily.
  - `Assets`: installs the database and model natively; nil in the browser.
  - `Files`: `os.Root` natively, OPFS in the browser. Opened lazily, on first use.
  - `Config`: the resolved settings with their sources, and the user config file (`config get|set|list|path`); nil in the browser. The config commands run even when the configuration does not load, so they can repair it.
  - `Expressions`: checks and evaluates rule and guard expressions (`model.Expressions`); nil is CEL (`internal/expr`), natively and in the browser.
  - `IDs`: mints ULIDs for new model elements; nil is the system clock and crypto/rand. Tests pass a seeded source (`cli.Options.IDs`), shared by every command in one test or two runs mint the same IDs.
- `internal/cli/parity_test.go` runs each case through the CLI (`--json`) and MCP and asserts the JSON is identical.

**TUI**

- `internal/tui` is a front end like `internal/cli` (`cli` imports it, never the reverse). It gets the `core.Deps` the CLI's `setup` built (with `Log` discarded: stderr is the screen) and runs operations in process: `export`, `validate` and `term show` for a snapshot, the `show` ops lazily for the selection, the write ops for every edit. It never reads project files or `internal/model` itself (rendering `model.Document` from `export` is fine); if a read is missing, add it to core (`object show --source` exists for the Source tab).
- Every operation runs through `runOp` in `internal/tui/data.go`: off the Update loop in a `tea.Cmd`, serialised by the executor (an RWMutex over the project files: writes alone and one at a time, project reads shared, so a read never sees a half-committed write; reads of the schema.org database alone take no lock, `readsProject`), panic-safe, logging the command line from `cliform.Args` (generated; `internal/cli/cliform_test.go` round-trips every op through the real parser). Results carry a generation number; stale ones are dropped.
- Reads go through `readOp` (same file): through the executor and `safeRun`, but never `busy`, so they never hold input, never reload the snapshot and are logged only when their callback says so (`logLine`; a search coalesces with the previous search line). The callback checks its own generation; a read whose ctx was cancelled before its turn does not run. Writes stay `runOp`. A chain of writes (accept all) starts the next `runOp` from the previous one's `then`/`fail`, so `busy` never reaches 0 in between. A write cancels the project-lane suggest reads in flight (`cancelProjectReads`); their callers load again after it.
- Schema (`schema.go`, `schema_view.go`): its state is `Model.sch`, a value (View draws a copy; only Update writes its maps). Searches are debounced through `Tick` (`searchTickMsg`, 150 ms), run keyword then hybrid (`--why`) under one generation and a cancellable ctx (a newer query cancels it), and never pass `--for` (it would load the project and put the search on the write lock). Keys that act on a result (`m c o y enter space`) wait in the input buffer while the results shown are not the current query's (`waitResults`: a pending debounce, or results for another query line or pending setting); everything behind them waits too, and they replay when the results land. A result merge never moves the selection: it follows the term by id, and selects nothing when the term left. A search that embeds the query is bounded (3 s): past it the keyword results stand and the chip says semantic off. Leaving Schema cancels the search; returning runs it again. for: follows its object by identity (`forID`, `reanchor`). Before any schema read that could auto-pull (search, show, tree, suggest), `db status` must say a database is installed (`sch.status == dbReady`, set by `enterSchema` or `withDB`); never add one that skips it. While the mapping view waits for its first rows, input is held like behind a write (`mappingEmpty` in `gated`) and replays when the suggest read lands. Query prefixes are parsed by `core.ParseSearchQuery` into the op input, so the log shows options. The Examples tab is an honest empty state: the database has no examples.
- Generate (`generate.go`, `generate_view.go`): its state is `Model.gw`. The dry run (`gen all --dry-run`, or `gen <target> --dry-run` after `x`) is a read (`readOp`, project lane), never `busy`; `wants()` (run after every message) starts what the workspace on screen lacks: targets, the dry run when `runSnap != snap.gen` (and no write or its reload is pending), git history, the whole-file `gen trace FILE` of the focused output (the trace strip, cached per run) and, on the Trace tab, `gen trace FILE:LINE`. Keys that act on the dry run (`w c t enter J K`) wait while it is not the current snapshot's (`genWait`, through `waitResults`), and replay when it lands. Only the first run and `x`/`X` are logged (a run again after a change is not). `w` is a `runOp` of `gen all` or `gen <target>`; hand-edited files get a confirm listing them first (and `confirm.required` from core opens it too), errors turn it off with the footer's reason. The dry run records the stamps of the model and of the generated files (`stamped`; the manifest's files, the manifest and the run's files, `genPaths`) under its read lock; the poll fingerprints the same files (`genStamp`), so a hand edit of an output makes the run stale like a model edit. `w` is `guarded`: under the write lock it refuses (`gen.changed_since_dry_run`, TUI only) when either stamp moved, and runs the dry run again for review. `c` asks git (`status --porcelain -z` over the manifest's files, the manifest and every file a write here touched) which generated files differ, prefills the message from that set, stages it with `GitRun` (`add`, `rm --cached`), then runs `git commit -m MSG -- FILES` from `GitCmd` through `Exec` with the terminal handed over (hooks and a signing pinentry can ask), its output teed to the log; never a push. Every path-taking git call passes `--literal-pathspecs`. Outside a repository (`rev-parse` in the history read) `c` is off with the reason in the footer, and the palette leaves it out. There is no post-generate hook setting (`gen:` has no hook key): `H` says so. GenFile's `Hunks` and `Data` (`json:"-"`) carry the diff and the file to the TUI. Domain's object Trace tab is `gen locate <ref>`, loaded by `wants()` when shown; `enter` sets `gw.want` and Generate's Preview opens at the line once the run lands. A jump to Domain from Trace, Lint or the palette records `backWS`; `esc` in Domain goes back (any other workspace change clears it).
- The palette (`palette.go`, `:`/`ctrl+p`, mode PALETTE, dispatched after confirm and before overlays and forms, so `q` is text in it): commands are a table of TUI actions with their key and CLI form (`cliLine`); Domain's verbs are built from the element the key would act on there (the field under the Fields cursor, else the selection) and left out when nothing applies, undo and redo show their log line, and commit is left out when it is off. Running one switches to its workspace and dispatches its key, so there is no second path to any action. Elements jump through `selectTarget` (shared with the problems panel); schema.org types search keyword-only, types only, through `withDB` (never before `db status` says ready) and lock-free. Recent holds the last five picks.
- The problems panel (`problems.go`) covers the body: `problemItems` is the failed command's problems, then validate's, then the current dry run's `gen.*` findings, narrowed by `f` (severity). `enter` jumps to the element (or Generate's Lint for `gen.*`), `.` is `quickFixFor`.
- Undo (`undo.go`): every `runOp` whose result is a non-dry-run `EditOut` records `FileChange.Old`/`New` (`json:"-"`, the bytes `model.Commit` replaced and wrote) as an `undoEntry`, pushed on success; a new write clears redo. `u`/`ctrl+r` run `project restore` with the entry's bytes and the hash of what the write left, so a file changed since is `model.conflict` (stack cleared, a toast); the restore is a `runOp` like any write (busy rules, reload), logged as `(undo: restore N files: …)`, and never pushes an entry. A snapshot that is not the reload after our own write and shows a stacked file's stamp changed clears the stack (toast). Generated files are not on it. `project restore` (`core/restore_ops.go`, `model.PlanRestore`) is the one write besides `init` that skips `edit`: model files only, each must hold the recorded hash, `Simulate` then the structural check, then `model.Apply`.
- Quitting cancels every read at once (`Model.rctx`, `cancelReads`; `readOp` ties each read's context to it): a slow embeddings server no longer holds the exit (the deferred schema DB `Close` waited for it). Writes still run on `ctx` and are waited for.
- Seams in `tui.Options`: `Git` (branch and dirty, `tui.GitCommand`), `GitRun` (git commands in the project directory: Generate's history, status and staging, `tui.GitRunner`), `GitCmd` (the commit's command, run through `Exec` with the terminal handed over, `tui.GitExec`; either nil means no commit), `EditFile`/`EditText` (`$EDITOR`), `Exec` (`tea.ExecProcess`), `Tick` (every timer: spinner, toast, which-key, the 1 s file poll, the search debounce), `Getenv`, `Open` (o: a URL in the browser; tests record it), `Now` (search timings; tests fix it). Schema tests use the checkout-30.1 fixture database built once per binary (`fixture_test.go`: `withDB`, `countingDB`, `fakeAssets`). Tests replace them all and pump commands synchronously (`harness_test.go`); `Tick` returns nil there, so timers are messages the test sends. `harness.hold()`/`release()` queue commands so a test can press keys while an operation is in flight (`async_test.go`).
- **Busy rule and ownership.** While a write or dry run is in flight (`Model.busy`), or the reload after a write has not arrived (`reloadW`), every key, paste and click is held in order (`keybuf`, capped at 256: past it the whole queue is dropped with a toast) and replayed through the normal handlers when the TUI is idle again (`replay`); an event that starts another operation leaves the rest waiting behind it. Never drop or reorder input: type-ahead must not turn into a different command. Only quitting (ctrl+c; q when it cannot be text) and resize act at once; the wheel is held like a click, but at most 16 notches (`maxWheelHeld`), and a wheel never evicts the queue: past the cap it alone is dropped. Each form and dialog gets an id when it opens (`Model.adopt`); `runOp` records the open form's id and a result's callbacks may close or annotate only that form (`m.owned`, `closeForm`, `formFail`). The delete dialog's element is captured at `d` time; it has no `y` shortcut. Quitting while busy waits (`quit`, `quitMsg` from signals); Bubble Tea's own signal handler is off.
- Changes on disk: the poll fingerprints domainforge.yaml, the glossary, requirements and `contexts/**` (never the rest of the directory) through `Deps.Files`, per file. Only a write that is followed by a reload adopts its stamp; a dry run or a failed write compares it like the poll. A form open during a change gets a banner (`ctrl+l` reloads, dropping it), and submitting an edit whose file changed since the snapshot it was filled from asks first (`guardOverwrite`); the file comes from the element's detail, filled in when it arrives, else any project change counts.
- ctrl+z suspends only when a job-control shell started the process (`canSuspend`: own process group, SIGTSTP not ignored); otherwise a toast says so.
- Selection is anchored by identity (URI fragment, then name) across reloads, for the lists and the Fields cursor.
- `View`/`Render` draw a copy and never change the model; `Update` runs the layout pass (`frame()`) after each message, which records panel rectangles and scroll offsets.
- Every model, disk or operation string drawn goes through `oneLine` (single-line cells: newlines shown as `\n`, controls dropped) or `clean`/`wrap`; UI text with Unicode glyphs goes through `glyphs.text` so ASCII mode stays ASCII (`TestASCIIGlyphsAreASCII`).
- The snapshot is three loads (export, validate, `term list --usage`): keep it that way (`TestSnapshot_500ObjectsIsFast`, < 300 ms for 500 objects). Never call a show op per element in it.
- Lifecycle and Rules tabs (`behaviour.go`): the object's machines and rules as row lists with a cursor anchored by identity (`lcRow.key`: `s:machine/State`, `t:machine/From:Event:To`, the add rows `+s:`/`+t:`/`+m`; `ruleKey`: `r:R-001`, `+r`), restored after each reload (`restoreBehaviour`). One core op per action, so one log line and one undo step each: `n` opens an inline sentence form (`form.sentence`, drawn in place of the add row `form.at`) for `machine add`, `machine state add` or `machine transition add` (`newTransition`, also `enter` on a state: From is that state, else the initial one, To is empty until chosen, so the same keys give the same transition; `on` is a picker, `formField.create`, over the context's events, recent first, fuzzy, whose "+ create new event X" row must be chosen explicitly: enter on text that names no event is refused inline, since core creates any event it is given); `I`/`T` are `machine state edit`; `d` is `rm --kind state|transition|rule` after the usual dry run; Rules' `n` and `c` are stacked forms (`rule add`, `rule case add`); rule rows lead with the enforcement glyph (`model.ObjectRuleEnforcement`: ~ extension, ✎ docs) with the severity as muted text, and transition and rule rows carry ✖/⚠ inline for validate's problems on their URI (`elemProblems`), the focused row's first in the strip; `t` is a `readOp` of `rule test` whose result is stored under the rule's ID and the snapshot stamp it ran on (`ruleRuns`), shown only while the stamp is current. The tab keys run in `mainKey` before Domain's, so `n`, `d` and `t` there mean add, remove and test. The Flows and Rules workspaces stay notes (CLI and MCP only in v1).
- Mouse (`mouse.go`): `frame()` resets and records the clickable boxes (`Model.hits`) from the layout it draws: the header's counts (`countsX`), the workspace tabs (`wsSpans`), each workspace's panels (`m.rects`, set by `domainBody`, `schemaBody`, `generateBody`), rows and main-pane tabs (`tabSpans`, from the row that draws them). `onClick`/`onWheel` run the topmost box's action, only in NORMAL mode with no overlay; a click on a stale Schema result waits like `m` (`waitResults`). Never compute click positions from assumptions about the layout; record them where it is drawn.
- Responsive bands: ≥120 columns full (log from 30 rows), 80–119 narrow (left stack 28, short tab labels side by side, log hidden), <80×24 single pane, below 40×10 (`minW`, `minH`) the centered "Enlarge the terminal" screen, where input does nothing but quit. `TestResponsive_EveryWorkspaceFitsEverySize` renders every workspace, overlay and inline form at a sweep of sizes; goldens cover each workspace at 120×36, 80×24 and 70×20.
- Themes: `TestThemes_Contrast` computes WCAG ratios for every role on the ground and on the cursor row (text and muted 4.5:1, signal colors 3:1; high contrast 7:1 and 4.5:1; chips 4.5:1). Change a palette only with that test passing.
- Inputs and forms are the TUI's own (`form.go`), not huh v2: they edit a cell or a sentence in place, share the key dispatch and the busy rule, and have no blink timer, so golden frames stay deterministic. Don't adopt huh for new forms.
- The exit test (`smoke_test.go`, build tag `smoke`, `task tui:smoke`) builds the binary, runs it in a pseudo-terminal (`creack/pty`) with an isolated HOME/XDG and no `DOMAINFORGE_*`, the checkout-30.1 fixture database installed in `XDG_DATA_HOME` (keyword mode), and reads the screen through `charmbracelet/x/vt`, whose reply pipe must be drained back into the pty. Every wait is a bounded poll on screen text (10 s), never a sleep; send `esc` alone and wait (esc followed at once by a key reads as alt+key); wait on text that survives truncation at 80 columns. At the end of each size it compares `export --json`, less every `meta`, with `testdata/smoke/journey.json` (one golden for both sizes; rewrite it deliberately with `task tui:smoke -- -update`), so a write that stores a wrong value fails even when the screen looks right. CI runs it on Linux always and on macOS (`en_US.UTF-8`) on push to main. `go vet -tags smoke` runs in `task vet`.
- Golden frames are ANSI-stripped and checked to be exactly w×h (`go test ./internal/tui -update`); one keeps its escapes (`\e`) to catch theme changes. Key dispatch order: confirm, palette, overlay, form, filter (and Schema's query line or Properties filter: `sch.editingInput`), `g` prefix, globals, workspace, so typing never fires a global key.

**Wasm**

The browser build compiles the real Cobra and Viper tree, and CEL (about +24 MB raw, +4 MB gzip: 37.5 MB raw, 7.3 MB gzip, 4.9 MB brotli in S5; `model.Expressions` is the seam to swap it for a hosted or no checker, but `core/project.go` defaults to `expr.New()` unconditionally, so leaving CEL out of the browser means moving that default into `!js`/`js` files). Anything that cannot run in a browser goes behind `//go:build !js`: the MCP SDK (about 14 MB), the TUI (Charm) and `os.Root`. The embeddings client is plain `net/http` and builds for js. The browser has no filesystem, so config file reads are skipped there (`Options.NoConfigFiles`). `task wasm:smoke` runs with Go's browser `wasm_exec.js` and no fs; `wasm_exec_node.js` would hide such bugs.

## Conventions

These follow Slaw (`../vibe`) and deli:

- `internal/` not `pkg/`.
- No package-level mutable state. The command tree is built per `Run` with its own `viper.New()`.
- `log/slog` is injected through `core.Deps`. Logs are JSON on stderr, at error level unless `--verbose`.
- Wrap errors with `%w` and a lowercase context phrase, and compare with `errors.Is` and `errors.As`.
- Errors that reach the user are `*contract.Error`, carrying an exit code and problems:
  - Cobra parse errors become usage errors where they arise (`SetFlagErrorFunc`, `usageArgs`).
  - Any other untyped error is a bug and exits 70.
- In MCP mode stdout is the protocol channel; nothing else writes to it.
- Tests use testify (`require` for preconditions, `assert` for checks), table cases, and golden files under `testdata/golden` (rewrite them with `-update`). Isolate config with `t.Setenv("XDG_CONFIG_HOME", t.TempDir())`.
- Lint with golangci-lint v2 (`.golangci.yml` is the Slaw base set) pinned to v2.14.0. GitHub Actions are pinned to commit SHAs.
- Releases come from native-matrix builds, with no GoReleaser (phase 3).
- No binaries or bulk data in git: `scripts/check-blobs.sh` fails on any binary or any file over 512 KiB, in `task check`, CI (every commit of a PR) and the pre-commit hook. Databases go to `dist/` or `./data`.
- Secrets (the Cloudflare account ID and token) live in `.env`, which is git-ignored. They are never config keys.

## Schema database

- The prompt formats in `internal/embed` (`QueryFormat`, `DocumentFormat`) are part of the database contract and are stored in its meta table. Workers AI must use the same ones.
- The model a database needs (ID, SHA-256, URL, dims) lives in the database's meta table, not the manifest.
- Tests never need the real model: `embed.Fake` plus `internal/schemaorg/testdata/mini.jsonld` build a fixture database. `checkout-30.1.jsonld` is a subset of the real 30.1 vocabulary (the terms the checkout example touches, comments cut to 160 characters), extracted from a built database, for tests that need real domains and labels (suggest, `schema.out_of_domain`). Use `embed.Fake{Dims: 1024}` with it: at 64 dimensions word collisions rank noise.
- MCP output schemas cannot be recursive, so tree output is a flat list with `parent` and `depth`.

## Project model

- `docs/project-format.md` is the spec; `internal/model` implements it and `examples/checkout/` is a project in the layout. Tests load, validate and byte-compare it.
- `model` must not import `core` (core will import it): it reads `fs.FS` and writes `model.FS`, the same shape as `core.Files`.
- Writes are deterministic and skip unchanged files. Model files are machine-formatted (comments are not kept); `domainforge.yaml` is edited in place, `project:`, `meta:` and `gen.<target>.enabled` only (`model.renderProjectFile`; `sameModel` cannot see `gen:`, so `gen enable|disable` set the action themselves).
- `Plan` is pure (works on a `Clone`, mints nothing) and checks every write against the load baseline: it never removes a file `Load` did not read and conflicts (`model.conflict`, exit 5) rather than overwrite one changed since. `Commit(p, fsys, plan)` applies a plan and updates `p` (also after a partial failure, so a retry works); `Save` is AssignIDs + Plan + Commit. Writes are temp file + `Rename`, all before removes. A project written elsewhere needs `Detach()` first.
- Identity is the URI fragment (ULID; `REQ-nnn` for requirements). `AssignIDs` mints them from a `model.IDs` (`Save` calls it); tests use a fixed clock and a seeded ChaCha8.
- Renames go through `RenameObject`/`RenameContext`/`RenameField`/`RenameTerm`, which resolve first; `RewriteStaleNames` is only for hand renames already recorded in `meta.refs`.
- Editing the example by hand: write it without `meta:` changes, then load and save it once (`model.Load` + `model.Save` with `model.SystemULIDs()`, or `domainforge fmt --project examples/checkout`) so `meta:` stays canonical.
- The project commands (`init`, `validate`, `export`, `apply`, `fmt`) live in `internal/core/project_ops.go` (`project restore` in `restore_ops.go`; `gen enable|disable|locate` in `gen_target_ops.go`); the edit commands in `context_ops.go`, `object_ops.go`, `field_ops.go`, `glossary_ops.go`, `req_ops.go`, `schema_map.go`, `schema_suggest.go`, `machine_ops.go`, `flow_ops.go`, `rule_ops.go` and `element_ops.go` (`rm`, `rename`).
- **Machines and rules live in their object's file** (`machines:`, `rules:`), flows one per file in `contexts/<ctx>/flows/`; field constraints on the field. Transition events and flow steps' objects are object references (in `objectNames`/`flowNames`, so `meta.refs`, renames, moves and `ReferencesTo` cover them). Transitions are keyed `From:Event:To`, steps by command, rules by `R-nnn` in meta (their identity is a ULID). Every new element kind is threaded through `claims`, `Clone`/`adopt`, `AnnotateURIs`, `Locate` and apply's `snapshot`/`ownJSON`; a new kind must be too.
- **A copied file gives up its copied identities before anything refreshes URIs**: `edit` calls `model.ReleaseCopiedIDs` right after load, while each copy's meta URI still names its source (`RefreshURIs` would make the copy look like the original, and a copy that sorts first would take the original's identities).
- **Payloads are bounded and converted in `model` (`Scope`, `Check.Bind`), not in the engine**: 64 KiB, 1024 items, depth 32; simulations 1000 events and 10 s. `internal/expr` refuses `replace`, `join`, `format` and `lists.range` at compile time (they grow values before the cost check runs). Keep any new CEL function that can grow its input out, or bound it.
- **Expressions go through `model.Options.Expressions`**, never a direct CEL import in `model`: `edit` validates on-disk state without it (only structural problems matter there), and `validateProject` passes `core.Deps.Expressions` (default `expr.New()`). A rule or guard that does not type-check, and a failing rule case, are semantic errors: writes go ahead. Payload numbers are normalised (a whole number is an int64) so YAML and JSON documents agree; `expr` converts values to the declared types before evaluating.
- **Every write except `init` goes through `edit` (`internal/core/edit.go`)**: load, normalise in memory (`RefreshURIs`, `AssignIDs`) and validate (the "before"), run a mutation closure, refuse overlong names and patterns at once (`model.Oversized`, exit 1: names ≤ 128 bytes, patterns ≤ 4 KiB), `RefreshURIs`, `AssignIDs`, validate, refuse structural errors, Plan (conflicts surface here), if the "before" plan is content-only (updates in place, each file keeping its element's fragment, no duplicate ids) keep only the files whose outcome differs from it (`model.Narrow`, plus files whose new identities kept files refer to; the rest is `model.pending_fmt`), else (or when the "before" cannot plan: a structural problem this edit may fix) write the whole plan (`model.normalised`); then the safety net (`checkWrite`: `Changes.Simulate` loads the planned result, resolving paths as Plan does, so a case-insensitive disk's other spelling is the same file; refuse with `model.conflict` if an identity is lost, a removed element remains, or a structural problem appears), refuse a destructive change without `yes` (`confirm.required`, listing what it would break), then Commit (dry runs return diffs from `internal/diff`). Never write another load/plan/commit sequence: give `edit` a closure. It returns the problems the change introduces (code + URI + message; renames blank the old/new names via `editOpts.renamed`), whether the model changed (`action`), and `totals`. `editOpts.all` (apply, fmt) skips normalising and narrowing, returns all problems, and gets the safety net without the removal check. Core messages never name CLI flags (MCP and the TUI show them); hints may be CLI commands.
- References on the command line resolve in `internal/core/refs.go` (`resolve`): `Ctx.Obj`, bare `Obj` if unique, `Ctx.Obj.field`, terms, `REQ-nnn`, `From -> To`, `Ctx.Obj#machine[/State|/From:Event:To]`, `R-nnn`/`rule:R-nnn`, `Ctx.Flow[/Command]`/`flow:…`, meta URIs (whose paths mark `machine:`, `rule:`, `flow:`). Not found is exit 3, ambiguous exit 2 listing candidates. Model-side edit helpers (`MoveObject`, `Remove*`, `ReferencesTo`…) are in `internal/model/edit.go`; removal never rewrites references, it leaves them for validation to report.
- **MCP tool policy**: keep the tool list small (20 today; `TestMCP_ToolCount` caps it). The fine-grained edit commands have `Tool: ""` (CLI only); agents use `model_apply` to add and change, and `model_rm`, `model_rename`, `schema_map`, `schema_unmap`, `schema_suggest`, `rule_test`, `machine_simulate`. A new op is CLI only unless an agent cannot do the job with those.
- Input pointers (`*string`, `*bool`, `*[]string`) mean "set only if given": opgen sets them when the flag `Changed`, so `--description ''` clears. `[]string` flags repeat without splitting (`StringArrayVar`); tag `split:","` for comma lists (`--enum a,b`).
- Writes refuse only structural errors (`model.BlocksWrite`: parse, names, duplicates, `model.invalid`, `model.invalid_type`); semantic errors (unknown type, context, requirement, schema term) ride along with `ok: true`. `validate` exits 1 on any error. A failed operation's envelope has `data: null`.
- Schema checks go through `SchemaDB.Lookup`, one batch per validation, which never pulls a database. Never use `Show` or `Search` for a check: on the lazy native DB they may auto-pull.
- In apply documents null means absent (`decoder.docMapping`); in project files null and absent both read as empty.
- Rule cases share one 30 s budget per validation (`model.Options.RuleBudget`; `Deps.RuleBudget` shortens it in tests). Cases it does not reach are one `rule.unchecked` warning, never `rule.test_failed`. `edit` passes one `model.CaseMemo` (keyed on a type-tagged payload: 2 is not 2.0) to its before and after validations: it keeps only cases that ran, so unchanged cases run once and "after" tries only those "before" did not reach. `newProblems` matches the budget warning without its count.
- `model.encode` splits a large block mapping into parts (the yaml.v3 encoder keeps every event of a document until `Close`: hundreds of MB for an object with thousands of rule cases). The parts must give the bytes of one encode; `TestEncodeChunked_SameBytesAsOneEncode` checks it, and any surprise falls back to one encode, as does any comment but a line comment on a key whose value is a non-empty block collection (`commentsSplit`).
- Which of two elements sharing a fragment is the copy (`losers` in `identity.go`): the one whose meta URI path no longer names it, else the one not in the file that path names (case-insensitive), else the later in directory order. It is a guess, so the `meta.duplicate_id` hint for claimants in different files says how to choose the other. `validate`, `ReleaseCopiedIDs`/`AssignIDs`, `Locate` and `duplicateRuleIDs` all go through `losers`.
- YAML aliases of lists or mappings are refused at parse (`decoder.scalarAliasesOnly`): reading expands every use, so nested ones are a memory bomb. Never make `deref` follow a collection alias.

## Generation

- `internal/gen` is plain Go (builds for js) and never touches the filesystem: `Resolve` (settings: flag > `gen:` in `domainforge.yaml` > default), `Generate` (files in memory with their trace), `PlanRun` (compare with the files and `gen/.manifest`), `Apply` (write). The ops are in `internal/core/gen_ops.go`; a new target is one entry in `gen.Targets()`.
- One JSON Schema mapping (`schema.go`) serves both targets; they differ in how a schema names another (`refTo`). Documents are `Node` trees emitted by `node.go`, never through map iteration, so output is deterministic, and every line records its source element: that is the trace, recomputed by generating again.
- Generated bytes hold no ULIDs, timestamps or build info: `examples/checkout/gen/` is committed and must regenerate byte for byte (`go test ./internal/gen -update` rewrites it; `scripts/checkout.sh` diffs it).
- A write refuses on any validation error (`gen.blocked`, exit 1), and replacing or removing a file the manifest does not vouch for needs `yes` (`confirm.required`). The manifest is untrusted input (it comes with a clone): entries are checked like outputs, and a run removes only files where its target writes now.
- Temporary files (model and gen) go through `model.WriteTemp`: a random name created with `Files.WriteNew` (exclusive, never follows a link). Never write a temp file with `WriteFile` at a predictable name.
- Names (schemas, files, operationIds, paths) are allocated through one used-set per document; `Node.set` panics on a duplicate key (Generate turns it into exit 70): use `replace` to change a value on purpose.
- An aggregate root has three OpenAPI schemas: read (`Order`, responses, open unless `strict_responses`), write (`OrderInput`: no identity, no lifecycle field in actions mode) and merge patch (`OrderPatch`). The JSON Schema files are the read shape, closed.
- `gen:` is read by `model.Load` (strictly) but never written: `renderProjectFile` leaves it alone.
- `task lint:openapi` runs Redocly (pinned) on the example's `openapi.yaml`; it needs the network, so it is a CI job, not part of `task check`. Rules turned off are in `scripts/redocly.yaml` with reasons.

## The spec

`spec/` models DomainForge itself. Keep it valid (`TestSpec_IsValidAndCanonical` and CI's `validate --project spec` fail otherwise), change it with the CLI (`--project spec`), and when a slice lands, update its requirement's status (`domainforge req edit REQ-nnn --status done --project spec`) and add the next slice's.

## Before handing back a change

Reviews of phases 2–5 and the TUI kept finding the same five kinds of bug, late. Check each one that applies, with a test, before calling a change done:

- **Timing.** Anything async (TUI ops, reads vs writes, quit, reloads) gets a hold/release test: hold the operation, press keys, then deliver the result. A result may only touch the form, dialog or selection it started from.
- **Stale state and the wrong target.** An action acts on what was shown: anchor selections by identity (URI fragment), not index; a verb on a result waits for the result of the current query; a write refuses a stale dry run; a label and its CLI form name the element the action really hits.
- **Hostile and oversized input.** Every input that reaches core from a document, MCP, a payload, a project file or a manifest has a size, depth and count cap and fails fast (`*.too_large`, parse errors), never by exhausting memory or time. Add a fuzz or bomb case.
- **Filesystem reality.** Symlinks (at the target, a parent and a temp name), case-insensitive disks, a project in a subdirectory of the git repo, hand renames and hand-added or copied files, files that changed since Load. Never write through a link; never remove what was not loaded.
- **Round trips.** Dry run equals the real run; a second run changes nothing; export → apply is a no-op; CLI and MCP agree (parity case). A new element kind or op goes through the generic tests, not just its own.

For the TUI, also run the real binary: `task tui:smoke` drives it in a pseudo-terminal through a journey with fast key bursts at 120×36 and 80×24.

Settle the rules a change depends on (what null means, what blocks a write, which element keeps an identity, defaults) in the spec or this file before building on them, not in review.

## Working in this repo (agents)

- Run long commands in the foreground with a timeout. Never poll with a loop like `until ! pgrep -f X`: `pgrep -f` matches the loop's own command line and it never exits.
- Don't use `git stash` (it takes staged work with it), and don't switch branches you were not asked to switch.
- Delete only files you created, anywhere, including shared scratch and temp directories.
- Assert counts and structure, not wall-clock time: CI runners and `-race` are slow and noisy.
- Editor diagnostics can be stale; `task check` is the truth.

## Things that are easy to get wrong here

- Editing `zz_*_gen.go` by hand: change `tools/opgen` or the operation table instead.
- Opening project files or the database in `PersistentPreRunE`: `version` must work outside any project and without a database.
- No model runtime is linked: embedding goes to an external OpenAI-compatible server (`embed.url`). Linking one (Kronk, yzma) pulled in libffi at init and broke the binary on slim and Alpine images; keep `CGO_ENABLED=0` and the binary static.
- A server must pass the parity check (`schemadb.ParityMin`: its vectors for three stored terms against the stored ones) before its query vectors are used. A failed check is reused for 30 s; an embedder that fails mid-session is dropped and checked again. Tests serve `embed.Fake` over `httptest` so the check passes.
- A new `Config` field must be added to `config.Keys` (and to the table in `TestLoad_EveryKeyFromEachSource`), or its `DOMAINFORGE_*` variable is silently ignored; `TestKeysCoverEveryField` fails until it is.
- `tools/dbbuild` resolves `embed.*` through `config.Load` too, so one `DOMAINFORGE_EMBED_URL` serves builds and queries.
- `embed.url` and `embed.api_key_env` are `config.UserOnlyKeys`: a project file that sets them is a config error. Print `openai.Redact(url)`, never the raw URL (it can hold credentials or a Cloudflare account ID).
- API keys come from the variable `embed.api_key_env` names, never from config. A Workers AI `embed.url` contains the account ID, so it belongs in the environment, not a committed `domainforge.yaml`.
- `db.url` is empty by default until the distribution pass; internally, point it at a mirror with the `<url>/v1/manifest.json` layout. With a URL set and `db.auto_pull` on, an `assets.Manager` built in a test reaches the network, so set `DB.URL` explicitly in tests.
- Published database files are named by hash (`schemaorg-<v>-<sha12>.db.zst`) and cached for a year. Never overwrite one; `task db:publish` merges the live manifest and uploads it last.
- Treating a nil slice in an envelope as fine: problems and next must be `[]`, and data is `null` only on failure.
- The plan's `specforge` names: use `domainforge`, `DOMAINFORGE_*` and `domainforge.yaml`.
