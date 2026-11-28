# Contributing to DomainForge

This guide covers setting up a clone, making one change, and what a pull
request needs. The rules for the code itself live in
[CLAUDE.md](CLAUDE.md). Agents read that file first, and people should
read it too: its architecture, its rules for the front ends and its
checks apply to every change. This guide links to those rules and does
not repeat them.

## Requirements

This is the one list of what to install. Other docs link here instead of
repeating it. `task doctor` checks each against what is installed, with
versions, and exits 1 when a required tool or one the gates need is
missing.

| Tool | Version | What needs it | |
|---|---|---|---|
| [Go](https://go.dev/dl/) | 1.27.4 or later (`go.mod`) | Everything: building, `task test`, the gates | required |
| [Task](https://taskfile.dev) | v3 | Every `task` command | required |
| git | any recent | The docs check, the gates' tree keys, `task check`'s blob check | required |
| [golangci-lint](https://golangci-lint.run) | v2.14.0, the version CI pins | `task lint`, and so `task check` and the `check` gate | for the gates |
| jq | any | `scripts/gate.sh`, `task example`, `task scripts:test` | for the gates |
| bash | 4.4 or later (macOS ships 3.2) | `scripts/gate.sh` and the scripts' tests | for the gates |
| GNU coreutils and findutils | any (on macOS: `brew install coreutils findutils`, their `gnubin` directories first on `PATH`) | `scripts/gate.sh` (`timeout`, `find -printf`, `sort -V`), the `fetch:*` tasks (`sha256sum`) | for the gates |
| [node](https://nodejs.org) | 22.19.0 (`.node-version`); 22.18+ runs `.ts` files as is, 22.6 to 22.17 need `--experimental-strip-types` | Using the evaluator from TypeScript (tutorials 3 and 4); `task tutorials` (22.18+: its blocks run `.ts` files with no flag), `task eval:ts` (22.6+), `task wasm:smoke` and `task docs:diagrams` (22+), and the full tier's gates of the same names | optional |
| Java | 11 or later | TLC in `task tla:check` and the full tier's tla-g and tla-h gates (`task tla:check:go` needs none); the pinned `tla2tools.jar` comes from this repository's `tools-v1` release on first use, with `gh` or `GH_TOKEN` | optional |
| Chrome (headless shell) | the pinned build; `task fetch:chrome` fetches it on linux64, elsewhere set `DOMAINFORGE_CHROME`. On Ubuntu 24.04 its sandbox needs `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` | `task web:smoke` and the full tier's web-smoke gate | optional |
| [gh](https://cli.github.com) | signed in | `db pull` from `github://`, `task db:release`, the `tla2tools.jar` download | optional |

Linux and macOS are supported; there is no Windows build. Without an
optional tool everything else still works: the gate that needs it reads
`skip (no TOOL)` with the reason in its note, and fails the full tier's
table unless `GATE_ALLOW_SKIP=1` says the skip is meant.

## Set up a clone

```sh norun
git clone https://github.com/SandwichLabs/domainforge.git
cd domainforge
task build                    # dist/domainforge
export PATH="$PWD/dist:$PATH"
task hooks                    # the pre-commit hook: the blob check
task doctor                   # what is installed against what is needed
task                          # every task with what it does
```

The schema.org database is not needed to build or test; only schema
search and mapping use it ([docs/schema-db.md](docs/schema-db.md)).

## The loop for one change

1. **Branch** from `main`. One branch holds one reviewable change (a
   *slice*).
2. **Read the area's doc first.** [CLAUDE.md, Required reading by
   area](CLAUDE.md#required-reading-by-area) maps each package to the doc
   whose rules it must keep. If the change depends on a rule the doc does
   not settle yet (what null means, what blocks a write), settle it in the
   doc first.
3. **Change the code and the doc together.** The docs are the spec: a
   change to behaviour that leaves its doc behind is not done.
   - Added or changed an operation, or its input struct? Run `task gen`.
   - Changed output a golden file pins? Run `task test:update` and read
     the diff as part of the change.
   - Landed a requirement? Update it in `spec/` with the CLI
     ([CLAUDE.md, The spec](CLAUDE.md#the-spec)).
4. **Run `task gate:fast`** before you push. It runs `task check` as
   three gates (static checks, then the tests and the TUI's tests), the Go
   model checker on the generated modules, the tests of the packages you
   touched, and the gate scripts' own tests. It needs the tools marked
   "for the gates" above. While you work, `task test:pkg --
   ./internal/model` runs one package's tests (`-run X` before it for one
   test). `task gate:status` prints the table again; results are kept per
   tree (HEAD plus uncommitted changes) in `dist/gates/`, so commit before
   you run it if you want the table to name the commit.
5. **Check the five kinds of bug** that reviews kept finding, with a
   test for each that applies: [CLAUDE.md, Before handing back a
   change](CLAUDE.md#before-handing-back-a-change). For the TUI, also run
   `task tui:smoke`; for the playground, `task web:smoke`.
6. **Open a pull request** against `main`. Say what changed and why, which
   docs changed with it, and paste the `task gate:status` table. CI is
   down (#108), so that table is the merge bar.

### The gates

`task gate:full` runs every gate: the fast tier's, plus TLC on the
generated modules and on the protocol specs, the full property tests, the
TUI and playground exit tests, the wasm smoke run, the checkout example,
the tutorials, the docs' diagrams and the TypeScript evaluator. It needs
node, Java and Chrome and takes long, so it is run once, on the final
tree, by whoever merges; `task gate:full -- --only GATE[,GATE]` runs some
of them, adding to the tree's table.

A gate is named for the task it runs (`:` read as `-`), and CI's jobs
carry the same names. Each runs under a time limit (hang protection, well
above a normal run). A gate without its tool reads `skip (no TOOL)` and
fails the table unless `GATE_ALLOW_SKIP=1`; one with nothing to do reads
`skip` and passes.

| Gate | Tier | Runs | Needs |
|---|---|---|---|
| check | both | `task check:static`: blobs, fmt, tidy, gen:check, vet, lint, build, wasm | golangci-lint |
| test | fast | `task test`'s `go test -race`, every package but `internal/tui` | |
| test-noprop | full | the same less `TestProperty_` (the property gate runs them in full) | |
| test-tui | both | `internal/tui`'s tests (serial, about 7 minutes in one process) in `TUI_SHARDS` (default 4) processes at once, dealt by their last times | |
| tla-g-go | fast | the Go checker on the generated modules (`TLA_CHECKER=go TLA_SCOPE=G task tla:check`) | |
| test-touched | fast | `go test -race` of the packages the change against `GATE_BASE` (default `origin/main`) touches and their importers, less those test and test-tui covered (a cached pass counts) | |
| tla-g | full | TLC and the Go checker on the generated modules (`task tla:check:both`, `TLA_SCOPE=G`) | Java |
| tla-h-opfs, tla-h-rest | full | the same on `docs/specs` (OpfsProjects, then the rest), when the change touches what they model; `skip` otherwise | Java |
| property | full | `task test:property` (`PROPERTY_PARALLEL`, default 8 here) | |
| tui-smoke | full | `task tui:smoke` | |
| web-smoke | full | `task web:smoke:gate`: one run with the flake rule | Chrome |
| wasm-smoke | full | `task wasm:smoke` | node 22+ |
| example | full | `task example`: `examples/checkout` rebuilt from the edit commands | jq |
| tutorials | full | `task tutorials`: every tutorial's and README's commands, their output compared (the `sh db` blocks with the main checkout's `data/v1/schemaorg-30.1.db` when it exists) | node 22.18+ (it runs `.ts` files with no flag) |
| docs-diagrams | full | `task docs:diagrams` | node 22+ |
| eval-ts | full | `task eval:ts` | node 22.6+ |
| scripts | both | `task scripts:test`: the gate scripts' own tests | jq |

## Words you will meet

DomainForge's own glossary is [spec/glossary.yaml](spec/glossary.yaml):
`spec/` models DomainForge as a DomainForge project, so its terms are
checked like any project's. Read it with `domainforge term list --project
spec`. It defines the product's terms (project, meta URI, dry run,
envelope, target, guard) and the ones this process uses: slice, phase,
gate, gate tier, golden file, seam, stamp, and the agent roles lead and
builder.

## Licence

DomainForge is under the [Apache License 2.0](LICENSE). By opening a pull
request you agree that your contribution is licensed under it (its
section 5). The schema.org vocabulary in the database is CC BY-SA 3.0
([README.md, Licences](README.md#licences)).
