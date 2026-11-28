# Tutorials

Step-by-step guides to using DomainForge, for someone who has not used it
before. Each one explains the concepts as it reaches them and links to the
reference docs for the details. The [README](../../README.md) is the
overview to read first.

| Tutorial | You will | Needs |
|---|---|---|
| [1. Your first model](01-first-model.md) | Start a project from nothing: the glossary, requirements, contexts, objects and fields, the model as one document, and a first `gen all` | DomainForge |
| [2. Behaviour](02-behaviour.md) | Give the model lifecycles, rules with test cases and traces, and flows, then analyse and simulate them | DomainForge |
| [3. Generating and using the output](03-generate.md) | Generate OpenAPI and JSON Schema, trace output back to the model, use the evaluator from TypeScript and Go, model-check with TLA+, write docs, and gate CI | DomainForge; [node and Go](../../CONTRIBUTING.md#requirements) for the evaluator section |
| [4. Adding DomainForge to an existing codebase](04-existing-codebase.md) | Model a system that already exists, link the model to its code, check the code against the model, keep both in sync in CI, and work with a coding agent | DomainForge; [node or Go](../../CONTRIBUTING.md#requirements) |
| [5. Grounding a model in schema.org](05-schema-search-with-an-agent.md) | Install the schema.org database and an embedding server, search schema.org, map objects and fields with `schema suggest` and `schema map`, see what the mappings put into the generated schemas, and have a coding agent ground a model over MCP | DomainForge; the schema.org database (access to the repository's releases); for semantic search, llama-server and the EmbeddingGemma 2 model; for sections 9 to 13, git and an MCP client |

Tutorials 1 to 3 build one project, a library's lending. Each one starts
in a new empty directory: tutorials 2 and 3 begin by recreating the
project as the one before left it, so you can begin at any of them.
Tutorials 4 and 5 stand alone.

## Before you start

Build DomainForge and put it on your `PATH` (Go and Task, on Linux or
macOS; [CONTRIBUTING.md](../../CONTRIBUTING.md#requirements) has the
versions, and node's for the evaluator sections):

```sh norun
git clone https://github.com/SandwichLabs/domainforge.git
cd domainforge
task build
export PATH="$PWD/dist:$PATH"
domainforge version
```

Start each tutorial in a new empty directory outside the repository (not
inside the last tutorial's `library`). Tutorials 1 to 4 need no
schema.org database and no network. Tutorial 5 is about the database: it
starts by installing it, and its `sh db` blocks need it
([docs/schema-db.md](../schema-db.md#installing-the-database)).

## How to read the commands

- Run the commands in a tutorial's `sh` blocks in order, in one terminal.
  Later commands rely on the directory and files that earlier ones made.
  Each tutorial's first block makes its own directory and `cd`s into it.
- When a tutorial would have you edit a file, it writes the file with a
  heredoc (`cat > file <<'EOF'`) instead, so you can paste it. Use an
  editor if you prefer.
- Blocks marked `sh db` need the schema.org database installed (tutorial
  5, section 1). Run them like `sh` blocks.
- `# exit 1` after a command means the command is meant to fail at that
  point. The tutorial shows the failure on purpose and then fixes it.
- Blocks marked `text` show what the `sh` block just before printed when
  the tutorial was written. When no `text` block follows, the commands
  print only a short summary of what each one wrote (`Created …`,
  `Wrote 1 file: …`).
- `--quiet` (`-q`) prints only the result and the errors. It hides
  warnings, info and progress lines, never an error, whether the command
  failed or went ahead with errors to resolve. It does not hide the
  result itself: what a write did, a report, a diff; but a failed check
  (`--check`) leaves out the report it would print with its errors.
  Tutorial 1 first uses it in section 8.
- Every command takes `--help`. `--dry-run` shows what a write would change
  without writing it, and `--json` gives the output as JSON.

## Kept honest

`scripts/tutorials.sh` runs every `sh` block of every tutorial (and of the
top-level README) in a fresh directory, with no configuration and no
database, and fails if any command fails or exits with a code other than
the one marked. It also checks the output: a `text` block right after an
`sh` block (prose between is fine) must be what that block printed, line
for line, with a lone `…` line standing for lines left out (a block must
show at least one real line, and a `…` at its end may not hide an `error:`
or `warning:` line), `…` inside a line for characters, and identities,
durations and the run's scratch paths (shown as `/home/you`) masked; the
script's header has the rules.

The `tutorials` gate runs it, so a change to DomainForge that breaks a
tutorial, or changes what one shows, fails its gates.
`TUTORIALS_DUMP=DIR task tutorials` writes what each block printed, to
paste when a change was meant.

`sh db` blocks run only when
`DOMAINFORGE_TUTORIAL_DB` names a schema.org `.db` file: the check
installs it once per tutorial (`db pull --from`) before the first such
block, with no embedding server, so they see keyword search. Without it
they are skipped, and the check says how many (`N db blocks skipped`).
The `tutorials` gate sets it to the main checkout's
`data/v1/schemaorg-30.1.db` when that exists; CI leaves it unset. Blocks
that need something the check cannot provide (building, a download, an
embedding server, an agent) are marked `sh norun` and are not run; their
output is pasted from a real run and not compared.

## Reference

- [project-format.md](../project-format.md): the project's files and every
  command.
- [project-behaviour.md](../project-behaviour.md): machines, rules, flows and
  simulation.
- [generation.md](../generation.md): the `gen` commands and each target's
  output, with [eval.md](../eval.md) and [tla.md](../tla.md).
- [contract.md](../contract.md): output, problem codes, exit codes, CI and
  MCP.
- [tui-guide.md](../tui-guide.md) and
  [playground-guide.md](../playground-guide.md): the two interactive front
  ends.
