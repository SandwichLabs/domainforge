# The TUI: a guide

`domainforge` with no command opens the TUI when stdin and stdout are
terminals (elsewhere it prints help), and so does `domainforge tui
[--workspace domain|schema|generate|projects|flows|rules]`. It is a
lazygit-style frame: numbered list panels on the left, the selected item's
detail on the right, the command log and the keys of what has focus at the
bottom.

## Projects

The Projects workspace (`g p`) lists `[1]` Recent projects (name, path,
when last opened and a problem badge; archived ones dimmed) and `[2]`
Templates. A project's tabs are Overview (counts, problems, last
generation, git state), Activity (its git log), Settings (name,
namespace and schema.org release, `e` edits them; the generators are
switched in Generate) and Imports (the open project's imports, read-only:
each one's path, namespace, pin, fingerprint and status, ok, changed,
not allowed, missing or unloaded, and the imported names the project
uses; `domainforge import add|rm|pin` change them, in a terminal).
Imported names are marked `⇲` with their import wherever they show
(a field's type, requirement links): read-only here. `n` creates a project (name, directory, template,
schema.org release; `enter` on the last field creates and opens it), `o`
or `enter` opens one (the whole session switches to it, with a fresh undo
history), `D` duplicates, `r` renames, `a` archives (reversible; an
archived project opens read-only), `d` removes it from the list or deletes
its files (after showing how many and asking for its name), `x` removes it
from the list.

## Domain

