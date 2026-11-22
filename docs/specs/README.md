# DomainForge's own protocols in TLA+

Hand-written TLA+ specifications of the protocols the `tla` generation
target cannot express ([generation.md](../generation.md#tla) models one
object's machine or one sequential flow; these are concurrent), checked by
TLC in CI with the generated modules (REQ-038). Each models the code as it
is, one step per `await` or message, and cites the lines it models.

| Spec | Models | Configurations |
|---|---|---|
| [`OpfsProjects.tla`](OpfsProjects.tla) | The browser's OPFS projects across tabs ([playground.md](../playground.md#opfs-and-two-tabs), `web/worker.js`, `web/opfs.js`): Web Locks per name (ifAvailable, the queue), each tab's request queue and its `wait()` callback outside it, create and `claim`, import with its marker, rename (copy, commit, mark old, remove), delete, list's cleanup, open, close, write runs, export through `consistent`, BroadcastChannel records delayed or lost, a tab closing at any step | `OpfsProjects.cfg` (two tabs, two names, every request but writes and exports, one tab closing), `.read.cfg` (one name: a writer and an exporter), `.three.cfg` (three tabs on one name: two queued on the lock; no rename, which needs two names), `.before.cfg` and `.rename.cfg` (the code before V1) |
| [`SessionSwitch.tla`](SessionSwitch.tla) | The TUI's session switch ([tui.md](../tui.md), `internal/tui`): the Update loop, held input and replay, writes and reads on the executor, the poll and snapshot loads, `$EDITOR`, epochs and `stale`, `switchTo` (from an open, and from a new project's init through its `then`) cancelling reads and closing the old files under the old executor's write lock | `SessionSwitch.cfg` (four keys, one switch, one poll), `.before.cfg` |
| [`PageSwitch.tla`](PageSwitch.tla) | The browser's session switch: the page's snapshot load, the worker's FIFO with `expect`, the page's open, and the `wait()` callback closing a read-only tab's project mid-request | `PageSwitch.cfg`, `.before.cfg` |

Each spec states its abstractions in its header (what is atomic, what is
left out); read them before trusting a result. The bounds are small (two or
three tabs, four or five requests, one crash), so a check is bounded, not a
proof.

## Running them

```
task tla:check          # every module: generated (checkout, hostile, differential, spec/) and these
```

`scripts/tla-check.sh` copies `docs/specs/*.tla` and `*.cfg` into a
temporary directory and runs TLC once per `INVARIANT` of each `.cfg` (alone, one
worker; a run stops at its check's first violation, and one that reports
none must have explored its whole state space), and compares the outcome with
`scripts/tla-expect.txt` (`specs/<cfg> holds|violated <name>`). By hand:

```
cd docs/specs
java -cp ../../data/tla/tla2tools.jar tlc2.TLC -metadir /tmp/tlc -config OpfsProjects.cfg OpfsProjects.tla
```

(TLC writes `*_TTrace_*.tla` next to the module on a violation: delete it.)
A `.cfg` lists both what must hold and witnesses (`Witness_*`) that must be
violated, so a spec that reaches nothing shows. A `.before.cfg` keeps the
switches (`FixRelook`, `RemoveOrder`, `FixEditor`, `FixClosed`, `Guard`)
at the code before V1 and lists the invariants it broke: the finding stays
visible, and the switch says what the fix is.

## Keeping them in sync

When you change a protocol, change its spec in the same change: a new
`await` in a worker handler is a new step, a new request a new action, a
new message to the TUI's Update loop needs its epoch (or a reason in
`SessionSwitch.tla` it needs none). Run `task tla:check`; a new violation
is a finding to fix (with a test that reproduces it) or to list in
`tla-expect.txt` with its reason. Never weaken an invariant to make it pass
without saying so there.

## Findings (V1)

Fixed, each with a test:

- **A remove cut short could leave a project with files missing**
  (`NoTornProject`, `RemoveOrder = "any"`). `dfProjects.remove` wrote the
  marker, then removed the directory with one recursive `removeEntry`,
  which takes the entries in the browser's order, the marker possibly
  before `domainforge.yaml`: a browser crash or an I/O error part way left
  a directory that reads as a finished project, opened writable by the next
  tab. Now every other entry goes first and the directory last with the
  marker alone in it (`web/opfs.js`). Test:
  `TestBrowser_ProjectsRemoveMarkerLast` (records the calls: the one that
  takes the marker takes nothing else), `TestBrowser_ProjectsRemoveCutShort`.
