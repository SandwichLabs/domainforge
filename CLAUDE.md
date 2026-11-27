# DomainForge

A Go CLI, MCP server, TUI and browser playground for modelling a domain in DDD terms and generating OpenAPI,
JSON Schema, TLA+ (for model checking) and Markdown documentation from it. The product was called SpecForge in the planning docs (the "SpecForge — Project Plan"
and "SpecForge TUI — UX Brief" docs); every name in code is `domainforge`.

## Required reading by area

Read the area's doc before changing it: it holds the rules that area's reviews kept finding broken.

| Working in | Read first |
|---|---|
| `internal/tui`, `internal/cli/tui.go`, `internal/exprlex`, `internal/cliform` | [docs/tui.md](docs/tui.md) (internals), [docs/tui-guide.md](docs/tui-guide.md) (keys) |
| `web/`, `internal/playground`, `internal/bridge`, `cmd/domainforge/main_js.go`, `internal/store/browser.go`, `internal/store/httpbackend.go`, `internal/schemaapi`, `internal/filesapi`, `internal/apiguard`, `internal/bundle`, `internal/exprlex`, `internal/cliform` | [docs/playground.md](docs/playground.md), [docs/playground-guide.md](docs/playground-guide.md) |
| `internal/model`, `internal/expr`, `internal/decimal`, `internal/core/edit.go`, `load.go`, `internal/core/templates`, `examples/checkout`, `internal/projects`, any op that writes | [docs/model-internals.md](docs/model-internals.md), [docs/project-format.md](docs/project-format.md) (the spec), with [docs/project-behaviour.md](docs/project-behaviour.md) (machines, rules, decimals, flows) and [docs/project-federation.md](docs/project-federation.md) (imports) |
| `internal/gen`, `internal/core/gen_*.go` | [docs/generation.md](docs/generation.md); the `tla` target (`internal/gen/tla*.go`): [docs/tla.md](docs/tla.md) |
| `internal/tlacheck`, `tools/tlacheck`, `tools/tlarun`, `internal/core/gen_check.go`, `scripts/tla-check.sh`, `scripts/tla-expect.txt` | [docs/tla-checking.md](docs/tla-checking.md), and [docs/tla.md](docs/tla.md#rules-for-changing-the-target) |
| `scripts/` (the gates, smoke runs, the checkout build) | `scripts/gate.sh`'s header, and [Working in this repo](#working-in-this-repo-agents) below |
| `internal/contract`, problem codes, MCP, config, the worker protocol, the schema API | [docs/contract.md](docs/contract.md) |
| `docs/specs/` (TLA+), and any change to the OPFS project protocol (`web/worker.js`, `web/worker-lock.js`, `web/opfs.js`, `web/session.js`'s load), the TUI's session switch (`switchTo`, epochs, held input, the executor) or the disk projects' `/api/files` protocol (`internal/filesapi`, `store.HTTPBackend`) | [docs/specs/README.md](docs/specs/README.md): change the protocol's spec with it |

## Build commands

Automation is Taskfile.yml, not a Makefile:
```sh
task build        # dist/domainforge, CGO_ENABLED=0
task gen          # regenerate CLI commands, MCP tools, the catalog and cliform from core.Operations
task test         # go test -race ./...
task test:update  # rewrite the golden files (cli, tui, gen: internal/goldentest's -update)
task wasm:smoke   # build GOOS=js and run `version --json` with no filesystem
task tui:smoke    # the TUI journey in a pseudo-terminal (the TUI's exit test; CI job tui-smoke)
task web:build    # the playground's wasm bundle and wasm_exec.js into dist/web (never committed)
task web:serve    # build, then domainforge serve on http://127.0.0.1:8765
task web:smoke    # the playground in headless Chrome (CI job web-smoke; task web:chrome fetches the pinned browser)
task check        # blobs, fmt, tidy, gen:check (opgen's staleness test), vet (native + js), lint, build, wasm, test
task check:static # task check less its test (the gates' check; their test and test-tui run task test's go test, split)
task docs:diagrams # the docs target's Mermaid diagrams through the pinned Pele (node 22+; gate pele)
task eval:ts      # the eval target's TypeScript runtime against the Go one (T2 corpus, scripts/eval-ts.mjs), each emitted
                  # eval.test.ts under node --test, the pinned tsc on every emitted module (node 22.6+; gate and CI job eval-ts)
task lint:openapi # Redocly on examples/checkout/gen/openapi.yaml (network; CI job)
task tla:check    # TLC (pinned tla2tools.jar) on the tla target's output (checkout, hostile, spec/) and docs/specs/*.tla, against scripts/tla-expect.txt, verdicts and distinct-state counts (java; CI job tla; TLA_CHECKER=tlc|go|both picks the checker)
task tla:check:both # the same through TLC and the Go checker (tools/tlacheck, issue #50): any disagreement fails (CI job tla: G and H)
task tla:check:go # the Go checker alone (every core), against the expect file; no java (TLA_SCOPE=G|H|H-opfs|H-rest for one scope)
                  # tla:check*: one-worker runs go TLA_JOBS at a time (TLA_XMX heap each), H's all-core runs after;
                  # TLA_SCOPE=auto is G, plus H when the change touches what docs/specs model
task test:property # the full property tests; PROPERTY_PARALLEL=8 locally (CI keeps -parallel 2 and GOMEMLIMIT 3GiB)
task test:eval:full # the eval target's random differential tests in full (DF_PROPERTY=full; in no gate)
task web:smoke:gate # web:smoke once with the flake rule (scripts/web-smoke.sh; flakes in the main checkout's dist/gates/flakes.log)
task gate:fast    # scripts/gate.sh fast: check (task check:static), test and test-tui (task test less and of internal/tui), the Go checker on G, go test of touched packages those did not cover (a cached pass counts), the scripts' own tests (the builder's gate)
task gate:full    # scripts/gate.sh full: every gate on the final tree (the lead's; run it gate by gate with --only)
task tla:update   # tla:check, then rewrite scripts/tla-expect.txt to what it found, comments kept (new/gone/flipped checks need TLA_REASONS)
task hooks        # use .githooks (pre-commit runs the blob check)
```

`task check` starts with `blobs`, which also checks unstaged and untracked files and warns at 80 % of the
512 KiB cap.

## Architecture

```
cmd/domainforge/      main.go (native, !js) and main_js.go (browser: exposes internal/bridge to the worker): wiring only
web/                  the playground page (package web embeds it): app.js (shell, registry, keys, bar), projects.js, transfer.js,
                      bridge.js, worker.js with worker-lock.js (its projects channel, Web Locks, open, consistent reads, claim), opfs.js, disk.js (the worker's files API calls: disk projects), session.js (shared state, lazyRead), workspace.js (shared frame, write
                      gate), layout.js (simple/drill, the Simplified views' host contract), limits.js (Go's caps), shell.js (the
                      Simplified layout: breakpoints, toggle, bottom bar/rail, command sheet), boot.js (layout, theme and the files token before first paint),
                      cmdassist.js (the command sheet's completion and dry-run preview); domain.js with domain-fields.js,
                      domain-lifecycle.js, domain-forms.js, domain-simple.js (Simplified Domain), problems.js (!, every workspace);
                      projects-ws.js with projects-simple.js (Simplified Projects' cards) and imports.js (the read-only imports view, marks); schema.js with schema-map.js
                      (its writes) and schema-batch.js, generate.js with generate-view.js (its drawing); sources.js (every element's sources); dom.js (windowed), forms.js, palette.js, undo.js, lifecycle.js, picker.js, expr.js;
                      flows.js (the Flows workspace) with flows-edit.js (its verbs), flows-view.js (Diagram, Table, Swimlane), flows-sim.js (Simulate),
                      flows-run.js (Run flow); rules.js (the Rules workspace) with rules-view.js, rules-edit.js (its verbs) and rules-trace.js (x: a case's trace);
                      Simplified Schema, Generate, Flows, Rules and Log: schema-simple.js, generate-simple.js, flows-simple.js,
                      rules-simple.js, log-simple.js
internal/
  contract/           envelope, problems, exit codes: the wire contract (docs/contract.md)
  core/               the service layer and the operation table; plain Go, builds for js
  config/             Viper resolution: flag > env > domainforge.yaml > user config > default
  cli/                Cobra front end; zz_ops_gen.go is generated; tui.go opens the TUI (!js)
  cliform/            an op's input as its command line (Split, its inverse, is the command bar's tokenizer); generated
  playground/         domainforge serve (!js): page, wasm bundle, schema API on loopback; browser_test.go (tag browser)
  schemaapi/          /api/schema/*: Handler (serves a SchemaDB) and Client (the browser's SchemaDB); plain Go
  filesapi/           /api/files/* (serve --project, REQ-053): the wire (plain Go); Handler, the walk that follows no link,
                      OpenProjects (roots, ids, the case probe) and the token (!js); A1 read-only
  bridge/             the worker's domainforge object: requests and their caps, options, guard/stamp, read-only
                      refusal, zip calls, one reply shape; plain Go, tested natively over store.MemBackend; the
                      js.Value glue in js_js.go (not in jsbridge: store imports jsbridge)
  jsbridge/           Await: block a goroutine on a JS promise (js only)
  mcp/                MCP server (!js); zz_tools_gen.go is generated
  tui/                Bubble Tea v2 TUI (!js): Projects, Domain, Schema, Flows, Rules and Generate workspaces, palette,
                      problems, undo, mouse, themes; calls core ops in process
  buildinfo/          version, commit and date from ldflags
  schemaorg/          parse a schema.org JSON-LD release into terms; plain Go
  schemadb/           build, open and search the SQLite database (!js), MatchProperties, manifest format, Unavailable
  embed/              Embedder seam, prompt formats, Fake for tests
  embed/openai/       OpenAI-compatible /embeddings client (llama-server, Ollama, Workers AI); plain Go
  assets/             native core.Assets: download, verify, install db/model; lazy SchemaDB (!js)
  model/              project model: types, ULIDs, meta URIs, load/save (save.go, render.go, plan.go, apply.go, narrow.go),
                      resolve, validate, the apply/export document (document*.go), machines, rules, flows (behaviour*.go),
                      the expression seam (expr.go), payloads; plain Go
  model/modeltest/    the tests' writable file systems (MemFS with Links, LinkFS, DirFS, RootFS), CopyTree, HostileNames;
                      never imports model
  expr/               CEL (cel.dev/cel-go) behind model.Expressions: type checks, evaluation with cost limits, the exact
                      decimal type (decimal*.go: the functions, the value, literal typing, the private-operator
                      rewrite); plain Go
  decimal/            exact decimals: a decimal field's values in CEL, payloads and TLA+ (rounding modes); plain Go
  exprlex/            the expression editor's lexer, shared by the TUI and the playground (bridge's exprLex); plain Go
  goldentest/         the tests' golden files: the -update flag, File (compare or rewrite) and MaskLines
  diff/               line-based unified diffs (Myers) plus the structured hunks; plain Go
  diagram/            a state machine's text layout (the TUI's Flows Diagram and the playground's, via the bridge's diagram); plain Go
  textsafe/           OneLine/Clean: model text made safe for a cell (the TUI's oneLine, the diagram); plain Go
  bundle/             the playground's zip export and import (caps, path checks, deterministic zips), Fingerprint
  gen/                OpenAPI 3.1, JSON Schema 2020-12, TLA+, Markdown docs and the eval evaluator (tla, docs and eval off unless enabled) generators, their trace, gen/.manifest; plain Go
  gen/evalrt/         the eval target's Go runtime (standard library only), written into the generated package with its clause replaced
  gen/evalrt/ts/      the eval target's TypeScript runtime, a port of evalrt file for file (erasable syntax, no dependencies),
                      written to gen/eval/ts/runtime; eval_ts.go writes index.ts, bundle.ts and eval.test.ts beside it
  tlacheck/           the Go model checker for the TLA+ the tla target emits and docs/specs (issue #50): lexer, parser, .cfg,
                      values, actions, a parallel level-synchronous BFS over a compact exact store, <>P under WF by SCC, caps;
                      refuses what is outside its subset by name; plain Go, builds for js, no filesystem; behind gen check
  store/              native core.Files: os.Root, WriteFile makes parent dirs, Rename replaces (!js); Imports, the
                      import opener (import_roots, no links); Browser:
                      the playground's core.Files over a Backend (OPFS in opfs_js.go, MemBackend in tests, HTTPBackend
                      for a /disk/<id> project over filesapi); plain Go
  projects/           native core.Projects: the list of projects, projects.json in the data directory (!js)
tools/opgen/          generator: core.Operations to Cobra commands, MCP tools, the agent describe catalog and cliform
tools/tlacheck/       internal/tlacheck as a command (tla:check's TLA_CHECKER=go|both): one line of JSON per run
tools/tlarun/         task tla:check's runner (scripts/tla-check.sh builds and execs it): generation, the pool, TLC and the
                      Go checker as execs with an argv, the expect-file comparison; its env (TLA_*) is the interface
tools/dbbuild/        builds dist/db/v1/{schemaorg-<v>-<sha12>.db.zst, manifest.json}
deploy/data/          Worker serving the R2 bucket at domainforge.sandwichlabs.dev/data/
spec/                 DomainForge modelled as a DomainForge project (dogfood); must stay valid; its TLA+ (tla off, as in the example) is generated and checked from a copy by tla:check
docs/specs/           hand-written TLA+ of DomainForge's own protocols (OPFS projects, the TUI's and the page's session switch, disk projects' /api/files design)
scripts/              gate.sh (the gates, fast and full), tla-check.sh (execs tools/tlarun) with tla-expect.txt (task tla:check), web-smoke.sh (web
                      smoke with the flake rule), wasm-smoke.mjs, checkout.sh (the checkout example built from the edit
                      commands), pele-check.mjs (task docs:diagrams), eval-ts.mjs (task eval:ts's T2 runner), check-blobs.sh, lint-openapi.sh with redocly.yaml,
                      scripts-test.sh (task scripts:test), testdata/
```

**Rules that keep the front ends honest**

- `internal/core` never prints, prompts, or reads flags or environment variables. It takes typed input and
  returns `Result[Out]` or a `*contract.Error`.
- Every operation is a constructor func in core (`func SchemaSearch() Op[In, Out]`) listed in
  `core.Operations()`. Commands, tools and the `agent describe` catalog (`internal/core/zz_catalog_gen.json`)
  are generated from that list, never hand-written. Add an operation, then run `task gen`. `tools/opgen`'s
  test fails if the generated files are stale (`task gen:check` runs it). A noun group's help line is
  `core.GroupSummaries()`, beside the table: opgen emits it and fails on a group without one.
- `Meta.Destructive` marks removals; an input with a `Yes` field must set it (opgen checks). MCP tools carry
  it as `destructiveHint`.
- Input struct tags drive both front ends:
  - `json` is the MCP argument name; no `omitempty` means required.
  - `jsonschema` is the description, reused as the CLI flag usage.
  - `arg` binds a positional argument (strings only). An `arg` field whose json tag has `omitempty` is
    optional (`[dir]` in usage, `cobra.RangeArgs`, `cliform` leaves it out when empty); optional ones come
    last (opgen checks).
  - `flag` and `short` bind a flag.
  - `file` (strings only) binds a flag that takes a path: the generated command reads that file, or stdin for
    `-`, into the field (`readFileFlag` in `internal/cli/file.go`), while MCP takes the content itself.
    `apply -f` is the example. Core never reads the OS filesystem or stdin.

  Every field needs `arg`, `flag` or `file`, so the CLI and MCP surfaces cannot drift apart.
- Input pointers (`*string`, `*bool`, `*[]string`) mean "set only if given": opgen sets them when the flag
  `Changed`, so `--description ''` clears. `[]string` flags repeat without splitting (`StringArrayVar`); tag
  `split:","` for comma lists (`--enum a,b`).
- `deprecated:"NEW"` keeps an old flag (and its MCP argument name) working as an alias of `NEW`, hidden
  from help and the playground's completion (`--strict`, `--check-unchanged`, `--expr`); gates use
  `--check` ([contract.md, Checks](docs/contract.md)).
- Defaults and validation live in core, not in tags, so the CLI and MCP agree. Zero means unset; a field whose
  zero value is meaningful must be a pointer.
- Every model write goes through `edit` (`internal/core/edit.go`): give it a closure, never write another
  load/plan/commit sequence; the few that skip it are [listed
  once](docs/model-internals.md#writes-that-skip-edit). Core messages never name CLI flags (MCP and the TUI
  show them); hints may be CLI commands.
- Events follow one rule in core (`CheckEventName`, [model-internals.md](docs/model-internals.md#events)); the
  TUI and the playground check a create row with it before sending.
- Command-line references resolve in `refs.go` ([forms](docs/model-internals.md#where-the-operations-live)):
  not found is exit 3, ambiguous exit 2 listing candidates.
- **MCP tool policy**: keep the tool list small (22 today; `TestMCP_ToolCount` caps it). The fine-grained edit
  commands have `Tool: ""` (CLI only); agents use `model_apply` to add and change, and `model_rm`,
  `model_rename`, `schema_map`, `schema_unmap`, `schema_suggest`, `rule_test`, `machine_simulate`. A new op is
  CLI only unless an agent cannot do the job with those.
- Platform differences come in through seams in `core.Deps` (details of Assets and Projects:
  [model-internals.md](docs/model-internals.md#core-seams-in-detail)):
  - `Schema`: the local SQLite database natively, the hosted API in the browser. Opened lazily.
  - `Assets`: installs the database and model natively; nil in the browser. Schema and Assets come from one
    `cli.Options.Seams` factory, built only through `(*app).seams(env)`.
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
- `internal/cli/parity_test.go` runs each case through the CLI (`--json`) and MCP; the JSON must be identical.
- **Wasm** ([playground.md](docs/playground.md#the-wasm-build)): what cannot run in a browser goes behind
  `//go:build !js` (the MCP SDK, the TUI, `os.Root`, `serve`); `task wasm:smoke` uses Go's browser
  `wasm_exec.js` with no fs (`wasm_exec_node.js` would hide such bugs). Never block inside a `js.FuncOf`
  callback (a fatal deadlock): anything that awaits a promise runs in the Run goroutine.

## Conventions

These follow Slaw (`../vibe`) and deli:

- `internal/` not `pkg/`. No package-level mutable state: each `Run` builds its tree with its own `viper.New()`.
- `log/slog` is injected through `core.Deps`. Logs are JSON on stderr, at error level unless `--verbose`.
- Wrap errors with `%w` and a lowercase context phrase, and compare with `errors.Is` and `errors.As`.
- Errors that reach the user are `*contract.Error`, carrying an exit code and problems:
  - Cobra parse errors become usage errors where they arise (`SetFlagErrorFunc`, `usageArgs`).
  - Any other untyped error is a bug and exits 70.
- In MCP mode stdout is the protocol channel; nothing else writes to it.
- Tests use testify (`require` for preconditions, `assert` for checks), table cases, and golden files under
  `testdata/golden` through `internal/goldentest` (one `-update` flag; the CLI's goldens go through
  `goldentest.MaskLines`, so `file.yaml:NN`, `"line": NN` and diff hunk starts read `<n>` and a model file
  gaining a line moves no golden). Isolate config with
  `t.Setenv("XDG_CONFIG_HOME", t.TempDir())`.
- Lint with golangci-lint v2 (`.golangci.yml` is the Slaw base set) pinned to v2.14.0. GitHub Actions are
  pinned to commit SHAs. Releases come from native-matrix builds, with no GoReleaser.
- No binaries or bulk data in git: `scripts/check-blobs.sh` fails on any binary or any file over 512 KiB, in
  `task check`, CI (every commit of a PR) and the pre-commit hook. Databases go to `dist/` or `./data`.
- Secrets (the Cloudflare account ID and token) live in `.env`, which is git-ignored. They are never config
  keys.

## Schema database

- The prompt formats in `internal/embed` (`QueryFormat`, `DocumentFormat`) are part of the database contract
  and are stored in its meta table. Workers AI must use the same ones.
- The model a database needs (ID, SHA-256, URL, dims) lives in the database's meta table, not the manifest.
- Tests never need the real model: `embed.Fake` plus `internal/schemaorg/testdata/mini.jsonld` build a fixture
  database. `internal/schemadb/schemadbtest/testdata/checkout-30.1.jsonld` (embedded;
  `schemadbtest.BuildCheckout` builds it) is a subset of the real 30.1 vocabulary (the terms the checkout
  example touches, comments cut to 160 characters), extracted from a built database, for tests that need real
  domains and labels (suggest, `schema.out_of_domain`). Use `embed.Fake{Dims: 1024}` with it: at 64 dimensions
  word collisions rank noise.
- MCP output schemas cannot be recursive, so tree output is a flat list with `parent` and `depth`.
- Schema checks go through `SchemaDB.Lookup`, one batch per validation, which never pulls a database. Never
  use `Show` or `Search` for a check: on the lazy native DB they may auto-pull.

## The `tla` target

Its rules are in [docs/tla.md, Rules for changing the target](docs/tla.md#rules-for-changing-the-target), and how
its output is checked in [docs/tla-checking.md](docs/tla-checking.md). The ones every change must keep:

- Off unless enabled (`Target.Off`); total and linear on any model (caps before anything is built; modules over
  4 MiB are not written).
- Guards and rules are translated from CEL's checked AST (`expr.Checker`), never from text. What does not map
  exactly over-approximates as an independent unknown, never under-approximates; a "holds" is trustworthy only in
  a module with no unknowns (and, with inexact effects, only if `InBounds` holds), and witnesses there are
  optimistic.
- A new construct is proven in the differential module (`TestTLA_DifferentialGolden`) and added to the Go checker
  (`internal/tlacheck`, which must agree with TLC: `TestTLA_GoCheckerAgreesWithTLC`) with its tests, never
  approximated. Every TLA+ name goes through `tlaNames`.
- Flow semantics are the ones in [project-behaviour.md, What a flow means](docs/project-behaviour.md#what-a-flow-means);
  change them there first.
- `scripts/tla-expect.txt` lists every check's verdict and counts: a change in it is a finding to fix or list
  with its reason.

## The spec

`spec/` models DomainForge itself. Keep it valid (`TestSpec_IsValidAndCanonical` and CI's
`validate --project spec` fail otherwise), change it with the CLI (`--project spec`), and when a slice lands,
update its requirement's status (`domainforge req edit REQ-nnn --status done --project spec`) and add the next
slice's.

## Before handing back a change

Reviews of phases 2–5 and the TUI kept finding the same five kinds of bug, late. Check each one that applies,
with a test, before calling a change done:

- **Timing.** Anything async (TUI ops, reads vs writes, quit, reloads) gets a hold/release test: hold the
  operation, press keys, then deliver the result. A result may only touch the form, dialog or selection it
  started from.
- **Stale state and the wrong target.** An action acts on what was shown: anchor selections by identity (URI
  fragment), not index; a verb on a result waits for the result of the current query; a write refuses a stale
  dry run; a label and its CLI form name the element the action really hits.
- **Hostile and oversized input.** Every input that reaches core from a document, MCP, a payload, a project
  file or a manifest has a size, depth and count cap and fails fast (`*.too_large`, parse errors), never by
  exhausting memory or time. Add a fuzz or bomb case.
- **Filesystem reality.** Symlinks (at the target, a parent and a temp name), case-insensitive disks, a
  project in a subdirectory of the git repo, hand renames and hand-added or copied files, files that changed
  since Load. Never write through a link; never remove what was not loaded. Temporary files go through
  `model.WriteTemp` (a random name, `Files.WriteNew`), never `WriteFile` at a predictable name.
- **Round trips.** Dry run equals the real run; a second run changes nothing; export → apply is a no-op; CLI
  and MCP agree (parity case). A new element kind or op goes through the generic tests, not just its own.

For the TUI, also run the real binary: `task tui:smoke` drives it in a pseudo-terminal through a journey with
fast key bursts at 120×36 and 80×24. For the playground, `task web:smoke`.

Settle the rules a change depends on (what null means, what blocks a write, which element keeps an identity,
defaults) in the spec or the area's doc before building on them, not in review.

## Working in this repo (agents)

- Run long commands in the foreground with a timeout, and no single command over 9 minutes: split it (the
  gates' `--only`, `TLA_SCOPE`, `-run`). Never poll with a loop like `until ! pgrep -f X`: `pgrep -f`
  matches the loop's own command line and it never exits. Never end a turn waiting on a background job.
- Gates come in two tiers (`scripts/gate.sh`). A builder or fix agent runs `task gate:fast` every round
  (`task check` as three gates, check (`task check:static`), then test and test-tui together, each with its
  own clock: in one gate it neared the limit; test-tui runs `internal/tui`'s serial tests in 4 shards at once;
  the Go checker on G, `go test -race` of the touched packages and their importers that
  those did not cover (a `(cached)` pass counts: the test cache is trusted; it does not track what a subprocess
  reads, node or tsc, sh or the built binary, which is why eval-ts, scripts, tui-smoke and web-smoke are gates of their own), and `task scripts:test`). The
  lead runs the full tier once, on the final tree, one gate a call: `scripts/gate.sh full --only GATE`
  for check, test-noprop (test less `TestProperty_`, which property runs in full), test-tui, tla-g,
  tla-h-opfs, tla-h-rest, property, tui-smoke, web-smoke, wasm-smoke, checkout, pele, eval-ts and scripts,
  then `scripts/gate.sh status`. Results are keyed by the tree (HEAD plus uncommitted changes) in
  `dist/gates/<key>/` (the newest 30 kept); paste the status table, and trust it for the same key instead
  of rerunning. Each go test gate's log ends with its 20 slowest tests (`<gate>.times` has all), and the
  tla gates' with every run's time: read those before blaming load.
- web-smoke in the gate runs once and reruns only failed tests (twice at most); a fail-then-pass is a FLAKY
  line in the main checkout's `dist/gates/flakes.log` (one log for every worktree, each line naming its branch), and two flakes of one test in the branch's last 20 runs fail the gate
  ("investigate a race: TEST"): find the race, don't widen a wait.
- Don't use `git stash` (it takes staged work with it), and don't switch branches you were not asked to
  switch.
- Delete only files you created, anywhere, including shared scratch and temp directories.
- Assert counts and structure, not wall-clock time: CI runners and `-race` are slow and noisy.
- Editor diagnostics can be stale; `task check` is the truth.
- When a change moves a file or renames a rule, update the doc that names it (this file or the area's doc in
  the table above).

## Things that are easy to get wrong here

- Editing `zz_*_gen.go` by hand: change `tools/opgen` or the operation table instead.
- Opening project files or the database in `PersistentPreRunE`: `version` must work outside any project and
  without a database.
- No model runtime is linked: embedding goes to an external OpenAI-compatible server (`embed.url`). Linking
  one (Kronk, yzma) pulled in libffi at init and broke the binary on slim and Alpine images; keep
  `CGO_ENABLED=0` and the binary static.
- A server must pass the parity check (`schemadb.ParityMin`: its vectors for three stored terms against the
  stored ones) before its query vectors are used. A failed check is reused for 30 s; an embedder that fails
  mid-session is dropped and checked again. Tests serve `embed.Fake` over `httptest` so the check passes.
- A new `Config` field must be added to `config.Keys` (and to the table in `TestLoad_EveryKeyFromEachSource`),
  or its `DOMAINFORGE_*` variable is silently ignored; `TestKeysCoverEveryField` fails until it is.
- `tools/dbbuild` resolves `embed.*` through `config.Load` too, so one `DOMAINFORGE_EMBED_URL` serves builds
  and queries.
- `embed.url`, `embed.api_key_env`, `db.url`, `db.auto_pull` and `import_roots` are `config.UserOnlyKeys`: a project file that
  sets them is a config error (a clone must not route queries, keys or downloads, nor turn downloading on,
  nor choose what is read as an import).
  Print `openai.Redact(url)`, never the raw URL (it can hold credentials or a Cloudflare account ID).
- API keys come from the variable `embed.api_key_env` names, never from config. A Workers AI `embed.url`
  contains the account ID, so it belongs in the environment, not a committed `domainforge.yaml`.
- `db.url` is empty by default until the distribution pass; internally, point it at a mirror with the
  `<url>/v1/manifest.json` layout. With a URL set and `db.auto_pull` on, an `assets.Manager` built in a test
  reaches the network, so set `DB.URL` explicitly in tests.
- Published database files are named by hash (`schemaorg-<v>-<sha12>.db.zst`) and cached for a year. Never
  overwrite one; `task db:publish` merges the live manifest and uploads it last.
- Treating a nil slice in an envelope as fine: problems and next must be `[]`, and data is `null` only on
  failure.
- The plan's `specforge` names: use `domainforge`, `DOMAINFORGE_*` and `domainforge.yaml`.
