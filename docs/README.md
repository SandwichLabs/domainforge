# DomainForge's docs

Every doc, what it is for, and an order to read them in. The docs are the
spec: what a doc says is what the code does, and a change to one changes
the other. [CLAUDE.md](../CLAUDE.md#required-reading-by-area) maps each
area of the code to the docs to read before changing it.

## Reading order

For a user, the [README](../README.md) and then [the
tutorials](tutorials/README.md); every command in them is run by `task
tutorials`. For a new contributor, about 14,000 words in all before going
by area:

1. [README.md](../README.md) (1,900 words): what DomainForge is, what it
   is for and how it works.
2. [Your first model](tutorials/01-first-model.md) (3,600 words) and
   [Behaviour](tutorials/02-behaviour.md) (4,300 words): the model and
   its behaviour, used from the CLI.
3. [CONTRIBUTING.md](../CONTRIBUTING.md) (1400 words): the tools to
   install, the loop for one change, the gates and the glossary
   ([spec/glossary.yaml](../spec/glossary.yaml): slice, gate, seam,
   golden file and the product's own terms).
4. [CLAUDE.md](../CLAUDE.md) (3,600 words): the architecture and the
   rules that keep the front ends honest.

## By area

[CLAUDE.md](../CLAUDE.md#required-reading-by-area) maps each package to
the docs to read before changing it. The guide comes before the
internals:

- The model: [project-format.md](project-format.md) (19,000 words), the
  spec of the project's files and commands;
  [project-behaviour.md](project-behaviour.md) (16,700 words);
  [model-internals.md](model-internals.md) (6,500 words), the edit
  pipeline and the core's seams; imports in
  [project-federation.md](project-federation.md) (4,300 words).
- The contract: [contract.md](contract.md) (18,300 words); read Output,
  Problems, Exit codes, Checks and MCP first.
- Generation: [generation.md](generation.md) (10,700 words), then a
  target's own page: [tla.md](tla.md) (11,800 words) and
  [tla-checking.md](tla-checking.md) (6,200 words) for TLA+, or
  [eval.md](eval.md) (23,900 words) for the evaluator.
- The TUI: [tui-guide.md](tui-guide.md) (4,000 words), then
  [tui.md](tui.md) (10,400 words).
- The playground: [playground-guide.md](playground-guide.md) (4,900
  words), then [playground.md](playground.md) (38,700 words).
- The protocols in TLA+: [specs/README.md](specs/README.md) (3,200
  words).
- The schema database, embeddings and configuration:
  [schema-db.md](schema-db.md) (2,500 words).

## Every doc

| Doc | What it holds |
|---|---|
| [tutorials/](tutorials/README.md) | Step-by-step guides for a new user: a first model, behaviour, generating and using the output, an existing codebase, grounding a model in schema.org with an agent; `task tutorials` runs every command (`sh db` blocks with DOMAINFORGE_TUTORIAL_DB) |
| [project-format.md](project-format.md) | The project's files, identity and references, `apply` and `export`, the commands, validation |
| [project-behaviour.md](project-behaviour.md) | Machines, rules (CEL, traces), exact decimals, flows and what a flow means, analysis and simulation, checking an instance |
| [project-federation.md](project-federation.md) | Imports: the entry, who allows the read, qualified names, read-only, caps |
| [model-internals.md](model-internals.md) | How `internal/model` and `internal/core` load, plan and write; the core's seams |
| [contract.md](contract.md) | The CLI and MCP contract: the envelope, problem codes, exit codes, checks, MCP, the worker protocol, the schema and files APIs |
| [generation.md](generation.md) | The `gen` commands and settings, the OpenAPI and JSON Schema mappings, sources, the docs target, imports, the trace |
| [tla.md](tla.md) | The `tla` target: what its modules contain, and the rules for changing it |
| [tla-checking.md](tla-checking.md) | How the TLA+ is checked: `gen check`, TLC, `task tla:check`, the Go checker, the expect file |
| [eval.md](eval.md) | The `eval` target: the evaluator it writes, its APIs and tests, Standard Schema, and the contract both runtimes implement |
| [tui-guide.md](tui-guide.md) | The TUI as a user sees it: workspaces and keys |
| [tui.md](tui.md) | The TUI's internals and the rules that keep it correct |
| [playground-guide.md](playground-guide.md) | The browser playground as a user sees it |
| [playground.md](playground.md) | The playground's internals: the wasm build, the worker, OPFS, disk projects, each workspace, the exit test |
| [schema-db.md](schema-db.md) | Installing the schema.org database, the embedding server, configuration (keys, sources, user-only keys); then what the database and server must agree on, and what is easy to get wrong |
| [specs/README.md](specs/README.md) | The hand-written TLA+ of DomainForge's own protocols, how they run and what they found |
| [archive/](archive/tla-native-feasibility.md) | History kept for the record, not required reading: the Go checker's feasibility study ([tla-native-feasibility.md](archive/tla-native-feasibility.md)) and how it was built ([tla-checker-build.md](archive/tla-checker-build.md)), what changed in the tla fixtures ([tla-fixtures.md](archive/tla-fixtures.md)), the tla target's pilot ([tla-pilot.md](archive/tla-pilot.md)), the migration to exact decimals ([decimal-migration.md](archive/decimal-migration.md)) |

## Checking the docs

`go test ./docs/` (part of `task test`) checks every link, prose citation
(`x.md` then a section's name) and table of contents in the docs and the
code, and keeps the word counts above within 15 % of the docs' own; run it
with `-count=1` after adding a doc. `docs/docs_test.go`'s package comment
says what it reads. `docs/lint_test.go` adds two lints: no paragraph or
list item over 200 words (tables and code exempt; the docs that still
have some are budgeted in `overlongBudget`, which only goes down), and a
backticked member of `core.Deps`, `FindIn`, `SearchFS`, `ProjectSearch`
or `cli.Options` must exist in the Go source.
