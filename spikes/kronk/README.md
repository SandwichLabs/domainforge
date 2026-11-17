# Kronk spike

Phase 0 question: can DomainForge embed queries in-process, without cgo, on
Linux and macOS, fast enough for `domainforge schema search`?

This is a separate Go module so Kronk's dependency tree (about 95 lines of
go.mod) never reaches the main module or the wasm build. Kronk does not
compile for `GOOS=js`, so phase 1's `internal/embed/kronk` must be `!js`.

## Run it

You need an EmbeddingGemma 2 GGUF file.

```sh
task spike:kronk MODEL=/path/to/embeddinggemma-2.gguf
```

On first run Kronk downloads the llama.cpp libraries it pins into
`.cache/libs`. Results are written to `results-<os>-<arch>.json` and stdout.

To run it on GitHub's Linux and macOS runners instead, dispatch the
**Kronk spike** workflow with the GGUF's download URL (and its SHA-256).

Flags: `-dims` (default 768), `-runs` (default 5), `-query-prefix` and
`-doc-prefix`. The prefixes default to the original EmbeddingGemma format.
EmbeddingGemma 2's format is unverified, so check its model card. Workers AI
must use the same prefixes and dimensions.

## What it records

| Field | Meaning |
|---|---|
| `binary_bytes` | Size of the spike binary. Compare with `dist/domainforge` for the cost of linking Kronk |
| `lib_download_ms`, `init_ms`, `load_ms` | The one-time costs a first semantic search pays |
| `first_query_ms`, `query_p50_ms`, `query_p95_ms` | Per-query embedding latency once loaded |
| `doc_batch_ms` | Embedding the 10-document corpus in one call |
| `rankings` | Top 3 corpus documents per query, as a sanity check, not a quality measure |

## Known so far (16 Nov 2026)

- **Licence:** Kronk is Apache-2.0 (checked in the v1.33.2 module's LICENSE).
- **Builds:** with `CGO_ENABLED=0` for linux/amd64 and darwin/arm64.
- **Binary size:** the spike binary is 70.9 MB stripped, against 14.2 MB for `domainforge`, so linking Kronk adds about 57 MB.
- **glibc 2.43:** Kronk's README says some Linux bundles need glibc 2.43 or newer (Ubuntu 26.04). A read of the source suggests this applies to Malina, its image backend, rather than llama.cpp. The workflow runs on both Ubuntu 24.04 and 26.04 to settle it.
- **Deferred to phase 1:** comparing local and Workers AI rankings needs the shared test queries and the real database.

## Results

Not run yet. Paste each platform's results JSON here.
