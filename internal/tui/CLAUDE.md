# internal/tui

Read [docs/tui.md](../../docs/tui.md) before changing anything here (the keys as users see them are in
[docs/tui-guide.md](../../docs/tui-guide.md)). The rules most often broken:

- Every operation goes through `runOp` (writes) or `readOp` (reads) in `data.go`; the TUI never reads project
  files or `internal/model` itself. A missing read is added to core.
- Never drop or reorder input: while busy, keys, pastes and clicks are held in `keybuf` and replayed. A result's
  callbacks touch only the form or dialog they started from (`m.owned`), and a verb on a result waits for the
  current query's result (`waitResults`).
- Selections are anchored by identity (URI fragment, then name), never by index, across reloads.
- A new `Model` field that belongs to the TUI rather than the project must be copied in `switchTo`; every async
  result carries its `epoch`, every timer goes through `tui.Options.Tick`.
- `View` draws a copy; every model, disk or operation string goes through `oneLine` or `clean`/`wrap`, glyphs
  through `glyphs.text`, and click boxes are recorded where they are drawn. The lifecycle and rule editors are
  shared (`lifecycle_edit.go`, `rules_edit.go`): never fork a second copy.
- No schema read that could auto-pull (search, show, tree, suggest) runs before `db status` says a database is
  installed (`sch.status == dbReady`, through `enterSchema` or `withDB`).
- Archived projects are read-only in one place: `runOp` refuses their writes (`tui.read_only`); never add a
  second check elsewhere, and never a write that bypasses `runOp`. A footer hint whose key writes sets
  `write: true` (the footer dims exactly those); `dimKey` is for keys that do nothing for the selection.
- Read callbacks never call `replay` (the `readMsg` case does, after `adopt`); a new wait goes in its
  workspace's rule in `input.go` (`waitResults`), and `TestWaits_Matrix` must change only on purpose.
- Keys: "custom" is `.`, delete is `d delete` in every footer, and only `esc` goes back after a jump
  (`backWS` in Domain, Flows, Rules; `sch.back` in Schema); `h`/`left` never leave a workspace. No stub bindings: a key
  either works or is unbound.
