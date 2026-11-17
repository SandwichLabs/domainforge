# DomainForge

DomainForge models a domain in domain-driven design terms: bounded contexts,
aggregates, entities, value objects and events. It grounds each object in a
schema.org type through local hybrid search, and generates OpenAPI 3.1 and
JSON Schema from the model.

It is one Go core behind four front ends:

- a Cobra CLI;
- an MCP server for agents;
- a Bubble Tea TUI (phase 6);
- a browser playground that runs the same core as WebAssembly.

> **Status: phase 1 (schema database and search).** `schema search`, `show`
> and `tree`, and the `db` and `model` commands work against a locally built
> database. There is no public download location yet (`deploy/data` is ready
> for the distribution pass), so set `db.url` to an internal mirror or install
> a database with `db pull --from` (see below).

## Build

You need Go 1.27.4+ and [Task](https://taskfile.dev). Linux and macOS only.

```sh
task build                 # dist/domainforge (cgo-free)
task wasm:smoke            # dist/domainforge.wasm, run as a browser would
task check                 # everything CI runs
```

## Try it

Build a database, install it, then search. Building with vectors needs the
EmbeddingGemma 2 GGUF; `-keyword-only` skips it.

```sh
task db:build MODEL=path/to/embeddinggemma-2-Q8_0.gguf   # dist/db/v1/
./dist/domainforge db pull --from dist/db/v1/schemaorg-30.1.db
./dist/domainforge model pull     # 310 MB model + llama.cpp libraries
./dist/domainforge schema search "customer purchase with line items"
./dist/domainforge schema show Order
./dist/domainforge schema tree OrderStatus
./dist/domainforge mcp            # the same operations as MCP tools on stdio
```

Or point `DOMAINFORGE_DB_URL=file://$PWD/dist/db` at the build output, and
the first schema command downloads the database and model by itself.
After that, `--offline` works.

Semantic search loads the model on each CLI call (about 0.7 s on CPU); the
MCP server keeps it loaded. `--mode keyword` skips the model.

The JSON envelope, problem codes and exit codes are specified in
[docs/contract.md](docs/contract.md).

## Configuration

Settings resolve in this order, first match wins:

1. command flag
2. `DOMAINFORGE_*` environment variable
3. the project's `domainforge.yaml`
4. `~/.config/domainforge/config.yaml`
5. built-in default

## Layout

See [CLAUDE.md](CLAUDE.md) for the architecture and conventions.

## Licences

The code is yours to license (no LICENSE file yet). The schema.org
vocabulary in the database is CC BY-SA 3.0; each database records the
attribution in its `meta` table, and anything that publishes the database
file must carry it.
