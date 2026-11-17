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
  "data": { "version": "v0.1.0", "commit": "abcdef123456", "date": "…", "go_version": "go1.27.3", "platform": "linux/amd64" },
  "problems": [],
  "next": []
}
```

| Field | Type | Rule |
|---|---|---|
| `ok` | bool | `true` when the operation succeeded |
| `data` | object or `null` | The operation's result. `null` exactly when `ok` is `false` |
| `problems` | array, never `null` | Errors when `ok` is false; warnings may accompany a success |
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
| `location` | Optional: a project file path or object reference |
| `hint` | Optional: the exact command that fixes the problem |

Codes in use: `usage`, `internal`, `config.invalid`, `project.not_found`,
`db.unavailable`, `schema.search.empty_query`, `schema.search.bad_limit`,
`schema.search.bad_mode`.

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

Tools today: `version`, `schema_search`.
