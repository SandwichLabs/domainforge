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

> **Status: phase 0 (skeleton and spikes).** Only `version` and
> `schema search` exist, and schema search reports the database as not
> installed until phase 1.

## Build

You need Go 1.27.4+ and [Task](https://taskfile.dev). Linux and macOS only.

```sh
task build                 # dist/domainforge (cgo-free)
task wasm:smoke            # dist/domainforge.wasm, run as a browser would
task check                 # everything CI runs
```

## Try it

```sh
./dist/domainforge version --json
./dist/domainforge schema search "customer purchase with line items" --json   # exit 4 until phase 1
./dist/domainforge mcp     # MCP server on stdio: tools version, schema_search
```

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
