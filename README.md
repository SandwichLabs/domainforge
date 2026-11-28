# DomainForge

DomainForge is a tool for writing down what a software system is about (its
domain) as a model you can check, and generating the contracts and code
that depend on it from that model.

You describe the domain in domain-driven design (DDD) terms: bounded
contexts, the objects inside them, their fields, their lifecycles, the
business rules they must keep and the use cases (flows) that move them.
DomainForge keeps that model as plain YAML files in your repository.
It checks the model, runs it, and generates from it:

- **OpenAPI 3.1** and **JSON Schema** for the API;
- **TLA+** modules that model-check the lifecycles, flows and rules;
- **Markdown docs** with diagrams;
- **an evaluator** in TypeScript and Go, so your services check states and
  step lifecycles exactly as the model says.

It is a single static Go binary with four front ends over one core: a CLI,
a terminal UI, a browser playground and an MCP server (the Model Context
Protocol coding agents use to call tools).

**Who it is for:** teams that design or document a service's domain and
want its API contract, its docs and its validation logic to come from one
reviewed source, kept in git and checked in CI. It suits domains where
lifecycles and business rules matter: orders, bookings, claims, loans,
tickets.

**What it does not do:** it generates no server or client code (use your
OpenAPI tooling on its output), and it does not read your code to build the
model. You, or an agent, write the model, and `sources:` links it to the
code. If you only need an OpenAPI file for a CRUD API, writing it by hand
is simpler.

## What it is for

- **Designing a domain before you write the code.** Name the concepts
  (a glossary that flags forbidden synonyms), split them into contexts and
  objects, and see a lifecycle's unreachable states and dead ends before
  anything is built.
- **Keeping the API, the docs and the code agreeing.** The OpenAPI, the
  JSON Schemas, the docs and the evaluator all come from the same model.
  `gen diff --check` fails CI when the committed output is stale, and
  `gen trace` maps any generated line back to the model element it came
  from.
- **Writing business rules once.** Rules and guards are
  [CEL](https://cel.dev) expressions (Google's small, side-effect-free
  expression language), type-checked against the model. Each carries test cases that `validate`
  runs. The generated evaluator gives your TypeScript or Go service the
  same answers DomainForge gives, with no runtime dependency.
