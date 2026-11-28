# Contributing to DomainForge

This guide covers setting up a clone, making one change, and what a pull
request needs. The rules for the code itself live in
[CLAUDE.md](CLAUDE.md). Agents read that file first, and people should
read it too: its architecture, its rules for the front ends and its
checks apply to every change. This guide links to those rules and does
not repeat them.

## Requirements

This is the one list of what to install. Other docs link here instead of
repeating it.

| Tool | Version | What needs it | |
|---|---|---|---|
| [Go](https://go.dev/dl/) | 1.27.4 or later (`go.mod`) | Everything: building, `task test`, the gates | required |
| [Task](https://taskfile.dev) | v3 | Every `task` command | required |
| git | any recent | The docs check, the gates' tree keys, `task check`'s blob check | required |
| [golangci-lint](https://golangci-lint.run) | v2.14.0, the version CI pins | `task lint`, and so `task check` and the `check` gate | for the gates |
| jq | any | `scripts/gate.sh`, `task example`, `task scripts:test` | for the gates |
| bash | 4 or later (macOS ships 3.2) | `scripts/gate.sh` and the scripts' tests | for the gates |
| [node](https://nodejs.org) | 22.19.0 (`.node-version`); 22.18+ runs `.ts` files as is, 22.6 to 22.17 need `--experimental-strip-types` | Using the evaluator from TypeScript (tutorials 3 and 4), `task eval:ts`, `task wasm:smoke`, `task docs:diagrams` (22+), `task tutorials`' evaluator sections; the full tier's eval-ts, wasm-smoke, pele and checkout gates | optional |
| Java | 11 or later | TLC in `task tla:check` and the full tier's tla-g and tla-h gates (`task tla:check:go` needs none) | optional |
| Chrome (headless shell) | the pinned build; `task web:chrome` fetches it on linux64, elsewhere set `DOMAINFORGE_CHROME` | `task web:smoke` and the full tier's web-smoke gate | optional |
| [gh](https://cli.github.com) | signed in | `db pull` from `github://`, `task db:release` | optional |

Linux and macOS are supported; there is no Windows build. Without an
optional tool everything else still works: the gate that needs it fails
or is skipped with the reason in its note.

## Set up a clone

```sh norun
git clone https://github.com/SandwichLabs/domainforge.git
cd domainforge
task build                    # dist/domainforge
export PATH="$PWD/dist:$PATH"
task hooks                    # the pre-commit hook: the blob check
task --list                   # every task with what it does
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
4. **Run `task gate:fast`.** It runs `task check` as three gates (static
   checks, then the tests and the TUI's tests), the Go model checker on the
   generated modules, the tests of the packages you touched, and the gate
   scripts' own tests. It needs the tools marked "for the gates" above.
   `scripts/gate.sh status fast` prints the table again; results are kept
   per tree (HEAD plus uncommitted changes) in `dist/gates/`, so commit
   before you run it if you want the table to name the commit.
5. **Check the five kinds of bug** that reviews kept finding, with a
   test for each that applies: [CLAUDE.md, Before handing back a
   change](CLAUDE.md#before-handing-back-a-change). For the TUI, also run
   `task tui:smoke`; for the playground, `task web:smoke`.
6. **Open a pull request** against `main`. Say what changed and why, which
   docs changed with it, and paste the `scripts/gate.sh status fast`
   table.

### The full tier

`task gate:full` runs every gate: the fast tier's, plus TLC on the
generated modules and on the protocol specs, the full property tests, the
TUI and playground exit tests, the wasm smoke run, the checkout example
and the tutorials, the docs' diagrams and the TypeScript evaluator. It
needs every optional tool above and takes long, so it is run once, on the
final tree, by whoever merges, one gate at a time
(`scripts/gate.sh full --only GATE`, then `scripts/gate.sh status`). The
header of `scripts/gate.sh` lists each gate and what it runs.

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
