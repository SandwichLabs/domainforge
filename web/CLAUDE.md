# web/

Read [docs/playground.md](../docs/playground.md) before changing anything here (the page as users see it is in
[docs/playground-guide.md](../docs/playground-guide.md)). The rules most often broken:

- Every write goes through the session's `write` and its `blocked()` (read-only, busy, the project loads).
  While busy, input the workspace would handle is ignored and counted, never queued.
- The project verbs (Projects workspace, header picker) are one flow each in `projects.js`, gated by its
  `switching()` and run as a switch span, never through `blocked()` (they work with no project or read-only);
  only Settings' `project edit` is a session `write`. Another project is never locked or loaded to show it.
- Every action captures its target by identity (`pick`: fragment, kind and name) when invoked and re-resolves
  it when it fires; gone or ambiguous is refused with nothing sent.
- Model text reaches the DOM only through `textContent` (`h`, `put`, `fill`, `oneLine`, `clean`); lookups keyed
  by model data are `Map`s.
- Command lines are never tokenized in JS: the worker splits with `cliform.Split`, and every CLI form shown is
  `cliOf(cmd(...))`.
- `;` focuses the command bar, `:` opens the palette and `!` the problems list in every workspace: check
  every workspace's keys before binding any of them.
- What the workspaces share is `workspace.js`'s frame (toast, toolbar, keys, busy rule, help, palette, the
  write gate `refused`/`gated`) and one action record (`act`); a workspace changes only its hooks. A Simplified
  view (`*-simple.js`) reaches its workspace only through its host (`layout.js`'s contract, `needs`). Go's caps
  come from `limits.js` (`bridge.Limits`, read at use time), never a module constant. Domain's modules (`domain*.js`,
  `problems.js`) share one host `D` and call it late (`via`, checked by `viaCheck` once `D` is assembled). A new module goes in `web.go`'s embed line,
  or the page fails to load (`TestFS_EmbedsEveryServedFile` checks); this file is not embedded.
- The lifecycle and rule editors are shared (`lifecycle.js`, `rules-edit.js`): Domain, Flows and Rules call them,
  never a copy. A write aimed at an element without a stable identity (a test case, a failure named by its number,
  a source by its position, a field named by name in `schema map --field`) passes the session write's `shown` (the
  stamp of the snapshot it was drawn from: `page.changed_since_shown`, and the snapshot reloads); one aimed at an
  element with an identity names it by its meta URI (`df://…#ULID`) or another identity core resolves, never a bare
  name, and sends none.
