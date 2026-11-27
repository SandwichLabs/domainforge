# Checking TLA+ without the JVM: a feasibility study

> **Archived 2026-11-24.** Kept as the record of the decision. What is still in force (the subset, the
> design, the measurements, what remains open) is in [tla-checking.md](../tla-checking.md#the-go-checker-internaltlacheck)
> and [tla-checker-build.md](tla-checker-build.md). The sections it names below as generation.md's (*Running TLC*, *The Go
> checker*, *Reading a counterexample*) are now [tla-checking.md](../tla-checking.md)'s; the CLAUDE.md rules it
> cites are in [tla.md](../tla.md#rules-for-changing-the-target).

Status: study, 2026-11-22; phase 0 (the oracle's counts, the checker seam and the third-party measurements) done the
same day: see *Phase 0: third-party checkers*. Phase 1, `internal/tlacheck` for the generated modules (G), done: see
*Phase 1: internal/tlacheck for G*. Phase 2, H at TLC's speed and the product (`gen check`, the playground's
check), done: see *Phase 2*.

**Question.** `task tla:check` and the CI `tla` job run TLC from `tla2tools.jar` (v1.8.0) on Java 11 or later. Users
who enable the `tla` target are told to run the same jar (generation.md, *Running TLC*). Can DomainForge check its
TLA+ in Go (preferred: static, `CGO_ENABLED=0`, builds for `js`) or Rust (acceptable as a second binary), with no
JVM anywhere?

**Answer.** Yes, and on two timescales:

- **Short term.** Two pure-Go TLC reimplementations now exist (tla-go, tlago). Both build here with
  `CGO_ENABLED=0`. Both are weeks old and say they do not yet match TLC.
- **Long term.** We can afford to write our own checker. DomainForge needs a small, fixed piece of TLA+, plus one
  liveness property that reduces to a graph search. Our own checker for that piece is roughly 10–12k lines of Go
  (tests included) and 8–12 engineer-weeks.

Recommendation: try the existing Go checkers against our suite (a few days), and in parallel build our own
`internal/tlacheck`, limited to that piece of TLA+. Rust gives us nothing Go doesn't here; see the options below.

## 1. What we check today

The generated modules come from `scripts/tla-check.sh` and the hand-written ones from `docs/specs/`.
`scripts/tla-expect.txt` lists 260 checks. TLC runs each one on its own:

| Project | Source | Checks (violated / holds) | Notes |
|---|---|---|---|
| checkout | `examples/checkout`, tla enabled | 18 / 9 | must equal `internal/gen/testdata/tla/checkout` byte for byte |
| hostile | `internal/gen/testdata/tla/hostile.yaml` | 58 / 24 | names TLA+ reserves, every way a flow can end |
| spec | `spec/` (dogfood) | 58 / 26 | |
| differential | `internal/gen/testdata/tla/differential` | 2 / 1 | CEL's own results as `ASSUME`s; written by a Go test |
| specs | `docs/specs/*.tla` (OPFS projects, TUI and page session switch) | 24 / 40 | hand-written; millions of states; `-workers auto` |

A full run of `tla:check` in this container took **about 17 minutes** on 4 cores (baseline below). Nearly all of
the time is the hand-written specs. The generated modules finish in seconds each, and most of that is JVM start-up.

**`tla-expect.txt` already works as an oracle without Java.** It records TLC's verdict for every check, so any
replacement checker can be validated against it without running Java again. Since phase 0 it also records TLC's
distinct-state count for each run, and the trace length of each violated invariant, so a checker that reaches the
right verdict over the wrong state space fails (generation.md, *Running TLC*).

## 2. The TLA+ we actually need

The generator's output is deliberately narrow (CLAUDE.md, *The `tla` target*; generation.md, *TLA+*). I took an
inventory of `internal/gen/tla*.go`, the generated goldens and `docs/specs/*.tla`.

**G, the generated modules:**

- **Modules:** `EXTENDS Integers, Sequences, FiniteSets, TLC`, and one user module extending another
  (`FlowSplit EXTENDS S_Split`). From `TLC`, the generator only reserves names such as `Print`; it calls nothing.
- **Constants:** `CONSTANTS` replaced in the `.cfg` (`IntMin <- Default_IntMin`), and `ASSUME`.
- **Values:** integers (the generator keeps literals within ±2^31−1), strings, `BOOLEAN`, records, sequences, and
  functions on `1..n`.
- **Sets:** `..`, `\cup`, `\notin`, `\subseteq`, set filters `{x \in S : P}`, set maps `{e : x \in S}`, `UNION`,
  record sets `[f : S]`, function sets `[1..n -> S]`, and `Cardinality`.
- **Expressions:** `IF`, `LET`, `LAMBDA` (with `SelectSeq`), `\E`, `\A`, `DOMAIN`, `Len`, `Head`, `Tail`, `\o`,
  `\div`, and `RECURSIVE` (`SumSeq`).
- **Actions:** primed variables, `UNCHANGED`, `\E ev \in D : …` over event payloads, and the unknown booleans
  `\E u_N \in BOOLEAN`.
- **Invariants:** state predicates, plus `ENABLED Next` (in `NoDeadEnd`).
- **Temporal:** only `Spec == Init /\ [][Next]_vars /\ WF_vars(Next)` and one property shape,
  `AlwaysTerminates == <>(P)`.
- **`.cfg` directives:** `CONSTANTS`/`<-`, `SPECIFICATION`, `INVARIANT`, `PROPERTY`, `CHECK_DEADLOCK FALSE`.

**H, the hand-written specs (adds to G):** heavy use of `EXCEPT` (over 100 uses), `CASE`, `Append`, `SelectSeq`,
`Naturals`, function constructors `[t \in Tabs |-> …]`, model values (`Tabs = {t1, t2}`, `NoTab = NoTab`),
membership in `Seq(S)` (an infinite set, so it can only be tested, never enumerated), and invariants only (no
`PROPERTY`). Their state spaces are millions of states, so speed and parallel search matter here.

**Never needed:** real numbers, `\EE`/`\AA`, `SF_`, `~>`, `[]<>`, arbitrary temporal formulas, `SYMMETRY`, `VIEW`,
`CONSTRAINT`, `ALIAS`, `CHOOSE`, `SUBSET`, `INSTANCE … WITH`, PlusCal and TLAPS proofs.

**The liveness check needs no tableau.** Under `WF_vars(Next)`, a behaviour can stutter forever only in a state
where no step that changes `vars` is enabled. So `<>P` is violated exactly when some state is reachable from `Init`
along a path that stays in ¬P states, and from that state the ¬P states either contain a cycle of `vars`-changing
steps or reach a state with no such step. That is an SCC pass (Tarjan) over the ¬P subgraph: linear time, with a
counterexample as a prefix and a loop. TLC's general liveness machinery is its hardest part (it has shipped
multi-worker unsoundness bugs, #971); this check never needs it. Every other temporal shape is refused with an
error, so nothing is ever checked against the wrong semantics.

## 3. What exists (November 2026)

This is from web research, with repository metadata fetched the same day. The numbers the projects claim are their
own, not reproduced. Line counts and builds marked as checked were done here.

| Project | Lang | Does | Exhaustive | Maturity | License |
|---|---|---|---|---|---|
| [tla-go](https://github.com/upamune/tla-go) | Go | Reimplements TLC and the PlusCal translator: BFS, simulation, liveness, symmetry | yes | created 2026-10-30, about 1★, no release; README: "a successful check does not yet guarantee the same result as Java TLC". **132k lines of Go; builds with `CGO_ENABLED=0` (Go 1.27): checked** | MIT |
| [tlago](https://github.com/glycerine/tlago) | Go | Port of SANY and TLC: liveness, traces, distributed mode, CommunityModules embedded | yes | created 2026-10-18, 3★; "full Java TLC parity is still being reconciled". **310k lines of Go; builds with `CGO_ENABLED=0`: checked** (only its test vectors use cgo) | MIT |
| [prudence](https://github.com/jwriteclub/prudence) | Go | Port of SANY only (parse plus semantic and level checks), as a library with an injected resolver and no filesystem access | n/a | created 2026-11-10; claims agreement with SANY on 9,425 modules | Apache-2.0 |
| [tla-rs](https://github.com/fabracht/tla-rs) | Rust | Checker, TUI, parameter sweeps; library builds to WASM | yes | the most adopted (about 83★, v0.24.x); describes itself as a "practical subset" | Apache-2.0 / MIT (sources disagree) |
| [tlx](https://github.com/tlaplus-x/tlx) | Rust | Interpreter plus a JIT (Cranelift) or C tier | yes | created 2026-10, v0.1.0; needs a C compiler to build | MIT |
| [tlaplusplus](https://github.com/zoratu/tlaplusplus) | Rust | Parallel checker | yes | v1.2.x; 174 of 182 tlaplus/Examples checked | **GPL-3.0** |
| tla-mc, bbcvc/tla-rs | Rust | More checkers claiming TLC parity | yes | weeks old, 2–3★ each | MIT |
| [Spectacle](https://github.com/will62794/spectacle) | JS | Interpreter and explorer in the browser | small models | about 227★ | MIT |
| [tree-sitter-tlaplus](https://github.com/tlaplus-community/tree-sitter-tlaplus) | C (Go/Rust bindings) | Syntax only | n/a | mature | MIT; **the Go binding needs cgo** |
| [Quint](https://github.com/quint-co/quint) | TS, plus a Rust evaluator | The Quint language | Rust evaluator simulates only; `quint verify` uses Apalache or TLC (both **JVM**) | active, its own company since 2026-04 | Apache-2.0 |
| [Apalache](https://github.com/apalache-mc/apalache) | Scala/JVM + Z3 | Symbolic bounded checking | bounded | active, v0.63; JVM only | Apache-2.0 |
| [Stateright](https://github.com/stateright/stateright) | Rust | Checker for models written in Rust | yes | mature but quiet since 2025-07; not TLA+ | MIT |

What this means for us:

- 2026 brought a wave of native, AI-assisted TLC rewrites: at least five in Rust and two in Go. None is older than
  about 9 months, none has a 1.0, none is endorsed by the TLA+ Foundation, and each has one maintainer. Their parity
  claims are their own tests.
- No SMT route stays pure Go: every Z3 or cvc5 binding needs cgo. An Apalache-style symbolic checker is out without
  giving up `CGO_ENABLED=0`.
- The only work on TLC itself is a GraalVM native-image target (TLA+ Foundation, May 2025). That is still TLC's Java
  code, and nobody ships it.

## 4. Options

### A. Run a third-party Go checker as an external, pinned binary

`scripts/tla-check.sh` would call `tla-go` or `tlago`, built from a pinned commit, in place of `java … tlc2.TLC`.
Its output would have to be parsed. Both copy TLC's messages and exit codes, but our parser is strict, so an
adapter is likely.

- **Effort:** days.
- **Pass condition:** all 260 verdicts in `tla-expect.txt`, and (once recorded) the same distinct-state counts.
- **Risk:** correctness rests on a weeks-old codebase of 130–310k lines that we haven't reviewed. Fine as CI tooling
  checked against the oracle. Not something to ship to users as "the checker".
- **Measured in phase 0** (*Phase 0: third-party checkers*): tlago matched every run it finished, but neither
  finishes `docs/specs/` in TLC's time, so option A cannot retire Java yet.

### B. Link a third-party Go checker as a library

This gives `domainforge` an in-process check. But it would add 130–310k lines of fast-moving code, with an
unknown API and unknown filesystem behaviour, to a binary that has to stay static and build for `js`. Not
recommended until one of them stabilises. prudence (SANY only, no filesystem access) is the exception worth
watching, as a parser.

### C. Build our own: `internal/tlacheck` (plain Go), for G then H

The piece of TLA+ is ours: the generator decides what it emits, and `docs/specs` can be held to a stated subset.
A strict checker that refuses anything outside the subset by name can never silently check the wrong thing.

| Component | What it involves | Size (Go) | Effort |
|---|---|---|---|
| Lexer and parser | TLA+ precedence; **aligned `/\`/`\/` bullet lists** (indentation-sensitive, the classic trap); `LET`, `CASE`, `LAMBDA`, `RECURSIVE`, `EXTENDS` of user modules; size/depth/count caps, and a fuzz target | ~2.5k | 2 wk |
| `.cfg` parser | `CONSTANT(S)` `=` / `<-`, model values, `SPECIFICATION`, `INVARIANT`, `PROPERTY`, `CHECK_DEADLOCK` | ~0.3k | 2 d |
| Standard modules, in Go | Integers, Naturals, Sequences, FiniteSets; TLC only as needed (nothing today) | ~0.6k | 3 d |
| Values | TLC's equality rules: a record and a sequence are functions (`<<>>` = `[x \in {} \|-> …]`); canonical set ordering; 32-bit integers with TLC's overflow error; model values; **lazy sets** (`Seq(S)`, `[S -> T]`, `[f : S]`) so that membership never enumerates; 64-bit fingerprints of a canonical encoding | ~2k | 1.5 wk |
| Evaluator | Expressions; actions as TLC does them: conjuncts left to right, the first `x' = e` assigns, `x' \in S` branches, `UNCHANGED`, `\E` enumerates, every variable must be assigned; `ENABLED` as "has a successor" | ~3k | 2–3 wk |
| Explorer | BFS with a fingerprint set and parent links (shortest traces, like TLC with one worker); `ASSUME`; initial-state errors; state, memory and time caps (`tla.too_large`-style problems); parallel workers for H | ~1.5k | 1.5 wk |
| Liveness | `<>P` under `WF_vars(Next)` only, by the SCC argument in §2; refuse anything else | ~0.4k | 3 d |
| Traces and reports | Steps named by action (generation.md, *Reading a counterexample*), the variables' values, JSON for the envelope | ~0.5k | 3 d |
| Tests | Differential against `tla-expect.txt` and the recorded state counts; parser fuzzing; bomb cases; a test that every generated module stays inside the subset | ~3k | ongoing |

Totals: about 10–12k lines including tests, roughly **5–7 engineer-weeks for G** (every generated check) and
**8–12 for G+H** (TLC retired from CI). These are rough. The evaluator's action semantics and the bullet-list
parser are where estimates usually slip.

What it buys beyond dropping Java:

- **A check inside the binary.** A `domainforge gen check` operation in core: CLI only under the MCP tool policy,
  or folded into an existing tool. Results would be the usual envelope, with traces as structured data instead of
  TLC's text, which `tla-check.sh` parses with `sed` today.
- **Checks in the browser.** `internal/tlacheck` is plain Go, so it builds for `js`, and the playground's worker can
  check a flow, capped by memory. TLC can never do that.
- **One semantics to keep.** The generator and the checker sit in one repo, and the differential module
  (`TestTLA_DifferentialGolden`) can grow to run in `go test` with no external tool at all.

**Risks.**

1. TLA+ semantics are subtle: value equality across functions, records and sequences, the assignment rule for
   actions, and `ENABLED`. The oracle catches mistakes only where our 260 checks reach. Mitigation: record state
   counts, and add the tlaplus/Examples models that fit the subset as extra differential cases.
2. Speed on H. TLC is a well-tuned JVM program. A plain Go BFS with 8-byte fingerprints should land in the same
   ballpark for millions of states, but that is a guess to measure on `OpfsProjects` early, not a promise.
3. Scope creep: each new construct in `docs/specs` becomes checker work. Write the subset down (in this doc's
   successor, or in `docs/specs/README.md`) and let the checker's refusal enforce it.

### D. A Rust second binary

Adopt tla-rs (the most adopted, Apache/MIT) or write a checker in Rust. This adds a second toolchain to CI and to
the native release matrix, a sidecar to ship and find on `PATH`, and a separate wasm module for the playground.
Rust's speed edge doesn't matter at our state counts, and a Rust library cannot be linked into a
`CGO_ENABLED=0` Go binary. Worth it only to adopt a mature Rust checker wholesale, and none is mature yet.

### E. Keep TLC without a system Java

A jlink-trimmed JRE (about 50 MB) or Graal native-image. That is still the JVM, so ruled out. Listed only for
completeness.

## 5. Recommended plan

1. **Phase 0: measure the Go candidates (done).** `tla-go` and `tlago`, built from pinned commits, ran over the
   projects through the checker seam and were compared with TLC run for run (*Phase 0: third-party checkers*).
   Neither replaces TLC yet: on `docs/specs/` they take 6–13 times TLC's time on one worker and 30–90 times on
   every core, and tla-go misses some violated runs' counts. tlago is a useful second oracle for the generated modules.
2. **Phase 1: `internal/tlacheck` for G (done; *Phase 1* below).**
   - The parser and `.cfg` first, plus a test that every generated golden parses.
   - Then values, the evaluator, BFS and invariants (most of the 260 checks); then `ENABLED` and the
     `AlwaysTerminates` SCC check.
   - Exit: `tla:check` passes for checkout, hostile, effects, spec and differential with no Java. The core
     operation and the playground moved to phase 2, as the issue lists them.
3. **Phase 2: H (3–5 weeks).** `EXCEPT`, `CASE`, model values, lazy `Seq(S)`, parallel BFS, and speed on
   `OpfsProjects`. Exit: TLC leaves CI. generation.md's *Running TLC* becomes "run `domainforge gen check`; TLC
   still works on the same files".
4. **Throughout:** the generator's output stays plain TLA+ that TLC accepts unchanged. Users who trust TLC can still
   run it, and the 260 recorded verdicts stay the contract both checkers answer to.

## Phase 0: third-party checkers

Measured 2026-11-22, on a 32-core machine, against `scripts/tla-expect.txt` as phase 0 left it: 368 runs (213
violated, 154 holding, and `differential/Differential.cfg`, which names no check), each recorded with TLC's
distinct-state count and, for a violated invariant, its trace length. The file has grown since the 260 above
(`NoTrap` from issue #47; the effects fixture and `InBounds` from G2). Both checkers were built with `CGO_ENABLED=0` (Go 1.27.3) in a
scratch directory outside the repo, never added as a dependency. They ran through the checker seam
(`TLA_CHECKER=both`, `TLA_GO_CHECKER` set to a scratch adapter). Both print TLC's messages, so the adapter reads
their output with `tla-check.sh`'s own patterns and prints the seam's JSON. Each run is the same one-check `.cfg`
as TLC's, at `-workers 1`, except the holding runs of `docs/specs/`, which ran at `-workers auto` for both
checkers.

| | tla-go | tlago |
|---|---|---|
| Repository, commit | [upamune/tla-go](https://github.com/upamune/tla-go) `d8cfc226c48b99ec750f69092b0d2136d183f88b` (2026-11-02) | [glycerine/tlago](https://github.com/glycerine/tlago) `2d3d8f713d4ebc8c5c73a164ba5908c2c4d364c6` (2026-11-02) |
| License | MIT: GitHub detects it from `UPSTREAM-LICENSE`, the MIT license of tla-ts (Aiden Bai), whose semantics it ports. The repo has no license file of its own. | MIT (HP, Microsoft, Linux Foundation: TLC's own) |
| Size | ~60k lines in `checker/` (40k code, 20k tests), plus evaluator, value, syntax, pcal and cmd | ~141k lines in `tlc/` and ~70k in the root (SANY), not counting tests |
| Parses every module | yes (G and H) | yes (G and H) |
| G: 304 runs (checkout, hostile, effects, differential, spec) | 304 verdicts and every trace length agree; 3 violated runs' counts differ (`hostile/TLC_IF_Next.cfg NoDeadEnd` 34 vs TLC's 35; `hostile/TLC_Init.witness.cfg StepDelivers_done` 43 vs 51, `StepDelivers_failed` 67 vs 66) | all 304 agree: verdicts, counts and trace lengths |
| H sample: 29 of 64 runs (all 24 violated, 5 holding up to 3.6M states) | 27 finished: verdicts and trace lengths agree; 2 violated counts differ (`SessionSwitch.cfg Witness_StaleDropped` 49643 vs 54581, `SessionSwitch.before.cfg KeysSeeTheEditorsFile` 125609 vs 101494); 2 cut at 300 s (`RenameNoticed`, `SessionSwitch.cfg TypeOK`) | 25 finished, all agreeing exactly; 4 cut at 300 s (`RenameNoticed`, `noticeid NoWrongNotice`, `SessionSwitch.cfg TypeOK`, `OpfsProjects.read.cfg TypeOK`) |
| Time on G (go mode, wall) | 30 s (TLC: 190 s, almost all JVM start-up) | 123 s |
| Time on H | about 6× TLC on one worker (`OneCompletePerIdentity` 37 s vs 6 s; `noticeid` 174 s vs 24 s), about 30× TLC on every core (`OpfsProjects.read.cfg TypeOK` 120 s vs 4 s; `SessionSwitch.cfg TypeOK`, 3.6M states, not done in 300 s vs 9 s). A run left at 600 s was holding 6.4 GB. | about 13× TLC on one worker (`OneCompletePerIdentity` 81 s vs 6 s); on every core `OpfsProjects.rename.cfg NoTornProject` took 268 s vs TLC's 3 s |
| Unsupported constructs we hit | none | none |

What the code shows (read, not run; file references are to the commits above):

- **Values.** tla-go has one immutable tagged `Value` struct. Records and tuples are functions with a provenance
  tag, and lazy sets (`Seq(S)`, `[S -> T]`, record sets, `SUBSET`, intervals, filters) test membership without
  enumerating (`value/collections.go`, `Contains`). Sets are kept sorted canonically, with a separate iteration
  order that copies TLC's: strings are ranked by SANY's intern order, from generated tables
  (`checker/value_order.go`). tlago ports TLC's value classes one for one: `RecordValue`/`TupleValue` convert to
  functions to compare, sets are normalized lazily, and lazy sets have `Member`. Both use int32 integers with TLC's
  overflow error.
- **Fingerprints.** tla-go uses no fingerprints by default. Its seen-set is a `map[string]bool` keyed by an exact
  canonical encoding of the state: no collisions, but it is what costs it gigabytes on H. It has an FP64 port it
  uses only in a corner case. tlago ports TLC's FP64 and the FPSet family (heap, disk, off-heap).
- **Order.** Both enumerate successors in TLC's order on purpose. That is why their violated runs' counts can match
  TLC's at all. tlago matched every one. tla-go missed 5, all where a run stops in the middle of a BFS level, never
  in a verdict or a trace length. This confirms the oracle's split: `states` on a violated run measures TLC's
  order, while `depth` and a whole state space's count measure the model.
- **`ENABLED`.** tla-go runs its successor generator against the state and stops at the first successor. tlago
  walks the action over a partial next state, as TLC does (`tlc/tool_enabled.go`).
- **Liveness.** tla-go sorts properties into about 16 shapes, each with its own checker, and falls back to a
  tableau. `<>P` under `WF_vars(Next)` is an SCC search over the ¬P states with a fairness check per component
  (`checker/fair_liveness.go`): the design §2 proposes. tlago ports TLC's tableau and LiveCheck, rewriting WF and
  SF syntactically.
- **Actions.** Both implement TLC's rule: the first `x' = e` binds and later ones compare, `x' \in S` branches,
  and `UNCHANGED` copies.
- **Parallelism.** tla-go's parallel BFS covers only an allow-listed subset of specs and merges each batch in queue
  order, so its counts and traces stay deterministic. The holding H runs above got little from 32 cores. tlago's
  workers share a queue, as TLC's do.
- **Tests and maturity.** tla-go compares itself with Java TLC 1.7.4 and 1.8.0 jars on fixtures. Its
  `docs/compatibility.md` lists gaps in SANY's semantic checks, some `INSTANCE` forms, and complex temporal
  formulas. tlago translated TLC's JUnit tests to Go with their expected counts (1260 of 1269 contexts). Its
  ALPHA.md says it does not yet have full parity.

**Conclusions for the design.**

1. **Neither can take TLC's place in CI yet.** tlago agrees exactly, but it is 13× slower and more on H. tla-go is
   fast on G but misses counts and is slow on H's large state spaces. Option A stays a fallback.
2. **tlago is a second oracle.** It is a direct port, matching TLC run for run on G with no JVM. It can tell a
   checker-order question from a semantics question while `internal/tlacheck` is built (through the seam, as
   here). It stays tooling only, never a dependency.
3. **Matching a violated run's `states` means copying TLC's successor order**, down to the order SANY interns
   strings in (tla-go's tables), so the exit criterion's "all recorded distinct-state counts" is expensive to meet.
   Phase 1 should decide early between two options:
   - take on TLC's order: enumerate disjuncts left to right and `\in` in TLC's set order, as both ports do;
   - narrow criterion 1 to the order-free numbers (holding runs, properties and `depth`).
   The seam compares everything either way.
4. **Ideas to borrow.** Exact canonical keys for small G runs (no collision analysis needed) with a 64-bit
   fingerprint for H; a canonical sorted set form beside an iteration order; `ENABLED` by finding one successor;
   `<>P` by SCC with fairness per component.
5. **The speed target on H is TLC's, not these ports'.** TLC at 32 workers finishes `SessionSwitch.cfg TypeOK`
   (3.6M states) in 9 s. Neither port came close, so parallel BFS on fingerprints is phase 2's main risk, as §4
   says.

## Phase 1: internal/tlacheck for G

Done 2026-11-22. `internal/tlacheck` (plain Go, `CGO_ENABLED=0`, builds for `js`, no package-level state, modules
through a `Reader`) and its command line `tools/tlacheck`, the one the checker seam calls (generation.md, *Running
TLC* and *The Go checker*, which list the subset, the semantics and the caps). Written from TLA+'s and TLC's
documented semantics and probes of TLC itself; the third-party checkers were read and run as references only.

**Corrections to §2's inventory.** G needs more than §2 listed: record `EXCEPT` (several `!.f` clauses), `Int`
as a set tested for membership only (`[k : Int]`), `\E` with several bounds, `ENABLED (Next /\ status' /=
status)`, `CONSTRAINT` (the effects fixture's `InBounds`), and fairness on an action other than `Next`
(`WF_vars(Move)` beside a `Havoc_` disjunct). The semantics this needed, each settled by a G check:

- A state a `CONSTRAINT` fails is generated and checked against the invariants, then dropped (neither counted nor
  explored): `effects/Fx_Leaky1_lifecycle.cfg InBounds` is violated at depth 2.
- `ENABLED`, and the enabledness weak fairness asks about, count every successor, those the constraint drops
  included, and a successor equal to the state does not count: `Fx_Leaky2 AlwaysTerminates` holds over 4 states
  (its last state can still step, out of the model, so stuttering there is unfair), `TLC_Trap_lifecycle` is
  violated.
- `WF_vars(A)` with `A` not `Next`: a cycle of `Havoc` steps is unfair while `Move` is enabled (`Fx_Thing_b
  AlwaysTerminates` holds, `Fx_Thing_a` is violated).

**Design.** A Pratt parser with TLA+'s precedence table and the bullet rule (a list's items end at the first token
at or left of the bullet's column; at the top level a token in column 1 ends a definition). Names resolve to
frames, so the evaluator never looks a name up by its text; a definition is used only after it is defined, unless
`RECURSIVE` (as SANY). Values in one canonical form (a function on `1..n` is a tuple, on strings a record), so
equality and a 64-bit fingerprint need no conversion; lazy sets test membership without enumerating and are
enumerated only within `MaxSetSize`, computed before anything is built. Constant-level definitions are evaluated
once. Actions are enumerated in continuation-passing style over a next state assigned in place and undone on the
way back. Breadth-first search on one worker keeps every state with its parent, for shortest traces; liveness
runs Tarjan's algorithm over the `~P` states and checks each component's fairness (§2). Successor order is not
TLC's, which the decision on exit criterion 1 allows.

**Agreement on G** (`TLA_CHECKER=both TLA_SCOPE=G task tla:check`, and `TestTLA_GoCheckerAgreesWithTLC` in `go
test` against the expect file):

| Project | Runs | Verdicts | Whole-space counts (holds, finishes, violated properties) | Violated invariants' depths | Violated invariants' partial counts (not compared) |
|---|---|---|---|---|---|
| checkout | 29 | 29 agree | 11 of 11 | 18 of 18 | 18 equal |
| hostile | 93 | 93 agree | 32 of 32 | 61 of 61 | 56 equal, 5 differ |
| effects | 90 | 90 agree | 43 of 43 | 47 of 47 | 47 equal |
| spec | 88 | 88 agree | 30 of 30 | 58 of 58 | 54 equal, 4 differ |
| differential | 4 | 4 agree | 2 of 2 | 2 of 2 | 2 differ |
| **G** | **304** | **304** | **118 of 118** | **186 of 186** | **175 equal, 11 differ** |

(The 3 violated `PROPERTY` runs of G, the `AlwaysTerminates` of `Fx_Thing_a`, `TLC_IF_Next` and
`TLC_Trap_lifecycle`, count as whole-space runs. An initial state's violation, `states=-`, counts as equal.)
No construct of G is refused.

**Time on G**, on the 32-core machine of phase 0, wall clock including generation and the self-test: TLC 190 s,
the Go checker alone (`TLA_CHECKER=go TLA_SCOPE=G`) 7 s (the largest run, 82,944 states, about 1 s), both
together 195 s. The `go test` differential takes 1.5 s, 10 s under `-race`.

**Caps** (each a problem code, `tla.too_large` unless said; tests bomb each): a module's size, tokens, string
literals, nesting (expressions, comments, `LET`; a deep nesting fails at the cap, never by the stack), modules,
definitions; a `.cfg`'s size and nesting; distinct states, the states' memory as counted, a set's or function's
size, nested calls (`RECURSIVE`), and time (`tla.timeout`, through an injected clock). Fuzz targets: `FuzzLoad`,
`FuzzConfig`, `FuzzCheck` (which found a definition referring to itself without `RECURSIVE` overflowing the
stack: now refused, as SANY does).

**H (docs/specs), for phase 2.** Not phase 1's, but the Go checker already loads every hand-written spec, and
`TLA_CHECKER=go TLA_SCOPE=H` (22 min on the 32-core machine, one worker) gave: 40 of the 64 runs agree with TLC
exactly (every verdict, whole-space count and depth, all 24 violated invariants among them but one), none
disagrees, and 24 stop with `tla.too_large` at the counted 8 GiB memory cap: the holding runs of
`OpfsProjects.cfg` (2,768,774 states), `OpfsProjects.three.cfg` (1,552,347) and `SessionSwitch.cfg`
(3,619,050), and `OpfsProjects.cfg RenameNoticed` (violated at depth 27, deep in the same space). A profile of
`SessionSwitch.cfg TypeOK` (3.27M states in 41 s before the cap; TLC does all 3.6M in 9 s on every core) spends
over half its time in the garbage collector: every state is kept as a tree of Go values for its trace. Phase 2
needs (1) states stored compactly (a fingerprint set, parent links and a flat encoding of each state, decoded
only for a trace) so memory is bytes per state, not a value tree; (2) parallel BFS that still finds a shortest
trace (level-synchronous, merging each level's successors in a fixed order); (3) the rest of TLC's speed:
interned strings, cached record shapes, fewer allocations per successor. The constructs H uses are all in the
subset already (`EXCEPT`, `CASE`, model values, `Seq(S)` membership).

## Phase 2: H, and the product

Done 2026-11-23, on the 32-core machine of phases 0 and 1.

**Design** (generation.md, *The Go checker*: *The search*, *Storage*, *Fingerprints*).

- **Storage.** A state is one canonical byte encoding (strings by their index in the run's table) in a chunked
  arena. It is found by an open-addressing table from a 64-bit hash to its id, and every match is confirmed by
  comparing bytes, so no collision can merge two states (`collision_probability: 0`; TLC reports 1.1E-6 calculated
  and 2.8E-6 observed on `SessionSwitch.cfg TypeOK`). Values are decoded only to expand a state, for liveness or
  for a trace.
- **Search.** Level synchronous. Each worker has its own machine and constants, takes chunks of 16 states, and
  filters successors against the read-only store. The chunks are merged in order, so the ids are a one-worker
  FIFO search's. Every count, a violated invariant's partial count included, and every trace is the same at any
  number of workers, and identical to phase 1's on G. Each chunk has a share of the memory cap, so a fan-out bomb
  stops at the cap.
- **Fewer allocations.** A successor reuses the bytes of unchanged variables. String ids are memoised by address.
  Record literals share a sorted shape. String literals and one-value frames are boxed once. Single-threaded:
  13.8 allocations per state on the regression test; `OneCompletePerIdentity` takes 6.8 s against TLC's 6.0 s.

**Agreement on H** (`TLA_CHECKER=both TLA_SCOPE=H`, and the per-run harness below): 64 of 64 runs agree on the
verdict, all 40 whole-space counts and all 24 violated invariants' depths. No run hits a cap. 21 of the 24 partial
counts differ from TLC's (not compared, as on G).

**Wall clock on docs/specs**, measured back to back on the same quiet machine and the same 64 one-check runs. TLC
used the script's workers: `auto` for runs that hold, 1 for violated runs, whose counts need it. Times in seconds:

| `.cfg` | runs | TLC | Go, every core | Go, the script's workers | Go peak RSS |
|---|---|---|---|---|---|
| OpfsProjects.cfg | 14 | 154.4 | 86.9 | 163.8 | 2.6 GB |
| OpfsProjects.three.cfg | 9 | 42.1 | 32.4 | 34.6 | 1.7 GB |
| SessionSwitch.cfg | 10 | 61.2 | 24.9 | 25.2 | 1.4 GB |
| OpfsProjects.noticeid.cfg | 1 | 24.8 | 2.9 | 30.2 | 1.0 GB |
| OpfsProjects.read.cfg | 6 | 20.2 | 10.4 | 10.4 | 0.8 GB |
| the other 9 | 24 | 35.6 | 7.3 | 18.1 | ≤ 1.1 GB |
| **all** | **64** | **338** (5:39 wall) | **165** (2:45) | **282** (4:43) | |

Criterion 5 holds either way. With the script's worker counts, the same as TLC's, the Go checker takes 4:43
against TLC's 5:39. The Go checker's results do not depend on its workers, so the script runs it on every core for
every run (`TLA_GO_WORKERS`, default `auto`), which takes 2:45. TLC cannot do that for its violated runs without
changing its counts.

Memory: the most counted was 1.37 GB, on `OpfsProjects.cfg` (2.77M states, about 490 bytes a state). Resident
memory was 2.0 times the count there on 32 workers. On a 33 MB run (checkout's flow at `decimal_scale 2`) it was
2.1 times the count on one worker and 2.9 times on 32 (Go's heap target, and each worker's buffers). The caps are 8 GiB.

**The product.**

- `domainforge gen check` is CLI only. It is a gate; `--report` returns the data.
- It runs every check of the model's tla output, as it is generated now. A `.cfg`'s invariants run together and are
  re-run on a violation, which gives the same results as each alone.
- Each result carries its module's trust.
- Its caps come from `Deps.CheckCaps`.
- The playground's Generate workspace runs it in the worker (the `C` key, the Check tab). The browser's caps are one
  worker, 128 MiB, a million states and a minute, and the check yields to the event loop so a cancel lands.

**What remains of the exit criteria:**

- Criterion 2: the agreed CI period with both checkers. CI's tla job now runs both on G and H.
- Criterion 3: tlaplus/Examples models as extra differential cases.

Criteria 1, 4 and 5 hold.

## Baseline

`scripts/tla-check.sh` with TLC 1.8.0 on 4 cores, 2026-11-22:

- Result: `160 checks violated and 100 holding as listed, over 261 TLC runs` (the 261st run is
  `differential/Differential.cfg`, which names no check: its `ASSUME`s must hold).
- Time: 16 min 55 s wall clock, 50 min 11 s user CPU. The `specs` runs use `-workers auto`; all the others use one
  worker.

This is the time and verdict set a replacement has to match or beat.
