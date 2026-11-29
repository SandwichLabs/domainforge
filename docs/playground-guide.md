# The browser playground: a guide

The playground runs the real CLI, compiled to WebAssembly, in a browser tab.
It is internal for now and runs locally:

```sh
task web:serve            # builds dist/domainforge and dist/web, then serves http://127.0.0.1:8765
```

## Projects

Open the URL, create a project with the picker (it runs `init` for you) and
type commands in the command bar at the bottom: `version`, `--help`,
`apply -f -` with the document in the Input panel, `object add …`,
`schema search 'customer order'`, `gen all`. Output is what a terminal
shows; add `--json` for the envelope. Projects are the same YAML files the
CLI writes, kept in the browser's private storage (OPFS), so they survive a
reload but live only in that browser until you export them (Export .zip,
below). A second tab on the same project is read-only until the first lets
go. The picker's New from example makes a project from one of `init`'s
templates in one click (commerce as `checkout`, booking, crud as `catalog`,
event-sourced as `accounts`; change the name first if you like).

The Projects workspace (`g p`) is the TUI's Projects workspace over the
projects in this browser: `[1]` lists them (the open one marked), `[2]` the
examples. The main pane shows the selected project: Overview (for the open
project its counts, problems and what Generate last wrote; for another only
what its directory says: files, size, whether it has `domainforge.yaml`,
whether another tab has it open, when you last opened it), Settings (the
open project's name, namespace and schema.org release: `e` edits them in
one `project edit`, undoable), Files (every file with its size) and
Imports (the open project's imports from `import list`, read-only: each
one's path, pin, fingerprint, status, the names this project uses from it
and a loaded import's terms; `import add`, `rm` and `pin` are CLI only;
Domain marks those names `⇲ NAME`). A project in the browser cannot read
another project, so its imports are always unloaded; a project on disk
reads them through serve (below). `n`
makes a project (from the example under the cursor in `[2]`), `o` or
`enter` opens one, `D` duplicates it (`project duplicate`: the model with
new identities, its generator settings, never its generated files; the
original is not touched), `r` renames its directory, `d` deletes it once you
type its name, and `x` exports it as a zip without opening it. A project
another tab has open cannot be renamed or deleted from this one. The header's
picker does the same through the same steps. There is no archive in the
browser: it keeps no list of projects besides its storage.

### Projects on disk