- **Proving behaviour, not just shapes.** [TLA+](https://lamport.azurewebsites.net/tla/tla.html)
  is a language for specifying systems that a model checker can explore
  exhaustively. With the `tla` target on,
  `gen check` model-checks every lifecycle, flow and rule set with
  DomainForge's own checker. It finds flows that can get stuck and rules
  that can never hold.
- **Documenting a system that already exists.** Model what the code does
  in a subdirectory of its repository. `sources:` links each element to the
  code or document it comes from, and CI keeps the model honest.
- **Giving coding agents a model to work against.** `agent init` writes
  guidance into `AGENTS.md`, and `domainforge mcp` exposes the same
  operations as MCP tools.
- **Grounding names in a shared vocabulary.** Optionally, each object and
  field can be mapped to a [schema.org](https://schema.org) type or
  property, found through local keyword and semantic search.

## How it works

```text
          you, an agent, the TUI or the playground
                            │  commands (every write shows a dry run)
                            ▼
  ┌──────────────────── the project (YAML in git) ───────────────────┐
  │ glossary · requirements · contexts → objects → fields             │
  │ machines (lifecycles) · rules (CEL + cases) · flows (use cases)   │
  └───────────────────────────────────────────────────────────────────┘
        │ validate · analyse · simulate · test         │ gen
        ▼                                             ▼
  problems with a fix for each,        gen/openapi.yaml, gen/schemas/*.json,
  exit codes for CI                    gen/tla/, gen/docs/, gen/eval/{ts,go}
```

Every front end calls the same operations in the core. The TUI's command
log and the playground's Log show the CLI line for each change. Agents get
the same operations, inputs and JSON output as people do.

## Core concepts

| Concept | What it is |
|---|---|
| **Project** | A directory of YAML files: `domainforge.yaml`, `glossary.yaml`, `requirements.yaml` and `contexts/<name>/…`. Commands edit it, and so can you by hand. |
| **Bounded context** | One part of the domain with its own language, such as Ordering or Payments. Contexts relate to each other (customer/supplier, conformist, …). |
| **Object** | A thing in a context. Its kind is an *aggregate* (a consistency boundary with identity), an *entity* (identity, inside an aggregate), a *value object* (no identity, like Money) or an *event* (something that happened). |
| **Field** | A typed attribute (`string`, `integer`, `decimal`, `datetime`, `uuid`, `ref Customer`, `list OrderLine`, …) with constraints such as `required`, `enum`, `min`/`max` and `scale`. |
| **Machine** | A lifecycle on an object's status field: states (one initial, some terminal) and transitions fired by events, optionally guarded. |
| **Rule** | A CEL expression an object must satisfy, with a message and test cases (payloads that must pass or fail). |
| **Flow** | A use case: steps by actors that send commands to aggregates, with failure paths and interruptions. You can simulate a flow end to end. |
| **Glossary and requirements** | The ubiquitous language (terms, synonyms, forbidden words), and requirements that objects and rules link to. |
| **Identity** | Every element gets a `meta:` URI, so renames and moves keep references, and `apply` matches elements by identity. |
| **Targets** | What `gen` writes: `openapi` and `jsonschema` (on by default), `tla`, `docs` and `eval` (off until `gen enable`). |

## A taste

This is a whole project's model as one document. `apply` reads this shape
and `export` writes it.

```yaml file=model.yaml
# model.yaml
glossary:
  - name: Loan
    definition: A copy of a book lent to a member until it is returned.
contexts:
  - name: Lending
    description: Lending copies of books to members.
    objects:
      - {name: LoanRenewed, kind: event}
      - {name: LoanReturned, kind: event}
      - name: Loan
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string}
          - {name: renewals, type: integer, min: 0}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Active, initial: true}
              - {name: Returned, terminal: true}
            transitions:
              - {from: Active, to: Active, event: LoanRenewed, command: renew, guard: renewals < 3}
              - {from: Active, to: Returned, event: LoanReturned, command: return}
        rules:
          - id: R-001
            expression: renewals <= 3
            message: A loan is renewed at most three times.
            tests:
              - {name: twice, expect: pass, payload: {renewals: 2}}
              - {name: four times, expect: fail, payload: {renewals: 4}}
```

Turn it into a project, then check and run the model:

```sh
domainforge init Library --namespace org.example.library
domainforge apply -f model.yaml      # --dry-run first shows the diff
domainforge validate                 # OK: 7 files checked, 0 warnings, 0 info.
domainforge rule test                # 1 rule: 2 passed, 0 failed.
```

Simulate a loan renewed three times already, then renewed and returned:

```sh
domainforge machine simulate Lending.Loan --object '{"renewals": 3}' --event LoanRenewed --event LoanReturned
```

```text
info: LoanRenewed in Active: no guard passed
  at: contexts/lending/objects/loan.yaml
Lending.Loan#lifecycle from Active:
  LoanRenewed: blocked in Active (no guard passed)
      guard of Active:LoanRenewed:Active: renewals < 3: fail
  LoanReturned: Active -> Returned (Returned is terminal)
Ended in Returned (terminal); not every event fired a transition.
```

Then generate. `gen all` writes the OpenAPI, where each transition is an
endpoint that says what it does:

```yaml
  /loans/{id}/renew:
    parameters:
      …
    post:
      operationId: renewLoan
      summary: Renew a loan (LoanRenewed)
      description: "Records the event LoanRenewed on a loan, which fires its lifecycle: Active → Active when renewals < 3. From any other state, or when no guard holds, it is a 409. The path's id names the loan."
      …
```

The `eval` target writes the evaluator: `domainforge gen enable eval`, then
`domainforge gen all` again writes `gen/eval/ts` and `gen/eval/go`. In
TypeScript (the node versions are in
[CONTRIBUTING.md](CONTRIBUTING.md#requirements)):

```ts
import { checkObject, schemas } from "./gen/eval/ts/index.ts";

const loan = { id: "0b9e4c3a-6f1d-4c1e-9d55-2f6f3e8a1b7c", status: "active", renewals: 4 };
checkObject("Lending.Loan", loan).ok;                // false: R-001 fails
schemas["Lending.Loan"]["~standard"].validate(loan); // { issues: [{ message: "A loan is renewed at most three times." }] }
```

`schemas` holds [Standard Schema](https://standardschema.dev) validators.
Standard Schema is the common validator interface that tRPC, TanStack Form,
Hono and Zod (`.superRefine`) accept, so they can use them with no adapter
and no new dependency.

[`examples/checkout`](examples/checkout) is a fuller model with two
contexts, a seven-state order lifecycle, decimal money, rules and a flow.
[`examples/checkout/gen/`](examples/checkout/gen) holds what it generates.

## Get started

DomainForge builds from source, on Linux or macOS, with Go and
[Task](https://taskfile.dev) ([the versions and the optional
tools](CONTRIBUTING.md#requirements)). There are no release binaries yet.

```sh norun
git clone https://github.com/SandwichLabs/domainforge.git
cd domainforge
task build                    # dist/domainforge, a static binary
export PATH="$PWD/dist:$PATH" # or copy dist/domainforge onto your PATH
domainforge version
```

Then follow the tutorials, which run every command they show:

1. [Your first model](docs/tutorials/01-first-model.md): a project from
   nothing, with contexts, objects, fields, the glossary and requirements,
   and a first generation.
2. [Behaviour](docs/tutorials/02-behaviour.md): lifecycles, rules with test
   cases and traces, and flows you can simulate.
3. [Generating and using the output](docs/tutorials/03-generate.md):
   OpenAPI, JSON Schema, the evaluator in your code, TLA+ checking, docs,
   and the CI gates.
4. [Adding DomainForge to an existing codebase](docs/tutorials/04-existing-codebase.md):
   model a system that already exists, link the model to the code, keep
   the two in sync in CI, and work with a coding agent.
5. [Grounding a model in schema.org](docs/tutorials/05-schema-search-with-an-agent.md):
   install the schema.org database and semantic search, choose each
   object's type and each field's property by hand, then have a coding
   agent do it and review its choices.

[docs/tutorials/README.md](docs/tutorials/README.md) lists them with
what each needs.

## Ways to use it

- **The CLI.** Every command takes `--dry-run` where it writes and
  `--json` for scripts. Problems come with a `fix:` command. Exit codes
  are stable ([docs/contract.md](docs/contract.md)), and `domainforge
  <command> --help` documents each command.
- **The terminal UI.** Run `domainforge` on its own (or `domainforge
  tui`). It has workspaces for projects, the domain, the schema mapping,
  flows, rules and generation, plus a command palette and undo
  ([docs/tui-guide.md](docs/tui-guide.md)).
- **The browser playground.** `task web:serve` serves the same core,
  compiled to WebAssembly, at `http://127.0.0.1:8765`. Projects live in
  the browser's storage, and `domainforge serve --project DIR` edits a
  directory on disk in place
  ([docs/playground-guide.md](docs/playground-guide.md)).
- **Coding agents.** `domainforge agent init --skill` writes the guidance
  and `domainforge mcp` serves 22 tools over stdio. `agent describe
  --json` gives every command's input and output as JSON Schema
  ([docs/contract.md, MCP](docs/contract.md#mcp)).

## Status and limits

- **The schema.org database is published to this repository's `db-v1`
  release**, so only people with access to the repository can download it.
  Everything except schema search and mapping works without it. To install
  it, run `domainforge config set db.url github://SandwichLabs/domainforge`,
  then `domainforge db pull`. It uses `GH_TOKEN`, `GITHUB_TOKEN` or your
  `gh` login ([docs/schema-db.md](docs/schema-db.md#from-a-github-release)).
- There are no release builds yet. Build from source on Linux or macOS.
- The playground is built from source too (`task web:serve`) and runs on
  loopback only.

## Working on DomainForge

CI is down (#108: every run fails on a billing error), so the local gates are the merge bar.

Start with [CONTRIBUTING.md](CONTRIBUTING.md): what to install, the loop
for one change and what a pull request needs.
[docs/README.md](docs/README.md) lists every doc with a reading order for
contributors, and [CLAUDE.md](CLAUDE.md) has the architecture, the rules
and the build commands. `spec/` models DomainForge itself as a
DomainForge project: its requirements track each change, and its
glossary defines the project's terms. The main commands:

```sh norun
task doctor       # what is installed against what the tasks and gates need
task gate:fast    # before you push: the static checks and the tests (a few minutes)
task              # every task, with what it does
```

## Licences

The code is under the [Apache License 2.0](LICENSE). The schema.org
vocabulary in the database is CC BY-SA 3.0. Each database records the attribution in its
`meta` table, and anything that publishes the database file must carry it.
