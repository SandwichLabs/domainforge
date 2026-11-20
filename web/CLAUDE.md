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
- `;` focuses the command bar and `:` opens the palette in every workspace: check every workspace's keys
  before binding either. This file is not embedded (`web.go` lists the page's files).