`domainforge serve --project DIR` (repeatable) also serves those project
directories to the page, which then models them in place: no import, no
export. serve prints the URL with a token after `#t=`; open that URL (the
page keeps the token for the tab, even across a reload, and takes it out
of the address bar). Without it the page shows no project on disk and says
to open the URL serve printed. `[3]` On this machine (`3`) lists them with
their state, file count and size; `o` or `enter` opens one (its name and
`(disk)` in the header), and every command, workspace and `gen` then
reads and writes its files on disk. `x` exports it as a zip (dot files,
`.github/` and `node_modules` left out), `c` copies it into this browser
as a new project; rename, delete and duplicate are CLI only. A second tab
on it is read-only until the first lets go, as for a project in the
browser. When something else changes its files (the CLI, an editor, git),
the page notices when you come back to the tab, on focus or after your
next command, reloads, and says "changed on disk; reloaded"; a write
aimed at what was shown before is refused rather than written over the
change, and a write that races another writer is refused with
`model.conflict` ("X changed on disk since this command read it; run it
again", or another command is writing it, or its write lease expired).
The main pane's keys move to `4`.

A project on disk reads its imports as the CLI does: serve resolves each
entry's path from the project's directory, and only under your own
`import_roots` (`domainforge config set import_roots DIR`, or
`DOMAINFORGE_IMPORT_ROOTS`, set where serve starts; a project's own
`domainforge.yaml` can never set it). Projects › Imports then shows each
one ok, changed (pin drift), not allowed or missing, and Domain's Language
panel lists a loaded import's terms under the local ones, marked
`⇲ NAME` and read-only (in Simplified, read-only cards, and the Language
entry counts them: `Language · 12 + 30 imported`). A flow's requirements
show over its Swimlane, an imported one marked the same way. An edit to an imported project made elsewhere
reloads the page as an edit to the project does, and a pin that no longer
matches is a warning (`validate` an error).

## Domain

The Domain workspace (`g d`, the default) is the TUI's Domain workspace in
the page: contexts, the selected context's objects, the language (with
forbidden synonyms flagged) and requirements on the left (`1`–`4`, `j`/`k`,
or click), and the selection's details on the right (`enter`, then `[`/`]`
for the Overview, Fields, Relations, Lifecycle, Trace and Source tabs).
`n` adds, `e` edits, `r` renames (references follow), `d` deletes after a
confirm that lists what else it changes, `/` filters, `:` opens the command
palette, `!` the problems, `?` the keys, and `u`/`U` undo and redo. In the
problems list each row says how to fix it and `.` applies the fix: an
entity's only possible aggregate or an unknown schema.org mapping (marked
custom) is one write; a forbidden synonym opens the rename, an aggregate
missing from the glossary the new-term form, a guard that does not
type-check its guard editor, an effect's finding (a type error, a status,
identity or unknown field) the transition's effects editor, a rule's type error its editor in the Rules
workspace, and a rule's failing case its tests there (run at once). In the
Fields table `.` marks a field custom
(deliberately unmapped) or not. `w` shows the sources of what the cursor
names (a context, object, term or requirement, the Fields row's field,
the Lifecycle row's machine or transition): where it comes from, as
citations (`MCC § 13-72-065(A)`), links and places in the code. Add one,
edit or remove one, or clear them; each is one `source add`, `source set`
or `source clear`. They show in the Overview, Definition and Body tabs, a
link opening in a new tab (only http and https; the page never fetches
it). A project whose glossary or requirements are a directory of shards
(`layout:` in `domainforge.yaml`) gets a Shard field in the term and
requirement forms (an existing shard, or a new name that makes one), and
the requirement forms an External ID (the ID a tracker or a statute gives
it). Every
edit is one CLI command, shown on the "Last:" line, so the page teaches the
CLI as you click; the command bar still runs anything (`;` focuses it
from any workspace; the Log workspace, `g l`, shows its output).

### Lifecycle

An object's Lifecycle tab edits its state machines as the TUI does: each
machine's states and transitions are rows (`enter` focuses them, `j`/`k`
move). `n` on an add row adds a lifecycle, a state or a transition; `enter`
on a state starts a transition from it (From, To, the event, an optional
guard); `I`/`T` mark a state initial or terminal; `c` edits a transition's
guard; `e` edits its effects (the fields it sets as it fires); `r`
renames a state (its transitions follow) or a machine; `d`
removes a state, transition or machine after a confirm. The event is picked
from the context's events (type to filter); an event that does not exist
yet is made only by choosing "+ create new event". A guard is highlighted
as you type, completes field paths (`self.`, `event.`, embedded objects;
`↑`/`↓` pick) and is type-checked on each pause (`rule typecheck`), with the
result under the field.

The effects editor is rows of `field = expression`: the field picked from
the object's fields an effect may set (never a machine's status field or
an identity), the expression highlighted, completed and checked as you
type as a value of that field (`rule typecheck --field`); `+ add an effect`
adds a row and ✕ removes one. A hand-written transition with more than 64
effects shows the first 64 and a note: drop the rest or remove all before
Save; an effect whose key is no field name is shown read-only, to remove.
Save is one command that replaces them all
(`machine transition edit … --effects-clear --effect FIELD=EXPR …`; no rows
clears them). A transition's row shows what it sets (`set total = …`, ✖ on
an effect with a problem), and the cursor's transition lists its effects
under the rows.

## Schema

The Schema workspace (`g s`, or `s` on an object in Domain) searches
schema.org as you type: Hybrid, Keyword or Semantic, the CLI's query
prefixes (`type:`, `prop:`, `k:`, `s:`, `sub:Type`), each result with its
score, K/S match markers and why it matched (`w`). The selected type shows
its definition, breadcrumb, properties and the project's objects mapped to
it (Used by). Opened from an object, `m` maps the object to the type and the
Properties tab maps its fields: `space` checks a suggested row and `m` maps
the checked ones, `a` accepts every suggestion scoring 0.60 or more; each is
one `schema map` (or `unmap`) on the "Last:" line, undoable from either
workspace. `c` creates an object from the type in Domain's form. `B`
(from the results) is batch suggest: every unmapped object and every
unmapped field of a mapped object in the project, or in one context, in
one read (`schema suggest --all`, `--context C`), each row with its best
candidates; a candidate's button, or `m` on the row, maps it. A row
mapped since it was read is refused; `R` reads it again, `B` goes back.
A batch over its 30-second budget says how many rows it did not reach.

