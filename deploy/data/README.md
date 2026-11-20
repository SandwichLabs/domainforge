# domainforge-data

A Worker that serves the schema database bucket at
`https://domainforge.sandwichlabs.dev/data/`, the intended `db.url` (the
default is empty until the distribution pass; set it to use the bucket).
The host's root stays free for the browser playground.

| Path | Cache |
|---|---|
| `/data/v1/manifest.json` | 60 s in clients, never in the edge cache, so a new release shows within a minute |
| `/data/v1/schemaorg-<version>-<sha12>.db.zst` | one year, immutable: the name is the content's hash |

Objects live in the R2 bucket `domainforge-data` under `v1/`.

## Setup (once)

Needs a token with these permissions (in `.env` as `CLOUDFLARE_TOKEN`,
with `CLOUDFLARE_ACCOUNT_ID`):

- Account: Workers R2 Storage Edit, Workers Scripts Edit
- Zone `sandwichlabs.dev`: Workers Routes Edit, Zone Read

The zone must be in the same account. Then:

```sh
task data:bucket   # create the R2 bucket
task data:deploy   # deploy this Worker and its route
```

The route needs a proxied DNS record for `domainforge.sandwichlabs.dev`
(an `AAAA` to `100::` is the usual placeholder until the playground exists).

## Publishing a database

```sh
task db:publish MODEL=path/to/embeddinggemma-2-Q8_0.gguf
```

It merges with the live manifest, uploads the `.zst`, then the manifest last,
so clients never see a manifest naming a file that is not there yet.
