# DomainForge

DomainForge models a domain in domain-driven design terms: bounded contexts,
aggregates, entities, value objects and events. It grounds each object in a
schema.org type through local hybrid search, and generates OpenAPI 3.1,
JSON Schema and, when enabled, TLA+ for model checking, Markdown
documentation and an evaluator (TypeScript and Go) of the model's rules,
constraints, machines and flows.

It is one Go core behind four front ends:

- a Cobra CLI;
- an MCP server for agents;
- a Bubble Tea TUI (`domainforge tui`);
- a browser playground that runs the same core as WebAssembly.

## What is built

- **Schema search**: `schema search`, `show` and `tree` over a local schema.org
  database with hybrid (keyword and semantic) ranking, and the `db` and
  `embed` commands that install it and check the embeddings server. There is
  no public download location yet (`deploy/data` is ready for the
  distribution pass), so set `db.url` to an internal mirror or install a
  database with `db pull --from` (see below).
- **The project model**: `init` (with templates), `validate`, `export`,
  `apply` and `fmt` on the YAML project format
  ([docs/project-format.md](docs/project-format.md)), the commands that edit
  one element at a time (`context add`, `object rename`, …), and the
  `project` commands that list, open, duplicate, archive and delete projects.
  Elements carry sources (citations and code locations, `source add|set|clear`),
  the glossary and requirements can be sharded across files, `decimal`
  fields are exact, and a project can import sibling projects read-only
  (`import list|add|rm|pin`, allowed only under the user-only
  `import_roots`).
- **Lifecycles, rules and flows**: state machines with analysis and
  simulation, CEL rules with sample payloads and test cases, field
  constraints and flows (instances, failure paths, interruptions, several
  runs and locks), each rule classified by how generators enforce it.
  `rule test --trace` says why a rule passed or failed, node by node, and
  `object check` checks a state against an object's fields and rules.
- **Generation**: `gen all` writes OpenAPI 3.1 and one JSON Schema 2020-12
  file per object into `gen/`, deterministically, and `gen trace` maps any
  generated line back to the model element it came from
  ([docs/generation.md](docs/generation.md)). Three more targets are off
  until enabled (`gen enable NAME`):
  - `tla` writes a TLA+ module and TLC configuration per machine, flow and
    object with rules, for bounded model checking: reachable states, dead
    ends, flows that get stuck, rules that cannot hold; `gen check` checks
    it with DomainForge's own Go model checker (no Java), and
    `task tla:check` runs TLC beside it ([docs/tla.md](docs/tla.md)).
  - `docs` writes Markdown pages per context with Mermaid diagrams.
  - `eval` writes an evaluator, in TypeScript and in Go, that checks a state
    against the model's field constraints and rules, steps its machines and
    runs its flows with no CEL, DomainForge or wasm, giving DomainForge's own
    answers; the TypeScript module also has a Standard Schema validator per
    object ([docs/eval.md](docs/eval.md)).

  `examples/checkout/gen/` is the example's output.
- **The TUI**: the Projects, Domain, Schema, Flows, Rules and Generate
  workspaces, the command palette, the problems panel, undo, responsive
  layouts, four themes and the mouse ([docs/tui-guide.md](docs/tui-guide.md)).
- **The browser playground**: the Projects, Domain, Schema, Flows, Rules and
  Generate workspaces and the Log, run by the real core in WebAssembly, with
  zip export and import, and a Simplified layout for phones and tablets
  ([docs/playground-guide.md](docs/playground-guide.md)). `serve --project
  DIR` also lets it open and edit a project directory on disk in place.
- **Agents**: `agent describe`, `agent init` and the MCP server; `config`
  helps agents and people drive it. `spec/` models DomainForge itself.

## Build

