# DomainForge

A Go CLI, MCP server, TUI and browser playground for modelling a domain in DDD terms and generating OpenAPI,
JSON Schema, TLA+ (for model checking), Markdown documentation and an evaluator (TypeScript and Go) from it. The product was called SpecForge in the planning docs (the "SpecForge — Project Plan" and "SpecForge TUI — UX Brief" docs, not in the repo); every name in code is
`domainforge`. People start at [CONTRIBUTING.md](CONTRIBUTING.md); this file is the rules it links to.

## Required reading by area

Read the area's doc before changing it: it holds the rules that area's reviews kept finding broken.
[docs/README.md](docs/README.md) lists every doc with a reading order for a newcomer.

| Working in | Read first |
|---|---|
| `internal/tui`, `internal/cli/tui.go`, `internal/exprlex`, `internal/cliform` | [docs/tui.md](docs/tui.md) (internals), [docs/tui-guide.md](docs/tui-guide.md) (keys) |
| `web/`, `internal/playground`, `internal/bridge`, `cmd/domainforge/main_js.go`, `internal/store/browser.go`, `internal/store/httpbackend.go`, `internal/schemaapi`, `internal/filesapi`, `internal/apiguard`, `internal/bundle`, `internal/exprlex`, `internal/cliform` | [docs/playground.md](docs/playground.md), [docs/playground-guide.md](docs/playground-guide.md) |
| `internal/model`, `internal/expr`, `internal/decimal`, `internal/core/edit.go`, `internal/core/load.go`, `internal/core/templates`, `examples/checkout`, `internal/projects`, any op that writes | [docs/model-internals.md](docs/model-internals.md), [docs/project-format.md](docs/project-format.md) (the spec), with [docs/project-behaviour.md](docs/project-behaviour.md) (machines, rules, decimals, flows) and [docs/project-federation.md](docs/project-federation.md) (imports) |
| `internal/gen`, `internal/core/gen_*.go` | [docs/generation.md](docs/generation.md); the `tla` target (`internal/gen/tla*.go`): [docs/tla.md](docs/tla.md) |
| the `eval` target: `internal/gen/eval*.go`, `internal/gen/evalrt` (Go and `ts/`), `scripts/eval-ts.mjs` | [docs/eval.md](docs/eval.md) ([Rules for changing the target](docs/eval.md#rules-for-changing-the-target) first) |
| `internal/tlacheck`, `tools/tlacheck`, `tools/tlarun`, `internal/core/gen_check.go`, `scripts/tla-check.sh`, `scripts/tla-expect.txt` | [docs/tla-checking.md](docs/tla-checking.md), and [docs/tla.md](docs/tla.md#rules-for-changing-the-target) |
| `docs/tutorials/`, or any change to a command's output, flags or exit codes (the tutorials run them) | [docs/tutorials/README.md](docs/tutorials/README.md): `task tutorials` reruns them and compares each `text` block with the output of the `sh` block before it; `TUTORIALS_DUMP=DIR task tutorials` writes the new output to paste |
| `scripts/` (the gates, smoke runs, the checkout build) | `scripts/gate.sh`'s header, [CONTRIBUTING.md, The gates](CONTRIBUTING.md#the-gates) (each gate), and [Working in this repo](#working-in-this-repo-agents) below |
| `internal/contract`, problem codes, MCP, config, the worker protocol, the schema API | [docs/contract.md](docs/contract.md) |
| `internal/schemadb`, `internal/schemaorg`, `internal/embedding`, `internal/embedding/openai`, `internal/assets`, `internal/ghrelease`, `internal/config`, `tools/dbbuild` | [docs/schema-db.md](docs/schema-db.md) |
| `docs/specs/` (TLA+), and any change to the OPFS project protocol (`web/worker.js`, `web/worker-lock.js`, `web/opfs.js`, `web/session.js`'s load), the TUI's session switch (`switchTo`, epochs, held input, the executor) or the disk projects' `/api/files` protocol (`internal/filesapi`, `store.HTTPBackend`) | [docs/specs/README.md](docs/specs/README.md): change the protocol's spec with it |

## Build commands

Automation is Taskfile.yml, not a Makefile; `task` lists every task (`task --summary X` gives one's detail).
What to install for each: [CONTRIBUTING.md](CONTRIBUTING.md#requirements); `task doctor` checks it.
```sh
# everyday
task build        # dist/domainforge, CGO_ENABLED=0
task gen          # regenerate CLI commands, MCP tools, the catalog and cliform from core.Operations
task test         # go test -race ./...
task test:pkg -- ./internal/model  # some packages' tests (-run X before them for one test)
task test:update  # rewrite the golden files (cli, tui, gen, gen/evalrt: internal/goldentest's -update); a full go test fails on an orphan golden
task check        # blobs (unstaged and untracked files too; warns at 80 % of the 512 KiB cap), fmt, tidy, gen:check (opgen's staleness test), vet (native + js), lint, build, wasm, test
task check:static # task check less its test (the gates' check; their test and test-tui run task test's go test, split)
task gate:fast    # scripts/gate.sh fast: before you push (its gates: CONTRIBUTING.md, The gates)
task gate:full    # scripts/gate.sh full: every gate, before merge, on the final tree (-- --only GATE for some)
task gate:status  # the gate table for the current tree (the tier it ran at)
task doctor       # what is installed against what the tasks and gates need (scripts/doctor.sh)
task hooks        # use .githooks (pre-commit runs the blob check)
# by area: the exit tests and the gates of their own
task example      # examples/checkout rebuilt from the edit commands (scripts/checkout.sh; gate example)
task tutorials    # every sh block in docs/tutorials and the README run in a fresh directory, each output block compared
                  # (scripts/tutorials.sh; gate tutorials); `sh db` blocks only with
                  # DOMAINFORGE_TUTORIAL_DB=path/to/schemaorg-30.1.db (the gate sets it from the main checkout's data/v1)
task tui:smoke    # the TUI journey in a pseudo-terminal (the TUI's exit test; CI job tui-smoke)
task wasm:smoke   # build GOOS=js and run `version --json` with no filesystem
task web:build    # the playground's wasm bundle and wasm_exec.js into dist/web (never committed)
task web:serve    # build, then domainforge serve on http://127.0.0.1:8765
task web:smoke    # the playground in headless Chrome (CI job web-smoke; task fetch:chrome fetches the pinned browser;
                  # on Ubuntu 24.04 Chrome's sandbox needs kernel.apparmor_restrict_unprivileged_userns=0)
task web:smoke:gate # web:smoke once with the flake rule (scripts/web-smoke.sh; flakes in the main checkout's dist/gates/flakes.log)
task docs:diagrams # the docs target's Mermaid diagrams through the pinned Pele (node 22+; gate docs-diagrams)
task eval:ts      # the TS runtime against the Go one (scripts/eval-ts.mjs), eval.test.ts, tsc (node 22.6+; gate and CI job eval-ts)
task test:property # the full property tests; PROPERTY_PARALLEL=8 locally (CI keeps -parallel 2 and GOMEMLIMIT 3GiB)
task test:eval:full # the eval target's random differential tests in full (DF_PROPERTY=full; in no gate)
task lint:openapi # Redocly on examples/checkout/gen/openapi.yaml (network; CI job)
task tla:check    # TLC (pinned tla2tools.jar) on the tla target's output (checkout, hostile, condo, effects, locks, locks3, differential, spec/) and docs/specs/*.tla, against scripts/tla-expect.txt, verdicts and distinct-state counts (java; TLA_CHECKER=tlc|go|both picks the checker; the pinned jar from the shared cache, TLA2TOOLS_JAR, or the tools-v1 release)
task tla:check:both # the same through TLC and the Go checker (tools/tlacheck, issue #50): any disagreement fails (CI jobs tla-g, tla-h)
task tla:check:go # the Go checker alone (every core), against the expect file; no java (TLA_SCOPE, TLA_JOBS: docs/tla-checking.md#jobs-and-scopes)
# maintainers
task tla:update   # tla:check, then rewrite scripts/tla-expect.txt to what it found, comments kept (new/gone/flipped checks need TLA_REASONS)
task db:release   # publish a database to the db-v1 GitHub release (scripts/db-release.sh, gh; MODEL= or FROM=DIR, FIRST=1); db:publish and data:* (R2) are dormant
task tools:mirror # upload the pinned tla2tools.jar to the tools-v1 release (scripts/tools-mirror.sh, gh; FIRST=1 creates it)
```

## Architecture

```
front ends   cli (Cobra; tui and serve are !js)   mcp (!js)   tui (!js)   bridge (the wasm worker's object)
                │ each runs an op of core.Operations() in process; the cli commands and mcp tools are generated
core         Operations, edit (every write), refs, Deps (the seams as interfaces); plain Go, builds for js
                │
model layer  model (load, plan, save, validate) · expr (CEL) · decimal · gen (the targets) · tlacheck · diff · config
                ▲ contract (envelope, problems, exit codes) is beneath every layer
seams        store (Files) · assets with schemadb and embedding (Assets, Schema) · projects (Projects): what implements
             Deps' interfaces; core never imports them, and cmd/domainforge wires them in (main.go, main_js.go)

cmd/domainforge/      main.go (native, !js) and main_js.go (browser: exposes internal/bridge to the worker): wiring only
web/                  the playground page (package web embeds it): the shell, the worker and its storage, the shared
                      layer, a module per workspace with its Simplified view; each file in docs/playground.md, The page's files
internal/
  contract/           envelope, problems, exit codes: the wire contract (docs/contract.md)
  contract/contracttest/ the tests' CodesOf
  core/               the service layer and the operation table; plain Go, builds for js
  config/             Viper resolution: flag > env > domainforge.yaml > user config > default
  cli/                Cobra front end; zz_ops_gen.go is generated; tui.go opens the TUI (!js)
  cliform/            an op's input as its command line (Split, its inverse, is the command bar's tokenizer); generated
  playground/         domainforge serve (!js): page, wasm bundle, schema API on loopback; browser_test.go (tag browser)
  schemaapi/          /api/schema/*: Handler (serves a SchemaDB) and Client (the browser's SchemaDB); plain Go
  filesapi/           /api/files/* (serve --project, REQ-053): the wire (plain Go); Handler, the walk that follows no link,
                      OpenProjects (roots, ids, the case probe), the token, the write lease and the slots, and a disk project's imports (!js)
  apiguard/           the guards serve's JSON APIs share: loopback Host, same origin, requests in flight, a deadline,
                      capped JSON POST bodies; plain Go
  bridge/             the worker's domainforge object: requests, caps, guard/stamp, read-only refusal, zip calls, one reply
                      shape; plain Go, tested over storetest.MemBackend; js.Value glue in js_js.go (not in jspromise: store imports jspromise)
  jspromise/          Await: block a goroutine on a JS promise (js only)
  mcp/                MCP server (!js); zz_tools_gen.go is generated
  tui/                Bubble Tea v2 TUI (!js): Projects, Domain, Schema, Flows, Rules and Generate workspaces, palette,
                      problems, undo, mouse, themes; calls core ops in process
  buildinfo/          version, commit and date from ldflags
  schemaorg/          parse a schema.org JSON-LD release into terms; plain Go
  schemadb/           build, open and search the SQLite database (!js), MatchProperties, manifest format, Unavailable
  schemadb/schemadbtest/ the tests' embedded checkout fixture vocabulary and BuildCheckout
  embedding/          Embedder seam, prompt formats
  embedding/embeddingtest/ the tests' Fake embedder (bag of words, no model)
  embedding/openai/   OpenAI-compatible /embeddings client (llama-server, Ollama, Workers AI); plain Go
  assets/             native core.Assets: download, verify, install db/model; lazy SchemaDB; github.go, the
                      github://OWNER/REPO source (the db-v1 release, the token, the redirect policy) (!js)
  ghrelease/          the GitHub release-asset client internal/assets and tools/tlarun share: the token lookup,
                      the redirect policy, the request, a status (rate limit first) read as a Failure; plain Go
  model/              project model: types, ULIDs, meta URIs, load/save (save.go, render.go, plan.go, apply.go, narrow.go),
                      resolve, validate, the apply/export document (document*.go), machines, rules, flows (behaviour*.go),
                      the expression seam (expr.go), payloads; plain Go
  model/modeltest/    the tests' writable file systems (MemFS with Links, LinkFS, DirFS, RootFS), CopyTree, HostileNames;
                      never imports model
  expr/               CEL (cel.dev/cel-go) behind model.Expressions: type checks, evaluation with cost limits, the exact
                      decimal type (decimal*.go), rule traces (trace*.go, spans from exprlex.Scan); plain Go
  decimal/            exact decimals: a decimal field's values in CEL, payloads and TLA+ (rounding modes); plain Go
  decimal/decimaltest/ the tests' MustParse
  exprlex/            the expression editor's lexer, shared by the TUI and the playground (bridge's exprLex), on CEL's exact
                      scanner (Scan), which expr's traces use for their spans; plain Go
  goldentest/         the tests' golden files: -update, File, MaskLines, Main/Orphans (a full run fails on an unread golden)
  diff/               line-based unified diffs (Myers) plus the structured hunks; plain Go
  diagram/            a state machine's text layout (the TUI's Flows Diagram and the playground's, via the bridge's diagram); plain Go
  textsafe/           OneLine/Clean: model text made safe for a cell (the TUI's oneLine, the diagram); Echo (user text in a message), ShellQuote (the one shell quoter), Plural; plain Go
  textsafe/textsafetest/ the echo sites' fuzz seeds and CheckEcho
  bundle/             the playground's zip export and import (caps, path checks, deterministic zips), Fingerprint
  gen/                OpenAPI 3.1, JSON Schema 2020-12, TLA+, Markdown docs and the eval evaluator (tla, docs and eval off unless enabled) generators, their trace, gen/.manifest; plain Go
  gen/evalrt/         the eval target's Go runtime (standard library only), written into the generated package with its clause replaced
  gen/evalrt/ts/      the eval target's TypeScript runtime, a port of evalrt (docs/eval.md maps each file), into gen/eval/ts/runtime
  tlacheck/           the Go model checker for the TLA+ the tla target emits and docs/specs (issue #50): a parallel BFS,
                      <>P under WF by SCC, caps; refuses what is outside its subset by name; plain Go, builds for js, no filesystem
  store/              native core.Files: os.Root, WriteFile makes parent dirs, Rename replaces (!js); Trust, the project
                      search's owner check (unix); Imports, the
                      import opener (import_roots, no links); Browser:
                      the playground's core.Files over a Backend (OPFS in opfs_js.go, storetest.MemBackend in tests, HTTPBackend
                      for a /disk/<id> project over filesapi); plain Go
  store/storetest/    the tests' MemBackend: OPFS's semantics in memory, or a disk (Fold, links, skipped entries)
  projects/           native core.Projects: the list of projects, projects.json in the data directory (!js)
tools/opgen/          generator: core.Operations to Cobra commands, MCP tools, the agent describe catalog and cliform
tools/tlacheck/       internal/tlacheck as a command (tla:check's TLA_CHECKER=go|both): one line of JSON per run
tools/tlarun/         task tla:check's runner (scripts/tla-check.sh execs it): the pool, TLC and the Go checker, the expect file,
                      the pinned tla2tools.jar (jar.go: the shared cache, the tools-v1 release)
tools/dbbuild/        builds dist/db/v1/{schemaorg-<v>-<sha12>.db.zst, manifest.json}
deploy/data/          Worker serving the R2 bucket at domainforge.sandwichlabs.dev/data/
spec/                 DomainForge modelled as a DomainForge project (dogfood); must stay valid; its TLA+ (tla off, as in the example) is generated and checked from a copy by tla:check
docs/specs/           hand-written TLA+ of DomainForge's own protocols (OPFS projects, the TUI's and the page's session switch, disk projects' /api/files protocol)
scripts/              each task's script (gate.sh, doctor.sh, tla-check.sh with tla-expect.txt, web-smoke.sh, wasm-smoke.mjs,
                      db-release.sh, tools-mirror.sh, checkout.sh, tutorials.sh, pele-check.mjs, eval-ts.mjs, check-blobs.sh,
                      lint-openapi.sh), scripts-test.sh, testdata/
```
One command end to end: `term add` is `runOp(cmd, a, core.TermAdd(), in)` in `internal/cli/zz_ops_gen.go`;
TermAdd's closure goes to `edit`, which loads the project, runs it, `model.Plan`s the files and writes them.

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
- Input struct tags drive both front ends (`json`, `jsonschema`, `arg`, `flag`, `file`, `split`, `payload`,
  `mcp`, `deprecated`; pointers mean "set only if given"): every field needs `arg`, `flag` or `file`, or
  `mcp:"only"` with `Meta.MCPOnlyVia` naming the CLI command that takes it, so the CLI and MCP surfaces cannot
  drift apart. Short flags come from opgen's table by name, and tag text is written for neither front end
  (`{{field}}` names another input). The rules: [model-internals.md, Input struct
  tags](docs/model-internals.md#input-struct-tags).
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
- **MCP tool policy**: keep the tool list small (22 today; `TestMCP_ToolCount` caps it, and `TestMCP_ToolListBytes` its bytes with the server instructions). The fine-grained edit
  commands have `Tool: ""` (CLI only); agents use `model_apply` to add and change, and `model_rm`,
  `model_rename`, `schema_map`, `schema_unmap`, `schema_suggest`, `rule_test`, `machine_simulate`. A new op is
  CLI only unless an agent cannot do the job with those.
- MCP output schemas cannot be recursive, so tree output is a flat list with `parent` and `depth`.
- Platform differences come in through seams in `core.Deps`, grouped there: the platform seams (`Schema`,
  `Assets`, `Files`, `ProjectDir`, `OpenFiles`, `RealPath`, `Projects`, `Imports`, `Config`, `Expressions`, `IDs`,
  `CheckCaps`) and the project search's result and checks (`Search`, `FindProject`, `Home`, `Trusted`,
  `ReadTrusted`, `SameDir`, `CommandLine`; the search's filesystem inputs are one `core.SearchFS`, wired in
  `cmd/domainforge/main.go`): what each is natively, in the browser and in tests is in [model-internals.md, Core
  seams in detail](docs/model-internals.md#core-seams-in-detail).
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
  since Load. Never write through a link, except a model file that is itself one (`model.writeModelFile`:
  project-format.md, Only changed files are written); never remove what was not loaded. Temporary files go through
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
  tla-h-opfs, tla-h-rest, property, tui-smoke, web-smoke, wasm-smoke, example, tutorials, docs-diagrams,
  eval-ts and scripts, then `scripts/gate.sh status`. A `skip (no TOOL)` fails the table: install the tool, or
  report it and set `GATE_ALLOW_SKIP=1` only when told to. Results are keyed by the tree (HEAD plus uncommitted changes) in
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
- Loading the project or opening the database in `PersistentPreRunE`: `version` must work outside any project
  and without a database. The project search's one checked read per directory is the only exception
  ([model-internals.md, The project search](docs/model-internals.md#the-project-search)), and it skips `version`
  (`Meta.NoDiscover`).
- Treating a nil slice in an envelope as fine: problems and next must be `[]`, and data is `null` only on
  failure.
- The plan's `specforge` names: use `domainforge`, `DOMAINFORGE_*` and `domainforge.yaml`.

The schema database, embeddings, assets and configuration have their own list: [docs/schema-db.md](docs/schema-db.md).
