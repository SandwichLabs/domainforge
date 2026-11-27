# Checking the TLA+

How the modules the [tla target](tla.md) writes are checked: `domainforge
gen check` with the built-in Go checker, TLC by hand, and `task tla:check`
(the repo's own run of both against `scripts/tla-expect.txt`). What the
modules contain is in [tla.md](tla.md); the hand-written specs of
DomainForge's own protocols are in [specs/README.md](specs/README.md).

- [Checking the TLA+: `gen check`](#checking-the-tla-gen-check)
- [Running TLC](#running-tlc)
- [`task tla:check` and the checker seam](#task-tlacheck-and-the-checker-seam)
  - [Jobs and scopes](#jobs-and-scopes)
- [The Go checker (`internal/tlacheck`)](#the-go-checker-internaltlacheck)
  - [How it was built, and measured](#how-it-was-built-and-measured)
- [Reading a counterexample](#reading-a-counterexample)
- [Cost while off](#cost-while-off)
- [The checkout example](#the-checkout-example)
- [The rules-domain fuzzer](#the-rules-domain-fuzzer)

## Checking the TLA+: `gen check`

`domainforge gen check` (no MCP tool; the TUI's and the playground's
Generate Check tab run `gen check --report`, below) runs the built-in checker (`internal/tlacheck`) on every check of
every module the tla target generates, with no Java, and is the way to
check a project; TLC still works on the same files (*Running TLC*).

- **What it checks.** What the model generates now, in memory (as `gen
  trace` does): the target must be enabled (`tla.disabled`, exit 2, hint
  `gen enable tla`), and the model must have no errors (`gen.blocked`, exit
  1: what it generates then is not the model's). When `gen/tla` on disk is
  not what the model generates (a file differs or is missing, or a `.tla`
  or `.cfg` there is one the target would not write, named), the result
  says so (`stale: true` and a `tla.stale` warning, hint `gen tla`) and the
  model's modules are what is checked, never the files. It never pulls a database and reads only
  through `Files`.
- **How.** The checks are the generator's (each module's `.cfg` and
  `.witness.cfg`, in their order). A `.cfg`'s invariants run together;
  when the run stops on one, that one has its verdict and the rest run
  again without it. The first state violating any of them is the first
  violating the one named (an earlier one would have stopped the run), so
  each verdict, count, depth and trace is what a run of it alone gives
  (`TestGenCheck_GroupedRunsEqualRunsAlone`); a run that fails runs each of
  the rest alone. A property runs alone.
- **The verdict.** A check in the `.cfg` should hold: violated, it is a
  finding (`tla.violated`, an error naming the check, its depth and its
  actions, located at the `.cfg`, with the element's URI; for
  `AlwaysTerminates` it adds that a cycle may be intended, hint `gen set
  tla liveness false`). A witness (the
  `.witness.cfg`) should be violated: reached is expected and never fails;
  a witness that holds is a `tla.unreached` warning (its state, step, end
  or rule is never reached within the bounds). A check the checker could
  not finish (a cap, an evaluation error) is `tla.check_fail`; the checks
  the time budget left are one `tla.unchecked` naming `--timeout`'s value
  (verdict `unchecked` each); and a module the generator refused
  (`gen.tla_state_collision`, `gen.tla_out_of_range`, `gen.tla_too_large`)
  is `tla.unchecked` naming it and why, `--module` naming it included: all
  errors, since a gate never passes on what it did not check. A canceled
  command is `run.cancelled` (exit 4), as any other: no result for what it
  did not finish (`tla.cancelled` is the checker's own code, seen from
  `tools/tlacheck`). A model with no machine, flow or
  rule checks nothing (`tla.nothing`, info) and passes.
- **Gate or report.** It is a gate (docs/contract.md, Checks): exit 1 and
  data null when any finding is an error, the findings first; text output
  prints the result too. `--report` returns the result as data at exit 0
  whatever it found (`passed` says it), as `rule report` is to `rule test`:
  the way to read the traces as JSON.
- **The result.** `passed`, `stale`, `totals` (checks, holds, violated,
  reached and unreached witnesses, errors, and the group verdicts left
  `unchecked` by the over-cap fallback: the text summary ends "…, 2
  unchecked." then, never a bare pass), `limits`, and per module its
  file, element (`source`, `uri`), `trust`, `unknowns`, `inexact`,
  `bounded` and header `notes`, then per check: `name`, `kind`, `config`,
  `expect` (`holds` or `violated`), `verdict` (`holds`, `violated`, `error`
  or `unchecked`), `passed`, `trust`, its element, `states`, `depth`,
  `generated`, the checker's `problem` and `message` for an error, `derived`
  and `of` for a row no `.cfg` names (a rules module's `Satisfiable_All`
  over several parts, *Rules modules*), and the
  `trace`: steps naming the action (empty for the initial state) and its
  line in the module, with the variables the step changed (every one in
  the initial state), each with its `index` in the whole trace; a
  property's trace is a lasso (`loop`, the step its cycle returns to;
  `stutter`, the last state stutters forever). A trace is capped (core's
  `MaxTraceSteps`, `MaxTraceValue`): over 200 states only the first and
  last 100 are kept, a value over 1 KiB is cut on a rune boundary and ends
  in `...`, and `truncated` says so (the CLI's text and the playground show
  the gap).
- **Trust** (the rule of *The rule the translation keeps*, as data): a
  module is `trustworthy` when it has no unknowns and no inexact effects
  and, if its effects may leave the bounds (`bounded`), its `InBounds`
  holds; otherwise `optimistic`, and so is every check of it: what holds
  may not hold for the model, a witness reached may not be reachable
  there, and a violation's behaviour may not be the model's. A check with
  no verdict (`error`, `unchecked`) is `unknown`. `InBounds`
  itself is trustworthy when the module has no unknowns and no inexact
  effects. A violated `InBounds` is a finding like any should-hold check
  (the effects leave the bounds), and makes the module's other results
  optimistic.
- **Options and caps.** `--module NAME` (repeatable or comma-separated;
  an unknown one is `tla.unknown_module`, exit 3, listing them), `--max-states`
  (per check, default 5,000,000), `--max-memory-mb` (per check, the stored
  states as counted, default 2048), `--timeout` (the whole run, seconds,
  default 300) and `--workers` (default every CPU; results do not depend on
  it). Each is capped by the platform (`core.Deps.CheckCaps`: natively
  50M states, 8 GiB, an hour; in the playground one worker, 128 MiB, a
  million states, a minute, and also a million elements in one set or
  function and evaluation nested 20,000 deep, which are the platform's only); a value given over a cap is clamped, with a
  `tla.clamped` info. A canceled command stops the checker (`tla.cancelled`).

## Running TLC

Each `.cfg` sets the bounds by substitution (`IntMin <-
Default_IntMin`: TLC's configuration files cannot write a negative
number), so a check with other bounds is a copy of the `.cfg` with
`IntMax = 5`, or `gen set tla int_max 5`. With `tla2tools.jar`
(the TLA+ release; Java 11 or later):

```
cd gen/tla
java -cp tla2tools.jar tlc2.TLC -metadir /tmp/tlc -config Ordering_Order_lifecycle.cfg Ordering_Order_lifecycle.tla
java -cp tla2tools.jar tlc2.TLC -metadir /tmp/tlc -continue -config Ordering_Order_lifecycle.witness.cfg Ordering_Order_lifecycle.tla
```

`-metadir` keeps TLC's state files out of `gen/` (they would read as files
the generators did not write). `-continue` goes on past a violation, but
TLC reports one violated invariant per state, so one can hide another:
check a witness alone (a `.cfg` with only its `INVARIANT`) to know it.
`CHECK_DEADLOCK FALSE` is in every `.cfg`: a terminal state has no action,
and `NoDeadEnd` and `NoTrap` are the checks that mean something.

## `task tla:check` and the checker seam

`scripts/tla-check.sh` (a wrapper that builds `tools/tlarun` into
`dist/tlarun` and execs it with its arguments; the interface is its
environment, below, and its exit codes: 0 every run as listed, or Java
missing under `tlc`, skipped; 1 a failure; 2 a bad setting; 130
interrupted) runs every check of every `.cfg` alone and compares the results with
`scripts/tla-expect.txt`, one line a check: the verdict (`holds` or
`violated`; `finishes` for a `.cfg` with no check), TLC's distinct-state
count (`states=N`) and, for a violated invariant, its trace's length
(`depth=D`). The verdict and the numbers must all match, so a checker that
reaches the right verdict over the wrong state space fails. What each
number means (the file's header says it too):

- For a check that holds, a `.cfg` with no check and a violated
  `PROPERTY`, `states` is the number of reachable states (TLC checks
  liveness over the whole state space). It does not depend on the order of
  exploration or the workers. A state that fails a `CONSTRAINT` is not
  counted: TLC generates it and checks the invariant on it, then drops it
  (checked on a one-variable module: `x' = x + 1` under `CONSTRAINT x < 3`
  generates 4 states and finds 3 distinct).
- For a violated invariant, `states` is how many distinct states TLC had
  found when its breadth-first search stopped, on one worker. It depends on
  the order TLC generates successors in, and with several workers it
  changes from run to run. Measured on the 24 violated runs of
  `docs/specs/`: two one-worker runs were identical, while two `-workers
  auto` runs differed in 23 counts and 4 trace lengths, and 5 of their
  traces were longer than the shortest. So every run the file lists as violated
  runs on one worker, and the hand-written specs' holding runs on every
  core. `states=-` is an initial state violating it: TLC prints no count.
- `depth` is the length in states of the shortest counterexample (TLC's,
  on one worker; 1 for an initial state). It depends on no order. A
  property's trace is a lasso and has no depth in the file. TLC's "depth of
  the complete state graph search" is not recorded: it moved between
  `-workers auto` runs.

`TLA_CHECKER` picks the checker (issue #50): `tlc`, the default and the
oracle; `go`, the Go checker alone, needing no Java (`task tla:check:go`);
or `both`, where each run goes through TLC and the Go checker, any
disagreement fails, and TLC's result is compared with the file (`task
tla:check:both`). **What the Go checker must match** (issue #50, exit
criterion 1): every verdict, every whole state space's count (a check that
holds, a `.cfg` with no check, a violated `PROPERTY`) and every violated
invariant's `depth`. A violated invariant's `states=` is how far TLC's BFS
had got when it stopped, which depends on TLC's successor order: it is
recorded in the file and compared for TLC, never for the Go checker (the
script masks it, and `both` reports how many differ). `TLA_SCOPE` picks
the modules: `all` (the default), `G` (the generated ones: checkout,
hostile, condo, effects, differential, spec) or `H` (`docs/specs` alone). CI
runs `both` on G and H. The Go checker runs every run on every core
(`TLA_GO_WORKERS`, default `auto`): its results do not depend on it, a
violated invariant's count included, while TLC's violated runs stay on one
worker. `TLA_ACTUAL=FILE` writes what the runs found to `FILE`, in the
file's format, to update the numbers after a change made on purpose (with
`go`, its own violated invariants' counts), sorted in byte order (the
shell script's `sort -u` followed the locale; the comparison never
depended on the order). The pinned `tla2tools.jar` (URL and SHA-256) is in
`tools/tlarun/prepare.go`; `TLA2TOOLS_JAR` overrides its path.

### Updating the expect file

`task tla:update` (`TLA_UPDATE=1`; `tools/tlarun/update.go`) runs the same
checks and rewrites `scripts/tla-expect.txt` in place to what they found,
keeping every comment, blank line and the lines' order. Nothing is written
when any run failed. The rule:

- A check whose verdict stands and whose numbers moved is rewritten where
  it is, its `# reason` kept: a count is not a finding that needs a word.
- A check that is new, one no run found, or one whose verdict flipped needs
  a reason. `TLA_REASONS=FILE` gives them, one per line as
  `PROJECT/FILE.cfg NAME  # reason` (`NAME` is `-` for a `.cfg` with no
  check): a flipped line takes the reason as its comment, a new line goes
  after the last line of its `.cfg` (else of its project, else at the
  end) with it, and a gone line is dropped. A change without a reason, or
  a reason no change uses, refuses the update and lists each; the file is
  not touched.
- Under `TLA_CHECKER=go` a violated invariant's `states=` stays as listed
  (the Go checker's count is not TLC's) and a new or flipped violated
  invariant is refused: update it under `tlc` or `both`.
- With `TLA_SCOPE=G` or `H` only that scope's lines are touched.

Review the diff before committing it, as for a hand edit.

### Jobs and scopes

The runs on one worker (every run listed violated, and
every run of the generated modules) go `TLA_JOBS` at a time: the default is
half the cores, capped so that that many JVMs of `TLA_XMX` heap (default
`1g`, plus about 512 MiB each off the heap) fit in the memory available.
Each pooled TLC run gets `-Xmx$TLA_XMX` and still one worker, so its counts
are the serial run's; a pooled Go checker run keeps `TLA_GO_WORKERS`
(every core by default: giving each cores/`TLA_JOBS` workers was slower,
the long runs ending on two workers while the pool sat idle). The hand-written specs' runs that
explore a whole state space on every core run after the pool, one at a
time and with no `-Xmx`, as before. Every run keeps its result (and what
it printed) apart; they are collected in the job list's order and compared with
the file after sorting, so the outcome and what is printed do not depend
on `TLA_JOBS` (`TLA_JOBS=1` is the old serial run; `go test
./tools/tlarun` checks it with the test binary as a stand-in TLC and Go
checker answering out of order). TLC runs as an exec of `java` with an
argv, never through a shell, and every run (TLC, the Go checker, a
generation step) has a context deadline of 600 s: TLC's run then reports
that it did not finish over a state, the Go checker's exits 124. An
interrupt (SIGINT, SIGTERM: `gate.sh`'s `timeout`) kills the runs, removes
the work directory and exits 130. Each run gets
a copy of its module's directory (the `.tla` files and its one-check
`.cfg`), under a random name in a temporary work directory, removed when
the run ends, since runs of one module run at once and TLC writes its trace
module (`*_TTrace_<seconds>.tla`) next to the module. TLC's own switches
for that do not do: `-noGenerateSpecTE` changes the count TLC reports at a
violation, and with `-teSpecOutDir` TLC 1.8.0 fails writing the trace. Measured on 32 cores (16 jobs): G under TLC 233 s serial, 24 s
pooled; H under TLC 337 s, 272 s (its all-core holds runs are most of it);
the Go checker 5 s and 2 s on G, 167 s and 164 s on H. The port from the
shell script to `tools/tlarun` (C7b) left these times as they were.

`TLA_SCOPE=auto` is `G`, plus `H` when the change against `TLA_BASE`
(default `origin/main`; the merge base with `HEAD`, diffed against the
working tree, untracked files included) touches a file H depends on: the
specs (`docs/specs/`), the files they model (`web/worker.js`, `web/worker-lock.js`,
`web/opfs.js`, `web/session.js`, `web/app.js`, `web/projects.js`, and the
TUI's session switch: `internal/tui/model.go`, `data.go`, `input.go`,
`projects.go`, `session.go`), the Go checker (`internal/tlacheck/`, `tools/tlacheck/`)
and the script with its expect file and self-test. A base it cannot read
means all. `scripts/tla-check.sh --resolve-scope` prints what auto resolves
to; `scripts/gate.sh full` runs H only then, as two gates: `tla-h-opfs`
(`TLA_SCOPE=H-opfs`, `OpfsProjects.cfg`: the largest state space, 14
whole-space runs, about two thirds of H's time) and `tla-h-rest` (`H-rest`,
every other .cfg, so a new one lands there), each TLC against the Go checker run
by run, each under its own limit (H as one gate reached 468 to 530 s of its
540). `TLA_TIMES=1` (the gates set it) prints every run's time, TLC's and
the Go checker's, slowest first. The list is
`hPaths` in `tools/tlarun/scope.go` (with `tools/tlarun/` itself): a spec
that starts citing another file adds it there. CI keeps `all`.

The Go checker is `go build ./tools/tlacheck` (a front end to
`internal/tlacheck`, below), or the command in `TLA_GO_CHECKER`, which
takes the same arguments (to try another checker through an adapter). The
script runs it in the module's directory, once per check:

```
tlacheck -config FILE.cfg -workers N FILE.tla
```

- **Input.** `FILE.cfg` names at most one `INVARIANT` or `PROPERTY` (the
  script splits each `.cfg`). `-workers` is `1`, `N` or `auto` (every
  CPU); the results must not depend on it. The Go checker also takes
  `-timeout` (default 30m), `-max-states`, `-max-memory`, `-trace` (the
  counterexample in the JSON), `-cpuprofile` and `-memprofile` (pprof); a
  module it `EXTENDS` is read from the same directory.
- **Output.** One line of JSON on stdout, with these keys:

  ```
  {"result":"holds","check":"TypeOK","distinct_states":864,"depth":null,"generated":2268,"workers":1,"memory_bytes":1066232,"collision_probability":0}
  {"result":"violated","check":"Reachable_Paid","distinct_states":433,"depth":3,...}
  {"result":"error","problem":"tla.unsupported","message":"..."}
  ```

  - `result` is `holds` (the whole state space was explored and the check
    holds there, or a `.cfg` with no check had its `ASSUME`s hold), `violated`
    or `error`.
  - `check` is the name of the check violated, or the one checked (`""` for
    none).
  - `distinct_states` and `depth` are the numbers above. `distinct_states`
    is `null` when an initial state is the violation. `depth` is the
    shortest trace's length for a violated invariant (`null` otherwise), so
    a parallel search must still find a shortest trace.
  - `error` covers anything that checked nothing trustworthy: a parse error,
    a false `ASSUME`, a construct outside the subset (refused by name, never
    checked approximately), and a cap on states, memory or time.
    `problem` is a problem code.
  - The Go checker adds `generated` (successors computed), `workers`,
    `memory_bytes` (the most the stored states took, as counted for
    `-max-memory`) and `collision_probability`, always 0 (*Fingerprints*,
    below). No key's name ends in another's, so an adapter may read them
    with `sed`; `tools/tlarun` parses the line as JSON (the last line of
    stdout starting with `{`).
  - Anything else may go to stderr (the Go checker prints a violation's
    trace there, TLC-style).
- **Exit code.** 0 for `holds`, 1 for `violated`, 2 or more for `error`. The
  script fails on a result that does not match its exit code.

Both third-party Go checkers also follow TLC's successor order: tlago
matched every count it was measured on, and tla-go missed 5
([archive/tla-native-feasibility.md](archive/tla-native-feasibility.md#phase-0-third-party-checkers)).
`internal/tlacheck` does not copy it (11 of G's 186 violated invariants
and 21 of H's 24 stop at another count), which the criterion allows.

## The Go checker (`internal/tlacheck`)

Plain Go (`CGO_ENABLED=0`,
builds for `js`, no package-level state), written for the TLA+ the tla
target emits (scope G) and the hand-written `docs/specs` (H), and checked
against TLC on all of it (`TestTLA_GoCheckerAgreesWithTLC` in
`internal/gen` runs every check of every generated module against
`scripts/tla-expect.txt` in `go test`, with no Java;
`TestCheck_SmallHandWrittenSpecsAgreeWithTLC` the small runs of H, the
large ones are `tla-check.sh`'s; `TestTLA_GeneratedModulesStayInTheGoCheckersSubset`
loads every generated one). `Load` parses and resolves a module and the user modules it
`EXTENDS` through a `Reader` (no filesystem of its own), `ParseConfig`
reads a `.cfg`, `Check` runs the search and returns the verdict, the
counts and a trace whose steps are named by action, with the line of the
action's definition.

- **The subset.** Modules: `EXTENDS` of Naturals, Integers, Sequences,
  FiniteSets, TLC (none of TLC's operators may be used) and user modules.
  `CONSTANT(S)`, `VARIABLE(S)`, `ASSUME`, definitions with parameters,
  function definitions `f[x \in S] == e`, `RECURSIVE` (with arguments),
  `LET`, `IF`, `CASE`/`OTHER`, `\A`/`\E` over bounds, `LAMBDA` as
  `SelectSeq`'s test, sets (`{}`, filters, maps, `\cup`, `\cap`, `\`,
  `\subseteq`, `UNION`, `..`, `Int`, `Nat`, `BOOLEAN`, `STRING`, `Seq(S)`,
  `[S -> T]`, `[a : S]`), functions, records, tuples, `EXCEPT` with `@`,
  `DOMAIN`, primes of variables, `UNCHANGED` of variables and tuples of
  them, `ENABLED`, aligned `/\` and `\/` lists. `.cfg`: `CONSTANT(S)` with
  `=` (integers, strings, booleans, model values, sets of them) and `<-`,
  `SPECIFICATION` or `INIT` and `NEXT`, `INVARIANT(S)`, `PROPERTY(IES)`,
  `CONSTRAINT(S)`, `CHECK_DEADLOCK` (on by default, as in TLC). The
  specification is `Init /\ [][Next]_vars /\ WF_vars(A) /\ ...` with
  `vars` every variable; a property is `<>P`, `P` a state predicate.
- **Refused by name** (`tla.unsupported`), never checked approximately:
  `CHOOSE`, `SUBSET`, `INSTANCE`, `LOCAL`, theorems and proofs, `\X`,
  unbounded quantifiers, tuples of bound names, user-defined infix
  operators, operators as parameters, real numbers, `SF_`, `~>`, `\AA`,
  `\EE`, any other temporal formula, a subscript that is not every
  variable, `SYMMETRY`, `VIEW`, `ALIAS`, `ACTION_CONSTRAINT`,
  `POSTCONDITION`, and a definition used before it is defined (as SANY).
  One rule is stricter than SANY's: at the top level a token in column 1
  ends a definition (so a definition never runs into the next), and an
  expression continued in column 1 is a parse error, never another
  parse.
- **Semantics, as TLC's.** Integers are 32 bits (past them is
  `tla.overflow`); `\div` floors and `%` is in `0..b-1`; records and
  sequences are functions, so equal values have one form and one 64-bit
  fingerprint; `=` and `\in` between values of different kinds are an
  error, as in TLC (a model value equals only itself); `EXCEPT` outside
  the domain changes nothing. Lazy sets (`Int`,
  `Seq(S)`, `[S -> T]`, `[a : S]`, constant-level filters, `UNION`) test
  membership without enumerating. Actions: conjuncts left to right, the
  first `x' = e` of an unassigned `x'` assigns and later ones compare,
  `x' \in S` branches, a successor must give every variable a value.
  `CONSTRAINT`: a state it fails is generated and checked against the
  invariants, then dropped (neither counted nor explored). `ENABLED`, and
  the enabledness fairness asks about, count every successor, those the
  constraint drops included.
- **The search** (`store.go`, `bfs.go`). Breadth first and level
  synchronous: a level's states are expanded in rounds; workers
  (`Options.Workers`, each with its own machine, constants, decoder and
  encoder: they share nothing mutable) take chunks of 16 consecutive
  states, generate their successors, drop those already stored (the store
  is read-only while they run), check the rest's invariants, and write
  candidates in the order they were generated; the round's chunks are then
  merged in chunk order, one at a time, which assigns ids exactly as a
  one-worker FIFO search does. So ids, parents, counts (a violated
  invariant's included), the violation found, its trace and `Generated`
  are the same at any number of workers (`TestCheck_ParallelIsDeterministic`,
  and every G check on three workers in `TestTLA_GoCheckerAgreesWithTLC`),
  and a violated invariant's trace is a shortest one. An event (a
  violation, an evaluation error, a deadlock) belongs to a state: the
  earliest state's wins, as on one worker.
- **The memory cap, near it.** A round is a constant 256 chunks of 16
  states (never a function of the workers), and its new successors (each
  64 bytes as counted, plus its encoding) may take what the cap leaves
  beside the states stored when the round starts. The effective cap on
  the stored states is therefore below `--max-memory` (`-max-memory`,
  `--max-memory-mb`) by up to one round's new successors: a level whose
  4096 states have many new successors each stops earlier than its
  store alone would. Workers count into the round's budget as they keep
  candidates; past it the round stops and, on several workers, runs again
  on one against the same budget, so the candidate that crosses it, and
  the error, are the same at any number of workers (the cap cases of
  `TestCheck_ParallelIsDeterministic`; `TestGenCheck_MemoryCapDoesNotDependOnWorkers`).
  Candidate memory is counted by length, never by the buffers' capacity.
- **Storage.** A state is one canonical byte encoding of its values
  (strings and model values by their index in the run's table of every
  string the modules and the `.cfg` spell, records' names before their
  values, sets normalised), kept in a chunked arena (1 MiB chunks: no
  doubling copy) with its parent and action; a level boundary list gives
  depths. Values are decoded only to expand a state, evaluate liveness or
  print a trace, so memory is bytes per state, not a tree of Go values (on
  `OpfsProjects.cfg`, 2.77M states: 1.37 GB counted, 2.7 GB resident).
  A successor reuses the bytes of the variables it leaves as they were,
  record literals share one sorted shape, string literals are boxed once.
- **Fingerprints.** The seen-set is an open-addressing table from a
  64-bit hash of a state's encoding to its id, and every match is
  confirmed by comparing the encodings, so no collision can merge two
  distinct states: the probability TLC prints after a run (on
  `SessionSwitch.cfg TypeOK`, 3.6M states and 9.2M generated, TLC 1.8.0
  says "calculated (optimistic): 1.1E-6, based on the actual
  fingerprints: 2.8E-6": the chance that two distinct states shared a
  fingerprint, so one was never explored) is 0 here, and `tlacheck`
  prints `collision_probability: 0`. Liveness's fairness bookkeeping
  compares encodings too, and its arrays and fairness cache count against
  the memory cap with the store. The price is the arena: TLC keeps 8 bytes a
  state and its queue on disk, the Go checker keeps every state's
  encoding (about 450 bytes a state on `docs/specs`).
- **Liveness, with no tableau.** `<>P` under `WF_vars(A)`: violated when
  a strongly connected component of the `~P` states reachable from an
  initial state through `~P` states (Tarjan; a lone state counts by
  stuttering) has a fair cycle: one of its states has no `A` step that
  changes the variables (counting successors the constraint drops), or
  one of its edges is such a step. Only TLC's graph is searched: states
  and edges in the model.
- **Caps** (`Limits`, each `tla.too_large` unless said): a module's size
  (16 MiB), tokens (4M), a string (64 KiB), nesting (256), modules (64),
  definitions (65536); a `.cfg`'s size (1 MiB); distinct states (50M),
  the states' memory as counted (8 GiB: the arena, the table, the per-state
  arrays, liveness's edges and the round's candidates), one set's or function's size
  (10M elements, computed before it is built), nested operator calls
  (5000), nested evaluation of any kind (100,000: the stack's bound, calls
  times nesting), and the run's time (`tla.timeout`; `-timeout`). A run
  stops on its `Options.Context` (`tla.cancelled`), and `Options.Yield`, when
  set, is called about every 50 ms of a run (the playground's sleeps a
  millisecond, so the worker's event loop runs: a cancel, a lock callback
  or a broadcast is handled during a long check). Other codes:
  `tla.parse`, `tla.config`, `tla.extends_not_found`, `tla.assume_false`,
  `tla.eval` (an error TLC would stop on), `tla.deadlock`,
  `tla.no_initial_state` (a check would hold vacuously).

### How it was built, and measured

From the feasibility study that chose it (2026-11-22 and 23; archived
whole in [archive/tla-native-feasibility.md](archive/tla-native-feasibility.md),
with the survey of third-party checkers and the options weighed). Measured
on a 32-core machine unless said.

**Why our own.** The TLA+ it checks is ours: the generator decides what it
emits, and `docs/specs` is held to the subset above. A strict checker that
refuses anything outside the subset by name can never silently check the
wrong thing; it builds into the binary (`gen check`) and for `js` (the
playground's check), which TLC never can. The two pure-Go TLC ports
measured first (tla-go and tlago, phase 0) agreed on G (tlago run for run;
tla-go missed 3 violated runs' counts) but took 6–13 times TLC's time on
`docs/specs` on one worker and 30–90 times on every core; tlago stays
usable as a second oracle through the seam, never as a dependency.

**The liveness check needs no tableau.** Under `WF_vars(Next)`, a
behaviour can stutter forever only in a state where no step that changes
`vars` is enabled. So `<>P` is violated exactly when some state is
reachable from `Init` along a path that stays in ¬P states, and from that
state the ¬P states either contain a cycle of `vars`-changing steps or
reach a state with no such step: an SCC pass (Tarjan) over the ¬P subgraph,
linear, with a counterexample as a prefix and a loop. Every other temporal
shape is refused, so nothing is checked against the wrong semantics.

**Design.**

- A Pratt parser with TLA+'s precedence table and the bullet rule (a
  list's items end at the first token at or left of the bullet's column;
  at the top level a token in column 1 ends a definition).
- Names resolve to frames, so the evaluator never looks a name up by its
  text; a definition is used only after it is defined, unless `RECURSIVE`
  (as SANY).
- Values in one canonical form (a function on `1..n` is a tuple, on
  strings a record), so equality and a 64-bit fingerprint need no
  conversion; lazy sets are enumerated only within `MaxSetSize`, computed
  before anything is built. Constant-level definitions are evaluated once.
- Actions are enumerated in continuation-passing style over a next state
  assigned in place and undone on the way back.
- Successor order is not TLC's, which the criterion allows (a violated
  invariant's `states=` is not compared).
- The semantics G needed beyond the first inventory, each settled by a G
  check: a state a `CONSTRAINT` fails is generated, checked against the
  invariants, then dropped (`effects/Fx_Leaky1_lifecycle.cfg InBounds` is
  violated at depth 2); `ENABLED` and weak fairness count every successor,
  those the constraint drops included, and a successor equal to the state
  does not count (`Fx_Leaky2 AlwaysTerminates` holds over 4 states,
  `TLC_Trap_lifecycle` is violated); `WF_vars(A)` with `A` not `Next`
  makes a cycle of `Havoc` steps unfair while `Move` is enabled
  (`Fx_Thing_b AlwaysTerminates` holds, `Fx_Thing_a` is violated).
- Phase 2's speed came from storing states compactly (the arena and the
  confirmed fingerprints above: a tree of Go values per state spent over
  half its time in the garbage collector), level-synchronous parallel BFS
  merged in a fixed order, and fewer allocations (a successor reuses the
  bytes of unchanged variables, string ids memoised by address, record
  literals share a sorted shape, string literals and one-value frames
  boxed once: 13.8 allocations per state single-threaded).
- Fuzz targets: `FuzzLoad`, `FuzzConfig`, `FuzzCheck` (which found a
  definition referring to itself without `RECURSIVE` overflowing the
  stack: now refused, as SANY does).

**Agreement on G** (`TLA_CHECKER=both TLA_SCOPE=G task tla:check`, and
`TestTLA_GoCheckerAgreesWithTLC` against the expect file), as phase 1
left it:

| Project | Runs | Verdicts | Whole-space counts (holds, finishes, violated properties) | Violated invariants' depths | Violated invariants' partial counts (not compared) |
|---|---|---|---|---|---|
| checkout | 29 | 29 agree | 11 of 11 | 18 of 18 | 18 equal |
| hostile | 93 | 93 agree | 32 of 32 | 61 of 61 | 56 equal, 5 differ |
| effects | 90 | 90 agree | 43 of 43 | 47 of 47 | 47 equal |
| spec | 88 | 88 agree | 30 of 30 | 58 of 58 | 54 equal, 4 differ |
| differential | 4 | 4 agree | 2 of 2 | 2 of 2 | 2 differ |
| **G** | **304** | **304** | **118 of 118** | **186 of 186** | **175 equal, 11 differ** |

(The 3 violated `PROPERTY` runs of G count as whole-space runs; an initial
state's violation, `states=-`, counts as equal.) Time on G, wall clock
with generation and the self-test: TLC 190 s (almost all JVM start-up), the
Go checker alone 7 s, both 195 s; the `go test` differential 1.5 s, 10 s
under `-race`.

**Agreement on H** (`TLA_CHECKER=both TLA_SCOPE=H`): 64 of 64 runs agree on
the verdict, all 40 whole-space counts and all 24 violated invariants'
depths; no run hits a cap; 21 of the 24 partial counts differ (not
compared). Wall clock on the same 64 one-check runs, back to back, in
seconds (TLC at the script's workers: `auto` for runs that hold, 1 for
violated runs):

| `.cfg` | runs | TLC | Go, every core | Go, the script's workers | Go peak RSS |
|---|---|---|---|---|---|
| OpfsProjects.cfg | 14 | 154.4 | 86.9 | 163.8 | 2.6 GB |
| OpfsProjects.three.cfg | 9 | 42.1 | 32.4 | 34.6 | 1.7 GB |
| SessionSwitch.cfg | 10 | 61.2 | 24.9 | 25.2 | 1.4 GB |
| OpfsProjects.noticeid.cfg | 1 | 24.8 | 2.9 | 30.2 | 1.0 GB |
| OpfsProjects.read.cfg | 6 | 20.2 | 10.4 | 10.4 | 0.8 GB |
| the other 9 | 24 | 35.6 | 7.3 | 18.1 | ≤ 1.1 GB |
| **all** | **64** | **338** (5:39 wall) | **165** (2:45) | **282** (4:43) | |

The Go checker's results do not depend on its workers, so the script runs
it on every core for every run (`TLA_GO_WORKERS`, default `auto`); TLC
cannot do that for its violated runs without changing their counts.
Memory: the most counted was 1.37 GB, on `OpfsProjects.cfg` (2.77M states,
about 490 bytes a state), resident 2.0 times the count on 32 workers; on a
33 MB run (checkout's flow at `decimal_scale 2`) 2.1 times on one worker
and 2.9 times on 32 (Go's heap target, and each worker's buffers).

**The baseline it replaced**: TLC 1.8.0 on 4 cores, 2026-11-22, 160 checks
violated and 100 holding over 261 runs in 16 min 55 s wall clock (50 min
11 s CPU), nearly all of it `docs/specs`.

**Still open** from the study's exit criteria (1, 4 and 5 hold): an agreed
CI period with both checkers (CI's tla job runs both on G and H), and
tlaplus/Examples models that fit the subset as extra differential cases.

## Reading a counterexample

TLC names each step of a trace by its action
and where it is written (`<Placed_PaymentReceived_Paid line 57, col 3 to
line 59, col 40 of module Ordering_Order_lifecycle>`); every action and
operator has a `\* @df <element>` comment above it, and `gen trace` maps
the line back to the model:

```
$ domainforge gen trace gen/tla/Ordering_Order_lifecycle.tla:57
gen/tla/Ordering_Order_lifecycle.tla:57  (status = "placed") /\
  transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid  contexts/ordering/objects/order.yaml:52
    machine Ordering.Order#lifecycle  contexts/ordering/objects/order.yaml:29
      object Ordering.Order  contexts/ordering/objects/order.yaml:1
        context Ordering  contexts/ordering/context.yaml:1
          project Checkout  domainforge.yaml:2
```

and `gen locate <element>` lists the TLA+ lines of an element (once `tla`
is enabled).

## Cost while off

`Generate` runs only what is asked: `gen targets`
reports a target that is off unless enabled, and is not, without
generating it (no files, state `never`) unless the manifest lists files
of it: then it is generated and reported as it is (disabled, its files,
and `stale` when they are not what the model generates), `gen trace
FILE` generates only the target that writes `FILE`, and `gen locate`
leaves such a target out.

## The checkout example

The checkout example leaves `tla` off, so its committed `gen/` and
`domainforge.yaml` are what every other test reads; its TLA+ with `gen
enable tla` and `gen set tla decimal_scale 2` is the reference output,
`internal/gen/testdata/tla/checkout/`, a golden (`go test ./internal/gen
-update` rewrites it). `task tla:check` (`scripts/tla-check.sh`, CI job
`tla`) downloads the pinned `tla2tools.jar` (TLA+ v1.8.0, by SHA-256, into
`data/tla/`) and runs TLC on:

- the example, generated that way (checked to be the golden byte for
  byte);
- a hostile fixture (`internal/gen/testdata/tla/hostile.yaml`: names TLA+
  reserves, values its strings cannot hold, every way a flow ends, each
  translated construct);
- the pilot's wide aggregate (`internal/gen/testdata/tla/condo.yaml`, issue
  #59: a rules module in parts with narrowed integers);
- the effects fixture (`internal/gen/testdata/tla/effects.yaml`: an effect
  that may leave the bounds, one that is not TLA+, a `with:` start and a
  later guard reading what earlier effects wrote, two machines with
  effects on one event);
- `spec/` (DomainForge modelled in DomainForge), generated with `gen tla`
  in a copy, with `gen set tla runs 2` there, so its flows are checked
  as two tabs (its shared instances: one project directory two tabs
  act on): `tla` stays off in spec/ as in the example and its settings
  are the copy's (`gen:` is no part of the export an apply round trip
  compares), and spec/ commits no generated output;
- the hand-written specifications of DomainForge's own protocols,
  `docs/specs/*.tla` ([docs/specs/README.md](specs/README.md));
- the **differential module** (`internal/gen/testdata/tla/differential/`,
  written by `TestTLA_DifferentialGolden`, so Go tests need no Java): each
  translated construct and the reviewed repros, evaluated by real CEL on
  a fixed sample of values, as `ASSUME R(v) = <CEL's result>`, or, with
  unknowns, `ASSUME \E u : R(v, u) = <CEL's result>` (an unknown may only
  over-approximate); each effect that translates exactly, as `ASSUME
  E(v, ev, st) = <CEL's value>`.

## The rules-domain fuzzer

The rules-domain fuzzer (`internal/gen/tla_rules_fuzz_test.go`; Go
only, no Java) checks *Rules modules: groups, parts and narrowed integers*
on random models, since a domain that loses a value turns a satisfiable
rule into a false "unsatisfiable" that no golden would show.

- **A case** is an object of 1 to 4 fields (integer with or without `min`
  and `max`, integer `enum`, decimal at scale 1, boolean, string with or
  without `enum`, lists of integers, of strings and of an `Item` value
  object with an integer `v` (with or without bounds), some with
  `max_length: 1`, one `Item`, one optional integer), sometimes a `.cfg`
  that substitutes a larger `IntMax`, and 1 to 3
  rules from a grammar of depth at most 3 (comparisons, arithmetic, `/` and
  `%` by a literal, unary minus, `in`, `size()`, `all`, `exists`,
  `exists_one`, `filter(…).size()`, `map(…).sum()`, numeric and boolean
  `?:`, `int()`, `double()`, `has(self.f)`, a string function, which is an
  unknown, `!`, `&&`, `||`), literals from -4..12 and 50, 55, 100, at small
  bounds (`int_min` -1 or -2, `int_max` 1 or 2, `list_max` 1 or 2,
  `string_values` 1 or 2). A case comes from a PCG seed, and under
  `-fuzz` from the fuzzer's two numbers.
- **The original domain** is today's: each field's set over the plain
  module's own `Ints` (`IntMin..IntMax` and its `Lits` line) cut by its
  bounds (rounded inward from their text), or its `enum`; strings over its
  `Default_Strings`; lists up to `list_max` (or `max_length`); decimals
  built from their text; an optional field also absent. A field whose set
  is empty is left out of the records. A case past the record cap (2,000
  in `go test`, 20,000 under `-fuzz`) or whose rules do not type-check is
  skipped and another drawn.
- **Oracle 1, CEL by brute force**: each rule, each group and all the rules
  at once, evaluated by `internal/expr` (an error is false) on every
  record, against `internal/tlacheck` on the module: satisfiable by CEL
  implies the witness is reached, always (unknowns only add); in a module
  with no unknowns, also the converse, and the witness's record (from the
  trace, the fields its part lacks given any value) satisfies the rule by
  CEL.
- **Oracle 2, before and after**: the plain module (`rulesOpts.plain`, a
  test-only switch on the generator, never package state, pinned byte for
  byte to the modules the generator wrote before this change by
  `TestTLA_PlainRulesModulesArePinned`, `testdata/tla/plain`) against the
  new one: every `Satisfiable_Rnnn` equal (errors too), each group's
  witness equal to the same conjunction written over the plain module's
  operators, and the plain `Satisfiable_All` equal to the derived one; and
  the new `TypeOK`'s state count **exactly** the sum of its parts' sizes,
  computed in the test from each field's set (the domain, or `Narrow`'s
  definition applied to it in Go, `goNarrow`, with the module's `C` and
  `k`).
- **Determinism**: every case generated twice, byte for byte.
- **Seeds**, run before the random cases (each must run): the argument's
  cases (`days <= 7` beside 1500 and 2500, `a < b && b < 7`, three in one
  gap, the `min: 55`/`max: 56` gap, `a > 7 && b > a` at `int_max 3`, `a * 3
  == b` beside 33, `a * a == 2500` beside 50, `a + b > 7`), the count-flow
  trio (`(b ? size(xs + ys) : 2) == a`, `size(xs + ys) in [a, 3]`,
  `[size(xs)] == ys`) with `size(xs + ys) == a` and counts meeting counts,
  the documented forms (`n * 2 == 100`, `n / 2 == 50`, `-n == 100`, `n + 5
  == 100`, `a / -2`, `a % 3`), the hostile rules' constructs (`exists`,
  `exists_one`, sums of maps and of a negation, `in` and concatenation,
  numeric `?:` with `/` and `%`, `int(d)` and a literal finer than the
  scale, a string function beside `k == 1`, a string against an enum, an
  integer against an integer enum, a decimal enum and `double(level) ==
  d`), two units in one atom, `min: 0.15` at scale 1, a bound not in
  `Ints`, optional reads, `from != to`, two field-less rules, an empty `C`
  (`a < b && b < c`), chains in the top and bottom open gaps, a list of
  objects with a nested integer, a shared pair whose class takes `k` from
  the larger part, `k` from the largest of three parts along lists (`p:
  Item`, `xs: list Item` of `max_length: 1`, `ys: list Item`: `ys.exists(a,
  ys.exists(b, a.v > 10 && a.v < b.v))` needs two values in one gap, its
  record cap raised to 25,000), two groups sharing one class, more than 16
  literals, and a `.cfg` that substitutes `IntMax`. A seed may raise its
  record cap.
- **The self-test**, `TestTLA_RulesDomainsFuzzerCatchesBrokenNarrowing`,
  breaks narrowing six ways (`rulesOpts.mutate`: `k` always 1, the bounds
  not constants, arithmetic narrowed, counts narrowed, `k` from one part
  instead of the largest, a list's elements counted once) and asserts some
  seed fails under each. The caps and the per-object count have their own
  tests (`TestTLA_NarrowingIsCapped`, `TestTLA_NarrowingIntsCap`,
  `TestTLA_NestedPositionsStayLinear`: module size linear in the depth,
  counted, not timed), as do the names (`TestTLA_PartNamesAreStable`: the
  same under any order of the rules, `R-9` before `R-10`).
- **Budget**, as counts, never time: the seeds and 40 random cases from a
  fixed seed (10 under the race detector, a `race` build tag), each
  check capped at 200,000 states, with a guard that the random cases
  narrowed, split into parts, had witnesses checked by CEL and had
  unknowns. `FuzzTLA_RulesDomains` is the open-ended run: `go test
  ./internal/gen -run '^$' -fuzz FuzzTLA_RulesDomains -fuzztime 10m`; a
  failure it finds stays in `testdata/fuzz` as a regression case.

Each `INVARIANT` and `PROPERTY` of each `.cfg` runs alone (so none hides
another; a run stops at its first violation, and one that reports none
must have explored its whole state space), and every run must finish
over at least one state (a false
`ASSUME`, a parse error or any TLC error but a violation fails). The
result is compared with `scripts/tla-expect.txt`, which lists every check
as `violated` or `holds`: a new violation is a finding to fix or list with
its reason, and a check that holds is listed too, so a vacuous pass
shows. It skips with a message when `java` is missing.

The example's `PlaceOrder` flow: `PlaceOrder` places the order (the
declared instance `order`) when its guard `size(lines) > 0` holds
(`Len(order.lines) > 0`); `CapturePayment` delivers one
`PaymentReceived` to `payment` and `order` together (`instances:`), so
its payload is bound once and the step fires only when the payment is
captured (`event.amount == amount`, `Payment.amount` required) and the
order paid (`event.amount == total`, `Order.total` required) at once;
every guard translates, so the flow's module has no unknowns. The flow
ends `done` (an order with lines and a payment of its amount and the
order's total) or `failed` (at `PlaceOrder`, an order with no lines,
which stays in `Draft`; at `CapturePayment`, an amount that is not both:
its failure path delivers `Payments.PaymentDeclined` to `instances:
[order, payment]`, so the payment is declined and the order cancelled),
`NeverStuck` holds and every step and end witness fires, all trustworthy
within the bounds. The
rules module keeps one unknown: R-001 computes with decimals
(`l.price.amount * double(l.quantity)`, summed), which CEL's binary doubles
may round (`gen.tla_rounding`). R-001 is then all unknown and reads no
field, so it is in `Part_None` beside R-002's part (`lines`, `total`):
no `Satisfiable_All` in the module, `gen check`'s derived one instead. TLC's shortest `failed` trace is the
order with no lines, failing at `PlaceOrder`.

