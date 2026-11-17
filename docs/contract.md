# CLI and MCP contract

This is the stable contract agents and scripts depend on. `internal/contract`
implements it; change the two together, and treat any change here as a
breaking change unless it only adds fields.

## Output

`--json` (an alias for `-o json`), `-o yaml`, or `DOMAINFORGE_OUTPUT=json`
selects machine output. Every command then writes exactly one envelope to
stdout. Logs and progress always go to stderr.

```json
{
  "ok": true,
  "data": { "version": "v0.1.0", "commit": "abcdef123456", "date": "…", "go_version": "go1.27.4", "platform": "linux/amd64" },
  "problems": [],
  "next": []
}
```

| Field | Type | Rule |
|---|---|---|
| `ok` | bool | `true` when the operation succeeded |
| `data` | object or `null` | The operation's result. `null` exactly when `ok` is `false` |
| `problems` | array, never `null` | Errors when `ok` is false; warnings may accompany a success. A write (`apply`, `fmt`) that succeeds may also carry semantic model errors: see [project-format.md](project-format.md#validate) |
| `next` | array of strings, never `null` | Likely follow-up commands, e.g. `domainforge schema show schema:Order` |

Errors that happen before an operation runs (an unknown command, a bad flag)
still produce an envelope when machine output was requested on the command
line or in the environment.

In text mode (the default) `data` is printed for humans on stdout and
problems on stderr; `--quiet` hides warnings but never errors.

## Problems

```json
{ "code": "db.unavailable", "severity": "error",
  "message": "the schema.org database is not installed",
  "location": "contexts/ordering/objects/order.yaml",
  "hint": "domainforge db pull" }
```

| Field | Rule |
|---|---|
| `code` | Stable, dot-separated, lower snake case. Agents branch on this, never on `message` |
| `severity` | `error`, `warning` or `info` |
| `message` | Human-readable; may change between releases |
| `location` | Optional: a project file path, with `:line` when known, then the element in parentheses: `contexts/ordering/objects/order.yaml:10 (Order.customer)` |
| `hint` | Optional: the exact command that fixes the problem |
| `uri` | Optional: the meta URI of the model element the problem is about (`df://com.example.checkout/ordering/Order#01JD…`); its fragment finds the element whatever its file and line are now |

Codes in use:

| Area | Codes |
|---|---|
| General | `usage`, `internal`, `config.invalid`, `project.not_found`, `project.unavailable` (no project storage on this platform), `offline`, `file.not_found` (exit 3), `file.unreadable` (exit 4): a file named by `-f` |
| Schema | `schema.bad_id`, `schema.not_found`, `schema.search.empty_query`, `schema.search.bad_limit`, `schema.search.bad_mode`, `schema.tree.bad_depth` |
| Search warnings | `search.semantic_disabled`: hybrid search fell back to keyword; `hint` says how to fix it |
| Database | `db.unavailable`, `db.no_source`, `db.invalid`, `db.bad_manifest`, `db.version_not_found` |
| Embedding | `embed.unavailable` (no server, or it failed), `embed.model_mismatch` (its vectors fail the parity check), `embed.bad_url` (embed.url is not an http(s) URL, or a key would go over plain http to another host) |
| Downloads | `download.failed`, `download.checksum` |
| Project model | `model.*`, `ddd.*`, `glossary.*`, `req.*`, `meta.*` and `apply.*`, plus `project.unreadable` and `project.write_failed`: listed in [project-format.md](project-format.md#validate) |
| init | `project.exists` (exit 5), `init.bad_name`, `init.bad_template`, `init.bad_namespace`, `init.bad_version` (exit 2), `init.default_namespace` (info) |
| apply | `apply.no_document`, `apply.too_large` (exit 2), `apply.not_in_document` and `apply.id_in_use` (warnings) |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | The model has validation errors |
| 2 | Usage error: unknown command, bad flag or argument, invalid config value |
| 3 | Not found: project, object or schema term |
| 4 | The schema database or the embedding model is unavailable |
| 5 | Conflict with existing state |
| 70 | Internal error: a bug in DomainForge. Outside the 0–5 domain codes; report it |

## MCP

`domainforge mcp` serves the same operations over stdio. Each tool's structured
content is the same envelope the CLI prints with `--json`, and the tool result
has `isError: true` exactly when `ok` is false. A parity test
(`internal/cli/parity_test.go`) runs every case through both and compares the
JSON.

One gap: when the MCP SDK rejects arguments before DomainForge sees them (a
missing required argument, an unknown property), the tool result is a
plain-text error with no envelope.

Tools today: `version`, `schema_search`, `schema_show`, `schema_tree`,
`db_status`, `db_pull`, `model_status`, `model_pull`, `project_init`,
`validate`, `model_get` (CLI `export`), `model_apply` (CLI `apply`) and
`model_fmt` (CLI `fmt`).

An input the CLI reads from a file is a string argument over MCP: `apply
-f FILE` (or `-f -` for stdin) is `model_apply` with the file's text in
`document`. Paths are the CLI's business; MCP clients never pass one.

## Schema search

`schema search` fuses two ranked lists with weighted reciprocal rank fusion
(k = 60; semantic weight 1, keyword 0.1):

- **keyword:** FTS5 over labels (also split into words), and descriptions;
- **semantic:** the query embedded locally and compared with every term's
  stored vector.

A term whose label equals the query, ignoring case and spaces ("postal
address" is `schema:PostalAddress`), is placed first with score 1 and signal
`exact`, in every mode.

`score` is scaled to (0, 1]: 1 means ranked first by every search that ran.
`signals` lists why the term matched: `exact`, `keyword`, `semantic`. `mode` is the mode actually
used: hybrid falls back to `keyword` with a `search.semantic_disabled`
warning when the model is missing or does not match the database. Asking
for `--mode semantic` then fails with exit 4 instead.

The weights come from ten queries in `internal/schemadb/eval_test.go` (run
it against a real database and model). Top-3 accuracy: hybrid 9/10,
semantic 9/10, keyword 6/10; an even fusion scored 6/10. Ten queries is a
smoke test, not a tuning set; the plan's labelled set replaces it.
