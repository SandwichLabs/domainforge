# TLA+: the tla target

The `tla` target writes [TLA+](https://lamport.azurewebsites.net/tla/tla.html)
specifications of the model's behaviour, for TLC, the TLA+ model checker:
which states a machine can reach, whether a flow can get stuck, whether a
rule can hold at all. It is **off unless enabled** (`gen enable tla`), so
a project's outputs do not change until it asks; `gen tla` runs it either
way. A check is **bounded, not a proof**: integers, strings and lists range
over the small sets the settings give, and every generated file says so in
its first lines.

The target's settings are in [generation.md](generation.md#output-and-settings), how its
modules are checked (`gen check`, TLC, `task tla:check`, the Go checker) in
[tla-checking.md](tla-checking.md), and the flow semantics it translates in
[project-behaviour.md](project-behaviour.md#what-a-flow-means).

- [Rules for changing the target](#rules-for-changing-the-target)
- [The rule the translation keeps](#the-rule-the-translation-keeps)
- [Files](#files)
- [Semantics](#semantics)
- [A machine is its status field's value](#a-machine-is-its-status-fields-value)
- [A machine module](#a-machine-module)
- [A flow module](#a-flow-module)
  - [Several runs](#several-runs)
  - [Locks in several runs](#locks-in-several-runs)
  - [spec/'s RenameProject and DeleteProject with the lock](#specs-renameproject-and-deleteproject-with-the-lock)
- [Effects in TLA+](#effects-in-tla)
- [A rules module](#a-rules-module)
  - [Domains](#domains)
- [Rules modules: groups, parts and narrowed integers](#rules-modules-groups-parts-and-narrowed-integers)
  - [The state space is one part per group](#the-state-space-is-one-part-per-group)
  - [Narrowed integers](#narrowed-integers)
  - [Narrowing's caps](#narrowings-caps)
  - [The pilot](#the-pilot)
- [CEL to TLA+](#cel-to-tla)
- [Exact decimals and time ticks](#exact-decimals-and-time-ticks)
  - [Exact decimals in TLA+](#exact-decimals-in-tla)
  - [The over-cap fallback](#the-over-cap-fallback)
  - [Time ticks](#time-ticks)
  - [What changed in the fixtures](#what-changed-in-the-fixtures)
  - [Rejected, for the record](#rejected-for-the-record)

## Rules for changing the target

The rules every change to the target keeps (they were CLAUDE.md's; the
sections below give the detail):

- **Off unless enabled** (`Target.Off`): while off and not enabled
  (`Config.Idle`), `gen targets`, `gen locate` and `project delete` do not
  generate it, and `gen trace FILE` generates only the target that writes
  FILE (tests: `Deps.generated`).
- **Total and linear on any model**: Take/Fire once per instance and event,
  a later run's copy its own; a flow's runs × parts × instances capped
  before it is built; modules over 4 MiB are not written.
- **From CEL's checked AST, never from text**: guards and rules are
  translated from `expr.Checker`'s output.
- **Over-approximate, never under**: what does not map, or maps only
  inexactly (CEL's binary doubles, a decimal with no declared `scale:` in
  arithmetic, a time literal finer than `time_ticks`, a field that is not
  required, anything under a comprehension's binder), over-approximates as
  an independent unknown at the nearest position on the boolean spine
  (root, `&&`/`||`/`!` operands, boolean `?:` branches) outside every
  binder.
- A guard that may err stops the event (a flow's Take/Fire carry an error
  boolean per such guard).
- An optional field an effect sets is read exactly only under its presence
  flag (known written), the unknown otherwise.
- **Trust**: a "holds" is trustworthy only in a module with no unknowns,
  and witnesses in one with unknowns are marked optimistic.
- Every domain and `Initial` has an `ASSUME … /= {}`.
- **The differential module** (`TestTLA_DifferentialGolden`, CEL's own
  results as ASSUMEs) is how a new construct is proven: add it there.
- Every TLA+ name goes through the module's used-set (`tlaNames`).
- Flow semantics are the ones in project-behaviour.md
  ([What a flow means](project-behaviour.md#what-a-flow-means)); change
  them there first.
- **Effects**: an inexact one takes any value of its field's domain; a
  field another machine of the object sets has a `Havoc_` action in a
  machine module (checks are about `Move`); a module whose effects may
  leave the bounds has `CONSTRAINT InBounds` and checks
  `INVARIANT InBounds`, and every holds there (properties and witnesses
  alike) is trustworthy only if InBounds also holds, otherwise optimistic
  (`internal/gen/tla_effects.go`).
- **The expect file**: `task tla:check` runs each check alone and compares
  with `scripts/tla-expect.txt`, which lists every check as `violated` or
  `holds` with TLC's distinct-state count (`states=`) and a violated
  invariant's trace length (`depth=`; a violated run is on one worker,
  where the count is deterministic): a change is a finding to fix or list
  with its reason, and a count that moves is one too (`task tla:update`
  rewrites the file in place, comments kept; a new, gone or flipped check
  needs its reason). The checker seam (`TLA_CHECKER`, `TLA_SCOPE`, the
  Go checker's command line and JSON verdict) is in
  [Running TLC](tla-checking.md#running-tlc).
- **The Go checker** (`internal/tlacheck`) must agree with TLC on every
  verdict, whole state space's count and violated invariant's depth of the
  generated modules and of `docs/specs` (a violated invariant's `states=`
  depends on TLC's successor order and is not compared for it); its
  results must not depend on its workers (each BFS level merged in one
  fixed order: `TestCheck_ParallelIsDeterministic`) and its seen-set is
  exact (a fingerprint match is confirmed by the states' bytes): keep both.
  `TestTLA_GoCheckerAgreesWithTLC` checks that in `go test`, so a
  generator change that leaves the Go checker's subset, or a new expect
  line, shows there first. A construct the generator starts to emit is
  added to the checker (and its tests) with it, never approximated.
- **`domainforge gen check`** (CLI only; a gate, `--report` for the data)
  checks what the model generates now with it
  ([Checking the TLA+](tla-checking.md#checking-the-tla-gen-check)): a
  should-hold check violated or not finished fails it, a witness never
  does, every result carries its module's trust (`optimistic` with
  unknowns, inexact effects or `InBounds` not holding), and its caps come
  from `Deps.CheckCaps` (the playground's are `bridge.BrowserCheckCaps`).

## The rule the translation keeps

What cannot be translated exactly is
over-approximated, never under-approximated: it becomes an independent
**unknown** (a free boolean the check tries both ways), so the
specification allows at least every behaviour the model has. A result
reads accordingly:

- a **violation** is a trace TLC found; in a module with no unknowns it is
  one the model has, and in a module with unknowns it may need an unknown
  to take a value the model never gives;
- a property that **holds** is trustworthy only in a module with **no
  unknowns**: there it holds for every value within the bounds; with
  unknowns it may hold only because an unknown let a transition fire;
- so **witnesses** (a state reached, a step's event taken, a flow's end, a
  rule satisfied) and **liveness** (`AlwaysTerminates`) in a module with
  unknowns are **optimistic**. Such a module says so in its header, in its
  `.cfg`s, and after each witness's comment ("optimistic: this module has
  unknowns").

## Files

Files (default output `gen/tla/`), one module per machine, per flow
(`flows: true`) and per object with expression rules, each with a TLC
configuration:

| File | What it is |
|---|---|
| `<Context>_<Object>_<machine>.tla` | the machine: its states, one action per transition, `Next`, `Spec` |
| `<Context>_<Flow>.tla` | the flow, with the machines it drives inlined |
| `<Context>_<Object>_rules.tla` | each rule as an operator over a record of the object's fields |
| `<Module>.cfg` | the bounds, `SPECIFICATION Spec` and the properties that should hold |
| `<Module>.witness.cfg` | (`witnesses: true`) invariants a check should violate: each violation is a trace that reaches a state, takes a step's event, ends a flow or satisfies a rule |

Module names are escaped and allocated through one set per run, compared
ignoring case (file names on macOS); every name inside a module goes
through one set per module: a character outside `[A-Za-z0-9_]` becomes
`_`, a name with no letter takes an `x`, and a TLA+ keyword, an operator of
the standard modules (`Nat`, `Seq`, `Len`, `Print`…), a `WF_`/`SF_` prefix
or a name the generator defines itself (`Init`, `Next`, `vars`,
`TypeOK`…) is prefixed `x_`; two names that escape alike take a number
(`Draft_2`). Record field names have their own set per object. Model text
in a comment is one line of printable ASCII with no `(*` or `*)`; a model
value TLA+ strings cannot hold (anything but printable ASCII) is written
escaped and made distinct (`"caf??~1"`), in one pool per module with
the enum, state and literal values. No ULID, timestamp or build
information is written, so a second run changes nothing, and every line
traces like any other target's. A module over 4 MiB is not written
(`gen.tla_too_large`, warning).

## Semantics

Semantics are the model's own: a machine as in
[Machines](project-behaviour.md#machines), a flow as in [What a flow
means](project-behaviour.md#what-a-flow-means). Transitions change the state and the
fields their effects set ([Effects](#effects-in-tla) below), and in a
machine module a field another machine of the object sets may change at
any step; every other field keeps the value it starts with (any value within the bounds, or a
flow instance's `with:` value), and an event's payload is any value each
time it is delivered. Every
transition whose guard holds may fire (TLC explores each; `machine
simulate` fires the first listed, and `validate` warns of two that can
fire together, `machine.overlapping_guards`). A field that is not
`required` (nor an identity) may be absent from a value: reading it is a
CEL error, which blocks a guard and fails a rule (as `machine simulate`
does), so such a read is an unknown. A guard that errs stops the whole
event (no transition after it in declaration order fires): in a flow
module each guard with unknowns has a third outcome, an error boolean
(`u_N` in its step's `\E`), and `Take`/`Fire` of a transition require
that it, and no earlier candidate from the same state, errs, so an event
can be blocked by an error and the step take its failure path. A machine
module leaves that out, which over-approximates (a transition may fire
whenever its guard can hold).

## A machine is its status field's value

A machine is modelled by its status field's value, so the value must
tell its states apart, be text and be the machine's own: a machine bound to
the same field as another (`machine.shared_field`), a machine whose states share one value
(`OnHold` and `On_Hold` against an enum `on_hold`: `machine simulate`
tracks the state's name and tells them apart) or whose status field is
not text gets no module, and no flow driving it does
(`gen.tla_state_collision`, error; `validate` warns first,
`machine.state_mismatch`, `machine.field_type`). Another machine's status
field, read by a guard, is a free field in a machine module (any value of
its type) but that machine's state in a flow module that drives it.

## A machine module

A machine module has `VARIABLES status` (the state, as the status
field's value: `"placed"`) and `self` (a record of the fields its guards
read; left out when they read none), `States`, `Terminal`, `Initial`
(with `ASSUME Initial /= {}`), `TypeOK`, `Init`, one action per transition
named `From_Event_To` (`Placed_PaymentReceived_Paid`) with the event's
payload bound by `\E ev \in D_<Context>_<Event>` when the guard reads it,
`Next`, and `Spec == Init /\ [][Next]_vars /\ WF_vars(Next)`. Its `.cfg`
checks:

| Property | Kind | Says |
|---|---|---|
| `TypeOK` | invariant | the variables stay in their domains |
| `NoDeadEnd` | invariant | a state that is not terminal always has a transition that can fire (`ENABLED Next`), for every value of the fields: guard-aware, where `machine.dead_end` only looks at the graph. A transition back to the same state counts |
| `NoTrap` | invariant | a state that is not terminal always has a transition to another state that can fire (`ENABLED (Next /\ status' /= status)`), for every value of the fields: a self loop is not progress. A state whose only transition enabled is a self loop (`Overridden -> Overridden`, its way out guarded by a condition the fields never meet) passes `NoDeadEnd` and violates `NoTrap`; a state with no transition enabled violates both |
| `AlwaysTerminates` | property (`liveness: true`, machines with terminal states) | under weak fairness every run reaches a terminal state: any cycle through two or more states violates it (a transition back to the same state is a stutter, not a step, unless its effects change a field: then it is a step, and a self loop that counts forever is a cycle); optimistic, and marked so, in a module with unknowns |
| `Reachable_<State>` | witness | `~(status = "<value>")`: violated exactly when the state can be reached with the guards as written |

`NoDeadEnd` and `NoTrap` that hold are optimistic in a module with
unknowns, like every property that holds there (an unknown may let a
transition fire that the model never fires); the comment above them says
so ("optimistic: this module has unknowns"). A violation of either is a
trace to the stuck state (read like any violation above). `NoTrap` is a
machine module's check only: a flow module's analogue is `NeverStuck`,
since a flow often ends with its machines part way through their
lifecycles, so a machine that stays put is no fault there.

## A flow module

A flow module has `pc` (the step about to run, as its command, then
`"done"`, `"failed"` or `"stuck"`, and `"interrupted"` when the flow has
interruptions; a step named like one of those takes a number), one state
variable per machine of each instance its steps drive (an implicit
instance is named after its object, `Order_lifecycle`; a declared one
after itself, `old_lifecycle`) and one record variable per instance for
the fields their guards read (`Order`, `old`): two instances of one
object are two variables each, never shared. `Init` puts each instance's
machines in their initial states, except the one its `start` names,
which starts there. Every declared instance whose aggregate has a
machine gets its variables, in declaration order before the implicit
ones, even one no step names (an interruption still moves it). Each step is `Step_<Command>`; `Take_…`
and `Fire_…` operators per machine say whether it takes an event and how it
moves, defined once per object and event in the module, whatever steps and
failure paths deliver it. The event's payload and the guards' unknowns are
bound once per step (at most 12 unknowns for all its guards; past that
each machine's guards on the event are one unknown and one error boolean
of its own, so machines still move apart), so the step either fires every listening machine
and moves on, or is blocked and takes one of its failure paths (delivering
each failure's event as compensation: `IF Take THEN Fire ELSE UNCHANGED`,
each machine on its own) to `"failed"`, or, with none, goes to `"stuck"`.
A step with `instances:` binds its payload once for all of them and
fires when every listening machine of every instance takes it (its
blocked condition is the negation of all their `Take`s together); the
12-unknown cap counts every instance's guards (counted apart, taking
nothing from the module), and past it each instance's machines collapse
as above. A collapsed machine with no guard keeps one error boolean
when a transition's effect is not exact (it may still err). A module's
unknowns (its trust, `gen check`'s `unknowns`) are the ones its text
holds: those an expression or a delivery past the cap replaced are not
counted. A failure path's or an
interruption's event goes to its targets (`instance:`, `instances:`),
else to the step's instances or, for an interruption, every instance:
one payload, each target's unknowns in a conjunct of its own.
Each interruption is an action `Interrupt_<when>` (its `when` escaped),
enabled whenever `pc` is not an end state: it binds its event's payload
once (the event happens once, so every instance sees one payload), each
instance's guards' unknowns in a conjunct of its own, moves every machine
that takes it (`IF Take THEN Fire ELSE UNCHANGED`, each on its own) and
sets `pc` to `"interrupted"`; one without an event changes only `pc`. A
flow with no steps is done at once: it has no `"interrupted"` end and no
interruption actions. Its `.cfg`
checks `TypeOK` and `NeverStuck` (`pc /= "stuck"`). Its
witnesses are `StepDelivers_<Step>` for each step whose event some machine
listens to (`~(pc = <the next step>)`: violated when a machine takes it,
so a step whose event can never be taken shows), `Reachable_done`,
with failure paths `Reachable_failed`, and with interruptions
`Reachable_interrupted`. A flow with no instances and no interruptions
gives the module it gave before, byte for byte.

### Several runs

Several runs (`runs: N`, 2 or 3; [What a flow
means](project-behaviour.md#what-a-flow-means)): the module interleaves N copies of
the flow. Run 1 keeps the names a one-run module uses; run k's variables
and actions take `_k` (`pc_2`, `old_2_lifecycle`, `Step_MarkOld_2`,
`Interrupt_The_tab_closes_2`, its own `Take_…`/`Fire_…` for its own
instances). A `shared` instance has one set of variables (named as in a
one-run module) that every run's actions read and move; every other
instance, implicit ones included, has one per run. Each action changes
its run's `pc` and leaves the other runs' `UNCHANGED`, so `Next` is any
run's next step or interruption. An interruption of run k is enabled
while run k has not ended, and its default targets are run k's instances
and the shared ones. `NeverStuck` says no run is stuck; `TypeOK`,
`InBounds` cover every run; `DoneMeansTerminal` says each run that ends
`done` leaves its instances terminal. The witnesses are run 1's (the
runs are copies, so another run's witness is run 1's with the runs
renamed), plus `Reachable_all_done`: every run ends `done` together,
which shared instances may make impossible (two tabs deleting one
directory: only one can). The header says how many runs and which
instances are shared. `runs: 1`, the default, is the module above, byte
for byte, `shared` or not. A module is linear in the runs: its size is
about N times a one-run module's, and a flow whose runs × (steps +
failure paths + interruptions) × instances passes 200,000 is not
generated (`gen.tla_too_large`, before anything is built), as a module
over 4 MiB is not written. The state space is another matter: runs
with nothing shared multiply it (two runs about square it), so a flow
whose one run is large passes a check's caps at runs 2 (the checkout
example's `PlaceOrder`, 41,616 states at one run, ends `tla.too_large`
in `gen check` at two): keep runs for small flows, or narrow the bounds. Trace comments name the
instance a step drives (`@df step … (instance old)`) and each
interruption. `DoneMeansTerminal` (a flow that
ends `done` leaves each driven machine with terminal states in one) is
defined but not in the `.cfg`: a use case often ends with its aggregate
part way through its lifecycle; add `INVARIANT DoneMeansTerminal` to check
it. There is no `FailedLeavesCompensated`: a failure path's compensation
is prose, and its event may be one no machine can take from where the
flow stopped, so "compensated" has no meaning the model gives. A flow
module inlines the machines rather than `INSTANCE` them: the flow delivers
events to one machine's transitions at a time and must tell a blocked
event apart, which a machine's `Next` cannot express.

### Locks in several runs

Locks in several runs (`holds:`, REQ-044; [the
rules](project-behaviour.md#locks-holds-and-releases)). At `runs: 1` nothing is generated for a
lock (it is never contended): no variable, no header line, no `(holds x)`
in a trace comment, so that module is the one above, byte for byte,
`holds` or not (`TestTLA_OneRunIgnoresLocks`). At runs 2 and 3 each held
instance `x` (shared, named in some step's `holds`) gets one variable,
named through the module's used set (`x_holder`): `0` when free, else the
number of the run that holds it (`TypeOK`: `x_holder \in 0..N`; `Init`:
`x_holder = 0`); every action that does not change it lists it
`UNCHANGED`. In run k:

- a step that names `x` (target, `holds` or `releases`) conjoins
  `x_holder \in {0, k}` into its fire condition: the step fires when the
  lock test and every `Take` hold, and is blocked (its failure paths, else
  `"stuck"`) on the negation of the whole, so a lock and a guard refuse
  alike. A step that just completes (no event or no machine) has the same
  two branches, the lock test alone deciding. The test is exact state,
  outside every binder: it adds no unknown, is not counted in the
  12-unknown cap, and is never collapsed with the guards;
- on success, `holds` sets `x_holder' = k` and `releases` sets
  `x_holder' = 0` (the lock test has just said it is free or k's); a step
  that leaves the run `"done"` releases every lock, as below;
- a compensation (failure path or interruption) to `x` is `IF x_holder \in
  {0, k} THEN (IF Take THEN Fire ELSE UNCHANGED) ELSE UNCHANGED`;
- every action that ends run k `done`, `failed` or `interrupted` also sets
  `x_holder' = IF x_holder = k THEN 0 ELSE x_holder` for every held `x`;
  `"stuck"` keeps them.

Soundness: the lock is modelled exactly (a holder per instance, the rules
`flow simulate --held` follows), so it adds no approximation; the guards'
unknowns are as before, and a "holds" is still trustworthy only in a module
without unknowns. **The compensation skip removes behaviour**: it is
sound only under the assumption that declaring `holds` makes, that every
writer of a held instance respects its lock. The module's header says so,
lists the held instances with the steps that hold and release them, and
says a run lets go only of its own locks; a step's trace comment adds
`(holds x)` and `(releases x)`. The locks fixture
(internal/gen/testdata/tla/locks.yaml) shows the skip deciding: `Skip`
(Take holds the worker, Idle to Busy; Finish needs it Busy; the tab
closing resets Busy to Idle) holds `NeverStuck`, and `SkipUnheld`, the
same flow without `holds`, is stuck at depth 4 (the other run's
interruption resets the worker). A module with locks also checks
`INVARIANT LockHeldByItsRun`, a self-check of the translation: for each
lock and run, the run's pc is at a step after its `holds` and before its
`releases` exactly when it holds the lock (or it is `"stuck"` there).

### spec/'s RenameProject and DeleteProject with the lock

spec/'s `RenameProject` and `DeleteProject` with the lock (measured;
tla:check runs them at runs 2): `TakeLocks` holds `old` to the run's end
and `StartRemoval` holds `dir`. RenameProject's `NeverStuck` holds over
133 states (174 before: the lock prunes the interleavings where both tabs
pass `TakeLocks`), as do `TypeOK`, `LockHeldByItsRun` and
`Reachable_all_done` (in the model two tabs never both rename one
project); its witnesses keep their depths. DeleteProject's checks hold
over 21 states (28 before: the other tab's `TabClosed` no longer moves the
holder's `Removing` to `Incomplete`), and `Reachable_failed` now takes
depth 3 (the refusal is the other tab's lock, not a payload).

## Effects in TLA+

The record variable of a machine module (`self`)
and of each flow instance holds every field a guard or an effect of its
machines reads or writes (an effect's target is always in it). A
transition with effects updates it in the same action, from the values
before the step: `self' = [self EXCEPT !.attempts = (self.attempts + 1),
!.lastReason = ev.reason]`; a transition without effects leaves it
`UNCHANGED` (in a flow, every alternative of a machine that writes the
record says `rec' = rec`, and a compensation a machine cannot take leaves
it too). Effects follow the soundness rule:

- an effect expression is translated like a guard's operand (the same
  table, values rather than booleans; an `int` set into a `decimal` field
  is scaled). An effect whose expression, or any part of it, cannot be
  translated exactly makes its field take **any value of its domain**:
  `\E n_1 \in D_f : self' = [self EXCEPT !.f = n_1]`, never a fixed
  guess, with `gen.tla_untranslated` (warning) naming the effect; in a
  flow module the transition also gets an error boolean (an effect that
  cannot be checked may err, which stops the event);
- when two machines of one instance take one event and both have effects
  on it, the fields they set take any value of their domains
  (`gen.tla_untranslated`): the alternatives are chosen per machine, and
  one record update per action is what TLC needs; a transition whose
  effect is not exact still gets its error boolean;
- **a machine module models one machine, but its object's other
  machines may set fields too**: every field of the record that another
  machine of the object sets in an effect gets an action of its own,
  `Havoc_<field> == (\E v \in F_X_f : self' = [self EXCEPT !.f = v]) /\
  UNCHANGED status`, so the guards that read it see any value at any step
  (the header says so). `Next` is then `Move \/ Havoc_…`, where `Move` is
  the machine's own transitions; `NoDeadEnd`, `NoTrap` and the fairness
  of `Spec` (`WF_vars(Move)`) are about `Move`, so a state where a sibling
  machine's effect leaves a guard unable to hold is a dead end, as the
  flow module's `NeverStuck` finds it;
- values an effect computes may leave the field's bounded domain (a
  counter past `int_max`, or its `max`). Exploration is bounded by the
  domains: the module defines `InBounds` (each record within its domain)
  and every `.cfg` of it has `CONSTRAINT InBounds`, so TLC does not
  explore past a state outside it (it still checks that state's
  invariants). **Its `.cfg` also checks `INVARIANT InBounds`, and in such
  a module every result that holds, a property or a witness, is
  trustworthy only if `InBounds` holds too** (no reachable state left the
  bounds); when `InBounds` is violated, a run was cut, and what holds
  may hold only because the states past the cut were not explored (a
  dead end one step beyond, a state reached only through it). Every
  check's and witness's comment in such a module says so ("trustworthy
  only if InBounds holds"), and so do its header and `.cfg`s. `TypeOK`
  checks the fields an effect computes by type, not by bounds (`Int` for
  integers and decimals, `Strings` for text and references, `Seq(…)` of
  the element's set for lists), so a state just past the bounds is no
  `TypeOK` violation. `gen.tla_bounds` (warning) names each exact effect
  that can leave its domain (one whose expression is not a literal and
  whose field is a number, a list, or a text or reference with an `enum`:
  a boolean, a plain text and an embedded object cannot);
- a field an effect sets keeps its other constraints as its domain at
  the start (`min`, `max`, `enum`): a value an effect computes past them
  is a state outside `InBounds` (above), not a `TypeOK` violation;
  `validate` refuses a literal effect outside them
  (`machine.effect_type`), and rules and constraints on computed values
  are `validate`'s and `machine simulate`'s;
- **presence of an optional field an effect sets.** A field that is
  not `required` (nor an identity) may be absent, and a read of it is an
  unknown (`gen.tla_optional_field`). When some effect of the object's
  machines sets it, its record also holds `has_<field>` (named through
  the record's field names), a boolean that says the field is **known
  written**: `FALSE` at the start, `TRUE` when the instance's `with:`
  sets it to a value the module writes exactly (a `with:` value it cannot
  write starts the field as any value, so its flag starts `FALSE`), and
  set `TRUE` by every effect on the field, exact or not (the effect ran); several machines' effects (`anyRecord`) and another
  machine's (`Havoc_…`) leave it as it was. On the boolean spine where
  such a read would become the unknown `u`, the translation is `(IF
  self.has_f THEN <exact> ELSE u)`, and `has(self.f)` is `(IF self.has_f
  THEN TRUE ELSE u)`: once an effect has written the field, a guard that
  reads it is exact; before, it is the unknown it was. In a flow module a
  guard whose unknowns all stand only for such reads errs only when one
  of those fields is not known written (its error boolean is `(e /\
  ~(self.has_f /\ …))`), so a step after the write is never blocked by
  an error it cannot have. The module still has the unknown (for the
  start), so its trust is unchanged; the differential module proves the
  written case exact (`\A u`, every value of the unknown). Fields an
  effect never sets, events' fields and rules modules are as before.
- a flow instance's `with:` values fix those fields of its record in
  `Init` (`(old \in D_X) /\ (old.conflicts = 0)`); a value outside the
  field's domain leaves the module with no initial state (TLC explores
  nothing; `validate` reports a value that is not a valid value of the
  field first, `flow.with_value`, by CheckInstance's exact checks, so a
  bound broken past a double's precision is caught too). A value the module cannot write
  starts as any value of its domain (`gen.tla_untranslated`, which says
  why): a list or an embedded object, a string TLA+ cannot hold, an
  integer past TLC's, or a decimal off `decimal_scale`'s grid (or with
  decimals not modelled).

There are no witnesses per effect: `Reachable_<State>` and
`StepDelivers_<Step>` already show whether an effect's transition fires,
and a guard that reads what an effect wrote is translated as any other.

## A rules module

A rules module has `Object` (the record of the fields the rules read),
`VARIABLE self` ranging over it and never changing, and one operator per
rule, `R001(o, …)`, its parameters `o` and the rule's unknowns. Its `.cfg`
checks `TypeOK`; its witnesses are `Satisfiable_R001` (`~R001(self)`:
violated when some object within the bounds satisfies the rule) and, with
two rules or more, `Satisfiable_All` (every rule at once). A witness that
holds is a finding: the rule (or the rules together, with the field
constraints) cannot be satisfied within the bounds. That is the shape of a
module whose rules all share fields (one *group*); rules that share no
field are checked over separate parts of the state space, and fields
compared only with each other and with constants range over fewer values
(*Rules modules: groups, parts and narrowed integers*, below), with the
same verdict for every rule and for the rules together.

### Domains

`Ints` (in a rules module, the set it narrows from, below) is `IntMin..IntMax` and `Lits`: every numeric
literal of the module's expressions, with a minus folded in (`-5`), with
its neighbours (±1), and every `enum` value of its `integer`, `number` and
`decimal` fields in every unit it can meet (as an integer and at the
scale: `level` in `[7, 9]` adds 7, 9, 70 and 90 at scale 1, so `double(level)
== d` is explorable). Enum values are the fields' domains, so they are
always in, before anything is computed from them (no empty-domain finding
for a field declared before the enum it meets), and never count toward a
cap.
A literal is recorded in the units of what it meets in these forms only: a
direct comparison or arithmetic with a field (a decimal beside an integer
as the integers on either side, an integer beside a decimal at the scale),
through `int(d)` and `double(i)` (in the units inside), and through a
literal factor (`i * 2 == 100` adds 50). Any other form is bounded like the
rest: `n / 2 == 50`, `-n == 100` or `n + 5 == 100` add 50, 100 or 100 as
written, not the value of `n` they need, so such a comparison may never be
true within the bounds. At most 16 expression literals: past that `gen.tla_literals`
(warning), and the module's header and `.cfg`s list the ones left out. A
literal of a part that became an unknown does not count. `Strings` is
`string_values` symbolic strings, allocated fresh from the module's pool
so none equals a model value (`"s1~2"` when an enum or literal is `s1`),
and **every string the module can compare a string with**: its expressions' literals, every `enum` value of the
fields it models and every state value, all through one pool (a value
TLA+ strings cannot hold is escaped, `"caf??~1"`, and kept apart from an
ASCII literal of that text), so a plain string field can equal an enum
field or a status; an enum value never counts toward the 32 string
literals a module takes. **Every field's `enum` is its domain**, in the
field's units: strings and refs as pooled strings, integers as written,
decimals at the scale (an enum value finer than the scale makes every read
of the field an unknown, `gen.tla_rounding`), booleans as `TRUE`/`FALSE`.
A value past TLC's integers (±2^31−1: a literal, a bound or an enum value,
at the scale) refuses the module (`gen.tla_out_of_range`, error). The domains assume a value obeys its object's `required`,
`enum`, `min`, `max` and length constraints (`machine simulate` and `rule
test` do not enforce them on a payload).
A field ranges over
its type within the bounds and its constraints: text, `uuid`, `uri`,
`email` and `ref X` over `Strings` (the `string_values` symbolic strings
and every string literal the module's expressions use), or its `enum`;
`integer` over `Ints` cut by `min` and `max` (`Within(1, 99)`) or its
`enum`; `decimal` and `number` likewise in units of 10^-`decimal_scale`
(the header states the range: `-0.02 to 0.03` at scale 2), the bounds
taken from their decimal text exactly (`min: 0.1` is 1 at scale 1, never
`ceil(1.0000000000000002)`), or not modelled (`Opaque`, one value) when it
is `off` (decimals are explored on that grid only: `0.005` is never tried
at scale 2, a bound like the others); `boolean` over `BOOLEAN`; `date`, `datetime` and `duration` not
modelled; `list T` over the sequences of at most `list_max` items (cut by
`min_length`, `max_length`); an embedded object over the record of its
fields that are read (`D_Ordering_Money == [amount : Ints, currency :
Strings]`), all of them when it is compared whole. An object that embeds
itself (through any chain) has no finite domain: it is not modelled, and
reading into it is not translated. **No set may be empty**: each field's
set (`ASSUME Within(1, 99) /= {}`, list lengths as `ASSUME Max2(0, lo) <=
Min2(ListMax, hi)`; never the record product, which TLC would build) and
`Initial` are asserted, so TLC refuses to run rather than check nothing
and report every invariant as holding, and the
generator says so first (`gen.tla_empty_domain`, warning: a field whose
constraints leave no value within the bounds, a machine with no initial
state).

## Rules modules: groups, parts and narrowed integers

Rules modules: groups, parts and narrowed integers (issue #59, item 1).
A rules module's state space was the product of every field any rule
reads, over the one `Ints` (a field compared only with `7` also ranged over
another rule's `1499..1501`): an object with a few rules over many fields
passed the checker's caps (`tla.too_large`). A rules module therefore
factors and narrows, under one requirement: **every verdict is the one the
product over `Ints` gives** (each `Satisfiable_Rnnn`, and every rule at
once), unknowns included. Machine and flow modules are unchanged (below).

- **What a rule reads** is what its translated text reads: the `o.f`,
  `o.f.g` and comprehension ranges in its operator's body. A field the
  translation reached only inside a part that became an unknown is not
  read (today such a field can stay in the record: checkout's
  `Money.amount`, read only by R-001, which is all `u_1`); it is in no
  record, no group and no class. Literals already work this way (*A
  literal of a part that became an unknown does not count*). Its set's
  `ASSUME` stays, with `gen.tla_empty_domain`, so a module refused today
  for an empty set is refused still. This is rules modules only: a machine
  or flow module's records keep every field the translation reached, as
  today.
- **Atoms.** A rule's text is a propositional skeleton (`/\`, `\/`, `~`,
  `TRUE`, `FALSE`, the unknowns, and boolean `IF`s, whose conditions are
  skeletons too) over **atoms**: its maximal subformulas of any other
  kind (a comparison, an `\in`, `InSeq`, a boolean field read, a whole
  comprehension, `Cardinality(…) = 1`). An atom is the smallest piece
  whose truth depends on fields jointly.
- **Groups** are the connected components of the rules under "reads a
  common top-level field" (a field of the object itself: `o.lines` and
  `o.total` are two, though both hold `Money`). Every rule that reads no
  field (all unknown, or constant) is in one more part, `Part_None`, which
  has one state and no group witness: its rules share nothing, so each
  rule's own witness is all there is to know.
- **Classes** are the connected components of the module's (object,
  field) pairs under "read in one atom": every field an atom reads, of any
  type and at any depth, joins one class (`o.a <= o.b`, `o.a + o.b > 7`,
  `o.a \in {o.b, 3}`, `\A v \in Range(o.xs) : v < o.n`, `Len(o.xs) > o.n`,
  `(IF o.f THEN o.a ELSE 5) > o.b`). Pairs, not paths, because a nested
  object's domain is one set wherever it occurs (`D_Ordering_Money` serves
  `total` and every `lines[i].price`): two paths to one pair share its set,
  so they share its class, which may then span parts. That only coarsens
  it, which the argument below allows.

### The state space is one part per group

The state space is one part per group. A module with one part keeps
the shape above (`Object`, one `self`, and `Satisfiable_All` with two rules
or more). With two or more, `Object` gives way to one record set per part,
`Part_<R>`, each the record of that part's top-level fields with the sets
they have today (`Part_None == Opaque` for the rules that read nothing),
and the module has `VARIABLES part, self`:

```
\* @df object TLC.Mix: rules R-030, R-031
Part_R030 == [kind : {"caf??~2", "x"}, tag : Strings]
\* @df object TLC.Mix: rules R-032
Part_R032 == [level : {7, 9}, n : Ints_1]
VARIABLES part, self
TypeOK ==
  \/ (part = "Part_R030" /\ self \in Part_R030)
  \/ (part = "Part_R032" /\ self \in Part_R032)
Init == TypeOK
Next == UNCHANGED vars
```

`part` tags each state with its part, by the part's name (`self` has a
different record shape in each part; every use of `self` is behind `part =
…`, so no two shapes are compared). States: the sum over the parts of each
part's size, where today it was the product over the fields.
`Satisfiable_Rnnn` is `~(part = "<its part>" /\ Rnnn(self))` (`\E` over its
unknowns inside). Each group of two rules or more has
`Satisfiable_Group_<R>` (`~(part = … /\ (R1(self) /\ R2(self) …))`, its
comment naming the group's rules). `R`, in a part's and a group witness's
name, is the operator of the group's **smallest rule ID** (IDs compared by
prefix, then by their trailing number as a number: `R-9` before `R-10`),
so the names do not change when rules are reordered or added to another group (a rule
joining the group with a smaller ID renames it). The module has no
`Satisfiable_All`: its header says that every rule at once is satisfiable
exactly when each part's rules are, and **`gen check` derives it**: a row
`Satisfiable_All` (`derived: true`, `of`: the checks it comes from, each
group's witness and each one-rule part's and `Part_None`'s rules'
`Satisfiable_Rnnn`) that is reached when every one of them is (its trace
their initial states joined, its states their sum), holds when one holds
(that part's rules cannot all hold), and otherwise takes the first other
verdict. With a verdict it is counted in the totals as a witness; without
one (a check it comes from erred or was not run) it is counted nowhere,
neither in the totals' errors nor in `tla.unchecked`'s count, since its
checks already are. Its text row says `(derived)`, and it adds no finding
of its own (the checks it comes from have theirs). The checks are otherwise the generator's (`TypeOK` in the
`.cfg`, the witnesses in the `.witness.cfg`); `gen trace` needs nothing
new (a part's line names its object, a group's witness its object with the
rules in its comment).

*Why the verdicts are today's.* Today's `Object` is `∏_{f ∈ F} S_f`, each
`S_f` non-empty (its `ASSUME`). Rule `Ri` reads `F_i` (above) and its
unknowns are its own operator parameters, unique in the module (named
through its one set), so `Ri(o, u_i)` depends on `o` only through `o|F_i`
and on no other rule's unknowns. The parts partition the rules and their
`F_G = ∪_{i∈G} F_i` are disjoint; every field of `F` is in one. Then `∃ o ∈
∏S, u : ∧_i Ri(o, u_i)` ⟺ `∧_G ∃ o_G ∈ ∏_{F_G} S_f, u_G : ∧_{i∈G} Ri(o_G,
u_i)`: the existentials range over disjoint variables, so they distribute
over the conjunction (in `Part_None`, over its rules one by one). Today's
`Satisfiable_All` holds exactly when some group's conjunction is
unsatisfiable, which is the derived row's rule. Likewise `∃ o ∈ ∏_F S, u_i :
Ri` ⟺ `∃ o ∈ ∏_{F_G} S, u_i : Ri` ⟺ `∃ o ∈ ∏_{F_i} S, u_i : Ri` (the other
sets are not empty), so evaluating `Ri` on its part is its projection.
Trust is per module as before: a module with unknowns is optimistic in
every part.

*Why not a part per rule.* A rule's projection `∏_{F_i}` can be much
smaller than its group's part (a chain `R1(a, b)`, `R2(b, c)`, `R3(c, d)`
is one group over `a..d`), but the group's witness needs the group's part
anyway, every check runs over the module's one state space (a witness that
holds explores all of it), and a part per rule would add `Σ_i |∏_{F_i}|`
states without making any check cheaper. A group whose part is past the
checker's set cap is refused by the checker (`tla.too_large`): every check
of the module is a `tla.check_fail` row in `gen check`, never absent. A
fallback (a part per rule for such a group) waits for the pilot's
measurements (below).

### Narrowed integers

Each class is **narrowed** or **wide**, decided by
a whitelist over its atoms' text. A class is narrowed when every operator
its atoms apply to a value is one of: the comparisons (`=`, `/=`, `<`,
`<=`, `>`, `>=`), `\in {…}`, `InSeq`, whole-list and whole-record equality,
record selection, list literals, `\o`, a comprehension's range (`\A`,
`\E`, `SelectSeq`, `Cardinality(…) = 1`, a map whose body is itself on the
list), a numeric `IF`, and a count (`Len` of `size()`) that is an operand
of a comparison whose other operand is a literal or another count. Any
other operator makes it **wide**: `+`, `-`, `*`, unary minus on anything
but a literal, `TDiv`, `TMod`, `SumSeq`, and scaling (`* Scale`, which an
integer compared or combined with a decimal, and `double(i)`, are written
with; `TDiv(d, Scale)` for `int(d)`). So does a count anywhere else: a
count that flows to where a field's value flows, through an `IF` branch,
`in`, a list literal, `\o` or an equality with a field (`(b ? size(xs + ys)
: 2) == a`, `size(xs + ys) in [a, 3]`, `[size(xs)] == ys`, `Len(o.xs) >
o.n`), since a count of a concatenation or a list literal can pass
`ListMax` (`size(xs + ys)` reaches `2 * ListMax`) and no fixed set of
constants covers it. A wide class's fields keep today's sets, over
`Ints`. Two units in one atom are no scaling: `(a > 3) == (d > 1.5)`
compares `a` with 3 and `d` with 15 and is narrowed, with both constants.
Its **free positions** are the integer and decimal places of its fields
that have no `enum`, in one record of a part: a field once per path to
it, a list's elements `Min2(ListMax, max_length)` times, multiplied along
nested lists (`lines[i].tags[j]`). `k`, its number of free positions, is
TLA+, a sum of integer coefficients times products of list factors (`1 +
ListMax`, `64`, `2 * Min2(ListMax, 1) * ListMax`), and for a class
spanning parts the largest part's (`Max2(…)`). The count is computed per
object, once (a value object reached along many paths is counted once and
its count multiplied), so it is linear in the model even where the paths
are exponential (an object with two fields of one type at every level of
depth 24 has 2^24 places, one number). Its **constants** `C` are every numeral in its atoms' text
(literals, `IF` branches, list and `in` elements, the integers a decimal
literal becomes at the scale, the 1 of `exists_one`, a divisor), the `enum`
values of its fields in their units, and the `min`/`max` of its free fields
in their units, rounded inward as their sets are.

### Narrowing's caps

`Narrow` costs about `|Ints|² · |C|` once, and `k`
is written out; past any of these a class stays wide (today's set, so
still exact, only larger) and the generator says so with `gen.tla_wide`
(info, located at the object, naming the class's fields and the cap): more
than 32 constants in the class; an `Ints` that may hold more than 256
values (the bounds' integers, each kept literal with its neighbours, and
the numeric enum values in two units); or free positions past 4,096 for
one product of list factors, or more than 16 distinct products. A class
wide for arithmetic or a count says nothing: that is the rule, not a cap.
The class's set is

```
Narrow(S, a, n) == {x \in S : x \in a \/ (IF \E s \in a : s < x
    THEN Cardinality({i \in S : i < x /\ ~(\E s \in a : i <= s /\ s < x)})
    ELSE Cardinality({i \in S : x < i /\ ~(\E s \in a : x < s /\ s <= i)})) < n}
Ints_1 == Narrow(Ints, {7, 9}, 1)
```

(its bound names are the prelude's own), that is, the values of `Ints`
that are constants, and in each gap between consecutive constants the
`k` lowest values of `Ints` there (in the gap below every constant, the
`k` highest: those nearest it). Which `min(k, |gap|)` values of a gap are
kept does not matter for exactness (the map below works onto any of them);
these are chosen so the values sit next to the constants. A free field of
the class ranges over `Ints_1` cut by its bounds and lists over
`Seqs(Ints_1)`, as today over `Ints` (`WithinOf(Ints_1, 0, 3)`,
`AtLeastOf`, `AtMostOf`, beside the prelude's). `Narrow`, those three and
the header line are written only in a module that narrows a class: one
that narrows none keeps today's prelude and header. `Narrow` is evaluated
once (a constant definition, in TLC and the Go checker), and `k` is TLA+,
so a `.cfg` that substitutes other bounds narrows from its own `Ints`
(*Running TLC*). The classes are `Ints_1`, `Ints_2`… in the order of their
first free field in the parts' records, through the module's names. A
field compared only with `7`, at the default bounds, ranges over `{6, 7,
8}`; with `min: 0`, over `{0, 1, 7, 8}`; `n` in the hostile `Mix`, compared
only with an enum of 7 and 9, over `{3, 7, 9, 70}`.

*Why narrowing keeps every outcome.* `Ints_K ⊆ Ints`, so no new value
appears and an outcome reachable over `Ints_K` is reachable today. The
converse: take any record `x` over today's sets. Atoms of different
classes read disjoint fields, so the rule's truth is a function of each
class's atoms' values, and it suffices to find, per narrowed class `K`,
`x'` over the narrowed sets agreeing with `x` on every field outside `K`
and on every atom of `K`. An atom of `K` depends on its integer values
only through their order relations with each other and with `C` (that is
what the whitelist gives: no operator but comparisons sees a value, and
the numerals it compares with are in `C`; a count is a function of those
relations and of the lists' lengths, and meets only literals and counts;
a fixed field, an enum, is a constant of `C` or not an integer; a length
is kept). So keep every fixed field and every free position whose value
is a constant (it is in `Ints` and in `C`, so in `Ints_K`), and map the
free positions in each gap `(c_i, c_{i+1})` of `C`, order-preservingly,
onto the values `Ints_K` keeps there: at most `k` distinct values lie
there, and `x` itself shows that `Ints` has at least that many there, so
`Ints_K` keeps at least as many. Every relation between positions, and
between a position and a constant, is kept. Each position stays within its
own field's bounds, because the bounds are constants, so no gap crosses
one, and in a gap the sets of all the class's free fields are `Ints` ∩ the
gap or empty. So `x'` satisfies exactly the atoms `x` does.

Why each part of that is needed (each a seed of the fuzzer, below):
**multiplicity** `k`: `o.a < o.b /\ o.b < 7` needs two values below 7, and
`50 < a < b < c < 60` beside an unrelated 55 is satisfiable today and needs
three in one gap; **the bounds as constants**: with `a.min: 55`, `b.max:
56`, `a > 50 /\ b < 60 /\ a < b` beside `d == 55` is satisfiable today (55,
56), but gaps cut only at 50 and 60 keep 51 and 54 there, both below `a`'s
`min`; **subset of `Ints`**: constants ±`k` instead would make `a > 7 /\ b
> a` satisfiable at `IntMax 3` (8, 9), which today is not (no verdict may
change); **arithmetic wide**: `a * 3 == b /\ a > 10` beside `c == 33` is
satisfiable today only through `c`'s literal, and `a * a == 2500` beside
`c == 50` likewise, and no closure of a class's own values under its
arithmetic is finite and exact, so an arithmetic class keeps today's set,
verbatim, and its verdicts are today's trivially. Results of arithmetic
are therefore never added to a pool. **counts wide**: `size(xs + ys) == a
&& size(xs) == 2 && size(ys) == 2` beside `c == 5` (lists of strings) is
satisfiable today (`a` = 4, from `c`'s literal ±1), and constants
`0..ListMax` would keep only 3 above them. Fields only under unknowns:
not read (above), so in no class.

What does not change: `Ints` and `Lits` (the module-wide literals, the
16-literal cap and `gen.tla_literals`, which stays accurate: a narrowed set
is a subset of `Ints`, so it lacks the dropped literals too), `Strings`
(not narrowed), the pools of enum values (a field read only under an
unknown still pools its enum's values), enums as domains, the `ASSUME`s
(a narrowed set is empty only where today's is), `gen.tla_out_of_range`,
the translation's text (the differential module is unchanged), and every
machine and flow module. **Machine and flow modules keep the module-wide
pool**: the argument is about one existential over a static product, and
there fields change (effects, `Havoc_…`, `InBounds`, a payload bound per
step, `with:` values), `NoDeadEnd` and `NoTrap` quantify over every value,
and a step reads values earlier steps computed; narrowing them needs a
simulation argument along traces, another slice.

The effect on the generated fixtures (`scripts/tla-expect.txt`, TLC and
the Go checker agreeing; no verdict changed, counts are distinct states):

| Module | Parts | Narrowed | Change |
|---|---|---|---|
| checkout `Ordering_Order_rules` | `Part_None` {R-001}, {R-002} | none | `Money.amount` leaves the record (only R-001's unknown reads it); `TypeOK` 1884 → 15; `Satisfiable_All` is `gen check`'s, derived (28 checks, 17 reached, as before) |
| hostile `TLC_Bag_rules` | one | none (`xs`, `k` meet `SumSeq`, `TDiv`; `d` through `int()`) | none: byte for byte |
| hostile `TLC_IF_rules` | one | `x_DOMAIN`: `Narrow(Ints, {0, 3}, 1)` | `x_DOMAIN` over {0, 1, 3}: `TypeOK` 32 → 24 |
| hostile `TLC_Mix_rules` | {R-030, R-031}, {R-032} | `n`: {3, 7, 9, 70} | `TypeOK` 200 → 18; `Satisfiable_Group_R030` (violated) |
| hostile `TLC_Vals_rules` | six | none (`level`, `d`, `d2` meet `Scale`) | `TypeOK` 82944 → 108; `Satisfiable_Group_R040` (holds: R-041 never does), `Satisfiable_Group_R045` (violated) |
| condo `Condo_CondominiumProject_rules` (the pilot, new) | {R-001, R-002, R-003}, {R-004}, {R-005} | `unitCount`, `reportChargeCents`, `daysBeforeFirstOffering` | 13,045,760 records (past the checker's set cap) → `TypeOK` 10,262, trustworthy |
| spec `Modelling_Field_rules`, `Tooling_ProjectRename_rules`; effects; differential; every machine and flow module | | | none |

### The pilot

The pilot (issue #59; reduced copies in `internal/gen/testdata/tla/`,
`condo.yaml` and `condo-relocation.yaml`, statute text cut to citations).
`CondominiumProject` as the pilot first wrote it, five rules over one
record, now checks in 10,262 states (`TestTLA_CondoPilot`, and
`tla:check`). `RelocationClaim`, three rules over one record, stays past
the cap: R-008 multiplies incomes (`householdIncomeDollars * 100 <=
pmsaMedianIncomeDollars * 120`) and R-010 subtracts rent from the fee, so
the money fields' classes are wide, and its one group (`isQualifiedTenant`
and `grossFeeDollars` join the rules) still ranges over 8.2 × 10^10
records (from 1.5 × 10^12 as one product): every check of it is a
`tla.check_fail` in `gen check`. That is the measurement the over-cap
fallback waits for; the pilot's split into child entities remains the way
to check it today.

*Future work.* **Strings per class**: equality is the only thing a string
meets, so the same argument narrows `Strings` per class (its literals, its
enum values and fresh symbolic strings), with one requirement the integers
do not have: a class needs `Min2(k, string_values)` fresh strings, `k` its
free string positions, so that as many pairwise-distinct non-constant
values exist as today's `string_values` give (Vals' 36-string pool is most
of its 108 states): the next slice. **The literal cap per class**: with
narrowing, the 16-literal cap could become per class, a larger `Ints` and so
new witnesses, all real, but a verdict change: deferred.

## CEL to TLA+

A guard or rule is type-checked by CEL itself, in the
environment `validate` uses, and its checked AST translated node by node by
CEL's types (`internal/gen/tla_expr.go`); no text is pattern-matched.
Everything is fully parenthesised.

| CEL | TLA+ |
|---|---|
| `true`, `false`, `!a`, `a && b`, `a \|\| b`, `c ? a : b` | `TRUE`, `FALSE`, `(~a)`, `(a /\ b)`, `(a \/ b)`, `(IF c THEN a ELSE b)` |
| integer literals, `+`, `-`, `*`, unary `-` | the same (`(-3)`) |
| `a / n`, `a % n` (n a non-zero integer literal, `-2` too) | `TDiv(a, n)`, `TMod(a, n)`: CEL's truncating division, not TLA+'s floor `\div` |
| `==`, `!=`, `<`, `<=`, `>`, `>=` on numbers | `=`, `/=`, `<`, `<=`, `>`, `>=`; an integer beside a double is scaled |
| `==`, `!=` on booleans, strings, enums, lists and objects of those | `=`, `/=` (an object compared whole reads all its fields, which must all be required) |
| string literals | TLA+ strings (`"EUR"`), added to the module's `Strings` |
| `x.f` on an object, a field, `self.f` (a required field) | `x.f`, `o.f` (rules), `self.f` (machines), the state variable for a machine's status field |
| `event.f` (a required field) | `ev.f`, the payload bound by the action |
| `[a, b]`, `l + m` (lists) | `<<a, b>>`, `(l \o m)` |
| `x in [a, b]`, `x in l` | `(x \in {a, b})`, `InSeq(x, l)` |
| `size(l)`, `l.size()` | `Len(l)` |
| `l.all(v, p)`, `l.exists(v, p)` | `(\A v \in Range(l) : p)`, `(\E v \in Range(l) : p)` |
| `l.exists_one(v, p)` | `Cardinality({i \in DOMAIN l : LET v == l[i] IN p}) = 1` |
| `l.map(v, e)`, `l.map(v, p, e)`, `l.filter(v, p)` | `[i \in DOMAIN l \|-> LET v == l[i] IN e]`, the same over `SelectSeq(l, LAMBDA v : p)`, `SelectSeq(l, LAMBDA v : p)` |
| `l.sum()` (integers) | `SumSeq(l)` |
| `has(x.f)` of a required field, through required links only | `TRUE` (`has(a.b.f)` through an optional `b` is an unknown) |
| at the module scale S (*Exact decimals and time ticks in TLA+*): decimal and double literals, comparisons, `-d`, `int(d)`, `double(i)`, `decimal(i)` | integers in units of 10^-S (`1.5` is `150` at S = 2), the same, `(-d)`, `TDiv(d, Scale)`, `(i * Scale)`, `i` |
| decimals with a declared `scale:`: `+`, `-`, `*`, `sum()`, `?:`, `in`, `decimals.round`, `decimals.divide` | exact integer arithmetic in units of 10^-kS (`RoundHalfUp`, `RoundHalfEven`) |
| doubles (and loose decimals): `+`, `-`, `*` of two whole numbers (`double(i)`, `2.0`) | exact: `((i * 2) * Scale)` |
| with `time_ticks`: timestamps, durations, `t ± d`, `t - t`, the UTC getters | integers of ticks (*Time ticks*) |

Anything else is **not translated**: doubles and undeclared decimals with
`decimal_scale: off`; doubles' sums, differences, products and `sum()`s
that are not of whole numbers (CEL's doubles are binary floating point:
`3.0 * x == 0.3` may be false for `x` 0.1), and arithmetic on, or a finer
value beside, a decimal with no declared `scale:` (explored only on the
grid), which is `gen.tla_rounding` (warning); a timestamp or duration
literal finer than `time_ticks`, `gen.tla_coarse_ticks` (warning); a read of, or `has()` on, a
field that is not required, `gen.tla_optional_field` (warning); string
functions and string ordering (`size(s)`, `startsWith`, `matches`, `+` on
strings, `<` on strings), timestamps and durations with `time_ticks: off`, `dyn`, maps, `null`,
list indexing (`l[0]`: an index out of range is an error TLC would stop
on), unsigned subtraction (an error below zero; uint sums and products
cannot overflow within the bounds), division by anything but a non-zero integer literal, string literals
that are not printable ASCII (or over 64 bytes, or past 32 in a module), a
value of a recursive type, the whole object where its fields are separate
variables (machines and flows), and other macros, `gen.tla_untranslated`
(warning). Each such part is lifted to the nearest boolean around it that
is **outside every comprehension and on the boolean spine** (the root,
an operand of `&&`, `||` or `!`, a branch of a boolean `?:`), which
becomes the unknown: under those, a CEL error is absorbed or passed on as
a free boolean is; anywhere else (a condition, a comparison's or `in`'s
operand, a list item) it is not, so the failure goes up to the nearest
spine position: a fresh
boolean `u_1`, `u_2`… bound by the action (`\E u_1 \in BOOLEAN`) or a
parameter of the rule's operator. One boolean inside a comprehension's
body would stand for every element at once (`xs.filter(v,
string(v).startsWith("1"))` would keep all or none), so there the whole
comprehension is the unknown. An expression with more than 12 unknowns,
or one that does not type-check, is one unknown. Integers are unbounded
in TLA+, so CEL's int64 overflow errors are not modelled.

## Exact decimals and time ticks

Issue #59, items 4 and 5, on CEL's exact `decimal`
([project-behaviour.md, Exact decimals](project-behaviour.md#exact-decimals)).
The soundness rule (over-approximate, never under; a "holds" is
trustworthy only in a module with no unknowns) needs nothing new.

### Exact decimals in TLA+

Exact decimals in TLA+ (`internal/gen/tla_decimal.go`).

- **One scale per module**: `Scale` is 10^S, S the largest of
  `decimal_scale` and every declared decimal `scale:` of the model (at
  most 6; a larger declared scale is treated as none). Every decimal and
  number field is an integer in units of 10^-S; a field whose declared
  scale is smaller ranges over the multiples it can hold, IntMin..IntMax of
  its own units within its bounds with the literals that are multiples (`{x \in
  (Ints \cup {x * 10 : x \in IntMin..IntMax}) : x % 10 = 0}` for scale 1 at
  S = 2:
  tenths from -0.2 to 0.3 for Ints -2..3, not only 0). With `decimal_scale: off`, declared
  fields are still modelled exactly; undeclared decimals and numbers are
  not (their reads are unknowns, as before).
- **Units of an expression**: a multiple k of S, fixed by its text: a field
  and a literal on the grid are 1, an int 0, a literal with more places the
  least k that holds them (`0.05` at S = 1 is k = 2: `5`), `+`, `-`, `?:`,
  `in` and list elements the largest (the others rescaled by a literal
  factor, `(o.d * Scale)`), `*` the sum, `sum()` its elements', and
  `decimals.round`/`divide` the least k whose places hold n. Comparisons
  rescale to the larger k. All of it is integer arithmetic, exact:
  checkout's R-001 is `((o.total.amount * Scale) = SumSeq([… |->
  (l.price.amount * (l.quantity * Scale))]))`.
- **Declared or loose.** A decimal with a declared `scale:` holds only its
  grid's values (payloads refuse more places), so every exact translation
  of it is the truth for every value. A decimal without one, and a
  `number`, is **loose**: CEL can hold `0.025` where the module explores
  0.1's grid. So arithmetic on a loose field (`u * 2.0 > 0.5`), and a
  comparison of a loose field with anything finer than its grid (`u ==
  0.25` at S = 1), are unknowns (`gen.tla_rounding`), never a trusted
  verdict; a loose field compared with a value on its grid (`u > 0.5`) is
  exact within the bounds, as an integer past `int_max` is a bound. A
  double operand of decimal arithmetic is exact only when it is a whole
  number (`double(i)`, `2.0`).
  Looseness follows the values: a list of loose decimals is loose, and
  so are a comprehension's variable over it, a map's or filter's result
  over it (`ps.map(l, l.p)`), and `in` or `==` with it: `0.25 in us`,
  `us.exists(a, a == 0.25)` and `us == [0.25]` are unknowns.
- **Lists of decimals** have units too: a list literal's items are
  rescaled to the finest of them (`[d, 0.25]` is `<<(o.d * Scale), 25>>`),
  a map's are its body's, a filter's its range's, and a comprehension's
  variable has its range's; `in`, `==`, `+` and `?:` with lists rescale
  the coarser side element by element (`0.25 in ds` is `InSeq(25, (LET rs
  == o.ds IN [i \in DOMAIN rs |-> (rs[i] * Scale)]))`).
- **Rounding**, by two prelude operators over integers (written only in a
  module that uses them; `internal/decimal.RoundDiv` in Go):

  ```
  RoundHalfUp(a, b) == IF 2 * Abs(TMod(a, b)) >= Abs(b) THEN TDiv(a, b) + (IF (a < 0) = (b < 0) THEN 1 ELSE -1) ELSE TDiv(a, b)
  RoundHalfEven(a, b) == IF 2 * Abs(TMod(a, b)) > Abs(b) \/ (2 * Abs(TMod(a, b)) = Abs(b) /\ TMod(TDiv(a, b), 2) /= 0) THEN … ELSE TDiv(a, b)
  ```

  `decimals.round(d, n)` with d at k is `RoundX(D, 10^(kS-n))` when kS >
  n (else d itself), rescaled to its units. `decimals.divide(a, b, n)` is
  `RoundX(A * 10^e, B)` (or `RoundX(A, B * 10^-e)`), e = n + kb·S - ka·S.
  Ties: `half_up` 2.5 → 3, -2.5 → -3; `half_even` 2.5 → 2, 3.5 → 4, -2.5 →
  -2. A divisor that is not a non-zero literal may be zero, where CEL errs:
  the part is `(IF (B /= 0) THEN <exact> ELSE u)` at its nearest spine
  position outside every binder (as a presence flag is; inside a
  comprehension the comprehension is the unknown), and in a flow module the
  guard's error boolean is `B = 0`. An effect that divides by such a value
  is not exact.
- **Limits.** CEL's 38-digit overflow is not modelled (as int64 overflow
  is not). An expression past 9 places (k·S > 9) is not translated. Every
  exact decimal expression's largest value within the bounds (Ints with
  its literals, products of them, a list's sum `ListMax` times) is checked
  once the module's Ints is known, as is every value rescaled to a finer
  unit (a comparison's, an `in`'s, a list's or a `?:`'s operand: `d -
  30000.0 < 0.0000001`) and a duration's seconds under coarser ticks
  (`ttl.getSeconds()`): one past ±2^31−1 refuses the module
  (`gen.tla_out_of_range`, error), never a TLC overflow.
- **Effects.** An effect at k ≤ 1 is exact (rescaled up); k > 1 (`d * 1.5`
  into a field at S) is not translated: CEL errs past a declared scale,
  and the grid cannot hold the value otherwise. A value off a declared
  field's multiples is outside its domain, so `InBounds` catches it. A
  `with:` decimal past the field's places or the grid starts as any value.
- **Domains** are the integers' (`Ints` in units of 10^-S); a literal that
  meets a field on the grid joins `Lits` with its neighbours; a finer one
  (k > 1) is rescaled, not a value of the domain.
- **Narrowing**: one unit per module means fields of different declared
  scales meet unscaled, so their class stays narrowable; arithmetic,
  `SumSeq`, the rounding operators and rescaling for a finer literal make
  a class wide, as before. Narrowing for linear arithmetic (a class wide
  only for `*` of two fields) is **not built, and unsound as stated**:
  narrowing keeps each value's order against the constants, not the
  distance between two free values, so `a * 3 == b` (the seed that catches
  `mutateArithmetic` in `TestTLA_RulesDomainsFuzzerCatchesBrokenNarrowing`)
  or `a * 100 > b * 120` turns satisfiable into unsatisfiable. Arithmetic on
  one free value per comparison against a constant would be sound if that
  comparison's truth-change points joined the class's constants, but it
  moves no current model much. *Backlog* (not built): **valuation
  witnesses**, one record per realizable truth assignment of a wide class's
  atoms (`CHOOSE` over the class; classes of top-level scalar fields of one
  part), sound for any operator, which would bring RelocationClaim's group
  from about 8.2 × 10^10 records to 139,264; it needs `CHOOSE` in the Go
  checker.
- **What stays `gen.tla_rounding`**: binary doubles (`number` arithmetic
  that is not of whole numbers), loose decimals in arithmetic or beside a
  finer value, `decimal(x)` of a computed double, `double(d)` finer than
  the grid. Decimal arithmetic on declared fields never is.
- **`decimal_scale`** is the grid of `number` fields and undeclared
  decimals, and the least S (default `off`, 0 to 6).
- **The differential module** has the rows: `+ - *` across places and with
  ints, comparisons with finer literals of both signs (`d * 2.0 == 0.05`,
  `>`, `>=`), `0.1 + 0.2 == 0.3`, `d * d`, `int(d * 10)`, `-d * 2`,
  `decimals.round` and `decimals.divide` at ties of both signs in both
  modes, a divisor that may be zero (`decimals.divide(1, d, 0)`, `\E u`),
  `in`, `?:`, a map's `sum()`, and a loose `u` (unknowns); effects `d +
  0.1`, `d * 2`, `-d`, `decimals.round(d * 1.5, 1)` (exact), `d * 1.5` and
  `decimals.divide(d, n, 1)` (any value). The fuzzer draws decimals with
  `scale: 1` (`decs`) in sums, products, finer literals, rounding and
  division, and a seed of them.

### The over-cap fallback

The over-cap fallback (`internal/gen/tla_fallback.go`). A group whose
records the generator estimates past the checker's set cap (10,000,000:
the product of its fields' set sizes, a narrowed integer counting its
constants and k values per gap) is checked **rule by rule**: each of its
rules is a part of its own (`Part_R008_Alone`), over only the fields that
rule reads, so each `Satisfiable_Rnnn` is still checked exactly; there is
no group witness, and `gen check` reports the group (`Satisfiable_Group_*`,
derived) and `Satisfiable_All` as **unchecked** with `tla.group_unchecked`
(warning), never a pass; the generator says so with
`gen.tla_group_fallback` (warning) and a header line. The pilot's
`RelocationClaim` (8.2 × 10^10 records as one group) now checks its three
rules alone: `TypeOK` holds and each `Satisfiable_R00n` is reached; the
three rules at once are unchecked.

### Time ticks

Time ticks (`gen set tla time_ticks day|hour|minute|second`, default
`off`: timestamps and durations untranslated, as before;
`internal/gen/tla_time.go`). CEL is unchanged (nanosecond timestamps,
UTC getters, payloads RFC 3339, `2006-01-02`, `1h30m`; OpenAPI and JSON
Schema keep `format: date`, `date-time`, `duration`). With a unit:

- **Values.** A timestamp is an integer of ticks since the epoch
  2000-01-01T00:00:00Z (UTC; fixed, so a second's ticks reach 1932 to 2068
  within TLC's integers; a literal past that refuses the module,
  `gen.tla_out_of_range`), a duration an integer of ticks. A `date`
  field's values are whole days (a UTC midnight: payloads refuse a time of
  day), `{x \in Ints : x % TicksPerDay = 0}` when a tick is finer than a
  day. Time zones and DST do not arise: CEL timestamps are instants, and a
  getter with a zone is not translated.
- **The grid is a bound.** Values finer than a tick are not explored. A
  literal that is not a whole number of ticks is an unknown,
  `gen.tla_coarse_ticks` (warning: choose a finer unit).
- **Exact**: comparisons of two timestamps or two durations (a `date`
  beside a `datetime` too), `t + d`, `d + t`, `t - d`, `t - t`, `d ± d`,
  `timestamp("…")` and `duration("…")` of string literals; the UTC getters
  of a timestamp, **0 based where CEL's are**: `getFullYear()`,
  `getMonth()` (0 is January), `getDate()` (1 based), `getDayOfMonth()` (0
  based), `getDayOfWeek()` (0 is Sunday), `getHours()`, `getMinutes()`,
  `getSeconds()` (0 on the grid when the unit is coarser: exact for every
  explored value), through prelude operators from civil days (H. Hinnant's
  `civil_from_days`, `\div` and `%` floored, written only when used); a
  duration's `getHours()`, `getMinutes()`, `getSeconds()` (CEL's: the
  whole units, truncated), the ticks multiplied by the unit's seconds.
- **CEL's errors**: a literal that does not parse (`duration('2d')`: CEL
  has no `d` unit; a timestamp outside cel-go's strict RFC 3339 shape,
  `'2024-01-01T1:00:00Z'`, a `,0` fraction or a `+24:00` offset, which
  Go's `time.Parse` alone would read) or a timestamp past year 9999 errs
  in CEL, so it is an unknown at the nearest spine position (an error
  boolean in a flow); a `with:` text is read as a payload's
  (`model.ParseTime`: those shapes, zoneless as UTC, or a date);
  `t - t` past CEL's duration range and years past 9999 cannot arise
  within TLC's integers.
- **Not translated**: getters with a zone, `getMilliseconds()`,
  `getDayOfYear()`, `int(t)`, `string(t)`, `timestamp(…)` and
  `duration(…)` of anything but a string literal.
- **Domains**: timestamp and duration fields over `Ints` (in ticks),
  each literal with its neighbours (a midnight literal also a day either
  side); in a rules module they join the integer classes (REQ-045):
  compared only with each other and with literals, a class is narrowed
  (a `date` only when a tick is a day: a narrowed gap might keep no
  midnight otherwise); `t + d` and the getters are arithmetic, so their
  class is wide. `InBounds`, `gen.tla_bounds`, presence and `with:` values
  (RFC 3339, `2006-01-02`, `1h30m`, on the grid) work as for integers.
- **Proven** by `TestTLA_TimeTicksDifferential`: each form above, CEL's
  results as ASSUMEs, under `hour`, `second` and `day`, checked by the Go
  checker (a leap day, the turn of a year and of a century, dates before
  the epoch and before 1970).

### What changed in the fixtures

What changed in the fixtures (`scripts/tla-expect.txt`; TLC and the Go
checker agreeing):

- **checkout** (`Money.amount` has `scale: 2`): R-001 is exact, so
  `Money.amount` is back in the rules module's record, R-001 joins R-002's
  group, `Part_None` is gone and the module has no unknowns: `TypeOK`
  holds over 15,996 states (from 15), `Satisfiable_R001`, `_R002` and the
  module's own `Satisfiable_All` are reached at depth 1, trustworthy (`gen
  check`: 28 checks, 17 reached, as before). The machine and flow modules
  are unchanged. With `decimal_scale` off, every checkout guard and rule
  translates now (no `gen.tla_untranslated`).
- **hostile**: R-045 and R-046 read `decimal(level) == d` (equality across
  types no longer type-checks), verdicts and counts unchanged; its
  decimals are undeclared, so the rest is as before (loose).
- **differential**: the new rows above.
- **plain pins**: checkout's plain rules module re-pinned (the
  translation changed); Oracle 2 still compares verdicts.
- **condo, effects, spec/**: unchanged (integers; no decimals; `number`
  fields only). **condo-relocation**: the over-cap fallback (above).

### Rejected, for the record

Rejected, for the record: per-field places (each field at its own
units) would make every comparison between fields of different scales a
rescaling, hence wide for narrowing; one module scale keeps them
narrowable at the cost of a finer grid for the coarser fields, which their
multiples restore.