## Flows

The Flows workspace (`g f`, or `f` on an object in Domain) shows the
project's state machines and flows as the TUI does: [1] every machine, [2]
the selected machine's states and transitions, [3] the flows (the
machine's context's first) with the problems of what is selected under
them. The main pane's tabs: Diagram (the TUI's layout: each layer of states
a column, the transitions drawn between them, the focused state's box and
the highlighted transition drawn heavy; `j`/`k` move the state, a click on
a box selects it), Table (states by events), Swimlane (a flow's steps and
their failure paths, broken references marked ✖), Simulate, Analysis
(`machine analyze`: unreachable states, dead ends, overlapping guards;
enter goes to the state) and Source (the machine's part of its file).

Edits are the Lifecycle tab's: `n` adds a state or a transition, `a` a
transition from the focused state, `c` edits a guard (checked as you
type), `e` a transition's effects, `I`/`T` mark a state, `r` renames, `d` deletes after a confirm. In
[3] `n` adds a flow; in the Swimlane `n` adds a step (its aggregate and
event picked from the model's objects, `(none)` for none; or, in a flow
that declares instances, the instances that take its event, comma-separated:
`payment, order`), `enter` edits it (`e` is a transition's effects everywhere, never a step), `F`
adds what can go wrong at it (and, optionally, the instances its event is
delivered to), `enter` on a failure path edits it (what goes wrong, its
event, where the event goes, the compensation), `r` renames a step and `d` deletes a step or a
failure path. Each edit is one command on the "Last:" line, undoable. A
flow that declares the instances it drives lists them above the steps
(◇ name, its aggregate and the state it starts in, `shared` for one
every run drives, and the field values it starts with, `with field=value`), a step on one shows it, a step on several lists them
(`◇ payment, order`: one event to each, all or none), a failure path shows
where its event goes (`to ◇ order, payment`), and what may interrupt the
flow at any step is listed under them with where its event goes;
instances and interruptions are read-only here (`flow instance …` and `flow interruption …` in the
command bar). A name the flow does not declare, or one named twice, is
marked ✖ where it is written, and a failure path no guard can take is marked.

`x` simulates from the focused state: `n` (or enter) picks the next event
allowed and its payload, `backspace` takes one back, `E` sets the object's
payload; each step shows which transition fired and every guard's pass or
fail, what the object's other machines did with the event (they take it
together), what its effects changed (`set total.amount: 10 → 15`, `(absent)`
for a field that was not set; a long value is cut, marked `(truncated)`) and
the object's rules whose result changed with it (fails now, holds again,
now holds after it was not checked, or is no longer checked: a report, not a stop), then the object as it ends; above the steps, the
rules that fail from the start and those not checked because evaluating them
needed a field the object leaves out; an effect that cannot be
evaluated blocks the step and says which. Nothing is written; the Log keeps one entry per simulation. `o` opens
the machine, state or transition in Domain's Lifecycle tab, and `esc` comes
back.

On a flow (the Swimlane, or `[3]` on a flow), `x` runs it end to end
(`flow simulate`): each step is marked ✓ fired, · completed, ✖ failed
(→ on the failure path it took), ⊘ stuck or ⌁ where an interruption took
its place, and the lines under the steps say how the run ended and where
each instance is; a step on several instances lists what its event did to
each (✓ moved, ✖ could not, so none moved), and a failure path whose event
went to several lists each delivery. `p` gives the run's inputs in one form (each
instance's starting object, over the `with:` values its hint names, each step's event payload, as JSON or YAML;
the failure path of a step with several; an interruption and the step it
takes the place of) and runs again. Nothing is written; the Log keeps one entry per flow.

## Rules

