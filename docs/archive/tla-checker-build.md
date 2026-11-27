# How the Go checker was built, and measured

History, moved from [tla-checking.md](../tla-checking.md#how-it-was-built-and-measured): kept for the
record, not required reading.

From the feasibility study that chose it (2026-11-22 and 23; archived
whole in [archive/tla-native-feasibility.md](tla-native-feasibility.md),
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
