# Tutorials

Step-by-step guides to using DomainForge, for someone who has not used it
before. Each one explains the concepts as it reaches them and links to the
reference docs for the details. The [README](../../README.md) is the
overview to read first.

| Tutorial | You will | Needs |
|---|---|---|
| [1. Your first model](01-first-model.md) | Start a project from nothing: the glossary, requirements, contexts, objects and fields, the model as one document, and a first `gen all` | DomainForge |
| [2. Behaviour](02-behaviour.md) | Give the model lifecycles, rules with test cases and traces, and flows, then analyse and simulate them | DomainForge |
| [3. Generating and using the output](03-generate.md) | Generate OpenAPI and JSON Schema, trace output back to the model, use the evaluator from TypeScript and Go, model-check with TLA+, write docs, and gate CI | DomainForge; node 22.18+ (22.6 to 22.17 with `--experimental-strip-types`) and Go for the evaluator section |
| [4. Adding DomainForge to an existing codebase](04-existing-codebase.md) | Model a system that already exists, link the model to its code, check the code against the model, keep both in sync in CI, and work with a coding agent | DomainForge; node 22.18+ (22.6 to 22.17 with `--experimental-strip-types`) or Go |

Tutorials 1 to 3 build one project, a library's lending. Each one starts
in a new empty directory: tutorials 2 and 3 begin by recreating the
project as the one before left it, so you can begin at any of them.
Tutorial 4 stands alone.

## Before you start

Build DomainForge and put it on your `PATH` (Go 1.27.4+ and
[Task](https://taskfile.dev), on Linux or macOS):

```sh norun
git clone https://github.com/SandwichLabs/domainforge.git
cd domainforge
task build
export PATH="$PWD/dist:$PATH"
domainforge version
```

Start each tutorial in a new empty directory outside the repository (not
inside the last tutorial's `library`). The tutorials need no
schema.org database and no network. Where a step uses the database (schema
search and mapping), the tutorial says so and shows it without running it.
[docs/schema-db.md](../schema-db.md#installing-the-database) explains how to
install the database.

## How to read the commands

- Run the commands in a tutorial's `sh` blocks in order, in one terminal.
  Later commands rely on the directory and files that earlier ones made.
  Each tutorial's first block makes its own directory and `cd`s into it.
- When a tutorial would have you edit a file, it writes the file with a
  heredoc (`cat > file <<'EOF'`) instead, so you can paste it. Use an
  editor if you prefer.
- `# exit 1` after a command means the command is meant to fail at that
  point. The tutorial shows the failure on purpose and then fixes it.
- Blocks marked `text` show what the `sh` block just before printed when
  the tutorial was written. When no `text` block follows, the commands
  print only a short summary of what each one wrote (`Created …`,
  `Wrote 1 file: …`).
- `--quiet` (`-q`) prints only the result. It hides warnings, info and
  progress lines, and every problem of a command that succeeds, errors
  included. It does not hide the result itself: what a write did, a
  report, a diff. A command that fails still prints its errors, but a
  failed check (`--check`) leaves out the report it would print with
  them. Tutorial 1 first uses it in section 8.
- Every command takes `--help`. `--dry-run` shows what a write would change
  without writing it, and `--json` gives the output as JSON.

## Kept honest

`scripts/tutorials.sh` runs every `sh` block of every tutorial in a fresh
directory, with no configuration and no database, and fails if any command
fails or exits with a code other than the one marked. The `checkout` gate
runs it, so a change to DomainForge that breaks a tutorial fails its gates.
Blocks that need something the check cannot provide (building, a database,
a server, an agent) are marked `sh norun` and are not run.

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
