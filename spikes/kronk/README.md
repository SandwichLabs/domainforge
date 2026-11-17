# Kronk spike

Phase 0 question: can DomainForge embed queries in-process, without cgo, on
Linux and macOS, fast enough for `domainforge schema search`?

This is a separate Go module so Kronk's dependency tree (about 95 lines of
go.mod) never reaches the main module or the wasm build. Kronk does not
compile for `GOOS=js`, so phase 1's `internal/embed/kronk` must be `!js`.

## Run it

You need an EmbeddingGemma 2 GGUF file. The official llama.cpp conversion is
[`ggml-org/embeddinggemma-2-GGUF`](https://huggingface.co/ggml-org/embeddinggemma-2-GGUF);
text search needs only `embeddinggemma-2-Q8_0.gguf` (310 MB, SHA-256
`2188ac1deca4b77dffefd603c2776a9d76d9d74ec01841392982ebb840b09135`), not the
`mmproj-*` vision and audio files.

```sh
task spike:kronk MODEL=/path/to/embeddinggemma-2.gguf
```

On first run Kronk downloads the llama.cpp libraries it pins into
`.cache/libs`. Results are written to `results-<os>-<arch>.json` and stdout.

To run it on GitHub's Linux and macOS runners instead, dispatch the
**Kronk spike** workflow with the GGUF's download URL (and its SHA-256).

Flags: `-dims` (default 768), `-runs` (default 5), `-query-prefix` and
`-doc-prefix`. The defaults are the `SearchQuery` and `Document` prompts from
the EmbeddingGemma 2 model card (`task: search result | query: ` and
`title: none | text: `). Workers AI must use the same prefixes and dimensions.
Set `KRONK_PROCESSOR=cpu` to stop Kronk choosing a GPU bundle.

## What it records

| Field | Meaning |
|---|---|
| `binary_bytes` | Size of the spike binary. Compare with `dist/domainforge` for the cost of linking Kronk |
| `lib_download_ms`, `init_ms`, `load_ms` | The one-time costs a first semantic search pays |
| `first_query_ms`, `query_p50_ms`, `query_p95_ms` | Per-query embedding latency once loaded |
| `doc_batch_ms` | Embedding the 10-document corpus in one call |
| `rankings` | Top 3 corpus documents per query, as a sanity check, not a quality measure |

## Findings (16 Nov 2026)

- **Licence:** Kronk is Apache-2.0 (checked in the v1.33.2 module's LICENSE).
- **Builds:** with `CGO_ENABLED=0` for linux/amd64 and darwin/arm64.
- **Binary size:** the spike binary is 49.1 MB stripped, against 9.6 MB for `dist/domainforge`, so linking Kronk adds about 40 MB. (Unstripped, they are 70.7 MB and 14.1 MB.)
- **glibc 2.43:** Kronk's README says some Linux bundles need glibc 2.43 or newer (Ubuntu 26.04). A read of the source suggests this applies to Malina, its image backend, rather than llama.cpp. The workflow runs on both Ubuntu 24.04 and 26.04 to settle it.
- **Deferred to phase 1:** comparing local and Workers AI rankings needs the shared test queries and the real database.

## Results

Model `embeddinggemma-2-Q8_0.gguf`, 768 dimensions, 5 runs of 6 queries, Kronk
v1.33.2 with llama.cpp b12283.

| Platform | Backend | Libs download | Init + load | First query | Query p50 / p95 | 10-doc batch |
|---|---|---|---|---|---|---|
| linux/amd64, Fedora (glibc 2.43), Ryzen AI Max+ 395 | ROCm (auto-detected) | 1.2 GB, 17.0 s | 0.91 s | 17 ms | 5.3 / 11.5 ms | 141 ms |
| same machine, `KRONK_PROCESSOR=cpu` | CPU | 23 MB (57 MB unpacked), 3.3 s | 0.59 s | 8 ms | 20.6 / 22.3 ms | 174 ms |
| linux/amd64, Ubuntu 24.04, GitHub runner (glibc 2.39) | CPU | 23 MB, 1.4 s | 1.5 s | 87 ms | 88 / 93 ms | 1.3 s |
| linux/amd64, Ubuntu 26.04 container, GitHub runner | CPU | 23 MB, 1.3 s | failed without `libgomp1` installed | | | |
| same, with `libgomp1` | CPU | | 1.5 s | 89 ms | 127 / 143 ms | 1.4 s |
| darwin/arm64, macOS 15, GitHub runner | Metal (auto-detected) | 1.4 s | 24.3 s | 7.8 s | 7.8 / 8.6 s | 77 s |
| darwin/arm64, macOS 15, GitHub runner | CPU | 1.3 s | 23.4 s | 8.1 s | 7.6 / 8.4 s | 77 s |
| same, second run | CPU | | 27.8 s | 6.3 s | 7.5 / 8.9 s | 76 s |

Rankings were identical on every platform and backend that ran. Top hit was right for 5 of 6
queries: "the company that sells the goods" ranked `schema:Product` above
`schema:Organization`, which the corpus's one-line descriptions make plausible.

**What this means for phase 1**

- **glibc 2.43 is not needed** for the CPU bundle: it runs on Ubuntu 24.04
  (glibc 2.39).
- **libgomp is needed.** The CPU bundle links the OpenMP runtime
  (`libgomp.so.1`). Desktop Linux installs usually have it; minimal
  containers do not. DomainForge should name the package (`libgomp1`) when
  the library fails to load.
- **macOS latency is an open risk.** It ran on both backends, three times,
  with correct rankings, but took 6–9 s a query and over 20 s to initialise,
  against 70–130 ms on the 2-core Linux runners. The virtualised runner is a
  likely cause but this is unproven: run `task spike:kronk` on a real Mac
  before relying on semantic search there.

- In-process embedding works without cgo, and a query costs about 20 ms on CPU,
  so semantic search adds little to a CLI call once the model is loaded.
- Kronk's auto-detection picked a 1.2 GB ROCm bundle (5 ms a query) over the
  23 MB CPU bundle (21 ms a query, 57 MB unpacked). The plan says to use
  acceleration when available, and `embed.device` defaults to `auto`.
  Recommendation, not yet decided: default to `cpu` and make GPU opt-in, since
  16 ms a query is not worth a gigabyte for a 310 MB model.
- First semantic search pays a one-time 23 MB library and 310 MB model download.
  `domainforge embed pull` (or `db pull`) should do both up front.
