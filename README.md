# DomainForge

DomainForge models a domain in domain-driven design terms: bounded contexts,
aggregates, entities, value objects and events. It grounds each object in a
schema.org type through local hybrid search, and generates OpenAPI 3.1 and
JSON Schema from the model.

It is one Go core behind four front ends:

- a Cobra CLI;
- an MCP server for agents;
- a Bubble Tea TUI (`domainforge tui`; the Domain, Schema, Flows, Rules and Generate workspaces are built);
- a browser playground that runs the same core as WebAssembly.

> **Status: phase 1 (schema database and search).** `schema search`, `show`
> and `tree`, and the `db` and `embed` commands work against a locally built
> database. There is no public download location yet (`deploy/data` is ready
> for the distribution pass), so set `db.url` to an internal mirror or install
> a database with `db pull --from` (see below).
>
> Phase 2 (the project model) is under way: `init`, `validate`, `export`,
> `apply` and `fmt` work on the YAML project format
> ([docs/project-format.md](docs/project-format.md)), and so do the
> commands that edit one element at a time (`context add`, `object
> rename`, …). `agent describe`, `agent init` and `config` help agents and
> people drive it. `examples/checkout/` is a project in that layout, and
> `spec/` models DomainForge itself.
>
> Phase 4 (lifecycles, rules and flows) is built: state machines with
> analysis and simulation, CEL rules with sample payloads, field
> constraints and flows, each rule classified by how generators enforce it.
>
> Phase 5 (generation) is built: `gen all` writes OpenAPI 3.1 and one JSON
> Schema 2020-12 file per object into `gen/`, deterministically, and `gen
> trace` maps any generated line back to the model element it came from.
> `examples/checkout/gen/` is the example's output.
>
> Phase 6 (the TUI) is built: the Domain, Schema and Generate workspaces
> (an object's lifecycle and rules editable in its tabs), the command
> palette, the problems panel, undo, responsive layouts, four themes and
> the mouse (below). Its exit test, `task tui:smoke`, drives the real
> binary in a pseudo-terminal through the core journey. Since then the
> Flows workspace (state machines as a diagram, a table and a simulator;
> flows as swimlanes) is built too.

## Build

You need Go 1.27.4+ and [Task](https://taskfile.dev). Linux and macOS only.

```sh
task build                 # dist/domainforge (cgo-free)
task wasm:smoke            # dist/domainforge.wasm, run as a browser would
task tui:smoke             # the TUI journey, keyboard only, in a pseudo-terminal
task check                 # everything CI runs
```

## Try it

Semantic search embeds queries through any OpenAI-compatible embeddings
server (`POST {embed.url}/embeddings`): llama-server, Ollama or Workers AI.
DomainForge links no model runtime, so the binary is static. The server must
run the model the database was built with, EmbeddingGemma 2. Before trusting
a server, DomainForge embeds one stored term and compares the vectors; a
different model is refused and search falls back to keyword results.

Build a database, install it, start a server, then search. Building with
vectors needs the server too; `KEYWORD_ONLY=1` skips it.

```sh
llama-server --embeddings -m path/to/embeddinggemma-2-Q8_0.gguf --port 8080 &
task db:build MODEL=path/to/embeddinggemma-2-Q8_0.gguf   # dist/db/v1/
./dist/domainforge db pull --from dist/db/v1/schemaorg-30.1.db
export DOMAINFORGE_EMBED_URL=http://127.0.0.1:8080/v1
./dist/domainforge embed status   # check: ok, similarity 1.0
./dist/domainforge schema search "customer purchase with line items"
./dist/domainforge schema show Order
./dist/domainforge schema tree OrderStatus
./dist/domainforge mcp            # the same operations as MCP tools on stdio
```

`embed pull` downloads the exact GGUF the database names, for a local server
to load. With no `embed.url`, search is keyword only.

Or keep releases in `./data`, the local stand-in for the data bucket:
`task db:data MODEL=…` builds into it, and with
`DOMAINFORGE_DB_URL=file://$PWD/data` the first schema command installs the
database by itself. After that, `--offline` works (a server on localhost is
still used).

For servers that need a key (Workers AI), put the key in
`DOMAINFORGE_EMBED_API_KEY`, or name another variable with
`embed.api_key_env`; keys are never config values, and are sent only over
https or to localhost. `embed.url` and `embed.api_key_env` come from flags,
the environment or your user config, never a project's `domainforge.yaml`,
so a cloned repo cannot send your key or queries elsewhere. Ollama and Workers AI need
`embed.model` set to their name for the model. Workers AI hosts EmbeddingGemma
300m, not EmbeddingGemma 2, so it fails the vector check against today's
database.

The JSON envelope, problem codes and exit codes are specified in
[docs/contract.md](docs/contract.md).

## A project

A project is a directory of YAML files
([docs/project-format.md](docs/project-format.md)). Start one, describe the
model in one document, apply it, and check it:

```sh
mkdir shop && cd shop
domainforge init Checkout --namespace com.example.checkout
domainforge apply -f ../examples/checkout/model.yaml --dry-run   # the diff, nothing written
domainforge apply -f ../examples/checkout/model.yaml
domainforge validate                  # exit 1 on errors; warnings and info don't fail
domainforge export > model.yaml       # the whole model as one document, with identities
# edit model.yaml, then:
domainforge apply -f model.yaml       # adds and updates; never deletes
domainforge fmt                       # after hand edits: fix stale names, canonical form
```

Then generate the API and schemas from it:

```sh
domainforge gen diff                        # what would change, as diffs (MCP: generate)
domainforge gen all                         # gen/openapi.yaml and gen/schemas/<Object>.json
domainforge gen trace gen/openapi.yaml:120  # which model element that line comes from (MCP: trace)
domainforge gen targets                     # each target's settings and whether it is up to date
domainforge gen settings                    # each target's keys as domainforge.yaml sets them, with problems (works when gen: is broken)
domainforge gen locate Ordering.Order       # every generated line that comes from it
domainforge gen disable jsonschema          # gen all skips it (gen.jsonschema.enabled in domainforge.yaml)
domainforge gen set openapi pagination offset  # a target's setting or output, checked; gen unset goes back to the default
```

Generation refuses while `validate` reports errors, and never overwrites a
generated file edited by hand without `--yes`; settings (path style,
pagination, how lifecycle transitions are exposed, …) go under `gen:` in
`domainforge.yaml` ([docs/project-format.md](docs/project-format.md#generation)).

`apply` matches elements by identity (the `meta:` URIs `export` writes),
else by name, and warns about elements the document leaves out instead of
deleting them. Over MCP the same operations are `project_init`, `validate`,
`model_get`, `model_apply` (the document is passed inline) and `model_fmt`.

`init --template` starts from a template instead of nothing: `crud`,
`commerce` (the checkout example), `booking` or `event-sourced`; each
validates and generates as it is. Projects as a whole (CLI only):

```sh
domainforge init Rooms --template booking --project rooms
domainforge project list                     # the projects you created or opened, newest first
domainforge project show rooms               # counts, problems, last generation, generators
domainforge project edit --namespace org.acme.rooms --project rooms   # rewrites every meta URI
domainforge project duplicate rooms suites --name Suites              # new identities, no gen/
domainforge project archive rooms            # kept in the list; the TUI opens it read-only
domainforge project delete suites --confirm-name Suites --yes         # only DomainForge's own files
```

The list lives in `projects.json` in the data directory (not a config key).

Or build it up one element at a time. Every write takes `--dry-run`; adds
take `--if-not-exists`; removals need `--yes` (on a terminal they ask):

```sh
domainforge init Checkout --namespace com.example.checkout
domainforge term add Order --definition "A customer's request to buy products." --synonym Purchase
domainforge req add --title "Place an order" --status accepted --acceptance "The total is the sum of the lines."
domainforge context add Ordering --description "Taking and tracking customer orders."
domainforge context add Payments
domainforge context relate Ordering Payments --kind customer_supplier --role downstream
domainforge object add Ordering.Order --kind aggregate --description "A customer's purchase."
domainforge object field add Ordering.Order id uuid --identity
domainforge object field add Ordering.Order placedAt datetime --description "When it was placed"
domainforge object field add Ordering.Order status string --enum draft,placed,paid
domainforge req link REQ-001 Ordering.Order
domainforge schema suggest Ordering.Order                 # types for the object
domainforge schema map Ordering.Order schema:Order
domainforge schema suggest Ordering.Order                 # now: properties for each field
domainforge schema map Ordering.Order.placedAt schema:orderDate
domainforge object show Ordering.Order                    # fields, mapping, references, problems (--source: its YAML)
domainforge object mv Ordering.Order Payments --dry-run   # references follow; nothing written
domainforge rm Ordering.Order.status                      # lists what would break; add --yes
```

Lifecycles, rules and flows are part of the model too
([Machines, rules and flows](docs/project-format.md#machines-rules-and-flows)):

```sh
domainforge machine add Ordering.Order --field status       # the Order#lifecycle machine
domainforge machine state add Ordering.Order Draft --initial
domainforge machine state add Ordering.Order Placed
domainforge machine state add Ordering.Order Paid --terminal
domainforge machine transition add Ordering.Order Draft Placed --event OrderPlaced   # creates the event
domainforge machine transition add Ordering.Order Placed Paid --event OrderPaid
domainforge machine analyze Ordering.Order                  # unreachable states, dead ends, overlapping guards
domainforge machine simulate Ordering.Order --event OrderPlaced --event OrderPaid
domainforge object field add Ordering.Order items integer --min 1 --max 99
domainforge rule add Ordering.Order --expression "status == 'draft' || items > 0" --message "A placed order has items."
domainforge rule case add R-001 --payload '{"status": "placed", "items": 0}' --expect fail
domainforge rule test R-001                                 # exit 1 if a case is not what it expects
domainforge rule list                                       # kind and enforcement: native, extension, docs
domainforge flow add Ordering.PlaceOrder
domainforge flow step add Ordering.PlaceOrder PlaceOrder --actor Customer --aggregate Order --event OrderPlaced
```

Rules and guards are CEL, type-checked against the model; `validate` runs
every rule's cases.

`scripts/checkout.sh` (`task example`) builds the whole checkout example
this way and checks it against `examples/checkout`. Over MCP, agents add
and change elements with `model_apply` and use `model_rm`, `model_rename`,
`schema_map`, `schema_unmap`, `schema_suggest`, `rule_test` and
`machine_simulate` for the rest.

## The TUI

`domainforge` with no command opens the TUI when stdin and stdout are
terminals (elsewhere it prints help), and so does `domainforge tui
[--workspace domain|schema|generate|projects|flows|rules]`. It is a
lazygit-style frame: numbered list panels on the left, the selected item's
detail on the right, the command log and the keys of what has focus at the
bottom.

The Domain workspace lists `[1]` Contexts, `[2]` Objects of the selected
context (◆ aggregate, ● entity, ○ value object, ↯ event, ⚙ service; ⇄ when
mapped to schema.org), `[3]` Language and `[4]` Requirements. An object's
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

The Projects workspace (`g p`) lists `[1]` Recent projects (name, path,
when last opened and a problem badge; archived ones dimmed) and `[2]`
Templates. A project's tabs are Overview (counts, problems, last
generation, git state), Activity (its git log) and Settings (name,
namespace and schema.org release, `e` edits them; the generators are
switched in Generate). `n` creates a project (name, directory, template,
schema.org release; `enter` on the last field creates and opens it), `o`
or `enter` opens one (the whole session switches to it, with a fresh undo
history), `D` duplicates, `r` renames, `a` archives (reversible; an
archived project opens read-only), `d` removes it from the list or deletes
its files (after showing how many and asking for its name), `x` removes it
from the list.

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

| Key | Action |
|---|---|
| `j`/`k`, arrows, `<`/`>` | move; top and bottom |
| `tab`/`shift+tab`, `1`-`4` | next or previous panel; focus panel N |
| `enter`/`l`, `esc`/`h` | open the main pane; back |
| `[`/`]`, `{`/`}`, `g` + letter | main-pane tab; workspace; go to (`g d` Domain, `g s` Schema, `g o` Generate, …) |
| `/` | filter the focused list (`esc` clears) |
| `n`, `e`, `E` | new (inline form), edit inline, edit long text in `$EDITOR` |
| `d`, `r`, `y` | delete (asks, naming what breaks; Cancel is the default), rename (references follow), copy the reference |
| `m`, `L`, `s` | move an object to another context, link a requirement, find a schema.org type |
| Fields table | `n` adds a row, `e` or `enter` edits a cell, `tab` moves between cells, `space` toggles Req, `.` marks a field custom, `E` its description |
| `f`, Lifecycle tab | open an object's lifecycle in Flows (one without a lifecycle opens its Lifecycle tab); in the tab, `n` adds the lifecycle, a state (on a state row) or a transition (on a transition row), `c` edits a transition's guard, `I`/`T` mark a state initial or terminal, `d` removes, `y` copies the reference |
| Rules tab | `n` adds a rule, `c` a test case to the rule under the cursor, `t` runs its tests (the result shows until the project changes), `d` removes, `o` opens the rule in the Rules workspace |
| `:` or `ctrl+p` | the command palette: every action with its key and CLI form, the model's elements, schema.org types and recent picks; `enter` runs or goes, `tab` previews |
| `u`, `ctrl+r` | undo, redo: the session's model edits, restored byte for byte (generated files are not on the stack; a change on disk to a file on it clears it) |
| `!`, `@`, `+`, `R` | problems panel (`enter` goes to the source, `.` applies a quick fix, `f` filters by severity), command log, screen mode (normal, half, full), reload |
| `?`, `q`, `ctrl+z` | help, quit (it waits for a write in flight), suspend (from a job-control shell) |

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
opens the file). A flow shows as a swimlane: one row per step (actor,
command, aggregate, event, policy), each failure and its compensation
indented under it, a reference to no object marked ✖ in its cell (a
failure's event on the failure's row), one to an object of the wrong kind
⚠. `enter` (or `l`) drills into the main pane, on a flow its steps; `o`
opens the machine, state or transition in Domain's Lifecycle tab (`esc`
comes back). In the main pane's Diagram and Table, `j`/`k` move the
highlighted state and the verbs act on it; arriving from `[3]`, its
transition stays highlighted (and `c`, `d` act on it) until `j`/`k`.

| Flows key | Action |
|---|---|
| `n` | a new state (`[1]`, `[2]`) or transition (`[3]`); in a flow, a new step (its aggregate and event are picked from the model's objects) |
| `a` | a transition from the focused state |
| `c` | edit the highlighted transition's guard: it is type-checked against the object and the event's payload as you type (`rule check`; for a new transition on a new event, against the event the add creates, which has no fields), its problem shown under it |
| `x` | simulate from the focused state: pick an event allowed now and its payload (inline JSON); each step shows its outcome and every guard's pass or fail; `enter` the next event, `backspace` takes one back, `E` edits the object's payload in `$EDITOR`; nothing is written |
| `I`, `T`, `r`, `d` | mark the focused state initial or terminal, rename it (transitions follow), delete the state, transition, machine or flow (asks first, saying what goes with it: a machine's states and transitions, a flow's steps and failure paths) |
| `o` | open the machine, state or transition in Domain (`esc` comes back) |
| `e`, `F`, `d`, `r` | in a flow: edit the step, add a failure to it, delete the step or the failure, rename the step |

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
the rule made of it, an evaluation's CEL error under it; S's proposal),
Output (where it lands in each generated file, by `gen locate`: the
`x-domainforge-rules` entry, a field's keywords, a guard's lifecycle
entry; `enter` opens the line in Generate) and Links (the requirements it
satisfies). Tests run only when asked: nothing evaluates a case on a
reload.

| Rules key | Action |
|---|---|
| `n` | a new rule: its object (picked), a CEL expression (checked as you type; `↑`/`↓` pick a completion and never leave the field, `tab`/`enter` move on), message and severity; in the Tests tab a new case, in Links a new link |
| `e` | edit the rule (expression, message, severity), or a guard; in Tests the case under the cursor |
| `t`, `T` | run this rule's cases, or every rule's (`rule report`: each case's result, errors included) |
| `S`, `a` | propose a valid and an invalid sample from the object's types and constraints, with what the rule makes of each (`rule scaffold`); `a` adds the ticked ones as cases in one write, expectations prefilled (a sample the rule does not catch, or cannot evaluate, starts unticked); `v` shows the samples in full |
| `L`, `d` | link a requirement the rule satisfies (`rule link`); `d` deletes the rule with its cases (asks first), in Tests the case, in Links the link (`rule unlink`, after a confirm) |
| `o`, `y` | open the rule, field or transition in Domain (`esc` comes back); copy its reference |
| `/` | filter `[1]` or `[2]` (`enter` keeps it, `esc` clears it) |
| `enter`, `.` | on `[3]`: go to the problem's rule (its Tests for a failing case); its quick fix (a type error opens the editor, a failing case runs the tests) |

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
| mapping view | `space` accepts the row's suggestion (or unmaps), `←`/`→` other candidates, `a` accepts every one scoring 0.6 or more, `x` marks the field custom, `r` sets its type to the object mapped to the property's expected type, `esc` back to the object in Domain |

`s` on an object pre-fills the query with `type:`, its name and its
description; the Fields table's schema.org cell then suggests the mapped
type's properties for the field.

At 120×36 and up the full frame shows (the command log from 30 rows); at
80–119 columns the left stack is 28 columns, tab labels are short and the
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
Duplicate arrives later.

The Generate workspace (`g o`) runs a dry run as soon as it opens (and
again after any change): `[1]` Targets (enabled, output, up to date,
stale, edited or never), `[2]` Outputs of the dry run (`+` new, `~`
changed, `=` unchanged, `−` removed, with line counts) and `[3]` History
(`git log` of the generated files). The main pane shows the focused
output's Diff (unified; side by side from 140 columns), Preview (the whole
file, numbered and highlighted), Trace (the model elements the line under
the cursor comes from), Lint (the generators' findings) and Settings (the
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

`H` (the brief's post-generate hook) is not configurable yet: `gen:` has
no hook key.

## The browser playground

The playground runs the real CLI, compiled to WebAssembly, in a browser tab.
It is internal for now and runs locally:

```sh
task web:serve            # builds dist/domainforge and dist/web, then serves http://127.0.0.1:8765
```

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
type-check its guard editor; a rule's type error or failing case puts the
`rule edit`/`rule report` command in the command bar (there is no Rules
workspace in the browser). In the Fields table `.` marks a field custom
(deliberately unmapped) or not. Every
edit is one CLI command, shown on the "Last:" line, so the page teaches the
CLI as you click; the command bar still runs anything (`;` focuses it
from any workspace; the Log workspace, `g l`, shows its output).

An object's Lifecycle tab edits its state machines as the TUI does: each
machine's states and transitions are rows (`enter` focuses them, `j`/`k`
move). `n` on an add row adds a lifecycle, a state or a transition; `enter`
on a state starts a transition from it (From, To, the event, an optional
guard); `I`/`T` mark a state initial or terminal; `c` edits a transition's
guard; `r` renames a state (its transitions follow) or a machine; `d`
removes a state, transition or machine after a confirm. The event is picked
from the context's events (type to filter); an event that does not exist
yet is made only by choosing "+ create new event". A guard is highlighted
as you type, completes field paths (`self.`, `event.`, embedded objects;
`↑`/`↓` pick) and is type-checked on each pause (`rule check`), with the
result under the field.

The Schema workspace (`g s`, or `s` on an object in Domain) searches
schema.org as you type: Hybrid, Keyword or Semantic, the CLI's query
prefixes (`type:`, `prop:`, `k:`, `s:`, `sub:Type`), each result with its
score, K/S match markers and why it matched (`w`). The selected type shows
its definition, breadcrumb, properties and the project's objects mapped to
it (Used by). Opened from an object, `m` maps the object to the type and the
Properties tab maps its fields: `space` checks a suggested row and `m` maps
the checked ones, `a` accepts every suggestion scoring 0.60 or more; each is
one `schema map` (or `unmap`) on the "Last:" line, undoable from either
workspace. `c` creates an object from the type in Domain's form.

The Generate workspace (`g o`) runs `gen all --dry-run` as soon as it is
shown and after every change: [1] Targets (`space` enables or disables
one), [2] Outputs (each file of the dry run: `+` new, `~` changed, `=`
unchanged, `−` removed, `!` stale, `✎` edited by hand) and the file's tabs:
Preview, Diff (`J`/`K` between hunks; `s` or the toggle shows it side by
side, old left and new right, when the workspace is at least 1100 px wide,
and the page remembers the choice), Trace (`t` traces the line under the
cursor to the model element; enter goes there in Domain), Lint (the run's
findings) and Settings (the target's `gen set`/`gen unset` keys, undoable).
`x` dry-runs one target, `X` all; `w` writes what the dry run showed, asks
before replacing a file edited by hand, and refuses (then runs the dry run
again) when the model or the outputs changed since. Domain's Trace tab opens
a generated line here. There is no git in the browser, so no history or
commit: export the zip and commit from the CLI.

Export .zip (header) downloads the open project as a zip that opens
unchanged in the CLI: unzip it and `domainforge validate` passes and `gen
all --dry-run` finds nothing new. The same project always zips to the same
bytes; "Generated specs only" keeps just `gen/` and its manifest. Import
takes such a zip (or a zipped project folder) or one apply document
(`.yaml`/`.json`, which is `init` then `apply -f`) into a new project; it
checks the archive first (at most 10 000 entries, 16 MiB per entry, 256
MiB in all, no links, no paths that climb out) and imports nothing when it
refuses, saying why.

Schema search, show, tree, suggest and validation's term checks go to the
server's `/api/schema/*`, backed by your local database (`domainforge db
pull` first) and your `embed.*` settings; the browser downloads nothing.
`domainforge serve` listens on loopback only (`--addr 127.0.0.1:0` picks a
port; anything else needs `--allow-remote`, and over plain http a remote
page gets no storage). `task web:smoke` drives the page in headless Chrome
(`task web:chrome` fetches the pinned build into `~/.cache`).

## Agents

Coding agents can drive DomainForge through the CLI or over MCP:

```sh
domainforge agent describe --json            # every command: flags, input/output JSON Schemas, exit codes
domainforge agent describe --op 'object add' # one command
domainforge agent init --skill               # AGENTS.md section + .claude/skills/domainforge/SKILL.md
claude mcp add domainforge -- domainforge mcp
```

`agent init` writes only between `<!-- domainforge:begin -->` and
`<!-- domainforge:end -->` in `AGENTS.md` (creating the file if needed), so
rerunning it after an upgrade refreshes the guidance and leaves the rest of
the file alone. It also prints MCP config snippets for other clients.

## The spec

`spec/` is DomainForge modelled as a DomainForge project (namespace
`dev.sandwichlabs.domainforge`): the Modelling, Schema, Generation and
Tooling contexts, the glossary of the words we use (and `SpecForge`, which we
don't), and requirements for each roadmap slice and product rule. Change it
with the CLI (`domainforge … --project spec`); CI and `task test` fail if it
stops validating.

## Configuration

Settings resolve in this order, first match wins:

1. command flag
2. `DOMAINFORGE_*` environment variable
3. the project's `domainforge.yaml`
4. the user config file: `--config`, else `$DOMAINFORGE_CONFIG`, else
   `~/.config/domainforge/config.yaml` (`$XDG_CONFIG_HOME` is honoured)
5. built-in default

Every key has an environment variable: `DOMAINFORGE_` plus the key in
capitals with dots as underscores. Files use the same keys, nested:

```yaml
# ~/.config/domainforge/config.yaml
embed:
  url: http://127.0.0.1:8080/v1     # DOMAINFORGE_EMBED_URL
  model: ""                         # DOMAINFORGE_EMBED_MODEL; empty sends the database's model ID
  api_key_env: DOMAINFORGE_EMBED_API_KEY
db:
  url: file:///path/to/domainforge/data   # DOMAINFORGE_DB_URL
  auto_pull: true
offline: false
output: text                        # text | json | yaml
```

| Key | Default |
|---|---|
| `output` | `text` |
| `no_input` | on when stdin is not a terminal |
| `offline` | `false` |
| `db.url`, `db.dir`, `db.auto_pull` | empty, `<data dir>/db`, `true` |
| `embed.provider` | `openai` (or `none`) |
| `embed.url`, `embed.model` | empty, empty |
| `embed.api_key_env` | `DOMAINFORGE_EMBED_API_KEY` |
| `embed.dir` | `<data dir>/models` |
| `tui.theme`, `tui.mouse`, `tui.glyphs` | `auto`, `true`, `auto` |

`domainforge config list` shows every key's value and where it came from
(flag, env, project, user or default); `config get KEY` shows one, `config
set KEY VALUE` writes the user config file (keeping its comments), and
`config path` shows which files are read. `embed.url` is printed as scheme
and host only.

`embed.url`, `embed.api_key_env`, `db.url` and `db.auto_pull` are
user-only: a project's `domainforge.yaml` that sets them is an error (a
cloned repository must not choose where queries, keys and database
downloads go, or whether a command downloads). `tools/dbbuild` (and the
`task db:*` builds) read the `embed.*` keys the same way, with their own
flags on top.

## Layout

See [CLAUDE.md](CLAUDE.md) for the architecture and conventions.

## Licences

The code is yours to license (no LICENSE file yet). The schema.org
vocabulary in the database is CC BY-SA 3.0; each database records the
attribution in its `meta` table, and anything that publishes the database
file must carry it.