The Domain workspace lists `[1]` Contexts, `[2]` Objects of the selected
context (◆ aggregate, ● entity, ○ value object, ↯ event, ⚙ service; ⇄ when
mapped to schema.org), `[3]` Language and `[4]` Requirements (with their
external IDs). In a project that keeps its glossary or requirements in
shard files, the term and requirement forms pick the shard (or create one).
Every item has a Sources tab. An object's
tabs are Overview, Fields (an editable table), Relations, Lifecycle (its
state machine: states and transitions, editable), Rules (its rules and
their test cases, editable; `t` runs the tests), Trace (the requirements
it realises, the object, and every generated line that comes from it;
`enter` opens one in Generate's Preview) and Source (its YAML). The tab
last used for each kind of item is kept for the session, in every
workspace. Every change goes through
the same core operation the CLI runs, is written at once (quitting never
loses work), and the command log (`@`) shows its command line, such as
`domainforge object field add Ordering.Order placedAt datetime` (with
`--project` when the TUI was opened on another directory). While a write
is in flight, keys wait (the header says "busy") and replay in order when
it lands, so typing ahead is safe. A file changed on disk
reloads by itself; with a form open a banner offers `ctrl+l` (reload,
dropping the form), and saving over the changed file asks first. Outside a
project it opens on Projects, where `n` creates one.

## The core journey

The core journey, keyboard only (what `task tui:smoke` runs):

1. In an empty directory it opens on Projects: `2` `j` `j` `enter` picks the
   Commerce template, then a name and a directory create the project and
   open it; `g p` `1` `n` with the start directory creates the journey's
   own project there and opens it.
2. `n` in `[1]` adds a context; `2` `n` an aggregate (`Order`); `enter`
   opens its Fields table, where `n`, a name, `tab`, a type, `enter` adds
   each field.
3. `s` opens Schema searching for its type; `/` edits the query; `m` on
   `Order` maps the object and opens the mapping view, where `space`
   accepts a field's suggested property; `esc` goes back.
4. `f` opens the Lifecycle tab (the object has no lifecycle yet): `n` on
   each add row adds the lifecycle (on the status field), a state (`tab`,
   `space` marks it terminal) or a transition, written `From ‹Placed› → To
   ‹Paid› on OrderPaid if …` (a new event becomes an event object).
5. `]` to Rules: `n` adds a rule (a CEL expression and a message), `c` a
   test case (a payload and pass or fail), `t` runs its tests.
   `f` then opens the lifecycle in Flows: `2` `a` adds a transition from
   the focused state, `x` simulates from it and `enter` fires an event.
6. `g r`: in Rules, `n` adds a rule (its object picked, the expression
   checked as you type), `S` proposes a valid and an invalid sample and
   `a` adds them as cases, `T` runs every rule's tests.
7. `g o`: Generate runs a dry run; `w` writes the files.
8. Back in Domain (`g d`, `esc` to the list), `t` lists the object's
   generated lines; `enter` opens one in Generate, `t` traces it, `enter`
   goes back to its element.
9. `q` quits.

## Schema

The Schema workspace (`g s`, or `s` on an object in Domain) searches
schema.org as you type: `[1]` Search (the query line, then each hit's
name, parent, fused score bar and its `K` keyword and `S` semantic
signals; `N of M · T ms` below), `[2]` Hierarchy (the focused type's
ancestors and subtypes) and `[3]` In this project (the terms the project
maps to, and what maps to them). The main pane's tabs are Definition,
Properties (own and inherited, `/` filters), Examples and Used by for a
type, Definition and Domain/Range for a property. Searches are debounced
(150 ms), paint keyword results first and merge the semantic ones when
they land; a newer query cancels the one in flight, and a search never
holds the keys. The header shows `schema.org <version> · semantic on|off`
(`?` says how to fix semantic search when it is off). Schema never
downloads a database: without one it shows `domainforge db pull`.

| Schema key | Action |
|---|---|
| `/` or `i` | edit the query; prefixes narrow it: `k:` keyword, `s:` semantic, `type:` or `prop:`, `sub:Intangible` one branch |
| `w`, `p`, `o`, `y` | why matched (matched words and the closest sentence), include pending terms, open on schema.org, copy the id |
| `m` | map the object Schema was opened for to the focused type (asks before replacing a mapping), then open the mapping view |
| `c` | create a domain object from the type (context, name and kind), and map it |
| `b` | suggest mappings in one go for a context or every one (`schema suggest --context C` or `--all`): a row per unmapped object (its types) and per unmapped field of a mapped object (its properties); `space` maps the row's suggestion, `←`/`→` other candidates, `esc` back; it reads again after each change |
| `esc` | opened by `s` on an object: back to it in Domain (`esc` only: `h`/`left` stay in Schema). Leaving Schema any other way ends that: a later `g s` and `esc` stays, the `for:` scope kept |
| mapping view | `space` accepts the row's suggestion (or unmaps), `←`/`→` other candidates, `a` accepts every one scoring 0.6 or more, `.` marks the field custom (as in the Fields table), `r` sets its type to the object mapped to the property's expected type, `esc` back to the object in Domain (when Schema was opened by `s` and not left since; else back to Schema's lists) |

`s` on an object pre-fills the query with `type:`, its name and its
description; the Fields table's schema.org cell then suggests the mapped
type's properties for the field.

## Flows

The Flows workspace (`g f`, or `f` on an object with a lifecycle in
Domain; `esc` in a panel goes back, `h`/`left` never leave Flows) shows
state machines and flows: `[1]` Machines
(each object's machine: its status field, state count and ⚠/✖ for what
validation finds), `[2]` States of the focused machine (▸ initial, ◉
terminal, both when it is both), `[3]` its Transitions (from → to, ↯ event, λ when guarded,
actions) and `[4]` Flows (the use cases of its context; every flow when
there is no machine). A machine's tabs are Diagram (the machine laid out
as a graph, left to right in layers from the initial state, each edge
labelled with its event; the focused state or transition is drawn heavy;
a long state name is cut in the middle; `←`/`→` scroll a wide one;
transitions the graph cannot draw, such as back to an earlier state, are
listed under it), Table (the state × event matrix, the State column kept
while the events scroll sideways, a legend under it: blank is not allowed,
since no transition takes the event there (the model has no explicit
rejection, so there is no ✗), `→ To` fires, `λ→ To` fires when its guard
holds), Simulate (a guard that cannot be evaluated shows the engine's
message whole), Analysis (`machine analyze`'s findings; `enter` goes to
the state or transition) and Source (the machine's YAML, read-only; `E`
opens the file). A flow shows as a swimlane: its declared instances
above the steps (name, aggregate, start state; `shared` for one aggregate
every run drives when the `tla` target interleaves several runs; the
field values it starts with, `with lines=[], total={"amount":5}`,
read-only: `flow instance edit --with` changes them), one row
per step (actor, command, aggregate or instances, event, policy: a step
that names several instances shows them all, `◇ payment, order`), each
failure and its compensation indented under it (with `to ◇ order,
payment` when it names where its event goes, else it goes to the step's
instances), its interruptions below (with the instances they name), a
reference to no object or no declared instance marked ✖ in its cell, name
by name (a failure's event and instances on the failure's row), one to an
object of the wrong kind ⚠. `enter` (or `l`) drills into the main pane, on a flow its steps; `o`
opens the machine, state or transition in Domain's Lifecycle tab (`esc`
comes back). In the main pane's Diagram and Table, `j`/`k` move the
highlighted state and the verbs act on it; arriving from `[3]`, its
transition stays highlighted (and `c`, `d` act on it) until `j`/`k`.

