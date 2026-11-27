# The schema database, embeddings and configuration

The rules for `internal/schemadb`, `internal/schemaorg`, `internal/embed` (with `embed/openai`), `internal/assets`,
`internal/config` and `tools/dbbuild`: what the database and the embedding server must agree on, and what is
easy to get wrong. How a user installs and searches the database is in [README.md](../README.md#try-it); the
configuration commands and keys in [contract.md](contract.md#configuration-commands).

- [The database](#the-database)
- [Easy to get wrong](#easy-to-get-wrong)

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
- MCP output schemas cannot be recursive, so tree output is a flat list with `parent` and `depth`.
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
