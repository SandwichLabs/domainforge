# DomainForge's docs

Every doc, what it is for, and an order to read them in. The docs are the
spec: what a doc says is what the code does, and a change to one changes
the other. [CLAUDE.md](../CLAUDE.md#required-reading-by-area) maps each
area of the code to the docs to read before changing it.

## Using DomainForge

Start with the [README](../README.md), then the [tutorials](tutorials/README.md):
your first model, behaviour, generating and using the output, adding
DomainForge to an existing codebase, and grounding a model in schema.org
by hand and with an agent. Every command in them is run by
`task tutorials`.

## Reading order

For a new contributor, about 50,000 words before going by area:

1. [README.md](../README.md) (1,700 words): what DomainForge is, what it
   is for and how it works, then [the tutorials](tutorials/README.md)
   (about 17,000 words with their output) to use it.
2. [project-format.md](project-format.md) (15,400): the project's files.
   Skim [Commands](project-format.md#commands) and
   [validate](project-format.md#validate).
3. [project-behaviour.md](project-behaviour.md) up to [Analysis and
   simulation](project-behaviour.md#analysis-and-simulation) (about
   10,500 of 14,500): machines, rules, exact decimals and flows.
4. [CLAUDE.md](../CLAUDE.md) (3,300): the architecture and the
   rules that keep the front ends honest.
5. [model-internals.md](model-internals.md) (4,500): the edit pipeline
   and the core's seams.
6. [contract.md](contract.md) (15,200): read
   [Output](contract.md#output), [Problems](contract.md#problems),
   [Exit codes](contract.md#exit-codes), [Checks](contract.md#checks) and
   [MCP](contract.md#mcp); the rest when you need it.

Then by area, the guide before the internals:

- Generation: [generation.md](generation.md) (10,100), then a target's
  own page: [tla.md](tla.md) (11,700) and
  [tla-checking.md](tla-checking.md) (5,900) for TLA+, or
  [eval.md](eval.md) (23,100) for the evaluator.
- The TUI: [tui-guide.md](tui-guide.md) (4,000), then [tui.md](tui.md)
  (10,000).
- The playground: [playground-guide.md](playground-guide.md) (4,800),
  then [playground.md](playground.md) (37,500).
- Imports: [project-federation.md](project-federation.md) (4,300).
- The protocols in TLA+: [specs/README.md](specs/README.md) (3,200).
- The schema database, embeddings and configuration:
  [schema-db.md](schema-db.md) (1,300).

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
| [archive/](archive/tla-native-feasibility.md) | History kept for the record, not required reading: the Go checker's feasibility study ([tla-native-feasibility.md](archive/tla-native-feasibility.md)) and how it was built ([tla-checker-build.md](archive/tla-checker-build.md)), what changed in the tla fixtures ([tla-fixtures.md](archive/tla-fixtures.md)), the migration to exact decimals ([decimal-migration.md](archive/decimal-migration.md)) |

## Checking the docs

`go test ./docs/` (`docs/docs_test.go`, part of `task test`) checks the
docs' cross-references: every link to a doc's anchor and every prose
citation (`x.md, Section`), in the docs and in the code, names a heading
that exists, and a doc with a table of contents lists every `##` and
`###` heading. It reads the files git tracks (`git ls-files`) and, of
the untracked files git does not ignore (`git ls-files --others
--exclude-standard`), the docs it checks (`README.md`, `CLAUDE.md`,
`docs/**/*.md`), so a new doc is checked, and can be linked to, before it
is added. This reverses the old rule that a stray file in a working tree
fails nothing: a stray untracked doc with a broken link now fails, which
is what an unadded doc needs; any other untracked file, and every ignored
one (`dist/`, scratch), is still not read. Without git it walks the
tree, less the directories it skips. The go test cache does not see the
`git ls-files` subprocess: adding a doc does not invalidate a cached pass
of a test whose files did not change otherwise (run with `-count=1` to be
sure; a change to a doc the test already reads does invalidate it).
