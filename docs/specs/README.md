# DomainForge's own protocols in TLA+

Hand-written TLA+ specifications of the protocols the `tla` generation
target cannot express ([tla.md](../tla.md) models one
object's machine or one sequential flow; these are concurrent), checked by
TLC in CI with the generated modules (REQ-038). Each models the code as it
is, one step per `await` or message, and cites the lines it models.

| Spec | Models | Configurations |
|---|---|---|
| [`OpfsProjects.tla`](OpfsProjects.tla) | The browser's OPFS projects across tabs ([playground.md](../playground.md#opfs-and-two-tabs), `web/worker.js` with its lock, open and claim protocol in `web/worker-lock.js`, `web/opfs.js`): Web Locks per name (ifAvailable, the queue), each tab's request queue and its `wait()` callback outside it, create and `claim`, import with its marker, rename (copy, commit, mark old, remove), delete, list's cleanup, open, close, write runs, export through `consistent`, BroadcastChannel records delayed or lost, a tab closing at any step | `OpfsProjects.cfg` (two tabs, two names, every request but writes and exports, one tab closing, a delete's remove failing), `.read.cfg` (one name: a writer and an exporter), `.three.cfg` (three tabs on one name: two queued on the lock; no rename, which needs two names), `.notice.cfg` (a name renamed, made again and removed, with five requests), `.removefail.cfg` (a delete's remove throwing part way); the code before V1 or its review: `.before.cfg`, `.rename.cfg`, `.readbefore.cfg`, `.noticebefore.cfg`, `.noticeid.cfg` |
| [`SessionSwitch.tla`](SessionSwitch.tla) | The TUI's session switch ([tui.md](../tui.md), `internal/tui`): the Update loop, held input and replay, writes and reads on the executor, the poll and snapshot loads, `$EDITOR`, epochs and `stale`, `switchTo` (from an open, and from a new project's init through its `then`) cancelling reads and closing the old files under the old executor's write lock | `SessionSwitch.cfg` (four keys, one switch, one poll; `$EDITOR` on text and on a file), `.before.cfg` |
| [`PageSwitch.tla`](PageSwitch.tla) | The browser's session switch: the page's snapshot load, the worker's FIFO with `expect`, the page's open, the `wait()` callback closing a read-only tab's project mid-request, and a disk project's stamp check (asked, answered outside the FIFO, reloading) | `PageSwitch.cfg`, `.before.cfg` (V1's loadOnce guard off, no stamp check), `.stampbefore.cfg` (the stamp check without its guard) |
| [`DiskProjects.tla`](DiskProjects.tla) | Disk projects ([playground.md](../playground.md#disk-projects), REQ-053), written with the design before the code; it cites the code's names (`filesapi`'s handlers and `lease.go`, `store.HTTPBackend`), not lines: two tabs (or two browsers: no Web Lock between them) running commands over `/api/files` (Load with the conditional tree, `begin`, temp write, rename over the target, `end`), the server's mutex per call, the write lease and its expiry, an external writer (the CLI, an editor) with no lock | `DiskProjects.cfg` (two tabs, two commands each, one external write, one expiry: the design), `.before.cfg` (the plan before Revision 1: a rename's precondition on its source only, a mutex per call and no lease), `.cachebefore.cfg` (the kept tree patched with its own writes under an old stamp) |

Each spec states its abstractions in its header (what is atomic, what is
left out); read them before trusting a result. The bounds are small (two or
three tabs, four or five requests, one crash), so a check is bounded, not a
proof.

- [Running them](#running-them)
- [Keeping them in sync](#keeping-them-in-sync)
- [What the tla target could and could not express (spec/)](#what-the-tla-target-could-and-could-not-express-spec)
- [Findings (OPFS projects)](#findings-opfs-projects)
- [Findings (disk projects, before the code)](#findings-disk-projects-before-the-code)
- [Findings (the page's stamp check)](#findings-the-pages-stamp-check)

## Running them

```
task tla:check          # every module: generated (checkout, hostile, condo, effects, locks, locks3, differential, spec/) and these
TLA_SCOPE=H task tla:check        # these alone, through TLC
TLA_SCOPE=H task tla:check:both   # these through TLC and the Go checker (CI's step for them)
TLA_SCOPE=H task tla:check:go     # these through the Go checker alone: no Java
TLA_SCOPE=auto task tla:check     # these only when the change touches them or what they model
```

`TLA_SCOPE=auto` (and `scripts/gate.sh full`'s `tla-h-opfs` and `tla-h-rest`) decides by the
files in `hPaths` in `tools/tlarun/scope.go`: these specs, the files they
cite, the Go checker and the script. A spec that starts modelling another
file adds it there (tla-checking.md, *Jobs and scopes*).

The Go checker (`internal/tlacheck`, issue #50) covers them since its phase
2: every run of them (`scripts/tla-expect.txt` lists each) agrees with TLC on its verdict, its whole state
space's count and its violated invariants' depth, with every core on every
run (its counts do not depend on the workers), in about half TLC's wall
clock on 32 cores ([archive/tla-checker-build.md](../archive/tla-checker-build.md)). Its small runs
are also in `go test` (`TestCheck_SmallHandWrittenSpecsAgreeWithTLC`), and
it parses and resolves every one (`TestLoad_HandWrittenSpecs`), so a
construct a new spec takes from outside its subset (tla-checking.md, *The Go
checker*) shows in `go test`.

The playground's `gen check` (tla-checking.md, *Checking the TLA+*) adds no
step to `OpfsProjects.tla`: it is a read-only run in the worker's queue
like `validate`, reading the project once as any command does. A long one
yields to the worker's event loop about every 50 ms
(`tlacheck.Options.Yield`), so a lock callback, a broadcast or a cancel is
handled during it, as between any two of the spec's steps; a write queued
behind it cancels it first (`web/generate.js`).

`scripts/tla-check.sh` copies `docs/specs/*.tla` and `*.cfg` into a
temporary directory and runs TLC once per `INVARIANT` of each `.cfg`, alone
(a check listed as holding on every core, since a whole state space's size
does not depend on the workers; one listed violated on one worker, as are
all the generated modules: where a run stops depends on them). A run stops
at its check's first violation, and one that reports none must have
explored its whole state space; a run that stops on any other check fails,
as does a check line the script does not read (its self-test,
`scripts/testdata/tla/Vac*`, runs first). The outcome is compared with
`scripts/tla-expect.txt` (`specs/<cfg> holds <name> states=N`, `specs/<cfg>
violated <name> states=N depth=D`): the verdict and TLC's distinct-state
count must both match, and a violation's trace length (generation.md,
*Running TLC*, says what each number is). By hand:

```
cd docs/specs
JAR=~/.cache/domainforge-tla/fdffef247f563ef6edbfd44958d2a82db79e7564e07cb673262d896353fa6713/tla2tools.jar  # the one task tla:check uses (Linux)
java -cp "$JAR" tlc2.TLC -metadir /tmp/tlc -config OpfsProjects.cfg OpfsProjects.tla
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
`tla-expect.txt` with its reason. A change to a spec changes its counts:
`TLA_SCOPE=H task tla:update` writes the new ones into the file, comments kept (a new or flipped check needs its reason in `TLA_REASONS`; [Updating the expect file](../tla-checking.md#updating-the-expect-file)). Never weaken an invariant to make it pass
without saying so there.

## What the tla target could and could not express (spec/)

`spec/` models the same protocol's lifecycles with the generator
(`Tooling.ProjectDirectory`, `Tooling.ProjectRename`, flows `ImportProject`,
`DuplicateProject`, `DeleteProject`, `RenameProject`), checked in `task
tla:check` from a copy with `gen tla` (spec/ leaves tla off, as the example
does: `gen:` is not in the export, so enabling it would break the export,
apply round trip; and commits no generated output). It found:
`DeleteProject` can never start (a flow starts its aggregate in the initial
state, `None`, which takes no `RemovalStarted`), the existing
`GenerateOutputs` and `ApplyDocument` flows can never fail (their failures
are prose: no guard can block the step), and a directory's name can cycle
forever as tabs keep closing. Since the review the machine has the plain
create (`Claimed -> Complete` on `InitWritten`), an empty directory is
`Incomplete` throughout, and `Removed` returns to `None` (names are reused),
so it has no terminal state and no `AlwaysTerminates`. What it could not say:
concurrency between tabs, two instances of one aggregate in a flow (a
rename's old and new directory: modelled as a `ProjectRename` aggregate
instead), a flow starting part way through a lifecycle, a crash at any step
(encoded as a `tabOpen` guard on each event), and transitions that change
fields. REQ-039 (draft) asks for these. Since REQ-039 and REQ-044 the generator says most of them: two tabs
are two interleaved runs (`runs: 2`) on shared instances, and a tab's
Web Lock is a step's `holds` (taken `ifAvailable`, refused when another
run holds it, let go at the run's end, a closing tab releasing only its
own): `RenameProject` and `DeleteProject` never get stuck at two tabs.
What stays this spec's alone: the queued `wait()`, a tab that already
holds its project's lock before a rename, two tabs claiming one new name,
and the old marker's failed write (`MarkCanFail`).

---

The rest of this page is what each spec found: the bug, the switch in its
`.before`-style configuration that keeps the finding visible, and the fix.

## Findings (OPFS projects)

Fixed, each with a test (the browser tests that need an interleaving hold
the worker between two awaits with its test pauses: `worker.js` `testPause`,
on only in a worker started with `?dftest`, `projects_pauses_browser_test.go`):

- **A remove cut short could leave a project with files missing**
  (`NoTornProject`, `RemoveOrder = "any"`). `dfProjects.remove` wrote the
  marker, then removed the directory with one recursive `removeEntry`,
  which takes the entries in the browser's order, the marker possibly
  before `domainforge.yaml`: a browser crash or an I/O error part way left
  a directory that reads as a finished project, opened writable by the next
  tab. Now every other entry goes first, then the marker alone, then the
  empty directory, neither of the last two recursive (`web/opfs.js`). Test:
  `TestBrowser_ProjectsRemoveMarkerLast` (records the calls: nothing of the
  project goes with or after the marker). `TestBrowser_ProjectsRemoveCutShort`
  (a held file stops the remove) passes on the old code too: the pinned
  Chrome refuses a recursive remove of a directory holding an open stream
  up front, so it cannot observe the order; only a crash or an I/O error
  can.
- **Rename and consistent reads did not look at the kind again under the
  lock** (`NoTornProject`, `NoUnfinishedRead`, `NoRenameOfMarked`,
  `FixRelook`). A rename of a project this tab has not open, an export of
  another project and a duplicate's source checked `finished()` first and
  then took the lock; a tab that marked the directory (a remove or rename cut
  short) in between left a directory the rename copied as a finished
  project, or a read of a half-removed one. The form's identity check
  (`sameIdent`, modelled since the review) catches a cut that removed files
  from a rename, but not a marker-only one (the marker is left out of
  `stat`), so the rename copied a directory being removed; duplicate and
  export have no identity check. Now rename looks again under the old lock
  (as `open` did) and `consistent` under the lock or between its two
  signatures (a walk an entry vanished under is still a write in flight).
  Tests: `TestBrowser_ProjectsDuplicateOfSourceRemovedUnderCheck` (the lock
  path), `…UnderSignature` (another lock holder: the page),
  `TestBrowser_ProjectsRenameOfDirectoryMarkedUnderCheck` (marker only); each
  fails with its look removed.
- **A read of a write paused part way** (`NoMidWriteRead`, `FixSentinel`).
  A read of a project another tab holds counted when its two signatures
  agreed, so a writer paused between two OPFS calls of one write, for the
  whole read, was invisible. Now a write run of the lock holder puts
  `.domainforge-writing` at the project's root before its first OPFS write
  and removes it after the run (`opfs.js` `writingMark`, `worker.js` run);
  `consistent` tries again while either signature holds it; a crashed run's
  is swept by the next lock holder (`sweep`) or by `list` when no tab holds
  the lock; walks, listings, copies and identities leave it out. Test:
  `TestBrowser_ProjectsDuplicateDuringAPausedWrite` (a duplicate during a
  context rename held after its first write is refused, never a mixed copy;
  after it, one state).
- **A wrong "renamed to" notice** (`NoWrongNotice`, `FixNames`,
  `FixNoticeId`). Modelling the `names` defence (a name that is a project
  again drops its rename record, `worker-lock.js`'s `projectsChannel.onmessage` and `announce`) showed it is not
  enough: a channel gives no time bound, so the rename broadcast of an
  earlier project named p can reach a waiting tab after it opened the new p,
  and the notice named the old rename. Now a record carries the hash of the
  renamed project's `domainforge.yaml` and a waiting tab uses it only when it
  is the hash of what it opened. Test: `TestBrowser_ProjectsLateRenameRecord`.
  (`.noticebefore.cfg` drops both defences, `.noticeid.cfg` the hash.)
- **A failed remove of the open project left the tab writable on a marked
  directory** (`WritableOnlyOnProjects`, `FixRemoveOpen`). Now a remove that
  throws part way closes the project when it is no finished project any more
  (Projects lists it as incomplete). Test:
  `TestBrowser_ProjectsRemoveOfOpenProjectCutShort`.
- **A held `$EDITOR` key and a switch** (`NoOldResultApplied`,
  `FixEditor`). The editor took no part in the busy rule: a burst held
  behind a write, replayed after it, dispatched `E` and went on to a switch
  before the editor ran; the editor's result (`editorMsg`, which carried no
  epoch) then ran its callback on the new session: `context edit Shipping
  --description … --project rooms`. Now the editor holds input until its
  result (`Model.editing` in `gated`), and `editorMsg` carries its epoch (a
  stale one only cleans up). Tests: `TestProjects_EditorHeldBeforeASwitch`,
  `TestEditorResultOfAnOldSessionOnlyCleansUp`.
- **Keys behind `$EDITOR` on a file replayed before its reload**
  (`KeysSeeTheEditorsFile`). The Source tab's `E` writes the file itself;
  held keys replayed when the editor returned, on the snapshot from before
  the edit. Now they wait for the reload too (`Model.editLoad`, not
  `reloadW`: that reload is not of our own write, so the undo stack's
  outside-change check still runs on it). Test:
  `TestEditorFileHoldsInputUntilItsReload`.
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
  `loadOnce` drops a reply when the open project changed while it waited,
  or the session reset (`reset` bumps `S.gen`, so p, q, then p again drops
  it too; `web/session.js`). Test: `TestBrowser_ProjectsLoadAcrossAClose`.
- **`tla:check` could record a vacuous "holds"**: a one-check copy of a
  `.cfg` kept check lines the split did not read (`INVARIANTS A B`), and a
  run stopped on one of those read as the check holding. Now `tlc()` gets
  the check's name and fails on a violation of any other, and `checks_of`
  refuses check lines it does not read; the script tests both on
  `scripts/testdata/tla/Vac*` before anything else.

Accepted, listed `violated` in `tla-expect.txt` with the reason:

- `OneCompletePerIdentity`: a tab closing between a rename's commit and the
  old directory's marker, or that marker's write failing, leaves two
  finished projects with the same identities. They are two projects, each
  validated on its own, so nothing reports it (no `meta.duplicate_id`: that
  is two elements in one project); `project duplicate` gives a copy new
  identities, or delete either. The warning for a failed marker says the old
  directory is still a project. `NoProjectLost` (at least one) holds.
- `RenameNoticed`: a rename's broadcast arriving after the 100 ms a waiting
  tab gives it (or lost with its tab), or a `domainforge.yaml` written
  between that tab's open and the rename, makes the notice say "removed"
  instead of "renamed to N". Cosmetic; `NoWrongNotice` (never a wrong name)
  holds.

Not modelled, so not claimed: Firefox and Safari (the playground is
Chrome-only), two writes with identical paths, sizes and last-modified
times (the signature's resolution), the TUI's schema-database reads (no
lock; `database/sql`'s `Close` lets a query in flight finish), a switch
that fails to open, and the assumptions each spec's header lists (in
OpfsProjects: no OPFS call outlives its lock, init's write is one step, a
lock is let go at once).

## Findings (disk projects, before the code)

`DiskProjects.tla` was written with the design (REQ-053), before the code, so
its findings changed the design, not code; each switch is kept at the
rejected design in a `.before`-style `.cfg`:

- **A lost update** (`NoLostUpdate`, `FixTarget`). With a rename checking
  only its source (the command's temp file), a write by the CLI or another
  tab to the target between the command's Load and its rename was replaced
  unseen. The lease alone does not fix it (the CLI takes no lease: a write
  after `begin` is lost the same way); a rename now names the target's hash
  from Load, or its absence.
- **A torn read** (`NoTornRead`, `FixLease`). With the server's mutex held
  per call, another tab's Load (or an export) between a command's two
  renames read one file of its write and not the other. Target
  preconditions alone do not fix it; the lease, which `tree` and `stamp`
  wait for, does.
- **A stale 304** (`LoadSeesDisk`, `FixCache`). A backend that patched its
  own writes into the tree it kept, under the stamp it had (or one `end`
  returned), got a 304 for a tree without an outside write made during its
  lease, or undone to the old stamp's contents. A write of its own now
  drops the kept tree.

Not modelled, so not claimed: a writer outside serve landing between a
call's check and its syscall, a walk against the CLI's multi-file writes
(neither is atomic natively either), Web Locks (the page's convenience
only), links and case folding (store tests), and the page's stamp poll
(modelled in `PageSwitch.tla` with the page's code: below).

## Findings (the page's stamp check)

`PageSwitch.tla` gained the disk project's stamp check with the page's
code: the page asks for the open project's stamp, the worker answers
outside its queue (a fetch, so the reply can overtake or trail any queued
reply or status), and the page reloads and says "changed on disk;
reloaded" (every reply modelled as a change, the worst case).

- **A notice for the wrong project** (`NoStampOfOtherProject`,
  `StampGuard`). Without a guard, a reply asked for p that lands after a
  switch to q, or after the `wait()` callback closed p, reloads and
  notices what is open then (`PageSwitch.stampbefore.cfg`, depth 6).
  Designed out before the code: `checkDisk` drops a reply whose project
  is no longer open or whose snapshot moved on (`S.gen`), and a newer ask
  replaces an older one. Test:
  `TestBrowser_DiskStampReload` (the reply held in the worker at
  `stamp.reply` while another project opens: dropped, no reload, no
  notice). `NoOtherProjectSnapshot` and `Agree` still hold with the
  stamp's reloads among the others.

Not modelled: the stamps' values (the check that a reply equals the
snapshot's, and the wait while a write is in flight, which keeps the
page's own write from showing the notice: browser-tested, not a
protocol step).