| Flows key | Action |
|---|---|
| `n` | a new state (`[1]`, `[2]`) or transition (`[3]`); in a flow, a new step (its aggregate and event are picked from the model's objects; in a flow that declares instances, one instance is picked, or several typed in Instances, comma-separated, to take its one event together) |
| `a` | a transition from the focused state |
| `c` | edit the highlighted transition's guard: it is type-checked against the object and the event's payload as you type (`rule typecheck`; for a new transition on a new event, against the event the add creates, which has no fields), its problem shown under it |
| `x` | simulate from the focused state: pick an event allowed now and its payload (inline JSON); each step shows its outcome and every guard's pass or fail; `enter` the next event, `backspace` takes one back, `E` edits the object's payload in `$EDITOR`; nothing is written. On a flow, `x` runs it end to end (`flow simulate`): each step on the swimlane is marked ✓ fired, · completed, ✖ failed (its failure path taken marked →), ⊘ stuck or ⌁ where the interruption took its place, and a line under it says how the run ended and where each instance is, then what the run did at the row under the cursor: each instance of the step (every one of a step with several) or, on the failure path taken, each instance its event went to; nothing is written |
| `p` | on a flow: the run's inputs, one form (each instance's starting object, a declared instance by its name, an implicit one by its object, with its `with:` values named under it: a field given in the object replaces that value; each step's event payload, as JSON or YAML; the failure path of a step with several; an interruption and the step it takes the place of), then run it |
| `I`, `T`, `r`, `d` | mark the focused state initial or terminal, rename it (transitions follow), delete the state, transition, machine or flow (asks first, saying what goes with it: a machine's states and transitions, a flow's steps and failure paths) |
| `o` | open the machine, state or transition in Domain (`esc` comes back) |
| `e` | edit the highlighted transition's effects (the Lifecycle tab's editor); in a flow's steps (the main pane), edit the step or the failure under the cursor (`enter` too): a step's Instances field names several, comma-separated (emptied, it clears them); a failure's when, event, Instances (where its event goes; empty: the step's) and compensation, only what changed sent (`flow failure edit`); elsewhere it says to select a transition |
| `F`, `d`, `r` | in a flow's steps: add a failure to the step (in a flow that declares instances, Instances names where its event goes), delete the step or the failure, rename the step |

## Rules