The Rules workspace (`g r`) lists every rule the way the TUI does: [1] each
context, then each of its objects that has rules; [2] the selected set's
field constraints, rules and guards, each led by how far the generated specs
enforce it (✓ the schemas do, ~ only x-domainforge aware tools, ✎ docs only:
your code must) with its severity; [3] the project's rule problems (moving
there selects the problem's rule). The main pane's tabs: Expression (the
rule highlighted, whether it type-checks, its message, severity and links),
Tests (its cases with their last results), Output (where it appears in the
generated files; enter opens the line in Generate) and Links (the
requirements it satisfies).

`n` adds a rule: pick the object, type the expression (completed from the
object's fields and checked as you type), a message and a severity. `e`
edits a rule (or a guard, in the same guard editor as Flows); `c` adds a
test case (its payload as JSON or YAML, pass or fail, an optional name that
is not a number) and, on the Tests tab, enter edits the case under the
cursor; `d` deletes the rule, the case or the link under the cursor after a
confirm. `t` runs the rule's cases, `T` every rule's; the results show until
the project changes. `S` proposes a valid and an invalid sample from the
field types and constraints, and `a` adds the ones you tick in one write.
`x` (Why?, on the Tests tab) shows why the case under the cursor got its
result (`rule test R-001 --payload P --trace`, that case alone): the why line, the expression
with the selected sub-expression marked, and every sub-expression but the literals as a
tree with its value as the CLI prints it (a decimal as 7.5), the ones that decided the result marked `*` (`-`
skipped, `!` an error); a click selects a node (its span is marked), ▾
folds its subtree, Collapse all and Expand all fold every one. The trace
stays with the case it was asked for and the version it ran on: moving
to another case or rule leaves it there, and an edit drops it. Elsewhere
(another tab, a panel) `x` says to open the Tests tab first.
`L` links a requirement, `/` filters, `o` opens the rule's object in Domain
(the field for a constraint, the transition for a guard) and `esc` comes
back. A field's constraints are read-only here: edit them in Domain's
Fields tab. Each edit is one command on the "Last:" line, undoable. A case
without a name is named by its number, so removing or editing one is
refused when the project changed since it was shown: look again, then
retry.

## Generate

The Generate workspace (`g o`) runs `gen all --dry-run` as soon as it is
shown and after every change: [1] Targets (`space` enables or disables
one), [2] Outputs (each file of the dry run: `+` new, `~` changed, `=`
unchanged, `−` removed, `!` stale, `✎` edited by hand) and the file's tabs:
Preview, Diff (`J`/`K` between hunks; `s` or the toggle shows it side by
side, old left and new right, when the workspace is at least 1100 px wide,
and the page remembers the choice), Trace (`t` traces the line under the
cursor to the model element; enter goes there in Domain), Lint (the run's
findings; they are in the problems list too, and enter on one there opens
Lint) and Settings (the target's `gen set`/`gen unset` keys, undoable).
`x` dry-runs one target, `X` all; `w` writes what the dry run showed, asks
before replacing a file edited by hand, and refuses (then runs the dry run
again) when the model or the outputs changed since. Domain's Trace tab opens
a generated line here. There is no git in the browser, so no history or
commit: export the zip and commit from the CLI.

`C` (or the toolbar's Check TLA+) model-checks the tla target's modules
with the built-in checker (`gen check --report`), in the tab: the Check tab
lists every check of every module (what it should be, what it is, its
states and depth, and whether it is trustworthy or optimistic) and, below,
the trace of the one under the cursor (`j`/`k`): each step's action and what
it changed. With the target off it says to enable it (`space` on tla in
[1]). In the browser a check runs on one worker under 128 MiB, a million
states and a minute; past them a check says so (`tla.too_large`,
`tla.timeout`). It works in a read-only tab too. A change of the model
leaves the result marked stale until the next `C`; anything else the page
runs while a check runs (a dry run, a read, a write) stops it, and the tab
says by what. A long trace shows its first and last 100 states.

## Export and import

Export .zip (header) downloads the open project as a zip that opens
unchanged in the CLI: unzip it and `domainforge validate` passes and `gen
all --dry-run` finds nothing new. The same project always zips to the same
bytes; "Generated specs only" keeps just `gen/` and its manifest. Import
takes such a zip (or a zipped project folder, its shard files
included) or one apply document
(`.yaml`/`.json`, which is `init` then `apply -f`) into a new project; it
checks the archive first (at most 10 000 entries, 16 MiB per entry, 256
MiB in all, no links, no paths that climb out) and imports nothing when it
refuses, saying why.

## The server

Schema search, show, tree, suggest and validation's term checks go to the
server's `/api/schema/*`, backed by your local database (`domainforge db
pull` first) and your `embed.*` settings; the browser downloads nothing.
`domainforge serve` listens on loopback only (`--addr 127.0.0.1:0` picks a
port; anything else needs `--allow-remote`, and over plain http a remote
page gets no storage). `task web:smoke` drives the page in headless Chrome
(`task fetch:chrome` fetches the pinned build into `~/.cache`).

## Keys

Keys work outside text fields and dialogs, never with ctrl, meta or alt.

| Key | Action |
|---|---|
| `g p`, `g d`, `g s`, `g f`, `g r`, `g o`, `g l` | Projects, Domain, Schema, Flows, Rules, Generate, Log (the `g` prefix lapses after 1.5 s) |
| `1`–`4`, `j`/`k`, arrows, `<`/`>` | focus a panel; move; top and bottom |
| `enter`/`l`, `esc`/`h`, `[`/`]` | open the main pane; back; previous or next tab |
| `n`, `e`, `r`, `d`, `m`, `L`, `/` | add, edit, rename, delete, move, link, filter (Domain) |
| `space`, `.`, `J`/`K` | in Fields: required, custom, reorder |
| `f`, `s` | an object's lifecycle in Flows; its schema.org type in Schema (Domain) |
| `a`, `c`, `I`/`T`, `x`, `F`, `o` | Flows: transition from the state, guard, initial/terminal, simulate (on a flow: run it end to end; `p` its payloads), failure path, open in Domain; `enter` in the Swimlane edits the step or the failure path |
| `w` | sources: Domain (what the cursor names), Rules (the rule, guard or field), Flows (the machine, transition, flow or step) |
| `B`, `R` | Schema: batch suggest; in it, run it again |
| `c` | Domain's Lifecycle tab: a transition's guard |
| `e` | a transition's effects (Domain's Lifecycle tab and Flows, the Swimlane too); on anything else "Select a transition" |
| `n`, `e`, `c`, `d`, `t`/`T`, `x`, `S`/`a`, `L` | Rules: new rule, edit, new case, delete, test one/all, why (the case's trace), scaffold/accept, link |
| `u`, `U` | undo, redo (ctrl+r reloads the page) |
| `:`, `;` | the command palette; focus the command bar (in every workspace) |
| `!`, `?` | the problems list, in every workspace (validate's problems and the dry run's `gen` findings; `.` applies a row's fix); help |

## Simplified layout

On a phone or a tablet the page is Simplified: a compact header (the D
mark, the project picker, one ✖/⚠ button that opens the problems list, and
the black `>_` button) and the workspaces at a tap. Phones and tablets held
upright (below 1024 px wide) get a bottom bar: Projects, Domain, Schema,
Generate and More (Flows, Rules, the Log, the open project's imports,
read-only, the theme, Import and Export .zip). Wider screens get a side rail with all seven workspaces. `>_` (or
`;`) opens the command sheet: the command bar full screen, with its
history, the Input panel and the last five commands under Recent (a tap
puts one in the input); Run closes the sheet and the Log shows the output,
with Cancel in the header while it runs. As you type, the sheet lists the
commands, then the command's flags (a tap adds one), with the command's
usage above them. A command that changes the model shows its dry run a
moment after you stop typing (the files it would write and their diff;
nothing is written) and Run says how many files it writes. Run on the line
you previewed writes only if the model is still what the preview saw: if it
changed since (another tab, an edit here), nothing is written and the Log
says so; look again. Editing the line drops the preview. Dialogs open as sheets
from the bottom, and every target is at least 44 px. The keys still work
with a keyboard attached; there is no key-hint footer.

From 1024 px wide the header has a Simplified / Advanced toggle; Advanced
is the desktop layout above, keyboard first. Between 1024 and 1199 px
Simplified is the default, from 1200 px Advanced. The page remembers your
choice in this browser (without storage, for as long as the page is open);
narrower than 1024 px it is Simplified and the choice is kept for when the
window widens again. Switching keeps everything: the open project, the
workspace, its selection and the Log.

**Projects** are cards: each with its state (Open now, Read-only when
another tab holds it, Incomplete), what it holds (the open project's
contexts, objects and requirements; another's when you last opened it),
the open project's problems, and Resume (its Domain) or Open. `···` has
Details and settings, Duplicate, Rename, Export .zip and Delete; + New
project, Import and Start from an example are above and below the cards.
On this machine lists the projects on disk (serve --project) as cards with
their state, files and size, Open, and `···` with Details, Export .zip and
Copy into this browser.

**Domain** on a phone is a drill-down: the contexts, then a context's
objects (‹ Contexts goes back, About shows the context), then an object;
Language and Requirements are below the lists, and the yellow + button adds
to the list on screen. From 744 px wide the list sits beside the detail.
Each object row shows its kind, its fields, ⇄ when it is mapped and ✖/⚠
when it has problems; the filter is above the list. An object's views
start with Fields, Lifecycle, Rules and Sources. Fields are cards; a tap
opens a sheet for the field's type, cardinality and mapping, with "Find
type" when it is unmapped, the command it will run, and All properties for
the rest; Save is one edit (undo puts it back), and it is refused if the
field changed since the sheet opened. Renaming a field is its own action
(r, or the toolbar's Rename).

**Schema** has the query, Hybrid / Keyword / Semantic and the results as
cards (a score bar, K and S for a keyword and a semantic match). A tap opens
the type's sheet over the results: where it sits in schema.org, why it
matched and, when Schema was opened for an object (Find type, or `s`), a
box per field with its mapping or best candidate (a good one starts
checked). "Map N to Order" maps the object and the checked fields in one
write (`schema map Ordering.Order schema:Order --field lines=schema:orderedItem
…`, shown under the boxes); undo puts it all back, and if the project
changed since the sheet showed it, nothing is written. All props is the
Properties table; Batch suggest is the whole project's or a context's
suggestions; ‹ Back returns to the results.

**Generate** shows the dry run: a toggle per target (a tap is `gen enable`
or `gen disable`), the outputs (+ new, ~ changed, = same; a tap shows the
file's diff, a new file's preview), and at the bottom Export .zip and Write
N files (`gen all`, refused if the files changed since the dry run). The
Check tab runs `gen check` for TLA+.

**Problems** (the ✖/⚠ button) is a sheet with All, Errors and Warnings, a
card per problem, Go to and its quick fix (Fix, Edit rule, Run tests …).

**Flows** lists the flows and the machines; a flow opens as a vertical
lane: its instances on top (with where each ended after a run), a card per
step with its run mark (✓ fired, · completed, ✖ failed, ⊘ stuck), a dashed
card per failure path with Run this path (`flow simulate FLOW --failure
STEP=WHEN`), + Add step, and Run flow and Inputs… at the bottom. A tap on a
step edits it. A machine opens its Diagram and the other views.

**Rules** lists the rule sets, then their rules (+ New rule below); a rule
shows its other rules of the object as tabs, the expression and its type
check, its test cases (✓/✖ after a run) and Run tests (`rule test R-001
--report`), + Add case, Edit rule and Suggest cases. Each case card's Why?
opens a sheet with its trace: the why line, the expression with the
selected sub-expression marked and the sub-expressions that decided the
result (Show all lists every one); closing the sheet drops it. From 744 px
the lists sit beside the rule.

**The Log** lists this session's commands newest first: the line, ✓ ⚠ or ✖,
when, the problem counts; filter All, ✖, ⚠ or Writes; a tap shows the
output, with Copy and Run again (the line in the command sheet: Run there
sends it).

## Layout and themes

The page follows the SandwichLabs brutalist boards, in light or dark (the
system's `prefers-color-scheme`). Every button is at least 44 px, the focus
ring is ink, and the ⚠/✖ counts in the header are buttons that open the
problems list. Generate's side-by-side diff (`s`) needs a workspace at least
1100 px wide; narrower, the Diff is unified with a note. The playground is
tested in Chrome only.
