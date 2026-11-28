# The schema database, embeddings and configuration

How to install and search the schema.org database, run the embedding server
semantic search needs, and configure DomainForge; then the rules for
`internal/schemadb`, `internal/schemaorg`, `internal/embed` (with `embed/openai`), `internal/assets`,
`internal/config` and `tools/dbbuild`: what the database and the embedding server must agree on, and what is
easy to get wrong. The configuration commands are in [contract.md](contract.md#configuration-commands).

- [Installing the database](#installing-the-database)
- [Semantic search: the embedding server](#semantic-search-the-embedding-server)
- [Configuration](#configuration)
- [The database](#the-database)
- [Easy to get wrong](#easy-to-get-wrong)

## Installing the database

Schema search (`schema search`, `show`, `tree`) and mapping objects and
fields to schema.org (`schema suggest`, `map`) need a local schema.org
database. Nothing else does: without one, `validate` warns that mappings
were not checked. There is no public download location yet (`deploy/data`
is ready for the distribution pass), so build one, or install one from an
internal mirror (`db.url`) or a file (`db pull --from`).

Building with vectors needs the embedding server below; `KEYWORD_ONLY=1`
builds a keyword-only database without it:

```sh
task db:build MODEL=path/to/embeddinggemma-2-Q8_0.gguf   # dist/db/v1/
domainforge db pull --from dist/db/v1/schemaorg-30.1.db
domainforge schema search "customer purchase with line items"
domainforge schema show Order
domainforge schema tree OrderStatus
```

Or keep releases in `./data`, the local stand-in for the data bucket:
`task db:data MODEL=…` builds into it, and with
`DOMAINFORGE_DB_URL=file://$PWD/data` the first schema command installs the
database by itself. After that, `--offline` works (a server on localhost is
still used).

## Semantic search: the embedding server

Semantic search embeds queries through any OpenAI-compatible embeddings
server (`POST {embed.url}/embeddings`): llama-server, Ollama or Workers AI.
DomainForge links no model runtime, so the binary is static. The server must
run the model the database was built with, EmbeddingGemma 2. Before trusting
a server, DomainForge embeds three stored terms and compares the vectors; a
different model is refused and search falls back to keyword results. With
no `embed.url`, search is keyword only.

```sh
llama-server --embeddings -m path/to/embeddinggemma-2-Q8_0.gguf --port 8080 &
export DOMAINFORGE_EMBED_URL=http://127.0.0.1:8080/v1
domainforge embed status   # check: ok, similarity 1.0
```

`embed pull` downloads the exact GGUF the database names, for a local server
to load.

For servers that need a key (Workers AI), put the key in
`DOMAINFORGE_EMBED_API_KEY`, or name another variable with
`embed.api_key_env`; keys are never config values, and are sent only over
https or to localhost. Ollama and Workers AI need `embed.model` set to their
name for the model. Workers AI hosts EmbeddingGemma 300m, not EmbeddingGemma
2, so it fails the vector check against today's database.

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
are read as imports). `tools/dbbuild` (and the `task db:*` builds) read the
`embed.*` keys the same way, with their own flags on top.

## The database

- The prompt formats in `internal/embed` (`QueryFormat`, `DocumentFormat`) are part of the database contract
  and are stored in its meta table. Workers AI must use the same ones.
- The model a database needs (ID, SHA-256, URL, dims) lives in the database's meta table, not the manifest.
- Tests never need the real model: `embed.Fake` plus `internal/schemaorg/testdata/mini.jsonld` build a fixture
  database. `internal/schemadb/schemadbtest/testdata/checkout-30.1.jsonld` (embedded;
  `schemadbtest.BuildCheckout` builds it) is a subset of the real 30.1 vocabulary (the terms the checkout
  example touches, comments cut to 160 characters), extracted from a built database, for tests that need real
  domains and labels (suggest, `schema.out_of_domain`). Use `embed.Fake{Dims: 1024}` with it: at 64 dimensions
  word collisions rank noise.
- Schema checks go through `SchemaDB.Lookup`, one batch per validation, which never pulls a database. Never
  use `Show` or `Search` for a check: on the lazy native DB they may auto-pull.

## Easy to get wrong

- No model runtime is linked: embedding goes to an external OpenAI-compatible server (`embed.url`). Linking
  one (Kronk, yzma) pulled in libffi at init and broke the binary on slim and Alpine images; keep
  `CGO_ENABLED=0` and the binary static.
- A server must pass the parity check (`schemadb.ParityMin`: its vectors for three stored terms against the
  stored ones) before its query vectors are used. A failed check is reused for 30 s; an embedder that fails
  mid-session is dropped and checked again. Tests serve `embed.Fake` over `httptest` so the check passes.
- A new `Config` field must be added to `config.Keys` (and to the table in `TestLoad_EveryKeyFromEachSource`),
  or its `DOMAINFORGE_*` variable is silently ignored; `TestKeysCoverEveryField` fails until it is.
- `tools/dbbuild` resolves `embed.*` through `config.Load` too, so one `DOMAINFORGE_EMBED_URL` serves builds
  and queries.
- `embed.url`, `embed.api_key_env`, `db.url`, `db.auto_pull` and `import_roots` are `config.UserOnlyKeys`: a project file that
  sets them is a config error (a clone must not route queries, keys or downloads, nor turn downloading on,
  nor choose what is read as an import).
  Print `openai.Redact(url)`, never the raw URL (it can hold credentials or a Cloudflare account ID).
- API keys come from the variable `embed.api_key_env` names, never from config. A Workers AI `embed.url`
  contains the account ID, so it belongs in the environment, not a committed `domainforge.yaml`.
- `db.url` is empty by default until the distribution pass; internally, point it at a mirror with the
  `<url>/v1/manifest.json` layout. With a URL set and `db.auto_pull` on, an `assets.Manager` built in a test
  reaches the network, so set `DB.URL` explicitly in tests.
- Published database files are named by hash (`schemaorg-<v>-<sha12>.db.zst`) and cached for a year. Never
  overwrite one; `task db:publish` merges the live manifest and uploads it last.