The Rules workspace (`g r`, or `o` on a rule in Domain's Rules tab; `esc`
in a panel goes back) lists every rule: `[1]` Rule sets (each context,
then each object with rules, a count and ✖ when a rule there fails a test
or does not type-check), `[2]` the set's rules and `[3]` Problems (the
rule findings of `validate`, project-wide: type errors of rules and
guards, failing cases, cases not run; moving through them selects their
rule). Each rule row leads with its enforcement glyph, the most important
signal here: ✓ native (the generated schemas enforce it), ~ extension
(only `x-domainforge` aware generators do), ✎ docs (your code must
implement it; ASCII `+ ~ d`). Field constraints are listed read-only
(edit them in Domain › Fields; `o` goes there) and guards with the guard
editor Flows uses. A rule's tabs are Editor (its expression highlighted
by role and type-checked; `e` edits it, completing field paths, embedded
objects' fields, `self` and, in a guard, `event` with `↑`/`↓`, checked as
you type), Tests (its cases with what each expects and, after `t`, what
the rule made of it, an evaluation's CEL error under it; `x` explains
a case: why it gives its result; S's proposal),
Output (where it lands in each generated file, by `gen locate`: the
`x-domainforge-rules` entry, a field's keywords, a guard's lifecycle
entry; `enter` opens the line in Generate) and Links (the requirements it
satisfies). Tests run only when asked: nothing evaluates a case on a
reload.

| Rules key | Action |
|---|---|
| `n` | a new rule: its object (picked), a CEL expression (checked as you type; `↑`/`↓` pick a completion and never leave the field, `tab`/`enter` move on), message and severity; in the Tests tab a new case, in Links a new link |
| `e` | edit the rule (expression, message, severity), or a guard; in Tests the case under the cursor |
| `t`, `T` | run this rule's cases, or every rule's (`rule test --report`: each case's result, errors included) |
| `x`, `z` | in Tests, why the case under the cursor gives its result (`rule test R --payload P --trace`, the case's payload alone): under the case, its result, the why, then the sub-expressions that decided it, indented by depth with their values (`●` decided, `−` not evaluated, `✖` an error; `▸` a node with more under it); `z` shows every node, and again only the deciding ones; `J`/`K` scroll a trace taller than the pane. The trace stays under its case until the project changes or `t` runs the cases again |
| `S`, `a` | propose a valid and an invalid sample from the object's types and constraints, with what the rule makes of each (`rule scaffold`); `a` adds the ticked ones as cases in one write, expectations prefilled (a sample the rule does not catch, or cannot evaluate, starts unticked); `v` shows the samples in full |
| `L`, `d` | link a requirement the rule satisfies (`rule link`); `d` deletes the rule with its cases (asks first), in Tests the case, in Links the link (`rule unlink`, after a confirm) |
| `o`, `y` | open the rule, field or transition in Domain (`esc` comes back); copy its reference |
| `/` | filter `[1]` or `[2]` (`enter` keeps it, `esc` clears it) |
| `enter`, `.` | on `[3]`: go to the problem's rule (its Tests for a failing case); its quick fix (a type error opens the editor, a failing case runs the tests) |

## Generate

The Generate workspace (`g o`) runs a dry run as soon as it opens (and
again after any change): `[1]` Targets (enabled, output, up to date,
stale, edited or never), `[2]` Outputs of the dry run (`+` new, `~`
changed, `=` unchanged, `−` removed, with line counts) and `[3]` History
(`git log` of the generated files). The main pane shows the focused
output's Diff (unified; side by side from 140 columns), Preview (the whole
file, numbered and highlighted), Trace (the model elements the line under
the cursor comes from), Lint (the generators' findings), Check (`C`: the
TLA+ model-checked, every check with its verdict, trust, states and depth
and the trace of the one under the cursor) and Settings (the
target's enabled, output and settings with where each comes from, edited
in place: `enter` or `e` edits one, a picker for a choice; `space` flips a
yes/no or enabled; `x` unsets, back to the default; each is `gen
set`/`unset`/`enable`/`disable`, logged and undoable). A strip under the diff names
the source of the line under the cursor.

| Generate key | Action |
|---|---|
| `x`, `X` | dry run the focused target; every enabled one |
| `w` | write the files the dry run shows (off while the model has errors: the footer says how many, `!` lists them); hand-edited files are listed and asked about first; if anything changed since the dry run it runs again for review instead |
| `c` | commit the generated files git reports changed (every write since the last commit), nothing else, with a message from the change; `git commit` gets the terminal, so hooks and signing can ask; never pushes; off outside a repository |
| `space` | enable or disable the target under the cursor (`gen enable`, `gen disable`) |
| `t`, `enter` | trace the line under the cursor; in Trace, go to its source in Domain (`esc` comes back) |
| `J`/`K`, `s` | next or previous hunk; side by side (140+ columns) |
| `C` | model-check the TLA+ (`gen check --report`) on the Check tab; never on its own; `C` again restarts it, `esc` there cancels it, a write cancels it and says so; a result from before a model change says so |

## Keys

| Key | Action |
|---|---|
| `j`/`k`, arrows, `<`/`>` | move; top and bottom |
| `tab`/`shift+tab`, `1`-`4` | next or previous panel; focus panel N |
| `enter`/`l`, `esc`/`h` | open the main pane; back (after a jump from another workspace, only `esc` goes back there; `h`/`left` stay) |
| `[`/`]`, `{`/`}`, `g` + letter | main-pane tab; workspace; go to (`g d` Domain, `g s` Schema, `g o` Generate, …) |
| `/` | filter the focused list (`esc` clears): Domain's lists and Rules' `[1]`/`[2]`; Flows has none (`:` finds any element) |
| `n`, `e`, `E` | new (inline form), edit inline, edit long text in `$EDITOR` |
| `d`, `r`, `y` | delete (asks, naming what breaks; Cancel is the default), rename (references follow), copy the reference |
| `m`, `L`, `s` | move an object to another context, link a requirement, find a schema.org type |
| Fields table | `n` adds a row, `e` or `enter` edits a cell, `tab` moves between cells, `space` toggles Req, `.` marks a field custom, `E` its description |
| `f`, Lifecycle tab | open an object's lifecycle in Flows (one without a lifecycle opens its Lifecycle tab); in the tab, `n` adds the lifecycle, a state (on a state row) or a transition (on a transition row), `c` edits a transition's guard, `e` its effects (below), `I`/`T` mark a state initial or terminal, `d` deletes, `y` copies the reference |
| `e`, Lifecycle tab | on a transition row, its effects: `field = expression` rows checked as you type (an empty expression removes one), then an add row; filling it adds another, so several are added at once; `enter` on the last filled row saves them all in one write. The `save` picker on top (shift+tab) chooses `edit` (only what changed) or `clear all`; a transition over 64 effects, or with a key that is not a field name (shown read-only), offers `rewrite` (keeps the rows listed, drops the rest). A save is refused when the effects changed since the form opened. On any other row `e` says to select a transition |
| Sources tab | every item's citations and code locations (an object's tab lists its fields', machines', transitions' and rules' too; a context's its flows' and steps'): `n` adds one (`On` picks the element; ref, path, line, symbol, url, note), `e` edits the one under the cursor, `E` its note in `$EDITOR`, `d` deletes it, `x` clears the element's, `o` opens its url (http and https only); a change on disk since it was shown is refused |
| Rules tab | `n` adds a rule, `c` a test case to the rule under the cursor, `t` runs its tests (the result shows until the project changes), `d` deletes, `o` opens the rule in the Rules workspace |
| `:` or `ctrl+p` | the command palette: every action with its key and CLI form, the model's elements, schema.org types and recent picks; with nothing typed, recent picks then the commands by workspace (the one shown first, `Everywhere` last); `enter` runs or goes, `tab` previews |
| `u`, `ctrl+r` | undo, redo: the session's model edits, restored byte for byte (generated files are not on the stack; a change on disk to a file on it clears it) |
| `!`, `@`, `+`, `R` | problems panel (`enter` goes to the source, `.` applies a quick fix, `f` filters by severity), command log, screen mode (normal, half, full), reload |
| `?`, `q`, `ctrl+z` | help (it opens at the workspace's section; `pgup`/`pgdn` page, `home`/`end` top and bottom), quit (it waits for a write in flight), suspend (from a job-control shell) |

## Layout and themes

At 120×36 and up the full frame shows (the command log from 30 rows); at
80–119 columns the left stack is 28 columns, tab labels are short (an object's eight tabs are short below 150 columns, and where even those do not fit the row shows the tabs around the active one) and the
command log hides (`@` shows it); under 80 columns or 24 rows one pane
fills the screen (`enter` swaps to the detail, `esc` back). Below 40×10
the screen asks to be enlarged, and only `q` works. `tui.theme` picks
`dark`, `light`, `high-contrast` or `mono` (`auto` follows the terminal's
background; `NO_COLOR` is mono): every color reads on its ground and on
the cursor row (text 4.5:1, signal colors 3:1 with a glyph beside them;
high contrast 7:1 and 4.5:1). `tui.glyphs` is `unicode` or `ascii`
(`auto`: ASCII when the locale is not UTF-8 or `TERM` is `linux` or
`dumb`). With `tui.mouse` on (the default), a click focuses a panel, a row
or a main-pane tab, the wheel scrolls what is under it, and the workspace
tabs and the header's counts are clickable, in every workspace; hold
shift and drag to select text (most terminals), or turn `tui.mouse` off.
Inputs are the TUI's own, drawn without a blink timer, not `huh` forms:
they edit a cell in place and keep the golden frames deterministic.
