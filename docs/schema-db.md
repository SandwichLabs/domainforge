# The schema database, embeddings and configuration

How to install and search the schema.org database, run the embedding server
semantic search needs, and configure DomainForge; then the rules for
`internal/schemadb`, `internal/schemaorg`, `internal/embedding` (with `embedding/openai`), `internal/assets`,
`internal/config` and `tools/dbbuild`: what the database and the embedding server must agree on, and what is
easy to get wrong. The configuration commands are in [contract.md](contract.md#configuration-commands).

- [Installing the database](#installing-the-database)
  - [From a GitHub release](#from-a-github-release)
  - [Publishing a database](#publishing-a-database)
  - [Building one yourself](#building-one-yourself)
- [Semantic search: the embedding server](#semantic-search-the-embedding-server)
- [Configuration](#configuration)
- [The database](#the-database)
- [Easy to get wrong](#easy-to-get-wrong)

## Installing the database

Schema search (`schema search`, `show`, `tree`) and mapping objects and
fields to schema.org (`schema suggest`, `map`) need a local schema.org
database. Nothing else does: without one, `validate` warns that mappings
were not checked. `db pull` installs it from `db.url`, which is empty by
default: point it at the repository's GitHub release (below), at a mirror
with the `<url>/v1/manifest.json` layout, or install a file with `db pull
--from`.

### From a GitHub release

The database is published as assets of one release of this repository,
tagged `db-v1` (`v1` is the database format, `schemadb.FormatVersion`). Point
`db.url` at the repository and pull:

```sh norun
domainforge config set db.url github://SandwichLabs/domainforge
domainforge db pull                 # the manifest's latest; --version 30.1 for another
```

The repository is private, so the download needs a GitHub token that can
read it (a fine-grained token needs Contents: read; an organisation with
SAML SSO needs the token authorised for it). DomainForge takes the first
of: `GH_TOKEN`, `GITHUB_TOKEN`, then `gh auth token --hostname github.com`
when the GitHub CLI is installed and signed in. With none, it asks without
a token, which only a public repository answers.

The rules (`internal/assets/github.go`, on the client `internal/ghrelease`
it shares with `tools/tlarun`'s jar download):

- **The form.** `github://OWNER/REPO` exactly: OWNER and REPO are GitHub
  names (letters, digits, `-`, `_`, `.`; at most 100 each; not `.` or `..`), with no path,
  query, fragment or user info. Anything else is `config.invalid` (exit 2)
  when a pull reads it, and `config set db.url` refuses it. It means
  github.com only (no Enterprise hosts). `db.url` stays user-only, so a
  cloned project cannot choose it. Mirrors (`<url>/v1/manifest.json`) and
  `file://` work as before.
- **`--offline` first.** A `github://` source is a download: `--offline`
  refuses it before any API call (`isRemote` matches only `http(s)://`, so
  the GitHub path checks `Offline` itself).
- **Resolution.** One API call reads the release's `id`:
  `GET {api}/repos/OWNER/REPO/releases/tags/db-v1` (`{api}` is
  `https://api.github.com`; tests set it through `Options`). Its embedded
  `assets` list is not trusted to be complete: the assets are read from
  `GET {api}/repos/OWNER/REPO/releases/<id>/assets?per_page=100&page=N`,
  page by page until one has fewer than 100 (so at most 11 requests: a full
  tenth page is followed by one more). Each body is capped at 4 MiB, a page
  at 100 assets and the release at 1000 (over any of these, a release with
  no `id`, or a body that does not read, is `db.bad_manifest`). Of its
  assets only those with `state: uploaded` count (a failed upload leaves a
  `starter` asset), and a name over 255 bytes never matches. A release with no uploaded
  `manifest.json` is `db.bad_manifest` (retry: a publish deletes it before
  uploading the new one). The manifest is the asset
  named `manifest.json`; each database's `path` in it must be a plain asset
  name (no `/`, no `..`) of an uploaded asset of the same release, or the
  manifest is `db.bad_manifest`. Each asset is downloaded from
  `{api}/repos/OWNER/REPO/releases/assets/<id>`, built from its numeric
  `id` (the URLs in the response are not followed), with
  `Accept: application/octet-stream`. Whether to decompress is decided by
  the manifest's `path` (the asset name ends in `.zst`), not by the URL.
  The manifest's SHA-256 is checked as for any source.
- **The token.** It is sent as `Authorization: Bearer` to `{api}` only.
  GitHub answers an asset with a redirect to its storage host. The client
  drops `Authorization` on the first redirect off `{api}`'s host and never
  adds it back (not even if a later hop returns to it), and refuses a
  redirect that is not https or that goes past 5 hops. The token is never
  logged, printed, put in an error or written to a file, and is never a
  config key, like the embedding API key. Errors name URLs only through
  `config.RedactURL` (a storage redirect's URL is presigned; its query is
  dropped). `gh auth token` runs with a 5 s timeout, stderr discarded, only
  when neither variable gave a token. Its output is trimmed, and a failure,
  an empty result or one with control characters means "no token", never an
  error. Tests inject the token lookup through `Options`, so no test reads
  the real variables or runs `gh`.
- **Failures.** All are exit 4 (`ExitUnavailable`) and name
  `github://OWNER/REPO` and the tag, never a token. In this order:
  1. `X-RateLimit-Remaining: 0` (on 403 or 429), or 429 with
     `Retry-After`: `download.failed`, saying the API rate limit is reached
     and when it resets;
  2. 401 with a token: `db.unauthorized`, hint `the token is invalid or
     expired`;
  3. 401, 403 or 404 with no token: `db.unauthorized`, hint `set GH_TOKEN,
     or sign in with gh auth login (a private repository needs a token that
     can read it)`;
  4. 403 or 404 with a token: `db.unauthorized`, hint `the token cannot
     read OWNER/REPO (fine-grained tokens need Contents: read; SAML SSO
     needs the token authorised), or the repository has no release db-v1`;
  5. anything else not 200: `download.failed` with the status, as today.

  Rules 2–4 apply to an answer from `{api}`'s origin; a storage host's
  error after a redirect is rule 5 (its token was never sent). A
  rate-limit time that does not read, or is out of range, is not repeated.
- **No source.** With `db.url` empty, `db.no_source`'s hint becomes
  `domainforge config set db.url github://SandwichLabs/domainforge, then
  domainforge db pull (or domainforge db pull --from FILE)`, and every "not
  installed" problem takes the same hint from the seam when `db.url` is
  empty (`schemadb.NotInstalled` gets the configured URL; with one set
  it stays `domainforge db pull`): [project-format.md,
  Hints](project-format.md#hints).
- **Unchanged.** `db.auto_pull` pulls through it on the first schema
  command. `db pull --from` still takes only a file or an http(s) URL.
  `db status` shows `db.url` as written (it holds no secret).

### Publishing a database

`task db:release` publishes a database to the `db-v1` release from your
machine (`scripts/db-release.sh`; GitHub Actions is not used). It is the
only path in use: the R2 bucket tasks (`db:publish`, `data:bucket`,
`data:deploy`, behind `domainforge.sandwichlabs.dev/data`) are dormant
until public distribution, and need Cloudflare secrets a contributor does
not have. It needs
`gh` signed in with write access to the repository, and either
`MODEL=path/to/embeddinggemma-2-Q8_0.gguf` with the embedding server below
serving that model at `embed.url` (it builds), or `FROM=DIR` (a directory
holding `v1/manifest.json` and its `.db.zst` files, such as `./data`: it
publishes those as they are). It:

1. reads the release's `manifest.json` as the base manifest (`gh release
   download`) and keeps a copy in `dist/release-base-<time>/manifest.json`,
   outside the task's work directory (which each run clears); the task
   never deletes it, and every recovery message names it. A missing
   release fails unless `FIRST=1`, which creates it in step 3 (not marked
   latest, so binary releases keep that). A missing manifest on an
   existing release fails, naming the newest kept base to restore, so a
   publish never drops published databases. Only a 404 means missing: any
   other `gh` failure stops the task;
2. with `MODEL`, builds with `tools/dbbuild -base-manifest`, as `db:publish`
   does for the bucket. With `FROM`, the new manifest is FROM's, and it must
   list every database the base lists (same path and SHA-256), or the
   publish stops;
3. checks every entry before changing anything: one the new manifest adds
   over the base must be a local file with the manifest's SHA-256 (even
   when an asset of that name exists), and must not reuse a base entry's
   name with another SHA-256; any other missing asset must be a local file
   with its SHA-256 too. Only then does `FIRST=1` create the release (so a
   failed build or check leaves no empty release; a run that stops between
   creating it and uploading its manifest leaves one to delete by hand).
   It then uploads only the `.db.zst` files the release lacks (`gh release
   upload` without `--clobber` fails on an existing name; it never skips).
   The names are content hashes, so an existing asset holds the same bytes.
   A published file is never replaced or deleted; a rebuilt version's old
   files stay as orphans;
4. downloads `manifest.json` again and stops if it differs from the base
   (another publish ran meanwhile; run again), then uploads the new one
   with `--clobber`. `--clobber` deletes the old asset before uploading,
   so for that moment a pull fails with `db.bad_manifest` and should be
   retried. If the upload fails, the task re-uploads the kept base
   manifest; if that fails too, it prints the `gh release upload` line to
   run by hand, naming the kept copy;
5. checks the result by pulling `--version` of each database the new
   manifest adds (else its latest) into a temporary data directory, with
   `db.url=github://…` (the token is resolved first and passed as
   `GH_TOKEN`: under the scratch `XDG_CONFIG_HOME`, `gh` would not find its
   login). If that pull fails, the new manifest is live: the task prints
   the `gh release upload` line that rolls back to the kept base.

The release is published, not a draft, because clients cannot read a
draft. Running the task is the review.

### Building one yourself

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

- The prompt formats in `internal/embedding` (`QueryFormat`, `DocumentFormat`) are part of the database contract
  and are stored in its meta table. Workers AI must use the same ones.
- The model a database needs (ID, SHA-256, URL, dims) lives in the database's meta table, not the manifest.
- Tests never need the real model: `embeddingtest.Fake` plus `internal/schemaorg/testdata/mini.jsonld` build a fixture
  database. `internal/schemadb/schemadbtest/testdata/checkout-30.1.jsonld` (embedded;
  `schemadbtest.BuildCheckout` builds it) is a subset of the real 30.1 vocabulary (the terms the checkout
  example touches, comments cut to 160 characters), extracted from a built database, for tests that need real
  domains and labels (suggest, `schema.out_of_domain`). Use `embeddingtest.Fake{Dims: 1024}` with it: at 64 dimensions
  word collisions rank noise.
- Schema checks go through `SchemaDB.Lookup`, one batch per validation, which never pulls a database. Never
  use `Show` or `Search` for a check: on the lazy native DB they may auto-pull.

## Easy to get wrong

- No model runtime is linked: embedding goes to an external OpenAI-compatible server (`embed.url`). Linking
  one (Kronk, yzma) pulled in libffi at init and broke the binary on slim and Alpine images; keep
  `CGO_ENABLED=0` and the binary static.
- A server must pass the parity check (`schemadb.ParityMin`: its vectors for three stored terms against the
  stored ones) before its query vectors are used. A failed check is reused for 30 s; an embedder that fails
  mid-session is dropped and checked again. Tests serve `embeddingtest.Fake` over `httptest` so the check passes.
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
- `db.url` is empty by default; point it at the GitHub release (`github://OWNER/REPO`) or a mirror with the
  `<url>/v1/manifest.json` layout. With a URL set and `db.auto_pull` on, an `assets.Manager` built in a test
  reaches the network, so set `DB.URL` explicitly in tests.
- Published database files are named by hash (`schemaorg-<v>-<sha12>.db.zst`) and cached for a year. Never
  overwrite one; `task db:release` (the GitHub release, the one in use) and `task db:publish` (the dormant bucket) merge the live manifest and upload it last.