- **Rename and consistent reads did not look at the kind again under the
  lock** (`NoTornProject`, `NoUnfinishedRead`, `FixRelook`). A rename (of a
  project this tab has not open), an export of another project and a
  duplicate's source checked `finished()` first and then took the lock; a
  tab that marked the directory (a remove or rename cut short) in between
  left a directory the rename copied as a finished project, or a read of a
  half-removed project. The form's identity check (`sameIdent`) catches
  most of it for a rename, but not the marker, which `stat` leaves out, and
  duplicate and export have none. Now rename looks again under the old lock
  (as `open` already did) and `consistent` under the lock or between its two
  signatures (`web/worker.js`; a walk an entry vanished under is still a
  write in flight, tried again). Like `open`'s, this is hardening: the
  window is two awaits wide and a planted state cannot reach it (the
  handler's own check refuses first), so it has **no test that reproduces
  it**, only the TLA+ trace (`OpfsProjects.rename.cfg`, `.before.cfg`); the
  existing Projects browser cases cover the paths it changed.
- **A held `$EDITOR` key and a switch** (`NoOldResultApplied`,
  `FixEditor`). The editor took no part in the busy rule: a burst held
  behind a write, replayed after it, dispatched `E` and went on to a switch
  before the editor ran; the editor's result (`editorMsg`, which carries no
  epoch) then ran its callback on the new session: `context edit Shipping
  --description … --project rooms`. Now the editor holds input until its
  result (`Model.editing` in `gated`). Test:
  `TestProjects_EditorHeldBeforeASwitch`.
- **Reads of a closed session** (`NoReadAfterClose`, `FixClosed`). The
  snapshot load, the detail and the poll hold no context the switch
  cancels, so one made just before a switch could take the old executor's
  read lock after the old files were closed (its result was dropped by
  epoch). Now the executor closes with its session and runs no read after
  (`executor.close`). Test: `TestProjects_NoReadAfterTheOldSessionCloses`.
- **A snapshot of a project no longer open** (`NoOtherProjectSnapshot`,
  `Guard`). The worker's `wait()` callback closes a read-only tab's project
  that another tab removed while a run is part way, and its status can reach
  the page before the export's reply: `loadOnce` set the snapshot of the
  closed project (a coalesced reload replaced it a moment later). Now
  `loadOnce` drops a reply when the open project changed while it waited
  (`web/session.js`). Test: `TestBrowser_ProjectsLoadAcrossAClose`.

Accepted, listed `violated` in `tla-expect.txt` with the reason:

- `OneCompletePerIdentity`: a tab closing between a rename's commit and the
  old directory's marker, or that marker's write failing, leaves two
  finished projects with the same identities (documented in
  playground.md; `meta.duplicate_id` until a write; delete either). The
  warning for a failed marker now says the old directory is still a project
  (it said "incomplete"). `NoProjectLost` (at least one) holds.
- `RenameNoticed`: a rename's broadcast arriving after the 100 ms a waiting
  tab gives it (or lost with its tab) makes the notice say "removed"
  instead of "renamed to N". Cosmetic; `NoWrongNotice` (never a wrong
  name) holds.
- `NoMidWriteRead`: a read of a project another tab holds is accepted when
  its two signatures agree; a writer paused between two OPFS calls of one
  model write for the whole read (both walks and every file) leaves nothing
  to tell, so the read is of a state part way through that write. The
  writer's calls follow each other in microseconds of Go and the read walks
  the tree three times, so this needs the writer's worker stalled; making it
  impossible needs a write lock every run takes (not done). `NoTornRead` (a
  mix of two states) holds.

Not modelled, so not claimed: Firefox and Safari (the playground is
Chrome-only), two writes with identical paths, sizes and last-modified
times (the signature's resolution), the TUI's schema-database reads (no
lock; `database/sql`'s `Close` lets a query in flight finish), and a switch
that fails to open.

## What the tla target could and could not express (spec/)

`spec/` models the same protocol's lifecycles with the generator
(`Tooling.ProjectDirectory`, `Tooling.ProjectRename`, flows `ImportProject`,
`DuplicateProject`, `DeleteProject`, `RenameProject`), checked in `task
tla:check` from a copy with `gen tla` (spec/ leaves tla off, as the example does: `gen:` is not in the export, so enabling it would break the export, apply round trip; and commits no generated output). It found:
`DeleteProject` can never start (a flow starts its aggregate in the initial
state, `None`, which takes no `RemovalStarted`), the existing
`GenerateOutputs` and `ApplyDocument` flows can never fail (their failures
are prose: no guard can block the step), and a directory's name can cycle
forever as tabs keep closing (`AlwaysTerminates`). What it could not say:
concurrency between tabs, two instances of one aggregate in a flow (a
rename's old and new directory: modelled as a `ProjectRename` aggregate
instead), a flow starting part way through a lifecycle, a crash at any step
(encoded as a `tabOpen` guard on each event), and transitions that change
fields. REQ-039 (draft) asks for these.