You need Go 1.27.4+ and [Task](https://taskfile.dev). Linux and macOS only.

```sh
task build                 # dist/domainforge (cgo-free)
task wasm:smoke            # dist/domainforge.wasm, run as a browser would
task tui:smoke             # the TUI journey, keyboard only, in a pseudo-terminal
task web:smoke             # the playground in headless Chrome (task web:chrome fetches it)
task check                 # CI's check job: blobs, fmt, tidy, gen, vet, lint, build, wasm, test (every gate: scripts/gate.sh)
```

## Try it

Semantic search embeds queries through any OpenAI-compatible embeddings
server (`POST {embed.url}/embeddings`): llama-server, Ollama or Workers AI.
DomainForge links no model runtime, so the binary is static. The server must
run the model the database was built with, EmbeddingGemma 2. Before trusting
a server, DomainForge embeds three stored terms and compares the vectors; a
different model is refused and search falls back to keyword results.

Build a database, install it, start a server, then search. Building with
vectors needs the server too; `KEYWORD_ONLY=1` skips it.

```sh
llama-server --embeddings -m path/to/embeddinggemma-2-Q8_0.gguf --port 8080 &
task db:build MODEL=path/to/embeddinggemma-2-Q8_0.gguf   # dist/db/v1/
./dist/domainforge db pull --from dist/db/v1/schemaorg-30.1.db
export DOMAINFORGE_EMBED_URL=http://127.0.0.1:8080/v1
./dist/domainforge embed status   # check: ok, similarity 1.0
./dist/domainforge schema search "customer purchase with line items"
./dist/domainforge schema show Order
./dist/domainforge schema tree OrderStatus
./dist/domainforge mcp            # the same operations as MCP tools on stdio
```

`embed pull` downloads the exact GGUF the database names, for a local server
to load. With no `embed.url`, search is keyword only.

Or keep releases in `./data`, the local stand-in for the data bucket:
`task db:data MODEL=…` builds into it, and with
`DOMAINFORGE_DB_URL=file://$PWD/data` the first schema command installs the
database by itself. After that, `--offline` works (a server on localhost is
still used).

For servers that need a key (Workers AI), put the key in
`DOMAINFORGE_EMBED_API_KEY`, or name another variable with
`embed.api_key_env`; keys are never config values, and are sent only over
https or to localhost. `embed.url` and `embed.api_key_env` (like `db.url`, `db.auto_pull` and `import_roots`) come
from flags, the environment or your user config, never a project's
`domainforge.yaml`, so a cloned repo cannot send your key or queries elsewhere
(see [Configuration](#configuration)). Ollama and Workers AI need
`embed.model` set to their name for the model. Workers AI hosts EmbeddingGemma
300m, not EmbeddingGemma 2, so it fails the vector check against today's
database.

The JSON envelope, problem codes and exit codes are specified in
[docs/contract.md](docs/contract.md).

## A project

A project is a directory of YAML files
([docs/project-format.md](docs/project-format.md)). Start one, describe the
model in one document, apply it, and check it:

```sh
mkdir shop && cd shop
domainforge init Checkout --namespace com.example.checkout
domainforge apply -f ../examples/checkout/model.yaml --dry-run   # the diff, nothing written
domainforge apply -f ../examples/checkout/model.yaml
domainforge validate                  # exit 1 on errors; warnings and info don't fail
domainforge export > model.yaml       # the whole model as one document, with identities
# edit model.yaml, then:
domainforge apply -f model.yaml       # adds and updates; never deletes
domainforge fmt                       # after hand edits: fix stale names, canonical form
```

Then generate the API and schemas from it:

```sh
domainforge gen diff                        # what would change, as diffs (MCP: generate)
domainforge gen all                         # gen/openapi.yaml and gen/schemas/<Object>.json
domainforge gen trace gen/openapi.yaml:120  # which model element that line comes from (MCP: trace)
domainforge gen targets                     # each target's settings and whether it is up to date
domainforge gen settings                    # each target's keys as domainforge.yaml sets them, with problems (works when gen: is broken)
domainforge gen locate Ordering.Order       # every generated line that comes from it
domainforge gen disable jsonschema          # gen all skips it (gen.jsonschema.enabled in domainforge.yaml)
domainforge gen set openapi pagination offset  # a target's setting or output, checked; gen unset goes back to the default
domainforge gen enable eval && domainforge gen eval  # gen/eval/: the evaluator, TypeScript and Go
```

Generation refuses while `validate` reports errors, and never overwrites a
generated file edited by hand without `--yes`; settings (path style,
pagination, how lifecycle transitions are exposed, …) go under `gen:` in
`domainforge.yaml` ([docs/generation.md](docs/generation.md)).

`apply` matches elements by identity (the `meta:` URIs `export` writes),
else by name, and warns about elements the document leaves out instead of
deleting them. Over MCP the same operations are `project_init`, `validate`,
`model_get`, `model_apply` (the document is passed inline) and `model_fmt`.

`init --template` starts from a template instead of nothing: `crud`,
`commerce` (the checkout example), `booking` or `event-sourced`; each
validates and generates as it is. Projects as a whole (CLI only):

```sh
domainforge init Rooms --template booking --project rooms
domainforge project list                     # the projects you created or opened, newest first
domainforge project show rooms               # counts, problems, last generation, generators
domainforge project edit --namespace org.acme.rooms --project rooms   # rewrites every meta URI
domainforge project duplicate rooms suites --name Suites              # new identities, no gen/
domainforge project archive rooms            # kept in the list; the TUI opens it read-only
domainforge project delete suites --confirm-name Suites --yes         # only DomainForge's own files
```

The list lives in `projects.json` in the data directory (not a config key).

Or build it up one element at a time. Every write takes `--dry-run`; adds
take `--if-not-exists`; removals need `--yes` (on a terminal they ask):

```sh
domainforge init Checkout --namespace com.example.checkout
domainforge term add Order --definition "A customer's request to buy products." --synonym Purchase
domainforge req add --title "Place an order" --status accepted --acceptance "The total is the sum of the lines."
domainforge context add Ordering --description "Taking and tracking customer orders."
domainforge context add Payments
domainforge context relate Ordering Payments --kind customer_supplier --role downstream
domainforge object add Ordering.Order --kind aggregate --description "A customer's purchase."
domainforge object field add Ordering.Order id uuid --identity
domainforge object field add Ordering.Order placedAt datetime --description "When it was placed"
domainforge object field add Ordering.Order status string --enum draft,placed,paid
domainforge req link REQ-001 Ordering.Order
domainforge schema suggest Ordering.Order                 # types for the object
domainforge schema map Ordering.Order schema:Order
domainforge schema suggest Ordering.Order                 # now: properties for each field
domainforge schema map Ordering.Order.placedAt schema:orderDate
domainforge object show Ordering.Order                    # fields, mapping, references, problems (--source: its YAML)
domainforge object mv Ordering.Order Payments --dry-run   # references follow; nothing written
domainforge rm Ordering.Order.status                      # lists what would break; add --yes
```

Lifecycles, rules and flows are part of the model too
([Machines, rules and flows](docs/project-behaviour.md)):

```sh
domainforge machine add Ordering.Order --field status       # the Order#lifecycle machine
domainforge machine state add Ordering.Order Draft --initial
domainforge machine state add Ordering.Order Placed
domainforge machine state add Ordering.Order Paid --terminal
domainforge machine transition add Ordering.Order Draft Placed --event OrderPlaced   # creates the event
domainforge machine transition add Ordering.Order Placed Paid --event OrderPaid
domainforge machine analyze Ordering.Order                  # unreachable states, dead ends, overlapping guards
domainforge machine simulate Ordering.Order --event OrderPlaced --event OrderPaid
domainforge object field add Ordering.Order items integer --min 1 --max 99
domainforge rule add Ordering.Order --expression "status == 'draft' || items > 0" --message "A placed order has items."
domainforge rule case add R-001 --payload '{"status": "placed", "items": 0}' --expect fail
domainforge rule test R-001                                 # exit 1 if a case is not what it expects
domainforge rule test R-001 --payload '{"status": "placed", "items": 0}' --trace   # why it fails, node by node
domainforge object check Ordering.Order --payload '{"status": "placed", "items": 0}'  # fields and rules
domainforge rule list                                       # kind and enforcement: native, extension, docs
domainforge flow add Ordering.PlaceOrder
domainforge flow step add Ordering.PlaceOrder PlaceOrder --actor Customer --aggregate Order --event OrderPlaced
```

Rules and guards are CEL, type-checked against the model; `validate` runs
every rule's cases.

In CI, a command that reports becomes a gate (exit 1 when it does not
pass) with `--check`: `validate --check`, `rule report --check` (or
`rule test` with no rule: every rule's cases), `gen diff --check` (the
committed `gen/` is what the model generates), `apply -f model.yaml
--check` (applying the document would change nothing) and `flow simulate
FLOW --check` (a run ends done; `--expect END` for another end); `gen
check` (the `tla` target's checks hold) is a gate already. The old flags
(`--strict`, `--check-unchanged`) still work. [Using DomainForge in CI](docs/contract.md#using-domainforge-in-ci)
has a GitHub Actions job.

`scripts/checkout.sh` (`task example`) builds the whole checkout example
this way and checks it against `examples/checkout`. Over MCP, agents add
and change elements with `model_apply` and use `model_rm`, `model_rename`,
`schema_map`, `schema_unmap`, `schema_suggest`, `rule_test` and
`machine_simulate` for the rest.

## The TUI

`domainforge` with no command opens the TUI when stdin and stdout are
terminals (elsewhere it prints help), and so does `domainforge tui
[--workspace domain|schema|generate|projects|flows|rules]`. It is a
lazygit-style frame: numbered list panels on the left, the selected item's
detail on the right, the command log and the keys of what has focus at the
bottom. Every change goes through the same core operation the CLI runs, and
the command log (`@`) shows its command line. The workspaces, keys, layouts
and themes are in [docs/tui-guide.md](docs/tui-guide.md).

## The browser playground

The playground runs the real CLI, compiled to WebAssembly, in a browser tab.
It is internal for now and runs locally:

```sh
task web:serve            # builds dist/domainforge and dist/web, then serves http://127.0.0.1:8765
```

Projects are the same YAML files the CLI writes, kept in the browser's
private storage (OPFS) until you export them as a zip. To work on a
project directory in place instead, serve it:

```sh
./dist/domainforge serve --project ../shop   # repeatable; open the URL it prints (it holds the token)
```

Its workspaces and keys are in [docs/playground-guide.md](docs/playground-guide.md).


## Agents

Coding agents can drive DomainForge through the CLI or over MCP:

```sh
domainforge agent describe --json            # every command: flags, input/output JSON Schemas, exit codes
domainforge agent describe --op 'object add' # one command
domainforge agent init --skill               # AGENTS.md section + .claude/skills/domainforge/SKILL.md
claude mcp add domainforge -- domainforge mcp
```

`agent init` writes only between `<!-- domainforge:begin -->` and
`<!-- domainforge:end -->` in `AGENTS.md` (creating the file if needed), so
rerunning it after an upgrade refreshes the guidance and leaves the rest of
the file alone. It also prints MCP config snippets for other clients.

## The spec

`spec/` is DomainForge modelled as a DomainForge project (namespace
`dev.sandwichlabs.domainforge`): the Modelling, Schema, Generation and
Tooling contexts, the glossary of the words we use (and `SpecForge`, which we
don't), and requirements for each roadmap slice and product rule. Change it
with the CLI (`domainforge … --project spec`); CI and `task test` fail if it
stops validating.

## Configuration

Settings resolve in this order, first match wins:

1. command flag
2. `DOMAINFORGE_*` environment variable
3. the project's `domainforge.yaml`
4. the user config file: `--config`, else `$DOMAINFORGE_CONFIG`, else
   `~/.config/domainforge/config.yaml` (`$XDG_CONFIG_HOME` is honoured)
5. built-in default

Every key has an environment variable: `DOMAINFORGE_` plus the key in
capitals with dots as underscores. Files use the same keys, nested:

```yaml
# ~/.config/domainforge/config.yaml
embed:
  url: http://127.0.0.1:8080/v1     # DOMAINFORGE_EMBED_URL
  model: ""                         # DOMAINFORGE_EMBED_MODEL; empty sends the database's model ID
  api_key_env: DOMAINFORGE_EMBED_API_KEY
db:
  url: file:///path/to/domainforge/data   # DOMAINFORGE_DB_URL
  auto_pull: true
offline: false
output: text                        # text | json | yaml
```

| Key | Default |
|---|---|
| `output` | `text` |
| `no_input` | on when stdin is not a terminal |
| `offline` | `false` |
| `db.url`, `db.dir`, `db.auto_pull` | empty, `<data dir>/db`, `true` |
| `embed.provider` | `openai` (or `none`) |
| `embed.url`, `embed.model` | empty, empty |
| `embed.api_key_env` | `DOMAINFORGE_EMBED_API_KEY` |
| `embed.dir` | `<data dir>/models` |
| `tui.theme`, `tui.mouse`, `tui.glyphs` | `auto`, `true`, `auto` |
| `import_roots` | empty (no project may be imported) |

`domainforge config list` shows every key's value and where it came from
(flag, env, project, user or default); `config get KEY` shows one, `config
set KEY VALUE` writes the user config file (keeping its comments), and
`config path` shows which files are read. `embed.url` is printed as scheme
and host only.

`embed.url`, `embed.api_key_env`, `db.url`, `db.auto_pull` and
`import_roots` are user-only: a project's `domainforge.yaml` that sets them
is an error (a cloned repository must not choose where queries, keys and
database downloads go, whether a command downloads, or which directories
are read as imports). `tools/dbbuild` (and the
`task db:*` builds) read the `embed.*` keys the same way, with their own
flags on top.

## Layout

[docs/README.md](docs/README.md) lists every doc with an order to read
them in. See [CLAUDE.md](CLAUDE.md) for the architecture and conventions;
the project format is [docs/project-format.md](docs/project-format.md)
with [docs/project-behaviour.md](docs/project-behaviour.md) and
[docs/project-federation.md](docs/project-federation.md), the JSON
contract [docs/contract.md](docs/contract.md), generation
[docs/generation.md](docs/generation.md) with a page per off-by-default
target ([tla.md](docs/tla.md), [tla-checking.md](docs/tla-checking.md),
[eval.md](docs/eval.md)), and each area's internals
[docs/model-internals.md](docs/model-internals.md),
[docs/tui.md](docs/tui.md) and [docs/playground.md](docs/playground.md);
DomainForge's own protocols in TLA+ are in
[docs/specs/README.md](docs/specs/README.md).

## Licences

The code is yours to license (no LICENSE file yet). The schema.org
vocabulary in the database is CC BY-SA 3.0; each database records the
attribution in its `meta` table, and anything that publishes the database
file must carry it.
