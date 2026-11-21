# web/

Read [docs/playground.md](../docs/playground.md) before changing anything here (the page as users see it is in
[docs/playground-guide.md](../docs/playground-guide.md)). The rules most often broken:

- Every write goes through the session's `write` and its `blocked()` (read-only, busy, the project loads).
  While busy, input the workspace would handle is ignored and counted, never queued.
- Every action captures its target by identity (`pick`: fragment, kind and name) when invoked and re-resolves
  it when it fires; gone or ambiguous is refused with nothing sent.
- Model text reaches the DOM only through `textContent` (`h`, `put`, `fill`, `oneLine`, `clean`); lookups keyed
  by model data are `Map`s.
- Command lines are never tokenized in JS: the worker splits with `cliform.Split`, and every CLI form shown is
  `cliOf(cmd(...))`.
- `;` focuses the command bar, `:` opens the palette and `!` the problems list in every workspace: check
  every workspace's keys before binding any of them.
- What the workspaces share is `workspace.js`'s frame (toast, toolbar, keys, busy rule, help, palette) and
  one action record (`act`); a workspace changes only its hooks. Domain's modules (`domain*.js`,
  `problems.js`) share one host `D` and call it late (`via`). A new module goes in `web.go`'s embed line,
  or the page fails to load (`TestFS_EmbedsEveryServedFile` checks); this file is not embedded.
